<?php

namespace Pups;

/**
 * /pups/backup-settings: the backup files of the domain (Site Profiles "Moving to another domain"). A backup file is on
 * another host and says where the profile is; readers remember its address, and find the owner's new domain through it
 * if this one is ever lost. The page keeps the links to the files in host-meta.json, and makes their content. The same
 * as pups-ui's backup.ts. It also has the entries of a move: the redirect of the old domain, and the former domains
 * of the new one, with the former addresses of its feeds.
 */

const BACKUP_REL = 'https://bigwide.net/ns/backup';
const PRIMARY_REL = 'https://bigwide.net/ns/primary';
const FORMER_PROFILE_REL = 'https://bigwide.net/ns/former-profile';
const REDIRECT_PROFILE_PROP = 'https://bigwide.net/ns/redirect-profile';
const REPLACES_PROP = 'https://bigwide.net/ns/replaces';
const MAX_BACKUPS = 10;
const MAX_FORMER_PROFILES = 20;
/** Former addresses per feed. */
const MAX_REPLACED = 10;
const MOVE_ACTIONS = ['add_former', 'remove_former', 'set_redirect', 'remove_redirect', 'add_replaced', 'remove_replaced'];

/** The addresses of the links with a relation in host-meta.json. */
function linkedUrls(object $doc, string $rel): array
{
    $links = array_filter($doc->links ?? [], fn($l) => is_object($l) && ($l->rel ?? null) === $rel && is_string($l->href ?? null));
    return array_values(array_map(fn($l) => $l->href, $links));
}

/** The addresses of the backup files in host-meta.json. */
function backupUrls(object $doc): array
{
    return linkedUrls($doc, BACKUP_REL);
}

/** Removes a link; returns whether there was one. */
function removeLinked(object $doc, string $rel, string $href): bool
{
    $before = count($doc->links ?? []);
    $doc->links = array_values(array_filter($doc->links ?? [], fn($l) => !(is_object($l) && ($l->rel ?? null) === $rel && ($l->href ?? null) === $href)));
    return count($doc->links) !== $before;
}

/** Where the profile redirects to, as `https://<domain>/`, or ''. */
function redirectProfile(object $doc): string
{
    $v = $doc->properties->{REDIRECT_PROFILE_PROP} ?? '';
    return is_string($v) ? $v : '';
}

/** The links to feeds in host-meta.json. */
function feedLinks(object $doc): array
{
    return array_values(array_filter($doc->links ?? [], fn($l) => is_object($l) && ($l->rel ?? null) === FEED_REL && is_string($l->href ?? null)));
}

/** The former addresses of a feed (`replaces`). */
function replacesOf(object $link): array
{
    $v = is_object($link->properties ?? null) ? $link->properties->{REPLACES_PROP} ?? '' : '';
    return is_string($v) ? preg_split('/\s+/', $v, -1, PREG_SPLIT_NO_EMPTY) : [];
}

function setReplaces(object $link, array $urls): void
{
    $props = is_object($link->properties ?? null) ? $link->properties : new \stdClass;
    unset($props->{REPLACES_PROP});
    if ($urls)
        $props->{REPLACES_PROP} = implode(' ', $urls);
    $link->properties = $props;
    if (!(array) $props)
        unset($link->properties);
}

/** The title of a feed in host-meta.json, or ''. */
function feedTitle(object $link): string
{
    $titles = is_object($link->titles ?? null) ? (array) $link->titles : [];
    $title = $titles['default'] ?? reset($titles);
    return is_string($title) ? $title : '';
}

/** An origin as people write it: the domain. */
function domainOf(string $origin): string
{
    return preg_replace('~^https://|/$~D', '', $origin);
}

function bareHost(string $host): string
{
    return preg_replace('/^www\.|:\d+$/D', '', $host);
}

/** The former address of a feed as the owner entered it: ['url'], in canonical form, or ['error'], why it can't be one. */
function replacedUrl(string $input, string $ownerHost): array
{
    try {
        $url = canonicalHref(trim($input));
    } catch (HttpError) {
        $url = '#';
    }
    if (str_contains($url, '#'))
        return ['error' => 'Enter the full address that the feed had, such as https://old.example.com/feed.json.'];
    return bareHost((string) parse_url($url, PHP_URL_HOST)) === bareHost($ownerHost) ? ['error' => "Enter an address on your former domain, not on $ownerHost."] : ['url' => $url];
}

/** The other domain of a move as the owner entered it (a domain, a handle or a URL of it): ['origin'], `https://<domain>/`, or ['error']. */
function moveOrigin(string $input, string $ownerHost): array
{
    $host = preg_match('~^(?:https?://)?([^/?#@:\s]+)/?$~iD', ltrim(trim($input), '@'), $m) ? asciiHost($m[1]) : null;
    if (!isDomain($host))
        return ['error' => 'Enter only the domain, such as example.com.'];
    return bareHost($host) === bareHost($ownerHost) ? ['error' => "Enter another domain than $ownerHost."] : ['origin' => "https://$host/"];
}

/** Adds or removes a former address of a feed. Returns ['message'] or ['error']. */
function changeReplaced(Ctx $ctx, bool $add, string $feed, string $old): array
{
    $find = fn(object $doc) => current(array_filter(feedLinks($doc), fn($l) => $l->href === $feed)) ?: null;
    if (!$add) {
        modifyHostMeta($ctx, function (object $doc) use ($find, $old) {
            $link = $find($doc);
            $urls = $link ? replacesOf($link) : [];
            if (!in_array($old, $urls, true))
                return false;
            setReplaces($link, array_values(array_diff($urls, [$old])));
            return true;
        }, false);
        return ['message' => "$old is no longer a former address of $feed."];
    }
    $checked = replacedUrl($old, $ctx->config->host);
    if (isset($checked['error']))
        return $checked;
    $url = $checked['url'];
    $error = null;
    modifyHostMeta($ctx, function (object $doc) use ($find, $url, &$error) {
        $link = $find($doc);
        $urls = $link ? replacesOf($link) : [];
        $known = in_array($url, $urls, true);
        $other = current(array_filter(feedLinks($doc), fn($l) => $l !== $link && in_array($url, replacesOf($l), true)));
        $error = !$link ? 'Choose one of your feeds.'
            : ($other ? "$url is a former address of $other->href already. Remove it there first."
            : (!$known && count($urls) >= MAX_REPLACED ? 'At most ' . MAX_REPLACED . ' former addresses for each feed. Remove one first.' : null));
        if ($error || $known)
            return false;
        setReplaces($link, [...$urls, $url]);
        return true;
    });
    return $error ? ['error' => $error] : ['message' => "Added. Apps that move people here replace $url with $feed."];
}

/**
 * Changes the former domains or the redirect. `value` is what the owner entered, or for a removal the stored value.
 * Returns ['message'] or ['error'].
 */
function changeMove(Ctx $ctx, string $action, string $value): array
{
    $host = $ctx->config->host;
    if ($action === 'remove_former') {
        modifyHostMeta($ctx, fn(object $doc) => removeLinked($doc, FORMER_PROFILE_REL, $value), false);
        return ['message' => domainOf($value) . ' is no longer a former domain of this profile.'];
    }
    if ($action === 'remove_redirect') {
        modifyHostMeta($ctx, function (object $doc) {
            if (redirectProfile($doc) === '')
                return false;
            unset($doc->properties->{REDIRECT_PROFILE_PROP});
            return true;
        }, false);
        return ['message' => 'This profile no longer redirects. Apps that have already followed it stay at the new domain.'];
    }
    $checked = moveOrigin($value, $host);
    if (isset($checked['error']))
        return $checked;
    $origin = $checked['origin'];
    $domain = domainOf($origin);
    if ($action === 'set_redirect') {
        modifyHostMeta($ctx, function (object $doc) use ($origin) {
            if (redirectProfile($doc) === $origin)
                return false;
            $doc->properties ??= new \stdClass;
            $doc->properties->{REDIRECT_PROFILE_PROP} = $origin;
            return true;
        });
        return ['message' => "This profile redirects to $domain now. Apps follow once $domain names $host as a former domain."];
    }
    $error = null;
    modifyHostMeta($ctx, function (object $doc) use ($origin, $domain, &$error) {
        $formers = linkedUrls($doc, FORMER_PROFILE_REL);
        $known = in_array($origin, $formers, true);
        $error = redirectProfile($doc) === $origin ? "This profile redirects to $domain. Stop the redirect first, or apps would go in a circle."
            : (!$known && count($formers) >= MAX_FORMER_PROFILES ? 'At most ' . MAX_FORMER_PROFILES . ' former domains. Remove one first.' : null);
        if ($error || $known)
            return false;
        $doc->links = [...$doc->links ?? [], (object) ['rel' => FORMER_PROFILE_REL, 'href' => $origin]];
        return true;
    });
    return $error ? ['error' => $error] : ['message' => "Added. Apps that follow $domain can move here now."];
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
        $move = current(array_filter(MOVE_ACTIONS, fn($a) => isset($form[$a])));
        $change = isset($form['add_backup']) || isset($form['remove_backup']) || $move;
        $input = field($form, 'backup_url', 4096) ?? '';
        $entered = ['url' => $input, 'former' => field($form, 'former_domain', 512) ?? '', 'newDomain' => field($form, 'redirect_domain', 512) ?? '',
            'feed' => field($form, 'replacing_feed', 4096) ?? '', 'oldFeed' => field($form, 'replaced_url', 4096) ?? ''];
        $g = guardOwner($req, $ctx, 'Backup', 'Confirm that you are the owner of <strong>' . h($c->host) . '</strong> to change the backup of your domain.',
            '/pups/backup-settings', $change ? 'change backup' : 'view backup page', fn($err) => backupPage($ctx, null, $err, $entered));
        if ($g instanceof Response)
            return $g;
        if (!$change)
            return backupPage($ctx);
        $remove = field($form, 'remove_backup', 4096);
        if ($remove !== null) {
            modifyHostMeta($ctx, fn(object $doc) => removeLinked($doc, BACKUP_REL, $remove), false);
            return backupPage($ctx, "$remove is no longer a backup of your domain.");
        }
        if ($move) {
            // A stored address to remove is the feed's, a space, and the former one.
            [$feed, $old] = $move === 'remove_replaced' ? explode(' ', field($form, $move, 8193) ?? '', 2) + ['', ''] : [$entered['feed'], $entered['oldFeed']];
            $r = str_ends_with($move, '_replaced') ? changeReplaced($ctx, $move === 'add_replaced', $feed, $old) : changeMove($ctx, $move, ['add_former' => $entered['former'], 'set_redirect' => $entered['newDomain']][$move] ?? field($form, $move, 512) ?? '');
            return isset($r['error']) ? backupPage($ctx, null, $r['error'], $entered) : backupPage($ctx, $r['message']);
        }
        $backup = backupUrl($input, $c->host);
        if (isset($backup['error']))
            return backupPage($ctx, null, $backup['error'], $entered);
        $full = false;
        modifyHostMeta($ctx, function (object $doc) use ($backup, &$full) {
            $urls = backupUrls($doc);
            $full = count($urls) >= MAX_BACKUPS;
            if ($full || in_array($backup['url'], $urls, true))
                return false;
            $doc->links = [...$doc->links ?? [], (object) ['rel' => BACKUP_REL, 'type' => 'application/json', 'href' => $backup['url']]];
            return true;
        });
        return $full ? backupPage($ctx, null, 'At most ' . MAX_BACKUPS . ' backup files. Remove one first.', $entered)
            : backupPage($ctx, 'Added. Apps that follow you remember this address from now on.');
    });
}

/** The backup page. `entered` has what the fields held (`url`, `former`, `newDomain`, `feed`, `oldFeed`), shown again if it was refused. */
function backupPage(Ctx $ctx, ?string $message = null, ?string $error = null, array $entered = []): Response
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
' /* The first button of a form is the one that Enter presses: not one that removes something. */ . '<button type="submit" name="show" value="1" data-view hidden>Reload</button>
' . backupSection(backupUrls($meta['doc']), $entered['url'] ?? '') . '
' . moveSections($c->host, $meta['doc'], $entered) . '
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

/** The entries of a move to or from another domain, inside the form of the page. */
function moveSections(string $host, object $doc, array $entered): string
{
    $host = h($host);
    $redirect = redirectProfile($doc);
    $rows = array_map(fn($f) => '<tr>
<td><code>' . h(visible(domainOf($f))) . '</code></td>
<td><button type="submit" name="remove_former" value="' . h($f) . '">Remove</button></td>
</tr>', linkedUrls($doc, FORMER_PROFILE_REL));
    return '<section aria-labelledby="move-heading">
<h2 id="move-heading">Move to another domain</h2>
' . ($redirect !== '' ? '<p>This profile redirects to <strong>' . h(visible(domainOf($redirect))) . "</strong>. Keep $host for at least a year, so that everybody’s apps notice.</p>
" . '<p><button type="submit" name="remove_redirect" value="1">Stop the redirect</button></p>' : "<p>If you leave $host for another domain, the people who follow you can come along. Set up the new domain first, and add
$host to its former domains: without that, nobody is moved.</p>") . '
<label>New domain
<input type="text" name="redirect_domain" value="' . h($entered['newDomain'] ?? '') . '" placeholder="new.example.com" spellcheck="false" autocapitalize="off">
<small>If you have backup files, change them to the new domain, too. Apps warn your followers if the files and the redirect disagree.</small></label>
<p><button type="submit" name="set_redirect" value="1">Redirect to this domain</button></p>
</section>
<section aria-labelledby="former-heading">
<h2 id="former-heading">Former domains</h2>
' . ($rows ? '<table>
<thead><tr><th scope="col">Domain</th><th scope="col">Actions</th></tr></thead>
<tbody>
' . implode("\n", $rows) . '
</tbody>
</table>' : "<p>Was this profile at another domain before? Add it here to confirm that you moved to $host.</p>") . '
<label>Former domain
<input type="text" name="former_domain" value="' . h($entered['former'] ?? '') . '" placeholder="old.example.com" spellcheck="false" autocapitalize="off">
<small>The old domain must redirect here, or its backup file must name ' . $host . '.</small></label>
<p><button type="submit" name="add_former" value="1">Add</button></p>
</section>
' . replacesSection($host, $doc, $entered);
}

/** The feeds that replace those of a former domain, inside the form of the page. `host` is HTML. */
function replacesSection(string $host, object $doc, array $entered): string
{
    $rows = $options = [];
    foreach (feedLinks($doc) as $l) {
        $title = feedTitle($l);
        $options[] = '<option value="' . h($l->href) . '"' . ($l->href === ($entered['feed'] ?? '') ? ' selected' : '') . '>' . h(visible($title !== '' ? "$title ($l->href)" : $l->href)) . '</option>';
        foreach (replacesOf($l) as $old)
            $rows[] = '<tr>
<td>' . h(visible($title !== '' ? $title : $l->href)) . '</td>
<td><code>' . h(visible($old)) . '</code></td>
<td><button type="submit" name="remove_replaced" value="' . h("$l->href $old") . '">Remove</button></td>
</tr>';
    }
    return '<section aria-labelledby="replaces-heading">
<h2 id="replaces-heading">Former addresses of your feeds</h2>
<p>If your feeds were on a former domain, add their old addresses. When people’s apps move to ' . $host . ', they replace the old feeds with the new ones.</p>
' . ($rows ? '<table>
<thead><tr><th scope="col">Feed</th><th scope="col">Former address</th><th scope="col">Actions</th></tr></thead>
<tbody>
' . implode("\n", $rows) . '
</tbody>
</table>
' : '') . ($options ? '<label>Feed
<select name="replacing_feed">
' . implode("\n", $options) . '
</select></label>
<label>Its former address
<input type="url" name="replaced_url" value="' . h($entered['oldFeed'] ?? '') . '" placeholder="https://old.example.com/feed.json" spellcheck="false">
<small>Add its domain to the former domains, too: apps ignore the address otherwise.</small></label>
<p><button type="submit" name="add_replaced" value="1">Add</button></p>' : '<p>Your <code>host-meta.json</code> lists no feeds yet. The apps that write your feeds add them.</p>') . '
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
<p>The new domain must confirm the move, for example under “Former domains” on its Backup page. Its <code>host-meta.json</code> needs this link:</p>
<pre></pre>
</div>
</section>';
}
