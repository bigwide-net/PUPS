package pups

// Identity tokens: the scope, the token exchange, the JWK Set and the log on the apps page. Ported from
// pups-php's tests/identity_test.php.

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const identityAccess = "urn:ietf:params:oauth:token-type:access_token"

// identityExchange is a token exchange request for https://polls.example.com; fields add to it or replace its fields
// (a []string repeats a field).
func identityExchange(a *TestApp, client Client, subject string, fields F) *Res {
	f := append(F{}, fields...)
	given := map[string]bool{}
	for i := 0; i < len(fields); i += 2 {
		given[fields[i].(string)] = true
	}
	defaults := F{"grant_type", TOKEN_EXCHANGE, "client_id", client.ClientID, "subject_token", subject, "subject_token_type", identityAccess, "audience", "https://polls.example.com"}
	for i := 0; i < len(defaults); i += 2 {
		if !given[defaults[i].(string)] {
			f = append(f, defaults[i], defaults[i+1])
		}
	}
	return a.Post("/oauth/token", f)
}

func jwtRaw(token string, i int) []byte {
	b, _ := fromB64url(strings.Split(token, ".")[i])
	return b
}

func jwtPart(token string, i int) obj {
	v, _ := jsonDecode(jwtRaw(token, i))
	return asObj(v)
}

// identityKeyOrder are the member names of a JSON object, in their order.
func identityKeyOrder(raw []byte) []string {
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.Token()
	var out []string
	for d.More() {
		k, _ := d.Token()
		out = append(out, k.(string))
		var skip json.RawMessage
		d.Decode(&skip)
	}
	return out
}

func identityKeys(a *TestApp, prefix string) []any {
	return asList(a.Get(prefix + "/pups/jwks.json").Obj()["keys"])
}

// identityVerifies: whether the token's signature checks out with the published key of its kid, as a server that
// checks the token would do it.
func identityVerifies(a *TestApp, token string) bool {
	kid := jwtPart(token, 0)["kid"]
	var jwk obj
	for _, k := range identityKeys(a, "") {
		if asObj(k)["kid"] == kid {
			jwk = asObj(k)
			break
		}
	}
	if jwk == nil {
		return false
	}
	n, _ := fromB64url(str(jwk["n"]))
	e, _ := fromB64url(str(jwk["e"]))
	_, p := coseToKey(map[any]any{int64(1): int64(3), int64(3): int64(-257), int64(-1): n, int64(-2): e})
	block, _ := pem.Decode([]byte(p))
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	parts := strings.Split(token, ".")
	sig, valid := fromB64url(parts[2])
	if err != nil || !valid {
		return false
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return rsa.VerifyPKCS1v15(pub.(*rsa.PublicKey), crypto.SHA256, digest[:], sig) == nil
}

func TestIdentityAudiences(t *testing.T) {
	// identity tokens: audiences are https origins without path, port 443, local names or IP addresses
	for _, v := range []string{"https://polls.example.com", "https://polls.example.com:8443", "https://xn--bcher-kva.example", "https://a.b"} {
		ok(t, isAudience(v), v+" is an audience")
	}
	for _, v := range []string{"https://polls.example.com/", "https://polls.example.com/vote", "http://polls.example.com", "https://Polls.example.com", "https://polls.example.com:443",
		"https://polls.example.com:08443", "https://polls.example.com:65536", "https://polls.example.com:", "https://polls.example.com?x", "https://polls.example.com#x",
		"https://u@polls.example.com", "https://127.0.0.1", "https://[::1]", "https://localhost", "https://a.localhost", "https://printer.local", "https://intranet",
		"https://a.123", "https://bücher.example", " https://polls.example.com", "https://polls.example.com\n", ""} {
		ok(t, !isAudience(v), jsonEncode(v)+" is no audience")
	}
}

func TestIdentityAnnounced(t *testing.T) {
	// identity tokens: are announced, with the key set
	a := newApp(t)
	cfg := a.Get("/personal-storage.json").Obj()
	eq(t, []any{cfg["scopes_supported"], cfg["jwks_uri"]}, []any{[]any{"identify", "write:/appdata/", "profile-links", "identity-tokens"}, ORIGIN + "/pups/jwks.json"})
	m := a.Get("/.well-known/oauth-authorization-server").Obj()
	eq(t, []any{m["jwks_uri"], m["grant_types_supported"], contains(asList(m["scopes_supported"]), any("identity-tokens"))},
		[]any{ORIGIN + "/pups/jwks.json", []any{"authorization_code", "refresh_token", TOKEN_EXCHANGE}, true})
	r := a.Get("/pups/jwks.json")
	eq(t, []any{r.Status, r.Header("access-control-allow-origin"), r.Header("cache-control"), r.Header("content-type")},
		[]any{200, "*", "public, max-age=600", "application/json; charset=utf-8"})
	keys := asList(r.Obj()["keys"])
	eq(t, len(keys), 1)
	var set struct{ Keys []json.RawMessage }
	json.Unmarshal([]byte(r.Text), &set)
	eq(t, identityKeyOrder(set.Keys[0]), []string{"kty", "use", "alg", "kid", "n", "e"})
	k := asObj(keys[0])
	eq(t, []any{k["kty"], k["use"], k["alg"], k["e"]}, []any{"RSA", "sig", "RS256", "AQAB"})
	ok(t, regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-[A-Za-z0-9_-]{8}$`).MatchString(str(k["kid"])), "kid: date and random suffix")
	n, _ := fromB64url(str(k["n"]))
	eq(t, len(n), 256, "2048 bits")
	eq(t, identityKeys(a, ""), keys, "the same key next time")
	eq(t, a.Req("HEAD", "/pups/jwks.json", nil, "").Status, 200, "HEAD")
	eq(t, a.Req("OPTIONS", "/pups/jwks.json", nil, "").Header("access-control-allow-origin"), "*", "preflight")
	eq(t, a.Req("PUT", "/pups/jwks.json", H{"authorization": "Bearer x", "content-type": "application/json"}, "{}").Status, 405)

	// The private key is in the data directory, readable for the server only, and nowhere in the storage.
	file := a.DataDir + "/identity-key.json"
	st, err := os.Stat(file)
	ok(t, err == nil, "key file")
	eq(t, int(st.Mode().Perm()), 0o600, "mode")
	includes(t, readFileOr(file, ""), "PRIVATE KEY")
	inStorage, _ := filepath.Glob(a.DataDir + "/files/*key*")
	eq(t, len(inStorage), 0, "not in the storage")

	// A folder installation has the key set under its base.
	f := newApp(t, TestOpts{Config: map[string]any{"base_path": "/pups"}})
	eq(t, f.Get("/pups/personal-storage.json").Obj()["jwks_uri"], ORIGIN+"/pups/pups/jwks.json")
	eq(t, f.Get("/.well-known/oauth-authorization-server").Obj()["jwks_uri"], ORIGIN+"/pups/pups/jwks.json")
	eq(t, len(identityKeys(f, "/pups")), 1)
	eq(t, f.Get("/pups/jwks.json").Status, 404, "outside the base")
}

func TestIdentityHostMetaLink(t *testing.T) {
	// identity tokens: host-meta.json links the key set, and no app can add such a link
	links := func(a *TestApp) []any { return asList(a.Get("/.well-known/host-meta.json").Obj()["links"]) }
	rel := str(IDENTITY_LINK["rel"])
	a := newApp(t)
	eq(t, links(a)[1], IDENTITY_LINK)
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")["access_token"])
	r := a.HostMeta(tok, obj{"action": "add", "rel": rel, "href": ORIGIN + "/appdata/app.example/keys.json"})
	eq(t, []any{r.Status, r.Obj()["error"]}, []any{403, "rel_not_allowed"})
	o := a.HostMeta(tok, obj{"action": "order", "rel": rel, "hrefs": []any{IDENTITY_LINK["href"]}})
	eq(t, []any{o.Status, o.Obj()["message"]}, []any{403, "This link relation is reserved"})
	var withRel []any
	for _, l := range links(a) {
		if asObj(l)["rel"] == rel {
			withRel = append(withRel, l)
		}
	}
	eq(t, withRel, []any{IDENTITY_LINK})

	// A folder installation: host-meta.json at the domain root links the key set under the base.
	f := newApp(t, TestOpts{Config: map[string]any{"base_path": "/pups"}})
	folderLink := obj{}
	for k, v := range IDENTITY_LINK {
		folderLink[k] = v
	}
	folderLink["href"] = ORIGIN + "/pups/pups/jwks.json"
	eq(t, links(f)[1], folderLink)

	// A stored host-meta.json gets the link once; if the owner removes it, it stays removed.
	file := "/.well-known/host-meta.json"
	me := obj{"rel": "me", "href": "https://x.example/"}
	u := newApp(t)
	u.Ctx.Files.Write(file, jsonEncode(obj{"links": []any{me}}))
	os.Remove(u.DataDir + "/identity-link.json")
	eq(t, links(u), []any{me, IDENTITY_LINK})
	u.Ctx.Files.Write(file, jsonEncode(obj{"links": []any{me}}))
	eq(t, links(u), []any{me}, "not added again")

	// A link that is there already stays, also one to another issuer.
	other := obj{"rel": rel, "href": "https://id.example/keys.json", "properties": obj{"https://bigwide.net/ns/issuer": "https://id.example"}}
	v := newApp(t)
	v.Ctx.Files.Write(file, jsonEncode(obj{"links": []any{other}}))
	os.Remove(v.DataDir + "/identity-link.json")
	eq(t, links(v), []any{other})
	ok(t, isFile(v.DataDir+"/identity-link.json"), "marker")
}

func TestIdentityConsentGroup(t *testing.T) {
	// identity tokens: need their own consent group, with confirmation, and come with a refresh token
	a := newApp(t)
	app := a.RegisterClient("reader.example")
	page := a.Get(authorizeUrl(app, "identify identity-tokens", pkce().Challenge)).Text
	includes(t, page, `<input type="checkbox" name="scope" value="identity-tokens" checked> <span>Authenticate you on other sites</span>`)
	includes(t, page, "It can prove to any site that it acts for you, whenever you use it there, e.g. to vote in polls")
	includes(t, page, `name="password"`)
	// The group comes after the path groups.
	page = a.Get(authorizeUrl(app, "identity-tokens write:/appdata/reader.example/", pkce().Challenge)).Text
	ok(t, strings.Index(page, `value="identity-tokens"`) > strings.Index(page, `value="write:/appdata/reader.example/"`), "after the path groups")

	tok := a.Connect(app, "identify identity-tokens")
	_, hasRefresh := tok["refresh_token"]
	eq(t, []any{tok["scope"], hasRefresh}, []any{"identify identity-tokens", true})
	tok = a.Connect(app, "identity-tokens")
	_, hasRefresh = tok["refresh_token"]
	ok(t, hasRefresh, "alone too")
	// Without confirmation, nothing is granted.
	res, _ := a.Approve(app, "identity-tokens", nil, "wrong password")
	eq(t, res.Status, 401)
	// On the apps page, as on the consent screen.
	includes(t, a.Post("/pups/apps", F{"password", PASSWORD}).Text, "<li>Authenticate you on other sites")
}

func TestIdentitySignedTokens(t *testing.T) {
	// identity tokens: are signed tokens for one audience, which the published key checks
	a := newApp(t)
	app := a.RegisterClient("reader.example")
	tok := a.Connect(app, "identify identity-tokens write:/appdata/reader.example/")
	access := str(tok["access_token"])
	r := identityExchange(a, app, access, nil)
	eq(t, []any{r.Status, r.Header("cache-control"), r.Header("access-control-allow-origin")}, []any{200, "no-store", "*"})
	body := r.Obj()
	eq(t, []any{body["issued_token_type"], body["token_type"], body["expires_in"]}, []any{"urn:ietf:params:oauth:token-type:jwt", "Bearer", 60})
	jwt := str(body["access_token"])
	eq(t, jwtPart(jwt, 0), obj{"typ": "at+jwt", "alg": "RS256", "kid": asObj(identityKeys(a, "")[0])["kid"]})
	eq(t, identityKeyOrder(jwtRaw(jwt, 0)), []string{"typ", "alg", "kid"})
	claims := jwtPart(jwt, 1)
	eq(t, identityKeyOrder(jwtRaw(jwt, 1)), []string{"iss", "sub", "aud", "client_id", "iat", "exp", "jti"})
	eq(t, []any{claims["iss"], claims["sub"], claims["aud"], claims["client_id"]}, []any{ORIGIN, ORIGIN + "/", "https://polls.example.com", app.ClientID})
	iat, _ := asInt(claims["iat"])
	exp, _ := asInt(claims["exp"])
	eq(t, exp-iat, 60)
	ok(t, max(iat-time.Now().Unix(), time.Now().Unix()-iat) < 5, "iat is now")
	jti, _ := fromB64url(str(claims["jti"]))
	eq(t, len(jti), 16, "jti: 128 bits")
	ok(t, identityVerifies(a, jwt), "the published key checks the signature")
	changed := "AAAA"
	if jwt[len(jwt)-4:] == "AAAA" {
		changed = "BBBB"
	}
	ok(t, !identityVerifies(a, jwt[:len(jwt)-4]+changed), "not a changed signature")
	again := str(identityExchange(a, app, access, F{"audience", "https://polls.example.com:8443"}).Obj()["access_token"])
	ok(t, jwtPart(again, 1)["jti"] != claims["jti"], "a new jti every time")
	eq(t, jwtPart(again, 1)["aud"], "https://polls.example.com:8443")

	// A read token, for fetching personal feeds: scope read, 24 hours.
	read := identityExchange(a, app, access, F{"audience", "https://comments.example.org", "scope", "read"}).Obj()
	eq(t, []any{read["issued_token_type"], read["token_type"], read["expires_in"], read["scope"]}, []any{"urn:ietf:params:oauth:token-type:jwt", "Bearer", 86400, "read"})
	readToken := str(read["access_token"])
	rc := jwtPart(readToken, 1)
	eq(t, identityKeyOrder(jwtRaw(readToken, 1)), []string{"iss", "sub", "aud", "client_id", "scope", "iat", "exp", "jti"})
	iat, _ = asInt(rc["iat"])
	exp, _ = asInt(rc["exp"])
	eq(t, []any{rc["scope"], rc["aud"], exp - iat}, []any{"read", "https://comments.example.org", 86400})
	ok(t, identityVerifies(a, readToken), "the published key checks the read token")

	// Never accepted by the upload API.
	eq(t, a.Put("/appdata/reader.example/x.json", jwt, "{}").Status, 401)
	eq(t, a.Put("/appdata/reader.example/x.json", readToken, "{}").Status, 401)
	eq(t, a.Put("/appdata/reader.example/x.json", access, "{}").Status, 201)
	eq(t, a.Get("/appdata/reader.example/x.json", H{"authorization": "Bearer " + jwt}).Status, 401)
}

func TestIdentityRefused(t *testing.T) {
	// identity tokens: are refused without the scope, for another app, a bad audience or extra parameters, and after
	// revocation
	a := newApp(t)
	app := a.RegisterClient("reader.example")
	writer := a.RegisterClient("writer.example")
	plain := a.Connect(writer, "write:/appdata/writer.example/")
	eq(t, identityExchange(a, writer, str(plain["access_token"]), nil).Obj()["error"], "invalid_scope")
	tok := a.Connect(app, "identity-tokens")
	access := str(tok["access_token"])
	eq(t, identityExchange(a, writer, access, nil).Obj()["error"], "invalid_grant", "another app")
	eq(t, identityExchange(a, app, "nonsense", nil).Obj()["error"], "invalid_grant")
	eq(t, identityExchange(a, app, str(tok["refresh_token"]), nil).Obj()["error"], "invalid_grant", "a refresh token")
	for _, audience := range []string{"https://polls.example.com/", "https://polls.example.com/vote", "http://polls.example.com", "https://127.0.0.1", "https://localhost",
		"https://user@polls.example.com", "https://polls.example.com?x=1", "https://polls.example.com#x"} {
		eq(t, identityExchange(a, app, access, F{"audience", audience}).Obj()["error"], "invalid_target", audience)
	}
	eq(t, identityExchange(a, app, access, F{"audience", []string{"https://a.example", "https://b.example"}}).Obj()["error"], "invalid_target", "two audiences")
	eq(t, identityExchange(a, app, access, F{"audience", []string{}}).Obj()["error"], "invalid_target", "no audience")
	for _, extra := range []F{{"resource", "https://polls.example.com"}, {"actor_token", "x"}, {"actor_token_type", identityAccess}, {"requested_token_type", identityAccess}} {
		eq(t, identityExchange(a, app, access, extra).Obj()["error"], "invalid_request", jsonEncode(extra))
	}
	for _, scope := range []any{"identify", "read write", "write", []string{"read", "read"}} {
		eq(t, identityExchange(a, app, access, F{"scope", scope}).Obj()["error"], "invalid_scope", jsonEncode(scope))
	}
	eq(t, identityExchange(a, app, access, F{"requested_token_type", "urn:ietf:params:oauth:token-type:jwt"}).Status, 200)
	eq(t, identityExchange(a, app, access, F{"subject_token_type", []string{}}).Obj()["error"], "invalid_request", "no subject_token_type")
	eq(t, identityExchange(a, app, "", nil).Obj()["error"], "invalid_request", "no subject_token")

	// After an hour the access token has expired; a refreshed one works.
	a.Offset += 3601_000
	eq(t, identityExchange(a, app, access, nil).Obj()["error"], "invalid_grant", "expired")
	tok = a.Refresh(app, str(tok["refresh_token"])).Obj()
	eq(t, identityExchange(a, app, str(tok["access_token"]), nil).Status, 200)
	a.Post("/oauth/revoke", F{"token", str(tok["refresh_token"]), "client_id", app.ClientID})
	eq(t, identityExchange(a, app, str(tok["access_token"]), nil).Obj()["error"], "invalid_grant", "revoked")
	// Removed on the apps page.
	tok = a.Connect(app, "identity-tokens")
	a.Post("/pups/apps", F{"revoke", a.Ctx.State.ActiveGrants()[0].ID, "password", PASSWORD})
	eq(t, identityExchange(a, app, str(tok["access_token"]), nil).Obj()["error"], "invalid_grant", "removed")
}

func TestIdentityLimitedLoggedReplaced(t *testing.T) {
	// identity tokens: are limited per minute, logged on the apps page, and the owner can replace the key
	a := newApp(t)
	app := a.RegisterClient("reader.example")
	other := a.RegisterClient("other.example")
	// The apps page lists the newest grant first.
	otherTok := str(a.Connect(other, "identity-tokens")["access_token"])
	tok := str(a.Connect(app, "identity-tokens")["access_token"])
	for i := 0; i < 59; i++ {
		f := F{"audience", "https://groups.example.com"}
		if i < 2 {
			f = append(f, "scope", "read")
		}
		eq(t, identityExchange(a, app, tok, f).Status, 200)
	}
	last := str(identityExchange(a, app, tok, nil).Obj()["access_token"])
	limited := identityExchange(a, app, tok, nil)
	eq(t, []any{limited.Status, limited.Obj()["error"], limited.Header("retry-after")}, []any{429, "slow_down", "60"})
	eq(t, identityExchange(a, other, otherTok, nil).Status, 200, "per grant")
	a.Offset += 61_000
	eq(t, identityExchange(a, app, tok, F{"audience", "https://groups.example.com"}).Status, 200, "a minute later")

	html := a.Post("/pups/apps", F{"password", PASSWORD}).Text
	includes(t, html, "Acted as you on other sites in the last 30 days:")
	includes(t, html, "<li><code>polls.example.com</code>: once, last <time")
	includes(t, html, "<li><code>groups.example.com</code>: 60 times (2 times for reading), last <time")
	// groups.example.com was the latest.
	ok(t, strings.Index(html, "groups.example.com</code>") < strings.Index(html, "polls.example.com</code>: once"), "the latest first")
	eq(t, strings.Count(html, "polls.example.com</code>: once"), 2, "each app its own")
	kid := str(asObj(identityKeys(a, "")[0])["kid"])
	includes(t, html, "<code>"+kid+"</code>")
	includes(t, html, `<button type="submit" name="replace_signing_key" value="1">Replace the signing key</button>`)

	// Replacing the key needs a fresh confirmation.
	a.Post("/pups/apps", F{"replace_signing_key", "1", "password", "wrong"})
	eq(t, asObj(identityKeys(a, "")[0])["kid"], kid, "not replaced")
	html = a.Post("/pups/apps", F{"replace_signing_key", "1", "password", PASSWORD}).Text
	keys := identityKeys(a, "")
	newKid := str(asObj(keys[0])["kid"])
	eq(t, []any{len(keys), newKid == kid}, []any{1, false})
	includes(t, html, "The signing key was replaced; the new one is "+newKid+".")
	ok(t, !identityVerifies(a, last), "the old key checks nothing")
	ok(t, identityVerifies(a, str(identityExchange(a, app, tok, nil).Obj()["access_token"])), "the new key signs")

	// The log is kept for 30 days.
	a.Offset += 31 * 24 * 3600_000
	html = a.Post("/pups/apps", F{"password", PASSWORD}).Text
	notContains(t, html, "Acted as you on other sites")
	includes(t, html, "reader.example")
}

func TestIdentityTurnedOff(t *testing.T) {
	// identity tokens: without the openssl extension, the server offers none (pups-go: with IdentityTokens off)
	a := newApp(t)
	a.Config.IdentityTokens = false
	cfg := a.Get("/personal-storage.json").Obj()
	_, hasJwks := cfg["jwks_uri"]
	eq(t, []any{cfg["scopes_supported"], hasJwks}, []any{[]any{"identify", "write:/appdata/", "profile-links"}, false})
	m := a.Get("/.well-known/oauth-authorization-server").Obj()
	_, hasJwks = m["jwks_uri"]
	eq(t, []any{hasJwks, m["grant_types_supported"], contains(asList(m["scopes_supported"]), any("identity-tokens"))}, []any{false, []any{"authorization_code", "refresh_token"}, false})
	eq(t, a.Get("/pups/jwks.json").Status, 404)
	var rels []any
	for _, l := range asList(a.Get("/.well-known/host-meta.json").Obj()["links"]) {
		rels = append(rels, asObj(l)["rel"])
	}
	eq(t, rels, []any{"https://bigwide.net/ns/personal-storage"}, "no link to keys")
	app := a.RegisterClient("reader.example")
	res := a.Get(authorizeUrl(app, "identify identity-tokens", pkce().Challenge))
	eq(t, []any{res.Status, res.Location()["error"]}, []any{302, "invalid_scope"})
	tok := a.Connect(app, "write:/appdata/reader.example/")
	eq(t, identityExchange(a, app, str(tok["access_token"]), nil).Obj()["error"], "unsupported_grant_type")
	html := a.Post("/pups/apps", F{"password", PASSWORD, "replace_signing_key", "1"}).Text
	notContains(t, html, "Signing key")
	ok(t, !isFile(a.DataDir+"/identity-key.json"), "no key made")
}
