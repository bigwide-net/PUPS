<?php

namespace Pups;

/**
 * /pups/backup-settings: the backup files of the domain (Site Profiles "Moving to another domain"). A backup file is on
 * another host and says where the profile is; readers remember its address, and find the owner's new domain through it
 * if this one is ever lost. The page keeps the links to the files in host-meta.json, and makes their content. The same
 * as pups-ui's backup.ts.
 */

const BACKUP_REL = 'https://bigwide.net/ns/backup';
const PRIMARY_REL = 'https://bigwide.net/ns/primary';
const FORMER_PROFILE_REL = 'https://bigwide.net/ns/former-profile';
const REDIRECT_PROFILE_PROP = 'https://bigwide.net/ns/redirect-profile';
const REPLACES_PROP = 'https://bigwide.net/ns/replaces';
const MAX_BACKUPS = 10;

/** The addresses of the backup files in host-meta.json. */
function backupUrls(object $doc): array
{
    $links = array_filter($doc->links ?? [], fn($l) => is_object($l) && ($l->rel ?? null) === BACKUP_REL && is_string($l->href ?? null));
    return array_values(array_map(fn($l) => $l->href, $links));
}

/** The address of a backup file as the owner entered it: ['url'], in canonical form, or ['error'], why it can't be one. */
function backupUrl(string $input, string $ownerHost): array
{
    try {
        $url = canonicalHref(trim($input));
    } catch (HttpError) {
        return ['error' => 'Enter the full address of the backup file, such as https://example.github.io/backup.json.'];
    }
    if (!str_starts_with($url, 'https://') || str_contains($url, '#'))
        return ['error' => 'The address must start with https:// and have no user name, password or #.'];
    $own = preg_replace('/:\d+$/D', '', $ownerHost);
    $host = rtrim((string) parse_url($url, PHP_URL_HOST), '.');
    if ($host === $own || str_ends_with($host, ".$own"))
        return ['error' => "The backup file must be on another domain: on $own, it would be lost together with your domain."];
    return ['url' => $url];
}

/** A backup file that says that nothing has happened; owner.js makes the other ones. */
function backupFile(string $host): string
{
    return str_replace('    ', '  ', json_encode(['subject' => "https://$host/", 'links' => [['rel' => PRIMARY_REL, 'href' => "https://$host/"]]],
        JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES));
}

function backupEndpoint(Request $req, Ctx $ctx): Response
{
    $c = $ctx->config;
    return htmlErrors($c, function () use ($req, $ctx, $c) {
        $form = $req->isForm() ? $req->form() : [];
        $change = isset($form['add_backup']) || isset($form['remove_backup']);
        $input = field($form, 'backup_url', 4096) ?? '';
        $g = guardOwner($req, $ctx, 'Backup', 'Confirm that you are the owner of <strong>' . h($c->host) . '</strong> to change the backup of your domain.',
            '/pups/backup-settings', $change ? 'change backup' : 'view backup page', fn($err) => backupPage($ctx, null, $err, $input));
        if ($g instanceof Response)
            return $g;
        if (!$change)
            return backupPage($ctx);
        $remove = field($form, 'remove_backup', 4096);
        if ($remove !== null) {
            modifyHostMeta($ctx, function (object $doc) use ($remove) {
                $before = count($doc->links ?? []);
                $doc->links = array_values(array_filter($doc->links ?? [],
                    fn($l) => !(is_object($l) && ($l->rel ?? null) === BACKUP_REL && ($l->href ?? null) === $remove)));
                return count($doc->links) !== $before;
            }, false);
            return backupPage($ctx, "$remove is no longer a backup of your domain.");
        }
        $backup = backupUrl($input, $c->host);
        if (isset($backup['error']))
            return backupPage($ctx, null, $backup['error'], $input);
        $full = false;
        modifyHostMeta($ctx, function (object $doc) use ($backup, &$full) {
            $urls = backupUrls($doc);
            $full = count($urls) >= MAX_BACKUPS;
            if ($full || in_array($backup['url'], $urls, true))
                return false;
            $doc->links = [...$doc->links ?? [], (object) ['rel' => BACKUP_REL, 'type' => 'application/json', 'href' => $backup['url']]];
            return true;
        });
        return $full ? backupPage($ctx, null, 'At most ' . MAX_BACKUPS . ' backup files. Remove one first.', $input)
            : backupPage($ctx, 'Added. Apps that follow you remember this address from now on.');
    });
}

/** The backup page. `url` is an address that was refused, shown again. */
function backupPage(Ctx $ctx, ?string $message = null, ?string $error = null, string $url = ''): Response
{
    $c = $ctx->config;
    $meta = currentHostMeta($ctx);
    $error ??= $meta['error'];
    return page($c, 'Backup', '<h1>Backup</h1>
' . status($message) . '
' . alert($error) . '
<p>If you ever lose <strong>' . h($c->host) . '</strong>, a backup file tells the people who follow you where to find you. It is a small file
on another website. Their apps remember its address, so set it up while your domain works: it can’t help anyone who hasn’t seen it before.</p>
<form method="post" data-session>
' . backupSection(backupUrls($meta['doc']), $url) . '
' . ownerConfirm($ctx, 'Confirm changes') . '
<p><button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>
' . backupGenerator($c->host), ['nav' => nav($c, '/pups/backup-settings'), 'status' => $error ? 400 : 200]);
}

/** The files that host-meta.json links, inside the form of the page. */
function backupSection(array $urls, string $url): string
{
    $rows = array_map(fn($u) => '<tr>
<td><code>' . h(visible($u)) . '</code></td>
<td><button type="submit" name="remove_backup" value="' . h($u) . '">Remove</button></td>
</tr>', $urls);
    return '<section aria-labelledby="backup-heading">
<h2 id="backup-heading">Your backup files</h2>
' . ($rows ? '<table>
<thead><tr><th scope="col">Address</th><th scope="col">Actions</th></tr></thead>
<tbody>
' . implode("\n", $rows) . '
</tbody>
</table>
<p>To change a backup file’s address, add the new one first, and keep the old file and its entry here for a few months.</p>' : '<p>You have no backup file yet.</p>') . '
<label>Address of the file
<input type="url" name="backup_url" value="' . h($url) . '" placeholder="https://example.github.io/backup.json" spellcheck="false">
<small>Put the file online first, on a service that doesn’t depend on your domain, such as GitHub Pages.</small></label>
<p><button type="submit" name="add_backup" value="1">Add</button></p>
</section>';
}

/** Makes the content of a backup file in the browser (owner.js, `[data-backup-generator]`); without script, the one for now. */
function backupGenerator(string $host): string
{
    return '<section aria-labelledby="generator-heading" data-backup-generator>
<h2 id="generator-heading">Make a backup file</h2>
<p>Save this as a file, for example <code>backup.json</code>, and upload it to the other service.</p>
<label>The domain the file is about
<input type="text" name="subject" value="' . h($host) . '" spellcheck="false" autocapitalize="off"></label>
<label>Where the profile is now
<input type="text" name="primary" value="' . h($host) . '" spellcheck="false" autocapitalize="off">
<small>The same domain, as long as you have it. If you lose it, enter your new domain here, and replace the file.</small></label>
<pre data-backup-file>' . h(backupFile($host)) . '</pre>
<p><button type="button" data-backup-copy>Copy</button> <button type="button" data-backup-download>Download</button></p>
<div data-backup-moved hidden>
<p>The new domain must confirm the move. Its <code>host-meta.json</code> needs this link:</p>
<pre></pre>
</div>
</section>';
}
