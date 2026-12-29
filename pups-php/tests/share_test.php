<?php
// Shares, quotes and links (Sharing and Linking): mentions whose source links to the owner's post with data-feed-href,
// counted in _shares.

namespace Pups\Test;

use function Pups\processQueue;
use function Pups\shareLinks;

const SHARED = ORIGIN . '/feed.json#p-12';
const SHARES_RECORD = '/pups/private/shares/feed/0.json';

/** A server with a kept main feed that takes no comments here, with the post p-12. */
function shareSetup(): array
{
    $t = new T(['mentions' => true, 'comments' => true, 'writes_per_minute' => 10000]);
    $tok = $t->connect($t->registerClient('app.example'), 'write:/feed.json write:/feed/')['access_token'];
    createFeed($t, $tok);
    postTo($t, $tok, ['id' => 'p-12', 'title' => 'Why RSS readers are having a moment', 'content_text' => 'They are.']);
    return [$t, $tok];
}

/** A card of `kind` (the classes after h-cite) that links to `target`. */
function card(string $classes, string $target = SHARED): string
{
    return "<blockquote class=\"sharing-card h-cite $classes\" cite=\"https://alice.pups.test/rss\"><a class=\"u-url p-name\" href=\"https://alice.pups.test/rss\" data-feed-href=\"$target\">Why RSS</a></blockquote>";
}

/** The item `id` of `host`'s feed with `html`, mentioned to the target and processed. Returns the answer of the endpoint. */
function share(T $t, string $host, string $html, string $id = 's-1', array $extra = []): Res
{
    serve($t, "https://$host/feed.json", [['id' => $id, 'content_html' => $html] + $extra]);
    $res = webmention($t, MENTION, "https://$host/feed.json#$id", SHARED);
    processQueue($t->ctx);
    return $res;
}

test('shares: the links to feed items, with the kind of the card they are in', function () {
    eq(shareLinks(card('u-repost-of') . card('u-quotation-of', 'https://x.example/f.json#a') . card('', 'https://x.example/f.json#b')), [
        ['href' => SHARED, 'kind' => 'share'], ['href' => 'https://x.example/f.json#a', 'kind' => 'quote'], ['href' => 'https://x.example/f.json#b', 'kind' => 'link']]);
    // A plain link, an h-cite without the marker class, entities, and a link in the commentary after a card.
    eq(shareLinks('<p>As <a href="https://m.example/p" data-feed-href="https://m.example/f.json#x&amp;y">Mara wrote</a></p>'
        . '<blockquote class="h-cite u-repost-of"><a data-feed-href=\'https://m.example/f.json#post%2042\'>x</a></blockquote>'
        . '<blockquote class="u-repost-of sharing-card h-cite"><blockquote><a data-feed-href="https://m.example/f.json#n">nested</a></blockquote></blockquote>'
        . '<div class="sharing-card h-cite u-quotation-of"><div><br/></div><a data-feed-href="https://m.example/f.json#d">div</a></div>'
        . '<!-- <a data-feed-href="https://m.example/f.json#c"> --><a href="https://m.example/" DATA-FEED-HREF="https://m.example/f.json#z">after</a><a href="https://m.example/q">no</a>'), [
        ['href' => 'https://m.example/f.json#x&y', 'kind' => 'link'], ['href' => 'https://m.example/f.json#post%2042', 'kind' => 'link'],
        ['href' => 'https://m.example/f.json#n', 'kind' => 'share'], ['href' => 'https://m.example/f.json#d', 'kind' => 'quote'],
        ['href' => 'https://m.example/f.json#z', 'kind' => 'link']]);
});

test('shares: a share is counted once per source in _shares, delivered as a share, and goes when its source is gone', function () {
    [$t] = shareSetup();
    eq(share($t, 'bob.example', '<p>Read this!</p>' . card('u-repost-of'), 's-1', ['authors' => [['name' => 'Bob']]])->status, 202);
    $item = inbox($t)['items'][0];
    eq([$item['_inbox']['type'], $item['_actions']['actions'][0]['text']], ['share', 'Share from bob.example.']);
    eq(post($t)['_shares'], ['count' => 1]);
    eq(stored($t, '/feed/feed.000000.json')['items'][0]['_shares'], ['count' => 1], 'in the archive too');
    eq(stored($t, SHARES_RECORD)['sources'], ['https://bob.example/feed.json#s-1']);
    eq($t->get(SHARES_RECORD)->status, 401, 'private');

    // The same source again still counts once; quotes and links count alike, and a share or quote wins over a link.
    share($t, 'bob.example', '<p>Really!</p>' . card('u-repost-of'));
    share($t, 'carol.example', card('', SHARED) . card('u-quotation-of'));
    share($t, 'dave.example', '<p>As <a href="https://alice.pups.test/rss" data-feed-href="' . SHARED . '">Alice wrote</a>.</p>');
    eq(post($t)['_shares'], ['count' => 3]);
    $types = array_column(array_column(inbox($t)['items'], '_inbox'), 'type', 'source');
    ksort($types);
    eq($types, ['https://bob.example/feed.json#s-1' => 'share', 'https://carol.example/feed.json#s-1' => 'quote', 'https://dave.example/feed.json#s-1' => 'link']);

    // Gone (410): uncounted, and out of the inbox; a source without the link any more too, which isn't a reply either.
    $t->web['https://bob.example/feed.json']['status'] = 410;
    webmention($t, MENTION, 'https://bob.example/feed.json#s-1', SHARED);
    processQueue($t->ctx);
    share($t, 'carol.example', '<p>Changed my mind.</p>');
    eq(post($t)['_shares'], ['count' => 1]);
    eq(array_column(array_column(inbox($t)['items'], '_inbox'), 'source'), ['https://dave.example/feed.json#s-1']);
    $t->web['https://dave.example/feed.json']['status'] = 404;
    webmention($t, MENTION, 'https://dave.example/feed.json#s-1', SHARED);
    processQueue($t->ctx);
    eq([isset(post($t)['_shares']), inbox($t)['items'], $t->ctx->files->stat(SHARES_RECORD)], [false, [], null]);
});

test('shares: a page with a card is a share; links to other posts or to posts that aren\'t the owner\'s are none', function () {
    [$t] = shareSetup();
    $page = 'https://erin.example/2026/rss';
    $t->web[$page] = ['status' => 200, 'headers' => ['content-type' => 'text/html'],
        'body' => '<html><body><article class="h-entry"><div class="e-content"><p>Good one.</p>' . card('u-repost-of') . '</div></article></body></html>'];
    webmention($t, MENTION, $page, SHARED);
    share($t, 'bob.example', card('u-repost-of', ORIGIN . '/feed.json#p-13'), 's-1', ['_source' => ['inReplyTo' => SHARED]]);
    processQueue($t->ctx);
    $types = array_column(array_column(inbox($t)['items'], '_inbox'), 'type', 'source');
    ksort($types);
    eq($types, ['https://bob.example/feed.json#s-1' => 'reply', $page => 'share'], 'a card of another post leaves a reply a reply');
    eq(post($t)['_shares'], ['count' => 1]);
});

test('shares: at 100 sources the post takes no more, and stays at "100+"', function () {
    [$t] = shareSetup();
    share($t, 'bob.example', card('u-repost-of'));
    $sources = [...array_map(fn($i) => "https://s$i.example/feed.json#x", range(1, 98)), 'https://bob.example/feed.json#s-1'];
    $t->ctx->files->write(SHARES_RECORD, json_encode(['sources' => $sources]));
    share($t, 'carol.example', card('u-quotation-of'));
    eq([post($t)['_shares'], stored($t, SHARES_RECORD)['capped']], [['count' => '100+'], true], 'the 100th');
    $sourcesInInbox = fn() => array_column(array_column(inbox($t)['items'], '_inbox'), 'source');
    // A new source is accepted by the endpoint, but dropped in the queue: not counted, and not in the inbox.
    eq(share($t, 'dave.example', card('u-repost-of'))->status, 202);
    eq([count(stored($t, SHARES_RECORD)['sources']), post($t)['_shares']], [100, ['count' => '100+']]);
    ok(!in_array('https://dave.example/feed.json#s-1', $sourcesInInbox(), true), 'dropped');
    // 100 sources without the flag are capped too.
    $t->ctx->files->write(SHARES_RECORD, json_encode(['sources' => [...$sources, 'https://carol.example/feed.json#s-1']]));
    share($t, 'erin.example', card('u-repost-of'));
    eq(count(stored($t, SHARES_RECORD)['sources']), 100, 'seeded');
    // A counted source that is gone is removed, but the count stays capped.
    $t->web['https://bob.example/feed.json']['status'] = 410;
    eq(webmention($t, MENTION, 'https://bob.example/feed.json#s-1', SHARED)->status, 202);
    processQueue($t->ctx);
    eq([count(stored($t, SHARES_RECORD)['sources']), post($t)['_shares']], [99, ['count' => '100+']]);
    ok(!in_array('https://bob.example/feed.json#s-1', $sourcesInInbox(), true), 'out of the inbox');
    share($t, 'dave.example', card('u-repost-of'));
    eq([count(stored($t, SHARES_RECORD)['sources']), post($t)['_shares']], [99, ['count' => '100+']], 'still capped');
    // Replies to the post still arrive.
    share($t, 'frank.example', '<p>Hm.</p>', 'r-1', ['_source' => ['inReplyTo' => SHARED]]);
    ok(in_array('https://frank.example/feed.json#r-1', $sourcesInInbox(), true), 'a reply');
});

test('shares: a source that is processed after the cap is dropped without an inbox item', function () {
    [$t] = shareSetup();
    share($t, 'bob.example', card('u-repost-of'));
    serve($t, 'https://carol.example/feed.json', [['id' => 's-1', 'content_html' => card('u-repost-of')]]);
    eq(webmention($t, MENTION, 'https://carol.example/feed.json#s-1', SHARED)->status, 202);
    $t->ctx->files->write(SHARES_RECORD, json_encode(['sources' => ['https://bob.example/feed.json#s-1'], 'capped' => true]));
    processQueue($t->ctx);
    eq(array_column(array_column(inbox($t)['items'], '_inbox'), 'source'), ['https://bob.example/feed.json#s-1']);
    eq(stored($t, SHARES_RECORD)['sources'], ['https://bob.example/feed.json#s-1']);
});

test('shares: apps can\'t set _shares, edits keep them, and deleting a post deletes its record', function () {
    [$t, $tok] = shareSetup();
    postTo($t, $tok, ['id' => 'p-20', 'content_text' => 'New', '_shares' => ['count' => 99]]);
    ok(!isset(post($t, 'p-20')['_shares']), 'not set by the app');
    share($t, 'bob.example', card('u-repost-of'));
    postTo($t, $tok, ['id' => 'p-12', '_archive' => ['index' => 0], 'title' => 'Changed', 'content_text' => 'Still.', '_shares' => ['count' => 5]]);
    eq([post($t)['title'], post($t)['_shares']], ['Changed', ['count' => 1]]);
    postTo($t, $tok, ['id' => 'p-12', '_archive' => ['index' => 0], 'title' => 'Again', 'content_text' => 'Still.']);
    eq(post($t)['_shares'], ['count' => 1], 'also when the app leaves it out');
    postTo($t, $tok, ['id' => 'p-12', '_archive' => ['index' => 0], '_pups' => ['delete' => true]]);
    eq([itemIds(stored($t, '/feed.json')), $t->ctx->files->stat(SHARES_RECORD)], [['p-20'], null]);
});

test('shares: a plain reply to a kept post is still a reply, and counts nothing', function () {
    [$t] = shareSetup();
    share($t, 'bob.example', '<p>I disagree.</p>', 'r-1', ['_source' => ['inReplyTo' => SHARED]]);
    eq(array_column(array_column(inbox($t)['items'], '_inbox'), 'type'), ['reply']);
    ok(!isset(post($t)['_shares']), 'no count');
    eq($t->ctx->files->stat(SHARES_RECORD), null);
});
