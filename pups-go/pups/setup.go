package pups

// First-run setup (with the setup secret from config.json), the environment checks, the server page (checks and
// log) and the probe endpoint.
//
// pups-php's checks of the web server (PHP version and extensions, whether the Authorization header, PUT and DELETE
// get through, .htaccess for a folder installation, a data directory inside the web root) don't apply: pups-go is
// the web server. Its checks are its version, HTTPS, the data directory and the web root, and the free disk space.

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func notFoundPage(c *Config) *Response {
	return errorPage(c, "Not found", "This page does not exist.", 404)
}

func setupEndpoint(req *Request, ctx *Ctx) *Response { return setup(req, ctx, "") }

// setup is /pups/setup. authorize is the request of the app that started the setup (RFC-6 "First-run setup"); the
// forms carry it.
func setup(req *Request, ctx *Ctx, authorize string) *Response {
	c := ctx.Config
	return htmlErrors(c, func() *Response {
		// After setup the page is unreachable.
		if ctx.State.Owner() != nil {
			return notFoundPage(c)
		}
		if len(c.SetupSecret) < MIN_SETUP_SECRET {
			return errorPage(c, "Setup not possible", fmt.Sprintf("Set 'setup_secret' in config.json to a random value of at least %d characters first. "+
				"You enter it on this page once, to prove that you installed this server.", MIN_SETUP_SECRET), 503)
		}
		if req.Method == "GET" || req.Method == "HEAD" {
			return secretForm(ctx, "", authorize)
		}
		if req.Method != "POST" {
			return errorPage(c, "Method not allowed", "Use GET or POST.", 405)
		}
		form := req.Form()
		authorize := authorizeQuery(field(form, "authorize", LimitQuery))
		state := ctx.State

		if fieldValue(form, "step") == "secret" {
			if delay := state.LoginDelay(); delay != 0 {
				return secretForm(ctx, fmt.Sprintf("Too many failed attempts. Try again in %d minute(s).", int64(math.Ceil(float64(delay)/60_000))), authorize)
			}
			if !safeEqual(fieldValue(form, "secret", LimitPassword), c.SetupSecret) {
				state.LoginFailed()
				Log.Event("setup.secret-wrong")
				return secretForm(ctx, "Wrong setup secret.", authorize)
			}
			state.LoginSucceeded()
			Log.Event("setup.secret-ok")
			return credentialForm(ctx, sign(obj{"t": "setup", "nonce": randomToken(16), "exp": ctx.Now() + 30*60_000}, state.Secret()), "", authorize)
		}

		token := field(form, "setup", LimitSigned)
		st := verify(token, state.Secret(), ctx.Now())
		if st == nil || st["t"] != "setup" {
			return secretForm(ctx, "The setup session has expired. Enter the setup secret again.", authorize)
		}
		registration := field(form, "passkey_registration", LimitSigned)
		password := field(form, "new_password", LimitPassword)
		var passkey *Passkey
		if registration != nil {
			if e := try[*RuntimeError](func() { p := verifyPasskeyRegistration(*registration, c, state); passkey = &p }); e != nil {
				return credentialForm(ctx, *token, "The passkey could not be registered: "+e.Message, authorize)
			}
		}
		if password != nil {
			if pwError := checkNewPassword(password, field(form, "new_password2", LimitPassword)); pwError != "" {
				return credentialForm(ctx, *token, pwError, authorize)
			}
		}
		if passkey == nil && password == nil {
			return credentialForm(ctx, *token, "Register a passkey or choose a password.", authorize)
		}
		var hash *string
		if password != nil {
			x := hashPassword(*password)
			hash = &x
		}
		nonce, _ := st["nonce"].(string)
		exp, _ := asInt(st["exp"])
		if nonce == "" || !state.UseNonce(nonce, exp) || !state.CreateOwner(hash, passkey) {
			return notFoundPage(c)
		}
		Log.Event("setup.complete", "passkey", passkey != nil, "password", password != nil)
		// The key that signs identity tokens (RFC-10) is made during setup, before any app can ask for one.
		if c.IdentityTokens {
			signingKey(ctx, false)
		}
		// On to the app's consent screen.
		if authorize != "" {
			return seeOther(c.Path("/oauth/authorize") + "?" + authorize)
		}
		return welcomePage(ctx)
	})
}

// welcomePage is the welcome page after the setup. The browser checks that apps find the server (owner.js,
// [data-discovery]); the server's own checks are shown only if one of them found a problem. Unlike pups-php's, it
// doesn't offer to install a homepage: webpup is always on (homepage.go). (pups-php also reports the .htaccess it wrote for a folder installation; pups-go
// serves /.well-known/ itself.)
func welcomePage(ctx *Ctx) *Response {
	c := ctx.Config
	problems := checkProblems(environmentChecks(ctx))
	cont := `<p><a href="` + h(c.Path("/pups/")) + `">Continue</a></p>`
	homepage := cont
	if summary := homepageSummary(c); summary != "" {
		homepage = "<h2>Your homepage</h2>\n" + summary + "\n" + cont
	}
	check := ""
	if len(problems) > 0 {
		check = "<h2>Please check</h2>\n<p>The server found something that needs your attention:</p>\n" + checksHtml(problems) + "\n"
	}
	return page(c, "Welcome", `<h1>Welcome to your Personal Upload Server</h1>
<p>Everything is set up. <strong>`+h(c.Host)+`</strong> is now a home for what you publish: apps can put your posts, photos and
profile on your own domain. Each app asks you the first time, and you decide what it may do.</p>

<p data-discovery="`+h(c.Origin+HOST_META_PATH)+`" data-config="`+h(c.ConfigURL)+`" hidden>Checking that apps can find your server…</p>
`+check+homepage, PageOpts{Nav: nav(c, "")})
}

// checkProblems are the checks that need attention.
func checkProblems(checks []EnvCheck) (out []EnvCheck) {
	for _, x := range checks {
		if x.Level != "ok" {
			out = append(out, x)
		}
	}
	return
}

// authorizeQueryRe: printable ASCII without spaces.
var authorizeQueryRe = regexp.MustCompile(`^[\x21-\x7e]+$`)
var clientIdParamRe = regexp.MustCompile(`(^|&)client_id=`)

// authorizeQuery is the query of an app's authorization request, as the setup forms carry it; "" if it can't be one.
func authorizeQuery(v *string) string {
	if v == nil || len(*v) > LimitQuery || !authorizeQueryRe.MatchString(*v) || !clientIdParamRe.MatchString(*v) {
		return ""
	}
	return *v
}

// authorizeField is the hidden field with the request (its query) of the app that started the setup.
func authorizeField(authorize string) string {
	if authorize == "" {
		return ""
	}
	return `<input type="hidden" name="authorize" value="` + h(authorize) + "\">\n"
}

// secretForm is step 1. With authorize, the query of an app's authorization request, it is what the authorization
// endpoint shows before the setup.
func secretForm(ctx *Ctx, errMsg, authorize string) *Response {
	c := ctx.Config
	s := 200
	if errMsg != "" {
		s = 400
	}
	checks := environmentChecks(ctx)
	title, intro := "Set up", "<h1>Set up your Personal Upload Server</h1>\n<h2>Checks</h2>\n"+checksHtml(checks)
	if authorize != "" {
		title = t("title.notSetUp")
		intro = "<h1>" + h(title) + "</h1>\n<p>" + t("notSetUp.intro", map[string]string{"host": "<strong>" + h(c.Host) + "</strong>"}) + "</p>"
		// Who comes from an app only sees what needs attention.
		if problems := checkProblems(checks); len(problems) > 0 {
			intro += "\n<h2>Please check</h2>\n" + checksHtml(problems)
		}
	}
	return page(c, title, intro+`
<h2>Setup secret</h2>
<p>Enter the setup secret from <code>config.json</code>. It works only until the setup is complete.</p>
`+alert(errMsg)+`
<form method="post" action="`+h(c.Path("/pups/setup"))+`">
<input type="hidden" name="step" value="secret">
`+authorizeField(authorize)+`<label>Setup secret <input type="password" name="secret" autocomplete="off" required data-setup-secret></label>
<p><button type="submit">Continue</button></p>
</form>`, PageOpts{Status: s})
}

func credentialForm(ctx *Ctx, token, errMsg, authorize string) *Response {
	c := ctx.Config
	s := 200
	if errMsg != "" {
		s = 400
	}
	return page(c, "Set up", `<h1>Choose how you sign in</h1>
<p>We recommend a passkey. You can sign in with your device’s screen lock, fingerprint or face.</p>
`+alert(errMsg)+`
<form method="post">
<input type="hidden" name="setup" value="`+h(token)+`">
`+authorizeField(authorize)+`<input type="hidden" name="passkey_registration" value="">
<fieldset>
<legend>Passkey</legend>
<p><button type="button" data-passkey-create>Register a passkey and finish</button></p>
<p>Want a backup password? Enter it below before registering your passkey. The password only works after all passkeys have been removed.</p>
</fieldset>
`+newPasswordFields("Password", false)+`
<p><button type="submit">Use a password only</button></p>
`+jsonScript("passkey-create-options", passkeyCreateOptions(c, ctx.State, nil))+`
</form>`, PageOpts{Status: s})
}

// --- Checks --------------------------------------------------------------------------------------

// EnvCheck is a check of environmentChecks(): Level "ok", "warn" or "fail", a title and the details (plain text).
type EnvCheck struct {
	Level  string
	Title  string
	Detail string
}

// LOW_DISK_BYTES: less free space than this on the disk of the data directory is a warning.
const LOW_DISK_BYTES = 100 << 20

// writableDir reports whether PUPS can create files in dir, or, if it doesn't exist yet, in the nearest folder
// above it that exists (PUPS creates the rest).
func writableDir(dir string) bool {
	for !fileExists(dir) && filepath.Dir(dir) != dir {
		dir = filepath.Dir(dir)
	}
	f, err := os.CreateTemp(dir, ".pups-write-test-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

// freeBytes is the free space for PUPS on the disk of dir, and whether it could be found out.
func freeBytes(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0, false
	}
	return int64(uint64(st.Bavail) * uint64(st.Bsize)), true
}

// realPath is PHP's `realpath($p) ?: $p`.
func realPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			return real
		}
	}
	return p
}

// diskSize is a size for the checks: in GiB from 1 GiB on, else in MiB.
func diskSize(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20))
}

// environmentChecks checks the environment of the server. post_endpoint: the Go server always gets PUT and DELETE
// itself, so detected.json says that no POST fallback is needed, unless config.json sets post_fallback.
func environmentChecks(ctx *Ctx) []EnvCheck {
	c := ctx.Config
	out := []EnvCheck{{"ok", "pups-go " + VERSION, "Built with Go " + strings.TrimPrefix(runtime.Version(), "go") + " for " + runtime.GOOS + "/" + runtime.GOARCH + "."}}
	switch {
	case !strings.HasPrefix(c.Origin, "https:"):
		out = append(out, EnvCheck{"warn", "HTTPS", "The origin is " + c.Origin + ". Apps require HTTPS; plain HTTP is for local tests only."})
	case c.TLSMode == "acme":
		out = append(out, EnvCheck{"ok", "HTTPS", "Certificates from Let's Encrypt, renewed automatically. Ports 443 and 80 must reach this server."})
	case c.TLSMode == "files":
		out = append(out, EnvCheck{"ok", "HTTPS", "The certificate from the files in config.json, read again when they change."})
	case c.TLSMode == "off":
		out = append(out, EnvCheck{"ok", "HTTPS", "TLS is off in config.json: a reverse proxy in front of PUPS must accept HTTPS and pass the requests on."})
	default:
		out = append(out, EnvCheck{"ok", "HTTPS", ""})
	}

	data := realPath(c.DataDir)
	if writableDir(c.DataDir) {
		out = append(out, EnvCheck{"ok", "Data directory", data})
	} else {
		out = append(out, EnvCheck{"fail", "Data directory", data + " is not writable for PUPS."})
	}
	if free, ok := freeBytes(c.DataDir); ok {
		if free < max(LOW_DISK_BYTES, c.MaxUploadBytes) {
			out = append(out, EnvCheck{"warn", "Free space", "Only " + diskSize(free) + " are free on the disk of the data directory."})
		} else {
			out = append(out, EnvCheck{"ok", "Free space", diskSize(free) + " free on the disk of the data directory."})
		}
	}
	if c.BasePath == "" && c.SiteDir != "" {
		site := realPath(c.SiteDir)
		if writableDir(c.SiteDir) {
			out = append(out, EnvCheck{"ok", "Web root", site + ": files of your own for the homepage go here."})
		} else {
			out = append(out, EnvCheck{"warn", "Web root", site + " is not writable for PUPS, so the homepage page can't save the theme and settings there."})
		}
	}

	if c.PostFallbackDetected {
		writeAtomic(c.DataDir+"/detected.json", jsonEncode(obj{"post_fallback": false, "checkedAt": time.UnixMilli(ctx.Now()).UTC().Format("2006-01-02T15:04:05+00:00")}), 0o644)
		if c.PostFallback {
			Log.Event("setup.post-fallback-detected", "postFallback", false)
		}
	}
	if !c.PostFallbackDetected && c.PostFallback {
		out = append(out, EnvCheck{"ok", "PUT and DELETE", "config.json sets 'post_fallback', so apps may also send writes through POST (post_endpoint)."})
	} else {
		out = append(out, EnvCheck{"ok", "PUT and DELETE", ""})
	}
	var algs []string
	for _, a := range passkeyAlgorithms() {
		algs = append(algs, map[int]string{-7: "ES256", -8: "Ed25519", -257: "RS256"}[a])
	}
	out = append(out, EnvCheck{"ok", "Passkeys", strings.Join(algs, ", ") + " passkeys are supported."})
	if c.Mentions || c.Comments {
		// Webmentions are checked after the response, which pups-go sends first.
		out = append(out, EnvCheck{"ok", "Mentions and comments", "Checked after the response is sent."})
	}
	return out
}

func checksHtml(checks []EnvCheck) string {
	label := map[string]string{"ok": "✓ OK", "warn": "! Warning", "fail": "✗ Problem"}
	var rows []string
	for _, x := range checks {
		rows = append(rows, `<tr data-check="`+x.Level+`"><th scope="row">`+h(x.Title)+"</th><td>"+label[x.Level]+"</td><td>"+h(x.Detail)+"</td></tr>")
	}
	return "<table>\n<thead><tr><th scope=\"col\">Check</th><th scope=\"col\">Result</th><th scope=\"col\">Details</th></tr></thead>\n<tbody>\n" +
		strings.Join(rows, "\n") + "\n</tbody>\n</table>"
}

// serverEndpoint is the server page: checks and the end of the log.
func serverEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	return htmlErrors(c, func() *Response {
		_, res := guardOwner(req, ctx, "Server", "Confirm that you are the owner of <strong>"+h(c.Host)+"</strong> to see the checks and the log.", "/pups/server", "view server page", nil)
		if res != nil {
			return res
		}
		return page(c, "Server", `<h1>Server</h1>

<p>PUPS `+VERSION+` (RFC-6 `+SPEC_VERSION+`), `+IMPLEMENTATION+` on Go `+strings.TrimPrefix(runtime.Version(), "go")+`. Data: <code>`+h(realPath(c.DataDir))+`</code></p>
<h2>Checks</h2>
`+checksHtml(environmentChecks(ctx))+`
<h2>Log</h2>
<p>The last 300 entries of <code>`+h(logFile(c.DataDir))+`</code>, newest last. Passwords and tokens are never logged; tokens appear as the first 8 characters of their hash.</p>
<pre>`+h(strings.Join(Log.Tail(300), "\n"))+`</pre>
<form method="post" data-session>
`+ownerConfirm(ctx, "", "", true)+`
<p><button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>`, PageOpts{Nav: nav(c, "/pups/server")})
	})
}

// probeEndpoint is /pups/probe: tells which method arrived and whether the Authorization header did. pups-go's
// checks don't need it; it stays for tools that probe a PUPS server.
func probeEndpoint(req *Request) *Response {
	return jsonResponse(obj{"pups": "probe", "method": req.Method, "authorization": req.HeaderValue("authorization") == "Bearer pups-probe"}, 200, NO_STORE)
}
