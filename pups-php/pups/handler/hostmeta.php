<?php

namespace Pups;

/**
 * host-meta.json is the domain's index and the source of truth (PUPS "Editing
 * host-meta.json"): PUPS keeps no separate registry, never touches the owner's links, and
 * changes the file only under the storage lock, checking that it is unchanged before writing.
 * It lives in the storage directory at .well-known/host-meta.json, so the owner can edit it.
 *
 * Documents are handled as stdClass objects, so that `{}` stays `{}` when written back.
 */

const MAX_LINKS = 1000;
const MAX_APPDATA_LINKS = 10;
const MAX_TITLES = 20;
/** At most this many named links of the profile. */
const MAX_PROFILE_LINKS = 50;
/** The named links of the profile (Site Profiles "Links"): the only links apps may point to other sites. */
const WEB_LINK_REL = 'https://bigwide.net/ns/web-link';
const PROFILE_LINK_REL = 'https://bigwide.net/ns/profile-link';
/** host-meta.json may be edited by hand; larger files are neither read nor changed. */
const MAX_HOST_META_BYTES = 1024 * 1024;

/**
 * Rels nobody may register through PUPS: discovery and identity relations. The link with IDENTITY_KEYS_REL names the
 * keys that sign the owner's identity tokens: an app that could add one could sign in as the owner anywhere. The links
 * for moving to another domain could lead the owner's followers away (Site Profiles).
 */
const RESERVED_RELS = [
    PUPS_REL, IDENTITY_KEYS_REL, BACKUP_REL, FORMER_PROFILE_REL, 'http://webfinger.net/rel/profile-page', 'http://webfinger.net/rel/avatar', 'me', 'self', 'lrdd',
    'authorization_endpoint', 'token_endpoint', 'indieauth-metadata', 'micropub', 'openid', 'openid2.provider',
    'http://openid.net/specs/connect/1.0/issuer',
];

/** The link to the JWK Set, through which servers that check an identity token find the keys (Identity Tokens "Announcing the keys"). */
function identityLink(Config $c): object
{
    return (object) ['rel' => IDENTITY_KEYS_REL, 'type' => 'application/jwk-set+json', 'href' => $c->base . JWKS_PATH,
        'properties' => (object) [ISSUER_PROP => $c->issuer]];
}

/**
 * The generated host-meta.json: the profile type, the PUPS link, the link to the keys of the identity tokens,
 * and the mention link of the built-in receiver (Mentions).
 */
function defaultHostMeta(Config $c): object
{
    return (object) [
        ...($c->profileType !== null ? ['properties' => (object) [PROFILE_TYPE_PROP => $c->profileType]] : []),
        'links' => [
            (object) ['rel' => PUPS_REL, 'type' => 'application/json', 'href' => $c->configUrl],
            ...($c->identityTokens ? [identityLink($c)] : []),
            ...($c->mentions ? [mentionLink($c)] : []),
        ],
    ];
}

/**
 * Adds the link to the keys of the identity tokens to a stored host-meta.json, once. A link with this rel that is there
 * already stays, also one to another issuer, and if the owner removes the link later, it stays removed. Without a
 * stored file, the generated one contains it (defaultHostMeta()).
 */
function ensureIdentityLink(Ctx $ctx): void
{
    $c = $ctx->config;
    $marker = "$c->dataDir/identity-link.json";
    if (!$c->identityTokens || is_file($marker))
        return;
    try {
        modifyHostMeta($ctx, function (object $doc) use ($c) {
            foreach ($doc->links ?? [] as $l)
                if (is_object($l) && ($l->rel ?? null) === IDENTITY_KEYS_REL)
                    return false;
            $doc->links = [...($doc->links ?? []), identityLink($c)];
            return true;
        }, false);
        writeAtomic($marker, json_encode(['href' => $c->base . JWKS_PATH, 'at' => gmdate('c')], JSON_FLAGS), 0644);
    } catch (\Throwable $e) {
        Log::event('host-meta.identity-link-failed', ['error' => $e->getMessage()]);
    }
}

/**
 * Sets the configured profile type in a stored host-meta.json, once per value of 'profile_type':
 * if the owner changes it later, that stays until the setting changes. Without a stored file,
 * the generated one contains it (defaultHostMeta()).
 */
function ensureProfileType(Ctx $ctx): void
{
    $c = $ctx->config;
    $marker = "$c->dataDir/profile-type.json";
    if ($c->profileType === null || (json_decode((string) @file_get_contents($marker), true)['type'] ?? null) === $c->profileType)
        return;
    try {
        modifyHostMeta($ctx, function (object $doc) use ($c) {
            $doc->properties ??= new \stdClass();
            if (($doc->properties->{PROFILE_TYPE_PROP} ?? null) === $c->profileType)
                return false;
            $doc->properties->{PROFILE_TYPE_PROP} = $c->profileType;
            return true;
        }, false);
        writeAtomic($marker, json_encode(['type' => $c->profileType, 'at' => gmdate('c')], JSON_FLAGS), 0644);
    } catch (\Throwable $e) {
        Log::event('host-meta.profile-type-failed', ['error' => $e->getMessage()]);
    }
}

/** Gives the links of a stored host-meta.json with the former rel of the pages the new one, in their places, once. */
function ensurePagesRel(Ctx $ctx): void
{
    $marker = "{$ctx->config->dataDir}/pages-rel.json";
    if (is_file($marker))
        return;
    try {
        modifyHostMeta($ctx, function (object $doc) {
            $changed = false;
            foreach ($doc->links ?? [] as $l)
                if (is_object($l) && ($l->rel ?? null) === LEGACY_PAGES_REL) {
                    $l->rel = PAGES_REL;
                    $changed = true;
                }
            return $changed;
        }, false);
        writeAtomic($marker, json_encode(['rel' => PAGES_REL, 'at' => gmdate('c')], JSON_FLAGS), 0644);
    } catch (\Throwable $e) {
        Log::event('host-meta.pages-rel-failed', ['error' => $e->getMessage()]);
    }
}

/** A link's rel, the former name of a relation as its new one (links not yet changed by ensurePagesRel()). */
function linkRel(mixed $l): mixed
{
    return is_object($l) ? currentRel($l->rel ?? null) : null;
}

/** The stored host-meta.json: ['text', 'etag'], or null. */
function readHostMeta(Ctx $ctx): ?array
{
    $info = $ctx->files->stat(HOST_META_PATH);
    if ($info && $info['size'] > MAX_HOST_META_BYTES)
        throw new HttpError(409, 'invalid_host_meta', 'host-meta.json is larger than ' . MAX_HOST_META_BYTES . ' bytes');
    return $info ? ['text' => file_get_contents($info['abs']), 'etag' => $info['etag']] : null;
}

function parseHostMeta(string $text): object
{
    try {
        $doc = json_decode($text, false, 64, JSON_THROW_ON_ERROR);
    } catch (\JsonException $e) {
        throw new \UnexpectedValueException("host-meta.json is not valid JSON ({$e->getMessage()})");
    }
    if (!$doc instanceof \stdClass)
        throw new \UnexpectedValueException('host-meta.json is not a JSON object');
    if (isset($doc->links) && !is_array($doc->links))
        throw new \UnexpectedValueException('links in host-meta.json is not an array');
    if (isset($doc->properties) && !$doc->properties instanceof \stdClass)
        throw new \UnexpectedValueException('properties in host-meta.json is not an object');
    return $doc;
}

/** The current document for display: ['doc', 'stored', 'error']. */
function currentHostMeta(Ctx $ctx): array
{
    try {
        $stored = readHostMeta($ctx);
        return ['doc' => $stored ? parseHostMeta($stored['text']) : defaultHostMeta($ctx->config), 'stored' => (bool) $stored, 'error' => null];
    } catch (HttpError | \UnexpectedValueException $e) {
        return ['doc' => (object) [], 'stored' => true, 'error' => $e->getMessage()];
    }
}

/**
 * Read-modify-write under the storage lock. `fn` changes the document and returns whether it
 * changed. Just before writing, the file is checked once more, in case the owner edited it
 * in between (an editor doesn't take our lock).
 */
function modifyHostMeta(Ctx $ctx, callable $fn, bool $createIfMissing = true): void
{
    $ctx->files->locked(function () use ($ctx, $fn, $createIfMissing) {
        for ($attempt = 0; $attempt < 5; $attempt++) {
            $stored = readHostMeta($ctx);
            if (!$stored && !$createIfMissing)
                return;
            try {
                $doc = $stored ? parseHostMeta($stored['text']) : defaultHostMeta($ctx->config);
            } catch (\UnexpectedValueException $e) {
                throw new HttpError(409, 'invalid_host_meta', "host-meta.json can't be changed: {$e->getMessage()}");
            }
            if (!$fn($doc))
                return;
            if (($ctx->files->stat(HOST_META_PATH)['etag'] ?? null) !== ($stored['etag'] ?? null))
                continue;
            $ctx->files->write(HOST_META_PATH, json_encode($doc, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE));
            Log::event('host-meta.written', ['links' => count($doc->links ?? []), 'properties' => count((array) ($doc->properties ?? []))]);
            return;
        }
        throw new HttpError(409, 'conflict', 'host-meta.json changed concurrently; try again');
    });
}

function linkOwner(mixed $l): ?string
{
    $owner = is_object($l) && isset($l->properties) && is_object($l->properties) ? ($l->properties->{PUPS_CLIENT_PROP} ?? null) : null;
    return is_string($owner) ? $owner : null;
}

/**
 * An http(s) URL in canonical form, as stored in host-meta.json: lowercase scheme and host,
 * no default port, characters outside the URL syntax percent-encoded. Throws 400.
 */
function canonicalHref(mixed $href): string
{
    $fail = new HttpError(400, 'invalid_request', 'href must be an http(s) URL without control or invisible characters');
    if (!is_string($href) || strlen($href) > Limits::URL || hasUnsafeChars($href) || str_contains($href, '\\')
            || !preg_match('#^(https?)://([^/?\#@]+)(/[^?\#]*)?(\?[^\#]*)?(\#.*)?$#Dis', $href, $m))
        throw $fail;
    $scheme = strtolower($m[1]);
    if (!preg_match('#^([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(?::(\d{1,5}))?$#D', $m[2], $hm))
        throw $fail;
    $host = strtolower($hm[1]);
    $port = $hm[2] ?? '';
    $port = $port === '' || ($scheme === 'https' && $port === '443') || ($scheme === 'http' && $port === '80') ? '' : ':' . (int) $port;
    $path = ($m[3] ?? '') === '' ? '/' : $m[3];
    if (preg_match('#/(\.|%2e){1,2}(/|$)#i', $path))
        throw $fail;
    $encode = fn(string $s, string $keep) => preg_replace_callback('`%(?![0-9A-Fa-f]{2})|[^' . $keep . '%]`',
        fn($c) => rawurlencode($c[0]), $s);
    return "$scheme://$host$port" . $encode($path, URL_CHARS)
        . (isset($m[4]) && $m[4] !== '' ? '?' . $encode(substr($m[4], 1), URL_CHARS . '?') : '')
        . (isset($m[5]) && $m[5] !== '' ? '#' . $encode(substr($m[5], 1), URL_CHARS . '?#') : '');
}

function relOnClientHost(string $rel, string $clientHost): bool
{
    if (!preg_match('#^https?://([a-z0-9.-]+)(?:[/?\#]|$)#D', $rel, $m))
        return false;
    $h = $m[1];
    return $h === $clientHost || $h === "www.$clientHost" || (str_starts_with($clientHost, 'www.') && $h === substr($clientHost, 4));
}

/** Maps an href to a path inside the grant's write scope, never a private one, or throws 403. */
function ownFile(mixed $href, array $grant, Config $c): string
{
    if (!is_string($href) || strlen($href) > Limits::URL)
        throw new HttpError(400, 'invalid_request', 'href must be a URL');
    $path = pathFromPublicUrl($href, $c);
    if (!$path)
        throw new HttpError(403, 'insufficient_scope', 'href must be the public URL of a file on this server');
    if (isPrivate($path))
        throw new HttpError(403, 'forbidden', "Private files can't be linked: they have no public URL");
    requireScope($grant, $path);
    return $path;
}

/** `titles` of a request (RFC 7033: a language tag or "default" → a title), or null. */
function linkTitles(mixed $titles): ?object
{
    if ($titles === null)
        return null;
    if (!is_array($titles) || ($titles && array_is_list($titles)) || count($titles) > MAX_TITLES)
        throw new HttpError(400, 'invalid_request', 'titles must map at most ' . MAX_TITLES . ' language tags or "default" to titles of at most 255 characters');
    foreach ($titles as $k => $v)
        if (!preg_match('/^(default|[A-Za-z]{1,8}(-[A-Za-z0-9]{1,8})*)$/D', (string) $k) || !is_string($v)
                || !preg_match('/^.{1,255}$/Dsu', $v) || hasUnsafeChars($v))
            throw new HttpError(400, 'invalid_request', 'titles must map at most ' . MAX_TITLES . ' language tags or "default" to titles of at most 255 characters');
    return $titles ? (object) $titles : null;
}

/** `properties` of a request: only the declared link properties of the well-known path. */
function linkProperties(mixed $props, array $allowed): array
{
    if ($props === null)
        return [];
    if (!is_array($props) || ($props && array_is_list($props)))
        throw new HttpError(400, 'invalid_request', 'properties must be an object');
    foreach ($props as $k => $v) {
        // The access of a feed is the server's to announce (Restricted Feeds), and what it replaces the owner's (Site Profiles).
        if (!in_array((string) $k, $allowed, true) || $k === ACCESS_PROP || $k === REPLACES_PROP)
            throw new HttpError(403, 'property_not_allowed', 'The link property ' . substr((string) $k, 0, 512) . ' is not allowed for this link');
        if (!is_string($v) || $v === '' || strlen($v) > 2048 || hasUnsafeChars($v))
            throw new HttpError(400, 'invalid_request', 'Link property values must be non-empty strings of at most 2048 characters without control or invisible characters');
    }
    return $props;
}

/** The link `add` writes: rel, href, type, titles, and the link properties with the ownership marker. */
function newLink(string $rel, string $href, ?string $type, ?object $titles, array $props, string $clientId): object
{
    return (object) array_filter(['rel' => $rel, 'href' => $href, 'type' => $type, 'titles' => $titles,
        'properties' => (object) [...$props, PUPS_CLIENT_PROP => $clientId]], fn($v) => $v !== null);
}

/** `restricted`: the link is to a restricted feed, and gets the property that says so (Restricted Feeds). */
function addLink(object $doc, array $body, array $grant, Config $c, bool $restricted): bool
{
    $rel = $body['rel'] ?? null;
    $type = $body['type'] ?? null;
    $href = canonicalHref($body['href'] ?? null);
    if ($type !== null && (!is_string($type) || strlen($type) > 255))
        throw new HttpError(400, 'invalid_request', 'type must be a media type of at most 255 characters');
    if (!is_string($rel) || $rel === '' || strlen($rel) > 512 || hasUnsafeChars($rel))
        throw new HttpError(400, 'invalid_request', 'rel is required');
    if ($type !== null && !preg_match('#^[\w.+-]+/[\w.+-]+$#D', $type))
        throw new HttpError(400, 'invalid_request', 'type must be a media type');
    if (in_array($rel, RESERVED_RELS, true))
        throw new HttpError(403, 'rel_not_allowed', 'This link relation is reserved');
    $path = ownFile($href, $grant, $c);
    $doc->links ??= [];
    $prefix = appdataPrefix($grant['clientHost']);
    $appdata = covers($prefix, $path);
    $entry = null;
    if ($appdata) {
        if (!relOnClientHost($rel, $grant['clientHost']))
            throw new HttpError(403, 'rel_not_allowed', "Links to the app's own data must use a URI rel on {$grant['clientHost']}");
    } else {
        foreach ($c->wellKnown as $e)
            if (covers($e['path'], $path))
                $entry = $e;
        if (!$entry || !in_array($rel, $entry['rels'], true))
            throw new HttpError(403, 'rel_not_allowed', 'This rel is not allowed for this well-known path');
        if (in_array($rel, $entry['singleRels'], true))
            foreach ($doc->links as $l)
                if (linkRel($l) === $rel && ($l->href ?? null) !== $href)
                    throw new HttpError(409, 'conflict', 'This rel allows only one link, and one exists already');
    }
    $titles = linkTitles($body['titles'] ?? null);
    $props = linkProperties($body['properties'] ?? null, $entry['linkProperties'] ?? []) + ($restricted ? [ACCESS_PROP => 'restricted'] : []);
    foreach ($doc->links as $i => $l)
        if (linkRel($l) === $rel && ($l->href ?? null) === $href) {
            // The app's own link takes the request's type, titles and properties, but keeps what the owner says that it
            // replaces; anyone else's stays.
            if (linkOwner($l) !== $grant['clientId']) {
                if (isset($body['titles']) || isset($body['properties']))
                    throw new HttpError(409, 'conflict', "This link exists already and belongs to the owner or another app; it can't be changed");
                return false;
            }
            $changed = newLink($rel, $href, $type, $titles, $props, $grant['clientId']);
            if (isset($l->properties->{REPLACES_PROP}))
                $changed->properties->{REPLACES_PROP} = $l->properties->{REPLACES_PROP};
            foreach ($l as $k => $v)
                if (!in_array($k, ['rel', 'href', 'type', 'titles', 'properties'], true))
                    $changed->{$k} = $v;
            if (json_encode($changed) === json_encode($l))
                return false;
            $doc->links[$i] = $changed;
            return true;
        }
    if (count($doc->links) >= MAX_LINKS)
        throw new HttpError(413, 'limit_reached', 'host-meta.json has ' . MAX_LINKS . ' links already');
    if ($appdata && count(array_filter($doc->links, fn($l) => linkOwner($l) === $grant['clientId'] && is_string($l->href ?? null)
            && covers($prefix, pathFromPublicUrl($l->href, $c) ?? ''))) >= MAX_APPDATA_LINKS)
        throw new HttpError(413, 'limit_reached', 'At most ' . MAX_APPDATA_LINKS . " links to an app's own data");
    $doc->links[] = newLink($rel, $href, $type, $titles, $props, $grant['clientId']);
    return true;
}

/**
 * Puts the links of one rel into the order of `hrefs`, in the positions they occupy. `hrefs`
 * must name every link of the rel exactly once, the owner's and other apps' included.
 */
function orderLinks(object $doc, array $body, array $grant, Config $c): bool
{
    $rel = $body['rel'] ?? null;
    $hrefs = $body['hrefs'] ?? null;
    if (!is_string($rel) || $rel === '' || strlen($rel) > 512 || hasUnsafeChars($rel))
        throw new HttpError(400, 'invalid_request', 'rel is required');
    if (!is_array($hrefs) || !array_is_list($hrefs) || count($hrefs) > MAX_LINKS)
        throw new HttpError(400, 'invalid_request', 'hrefs must be an array of URLs');
    // Also if a well-known path declares it: the first link to the identity keys is the one that counts (Identity
    // Tokens).
    if (in_array($rel, RESERVED_RELS, true))
        throw new HttpError(403, 'rel_not_allowed', 'This link relation is reserved');
    $prefixes = writePrefixes($grant['scope']);
    if (!array_filter($c->wellKnown, fn($e) => in_array($rel, $e['rels'], true) && in_array($e['path'], $prefixes, true))
            && !(relOnClientHost($rel, $grant['clientHost']) && in_array(appdataPrefix($grant['clientHost']), $prefixes, true)))
        throw new HttpError(403, 'rel_not_allowed', 'The granted scopes allow no links of this rel');
    $wanted = array_map(fn($h) => canonicalHref($h), $hrefs);
    $links = $doc->links ?? [];
    $slots = array_keys(array_filter($links, fn($l) => linkRel($l) === $rel));
    $current = array_map(fn($i) => $links[$i]->href ?? null, $slots);
    if (count(array_unique($wanted)) !== count($wanted) || count($wanted) !== count($current)
            || array_filter($wanted, fn($h) => !in_array($h, $current, true)))
        throw new HttpError(409, 'conflict', 'hrefs must list every link of this rel exactly once; reread host-meta.json');
    $ordered = array_map(fn($h) => $links[$slots[array_search($h, $current, true)]], $wanted);
    $changed = false;
    foreach ($slots as $n => $i)
        if ($links[$i] !== $ordered[$n]) {
            $doc->links[$i] = $ordered[$n];
            $changed = true;
        }
    return $changed;
}

function removeLink(object $doc, array $body, array $grant): bool
{
    $rel = $body['rel'] ?? null;
    if (!is_string($rel) || strlen($rel) > 512)
        throw new HttpError(400, 'invalid_request', 'rel and href are required');
    $href = canonicalHref($body['href'] ?? null);
    $before = count($doc->links ?? []);
    if (isset($doc->links))
        $doc->links = array_values(array_filter($doc->links, fn($l) => !(linkRel($l) === $rel
            && ($l->href ?? null) === $href && linkOwner($l) === $grant['clientId'])));
    return count($doc->links ?? []) !== $before;
}

function isProfileLink(mixed $l): bool
{
    return is_object($l) && in_array($l->rel ?? null, [WEB_LINK_REL, PROFILE_LINK_REL], true);
}

/**
 * Replaces the named links of the profile (PUPS "Profile links"), web links and profile links in one list, whoever added
 * them. The only links that may lead to other sites: no other rel is accepted, and no other link touched. `previous` are
 * the hrefs the app has read; if they are others by now, nothing changes. A link that stays keeps its other members.
 */
function setProfileLinks(object $doc, array $body, array $grant): bool
{
    if (!in_array(PROFILE_LINKS_SCOPE, explode(' ', $grant['scope']), true))
        throw new HttpError(403, 'insufficient_scope', 'The grant has no ' . PROFILE_LINKS_SCOPE . ' scope');
    $wanted = $body['links'] ?? null;
    $previous = $body['previous'] ?? null;
    if (!is_array($wanted) || !array_is_list($wanted) || !is_array($previous) || !array_is_list($previous))
        throw new HttpError(400, 'invalid_request', 'links and previous must be arrays');
    if (count($wanted) > MAX_PROFILE_LINKS)
        throw new HttpError(413, 'limit_reached', 'At most ' . MAX_PROFILE_LINKS . ' links');
    $links = $doc->links ?? [];
    $current = array_values(array_filter($links, isProfileLink(...)));
    $next = [];
    foreach ($wanted as $w) {
        if (!is_array($w) || ($w && array_is_list($w)))
            throw new HttpError(400, 'invalid_request', 'links must be an array of objects');
        $rel = $w['rel'] ?? null;
        if (!in_array($rel, [WEB_LINK_REL, PROFILE_LINK_REL], true))
            throw new HttpError(403, 'rel_not_allowed', 'set-links takes only the rels ' . WEB_LINK_REL . ' and ' . PROFILE_LINK_REL);
        if (array_diff(array_keys($w), ['rel', 'href', 'titles']))
            throw new HttpError(400, 'invalid_request', 'A link may only have rel, href and titles');
        // Refuses a user name and password too.
        $href = canonicalHref($w['href'] ?? null);
        if ($rel === PROFILE_LINK_REL && !preg_match('#^https://([a-z0-9-]+\.)+[a-z][a-z0-9-]*/$#D', $href))
            throw new HttpError(400, 'invalid_request', 'The href of a profile link must be https://<domain>/');
        if (isset($next["$rel $href"]))
            throw new HttpError(400, 'invalid_request', 'Each link may be listed only once');
        $link = (object) array_filter(['rel' => $rel, 'href' => $href, 'titles' => linkTitles($w['titles'] ?? null)], fn($v) => $v !== null);
        foreach ($current as $l)
            if ($l->rel === $rel && in_array($l->href ?? null, [$w['href'], $href], true)) {
                foreach ($l as $k => $v)
                    if (!in_array($k, ['rel', 'href', 'titles'], true))
                        $link->{$k} = $v;
                break;
            }
        $next["$rel $href"] = $link;
    }
    $next = array_values($next);
    if ($previous !== array_map(fn($l) => $l->href ?? null, $current))
        throw new HttpError(409, 'conflict', 'previous must list the hrefs of the current links in their order; reread host-meta.json');
    if (json_encode($next) === json_encode($current))
        return false;
    if (count($links) - count($current) + count($next) > MAX_LINKS)
        throw new HttpError(413, 'limit_reached', 'host-meta.json has ' . MAX_LINKS . ' links already');
    // At the place of the first one, so that all others keep their order.
    $out = [];
    foreach ($links as $l)
        if (!isProfileLink($l))
            $out[] = $l;
        elseif ($l === $current[0])
            array_push($out, ...$next);
    $doc->links = $current ? $out : [...$out, ...$next];
    return true;
}

/**
 * The granted well-known paths that declare the `property` of a request; without one, the request is refused.
 * @return array{string, array<array>}
 */
function propertyEntries(array $body, array $grant, Config $c): array
{
    $property = $body['property'] ?? null;
    if (!is_string($property) || $property === '' || strlen($property) > 512 || hasUnsafeChars($property))
        throw new HttpError(400, 'invalid_request', 'property must be a URI of at most 512 characters');
    if (str_starts_with($property, PUPS_PROP_PREFIX))
        throw new HttpError(403, 'property_not_allowed', "PUPS's own properties can't be changed");
    if ($property === REDIRECT_PROFILE_PROP)
        throw new HttpError(403, 'property_not_allowed', 'Only the owner can move the profile to another domain');
    $prefixes = writePrefixes($grant['scope']);
    $entries = array_filter($c->wellKnown, fn($e) => in_array($property, $e['properties'], true) && in_array($e['path'], $prefixes, true));
    if (!$entries)
        throw new HttpError(403, 'property_not_allowed', 'This property is not allowed for the granted scopes');
    return [$property, $entries];
}

/**
 * Removes a property the app may also set, whoever set it, but only one of bigwide.net: those of other vocabularies are
 * the owner's to remove, even if the configuration declares them.
 */
function removeProperty(object $doc, array $body, array $grant, Config $c): bool
{
    [$property] = propertyEntries($body, $grant, $c);
    if (!str_starts_with($property, BIGWIDE_NS))
        throw new HttpError(403, 'property_not_allowed', 'Apps can only remove properties of ' . BIGWIDE_NS);
    if (!isset($doc->properties) || !property_exists($doc->properties, $property))
        return false;
    unset($doc->properties->{$property});
    if (!(array) $doc->properties)
        unset($doc->properties);
    return true;
}

function setProperty(object $doc, array $body, array $grant, Config $c): bool
{
    [$property, $entries] = propertyEntries($body, $grant, $c);
    $value = $body['value'] ?? null;
    if (!is_string($value) || $value === '' || strlen($value) > 2048 || hasUnsafeChars($value))
        throw new HttpError(400, 'invalid_request', 'value must be a non-empty string of at most 2048 characters without control or invisible characters');
    if (array_filter($entries, fn($e) => in_array($property, $e['urlProperties'], true)))
        ownFile($value, $grant, $c);
    $doc->properties ??= new \stdClass();
    if (($doc->properties->{$property} ?? null) === $value)
        return false;
    $doc->properties->{$property} = $value;
    return true;
}

/**
 * After a grant was revoked and the app has no other grant: remove its links to its own
 * data. Its well-known links stay (the files stay too) and become the owner's.
 * Properties are never removed.
 */
function onGrantRevoked(string $clientId, Ctx $ctx): void
{
    if ($ctx->state->clientHasGrant($clientId))
        return;
    try {
        modifyHostMeta($ctx, function (object $doc) use ($clientId, $ctx) {
            $changed = false;
            $doc->links = array_values(array_filter($doc->links ?? [], function ($l) use ($clientId, $ctx, &$changed) {
                if (linkOwner($l) !== $clientId)
                    return true;
                $changed = true;
                $path = is_string($l->href ?? null) ? pathFromPublicUrl($l->href, $ctx->config) : null;
                if ($path && str_starts_with($path, '/appdata/'))
                    return false;
                unset($l->properties->{PUPS_CLIENT_PROP});
                if (!(array) $l->properties)
                    unset($l->properties);
                return true;
            }));
            return $changed;
        }, false);
    } catch (\Throwable $e) {
        // An invalid host-meta.json must not make revocation fail.
        Log::event('host-meta.cleanup-failed', ['clientId' => $clientId, 'error' => $e->getMessage()]);
    }
}

/** POST <host_meta_endpoint>: apps add, change, remove and order links and set and remove properties in host-meta.json. */
function hostMetaEndpoint(Request $req, Ctx $ctx): Response
{
    if ($req->method !== 'POST')
        throw methodNotAllowed('POST, OPTIONS');
    $grant = authenticate($req, $ctx);
    $raw = $req->body(Limits::JSON_BYTES);
    if ($raw === null)
        throw new HttpError(413, 'too_large', 'The request body is larger than ' . Limits::JSON_BYTES . ' bytes');
    $body = json_decode($raw, true, 16);
    if (!is_array($body) || ($body && array_is_list($body)))
        throw new HttpError(400, 'invalid_request', 'The body must be a JSON object');
    Log::event('host-meta.request', ['client' => $grant['clientId'], 'grant' => $grant['id'], 'body' => $body]);
    $action = $body['action'] ?? null;
    if (isset($body['rel']))
        $body['rel'] = currentRel($body['rel']);
    switch (is_string($action) && strlen($action) <= Limits::SHORT ? $action : null) {
        case 'add':
            $path = ($body['rel'] ?? null) === FEED_REL && is_string($body['href'] ?? null) ? pathFromPublicUrl($body['href'], $ctx->config) : null;
            modifyHostMeta($ctx, fn($doc) => addLink($doc, $body, $grant, $ctx->config, $path !== null && restrictedFeed($path, $ctx) !== null));
            return json(['ok' => true], 201);
        case 'remove':
            modifyHostMeta($ctx, fn($doc) => removeLink($doc, $body, $grant), false);
            return new Response(204);
        case 'set-property':
            modifyHostMeta($ctx, fn($doc) => setProperty($doc, $body, $grant, $ctx->config));
            return json(['ok' => true], 201);
        case 'remove-property':
            modifyHostMeta($ctx, fn($doc) => removeProperty($doc, $body, $grant, $ctx->config));
            return new Response(204);
        case 'order':
            modifyHostMeta($ctx, fn($doc) => orderLinks($doc, $body, $grant, $ctx->config));
            return new Response(204);
        case 'set-links':
            modifyHostMeta($ctx, fn($doc) => setProfileLinks($doc, $body, $grant));
            return new Response(204);
        default:
            throw new HttpError(400, 'invalid_request', 'action must be add, remove, set-property, remove-property, order or set-links');
    }
}
