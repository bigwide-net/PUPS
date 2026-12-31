<?php

namespace Pups\Test;

// /pups/backup-settings: the backup links in host-meta.json (Site Profiles "Backup files").

const BACKUP = 'https://alice.github.io/backup.json';

function saveBackup(T $t, array $fields, string $password = PASSWORD): object
{
    return $t->post('/pups/backup-settings', ['password' => $password] + $fields);
}

function metaLinks(T $t): array
{
    return $t->get('/.well-known/host-meta.json')->json()['links'];
}

test('backup: the page adds and removes links to backup files, with the owner\'s confirmation', function () {
    $t = new T();
    $before = metaLinks($t);
    contains($t->get('/pups/backup-settings')->text, '<a href="/pups/backup-settings" aria-current="page">Backup</a>');
    contains($t->get('/pups/', [])->text, '/pups/backup-settings');
    eq(saveBackup($t, ['add_backup' => '1', 'backup_url' => BACKUP], 'wrong password!')->status, 401);
    eq(metaLinks($t), $before);

    $page = saveBackup($t, ['add_backup' => '1', 'backup_url' => ' ' . BACKUP . ' ']);
    contains($page->text, 'name="remove_backup" value="' . BACKUP . '"');
    contains($page->text, '&quot;subject&quot;: &quot;' . ORIGIN . '/&quot;');
    saveBackup($t, ['add_backup' => '1', 'backup_url' => BACKUP]);
    eq(metaLinks($t), [...$before, ['rel' => \Pups\BACKUP_REL, 'type' => 'application/json', 'href' => BACKUP]]);

    eq(saveBackup($t, ['remove_backup' => BACKUP])->status, 200);
    eq(metaLinks($t), $before);
});

test('backup: refuses addresses that can\'t be a backup, and more than 10', function () {
    $t = new T();
    foreach (['', 'backup.json', 'http://alice.github.io/b.json', 'https://me:pw@alice.github.io/b.json', BACKUP . '#x', ORIGIN . '/b.json', 'https://sub.alice.pups.test/b.json'] as $url) {
        $r = saveBackup($t, ['add_backup' => '1', 'backup_url' => $url]);
        eq($r->status, 400, $url);
        contains($r->text, 'role="alert"');
    }
    for ($i = 0; $i < 10; $i++)
        eq(saveBackup($t, ['add_backup' => '1', 'backup_url' => "https://b$i.example/backup.json"])->status, 200);
    eq(saveBackup($t, ['add_backup' => '1', 'backup_url' => 'https://b10.example/backup.json'])->status, 400);
    eq(count(array_filter(metaLinks($t), fn($l) => $l['rel'] === \Pups\BACKUP_REL)), 10);
});

test('backup: redirects the profile to a new domain, and stops that', function () {
    $t = new T();
    $redirect = fn() => $t->get('/.well-known/host-meta.json')->json()['properties'][\Pups\REDIRECT_PROFILE_PROP] ?? null;
    eq(saveBackup($t, ['set_redirect' => '1', 'redirect_domain' => 'new.example'], 'wrong password!')->status, 401);
    eq($redirect(), null);
    contains(saveBackup($t, ['set_redirect' => '1', 'redirect_domain' => ' New.example '])->text, 'This profile redirects to <strong>new.example</strong>');
    eq($redirect(), 'https://new.example/');
    // It would be a circle.
    $r = saveBackup($t, ['add_former' => '1', 'former_domain' => 'new.example']);
    eq($r->status, 400);
    contains($r->text, 'Stop the redirect first');
    eq(saveBackup($t, ['remove_redirect' => '1'])->status, 200);
    eq($redirect(), null);
});

test('backup: adds and removes former domains', function () {
    $t = new T();
    $before = metaLinks($t);
    contains(saveBackup($t, ['add_former' => '1', 'former_domain' => 'https://old.example/'])->text, 'name="remove_former" value="https://old.example/"');
    saveBackup($t, ['add_former' => '1', 'former_domain' => '@old.example']);
    eq(metaLinks($t), [...$before, ['rel' => \Pups\FORMER_PROFILE_REL, 'href' => 'https://old.example/']]);
    eq(saveBackup($t, ['remove_former' => 'https://old.example/'])->status, 200);
    eq(metaLinks($t), $before);
});

test('backup: refuses what isn\'t another domain, and shows it again', function () {
    $t = new T();
    $own = substr(ORIGIN, strlen('https://'));
    foreach (['', 'example', '192.0.2.1', 'https://new.example/me', 'new.example:8443', 'me@new.example', $own, "https://www.$own/"] as $domain)
        foreach (['add_former' => 'former_domain', 'set_redirect' => 'redirect_domain'] as $button => $field) {
            $r = saveBackup($t, [$button => '1', $field => $domain]);
            eq($r->status, 400, $domain);
            contains($r->text, "name=\"$field\" value=\"$domain\"");
        }
});

test('backup: adds and removes former addresses of feeds, which apps can\'t change', function () {
    $t = new T();
    $feed = ORIGIN . '/feed.json';
    $old = 'https://old.example/feed.json';
    contains(saveBackup($t, ['show' => '1'])->text, 'lists no feeds yet');
    $tok = $t->connect($t->registerClient('writer.example'), 'write:/feed.json')['access_token'];
    $register = fn(array $body = []) => $t->hostMeta($tok, ['action' => 'add', 'rel' => \Pups\FEED_REL, 'href' => $feed] + $body)->status;
    $link = fn() => current(array_filter(metaLinks($t), fn($l) => $l['href'] === $feed));
    $add = fn(string $url, ?string $to = null) => saveBackup($t, ['add_replaced' => '1', 'replacing_feed' => $to ?? $feed, 'replaced_url' => $url]);
    eq($register(), 201);
    $before = $link();

    eq(saveBackup($t, ['add_replaced' => '1', 'replacing_feed' => $feed, 'replaced_url' => $old], 'wrong password!')->status, 401);
    contains($add(" $old ")->text, "name=\"remove_replaced\" value=\"$feed $old\"");
    $add($old);
    $add('http://old.example/rss?a=1');
    eq($link()['properties'][\Pups\REPLACES_PROP], "$old http://old.example/rss?a=1");

    // The app registers its feed again: the owner's entry stays.
    eq($register(['titles' => ['default' => 'Blog']]), 201);
    eq([$link()['titles']['default'], $link()['properties'][\Pups\REPLACES_PROP]], ['Blog', "$old http://old.example/rss?a=1"]);
    eq($register(['properties' => [\Pups\REPLACES_PROP => 'https://evil.example/']]), 403);

    foreach (['', 'feed.json', 'old.example/feed.json', 'ftp://old.example/x', 'https://me:pw@old.example/x', "$old#x", ORIGIN . '/old.json'] as $url) {
        $r = $add($url);
        eq($r->status, 400, $url);
        contains($r->text, "name=\"replaced_url\" value=\"$url\"");
    }
    eq($add($old, ORIGIN . '/feed/other.json')->status, 400);

    foreach ([$old, 'http://old.example/rss?a=1'] as $url)
        eq(saveBackup($t, ['remove_replaced' => "$feed $url"])->status, 200);
    eq($link()['properties'], $before['properties']);
});

test('backup: no app can move the profile', function () {
    $t = new T();
    $tok = $t->connect($t->registerClient('mover.example'), 'write:/appdata/mover.example/ write:/.well-known/about.md')['access_token'];
    foreach ([\Pups\BACKUP_REL, \Pups\FORMER_PROFILE_REL] as $rel)
        eq($t->hostMeta($tok, ['action' => 'add', 'rel' => $rel, 'href' => ORIGIN . '/appdata/mover.example/b.json'])->json()['error'], 'rel_not_allowed');
    $r = $t->hostMeta($tok, ['action' => 'set-property', 'property' => \Pups\REDIRECT_PROFILE_PROP, 'value' => 'https://evil.example/']);
    eq([$r->status, $r->json()['error']], [403, 'property_not_allowed']);
});
