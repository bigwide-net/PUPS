<?php

namespace Pups;

/*
 * Restricted feeds: a feed file whose `_access` names the domains that may read it. The restriction covers the
 * feed file, its archives and its comment feeds. Every doubt counts as restricted: an unknown level, or an `_access` that
 * isn't valid. The feed file decides, for all of them. Archives and comment feeds only say `{"level": "restricted"}`,
 * without the domains: that keeps them closed if the feed file is lost, e.g. because it was deleted outside PUPS. The
 * servers in TypeScript share the same rules in pups-feeds' access.ts.
 */

/** The link property that announces a restricted feed in host-meta.json (Site Profiles). */
const ACCESS_PROP = 'https://bigwide.net/ns/access';
/** A list has at most this many domains: restricted feeds are for small groups, such as families or friends (Restricted Feeds). */
const MAX_DOMAINS = 100;
/** Characters that some file systems treat as one or two ASCII letters, besides upper and lower case. */
const CASE_FOLDS = ['ſ' => 's', 'ß' => 'ss', 'ẞ' => 'ss', 'ﬀ' => 'ff', 'ﬁ' => 'fi', 'ﬂ' => 'fl', 'ﬃ' => 'ffi', 'ﬄ' => 'ffl', 'ﬅ' => 'st', 'ﬆ' => 'st'];

/** Whether `v` is a member's domain as `_access.domains` lists it: a lowercase ASCII host name with at least two labels, no IP address. */
function isDomain(mixed $v): bool
{
    return is_string($v) && isHostName($v) && !preg_match('/\.\d+$/D', $v);
}

/** The domains that may read a restricted feed, besides the owner; null if the feed is public. */
function readersOf(mixed $doc): ?array
{
    if (!$doc instanceof \stdClass || !property_exists($doc, '_access'))
        return null;
    $a = $doc->_access;
    if (!$a instanceof \stdClass)
        return [];
    return ($a->level ?? null) === 'public' ? null : array_values(array_filter(is_array($a->domains ?? null) ? $a->domains : [], isDomain(...)));
}

/** readersOf() a stored feed file. One that names `_access` but isn't valid JSON, e.g. after an edit by hand, is restricted too. */
function readersOfText(?string $text): ?array
{
    if ($text === null)
        return null;
    $doc = json_decode($text, false, 512);
    return $doc === null && str_contains($text, '"_access"') ? [] : readersOf($doc);
}

/**
 * Checks the `_access` of a feed file that an app PUT, against the stored one: throws 400 if it isn't valid, and 409 if
 * the stored feed is restricted and the new file would open it without saying so.
 */
function checkAccess(mixed $body, bool $kept, ?string $storedText): void
{
    $has = $body instanceof \stdClass && property_exists($body, '_access');
    if (readersOfText($storedText) !== null && !($has && $kept))
        throw new HttpError(409, 'access_missing', 'This feed is restricted. Send its _access and _pups along, or open it with "level": "public" in _access first (Restricted Feeds).');
    if (!$has)
        return;
    $bad = fn(string $message) => new HttpError(400, 'invalid_access', "_access: $message (Restricted Feeds)");
    $a = $body->_access;
    if (!$a instanceof \stdClass)
        throw $bad('must be an object');
    $level = $a->level ?? null;
    if ($level !== 'restricted' && $level !== 'public')
        throw $bad('level must be restricted or public');
    if ($level === 'restricted' && !$kept)
        throw $bad('this server restricts only the feeds it keeps, with "_pups": { "pupsControlled": true }');
    if (property_exists($a, 'autoApprove') && !is_bool($a->autoApprove))
        throw $bad('autoApprove must be true or false');
    if (!property_exists($a, 'domains') && $level === 'public')
        return;
    if (!is_array($a->domains ?? null) || count($a->domains) > MAX_DOMAINS)
        throw $bad('domains must be an array of at most ' . MAX_DOMAINS . ' domains');
    foreach ($a->domains as $d)
        if (!isDomain($d))
            throw $bad(mb_substr((string) json_encode($d, JSON_FLAGS), 0, 100) . ' is not a domain, such as alice.example.com');
}

/** Can the server restrict the feed `path`? Tokens are made for the owner's origin, so its public URL must be there; checking them needs openssl. */
function canRestrict(string $path, Config $c): bool
{
    return $c->identityTokens && str_starts_with(publicUrl($path, $c) ?? '', $c->me);
}

/** Can the server restrict feeds at all (`restricted_feeds` in the configuration document)? */
function restrictsFeeds(Config $c): bool
{
    return (bool) array_filter($c->wellKnown, fn($e) => in_array(FEED_REL, $e['rels'], true) && canRestrict($e['path'], $c));
}

/**
 * The feed file whose access `path` has: the feed file itself, or the one of an archive or a comment feed. Upper and
 * lower case are the same here, as they are for the disks of macOS and Windows.
 */
function accessOwner(string $path, Config $c): ?string
{
    $lower = strtr(mb_strtolower($path, 'UTF-8'), CASE_FOLDS);
    $l = clone $c;
    $l->wellKnown = array_map(fn($e) => ['path' => strtolower($e['path'])] + $e, $c->wellKnown);
    $owner = isFeedPath($lower, $l) ? $lower : keptFileOwner($lower, $l);
    if ($owner !== null)
        foreach ($l->wellKnown as $i => $e)
            if (covers($e['path'], $owner))
                return $c->wellKnown[$i]['path'] . substr($owner, strlen($e['path']));
    return null;
}

/**
 * The restricted feed that `path` belongs to, as [feed file, domains that may read it]; null if everybody may read `path`.
 * If the feed file is missing or broken, an archive or comment feed that says it is restricted is, to all but the owner.
 */
function restrictedFeed(string $path, Ctx $ctx): ?array
{
    $feed = accessOwner($path, $ctx->config);
    if ($feed === null)
        return null;
    $text = $ctx->files->read($feed);
    $domains = readersOfText($text) ?? ($path !== $feed && !saysWhoReads($text) && readersOfText($ctx->files->read($path)) !== null ? [] : null);
    return $domains === null ? null : [$feed, $domains];
}

/** Whether a stored feed file says who may read the feed: it exists and is a JSON object. */
function saysWhoReads(?string $text): bool
{
    return $text !== null && json_decode($text, false, 512) instanceof \stdClass;
}

/**
 * Before a PUT makes a new feed file at `path` (`stored`: what is there, if anything): the archives of a restricted feed
 * whose feed file was lost must not become public with it, unless the app says so. Throws 409.
 */
function checkRemains(Ctx $ctx, string $path, mixed $body, bool $kept, ?string $stored): void
{
    if (saysWhoReads($stored) || ($kept && $body instanceof \stdClass && property_exists($body, '_access')))
        return;
    if (readersOfText($ctx->files->read(archivePath($path, 0))) !== null)
        throw new HttpError(409, 'access_missing', "There are archives of a restricted feed at $path. Send _access and _pups along, with \"level\": \"public\" to open them (Restricted Feeds).");
}

/** Marks an archive or a comment feed as restricted, or removes the mark. Returns whether it changed. */
function markAccess(\stdClass $doc, bool $restricted): bool
{
    $old = $doc->_access ?? null;
    if ($restricted ? $old instanceof \stdClass && (array) $old === ['level' => 'restricted'] : !property_exists($doc, '_access'))
        return false;
    unset($doc->_access);
    if ($restricted) {
        // Before the items, where people see it.
        $items = $doc->items ?? [];
        unset($doc->items);
        $doc->_access = (object) ['level' => 'restricted'];
        $doc->items = $items;
    }
    return true;
}

/** The archives and comment feeds of a feed file. The directory of the main feed also holds those of the named feeds. */
function feedFiles(Ctx $ctx, string $path): array
{
    $dir = substr($path, 0, -5);
    $list = function (string $d, bool $all) use ($ctx, &$list): array {
        $out = [];
        foreach (@scandir($ctx->files->abs($d)) ?: [] as $f)
            if ($all && $f[0] !== '.' && is_dir($ctx->files->abs("$d/$f")))
                $out = [...$out, ...$list("$d/$f", true)];
            elseif (preg_match($all ? '/\.json$/D' : '/^feed\.\d{6,}\.json$/D', $f))
                $out[] = "$d/$f";
        return $out;
    };
    return [...$list("$dir/comments", true), ...$list($dir, false)];
}

/** Lets the marks of a feed's archives and comment feeds follow the feed file, under the storage lock; the newest archive is the last one. */
function syncAccess(Ctx $ctx, string $path, bool $restricted): void
{
    foreach (feedFiles($ctx, $path) as $p)
        if (($doc = parseJsonFeed($ctx->files->read($p))) && markAccess($doc, $restricted))
            $ctx->files->write($p, json_encode($doc, FEED_JSON | JSON_PRETTY_PRINT));
}

/** The feed file of the restricted feed that a URL of this server belongs to, or null. */
function restrictedUrl(string $url, Ctx $ctx): ?string
{
    $path = ownerStoragePath($url, $ctx->config);
    return $path === null ? null : restrictedFeed($path, $ctx)[0] ?? null;
}

/** Whether `host` may not read, and therefore not comment on, `target`: its feed is restricted and doesn't list the host. */
function refusesReader(Ctx $ctx, string $target, ?string $host): bool
{
    $path = ownerStoragePath($target, $ctx->config);
    $feed = $path === null ? null : restrictedFeed($path, $ctx);
    return $feed !== null && $host !== ownerHost($ctx->config) && !in_array($host, $feed[1], true);
}

/**
 * Whether the comments of the members on `target` are published without review: in a restricted feed, unless its
 * `_access` says `"autoApprove": false` (Restricted Feeds). refusesReader() decides who is a member.
 */
function autoApproves(Ctx $ctx, string $target): bool
{
    $path = ownerStoragePath($target, $ctx->config);
    $feed = $path === null ? null : restrictedFeed($path, $ctx);
    $a = $feed === null ? null : json_decode($ctx->files->read($feed[0]) ?? '')?->_access ?? null;
    return $a instanceof \stdClass && ($a->level ?? null) === 'restricted' && ($a->autoApprove ?? true) === true;
}

/**
 * May the request read files of a restricted feed? Decided before anything tells whether the file exists: with an
 * identity token of the owner or a listed domain, or an access token that may write the feed file.
 */
function authorizeReader(Request $req, array $feed, Ctx $ctx): void
{
    $auth = $req->header('authorization') ?? '';
    if (strncasecmp($auth, 'Bearer', 6))
        throw new HttpError(401, 'identity_required', 'Only the members of this feed can read it. Subscribe with a reader that supports identity tokens.',
            ['WWW-Authenticate' => 'Bearer identity="required"']);
    // Our own access tokens have no dots.
    if (!preg_match('#^Bearer\s+([\w-]+\.[\w-]+\.[\w-]+)$#Di', $auth, $m)) {
        requireScope(authenticate($req, $ctx), $feed[0]);
        return;
    }
    $host = checkIdentityToken($ctx, $m[1]) ?? throw invalidToken('The identity token is invalid or expired');
    if ("https://$host/" !== $ctx->config->me && !in_array($host, $feed[1], true)) {
        Log::event('access.refused', ['feed' => $feed[0], 'host' => $host]);
        throw new HttpError(403, 'forbidden', "$host is not a member of this feed");
    }
}

/** Sets or removes the access of a link to one of the owner's feeds. Returns whether the link changed. */
function setLinkAccess(object $link, bool $restricted): bool
{
    $props = ($link->properties ?? null) instanceof \stdClass ? $link->properties : new \stdClass();
    if (($props->{ACCESS_PROP} ?? null) === ($restricted ? 'restricted' : null))
        return false;
    if ($restricted)
        $props->{ACCESS_PROP} = 'restricted';
    else
        unset($props->{ACCESS_PROP});
    $link->properties = $props;
    if (!(array) $props)
        unset($link->properties);
    return true;
}

/**
 * Brings the access of a feed's links in host-meta.json up to date (Restricted Feeds "In host-meta.json"), whoever
 * added them. The links don't protect the feed, so a host-meta.json that can't be changed doesn't make the write of the
 * feed fail.
 */
function announceAccess(Ctx $ctx, string $path, bool $restricted): void
{
    try {
        modifyHostMeta($ctx, function (object $doc) use ($ctx, $path, $restricted) {
            $changed = false;
            foreach ($doc->links ?? [] as $l)
                if ($l instanceof \stdClass && linkRel($l) === FEED_REL && is_string($l->href ?? null) && pathFromPublicUrl($l->href, $ctx->config) === $path)
                    $changed = setLinkAccess($l, $restricted) || $changed;
            return $changed;
        }, false);
    } catch (\Throwable $e) {
        Log::event('host-meta.access-failed', ['path' => $path, 'error' => $e->getMessage()]);
    }
}

/**
 * Before a restricted feed file is deleted, under the storage lock: deletes its archives, its comment feeds, and what the
 * server stored about reactions and shares. Without the feed file, nobody else could read them.
 */
function deleteRestrictedFiles(Ctx $ctx, string $path): void
{
    if (!isFeedPath($path, $ctx->config) || readersOfText($ctx->files->read($path)) === null)
        return;
    $dir = substr($path, 0, -5);
    // The directories of the main feed also hold those of the named feeds: only the files directly in them are this feed's.
    foreach (feedFiles($ctx, $path) as $f)
        $ctx->files->delete($f);
    foreach ([REACTIONS_DIR . "$dir/" => '/^\d+\.json$/D', SHARES_DIR . "$dir/" => '/^\d+\.json$/D'] as $d => $name)
        foreach (@scandir($ctx->files->abs(rtrim($d, '/'))) ?: [] as $f)
            if (preg_match($name, $f))
                $ctx->files->delete($d . $f);
    $ctx->files->deleteDir("$dir/comments/");
}
