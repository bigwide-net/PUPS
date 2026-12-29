<?php
// Encrypted submissions: the JWE, what a wrong or missing key does, and what the server keeps to itself.

namespace Pups\Test;

use Pups\FetchError;
use Pups\Log;
use function Pups\b64url;
use function Pups\decryptedBody;
use function Pups\fromB64url;
use function Pups\processQueue;

const SECRET_FEED = 'https://bob.example.net/enc/x.json';

/** Encrypts `text` as Encrypted Submissions says, with a header that `header` changes. */
function encryptFeed(string $text, string $key, array $header = [], int $tagLength = 16): string
{
    $protected = b64url(json_encode($header + ['alg' => 'dir', 'enc' => 'A256GCM', 'cty' => 'application/feed+json']));
    $ciphertext = openssl_encrypt($text, 'aes-256-gcm', fromB64url($key), OPENSSL_RAW_DATA, $iv = random_bytes(12), $tag, $protected, $tagLength);
    return json_encode(['protected' => $protected, 'iv' => b64url($iv), 'ciphertext' => b64url($ciphertext), 'tag' => b64url($tag)]);
}

/** Bob's comment feed, encrypted with a new key and served. Returns the key. */
function serveSecret(T $t, array $items, string $padding = '    '): string
{
    $key = b64url(random_bytes(32));
    $t->web[SECRET_FEED] = ['status' => 200, 'headers' => ['content-type' => 'application/json'], 'body' => encryptFeed(jsonFeedDoc($items) . $padding, $key)];
    return $key;
}

function secretItem(string $html, string $target = FAMILY . '#first'): array
{
    return ['id' => 'c-1', 'authors' => [['name' => 'Bob']], 'content_html' => $html, '_source' => ['accounts' => ['socialspec' => '@bob.example.net'], 'inReplyTo' => $target]];
}

/** Sends the webmention with a key, or without one, and returns the status after the queue was worked through. */
function sendSecret(T $t, ?string $key, string $target = FAMILY . '#first', string $source = SECRET_FEED): array
{
    $res = $t->post(COMMENTS, ['source' => "$source#c-1", 'target' => $target] + ($key === null ? [] : ['source_key' => $key]));
    eq($res->status, 201, $res->text);
    processQueue($t->ctx);
    return $t->get(substr($res->header('location'), strlen(ORIGIN)))->json();
}

function failureOf(string $body, ?string $key): ?string
{
    try {
        decryptedBody(SECRET_FEED, $body, $key);
        return null;
    } catch (FetchError $e) {
        return $e->failure;
    }
}

test('encrypted submissions: the test vector of Encrypted Submissions, and everything that isn\'t valid', function () {
    $key = 'AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8';
    $jwe = json_decode('{"protected":"eyJhbGciOiJkaXIiLCJlbmMiOiJBMjU2R0NNIiwiY3R5IjoiYXBwbGljYXRpb24vZmVlZCtqc29uIn0","iv":"ICEiIyQlJicoKSor",'
        . '"ciphertext":"qRjQFR7rc2F0XnjsqWyAiaNzw7Pt8wyACpMJdmflLG5a-IB2_UxatDvMQKN6JT28i16A67gGDyKhDxJ4IsYo8fpPuW775Mes0BHLTt9_A0O2ugImm9nlcaE7p0RuQ-q5eiAMbOq0AWJEvogl_IWiZgLy6mCrpY1kPqBif5n-1kce3l_2T5pzwl-gjR5nUjLDr6tGRb_99OlfZZJJ77a14r-UUUawilnmktinn9YHKonWzuH5aePvHUvgzoTGGvOKw4NWNlSm5H91PZWez_OL7O0F1T7m_zO_IZ8pfGd0ay0cNE6rvU9f3HNE-7HJ1rAx6l-SqRMqJROeHyFVK1RY1g",'
        . '"tag":"u_LI2yVi64Vq3pq9xne1vg"}', true);
    $text = decryptedBody(SECRET_FEED, json_encode($jwe), $key);
    eq([strlen($text), json_decode($text, true)['items'][0]['content_text']], [256, '👍']);
    foreach (['iv', 'ciphertext', 'tag'] as $k)
        eq(failureOf(json_encode([$k => 'B' . substr($jwe[$k], 1)] + $jwe), $key), 'decryption-failed', $k);
    eq(failureOf(json_encode(['tag' => b64url(substr(fromB64url($jwe['tag']), 0, 4))] + $jwe), $key), 'decryption-failed', 'a tag cut to 4 bytes');
    eq(failureOf(encryptFeed('{}', $key, [], 12), $key), 'decryption-failed', 'a tag made with 12 bytes');
    eq(failureOf(json_encode($jwe), b64url(random_bytes(32))), 'decryption-failed', 'another key');
    eq(failureOf(json_encode($jwe), null), 'source-key-missing');
    eq(failureOf(jsonFeedDoc([]), $key), 'decryption-failed', 'not encrypted');
    eq(failureOf(jsonFeedDoc([]), null), null);
    foreach ([['zip' => 'DEF'], ['crit' => ['exp']], ['alg' => 'A256KW'], ['enc' => 'A128GCM']] as $header)
        eq(failureOf(encryptFeed('{}', $key, $header), $key), 'encryption-unsupported', json_encode($header));
    foreach (['recipients' => [], 'encrypted_key' => 'x', 'header' => ['a' => 1], 'unprotected' => ['a' => 1]] as $k => $v)
        eq(failureOf(json_encode($jwe + [$k => $v]), $key), 'encryption-unsupported', $k);
});

test('encrypted submissions: feeds that take comments here say so, whatever an app writes, also those from before', function () {
    [$t, $tok] = familySetup();
    $encryption = fn(string $path = '/feed/family.json') => stored($t, $path)['_submissions']['encryption'] ?? null;
    eq($encryption(), ['A256GCM']);
    changeFeed($t, $tok, ['_submissions' => ['encryption' => ['ROT13']] + submissions()]);
    eq($encryption(), ['A256GCM']);
    createFeed($t, $tok, '/feed/other.json', ['_submissions' => ['url' => 'https://rm.example.org/c', 'encryption' => ['X']]]);
    eq($encryption('/feed/other.json'), ['X'], 'another receiver\'s');
    // A feed file from an older version, on the first request after the update.
    $old = stored($t, '/feed/family.json');
    unset($old['_submissions']['encryption']);
    $t->ctx->files->write('/feed/family.json', json_encode($old));
    unlink("$t->dataDir/encryption.json");
    $t->get('/');
    eq($encryption(), ['A256GCM']);
});

test('encrypted submissions: a member\'s comment, its edit and its deletion; nothing links to its source', function () {
    [$t, $tok] = familySetup();
    changeFeed($t, $tok, ['_submissions' => submissions(['allowEdit' => true, 'allowDelete' => true])]);
    $items = fn() => stored($t, '/feed/family/comments/0.json')['items'];
    eq(sendSecret($t, serveSecret($t, [secretItem('<p>Our secret</p>')]))['status'], 'success');
    eq([$items()[0]['content_html'], $items()[0]['_source']['accounts']['socialspec']], ['<p>Our secret</p>', '@bob.example.net']);
    ok(!str_contains(json_encode($items(), JSON_UNESCAPED_SLASHES), SECRET_FEED), 'the source isn\'t published');
    $item = inbox($t)['items'][0];
    eq([$item['_inbox']['source'], $item['_actions']['actions'][0]['url'] ?? null], [SECRET_FEED . '#c-1', null]);
    notContains($item['content_html'], SECRET_FEED);

    // Anybody can send a webmention without the key or with a wrong one: it changes nothing.
    eq(sendSecret($t, null)['code'], 'source-key-missing');
    eq(sendSecret($t, b64url(random_bytes(32)))['code'], 'decryption-failed');
    eq($items()[0]['content_html'], '<p>Our secret</p>');

    $old = $items()[0]['date_published'];
    eq(sendSecret($t, serveSecret($t, [secretItem('<p>Our new secret</p>')]))['status'], 'success');
    eq([count($items()), $items()[0]['content_html'], $items()[0]['date_published']], [1, '<p>Our new secret</p>', $old]);
    eq(sendSecret($t, serveSecret($t, []))['status'], 'deleted');
    eq($t->ctx->files->read('/feed/family/comments/0.json'), null, 'no comments left');
});

test('encrypted submissions: only for the target they name, from members, one item per file', function () {
    [$t] = familySetup();
    eq(sendSecret($t, serveSecret($t, [secretItem('<p>Hi there</p>', FAMILY . '#other')]))['code'], 'in-reply-to-mismatch');
    eq(sendSecret($t, serveSecret($t, [secretItem('<p>Hi there</p>'), ['id' => 'c-2'] + secretItem('<p>Two</p>')]))['code'], 'ambiguous-source');
    $key = serveSecret($t, [secretItem('<p>Hi there</p>')]);
    $t->web['https://mallory.example.com/x.json'] = $t->web[SECRET_FEED];
    eq(sendSecret($t, $key, source: 'https://mallory.example.com/x.json')['code'], 'restricted');
    foreach (['short', $key . '=', substr($key, 0, 42), '+' . substr($key, 1), ''] as $bad)
        eq($t->post(COMMENTS, ['source' => SECRET_FEED . '#c-1', 'target' => FAMILY . '#first', 'source_key' => $bad])->status, 400, $bad);
    eq($t->post(COMMENTS, ['source' => SECRET_FEED . '#c-1', 'target' => FAMILY . '#first', 'source_key' => [$key, $key]])->status, 400, 'twice');
    $res = $t->req('POST', '/pups/comments', ['content-type' => 'application/json'], json_encode(['source' => SECRET_FEED . '#c-1', 'target' => FAMILY . '#first', 'source_key' => $key]));
    processQueue($t->ctx);
    eq($t->get(substr($res->header('location'), strlen(ORIGIN)))->json()['status'], 'success', 'as JSON');
});

test('encrypted submissions: a webmention with a wrong key doesn\'t replace the one that waits, and the key stays secret', function () {
    [$t] = familySetup();
    $key = serveSecret($t, [secretItem('<p>Nobody knows</p>')]);
    foreach ([$key, null, b64url(random_bytes(32))] as $k)
        eq($t->post(COMMENTS, ['source' => SECRET_FEED . '#c-1', 'target' => FAMILY . '#first'] + ($k === null ? [] : ['source_key' => $k]))->status, 201);
    $jobs = glob("$t->dataDir/mentions/queue/*.json");
    eq(count($jobs), 3);
    foreach ($jobs as $f)
        if (str_contains(file_get_contents($f), $key))
            eq(fileperms($f) & 0777, 0600);
    processQueue($t->ctx);
    eq(stored($t, '/feed/family/comments/0.json')['items'][0]['content_html'], '<p>Nobody knows</p>');
    $log = implode("\n", Log::$lines);
    notContains($log, $key);
    notContains($log, 'Nobody knows');
    eq(glob("$t->dataDir/mentions/queue/*.json"), []);

    // The status page quotes nothing.
    $s = sendSecret($t, serveSecret($t, [secretItem('<p><a href="javascript:mysecret">x</a> <mysecret>y</mysecret></p>')]));
    eq($s['status'], 'failure');
    notContains(json_encode($s), 'mysecret');
    // A job that keeps crashing is dropped, and logged without its key.
    $key = serveSecret($t, [secretItem('<p>Hi there</p>')]);
    $t->post(COMMENTS, ['source' => SECRET_FEED . '#c-1', 'target' => FAMILY . '#first', 'source_key' => $key]);
    $f = glob("$t->dataDir/mentions/queue/*.json")[0];
    file_put_contents($f, json_encode(['attempts' => 3] + json_decode(file_get_contents($f), true)));
    processQueue($t->ctx);
    contains(implode("\n", Log::$lines), 'mention.dropped');
    notContains(implode("\n", Log::$lines), $key);
});

test('encrypted submissions: are rated by the model only if the owner allows it', function () {
    [$t, $tok] = familySetup();
    changeFeed($t, $tok, ['_access' => ['level' => 'restricted', 'domains' => MEMBERS, 'autoApprove' => false]]);
    $calls = moderator($t, ['safe' => 0.99]);
    saveModeration($t, ['moderation_enabled' => '1', 'moderation_key' => 'sk-1']);
    $send = fn() => sendSecret($t, serveSecret($t, [secretItem('<p>Hi there</p>')]))['status'];
    eq([$send(), count($calls)], ['pending', 0]);
    $page = saveModeration($t, ['moderation_enabled' => '1', 'moderation_encrypted' => '1']);
    contains($page->text, 'name="moderation_encrypted" value="1" checked');
    ok(inboxAction($t, inboxIds($t)[0], 'dismiss')->status === 200, 'dismissed');
    eq([$send(), count($calls)], ['success', 1]);
});
