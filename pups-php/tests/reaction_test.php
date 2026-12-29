<?php
// Reactions: one-emoji submissions to a kept feed, counted in the items' _reactions. As pups-inbox's reactions.test.ts.

namespace Pups\Test;

use function Pups\matchReaction;
use function Pups\processQueue;
use function Pups\reactionList;
use function Pups\submissionKind;

const POST = ORIGIN . '/feed.json#p-12';
const RECORD = '/pups/private/reactions/feed/0.json';
const REACTIONS_RFC = 'https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md#reactions';

/** A server whose main feed takes `policies` (by default 👍 ❤️ 😂 besides comments), with the post p-12. */
function reactionSetup(array $policy = [], ?array $policies = null): array
{
    $t = new T(['mentions' => true, 'comments' => true, 'writes_per_minute' => 10000]);
    $tok = $t->connect($t->registerClient('app.example'), 'write:/feed.json write:/feed/')['access_token'];
    $s = submissions($policy);
    $s['policies'] = $policies ?? $s['policies'] + ['reactions' => '👍❤️😂'];
    createFeed($t, $tok, '/feed.json', ['_submissions' => $s]);
    postTo($t, $tok, ['id' => 'p-12', 'title' => 'Is RSS the better social network?', 'content_text' => 'I think so.']);
    return [$t, $tok];
}

/** An item by `host` with `content`, in reply to `target`, submitted and processed. Returns the status without guid. */
function reactTo(T $t, string $host, string $content, string $target = POST, string $id = 'x-1', array $extra = []): array
{
    $feed = "https://$host/comments.json";
    serve($t, $feed, [['id' => $id, 'content_text' => $content] + $extra + ['_source' => ['accounts' => ['socialspec' => "@$host"], 'inReplyTo' => $target]]]);
    $res = webmention($t, COMMENTS, "$feed#$id", $target);
    eq($res->status, 201, $res->text);
    processQueue($t->ctx);
    return array_diff_key($t->get(substr($res->header('location'), strlen(ORIGIN)))->json(), ['guid' => 0]);
}

/** Deletes the item `id` of `host`'s feed, and tells the server. */
function deleteItem(T $t, string $host, string $id, string $target = POST): void
{
    serve($t, "https://$host/comments.json", []);
    webmention($t, COMMENTS, "https://$host/comments.json#$id", $target);
    processQueue($t->ctx);
}

test('reactions: are the grapheme clusters of the policy, compared without variation selectors and skin tones', function () {
    eq(reactionList('👍❤️😂😮'), ['👍', '❤️', '😂', '😮']);
    eq(reactionList(' 👍 👍🏽 ❤ ❤️ 👨‍👩‍👧 '), ['👍', '❤', '👨‍👩‍👧']);
    eq([reactionList(''), reactionList(['👍']), reactionList(null), reactionList(str_repeat('x', 30))], [[], [], [], ['x']]);
    eq([matchReaction('👍🏽', ['👍']), matchReaction('❤', ['👍', '❤️']), matchReaction('😮', ['👍'])], ['👍', '❤️', null]);
    eq([submissionKind(['text' => '']), submissionKind(['text' => '👍']), submissionKind(['html' => '<p><strong>👨‍👩‍👧</strong></p>']), submissionKind(['markdown' => 'ok'])],
        [['kind' => 'removal'], ['kind' => 'reaction', 'text' => '👍'], ['kind' => 'reaction', 'text' => '👨‍👩‍👧'], ['kind' => 'comment']]);
    // A comment that is only an image is a removal; HTML that Comment HTML refuses is a comment, whose check says why.
    eq([submissionKind(['html' => '<p><img src="https://x.example/a.png" alt=""></p>']), submissionKind(['html' => '<p>👍'])], [['kind' => 'removal'], ['kind' => 'comment']]);
});

test('reactions: are counted per account, changed and removed, and never reach the inbox', function () {
    [$t] = reactionSetup();
    eq(reactTo($t, 'bob.example', '👍'), ['status' => 'success', 'reaction' => '👍']);
    eq(post($t)['_reactions'], ['👍' => 1]);
    eq(inbox($t)['items'] ?? [], []);
    // ❤ is ❤️, counted as the policy spells it, in the policy's order.
    eq(reactTo($t, 'carol.example', '❤', POST, 'c-9'), ['status' => 'success', 'reaction' => '❤️']);
    eq(reactTo($t, 'dave.example', '👍🏽'), ['status' => 'success', 'reaction' => '👍']);
    eq(post($t)['_reactions'], ['👍' => 2, '❤️' => 1]);
    eq(stored($t, '/feed/feed.000000.json')['items'][0]['_reactions'], post($t)['_reactions'], 'in the archive too');
    // Who reacted is only in the private record, never in a feed.
    eq(stored($t, RECORD)['post'], [
        'bob.example' => ['reaction' => '👍', 'source' => 'https://bob.example/comments.json#x-1'],
        'carol.example' => ['reaction' => '❤️', 'source' => 'https://carol.example/comments.json#c-9'],
        'dave.example' => ['reaction' => '👍', 'source' => 'https://dave.example/comments.json#x-1'],
    ]);
    eq($t->get(RECORD)->status, 401, 'private');
    eq(post($t)['_source']['comments'], ['count' => 0, 'total' => 0]);

    // Another item of the same account replaces its reaction; an empty one removes it.
    eq(reactTo($t, 'bob.example', '😂', POST, 'x-2'), ['status' => 'success', 'reaction' => '😂']);
    eq(post($t)['_reactions'], ['👍' => 1, '❤️' => 1, '😂' => 1]);
    eq(reactTo($t, 'bob.example', '', POST, 'x-3'), ['status' => 'deleted']);
    eq(reactTo($t, 'bob.example', '', POST, 'x-3'), ['status' => 'deleted']);
    eq(post($t)['_reactions'], ['👍' => 1, '❤️' => 1]);
});

test('reactions: a deleted item removes its reaction only while it is the current one', function () {
    [$t] = reactionSetup();
    reactTo($t, 'carol.example', '❤️', POST, 'c-1');
    reactTo($t, 'carol.example', '😂', POST, 'c-2');
    deleteItem($t, 'carol.example', 'c-1');
    eq(post($t)['_reactions'], ['😂' => 1]);
    deleteItem($t, 'carol.example', 'c-2');
    eq([post($t)['_reactions'] ?? null, $t->ctx->files->stat(RECORD)], [null, null]);
});

test('reactions: are refused unless allowed and given by an account on the host of the author feed', function () {
    [$t] = reactionSetup();
    eq(reactTo($t, 'bob.example', '😮'), ['status' => 'failure', 'code' => 'reaction-not-allowed', 'text' => 'The reactions here are 👍 ❤️ 😂.']);
    // One character is never a comment in a feed with reactions, whatever minLength says.
    eq(reactTo($t, 'bob.example', 'x')['code'], 'reaction-not-allowed');
    eq(reactTo($t, 'bob.example', '👍', POST, 'x-1', ['_source' => ['inReplyTo' => POST]])['code'], 'socialspec-missing');
    eq(reactTo($t, 'bob.example', '👍', POST, 'x-1', ['_source' => ['accounts' => ['socialspec' => '@eve.example'], 'inReplyTo' => POST]])['code'], 'socialspec-mismatch');
    eq(reactTo($t, 'bob.example', '👍', POST, 'x-1', ['_source' => ['accounts' => ['socialspec' => '@bob.example'], 'inReplyTo' => ORIGIN . '/feed.json#p-13']])['code'],
        'in-reply-to-mismatch');
    ok(!isset(post($t)['_reactions']), 'nothing counted');
});

test('reactions: leave longer submissions to the comments policy, with a minLength of at least 2', function () {
    [$t] = reactionSetup(['minLength' => 1]);
    eq(reactTo($t, 'bob.example', 'ok'), ['status' => 'pending']);
    eq(array_column(array_column(inbox($t)['items'], '_inbox'), 'type'), ['submission']);
    // The comment that waits is replaced when its item becomes a reaction.
    eq(reactTo($t, 'bob.example', '👍'), ['status' => 'success', 'reaction' => '👍']);
    eq(inbox($t)['items'], []);
});

test('reactions: to published comments are counted on the comment, and go with it', function () {
    [$t] = reactionSetup(['allowEdit' => true, 'allowDelete' => true]);
    comment($t);
    $id = inbox($t)['items'][0]['id'];
    inboxAction($t, $id, 'approve');
    $target = ORIGIN . "/feed/comments/0.json#$id";
    eq(reactTo($t, 'carol.example', '😂', $target), ['status' => 'success', 'reaction' => '😂']);
    eq(stored($t, '/feed/comments/0.json')['items'][0]['_reactions'], ['😂' => 1]);
    ok(!isset(post($t)['_reactions']), 'not on the post');
    eq(stored($t, RECORD), ['about' => REACTIONS_RFC, 'comments' => [$id => ['carol.example' => ['reaction' => '😂', 'source' => 'https://carol.example/comments.json#x-1']]]]);

    // An approved edit keeps them.
    comment($t, 'c-17', '<p>Agreed, discovery is hard.</p>');
    inboxAction($t, $id, 'approve');
    $item = stored($t, '/feed/comments/0.json')['items'][0];
    contains($item['content_html'], 'discovery is hard.');
    eq($item['_reactions'], ['😂' => 1]);

    // Bob deletes the comment: its reactions go too, the post's stay.
    reactTo($t, 'dave.example', '👍');
    deleteItem($t, 'bob.example', 'c-17');
    eq($t->ctx->files->stat('/feed/comments/0.json'), null);
    eq(stored($t, RECORD), ['about' => REACTIONS_RFC, 'post' => ['dave.example' => ['reaction' => '👍', 'source' => 'https://dave.example/comments.json#x-1']]]);
});

test('reactions: apps can\'t set _reactions, edits keep them, and deleting a post deletes its record', function () {
    [$t, $tok] = reactionSetup();
    postTo($t, $tok, ['id' => 'p-20', 'content_text' => 'New', '_reactions' => ['👍' => 99]]);
    ok(!isset(post($t, 'p-20')['_reactions']), 'not set by the app');
    reactTo($t, 'bob.example', '👍');
    postTo($t, $tok, ['id' => 'p-12', '_archive' => ['index' => 0], 'title' => 'Changed', 'content_text' => 'I still think so.', '_reactions' => ['😂' => 5]]);
    eq([post($t)['title'], post($t)['_reactions']], ['Changed', ['👍' => 1]]);
    ok($t->ctx->files->stat(RECORD) !== null, 'the record');
    postTo($t, $tok, ['id' => 'p-12', '_archive' => ['index' => 0], '_pups' => ['delete' => true]]);
    eq([itemIds(stored($t, '/feed.json')), $t->ctx->files->stat(RECORD)], [['p-20'], null]);
});

test('reactions: in a feed without comments, and not on closed posts', function () {
    [$t, $tok] = reactionSetup([], ['reactions' => '👍']);
    eq(reactTo($t, 'bob.example', '👍'), ['status' => 'success', 'reaction' => '👍']);
    eq(reactTo($t, 'bob.example', 'A comment', POST, 'x-2'), ['status' => 'failure', 'code' => 'comments-disabled', 'text' => 'This feed accepts reactions, but no comments.']);
    eq(post($t)['_reactions'], ['👍' => 1]);
    postTo($t, $tok, ['id' => 'p-30', 'content_text' => 'Closed', '_commenting' => ['allowComments' => false]]);
    $res = webmention($t, COMMENTS, 'https://bob.example/comments.json#x-9', ORIGIN . '/feed.json#p-30');
    eq([$res->status, $res->json()['error']], [400, 'comments-disabled']);
});

test('reactions: only where the server writes the items: elsewhere a one-emoji comment is a comment', function () {
    $t = new T(['mentions' => true, 'comments' => true]);
    $t->ctx->files->write('/notes.json', json_encode(['version' => 'https://jsonfeed.org/version/1.1', 'title' => 'Notes', 'items' => [['id' => 'n-1', 'content_text' => 'Hi']],
        '_submissions' => ['url' => COMMENTS, 'republish' => 'no', 'policies' => ['comments' => ['minLength' => 1], 'reactions' => '👍']]], JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE));
    serve($t, 'https://bob.example/c.json', [['id' => 'x', 'content_text' => '👍', '_source' => ['accounts' => ['socialspec' => '@bob.example'], 'inReplyTo' => ORIGIN . '/notes.json#n-1']]]);
    $res = webmention($t, COMMENTS, 'https://bob.example/c.json#x', ORIGIN . '/notes.json#n-1');
    eq($res->status, 201, $res->text);
    processQueue($t->ctx);
    contains(inbox($t)['items'][0]['content_html'] ?? '', '<p>👍</p>');
});
