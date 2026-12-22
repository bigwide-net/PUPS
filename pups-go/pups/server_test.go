package pups

// A folder installation, and the real request/response path: the Handler behind net/http's server (pups-php's
// tests/server_test.php, which runs PHP's built-in server).

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// folder installation: endpoints under the base path, discovery and well-known files at the domain root
func TestServerFolderInstallation(t *testing.T) {
	a := newApp(t, TestOpts{Config: map[string]any{"base_path": "/pups"}})
	doc := a.Get("/.well-known/host-meta.json").Obj()
	eq(t, asObj(asList(doc["links"])[0])["href"], ORIGIN+"/pups/personal-storage.json")
	cfg := a.Get("/pups/personal-storage.json").Obj()
	eq(t, []any{cfg["issuer"], cfg["authorization_endpoint"], cfg["storage_base"], cfg["host_meta_endpoint"]},
		[]any{ORIGIN, ORIGIN + "/pups/oauth/authorize", ORIGIN + "/pups/", ORIGIN + "/pups/pups/host-meta"})
	eq(t, a.Get("/personal-storage.json").Status, 404, "outside the base")
	eq(t, a.Get("/.well-known/oauth-authorization-server").Obj()["issuer"], ORIGIN)
	// Only /.well-known/ reaches PUPS at the domain root: no feeds, and the profile images and pages stay at storage_base.
	wk := asList(cfg["well_known_paths"])
	var paths []any
	for _, e := range wk {
		paths = append(paths, asObj(e)["path"])
	}
	eq(t, paths, []any{"/.well-known/following.opml", "/.well-known/about.md", "/.well-known/contact.vcf", "/pups/images/", "/pups/pages/"})
	_, hasURL := asObj(wk[3])["url"]
	ok(t, !hasURL, "profile images at storage_base")
	_, hasURL = asObj(wk[4])["url"]
	ok(t, !hasURL, "pages at storage_base")

	c := a.RegisterClient("app.example")
	p := pkce()
	page := a.Get(strings.Replace(authorizeUrl(c, "write:/appdata/app.example/ write:/.well-known/about.md write:/pups/images/ write:/pups/pages/", p.Challenge), "/oauth/", "/pups/oauth/", 1))
	includes(t, page.Text, `action="/pups/oauth/authorize"`)
	includes(t, page.Text, `href="/pups/pups/assets/owner.css`)
	res := a.Post("/pups/oauth/authorize", F{"request", hidden(t, page.Text, "request"), "decision", "approve", "password", PASSWORD,
		"scope", []string{"write:/appdata/app.example/", "write:/.well-known/about.md", "write:/pups/images/", "write:/pups/pages/"}})
	tok := str(a.Post("/pups/oauth/token", F{"grant_type", "authorization_code", "code", res.Location()["code"], "client_id", c.ClientID,
		"redirect_uri", c.RedirectURI, "code_verifier", p.Verifier}).Obj()["access_token"])

	res = a.Put("/pups/appdata/app.example/a.json", tok, "{}")
	eq(t, []any{res.Status, res.Header("location")}, []any{201, ORIGIN + "/pups/appdata/app.example/a.json"})
	eq(t, a.Get("/pups/appdata/app.example/a.json").Text, "{}")
	eq(t, a.Put("/appdata/app.example/a.json", tok, "{}").Status, 404, "writes only at storage_base")
	// Well-known files are written at storage_base and read at their URL at the domain root.
	eq(t, a.Put("/pups/.well-known/about.md", tok, "# Alice", H{"content-type": "text/markdown"}).Status, 201)
	got := a.Get("/.well-known/about.md")
	eq(t, []any{got.Status, got.Text, got.Header("content-security-policy")}, []any{200, "# Alice", "sandbox"})
	eq(t, a.HostMeta(tok, obj{"action": "add", "rel": "https://app.example/r", "href": ORIGIN + "/pups/appdata/app.example/a.json"}).Status, 404, "endpoint is under the base")
	hostMeta := func(body obj) *Res {
		return a.Req("POST", "/pups/pups/host-meta", H{"authorization": "Bearer " + tok, "content-type": "application/json"}, jsonEncode(body))
	}
	eq(t, hostMeta(obj{"action": "add", "rel": "https://app.example/r", "href": ORIGIN + "/pups/appdata/app.example/a.json"}).Status, 201)
	includes(t, a.Post("/pups/pups/apps", F{"password", PASSWORD}).Text, "app.example")
	eq(t, a.Put("/pups/pups/images/a.png", tok, "PNG", H{"content-type": "image/png"}).Status, 201)
	eq(t, a.Get("/pups/pups/images/a.png").Text, "PNG")
	eq(t, hostMeta(obj{"action": "set-property", "property": "https://bigwide.net/ns/avatar", "value": ORIGIN + "/pups/pups/images/a.png"}).Status, 201)
	eq(t, a.Put("/pups/pups/pages/now.md", tok, "# Now", H{"content-type": "text/markdown"}).Status, 201)
	eq(t, a.Get("/pups/pups/pages/now.md").Text, "# Now")
	eq(t, hostMeta(obj{"action": "add", "rel": "https://bigwide.net/ns/pages", "href": ORIGIN + "/pups/pups/pages/now.md", "titles": obj{"default": "Now"}}).Status, 201)
}

// serverResult is an answer of the real server.
type serverResult struct {
	Status        int
	Headers       http.Header
	Body          string
	ContentLength int64
}

// serverStart runs the Handler on a real HTTP server with the configuration in config.json (merged into the
// defaults), as `pups-go -config` does with "tls": "off". Returns its URL, the folder with config.json and the
// context.
func serverStart(t *testing.T, config map[string]any) (string, string, *Ctx) {
	t.Helper()
	dir := t.TempDir()
	srv := httptest.NewUnstartedServer(nil)
	url := "http://" + srv.Listener.Addr().String()
	c := map[string]any{"origin": url, "allow_http": true, "setup_secret": SETUP_SECRET, "data_dir": "data"}
	for k, v := range config {
		c[k] = v
	}
	os.WriteFile(dir+"/config.json", []byte(jsonEncode(c)), 0o600)
	cfg, s, err := LoadConfig(dir + "/config.json")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, []any{s.TLS, cfg.TLSMode, cfg.DataDir}, []any{"off", "off", dir + "/data"})
	Log.Quiet = true
	Log.File = logFile(cfg.DataDir)
	t.Cleanup(func() { Log.File = "" })
	ctx := NewCtx(cfg, nil, nil, nil)
	srv.Config.Handler = &Handler{Ctx: ctx}
	srv.Start()
	t.Cleanup(srv.Close)
	return url, dir, ctx
}

// serverRequest makes a request to the real server; headers alternate names and values.
func serverRequest(t *testing.T, method, url string, body string, headers ...string) serverResult {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return serverResult{res.StatusCode, res.Header, string(b), res.ContentLength}
}

const formType = "application/x-www-form-urlencoded"

// built-in server: setup, upload, ranges and the Authorization header over real HTTP
func TestServerRealHTTP(t *testing.T) {
	url, dir, ctx := serverStart(t, nil)
	http := func(method, path, body string, headers ...string) serverResult {
		return serverRequest(t, method, url+path, body, headers...)
	}
	page := http("GET", "/pups/setup", "")
	eq(t, page.Status, 200)
	includes(t, page.Body, `data-check="ok"><th scope="row">PUT and DELETE`)
	// The Authorization header and PUT reach the server (pups-php's setup checks probe this).
	probe := http("PUT", "/pups/probe", "", "Authorization", "Bearer pups-probe")
	v, _ := jsonDecodeString(probe.Body)
	eq(t, []any{asObj(v)["method"], asObj(v)["authorization"]}, []any{"PUT", true})
	res := http("POST", "/pups/setup", form(F{"step", "secret", "secret", SETUP_SECRET}), "Content-Type", formType)
	res = http("POST", "/pups/setup", form(F{"setup", hidden(t, res.Body, "setup"), "new_password", PASSWORD, "new_password2", PASSWORD}), "Content-Type", formType)
	includes(t, res.Body, "Welcome to your Personal Upload Server")

	// A grant made directly in the state, since the fake client network exists only in-process. The state is the
	// server's: it keeps the data in memory.
	code := ctx.State.CreateCode(CodeData{ClientID: "https://app.example/c.json", ClientHost: "app.example", RedirectURI: "https://app.example/cb",
		CodeChallenge: s256(strings.Repeat("v", 43)), Scope: "write:/appdata/app.example/"})
	v, _ = jsonDecodeString(http("POST", "/oauth/token", form(F{"grant_type", "authorization_code", "code", code, "client_id", "https://app.example/c.json",
		"redirect_uri", "https://app.example/cb", "code_verifier", strings.Repeat("v", 43)}), "Content-Type", formType).Body)
	tok := str(asObj(v)["access_token"])

	big := strings.Repeat("0123456789", 20000)
	res = http("PUT", "/appdata/app.example/big.txt", big, "Authorization", "Bearer "+tok, "Content-Type", "text/plain")
	eq(t, res.Status, 201)
	etag := res.Headers.Get("etag")
	res = http("GET", "/appdata/app.example/big.txt", "")
	eq(t, []any{res.Status, len(res.Body), res.Headers.Get("content-security-policy")}, []any{200, 200000, "sandbox"})
	res = http("GET", "/appdata/app.example/big.txt", "", "Range", "bytes=199990-")
	eq(t, []any{res.Status, res.Body, res.Headers.Get("content-range")}, []any{206, "0123456789", "bytes 199990-199999/200000"})
	res = http("HEAD", "/appdata/app.example/big.txt", "")
	eq(t, []any{res.Status, res.ContentLength, res.Body}, []any{200, 200000, ""})
	res = http("HEAD", "/appdata/app.example/big.txt", "", "Authorization", "Bearer "+tok)
	eq(t, []any{res.Status, res.Headers.Get("cache-control"), res.Headers.Get("etag")}, []any{200, "private, no-store", etag})
	eq(t, http("GET", "/appdata/app.example/big.txt", "", "Authorization", "Bearer invalid").Status, 401)
	eq(t, http("PUT", "/appdata/app.example/x.json", "{}", "Content-Type", "application/json").Status, 401)
	log := readFileOr(dir+"/data/pups.log", "")
	includes(t, log, "file.created client=https://app.example/c.json")
	includes(t, log, "http method=PUT url=/appdata/app.example/big.txt status=201")
}

// built-in server: a missing, broken or unedited config.php gives a clear message. pups-go reads config.json when
// it starts, and stops with the message.
func TestServerConfigErrors(t *testing.T) {
	dir := t.TempDir()
	_, _, err := LoadConfig(dir + "/config.json")
	ok(t, err != nil, "missing config.json")
	includes(t, err.Error(), "Copy config.example.json to config.json")
	os.WriteFile(dir+"/config.json", []byte(`{"origin": "https://x.example/"}`), 0o600)
	_, _, err = LoadConfig(dir + "/config.json")
	ok(t, err != nil, "broken config.json")
	includes(t, err.Error(), "'origin' must be an origin")
	// config.example.json copied without filling it in.
	os.WriteFile(dir+"/config.json", []byte(`{"origin": "https://alice.example", "setup_secret": "change me"}`), 0o600)
	_, _, err = LoadConfig(dir + "/config.json")
	ok(t, err != nil, "unedited config.json")
	includes(t, err.Error(), "'origin' is still the example domain, https://alice.example. Set it in config.json")
}
