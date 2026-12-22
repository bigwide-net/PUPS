package pups

// Sanitizing of untrusted values (client metadata documents, scopes, paths, host-meta.json), following Downread's
// sanitizer: control characters, invisible characters and the specials block are never shown as they are. Encoding
// for HTML is separate (h() in html.go) and applies on top of this to every value written into a page. Values from
// requests may be invalid UTF-8; every function here treats that as unsafe.

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// unsafeChars are C0 and C1 control characters, invisible characters (Arabic letter mark, zero-width space,
// direction marks, bidi embeddings, overrides and isolates, word joiners, BOM), the noncharacters U+FDD0-U+FDEF and
// the specials block. The zero-width non-joiner and joiner (U+200C, U+200D) are allowed: emoji sequences and several
// scripts need them.
const unsafeClass = `\x{0000}-\x{001f}\x{007f}-\x{009f}\x{061c}\x{200b}\x{200e}\x{200f}\x{202a}-\x{202e}\x{2060}-\x{2069}\x{fdd0}-\x{fdef}\x{feff}\x{fff0}-\x{ffff}`

var (
	unsafeRe = regexp.MustCompile(`[` + unsafeClass + `]`)
	// unsafeInTextRe is the same, but tabs and line breaks are allowed: for multi-line text.
	unsafeInTextRe = regexp.MustCompile(`[\x{0000}-\x{0008}\x{000b}\x{000c}\x{000e}-\x{001f}\x{007f}-\x{009f}\x{061c}\x{200b}\x{200e}\x{200f}\x{202a}-\x{202e}\x{2060}-\x{2069}\x{fdd0}-\x{fdef}\x{feff}\x{fff0}-\x{ffff}]`)
	spacesRe       = regexp.MustCompile(`\s+`)
	breaksRe       = regexp.MustCompile(`[\t\n\r]+`)
	whitespaceRe   = regexp.MustCompile(`\s`)
	idRe           = regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`)
	hostNameRe     = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	cspOriginRe    = regexp.MustCompile(`^(?:https://(?:[a-z0-9-]+\.)*[a-z0-9-]+|http://(?:127\.0\.0\.1|\[::1\]))(?::\d{1,5})?$`)
)

// isUtf8 reports whether s is valid UTF-8.
func isUtf8(s string) bool {
	return utf8.ValidString(s)
}

// scrub replaces invalid UTF-8 sequences with U+FFFD (which is in the specials block, so it counts as unsafe).
func scrub(s string) string {
	return strings.ToValidUTF8(s, "\uFFFD")
}

// hasUnsafeChars reports whether s contains control, invisible or specials characters, or invalid UTF-8.
func hasUnsafeChars(s string) bool {
	return !utf8.ValidString(s) || unsafeRe.MatchString(s)
}

// charCount is the length of a UTF-8 string in code points.
func charCount(s string) int {
	return utf8.RuneCountInString(s)
}

// cleanText removes what sanitizeText() removes, except tabs and line breaks: for multi-line text such as Markdown.
// Invalid UTF-8 is replaced.
func cleanText(s string) string {
	return unsafeInTextRe.ReplaceAllString(scrub(s), "")
}

// isSingleLine: a single-line value of at most max characters: valid UTF-8 without line breaks, tabs, control,
// invisible or specials characters.
func isSingleLine(v any, max int) bool {
	s, ok := v.(string)
	return ok && len(s) <= 4*max && !hasUnsafeChars(s) && charCount(s) <= max
}

// isFreeText: multi-line text of at most max characters: like isSingleLine(), but tabs and line breaks are allowed.
func isFreeText(v any, max int) bool {
	s, ok := v.(string)
	return ok && len(s) <= 4*max && isUtf8(s) && !unsafeInTextRe.MatchString(s) && charCount(s) <= max
}

// isId: an id or key: 1 to max (default 64) ASCII letters, digits and `_ . : -`.
func isId(v any, max ...int) bool {
	m := 64
	if len(max) > 0 {
		m = max[0]
	}
	s, ok := v.(string)
	return ok && len(s) <= m && idRe.MatchString(s)
}

// sanitizeText makes self-declared text for display (e.g. client_name): line breaks and tabs become spaces, unsafe
// characters are removed, whitespace is collapsed, and the result has at most max characters (code points, so emoji
// aren't cut in half). Nil if nothing is left.
func sanitizeText(v any, max int) *string {
	s, ok := v.(string)
	if !ok || !isUtf8(s) {
		return nil
	}
	s = breaksRe.ReplaceAllString(s, " ")
	s = unsafeRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(spacesRe.ReplaceAllString(s, " "))
	text := s
	if r := []rune(s); len(r) > max {
		text = strings.TrimRight(string(r[:max-1]), " \t\n\r\x00\x0b") + "…"
	}
	if text == "" {
		return nil
	}
	return &text
}

// sanitized is sanitizeText(), or "" if nothing is left.
func sanitized(v any, max int) string {
	if s := sanitizeText(v, max); s != nil {
		return *s
	}
	return ""
}

// visible makes unsafe characters visible as `\u{…}`. For values that must be shown exactly, such as paths, client
// IDs, rels and error messages: a spoofing attempt stays visible instead of silently changing what the owner reads.
func visible(s string) string {
	return unsafeRe.ReplaceAllStringFunc(scrub(s), func(m string) string {
		r, _ := utf8.DecodeRuneInString(m)
		return fmt.Sprintf(`\u{%x}`, r)
	})
}

// escapeUnsafe escapes unsafe characters as `\uXXXX`, e.g. for log lines, so no value can control the terminal.
func escapeUnsafe(s string) string {
	return unsafeRe.ReplaceAllStringFunc(scrub(s), func(m string) string {
		r, _ := utf8.DecodeRuneInString(m)
		return fmt.Sprintf(`\u%04x`, r)
	})
}

// isHostName: a strict DNS host name: dot-separated labels of lowercase letters, digits and hyphens (IDNs in their
// punycode form). Characters like `;`, `'` and `$` must never reach HTML, headers or paths.
func isHostName(host string) bool {
	return len(host) <= 253 && hostNameRe.MatchString(host)
}

// isCleanUrlString: a URL from an untrusted document: a string of at most max (default 2048) characters without
// whitespace or unsafe characters.
func isCleanUrlString(v any, max ...int) bool {
	m := 2048
	if len(max) > 0 {
		m = max[0]
	}
	s, ok := v.(string)
	return ok && len(s) <= m && !whitespaceRe.MatchString(s) && !hasUnsafeChars(s)
}

// isCspOrigin: origins allowed in a CSP source list: HTTPS with a strict host name, or a loopback address.
func isCspOrigin(origin string) bool {
	return cspOriginRe.MatchString(origin)
}
