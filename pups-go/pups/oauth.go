package pups

import (
	"regexp"
	"strconv"
	"strings"
)

// REQUEST_TTL is how long a consent screen can be answered, in ms.
const REQUEST_TTL = 15 * 60_000

// redirectTo is a redirect to an app's redirect URI with params (alternating names and values; values are strings or
// *string, nil values are left out). The parameters replace those of the same name in the redirect URI.
func redirectTo(redirectUri string, params L, status int) *Response {
	base, query, _ := strings.Cut(redirectUri, "?")
	var pairs []string
	names := map[string]bool{}
	for i := 0; i+1 < len(params); i += 2 {
		v := params[i+1]
		if p, isPtr := v.(*string); isPtr {
			if p == nil {
				continue
			}
			v = *p
		}
		k := params[i].(string)
		pairs = append(pairs, k, v.(string))
		names[k] = true
	}
	var keep []string
	for _, p := range strings.Split(query, "&") {
		name, _, _ := strings.Cut(p, "=")
		if p != "" && !names[urldecode(name)] {
			keep = append(keep, p)
		}
	}
	return newResponse(status, H{"Location": base + "?" + strings.Join(append(keep, buildQuery(pairs...)), "&"), "Cache-Control": "no-store",
		"Referrer-Policy": "no-referrer"}, "")
}

var FEED_PATHS = []string{"/feed.json", "/feed/", "/.well-known/following.opml"}

// PATH_GROUPS are the groups with path scopes, in the order of the consent screen. Their names are in texts.json
// (group.*).
var PATH_GROUPS = []string{"appdata", "feeds", "profile", "private"}

// scopeGroup is the consent screen's group of a scope (PUPS "Consent", Identity Tokens "Scope and consent"): identity,
// appdata, feeds, profile, private, links or actAs.
func scopeGroup(sc *Scope) string {
	switch {
	case sc.Kind == "identify":
		return "identity"
	case sc.Kind == IDENTITY_SCOPE:
		return "actAs"
	case sc.Kind == PROFILE_LINKS_SCOPE:
		return "links"
	case sc.WellKnown == nil:
		return "appdata"
	case isPrivate(sc.WellKnown.Path):
		return "private"
	case contains(FEED_PATHS, sc.WellKnown.Path):
		return "feeds"
	}
	return "profile"
}

// groupText is a group's name. Private data is only read if the group has no write scope.
func groupText(group string, scopes *ParsedScopes) string {
	if group == "private" {
		write := false
		for _, s := range scopes.Scopes {
			write = write || s.Kind == "write"
		}
		if !write {
			return t("group.privateRead")
		}
	}
	return t("group." + group)
}

// scopeItem is what a scope covers, for the details of its group. Private paths say whether the app may only read
// them.
func scopeItem(sc *Scope) string {
	code := "<code>" + h(visible(sc.Prefix)) + "</code>"
	e := sc.WellKnown
	if e == nil {
		return t("scope.ownFolder", map[string]string{"path": code})
	}
	what := code
	if sc.Prefix == e.Path && e.Description != nil && *e.Description != "" {
		what = t("scope.named", map[string]string{"name": h(visible(*e.Description)), "path": code})
	} else if strings.HasSuffix(sc.Prefix, "/") {
		what = t("scope.filesUnder", map[string]string{"path": code})
	}
	if !isPrivate(e.Path) {
		return what
	}
	if sc.Kind == "read" {
		return t("scope.read", map[string]string{"what": what})
	}
	return t("scope.readWrite", map[string]string{"what": what})
}

// add adds a scope to ordered scopes; a scope that is there already keeps its place.
func (p *ParsedScopes) add(name string, sc *Scope) {
	if p.Scopes == nil {
		p.Scopes = map[string]*Scope{}
	}
	if _, ok := p.Scopes[name]; !ok {
		p.Names = append(p.Names, name)
	}
	p.Scopes[name] = sc
}

// each are the scopes in their order.
func (p *ParsedScopes) each() []*Scope {
	out := make([]*Scope, len(p.Names))
	for i, n := range p.Names {
		out[i] = p.Scopes[n]
	}
	return out
}

// groupScopes are scopes by their consent screen group, in the order of the scopes.
func groupScopes(scopes *ParsedScopes) map[string]*ParsedScopes {
	groups := map[string]*ParsedScopes{}
	for _, name := range scopes.Names {
		sc := scopes.Scopes[name]
		g := scopeGroup(sc)
		if groups[g] == nil {
			groups[g] = &ParsedScopes{}
		}
		groups[g].add(name, sc)
	}
	return groups
}

// groupDetails are the collapsed details of a group of scopes.
func groupDetails(scopes *ParsedScopes) string {
	return details(groupBody(scopes))
}

func details(body string) string {
	return "<details>\n<summary>" + t("details.summary") + "</summary>\n" + body + "</details>"
}

// groupBody is what a group of scopes covers, and the rels and properties they allow.
func groupBody(scopes *ParsedScopes) string {
	list := func(xs []string) string {
		var out []string
		var seen []string
		for _, x := range xs {
			if !contains(seen, x) {
				seen = append(seen, x)
				out = append(out, "<code>"+h(visible(x))+"</code>")
			}
		}
		return strings.Join(out, ", ")
	}
	// Rels and properties come with a scope for the whole declared path.
	var rels, props, items []string
	private := false
	for _, s := range scopes.each() {
		if s.WellKnown != nil && s.Prefix == s.WellKnown.Path {
			rels = append(rels, s.WellKnown.Rels...)
			props = append(props, s.WellKnown.Properties...)
		}
		private = private || scopeGroup(s) == "private"
		items = append(items, "<li>"+scopeItem(s)+"</li>")
	}
	out := ""
	if !private {
		out = "<p>" + t("details.write") + "</p>\n"
	}
	out += "<ul>\n" + strings.Join(items, "\n") + "\n</ul>\n"
	if len(rels) > 0 {
		out += "<p>" + t("details.rels", map[string]string{"list": list(rels)}) + "</p>\n"
	}
	if len(props) > 0 {
		out += "<p>" + t("details.properties", map[string]string{"list": list(props)}) + "</p>\n"
	}
	return out
}

// linksDetails is what `profile-links` allows, the details of its group after the path groups.
func linksDetails() string {
	return details("<p>" + t("details.links") + "</p>\n")
}

// actAsText is the name of the group of `identity-tokens`, after the path groups (Identity Tokens).
func actAsText() string {
	return t("group.actAs")
}

// actAsDetails is what `identity-tokens` means.
func actAsDetails() string {
	return details("<p>" + t("details.actAs") + "</p>\n")
}

// permissionGroups are the permissions of the consent screen, at most four: identity; one checkbox for every path
// scope ("Fully access"), with the groups, paths, rels and properties in a collapsed details element; the profile's links;
// acting as the owner on other sites.
func permissionGroups(scopes *ParsedScopes, c *Config) string {
	groups := groupScopes(scopes)
	me := "<strong>" + h(c.Host) + "</strong>"
	out := `<label><input type="checkbox" checked disabled> <span>` + t("group.identity", map[string]string{"me": me}) + `</span></label>`
	if groups["identity"] != nil {
		out += "\n" + `<input type="hidden" name="scope" value="identify">`
	}
	var names []string
	body := ""
	for _, g := range PATH_GROUPS {
		if groups[g] != nil {
			names = append(names, groups[g].Names...)
			body += "<p><strong>" + groupText(g, groups[g]) + "</strong></p>\n" + groupBody(groups[g])
		}
	}
	if len(names) > 0 {
		out += "\n<div>\n" + `<label><input type="checkbox" name="scope" value="` + h(strings.Join(names, " ")) + `" checked> <span>` +
			t("group.fullAccess") + "</span></label>\n" + details(body) + "\n</div>"
	}
	if groups["links"] != nil {
		out += "\n<div>\n" + `<label><input type="checkbox" name="scope" value="` + PROFILE_LINKS_SCOPE + `" checked> <span>` + t("group.links") +
			"</span></label>\n" + linksDetails() + "\n</div>"
	}
	if groups["actAs"] != nil {
		out += "\n<div>\n" + `<label><input type="checkbox" name="scope" value="` + IDENTITY_SCOPE + `" checked> <span>` + actAsText() +
			"</span></label>\n" + actAsDetails() + "\n</div>"
	}
	return out
}

// permissionList is a grant's permissions on the apps page, grouped as on the consent screen.
func permissionList(scope, clientHost string, c *Config) string {
	scopes := &ParsedScopes{}
	var unknown []string
	for _, s := range strings.Split(scope, " ") {
		if sc := parseScope(s, clientHost, c); sc != nil {
			scopes.add(s, sc)
		} else {
			// E.g. a well-known path that was removed from the configuration.
			unknown = append(unknown, "<li><code>"+h(visible(s))+"</code></li>")
		}
	}
	groups := groupScopes(scopes)
	var items []string
	if groups["identity"] != nil {
		items = append(items, "<li>"+t("group.identity", map[string]string{"me": "<strong>" + h(c.Host) + "</strong>"})+"</li>")
	}
	for _, g := range PATH_GROUPS {
		if groups[g] != nil {
			items = append(items, "<li>"+groupText(g, groups[g])+"\n"+groupDetails(groups[g])+"</li>")
		}
	}
	if groups["links"] != nil {
		items = append(items, "<li>"+t("group.links")+"\n"+linksDetails()+"</li>")
	}
	if groups["actAs"] != nil {
		items = append(items, "<li>"+actAsText()+"\n"+actAsDetails()+"</li>")
	}
	return "<ul>\n" + strings.Join(append(items, unknown...), "\n") + "\n</ul>"
}

// AuthRequest is an authorization request as the consent screen signs it into its form.
type AuthRequest struct {
	ClientID      string  `json:"clientId"`
	ClientHost    string  `json:"clientHost"`
	ClientName    *string `json:"clientName"`
	Logo          string  `json:"logo"`
	RedirectURI   string  `json:"redirectUri"`
	State         *string `json:"state"`
	CodeChallenge string  `json:"codeChallenge"`
	Scope         string  `json:"scope"`
	Nonce         string  `json:"nonce"`
	Exp           int64   `json:"exp"`
}

// authRequestOf is the authorization request of a verified signed form field, or nil if it lacks a required member.
func authRequestOf(o obj) *AuthRequest {
	if o == nil {
		return nil
	}
	for _, k := range []string{"clientId", "redirectUri", "scope", "clientHost", "nonce"} {
		if _, isStr := o[k].(string); !isStr {
			return nil
		}
	}
	optional := func(k string) *string {
		if s, isStr := o[k].(string); isStr {
			return &s
		}
		return nil
	}
	exp, _ := asInt(o["exp"])
	return &AuthRequest{ClientID: str(o["clientId"]), ClientHost: str(o["clientHost"]), ClientName: optional("clientName"), Logo: str(o["logo"]),
		RedirectURI: str(o["redirectUri"]), State: optional("state"), CodeChallenge: str(o["codeChallenge"]), Scope: str(o["scope"]),
		Nonce: str(o["nonce"]), Exp: exp}
}

var originOfRe = regexp.MustCompile(`^[a-z]+://[^/?#]+`)

// consentPage is the consent screen (PUPS "Consent"). In same-domain mode every approval needs a fresh
// confirmation. errorMessage is "" for none.
func consentPage(ar *AuthRequest, scopes *ParsedScopes, ctx *Ctx, errorMessage string, status int) *Response {
	c := ctx.Config
	identifyOnly, writes := true, false
	for _, s := range scopes.each() {
		identifyOnly = identifyOnly && s.Kind == "identify"
		writes = writes || s.Kind == "write" || s.Kind == PROFILE_LINKS_SCOPE
	}
	approvedBefore := ctx.State.ClientApproved(ar.ClientID)
	// Sanitized when the metadata document was read; again here, as it comes back from the signed form.
	var name *string
	if ar.ClientName != nil {
		name = sanitizeText(*ar.ClientName, 100)
	}
	host := "<strong>" + h(ar.ClientHost) + "</strong>"
	// The app's own name is self-declared, so its host is always next to it. After that, the name alone.
	app, appName := host, host
	if name != nil {
		appName = "<strong><bdi>" + h(*name) + "</bdi></strong>"
		app = appName + " (" + h(ar.ClientHost) + ")"
	}
	me := "<strong>" + h(c.Host) + "</strong>"
	// A request with only read scopes doesn't write anything.
	verb := t("consent.verbAccess")
	if writes {
		verb = t("consent.verbWrite")
	}
	titleKey := "title.allow"
	if identifyOnly {
		titleKey = "title.signIn"
	}
	title := t(titleKey, map[string]string{"app": ar.ClientHost, "me": c.Host, "verb": verb})
	redirectOrigin := originOfRe.FindString(ar.RedirectURI)
	logo, wants, newApp, loopback, permissions := "", "", "", "", ""
	if ar.Logo != "" {
		logo = `<img src="` + h(ar.Logo) + `" alt="" width="32" height="32"> `
	}
	if !identifyOnly {
		wants = "<p>" + t("consent.wants", map[string]string{"app": appName, "me": me}) + "</p>\n"
	}
	if !approvedBefore {
		newApp = `<p role="note">` + t("consent.newApp", map[string]string{"app": host}) + "</p>"
	}
	if loopbackWithoutPort(ar.RedirectURI) != nil && len(redirectOrigin) >= 7 {
		loopback = `<p role="note">` + t("consent.loopback", map[string]string{"address": "<code>" + h(redirectOrigin[7:]) + "</code>"}) + "</p>"
	}
	if identifyOnly {
		permissions = "<p>" + t("consent.learnDomain", map[string]string{"app": host, "me": me}) + "</p>\n" + `<input type="hidden" name="scope" value="identify">`
	} else {
		permissions = "<fieldset>\n<legend>" + t("consent.mayThen", map[string]string{"app": h(ar.ClientHost)}) + "</legend>\n" + permissionGroups(scopes, c) +
			"\n</fieldset>\n<p>" + t("consent.footer", map[string]string{"appsPage": h(c.Path("/pups/apps"))}) + "</p>"
	}
	body := "<h1>" + logo + h(ar.ClientHost) + "</h1>\n<p>" + t("consent.didYouMean", map[string]string{"app": app}) + "</p>\n" + wants + newApp + "\n" +
		loopback + "\n" + alert(errorMessage) + `
<form method="post" action="` + h(c.Path("/oauth/authorize")) + `">
<input type="hidden" name="request" value="` + h(sign(ar, ctx.State.Secret())) + `">
` + permissions + "\n" + ownerConfirm(ctx, "", "", true) + `
<p>
<button type="submit" name="decision" value="approve">` + t("consent.approve") + `</button>
<button type="submit" name="decision" value="deny" data-skip-confirm>` + t("consent.deny") + `</button>
</p>
</form>`
	return page(c, title, body, PageOpts{FormAction: []string{redirectOrigin}, Status: status})
}

var codeChallengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// authorize is GET /oauth/authorize: it validates the request and shows the consent screen.
func authorize(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	if ctx.State.Owner() == nil {
		_, query, _ := strings.Cut(req.Target, "?")
		return setup(NewRequest("GET", c.Path("/pups/setup"), nil, nil), ctx, authorizeQuery(&query))
	}
	q := req.Query()
	clientId := field(q, "client_id", LimitURL)
	redirectUri := field(q, "redirect_uri", LimitURL)
	state := field(q, "state", LimitState)
	scope := field(q, "scope", LimitScope)
	// Invalid clients and redirect URIs get an error page, never a redirect (no open redirector).
	if clientId == nil {
		return errorPage(c, "Invalid request", "client_id is missing.")
	}
	var client ValidateMetadataResult
	if e := try[*ClientError](func() { client = ctx.Clients.Load(*clientId) }); e != nil {
		return errorPage(c, "Invalid app", e.Message)
	}
	if redirectUri == nil || !redirectUriAllowed(client, *redirectUri) {
		return errorPage(c, "Invalid redirect URI", "redirect_uri is not listed in the app's client metadata document.")
	}
	reject := func(err, description string) *Response {
		Log.Event("authorize.rejected", "clientId", *clientId, "error", err, "description", description)
		return redirectTo(*redirectUri, L{"error", err, "error_description", description, "state", state, "iss", c.Issuer}, 302)
	}
	if fieldValue(q, "response_type") != "code" {
		return reject("unsupported_response_type", "response_type must be code")
	}
	codeChallenge := field(q, "code_challenge")
	if codeChallenge == nil || fieldValue(q, "code_challenge_method") != "S256" {
		return reject("invalid_request", "PKCE with S256 is required")
	}
	if !codeChallengeRe.MatchString(*codeChallenge) {
		return reject("invalid_request", "Invalid code_challenge")
	}
	scopeText := ""
	if scope != nil {
		scopeText = *scope
	}
	scopes := parseScopes(scopeText, client.ClientHost, c)
	if scopes == nil {
		return reject("invalid_scope", "Only identify, profile-links, the app's own directory, declared well-known paths and read scopes for declared private paths can be requested")
	}
	Log.Event("authorize.request", "clientId", *clientId, "clientHost", client.ClientHost, "clientName", client.Name,
		"redirectUri", *redirectUri, "scope", scope, "state", state)
	return consentPage(&AuthRequest{
		ClientID: *clientId, ClientHost: client.ClientHost, ClientName: client.Name, Logo: client.Logo,
		RedirectURI: *redirectUri, State: state, CodeChallenge: *codeChallenge, Scope: strings.Join(scopes.Names, " "),
		Nonce: randomToken(16), Exp: ctx.Now() + REQUEST_TTL,
	}, scopes, ctx, "", 200)
}

// decide is POST /oauth/authorize: the owner's decision.
func decide(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	form := req.Form()
	ar := authRequestOf(verify(field(form, "request", LimitSigned), ctx.State.Secret(), ctx.Now()))
	if ar == nil {
		return errorPage(c, "Request expired", "This authorization request is invalid or has expired. Please start again from the app.")
	}
	deny := func() *Response {
		Log.Event("authorize.denied", "clientId", ar.ClientID, "requested", ar.Scope)
		return redirectTo(ar.RedirectURI, L{"error", "access_denied", "state", ar.State, "iss", c.Issuer}, 303)
	}
	if fieldValue(form, "decision") != "approve" {
		return deny()
	}
	scopes := parseScopes(ar.Scope, ar.ClientHost, c)
	// A group's checkbox carries all of its scopes, separated by spaces.
	var chosen []string
	for _, v := range fields(form, "scope", LimitScope) {
		chosen = append(chosen, strings.Split(v, " ")...)
	}
	var granted []string
	if scopes != nil {
		for _, k := range scopes.Names {
			if contains(chosen, k) {
				granted = append(granted, k)
			}
		}
	}
	// Dropping every scope counts as denial.
	if len(granted) == 0 {
		return deny()
	}
	if err := verifyCredential(form, ctx, "approve app", "clientId", ar.ClientID); err != "" {
		return consentPage(ar, scopes, ctx, err, 401)
	}
	if !ctx.State.UseNonce(ar.Nonce, ar.Exp) {
		return errorPage(c, "Already answered", "This authorization request was already approved.")
	}
	code := ctx.State.CreateCode(CodeData{
		ClientID: ar.ClientID, ClientHost: ar.ClientHost, ClientName: ar.ClientName,
		RedirectURI: ar.RedirectURI, CodeChallenge: ar.CodeChallenge, Scope: strings.Join(granted, " "),
	})
	Log.Event("authorize.approved", "clientId", ar.ClientID, "requested", ar.Scope, "granted", strings.Join(granted, " "),
		"code", fps(code), "redirectUri", ar.RedirectURI)
	return redirectTo(ar.RedirectURI, L{"code", code, "state", ar.State, "iss", c.Issuer}, 303)
}

// NO_STORE are the cache headers of token responses.
var NO_STORE = H{"Cache-Control": "no-store", "Pragma": "no-cache"}

func oauthError(err, description string, status int) *Response {
	return jsonResponse(obj{"error": err, "error_description": description}, status, NO_STORE).NoteError(err, description)
}

// tokenForm is the form of a POST to the token or revocation endpoint. Panics 405 or 400.
func tokenForm(req *Request) Params {
	if req.Method != "POST" {
		panic(methodNotAllowed("POST, OPTIONS"))
	}
	if !req.IsForm() {
		fail(400, "invalid_request", "The body must be application/x-www-form-urlencoded")
	}
	return req.Form()
}

var verifierRe = regexp.MustCompile(`^[A-Za-z0-9\-._~]{43,128}$`)

// grantID is the ID of a grant, or nil.
func grantID(g *Grant) *string {
	if g == nil {
		return nil
	}
	return &g.ID
}

// token is POST /oauth/token: code exchange and refresh (PUPS "Tokens"), and token exchange for identity tokens.
func token(req *Request, ctx *Ctx) *Response {
	f := tokenForm(req)
	c := ctx.Config
	state := ctx.State
	clientId := field(f, "client_id", LimitURL)
	if clientId == nil {
		return oauthError("invalid_request", "client_id is required", 400)
	}
	send := func(t Tokens, scope string) *Response {
		body := obj{"access_token": t.Access, "token_type": "Bearer", "expires_in": ACCESS_TTL / 1000, "scope": scope, "me": c.Me}
		if t.Refresh != nil {
			body["refresh_token"] = *t.Refresh
		}
		return jsonResponse(body, 200, NO_STORE)
	}

	switch fieldValue(f, "grant_type") {
	case "authorization_code":
		code := field(f, "code", LimitToken)
		redirectUri := field(f, "redirect_uri", LimitURL)
		verifier := field(f, "code_verifier", 128)
		if code == nil || redirectUri == nil || verifier == nil {
			return oauthError("invalid_request", "code, redirect_uri and code_verifier are required", 400)
		}
		if !verifierRe.MatchString(*verifier) {
			return oauthError("invalid_grant", "Invalid code_verifier", 400)
		}
		r := state.RedeemCode(*code, *clientId, *redirectUri, s256(*verifier))
		if !r.OK {
			Log.Event("token.code-rejected", "clientId", *clientId, "code", fp(code), "reason", r.Description)
			return oauthError("invalid_grant", r.Description, 400)
		}
		Log.Event("token.issued", "clientId", *clientId, "grant", r.Grant.ID, "scope", r.Grant.Scope, "code", fp(code),
			"access", fps(r.Tokens.Access), "refresh", fp(r.Tokens.Refresh))
		return send(r.Tokens, r.Grant.Scope)
	case "refresh_token":
		refresh := field(f, "refresh_token", LimitToken)
		if refresh == nil {
			return oauthError("invalid_request", "refresh_token is required", 400)
		}
		requested := field(f, "scope", LimitScope)
		r := state.Refresh(*refresh, *clientId)
		if !r.OK {
			event := "token.refresh-rejected"
			if r.Revoked != nil {
				event = "token.refresh-reuse-grant-revoked"
			}
			Log.Event(event, "clientId", *clientId, "refresh", fp(refresh), "grant", grantID(r.Revoked), "reason", r.Reason)
			if r.Revoked != nil {
				onGrantRevoked(r.Revoked.ClientID, ctx)
				return oauthError("invalid_grant", "The refresh token was already used; the grant is revoked", 400)
			}
			return oauthError("invalid_grant", "Invalid, expired or revoked refresh token", 400)
		}
		if requested != nil {
			grantScopes := strings.Split(r.Grant.Scope, " ")
			for _, s := range strings.Split(*requested, " ") {
				// PHP's array_filter() drops "0" too.
				if s != "" && s != "0" && !contains(grantScopes, s) {
					return oauthError("invalid_scope", "The scope can't grow through a refresh", 400)
				}
			}
		}
		event := "token.refreshed"
		if r.GraceRetry {
			event = "token.refreshed-grace-retry"
		}
		Log.Event(event, "clientId", *clientId, "grant", r.Grant.ID, "old", fp(refresh), "access", fps(r.Tokens.Access), "refresh", fp(r.Tokens.Refresh))
		return send(r.Tokens, r.Grant.Scope)
	case TOKEN_EXCHANGE:
		if c.IdentityTokens {
			return identityToken(f, *clientId, ctx)
		}
	}
	if c.IdentityTokens {
		return oauthError("unsupported_grant_type", "grant_type must be authorization_code, refresh_token or "+TOKEN_EXCHANGE, 400)
	}
	return oauthError("unsupported_grant_type", "grant_type must be authorization_code or refresh_token", 400)
}

// --- Identity tokens ----------------------------------------------------------------------

// identityToken is a token exchange (RFC 8693, Identity Tokens "Token exchange"): the app's access token, of a grant
// with `identity-tokens`, for a signed token that says that the owner acts, through the app, at `audience`. Every token
// is logged (identity.go).
func identityToken(f Params, clientId string, ctx *Ctx) *Response {
	c := ctx.Config
	x := exchangeRequest(f)
	if x.Error != "" {
		return oauthError(x.Error, x.Description, 400)
	}
	// Looked up like at the upload API: an unexpired access token of an active grant.
	auth := ctx.State.Authenticate(x.SubjectToken, 0)
	if auth == nil || auth.Grant.ClientID != clientId {
		return oauthError("invalid_grant", "subject_token is not a valid access token of this app", 400)
	}
	grant := auth.Grant
	if !contains(strings.Split(grant.Scope, " "), IDENTITY_SCOPE) {
		return oauthError("invalid_scope", "The grant has no "+IDENTITY_SCOPE+" scope", 400)
	}
	if !logIdentityToken(ctx, grant, x.Audience, x.Read) {
		Log.Event("identity.rate-limited", "clientId", clientId, "grant", grant.ID, "audience", x.Audience)
		return oauthError("slow_down", "Too many identity tokens; try again in a minute", 429).Set(H{"Retry-After": "60"})
	}
	token := signIdentityToken(signingKey(ctx, false), IdentityClaims{Iss: c.Issuer, Sub: c.Me, Aud: x.Audience, ClientID: clientId}, ctx.Now(), x.Read)
	Log.Event("identity.issued", "clientId", clientId, "grant", grant.ID, "audience", x.Audience, "read", x.Read)
	body := obj{"access_token": token, "issued_token_type": JWT_TOKEN_TYPE, "token_type": "Bearer", "expires_in": IDENTITY_TOKEN_TTL}
	if x.Read {
		body["expires_in"], body["scope"] = READ_TOKEN_TTL, "read"
	}
	return jsonResponse(body, 200, NO_STORE)
}

// jwksEndpoint is GET /pups/jwks.json: the public key, for the servers that check identity tokens. Public, with CORS
// (handle()).
func jwksEndpoint(req *Request, ctx *Ctx) *Response {
	if !ctx.Config.IdentityTokens {
		fail(404, "not_found", "Not found")
	}
	if req.Method != "GET" && req.Method != "HEAD" {
		panic(methodNotAllowed("GET, HEAD, OPTIONS"))
	}
	return newResponse(200, H{"Content-Type": "application/json; charset=utf-8", "Cache-Control": "public, max-age=" + strconv.Itoa(JWKS_MAX_AGE),
		"X-Content-Type-Options": "nosniff"}, jsonEncode(jwkSet(signingKey(ctx, false))))
}

// revoke is POST /oauth/revoke (RFC 7009).
func revoke(req *Request, ctx *Ctx) *Response {
	f := tokenForm(req)
	t := field(f, "token", LimitToken)
	clientId := field(f, "client_id", LimitURL)
	if t == nil || clientId == nil {
		return oauthError("invalid_request", "token and client_id are required", 400)
	}
	revoked := ctx.State.RevokeToken(*t, *clientId)
	var grantRevoked any = false
	if revoked != nil {
		grantRevoked = revoked.ID
	}
	Log.Event("token.revoke", "clientId", *clientId, "token", fp(t), "grantRevoked", grantRevoked)
	if revoked != nil {
		onGrantRevoked(revoked.ClientID, ctx)
	}
	// Unknown tokens get 200 too.
	return newResponse(200, NO_STORE, "")
}
