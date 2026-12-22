package pups

// The test harness, a port of pups-php's tests/lib.php: each TestApp is a fresh server with its own data
// directory, a fake network for client metadata documents and webmentions, and a clock the test can move. Requests
// run in-process through handle().

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

const ORIGIN = "https://alice.pups.test"
const PASSWORD = "correct horse battery staple"
const SETUP_SECRET = "the-setup-secret-for-tests"

// IDENTITY_LINK is the link to the keys of the identity tokens (RFC-10), which the server puts into host-meta.json.
var IDENTITY_LINK = obj{"rel": "https://bigwide.net/ns/identity-keys", "type": "application/jwk-set+json", "href": ORIGIN + "/pups/jwks.json",
	"properties": obj{"https://bigwide.net/ns/issuer": ORIGIN}}

// --- Assertions ---------------------------------------------------------------------------------

func show(v any) string {
	if s, ok := v.(string); ok && len(s) > 300 {
		v = s[:300] + "…"
	}
	return jsonEncode(v)
}

// normalize makes values comparable: JSON round trip, so that structs, maps and decoded JSON compare equal.
func normalize(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	d.Decode(&out)
	return out
}

// eq fails the test unless actual equals expected (compared as JSON).
func eq(tb testing.TB, actual, expected any, what ...string) {
	tb.Helper()
	if jsonEncode(normalize(actual)) != jsonEncode(normalize(expected)) {
		tb.Fatalf("%sexpected %s, got %s", prefix(what), show(expected), show(actual))
	}
}

func ok(tb testing.TB, cond bool, what string) {
	tb.Helper()
	if !cond {
		tb.Fatal(what)
	}
}

// includes is pups-php's contains(): fails unless haystack contains needle.
func includes(tb testing.TB, haystack, needle string, what ...string) {
	tb.Helper()
	if !strings.Contains(haystack, needle) {
		tb.Fatalf("%sexpected to contain %s in %s", prefix(what), show(needle), show(haystack))
	}
}

func notContains(tb testing.TB, haystack, needle string, what ...string) {
	tb.Helper()
	if strings.Contains(haystack, needle) {
		tb.Fatalf("%sexpected not to contain %s", prefix(what), show(needle))
	}
}

// throws fails unless fn panics with a message containing messagePart.
func throws(tb testing.TB, fn func(), messagePart string) {
	tb.Helper()
	var msg string
	panicked := func() (p bool) {
		defer func() {
			if r := recover(); r != nil {
				p, msg = true, errorOf(r).Error()
			}
		}()
		fn()
		return false
	}()
	if !panicked {
		tb.Fatalf("expected a panic containing %s", show(messagePart))
	}
	includes(tb, msg, messagePart)
}

func prefix(what []string) string {
	if len(what) > 0 && what[0] != "" {
		return what[0] + ": "
	}
	return ""
}

// --- Harness ------------------------------------------------------------------------------------

// Res is a response as the tests see it.
type Res struct {
	Status  int
	Headers map[string]string
	Text    string
}

// Header is a response header, or "".
func (r *Res) Header(name string) string {
	return r.Headers[strings.ToLower(name)]
}

// HasHeader reports whether the response has the header.
func (r *Res) HasHeader(name string) bool {
	_, ok := r.Headers[strings.ToLower(name)]
	return ok
}

// JSON is the decoded body (numbers as json.Number), or nil.
func (r *Res) JSON() any {
	v, _ := jsonDecodeString(r.Text)
	return v
}

// Obj is the body as a JSON object.
func (r *Res) Obj() obj {
	return asObj(r.JSON())
}

// Location is the query of the Location header, with `_url` the URL without the query.
func (r *Res) Location() map[string]string {
	loc := r.Header("location")
	out := map[string]string{}
	base, query, _ := strings.Cut(loc, "?")
	q, _ := url.ParseQuery(query)
	for k, v := range q {
		out[k] = v[0]
	}
	out["_url"] = base
	return out
}

var hiddenRe = regexp.MustCompile(`name="([^"]*)" value="([^"]*)"`)

// hidden is the value of a hidden form field.
func hidden(tb testing.TB, page, name string) string {
	tb.Helper()
	for _, m := range hiddenRe.FindAllStringSubmatch(page, -1) {
		if html.UnescapeString(m[1]) == name {
			return html.UnescapeString(m[2])
		}
	}
	tb.Fatalf("no field %s in the page", name)
	return ""
}

// pageJson is the JSON embedded for owner.js, or nil.
func pageJson(page, id string) obj {
	m := regexp.MustCompile(`(?s)<script type="application/json" id="` + regexp.QuoteMeta(id) + `">(.*?)</script>`).FindStringSubmatch(page)
	if m == nil {
		return nil
	}
	v, _ := jsonDecodeString(m[1])
	return asObj(v)
}

// F is a form: names and values (a value may be a []string for a repeated field), in order.
type F []any

// form encodes a form: form(F{"a", "1", "b", []string{"x", "y"}}).
func form(pairs F) string {
	var out []string
	for i := 0; i+1 < len(pairs); i += 2 {
		k := fmt.Sprint(pairs[i])
		switch v := pairs[i+1].(type) {
		case []string:
			for _, x := range v {
				out = append(out, rawurlencode(k)+"="+rawurlencode(x))
			}
		default:
			out = append(out, rawurlencode(k)+"="+rawurlencode(fmt.Sprint(v)))
		}
	}
	return strings.Join(out, "&")
}

// Posted is a POST request the server made, such as a mention sent.
type Posted struct {
	URL  string
	Body string
}

// TestApp is a fresh server for one test.
type TestApp struct {
	tb      testing.TB
	Ctx     *Ctx
	Config  *Config
	DataDir string
	// Docs are client metadata documents by URL.
	Docs map[string]ClientFetchResult
	// Web are documents for webmention checks and answers to POSTs, by URL.
	Web map[string]HTTPResult
	// Fetched are the URLs fetched for webmention checks, in order.
	Fetched []string
	// Posted are the POST requests the server made, answered from Web.
	Posted []Posted
	// Offset is added to the clock, in ms.
	Offset int64
}

// TestOpts are newApp()'s options.
type TestOpts struct {
	// Config is merged into the test configuration.
	Config map[string]any
	// NoOwner: no owner is set up.
	NoOwner bool
	// DataDir reuses a data directory.
	DataDir string
}

// newApp makes a TestApp. The built-in mention and comment receiver is off unless a test turns it on, so that the
// other tests see host-meta.json and the configuration document as they were before it existed.
func newApp(tb testing.TB, opts ...TestOpts) *TestApp {
	tb.Helper()
	var o TestOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	Log.Quiet = true
	Log.File = ""
	a := &TestApp{tb: tb, Docs: map[string]ClientFetchResult{}, Web: map[string]HTTPResult{}}
	a.DataDir = o.DataDir
	if a.DataDir == "" {
		a.DataDir = tb.TempDir()
	}
	c := map[string]any{"origin": ORIGIN, "data_dir": a.DataDir, "site_dir": tb.TempDir(), "setup_secret": SETUP_SECRET, "mentions": false, "comments": false}
	for k, v := range o.Config {
		c[k] = v
	}
	a.Config = ConfigFromMap(c, nil, "")
	a.Ctx = NewCtx(a.Config, func(u string) ClientFetchResult {
		if d, ok := a.Docs[u]; ok {
			return d
		}
		return ClientFetchResult{Status: 404, Body: "not found"}
	}, func() int64 { return time.Now().UnixMilli() + a.Offset }, func(u string) HTTPResult {
		a.Fetched = append(a.Fetched, u)
		return a.web(u)
	})
	a.Ctx.Send = func(u string, _ H, body string) HTTPResult {
		a.Posted = append(a.Posted, Posted{u, body})
		return a.web(u)
	}
	if !o.NoOwner && a.Ctx.State.Owner() == nil {
		h := hashPassword(PASSWORD)
		a.Ctx.State.CreateOwner(&h, nil)
	}
	return a
}

func (a *TestApp) web(u string) HTTPResult {
	if r, ok := a.Web[u]; ok {
		if r.Headers == nil {
			r.Headers = map[string]string{}
		}
		return r
	}
	return HTTPResult{Status: 404, Headers: map[string]string{}, Body: "not found"}
}

// Req makes a request. headers alternate names and values.
func (a *TestApp) Req(method, target string, headers H, body string) *Res {
	hd := map[string]string{}
	for k, v := range headers {
		hd[strings.ToLower(k)] = v
	}
	if _, ok := hd["content-length"]; body != "" && !ok {
		hd["content-length"] = fmt.Sprint(len(body))
	}
	r := handle(NewRequest(method, target, hd, strings.NewReader(body)), a.Ctx)
	text := r.Body
	if r.File != nil && method != "HEAD" {
		b := readFileOr(r.File.Path, "")
		end := min(int64(len(b)), r.File.Offset+r.File.Length)
		text = b[min(r.File.Offset, end):end]
	}
	if method == "HEAD" {
		text = ""
	}
	out := map[string]string{}
	for k, v := range r.Headers() {
		out[strings.ToLower(k)] = v
	}
	return &Res{Status: r.Status, Headers: out, Text: text}
}

// Get makes a GET request.
func (a *TestApp) Get(target string, headers ...H) *Res {
	return a.Req("GET", target, firstH(headers), "")
}

// Post posts a form (an F or an encoded string).
func (a *TestApp) Post(target string, f any, headers ...H) *Res {
	body, ok := f.(string)
	if !ok {
		body = form(f.(F))
	}
	h := H{"content-type": "application/x-www-form-urlencoded"}
	for k, v := range firstH(headers) {
		h[k] = v
	}
	return a.Req("POST", target, h, body)
}

// Put uploads a file with a bearer token.
func (a *TestApp) Put(path, token, body string, headers ...H) *Res {
	h := H{"authorization": "Bearer " + token, "content-type": "application/json"}
	for k, v := range firstH(headers) {
		h[strings.ToLower(k)] = v
	}
	return a.Req("PUT", path, h, body)
}

func firstH(h []H) H {
	if len(h) > 0 && h[0] != nil {
		return h[0]
	}
	return H{}
}

// Client is a registered test app.
type Client struct {
	ClientID    string
	RedirectURI string
	Host        string
}

// RegisterClient publishes a client metadata document for an app on host; extra is merged into it.
func (a *TestApp) RegisterClient(host string, extra ...obj) Client {
	clientID := "https://" + host + "/oauth/client.json"
	redirectURI := "https://" + host + "/callback"
	doc := obj{"client_id": clientID, "client_name": "Test App", "redirect_uris": []any{redirectURI}}
	for _, e := range extra {
		for k, v := range e {
			doc[k] = v
		}
	}
	a.Docs[clientID] = ClientFetchResult{Status: 200, Body: jsonEncode(doc)}
	return Client{clientID, redirectURI, host}
}

// PKCE is a code verifier and its challenge.
type PKCE struct{ Verifier, Challenge string }

func pkce() PKCE {
	v := randomToken(32)
	return PKCE{v, s256(v)}
}

// authorizeUrl is the URL of an authorization request; extra are more parameters, alternating names and values.
func authorizeUrl(c Client, scope, challenge string, extra ...string) string {
	params := map[string]string{"response_type": "code", "client_id": c.ClientID, "redirect_uri": c.RedirectURI, "scope": scope, "state": "xyz",
		"code_challenge": challenge, "code_challenge_method": "S256"}
	order := []string{"response_type", "client_id", "redirect_uri", "scope", "state", "code_challenge", "code_challenge_method"}
	for i := 0; i+1 < len(extra); i += 2 {
		if _, ok := params[extra[i]]; !ok {
			order = append(order, extra[i])
		}
		params[extra[i]] = extra[i+1]
	}
	var pairs []string
	for _, k := range order {
		pairs = append(pairs, k, params[k])
	}
	return "/oauth/authorize?" + buildQuery(pairs...)
}

// Approve runs the authorization request and approves it, granting grant (default: all of scope). Returns the
// redirect response and the verifier.
func (a *TestApp) Approve(c Client, scope string, grant []string, password ...string) (*Res, string) {
	a.tb.Helper()
	pw := PASSWORD
	if len(password) > 0 {
		pw = password[0]
	}
	p := pkce()
	page := a.Get(authorizeUrl(c, scope, p.Challenge))
	eq(a.tb, page.Status, 200, "consent page")
	if grant == nil {
		grant = strings.Split(scope, " ")
	}
	res := a.Post("/oauth/authorize", F{"request", hidden(a.tb, page.Text, "request"), "decision", "approve", "password", pw, "scope", grant})
	return res, p.Verifier
}

// Exchange redeems a code.
func (a *TestApp) Exchange(c Client, code, verifier string) *Res {
	return a.Post("/oauth/token", F{"grant_type", "authorization_code", "code", code, "client_id", c.ClientID, "redirect_uri", c.RedirectURI, "code_verifier", verifier})
}

// Connect connects an app: authorization, approval and code exchange. Returns the token response.
func (a *TestApp) Connect(c Client, scope string, grant ...[]string) obj {
	a.tb.Helper()
	var g []string
	if len(grant) > 0 {
		g = grant[0]
	}
	res, verifier := a.Approve(c, scope, g)
	eq(a.tb, res.Status, 303, "approval")
	t := a.Exchange(c, res.Location()["code"], verifier)
	eq(a.tb, t.Status, 200, "code exchange")
	return t.Obj()
}

// Token is Connect()'s access token.
func (a *TestApp) Token(c Client, scope string) string {
	a.tb.Helper()
	return str(a.Connect(c, scope)["access_token"])
}

func (a *TestApp) Refresh(c Client, token string) *Res {
	return a.Post("/oauth/token", F{"grant_type", "refresh_token", "refresh_token", token, "client_id", c.ClientID})
}

// HostMeta posts a change of host-meta.json.
func (a *TestApp) HostMeta(token string, body any) *Res {
	return a.Req("POST", "/pups/host-meta", H{"authorization": "Bearer " + token, "content-type": "application/json"}, jsonEncode(body))
}

// --- A software authenticator for the passkey tests --------------------------------------------------

// Bytes is a CBOR byte string (as opposed to a text string).
type Bytes []byte

// cborKV is a CBOR map in order.
type cborKV [][2]any

func cbor(v any) []byte {
	head := func(major byte, n int) []byte {
		switch {
		case n < 24:
			return []byte{major<<5 | byte(n)}
		case n < 256:
			return []byte{major<<5 | 24, byte(n)}
		case n < 65536:
			return binary.BigEndian.AppendUint16([]byte{major<<5 | 25}, uint16(n))
		}
		return binary.BigEndian.AppendUint32([]byte{major<<5 | 26}, uint32(n))
	}
	switch x := v.(type) {
	case int:
		if x >= 0 {
			return head(0, x)
		}
		return head(1, -1-x)
	case Bytes:
		return append(head(2, len(x)), x...)
	case string:
		return append(head(3, len(x)), x...)
	case []any:
		out := head(4, len(x))
		for _, e := range x {
			out = append(out, cbor(e)...)
		}
		return out
	case cborKV:
		out := head(5, len(x))
		for _, kv := range x {
			out = append(append(out, cbor(kv[0])...), cbor(kv[1])...)
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := head(5, len(x))
		for _, k := range keys {
			out = append(append(out, cbor(k)...), cbor(x[k])...)
		}
		return out
	}
	panic("Unsupported CBOR value")
}

// Authenticator is a software passkey.
type Authenticator struct {
	RpID    string
	Origin  string
	CredID  []byte
	key     *ecdsa.PrivateKey
	Counter uint32
}

func newAuthenticator(rpID, origin string) *Authenticator {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return &Authenticator{RpID: rpID, Origin: origin, CredID: randomBytes(16), key: key}
}

func (au *Authenticator) clientData(typ, challenge, origin string) string {
	if origin == "" {
		origin = au.Origin
	}
	return jsonEncode(obj{"type": typ, "challenge": challenge, "origin": origin, "crossOrigin": false})
}

// Create is a registration response for navigator.credentials.create() options, as JSON.
func (au *Authenticator) Create(options obj) string {
	pub, _ := au.key.PublicKey.ECDH()
	raw := pub.Bytes()
	cose := cbor(cborKV{{1, 2}, {3, -7}, {-1, 1}, {-2, Bytes(raw[1:33])}, {-3, Bytes(raw[33:65])}})
	rp := sha256.Sum256([]byte(au.RpID))
	authData := append(rp[:], 0x45)
	authData = binary.BigEndian.AppendUint32(authData, au.Counter)
	authData = append(authData, make([]byte, 16)...)
	authData = binary.BigEndian.AppendUint16(authData, uint16(len(au.CredID)))
	authData = append(append(authData, au.CredID...), cose...)
	att := cbor(cborKV{{"fmt", "none"}, {"attStmt", cborKV{}}, {"authData", Bytes(authData)}})
	return jsonEncode(obj{"id": b64url(au.CredID), "rawId": b64url(au.CredID), "type": "public-key", "response": obj{
		"clientDataJSON":    b64url([]byte(au.clientData("webauthn.create", str(options["challenge"]), ""))),
		"attestationObject": b64url(att),
		"transports":        []any{"internal"},
	}})
}

// Get is an assertion for navigator.credentials.get() options, as JSON. origin "" is the authenticator's; flags
// default to 0x05 (user present and verified).
func (au *Authenticator) Get(options obj, origin string, flags ...byte) string {
	f := byte(0x05)
	if len(flags) > 0 {
		f = flags[0]
	}
	au.Counter++
	rp := sha256.Sum256([]byte(au.RpID))
	authData := binary.BigEndian.AppendUint32(append(rp[:], f), au.Counter)
	clientData := au.clientData("webauthn.get", str(options["challenge"]), origin)
	cd := sha256.Sum256([]byte(clientData))
	digest := sha256.Sum256(append(append([]byte{}, authData...), cd[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, au.key, digest[:])
	return jsonEncode(obj{"id": b64url(au.CredID), "rawId": b64url(au.CredID), "type": "public-key", "response": obj{
		"clientDataJSON": b64url([]byte(clientData)), "authenticatorData": b64url(authData), "signature": b64url(sig),
	}})
}
