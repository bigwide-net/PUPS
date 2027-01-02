<?php

namespace Pups;

function endpoints(Config $c): array
{
    return [
        'authorization_endpoint' => "$c->base/oauth/authorize",
        'token_endpoint' => "$c->base/oauth/token",
        'revocation_endpoint' => "$c->base/oauth/revoke",
    ];
}

/** The largest upload this installation accepts: the setting, and PHP's post_max_size if writes go through POST. */
function maxUploadBytes(Config $c): int
{
    $post = iniBytes(ini_get('post_max_size') ?: '0');
    return $c->postFallback && $post ? min($c->maxUploadBytes, $post) : $c->maxUploadBytes;
}

/** An ini size like `8M` in bytes. */
function iniBytes(string $v): int
{
    $n = (int) $v;
    return match (strtolower(substr(trim($v), -1))) { 'g' => $n << 30, 'm' => $n << 20, 'k' => $n << 10, default => $n };
}

/** The PUPS configuration document (PUPS "Configuration document"). */
function configDocument(Config $c, bool $hasOwner): array
{
    return [
        'issuer' => $c->issuer,
        ...endpoints($c),
        'storage_base' => $c->storageBase,
        'public_base' => $c->publicBase,
        'scopes_supported' => ['identify', 'write:/appdata/', PROFILE_LINKS_SCOPE, ...($c->identityTokens ? [IDENTITY_SCOPE] : [])],
        // The keys that check identity tokens. Servers that check a token find them through host-meta.json
        // (identityLink()); this field is for apps built for earlier versions, which look for it here.
        ...($c->identityTokens ? ['jwks_uri' => $c->base . JWKS_PATH] : []),
        // Private paths have nothing but `path`.
        'well_known_paths' => array_map(fn($e) => array_filter([
            'path' => $e['path'], 'url' => $e['url'], 'rels' => $e['rels'] ?: null, 'properties' => $e['properties'] ?: null,
            'link_properties' => $e['linkProperties'] ?: null,
        ], fn($v) => $v !== null), $c->wellKnown),
        'host_meta_endpoint' => "$c->base/pups/host-meta",
        // The host-meta endpoint has the action `remove-property`.
        'property_removal' => true,
        ...($c->postFallback ? ['post_endpoint' => "$c->base/pups/post"] : []),
        // The built-in receiver: clients learn here that the mention link in host-meta.json is this
        // server, and where to send comments on the owner's feeds (`_submissions.url`).
        ...($c->mentions ? ['mention_endpoint' => mentionUrl($c)] : []),
        ...($c->comments ? ['comment_endpoint' => commentUrl($c)] : []),
        // Feed files with the PUPS Feeds marker are kept by this server: it writes their archives, and takes items by
        // POST.
        'kept_feeds' => true,
        // Feeds can be restricted to a list of domains (Restricted Feeds).
        ...(restrictsFeeds($c) ? ['restricted_feeds' => true] : []),
        // No owner yet: apps say so, and their authorization request starts the setup.
        ...($hasOwner ? [] : ['setup_required' => true]),
        'max_upload_bytes' => maxUploadBytes($c),
        'spec_version' => SPEC_VERSION,
        // Which server this is, so that clients can recognize problems of one implementation or its hosting.
        'implementation' => ['name' => IMPLEMENTATION, 'version' => VERSION],
    ];
}

/** RFC 8414 metadata, for generic OAuth tooling. */
function oauthMetadata(Config $c): array
{
    return [
        'issuer' => $c->issuer,
        ...endpoints($c),
        'response_types_supported' => ['code'],
        'response_modes_supported' => ['query'],
        'grant_types_supported' => ['authorization_code', 'refresh_token', ...($c->identityTokens ? [TOKEN_EXCHANGE] : [])],
        ...($c->identityTokens ? ['jwks_uri' => $c->base . JWKS_PATH] : []),
        'code_challenge_methods_supported' => ['S256'],
        'token_endpoint_auth_methods_supported' => ['none'],
        'revocation_endpoint_auth_methods_supported' => ['none'],
        'authorization_response_iss_parameter_supported' => true,
        'client_id_metadata_document_supported' => true,
        'scopes_supported' => ['identify', 'write:/appdata/', PROFILE_LINKS_SCOPE, ...($c->identityTokens ? [IDENTITY_SCOPE] : []), ...array_map(fn($e) => "write:$e[path]", $c->wellKnown),
            ...array_map(fn($e) => "read:$e[path]", array_values(array_filter($c->wellKnown, fn($e) => isPrivate($e['path']))))],
        'service_documentation' => $c->configUrl,
    ];
}

/**
 * /.well-known/host-meta.json: the stored file (apps add links through host_meta_endpoint,
 * the owner may edit it by hand), or a generated one that contains just the PUPS link.
 */
function hostMetaDocument(Ctx $ctx): Response
{
    $stored = readHostMeta($ctx);
    if (!$stored)
        return jsonDocument(defaultHostMeta($ctx->config));
    return new Response(200, [
        'Content-Type' => 'application/json; charset=utf-8', 'ETag' => $stored['etag'], 'Cache-Control' => 'no-cache',
        'X-Content-Type-Options' => 'nosniff',
    ], $stored['text']);
}

/** The start page of the owner pages, /pups/ (/ forwards here while the domain has no homepage). */
function startPage(Ctx $ctx): Response
{
    $c = $ctx->config;
    $owner = $ctx->state->owner();
    return page($c, "Personal Upload Server for $c->host", '<section data-overview>
<small>Personal Upload Server</small>
<h1>' . h($c->host) . '</h1>
<p>Allow Big Wide apps to upload files to your domain.</p>
</section>
' . ($owner ? '' : '<p role="note">This server has no owner yet. <a href="' . h($c->path('/pups/setup')) . '">Set it up</a>.</p>') . '
<h2>Manage your site</h2>
<ul data-shortcuts>
<li><a href="' . h($c->path('/pups/apps')) . '"><strong>Your apps</strong>See which apps have access and remove any you no longer use.</a></li>
' . ($c->basePath === '' ? '<li><a href="' . h($c->path('/pups/homepage')) . '"><strong>Homepage</strong>Choose what visitors see and customize your theme.</a></li>' : '') . '
<li><a href="' . h($c->path('/pups/feed-settings')) . '"><strong>Feeds</strong>Send updates to feed readers when you publish.</a></li>
' . ($c->comments ? '<li><a href="' . h($c->path('/pups/comment-settings')) . '"><strong>Comments</strong>Review new comments and set up automatic moderation.</a></li>' : '') . '
<li><a href="' . h($c->path('/pups/backup-settings')) . '"><strong>Backup</strong>Make sure people find you if you move to another domain, or ever lose yours.</a></li>
</ul>
' . ($owner ? homepageSummary($c) : '') . '
<details data-discovery-links>
<summary>Server discovery</summary>
<ul>
<li><a href="/.well-known/host-meta.json">/.well-known/host-meta.json</a></li>
<li><a href="' . h($c->configUrl) . '">' . h($c->configUrl) . '</a></li>
<li><a href="' . h(OAUTH_METADATA_PATH) . '">OAuth metadata</a></li>
</ul>
</details>', ['nav' => nav($c, '/pups/')]);
}
