<?php

namespace Pups;

/*
 * Encrypted submissions: the author publishes a comment encrypted, and sends the key in the webmention as
 * `source_key`. The author feed is a JWE (RFC 7516) in the flattened JSON serialization, with the key used directly
 * (`alg: dir`) and AES-256-GCM. Kept feeds whose comments come to this server announce it in `_submissions.encryption`.
 */

/** The one content encryption algorithm of Encrypted Submissions, by its JWE name. */
const FEED_ENCRYPTION = 'A256GCM';

/** Whether this server can decrypt submissions: it needs openssl with AES-GCM, and HTTPS, since the key is in the webmention. */
function decryptsFeeds(Config $c): bool
{
    return str_starts_with($c->base, 'https:') && function_exists('openssl_decrypt') && in_array('aes-256-gcm', openssl_get_cipher_methods(), true);
}

/** Whether `v` is a key as `source_key` has it: 32 bytes in base64url without padding. */
function isSourceKey(mixed $v): bool
{
    return is_string($v) && preg_match('/^[A-Za-z0-9_-]{43}$/D', $v) === 1 && strlen(fromB64url($v) ?? '') === 32;
}

/** The members of a JWE in the flattened JSON serialization, or null if `body` isn't one. */
function parseJwe(string $body): ?array
{
    $j = json_decode($body, true, 8);
    return is_array($j) && is_string($j['protected'] ?? null) && is_string($j['ciphertext'] ?? null) && !isset($j['version']) ? $j : null;
}

/**
 * The feed in the document at `url`: `body` as it is, or decrypted with `key`. Throws FetchError with a failure code of
 * Encrypted Submissions if it can't be decrypted, or if there is a key without encryption or encryption without a key.
 */
function decryptedBody(string $url, string $body, ?string $key): string
{
    $jwe = parseJwe($body);
    if ($jwe === null && $key === null)
        return $body;
    if ($jwe === null)
        throw new FetchError("$url isn't encrypted, but the webmention has a source_key", null, 'decryption-failed');
    if ($key === null)
        throw new FetchError("$url is encrypted, and the webmention has no source_key", null, 'source-key-missing');
    $unsupported = new FetchError("$url is encrypted in a way that this server doesn't support", null, 'encryption-unsupported');
    if (array_diff(array_keys($jwe), ['protected', 'iv', 'ciphertext', 'tag']))
        throw $unsupported;
    $header = json_decode(fromB64url($jwe['protected']) ?? '', true, 8);
    if (!is_array($header) || ($header['alg'] ?? null) !== 'dir' || ($header['enc'] ?? null) !== FEED_ENCRYPTION || isset($header['zip']) || isset($header['crit']))
        throw $unsupported;
    [$iv, $ciphertext, $tag] = array_map(fn($k) => is_string($jwe[$k] ?? null) ? fromB64url($jwe[$k]) : null, ['iv', 'ciphertext', 'tag']);
    // openssl_decrypt() accepts shorter tags, which are easier to forge: the length must be checked here.
    $text = strlen($iv ?? '') === 12 && strlen($tag ?? '') === 16 && $ciphertext !== null
        ? openssl_decrypt($ciphertext, 'aes-256-gcm', fromB64url($key), OPENSSL_RAW_DATA, $iv, $tag, $jwe['protected']) : false;
    if ($text === false)
        throw new FetchError("$url can't be decrypted with the source_key", null, 'decryption-failed');
    return $text;
}

/** Sets `encryption` in the `_submissions` of a feed whose comments come to this server: only the server knows whether it can decrypt them. */
function withEncryption(\stdClass $submissions, Config $c): \stdClass
{
    $s = clone $submissions;
    unset($s->encryption);
    if (decryptsFeeds($c))
        $s->encryption = [FEED_ENCRYPTION];
    return $s;
}

/** Lets the feed files that exist say whether this server decrypts submissions: once, and again if that changes. */
function ensureEncryption(Ctx $ctx): void
{
    $c = $ctx->config;
    $marker = "$c->dataDir/encryption.json";
    $now = json_encode(['encryption' => decryptsFeeds($c) ? [FEED_ENCRYPTION] : []]);
    if (!$c->comments || @file_get_contents($marker) === $now)
        return;
    try {
        writeAtomic($marker, $now, 0644);
        rewriteFeedFiles($ctx);
    } catch (\Throwable $e) {
        Log::event('feeds.encryption-failed', ['error' => $e->getMessage()]);
    }
}
