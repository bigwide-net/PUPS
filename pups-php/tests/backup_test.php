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

test('backup: no app can move the profile', function () {
    $t = new T();
    $tok = $t->connect($t->registerClient('mover.example'), 'write:/appdata/mover.example/ write:/.well-known/about.md')['access_token'];
    foreach ([\Pups\BACKUP_REL, \Pups\FORMER_PROFILE_REL] as $rel)
        eq($t->hostMeta($tok, ['action' => 'add', 'rel' => $rel, 'href' => ORIGIN . '/appdata/mover.example/b.json'])->json()['error'], 'rel_not_allowed');
    $r = $t->hostMeta($tok, ['action' => 'set-property', 'property' => \Pups\REDIRECT_PROFILE_PROP, 'value' => 'https://evil.example/']);
    eq([$r->status, $r->json()['error']], [403, 'property_not_allowed']);
});
