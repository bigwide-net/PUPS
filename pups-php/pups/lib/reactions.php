<?php

namespace Pups;

/**
 * Reactions: the emoji a feed takes (`_submissions.policies.reactions`), what a submission to such a feed is
 * (a reaction, the removal of one, or a comment), and which account gave which reaction, with the counts that the
 * items carry in `_reactions`. Reactions are counted only in the owner's kept feeds, whose items this server writes.
 *
 * Every post that has reactions, to itself or to its comments, has one record, a JSON file in the owner's private
 * area: `/pups/private/reactions/<feed path without .json>/<index>.json`, e.g. /pups/private/reactions/feed/47.json.
 * It holds the reactions to the post (`post`) and to each comment (`comments`, by comment id), by account (the host
 * of the socialspec account), each with the submission it came from, so that deleting that submission removes it.
 * The feeds publish only the counts. pups-inbox's reactions.ts and pups-feeds' reactions.ts are the TypeScript port.
 */

const REACTIONS_SPEC = 'https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md#reactions';
const REACTIONS_DIR = '/pups/private/reactions';
/** Reactions "Few": readers show at most this many, and this server takes no more. */
const MAX_REACTIONS = 20;

/** The user-perceived characters of a text (Unicode UAX #29 grapheme clusters). */
function graphemes(string $s): array
{
    preg_match_all('/\X/u', $s, $m);
    return $m[0];
}

/** A reaction as compared (Reactions "Comparing emoji"): without variation selectors and skin tone modifiers. */
function reactionKey(string $s): string
{
    return preg_replace('/[\x{FE0E}\x{FE0F}\x{1F3FB}-\x{1F3FF}]/u', '', $s);
}

/**
 * The reactions of a `reactions` policy, in its order: each grapheme cluster one, whitespace ignored, and a repeated
 * one (also in another spelling) only once. Empty for a missing policy, a value that isn't a string, or an empty one.
 */
function reactionList(mixed $policy): array
{
    if (!is_string($policy) || !mb_check_encoding($policy, 'UTF-8'))
        return [];
    $out = $seen = [];
    foreach (graphemes($policy) as $g) {
        $key = reactionKey($g);
        if (trim($g) === '' || preg_match('/^\s+$/u', $g) || $key === '' || isset($seen[$key]))
            continue;
        $seen[$key] = true;
        $out[] = $g;
        if (count($out) >= MAX_REACTIONS)
            break;
    }
    return $out;
}

/** The reaction of `list` that `text` is, spelled as in the policy; null if it is none of them. */
function matchReaction(string $text, array $list): ?string
{
    foreach ($list as $r)
        if (reactionKey($r) === reactionKey($text))
            return $r;
    return null;
}

/**
 * What a submission to a feed with reactions is (Reactions "What makes a submission a reaction"), by the grapheme
 * clusters of its visible text (Comment HTML): none, a removal (also a comment that is only an image); one, a reaction;
 * more, a comment. A submission that isn't valid Comment HTML at all is a comment, whose check then says why.
 * @return array ['kind' => 'removal' | 'reaction' | 'comment', 'text' => the reaction]
 */
function submissionKind(array $post): array
{
    $all = array_fill_keys([...COMMENT_FEATURES, 'urlAutoLinking'], true);
    $c = commentContent($post, $all + ['minLength' => 0, 'maxLength' => PHP_INT_MAX]);
    if (isset($c['code']))
        return ['kind' => $c['code'] === 'empty-content' ? 'removal' : 'comment'];
    $text = visibleText($c['html']);
    $n = count(graphemes($text));
    return $n === 0 ? ['kind' => 'removal'] : ($n === 1 ? ['kind' => 'reaction', 'text' => $text] : ['kind' => 'comment']);
}

/** The record of the post `index` of the feed file `feedPath`. */
function reactionsPath(string $feedPath, int $index): string
{
    return REACTIONS_DIR . substr($feedPath, 0, -5) . "/$index.json";
}

/** The reactions of an item, as stored: only entries with a reaction and a source. */
function reactionEntries(mixed $v): array
{
    $out = [];
    foreach (is_array($v) ? $v : [] as $account => $r)
        if (is_array($r) && is_string($r['reaction'] ?? null) && $r['reaction'] !== '' && is_string($r['source'] ?? null))
            $out[(string) $account] = ['reaction' => $r['reaction'], 'source' => $r['source']];
    return $out;
}

/** A stored record: ['post' => reactions, 'comments' => [id => reactions]]; an empty one if there is none, or it can't be read. */
function readReactions(Ctx $ctx, string $path): array
{
    $doc = json_decode($ctx->files->read($path) ?? 'null', true);
    $comments = [];
    foreach (is_array($doc['comments'] ?? null) ? $doc['comments'] : [] as $id => $v)
        if ($e = reactionEntries($v))
            $comments[(string) $id] = $e;
    return ['post' => reactionEntries($doc['post'] ?? null), 'comments' => $comments];
}

/** Writes a record, or deletes it if it holds no reactions any more. Under the storage lock. */
function writeReactions(Ctx $ctx, string $path, array $record): void
{
    $comments = array_filter($record['comments'] ?? []);
    $post = $record['post'] ?? [];
    if (!$post && !$comments) {
        if ($ctx->files->stat($path))
            $ctx->files->delete($path);
        return;
    }
    $text = json_encode(['about' => REACTIONS_SPEC] + ($post ? ['post' => $post] : []) + ($comments ? ['comments' => $comments] : []),
        FEED_JSON | JSON_PRETTY_PRINT | JSON_FORCE_OBJECT);
    checkQuota($ctx, [$path => $text]);
    $ctx->files->write($path, $text);
}

/**
 * The counts of an item's reactions for `_reactions` (Reactions "Reaction counts"): the emoji of `order`, the policy's,
 * in its order, then those that the policy no longer lists, in the order they first appear. Null if there are none.
 */
function countReactions(array $entries, array $order): ?\stdClass
{
    $counts = [];
    foreach ($entries as ['reaction' => $r])
        $counts[$r] = ($counts[$r] ?? 0) + 1;
    if (!$counts)
        return null;
    $out = new \stdClass();
    foreach ($order as $emoji)
        if (isset($counts[$emoji]))
            $out->$emoji = $counts[$emoji];
    foreach ($counts as $emoji => $n)
        if (!property_exists($out, (string) $emoji))
            $out->{(string) $emoji} = $n;
    return $out;
}

/** Sets or removes an item's `_reactions`. */
function setReactions(\stdClass $item, ?\stdClass $counts): void
{
    if ($counts)
        $item->_reactions = $counts;
    else
        unset($item->_reactions);
}

/**
 * Changes the reactions to `target`, a post of a kept feed or a published comment (Reactions "One reaction per
 * account"), and its counts, under the storage lock. `change` gets the item's reactions by account, by reference, and
 * returns whether it changed them; nothing is written if it didn't. Returns that, or null if `target` doesn't exist
 * (anymore).
 */
function changeReactions(Ctx $ctx, string $target, array $order, callable $change): ?bool
{
    return $ctx->files->locked(function () use ($ctx, $target, $order, $change) {
        $thread = commentThread($ctx, $target);
        if (!$thread)
            return null;
        $path = reactionsPath($thread['path'], $thread['index']);
        $record = readReactions($ctx, $path);
        $commentId = $thread['depth'] > 1 ? threadFeed($thread)['parent'] : null;
        $entries = $commentId === null ? $record['post'] : $record['comments'][$commentId] ?? [];
        if (!$change($entries))
            return false;
        if ($commentId === null)
            $record['post'] = $entries;
        else
            $record['comments'][$commentId] = $entries;
        // The record first: the counts follow from it.
        writeReactions($ctx, $path, $record);
        $counts = countReactions($entries, $order);
        if ($commentId === null)
            $thread['feed']->setReactionCounts(itemId($thread['post']), $counts);
        else {
            $level = $thread['levels'][count($thread['levels']) - 2];
            foreach ($level['doc']->items as $item)
                if ($item instanceof \stdClass && itemId($item) === $commentId)
                    setReactions($item, $counts);
            $text = json_encode($level['doc'], FEED_JSON | JSON_PRETTY_PRINT);
            checkQuota($ctx, [$level['path'] => $text]);
            $ctx->files->write($level['path'], $text);
        }
        $thread['feed']->commit();
        return true;
    });
}

/**
 * Sets the reaction of `account` (a host) to `target`, a post or a published comment, as given in the submission
 * `source`, or removes it without `reaction`, and writes the item's counts in the order of `order`, the feed's
 * reactions. Throws 409 if `target` doesn't exist (anymore).
 */
function react(Ctx $ctx, string $target, string $account, ?string $reaction, string $source, array $order): void
{
    $done = changeReactions($ctx, $target, $order, function (array &$e) use ($account, $reaction, $source) {
        $old = $e[$account] ?? null;
        if ($reaction === null)
            unset($e[$account]);
        else
            $e[$account] = ['reaction' => $reaction, 'source' => $source];
        return $reaction === null ? $old !== null : $old !== $e[$account];
    });
    if ($done === null)
        throw new HttpError(409, 'conflict', 'What the reaction answers doesn\'t exist anymore, or its feed isn\'t kept by this server.');
}

/**
 * Removes the reaction to `target` that came from the submission `source`, if it is still the current reaction of
 * its account (the Reactions RFC: deleting the item removes it). Returns whether there was one.
 */
function unreact(Ctx $ctx, string $target, string $source, array $order): bool
{
    return (bool) changeReactions($ctx, $target, $order, function (array &$e) use ($source) {
        foreach ($e as $account => $r)
            if ($r['source'] === $source) {
                unset($e[$account]);
                return true;
            }
        return false;
    });
}

/** Removes the reactions to the comments `ids` of a post, which were removed. Under the storage lock. */
function dropCommentReactions(Ctx $ctx, string $feedPath, int $index, array $ids): void
{
    $path = reactionsPath($feedPath, $index);
    $record = readReactions($ctx, $path);
    $before = count($record['comments']);
    foreach ($ids as $id)
        unset($record['comments'][$id]);
    if (count($record['comments']) < $before)
        writeReactions($ctx, $path, $record);
}
