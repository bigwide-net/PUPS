<?php
// Restricted feeds (RFC-18): who reads the feed file, its archives and its comment feeds, and what host-meta.json says.

namespace Pups\Test;

use function Pups\accessOwner;
use function Pups\checkIdentityToken;
use function Pups\isDomain;
use function Pups\processQueue;
use function Pups\readersOf;
use function Pups\readersOfText;
use function Pups\signIdentityToken;
use function Pups\signingKey;

const FAMILY = ORIGIN . '/feed/family.json';
const MEMBERS = ['bob.example.net', 'carol.example.org'];

/** The server of another domain, with its keys. One per host: making keys is slow. */
function domainOf(string $host): T
{
    static $all = [];
    return $all[$host] ??= new T(['origin' => "https://$host"]);
}

/** Puts the identity keys of a domain on the fake network. */
function announceKeys(T $t, string $host, array $headers = []): void
{
    foreach (['/.well-known/host-meta.json', '/pups/jwks.json'] as $path)
        $t->web["https://$host$path"] = ['status' => 200, 'headers' => $headers, 'body' => domainOf($host)->get($path)->text];
}

/** An identity token of `host` for the server; `claims` replace its claims, `signer` is the domain whose key signs it. */
function tokenOf(T $t, string $host, array $claims = [], bool $read = true, ?string $signer = null): string
{
    $key = "https://$host" === ORIGIN ? signingKey($t->ctx) : signingKey(domainOf($signer ?? $host)->ctx);
    return signIdentityToken($key, $claims + ['iss' => "https://$host", 'sub' => "https://$host/", 'aud' => ORIGIN, 'client_id' => 'https://reader.example/client.json'],
        $t->ctx->now(), $read);
}

function access(array $domains): array
{
    return ['_access' => ['level' => 'restricted', 'domains' => $domains]];
}

/** A server with a restricted feed of one post, which takes comments. Returns [T, token of the app that writes it]. */
function familySetup(): array
{
    $t = new T(['mentions' => true, 'comments' => true, 'writes_per_minute' => 10000]);
    $tok = $t->connect($t->registerClient('app.example'), 'write:/feed.json write:/feed/')['access_token'];
    foreach (['bob.example.net', 'carol.example.org', 'mallory.example.com'] as $host)
        announceKeys($t, $host);
    $r = createFeed($t, $tok, '/feed/family.json', access(MEMBERS) + ['title' => 'Family', '_submissions' => submissions()]);
    eq($r->status, 201, $r->text);
    eq(postTo($t, $tok, ['id' => 'first', 'content_text' => 'Hello family'], '/feed/family.json')->status, 201);
    return [$t, $tok];
}

function getAs(T $t, string $path, ?string $token = null, string $method = 'GET'): Res
{
    return $t->req($method, $path, $token === null ? [] : ['authorization' => "Bearer $token"]);
}

/** PUTs the stored feed again, with `change` applied. */
function changeFeed(T $t, string $tok, array $change, string $path = '/feed/family.json'): Res
{
    return $t->put($path, $tok, json_encode($change + stored($t, $path), JSON_UNESCAPED_SLASHES));
}

function familyLink(T $t): ?array
{
    return array_values(array_filter($t->get('/.well-known/host-meta.json')->json()['links'], fn($l) => $l['href'] === FAMILY))[0] ?? null;
}

test('restricted feeds: domains, and every doubt counts as restricted', function () {
    foreach (['bob.example.net', 'xn--bcher-kva.example'] as $d)
        ok(isDomain($d), "$d is a domain");
    foreach (['Bob.example.net', 'localhost', '127.0.0.1', 'bob.example.net.', 'https://bob.example.net', 'bob.example.net:8443', '@bob.example.net', '-a.example', "bob.example.net\n", '', 5, null] as $d)
        ok(!isDomain($d), json_encode($d) . ' is no domain');
    $of = fn(string $json) => readersOf(json_decode($json));
    eq([$of('{}'), $of('{"_access":{"level":"public"}}'), $of('{"_access":{"level":"restricted","domains":["bob.example.net","X"]}}')], [null, null, ['bob.example.net']]);
    foreach (['null', '"public"', '[]', '{}', '{"level":"Public"}', '{"level":"friends"}', '{"level":"restricted","domains":"bob.example.net"}'] as $a)
        eq($of("{\"_access\":$a}"), [], $a);
    eq([readersOfText(null), readersOfText('{"_access":{"level":"public"},'), readersOfText('no JSON')], [null, [], null]);
    $c = (new T())->config;
    foreach (['/feed/family.json', '/feed/family/feed.000001.json', '/feed/family/comments/0.json', '/feed/FAMILY.json', '/Feed/family/Feed.000001.json'] as $p)
        eq(accessOwner($p, $c), '/feed/family.json', $p);
    eq([accessOwner('/feed/family/a.jpg', $c), accessOwner('/feed/feed.000001.json', $c)], [null, '/feed.json']);
});

test('restricted feeds: are read by the owner, the members and the apps that write them, at every URL', function () {
    [$t, $tok] = familySetup();
    eq($t->get('/personal-storage.json')->json()['restricted_feeds'], true);
    $identify = $t->connect($t->registerClient('login.example'), 'identify')['access_token'];
    $good = [tokenOf($t, 'bob.example.net'), tokenOf($t, 'bob.example.net', [], false), tokenOf($t, 'alice.pups.test'), $tok];
    $bad = ['nonsense', 'a.b.c', tokenOf($t, 'bob.example.net', ['aud' => 'https://bob.example.net']), tokenOf($t, 'bob.example.net', [], true, 'mallory.example.com')];
    $stranger = tokenOf($t, 'mallory.example.com');
    foreach (['/feed/family.json', '/feed/%66amily.json', '/feed/family/feed.000000.json'] as $path)
        foreach (['GET', 'HEAD'] as $method) {
            $r = getAs($t, $path, null, $method);
            eq([$r->status, $r->header('www-authenticate'), $r->header('cache-control'), $r->header('vary'), $r->header('access-control-allow-origin')],
                [401, 'Bearer identity="required"', 'no-store', 'Authorization', '*'], "$method $path");
            foreach ($good as $x) {
                $r = getAs($t, $path, $x, $method);
                eq([$r->status, $r->header('cache-control'), $r->header('vary')], [200, 'private, no-store', 'Authorization'], "$method $path");
            }
            $r = getAs($t, $path, $stranger, $method);
            eq([$r->status, $r->header('www-authenticate'), $r->header('cache-control')], [403, null, 'no-store'], "$method $path");
            contains(getAs($t, $path, $identify, $method)->header('www-authenticate'), 'error="insufficient_scope"');
            foreach ($bad as $x) {
                $r = getAs($t, $path, $x, $method);
                eq($r->status, 401, "$method $path");
                contains($r->header('www-authenticate'), 'error="invalid_token"');
            }
        }
    eq(getAs($t, '/feed/family.json', $good[0])->json()['_access']['domains'], MEMBERS, 'members see each other');
    eq(getAs($t, '/feed/family/feed.000000.json', $good[0])->json()['_access'], ['level' => 'restricted'], 'archives have no list');
    // The answer never tells whether a file exists; media aren't protected.
    foreach (['/feed/family/feed.000009.json', '/feed/family/comments/9.json'] as $path)
        eq([getAs($t, $path)->status, getAs($t, $path, $stranger)->status, getAs($t, $path, $good[0])->status], [401, 403, 404], $path);
    eq([$t->put('/feed/family/media/x9.json', $tok, '{}')->status, $t->get('/feed/family/media/x9.json')->status], [201, 200]);
});

test('restricted feeds: identity tokens are checked as RFC-10 says, with the keys kept', function () {
    [$t] = familySetup();
    $s = intdiv($t->ctx->now(), 1000);
    $check = fn(array $claims, bool $read = true) => checkIdentityToken($t->ctx, tokenOf($t, 'bob.example.net', $claims, $read));
    $t->fetched = [];
    foreach ([['exp' => $s - 61], ['iat' => $s + 61], ['nbf' => $s + 61], ['iat' => $s, 'exp' => $s + 86_401], ['scope' => 'write'], ['scope' => null], ['jti' => ''], ['client_id' => null],
        ['sub' => 'https://bob.example.net'], ['sub' => 'https://bob.example.net/x/'], ['sub' => 'https://127.0.0.1/'], ['aud' => [ORIGIN]], ['iat' => 'now']] as $claims)
        eq($check($claims), null, json_encode($claims));
    eq($check(['iat' => $s, 'exp' => $s + 301], false), null, 'a token without scope is short-lived');
    eq($t->fetched, [], 'bad tokens fetch nothing');
    eq($check([]), 'bob.example.net');
    eq($check([]), 'bob.example.net');
    eq(count($t->fetched), 2, 'the keys are kept');
    eq($check(['iss' => 'https://evil.example']), null, 'another issuer');
    // Keys are fetched again after five minutes at the earliest, and a domain without keys is no domain.
    $t->web['https://bob.example.net/pups/jwks.json']['body'] = '{"keys":[]}';
    eq($check([]), 'bob.example.net');
    $t->offset += 300_001;
    eq($check([]), null, 'the key was withdrawn');
    // Redirects only to https.
    $t->offset += 300_001;
    announceKeys($t, 'bob.example.net');
    $t->web['https://bob.example.net/pups/keys2'] = $t->web['https://bob.example.net/pups/jwks.json'];
    $t->web['https://bob.example.net/pups/jwks.json'] = ['status' => 302, 'headers' => ['location' => '/pups/keys2'], 'body' => ''];
    eq($check([]), 'bob.example.net');
    $t->offset += 300_001;
    $t->web['https://bob.example.net/pups/jwks.json']['headers']['location'] = 'http://bob.example.net/pups/keys2';
    eq($check([]), null);
});

test('restricted feeds: at most 60 domains are looked up per minute; known ones and the owner go on', function () {
    [$t] = familySetup();
    $get = fn(string $host, ?string $signer = null) => getAs($t, '/feed/family.json', tokenOf($t, $host, [], true, $signer));
    eq($get('bob.example.net')->status, 200);
    for ($i = 1; $i < 60; $i++)
        eq($get("d$i.example.com", 'mallory.example.com')->status, 401);
    $r = $get('d60.example.com', 'mallory.example.com');
    eq([$r->status, $r->header('retry-after'), $r->header('cache-control')], [429, '60', 'no-store']);
    eq([$get('bob.example.net')->status, $get('alice.pups.test')->status], [200, 200]);
    $t->offset += 60_000;
    eq($get('carol.example.org')->status, 200);
});

test('restricted feeds: stay restricted unless an app says otherwise', function () {
    [$t, $tok] = familySetup();
    $doc = stored($t, '/feed/family.json');
    $put = function (array $doc, string $path = '/feed/family.json') use ($t, $tok) {
        $r = $t->put($path, $tok, json_encode($doc));
        return [$r->status, $r->json()['error'] ?? null];
    };
    $rest = array_diff_key($doc, ['_access' => 1]);
    eq($put($rest), [409, 'access_missing']);
    eq($put(array_diff_key($doc, ['_pups' => 1])), [409, 'access_missing']);
    foreach (['restricted', ['level' => 'secret'], ['level' => 'restricted'], ['level' => 'restricted', 'domains' => ['Not a domain']],
        ['level' => 'restricted', 'domains' => array_map(fn($i) => "d$i.example.com", range(1, 101))]] as $a)
        eq($put(['_access' => $a] + $doc), [400, 'invalid_access'], json_encode($a));
    eq($put(array_diff_key($doc, ['_pups' => 1]), '/feed/plain.json'), [400, 'invalid_access']);
    eq(stored($t, '/feed/family.json'), $doc, 'nothing was stored');
    // A removed member can't read any more, also with a token that is still valid.
    $carol = tokenOf($t, 'carol.example.org');
    eq(getAs($t, '/feed/family.json', $carol)->status, 200);
    eq(changeFeed($t, $tok, access(['bob.example.net']))->status, 200);
    eq([getAs($t, '/feed/family.json', $carol)->status, getAs($t, '/feed/family/feed.000000.json', $carol)->status], [403, 403]);
});

test('restricted feeds: can only be where the tokens are for', function () {
    $t = new T();
    // As without openssl.
    $t->config->identityTokens = false;
    $tok = $t->connect($t->registerClient('app.example'), 'write:/feed.json write:/feed/')['access_token'];
    ok(!isset($t->get('/personal-storage.json')->json()['restricted_feeds']), 'not announced');
    $r = createFeed($t, $tok, '/feed/family.json', access(MEMBERS));
    eq([$r->status, $r->json()['error'], $t->ctx->files->read('/feed/family.json')], [409, 'access_unsupported', null]);
});

test('restricted feeds: are marked in host-meta.json by the server alone', function () {
    [$t, $tok] = familySetup();
    $add = ['action' => 'add', 'rel' => 'https://bigwide.net/ns/feed', 'href' => FAMILY, 'titles' => ['default' => 'Family']];
    $prop = 'https://bigwide.net/ns/access';
    eq($t->hostMeta($tok, $add + ['properties' => [$prop => 'personal']])->status, 403);
    eq($t->hostMeta($tok, $add)->status, 201);
    eq(familyLink($t)['properties'][$prop], 'restricted');
    eq(changeFeed($t, $tok, ['_access' => ['level' => 'public']])->status, 200);
    eq([$t->get('/feed/family.json')->status, $t->get('/feed/family/feed.000000.json')->status, isset(familyLink($t)['properties'][$prop])], [200, 200, false]);
    eq(changeFeed($t, $tok, access(MEMBERS))->status, 200);
    eq([$t->get('/feed/family/feed.000000.json')->status, familyLink($t)['properties'][$prop]], [401, 'restricted']);
});

test('restricted feeds: are no topic of the WebSub hub', function () {
    [$t, $tok] = familySetup();
    eq(createFeed($t, $tok, '/feed/news.json')->status, 201);
    eq([isset(stored($t, '/feed/family.json')['hubs']), isset(stored($t, '/feed/news.json')['hubs'])], [false, true]);
    eq([getAs($t, '/feed/family.json', $tok)->header('link'), $t->get('/feed/news.json')->header('link') !== null], [null, true]);
    eq(hubReq($t, ['hub.topic' => FAMILY, 'hub.callback' => 'https://reader.example/cb'])->status, 400);
});

test('restricted feeds: are listed with their members on the feeds page', function () {
    [$t, $tok] = familySetup();
    createFeed($t, $tok, '/feed/diary.json', access([]));
    createFeed($t, $tok, '/feed/news.json');
    $html = $t->post('/pups/feed-settings', ['password' => PASSWORD, 'show' => '1'])->text;
    contains($html, '<code>' . FAMILY . '</code></a></td><td>Only you and:<ul><li><a href="https://bob.example.net/">bob.example.net</a></li>'
        . '<li><a href="https://carol.example.org/">carol.example.org</a></li></ul></td>');
    contains($html, '/feed/diary.json</code></a></td><td>Only you</td>');
    contains($html, '/feed/news.json</code></a></td><td>Everyone</td>');
});

test('restricted feeds: take comments from members only, and go with everything that belongs to them', function () {
    [$t, $tok] = familySetup();
    $comment = function (string $host) use ($t) {
        $status = $t->get(replyTo($t, $host, FAMILY . '#first'), ['accept' => 'application/json'])->json();
        return [$status['status'], $status['code'] ?? null];
    };
    eq($comment('mallory.example.com'), ['failure', 'restricted']);
    eq($comment('bob.example.net'), ['success', null]);
    // The owner's own comment is published at once.
    eq(postTo($t, $tok, ['id' => 'mine', 'content_html' => '<p>Thanks!</p>', '_source' => ['accounts' => ['socialspec' => '@alice.pups.test'], 'inReplyTo' => FAMILY . '#first']],
        '/feed/family.json')->status, 201);
    eq(webmention($t, COMMENTS, FAMILY . '#mine', FAMILY . '#first')->status, 201);
    processQueue($t->ctx);
    $path = '/feed/family/comments/0.json';
    eq([getAs($t, $path)->status, getAs($t, $path, tokenOf($t, 'mallory.example.com'))->status], [401, 403]);
    $doc = getAs($t, $path, tokenOf($t, 'bob.example.net'))->json();
    eq([count($doc['items']), $doc['_access']], [2, ['level' => 'restricted']]);
    // It never gets into a public feed.
    createFeed($t, $tok, '/feed/news.json', ['_submissions' => submissions()]);
    postTo($t, $tok, ['id' => 'n1', 'content_text' => 'News'], '/feed/news.json');
    postTo($t, $tok, ['id' => 'other', 'content_html' => '<p>Private.</p>', '_source' => ['accounts' => ['socialspec' => '@alice.pups.test'], 'inReplyTo' => ORIGIN . '/feed/news.json#n1']],
        '/feed/family.json');
    webmention($t, COMMENTS, FAMILY . '#other', ORIGIN . '/feed/news.json#n1');
    processQueue($t->ctx);
    eq($t->ctx->files->read('/feed/news/comments/0.json'), null);

    $t->put('/feed/family/media/x9.json', $tok, '{}');
    eq($t->req('DELETE', '/feed/family.json', ['authorization' => "Bearer $tok"])->status, 204);
    foreach (['/feed/family.json', '/feed/family/feed.000000.json', $path] as $p)
        eq([$t->ctx->files->read($p), $t->get($p)->status], [null, 404], $p);
    eq($t->get('/feed/family/media/x9.json')->status, 200, 'media stay');
});

test('restricted feeds: publish the comments of members at once, unless the feed asks for approval', function () {
    [$t, $tok] = familySetup();
    $calls = moderator($t, ['safe' => 0.1]);
    eq(saveModeration($t, ['moderation_enabled' => '1', 'moderation_notify' => '1', 'moderation_key' => 'sk-1'])->status, 200);
    $status = fn(string $url) => $t->get($url, ['accept' => 'application/json'])->json();
    $s = $status(replyTo($t, 'bob.example.net', FAMILY . '#first'));
    eq([$s['status'], count($calls)], ['success', 0], 'published, and never rated');
    $item = inbox($t)['items'][0];
    eq([$item['_inbox']['type'], array_column($item['_actions']['actions'], 'template')], ['reply', ['reject', 'dismiss']]);
    contains($item['content_html'], 'Published at once, as a comment by a member of the feed.');
    eq(inboxAction($t, $item['id'], 'reject')->status, 200);
    eq($t->ctx->files->read('/feed/family/comments/0.json'), null, 'no comments left');
    // Without the notifications, it doesn't get into the inbox.
    saveModeration($t, []);
    eq($status(replyTo($t, 'carol.example.org', FAMILY . '#first'))['status'], 'success');
    eq(inboxIds($t), []);

    eq(changeFeed($t, $tok, ['_access' => ['level' => 'restricted', 'domains' => MEMBERS, 'autoApprove' => 'no']])->status, 400);
    eq(changeFeed($t, $tok, ['_access' => ['level' => 'restricted', 'domains' => MEMBERS, 'autoApprove' => false]])->status, 200);
    eq($status(replyTo($t, 'bob.example.net', FAMILY . '#first', 'r-2'))['status'], 'pending');
    // A public feed never does it, whatever _access says.
    eq(changeFeed($t, $tok, ['_access' => ['level' => 'public', 'autoApprove' => true]])->status, 200);
    eq($status(replyTo($t, 'mallory.example.com', FAMILY . '#first', 'r-3'))['status'], 'pending');
});

/** An existing public feed with two archives and a comment feed. */
function publicFamily(array $change = []): array
{
    [$t, $tok] = familySetup();
    eq(changeFeed($t, $tok, ['_access' => ['level' => 'public']])->status, 200);
    for ($i = 0; $i < 25; $i++)
        postTo($t, $tok, ['id' => "p$i", 'content_text' => 'Hi'], '/feed/family.json');
    $t->ctx->files->write('/feed/family/comments/0.json', json_encode(['version' => 'https://jsonfeed.org/version/1.1', 'title' => 'Comments', 'items' => []] + $change));
    $t->ctx->files->write('/feed/family/comments/0/c1.json', json_encode(['version' => 'https://jsonfeed.org/version/1.1', 'title' => 'Replies', 'items' => []]));
    return [$t, $tok];
}

const PARTS = ['/feed/family/feed.000000.json', '/feed/family/feed.000001.json', '/feed/family/comments/0.json', '/feed/family/comments/0/c1.json'];

test('restricted feeds: the archives and comment feeds of an existing feed are marked, and opened again', function () {
    [$t, $tok] = publicFamily();
    $marks = fn() => array_map(fn($p) => stored($t, $p)['_access'] ?? null, PARTS);
    eq($marks(), [null, null, null, null]);
    eq(changeFeed($t, $tok, access(MEMBERS))->status, 200);
    eq($marks(), array_fill(0, 4, ['level' => 'restricted']));
    eq(changeFeed($t, $tok, ['_access' => ['level' => 'public']])->status, 200);
    eq($marks(), [null, null, null, null]);
});

test('restricted feeds: stay closed without their feed file', function () {
    [$t, $tok] = publicFamily();
    changeFeed($t, $tok, access(MEMBERS));
    $doc = stored($t, '/feed/family.json');
    $statuses = fn(string $p) => array_map(fn($x) => getAs($t, $p, $x)->status, [null, tokenOf($t, 'bob.example.net'), tokenOf($t, 'alice.pups.test'), $tok]);
    foreach ([null, '{"items": [', '[]'] as $broken) {
        $broken === null ? $t->ctx->files->delete('/feed/family.json') : $t->ctx->files->write('/feed/family.json', $broken);
        foreach (PARTS as $p)
            eq($statuses($p), [401, 403, 200, 200], "$p, " . json_encode($broken));
        foreach ([['_access' => 1], ['_access' => 1, '_pups' => 1]] as $without) {
            $r = $t->put('/feed/family.json', $tok, json_encode(array_diff_key($doc, $without)));
            eq([$r->status, $r->json()['error']], [409, 'access_missing']);
        }
    }
    $t->ctx->files->delete('/feed/family.json');
    eq($t->put('/feed/family.json', $tok, json_encode(['_access' => ['level' => 'public'], 'items' => []] + $doc))->status, 201);
    eq(getAs($t, PARTS[0])->status, 200);
});

test('restricted feeds: are refused while they link to archives the server did not make', function () {
    $t = new T();
    $tok = $t->connect($t->registerClient('app.example'), 'write:/feed.json write:/feed/')['access_token'];
    $t->put('/feed/old/2024.json', $tok, '{"version":"https://jsonfeed.org/version/1.1","title":"Old","items":[]}');
    $old = ORIGIN . '/feed/old/2024.json';
    // The feed was an ordinary file with an archive before the server kept it.
    $t->put('/feed/family.json', $tok, json_encode(['version' => 'https://jsonfeed.org/version/1.1', 'title' => 'Family', 'next_url' => $old, 'items' => [['id' => 'a', 'content_text' => 'A']]]));
    eq(changeFeed($t, $tok, ['_pups' => ['pupsControlled' => true]])->status, 200);
    $r = changeFeed($t, $tok, access(MEMBERS));
    eq([$r->status, $r->json()['error']], [409, 'access_unsupported']);
    contains($r->text, '2024.json');
    $r = createFeed($t, $tok, '/feed/new.json', access(MEMBERS) + ['next_url' => $old]);
    eq([$r->status, $t->ctx->files->read('/feed/new.json')], [409, null]);
    $t->req('DELETE', '/feed/old/2024.json', ['authorization' => "Bearer $tok"]);
    eq(changeFeed($t, $tok, access(MEMBERS))->status, 200);
    eq(createFeed($t, $tok, '/feed/other.json', access(MEMBERS) + ['next_url' => 'https://elsewhere.example/2024.json'])->status, 201, 'another host');
});
