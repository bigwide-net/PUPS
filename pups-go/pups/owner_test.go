package pups

// Setup, passkeys, the sign-in and server pages (pups-php's tests/owner_test.php).

import (
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// setup: needs the setup secret, works once, then is gone
func TestOwnerSetup(t *testing.T) {
	a := newApp(t, TestOpts{NoOwner: true})
	eq(t, newApp(t, TestOpts{Config: map[string]any{"setup_secret": "short"}, NoOwner: true}).Get("/pups/setup").Status, 503, "secret too short")
	eq(t, a.Get("/pups/apps").Status, 303, "apps page redirects to setup")
	page := a.Get("/pups/setup")
	eq(t, page.Status, 200)
	includes(t, page.Text, "Setup secret")
	res := a.Post("/pups/setup", F{"step", "secret", "secret", "wrong"})
	eq(t, res.Status, 400)
	includes(t, res.Text, "Wrong setup secret")
	res = a.Post("/pups/setup", F{"step", "secret", "secret", SETUP_SECRET})
	includes(t, res.Text, "Choose how you sign in")
	token := hidden(t, res.Text, "setup")
	includes(t, a.Post("/pups/setup", F{"setup", token, "new_password", "short", "new_password2", "short"}).Text, "at least 12 characters")
	includes(t, a.Post("/pups/setup", F{"setup", token, "new_password", "long enough password", "new_password2", "different password"}).Text, "do not match")
	includes(t, a.Post("/pups/setup", F{"setup", token}).Text, "Register a passkey or choose a password")
	res = a.Post("/pups/setup", F{"setup", token, "new_password", "long enough password", "new_password2", "long enough password"})
	includes(t, res.Text, "Welcome to your Personal Upload Server")
	eq(t, a.Get("/pups/setup").Status, 404)
	eq(t, a.Post("/pups/setup", F{"setup", token, "new_password", "another password!!", "new_password2", "another password!!"}).Status, 404)
	includes(t, a.Post("/pups/apps", F{"password", "long enough password"}).Text, "No app has access")
	eq(t, a.Ctx.State.Owner().Passkeys, []Passkey{})
}

// setup checks: a data directory in the web root gets a config.php line, or the note that it is the right place.
// pups-go has no web root of PHP files and no .htaccess, so this checks pups-go's checks instead: the data
// directory and the web root must be writable, and detected.json says that writes need no POST fallback.
func TestOwnerSetupChecks(t *testing.T) {
	a := newApp(t, TestOpts{NoOwner: true})
	check := func(title string) EnvCheck {
		for _, x := range environmentChecks(a.Ctx) {
			if x.Title == title {
				return x
			}
		}
		t.Fatalf("no check %s", title)
		return EnvCheck{}
	}
	eq(t, check("Data directory").Level, "ok")
	includes(t, check("Data directory").Detail, realPath(a.DataDir))
	eq(t, check("Web root").Level, "ok")
	eq(t, check("PUT and DELETE").Level, "ok")
	eq(t, check("HTTPS").Level, "ok")
	v, _ := jsonDecodeString(readFileOr(a.DataDir+"/detected.json", ""))
	eq(t, asObj(v)["post_fallback"], false, "detected.json")
	includes(t, a.Get("/pups/setup").Text, `data-check="ok"><th scope="row">Data directory`)

	os.Chmod(a.Config.SiteDir, 0o555)
	defer os.Chmod(a.Config.SiteDir, 0o755)
	if writableDir(a.Config.SiteDir) {
		t.Skip("running as a user who can write anywhere")
	}
	eq(t, check("Web root").Level, "warn")
	includes(t, check("Web root").Detail, "is not writable for PUPS")
}

// setup: rate-limits wrong secrets
func TestOwnerSetupRateLimit(t *testing.T) {
	a := newApp(t, TestOpts{NoOwner: true})
	for i := 0; i < 5; i++ {
		a.Post("/pups/setup", F{"step", "secret", "secret", "wrong"})
	}
	includes(t, a.Post("/pups/setup", F{"step", "secret", "secret", SETUP_SECRET}).Text, "Too many failed attempts")
}

// passkeys: register at setup, then confirm owner actions with them
func TestOwnerPasskeys(t *testing.T) {
	a := newApp(t, TestOpts{NoOwner: true})
	au := newAuthenticator("alice.pups.test", ORIGIN)
	page := a.Post("/pups/setup", F{"step", "secret", "secret", SETUP_SECRET})
	options := pageJson(page.Text, "passkey-create-options")
	eq(t, asObj(options["rp"])["id"], "alice.pups.test")
	eq(t, asObj(asList(options["pubKeyCredParams"])[0])["alg"], -7)
	res := a.Post("/pups/setup", F{"setup", hidden(t, page.Text, "setup"), "passkey_registration", au.Create(options)})
	includes(t, res.Text, "Welcome to your Personal Upload Server")
	owner := a.Ctx.State.Owner()
	eq(t, []any{len(owner.Passkeys), owner.PasswordHash, owner.Passkeys[0].Alg}, []any{1, nil, -7})

	// The apps page offers the passkey and accepts an assertion.
	unlock := a.Get("/pups/apps")
	get := pageJson(unlock.Text, "passkey-get-options")
	eq(t, asObj(asList(get["allowCredentials"])[0])["id"], owner.Passkeys[0].ID)
	notContains(t, unlock.Text, `name="password"`, "no password field without a password")
	res = a.Post("/pups/apps", F{"passkey", au.Get(get, "")})
	eq(t, res.Status, 200)
	includes(t, res.Text, "No app has access")

	// The same challenge works only once; other origins and missing user verification fail.
	assertion := au.Get(get, "")
	eq(t, a.Post("/pups/apps", F{"passkey", assertion}).Status, 401)
	get = pageJson(a.Get("/pups/apps").Text, "passkey-get-options")
	eq(t, a.Post("/pups/apps", F{"passkey", au.Get(get, "https://evil.example")}).Status, 401)
	get = pageJson(a.Get("/pups/apps").Text, "passkey-get-options")
	eq(t, a.Post("/pups/apps", F{"passkey", au.Get(get, "", 0x01)}).Status, 401)

	// A cloned authenticator (counter going backwards) fails.
	get = pageJson(a.Get("/pups/apps").Text, "passkey-get-options")
	au.Counter = 0
	eq(t, a.Post("/pups/apps", F{"passkey", au.Get(get, "")}).Status, 401)
	a.Ctx.State.LoginSucceeded()

	// Approving an app with the passkey.
	au.Counter = 100
	c := a.RegisterClient("app.example")
	p := pkce()
	page = a.Get(authorizeUrl(c, "identify", p.Challenge))
	res = a.Post("/oauth/authorize", F{"request", hidden(t, page.Text, "request"), "decision", "approve", "scope", "identify",
		"passkey", au.Get(pageJson(page.Text, "passkey-get-options"), "")})
	eq(t, res.Status, 303)
	eq(t, a.Exchange(c, res.Location()["code"], p.Verifier).Status, 200)
}

// sign-in page: change the password, add and remove passkeys
func TestOwnerSignInPage(t *testing.T) {
	a := newApp(t)
	eq(t, a.Post("/pups/sign-in", F{"password", "wrong"}).Status, 401)
	page := a.Post("/pups/sign-in", F{"password", PASSWORD})
	includes(t, page.Text, "You have no passkey")
	res := a.Post("/pups/sign-in", F{"password", PASSWORD, "new_password", "my new password", "new_password2", "my new password"})
	includes(t, res.Text, "Your password was changed")
	eq(t, a.Post("/pups/apps", F{"password", PASSWORD}).Status, 401, "old password")
	a.Ctx.State.LoginSucceeded()

	au := newAuthenticator("alice.pups.test", ORIGIN)
	page = a.Post("/pups/sign-in", F{"password", "my new password"})
	res = a.Post("/pups/sign-in", F{"password", "my new password", "passkey_registration", au.Create(pageJson(page.Text, "passkey-create-options"))})
	includes(t, res.Text, "The passkey was added")
	id := a.Ctx.State.Owner().Passkeys[0].ID
	// The page offers the passkey options once, for both forms.
	eq(t, strings.Count(res.Text, `id="passkey-get-options"`), 1)
	res = a.Post("/pups/sign-in", F{"passkey", au.Get(pageJson(res.Text, "passkey-get-options"), ""), "remove_passkey", id})
	includes(t, res.Text, "The passkey was removed")
	eq(t, a.Ctx.State.Owner().Passkeys, []Passkey{})
}

// sign-in page: the only passkey of an owner without password cannot be removed
func TestOwnerOnlyPasskey(t *testing.T) {
	a := newApp(t, TestOpts{NoOwner: true})
	au := newAuthenticator("alice.pups.test", ORIGIN)
	page := a.Post("/pups/setup", F{"step", "secret", "secret", SETUP_SECRET})
	a.Post("/pups/setup", F{"setup", hidden(t, page.Text, "setup"), "passkey_registration", au.Create(pageJson(page.Text, "passkey-create-options"))})
	id := a.Ctx.State.Owner().Passkeys[0].ID
	get := pageJson(a.Get("/pups/sign-in").Text, "passkey-get-options")
	includes(t, a.Post("/pups/sign-in", F{"passkey", au.Get(get, ""), "remove_passkey", id}).Text, "only way to sign in")
	eq(t, len(a.Ctx.State.Owner().Passkeys), 1)
}

// owner login: rate-limited after 5 failures, and every attempt is logged without the password
func TestOwnerLoginRateLimit(t *testing.T) {
	a := newApp(t)
	Log.Reset()
	for i := 0; i < 5; i++ {
		eq(t, a.Post("/pups/apps", F{"password", "wrong-" + string(rune('0'+i))}).Status, 401)
	}
	includes(t, a.Post("/pups/apps", F{"password", PASSWORD}).Text, "Too many failed attempts")
	log := strings.Join(Log.Lines, "\n")
	includes(t, log, `login.failed action="view apps page" method=password reason="wrong password"`)
	includes(t, log, "login.blocked")
	notContains(t, log, "wrong-1")
	a.Offset = 2 * 60_000
	eq(t, a.Post("/pups/apps", F{"password", PASSWORD}).Status, 200)
}

// server page: shows checks and the log after confirmation
func TestOwnerServerPage(t *testing.T) {
	a := newApp(t)
	Log.File = a.DataDir + "/pups.log"
	defer func() { Log.File = "" }()
	os.WriteFile(Log.File, []byte("2026-01-01T00:00:00.000Z file.created path=/appdata/x/<b>.json\n"), 0o600)
	eq(t, a.Get("/pups/server").Status, 200)
	notContains(t, a.Get("/pups/server").Text, "file.created")
	res := a.Post("/pups/server", F{"password", PASSWORD})
	Log.File = ""
	includes(t, res.Text, "on Go "+strings.TrimPrefix(runtime.Version(), "go"))
	includes(t, res.Text, "file.created path=/appdata/x/&lt;b&gt;.json")
	includes(t, res.Text, `data-check="ok"`)
}

// owner pages: no CORS, no cookies, strict CSP, assets served
func TestOwnerPagesHeaders(t *testing.T) {
	a := newApp(t)
	for _, p := range []string{"/pups/", "/pups/apps", "/pups/homepage", "/pups/sign-in", "/pups/server"} {
		res := a.Get(p)
		eq(t, []any{p, res.Header("access-control-allow-origin"), res.Header("set-cookie")}, []any{p, "", ""})
		includes(t, res.Header("content-security-policy"), "script-src 'self'")
	}
	res := a.Req("OPTIONS", "/pups/apps", H{}, "")
	eq(t, []any{res.Status, res.Header("access-control-allow-origin")}, []any{405, ""}, "no preflight for owner pages")
	eq(t, a.Get("/pups/assets/sun.svg").Header("content-type"), "image/svg+xml")
	css := a.Get("/pups/assets/owner.css")
	eq(t, []any{css.Status, css.Header("content-type")}, []any{200, "text/css; charset=utf-8"})
	includes(t, a.Get("/pups/assets/owner.js").Text, "navigator.credentials")
}

// ownerStartSession confirms on the apps page as owner.js does, and returns the page session it gets.
func ownerStartSession(t *testing.T, a *TestApp, password string) string {
	t.Helper()
	res := a.Post("/pups/apps", F{"show", "1", "password", password}, H{"pups-session": "new"})
	eq(t, res.Status, 200)
	return res.Header("pups-session")
}

// page session: starts with a confirmation, only for owner.js, and then shows the pages without one
func TestOwnerPageSession(t *testing.T) {
	a := newApp(t)
	eq(t, a.Post("/pups/apps", F{"show", "1", "password", PASSWORD}).Header("pups-session"), "")
	eq(t, a.Get("/pups/apps", H{"pups-session": "new"}).Header("pups-session"), "")
	session := ownerStartSession(t, a, PASSWORD)
	ok(t, regexp.MustCompile(`^[\w-]+\.[\w-]+$`).MatchString(session), session)
	for _, p := range []string{"/pups/apps", "/pups/homepage", "/pups/sign-in", "/pups/server"} {
		res := a.Get(p, H{"pups-session": session})
		eq(t, []any{p, strings.Contains(res.Text, "Confirm that you are the owner"), res.Header("pups-session") != "", res.Header("cross-origin-opener-policy"), res.Header("set-cookie")},
			[]any{p, false, true, "same-origin", ""})
		includes(t, res.Header("content-security-policy"), "connect-src 'self'")
	}
	includes(t, a.Post("/pups/server", F{"show", "1"}, H{"pups-session": session}).Text, "<h2>Checks</h2>", "Reload needs no confirmation")
	eq(t, a.Get("/oauth/authorize").Header("cross-origin-opener-policy"), "", "the consent screen keeps its opener")
}

// page session: every change still needs a confirmation, which starts a new session
func TestOwnerPageSessionChanges(t *testing.T) {
	a := newApp(t)
	session := ownerStartSession(t, a, PASSWORD)
	res := a.Post("/pups/sign-in", F{"new_password", "my new password", "new_password2", "my new password"}, H{"pups-session": session})
	includes(t, res.Text, "Please confirm with your passkey or password.")
	includes(t, res.Text, `<h2 id="passkeys-heading">`, "the page, not the unlock page")
	res = a.Post("/pups/sign-in", F{"password", PASSWORD, "new_password", "my new password", "new_password2", "my new password"}, H{"pups-session": session})
	includes(t, res.Text, "Your password was changed")
	// The new password ends the other pages' sessions; this page has a new one.
	includes(t, a.Get("/pups/apps", H{"pups-session": session}).Text, "Confirm that you are the owner")
	includes(t, a.Get("/pups/apps", H{"pups-session": res.Header("pups-session")}).Text, "Apps that can write to")
}

// page session: a changed session and one that expired are ignored
func TestOwnerPageSessionExpiry(t *testing.T) {
	a := newApp(t)
	session := ownerStartSession(t, a, PASSWORD)
	locked := func(s string) bool {
		return strings.Contains(a.Get("/pups/apps", H{"pups-session": s}).Text, "Confirm that you are the owner")
	}
	changed := "AA"
	if strings.HasSuffix(session, "AA") {
		changed = "BB"
	}
	ok(t, locked(session[:len(session)-2]+changed), "changed")
	a.Offset += 14 * 60_000
	renewed := a.Get("/pups/apps", H{"pups-session": session}).Header("pups-session")
	a.Offset += 14 * 60_000
	eq(t, []any{locked(renewed), locked(session)}, []any{false, true}, "renewed with use, ended after 15 minutes without")
	a.Offset += 33 * 60_000
	ok(t, locked(renewed), "at most an hour after the confirmation")
}

// passkeys: while the owner has one, the password is not accepted, and the pages have no password field
func TestOwnerPasskeyBlocksPassword(t *testing.T) {
	a := newApp(t)
	au := newAuthenticator("alice.pups.test", ORIGIN)
	page := a.Post("/pups/sign-in", F{"password", PASSWORD})
	includes(t, a.Post("/pups/sign-in", F{"password", PASSWORD, "passkey_registration", au.Create(pageJson(page.Text, "passkey-create-options"))}).Text, "The passkey was added")
	unlock := a.Get("/pups/apps")
	notContains(t, unlock.Text, `name="password"`)
	includes(t, unlock.Text, "<div data-confirm hidden>")
	res := a.Post("/pups/apps", F{"show", "1", "password", PASSWORD})
	eq(t, res.Status, 401)
	includes(t, res.Text, "Confirm with your passkey. The password works only while you have no passkey.")
	// Removed from the data file, the passkey no longer stands in the way: the password works again.
	a.Ctx.State.RemovePasskey(a.Ctx.State.Owner().Passkeys[0].ID)
	eq(t, a.Post("/pups/apps", F{"show", "1", "password", PASSWORD}).Status, 200)
}

// password confirmation: in a dialog of owner.js, and a field only without JavaScript
func TestOwnerPasswordDialog(t *testing.T) {
	a := newApp(t)
	html := a.Get("/pups/apps").Text
	includes(t, html, `<div data-confirm data-legend="Confirm that it is you" data-label="Password">
<noscript><fieldset>`)
	eq(t, strings.Count(html, `name="password"`), 1)
}
