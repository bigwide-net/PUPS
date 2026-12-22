package pups

import (
	"embed"
	"encoding/json"
	"html"
	"io/fs"
	"regexp"
	"strings"
	"sync"
	"time"
)

// HTML of the owner pages: plain semantic markup without classes or inline styles. The look comes from
// assets/owner.css, the passkey ceremonies from assets/owner.js (both from pups-ui, see scripts/sync-shared.sh).
// Every value written into a page goes through h(); values from untrusted sources are sanitized first (sanitize.go).

//go:generate ../scripts/sync-shared.sh

// shared holds what pups-go shares with the other implementations: pups-ui's assets and texts, and webpup.
//
//go:embed all:shared
var shared embed.FS

// sharedFile is a file of shared/, e.g. "assets/owner.css".
func sharedFile(name string) []byte {
	b, err := shared.ReadFile("shared/" + name)
	if err != nil {
		runtimeError("%s is missing: run go generate ./...", name)
	}
	return b
}

// webpupFS is the build of webpup that comes with pups-go.
func webpupFS() fs.FS {
	sub, err := fs.Sub(shared, "shared/webpup")
	if err != nil {
		runtimeError("webpup is missing: run go generate ./...")
	}
	return sub
}

// h encodes text for HTML element content and double-quoted attributes. Invalid UTF-8 becomes U+FFFD.
func h(s string) string {
	return html.EscapeString(scrub(s))
}

var (
	textsOnce   sync.Once
	texts       map[string]string
	placeholder = regexp.MustCompile(`\{(\w+)\}`)
)

// t is a text from texts.json, shared with the TypeScript implementations, with its {placeholders} replaced. The
// values are inserted as they are: escaped HTML for HTML texts, plain text for title.* texts.
func t(key string, vars ...map[string]string) string {
	textsOnce.Do(func() {
		if err := json.Unmarshal(sharedFile("texts.json"), &texts); err != nil {
			panic(err)
		}
	})
	return placeholder.ReplaceAllStringFunc(texts[key], func(m string) string {
		if len(vars) > 0 {
			if v, ok := vars[0][m[1:len(m)-1]]; ok {
				return v
			}
		}
		return m
	})
}

// PageOpts are page()'s options.
type PageOpts struct {
	// Nav is the navigation of the management pages, which may hold a page session: they are also isolated from the
	// page that opened them.
	Nav string
	// FormAction are the origins a form may submit to; the consent form redirects to the app.
	FormAction []string
	Status     int
}

// page is an owner page. Owner pages can't be framed, run only owner.js, and set no cookie.
//
// Forms with `data-session` (the management pages) are sent by owner.js with the page session, and their answer
// replaces the page; submit buttons with `data-view` only show the page again, which needs no confirmation with a
// session.
func page(c *Config, title, body string, opts ...PageOpts) *Response {
	var o PageOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	// Only plain origins may enter the CSP header, so no value can add a directive.
	formAction := []string{"'self'"}
	for _, f := range o.FormAction {
		if isCspOrigin(f) {
			formAction = append(formAction, f)
		}
	}
	assets := h(c.Path("/pups/assets"))
	headers := H{
		"Content-Type":            "text/html; charset=utf-8",
		"Cache-Control":           "no-store",
		"X-Frame-Options":         "DENY",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
		"Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' https: data:; connect-src 'self'; form-action " + strings.Join(formAction, " ") + "; frame-ancestors 'none'; base-uri 'none'",
	}
	if o.Nav != "" {
		headers["Cross-Origin-Opener-Policy"] = "same-origin"
	}
	status := o.Status
	if status == 0 {
		status = 200
	}
	return newResponse(status, headers, `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>`+h(title)+`</title>
<link rel="stylesheet" href="`+assets+`/owner.css?v=`+assetVersion("owner.css")+`">
<link rel="icon" href="`+assets+`/sun.svg">
<script src="`+assets+`/owner.js?v=`+assetVersion("owner.js")+`"></script>
</head>
<body>
<header>
<p><b data-profile="/.well-known/host-meta.json">PUPS</b> <strong>`+h(c.Host)+`</strong></p>
`+o.Nav+`
</header>
<main>
`+body+`
</main>
</body>
</html>
`)
}

func alert(message string) string {
	if message == "" {
		return ""
	}
	return `<p role="alert">` + h(visible(message)) + `</p>`
}

func status(message string) string {
	if message == "" {
		return ""
	}
	return `<p role="status">` + h(visible(message)) + `</p>`
}

// errorPage is an owner page with an error; code defaults to 400.
func errorPage(c *Config, title, message string, code ...int) *Response {
	s := 400
	if len(code) > 0 {
		s = code[0]
	}
	return page(c, title, "<h1>"+h(title)+"</h1>\n"+alert(message), PageOpts{Status: s}).NoteError(title, message)
}

// jsonScript embeds JSON for owner.js.
func jsonScript(id string, value any) string {
	return `<script type="application/json" id="` + h(id) + `">` + jsonScriptEncode(value) + `</script>`
}

// confirmFields is how the owner confirms a form (`[data-confirm]`). With a passkey, the page shows nothing:
// owner.js asks for the passkey when the form is submitted, and the password is not accepted (RFC-6 "Owner
// authentication"). Without one, owner.js asks for the password in a dialog; the page has a password field only
// without JavaScript (`noscript`). legend and passwordLabel are plain text; "" means the default text.
func confirmFields(passkeyOptions any, hasPassword bool, legend, passwordLabel string, withOptions bool) string {
	if passkeyOptions != nil {
		opts := ""
		if withOptions {
			opts = jsonScript("passkey-get-options", passkeyOptions)
		}
		return `<div data-confirm hidden>
<input type="hidden" name="passkey" value="">
` + opts + `
</div>
<noscript><p>` + t("confirm.passkeyNeedsScript") + `</p></noscript>`
	}
	if !hasPassword {
		return ""
	}
	l := t("confirm.legend")
	if legend != "" {
		l = h(legend)
	}
	label := t("confirm.passwordLabel")
	if passwordLabel != "" {
		label = h(passwordLabel)
	}
	return `<div data-confirm data-legend="` + l + `" data-label="` + label + `">
<noscript><fieldset>
<legend>` + l + `</legend>
<label>` + label + ` <input type="password" name="password" autocomplete="current-password"></label>
</fieldset></noscript>
</div>`
}

// ownerConfirm is confirmFields() for the owner of this installation. A page with two forms passes withOptions
// false for the second: owner.js finds the passkey options by their ID.
func ownerConfirm(ctx *Ctx, legend, passwordLabel string, withOptions bool) string {
	o := ctx.State.Owner()
	hasPassword := o != nil && o.PasswordHash != nil && *o.PasswordHash != ""
	var opts any
	if options := passkeyGetOptions(ctx, !withOptions); options != nil {
		opts = options
	}
	return confirmFields(opts, hasPassword, legend, passwordLabel, withOptions)
}

// timeHtml is a timestamp (ms) for tables; nil or 0 is "never".
func timeHtml(ms *int64) string {
	if ms == nil || *ms == 0 {
		return "never"
	}
	t := time.UnixMilli(*ms).UTC()
	return `<time datetime="` + t.Format("2006-01-02T15:04:05Z") + `">` + t.Format("2006-01-02 15:04") + ` UTC</time>`
}

// htmlErrors runs an owner-page handler; request errors (e.g. oversized values) become an HTML error page instead
// of JSON.
func htmlErrors(c *Config, handler func() *Response) (res *Response) {
	if e := try[*HttpError](func() { res = handler() }); e != nil {
		return errorPage(c, "Invalid request", e.Message, e.Status)
	}
	return res
}

// seeOther is a 303 redirect to one of the server's own pages.
func seeOther(location string) *Response {
	return newResponse(303, H{"Location": location, "Cache-Control": "no-store"}, "")
}

// assetVersion changes with the asset's content, so that browsers fetch it again after an update.
func assetVersion(name string) string {
	return sha256Hex(string(sharedFile("assets/" + name)))[:12]
}
