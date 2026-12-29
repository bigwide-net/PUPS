<?php

namespace Pups;

/**
 * Shares, quotes and links (Sharing and Linking): the links to feed items in a post's HTML (`data-feed-href`), with the
 * kind of the card they are in, and the count of the verified sharing posts of each post of the owner's kept feeds,
 * which the items carry in `_shares`. The mention endpoint (handler/mentions.php) verifies them.
 *
 * Every post that was shared has one record, a JSON file in the owner's private area, like the reactions':
 * `/pups/private/shares/<feed path without .json>/<index>.json`, e.g. /pups/private/shares/feed/47.json. It holds the
 * sources that link to the post (`sources`), and `capped: true` once SHARE_LIMIT of them were counted: from then on the
 * post takes no more shares, and its count stays "100+" (Feed Submissions "Capped counts"). The feeds publish only the
 * counts.
 * pups-inbox's and pups-feeds' shares.ts are the TypeScript port.
 */

const SHARES_DIR = '/pups/private/shares';
/** Shares are counted up to this many; then the count is "100+", and the post takes no more. */
const SHARE_LIMIT = 100;
/** The elements that can be cards: `blockquote`, and `div` and `aside`, which readers accept too (Sharing and Linking "The patterns"). */
const CARD_ELEMENTS = ['blockquote', 'div', 'aside'];

/** The value of the attribute `name` in the attributes of a tag, decoded; null if it has none. */
function tagAttribute(string $attrs, string $name): ?string
{
    if (!preg_match('/(?:^|\s)' . preg_quote($name, '/') . '\s*=\s*(?:"([^"]*)"|\'([^\']*)\'|([^\s"\'>]+))/i', $attrs, $m))
        return null;
    return html_entity_decode($m[1] . ($m[2] ?? '') . ($m[3] ?? ''), ENT_QUOTES | ENT_HTML5, 'UTF-8');
}

/** The kind of a card element by its classes (Sharing and Linking "The marker class"); null if it is no card. */
function cardKind(string $class): ?string
{
    $c = preg_split('/\s+/', $class, -1, PREG_SPLIT_NO_EMPTY);
    if (!in_array('sharing-card', $c, true) || !in_array('h-cite', $c, true))
        return null;
    return in_array('u-repost-of', $c, true) ? 'share' : (in_array('u-quotation-of', $c, true) ? 'quote' : 'link');
}

/**
 * Every `a` with `data-feed-href` in a post's HTML (Sharing and Linking "Links to feeds and feed items"), in document
 * order, as ['href', 'kind'], with the kind of the nearest card that encloses it: `share` for `u-repost-of`, `quote`
 * for `u-quotation-of`, `link` for a link card, a plain link, or one in an `h-cite` without the marker `sharing-card`.
 * A small tag scanner, enough for the patterns of Sharing and Linking.
 */
function shareLinks(string $html): array
{
    $out = $open = [];
    preg_match_all('/<!--.*?-->|<(\/?)([a-zA-Z][\w-]*)((?:[^>"\']|"[^"]*"|\'[^\']*\')*)>/s', $html, $tags, PREG_SET_ORDER);
    foreach ($tags as $t) {
        if (($t[2] ?? '') === '')
            continue;
        [$close, $name, $attrs] = [$t[1], strtolower($t[2]), $t[3]];
        if ($close) {
            $i = array_search($name, array_reverse(array_column($open, 'name')), true);
            if ($i !== false)
                array_splice($open, count($open) - 1 - $i);
        } elseif ($name === 'a') {
            if (($href = trim(tagAttribute($attrs, 'data-feed-href') ?? '')) !== '')
                $out[] = ['href' => $href, 'kind' => array_values(array_filter(array_reverse(array_column($open, 'kind'))))[0] ?? 'link'];
        } elseif (in_array($name, CARD_ELEMENTS, true) && !str_ends_with(trim($attrs), '/'))
            $open[] = ['name' => $name, 'kind' => cardKind(tagAttribute($attrs, 'class') ?? '')];
    }
    return $out;
}

/** The kind of a post's links (shareLinks()) to `target`: a share or quote wins over a link (Sharing and Linking "Receiving"). Null without one. */
function shareKind(array $links, string $target): ?string
{
    $kinds = array_column(array_filter($links, fn($l) => sameRef($l['href'], $target)), 'kind');
    return in_array('share', $kinds, true) ? 'share' : (in_array('quote', $kinds, true) ? 'quote' : $kinds[0] ?? null);
}

/** The record of the post `index` of the feed file `feedPath`. */
function sharesPath(string $feedPath, int $index): string
{
    return SHARES_DIR . substr($feedPath, 0, -5) . "/$index.json";
}

/** A stored record: ['sources' (once each), 'capped']; an empty one if there is none, or it can't be read. */
function readShares(Ctx $ctx, string $path): array
{
    $doc = json_decode($ctx->files->read($path) ?? 'null', true);
    $sources = array_values(array_unique(array_filter(is_array($doc['sources'] ?? null) ? $doc['sources'] : [], fn($s) => is_string($s) && $s !== '')));
    return ['sources' => $sources, 'capped' => ($doc['capped'] ?? null) === true || count($sources) >= SHARE_LIMIT];
}

/** Writes a record, or deletes it if it holds nothing any more. Under the storage lock. */
function writeShares(Ctx $ctx, string $path, array $record): void
{
    if (!$record['sources'] && !$record['capped']) {
        if ($ctx->files->stat($path))
            $ctx->files->delete($path);
        return;
    }
    $text = json_encode(['sources' => $record['sources']] + ($record['capped'] ? ['capped' => true] : []), FEED_JSON | JSON_PRETTY_PRINT);
    checkQuota($ctx, [$path => $text]);
    $ctx->files->write($path, $text);
}

/** The post of a kept feed that `target` names, as commentThread() finds it; null for anything else, also for a comment. */
function sharedPost(Ctx $ctx, string $target): ?array
{
    $thread = commentThread($ctx, $target);
    return $thread && $thread['depth'] === 1 ? $thread : null;
}

/** An item's `_shares` for `count` sharing posts: "100+" from SHARE_LIMIT on; null for none. */
function sharesValue(int $count): ?\stdClass
{
    return $count ? (object) ['count' => $count >= SHARE_LIMIT ? SHARE_LIMIT . '+' : $count] : null;
}

/** Sets or removes an item's `_shares`. */
function setShares(\stdClass $item, ?\stdClass $shares): void
{
    if ($shares)
        $item->_shares = $shares;
    else
        unset($item->_shares);
}

/**
 * Counts `source` as a sharing post of `target`, a post of a kept feed, or with `add` false no longer, and writes the
 * post's `_shares`, under the storage lock. Each source counts once. Once SHARE_LIMIT sources were counted, the record is
 * capped for good: a new source is refused ('capped'), removed ones still leave it, and the count stays "100+".
 * Returns whether the record changed, 'capped', or null if `target` isn't a post of a kept feed.
 */
function changeShares(Ctx $ctx, string $target, string $source, bool $add): bool|string|null
{
    return $ctx->files->locked(function () use ($ctx, $target, $source, $add) {
        $thread = sharedPost($ctx, $target);
        if (!$thread)
            return null;
        $path = sharesPath($thread['path'], $thread['index']);
        $record = readShares($ctx, $path);
        if (in_array($source, $record['sources'], true) === $add)
            return false;
        if ($add && $record['capped'])
            return 'capped';
        $record['sources'] = $add ? [...$record['sources'], $source] : array_values(array_diff($record['sources'], [$source]));
        $record['capped'] = $record['capped'] || count($record['sources']) >= SHARE_LIMIT;
        // The record first: the count follows from it.
        writeShares($ctx, $path, $record);
        $thread['feed']->setShareCounts(itemId($thread['post']), $record['capped'] ? SHARE_LIMIT : count($record['sources']));
        $thread['feed']->commit();
        return true;
    });
}
