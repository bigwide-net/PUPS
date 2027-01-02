package pups

import (
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const MAX_PATH_BYTES = 512

// MAX_SCOPES is the most scopes in one request.
const MAX_SCOPES = 20

// IDENTITY_SCOPE lets an app ask for identity tokens (Identity Tokens, identity.go).
const IDENTITY_SCOPE = "identity-tokens"

// PROFILE_LINKS_SCOPE lets an app use the action `set-links` of the host-meta endpoint (PUPS "Profile links").
const PROFILE_LINKS_SCOPE = "profile-links"

func isDeclaredWellKnownFile(path string, c *Config) bool {
	if !strings.HasPrefix(path, "/.well-known/") {
		return false
	}
	for _, e := range c.WellKnown {
		if e.Path == path {
			return true
		}
	}
	return false
}

// MAX_SEGMENT_BYTES: file systems allow at most 255 bytes per name.
const MAX_SEGMENT_BYTES = 255

var (
	// pathLookalikes are the characters whose compatibility form (NFKC) contains . / \ or : (leaders, the ellipsis,
	// small and fullwidth forms, numbers with a full stop, and others).
	pathLookalikes = regexp.MustCompile(`[\x{2024}-\x{2026}\x{2100}-\x{2101}\x{2105}-\x{2106}\x{2488}-\x{249b}\x{2a74}\x{33c2}\x{33c7}\x{33d8}\x{fe13}\x{fe19}\x{fe30}\x{fe52}\x{fe55}\x{fe68}\x{ff0e}-\x{ff0f}\x{ff1a}\x{ff3c}\x{1f100}]`)
	badPercent     = regexp.MustCompile(`%([^0-9A-Fa-f]|.[^0-9A-Fa-f]|.?$)`)
	deviceName     = regexp.MustCompile(`(?i)^(?:con|prn|aux|nul|com[0-9]|lpt[0-9])(?:\.|$)`)
	scopeRe        = regexp.MustCompile(`^(write|read):(/(?:[A-Za-z0-9\-._~/]|%[0-9A-Fa-f]{2})*)$`)
	privateRe      = regexp.MustCompile(`(?i)^(/pups/private/|/appdata/[^/]+/private/[^/])`)
)

// parsePath validates a storage path (PUPS "Paths"). raw is percent-encoded and starts with `/`. Returns the
// decoded, normalized path, or panics 400.
func parsePath(raw string, c *Config) string {
	bad := func(m string) { fail(400, "invalid_path", m) }
	if len(raw) > 3*MAX_PATH_BYTES {
		bad(fmt.Sprintf("The path is longer than %d bytes", MAX_PATH_BYTES))
	}
	if badPercent.MatchString(raw) {
		bad("The path is not valid percent-encoded UTF-8")
	}
	path := rawurldecode(raw)
	if !isUtf8(path) {
		bad("The path is not valid percent-encoded UTF-8")
	}
	if !strings.HasPrefix(path, "/") {
		bad("The path must start with /")
	}
	if len(path) > MAX_PATH_BYTES {
		bad(fmt.Sprintf("The path is longer than %d bytes", MAX_PATH_BYTES))
	}
	if strings.HasSuffix(path, "/") {
		bad("The path ends with /")
	}
	// Bidi controls and other invisible characters too: they can disguise a file name.
	if strings.ContainsAny(path, `\:`) || hasUnsafeChars(path) {
		bad("The path contains a backslash, colon, or a control or invisible character")
	}
	// One form per name (NFC), and no look-alikes of . / \ : (such as U+FF0E) that a file system might normalize.
	if norm.NFC.String(path) != path {
		bad("The path must be in Unicode normalization form C (NFC)")
	}
	if pathLookalikes.MatchString(path) {
		bad("The path contains a character that looks like a dot, slash or colon")
	}
	dot := false
	for _, seg := range strings.Split(path[1:], "/") {
		switch {
		case seg == "":
			bad("The path has an empty segment")
		case seg == "." || seg == "..":
			bad("The path has a dot segment")
		case strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " "):
			bad("A path segment ends with a dot or a space")
		case len(seg) > MAX_SEGMENT_BYTES:
			bad(fmt.Sprintf("A path segment is longer than %d bytes", MAX_SEGMENT_BYTES))
		case deviceName.MatchString(seg):
			bad("A path segment is a reserved device name (such as CON or NUL)")
		}
		dot = dot || seg[0] == '.'
	}
	if dot && !isDeclaredWellKnownFile(path, c) {
		bad("A path segment starts with a dot")
	}
	return path
}

// tryParsePath is parsePath(), but nil instead of a panic.
func tryParsePath(raw string, c *Config) (path *string) {
	if try[*HttpError](func() { p := parsePath(raw, c); path = &p }) != nil {
		return nil
	}
	return path
}

// encodePath percent-encodes a decoded path segment by segment.
func encodePath(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		parts[i] = rawurlencode(p)
	}
	return strings.Join(parts, "/")
}

// appdataPrefix is the app's own directory.
func appdataPrefix(clientHost string) string {
	return "/appdata/" + clientHost + "/"
}

// isPrivate: is a normalized path (or scope prefix) in a private area (PUPS "Private areas"): in /pups/private/,
// or in the private folder of an app's directory? Case-insensitive, because the disk may be:
// /APPDATA/x/Private/a.json must not serve /appdata/x/private/a.json publicly.
func isPrivate(path string) bool {
	return privateRe.MatchString(path)
}

// Scope is a parsed scope: Kind "identify", PROFILE_LINKS_SCOPE, IDENTITY_SCOPE, "write" or "read"; the last two with a Prefix and the
// declared well-known path it is in (nil for the app's own directory).
type Scope struct {
	Kind      string
	Prefix    string
	WellKnown *WellKnown
}

// parseScope parses one scope string for a client (PUPS "Scopes"). Nil if the scope is invalid: only `identify`,
// `profile-links`, `identity-tokens` (Identity Tokens, if the server issues them), the app's own directory, declared well-known paths
// and, for reading, declared paths in /pups/private/ exist.
func parseScope(scope, clientHost string, c *Config) *Scope {
	if scope == "identify" {
		return &Scope{Kind: "identify"}
	}
	if scope == PROFILE_LINKS_SCOPE {
		return &Scope{Kind: PROFILE_LINKS_SCOPE}
	}
	if scope == IDENTITY_SCOPE {
		if c.IdentityTokens {
			return &Scope{Kind: IDENTITY_SCOPE}
		}
		return nil
	}
	m := scopeRe.FindStringSubmatch(scope)
	if m == nil {
		return nil
	}
	kind, prefix := m[1], rawurldecode(m[2])
	if !isUtf8(prefix) {
		return nil
	}
	if kind == "write" && prefix == appdataPrefix(clientHost) {
		return &Scope{Kind: "write", Prefix: prefix}
	}
	// Validate the prefix like a path (a directory prefix without its trailing slash).
	asPath := strings.TrimSuffix(prefix, "/")
	if asPath == "" || tryParsePath(encodePath(asPath), c) == nil {
		return nil
	}
	// A read scope exists only for private paths: public files need none.
	for i, e := range c.WellKnown {
		if covers(e.Path, prefix) && (kind == "write" || strings.HasPrefix(e.Path, PRIVATE_PATH)) {
			return &Scope{Kind: kind, Prefix: prefix, WellKnown: &c.WellKnown[i]}
		}
	}
	return nil
}

// ParsedScopes are parsed scopes in the order of the request.
type ParsedScopes struct {
	Names  []string
	Scopes map[string]*Scope
}

// parseScopes parses a space-separated scope string. Nil if any scope is invalid or none is given.
func parseScopes(scope, clientHost string, c *Config) *ParsedScopes {
	var items []string
	for _, x := range strings.Split(scope, " ") {
		if x != "" {
			items = append(items, x)
		}
	}
	if len(items) > MAX_SCOPES {
		return nil
	}
	out := &ParsedScopes{Scopes: map[string]*Scope{}}
	for _, item := range items {
		parsed := parseScope(item, clientHost, c)
		if parsed == nil {
			return nil
		}
		if _, dup := out.Scopes[item]; !dup {
			out.Names = append(out.Names, item)
		}
		out.Scopes[item] = parsed
	}
	if len(out.Names) == 0 {
		return nil
	}
	return out
}

// covers: does a write scope prefix cover a normalized path?
func covers(prefix, path string) bool {
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return path == prefix
}

// writePrefixes are the write prefixes of a granted scope string. The granted scope was validated when it was
// granted.
func writePrefixes(scope string) []string {
	out := []string{}
	for _, x := range strings.Split(scope, " ") {
		if strings.HasPrefix(x, "write:") {
			out = append(out, rawurldecode(x[6:]))
		}
	}
	return out
}

// readPrefixes are the prefixes that allow reading private files: those of the write scopes and of the read scopes.
func readPrefixes(scope string) []string {
	out := writePrefixes(scope)
	for _, x := range strings.Split(scope, " ") {
		if strings.HasPrefix(x, "read:") {
			out = append(out, rawurldecode(x[5:]))
		}
	}
	return out
}

// needsStepUp: does a scope need step-up confirmation? Everything but `identify` and the app's own directory does,
// `identity-tokens` too.
func needsStepUp(scope *Scope, clientHost string) bool {
	return scope.Kind == IDENTITY_SCOPE || scope.Kind == PROFILE_LINKS_SCOPE || scope.Kind != "identify" && scope.Prefix != appdataPrefix(clientHost)
}

// publicUrl is the public URL of a stored file (PUPS "Public URLs").
func publicUrl(path string, c *Config) string {
	for _, e := range c.WellKnown {
		if e.URL != nil && covers(e.Path, path) {
			return *e.URL + encodePath(path[len(e.Path):])
		}
	}
	return c.PublicBase + encodePath(path[1:])
}

// pathFromPublicUrl maps a public URL back to a normalized storage path, or nil.
func pathFromPublicUrl(url string, c *Config) *string {
	var raw *string
	for _, e := range c.WellKnown {
		if e.URL != nil && (strings.HasSuffix(e.Path, "/") && strings.HasPrefix(url, *e.URL) || url == *e.URL) {
			r := e.Path + url[len(*e.URL):]
			raw = &r
		}
	}
	if raw == nil && strings.HasPrefix(url, c.PublicBase) {
		r := "/" + url[len(c.PublicBase):]
		raw = &r
	}
	if raw == nil || strings.ContainsAny(*raw, "?#") {
		return nil
	}
	return tryParsePath(*raw, c)
}
