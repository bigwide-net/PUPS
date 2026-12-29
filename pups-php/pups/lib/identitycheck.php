<?php

namespace Pups;

/*
 * Checking the identity tokens of others (Identity Tokens "Checking a token"), for restricted feeds. The keys come from
 * the host-meta.json of the token's domain and the JWK Set it names, and are kept in data/identity-cache.json. The
 * servers in TypeScript share the same rules in pups-ui's identity-check.ts.
 */

/** Seconds of clock skew. */
const IDENTITY_SKEW = 60;
/** Lifetimes that Identity Tokens allows, in seconds: without a scope, and of a read token. */
const IDENTITY_MAX_TTL = 300;
const IDENTITY_MAX_READ_TTL = 86_400;
/** How long keys are kept (ms): as their HTTP headers say, but within these limits. */
const IDENTITY_MIN_KEEP = 300_000;
const IDENTITY_MAX_KEEP = 3600_000;
/** How long a domain without usable keys is remembered. */
const IDENTITY_FAILURE_KEEP = 60_000;
/** After a token with an unknown `kid`, the keys are fetched again at most this often. */
const IDENTITY_REFETCH = 300_000;
/** Discoveries started per minute, over all domains: nobody can use the server to flood others with requests. */
const IDENTITY_DISCOVERIES = 60;
const IDENTITY_MAX_CACHED = 500;
/** Seconds after which a discovery starts no further request. */
const IDENTITY_DEADLINE = 10;

/** GET of host-meta.json files and JWK Sets: HTTPS from public addresses, 5 seconds, 64 KB. */
function identityHttp(Config $c): callable
{
    return fn(string $url) => httpRequest('GET', $url, ['Accept' => 'application/json'], '', ['publicOnly' => !$c->allowPrivateClients, 'extraCa' => $c->extraCa]);
}

/** Fetches a JSON document over HTTPS, with at most 3 redirects. Returns [document, how long it may be kept (ms)]. Throws. */
function identityJson(Ctx $ctx, string $url, float $deadline): array
{
    $c = $ctx->config;
    // What this server serves itself, it never fetches.
    if ($url === "$c->origin/.well-known/host-meta.json")
        return [json_decode(json_encode(currentHostMeta($ctx)['doc']), true), 0];
    if ($url === $c->base . JWKS_PATH)
        return [jwkSet(signingKey($ctx)), 0];
    for ($i = 0; $i <= MAX_REDIRECTS; $i++) {
        if (!str_starts_with(strtolower($url), 'https://') || microtime(true) > $deadline)
            throw new \RuntimeException('not an https URL, or too slow');
        $r = ($ctx->identityHttp)($url);
        $location = $r['headers']['location'] ?? null;
        if ($r['status'] >= 300 && $r['status'] < 400 && is_string($location)) {
            $url = resolveUrl($url, $location);
            continue;
        }
        if ($r['status'] !== 200 || !is_string($r['body']))
            throw new \RuntimeException("HTTP $r[status], or too large");
        $cc = $r['headers']['cache-control'] ?? '';
        $age = !preg_match('/no-store|no-cache/i', $cc) && preg_match('/max-age=(\d{1,9})/i', $cc, $m) ? (int) $m[1] * 1000 : 0;
        return [json_decode($r['body'], true, 32, JSON_THROW_ON_ERROR), min(IDENTITY_MAX_KEEP, max(IDENTITY_MIN_KEEP, $age))];
    }
    throw new \RuntimeException('too many redirects');
}

/** Fetches a domain's issuer and keys (Identity Tokens "Announcing the keys"): ['issuer' (null if there are none), 'keys' (kid => [n, e]), 'at', 'until']. */
function discoverIdentity(Ctx $ctx, string $host): array
{
    $now = $ctx->now();
    try {
        $deadline = microtime(true) + IDENTITY_DEADLINE;
        [$meta, $keep] = identityJson($ctx, "https://$host/.well-known/host-meta.json", $deadline);
        $link = null;
        foreach (is_array($meta['links'] ?? null) ? $meta['links'] : [] as $l)
            if (is_array($l) && ($l['rel'] ?? null) === IDENTITY_KEYS_REL) {
                $link = $l;
                break;
            }
        $issuer = $link['properties'][ISSUER_PROP] ?? null;
        $href = $link['href'] ?? null;
        if (!is_string($issuer) || $issuer === '' || !is_string($href) || !str_starts_with(strtolower($href), 'https://'))
            throw new \RuntimeException('no link to identity keys');
        [$set, $keepKeys] = identityJson($ctx, $href, $deadline);
        $keys = [];
        foreach (array_slice(is_array($set['keys'] ?? null) ? $set['keys'] : [], 0, 20) as $k)
            if (is_array($k) && ($k['kty'] ?? null) === 'RSA' && is_string($k['kid'] ?? null) && is_string($k['n'] ?? null) && is_string($k['e'] ?? null)
                    && strlen($k['e']) <= 8 && ($k['use'] ?? 'sig') === 'sig' && ($k['alg'] ?? 'RS256') === 'RS256')
                $keys["k:$k[kid]"] ??= [$k['n'], $k['e']];
        return ['issuer' => $issuer, 'keys' => $keys, 'at' => $now, 'until' => $now + min($keep, $keepKeys)];
    } catch (\Throwable $e) {
        Log::event('identity.discovery-failed', ['host' => $host, 'error' => $e->getMessage()]);
        return ['issuer' => null, 'keys' => [], 'at' => $now, 'until' => $now + IDENTITY_FAILURE_KEEP];
    }
}

/** The issuer and keys of a domain, from the cache, or fetched, also if they are old and lack the key `kid`. Throws 429. */
function identityOf(Ctx $ctx, string $host, string $kid): array
{
    if ("https://$host" === $ctx->config->origin)
        return discoverIdentity($ctx, $host);
    $file = $ctx->config->dataDir . '/identity-cache.json';
    $read = fn() => json_decode(@file_get_contents($file) ?: '{}', true) ?: [];
    $now = $ctx->now();
    $known = $read()['hosts'][$host] ?? null;
    if ($known && $known['until'] > $now && ($known['issuer'] === null || isset($known['keys']["k:$kid"]) || $now - $known['at'] < IDENTITY_REFETCH))
        return $known;
    $write = fn(array $cache) => writeAtomic($file, json_encode($cache, JSON_FLAGS));
    $ctx->state->locked(function () use ($read, $write, $now) {
        $cache = $read();
        $minute = intdiv($now, 60_000);
        $started = ($cache['minute'] ?? null) === $minute ? $cache['started'] : 0;
        if ($started >= IDENTITY_DISCOVERIES)
            throw new HttpError(429, 'rate_limited', 'Too many domains to check; try again in a minute', ['Retry-After' => '60']);
        $write(['minute' => $minute, 'started' => $started + 1] + $cache);
    });
    // Not under the lock: other requests go on while the domain answers.
    $fresh = discoverIdentity($ctx, $host);
    $ctx->state->locked(function () use ($read, $write, $host, $fresh, $now) {
        $cache = $read();
        $hosts = array_filter($cache['hosts'] ?? [], fn($k) => $k['until'] > $now);
        unset($hosts[$host]);
        $write(['hosts' => array_slice($hosts, -(IDENTITY_MAX_CACHED - 1), null, true) + [$host => $fresh]] + $cache);
    });
    return $fresh;
}

/**
 * Checks an identity token, the cheap checks first, so that a bad token never makes the server fetch anything. Returns
 * the domain that acts, or null for a token that isn't valid. Tokens with the scope `read` are for GET and HEAD of feeds
 * only; the caller sees to that. Throws 429 if there are too many unknown domains.
 */
function checkIdentityToken(Ctx $ctx, string $token): ?string
{
    $c = $ctx->config;
    $parts = explode('.', $token);
    if (strlen($token) > Limits::HEADER || count($parts) !== 3 || !function_exists('openssl_verify'))
        return null;
    $header = json_decode(fromB64url($parts[0]) ?? '', true, 8);
    $claims = json_decode(fromB64url($parts[1]) ?? '', true, 8);
    $signature = fromB64url($parts[2]);
    if (!is_array($header) || !is_array($claims) || !$signature)
        return null;
    $text = fn(mixed $v) => is_string($v) && $v !== '';
    $kid = $header['kid'] ?? null;
    if (!$text($header['typ'] ?? null) || !preg_match('#^(application/)?at\+jwt$#Di', $header['typ']) || ($header['alg'] ?? null) !== 'RS256' || !$text($kid)
            || array_key_exists('crit', $header))
        return null;
    if (($claims['aud'] ?? null) !== $c->origin)
        return null;
    $seconds = $ctx->now() / 1000;
    $number = fn(mixed $v) => is_int($v) || is_float($v);
    ['iat' => $iat, 'exp' => $exp, 'nbf' => $nbf] = $claims + ['iat' => null, 'exp' => null, 'nbf' => null];
    if (!$number($iat) || !$number($exp) || $exp <= $seconds - IDENTITY_SKEW || $iat > $seconds + IDENTITY_SKEW || ($number($nbf) && $nbf > $seconds + IDENTITY_SKEW))
        return null;
    $read = array_key_exists('scope', $claims);
    if ($read && $claims['scope'] !== 'read' || $exp - $iat > ($read ? IDENTITY_MAX_READ_TTL : IDENTITY_MAX_TTL))
        return null;
    if (!$text($claims['iss'] ?? null) || !$text($claims['client_id'] ?? null) || !$text($claims['jti'] ?? null) || !$text($claims['sub'] ?? null)
            || !preg_match('#^https://([^/]+)/$#D', $claims['sub'], $m))
        return null;
    $host = $m[1];
    // The server's own domain is good as it is, also with a port in a test installation.
    if (!isDomain($host) && $claims['sub'] !== $c->me)
        return null;

    $known = identityOf($ctx, $host, $kid);
    $key = $known['keys']["k:$kid"] ?? null;
    if ($known['issuer'] !== $claims['iss'] || !$key || !($n = fromB64url($key[0])) || !($e = fromB64url($key[1])) || strlen($n) > 1025)
        return null;
    try {
        [, $pem] = coseToKey([1 => 3, 3 => -257, -1 => $n, -2 => $e]);
        $public = openssl_pkey_get_public($pem);
        return $public && openssl_pkey_get_details($public)['bits'] >= 2048
            && openssl_verify("$parts[0].$parts[1]", $signature, $public, OPENSSL_ALGO_SHA256) === 1 ? $host : null;
    } catch (\Throwable) {
        return null;
    }
}
