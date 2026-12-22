package pups

// Private areas (RFC-6 "Private areas"): /appdata/<client-host>/private/ and declared paths in /pups/private/. A port
// of pups-php's tests/private_test.php.

import (
	"fmt"
	"strings"
	"testing"
)

// privateWithInbox is a server that declares the default well-known paths and a private inbox.
func privateWithInbox(t *testing.T, config map[string]any) *TestApp {
	c := map[string]any{"well_known_paths": append(defaultWellKnown(ORIGIN, ""), obj{"path": "/pups/private/inbox/", "description": "your inbox"})}
	for k, v := range config {
		c[k] = v
	}
	return newApp(t, TestOpts{Config: c})
}

// privateNoStore: every response for a private path, errors included, must not be cached.
func privateNoStore(t *testing.T, res *Res, what string, cacheControl ...string) {
	t.Helper()
	cc := "no-store"
	if len(cacheControl) > 0 {
		cc = cacheControl[0]
	}
	eq(t, []any{what, res.Header("cache-control"), res.Header("vary")}, []any{what, cc, "Authorization"})
	eq(t, res.Header("access-control-allow-origin"), "*", what+": CORS")
}

func privateBearer(token string) H {
	return H{"authorization": "Bearer " + token}
}

// private areas: an app writes and reads its private folder; nobody else can, and no answer tells whether a file
// exists
func TestPrivateAppFolder(t *testing.T) {
	a := newApp(t)
	tok := a.Token(a.RegisterClient("app.example"), "write:/appdata/app.example/")
	other := a.Token(a.RegisterClient("other.example"), "write:/appdata/other.example/")
	identify := a.Token(a.RegisterClient("reader.example"), "identify")
	file := "/appdata/app.example/private/drafts/a.json"
	Log.Reset()
	res := a.Put(file, tok, `{"secret":1}`, H{"if-none-match": "*"})
	eq(t, res.Status, 201)
	etag := res.Header("etag")
	var logged []string
	for _, l := range Log.Lines {
		if strings.Contains(l, "file.created") {
			logged = append(logged, l)
		}
	}
	includes(t, strings.Join(logged, "\n"), "path=/appdata/app.example/private/drafts/a.json")
	notContains(t, strings.Join(logged, "\n"), "url=", "no public URL for a private file")

	for _, method := range []string{"GET", "HEAD"} {
		res := a.Req(method, file, privateBearer(tok), "")
		body := ""
		if method == "GET" {
			body = `{"secret":1}`
		}
		eq(t, []any{method, res.Status, res.Header("etag"), res.Text}, []any{method, 200, etag, body})
		privateNoStore(t, res, method+" 200", "private, no-store")
		for k, v := range map[string]string{"content-type": "application/json; charset=utf-8", "x-content-type-options": "nosniff", "content-security-policy": "sandbox"} {
			eq(t, res.Header(k), v, k)
		}
	}
	res = a.Get(file, H{"authorization": "Bearer " + tok, "if-none-match": etag})
	eq(t, res.Status, 304)
	privateNoStore(t, res, "304", "private, no-store")

	// The same answers for an existing and a missing file, until the token covers the path.
	for _, path := range []string{file, "/appdata/app.example/private/missing.json"} {
		for _, h := range []H{{}, {"authorization": "Basic YTpi"}} {
			res := a.Get(path, h)
			eq(t, []any{path, res.Status, res.Obj()["error"], res.Header("www-authenticate")}, []any{path, 401, "invalid_token", "Bearer"})
			privateNoStore(t, res, path+" without token")
		}
		res := a.Req("HEAD", path, nil, "")
		eq(t, []any{res.Status, res.Header("www-authenticate")}, []any{401, "Bearer"})
		privateNoStore(t, res, "HEAD without token")
		for _, auth := range []string{"Bearer invalid", "Bearer"} {
			res := a.Get(path, H{"authorization": auth})
			eq(t, []any{path, res.Status, res.Obj()["error"], res.Header("www-authenticate")}, []any{path, 401, "invalid_token", `Bearer error="invalid_token"`})
			privateNoStore(t, res, path+", "+auth)
		}
		for _, token := range []string{other, identify} {
			res := a.Get(path, privateBearer(token))
			eq(t, []any{path, res.Status, res.Obj()["error"], res.Header("www-authenticate")}, []any{path, 403, "insufficient_scope", `Bearer error="insufficient_scope"`})
			privateNoStore(t, res, path+", another app")
		}
	}
	res = a.Get("/appdata/app.example/private/missing.json", privateBearer(tok))
	eq(t, []any{res.Status, res.Obj()["error"]}, []any{404, "not_found"})
	privateNoStore(t, res, "missing file")
	// An invalid path in the private area isn't cached either.
	privateNoStore(t, a.Get("/appdata/app.example/private/.hidden.json", privateBearer(tok)), "invalid path")
	// Nor is the service worker refusal; the token is checked first.
	eq(t, a.Get(file, H{"service-worker": "script"}).Status, 401)
	// Another spelling of the path on a case-insensitive disk is private too.
	for _, path := range []string{"/APPDATA/app.example/PRIVATE/drafts/a.json", "/appdata/app.example/Private/drafts/a.json"} {
		eq(t, []any{path, a.Get(path).Status}, []any{path, 401})
	}
	// Another app can't write there either.
	eq(t, a.Put("/appdata/app.example/private/b.json", other, "{}").Status, 403)

	// Public files are unchanged: no token needed, cached with revalidation.
	a.Put("/appdata/app.example/public.json", tok, "{}")
	res = a.Get("/appdata/app.example/public.json")
	eq(t, []any{res.Status, res.Header("cache-control"), res.Header("vary")}, []any{200, "no-cache", "Authorization"})
	eq(t, a.Get("/appdata/app.example/private").Status, 404, "a file named private is public")
	ok(t, !a.Get("/appdata/app.example/missing.json").HasHeader("cache-control"), "public 404s as before")
	eq(t, a.Get("/appdata/app.example/public.json", privateBearer(other)).Header("cache-control"), "private, no-store")

	// Deleting works as for any file.
	eq(t, a.Req("DELETE", file, privateBearer(tok), "").Status, 204)
	eq(t, a.Get(file, privateBearer(tok)).Status, 404)
}

// private areas: read and write scopes for a declared path in /pups/private/
func TestPrivateDeclaredPaths(t *testing.T) {
	a := privateWithInbox(t, map[string]any{"post_fallback": true})
	doc := a.Get("/personal-storage.json").Obj()
	var declared []any
	for _, e := range asList(doc["well_known_paths"]) {
		if asObj(e)["path"] == "/pups/private/inbox/" {
			declared = append(declared, e)
		}
	}
	eq(t, declared, []any{obj{"path": "/pups/private/inbox/"}})
	includes(t, jsonEncode(a.Get("/.well-known/oauth-authorization-server").Obj()["scopes_supported"]), `"write:/pups/private/inbox/","read:/pups/private/inbox/"`)

	w := a.Connect(a.RegisterClient("writer.example"), "write:/pups/private/inbox/")
	eq(t, w["scope"], "write:/pups/private/inbox/")
	writer := str(w["access_token"])
	r := a.Connect(a.RegisterClient("reader.example"), "identify read:/pups/private/inbox/")
	eq(t, r["scope"], "identify read:/pups/private/inbox/")
	reader := str(r["access_token"])
	sub := a.Token(a.RegisterClient("sub.example"), "read:/pups/private/inbox/2026/")
	own := a.Token(a.RegisterClient("app.example"), "write:/appdata/app.example/")

	file := "/pups/private/inbox/2026/n1.json"
	eq(t, a.Put(file, writer, `{"n":1}`).Status, 201)
	ok(t, isFile(a.DataDir+"/files/pups/private/inbox/2026/n1.json"), "stored with the other files, which are never served directly")
	for _, x := range []struct{ who, token string }{{"writer", writer}, {"reader", reader}, {"sub", sub}} {
		res := a.Get(file, privateBearer(x.token))
		eq(t, []any{x.who, res.Status, res.Text}, []any{x.who, 200, `{"n":1}`})
		privateNoStore(t, res, x.who, "private, no-store")
	}
	res := a.Get(file, privateBearer(own))
	eq(t, res.Status, 403)
	privateNoStore(t, res, "another scope")
	eq(t, a.Get("/pups/private/inbox/n0.json", privateBearer(sub)).Status, 403, "outside the narrower read scope")
	eq(t, a.Get("/pups/private/inbox/missing.json", privateBearer(reader)).Status, 404)
	res = a.Get(file)
	eq(t, []any{res.Status, res.Header("www-authenticate")}, []any{401, "Bearer"})
	privateNoStore(t, res, "no token")

	// A read scope never writes: not with PUT or DELETE, not through the POST fallback, not in host-meta.json.
	for i, res := range []*Res{a.Put(file, reader, "{}"), a.Put("/pups/private/inbox/new.json", reader, "{}"),
		a.Req("DELETE", file, privateBearer(reader), ""),
		a.Req("POST", "/pups/post?method=PUT&path=%2Fpups%2Fprivate%2Finbox%2Fx.json", H{"authorization": "Bearer " + reader, "content-type": "application/json"}, "{}"),
		a.Req("POST", "/pups/post?method=DELETE&path=%2Fpups%2Fprivate%2Finbox%2F2026%2Fn1.json", privateBearer(reader), "")} {
		eq(t, []any{i, res.Status, res.Obj()["error"]}, []any{i, 403, "insufficient_scope"})
	}
	eq(t, a.Get(file, privateBearer(reader)).Text, `{"n":1}`, "unchanged")
	ok(t, !isFile(a.DataDir+"/files/pups/private/inbox/new.json"), "nothing stored")
	eq(t, a.HostMeta(reader, obj{"action": "add", "rel": "https://reader.example/rel/x", "href": ORIGIN + file}).Status, 403)

	// Read scopes exist only for declared private paths.
	c := a.RegisterClient("app.example")
	challenge := pkce().Challenge
	for _, scope := range []string{"read:/pups/private/", "read:/pups/private/other/", "read:/pups/private/inboxx/", "read:/feed/", "read:/feed.json", "read:/pups/images/",
		"read:/appdata/app.example/", "read:/appdata/app.example/private/", "read:/", "read:/pups/private/inbox/../x/", "write:/pups/private/", "write:/pups/private/other/"} {
		loc := a.Get(authorizeUrl(c, scope, challenge)).Location()
		eq(t, []any{scope, loc["error"]}, []any{scope, "invalid_scope"})
		includes(t, loc["error_description"], "private")
	}
	plain := newApp(t)
	eq(t, plain.Get(authorizeUrl(plain.RegisterClient("app.example"), "read:/pups/private/inbox/", challenge)).Location()["error"], "invalid_scope", "not declared by default")
}

// private areas: a group of their own on the consent screen and the apps page
func TestPrivateConsent(t *testing.T) {
	a := privateWithInbox(t, nil)
	c := a.RegisterClient("app.example")
	page := a.Get(authorizeUrl(c, "identify read:/pups/private/inbox/", pkce().Challenge)).Text
	includes(t, page, `value="read:/pups/private/inbox/" checked> <span>Fully access your domain</span>`)
	includes(t, page, "<p><strong>Read non-public content</strong></p>")
	includes(t, page, "<li>read your inbox (<code>/pups/private/inbox/</code>)</li>")
	notContains(t, page, "Manage your profile")

	scope := "write:/.well-known/about.md write:/pups/private/inbox/2026/ read:/pups/private/inbox/"
	page = a.Get(authorizeUrl(c, scope, pkce().Challenge)).Text
	includes(t, page, `value="write:/.well-known/about.md write:/pups/private/inbox/2026/ read:/pups/private/inbox/" checked>`)
	includes(t, page, "<p><strong>Manage your profile</strong></p>")
	includes(t, page, "<p><strong>Manage non-public content</strong></p>")
	includes(t, page, "<li>read, create, replace and delete files under <code>/pups/private/inbox/2026/</code></li>")
	includes(t, page, "<li>read your inbox (<code>/pups/private/inbox/</code>)</li>")
	ok(t, strings.Index(page, "Manage your profile") < strings.Index(page, "Manage non-public content"), "private data comes last")

	a.Connect(c, "identify read:/pups/private/inbox/")
	apps := a.Post("/pups/apps", F{"password", PASSWORD}).Text
	includes(t, apps, "<li>Read non-public content\n<details>")
	includes(t, apps, "<li>read your inbox (<code>/pups/private/inbox/</code>)</li>")
}

// private areas: private files cannot be linked or used as property values in host-meta.json
func TestPrivateNoLinks(t *testing.T) {
	a := newApp(t)
	tok := a.Token(a.RegisterClient("app.example"), "write:/appdata/app.example/ write:/pups/images/")
	a.Put("/appdata/app.example/private/a.png", tok, "PNG", H{"content-type": "image/png"})
	res := a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/rel/x", "href": ORIGIN + "/appdata/app.example/private/a.png"})
	eq(t, res.Status, 403)
	includes(t, str(res.Obj()["message"]), "Private files can't be linked")
	res = a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/avatar", "value": ORIGIN + "/appdata/app.example/private/a.png"})
	eq(t, res.Status, 403)
	includes(t, str(res.Obj()["message"]), "Private files can't be linked")
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/rel/x", "href": ORIGIN + "/appdata/app.example/a.png"}).Status, 201, "public files can")
}

// private areas: configuration of paths in /pups/private/
func TestPrivateConfiguration(t *testing.T) {
	eq(t, parseWellKnown([]any{obj{"path": "/pups/private/inbox/"}}, ORIGIN, "")[0].Path, "/pups/private/inbox/")
	settings := parseWellKnown([]any{obj{"path": "/pups/private/settings.json", "description": "your settings"}}, ORIGIN, "")[0]
	eq(t, []any{settings.Path, settings.URL, settings.Rels, strOrDefault(settings.Description, "")}, []any{"/pups/private/settings.json", nil, []any{}, "your settings"})
	for _, kv := range []struct {
		k string
		v any
	}{{"url", ORIGIN + "/pups/private/inbox/"}, {"rels", []any{"r"}}, {"properties", []any{"p"}}, {"link_properties", []any{"p"}}, {"url_properties", []any{"p"}}} {
		throws(t, func() { parseWellKnown([]any{obj{"path": "/pups/private/inbox/", kv.k: kv.v}}, ORIGIN, "") }, "Private paths have no")
	}
	for _, p := range []string{"/pups/private/", "/pups/privatex/", "/PUPS/private/inbox/", "/pups/Private/inbox/", "/APPDATA/x/", "/pups/private/.x/"} {
		throws(t, func() { parseWellKnown([]any{obj{"path": p}}, ORIGIN, "") }, "")
	}
	var found []string
	for _, e := range parseWellKnown(nil, ORIGIN, "") {
		if strings.Contains(e.Path, "private") {
			found = append(found, e.Path)
		}
	}
	eq(t, len(found), 0, fmt.Sprint("none by default: ", found))
}
