package pups

// host-meta.json is the domain's index and the source of truth (PUPS "Editing host-meta.json"): PUPS keeps no
// separate registry, never touches the owner's links, and changes the file only under the storage lock, checking that
// it is unchanged before writing. It lives in the storage directory at .well-known/host-meta.json, so the owner can
// edit it.
//
// Documents are handled as decoded JSON (obj, []any), so that `{}` stays `{}` when written back.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const MAX_LINKS = 1000
const MAX_APPDATA_LINKS = 10
const MAX_TITLES = 20

// MAX_HOST_META_BYTES: host-meta.json may be edited by hand; larger files are neither read nor changed.
const MAX_HOST_META_BYTES = 1024 * 1024

// RESERVED_RELS are rels nobody may register through PUPS: discovery and identity relations. The link with
// IDENTITY_KEYS_REL names the keys that sign the owner's identity tokens: an app that could add one could
// sign in as the owner anywhere. The links for moving to another domain could lead the owner's followers away (Site
// Profiles).
var RESERVED_RELS = []string{
	PUPS_REL, IDENTITY_KEYS_REL, BACKUP_REL, FORMER_PROFILE_REL, "http://webfinger.net/rel/profile-page", "http://webfinger.net/rel/avatar", "me", "self", "lrdd",
	"authorization_endpoint", "token_endpoint", "indieauth-metadata", "micropub", "openid", "openid2.provider",
	"http://openid.net/specs/connect/1.0/issuer",
}

// UnexpectedValueError is pups-php's \UnexpectedValueException: a host-meta.json that can't be read.
type UnexpectedValueError struct{ Message string }

func (e *UnexpectedValueError) Error() string { return e.Message }

// gmdateC is gmdate('c'): the current time in ISO 8601.
func gmdateC() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05+00:00")
}

// identityLink is the link to the JWK Set, through which servers that check an identity token find the keys (Identity
// Tokens "Announcing the keys").
func identityLink(c *Config) obj {
	return obj{"rel": IDENTITY_KEYS_REL, "type": "application/jwk-set+json", "href": c.Base + JWKS_PATH, "properties": obj{ISSUER_PROP: c.Issuer}}
}

// defaultHostMeta is the generated host-meta.json: the profile type, the PUPS link, the link to the keys of the
// identity tokens, and the mention link of the built-in receiver (Mentions).
func defaultHostMeta(c *Config) obj {
	links := []any{obj{"rel": PUPS_REL, "type": "application/json", "href": c.ConfigURL}}
	if c.IdentityTokens {
		links = append(links, identityLink(c))
	}
	if c.Mentions {
		links = append(links, mentionLink(c))
	}
	doc := obj{"links": links}
	props := obj{}
	if c.ProfileType != "" {
		props[PROFILE_TYPE_PROP] = c.ProfileType
	}
	if homepageKind(c) == "webpup" {
		props[POST_URL_TEMPLATE_PROP] = webpupPostUrlTemplate(c)
	}
	if len(props) > 0 {
		doc["properties"] = props
	}
	return doc
}

// ensureIdentityLink adds the link to the keys of the identity tokens to a stored host-meta.json, once. A link with
// this rel that is there already stays, also one to another issuer, and if the owner removes the link later, it
// stays removed. Without a stored file, the generated one contains it (defaultHostMeta()).
func ensureIdentityLink(ctx *Ctx) {
	c := ctx.Config
	marker := c.DataDir + "/identity-link.json"
	if !c.IdentityTokens || isFile(marker) {
		return
	}
	if e := try[error](func() {
		modifyHostMeta(ctx, func(doc obj) bool {
			for _, l := range asList(doc["links"]) {
				if asObj(l) != nil && asObj(l)["rel"] == IDENTITY_KEYS_REL {
					return false
				}
			}
			doc["links"] = append(asList(doc["links"]), identityLink(c))
			return true
		}, false)
		writeAtomic(marker, jsonEncode(obj{"href": c.Base + JWKS_PATH, "at": gmdateC()}), 0o644)
	}); e != nil {
		Log.Event("host-meta.identity-link-failed", "error", e.Error())
	}
}

// ensureProfileType sets the configured profile type in a stored host-meta.json, once per value of 'profile_type':
// if the owner changes it later, that stays until the setting changes. Without a stored file, the generated one
// contains it (defaultHostMeta()).
func ensureProfileType(ctx *Ctx) {
	c := ctx.Config
	marker := c.DataDir + "/profile-type.json"
	if c.ProfileType == "" {
		return
	}
	if m, _ := jsonDecodeString(readFileOr(marker, "")); asObj(m)["type"] == c.ProfileType {
		return
	}
	if e := try[error](func() {
		modifyHostMeta(ctx, func(doc obj) bool {
			props := asObj(doc["properties"])
			if props == nil {
				props = obj{}
				doc["properties"] = props
			}
			if props[PROFILE_TYPE_PROP] == c.ProfileType {
				return false
			}
			props[PROFILE_TYPE_PROP] = c.ProfileType
			return true
		}, false)
		writeAtomic(marker, jsonEncode(obj{"type": c.ProfileType, "at": gmdateC()}), 0o644)
	}); e != nil {
		Log.Event("host-meta.profile-type-failed", "error", e.Error())
	}
}

// ensurePagesRel gives the links of a stored host-meta.json with the former rel of the pages the new one, in their
// places, once.
func ensurePagesRel(ctx *Ctx) {
	marker := ctx.Config.DataDir + "/pages-rel.json"
	if isFile(marker) {
		return
	}
	if e := try[error](func() {
		modifyHostMeta(ctx, func(doc obj) bool {
			changed := false
			for _, l := range asList(doc["links"]) {
				if o := asObj(l); o != nil && o["rel"] == LEGACY_PAGES_REL {
					o["rel"] = PAGES_REL
					changed = true
				}
			}
			return changed
		}, false)
		writeAtomic(marker, jsonEncode(obj{"rel": PAGES_REL, "at": gmdateC()}), 0o644)
	}); e != nil {
		Log.Event("host-meta.pages-rel-failed", "error", e.Error())
	}
}

// linkRel is a link's rel, the former name of a relation as its new one (links not yet changed by
// ensurePagesRel()); nil if l is no object or has no rel.
func linkRel(l any) any {
	o := asObj(l)
	if o == nil {
		return nil
	}
	if s, ok := o["rel"].(string); ok {
		return currentRel(s)
	}
	return o["rel"]
}

// ReadHostMetaResult is the stored host-meta.json.
type ReadHostMetaResult struct {
	Text string
	ETag string
}

// readHostMeta is the stored host-meta.json, or nil. Panics 409 if it is too large.
func readHostMeta(ctx *Ctx) *ReadHostMetaResult {
	info := ctx.Files.Stat(HOST_META_PATH)
	if info == nil {
		return nil
	}
	if info.Size > MAX_HOST_META_BYTES {
		fail(409, "invalid_host_meta", fmt.Sprintf("host-meta.json is larger than %d bytes", MAX_HOST_META_BYTES))
	}
	return &ReadHostMetaResult{Text: readFileOr(info.Abs, ""), ETag: info.ETag}
}

// parseHostMeta parses host-meta.json. Panics with an UnexpectedValueError.
func parseHostMeta(text string) obj {
	bad := func(m string) { panic(&UnexpectedValueError{m}) }
	v, ok := jsonDecodeDepth([]byte(text), 64)
	if !ok {
		bad("host-meta.json is not valid JSON (Syntax error)")
	}
	doc := asObj(v)
	if doc == nil {
		bad("host-meta.json is not a JSON object")
	}
	if doc["links"] != nil && !isList(doc["links"]) {
		bad("links in host-meta.json is not an array")
	}
	if doc["properties"] != nil && asObj(doc["properties"]) == nil {
		bad("properties in host-meta.json is not an object")
	}
	return doc
}

// CurrentHostMetaResult is the current document for display; Error is why the stored one can't be read ("" if it
// can).
type CurrentHostMetaResult struct {
	Doc    obj
	Stored bool
	Error  string
}

// currentHostMeta is the current document for display.
func currentHostMeta(ctx *Ctx) (out CurrentHostMetaResult) {
	defer func() {
		if r := recover(); r != nil {
			switch e := r.(type) {
			case *HttpError:
				out = CurrentHostMetaResult{Doc: obj{}, Stored: true, Error: e.Message}
			case *UnexpectedValueError:
				out = CurrentHostMetaResult{Doc: obj{}, Stored: true, Error: e.Message}
			default:
				panic(r)
			}
		}
	}()
	stored := readHostMeta(ctx)
	if stored == nil {
		return CurrentHostMetaResult{Doc: defaultHostMeta(ctx.Config)}
	}
	return CurrentHostMetaResult{Doc: parseHostMeta(stored.Text), Stored: true}
}

// modifyHostMeta is read-modify-write under the storage lock. fn changes the document and returns whether it changed.
// Just before writing, the file is checked once more, in case the owner edited it in between (an editor doesn't take
// our lock). Without a stored file, createIfMissing starts from the generated one; else nothing happens.
func modifyHostMeta(ctx *Ctx, fn func(doc obj) bool, createIfMissing bool) {
	ctx.Files.Locked(func() { changeHostMeta(ctx, fn, createIfMissing) })
}

// changeHostMeta is modifyHostMeta() for callers that hold the storage lock.
func changeHostMeta(ctx *Ctx, fn func(doc obj) bool, createIfMissing bool) {
	for attempt := 0; attempt < 5; attempt++ {
		stored := readHostMeta(ctx)
		if stored == nil && !createIfMissing {
			return
		}
		var doc obj
		if stored == nil {
			doc = defaultHostMeta(ctx.Config)
		} else if e := try[*UnexpectedValueError](func() { doc = parseHostMeta(stored.Text) }); e != nil {
			fail(409, "invalid_host_meta", "host-meta.json can't be changed: "+e.Message)
		}
		if !fn(doc) {
			return
		}
		var etag, before string
		if info := ctx.Files.Stat(HOST_META_PATH); info != nil {
			etag = info.ETag
		}
		if stored != nil {
			before = stored.ETag
		}
		if etag != before {
			continue
		}
		ctx.Files.Write(HOST_META_PATH, jsonPretty(doc))
		Log.Event("host-meta.written", "links", len(asList(doc["links"])), "properties", len(asObj(doc["properties"])))
		return
	}
	fail(409, "conflict", "host-meta.json changed concurrently; try again")
}

// linkOwner is the app that added a link (its ownership marker), or "".
func linkOwner(l any) string {
	return str(asObj(asObj(l)["properties"])[PUPS_CLIENT_PROP])
}

var (
	hrefRe     = regexp.MustCompile(`(?is)^(https?)://([^/?#@]+)(/[^?#]*)?(\?[^#]*)?(#.*)?$`)
	hrefHostRe = regexp.MustCompile(`^([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(?::(\d{1,5}))?$`)
	relHostRe  = regexp.MustCompile(`^https?://([a-z0-9.-]+)(?:[/?#]|$)`)
	titleTagRe = regexp.MustCompile(`^(default|[A-Za-z]{1,8}(-[A-Za-z0-9]{1,8})*)$`)
	mediaRe    = regexp.MustCompile(`^[\w.+-]+/[\w.+-]+$`)
)

// urlKeep reports whether a byte stays as it is in a canonical URL part: URL_CHARS, and the extra characters.
func urlKeep(b byte, extra string) bool {
	return 'A' <= b && b <= 'Z' || 'a' <= b && b <= 'z' || '0' <= b && b <= '9' || strings.IndexByte(`-._~!$&'()*+,;=:@/`+extra, b) >= 0
}

// canonicalEncode percent-encodes the bytes outside URL_CHARS and extra, and a % that starts no escape.
func canonicalEncode(s, extra string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]), c != '%' && urlKeep(c, extra):
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// canonicalHref is an http(s) URL in canonical form, as stored in host-meta.json: lowercase scheme and host, no
// default port, characters outside the URL syntax percent-encoded. Panics 400.
func canonicalHref(href any) string {
	bad := func() {
		fail(400, "invalid_request", "href must be an http(s) URL without control or invisible characters")
	}
	s, isStr := href.(string)
	if !isStr || len(s) > LimitURL || hasUnsafeChars(s) || strings.Contains(s, `\`) {
		bad()
	}
	m := hrefRe.FindStringSubmatch(s)
	if m == nil {
		bad()
	}
	scheme := strings.ToLower(m[1])
	hm := hrefHostRe.FindStringSubmatch(m[2])
	if hm == nil {
		bad()
	}
	host, port := strings.ToLower(hm[1]), hm[2]
	if port == "" || scheme == "https" && port == "443" || scheme == "http" && port == "80" {
		port = ""
	} else {
		n, _ := strconv.Atoi(port)
		port = ":" + strconv.Itoa(n)
	}
	path := m[3]
	if path == "" {
		path = "/"
	}
	if dotSegmentRe.MatchString(path) {
		bad()
	}
	out := scheme + "://" + host + port + canonicalEncode(path, "")
	if m[4] != "" {
		out += "?" + canonicalEncode(m[4][1:], "?")
	}
	if m[5] != "" {
		out += "#" + canonicalEncode(m[5][1:], "?#")
	}
	return out
}

func relOnClientHost(rel, clientHost string) bool {
	m := relHostRe.FindStringSubmatch(rel)
	if m == nil {
		return false
	}
	h := m[1]
	return h == clientHost || h == "www."+clientHost || strings.HasPrefix(clientHost, "www.") && h == clientHost[4:]
}

// ownFile maps an href to a path inside the grant's write scope, never a private one, or panics 403.
func ownFile(href any, grant Grant, c *Config) string {
	s, isStr := href.(string)
	if !isStr || len(s) > LimitURL {
		fail(400, "invalid_request", "href must be a URL")
	}
	path := pathFromPublicUrl(s, c)
	if path == nil {
		fail(403, "insufficient_scope", "href must be the public URL of a file on this server")
	}
	if isPrivate(*path) {
		fail(403, "forbidden", "Private files can't be linked: they have no public URL")
	}
	requireScope(grant, *path, false)
	return *path
}

// isEmptyList: an empty JSON array, which pups-php's decoding can't tell from an empty object.
func isEmptyList(v any) bool {
	l, ok := v.([]any)
	return ok && len(l) == 0
}

// linkTitles are the `titles` of a request (RFC 7033: a language tag or "default" → a title), or nil.
func linkTitles(titles any) obj {
	if titles == nil || isEmptyList(titles) {
		return nil
	}
	t := asObj(titles)
	bad := fmt.Sprintf(`titles must map at most %d language tags or "default" to titles of at most 255 characters`, MAX_TITLES)
	if t == nil || len(t) > MAX_TITLES {
		fail(400, "invalid_request", bad)
	}
	for k, v := range t {
		s, isStr := v.(string)
		if !titleTagRe.MatchString(k) || !isStr || s == "" || !isSingleLine(s, 255) {
			fail(400, "invalid_request", bad)
		}
	}
	if len(t) == 0 {
		return nil
	}
	return t
}

// linkProperties are the `properties` of a request: only the declared link properties of the well-known path.
func linkProperties(props any, allowed []string) obj {
	if props == nil || isEmptyList(props) {
		return obj{}
	}
	p := asObj(props)
	if p == nil {
		fail(400, "invalid_request", "properties must be an object")
	}
	for k, v := range p {
		// The access of a feed is the server's to announce (Restricted Feeds), and what it replaces the owner's (Site
		// Profiles).
		if !contains(allowed, k) || k == ACCESS_PROP || k == REPLACES_PROP {
			fail(403, "property_not_allowed", "The link property "+visible(k[:min(len(k), 512)])+" is not allowed for this link")
		}
		if s, isStr := v.(string); !isStr || s == "" || len(s) > 2048 || hasUnsafeChars(s) {
			fail(400, "invalid_request", "Link property values must be non-empty strings of at most 2048 characters without control or invisible characters")
		}
	}
	return p
}

// newLink is the link `add` writes: rel, href, type, titles, and the link properties with the ownership marker. typ
// and titles are left out if nil.
func newLink(rel, href string, typ *string, titles obj, props obj, clientId string) obj {
	properties := obj{}
	for k, v := range props {
		properties[k] = v
	}
	properties[PUPS_CLIENT_PROP] = clientId
	l := obj{"rel": rel, "href": href, "properties": properties}
	if typ != nil {
		l["type"] = *typ
	}
	if titles != nil {
		l["titles"] = titles
	}
	return l
}

// validRel: a rel of a request: a non-empty string of at most 512 bytes without unsafe characters.
func validRel(rel any) bool {
	s, isStr := rel.(string)
	return isStr && s != "" && len(s) <= 512 && !hasUnsafeChars(s)
}

// restricted: the link is to a restricted feed, and gets the property that says so (Restricted Feeds).
func addLink(doc obj, body obj, grant Grant, c *Config, restricted bool) bool {
	rel := body["rel"]
	typ := body["type"]
	href := canonicalHref(body["href"])
	ts, typIsStr := typ.(string)
	if typ != nil && (!typIsStr || len(ts) > 255) {
		fail(400, "invalid_request", "type must be a media type of at most 255 characters")
	}
	if !validRel(rel) {
		fail(400, "invalid_request", "rel is required")
	}
	if typ != nil && !mediaRe.MatchString(ts) {
		fail(400, "invalid_request", "type must be a media type")
	}
	r := rel.(string)
	if contains(RESERVED_RELS, r) {
		fail(403, "rel_not_allowed", "This link relation is reserved")
	}
	path := ownFile(href, grant, c)
	links := asList(doc["links"])
	if links == nil {
		links = []any{}
	}
	prefix := appdataPrefix(grant.ClientHost)
	appdata := covers(prefix, path)
	var entry *WellKnown
	if appdata {
		if !relOnClientHost(r, grant.ClientHost) {
			fail(403, "rel_not_allowed", "Links to the app's own data must use a URI rel on "+grant.ClientHost)
		}
	} else {
		for i, e := range c.WellKnown {
			if covers(e.Path, path) {
				entry = &c.WellKnown[i]
			}
		}
		if entry == nil || !contains(entry.Rels, r) {
			fail(403, "rel_not_allowed", "This rel is not allowed for this well-known path")
		}
		if contains(entry.SingleRels, r) {
			for _, l := range links {
				if linkRel(l) == any(r) && asObj(l)["href"] != any(href) {
					fail(409, "conflict", "This rel allows only one link, and one exists already")
				}
			}
		}
	}
	titles := linkTitles(body["titles"])
	var allowed []string
	if entry != nil {
		allowed = entry.LinkProperties
	}
	props := linkProperties(body["properties"], allowed)
	if restricted {
		props = copyObj(props)
		props[ACCESS_PROP] = "restricted"
	}
	var typPtr *string
	if typ != nil {
		typPtr = &ts
	}
	for i, l := range links {
		if linkRel(l) == any(r) && asObj(l)["href"] == any(href) {
			// The app's own link takes the request's type, titles and properties, but keeps what the owner says that it
			// replaces; anyone else's stays.
			if linkOwner(l) != grant.ClientID {
				if body["titles"] != nil || body["properties"] != nil {
					fail(409, "conflict", "This link exists already and belongs to the owner or another app; it can't be changed")
				}
				return false
			}
			changed := newLink(r, href, typPtr, titles, props, grant.ClientID)
			if v, ok := asObj(asObj(l)["properties"])[REPLACES_PROP]; ok {
				asObj(changed["properties"])[REPLACES_PROP] = v
			}
			for k, v := range asObj(l) {
				if !contains([]string{"rel", "href", "type", "titles", "properties"}, k) {
					changed[k] = v
				}
			}
			if jsonEncode(changed) == jsonEncode(l) {
				return false
			}
			links[i] = changed
			doc["links"] = links
			return true
		}
	}
	if len(links) >= MAX_LINKS {
		fail(413, "limit_reached", fmt.Sprintf("host-meta.json has %d links already", MAX_LINKS))
	}
	if appdata {
		n := 0
		for _, l := range links {
			if h, isStr := asObj(l)["href"].(string); isStr && linkOwner(l) == grant.ClientID {
				if p := pathFromPublicUrl(h, c); p != nil && covers(prefix, *p) {
					n++
				}
			}
		}
		if n >= MAX_APPDATA_LINKS {
			fail(413, "limit_reached", fmt.Sprintf("At most %d links to an app's own data", MAX_APPDATA_LINKS))
		}
	}
	doc["links"] = append(links, newLink(r, href, typPtr, titles, props, grant.ClientID))
	return true
}

// orderLinks puts the links of one rel into the order of `hrefs`, in the positions they occupy. `hrefs` must name
// every link of the rel exactly once, the owner's and other apps' included.
func orderLinks(doc obj, body obj, grant Grant, c *Config) bool {
	rel := body["rel"]
	hrefs, isList := body["hrefs"].([]any)
	if !validRel(rel) {
		fail(400, "invalid_request", "rel is required")
	}
	if !isList || len(hrefs) > MAX_LINKS {
		fail(400, "invalid_request", "hrefs must be an array of URLs")
	}
	r := rel.(string)
	// Also if a well-known path declares it: the first link to the identity keys is the one that counts (Identity
	// Tokens).
	if contains(RESERVED_RELS, r) {
		fail(403, "rel_not_allowed", "This link relation is reserved")
	}
	prefixes := writePrefixes(grant.Scope)
	allowed := relOnClientHost(r, grant.ClientHost) && contains(prefixes, appdataPrefix(grant.ClientHost))
	for _, e := range c.WellKnown {
		allowed = allowed || contains(e.Rels, r) && contains(prefixes, e.Path)
	}
	if !allowed {
		fail(403, "rel_not_allowed", "The granted scopes allow no links of this rel")
	}
	wanted := make([]string, len(hrefs))
	for i, h := range hrefs {
		wanted[i] = canonicalHref(h)
	}
	links := asList(doc["links"])
	var slots []int
	var current []any
	for i, l := range links {
		if linkRel(l) == any(r) {
			slots = append(slots, i)
			current = append(current, asObj(l)["href"])
		}
	}
	conflict := len(wanted) != len(current)
	seen := map[string]bool{}
	sources := make([]int, len(wanted))
	for n, h := range wanted {
		conflict = conflict || seen[h]
		seen[h] = true
		sources[n] = -1
		for k, x := range current {
			if x == any(h) {
				sources[n] = k
				break
			}
		}
		conflict = conflict || sources[n] < 0
	}
	if conflict {
		fail(409, "conflict", "hrefs must list every link of this rel exactly once; reread host-meta.json")
	}
	ordered := make([]any, len(slots))
	for n, k := range sources {
		ordered[n] = links[slots[k]]
	}
	changed := false
	out := append([]any{}, links...)
	for n, i := range slots {
		if slots[sources[n]] != i {
			out[i] = ordered[n]
			changed = true
		}
	}
	if changed {
		doc["links"] = out
	}
	return changed
}

func removeLink(doc obj, body obj, grant Grant) bool {
	rel, isStr := body["rel"].(string)
	if !isStr || len(rel) > 512 {
		fail(400, "invalid_request", "rel and href are required")
	}
	href := canonicalHref(body["href"])
	links := asList(doc["links"])
	if doc["links"] == nil {
		return false
	}
	kept := []any{}
	for _, l := range links {
		if !(linkRel(l) == any(rel) && asObj(l)["href"] == any(href) && linkOwner(l) == grant.ClientID) {
			kept = append(kept, l)
		}
	}
	doc["links"] = kept
	return len(kept) != len(links)
}

// The named links of the profile (Site Profiles "Links"): the only links apps may point to other sites.
const WEB_LINK_REL = "https://bigwide.net/ns/web-link"
const PROFILE_LINK_REL = "https://bigwide.net/ns/profile-link"

// MAX_PROFILE_LINKS: at most this many named links of the profile.
const MAX_PROFILE_LINKS = 50

var profileHrefRe = regexp.MustCompile(`^https://([a-z0-9-]+\.)+[a-z][a-z0-9-]*/$`)

func isProfileLink(l any) bool {
	rel := asObj(l)["rel"]
	return rel == any(WEB_LINK_REL) || rel == any(PROFILE_LINK_REL)
}

// setProfileLinks replaces the named links of the profile (PUPS "Profile links"), web links and profile links in one
// list, whoever added them. The only links that may lead to other sites: no other rel is accepted, and no other link
// touched. `previous` are the hrefs the app has read; if they are others by now, nothing changes. A link that stays
// keeps its other members.
func setProfileLinks(doc obj, body obj, grant Grant) bool {
	if !contains(strings.Split(grant.Scope, " "), PROFILE_LINKS_SCOPE) {
		fail(403, "insufficient_scope", "The grant has no "+PROFILE_LINKS_SCOPE+" scope")
	}
	wanted, isList := body["links"].([]any)
	previous, prevIsList := body["previous"].([]any)
	if !isList || !prevIsList {
		fail(400, "invalid_request", "links and previous must be arrays")
	}
	if len(wanted) > MAX_PROFILE_LINKS {
		fail(413, "limit_reached", fmt.Sprintf("At most %d links", MAX_PROFILE_LINKS))
	}
	links := asList(doc["links"])
	current, others := []any{}, []any{}
	at := -1
	for _, l := range links {
		if !isProfileLink(l) {
			others = append(others, l)
			continue
		}
		if at < 0 {
			at = len(others)
		}
		current = append(current, l)
	}
	next := []any{}
	seen := map[string]bool{}
	for _, x := range wanted {
		w := asObj(x)
		if w == nil {
			fail(400, "invalid_request", "links must be an array of objects")
		}
		if !isProfileLink(w) {
			fail(403, "rel_not_allowed", "set-links takes only the rels "+WEB_LINK_REL+" and "+PROFILE_LINK_REL)
		}
		for k := range w {
			if k != "rel" && k != "href" && k != "titles" {
				fail(400, "invalid_request", "A link may only have rel, href and titles")
			}
		}
		// Refuses a user name and password too.
		href := canonicalHref(w["href"])
		if w["rel"] == any(PROFILE_LINK_REL) && !profileHrefRe.MatchString(href) {
			fail(400, "invalid_request", "The href of a profile link must be https://<domain>/")
		}
		key := str(w["rel"]) + " " + href
		if seen[key] {
			fail(400, "invalid_request", "Each link may be listed only once")
		}
		seen[key] = true
		link := obj{}
		for _, l := range current {
			if o := asObj(l); o["rel"] == w["rel"] && (o["href"] == w["href"] || o["href"] == any(href)) {
				link = copyObj(o)
				break
			}
		}
		link["rel"], link["href"] = w["rel"], href
		delete(link, "titles")
		if titles := linkTitles(w["titles"]); titles != nil {
			link["titles"] = titles
		}
		next = append(next, link)
	}
	hrefs := []any{}
	for _, l := range current {
		hrefs = append(hrefs, asObj(l)["href"])
	}
	if jsonEncode(previous) != jsonEncode(hrefs) {
		fail(409, "conflict", "previous must list the hrefs of the current links in their order; reread host-meta.json")
	}
	if jsonEncode(next) == jsonEncode(current) {
		return false
	}
	if len(others)+len(next) > MAX_LINKS {
		fail(413, "limit_reached", fmt.Sprintf("host-meta.json has %d links already", MAX_LINKS))
	}
	// At the place of the first one, so that all others keep their order.
	if at < 0 {
		at = len(others)
	}
	doc["links"] = append(append(append([]any{}, others[:at]...), next...), others[at:]...)
	return true
}

// propertyEntries are the granted well-known paths that declare the `property` of a request; without one, the request
// is refused.
func propertyEntries(body obj, grant Grant, c *Config) (string, []WellKnown) {
	property, isStr := body["property"].(string)
	if !isStr || property == "" || len(property) > 512 || hasUnsafeChars(property) {
		fail(400, "invalid_request", "property must be a URI of at most 512 characters")
	}
	if strings.HasPrefix(property, PUPS_PROP_PREFIX) {
		fail(403, "property_not_allowed", "PUPS's own properties can't be changed")
	}
	if property == REDIRECT_PROFILE_PROP {
		fail(403, "property_not_allowed", "Only the owner can move the profile to another domain")
	}
	prefixes := writePrefixes(grant.Scope)
	var entries []WellKnown
	for _, e := range c.WellKnown {
		if contains(e.Properties, property) && contains(prefixes, e.Path) {
			entries = append(entries, e)
		}
	}
	if len(entries) == 0 {
		fail(403, "property_not_allowed", "This property is not allowed for the granted scopes")
	}
	return property, entries
}

// removeProperty removes a property the app may also set, whoever set it, but only one of bigwide.net: those of other
// vocabularies are the owner's to remove, even if the configuration declares them.
func removeProperty(doc obj, body obj, grant Grant, c *Config) bool {
	property, _ := propertyEntries(body, grant, c)
	if !strings.HasPrefix(property, BIGWIDE_NS) {
		fail(403, "property_not_allowed", "Apps can only remove properties of "+BIGWIDE_NS)
	}
	props := asObj(doc["properties"])
	if _, exists := props[property]; !exists {
		return false
	}
	delete(props, property)
	if len(props) == 0 {
		delete(doc, "properties")
	}
	return true
}

func setProperty(doc obj, body obj, grant Grant, c *Config) bool {
	property, entries := propertyEntries(body, grant, c)
	value := body["value"]
	v, valueIsStr := value.(string)
	if !valueIsStr || v == "" || len(v) > 2048 || hasUnsafeChars(v) {
		fail(400, "invalid_request", "value must be a non-empty string of at most 2048 characters without control or invisible characters")
	}
	for _, e := range entries {
		if contains(e.URLProperties, property) {
			ownFile(v, grant, c)
			break
		}
	}
	props := asObj(doc["properties"])
	if props == nil {
		props = obj{}
		doc["properties"] = props
	}
	if props[property] == any(v) {
		return false
	}
	props[property] = v
	return true
}

// onGrantRevoked: after a grant was revoked and the app has no other grant, its links to its own data are removed.
// Its well-known links stay (the files stay too) and become the owner's. Properties are never removed.
func onGrantRevoked(clientId string, ctx *Ctx) {
	if ctx.State.ClientHasGrant(clientId) {
		return
	}
	if e := try[error](func() {
		modifyHostMeta(ctx, func(doc obj) bool {
			changed := false
			kept := []any{}
			for _, l := range asList(doc["links"]) {
				if linkOwner(l) != clientId {
					kept = append(kept, l)
					continue
				}
				changed = true
				o := asObj(l)
				if h, isStr := o["href"].(string); isStr {
					if p := pathFromPublicUrl(h, ctx.Config); p != nil && strings.HasPrefix(*p, "/appdata/") {
						continue
					}
				}
				props := asObj(o["properties"])
				delete(props, PUPS_CLIENT_PROP)
				if len(props) == 0 {
					delete(o, "properties")
				}
				kept = append(kept, l)
			}
			doc["links"] = kept
			return changed
		}, false)
	}); e != nil {
		// An invalid host-meta.json must not make revocation fail.
		Log.Event("host-meta.cleanup-failed", "clientId", clientId, "error", e.Error())
	}
}

// hostMetaEndpoint is POST <host_meta_endpoint>: apps add, change, remove and order links and set and remove properties in
// host-meta.json.
func hostMetaEndpoint(req *Request, ctx *Ctx) *Response {
	if req.Method != "POST" {
		panic(methodNotAllowed("POST, OPTIONS"))
	}
	grant := authenticate(req, ctx, false)
	raw, ok := req.ReadBody(LimitJSONBytes)
	if !ok {
		fail(413, "too_large", fmt.Sprintf("The request body is larger than %d bytes", LimitJSONBytes))
	}
	v, _ := jsonDecodeDepth(raw, 16)
	body := asObj(v)
	if body == nil {
		if !isEmptyList(v) {
			fail(400, "invalid_request", "The body must be a JSON object")
		}
		body = obj{}
	}
	Log.Event("host-meta.request", "client", grant.ClientID, "grant", grant.ID, "body", body)
	if s, isStr := body["rel"].(string); isStr {
		body["rel"] = currentRel(s)
	}
	action, _ := body["action"].(string)
	if len(action) > LimitShort {
		action = ""
	}
	switch action {
	case "add":
		var path *string
		if body["rel"] == FEED_REL {
			path = pathFromPublicUrl(str(body["href"]), ctx.Config)
		}
		modifyHostMeta(ctx, func(doc obj) bool {
			return addLink(doc, body, grant, ctx.Config, path != nil && restrictedFeed(*path, ctx) != nil)
		}, true)
		return jsonResponse(obj{"ok": true}, 201)
	case "remove":
		modifyHostMeta(ctx, func(doc obj) bool { return removeLink(doc, body, grant) }, false)
		return newResponse(204, nil, "")
	case "set-property":
		modifyHostMeta(ctx, func(doc obj) bool { return setProperty(doc, body, grant, ctx.Config) }, true)
		return jsonResponse(obj{"ok": true}, 201)
	case "remove-property":
		modifyHostMeta(ctx, func(doc obj) bool { return removeProperty(doc, body, grant, ctx.Config) }, true)
		return newResponse(204, nil, "")
	case "order":
		modifyHostMeta(ctx, func(doc obj) bool { return orderLinks(doc, body, grant, ctx.Config) }, true)
		return newResponse(204, nil, "")
	case "set-links":
		modifyHostMeta(ctx, func(doc obj) bool { return setProfileLinks(doc, body, grant) }, true)
		return newResponse(204, nil, "")
	}
	fail(400, "invalid_request", "action must be add, remove, set-property, remove-property, order or set-links")
	return nil
}
