<?php
// Character sets and lengths of input: paths, form and query fields, items from apps, comments; unit and request tests.

namespace Pups\Test;

use function Pups\accountHost;
use function Pups\cleanText;
use function Pups\commentContent;
use function Pups\isFreeText;
use function Pups\isId;
use function Pups\isSingleLine;

test('validation: single-line, multi-line and id values', function () {
    eq([isSingleLine('a b', 3), isSingleLine("a\nb", 3), isSingleLine('abcd', 3), isSingleLine(3, 3), isSingleLine("a\xffb", 9)], [true, false, false, false, false]);
    eq([isFreeText("a\n\tb", 9), isFreeText('a' . ch(0x202e) . 'b', 9), isFreeText("a\x1bb", 9), isFreeText(ch(0xfdd0), 9)], [true, false, false, false]);
    eq(cleanText("a\n" . ch(0x202e) . "b\x00c"), "a\nbc");
    eq([isId('m-a1_b.c:d'), isId('a/b'), isId(''), isId(str_repeat('x', 65))], [true, false, false, false]);
});

test('validation: paths in NFC only, without look-alikes of dots and slashes, device names or long names', function () {
    $t = new T();
    $tok = $t->connect($t->registerClient('app.example'), 'write:/appdata/app.example/')['access_token'];
    foreach (['/appdata/app.example/cafe%CC%81.json', '/appdata/app.example/%EF%BC%8E%EF%BC%8E/x.json', '/appdata/app.example/a%EF%BC%8Fb.json',
        '/appdata/app.example/x%E2%80%A4json', '/appdata/app.example/CON.json', '/appdata/app.example/nul', '/appdata/app.example/Lpt1.txt',
        '/appdata/app.example/' . str_repeat('x', 256) . '.json'] as $p)
        eq([$p, $t->put($p, $tok, '{}')->status], [$p, 400]);
    foreach (['/appdata/app.example/caf%C3%A9.json', '/appdata/app.example/console.json'] as $p)
        eq([$p, $t->put($p, $tok, '{}')->status], [$p, 201]);
    foreach (['/appdata/app.example/a.var', '/appdata/app.example/a.phtm', '/appdata/app.example/a.fcgi'] as $p)
        eq([$p, $t->put($p, $tok, '{}')->status], [$p, 415]);
});

test('validation: a name that exists in other upper and lower case is refused', function () {
    $t = new T();
    $tok = $t->connect($t->registerClient('app.example'), 'write:/appdata/app.example/')['access_token'];
    eq($t->put('/appdata/app.example/Notes.json', $tok, '{}')->status, 201);
    $res = $t->put('/appdata/app.example/notes.json', $tok, '{}');
    eq([$res->status, $res->json()['error']], [409, 'conflict']);
    eq($t->put('/appdata/app.example/Dir/a.json', $tok, '{}')->status, 201);
    eq($t->put('/appdata/app.example/dir/b.json', $tok, '{}')->status, 409, 'a folder in other case');
    eq($t->put('/appdata/app.example/Notes.json', $tok, '{"v":2}')->status, 200, 'the name as it is');
});

test('validation: form and query fields are single lines, URLs and tokens without spaces, state printable ASCII', function () {
    $t = new T();
    $c = $t->registerClient('chars.example');
    foreach (['a' . "\n" . 'b', 'caf' . ch(0xe9)] as $state) {
        $res = $t->get('/oauth/authorize?' . http_build_query(['client_id' => $c['clientId'], 'redirect_uri' => $c['redirectUri'], 'response_type' => 'code',
            'scope' => 'identify', 'state' => $state, 'code_challenge' => str_repeat('a', 43), 'code_challenge_method' => 'S256']));
        eq([json_encode($state), $res->status], [json_encode($state), 400]);
        contains($res->text, 'not allowed');
    }
    $res = $t->post('/oauth/token', ['grant_type' => 'refresh_token', 'client_id' => $c['clientId'], 'refresh_token' => 'a b']);
    eq([$res->status, $res->json()['message'] ?? $res->json()['error_description'] ?? null], [400, 'refresh_token has characters that are not allowed']);
});

test('validation: items from apps have clean ids, single-line fields within limits, URLs, dates, authors and tags', function () {
    [$t, $tok] = feedApp();
    createFeed($t, $tok);
    foreach ([
        ['id' => 'a' . ch(0x202e) . 'b', 'content_text' => 'x'], ['id' => "a\nb", 'content_text' => 'x'],
        ['title' => "Two\nlines", 'content_text' => 'x'], ['title' => str_repeat('t', 501), 'content_text' => 'x'], ['content_text' => "Nul\x00"],
        ['content_html' => "<p>\x1b[31m</p>"], ['url' => 'https://a.example/ x', 'content_text' => 'x'], ['date_published' => 'not a date', 'content_text' => 'x'],
        ['authors' => [['name' => "A\nB"]], 'content_text' => 'x'], ['authors' => 'Alice', 'content_text' => 'x'], ['tags' => ['a', 7], 'content_text' => 'x'],
    ] as $item)
        eq([json_encode($item), postTo($t, $tok, $item)->status], [json_encode($item), 400]);
    eq(postTo($t, $tok, ['id' => 'rtl', 'title' => 'Hebrew', 'content_text' => 'שלום' . ch(0x200f) . "\n\tworld", 'date_published' => '2026-12-01T10:00:00Z'])->status, 201);
});

test('validation: comment Markdown is kept without control and invisible characters, as the HTML', function () {
    $r = commentContent(['markdown' => " ok \x1b[31m " . ch(0x202e) . "evil\x00 **x**\n\nnext" . ch(0x200b) . ' ', 'html' => null, 'text' => null],
        ['minLength' => 2, 'maxLength' => 2000, 'allowStyle' => true]);
    eq([$r['markdown'], $r['length']], ["ok [31m evil **x**\n\nnext", 19]);
});

test('validation: accounts are strict host names', function () {
    eq(accountHost('@alice.example'), 'alice.example');
    eq(accountHost('@Bücher.example'), 'xn--bcher-kva.example');
    foreach (['@a"><img src=x>', '@a$b.example', '@' . str_repeat('a', 300) . '.example', '@-a.example'] as $a)
        eq([$a, accountHost($a)], [$a, null]);
});
