package pups

import (
	"strconv"
	"strings"
)

// endpoints are the OAuth endpoints, for the configuration document and the OAuth metadata.
func endpoints(c *Config) obj {
	return obj{
		"authorization_endpoint": c.Base + "/oauth/authorize",
		"token_endpoint":         c.Base + "/oauth/token",
		"revocation_endpoint":    c.Base + "/oauth/revoke",
	}
}

// maxUploadBytes is the largest upload this installation accepts. pups-php also takes PHP's post_max_size into
// account for the POST fallback; Go has no such limit, so it is the setting.
func maxUploadBytes(c *Config) int64 {
	return c.MaxUploadBytes
}

// iniBytes is an ini size like `8M` in bytes.
func iniBytes(v string) int64 {
	v = strings.TrimSpace(v)
	end := 0
	for end < len(v) && (v[end] >= '0' && v[end] <= '9' || end == 0 && (v[0] == '-' || v[0] == '+')) {
		end++
	}
	n, _ := strconv.ParseInt(v[:end], 10, 64)
	if v == "" {
		return n
	}
	switch v[len(v)-1] {
	case 'g', 'G':
		return n << 30
	case 'm', 'M':
		return n << 20
	case 'k', 'K':
		return n << 10
	}
	return n
}

// scopesSupported are the scopes every installation has: identify, the app's own directory, PROFILE_LINKS_SCOPE and, if the server
// issues identity tokens, IDENTITY_SCOPE.
func scopesSupported(c *Config) []any {
	scopes := []any{"identify", "write:/appdata/", PROFILE_LINKS_SCOPE}
	if c.IdentityTokens {
		scopes = append(scopes, IDENTITY_SCOPE)
	}
	return scopes
}

// configDocument is the PUPS configuration document (PUPS "Configuration document").
func configDocument(c *Config, hasOwner bool) obj {
	// Private paths have nothing but `path`.
	paths := []any{}
	for _, e := range c.WellKnown {
		p := obj{"path": e.Path}
		if e.URL != nil {
			p["url"] = *e.URL
		}
		for k, v := range map[string][]string{"rels": e.Rels, "properties": e.Properties, "link_properties": e.LinkProperties} {
			if len(v) > 0 {
				p[k] = v
			}
		}
		paths = append(paths, p)
	}
	doc := endpoints(c)
	for k, v := range (obj{
		"issuer":             c.Issuer,
		"storage_base":       c.StorageBase,
		"public_base":        c.PublicBase,
		"scopes_supported":   scopesSupported(c),
		"well_known_paths":   paths,
		"host_meta_endpoint": c.Base + "/pups/host-meta",
		// The host-meta endpoint has the action `remove-property`.
		"property_removal": true,
		// Feed files with the PUPS Feeds marker are kept by this server: it writes their archives, and takes items by
		// POST.
		"kept_feeds":       true,
		"max_upload_bytes": maxUploadBytes(c),
		"spec_version":     SPEC_VERSION,
		// Which server this is, so that clients can recognize problems of one implementation or its hosting.
		"implementation": obj{"name": IMPLEMENTATION, "version": VERSION},
	}) {
		doc[k] = v
	}
	// The keys that check identity tokens. Servers that check a token find them through host-meta.json
	// (identityLink()); this field is for apps built for earlier versions, which look for it here.
	if c.IdentityTokens {
		doc["jwks_uri"] = c.Base + JWKS_PATH
	}
	// No owner yet: apps say so, and their authorization request starts the setup.
	if !hasOwner {
		doc["setup_required"] = true
	}
	// Feeds can be restricted to a list of domains (Restricted Feeds).
	if restrictsFeeds(c) {
		doc["restricted_feeds"] = true
	}
	if c.PostFallback {
		doc["post_endpoint"] = c.Base + "/pups/post"
	}
	// The built-in receiver: clients learn here that the mention link in host-meta.json is this server, and where to
	// send comments on the owner's feeds (`_submissions.url`).
	if c.Mentions {
		doc["mention_endpoint"] = mentionUrl(c)
	}
	if c.Comments {
		doc["comment_endpoint"] = commentUrl(c)
	}
	return doc
}

// oauthMetadata is the RFC 8414 metadata, for generic OAuth tooling.
func oauthMetadata(c *Config) obj {
	grantTypes := []any{"authorization_code", "refresh_token"}
	if c.IdentityTokens {
		grantTypes = append(grantTypes, TOKEN_EXCHANGE)
	}
	scopes := scopesSupported(c)
	for _, e := range c.WellKnown {
		scopes = append(scopes, "write:"+e.Path)
	}
	for _, e := range c.WellKnown {
		if isPrivate(e.Path) {
			scopes = append(scopes, "read:"+e.Path)
		}
	}
	doc := endpoints(c)
	for k, v := range (obj{
		"issuer":                                         c.Issuer,
		"response_types_supported":                       []any{"code"},
		"response_modes_supported":                       []any{"query"},
		"grant_types_supported":                          grantTypes,
		"code_challenge_methods_supported":               []any{"S256"},
		"token_endpoint_auth_methods_supported":          []any{"none"},
		"revocation_endpoint_auth_methods_supported":     []any{"none"},
		"authorization_response_iss_parameter_supported": true,
		"client_id_metadata_document_supported":          true,
		"scopes_supported":                               scopes,
		"service_documentation":                          c.ConfigURL,
	}) {
		doc[k] = v
	}
	if c.IdentityTokens {
		doc["jwks_uri"] = c.Base + JWKS_PATH
	}
	return doc
}

// hostMetaDocument is /.well-known/host-meta.json: the stored file (apps add links through host_meta_endpoint, the
// owner may edit it by hand), or a generated one that contains just the PUPS link.
func hostMetaDocument(ctx *Ctx) *Response {
	stored := readHostMeta(ctx)
	if stored == nil {
		return jsonDocument(defaultHostMeta(ctx.Config))
	}
	return newResponse(200, H{
		"Content-Type": "application/json; charset=utf-8", "ETag": stored.ETag, "Cache-Control": "no-cache",
		"X-Content-Type-Options": "nosniff",
	}, stored.Text)
}

// startPage is the start page of the owner pages, /pups/ (/ forwards here while the domain has no homepage).
func startPage(ctx *Ctx) *Response {
	c := ctx.Config
	owner := ctx.State.Owner()
	setUp, summary, homepage, comments := "", "", "", ""
	if owner == nil {
		setUp = `<p role="note">This server has no owner yet. <a href="` + h(c.Path("/pups/setup")) + `">Set it up</a>.</p>`
	} else {
		summary = homepageSummary(c)
	}
	if c.BasePath == "" {
		homepage = `<li><a href="` + h(c.Path("/pups/homepage")) + `"><strong>Homepage</strong>Choose what visitors see and customize your theme.</a></li>`
	}
	if c.Comments {
		comments = `<li><a href="` + h(c.Path("/pups/comment-settings")) + `"><strong>Comments</strong>Review new comments and set up automatic moderation.</a></li>`
	}
	return page(c, "Personal Upload Server for "+c.Host, `<section data-overview>
<small>Personal Upload Server</small>
<h1>`+h(c.Host)+`</h1>
<p>Allow Big Wide apps to upload files to your domain.</p>
</section>
`+setUp+`
<h2>Manage your site</h2>
<ul data-shortcuts>
<li><a href="`+h(c.Path("/pups/apps"))+`"><strong>Your apps</strong>See which apps have access and remove any you no longer use.</a></li>
`+homepage+`
<li><a href="`+h(c.Path("/pups/feed-settings"))+`"><strong>Feeds</strong>Send updates to feed readers when you publish.</a></li>
`+comments+`
<li><a href="`+h(c.Path("/pups/backup-settings"))+`"><strong>Backup</strong>Make sure people find you if you move to another domain, or ever lose yours.</a></li>
</ul>
`+summary+`
<details data-discovery-links>
<summary>Server discovery</summary>
<ul>
<li><a href="/.well-known/host-meta.json">/.well-known/host-meta.json</a></li>
<li><a href="`+h(c.ConfigURL)+`">`+h(c.ConfigURL)+`</a></li>
<li><a href="`+h(OAUTH_METADATA_PATH)+`">OAuth metadata</a></li>
</ul>
</details>`, PageOpts{Nav: nav(c, "/pups/")})
}
