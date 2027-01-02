package pups

// End-to-end tests of the protocol, ported from pups-php's tests/flow_test.php.

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// flowHeaders merges headers; later ones win.
func flowHeaders(hs ...H) H {
	out := H{}
	for _, x := range hs {
		for k, v := range x {
			out[k] = v
		}
	}
	return out
}

// flowRedirect is the client with another redirect URI; flowClientID with another client_id.
func flowRedirect(c Client, uri string) Client { c.RedirectURI = uri; return c }
func flowClientID(c Client, id string) Client  { c.ClientID = id; return c }

// flowLinks are the links of the served host-meta.json.
func flowLinks(a *TestApp) []any {
	return asList(a.Get("/.well-known/host-meta.json").Obj()["links"])
}

// flowColumn is array_column(): the values of key in a list of objects.
func flowColumn(list []any, key string) []any {
	out := []any{}
	for _, x := range list {
		if v, has := asObj(x)[key]; has {
			out = append(out, v)
		}
	}
	return out
}

// flowStored is a stored JSON file of the storage, decoded.
func flowStored(a *TestApp, path string) obj {
	p := a.Ctx.Files.Read(path)
	if p == nil {
		return nil
	}
	v, _ := jsonDecodeString(*p)
	return asObj(v)
}

// flowWriteHostMeta writes host-meta.json into the storage by hand, as the owner might.
func flowWriteHostMeta(t *testing.T, a *TestApp, doc any) {
	t.Helper()
	file := a.DataDir + "/files/.well-known/host-meta.json"
	os.MkdirAll(filepath.Dir(file), 0o755)
	var text string
	if s, isStr := doc.(string); isStr {
		text = s
	} else {
		text = jsonEncode(doc)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

var flowRevokeRe = regexp.MustCompile(`name="revoke" value="([^"]+)"`)

func TestFlowDiscoveryLinks(t *testing.T) {
	// discovery: links host-meta.json to the configuration document, with CORS
	a := newApp(t)
	hm := a.Get("/.well-known/host-meta.json")
	eq(t, hm.Status, 200)
	eq(t, hm.Header("access-control-allow-origin"), "*")
	eq(t, asList(hm.Obj()["links"])[0], obj{"rel": "https://bigwide.net/ns/personal-storage", "type": "application/json", "href": ORIGIN + "/personal-storage.json"})
	cfg := a.Get("/personal-storage.json")
	ok(t, strings.HasPrefix(cfg.Header("content-type"), "application/json"), "content type")
	eq(t, cfg.Header("access-control-allow-origin"), "*")
	doc := cfg.Obj()
	for k, v := range map[string]any{"issuer": ORIGIN, "authorization_endpoint": ORIGIN + "/oauth/authorize", "token_endpoint": ORIGIN + "/oauth/token",
		"storage_base": ORIGIN + "/", "public_base": ORIGIN + "/", "spec_version": "0.1", "max_upload_bytes": 26214400,
		"host_meta_endpoint": ORIGIN + "/pups/host-meta"} {
		eq(t, doc[k], v, k)
	}
	eq(t, doc["implementation"], obj{"name": "pups-go", "version": VERSION})
	ok(t, doc["post_endpoint"] == nil, "no post_endpoint")
	feed := []any{"https://bigwide.net/ns/feed"}
	var props []any
	for _, p := range []string{"name", "title", "summary", "theme-color", "language", "profile-type"} {
		props = append(props, "https://bigwide.net/ns/"+p)
	}
	eq(t, doc["well_known_paths"], []any{
		obj{"path": "/.well-known/following.opml", "url": ORIGIN + "/.well-known/following.opml"},
		obj{"path": "/.well-known/about.md", "url": ORIGIN + "/.well-known/about.md", "properties": props},
		obj{"path": "/.well-known/contact.vcf", "url": ORIGIN + "/.well-known/contact.vcf"},
		obj{"path": "/feed.json", "url": ORIGIN + "/feed.json", "rels": feed},
		obj{"path": "/feed/", "url": ORIGIN + "/feed/", "rels": feed},
		obj{"path": "/pups/images/", "url": ORIGIN + "/pups/images/", "properties": []any{"https://bigwide.net/ns/avatar", "https://bigwide.net/ns/avatar-shape", "https://bigwide.net/ns/banner"}},
		obj{"path": "/pups/pages/", "url": ORIGIN + "/pups/pages/", "rels": []any{"https://bigwide.net/ns/pages"},
			"properties": []any{"https://bigwide.net/ns/webpup-footer"}, "link_properties": []any{"https://bigwide.net/ns/webpup-hidden", "https://bigwide.net/ns/webpup-homepage"}},
	})
	eq(t, a.Get("/.well-known/oauth-authorization-server").Obj()["code_challenge_methods_supported"], []any{"S256"})
	eq(t, a.Req("HEAD", "/personal-storage.json", nil, "").Status, 200, "HEAD")
}

func TestFlowDiscoveryPreflight(t *testing.T) {
	// discovery: answers preflights
	a := newApp(t)
	res := a.Req("OPTIONS", "/appdata/x/a.json", nil, "")
	eq(t, res.Status, 204)
	includes(t, res.Header("access-control-allow-methods"), "PUT")
	includes(t, res.Header("access-control-allow-headers"), "If-Match")
}

func TestFlowAuthorizationFullFlow(t *testing.T) {
	// authorization: runs the full flow with PKCE, iss and me
	a := newApp(t)
	c := a.RegisterClient("app.example")
	p := pkce()
	page := a.Get(authorizeUrl(c, "identify write:/appdata/app.example/", p.Challenge))
	eq(t, page.Status, 200)
	ok(t, !page.HasHeader("set-cookie"), "no cookie")
	eq(t, page.Header("x-frame-options"), "DENY")
	ok(t, !page.HasHeader("access-control-allow-origin"), "no CORS on the consent page")
	includes(t, page.Text, "New app")
	includes(t, page.Text, "<legend>app.example may then</legend>")
	notContains(t, page.Text, "outside")
	res := a.Post("/oauth/authorize", F{"request", hidden(t, page.Text, "request"), "decision", "approve", "password", PASSWORD,
		"scope", []string{"identify", "write:/appdata/app.example/"}})
	ok(t, !res.HasHeader("set-cookie"), "no cookie")
	eq(t, res.Status, 303)
	loc := res.Location()
	eq(t, loc["_url"], c.RedirectURI)
	eq(t, loc["state"], "xyz")
	eq(t, loc["iss"], ORIGIN)
	tok := a.Exchange(c, loc["code"], p.Verifier)
	eq(t, tok.Status, 200)
	body := tok.Obj()
	eq(t, []any{body["token_type"], body["expires_in"], body["scope"], body["me"]}, []any{"Bearer", 3600, "identify write:/appdata/app.example/", ORIGIN + "/"})
	ok(t, str(body["refresh_token"]) != "", "refresh token")
	// The second time, the app isn't new any more.
	notContains(t, a.Get(authorizeUrl(c, "identify", p.Challenge)).Text, "New app")
}

func TestFlowAuthorizationWrongPassword(t *testing.T) {
	// authorization: rejects a wrong password and does not issue a code
	a := newApp(t)
	res, _ := a.Approve(a.RegisterClient("app.example"), "identify", nil, "wrong")
	eq(t, res.Status, 401)
	includes(t, res.Text, "The confirmation failed")
	ok(t, !res.HasHeader("location"), "no location")
}

func TestFlowAuthorizationDenial(t *testing.T) {
	// authorization: treats denial and dropping every scope as access_denied
	a := newApp(t)
	c := a.RegisterClient("app.example")
	res, _ := a.Approve(c, "write:/appdata/app.example/", []string{})
	eq(t, res.Location()["error"], "access_denied")
	page := a.Get(authorizeUrl(c, "identify", pkce().Challenge))
	res = a.Post("/oauth/authorize", F{"request", hidden(t, page.Text, "request"), "decision", "deny"})
	eq(t, res.Location()["error"], "access_denied")
}

func TestFlowAuthorizationBadClients(t *testing.T) {
	// authorization: shows an error page instead of redirecting for bad clients and redirect URIs
	a := newApp(t)
	challenge := pkce().Challenge
	res := a.Get(authorizeUrl(a.RegisterClient("app.example", obj{"client_uri": "https://example/"}), "identify", challenge))
	eq(t, res.Status, 400)
	includes(t, res.Text, "client_uri must be an HTTPS URL on the client host")
	d := a.RegisterClient("other.example")
	res = a.Get(authorizeUrl(flowRedirect(d, "https://evil.example/cb"), "identify", challenge))
	eq(t, res.Status, 400)
	ok(t, !res.HasHeader("location"), "no location")
	eq(t, a.Get(authorizeUrl(flowClientID(d, "https://127.0.0.1/client.json"), "identify", challenge)).Status, 400)
	for _, id := range []string{"https://Other.example/oauth/client.json", "https://other.example/a/../client.json", "https://other.example:8443/client.json",
		"https://other.example/client.json?x=1", "http://other.example/client.json", "https://other.example/", "https://user@other.example/c.json",
		"https://alice.pups.test/client.json"} {
		eq(t, []any{id, a.Get(authorizeUrl(flowClientID(d, id), "identify", challenge)).Status}, []any{id, 400})
	}
}

func TestFlowAuthorizationLoopback(t *testing.T) {
	// authorization: accepts loopback redirects with any port, not localhost
	a := newApp(t)
	c := a.RegisterClient("app.example", obj{"redirect_uris": []any{"http://127.0.0.1/callback"}})
	challenge := pkce().Challenge
	res := a.Get(authorizeUrl(flowRedirect(c, "http://127.0.0.1:5173/callback"), "identify", challenge))
	eq(t, res.Status, 200)
	includes(t, res.Text, "runs on this computer")
	eq(t, a.Get(authorizeUrl(flowRedirect(c, "http://localhost:5173/callback"), "identify", challenge)).Status, 400)
	eq(t, a.Get(authorizeUrl(flowRedirect(c, "http://127.0.0.1:5173/other"), "identify", challenge)).Status, 400)
}

func TestFlowAuthorizationPlainPkceAndScopes(t *testing.T) {
	// authorization: rejects plain PKCE and invalid scopes with a redirect
	a := newApp(t)
	c := a.RegisterClient("app.example")
	challenge := pkce().Challenge
	eq(t, a.Get(authorizeUrl(c, "identify", challenge, "code_challenge_method", "plain")).Location()["error"], "invalid_request")
	for _, scope := range []string{"write:/", "write:/appdata/other.example/", "write:/appdata/", "write:/elsewhere/", "write:/.well-known/host-meta.json"} {
		eq(t, []any{scope, a.Get(authorizeUrl(c, scope, challenge)).Location()["error"]}, []any{scope, "invalid_scope"})
	}
}

func TestFlowAuthorizationWrongVerifierAndReuse(t *testing.T) {
	// authorization: rejects a wrong verifier, and a reused code revokes its tokens
	a := newApp(t)
	c := a.RegisterClient("app.example")
	res, _ := a.Approve(c, "write:/appdata/app.example/", nil)
	eq(t, a.Exchange(c, res.Location()["code"], pkce().Verifier).Obj()["error"], "invalid_grant")
	res, verifier := a.Approve(c, "write:/appdata/app.example/", nil)
	code := res.Location()["code"]
	tok := a.Exchange(c, code, verifier)
	eq(t, tok.Status, 200)
	access := str(tok.Obj()["access_token"])
	eq(t, a.Put("/appdata/app.example/a.json", access, "{}").Status, 201)
	eq(t, a.Exchange(c, code, verifier).Status, 400)
	eq(t, a.Put("/appdata/app.example/a.json", access, "{}").Status, 401)
}

func TestFlowAuthorizationExpiredAndTwice(t *testing.T) {
	// authorization: expired codes and a consent form answered twice are rejected
	a := newApp(t)
	c := a.RegisterClient("app.example")
	res, verifier := a.Approve(c, "identify", nil)
	a.Offset = 61_000
	includes(t, str(a.Exchange(c, res.Location()["code"], verifier).Obj()["error_description"]), "expired")
	a.Offset = 0
	page := a.Get(authorizeUrl(c, "identify", pkce().Challenge))
	f := F{"request", hidden(t, page.Text, "request"), "decision", "approve", "password", PASSWORD, "scope", "identify"}
	eq(t, a.Post("/oauth/authorize", f).Status, 303)
	includes(t, a.Post("/oauth/authorize", f).Text, "already approved")
}

func TestFlowAuthorizationGrantedScope(t *testing.T) {
	// authorization: enforces the granted scope, not the requested one
	a := newApp(t)
	c := a.RegisterClient("app.example")
	tok := a.Connect(c, "write:/appdata/app.example/ write:/.well-known/about.md", []string{"write:/appdata/app.example/"})
	eq(t, tok["scope"], "write:/appdata/app.example/")
	res := a.Put("/.well-known/about.md", str(tok["access_token"]), "# Alice", H{"content-type": "text/markdown"})
	eq(t, res.Status, 403)
	includes(t, res.Header("www-authenticate"), "insufficient_scope")
}

func TestFlowAuthorizationIdentifyOnly(t *testing.T) {
	// authorization: gives identify-only grants no refresh token and no write access
	a := newApp(t)
	c := a.RegisterClient("app.example")
	tok := a.Connect(c, "identify")
	_, has := tok["refresh_token"]
	ok(t, !has, "no refresh token")
	eq(t, a.Put("/appdata/app.example/a.json", str(tok["access_token"]), "{}").Status, 403)
}

func TestFlowAuthorizationNeedsOwner(t *testing.T) {
	// authorization: before the setup it starts the setup, and goes on with the app after it
	a := newApp(t, TestOpts{Config: map[string]any{"base_path": "/pups"}, NoOwner: true})
	c := a.RegisterClient("app.example")
	eq(t, a.Get("/pups/personal-storage.json").Obj()["setup_required"], true)
	url := strings.ReplaceAll(authorizeUrl(c, "identify", pkce().Challenge), "/oauth/", "/pups/oauth/")
	_, query, _ := strings.Cut(url, "?")
	carried := func(res *Res) string { return html.UnescapeString(hidden(t, res.Text, "authorize")) }
	post := func(form ...any) *Res { return a.Post("/pups/pups/setup", append(F{"authorize", query}, form...)) }
	res := a.Get(url)
	eq(t, res.Status, 200)
	includes(t, res.Text, "<h1>Set up your server first</h1>")
	includes(t, res.Text, "log in with <strong>alice.pups.test</strong>")
	includes(t, res.Text, `<form method="post" action="/pups/pups/setup">`)
	eq(t, carried(res), query)
	// Errors keep the app's request.
	res = post("step", "secret", "secret", "wrong")
	eq(t, res.Status, 400)
	eq(t, carried(res), query)
	eq(t, carried(post("setup", "expired")), query)
	res = post("step", "secret", "secret", SETUP_SECRET)
	eq(t, carried(res), query)
	token := hidden(t, res.Text, "setup")
	eq(t, carried(post("setup", token)), query)
	res = post("setup", token, "new_password", PASSWORD, "new_password2", PASSWORD)
	eq(t, res.Status, 303)
	eq(t, res.Header("location"), url)
	// The setup alone grants nothing: the app's consent screen follows.
	includes(t, a.Get(url).Text, `name="decision" value="approve"`)
	eq(t, a.Get("/pups/personal-storage.json").Obj()["setup_required"], nil)
}

func TestFlowAuthorizationBeforeSetupBadRequest(t *testing.T) {
	// authorization: before the setup, what is no authorization request is not carried
	a := newApp(t, TestOpts{NoOwner: true})
	for _, q := range []string{"", "?", "?foo=1", "?client_id=" + strings.Repeat("x", 8192)} {
		res := a.Get("/oauth/authorize" + q)
		eq(t, res.Status, 200)
		notContains(t, res.Text, `name="authorize"`)
	}
	eq(t, newApp(t, TestOpts{Config: map[string]any{"setup_secret": "short"}, NoOwner: true}).Get("/oauth/authorize?client_id=x").Status, 503, "secret too short")
}

func TestFlowRefreshRotates(t *testing.T) {
	// refresh: rotates, and reuse of a replaced token revokes the grant
	a := newApp(t)
	c := a.RegisterClient("app.example")
	tok := a.Connect(c, "write:/appdata/app.example/")
	r1 := a.Refresh(c, str(tok["refresh_token"]))
	eq(t, r1.Status, 200)
	eq(t, r1.Obj()["me"], ORIGIN+"/")
	ok(t, r1.Obj()["refresh_token"] != tok["refresh_token"], "new refresh token")
	// The new access token is used, so the grace period no longer applies.
	eq(t, a.Put("/appdata/app.example/a.json", str(r1.Obj()["access_token"]), "{}").Status, 201)
	eq(t, a.Refresh(c, str(tok["refresh_token"])).Status, 400)
	eq(t, a.Refresh(c, str(r1.Obj()["refresh_token"])).Status, 400)
	eq(t, a.Put("/appdata/app.example/a.json", str(r1.Obj()["access_token"]), "{}").Status, 401)
}

func TestFlowRefreshGraceRetry(t *testing.T) {
	// refresh: allows a retry within the grace period while the successors are unused
	a := newApp(t)
	c := a.RegisterClient("app.example")
	tok := a.Connect(c, "write:/appdata/app.example/")
	lost := a.Refresh(c, str(tok["refresh_token"])).Obj()
	retry := a.Refresh(c, str(tok["refresh_token"]))
	eq(t, retry.Status, 200)
	// The lost tokens are revoked, without revoking the grant.
	eq(t, a.Put("/appdata/app.example/a.json", str(lost["access_token"]), "{}").Status, 401)
	eq(t, a.Refresh(c, str(lost["refresh_token"])).Status, 400)
	eq(t, a.Put("/appdata/app.example/a.json", str(retry.Obj()["access_token"]), "{}").Status, 201)
	eq(t, a.Refresh(c, str(retry.Obj()["refresh_token"])).Status, 200)
}

func TestFlowRefreshAfterGrace(t *testing.T) {
	// refresh: revokes the grant on reuse after the grace period, and the scope cannot grow
	a := newApp(t)
	c := a.RegisterClient("app.example")
	tok := a.Connect(c, "write:/appdata/app.example/")
	r1 := a.Refresh(c, str(tok["refresh_token"])).Obj()
	a.Offset = 61_000
	eq(t, a.Refresh(c, str(tok["refresh_token"])).Status, 400)
	eq(t, a.Refresh(c, str(r1["refresh_token"])).Status, 400)
	a.Offset = 0
	tok = a.Connect(c, "write:/appdata/app.example/")
	res := a.Post("/oauth/token", F{"grant_type", "refresh_token", "refresh_token", str(tok["refresh_token"]), "client_id", c.ClientID, "scope", "write:/.well-known/about.md"})
	eq(t, res.Obj()["error"], "invalid_scope")
}

func TestFlowRefreshRevocation(t *testing.T) {
	// refresh: revokes the grant through the revocation endpoint
	a := newApp(t)
	c := a.RegisterClient("app.example")
	tok := a.Connect(c, "write:/appdata/app.example/")
	eq(t, a.Post("/oauth/revoke", F{"token", str(tok["refresh_token"]), "client_id", c.ClientID}).Status, 200)
	eq(t, a.Put("/appdata/app.example/a.json", str(tok["access_token"]), "{}").Status, 401)
	eq(t, a.Post("/oauth/revoke", F{"token", "unknown", "client_id", c.ClientID}).Status, 200)
}

func TestFlowUploadsCreateReplaceServeDelete(t *testing.T) {
	// uploads: create, replace with ETags, serve and delete
	a := newApp(t)
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")["access_token"])
	res := a.Put("/appdata/app.example/feed.json", tok, `{"v":1}`, H{"if-none-match": "*", "content-type": "application/feed+json"})
	eq(t, res.Status, 201)
	eq(t, res.Header("location"), ORIGIN+"/appdata/app.example/feed.json")
	etag := res.Header("etag")
	eq(t, readFileOr(a.DataDir+"/files/appdata/app.example/feed.json", ""), `{"v":1}`)
	eq(t, a.Put("/appdata/app.example/feed.json", tok, "{}", H{"if-none-match": "*"}).Status, 412)
	res = a.Put("/appdata/app.example/feed.json", tok, `{"v":2}`, H{"if-match": etag})
	eq(t, res.Status, 200)
	ok(t, res.Header("etag") != etag, "new ETag")
	etag2 := res.Header("etag")
	eq(t, a.Put("/appdata/app.example/feed.json", tok, `{"v":3}`, H{"if-match": etag}).Status, 412)

	res = a.Get("/appdata/app.example/feed.json")
	eq(t, res.Status, 200)
	eq(t, res.Text, `{"v":2}`)
	for k, v := range map[string]string{"content-type": "application/json; charset=utf-8", "x-content-type-options": "nosniff", "content-security-policy": "sandbox",
		"access-control-allow-origin": "*", "etag": etag2} {
		eq(t, res.Header(k), v, k)
	}
	eq(t, a.Get("/appdata/app.example/feed.json", H{"if-none-match": etag2}).Status, 304)
	eq(t, a.Get("/appdata/app.example/feed.json", H{"service-worker": "script"}).Status, 403)
	res = a.Get("/appdata/app.example/feed.json", H{"range": "bytes=1-3"})
	eq(t, []any{res.Status, res.Text, res.Header("content-range")}, []any{206, `"v"`, "bytes 1-3/7"})
	eq(t, a.Get("/appdata/app.example/feed.json", H{"range": "bytes=-2"}).Text, "2}")
	eq(t, a.Get("/appdata/app.example/feed.json", H{"range": "bytes=9-"}).Status, 416)
	eq(t, a.Req("HEAD", "/appdata/app.example/feed.json", nil, "").Header("content-length"), "7")

	eq(t, a.Req("DELETE", "/appdata/app.example/feed.json", H{"authorization": "Bearer " + tok, "if-match": etag}, "").Status, 412)
	eq(t, a.Req("DELETE", "/appdata/app.example/feed.json", H{"authorization": "Bearer " + tok}, "").Status, 204)
	eq(t, a.Get("/appdata/app.example/feed.json").Status, 404)
	eq(t, a.Req("DELETE", "/appdata/app.example/feed.json", H{"authorization": "Bearer " + tok}, "").Status, 404)
}

func TestFlowUploadsFreshReads(t *testing.T) {
	// uploads: fresh reads with a token of any scope bypass caches and see every write
	a := newApp(t)
	c := a.RegisterClient("app.example")
	tok := a.Connect(c, "write:/appdata/app.example/")
	access := str(tok["access_token"])
	identify := str(a.Connect(a.RegisterClient("reader.example"), "identify")["access_token"])
	etag := a.Put("/appdata/app.example/feed.json", access, `{"v":1}`).Header("etag")

	public := a.Get("/appdata/app.example/feed.json")
	eq(t, []any{public.Header("cache-control"), public.Header("vary")}, []any{"no-cache", "Authorization"})
	for _, token := range []string{access, identify} {
		for _, method := range []string{"GET", "HEAD"} {
			res := a.Req(method, "/appdata/app.example/feed.json", H{"authorization": "Bearer " + token}, "")
			eq(t, []any{method, res.Status, res.Header("etag"), res.Header("cache-control")}, []any{method, 200, etag, "private, no-store"})
			want := ""
			if method == "GET" {
				want = `{"v":1}`
			}
			eq(t, res.Text, want)
			for _, k := range []string{"content-type", "x-content-type-options", "content-security-policy", "access-control-allow-origin", "last-modified", "vary", "content-length"} {
				eq(t, res.Header(k), public.Header(k), k)
			}
		}
	}
	fresh := H{"authorization": "Bearer " + identify}
	res := a.Get("/appdata/app.example/feed.json", flowHeaders(fresh, H{"if-none-match": etag}))
	eq(t, []any{res.Status, res.Header("cache-control")}, []any{304, "private, no-store"})
	eq(t, a.Get("/appdata/app.example/feed.json", flowHeaders(fresh, H{"range": "bytes=1-3"})).Text, `"v"`)

	// Read-your-writes, and the ETag is the one If-Match compares with.
	etag2 := a.Put("/appdata/app.example/feed.json", access, `{"v":2}`, H{"if-match": etag}).Header("etag")
	res = a.Get("/appdata/app.example/feed.json", fresh)
	eq(t, []any{res.Text, res.Header("etag")}, []any{`{"v":2}`, etag2})
	eq(t, a.Put("/appdata/app.example/feed.json", access, `{"v":3}`, H{"if-match": res.Header("etag")}).Status, 200)
	eq(t, a.Get("/appdata/app.example/feed.json", fresh).Text, `{"v":3}`)
	eq(t, a.Get("/appdata/app.example/missing.json", fresh).Status, 404)
	eq(t, a.Get("/appdata/app.example/feed.json", H{"authorization": "Basic YTpi"}).Header("cache-control"), "no-cache", "other schemes")

	// A token in use saves the state at most once a minute, not on every read.
	state := func() string { return readFileOr(a.DataDir+"/state.json", "") }
	before := state()
	a.Get("/appdata/app.example/feed.json", fresh)
	eq(t, state(), before, "state unchanged")
	a.Offset = 61_000
	a.Get("/appdata/app.example/feed.json", fresh)
	ok(t, state() != before, "lastUsedAt saved after a minute")

	// Invalid, expired and revoked tokens never fall back to a public read.
	for _, auth := range []string{"Bearer invalid", "Bearer", "Bearer a b"} {
		res := a.Get("/appdata/app.example/feed.json", H{"authorization": auth})
		eq(t, []any{auth, res.Status, res.Obj()["error"]}, []any{auth, 401, "invalid_token"})
		eq(t, res.Header("www-authenticate"), `Bearer error="invalid_token"`)
		eq(t, res.Header("access-control-allow-origin"), "*")
	}
	eq(t, a.Post("/oauth/revoke", F{"token", str(tok["refresh_token"]), "client_id", c.ClientID}).Status, 200)
	eq(t, a.Req("HEAD", "/appdata/app.example/feed.json", H{"authorization": "Bearer " + access}, "").Status, 401, "revoked")
	a.Offset = 3_601_000
	eq(t, a.Get("/appdata/app.example/feed.json", fresh).Status, 401, "expired")
	eq(t, a.Get("/appdata/app.example/feed.json").Status, 200)
}

func TestFlowRefreshFreshReadCountsAsUse(t *testing.T) {
	// refresh: a fresh read with the new access token counts as use
	a := newApp(t)
	c := a.RegisterClient("app.example")
	tok := a.Connect(c, "write:/appdata/app.example/")
	a.Put("/appdata/app.example/a.json", str(tok["access_token"]), "{}")
	r1 := a.Refresh(c, str(tok["refresh_token"])).Obj()
	eq(t, a.Get("/appdata/app.example/a.json", H{"authorization": "Bearer " + str(r1["access_token"])}).Status, 200)
	eq(t, a.Refresh(c, str(tok["refresh_token"])).Status, 400)
	eq(t, a.Get("/appdata/app.example/a.json", H{"authorization": "Bearer " + str(r1["access_token"])}).Status, 401)
}

func TestFlowUploadsRejected(t *testing.T) {
	// uploads: reject missing tokens, bad paths and bad types, storing nothing
	a := newApp(t, TestOpts{Config: map[string]any{"max_upload_bytes": 100}})
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")["access_token"])
	res := a.Req("PUT", "/appdata/app.example/a.json", H{"content-type": "application/json"}, "{}")
	eq(t, res.Status, 401)
	eq(t, res.Header("access-control-allow-origin"), "*")
	eq(t, res.Obj()["error"], "invalid_token")
	for _, p := range []string{"/appdata/app.example/../x.json", "/appdata/app.example/%2e%2e/x.json", "/appdata/app.example/a%5Cb.json",
		"/appdata/app.example/.htaccess", "/appdata/app.example/feed.json.", "/appdata/app.example//a.json", "/appdata/app.example/a%zz.json",
		"/appdata/app.example/a%FF.json", "/appdata/app.example/a%00.json", "/appdata/app.example/a:b.json"} {
		eq(t, []any{p, a.Put(p, tok, "{}").Status}, []any{p, 400})
	}
	for _, p := range []string{"/appdata/app.example/a.php", "/appdata/app.example/a.phtml", "/appdata/app.example/feed.php.json",
		"/appdata/app.example/a.html", "/appdata/app.example/a.js", "/appdata/app.example/a.css", "/appdata/app.example/x.ini"} {
		eq(t, []any{p, a.Put(p, tok, "{}").Status}, []any{p, 415})
	}
	eq(t, a.Put("/appdata/app.example/a.json", tok, "{}", H{"content-type": "text/html"}).Status, 415)
	eq(t, a.Put("/appdata/app.example/a.txt", tok, "\xff\xfe", H{"content-type": "text/plain"}).Status, 415)
	eq(t, a.Put("/appdata/app.example/a.json", tok, strings.Repeat("x", 101)).Status, 413)
	eq(t, a.Put("/appdata/app.example/a.json", tok, strings.Repeat("x", 101), H{"content-length": "50"}).Status, 413, "body longer than Content-Length says")
	eq(t, a.Put("/appdata/other.example/a.json", tok, "{}").Status, 403)
	ok(t, !fileExists(a.DataDir+"/files/appdata"), "nothing stored")
	left, _ := filepath.Glob(a.DataDir + "/files/.pups-tmp/*")
	eq(t, len(left), 0, "no temp files left")
}

func TestFlowUploadsConflict(t *testing.T) {
	// uploads: a folder or file in the way is a conflict
	a := newApp(t)
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")["access_token"])
	eq(t, a.Put("/appdata/app.example/a/b.json", tok, "{}").Status, 201)
	eq(t, a.Put("/appdata/app.example/a", tok, "{}").Status, 415)
	eq(t, a.Put("/appdata/app.example/b.json", tok, "{}").Status, 201)
	eq(t, a.Put("/appdata/app.example/b.json/c.json", tok, "{}").Status, 409)
}

func TestFlowUploadsWellKnown(t *testing.T) {
	// uploads: write and serve declared well-known files at the domain root
	a := newApp(t)
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/.well-known/about.md")["access_token"])
	eq(t, a.Put("/.well-known/about.md", tok, "# Alice", H{"content-type": "text/markdown"}).Status, 201)
	got := a.Get("/.well-known/about.md")
	eq(t, got.Text, "# Alice")
	eq(t, got.Header("content-type"), "text/markdown; charset=utf-8")
	eq(t, got.Header("content-security-policy"), "sandbox")
}

func TestFlowUploadsPostFallback(t *testing.T) {
	// uploads: accept writes through the POST fallback when configured
	a := newApp(t, TestOpts{Config: map[string]any{"post_fallback": true}})
	eq(t, a.Get("/personal-storage.json").Obj()["post_endpoint"], ORIGIN+"/pups/post")
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")["access_token"])
	h := H{"authorization": "Bearer " + tok, "content-type": "application/json"}
	eq(t, a.Req("POST", "/pups/post?method=PUT&path=%2Fappdata%2Fapp.example%2Fa%20b.json", flowHeaders(h, H{"if-none-match": "*"}), "{}").Status, 201)
	ok(t, isFile(a.DataDir+"/files/appdata/app.example/a b.json"), "decoded exactly once")
	eq(t, a.Req("POST", "/pups/post?method=PUT&path=%2Fappdata%2Fapp.example%2F..%2Fa.json", h, "{}").Status, 400)
	eq(t, a.Req("POST", "/pups/post?method=DELETE&path=%2Fappdata%2Fapp.example%2Fa%20b.json", H{"authorization": "Bearer " + tok}, "").Status, 204)
	eq(t, newApp(t).Req("POST", "/pups/post?method=PUT&path=%2Fa.json", h, "{}").Status, 404, "not declared")
}

func TestFlowUploadsQuota(t *testing.T) {
	// uploads: quota and write rate limit
	a := newApp(t, TestOpts{Config: map[string]any{"max_storage_bytes": 10, "writes_per_minute": 3}})
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")["access_token"])
	eq(t, a.Put("/appdata/app.example/a.json", tok, "12345678").Status, 201)
	eq(t, a.Put("/appdata/app.example/b.json", tok, "12345").Status, 507)
	eq(t, a.Put("/appdata/app.example/a.json", tok, "1234567890").Status, 200, "replacing counts the difference")
	res := a.Put("/appdata/app.example/c.json", tok, "")
	eq(t, res.Status, 429)
	eq(t, res.Header("retry-after"), "60")
	a.Offset = 61_000
	eq(t, a.Put("/appdata/app.example/a.json", tok, "1").Status, 200)
}

// flowTemplate is webpup's post URL template, which host-meta.json has while webpup is the homepage.
const flowTemplate = ORIGIN + "/p/{feed}/post/{index}"

func TestFlowHostMetaAppLinks(t *testing.T) {
	// host-meta.json: adds and removes app links, keeps owner entries, and cleans up on revocation
	a := newApp(t)
	// webpup's post URL template was set already, and the owner removed it.
	writeAtomic(a.Config.DataDir+WEBPUP_TEMPLATE_MARKER, "set\n")
	flowWriteHostMeta(t, a, obj{"subject": "acct:alice", "properties": obj{},
		"links": []any{obj{"rel": "https://bigwide.net/ns/personal-storage", "href": ORIGIN + "/personal-storage.json"}, obj{"rel": "me", "href": "https://x"}}})
	c := a.RegisterClient("app.example")
	tok := str(a.Connect(c, "write:/appdata/app.example/")["access_token"])
	href := ORIGIN + "/appdata/app.example/feed.json"
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/rel/feed", "href": href}).Status, 201)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "me", "href": href}).Status, 403)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://other.example/rel", "href": href}).Status, 403)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/rel/feed", "href": "https://evil.example/x.json"}).Status, 403)
	raw := a.Get("/.well-known/host-meta.json").Text
	includes(t, raw, `"properties": {}`, "an empty object stays an object")
	v, _ := jsonDecodeString(raw)
	doc := asObj(v)
	eq(t, doc["subject"], "acct:alice")
	// The owner's two links, the link to the identity keys that the server added, and the app's.
	links := asList(doc["links"])
	eq(t, len(links), 4)
	eq(t, links[2], IDENTITY_LINK)
	eq(t, asObj(asObj(links[3])["properties"])["https://bigwide.net/ns/pups#client"], c.ClientID)
	eq(t, a.HostMeta(tok, obj{"action": "remove", "rel": "https://app.example/rel/feed", "href": href}).Status, 204)
	eq(t, len(flowLinks(a)), 3)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/rel/feed", "href": href}).Status, 201)

	// Removing the app on the apps page removes its /appdata/ links.
	page := a.Post("/pups/apps", F{"password", PASSWORD})
	m := flowRevokeRe.FindStringSubmatch(page.Text)
	ok(t, m != nil, "remove button")
	res := a.Post("/pups/apps", F{"password", PASSWORD, "revoke", m[1]})
	includes(t, res.Text, "app.example can no longer write to your domain")
	eq(t, len(flowLinks(a)), 3)
	eq(t, a.Put("/appdata/app.example/a.json", tok, "{}").Status, 401)
}

func TestFlowHostMetaDeclaredProperties(t *testing.T) {
	// host-meta.json: sets only declared properties of granted well-known paths
	a := newApp(t)
	c := a.RegisterClient("app.example")
	tok := str(a.Connect(c, "write:/appdata/app.example/")["access_token"])
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/name", "value": "Alice"}).Status, 403)
	tok = str(a.Connect(c, "write:/.well-known/about.md")["access_token"])
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/name", "value": "Alice"}).Status, 201)
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/name", "value": "a\x01"}).Status, 400)
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/pups#x", "value": "a"}).Status, 403)
	eq(t, a.Get("/.well-known/host-meta.json").Obj()["properties"], obj{"https://bigwide.net/ns/name": "Alice", POST_URL_TEMPLATE_PROP: flowTemplate})
	eq(t, a.HostMeta(tok, obj{"action": "nope"}).Status, 400)
	eq(t, a.Req("POST", "/pups/host-meta", H{"authorization": "Bearer " + tok}, "[1]").Status, 400)
}

func TestFlowHostMetaInvalidFile(t *testing.T) {
	// host-meta.json: refuses to change an invalid file
	a := newApp(t)
	flowWriteHostMeta(t, a, "{ not json")
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")["access_token"])
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/rel", "href": ORIGIN + "/appdata/app.example/a.json"}).Status, 409)
	eq(t, readFileOr(a.DataDir+"/files/.well-known/host-meta.json", ""), "{ not json")
}

func TestFlowHostMetaFeeds(t *testing.T) {
	// host-meta.json: registers feeds with the default well-known paths
	a := newApp(t)
	c := a.RegisterClient("app.example")
	rel := "https://bigwide.net/ns/feed"
	page := a.Get(authorizeUrl(c, "write:/feed.json write:/feed/ write:/pups/images/ write:/pups/pages/", pkce().Challenge))
	includes(t, page.Text, "<li>your feed (<code>/feed.json</code>)</li>")
	includes(t, page.Text, "<li>the files of your feed, and your other feeds (<code>/feed/</code>)</li>")
	// pups-go's h() encodes ' as &#39; (pups-php: &apos;).
	includes(t, page.Text, "<li>your site&#39;s profile images (<code>/pups/images/</code>)</li>")
	includes(t, page.Text, "<li>your site&#39;s pages (<code>/pups/pages/</code>)</li>")
	tok := str(a.Connect(c, "write:/feed/")["access_token"])
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": rel, "href": ORIGIN + "/feed/photos.json", "type": "application/feed+json"}).Status, 201)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": rel, "href": ORIGIN + "/feed.json"}).Status, 403)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://bigwide.net/ns/other", "href": ORIGIN + "/feed/photos.json"}).Status, 403)
	tok = str(a.Connect(c, "write:/feed.json")["access_token"])
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": rel, "href": ORIGIN + "/feed.json", "type": "application/feed+json"}).Status, 201)
	var links []any
	for _, l := range flowLinks(a) {
		if asObj(l)["rel"] == rel {
			links = append(links, l)
		}
	}
	eq(t, flowColumn(links, "href"), []any{ORIGIN + "/feed/photos.json", ORIGIN + "/feed.json"})
}

func TestFlowHostMetaProfileProperties(t *testing.T) {
	// host-meta.json: sets the profile properties of about.md
	a := newApp(t)
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/.well-known/about.md")["access_token"])
	for _, pv := range [][2]string{{"title", "Notes"}, {"summary", "About me"}, {"theme-color", "#336699"}, {"language", "en"}, {"profile-type", "forum"}} {
		eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/" + pv[0], "value": pv[1]}).Status, 201, pv[0])
	}
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/avatar", "value": ORIGIN + "/pups/images/a.png"}).Status, 403)
	eq(t, len(asObj(a.Get("/.well-known/host-meta.json").Obj()["properties"])), 6, "and webpup's post URL template")
	tok = str(a.Connect(a.RegisterClient("other.example"), "write:/feed.json")["access_token"])
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/profile-type", "value": "app"}).Status, 403, "other scope")
}

func TestFlowHostMetaProfileType(t *testing.T) {
	// host-meta.json: the profile type from the configuration, set once per value
	prop := "https://bigwide.net/ns/profile-type"
	eq(t, newApp(t).Get("/.well-known/host-meta.json").Obj()["properties"], obj{POST_URL_TEMPLATE_PROP: flowTemplate}, "unset: nothing but webpup's post URL template")
	hm := newApp(t, TestOpts{Config: map[string]any{"profile_type": "forum"}}).Get("/.well-known/host-meta.json").Obj()
	eq(t, []any{hm["properties"], asObj(asList(hm["links"])[0])["rel"]}, []any{obj{prop: "forum", POST_URL_TEMPLATE_PROP: flowTemplate}, "https://bigwide.net/ns/personal-storage"}, "generated")
	for _, bad := range []any{"Forum", "blog", "", 1} {
		throws(t, func() { newApp(t, TestOpts{Config: map[string]any{"profile_type": bad}}) }, "'profile_type' must be one of")
	}

	// A stored file gets it once; the owner's change stays until the setting changes.
	dir := t.TempDir()
	file := "/.well-known/host-meta.json"
	a := newApp(t, TestOpts{Config: map[string]any{"profile_type": "publication"}, DataDir: dir})
	a.Ctx.Files.Write(file, jsonEncode(obj{"properties": obj{"https://bigwide.net/ns/name": "Tim"}, "links": []any{}}))
	a.Get("/")
	eq(t, flowStored(a, file)["properties"], obj{"https://bigwide.net/ns/name": "Tim", prop: "publication", POST_URL_TEMPLATE_PROP: flowTemplate})
	res := a.Get(file)
	eq(t, []any{res.Header("etag"), asObj(res.Obj()["properties"])[prop]}, []any{a.Ctx.Files.Stat(file).ETag, "publication"}, "served as stored")
	a.Ctx.Files.Write(file, jsonEncode(obj{"properties": obj{prop: "person"}}))
	a.Get("/")
	eq(t, asObj(flowStored(a, file)["properties"])[prop], "person", "not set again")
	newApp(t, TestOpts{Config: map[string]any{"profile_type": "publication"}, DataDir: dir}).Get("/")
	eq(t, asObj(flowStored(a, file)["properties"])[prop], "person", "same value: not set again")
	newApp(t, TestOpts{Config: map[string]any{"profile_type": "organization"}, DataDir: dir}).Get("/")
	eq(t, asObj(flowStored(a, file)["properties"])[prop], "organization", "set again after a change")
	newApp(t, TestOpts{DataDir: dir}).Get("/")
	eq(t, asObj(flowStored(a, file)["properties"])[prop], "organization", "kept when unset")
}

func TestFlowHostMetaProfileImages(t *testing.T) {
	// host-meta.json: profile images in /pups/images/ and their URL properties
	a := newApp(t)
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/pups/images/")["access_token"])
	res := a.Put("/pups/images/x.png", tok, "PNG", H{"content-type": "image/png"})
	eq(t, []any{res.Status, res.Header("location")}, []any{201, ORIGIN + "/pups/images/x.png"})
	ok(t, isFile(a.DataDir+"/files/pups/images/x.png"), "stored")
	got := a.Get("/pups/images/x.png")
	eq(t, []any{got.Status, got.Text, got.Header("content-type"), got.Header("x-content-type-options"), got.Header("content-security-policy"),
		got.Header("access-control-allow-origin")}, []any{200, "PNG", "image/png", "nosniff", "sandbox", "*"})
	avatar := "https://bigwide.net/ns/avatar"
	banner := "https://bigwide.net/ns/banner"
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": avatar, "value": ORIGIN + "/pups/images/x.png"}).Status, 201)
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": banner, "value": ORIGIN + "/pups/images/sub/b.jpg"}).Status, 201)
	// How the avatar is shown (Site Profiles avatar-shape): text, not a URL
	shape := "https://bigwide.net/ns/avatar-shape"
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": shape, "value": "circle"}).Status, 201)
	for _, value := range []string{ORIGIN + "/feed/x.png", ORIGIN + "/pups/x.png", "https://evil.example/pups/images/x.png"} {
		eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": avatar, "value": value}).Status, 403, value)
	}
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/name", "value": "Alice"}).Status, 403)
	eq(t, a.Get("/.well-known/host-meta.json").Obj()["properties"], obj{avatar: ORIGIN + "/pups/images/x.png", banner: ORIGIN + "/pups/images/sub/b.jpg", shape: "circle", POST_URL_TEMPLATE_PROP: flowTemplate})
	// Nothing else under /pups/ is writable, and the server's own routes still work.
	for _, p := range []string{"/pups/x.png", "/pups/imagesx/a.png", "/pups/assets/a.png"} {
		eq(t, a.Put(p, tok, "PNG", H{"content-type": "image/png"}).Status, 403, p)
	}
	eq(t, a.Put("/pups/apps", tok, "PNG", H{"content-type": "image/png"}).Status, 405)
	eq(t, a.Get("/pups/assets/owner.css").Status, 200)
	eq(t, a.Get("/pups/apps").Status, 200)
}

func TestFlowHostMetaRemoveProperty(t *testing.T) {
	// host-meta.json: removes only bigwide.net properties of granted well-known paths
	ns := "https://bigwide.net/ns/"
	other := "https://other.example/x"
	a := newApp(t, TestOpts{Config: map[string]any{"well_known_paths": []any{
		obj{"path": "/.well-known/about.md", "properties": []any{ns + "name", ns + "theme-color", other}},
		obj{"path": "/pups/images/", "properties": []any{ns + "banner"}, "url_properties": []any{ns + "banner"}},
	}}})
	eq(t, a.Get("/personal-storage.json").Obj()["property_removal"], true)
	// Whoever set them: here the owner did.
	props := obj{ns + "name": "Alice", ns + "banner": ORIGIN + "/pups/images/b.png", POST_URL_TEMPLATE_PROP: flowTemplate,
		REDIRECT_PROFILE_PROP: "https://new.example/", ns + "pups#x": "a", other: "b", "https://unknown.example/y": "c"}
	flowWriteHostMeta(t, a, obj{"links": []any{}, "properties": props})
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/.well-known/about.md")["access_token"])
	remove := func(p any) int { return a.HostMeta(tok, obj{"action": "remove-property", "property": p}).Status }
	now := func() any { return a.Get("/.well-known/host-meta.json").Obj()["properties"] }
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": other, "value": "b"}).Status, 201, "declared: may be set")
	for _, p := range []string{ns + "banner", POST_URL_TEMPLATE_PROP, REDIRECT_PROFILE_PROP, ns + "pups#x", other, "https://unknown.example/y"} {
		eq(t, remove(p), 403, p)
	}
	for _, p := range []any{"", nil, []any{}, strings.Repeat("x", 600)} {
		eq(t, remove(p), 400)
	}
	eq(t, remove(ns+"theme-color"), 204, "not set")
	eq(t, now(), props, "nothing changed")
	eq(t, remove(ns+"name"), 204)
	delete(props, ns+"name")
	eq(t, now(), props, "only the one")
	flowWriteHostMeta(t, a, obj{"links": []any{}, "properties": obj{ns + "name": "Alice"}})
	eq(t, remove(ns+"name"), 204)
	eq(t, now(), nil, "no empty properties")
}

func TestFlowHostMetaSetLinks(t *testing.T) {
	// host-meta.json: set-links replaces the web and profile links, the only ones that may lead elsewhere
	ns := "https://bigwide.net/ns/"
	web, profile, feed := ns+"web-link", ns+"profile-link", ns+"feed"
	a := newApp(t)
	ok(t, contains(asList(a.Get("/personal-storage.json").Obj()["scopes_supported"]), any("profile-links")), "announced as a scope")
	write := func(links ...any) { flowWriteHostMeta(t, a, obj{"links": append([]any{}, links...)}) }
	links := func() any { return a.Get("/.well-known/host-meta.json").Obj()["links"] }
	app := a.RegisterClient("app.example")
	includes(t, a.Get(authorizeUrl(app, "identify profile-links", pkce().Challenge)).Text, `<input type="checkbox" name="scope" value="profile-links" checked>`)
	tok := str(a.Connect(app, "identify profile-links")["access_token"])
	other := str(a.Connect(app, "write:/.well-known/about.md write:/feed.json")["access_token"])
	set := func(with string, links any, previous any) int {
		return a.HostMeta(with, obj{"action": "set-links", "links": links, "previous": previous}).Status
	}

	me := obj{"rel": "me", "href": "https://a.example/"}
	mainFeed := obj{"rel": feed, "href": ORIGIN + "/feed.json"}
	shop := func(title string) obj {
		return obj{"rel": web, "href": "https://shop.example/a", "titles": obj{"default": title}, "type": "text/html", "properties": obj{"x": "y"}}
	}
	write(me, shop("Shop"), mainFeed, obj{"rel": profile, "href": "https://old.example/"})
	eq(t, set(tok, []any{obj{"rel": profile, "href": "https://New.example", "titles": obj{"default": "Editor at"}},
		obj{"rel": web, "href": "https://shop.example/a", "titles": obj{"default": "My shop"}}}, []any{"https://shop.example/a", "https://old.example/"}), 204)
	eq(t, links(), []any{me, obj{"rel": profile, "href": "https://new.example/", "titles": obj{"default": "Editor at"}}, shop("My shop"), mainFeed})
	eq(t, set(tok, []any{}, []any{"https://shop.example/a", "https://new.example/"}), 409, "out of date")
	eq(t, set(tok, []any{}, []any{"https://new.example/", "https://shop.example/a"}), 204)
	eq(t, links(), []any{me, mainFeed})

	write()
	href := "https://elsewhere.example/"
	for _, rel := range []any{feed, ns + "pages", ns + "identity-keys", ns + "personal-storage", ns + "former-profile", ns + "backup", ns + "mention", "me", nil} {
		eq(t, set(tok, []any{obj{"rel": rel, "href": href}}, []any{}), 403)
	}
	for _, link := range []any{obj{"rel": web, "href": "javascript:alert(1)"}, obj{"rel": web, "href": "https://u:p@x.example/"}, obj{"rel": web},
		obj{"rel": web, "href": href, "properties": obj{}}, obj{"rel": web, "href": href, "titles": obj{"default": "a\nb"}},
		obj{"rel": profile, "href": "http://x.example/"}, obj{"rel": profile, "href": "https://x.example/a"},
		obj{"rel": profile, "href": "https://x.example:8443/"}, obj{"rel": profile, "href": "https://127.0.0.1/"}, nil, "x"} {
		eq(t, set(tok, []any{link}, []any{}), 400, jsonEncode(link))
	}
	one := obj{"rel": web, "href": href}
	eq(t, set(tok, []any{one, one}, []any{}), 400, "twice")
	eq(t, set(tok, []any{one}, nil), 400)
	var many []any
	for i := 0; i < 51; i++ {
		many = append(many, obj{"rel": web, "href": href + strings.Repeat("a", i)})
	}
	eq(t, set(tok, many, []any{}), 413)

	eq(t, set(other, []any{one}, []any{}), 403, "needs its scope")
	// External targets stay refused everywhere else, with either grant.
	for _, x := range []string{tok, other} {
		for _, rel := range []string{web, profile, feed} {
			eq(t, a.HostMeta(x, obj{"action": "add", "rel": rel, "href": href}).Status, 403, rel)
		}
		eq(t, a.HostMeta(x, obj{"action": "set-property", "property": ns + "avatar", "value": href}).Status, 403)
	}
	eq(t, links(), []any{})
}

func TestFlowHostMetaPages(t *testing.T) {
	// host-meta.json: publishes pages with titles, hidden flags and a footer, and orders them
	a := newApp(t)
	pages := "https://bigwide.net/ns/pages"
	hiddenProp := "https://bigwide.net/ns/webpup-hidden"
	client := "https://bigwide.net/ns/pups#client"
	page := func(n string) string { return ORIGIN + "/pups/pages/" + n + ".md" }
	flowWriteHostMeta(t, a, obj{"links": []any{obj{"rel": pages, "href": page("owner")}, obj{"rel": "me", "href": "https://x"}}})
	c := a.RegisterClient("app.example")
	tok := str(a.Connect(c, "write:/pups/pages/")["access_token"])
	eq(t, a.Put("/pups/pages/now.md", tok, "# Now", H{"content-type": "text/markdown"}).Status, 201)
	eq(t, a.Get("/pups/pages/now.md").Text, "# Now")
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": pages, "href": page("now"), "type": "text/markdown"}).Status, 201)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": pages, "href": page("imprint"), "titles": obj{"default": "Imprint", "de": "Impressum"},
		"properties": obj{hiddenProp: "true"}}).Status, 201)
	// Undeclared link properties, the ownership marker, bad titles
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": pages, "href": page("x"), "properties": obj{"https://bigwide.net/ns/other": "x"}}).Status, 403)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": pages, "href": page("x"), "properties": obj{client: "https://evil.example/"}}).Status, 403)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": pages, "href": page("x"), "titles": obj{"default": strings.Repeat("a", 256)}}).Status, 400)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": pages, "href": page("x"), "titles": obj{"not a tag": "x"}}).Status, 400)
	// Changing the app's own link replaces titles and properties; the owner's can't be changed.
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": pages, "href": page("now"), "type": "text/markdown", "titles": obj{"default": "Now"}}).Status, 201)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": pages, "href": page("owner"), "titles": obj{"default": "Mine"}}).Status, 409)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": pages, "href": page("owner")}).Status, 201)
	eq(t, flowLinks(a), []any{
		obj{"rel": pages, "href": page("owner")},
		obj{"rel": "me", "href": "https://x"},
		IDENTITY_LINK,
		obj{"rel": pages, "href": page("now"), "type": "text/markdown", "titles": obj{"default": "Now"}, "properties": obj{client: c.ClientID}},
		obj{"rel": pages, "href": page("imprint"), "titles": obj{"default": "Imprint", "de": "Impressum"}, "properties": obj{hiddenProp: "true", client: c.ClientID}},
	})
	// The footer
	footer := "https://bigwide.net/ns/webpup-footer"
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": footer, "value": page("footer")}).Status, 201)
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": footer, "value": ORIGIN + "/feed/footer.md"}).Status, 403)
	// Order: all links of the rel, each once, in their slots; the owner's link moves too.
	for _, hrefs := range [][]string{{page("now"), page("owner")}, {page("now"), page("now"), page("owner"), page("imprint")}, {page("now"), page("owner"), page("imprint"), page("x")}} {
		eq(t, a.HostMeta(tok, obj{"action": "order", "rel": pages, "hrefs": hrefs}).Status, 409, jsonEncode(hrefs))
	}
	eq(t, a.HostMeta(tok, obj{"action": "order", "rel": "https://bigwide.net/ns/feed", "hrefs": []any{}}).Status, 403)
	eq(t, a.HostMeta(tok, obj{"action": "order", "rel": pages, "hrefs": []string{page("imprint"), page("owner"), page("now")}}).Status, 204)
	links := flowLinks(a)
	eq(t, flowColumn(links, "href"), []any{page("imprint"), "https://x", IDENTITY_LINK["href"], page("owner"), page("now")})
	eq(t, links[3], obj{"rel": pages, "href": page("owner")})
}

func TestFlowHostMetaFormerPagesRel(t *testing.T) {
	// host-meta.json: changes the former rel of the pages to the new one once, keeping the order
	a := newApp(t)
	old, new := "https://bigwide.net/ns/webpup-pages", "https://bigwide.net/ns/pages"
	page := func(n string) string { return ORIGIN + "/pups/pages/" + n + ".md" }
	flowWriteHostMeta(t, a, obj{"links": []any{obj{"rel": old, "href": page("a"), "titles": obj{"default": "A"}}, obj{"rel": "me", "href": "https://x"},
		obj{"rel": new, "href": page("b")}, obj{"rel": old, "href": page("c"), "properties": obj{"https://bigwide.net/ns/webpup-hidden": "true"}}}})
	eq(t, flowLinks(a), []any{obj{"rel": new, "href": page("a"), "titles": obj{"default": "A"}}, obj{"rel": "me", "href": "https://x"},
		obj{"rel": new, "href": page("b")}, obj{"rel": new, "href": page("c"), "properties": obj{"https://bigwide.net/ns/webpup-hidden": "true"}},
		IDENTITY_LINK})
	ok(t, isFile(a.DataDir+"/pages-rel.json"), "marker")
	// Once: a link the owner adds by hand later stays as it is.
	flowWriteHostMeta(t, a, obj{"links": []any{obj{"rel": old, "href": page("d")}}})
	eq(t, flowLinks(a), []any{obj{"rel": old, "href": page("d")}})
}

func TestFlowHostMetaFormerPagesRelInRequests(t *testing.T) {
	// host-meta.json: takes the former rel of the pages in add, remove and order, and in declarations
	old, new := "https://bigwide.net/ns/webpup-pages", "https://bigwide.net/ns/pages"
	a := newApp(t, TestOpts{Config: map[string]any{"well_known_paths": []any{obj{"path": "/pups/pages/", "url": ORIGIN + "/pups/pages/", "rels": []any{old}}}}})
	eq(t, a.Get("/personal-storage.json").Obj()["well_known_paths"], []any{obj{"path": "/pups/pages/", "url": ORIGIN + "/pups/pages/", "rels": []any{new}}})
	page := func(n string) string { return ORIGIN + "/pups/pages/" + n + ".md" }
	client := "https://bigwide.net/ns/pups#client"
	c := a.RegisterClient("app.example")
	tok := str(a.Connect(c, "write:/pups/pages/")["access_token"])
	// Links still stored with the former rel after the migration ran: an owner's edit.
	ok(t, isFile(a.DataDir+"/pages-rel.json"), "migrated")
	flowWriteHostMeta(t, a, obj{"links": []any{obj{"rel": old, "href": page("owner")}, obj{"rel": "me", "href": "https://x"},
		obj{"rel": old, "href": page("mine"), "properties": obj{client: c.ClientID}}}})
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": old, "href": page("a")}).Status, 201)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": new, "href": page("b")}).Status, 201)
	// The owner's link of the former rel is the same link; the app's own one is rewritten with the new rel in its place.
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": new, "href": page("owner"), "titles": obj{"default": "X"}}).Status, 409)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": new, "href": page("mine"), "titles": obj{"default": "Mine"}}).Status, 201)
	mine := func(n string, more obj) obj {
		l := obj{"rel": new, "href": page(n), "properties": obj{client: c.ClientID}}
		for k, v := range more {
			l[k] = v
		}
		return l
	}
	eq(t, flowLinks(a), []any{obj{"rel": old, "href": page("owner")}, obj{"rel": "me", "href": "https://x"},
		mine("mine", obj{"titles": obj{"default": "Mine"}}), mine("a", nil), mine("b", nil)})
	// Order with either rel covers the links of both.
	eq(t, a.HostMeta(tok, obj{"action": "order", "rel": new, "hrefs": []string{page("a"), page("b"), page("mine")}}).Status, 409)
	eq(t, a.HostMeta(tok, obj{"action": "order", "rel": new, "hrefs": []string{page("b"), page("owner"), page("a"), page("mine")}}).Status, 204)
	eq(t, flowColumn(flowLinks(a), "href"), []any{page("b"), "https://x", page("owner"), page("a"), page("mine")})
	eq(t, a.HostMeta(tok, obj{"action": "order", "rel": old, "hrefs": []string{page("owner"), page("b"), page("a"), page("mine")}}).Status, 204)
	eq(t, flowColumn(flowLinks(a), "href"), []any{page("owner"), "https://x", page("b"), page("a"), page("mine")})
	// Remove with the former rel removes the app's link of the new one.
	eq(t, a.HostMeta(tok, obj{"action": "remove", "rel": old, "href": page("a")}).Status, 204)
	eq(t, a.HostMeta(tok, obj{"action": "remove", "rel": old, "href": page("owner")}).Status, 204)
	eq(t, flowColumn(flowLinks(a), "rel"), []any{old, "me", new, new})
}

func TestFlowAppsPagePassword(t *testing.T) {
	// apps page: needs the password to view and to change, and never sets a cookie
	a := newApp(t)
	a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")
	res := a.Get("/pups/apps")
	ok(t, !res.HasHeader("set-cookie"), "no cookie")
	notContains(t, res.Text, "app.example")
	res = a.Post("/pups/apps", F{"password", "nope"})
	eq(t, res.Status, 401)
	notContains(t, res.Text, "app.example")
	res = a.Post("/pups/apps", F{"password", PASSWORD})
	ok(t, !res.HasHeader("set-cookie"), "no cookie")
	includes(t, res.Text, "app.example")
	m := flowRevokeRe.FindStringSubmatch(res.Text)
	ok(t, m != nil, "remove button")
	// A removal without the password shows nothing (unlike the former Node server, which showed the list).
	res = a.Post("/pups/apps", F{"revoke", m[1]})
	eq(t, res.Status, 401)
	notContains(t, res.Text, "app.example")
	eq(t, len(a.Ctx.State.ActiveGrants()), 1)
}

func TestFlowAppsPageRemoveFiles(t *testing.T) {
	// apps page: can delete the files of a removed app, and remove links and properties
	a := newApp(t)
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/ write:/.well-known/about.md")["access_token"])
	a.Put("/appdata/app.example/a.json", tok, "{}")
	a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/name", "value": "Alice"})
	a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/r", "href": ORIGIN + "/appdata/app.example/a.json"})
	page := a.Post("/pups/apps", F{"password", PASSWORD})
	includes(t, page.Text, "https://bigwide.net/ns/name")
	res := a.Post("/pups/apps", F{"password", PASSWORD, "remove_property", "https://bigwide.net/ns/name"})
	includes(t, res.Text, "The property was removed")
	res = a.Post("/pups/apps", F{"password", PASSWORD, "remove_link", jsonEncode([]any{"https://app.example/r", ORIGIN + "/appdata/app.example/a.json"})})
	includes(t, res.Text, "The link was removed")
	eq(t, flowColumn(flowLinks(a), "rel"), []any{"https://bigwide.net/ns/personal-storage", IDENTITY_LINK["rel"]})
	m := regexp.MustCompile(`name="revoke_delete" value="([^"]+)"`).FindStringSubmatch(res.Text)
	ok(t, m != nil, "delete button")
	includes(t, a.Post("/pups/apps", F{"password", PASSWORD, "revoke_delete", m[1]}).Text, "Deleted 1 of its files")
	ok(t, !fileExists(a.DataDir+"/files/appdata/app.example"), "folder deleted")
}

func TestFlowPersistence(t *testing.T) {
	// persistence: keeps grants and tokens across restarts, storing only hashes
	first := newApp(t)
	tok := first.Connect(first.RegisterClient("app.example"), "write:/appdata/app.example/")
	second := newApp(t, TestOpts{DataDir: first.DataDir})
	eq(t, second.Put("/appdata/app.example/a.json", str(tok["access_token"]), "{}").Status, 201)
	state := readFileOr(first.DataDir+"/state.json", "")
	notContains(t, state, str(tok["access_token"]))
	notContains(t, state, str(tok["refresh_token"]))
}

func TestFlowConsentGroups(t *testing.T) {
	// consent: identity, then one checkbox for app data, feeds and profile, with the details collapsed
	a := newApp(t)
	c := a.RegisterClient("app.example")
	scope := "identify write:/appdata/app.example/ write:/feed.json write:/feed/photos.json write:/.well-known/following.opml write:/.well-known/about.md write:/pups/images/"
	page := a.Get(authorizeUrl(c, scope, pkce().Challenge)).Text
	includes(t, page, `<input type="checkbox" checked disabled> <span>Learn that you are <strong>alice.pups.test</strong></span>`)
	includes(t, page, `<input type="hidden" name="scope" value="identify">`)
	includes(t, page, `value="write:/appdata/app.example/ write:/feed.json write:/feed/photos.json write:/.well-known/following.opml write:/.well-known/about.md write:/pups/images/" checked> <span>Fully access your domain</span>`)
	eq(t, strings.Count(page, `name="scope"`), 2)
	includes(t, page, "<p><strong>Store its own data</strong></p>")
	includes(t, page, "<p><strong>Manage your feeds</strong></p>")
	includes(t, page, "<p><strong>Manage your profile</strong></p>")
	includes(t, page, "<p>Give <strong><bdi>Test App</bdi></strong> access to your domain <strong>alice.pups.test</strong>?</p>")
	notContains(t, page, "Everything the app stores is public")
	includes(t, page, "<li>its own folder (<code>/appdata/app.example/</code>)</li>")
	includes(t, page, "<li><code>/feed/photos.json</code></li>")
	includes(t, page, "<li>the list of people you follow (<code>/.well-known/following.opml</code>)</li>")
	includes(t, page, "Add links to your <code>host-meta.json</code>: <code>https://bigwide.net/ns/feed</code>")
	includes(t, page, "Set in your <code>host-meta.json</code>: <code>https://bigwide.net/ns/name</code>")
	eq(t, []any{strings.Count(page, "<details>"), strings.Count(page, `name="scope"`), strings.Contains(page, "will learn your domain")}, []any{1, 2, false})

	// Dropping the feeds and the app data keeps identity and the profile.
	tok := a.Connect(c, scope, []string{"identify", "write:/.well-known/about.md write:/pups/images/"})
	eq(t, tok["scope"], "identify write:/.well-known/about.md write:/pups/images/")
}

func TestFlowAppsPageGroups(t *testing.T) {
	// apps page: the permissions are grouped as on the consent screen
	a := newApp(t)
	a.Connect(a.RegisterClient("app.example"), "identify write:/appdata/app.example/ write:/feed.json write:/.well-known/about.md")
	page := a.Post("/pups/apps", F{"password", PASSWORD}).Text
	includes(t, page, "<li>Learn that you are <strong>alice.pups.test</strong></li>")
	includes(t, page, "<li>Store its own data\n<details>")
	includes(t, page, "<li>Manage your feeds\n<details>")
	includes(t, page, "<li>your feed (<code>/feed.json</code>)</li>")
	includes(t, page, "Set in your <code>host-meta.json</code>: <code>https://bigwide.net/ns/name</code>")
	eq(t, strings.Contains(page, "Create, replace and delete your"), false)
}
