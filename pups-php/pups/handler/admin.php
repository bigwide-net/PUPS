<?php

namespace Pups;

/**
 * The owner's management pages: apps (grants, host-meta.json), feeds (WebSub), comments (the inbox and
 * auto-moderation), sign-in (passkeys and password) and server (checks and log). Same-domain mode has no cookie session:
 * viewing a page needs the page session of owner.js or a fresh passkey assertion or the password, and every change a fresh
 * confirmation (PUPS "Deployment modes").
 */

function nav(Config $c, string $current): string
{
    $item = fn(string $p, string $label) => '<li><a href="' . h($c->path($p)) . '"' . ($p === $current ? ' aria-current="page"' : '') . ">$label</a></li>";
    return "<nav aria-label=\"Owner pages\">\n<button type=\"button\" aria-expanded=\"false\" aria-controls=\"owner-links\">Menu</button>\n<ul id=\"owner-links\">\n" . $item('/pups/', 'Overview') . "\n" . $item('/pups/apps', 'Apps') . "\n" . $item('/pups/homepage', 'Homepage') . "\n" . $item('/pups/feed-settings', 'Feeds') . "\n"
        . ($c->comments ? $item('/pups/comment-settings', 'Comments') . "\n" : '') . $item('/pups/backup-settings', 'Backup') . "\n" . $item('/pups/sign-in', 'Passkeys and password')
        . "\n" . $item('/pups/server', 'Server') . "\n</ul>\n</nav>";
}

function sameDomainWarning(Config $c): string
{
    return '<p role="note">These pages share the origin of your website. Any other web application on <strong>' . h($c->host) . '</strong>,
such as a CMS, wiki or comment form, puts your login at risk, and with it every app where you sign in with your domain.
Keep PUPS on a domain or subdomain that serves only static files.</p>';
}

/** The page asking for confirmation before anything is shown. */
function unlockPage(Ctx $ctx, string $title, string $intro, string $current, ?string $error = null): Response
{
    return page($ctx->config, $title, '<h1>' . h($title) . '</h1>
<p>' . $intro . '</p>
' . alert($error) . '
<form method="post" data-session>
' . ownerConfirm($ctx) . '
<p><button type="submit" name="show" value="1">Continue</button></p>
</form>', ['nav' => nav($ctx->config, $current), 'status' => $error ? 401 : 200]);
}

/**
 * Common start of the management pages. Returns [form] when the page may be shown, or the
 * change made: with a page session for viewing (an `action` starting with "view"), after a
 * fresh confirmation for anything else. Otherwise a response: the unlock page (GET or failed
 * confirmation without a session), `failed` (a failed confirmation with one) or the redirect
 * to setup.
 *
 * @param ?callable(string): Response $failed the page with an error
 */
function guardOwner(Request $req, Ctx $ctx, string $title, string $intro, string $current, string $action, ?callable $failed = null): array|Response
{
    if (!$ctx->state->owner())
        return seeOther($ctx->config->path('/pups/setup'));
    $ctx->pageSession = pageSession($req, $ctx);
    $view = str_starts_with($action, 'view ');
    if ($req->method === 'GET' || $req->method === 'HEAD')
        return $ctx->pageSession !== null ? [[]] : unlockPage($ctx, $title, $intro, $current);
    if ($req->method !== 'POST')
        return errorPage($ctx->config, 'Method not allowed', 'Use GET or POST.', 405);
    $form = $req->form();
    if ($view && $ctx->pageSession !== null)
        return [$form];
    $err = verifyCredential($form, $ctx, $action);
    if (!$err) {
        $ctx->pageSession = $ctx->now();
        return [$form];
    }
    // Without a session, a failed confirmation shows nothing but the unlock page again.
    return $ctx->pageSession !== null && $failed ? $failed($err) : unlockPage($ctx, $title, $intro, $current, $err);
}

// --- Apps ------------------------------------------------------------------------------------

function appsEndpoint(Request $req, Ctx $ctx): Response
{
    $c = $ctx->config;
    return htmlErrors($c, function () use ($req, $ctx, $c) {
        $form = $req->isForm() ? $req->form() : [];
        $revoke = field($form, 'revoke') ?? field($form, 'revoke_delete');
        $replaceKey = $c->identityTokens && isset($form['replace_signing_key']);
        $action = $revoke !== null ? 'remove app' : (isset($form['remove_link']) ? 'remove link' : (isset($form['remove_property']) ? 'remove property'
            : ($replaceKey ? 'replace signing key' : 'view apps page')));
        $g = guardOwner($req, $ctx, 'Your apps', 'Confirm that you are the owner of <strong>' . h($c->host) . '</strong> to see the apps that can write to it.', '/pups/apps', $action,
            fn($err) => appsPage($ctx, null, $err));
        if ($g instanceof Response)
            return $g;
        $message = null;
        if ($revoke !== null) {
            $grant = $ctx->state->revokeGrant($revoke);
            if (!$grant)
                $message = 'The app had already been removed.';
            else {
                $deleteFiles = field($form, 'revoke_delete') !== null;
                onGrantRevoked($grant['clientId'], $ctx);
                $message = "{$grant['clientHost']} can no longer write to your domain.";
                if ($deleteFiles)
                    $message .= ' Deleted ' . $ctx->files->locked(fn() => $ctx->files->deleteDir(appdataPrefix($grant['clientHost']))) . ' of its files.';
                Log::event('grant.revoked-by-owner', ['client' => $grant['clientId'], 'grant' => $grant['id'], 'scope' => $grant['scope'], 'deleteFiles' => $deleteFiles]);
            }
        } elseif (isset($form['remove_link'])) {
            $link = json_decode(field($form, 'remove_link', Limits::SIGNED) ?? '', true);
            if (!is_array($link) || count($link) !== 2 || !array_is_list($link) || array_filter($link, fn($x) => !is_string($x)))
                return appsPage($ctx, null, 'Invalid link.');
            [$rel, $href] = $link;
            modifyHostMeta($ctx, function (object $doc) use ($rel, $href) {
                $before = count($doc->links ?? []);
                $doc->links = array_values(array_filter($doc->links ?? [], fn($l) => !(is_object($l) && ($l->rel ?? null) === $rel && ($l->href ?? '') === $href)));
                return count($doc->links) !== $before;
            }, false);
            Log::event('host-meta.link-removed-by-owner', ['rel' => $rel, 'href' => $href]);
            $message = 'The link was removed.';
        } elseif (isset($form['remove_property'])) {
            $prop = field($form, 'remove_property', 512) ?? '';
            modifyHostMeta($ctx, function (object $doc) use ($prop) {
                if (!isset($doc->properties) || !property_exists($doc->properties, $prop))
                    return false;
                unset($doc->properties->{$prop});
                return true;
            }, false);
            Log::event('host-meta.property-removed-by-owner', ['property' => $prop]);
            $message = 'The property was removed.';
        } elseif ($replaceKey)
            $message = 'The signing key was replaced; the new one is ' . signingKey($ctx, true)['kid'] . '.';
        return appsPage($ctx, $message);
    });
}

/** Where an app acted as the owner with identity tokens, under its permissions. */
function identityUsesList(array $uses): string
{
    // An audience is an origin, `https://` and the host.
    return $uses ? "<p>Acted as you on other sites in the last 30 days:</p>\n<ul>\n" . implode("\n", array_map(fn($u) => '<li><code>'
        . h(visible(substr($u['audience'], 8))) . '</code>: ' . times($u['count']) . readsNote($u) . ', last ' . timeHtml($u['last']) . '</li>', $uses))
        . "\n</ul>" : '';
}

function times(int $n): string
{
    return $n === 1 ? 'once' : "$n times";
}

/** How many of the tokens were read tokens, for reading personal feeds. */
function readsNote(array $u): string
{
    return !$u['reads'] ? '' : ($u['reads'] < $u['count'] ? ' (' . times($u['reads']) . ' for reading)' : ($u['count'] === 1 ? ', for reading' : ', all for reading'));
}

function grantRow(array $g, Config $c, array $identityLog): string
{
    $name = sanitizeText($g['clientName'] ?? null, 100);
    $hasFiles = in_array('write:' . appdataPrefix($g['clientHost']), explode(' ', $g['scope']), true);
    return '<tr>
<th scope="row">' . h($g['clientHost']) . ($name ? '<br><small>“<bdi>' . h($name) . '</bdi>” (self-declared)</small>' : '') . '<br><small><code>' . h(visible($g['clientId'])) . '</code></small></th>
<td>' . permissionList($g['scope'], $g['clientHost'], $c) . identityUsesList(identityUses($identityLog, $g['id'])) . '</td>
<td>' . timeHtml($g['createdAt']) . '</td>
<td>' . timeHtml($g['lastUsedAt']) . '</td>
<td>
<button type="submit" name="revoke" value="' . h($g['id']) . '">Remove</button>
' . ($hasFiles ? '<button type="submit" name="revoke_delete" value="' . h($g['id']) . '">Remove and delete its files</button>' : '') . '
</td>
</tr>';
}

function appsPage(Ctx $ctx, ?string $message = null, ?string $error = null): Response
{
    $c = $ctx->config;
    $grants = $ctx->state->activeGrants();
    $identityLog = $c->identityTokens ? identityLog($ctx) : [];
    $hm = currentHostMeta($ctx);
    $links = is_array($hm['doc']->links ?? null) ? array_filter($hm['doc']->links, 'is_object') : [];
    $props = isset($hm['doc']->properties) && is_object($hm['doc']->properties) ? (array) $hm['doc']->properties : [];
    $str = fn($v) => is_string($v) ? $v : json_encode($v, JSON_FLAGS);

    $appsTable = $grants ? '<table>
<thead><tr><th scope="col">App</th><th scope="col">Permissions</th><th scope="col">Approved</th><th scope="col">Last used</th><th scope="col">Actions</th></tr></thead>
<tbody>
' . implode("\n", array_map(fn($g) => grantRow($g, $c, $identityLog), $grants)) . '
</tbody>
</table>' : '<p>No app has access to your domain.</p>';

    $linksTable = $links ? '<table>
<caption>Links</caption>
<thead><tr><th scope="col">Relation</th><th scope="col">Target</th><th scope="col">Actions</th></tr></thead>
<tbody>
' . implode("\n", array_map(fn($l) => '<tr>
<td><code>' . h(visible($str($l->rel ?? ''))) . '</code></td>
<td><code>' . h(visible($str($l->href ?? ''))) . '</code></td>
<td><button type="submit" name="remove_link" value="' . h(json_encode([$str($l->rel ?? ''), $str($l->href ?? '')], JSON_FLAGS)) . '">Remove</button></td>
</tr>', $links)) . '
</tbody>
</table>' : '';

    $propsTable = $props ? '<table>
<caption>Properties</caption>
<thead><tr><th scope="col">Property</th><th scope="col">Value</th><th scope="col">Actions</th></tr></thead>
<tbody>
' . implode("\n", array_map(fn($k, $v) => '<tr>
<td><code>' . h(visible((string) $k)) . '</code></td>
<td>' . h(visible($str($v))) . '</td>
<td><button type="submit" name="remove_property" value="' . h((string) $k) . '">Remove</button></td>
</tr>', array_keys($props), $props)) . '
</tbody>
</table>' : '';

    $used = $ctx->files->used();
    return page($c, 'Your apps', '<h1>Apps that can write to ' . h($c->host) . '</h1>
' . status($message) . '
' . alert($error) . '
' . sameDomainWarning($c) . '
<form method="post" data-session>
' . ownerConfirm($ctx, 'Confirm changes') . '
<p><button type="submit" name="show" value="1" data-view>Reload</button></p>
<section aria-labelledby="apps-heading">
<h2 id="apps-heading">Apps</h2>
<p>Removing an app ends its access at once. The files it stored stay published, unless you delete them too.</p>
' . $appsTable . '
</section>
<section aria-labelledby="host-meta-heading">
<h2 id="host-meta-heading">Discovery file</h2>
<p>Apps can announce their files in <a href="' . h($c->origin . HOST_META_PATH) . '">host-meta.json</a>.</p>
' . alert($hm['error']) . '
' . ($hm['stored'] ? '' : '<p>The file has not been stored yet; a default that points to this server is served.</p>') . '
' . $linksTable . '
' . $propsTable . '
</section>
' . inboxSection($ctx, $c->mentions, false) . '
' . ($c->identityTokens ? signingKeySection(signingKey($ctx)) : '') . '
</form>
<p>Storage used: ' . sprintf('%.1f', $used / 1048576) . ' MiB' . ($c->maxStorageBytes ? ' of ' . sprintf('%.0f', $c->maxStorageBytes / 1048576) . ' MiB' : '') . '.</p>',
        ['nav' => nav($c, '/pups/apps')]);
}

/** The key that signs identity tokens, and the button that replaces it if it may have leaked (Identity Tokens "Keys"). */
function signingKeySection(array $key): string
{
    return '<section aria-labelledby="signing-key-heading">
<h2 id="signing-key-heading">Signing key</h2>
<p>Apps that may act as you on other sites get signed proofs from this server. Other sites check them with the key <code>' . h($key['kid']) . '</code>, made ' . timeHtml($key['createdAt']) . '.</p>
<p>If you think the key has leaked, replace it. Proofs signed with the old key stop working at once; sites learn the new one within an hour.</p>
<p><button type="submit" name="replace_signing_key" value="1">Replace the signing key</button></p>
</section>';
}

/**
 * What the built-in receiver has put into the inbox, which the owner reads in their reader (PUPS Inbox): the mentions
 * on the apps page, the comments on the comments page.
 */
function inboxSection(Ctx $ctx, bool $mentions, bool $comments): string
{
    $c = $ctx->config;
    if (!$mentions && !$comments)
        return '';
    try {
        $items = inboxItems($ctx);
        $count = fn(array $types) => count(array_filter($items, fn($i) => in_array($i['_inbox']['type'] ?? null, $types, true)));
        $state = '<p>' . implode(', ', array_filter([
            $mentions ? $count(['mention', 'reply', 'share', 'quote', 'link']) . ' mentions and replies' : null,
            $comments ? $count(['submission']) . ' comments waiting for you' : null,
        ])) . ' (at most ' . MAX_INBOX_ITEMS . ' items, ' . MAX_ITEMS_PER_HOST . ' per site).'
            . ($mentions && queueLength($ctx) ? ' ' . queueLength($ctx) . ' webmentions are still being checked.' : '') . '</p>';
    } catch (ForeignInbox $e) {
        $state = alert($e->getMessage());
    }
    return '<section aria-labelledby="inbox-heading">
<h2 id="inbox-heading">Inbox</h2>
<p>This server receives ' . implode(' and ', array_filter([$mentions ? 'mentions of <strong>@' . h(ownerHost($c)) . '</strong>' : null,
        $comments ? 'comments on your feeds' : null])) . ' and puts them into your private inbox, <code>' . h(INBOX_PATH) . '</code>.
Your feed reader shows it, if it supports inboxes and you allow it to read non-public content.</p>
' . $state . '
</section>';
}

// --- Comments --------------------------------------------------------------------------------

/** /pups/comment-settings, with comments on: the comments in the inbox, and auto-moderation. */
function commentsEndpoint(Request $req, Ctx $ctx): Response
{
    $c = $ctx->config;
    return htmlErrors($c, function () use ($req, $ctx, $c) {
        $form = $req->isForm() ? $req->form() : [];
        $save = isset($form['save_moderation']);
        $g = guardOwner($req, $ctx, 'Comments', 'Confirm that you are the owner of <strong>' . h($c->host) . '</strong> to change how comments are handled.',
            '/pups/comment-settings', $save ? 'change auto-moderation' : 'view comments page', fn($err) => commentsPage($ctx, null, $err, $form));
        if ($g instanceof Response)
            return $g;
        if (!$save)
            return commentsPage($ctx);
        $error = saveModerationSettings($ctx, $form);
        if ($error !== null)
            return commentsPage($ctx, null, $error, $form);
        $s = moderationSettings($ctx);
        return commentsPage($ctx, moderationActive($s)
            ? "Auto-moderation is on: comments rated at least {$s['threshold']} % likely acceptable are published at once" . ($s['notify'] ? ', and shown in your inbox.' : '.')
            : 'Auto-moderation is off.');
    });
}

function commentsPage(Ctx $ctx, ?string $message = null, ?string $error = null, ?array $moderationForm = null): Response
{
    $c = $ctx->config;
    return page($c, 'Comments', '<h1>Comments</h1>
' . status($message) . '
' . alert($error) . '
<form method="post" data-session>
' . inboxSection($ctx, false, true) . '
' . moderationSection($ctx, $moderationForm) . '
' . ownerConfirm($ctx, 'Confirm changes') . '
<p><button type="submit" name="save_moderation" value="1">Save</button> <button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>', ['nav' => nav($c, '/pups/comment-settings'), 'status' => $error ? 400 : 200]);
}

/**
 * The settings of auto-moderation (moderation.php), inside the form of the comments page. `form` is a submitted form
 * that was refused, shown again (without the key).
 */
function moderationSection(Ctx $ctx, ?array $form = null): string
{
    if (!$ctx->config->comments)
        return '';
    $s = moderationSettings($ctx);
    $v = fn(string $name, string|int $stored) => h($form === null ? (string) $stored : (field($form, $name, MODERATION_CRITERIA_CHARS * 4) ?? ''));
    $enabled = $form === null ? $s['enabled'] : isset($form['moderation_enabled']);
    $notify = $form === null ? $s['notify'] : isset($form['moderation_notify']);
    $encrypted = $form === null ? $s['encrypted'] : isset($form['moderation_encrypted']);
    $key = $s['apiKey'] === null ? 'e.g. sk-or-v1-…' : 'Stored, ending in …' . substr($s['apiKey'], -4) . '. Leave empty to keep it.';
    return '<section aria-labelledby="moderation-heading">
<h2 id="moderation-heading">Auto-moderation</h2>
<p>Comments wait in your inbox until you publish them. With auto-moderation, a language model rates each comment first, and publishes those that are likely acceptable at once.
You find all others in your inbox as before, with the rating, and, unless you turn it off, the published ones too, where you can reject them. The model checks for spam, scams, illegal and adult content, abuse and personal data, and for your own criteria.
The comments are sent to the API below, which usually charges for it. If it can\'t be reached, the comments go into your inbox.</p>
<p>Comments by the members of a feed that only some can read are published at once, without a rating, unless the feed asks for your approval.</p>
<label><input type="checkbox" name="moderation_enabled" value="1"' . ($enabled ? ' checked' : '') . '> Moderate comments automatically</label>
<label><input type="checkbox" name="moderation_notify" value="1"' . ($notify ? ' checked' : '') . '> Show comments published without my approval in my inbox, so that I can reject them</label>
<label><input type="checkbox" name="moderation_encrypted" value="1"' . ($encrypted ? ' checked' : '') . '> Send comments that arrived encrypted to the API too. Without this, they wait in your inbox</label>
<label>API key
<input type="password" name="moderation_key" autocomplete="off" spellcheck="false" placeholder="' . h($key) . '">
<small>Create a new key for this domain only, with a low spending limit (on OpenRouter: a credit limit for the key). It is stored on this server; should it ever leak, it can\'t cost you much, and you can revoke it without affecting anything else.</small></label>
' . ($s['apiKey'] === null ? '' : '<label><input type="checkbox" name="moderation_forget_key" value="1"> Forget the stored key</label>
') . '<label>API endpoint, OpenAI-compatible
<input type="url" name="moderation_endpoint" value="' . $v('moderation_endpoint', $s['endpoint']) . '"></label>
<label>Model
<input type="text" name="moderation_model" spellcheck="false" value="' . $v('moderation_model', $s['model']) . '"></label>
<label>Publish at once if at least this likely acceptable, in percent
<input type="number" name="moderation_threshold" min="' . MODERATION_MIN_THRESHOLD . '" max="100" step="1" value="' . $v('moderation_threshold', $s['threshold']) . '"></label>
<label>At most this many thousand tokens per day
<input type="number" name="moderation_daily_tokens" min="1" max="' . MODERATION_MAX_DAILY_TOKENS . '" step="1" value="' . $v('moderation_daily_tokens', $s['dailyTokens']) . '">
<small>Used today (UTC): ' . number_format(moderationTokensToday($ctx)) . ' tokens. When they are used up, comments wait in your inbox until the next day.</small></label>
<label>Your criteria (optional)
<textarea name="moderation_criteria" rows="5" maxlength="' . MODERATION_CRITERIA_CHARS . '" placeholder="e.g. Only comments in English or German. No election campaigning. Links to shops are fine.">'
        . $v('moderation_criteria', $s['criteria']) . '</textarea></label>
</section>';
}

// --- Feeds ------------------------------------------------------------------------------------

/** /pups/feed-settings: the WebSub hub (websub.php). */
function feedsEndpoint(Request $req, Ctx $ctx): Response
{
    $c = $ctx->config;
    return htmlErrors($c, function () use ($req, $ctx, $c) {
        $form = $req->isForm() ? $req->form() : [];
        $save = isset($form['save_websub']);
        $g = guardOwner($req, $ctx, 'Feeds', 'Confirm that you are the owner of <strong>' . h($c->host) . '</strong> to change the settings of your feeds.',
            '/pups/feed-settings', $save ? 'change feed settings' : 'view feeds page', fn($err) => feedsPage($ctx, null, $err, $form));
        if ($g instanceof Response)
            return $g;
        if (!$save)
            return feedsPage($ctx);
        $error = saveWebsubSettings($ctx, $form);
        if ($error !== null)
            return feedsPage($ctx, null, $error, $form);
        return feedsPage($ctx, websubOn($ctx) ? 'Saved. Subscribed feed readers learn about new posts right away.' : 'Saved. WebSub is off: feed readers check your feeds as usual.');
    });
}

/** The feeds page. `form` is a submitted form that was refused, shown again. */
function feedsPage(Ctx $ctx, ?string $message = null, ?string $error = null, ?array $form = null): Response
{
    $c = $ctx->config;
    $s = websubSettings($ctx);
    $enabled = $form === null ? $s['enabled'] : isset($form['websub_enabled']);
    $max = $form === null ? (string) $s['maxSubscribers'] : (field($form, 'websub_max', 10) ?? '');
    $trusted = $form === null ? implode("\n", $s['trustedDomains']) : (field($form, 'websub_trusted', 20000, true) ?? '');
    $stats = subscriptionStats($ctx);
    $paths = keptFeedPaths($ctx);
    sort($paths, SORT_STRING);
    $feeds = array_map(fn($p) => ['url' => $u = publicUrl($p, $c), 'readers' => readersOfText($ctx->files->read($p)), 'subscribers' => $stats['topics'][$u] ?? 0], $paths);
    return page($c, 'Feeds', '<h1>Feeds</h1>
' . status($message) . '
' . alert($error) . '
' . feedsSection($feeds) . '
<form method="post" data-session>
' . websubSection(['enabled' => $enabled, 'max' => $max, 'domains' => $trusted] + $stats) . '
' . ownerConfirm($ctx, 'Confirm changes') . '
<p><button type="submit" name="save_websub" value="1">Save</button> <button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>', ['nav' => nav($c, '/pups/feed-settings'), 'status' => $error ? 400 : 200]);
}

/** Who can read a feed: everyone (null), or the owner and the members (Restricted Feeds). */
function readersCell(?array $readers): string
{
    if (!$readers)
        return $readers === null ? 'Everyone' : 'Only you';
    return 'Only you and:<ul>' . implode('', array_map(fn($d) => '<li><a href="https://' . h($d) . '/">' . h($d) . '</a></li>', array_unique($readers))) . '</ul>';
}

/** The list of the kept feeds, with their members and subscribers; the same as pups-ui's feedsSection(). */
function feedsSection(array $feeds): string
{
    $rows = array_map(fn($f) => '<tr><td><a href="' . h($f['url']) . '"><code>' . h($f['url']) . '</code></a></td><td>' . readersCell($f['readers']) . '</td><td>' . number_format($f['subscribers']) . '</td></tr>', $feeds);
    return '<section aria-labelledby="feeds-heading">
<h2 id="feeds-heading">Your feeds</h2>
' . ($feeds ? '<table>
<thead><tr><th scope="col">Feed</th><th scope="col">Who can read it</th><th scope="col">WebSub subscribers</th></tr></thead>
<tbody>
' . implode("\n", $rows) . '
</tbody>
</table>' : '<p>No app has written a feed yet.</p>') . '
</section>';
}

/** The WebSub section of the feeds page; the same as pups-ui's websubSection(). */
function websubSection(array $o): string
{
    $count = $o['total'] === 1 ? '1 subscription' : number_format($o['total']) . ' subscriptions';
    return '<section aria-labelledby="websub-heading">
<h2 id="websub-heading">Real-time updates (WebSub)</h2>
<p>Feed readers usually check your feeds every hour or so. With WebSub, they can subscribe to your feeds instead: this server tells them
as soon as an app has posted, and they fetch the feed right away. Only your feeds take part, not their archives or comment feeds, and no feed that only some can read.</p>
<p>' . $count . ' now' . ($o['total'] ? ', ' . number_format($o['trusted']) . ' of them from trusted feed readers' : '') . '.</p>
<label><input type="checkbox" name="websub_enabled" value="1"' . ($o['enabled'] ? ' checked' : '') . '> Tell subscribed feed readers about new posts</label>
<label>At most this many subscriptions
<input type="number" name="websub_max" min="0" max="' . WEBSUB_MAX . '" step="1" value="' . h($o['max']) . '">
<small>Each subscription means one request to a feed reader for every post. Once the limit is reached, further feed readers are turned away, and check your feeds as before.</small></label>
<label>Trusted feed readers
<textarea name="websub_trusted" rows="7" spellcheck="false" autocapitalize="off">' . h($o['domains']) . '</textarea>
<small>Domains, one per line. Subscriptions from these domains and their subdomains are always accepted, also beyond the limit, at most ' . WEBSUB_MAX_PER_HOST . ' per feed and host.
The domain can\'t be faked: a subscription only counts once the feed reader has confirmed it at its own address.</small></label>
</section>';
}

// --- Passkeys and password ---------------------------------------------------------------------

function newPasswordFields(string $legend, bool $required): string
{
    $r = $required ? ' required' : '';
    $min = MIN_PASSWORD_LENGTH;
    return "<fieldset>
<legend>" . h($legend) . "</legend>
<label>New password (at least $min characters)
<input type=\"password\" name=\"new_password\" autocomplete=\"new-password\" minlength=\"$min\"$r></label>
<label>Repeat the new password
<input type=\"password\" name=\"new_password2\" autocomplete=\"new-password\" minlength=\"$min\"$r></label>
</fieldset>";
}

function signInEndpoint(Request $req, Ctx $ctx): Response
{
    $c = $ctx->config;
    return htmlErrors($c, function () use ($req, $ctx, $c) {
        $form = $req->isForm() ? $req->form() : [];
        $action = field($form, 'new_password', Limits::PASSWORD) !== null ? 'change password'
            : (field($form, 'remove_passkey') !== null ? 'remove passkey'
            : (field($form, 'passkey_registration', Limits::SIGNED) !== null ? 'add passkey' : 'view sign-in page'));
        // Checked before the confirmation, so a typo doesn't count as a failed login.
        if ($action === 'change password' && ($invalid = checkNewPassword(field($form, 'new_password', Limits::PASSWORD), field($form, 'new_password2', Limits::PASSWORD))))
            return signInPage($ctx, null, $invalid);
        $g = guardOwner($req, $ctx, 'Passkeys and password', 'Confirm that you are the owner of <strong>' . h($c->host) . '</strong> to change how you sign in.', '/pups/sign-in', $action,
            fn($err) => signInPage($ctx, null, $err));
        if ($g instanceof Response)
            return $g;
        $owner = $ctx->state->owner();
        if ($action === 'change password') {
            $ctx->state->setPassword(hashPassword(field($form, 'new_password', Limits::PASSWORD)));
            Log::event('owner.password-changed');
            return signInPage($ctx, $owner['passwordHash'] ? 'Your password was changed.' : 'Your password was set.');
        }
        if ($action === 'add passkey') {
            try {
                $passkey = verifyPasskeyRegistration(field($form, 'passkey_registration', Limits::SIGNED) ?? '', $c, $ctx->state);
            } catch (\RuntimeException $e) {
                return signInPage($ctx, null, "The passkey could not be registered: {$e->getMessage()}");
            }
            $ctx->state->addPasskey($passkey);
            Log::event('owner.passkey-added', ['passkey' => substr($passkey['id'], 0, 8), 'alg' => $passkey['alg']]);
            return signInPage($ctx, 'The passkey was added.');
        }
        if ($action === 'remove passkey') {
            $id = field($form, 'remove_passkey', Limits::SHORT) ?? '';
            if (count($owner['passkeys']) === 1 && !$owner['passwordHash'])
                return signInPage($ctx, null, 'This is your only way to sign in. Set a password or add another passkey first.');
            $removed = $ctx->state->removePasskey($id);
            Log::event('owner.passkey-removed', ['passkey' => substr($id, 0, 8), 'removed' => $removed]);
            return signInPage($ctx, $removed ? 'The passkey was removed.' : 'The passkey had already been removed.');
        }
        return signInPage($ctx);
    });
}

function signInPage(Ctx $ctx, ?string $message = null, ?string $error = null): Response
{
    $c = $ctx->config;
    $owner = $ctx->state->owner();
    $hasPassword = (bool) $owner['passwordHash'];
    $rows = implode("\n", array_map(fn($p) => '<tr>
<th scope="row"><code>' . h(substr($p['id'], 0, 12)) . '…</code></th>
<td>' . ['-7' => 'ES256', '-8' => 'Ed25519', '-257' => 'RS256'][(string) $p['alg']] . '</td>
<td>' . timeHtml($p['createdAt'] ?? null) . '</td>
<td>' . timeHtml($p['lastUsedAt'] ?? null) . '</td>
<td><button type="submit" name="remove_passkey" value="' . h($p['id']) . '">Remove</button></td>
</tr>', $owner['passkeys']));
    $confirm = fn(bool $first) => ownerConfirm($ctx, 'Confirm that it is you', $hasPassword ? 'Current password' : 'Password', $first);
    return page($c, 'Passkeys and password', '<h1>Passkeys and password</h1>
' . status($message) . '
' . alert($error) . '
<p>Passkeys are preferred: an abused passkey prompt works once, a stolen password until you change it.</p>
<form method="post" data-session>
<section aria-labelledby="passkeys-heading">
<h2 id="passkeys-heading">Passkeys</h2>
' . ($rows ? '<table>
<thead><tr><th scope="col">Passkey</th><th scope="col">Type</th><th scope="col">Added</th><th scope="col">Last used</th><th scope="col">Actions</th></tr></thead>
<tbody>
' . $rows . '
</tbody>
</table>' : '<p>You have no passkey.</p>') . '
<input type="hidden" name="passkey_registration" value="">
<p><button type="button" data-passkey-create>Add a passkey</button></p>
' . jsonScript('passkey-create-options', passkeyCreateOptions($c, $ctx->state, $owner['passkeys'])) . '
</section>
' . $confirm(true) . '
</form>
<form method="post" data-session>
<section aria-labelledby="password-heading">
<h2 id="password-heading">' . ($hasPassword ? 'Change your password' : 'Set a password') . '</h2>
' . ($owner['passkeys'] ? '<p>You have a passkey: you confirm with it, and the password is not accepted. The password is kept for the day you lose your passkeys.
After they were removed from the data file (see the README), you sign in with it.</p>' : '') . '
' . newPasswordFields('New password', true) . '
' . $confirm(false) . '
<p><button type="submit">' . ($hasPassword ? 'Change password' : 'Set password') . '</button></p>
</section>
</form>', ['nav' => nav($c, '/pups/sign-in'), 'status' => $error ? 400 : 200]);
}
