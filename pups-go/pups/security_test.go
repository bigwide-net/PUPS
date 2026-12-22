package pups

// Sanitizing, untrusted input and size limits; unit tests. Ported from pups-php's tests/security_test.php.

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// ch is a character by code point, so that the test files contain no invisible characters.
func ch(cp int) string {
	return string(rune(cp))
}

func TestSecuritySanitizeText(t *testing.T) {
	// sanitize: cleans self-declared text like Downread
	eq(t, sanitizeText(" a"+ch(0x202e)+"b"+ch(0x200b)+"\n\tc\x07 "+ch(0xfeff), 100), "ab c")
	family := ch(0x1f468) + ch(0x200d) + ch(0x1f469) + ch(0x200d) + ch(0x1f467)
	eq(t, sanitizeText(family+" family", 100), family+" family")
	eq(t, sanitizeText(strings.Repeat(ch(0x1f600), 4), 3), ch(0x1f600)+ch(0x1f600)+"…")
	eq(t, sanitizeText(ch(0x200b), 10), nil)
	eq(t, sanitizeText(42, 10), nil)
	eq(t, sanitizeText("a\xffb", 10), nil, "invalid UTF-8")
}

func TestSecurityVisible(t *testing.T) {
	// sanitize: makes unsafe characters visible or escapes them
	eq(t, visible("/a"+ch(0x202e)+"b"), `/a\u{202e}b`)
	eq(t, escapeUnsafe("x\x1b[31m"+ch(0x9b)), `x\u001b[31m\u009b`)
	eq(t, visible("a\xffb"), `a\u{fffd}b`, "invalid UTF-8")
}

func TestSecurityHostNamesAndCspOrigins(t *testing.T) {
	// sanitize: checks host names and CSP origins strictly
	eq(t, isHostName("app.example"), true)
	eq(t, isHostName("xn--bcher-kva.example"), true)
	for _, h := range []string{"x;sandbox", "a'b.example", "a$b.example", "-a.example", "localhost", "App.example", "app.example\n"} {
		eq(t, []any{h, isHostName(h)}, []any{h, false})
	}
	eq(t, isCspOrigin("https://app.example"), true)
	eq(t, isCspOrigin("http://127.0.0.1:5173"), true)
	eq(t, isCspOrigin("https://x;sandbox"), false)
	eq(t, isCspOrigin("http://app.example"), false)
	eq(t, isCspOrigin("https://app.example\n"), false)
}

func TestSecurityClientName(t *testing.T) {
	// untrusted input: sanitizes and encodes the self-declared name on the consent screen and the apps page
	a := newApp(t)
	c := a.RegisterClient("app.example", obj{"client_name": "Good" + ch(0x202e) + " App\n<script>alert(1)</script>" + ch(0x200b) + `"x"`})
	page := a.Get(authorizeUrl(c, "write:/appdata/app.example/", pkce().Challenge))
	eq(t, page.Status, 200)
	includes(t, page.Text, "Do you want to log in with <strong><bdi>Good App &lt;script&gt;alert(1)&lt;/script&gt;&#34;x&#34;</bdi></strong> (app.example)?")
	notContains(t, page.Text, "<script>alert")
	notContains(t, page.Text, ch(0x202e))
	notContains(t, page.Text, ch(0x200b))
	a.Connect(c, "write:/appdata/app.example/")
	apps := a.Post("/pups/apps", F{"password", PASSWORD})
	includes(t, apps.Text, "<bdi>Good App &lt;script&gt;")
	notContains(t, apps.Text, ch(0x202e))
}

func TestSecurityClientMetadataUrls(t *testing.T) {
	// untrusted input: rejects unsafe URLs and host names in client metadata
	a := newApp(t)
	challenge := pkce().Challenge
	for _, extra := range []obj{{"logo_uri": "javascript:alert(1)"}, {"logo_uri": "https://app.example/a b.png"}, {"logo_uri": "https://app.example/" + ch(0x202e) + "gnp.png"},
		{"logo_uri": `https://app.example/a"onerror="x.png`}, {"redirect_uris": []any{"https://app.example;sandbox/cb"}}, {"redirect_uris": []any{"https://app.example/cb#x"}},
		{"redirect_uris": "https://app.example/cb"}, {"token_endpoint_auth_method": "client_secret_basic"}} {
		c := a.RegisterClient("app.example", extra)
		c.RedirectURI = "https://app.example;sandbox/cb"
		eq(t, []any{extra, a.Get(authorizeUrl(c, "identify", challenge)).Status}, []any{extra, 400})
	}
	res := a.Get(authorizeUrl(a.RegisterClient("x;sandbox.example"), "identify", challenge))
	eq(t, res.Status, 400)
	includes(t, res.Text, "may contain only lowercase letters, digits, hyphens and dots")
	a.Docs["https://bad.example/oauth/client.json"] = ClientFetchResult{Status: 200, Body: "{not json"}
	includes(t, a.Get(authorizeUrl(Client{ClientID: "https://bad.example/oauth/client.json", RedirectURI: "https://bad.example/cb"}, "identify", challenge)).Text, "not valid JSON")
	a.Docs["https://big.example/oauth/client.json"] = ClientFetchResult{Status: 200, TooLarge: true}
	includes(t, a.Get(authorizeUrl(Client{ClientID: "https://big.example/oauth/client.json", RedirectURI: "https://big.example/cb"}, "identify", challenge)).Text, "larger than 64 KB")
	a.Docs["https://moved.example/oauth/client.json"] = ClientFetchResult{Status: 301, Body: ""}
	includes(t, a.Get(authorizeUrl(Client{ClientID: "https://moved.example/oauth/client.json", RedirectURI: "https://moved.example/cb"}, "identify", challenge)).Text, "without redirects")
}

func TestSecurityConsentCsp(t *testing.T) {
	// untrusted input: keeps the consent page CSP to plain origins
	a := newApp(t)
	c := a.RegisterClient("app.example", obj{"redirect_uris": []any{"http://127.0.0.1/cb"}})
	c.RedirectURI = "http://127.0.0.1:5173/cb"
	res := a.Get(authorizeUrl(c, "identify", pkce().Challenge))
	includes(t, res.Header("content-security-policy"), "form-action 'self' http://127.0.0.1:5173;")
}

func TestSecurityInvisibleCharacters(t *testing.T) {
	// untrusted input: rejects invisible characters in paths, scopes and host-meta values; stores canonical hrefs
	a := newApp(t, TestOpts{Config: map[string]any{"well_known_paths": []any{
		obj{"path": "/.well-known/about.md", "url": ORIGIN + "/.well-known/about.md", "properties": []any{"https://bigwide.net/ns/name"}},
		obj{"path": "/feeds/"},
	}}})
	c := a.RegisterClient("app.example")
	eq(t, a.Get(authorizeUrl(c, "write:/feeds/%E2%80%AEx/", pkce().Challenge)).Location()["error"], "invalid_scope")
	tok := str(a.Connect(c, "write:/appdata/app.example/ write:/.well-known/about.md")["access_token"])
	eq(t, a.Put("/appdata/app.example/%E2%80%AEnosj.json", tok, "{}").Status, 400)
	eq(t, a.Put("/appdata/app.example/a%E2%81%A6.json", tok, "{}").Status, 400)
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://bigwide.net/ns/name", "value": "Alice" + ch(0x202e)}).Status, 400)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/r" + ch(0x200b), "href": ORIGIN + "/appdata/app.example/a.json"}).Status, 400)
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/r", "href": ORIGIN + "/appdata/app.example/a<b>.json"}).Status, 201)
	eq(t, asObj(asList(a.Get("/.well-known/host-meta.json").Obj()["links"])[2])["href"], ORIGIN+"/appdata/app.example/a%3Cb%3E.json")
}

func TestSecurityCanonicalHrefs(t *testing.T) {
	// untrusted input: canonical hrefs
	eq(t, canonicalHref("HTTPS://Alice.Pups.Test:443/a b/ü?q=<x>#f g"), "https://alice.pups.test/a%20b/%C3%BC?q=%3Cx%3E#f%20g")
	eq(t, canonicalHref("http://alice.pups.test"), "http://alice.pups.test/")
	eq(t, canonicalHref("https://alice.pups.test/a%2Fb%zz"), "https://alice.pups.test/a%2Fb%25zz")
	for _, bad := range []string{"javascript:alert(1)", "https://u@alice.pups.test/", "https://alice.pups.test/a/../b", `https://alice.pups.test\x`, "ftp://alice.pups.test/"} {
		throws(t, func() { canonicalHref(bad) }, "href must be")
	}
}

func TestSecurityOversizedAuthorization(t *testing.T) {
	// size limits: reject oversized authorization parameters with an error page
	a := newApp(t)
	c := a.RegisterClient("app.example")
	challenge := pkce().Challenge
	for _, extra := range [][]string{{"state", strings.Repeat("x", 1025)}, {"scope", strings.Repeat("identify ", 300)}} {
		res := a.Get(authorizeUrl(c, "identify", challenge, extra...))
		eq(t, res.Status, 400)
		ok(t, strings.HasPrefix(res.Header("content-type"), "text/html"), "HTML error page")
		includes(t, res.Text, "is longer than")
	}
	eq(t, a.Get(authorizeUrl(c, strings.TrimSpace(strings.Repeat("identify ", 21)), challenge)).Location()["error"], "invalid_scope")
}

func TestSecurityOversizedMetadata(t *testing.T) {
	// size limits: reject oversized client metadata
	a := newApp(t)
	challenge := pkce().Challenge
	var uris []any
	for i := 0; i <= 20; i++ {
		uris = append(uris, "https://app.example/cb"+strconv.Itoa(i))
	}
	for _, extra := range []obj{{"client_name": strings.Repeat("n", 1001)}, {"redirect_uris": uris}, {"logo_uri": "https://app.example/" + strings.Repeat("l", 2048) + ".png"}} {
		eq(t, a.Get(authorizeUrl(a.RegisterClient("app.example", extra), "identify", challenge)).Status, 400)
	}
	// A long but allowed name is shortened for display.
	includes(t, a.Get(authorizeUrl(a.RegisterClient("app.example", obj{"client_name": strings.Repeat("n", 1000)}), "identify", challenge)).Text,
		"<bdi>"+strings.Repeat("n", 99)+"…</bdi>")
}

func TestSecurityOversizedRequests(t *testing.T) {
	// size limits: reject oversized token requests, forms, headers, paths and host-meta values
	a := newApp(t)
	c := a.RegisterClient("app.example")
	res := a.Post("/oauth/token", F{"grant_type", "refresh_token", "client_id", c.ClientID, "refresh_token", strings.Repeat("t", 257)})
	eq(t, res.Status, 400)
	includes(t, str(res.Obj()["message"]), "refresh_token is longer than 256")
	eq(t, a.Post("/oauth/token", F{"grant_type", "x", "client_id", c.ClientID, "filler", strings.Repeat("f", 70000)}).Status, 413)
	eq(t, a.Req("POST", "/oauth/token", H{"content-type": "application/json"}, "{}").Status, 400)
	tok := str(a.Connect(c, "write:/appdata/app.example/")["access_token"])
	eq(t, a.Put("/appdata/app.example/a.json", tok, "{}", H{"if-match": `"` + strings.Repeat("e", 1100) + `"`}).Status, 400)
	eq(t, a.Put("/appdata/app.example/"+strings.Repeat("p", 600)+".json", tok, "{}").Status, 400)
	eq(t, a.Req("PUT", "/appdata/app.example/a.json", H{"authorization": "Bearer " + strings.Repeat("t", 2000), "content-type": "application/json"}, "{}").Status, 401)
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": "https://" + strings.Repeat("p", 600), "value": "x"}).Status, 400)
	eq(t, a.Req("POST", "/pups/host-meta", H{"authorization": "Bearer " + tok}, strings.Repeat(" ", 17000)).Status, 413)
}

func TestSecurityOversizedPassword(t *testing.T) {
	// size limits: reject oversized passwords on owner pages with an error page
	a := newApp(t)
	res := a.Post("/pups/apps", F{"password", strings.Repeat("p", 1025)})
	eq(t, res.Status, 400)
	includes(t, res.Text, "password is longer than 1024 characters")
	ok(t, strings.HasPrefix(res.Header("content-type"), "text/html"), "HTML error page")
}

func TestSecurityLogInjection(t *testing.T) {
	// log: values from requests cannot inject lines or terminal escapes
	a := newApp(t)
	Log.Reset()
	a.Docs["https://x.example/client.json"] = ClientFetchResult{Status: 404, Body: "nope\n2026 fake.event\x1b[31m" + ch(0x202e)}
	a.Get("/oauth/authorize?client_id=" + rawurlencode("https://x.example/client.json"))
	log := strings.Join(Log.Lines, "\n")
	eq(t, strings.Count(log, "\n"), len(Log.Lines)-1, "one line per entry")
	notContains(t, log, "\x1b")
	includes(t, log, `body="nope\n2026 fake.event\u001b[31m\u202e"`)
}

func TestSecuritySsrfAddresses(t *testing.T) {
	// ssrf: classifies addresses
	for _, v := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1", "fd00::1", "fe80::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "nonsense"} {
		eq(t, []any{v, isPublicAddress(v)}, []any{v, false})
	}
	for _, v := range []string{"1.1.1.1", "93.184.215.14", "2606:4700::1111", "::ffff:1.1.1.1"} {
		eq(t, []any{v, isPublicAddress(v)}, []any{v, true})
	}
}

func TestSecuritySsrfRealFetch(t *testing.T) {
	// ssrf: the real fetch refuses private addresses
	c := newApp(t).Config
	throws(t, func() { httpsFetchDoc(c)("https://localhost/client.json") }, "non-public address")
}

func TestSecurityConfigValidation(t *testing.T) {
	// config: validates the origin, the base path and the well-known paths
	app := func(c map[string]any) func() { return func() { newApp(t, TestOpts{Config: c}) } }
	throws(t, app(map[string]any{"origin": "http://alice.example"}), "must use https")
	throws(t, app(map[string]any{"origin": "https://alice.example/"}), "'origin' must be an origin")
	throws(t, app(map[string]any{"origin": "https://Alice.example"}), "'origin' must be an origin")
	throws(t, app(map[string]any{"base_path": "/pups/"}), "'base_path'")
	throws(t, app(map[string]any{"base_path": "/../x"}), "'base_path'")
	for _, e := range []obj{{"path": "/.well-known/host-meta.json"}, {"path": "/.well-known/acme-challenge/x"}, {"path": "/.well-known/pki-validation"},
		{"path": "/appdata/x.json"}, {"path": "/oauth/x"}, {"path": "/pups/"}, {"path": "/pups/apps"}, {"path": "/pups/imagesx/"}, {"path": "/pups/pagesx/"}, {"path": "/personal-storage.json"}, {"path": "/.hidden/x.json"},
		{"path": "/a/../b"}, {"path": "/feed/", "url": "https://elsewhere.example/feed/"}, {"path": "/feed/", "url": ORIGIN + "/feed"},
		{"path": "/x.json", "properties": []any{"https://bigwide.net/ns/pups#client"}},
		{"path": "/pups/pages/", "link_properties": []any{"https://bigwide.net/ns/pups#client"}}} {
		part := ""
		if e["path"] == "/.well-known/acme-challenge/x" {
			part = "single files"
		}
		throws(t, func() { parseWellKnown([]any{e}, ORIGIN, "") }, part)
	}
	eq(t, parseWellKnown([]any{obj{"path": "/feed/", "url": ORIGIN + "/feed/", "rels": []any{"r"}}}, ORIGIN, "")[0].Rels, []string{"r"})
	eq(t, parseWellKnown([]any{obj{"path": "/pups/images/"}}, ORIGIN, "")[0].Path, "/pups/images/")
	eq(t, parseWellKnown([]any{obj{"path": "/pups/pages/", "link_properties": []any{"https://bigwide.net/ns/webpup-hidden"}}}, ORIGIN, "")[0].LinkProperties,
		[]string{"https://bigwide.net/ns/webpup-hidden"})
	images := parseWellKnown(nil, ORIGIN, "")[5]
	eq(t, []any{images.Path, images.URLProperties, images.SingleRels}, []any{"/pups/images/", []string{"https://bigwide.net/ns/avatar", "https://bigwide.net/ns/banner"}, []string{}})
	// The former rel of the pages counts as the new one.
	p := parseWellKnown([]any{obj{"path": "/pups/pages/", "rels": []any{"https://bigwide.net/ns/webpup-pages", "https://bigwide.net/ns/pages", "r"},
		"single_rels": []any{"https://bigwide.net/ns/webpup-pages"}}}, ORIGIN, "")[0]
	eq(t, []any{p.Path, p.URL, p.Rels, p.Properties, p.LinkProperties, p.SingleRels, p.URLProperties, p.Description},
		[]any{"/pups/pages/", nil, []string{"https://bigwide.net/ns/pages", "r"}, []string{}, []string{}, []string{"https://bigwide.net/ns/pages"}, []string{}, nil})
	pages := parseWellKnown(nil, ORIGIN, "")[6]
	eq(t, []any{pages.Path, pages.Rels, pages.LinkProperties, pages.URLProperties},
		[]any{"/pups/pages/", []string{"https://bigwide.net/ns/pages"}, []string{"https://bigwide.net/ns/webpup-hidden", "https://bigwide.net/ns/webpup-homepage"}, []string{"https://bigwide.net/ns/webpup-footer"}})
}

func TestSecuritySourceFiles(t *testing.T) {
	// source files contain no literal control or invisible characters
	root, _ := filepath.Abs("..")
	skip := regexp.MustCompile(`^(pups/shared/webpup|data|certs|\.git)/`)
	ext := regexp.MustCompile(`\.(go|js|css|md|sh|json)$`)
	var found []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, p)
		if err == nil && d.IsDir() && skip.MatchString(rel+"/") {
			return fs.SkipDir
		}
		if err != nil || d.IsDir() || !ext.MatchString(d.Name()) {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 1<<20), 1<<24)
		for i := 1; s.Scan(); i++ {
			line := strings.NewReplacer("\t", "", "\r", "").Replace(s.Text())
			if unsafeRe.MatchString(line) || !utf8.ValidString(line) {
				found = append(found, rel+":"+strconv.Itoa(i))
			}
		}
		return nil
	})
	eq(t, found, nil)
}
