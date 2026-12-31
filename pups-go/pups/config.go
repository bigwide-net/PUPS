package pups

import (
	"fmt"
	"regexp"
	"strings"
)

const VERSION = "0.1.0"

// IMPLEMENTATION is the name in the configuration document's `implementation` (PUPS).
const IMPLEMENTATION = "pups-go"
const SPEC_VERSION = "0.1"

// PUPS_REL is the link relation of the configuration document in host-meta.json (placeholder, see PUPS).
const PUPS_REL = "https://bigwide.net/ns/personal-storage"

// IDENTITY_KEYS_REL is the link relation of the JWK Set in host-meta.json (Identity Tokens "Announcing the keys"):
// servers that check an identity token find the keys there. Whoever can write a link with it can sign in as the owner,
// so no app may.
const IDENTITY_KEYS_REL = "https://bigwide.net/ns/identity-keys"

// ISSUER_PROP is the property of that link with the issuer, which a token's `iss` must equal.
const ISSUER_PROP = "https://bigwide.net/ns/issuer"

// PUPS_CLIENT_PROP is the ownership marker property on links that PUPS added for an app.
const PUPS_CLIENT_PROP = "https://bigwide.net/ns/pups#client"
const PUPS_PROP_PREFIX = "https://bigwide.net/ns/pups#"

// PAGES_REL links to the site's Markdown pages (Site Profiles "Pages").
const PAGES_REL = "https://bigwide.net/ns/pages"

// LEGACY_PAGES_REL is the former name of PAGES_REL, accepted from apps, declarations and readers until a later
// version.
const LEGACY_PAGES_REL = "https://bigwide.net/ns/webpup-pages"

// BIGWIDE_NS is the namespace of the bigwide.net properties, the only ones apps may remove from host-meta.json.
const BIGWIDE_NS = "https://bigwide.net/ns/"

// PROFILE_TYPE_PROP is the kind of site (Site Profiles "Profile types"), a top-level property of host-meta.json.
// Without it, readers assume `person`.
const PROFILE_TYPE_PROP = "https://bigwide.net/ns/profile-type"

var PROFILE_TYPES = []string{"person", "publication", "organization", "forum", "app"}

const CONFIG_PATH = "/personal-storage.json"
const HOST_META_PATH = "/.well-known/host-meta.json"
const OAUTH_METADATA_PATH = "/.well-known/oauth-authorization-server"
const MIN_SETUP_SECRET = 16

// INBOX_PATH is the owner's inbox (PUPS Inbox), written by the built-in mention and comment receiver.
const INBOX_PATH = "/pups/private/inbox.json"

// FORBIDDEN_WELL_KNOWN are files under /.well-known/ that may never be declared as well-known paths.
var FORBIDDEN_WELL_KNOWN = []string{
	"host-meta", "host-meta.json", "webfinger", "oauth-authorization-server", "openid-configuration",
	"security.txt", "change-password", "oauth-protected-resource", "did.json", "nodeinfo",
	"apple-app-site-association", "assetlinks.json", "mta-sts.txt", "openpgpkey", "acme-challenge",
	// cPanel's AutoSSL proves domain control here.
	"pki-validation",
}

// WellKnown is a declared well-known path. Path, URL, Rels, Properties and LinkProperties (the properties apps may
// set on their links) are published in the configuration document; SingleRels, URLProperties and Description (the
// consent text) stay on the server.
type WellKnown struct {
	Path           string
	URL            *string
	Rels           []string
	Properties     []string
	LinkProperties []string
	SingleRels     []string
	URLProperties  []string
	Description    *string
}

// Config is the configuration: config.json (see config.example.json), plus what the setup checks detected
// (data/detected.json). All URLs derive from the origin and the base path.
type Config struct {
	// Origin: `https://alice.example`, the owner's domain as an origin.
	Origin string
	// Host of the owner's domain (with port only if it isn't the default one).
	Host string
	// Me: `https://alice.example/`, the owner's identity, returned as `me`.
	Me string
	// Issuer: OAuth issuer. Same-domain mode only, so it is the origin.
	Issuer string
	// BasePath: "" if PUPS is at the domain root, else its folder, e.g. `/pups`.
	BasePath string
	// Base: origin + base path: where the endpoints live.
	Base        string
	StorageBase string
	PublicBase  string
	ConfigURL   string
	DataDir     string
	// SiteDir is the domain's web root, where /pups/homepage installs webpup. Empty in tests that don't set it.
	SiteDir string
	// WebpupOwnerLink: webpup ends the page with a link to the owner pages (/pups/).
	WebpupOwnerLink bool
	SetupSecret     string
	MaxUploadBytes  int64
	MaxStorageBytes int64
	WritesPerMinute int64
	WellKnown       []WellKnown
	// Mentions: receive mentions at /pups/mention and write them into the inbox.
	Mentions bool
	// Comments: receive comments on the owner's feeds (Feed Submissions) at /pups/comments and write them into the
	// inbox.
	Comments bool
	// ProfileType that PUPS sets in host-meta.json (one of PROFILE_TYPES), or "" to set none.
	ProfileType string
	// PostFallback: declare `post_endpoint`: from the configuration, else from the setup checks.
	PostFallback bool
	// PostFallbackDetected: whether post_fallback came from the setup checks rather than the configuration.
	PostFallbackDetected bool
	AllowPrivateClients  bool
	AllowHttp            bool
	ExtraCa              string
	// RpId is the WebAuthn relying party ID: the owner's host without port.
	RpId string
	// IdentityTokens: whether the server issues identity tokens (Identity Tokens, identity.go). Always on; tests turn
	// it off.
	IdentityTokens bool
	// TLSMode is the server's "tls" setting ("acme", "files" or "off"), for the checks of the server page; "" when
	// the handler runs without Serve() (tests).
	TLSMode string
}

var (
	originRe   = regexp.MustCompile(`^(https?)://([a-z0-9.-]+|\[[0-9a-f:]+\])(:\d{1,5})?$`)
	basePathRe = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)
	dotSegRe   = regexp.MustCompile(`/\.\.?(/|$)`)
	wkPathRe   = regexp.MustCompile(`^/(?:[A-Za-z0-9\-._~]+/)*[A-Za-z0-9\-._~]*$`)
)

// ConfigFromMap builds the configuration from the decoded config.json. detected is data/detected.json. Panics with
// an *ArgError on errors.
func ConfigFromMap(c map[string]any, detected map[string]any, detectedBasePath string) *Config {
	x := &Config{}
	x.AllowHttp = c["allow_http"] == true
	origin, _ := c["origin"].(string)
	m := originRe.FindStringSubmatch(origin)
	if m == nil {
		argError("'origin' must be an origin like https://alice.example, lowercase, without path or trailing slash")
	}
	if m[1] != "https" && !x.AllowHttp {
		argError("'origin' must use https (for local tests, set \"allow_http\": true)")
	}
	if m[1] == "https" && m[3] == ":443" || m[1] == "http" && m[3] == ":80" {
		argError("'origin' must not contain the default port")
	}
	// .example is reserved for documentation (RFC 2606): the example configuration was copied without filling it in.
	if strings.HasSuffix(m[2], ".example") {
		argError("'origin' is still the example domain, %s. Set it in config.json to your own domain, e.g. https://yourname.com", origin)
	}
	x.Origin = origin
	x.Host = m[2] + m[3]
	x.RpId = strings.Trim(m[2], "[]")
	x.Me = origin + "/"
	x.Issuer = origin

	bp := detectedBasePath
	if v, ok := c["base_path"]; ok && v != nil {
		s, isStr := v.(string)
		if !isStr {
			argError("'base_path' must be '' or a folder like '/pups', without trailing slash")
		}
		bp = s
	}
	if !basePathRe.MatchString(bp) || dotSegRe.MatchString(bp) {
		argError("'base_path' must be '' or a folder like '/pups', without trailing slash")
	}
	x.BasePath = bp
	x.Base = origin + bp
	x.StorageBase = x.Base + "/"
	x.PublicBase = x.StorageBase
	if pb, _ := c["public_base"].(string); pb != "" {
		x.PublicBase = strings.TrimRight(pb, "/") + "/"
	}
	x.ConfigURL = x.Base + CONFIG_PATH

	dataDir, _ := c["data_dir"].(string)
	if dataDir == "" {
		argError("'data_dir' must be set")
	}
	x.DataDir = strings.TrimRight(dataDir, `/\`)
	if s, _ := c["site_dir"].(string); s != "" {
		x.SiteDir = strings.TrimRight(s, `/\`)
	}
	x.WebpupOwnerLink = cfgBool(c, "webpup_owner_link", true)
	x.SetupSecret, _ = c["setup_secret"].(string)
	x.MaxUploadBytes = cfgInt(c, "max_upload_bytes", 26214400)
	x.MaxStorageBytes = cfgInt(c, "max_storage_bytes", 0)
	x.WritesPerMinute = cfgInt(c, "writes_per_minute", 120)
	x.Mentions = cfgBool(c, "mentions", true)
	x.Comments = cfgBool(c, "comments", true)
	if pt, ok := c["profile_type"]; ok && pt != nil {
		s, _ := pt.(string)
		if !contains(PROFILE_TYPES, s) {
			argError("'profile_type' must be one of '%s', or unset", strings.Join(PROFILE_TYPES, "', '"))
		}
		x.ProfileType = s
	}
	x.WellKnown = parseWellKnown(c["well_known_paths"], origin, bp)
	// The receiver writes the inbox, so readers must be able to ask for it.
	if x.Mentions || x.Comments {
		found := false
		for _, e := range x.WellKnown {
			found = found || e.Path == INBOX_PATH
		}
		if !found {
			x.WellKnown = append(x.WellKnown, parseWellKnown([]any{inboxWellKnown()}, origin, bp)...)
		}
	}
	pf, isBool := c["post_fallback"].(bool)
	x.PostFallbackDetected = !isBool
	x.PostFallback = pf
	if !isBool {
		x.PostFallback = detected["post_fallback"] == true
	}
	x.AllowPrivateClients = c["allow_private_clients"] == true
	if ca, ok := c["extra_ca"]; ok && ca != nil {
		s, _ := ca.(string)
		if !isFile(s) {
			argError("'extra_ca' must be the path of a PEM file")
		}
		x.ExtraCa = s
	}
	x.IdentityTokens = true
	return x
}

func cfgBool(c map[string]any, key string, def bool) bool {
	v, ok := c[key]
	if !ok || v == nil {
		return def
	}
	b, isBool := v.(bool)
	if !isBool {
		argError("'%s' must be true or false", key)
	}
	return b
}

func cfgInt(c map[string]any, key string, def int64) int64 {
	v, ok := c[key]
	if !ok || v == nil {
		return def
	}
	n, isInt := asInt(v)
	if !isInt || n < 0 {
		argError("'%s' must be a number of at least 0", key)
	}
	return n
}

// Path is a path of the server's own endpoints, relative to the domain root (for links in pages).
func (c *Config) Path(p string) string {
	return c.BasePath + p
}

// The only well-known directories under the server's own /pups/: the site's profile images and pages, and the
// private paths that extensions of PUPS define inside /pups/private/.
const IMAGES_PATH = "/pups/images/"
const PAGES_PATH = "/pups/pages/"
const PRIVATE_PATH = "/pups/private/"

// PUBLIC_ONLY_FIELDS are fields that private paths can't have: private files are never linked and have no public URL.
var PUBLIC_ONLY_FIELDS = []string{"url", "rels", "properties", "link_properties", "url_properties", "single_rels"}

// defaultWellKnown is the list of well-known paths (PUPS), served at the domain root. In a folder installation only
// /.well-known/ reaches PUPS at the domain root, so the feeds are left out there, and the profile images and pages
// stay at storage_base.
func defaultWellKnown(origin, basePath string) []any {
	ns := "https://bigwide.net/ns/"
	root := basePath == ""
	var rootURL = func(p string) any {
		if root {
			return origin + p
		}
		return nil
	}
	props := []any{}
	for _, p := range []string{"name", "title", "summary", "theme-color", "language", "profile-type"} {
		props = append(props, ns+p)
	}
	out := []any{
		obj{"path": "/.well-known/following.opml", "url": origin + "/.well-known/following.opml", "description": "the list of people you follow"},
		obj{"path": "/.well-known/about.md", "url": origin + "/.well-known/about.md", "properties": props, "description": "your profile"},
		obj{"path": "/.well-known/contact.vcf", "url": origin + "/.well-known/contact.vcf", "description": "your contact details"},
	}
	if root {
		out = append(out,
			obj{"path": "/feed.json", "url": origin + "/feed.json", "rels": []any{ns + "feed"}, "description": "your feed"},
			obj{"path": "/feed/", "url": origin + "/feed/", "rels": []any{ns + "feed"}, "description": "the files of your feed, and your other feeds"})
	}
	return append(out,
		obj{"path": IMAGES_PATH, "url": rootURL(IMAGES_PATH), "properties": []any{ns + "avatar", ns + "avatar-shape", ns + "banner"},
			"url_properties": []any{ns + "avatar", ns + "banner"}, "description": "your site's profile images"},
		obj{"path": PAGES_PATH, "url": rootURL(PAGES_PATH), "rels": []any{PAGES_REL}, "link_properties": []any{ns + "webpup-hidden", ns + "webpup-homepage"},
			"properties": []any{ns + "webpup-footer"}, "url_properties": []any{ns + "webpup-footer"}, "description": "your site's pages"})
}

// inboxWellKnown is the inbox of PUPS Inbox, a private path: it has nothing but the path.
func inboxWellKnown() obj {
	return obj{"path": INBOX_PATH, "description": "your inbox"}
}

// currentRel is a rel as PUPS stores it: the former name of a relation as its new one.
func currentRel(rel string) string {
	if rel == LEGACY_PAGES_REL {
		return PAGES_REL
	}
	return rel
}

// stringList reads a list of strings from configuration; nil is an empty list.
func stringList(v any, what string) []string {
	if v == nil {
		return []string{}
	}
	switch l := v.(type) {
	case []string:
		return l
	case []any:
		out := []string{}
		for _, x := range l {
			s, ok := x.(string)
			if !ok {
				argError("%s must be a list of strings", what)
			}
			out = append(out, s)
		}
		return out
	}
	argError("%s must be a list of strings", what)
	return nil
}

// relList are declared rels, the former name of a relation counting as its new one.
func relList(v any, what string) []string {
	out := []string{}
	for _, r := range stringList(v, what) {
		if r = currentRel(r); !contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// parseWellKnown validates the declared well-known paths. Panics with an *ArgError on configuration errors.
func parseWellKnown(raw any, origin, basePath string) []WellKnown {
	if raw == nil {
		raw = defaultWellKnown(origin, basePath)
	}
	var list []any
	switch l := raw.(type) {
	case []any:
		list = l
	case []map[string]any:
		for _, e := range l {
			list = append(list, e)
		}
	default:
		argError("'well_known_paths' must be a list")
	}
	out := []WellKnown{}
	for _, item := range list {
		e := asObj(item)
		p, _ := e["path"].(string)
		if e == nil || !wkPathRe.MatchString(p) || p == "/" {
			argError("Invalid well-known path: %s", jsonEncode(e["path"]))
		}
		var segments []string
		for _, s := range strings.Split(p, "/") {
			if s != "" {
				segments = append(segments, s)
			}
		}
		if contains(segments, ".") || contains(segments, "..") {
			argError("Invalid well-known path: %s", p)
		}
		// Compared case-insensitively, as the disk may be case-insensitive.
		first := strings.ToLower(segments[0])
		if first == "appdata" {
			argError("Well-known paths can't be under /appdata/: %s", p)
		}
		// Storage is at the base, next to the server's own endpoints. /pups/images/, /pups/pages/ and paths inside
		// /pups/private/ are free for uploads.
		private := strings.HasPrefix(p, PRIVATE_PATH) && p != PRIVATE_PATH
		if first == "oauth" || first == "pups" && !strings.HasPrefix(p, IMAGES_PATH) && !strings.HasPrefix(p, PAGES_PATH) && !private || p == CONFIG_PATH {
			argError("Well-known paths can't overlap the server's endpoints (/oauth/, /pups/ except %s, %s and paths inside %s, %s): %s", IMAGES_PATH, PAGES_PATH, PRIVATE_PATH, CONFIG_PATH, p)
		}
		if private {
			for _, k := range PUBLIC_ONLY_FIELDS {
				if e[k] != nil {
					argError("Private paths have no %s: %s", strings.Join(PUBLIC_ONLY_FIELDS, ", "), p)
				}
			}
		}
		if segments[0] == ".well-known" {
			if strings.HasSuffix(p, "/") || len(segments) != 2 {
				argError("Only single files may be declared under /.well-known/: %s", p)
			}
			if contains(FORBIDDEN_WELL_KNOWN, segments[1]) {
				argError("Forbidden well-known path: %s", p)
			}
		} else {
			for _, s := range segments {
				if s[0] == '.' {
					argError("Dot segments are only allowed for /.well-known/ files: %s", p)
				}
			}
		}
		var url *string
		if u, ok := e["url"]; ok && u != nil {
			s, isStr := u.(string)
			if !isStr || !strings.HasPrefix(s, origin+"/") || !wkPathRe.MatchString(s[len(origin):]) || strings.HasSuffix(p, "/") != strings.HasSuffix(s, "/") {
				argError("The url of well-known path %s must be on %s and end with / exactly if the path does", p, origin)
			}
			url = &s
		}
		properties := stringList(e["properties"], "properties")
		linkProperties := stringList(e["link_properties"], "link_properties")
		for _, x := range append(append([]string{}, properties...), linkProperties...) {
			if strings.HasPrefix(x, PUPS_PROP_PREFIX) {
				argError("PUPS properties can't be declared: %s", p)
			}
		}
		var description *string
		if d, ok := e["description"].(string); ok && strings.TrimSpace(d) != "" {
			description = sanitizeText(d, 100)
		}
		out = append(out, WellKnown{
			Path: p, URL: url, Rels: relList(e["rels"], "rels"), Properties: properties, LinkProperties: linkProperties,
			SingleRels: relList(e["single_rels"], "single_rels"), URLProperties: stringList(e["url_properties"], "url_properties"),
			Description: description,
		})
	}
	return out
}

// mustConfig is ConfigFromMap() that returns the error instead of panicking.
func mustConfig(c map[string]any, detected map[string]any, basePath string) (cfg *Config, err error) {
	if e := try[*ArgError](func() { cfg = ConfigFromMap(c, detected, basePath) }); e != nil {
		return nil, fmt.Errorf("%s", e.Message)
	}
	return cfg, nil
}
