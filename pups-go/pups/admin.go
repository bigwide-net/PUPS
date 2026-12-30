package pups

// The owner's management pages: apps (grants, host-meta.json), feeds (WebSub), comments (the inbox and
// auto-moderation), sign-in (passkeys and password) and server (checks and log, setup.go). Same-domain mode has no
// cookie session: viewing a page needs the page session of owner.js or a fresh passkey assertion or the password,
// and every change a fresh confirmation (PUPS "Deployment modes").

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// nav is the navigation of the owner pages; current is the path of the page shown ("" for none).
func nav(c *Config, current string) string {
	item := func(p, label string) string {
		cur := ""
		if p == current {
			cur = ` aria-current="page"`
		}
		return `<li><a href="` + h(c.Path(p)) + `"` + cur + ">" + label + "</a></li>"
	}
	comments := ""
	if c.Comments {
		comments = item("/pups/comment-settings", "Comments") + "\n"
	}
	return "<nav aria-label=\"Owner pages\">\n<button type=\"button\" aria-expanded=\"false\" aria-controls=\"owner-links\">Menu</button>\n<ul id=\"owner-links\">\n" +
		item("/pups/", "Overview") + "\n" + item("/pups/apps", "Apps") + "\n" + item("/pups/homepage", "Homepage") + "\n" + item("/pups/feed-settings", "Feeds") + "\n" +
		comments + item("/pups/backup-settings", "Backup") + "\n" + item("/pups/sign-in", "Passkeys and password") + "\n" + item("/pups/server", "Server") + "\n</ul>\n</nav>"
}

func sameDomainWarning(c *Config) string {
	return `<p role="note">These pages share the origin of your website. Any other web application on <strong>` + h(c.Host) + `</strong>,
such as a CMS, wiki or comment form, puts your login at risk, and with it every app where you sign in with your domain.
Keep PUPS on a domain or subdomain that serves only static files.</p>`
}

// unlockPage is the page asking for confirmation before anything is shown. intro is HTML; errMsg "" for none.
func unlockPage(ctx *Ctx, title, intro, current, errMsg string) *Response {
	s := 200
	if errMsg != "" {
		s = 401
	}
	return page(ctx.Config, title, "<h1>"+h(title)+"</h1>\n<p>"+intro+"</p>\n"+alert(errMsg)+`
<form method="post" data-session>
`+ownerConfirm(ctx, "", "", true)+`
<p><button type="submit" name="show" value="1">Continue</button></p>
</form>`, PageOpts{Nav: nav(ctx.Config, current), Status: s})
}

// guardOwner is the common start of the management pages. Returns the form when the page may be shown, or the
// change made: with a page session for viewing (an action starting with "view "), after a fresh confirmation for
// anything else. Otherwise a response: the unlock page (GET or failed confirmation without a session), failed(err)
// (a failed confirmation with one; failed may be nil) or the redirect to setup.
func guardOwner(req *Request, ctx *Ctx, title, intro, current, action string, failed func(err string) *Response) (Params, *Response) {
	if ctx.State.Owner() == nil {
		return nil, seeOther(ctx.Config.Path("/pups/setup"))
	}
	ctx.PageSession = pageSession(req, ctx)
	view := strings.HasPrefix(action, "view ")
	if req.Method == "GET" || req.Method == "HEAD" {
		if ctx.PageSession != nil {
			return Params{}, nil
		}
		return nil, unlockPage(ctx, title, intro, current, "")
	}
	if req.Method != "POST" {
		return nil, errorPage(ctx.Config, "Method not allowed", "Use GET or POST.", 405)
	}
	form := req.Form()
	if view && ctx.PageSession != nil {
		return form, nil
	}
	err := verifyCredential(form, ctx, action)
	if err == "" {
		now := ctx.Now()
		ctx.PageSession = &now
		return form, nil
	}
	// Without a session, a failed confirmation shows nothing but the unlock page again.
	if ctx.PageSession != nil && failed != nil {
		return nil, failed(err)
	}
	return nil, unlockPage(ctx, title, intro, current, err)
}

// requestForm is the form of a request, or an empty one if it has none.
func requestForm(req *Request) Params {
	if req.IsForm() {
		return req.Form()
	}
	return Params{}
}

// --- Apps ------------------------------------------------------------------------------------

func appsEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	return htmlErrors(c, func() *Response {
		form := requestForm(req)
		revoke := field(form, "revoke")
		if revoke == nil {
			revoke = field(form, "revoke_delete")
		}
		replaceKey := c.IdentityTokens && has(form, "replace_signing_key")
		action := "view apps page"
		switch {
		case revoke != nil:
			action = "remove app"
		case has(form, "remove_link"):
			action = "remove link"
		case has(form, "remove_property"):
			action = "remove property"
		case replaceKey:
			action = "replace signing key"
		}
		form, res := guardOwner(req, ctx, "Your apps", "Confirm that you are the owner of <strong>"+h(c.Host)+"</strong> to see the apps that can write to it.", "/pups/apps", action,
			func(err string) *Response { return appsPage(ctx, "", err) })
		if res != nil {
			return res
		}
		message := ""
		switch {
		case revoke != nil:
			grant := ctx.State.RevokeGrant(*revoke)
			if grant == nil {
				message = "The app had already been removed."
				break
			}
			deleteFiles := field(form, "revoke_delete") != nil
			onGrantRevoked(grant.ClientID, ctx)
			message = grant.ClientHost + " can no longer write to your domain."
			if deleteFiles {
				n := lockedFiles(ctx.Files, func() int { return ctx.Files.DeleteDir(appdataPrefix(grant.ClientHost)) })
				message += fmt.Sprintf(" Deleted %d of its files.", n)
			}
			Log.Event("grant.revoked-by-owner", "client", grant.ClientID, "grant", grant.ID, "scope", grant.Scope, "deleteFiles", deleteFiles)
		case has(form, "remove_link"):
			raw := fieldValue(form, "remove_link", LimitSigned)
			v, _ := jsonDecodeString(raw)
			link := asList(v)
			if len(link) != 2 || !isString(link[0]) || !isString(link[1]) {
				return appsPage(ctx, "", "Invalid link.")
			}
			rel, href := link[0].(string), link[1].(string)
			modifyHostMeta(ctx, func(doc obj) bool {
				links := asList(doc["links"])
				kept := []any{}
				for _, l := range links {
					o := asObj(l)
					lHref, ok := o["href"]
					if !ok || lHref == nil {
						lHref = ""
					}
					if !(o != nil && o["rel"] == any(rel) && lHref == any(href)) {
						kept = append(kept, l)
					}
				}
				doc["links"] = kept
				return len(kept) != len(links)
			}, false)
			Log.Event("host-meta.link-removed-by-owner", "rel", rel, "href", href)
			message = "The link was removed."
		case has(form, "remove_property"):
			prop := fieldValue(form, "remove_property", 512)
			modifyHostMeta(ctx, func(doc obj) bool {
				props := asObj(doc["properties"])
				if _, ok := props[prop]; props == nil || !ok {
					return false
				}
				delete(props, prop)
				return true
			}, false)
			Log.Event("host-meta.property-removed-by-owner", "property", prop)
			message = "The property was removed."
		case replaceKey:
			message = "The signing key was replaced; the new one is " + signingKey(ctx, true).Kid + "."
		}
		return appsPage(ctx, message, "")
	})
}

func isString(v any) bool {
	_, ok := v.(string)
	return ok
}

// identityUsesList is where an app acted as the owner with identity tokens, under its permissions.
func identityUsesList(uses []IdentityUse) string {
	if len(uses) == 0 {
		return ""
	}
	var items []string
	for _, u := range uses {
		last := u.Last
		// An audience is an origin, `https://` and the host.
		items = append(items, "<li><code>"+h(visible(strings.TrimPrefix(u.Audience, "https://")))+"</code>: "+times(u.Count)+readsNote(u)+", last "+timeHtml(&last)+"</li>")
	}
	return "<p>Acted as you on other sites in the last 30 days:</p>\n<ul>\n" + strings.Join(items, "\n") + "\n</ul>"
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

// readsNote is how many of the tokens were read tokens, for reading personal feeds.
func readsNote(u IdentityUse) string {
	switch {
	case u.Reads == 0:
		return ""
	case u.Reads < u.Count:
		return " (" + times(u.Reads) + " for reading)"
	case u.Count == 1:
		return ", for reading"
	}
	return ", all for reading"
}

func grantRow(g Grant, c *Config, identityLog []IdentityLogEntry) string {
	name := ""
	if g.ClientName != nil {
		name = sanitized(*g.ClientName, 100)
	}
	hasFiles := contains(strings.Split(g.Scope, " "), "write:"+appdataPrefix(g.ClientHost))
	if name != "" {
		name = "<br><small>“<bdi>" + h(name) + "</bdi>” (self-declared)</small>"
	}
	files := ""
	if hasFiles {
		files = `<button type="submit" name="revoke_delete" value="` + h(g.ID) + `">Remove and delete its files</button>`
	}
	created := g.CreatedAt
	return `<tr>
<th scope="row">` + h(g.ClientHost) + name + `<br><small><code>` + h(visible(g.ClientID)) + `</code></small></th>
<td>` + permissionList(g.Scope, g.ClientHost, c) + identityUsesList(identityUses(identityLog, g.ID)) + `</td>
<td>` + timeHtml(&created) + `</td>
<td>` + timeHtml(g.LastUsedAt) + `</td>
<td>
<button type="submit" name="revoke" value="` + h(g.ID) + `">Remove</button>
` + files + `
</td>
</tr>`
}

// displayValue is a value of host-meta.json as text: strings as they are, everything else as JSON.
func displayValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return jsonEncode(v)
}

// appsPage is the apps page; message and errMsg are "" for none.
func appsPage(ctx *Ctx, message, errMsg string) *Response {
	c := ctx.Config
	grants := ctx.State.ActiveGrants()
	identity := []IdentityLogEntry{}
	if c.IdentityTokens {
		identity = identityLog(ctx)
	}
	hm := currentHostMeta(ctx)
	var links []obj
	for _, l := range asList(hm.Doc["links"]) {
		if o := asObj(l); o != nil {
			links = append(links, o)
		}
	}
	props := asObj(hm.Doc["properties"])

	appsTable := "<p>No app has access to your domain.</p>"
	if len(grants) > 0 {
		var rows []string
		for _, g := range grants {
			rows = append(rows, grantRow(g, c, identity))
		}
		appsTable = `<table>
<thead><tr><th scope="col">App</th><th scope="col">Permissions</th><th scope="col">Approved</th><th scope="col">Last used</th><th scope="col">Actions</th></tr></thead>
<tbody>
` + strings.Join(rows, "\n") + `
</tbody>
</table>`
	}

	linksTable := ""
	if len(links) > 0 {
		var rows []string
		for _, l := range links {
			rel, href := displayValue(orEmpty(l, "rel")), displayValue(orEmpty(l, "href"))
			rows = append(rows, `<tr>
<td><code>`+h(visible(rel))+`</code></td>
<td><code>`+h(visible(href))+`</code></td>
<td><button type="submit" name="remove_link" value="`+h(jsonEncode([]any{rel, href}))+`">Remove</button></td>
</tr>`)
		}
		linksTable = `<table>
<caption>Links</caption>
<thead><tr><th scope="col">Relation</th><th scope="col">Target</th><th scope="col">Actions</th></tr></thead>
<tbody>
` + strings.Join(rows, "\n") + `
</tbody>
</table>`
	}

	propsTable := ""
	if len(props) > 0 {
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var rows []string
		for _, k := range keys {
			rows = append(rows, `<tr>
<td><code>`+h(visible(k))+`</code></td>
<td>`+h(visible(displayValue(props[k])))+`</td>
<td><button type="submit" name="remove_property" value="`+h(k)+`">Remove</button></td>
</tr>`)
		}
		propsTable = `<table>
<caption>Properties</caption>
<thead><tr><th scope="col">Property</th><th scope="col">Value</th><th scope="col">Actions</th></tr></thead>
<tbody>
` + strings.Join(rows, "\n") + `
</tbody>
</table>`
	}

	stored := "<p>The file has not been stored yet; a default that points to this server is served.</p>"
	if hm.Stored {
		stored = ""
	}
	key := ""
	if c.IdentityTokens {
		key = signingKeySection(signingKey(ctx, false))
	}
	used := ctx.Files.Used()
	limit := ""
	if c.MaxStorageBytes != 0 {
		limit = fmt.Sprintf(" of %.0f MiB", float64(c.MaxStorageBytes)/1048576)
	}
	return page(c, "Your apps", `<h1>Apps that can write to `+h(c.Host)+`</h1>
`+status(message)+`
`+alert(errMsg)+`
`+sameDomainWarning(c)+`
<form method="post" data-session>
`+ownerConfirm(ctx, "Confirm changes", "", true)+`
<p><button type="submit" name="show" value="1" data-view>Reload</button></p>
<section aria-labelledby="apps-heading">
<h2 id="apps-heading">Apps</h2>
<p>Removing an app ends its access at once. The files it stored stay published, unless you delete them too.</p>
`+appsTable+`
</section>
<section aria-labelledby="host-meta-heading">
<h2 id="host-meta-heading">Discovery file</h2>
<p>Apps can announce their files in <a href="`+h(c.Origin+HOST_META_PATH)+`">host-meta.json</a>.</p>
`+alert(hm.Error)+`
`+stored+`
`+linksTable+`
`+propsTable+`
</section>
`+inboxSection(ctx, c.Mentions, false)+`
`+key+`
</form>
<p>Storage used: `+fmt.Sprintf("%.1f", float64(used)/1048576)+` MiB`+limit+`.</p>`,
		PageOpts{Nav: nav(c, "/pups/apps")})
}

// orEmpty is o[key], or "" if it is missing or null (PHP's `$o->key ?? ”`).
func orEmpty(o obj, key string) any {
	if v, ok := o[key]; ok && v != nil {
		return v
	}
	return ""
}

// signingKeySection is the key that signs identity tokens, and the button that replaces it if it may have leaked
// (Identity Tokens "Keys").
func signingKeySection(key SigningKey) string {
	return `<section aria-labelledby="signing-key-heading">
<h2 id="signing-key-heading">Signing key</h2>
<p>Apps that may act as you on other sites get signed proofs from this server. Other sites check them with the key <code>` + h(key.Kid) + `</code>, made ` + timeHtml(&key.CreatedAt) + `.</p>
<p>If you think the key has leaked, replace it. Proofs signed with the old key stop working at once; sites learn the new one within an hour.</p>
<p><button type="submit" name="replace_signing_key" value="1">Replace the signing key</button></p>
</section>`
}

// inboxSection is what the built-in receiver has put into the inbox, which the owner reads in their reader
// (PUPS Inbox): the mentions on the apps page, the comments on the comments page.
func inboxSection(ctx *Ctx, mentions, comments bool) string {
	c := ctx.Config
	if !mentions && !comments {
		return ""
	}
	var state string
	if e := try[*ForeignInbox](func() {
		items := inboxItems(ctx)
		count := func(types ...string) int {
			n := 0
			for _, i := range items {
				if contains(types, str(asObj(asObj(i)["_inbox"])["type"])) {
					n++
				}
			}
			return n
		}
		var parts []string
		if mentions {
			parts = append(parts, fmt.Sprintf("%d mentions and replies", count("mention", "reply", "share", "quote", "link")))
		}
		if comments {
			parts = append(parts, fmt.Sprintf("%d comments waiting for you", count("submission")))
		}
		queued := ""
		if n := queueLength(ctx); mentions && n != 0 {
			queued = fmt.Sprintf(" %d webmentions are still being checked.", n)
		}
		state = "<p>" + strings.Join(parts, ", ") + fmt.Sprintf(" (at most %d items, %d per site).", MAX_INBOX_ITEMS, MAX_ITEMS_PER_HOST) + queued + "</p>"
	}); e != nil {
		state = alert(e.Error())
	}
	var what []string
	if mentions {
		what = append(what, "mentions of <strong>@"+h(ownerHost(c))+"</strong>")
	}
	if comments {
		what = append(what, "comments on your feeds")
	}
	return `<section aria-labelledby="inbox-heading">
<h2 id="inbox-heading">Inbox</h2>
<p>This server receives ` + strings.Join(what, " and ") + ` and puts them into your private inbox, <code>` + h(INBOX_PATH) + `</code>.
Your feed reader shows it, if it supports inboxes and you allow it to read non-public content.</p>
` + state + `
</section>`
}

// --- Comments --------------------------------------------------------------------------------

// commentsEndpoint is /pups/comment-settings, with comments on: the comments in the inbox, and auto-moderation.
func commentsEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	return htmlErrors(c, func() *Response {
		form := requestForm(req)
		save := has(form, "save_moderation")
		action := "view comments page"
		if save {
			action = "change auto-moderation"
		}
		_, res := guardOwner(req, ctx, "Comments", "Confirm that you are the owner of <strong>"+h(c.Host)+"</strong> to change how comments are handled.",
			"/pups/comment-settings", action, func(err string) *Response { return commentsPage(ctx, "", err, form) })
		if res != nil {
			return res
		}
		if !save {
			return commentsPage(ctx, "", "", nil)
		}
		if err := saveModerationSettings(ctx, form); err != "" {
			return commentsPage(ctx, "", err, form)
		}
		s := moderationSettings(ctx)
		if !moderationActive(s) {
			return commentsPage(ctx, "Auto-moderation is off.", "", nil)
		}
		end := "."
		if s.Notify {
			end = ", and shown in your inbox."
		}
		return commentsPage(ctx, fmt.Sprintf("Auto-moderation is on: comments rated at least %v %% likely acceptable are published at once", s.Threshold)+end, "", nil)
	})
}

// commentsPage is the comments page; moderationForm is a submitted form that was refused, shown again, or nil.
func commentsPage(ctx *Ctx, message, errMsg string, moderationForm Params) *Response {
	c := ctx.Config
	s := 200
	if errMsg != "" {
		s = 400
	}
	return page(c, "Comments", `<h1>Comments</h1>
`+status(message)+`
`+alert(errMsg)+`
<form method="post" data-session>
`+inboxSection(ctx, false, true)+`
`+moderationSection(ctx, moderationForm)+`
`+ownerConfirm(ctx, "Confirm changes", "", true)+`
<p><button type="submit" name="save_moderation" value="1">Save</button> <button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>`, PageOpts{Nav: nav(c, "/pups/comment-settings"), Status: s})
}

// moderationSection are the settings of auto-moderation (moderation.go), inside the form of the comments page.
// form is a submitted form that was refused, shown again (without the key), or nil.
func moderationSection(ctx *Ctx, form Params) string {
	if !ctx.Config.Comments {
		return ""
	}
	s := moderationSettings(ctx)
	v := func(name string, stored any) string {
		if form == nil {
			return h(fmt.Sprint(stored))
		}
		// The criteria are a textarea: line breaks are allowed (pups-php reads them as a single-line field here).
		if name == "moderation_criteria" {
			if x := textField(form, name, MODERATION_CRITERIA_CHARS*4); x != nil {
				return h(*x)
			}
			return ""
		}
		return h(fieldValue(form, name, MODERATION_CRITERIA_CHARS*4))
	}
	enabled, notify, encrypted := s.Enabled, s.Notify, s.Encrypted
	if form != nil {
		enabled, notify, encrypted = has(form, "moderation_enabled"), has(form, "moderation_notify"), has(form, "moderation_encrypted")
	}
	apiKey := s.ApiKey
	key := "e.g. sk-or-v1-…"
	forget := ""
	if apiKey != "" {
		key = "Stored, ending in …" + apiKey[max(0, len(apiKey)-4):] + ". Leave empty to keep it."
		forget = `<label><input type="checkbox" name="moderation_forget_key" value="1"> Forget the stored key</label>
`
	}
	return `<section aria-labelledby="moderation-heading">
<h2 id="moderation-heading">Auto-moderation</h2>
<p>Comments wait in your inbox until you publish them. With auto-moderation, a language model rates each comment first, and publishes those that are likely acceptable at once.
You find all others in your inbox as before, with the rating, and, unless you turn it off, the published ones too, where you can reject them. The model checks for spam, scams, illegal and adult content, abuse and personal data, and for your own criteria.
The comments are sent to the API below, which usually charges for it. If it can't be reached, the comments go into your inbox.</p>
<p>Comments by the members of a feed that only some can read are published at once, without a rating, unless the feed asks for your approval.</p>
<label><input type="checkbox" name="moderation_enabled" value="1"` + checked(enabled) + `> Moderate comments automatically</label>
<label><input type="checkbox" name="moderation_notify" value="1"` + checked(notify) + `> Show comments published without my approval in my inbox, so that I can reject them</label>
<label><input type="checkbox" name="moderation_encrypted" value="1"` + checked(encrypted) + `> Send comments that arrived encrypted to the API too. Without this, they wait in your inbox</label>
<label>API key
<input type="password" name="moderation_key" autocomplete="off" spellcheck="false" placeholder="` + h(key) + `">
<small>Create a new key for this domain only, with a low spending limit (on OpenRouter: a credit limit for the key). It is stored on this server; should it ever leak, it can't cost you much, and you can revoke it without affecting anything else.</small></label>
` + forget + `<label>API endpoint, OpenAI-compatible
<input type="url" name="moderation_endpoint" value="` + v("moderation_endpoint", s.Endpoint) + `"></label>
<label>Model
<input type="text" name="moderation_model" spellcheck="false" value="` + v("moderation_model", s.Model) + `"></label>
<label>Publish at once if at least this likely acceptable, in percent
<input type="number" name="moderation_threshold" min="` + fmt.Sprint(MODERATION_MIN_THRESHOLD) + `" max="100" step="1" value="` + v("moderation_threshold", s.Threshold) + `"></label>
<label>At most this many thousand tokens per day
<input type="number" name="moderation_daily_tokens" min="1" max="` + fmt.Sprint(MODERATION_MAX_DAILY_TOKENS) + `" step="1" value="` + v("moderation_daily_tokens", s.DailyTokens) + `">
<small>Used today (UTC): ` + formatCount(int64(moderationTokensToday(ctx))) + ` tokens. When they are used up, comments wait in your inbox until the next day.</small></label>
<label>Your criteria (optional)
<textarea name="moderation_criteria" rows="5" maxlength="` + fmt.Sprint(MODERATION_CRITERIA_CHARS) + `" placeholder="e.g. Only comments in English or German. No election campaigning. Links to shops are fine.">` +
		v("moderation_criteria", s.Criteria) + `</textarea></label>
</section>`
}

func checked(on bool) string {
	if on {
		return " checked"
	}
	return ""
}

// formatCount is PHP's number_format() of a whole number: 12,345.
func formatCount(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		return "-" + s
	}
	return s
}

// --- Feeds ------------------------------------------------------------------------------------

// feedsEndpoint is /pups/feed-settings: the WebSub hub (websub.go).
func feedsEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	return htmlErrors(c, func() *Response {
		form := requestForm(req)
		save := has(form, "save_websub")
		action := "view feeds page"
		if save {
			action = "change feed settings"
		}
		_, res := guardOwner(req, ctx, "Feeds", "Confirm that you are the owner of <strong>"+h(c.Host)+"</strong> to change the settings of your feeds.",
			"/pups/feed-settings", action, func(err string) *Response { return feedsPage(ctx, "", err, form) })
		if res != nil {
			return res
		}
		if !save {
			return feedsPage(ctx, "", "", nil)
		}
		if err := saveWebsubSettings(ctx, form); err != "" {
			return feedsPage(ctx, "", err, form)
		}
		if websubOn(ctx) {
			return feedsPage(ctx, "Saved. Subscribed feed readers learn about new posts right away.", "", nil)
		}
		return feedsPage(ctx, "Saved. WebSub is off: feed readers check your feeds as usual.", "", nil)
	})
}

// feedListEntry is a kept feed on the feeds page: its public URL, whether and to which domains it is restricted
// (Restricted Feeds), and its number of WebSub subscribers.
type feedListEntry struct {
	URL         string
	Restricted  bool
	Readers     []string
	Subscribers int
}

// feedsPage is the feeds page. form is a submitted form that was refused, shown again, or nil.
func feedsPage(ctx *Ctx, message, errMsg string, form Params) *Response {
	c := ctx.Config
	s := websubSettings(ctx)
	enabled := s.Enabled
	maxSubs := strconv.FormatInt(s.MaxSubscribers, 10)
	trusted := strings.Join(s.TrustedDomains, "\n")
	if form != nil {
		enabled = has(form, "websub_enabled")
		maxSubs = fieldValue(form, "websub_max", 10)
		trusted = ""
		if x := textField(form, "websub_trusted", 20000); x != nil {
			trusted = *x
		}
	}
	stats := subscriptionStats(ctx)
	paths := keptFeedPaths(ctx)
	sort.Strings(paths)
	var feeds []feedListEntry
	for _, p := range paths {
		u := publicUrl(p, c)
		readers, restricted := readersOfText(ctx.Files.Read(p))
		feeds = append(feeds, feedListEntry{URL: u, Restricted: restricted, Readers: readers, Subscribers: stats.Topics[u]})
	}
	st := 200
	if errMsg != "" {
		st = 400
	}
	return page(c, "Feeds", `<h1>Feeds</h1>
`+status(message)+`
`+alert(errMsg)+`
`+feedsSection(feeds)+`
<form method="post" data-session>
`+websubSection(enabled, maxSubs, trusted, stats)+`
`+ownerConfirm(ctx, "Confirm changes", "", true)+`
<p><button type="submit" name="save_websub" value="1">Save</button> <button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>`, PageOpts{Nav: nav(c, "/pups/feed-settings"), Status: st})
}

// readersCell says who can read a feed: everyone, or the owner and the members (Restricted Feeds).
func readersCell(f feedListEntry) string {
	if !f.Restricted {
		return "Everyone"
	}
	if len(f.Readers) == 0 {
		return "Only you"
	}
	out := "Only you and:<ul>"
	for i, d := range f.Readers {
		if !contains(f.Readers[:i], d) {
			out += `<li><a href="https://` + h(d) + `/">` + h(d) + `</a></li>`
		}
	}
	return out + "</ul>"
}

// feedsSection is the list of the kept feeds, with their members and subscribers; the same as pups-ui's feedsSection().
func feedsSection(feeds []feedListEntry) string {
	body := "<p>No app has written a feed yet.</p>"
	if len(feeds) > 0 {
		var rows []string
		for _, f := range feeds {
			rows = append(rows, `<tr><td><a href="`+h(f.URL)+`"><code>`+h(f.URL)+`</code></a></td><td>`+readersCell(f)+`</td><td>`+formatCount(int64(f.Subscribers))+`</td></tr>`)
		}
		body = `<table>
<thead><tr><th scope="col">Feed</th><th scope="col">Who can read it</th><th scope="col">WebSub subscribers</th></tr></thead>
<tbody>
` + strings.Join(rows, "\n") + `
</tbody>
</table>`
	}
	return `<section aria-labelledby="feeds-heading">
<h2 id="feeds-heading">Your feeds</h2>
` + body + `
</section>`
}

// websubSection is the WebSub section of the feeds page; the same as pups-ui's websubSection(). maxSubs and domains
// are the values of the fields as text.
func websubSection(enabled bool, maxSubs, domains string, stats SubscriptionStats) string {
	count := formatCount(int64(stats.Total)) + " subscriptions"
	if stats.Total == 1 {
		count = "1 subscription"
	}
	trusted := ""
	if stats.Total != 0 {
		trusted = ", " + formatCount(int64(stats.Trusted)) + " of them from trusted feed readers"
	}
	return `<section aria-labelledby="websub-heading">
<h2 id="websub-heading">Real-time updates (WebSub)</h2>
<p>Feed readers usually check your feeds every hour or so. With WebSub, they can subscribe to your feeds instead: this server tells them
as soon as an app has posted, and they fetch the feed right away. Only your feeds take part, not their archives or comment feeds, and no feed that only some can read.</p>
<p>` + count + ` now` + trusted + `.</p>
<label><input type="checkbox" name="websub_enabled" value="1"` + checked(enabled) + `> Tell subscribed feed readers about new posts</label>
<label>At most this many subscriptions
<input type="number" name="websub_max" min="0" max="` + fmt.Sprint(WEBSUB_MAX) + `" step="1" value="` + h(maxSubs) + `">
<small>Each subscription means one request to a feed reader for every post. Once the limit is reached, further feed readers are turned away, and check your feeds as before.</small></label>
<label>Trusted feed readers
<textarea name="websub_trusted" rows="7" spellcheck="false" autocapitalize="off">` + h(domains) + `</textarea>
<small>Domains, one per line. Subscriptions from these domains and their subdomains are always accepted, also beyond the limit, at most ` + fmt.Sprint(WEBSUB_MAX_PER_HOST) + ` per feed and host.
The domain can't be faked: a subscription only counts once the feed reader has confirmed it at its own address.</small></label>
</section>`
}

// --- Passkeys and password ---------------------------------------------------------------------

func newPasswordFields(legend string, required bool) string {
	r := ""
	if required {
		r = " required"
	}
	n := fmt.Sprint(MIN_PASSWORD_LENGTH)
	return `<fieldset>
<legend>` + h(legend) + `</legend>
<label>New password (at least ` + n + ` characters)
<input type="password" name="new_password" autocomplete="new-password" minlength="` + n + `"` + r + `></label>
<label>Repeat the new password
<input type="password" name="new_password2" autocomplete="new-password" minlength="` + n + `"` + r + `></label>
</fieldset>`
}

func signInEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	return htmlErrors(c, func() *Response {
		form := requestForm(req)
		action := "view sign-in page"
		switch {
		case field(form, "new_password", LimitPassword) != nil:
			action = "change password"
		case field(form, "remove_passkey") != nil:
			action = "remove passkey"
		case field(form, "passkey_registration", LimitSigned) != nil:
			action = "add passkey"
		}
		// Checked before the confirmation, so a typo doesn't count as a failed login.
		if action == "change password" {
			if invalid := checkNewPassword(field(form, "new_password", LimitPassword), field(form, "new_password2", LimitPassword)); invalid != "" {
				return signInPage(ctx, "", invalid)
			}
		}
		form, res := guardOwner(req, ctx, "Passkeys and password", "Confirm that you are the owner of <strong>"+h(c.Host)+"</strong> to change how you sign in.", "/pups/sign-in", action,
			func(err string) *Response { return signInPage(ctx, "", err) })
		if res != nil {
			return res
		}
		owner := ctx.State.Owner()
		switch action {
		case "change password":
			ctx.State.SetPassword(hashPassword(*field(form, "new_password", LimitPassword)))
			Log.Event("owner.password-changed")
			if owner.PasswordHash != nil && *owner.PasswordHash != "" {
				return signInPage(ctx, "Your password was changed.", "")
			}
			return signInPage(ctx, "Your password was set.", "")
		case "add passkey":
			var passkey Passkey
			if e := try[*RuntimeError](func() {
				passkey = verifyPasskeyRegistration(fieldValue(form, "passkey_registration", LimitSigned), c, ctx.State)
			}); e != nil {
				return signInPage(ctx, "", "The passkey could not be registered: "+e.Message)
			}
			ctx.State.AddPasskey(passkey)
			Log.Event("owner.passkey-added", "passkey", prefixOf(passkey.ID, 8), "alg", passkey.Alg)
			return signInPage(ctx, "The passkey was added.", "")
		case "remove passkey":
			id := fieldValue(form, "remove_passkey", LimitShort)
			if len(owner.Passkeys) == 1 && (owner.PasswordHash == nil || *owner.PasswordHash == "") {
				return signInPage(ctx, "", "This is your only way to sign in. Set a password or add another passkey first.")
			}
			removed := ctx.State.RemovePasskey(id)
			Log.Event("owner.passkey-removed", "passkey", prefixOf(id, 8), "removed", removed)
			if removed {
				return signInPage(ctx, "The passkey was removed.", "")
			}
			return signInPage(ctx, "The passkey had already been removed.", "")
		}
		return signInPage(ctx, "", "")
	})
}

// prefixOf is PHP's substr(s, 0, n).
func prefixOf(s string, n int) string {
	return s[:min(n, len(s))]
}

// signInPage is the page of passkeys and password. Before setup (a mistyped new password, which is checked before
// anything else), it redirects to the setup, as guardOwner() does.
func signInPage(ctx *Ctx, message, errMsg string) *Response {
	c := ctx.Config
	owner := ctx.State.Owner()
	if owner == nil {
		return seeOther(c.Path("/pups/setup"))
	}
	hasPassword := owner.PasswordHash != nil && *owner.PasswordHash != ""
	algs := map[int]string{-7: "ES256", -8: "Ed25519", -257: "RS256"}
	var rows []string
	for _, p := range owner.Passkeys {
		created := p.CreatedAt
		rows = append(rows, `<tr>
<th scope="row"><code>`+h(prefixOf(p.ID, 12))+`…</code></th>
<td>`+algs[p.Alg]+`</td>
<td>`+timeHtml(&created)+`</td>
<td>`+timeHtml(p.LastUsedAt)+`</td>
<td><button type="submit" name="remove_passkey" value="`+h(p.ID)+`">Remove</button></td>
</tr>`)
	}
	label := "Password"
	if hasPassword {
		label = "Current password"
	}
	confirm := func(first bool) string { return ownerConfirm(ctx, "Confirm that it is you", label, first) }
	table := "<p>You have no passkey.</p>"
	if len(rows) > 0 {
		table = `<table>
<thead><tr><th scope="col">Passkey</th><th scope="col">Type</th><th scope="col">Added</th><th scope="col">Last used</th><th scope="col">Actions</th></tr></thead>
<tbody>
` + strings.Join(rows, "\n") + `
</tbody>
</table>`
	}
	heading, button := "Set a password", "Set password"
	if hasPassword {
		heading, button = "Change your password", "Change password"
	}
	note := ""
	if len(owner.Passkeys) > 0 {
		note = `<p>You have a passkey: you confirm with it, and the password is not accepted. The password is kept for the day you lose your passkeys.
After they were removed from the data file (see the README), you sign in with it.</p>`
	}
	st := 200
	if errMsg != "" {
		st = 400
	}
	// Made before the confirmations, which make the passkey get options: as in pups-php.
	createOptions := jsonScript("passkey-create-options", passkeyCreateOptions(c, ctx.State, owner.Passkeys))
	return page(c, "Passkeys and password", `<h1>Passkeys and password</h1>
`+status(message)+`
`+alert(errMsg)+`
<p>Passkeys are preferred: an abused passkey prompt works once, a stolen password until you change it.</p>
<form method="post" data-session>
<section aria-labelledby="passkeys-heading">
<h2 id="passkeys-heading">Passkeys</h2>
`+table+`
<input type="hidden" name="passkey_registration" value="">
<p><button type="button" data-passkey-create>Add a passkey</button></p>
`+createOptions+`
</section>
`+confirm(true)+`
</form>
<form method="post" data-session>
<section aria-labelledby="password-heading">
<h2 id="password-heading">`+heading+`</h2>
`+note+`
`+newPasswordFields("New password", true)+`
`+confirm(false)+`
<p><button type="submit">`+button+`</button></p>
</section>
</form>`, PageOpts{Nav: nav(c, "/pups/sign-in"), Status: st})
}
