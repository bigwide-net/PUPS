package pups

// Comment HTML and Comment Markdown (Comment HTML): the content of a comment, checked against the features of the
// feed's policy and normalized. Markdown (preferred) is rendered by markdown.go, plain text becomes paragraphs; the
// HTML is then checked with a strict tokenizer. A comment that breaks a rule is rejected with the first problem, never
// repaired; only unknown attributes, and the fallback HTML of feed actions (Feed Actions, `without-extension-actions`),
// are removed. A port of pups-inbox's comment-html.ts; both run the cases in lib/pups-inbox/test/comment-html-cases.json.

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// COMMENT_FEATURES are the features of Comment HTML, as boolean rules of a Feed Submissions policy.
var COMMENT_FEATURES = []string{"allowStyle", "allowLinks", "allowCode", "allowQuote", "allowImages", "allowTables", "allowLists", "allowHeadlines"}

const COMMENT_MAX_URL = 512
const COMMENT_MAX_LINK_TEXT = 120

// COMMENT_ELEMENTS: element → the feature that allows it.
var COMMENT_ELEMENTS = map[string]string{
	"p": "always", "br": "always",
	"strong": "allowStyle", "em": "allowStyle", "s": "allowStyle",
	"a":    "allowLinks",
	"code": "allowCode", "pre": "allowCode",
	"q": "allowQuote", "blockquote": "allowQuote",
	"img":   "allowImages",
	"table": "allowTables", "thead": "allowTables", "tbody": "allowTables", "tr": "allowTables", "th": "allowTables", "td": "allowTables",
	"ul": "allowLists", "ol": "allowLists", "li": "allowLists",
	"h1": "allowHeadlines", "h2": "allowHeadlines", "h3": "allowHeadlines", "h4": "allowHeadlines", "h5": "allowHeadlines", "h6": "allowHeadlines",
}

var COMMENT_FEATURE_NAMES = map[string]string{
	"allowStyle": "bold, italic and strikethrough text", "allowLinks": "links", "allowCode": "code", "allowQuote": "quotes", "allowImages": "images",
	"allowTables": "tables", "allowLists": "lists", "allowHeadlines": "headlines",
}

var COMMENT_VOID = []string{"br", "img"}
var COMMENT_ATTRIBUTES = map[string][]string{"a": {"href"}, "img": {"src", "alt"}}
var COMMENT_REQUIRED_ATTRIBUTE = map[string]string{"a": "href", "img": "src"}
var COMMENT_PARENTS = map[string][]string{"thead": {"table"}, "tbody": {"table"}, "tr": {"table", "thead", "tbody"}, "th": {"tr"}, "td": {"tr"}, "li": {"ul", "ol"}}
var COMMENT_CHILDREN = map[string][]string{"table": {"thead", "tbody", "tr"}, "thead": {"tr"}, "tbody": {"tr"}, "tr": {"th", "td"}, "ul": {"li"}, "ol": {"li"}}

// COMMENT_INLINE are elements that don't separate words in the visible text.
var COMMENT_INLINE = []string{"strong", "em", "s", "a", "code", "q", "img"}

// COMMENT_UNSAFE are control and invisible characters, which are removed from the text; tabs and line breaks stay.
const COMMENT_UNSAFE = `[\x{0000}-\x{0008}\x{000b}-\x{001f}\x{007f}-\x{009f}\x{061c}\x{200b}\x{200e}\x{200f}\x{202a}-\x{202e}\x{2060}-\x{2069}\x{feff}\x{fff0}-\x{ffff}]`

// pcreSpace is PCRE's \s without the u flag; uniSpace is \s with it (PHP sets Unicode properties for /u).
const pcreSpace = `\t\n\x0b\f\r `
const uniSpace = `\s\p{Z}\x{85}\x{0b}`

var (
	commentUnsafeRe     = regexp.MustCompile(COMMENT_UNSAFE)
	commentUnsafeOneRe  = regexp.MustCompile(`^` + COMMENT_UNSAFE + `$`)
	commentCharRefRe    = regexp.MustCompile(`(?i)&#(x[0-9a-f]+|[0-9]+);`)
	commentParagraphsRe = regexp.MustCompile(`\n[ \t]*\n[` + pcreSpace + `]*`)
	commentUrlRe        = regexp.MustCompile(`(?i)^https?://[^/?#` + uniSpace + `]+(?:[/?#][^` + uniSpace + `]*)?$`)
	commentCloseTagRe   = regexp.MustCompile(`^</([a-zA-Z][a-zA-Z0-9]*)[` + pcreSpace + `]*>`)
	commentOpenTagRe    = regexp.MustCompile(`^<([a-zA-Z][a-zA-Z0-9]*)((?:[` + pcreSpace + `]+[^` + pcreSpace + `"'>/=]+(?:[` + pcreSpace + `]*=[` + pcreSpace + `]*(?:"[^"]*"|'[^']*'|[^` + pcreSpace + "\"'=<>`]+))?)*)[" + pcreSpace + `]*(/?)>`)
	commentAttrRe       = regexp.MustCompile(`([^` + pcreSpace + `"'>/=]+)(?:[` + pcreSpace + `]*=[` + pcreSpace + `]*(?:"([^"]*)"|'([^']*)'|([^` + pcreSpace + "\"'=<>`]+)))?")
	commentUrlEndRe     = regexp.MustCompile(`(?i)&(?:lt|gt|quot|apos|#\d+|#x[0-9a-f]+);`)
	commentBareUrlRe    = regexp.MustCompile(`(?i)https?://[^` + uniSpace + `<>"]+`)
	commentSpacesRe     = regexp.MustCompile(`[` + uniSpace + `]+`)
	entityRefRe         = regexp.MustCompile(`&(?:#[xX]([0-9a-fA-F]+)|#([0-9]+)|([A-Za-z][A-Za-z0-9]*));`)
)

// CommentRefused is a comment that breaks a rule: Reason is the code, Message the text.
type CommentRefused struct {
	Reason  string
	Message string
}

func (e *CommentRefused) Error() string { return e.Message }

func refuse(reason, text string) {
	panic(&CommentRefused{reason, text})
}

// commentToken is a token of commentTokens(): text (Raw), or an open or close tag (Name, and Attrs of an open tag).
type commentToken struct {
	Type  string
	Name  string
	Raw   string
	Attrs map[string]string
}

// commentEscape escapes text and attribute values as Comment HTML normalizes them: `&`, `<`, `>` and `"`.
func commentEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// commentDecode is html_entity_decode($s, ENT_QUOTES | ENT_HTML5, 'UTF-8').
func commentDecode(s string) string {
	return phpEntityDecode(s)
}

// phpEntityDecode decodes character references as PHP's html_entity_decode() with ENT_QUOTES | ENT_HTML5: named
// HTML5 entities and numeric references, each with its semicolon. Numeric references to characters that HTML5
// doesn't allow as such (controls, CR, noncharacters, surrogates) stay as they are.
func phpEntityDecode(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	return entityRefRe.ReplaceAllStringFunc(s, func(m string) string {
		g := entityRefRe.FindStringSubmatch(m)
		if g[3] != "" {
			if c, ok := htmlNamedEntity(g[3]); ok {
				return c
			}
			return m
		}
		digits, base := g[2], 10
		if g[1] != "" {
			digits, base = g[1], 16
		}
		code, err := strconv.ParseInt(digits, base, 64)
		ok := err == nil && (code >= 0x20 && code <= 0x7E || code >= 0x09 && code <= 0x0C && code != 0x0B || code >= 0xA0 && code <= 0xD7FF ||
			code >= 0xE000 && code <= 0x10FFFF && code&0xFFFF < 0xFFFE && (code < 0xFDD0 || code > 0xFDEF))
		if !ok {
			return m
		}
		return string(rune(code))
	})
}

// commentClean removes unsafe characters, also as numeric character references.
func commentClean(s string) string {
	s = commentUnsafeRe.ReplaceAllString(scrub(s), "")
	return commentCharRefRe.ReplaceAllStringFunc(s, func(m string) string {
		g := commentCharRefRe.FindStringSubmatch(m)
		digits, base := g[1], 10
		if digits[0] == 'x' || digits[0] == 'X' {
			digits, base = digits[1:], 16
		}
		code, err := strconv.ParseInt(digits, base, 64)
		unsafe := err != nil || code > 0x10FFFF || code >= 0xD800 && code <= 0xDFFF || commentUnsafeOneRe.MatchString(string(rune(code)))
		if unsafe {
			return ""
		}
		return m
	})
}

// textCommentHtml is plain text as Comment HTML: blank lines separate paragraphs, line breaks become `<br>`.
func textCommentHtml(text string) string {
	var out strings.Builder
	for _, p := range commentParagraphsRe.Split(strings.Trim(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), phpTrimChars), -1) {
		out.WriteString("<p>" + strings.ReplaceAll(commentEscape(strings.Trim(p, phpTrimChars)), "\n", "<br>") + "</p>")
	}
	return out.String()
}

// isCommentUrl: an absolute http(s) URL without whitespace, of at most 512 characters (Comment HTML "URLs").
func isCommentUrl(u string) bool {
	return len(u) <= COMMENT_MAX_URL && commentUrlRe.MatchString(u)
}

// asciiLower is PHP's strtolower(): ASCII letters only.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// commentTokens is the strict tokenizer: plain tags, comments (dropped) and text, nothing else. spans are the byte
// ranges of the tokens in html. Panics with a *CommentRefused.
func commentTokens(html string) (tokens []commentToken, spans [][2]int) {
	pos := 0
	n := len(html)
	for pos < n {
		lt := strings.IndexByte(html[pos:], '<')
		if lt >= 0 {
			lt += pos
		}
		if lt < 0 || lt > pos {
			end := n
			if lt >= 0 {
				end = lt
			}
			tokens = append(tokens, commentToken{Type: "text", Raw: html[pos:end]})
			spans = append(spans, [2]int{pos, end})
		}
		if lt < 0 {
			break
		}
		rest := html[lt:]
		if strings.HasPrefix(rest, "<!--") {
			end := strings.Index(html[lt+4:], "-->")
			if end < 0 {
				refuse("malformed-html", "An HTML comment is not closed.")
			}
			pos = lt + 4 + end + 3
			continue
		}
		var m []string
		if m = commentCloseTagRe.FindStringSubmatch(rest); m != nil {
			tokens = append(tokens, commentToken{Type: "close", Name: asciiLower(m[1])})
		} else if m = commentOpenTagRe.FindStringSubmatch(rest); m != nil {
			name := asciiLower(m[1])
			attrs := map[string]string{}
			for _, a := range commentAttrRe.FindAllStringSubmatch(m[2], -1) {
				if k := asciiLower(a[1]); !has0(attrs, k) {
					attrs[k] = commentDecode(a[2] + a[3] + a[4])
				}
			}
			if m[3] != "" && !contains(COMMENT_VOID, name) {
				refuse("malformed-html", "<"+name+"/> must not be self-closing.")
			}
			tokens = append(tokens, commentToken{Type: "open", Name: name, Attrs: attrs})
		} else {
			r := []rune(scrub(rest))
			refuse("malformed-html", "Malformed markup: “"+visible(string(r[:min(30, len(r))]))+"”. A “<” that doesn't start a tag must be written as &lt;.")
		}
		pos = lt + len(m[0])
		spans = append(spans, [2]int{lt, pos})
	}
	return tokens, spans
}

func has0(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

// commentValidate checks the tokens against the features and the structure rules, and keeps only the known
// attributes. Panics with a *CommentRefused.
func commentValidate(tokens []commentToken, features Policy) []commentToken {
	out := []commentToken{}
	var stack []string
	var linkText *string
	for _, t := range tokens {
		parent := ""
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		_, container := COMMENT_CHILDREN[parent]
		switch t.Type {
		case "text":
			if parent != "" && container && strings.Trim(t.Raw, phpTrimChars) != "" {
				refuse("bad-nesting", "Text is not allowed directly inside <"+parent+">.")
			}
			if linkText != nil {
				*linkText += t.Raw
			}
			out = append(out, commentToken{Type: "text", Raw: commentClean(t.Raw)})
		case "close":
			if parent != t.Name {
				if parent != "" {
					refuse("malformed-html", "Expected </"+parent+">, found </"+t.Name+">.")
				}
				refuse("malformed-html", "</"+t.Name+"> closes no element.")
			}
			stack = stack[:len(stack)-1]
			if t.Name == "a" {
				if charCount(strings.Trim(commentDecode(*linkText), phpTrimChars)) > COMMENT_MAX_LINK_TEXT {
					refuse("link-text-too-long", "A link text is longer than "+strconv.Itoa(COMMENT_MAX_LINK_TEXT)+" characters.")
				}
				linkText = nil
			}
			out = append(out, t)
		default:
			name := t.Name
			feature, known := COMMENT_ELEMENTS[name]
			if !known {
				refuse("forbidden-element", "The element <"+name+"> is not allowed.")
			}
			if feature != "always" && !features.feature(feature) {
				refuse("forbidden-element", "The element <"+name+"> is not allowed: this feed doesn't accept "+COMMENT_FEATURE_NAMES[feature]+".")
			}
			if parents, ok := COMMENT_PARENTS[name]; ok && !contains(parents, parent) {
				var names []string
				for _, p := range parents {
					names = append(names, "<"+p+">")
				}
				refuse("bad-nesting", "<"+name+"> must be inside "+strings.Join(names, " or ")+".")
			}
			if parent != "" && container && !contains(COMMENT_CHILDREN[parent], name) {
				refuse("bad-nesting", "<"+name+"> is not allowed directly inside <"+parent+">.")
			}
			if name == "a" && contains(stack, "a") {
				refuse("bad-nesting", "Links must not be nested.")
			}
			attrs := map[string]string{}
			for _, a := range COMMENT_ATTRIBUTES[name] {
				if v, ok := t.Attrs[a]; ok {
					attrs[a] = commentClean(v)
				}
			}
			if required, ok := COMMENT_REQUIRED_ATTRIBUTE[name]; ok {
				u := attrs[required]
				if u == "" {
					refuse("missing-attribute", "<"+name+"> needs the attribute "+required+".")
				}
				if len(u) > COMMENT_MAX_URL {
					refuse("url-too-long", "A URL is longer than "+strconv.Itoa(COMMENT_MAX_URL)+" characters.")
				}
				if !isCommentUrl(u) {
					r := []rune(u)
					refuse("invalid-url", "Only absolute http and https URLs are allowed: “"+string(r[:min(80, len(r))])+"”.")
				}
			}
			if name == "a" {
				linkText = new(string)
			}
			if !contains(COMMENT_VOID, name) {
				stack = append(stack, name)
			}
			out = append(out, commentToken{Type: "open", Name: name, Attrs: attrs})
		}
	}
	if len(stack) > 0 {
		refuse("malformed-html", "<"+stack[len(stack)-1]+"> is not closed.")
	}
	return out
}

// commentUrlEnd is the bare URL at the start of raw (encoded text), without what follows it: an entity of a
// delimiter, or punctuation.
func commentUrlEnd(raw string) string {
	u := raw
	if loc := commentUrlEndRe.FindStringIndex(u); loc != nil {
		u = u[:loc[0]]
	}
	for {
		before := u
		u = strings.TrimRight(u, ".,:;!?'*_~")
		if strings.HasSuffix(u, ")") && strings.Count(u, "(") < strings.Count(u, ")") {
			u = u[:len(u)-1]
		}
		if u == before {
			return u
		}
	}
}

// commentBareUrls are the bare http(s) URLs in s that don't follow a letter, digit, `_` or `/`, as byte ranges.
func commentBareUrls(s string) [][2]int {
	var out [][2]int
	for pos := 0; pos < len(s); {
		loc := commentBareUrlRe.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		start, end := pos+loc[0], pos+loc[1]
		if r, _ := utf8.DecodeLastRuneInString(s[:start]); start > 0 && (unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '/') {
			pos = start + 1
			continue
		}
		out = append(out, [2]int{start, end})
		pos = end
	}
	return out
}

// commentAutoLink turns bare http(s) URLs in the text into links, except inside links, code and pre. URLs that
// break the rules stay text.
func commentAutoLink(tokens []commentToken) []commentToken {
	var out []commentToken
	shielded := 0
	for _, t := range tokens {
		if t.Type != "text" {
			if contains([]string{"a", "code", "pre"}, t.Name) {
				if t.Type == "open" {
					shielded++
				} else {
					shielded--
				}
			}
			out = append(out, t)
			continue
		}
		raw := t.Raw
		pos := 0
		if shielded == 0 {
			for _, m := range commentBareUrls(raw) {
				at := m[0]
				if at < pos {
					continue
				}
				u := commentUrlEnd(raw[m[0]:m[1]])
				href := commentDecode(u)
				if !isCommentUrl(href) {
					continue
				}
				if at > pos {
					out = append(out, commentToken{Type: "text", Raw: raw[pos:at]})
				}
				out = append(out, commentToken{Type: "open", Name: "a", Attrs: map[string]string{"href": href}}, commentToken{Type: "text", Raw: u},
					commentToken{Type: "close", Name: "a"})
				pos = at + len(u)
			}
		}
		if pos < len(raw) {
			out = append(out, commentToken{Type: "text", Raw: raw[pos:]})
		}
	}
	return out
}

// commentVisibleText is the visible text (Comment HTML "Length"): entities decoded, block elements and `br` separate
// words, whitespace collapsed.
func commentVisibleText(tokens []commentToken) string {
	var b strings.Builder
	for _, t := range tokens {
		switch {
		case t.Type == "text":
			b.WriteString(commentDecode(t.Raw))
		case !contains(COMMENT_INLINE, t.Name):
			b.WriteString(" ")
		}
	}
	return strings.Trim(commentSpacesRe.ReplaceAllString(b.String(), " "), phpTrimChars)
}

func commentSerialize(tokens []commentToken) string {
	var b strings.Builder
	for _, t := range tokens {
		switch t.Type {
		case "text":
			b.WriteString(t.Raw)
		case "close":
			b.WriteString("</" + t.Name + ">")
		default:
			b.WriteString("<" + t.Name)
			for _, k := range COMMENT_ATTRIBUTES[t.Name] {
				if v, ok := t.Attrs[k]; ok {
					b.WriteString(" " + k + `="` + commentEscape(v) + `"`)
				}
			}
			b.WriteString(">")
		}
	}
	return strings.Trim(b.String(), phpTrimChars)
}

// commentKeptTokens says which tokens stay: not the fallbacks of actions and `inReplyTo` (see isRemovedFallback()),
// with all they contain.
func commentKeptTokens(tokens []commentToken) []bool {
	keep := make([]bool, len(tokens))
	for i := range keep {
		keep[i] = true
	}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if t.Type != "open" || contains(COMMENT_VOID, t.Name) || !isRemovedFallback(t.Attrs["class"]) {
			continue
		}
		keep[i] = false
		for depth := 1; depth > 0; {
			if i++; i >= len(tokens) {
				break
			}
			u := tokens[i]
			keep[i] = false
			if u.Type == "open" && !contains(COMMENT_VOID, u.Name) {
				depth++
			} else if u.Type == "close" {
				depth--
			}
		}
	}
	return keep
}

// commentWithoutFallbacks leaves out the fallbacks of actions and `inReplyTo` with all they contain.
func commentWithoutFallbacks(tokens []commentToken) []commentToken {
	keep := commentKeptTokens(tokens)
	out := []commentToken{}
	for i, t := range tokens {
		if keep[i] {
			out = append(out, t)
		}
	}
	return out
}

// commentCountedHtml is submitted HTML without the fallbacks, whose length counts (Feed Submissions: they are removed
// before the length is checked). As it is if it has none, or can't be tokenized, which the checks after report.
func commentCountedHtml(html string) string {
	if !strings.Contains(html, "without-extension-") {
		return html
	}
	var tokens []commentToken
	var spans [][2]int
	if try[*CommentRefused](func() { tokens, spans = commentTokens(html) }) != nil {
		return html
	}
	keep := commentKeptTokens(tokens)
	var out strings.Builder
	from := 0
	for i, s := range spans {
		if !keep[i] {
			out.WriteString(html[from:s[0]])
			from = s[1]
		}
	}
	return strings.Trim(out.String()+html[from:], phpTrimChars)
}

// CommentContentResult is commentContent()'s answer: the normalized HTML, the Markdown it came from ("" if none)
// and the length of the visible text; or Code and Text of the first problem (Code is "" if there is none).
type CommentContentResult struct {
	HTML     string
	Markdown string
	Length   int
	Code     string
	Text     string
}

// commentContent checks a comment (a post of feeds.go, whose Markdown, HTML and Text count) against Comment HTML and
// the policy's features and lengths. The first form present counts: Markdown, HTML, text.
func commentContent(post *FeedItem, policy Policy) (res CommentContentResult) {
	// The Markdown is published as it is (`_source.markdown`), so it gets the same clean-up as the HTML made from it.
	markdown := strings.Trim(cleanText(post.Markdown), phpTrimChars)
	html := ""
	if h := post.HTML; strings.Trim(h, phpTrimChars) != "" {
		html = h
	}
	source := post.Text
	if html != "" {
		source = html
	}
	if markdown != "" {
		source = markdown
	}
	source = strings.Trim(source, phpTrimChars)
	if source == "" {
		return CommentContentResult{Code: "empty-content", Text: "The comment is empty."}
	}
	counted := source
	if markdown == "" && html != "" {
		counted = commentCountedHtml(source)
	}
	if charCount(scrub(counted)) > policy.MaxLength {
		return CommentContentResult{Code: "too-long", Text: "The comment is longer than " + strconv.Itoa(policy.MaxLength) + " characters."}
	}
	if e := try[*CommentRefused](func() {
		var doc string
		switch {
		case markdown != "":
			doc = markdownHtml(markdown)
		case html != "":
			doc = html
		default:
			doc = textCommentHtml(source)
		}
		tokens, _ := commentTokens(doc)
		valid := commentValidate(commentWithoutFallbacks(tokens), policy)
		if policy.UrlAutoLinking {
			valid = commentAutoLink(valid)
		}
		length := charCount(commentVisibleText(valid))
		img := false
		for _, t := range valid {
			img = img || t.Type == "open" && t.Name == "img"
		}
		switch {
		case length == 0 && !img:
			res = CommentContentResult{Code: "empty-content", Text: "The comment is empty."}
		case length < policy.MinLength:
			res = CommentContentResult{Code: "too-short", Text: "The comment is shorter than " + strconv.Itoa(policy.MinLength) + " characters."}
		default:
			res = CommentContentResult{HTML: commentSerialize(valid), Markdown: markdown, Length: length}
		}
	}); e != nil {
		return CommentContentResult{Code: e.Reason, Text: e.Message}
	}
	return res
}
