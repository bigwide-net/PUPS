package pups

// Restricted feeds: a feed file whose `_access` names the domains that may read it. The restriction covers
// the feed file, its archives and its comment feeds. Every doubt counts as restricted: an unknown level, or an
// `_access` that isn't valid. The feed file decides, for all of them. Archives and comment feeds only say
// `{"level": "restricted"}`, without the domains: that keeps them closed if the feed file is lost, e.g. because it was
// deleted outside PUPS. The servers in TypeScript share the same rules in pups-feeds' access.ts.

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// ACCESS_PROP is the link property that announces a restricted feed in host-meta.json (Site Profiles).
const ACCESS_PROP = "https://bigwide.net/ns/access"

// MAX_DOMAINS: a list has at most this many domains: restricted feeds are for small groups, such as families or
// friends (Restricted Feeds).
const MAX_DOMAINS = 100

var (
	numericEndRe     = regexp.MustCompile(`\.\d+$`)
	archiveFileRe    = regexp.MustCompile(`^feed\.\d{6,}\.json$`)
	countFileRe      = regexp.MustCompile(`^\d+\.json$`)
	identityBearerRe = regexp.MustCompile(`(?i)^Bearer\s+([\w-]+\.[\w-]+\.[\w-]+)$`)
)

// isMemberDomain: whether v is a member's domain as `_access.domains` lists it: a lowercase ASCII host name with at least
// two labels, no IP address.
func isMemberDomain(v any) bool {
	s, ok := v.(string)
	return ok && isHostName(s) && !numericEndRe.MatchString(s)
}

// readersOf are the domains that may read a restricted feed, besides the owner; restricted is false if the feed is
// public.
func readersOf(doc any) (domains []string, restricted bool) {
	v, has := asObj(doc)["_access"]
	if !has {
		return nil, false
	}
	a := asObj(v)
	if a["level"] == "public" {
		return nil, false
	}
	for _, d := range asList(a["domains"]) {
		if isMemberDomain(d) {
			domains = append(domains, d.(string))
		}
	}
	return domains, true
}

// readersOfText is readersOf() a stored feed file. One that names `_access` but isn't valid JSON, e.g. after an edit
// by hand, is restricted too.
func readersOfText(text *string) (domains []string, restricted bool) {
	if text == nil {
		return nil, false
	}
	doc, ok := jsonDecodeString(*text)
	if !ok {
		return nil, strings.Contains(*text, `"_access"`)
	}
	return readersOf(doc)
}

// checkAccess checks the `_access` of a feed file that an app PUT, against the stored one: panics 400 if it isn't
// valid, and 409 if the stored feed is restricted and the new file would open it without saying so.
func checkAccess(body any, kept bool, storedText *string) {
	v, has := asObj(body)["_access"]
	if _, restricted := readersOfText(storedText); restricted && !(has && kept) {
		fail(409, "access_missing", `This feed is restricted. Send its _access and _pups along, or open it with "level": "public" in _access first (Restricted Feeds).`)
	}
	if !has {
		return
	}
	bad := func(message string) { fail(400, "invalid_access", "_access: "+message+" (Restricted Feeds)") }
	a := asObj(v)
	if a == nil {
		bad("must be an object")
	}
	level := str(a["level"])
	if level != "restricted" && level != "public" {
		bad("level must be restricted or public")
	}
	if level == "restricted" && !kept {
		bad(`this server restricts only the feeds it keeps, with "_pups": { "pupsControlled": true }`)
	}
	if v, has := a["autoApprove"]; has {
		if _, ok := v.(bool); !ok {
			bad("autoApprove must be true or false")
		}
	}
	list, has := a["domains"]
	if !has && level == "public" {
		return
	}
	if !isList(list) || len(asList(list)) > MAX_DOMAINS {
		bad(fmt.Sprintf("domains must be an array of at most %d domains", MAX_DOMAINS))
	}
	for _, d := range asList(list) {
		if !isMemberDomain(d) {
			shown := []rune(jsonEncode(d))
			bad(string(shown[:min(len(shown), 100)]) + " is not a domain, such as alice.example.com")
		}
	}
}

// canRestrict: can the server restrict the feed path? Tokens are made for the owner's origin, so its public URL must
// be there.
func canRestrict(path string, c *Config) bool {
	return c.IdentityTokens && strings.HasPrefix(publicUrl(path, c), c.Me)
}

// restrictsFeeds: can the server restrict feeds at all (`restricted_feeds` in the configuration document)?
func restrictsFeeds(c *Config) bool {
	for _, e := range c.WellKnown {
		if contains(e.Rels, FEED_REL) && canRestrict(e.Path, c) {
			return true
		}
	}
	return false
}

// accessOwner is the feed file whose access path has: the feed file itself, or the one of an archive or a comment
// feed; "" if there is none. Upper and lower case are the same here, as they are for the disks of macOS and Windows.
func accessOwner(path string, c *Config) string {
	// NFKC too: some file systems also fold characters such as ſ to s.
	lower := strings.ToLower(norm.NFKC.String(path))
	l := *c
	l.WellKnown = append([]WellKnown{}, c.WellKnown...)
	for i := range l.WellKnown {
		l.WellKnown[i].Path = strings.ToLower(l.WellKnown[i].Path)
	}
	owner := lower
	if !isFeedPath(lower, &l) {
		owner = keptFileOwner(lower, &l)
	}
	if owner != "" {
		for i, e := range l.WellKnown {
			if covers(e.Path, owner) {
				return c.WellKnown[i].Path + owner[len(e.Path):]
			}
		}
	}
	return ""
}

// RestrictedFeed is a restricted feed: its feed file, and the domains that may read it.
type RestrictedFeed struct {
	Path    string
	Domains []string
}

// restrictedFeed is the restricted feed that path belongs to, or nil if everybody may read path. If the feed file is
// missing or broken, an archive or comment feed that says it is restricted is, to all but the owner.
func restrictedFeed(path string, ctx *Ctx) *RestrictedFeed {
	feed := accessOwner(path, ctx.Config)
	if feed == "" {
		return nil
	}
	text := ctx.Files.Read(feed)
	domains, restricted := readersOfText(text)
	if !restricted && path != feed && !saysWhoReads(text) {
		_, restricted = readersOfText(ctx.Files.Read(path))
	}
	if !restricted {
		return nil
	}
	return &RestrictedFeed{feed, domains}
}

// saysWhoReads: whether a stored feed file says who may read the feed: it exists and is a JSON object.
func saysWhoReads(text *string) bool {
	if text == nil {
		return false
	}
	doc, ok := jsonDecodeString(*text)
	return ok && asObj(doc) != nil
}

// checkRemains, before a PUT makes a new feed file at path (stored: what is there, or nil): the archives of a
// restricted feed whose feed file was lost must not become public with it, unless the app says so. Panics 409.
func checkRemains(ctx *Ctx, path string, body any, kept bool, stored *string) {
	if _, has := asObj(body)["_access"]; saysWhoReads(stored) || kept && has {
		return
	}
	if _, restricted := readersOfText(ctx.Files.Read(archivePath(path, 0))); restricted {
		fail(409, "access_missing", "There are archives of a restricted feed at "+path+`. Send _access and _pups along, with "level": "public" to open them (Restricted Feeds).`)
	}
}

// markAccess marks an archive or a comment feed as restricted, or removes the mark. Returns whether it changed.
func markAccess(doc obj, restricted bool) bool {
	old, has := doc["_access"]
	if !restricted {
		delete(doc, "_access")
		return has
	}
	if o := asObj(old); len(o) == 1 && o["level"] == "restricted" {
		return false
	}
	doc["_access"] = obj{"level": "restricted"}
	return true
}

// feedFiles are the archives and comment feeds of a feed file, the newest archive last. The directory of the main feed
// also holds those of the named feeds.
func feedFiles(ctx *Ctx, path string) []string {
	out := []string{}
	var list func(dir string, all bool)
	list = func(dir string, all bool) {
		entries, _ := os.ReadDir(ctx.Files.Abs(dir))
		for _, e := range entries {
			switch name := e.Name(); {
			case all && e.IsDir():
				list(dir+"/"+name, true)
			case all && strings.HasSuffix(name, ".json"), archiveFileRe.MatchString(name):
				out = append(out, dir+"/"+name)
			}
		}
	}
	dir := path[:len(path)-5]
	list(dir+"/comments", true)
	list(dir, false)
	return out
}

// syncAccess lets the marks of a feed's archives and comment feeds follow the feed file, under the storage lock.
func syncAccess(ctx *Ctx, path string, restricted bool) {
	for _, p := range feedFiles(ctx, path) {
		if doc := parseJsonFeed(ctx.Files.Read(p)); doc != nil && markAccess(doc, restricted) {
			ctx.Files.Write(p, jsonPretty(doc))
		}
	}
}

// restrictedUrl is the restricted feed that a URL of this server belongs to, or nil.
func restrictedUrl(url string, ctx *Ctx) *RestrictedFeed {
	if path := ownerStoragePath(url, ctx.Config); path != nil {
		return restrictedFeed(*path, ctx)
	}
	return nil
}

// refusesReader: whether host may not read, and therefore not comment on, target: its feed is restricted and doesn't
// list the host.
func refusesReader(ctx *Ctx, target, host string) bool {
	feed := restrictedUrl(target, ctx)
	return feed != nil && host != ownerHost(ctx.Config) && !contains(feed.Domains, host)
}

// autoApproves: whether the comments of the members on target are published without review: in a restricted feed,
// unless its `_access` says `"autoApprove": false` (Restricted Feeds). refusesReader() decides who is a member.
func autoApproves(ctx *Ctx, target string) bool {
	path := ownerStoragePath(target, ctx.Config)
	if path == nil {
		return false
	}
	feed := restrictedFeed(*path, ctx)
	if feed == nil {
		return false
	}
	doc, _ := jsonDecodeString(derefStr(ctx.Files.Read(feed.Path)))
	a := asObj(asObj(doc)["_access"])
	return a["level"] == "restricted" && (a["autoApprove"] == nil || a["autoApprove"] == true)
}

// authorizeReader: may the request read files of a restricted feed? Decided before anything tells whether the file
// exists: with an identity token of the owner or a listed domain, or an access token that may write the feed
// file. Panics 401, 403 or 429.
func authorizeReader(req *Request, feed *RestrictedFeed, ctx *Ctx) {
	auth := req.HeaderValue("authorization")
	if len(auth) < 6 || !strings.EqualFold(auth[:6], "Bearer") {
		fail(401, "identity_required", "Only the members of this feed can read it. Subscribe with a reader that supports identity tokens.",
			H{"WWW-Authenticate": `Bearer identity="required"`})
	}
	// Our own access tokens have no dots.
	m := identityBearerRe.FindStringSubmatch(auth)
	if m == nil {
		requireScope(authenticate(req, ctx, false), feed.Path, false)
		return
	}
	host := checkIdentityToken(ctx, m[1])
	if host == "" {
		panic(invalidToken("The identity token is invalid or expired"))
	}
	if "https://"+host+"/" != ctx.Config.Me && !contains(feed.Domains, host) {
		Log.Event("access.refused", "feed", feed.Path, "host", host)
		fail(403, "forbidden", host+" is not a member of this feed")
	}
}

// setLinkAccess sets or removes the access of a link to one of the owner's feeds. Returns whether the link changed.
func setLinkAccess(link obj, restricted bool) bool {
	props := asObj(link["properties"])
	value, has := props[ACCESS_PROP]
	if restricted && value == "restricted" || !restricted && !has {
		return false
	}
	if props == nil {
		props = obj{}
		link["properties"] = props
	}
	if restricted {
		props[ACCESS_PROP] = "restricted"
	} else if delete(props, ACCESS_PROP); len(props) == 0 {
		delete(link, "properties")
	}
	return true
}

// announceAccess brings the access of a feed's links in host-meta.json up to date (Restricted Feeds "In
// host-meta.json"), whoever added them, under the storage lock. The links don't protect the feed, so a host-meta.json
// that can't be changed doesn't make the write of the feed fail.
func announceAccess(ctx *Ctx, path string, restricted bool) {
	if e := try[error](func() {
		changeHostMeta(ctx, func(doc obj) bool {
			changed := false
			for _, x := range asList(doc["links"]) {
				l := asObj(x)
				href, ok := l["href"].(string)
				if !ok || linkRel(l) != any(FEED_REL) {
					continue
				}
				if p := pathFromPublicUrl(href, ctx.Config); p != nil && *p == path && setLinkAccess(l, restricted) {
					changed = true
				}
			}
			return changed
		}, false)
	}); e != nil {
		Log.Event("host-meta.access-failed", "path", path, "error", e.Error())
	}
}

// deleteRestrictedFiles, before a restricted feed file is deleted and under the storage lock, deletes its archives,
// its comment feeds, and what the server stored about reactions and shares. Without the feed file, nobody else could
// read them.
func deleteRestrictedFiles(ctx *Ctx, path string) {
	if !isFeedPath(path, ctx.Config) {
		return
	}
	if _, restricted := readersOfText(ctx.Files.Read(path)); !restricted {
		return
	}
	dir := path[:len(path)-5]
	// The directories of the main feed also hold those of the named feeds: only the files directly in them are this
	// feed's.
	for _, p := range feedFiles(ctx, path) {
		ctx.Files.Delete(p)
	}
	for _, d := range []string{REACTIONS_DIR + dir, SHARES_DIR + dir} {
		entries, _ := os.ReadDir(ctx.Files.Abs(d))
		for _, e := range entries {
			if countFileRe.MatchString(e.Name()) {
				ctx.Files.Delete(d + "/" + e.Name())
			}
		}
	}
	ctx.Files.DeleteDir(dir + "/comments/")
}
