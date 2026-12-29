<?php

namespace Pups;

/**
 * The owner's inbox (PUPS Inbox): a private JSON Feed at /pups/private/inbox.json with the
 * mentions and the comments waiting for the owner (Feed Submissions). This server writes it
 * as `pups`, under the storage lock. Every item has a Dismiss action (Feed Actions) with a
 * capability URL, and a link to a confirmation page for readers without actions (Fallback HTML).
 * Comments on feeds that republish them (Feed Submissions `republish: "full"` or `"summary"`) also have an
 * Approve action, which publishes them in the post's comment feed (comments.php). Comments that
 * auto-moderation published (moderation.php) are replies with a Reject action instead, which
 * removes them again.
 */

const INBOX_WRITER = 'pups';
const INBOX_ABOUT = 'https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Inbox.md';
const ACTIONS_ABOUT = 'https://github.com/bigwide-net/RFCs/blob/main/Feed-Extensions/Feed-Actions.md';
const SOURCE_ABOUT = 'https://github.com/bigwide-net/RFCs/blob/main/Feed-Extensions/JSON-Feed-Source.md';
/** Mentions are kept this long (PUPS Inbox "Size"). Submissions stay until dismissed. */
const MENTION_KEEP_MS = 30 * 24 * 3600_000;
/**
 * The inbox holds at most this many items. A new item pushes out the oldest mention; waiting
 * comments are never dropped, so with only comments left, new items are refused.
 */
const MAX_INBOX_ITEMS = 100;
/** At most this many items from one source host, so that no site can fill the inbox. */
const MAX_ITEMS_PER_HOST = 10;
const EXCERPT_CHARS = 500;
/** What readers ask before they send Reject Comment (Feed Actions `confirm`). */
const REJECT_CONFIRM = 'Remove this comment from your site? Its author is told that you rejected it.';
/** The links and notes that inboxItem() adds for readers without actions. */
const FALLBACK = '#<p class="without-extension-actions">.*?</p>#s';

/** The inbox is written by another system, or isn't an inbox (PUPS Inbox "One writer"). */
final class ForeignInbox extends \Exception
{
}

/** There is no room for a new item (MAX_INBOX_ITEMS, MAX_ITEMS_PER_HOST). */
final class InboxFull extends \Exception
{
}

/** The host of an item's source, for the limit per host. */
function itemSourceHost(array $item): ?string
{
    return is_string($item['_inbox']['source'] ?? null) ? urlHost($item['_inbox']['source']) : null;
}

/**
 * Makes room for a new item from `host`, or throws InboxFull. Drops the oldest mention if the
 * inbox is full; the items must be sorted newest first.
 */
function makeRoom(array &$items, ?string $host): void
{
    if (count(array_filter($items, fn($i) => itemSourceHost($i) === $host)) >= MAX_ITEMS_PER_HOST)
        throw new InboxFull('The inbox already has ' . MAX_ITEMS_PER_HOST . " items from $host.");
    while (count($items) >= MAX_INBOX_ITEMS)
        if (!dropOldestMention($items))
            throw new InboxFull('The inbox is full: ' . MAX_INBOX_ITEMS . ' comments are waiting.');
}

/** Throws InboxFull if a new submission from `host` would be refused; `id` may be an edit of an item that exists. */
function checkRoomForSubmission(Ctx $ctx, string $id, ?string $host): void
{
    $items = inboxItems($ctx);
    if (array_filter($items, fn($i) => ($i['id'] ?? null) === $id))
        return;
    $items = array_values(array_filter($items, fn($i) => ($i['_inbox']['type'] ?? null) === 'submission' || itemSourceHost($i) === $host));
    makeRoom($items, $host);
}

/** The inbox's items, or [] if there is none. Throws ForeignInbox. */
function inboxItems(Ctx $ctx): array
{
    return loadInbox($ctx, $ctx->files->read(INBOX_PATH))['items'];
}

function loadInbox(Ctx $ctx, ?string $text): array
{
    if ($text === null)
        return newInbox($ctx);
    $feed = json_decode($text, true, 512);
    if (!is_array($feed) || ($feed['_inbox']['writer'] ?? null) !== INBOX_WRITER || !is_array($feed['items'] ?? null)) {
        $writer = is_array($feed) && is_array($feed['_inbox'] ?? null) && is_string($feed['_inbox']['writer'] ?? null) ? $feed['_inbox']['writer'] : null;
        throw new ForeignInbox($writer === null ? "The file " . INBOX_PATH . " isn't an inbox that this server wrote"
            : 'The inbox is managed by ' . visible($writer) . '. Delete ' . INBOX_PATH . ' to let this server write it.');
    }
    return $feed;
}

/**
 * Changes the inbox's items under the storage lock: `fn(array &$items)` returns whether it
 * changed them. Creates the inbox, sorts the items newest first, drops old mentions, and
 * keeps the file below max_upload_bytes. Throws ForeignInbox.
 */
function modifyInbox(Ctx $ctx, callable $fn): bool
{
    return $ctx->files->locked(function () use ($ctx, $fn) {
        $feed = loadInbox($ctx, $ctx->files->read(INBOX_PATH));
        $items = $feed['items'];
        if (!$fn($items))
            return false;
        $feed = array_merge($feed, array_diff_key(newInbox($ctx), ['items' => 0]));
        $feed['items'] = pruneInbox($ctx, $items);
        $json = json_encode($feed, JSON_FLAGS | JSON_PRETTY_PRINT);
        while (strlen($json) > maxUploadBytes($ctx->config) && dropOldestMention($feed['items']))
            $json = json_encode($feed, JSON_FLAGS | JSON_PRETTY_PRINT);
        $ctx->files->write(INBOX_PATH, $json);
        Log::event('inbox.written', ['items' => count($feed['items'])]);
        return true;
    });
}

/**
 * Adds an item, or replaces the one with the same id; a replaced item keeps its arrival date.
 * Throws InboxFull if there is no room for a new item.
 */
function putInboxItem(Ctx $ctx, array $item): void
{
    modifyInbox($ctx, function (array &$items) use ($ctx, $item) {
        foreach ($items as $i => $old)
            if (($old['id'] ?? null) === $item['id']) {
                $item['date_published'] = $old['date_published'] ?? $item['date_published'];
                if ($old == $item)
                    return false;
                $items[$i] = $item;
                return true;
            }
        $items = pruneInbox($ctx, $items);
        makeRoom($items, itemSourceHost($item));
        $items[] = $item;
        return true;
    });
}

/** Removes an item. Returns whether there was one. */
function removeInboxItem(Ctx $ctx, string $id): bool
{
    return modifyInbox($ctx, function (array &$items) use ($id) {
        $before = count($items);
        $items = array_values(array_filter($items, fn($i) => ($i['id'] ?? null) !== $id));
        return count($items) !== $before;
    });
}

function findInboxItem(Ctx $ctx, string $id): ?array
{
    foreach (inboxItems($ctx) as $item)
        if (($item['id'] ?? null) === $id)
            return $item;
    return null;
}

/** The feed without items: what this server writes on every change. */
function newInbox(Ctx $ctx): array
{
    $c = $ctx->config;
    return [
        'version' => 'https://jsonfeed.org/version/1.1',
        'title' => 'Inbox',
        'home_page_url' => "$c->base/pups/apps",
        // Comments that auto-moderation published are replies, in `mentions`.
        '_inbox' => ['about' => INBOX_ABOUT, 'writer' => INBOX_WRITER,
            'categories' => array_keys(array_filter(['mentions' => $c->mentions || $c->comments, 'moderation' => $c->comments]))],
        '_actions' => ['about' => ACTIONS_ABOUT, 'templates' => [
            'approve' => ['type' => 'button', 'label' => 'Publish Comment', 'style' => 'major', 'action' => "$c->base/pups/inbox/action?do=approve&id={id}&key=" . inboxKey($ctx)],
            'reject' => ['type' => 'button', 'label' => 'Reject Comment', 'confirm' => REJECT_CONFIRM, 'action' => "$c->base/pups/inbox/action?do=reject&id={id}&key=" . inboxKey($ctx)],
            'dismiss' => ['type' => 'button', 'label' => 'Dismiss', 'action' => "$c->base/pups/inbox/action?id={id}&key=" . inboxKey($ctx)],
        ]],
        'items' => [],
    ];
}

/** The capability key of the inbox actions. Only the owner's apps can read the inbox, and so the key. */
function inboxKey(Ctx $ctx): string
{
    return substr(b64url(hash_hmac('sha256', 'inbox-actions', $ctx->state->secret(), true)), 0, 32);
}

function isInboxKey(Ctx $ctx, ?string $key): bool
{
    return is_string($key) && hash_equals(inboxKey($ctx), $key);
}

/** The page where readers without actions dismiss, approve or reject an item (fallback). */
function dismissPageUrl(Ctx $ctx, string $id, string $do = 'dismiss'): string
{
    return $ctx->config->base . "/pups/inbox/$do?id=" . rawurlencode($id) . '&key=' . inboxKey($ctx);
}

/** A link of the fallback for readers without actions (Fallback HTML), to the page where the owner confirms `do`. */
function fallbackLink(Ctx $ctx, string $id, string $do, string $label): string
{
    return '<p class="without-extension-actions"><a href="' . h(dismissPageUrl($ctx, $id, $do)) . "\">$label</a></p>";
}

function hasAction(array $item, string $template): bool
{
    foreach ($item['_actions']['actions'] ?? [] as $a)
        if (($a['template'] ?? null) === $template)
            return true;
    return false;
}

/** Whether an inbox item has the Approve action: a comment that the owner can publish. */
function isApprovable(array $item): bool
{
    return hasAction($item, 'approve');
}

/** Whether an inbox item has the Reject action: a comment that was published without review. */
function isRejectable(array $item): bool
{
    return hasAction($item, 'reject');
}

/** Newest first; mentions older than 30 days are dropped. */
function pruneInbox(Ctx $ctx, array $items): array
{
    usort($items, fn($a, $b) => strcmp($b['date_published'] ?? '', $a['date_published'] ?? ''));
    $cutoff = gmdate('Y-m-d\TH:i:s\Z', intdiv($ctx->now() - MENTION_KEEP_MS, 1000));
    return array_values(array_filter($items, fn($i) => ($i['_inbox']['type'] ?? null) === 'submission' || ($i['date_published'] ?? '') >= $cutoff));
}

function dropOldestMention(array &$items): bool
{
    for ($i = count($items) - 1; $i >= 0; $i--)
        if (($items[$i]['_inbox']['type'] ?? null) !== 'submission') {
            array_splice($items, $i, 1);
            return true;
        }
    return false;
}

/**
 * Where an item comes from, for its action area: "Mention from @bob.example.", with the account if one
 * was verified, else the host of the source. It links to the source.
 */
function originText(string $type, string $source, ?string $account, bool $edit = false, bool $toComment = false): string
{
    $noun = $toComment ? 'reply' : 'comment';
    $what = ['submission' => $edit ? "Edited $noun" : ucfirst($noun), 'reply' => 'Reply', 'share' => 'Share', 'quote' => 'Quote', 'link' => 'Link'][$type] ?? 'Mention';
    return "$what from " . ($account ?? urlHost($source)) . '.';
}

/** originText() for readers without actions (Fallback HTML). */
function originHtml(string $text, ?string $url): string
{
    return '<p class="without-extension-actions">' . ($url === null ? h($text) : '<a href="' . h($url) . '">' . h($text) . '</a>') . '</p>';
}

/**
 * An inbox item. `post` is the parsed item (feeds.php); `content` its HTML for the inbox. The
 * account is included only as `attribution()` verified it. A comment that the owner can publish
 * gets Publish Comment (template `approve`) after the link to its origin, next to Dismiss, and `_pups.republish`: `publish`, the
 * feed's `republish` (`full` or `summary`) that its author agreed to. `edit` says that an
 * earlier version is published already. The source of an encrypted comment (`$post['encrypted']`) can't be read, so
 * nothing links to it (Encrypted Submissions).
 */
function inboxItem(Ctx $ctx, string $id, string $type, string $source, string $target, array $post, string $content, ?string $author, ?string $account,
    ?string $publish = null, bool $edit = false): array
{
    $approve = $publish !== null;
    $url = $post['url'] ?? null;
    $origin = originText($type, $source, $account, $edit, $type === 'submission' && isCommentRef($ctx, $target));
    $link = fn(string $do, string $label) => fallbackLink($ctx, $id, $do, $label);
    $linked = !($post['encrypted'] ?? false);
    $from = originHtml($origin, $linked ? $source : null);
    $fallback = $from . ($approve ? $link('approve', 'Publish Comment') : '') . $link('dismiss', 'Dismiss');
    $origin = ['type' => 'display', 'text' => $origin] + ($linked ? ['url' => $source] : []) + ['group' => 'origin'];
    return array_filter([
        'id' => $id,
        'url' => is_string($url) && preg_match('#^https?://#i', $url) && isCleanUrlString($url) ? $url : null,
        'title' => sanitizeText($post['title'] ?? null, 200),
        'content_html' => $content . $fallback,
        'date_published' => gmdate('Y-m-d\TH:i:s\Z', intdiv($ctx->now(), 1000)),
        'authors' => ($name = sanitizeText($author, 100)) ? [['name' => $name]] : null,
        '_source' => $account ? ['about' => SOURCE_ABOUT, 'accounts' => ['socialspec' => $account]] : null,
        '_inbox' => array_filter(['about' => INBOX_ABOUT, 'type' => $type, 'source' => $source, 'target' => $target, 'postDate' => $post['date'] ?? null]),
        '_pups' => $approve ? ['republish' => $publish] : null,
        '_actions' => ['about' => ACTIONS_ABOUT, 'actions' => $approve
            ? [$origin, ['template' => 'approve', 'group' => 'decide'], ['template' => 'dismiss', 'group' => 'decide']]
            : [$origin, ['template' => 'dismiss', 'group' => 'dismiss']]],
    ], fn($v) => $v !== null);
}

/** An inbox item with the rating of auto-moderation (moderation.php), shown next to the link to its origin. */
function withModerationNote(array $item, array $rating): array
{
    $note = moderationNote($rating);
    $item['_pups']['moderation'] = $rating;
    array_splice($item['_actions']['actions'], 1, 0, [['type' => 'display', 'text' => $note, 'group' => 'origin']]);
    $item['content_html'] .= '<p class="without-extension-actions"><small>' . h($note) . '</small></p>';
    return $item;
}

/**
 * The inbox item for a comment that was published at `url` without review, from its item as a
 * submission: a reply (PUPS Inbox), which needs no decision, with a link to the comment, Reject Comment
 * and Dismiss. `rating` is auto-moderation's; without one, its author is a member of the restricted
 * feed (autoApproves()).
 */
function publishedItem(Ctx $ctx, array $item, string $url, ?array $rating): array
{
    $note = $rating ? moderationNote($rating, 'Published by auto-moderation') : 'Published at once, as a comment by a member of the feed.';
    $origin = $item['_actions']['actions'][0];
    unset($item['_pups']['republish']);
    $item['content_html'] = preg_replace(FALLBACK, '', $item['content_html'])
        . originHtml($origin['text'], $origin['url'] ?? null)
        . '<p class="without-extension-actions"><small><a href="' . h($url) . '">' . h($note) . '</a></small></p>'
        . fallbackLink($ctx, $item['id'], 'reject', 'Reject Comment') . fallbackLink($ctx, $item['id'], 'dismiss', 'Dismiss');
    $item['_inbox']['type'] = 'reply';
    $item['_pups'] = ['published' => $url] + ($rating ? ['moderation' => $rating] : []) + ($item['_pups'] ?? []);
    $item['_actions'] = ['about' => ACTIONS_ABOUT, 'actions' => [$origin, ['type' => 'display', 'text' => $note, 'url' => $url, 'group' => 'origin'],
        ['template' => 'reject', 'group' => 'decide'], ['template' => 'dismiss', 'group' => 'decide']]];
    return $item;
}

/** A short excerpt of a post for a mention: its plain text, at most 500 characters. */
function excerptHtml(array $post): string
{
    return textHtml(sanitizeText(plainText($post), EXCERPT_CHARS) ?? '');
}
