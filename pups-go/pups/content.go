package pups

// The text of incoming posts (mentions, Feed Submissions comments): their visible text, the handles in it, and
// excerpts.
// The HTML of comments is checked by commenthtml.go.

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/idna"
)

// BLOCK_TAGS are elements that separate words: their start and end count as whitespace in the visible text.
var BLOCK_TAGS = []string{"address", "article", "aside", "blockquote", "br", "dd", "div", "dl", "dt", "figcaption", "figure", "footer",
	"h1", "h2", "h3", "h4", "h5", "h6", "header", "hr", "li", "main", "nav", "ol", "p", "pre", "section", "table", "td", "th", "tr", "ul"}

// HIDDEN_TAGS are elements whose content is never shown.
var HIDDEN_TAGS = []string{"script", "style", "template", "noscript", "iframe", "object", "embed", "svg", "math", "head", "title", "select", "textarea", "button"}

// HANDLE_HOST is the host of a handle (Mentions "Handles"): a host name of at least two labels, the last one starting
// with a letter.
const HANDLE_HOST = `(?:[\p{L}\p{N}](?:[\p{L}\p{M}\p{N}-]*[\p{L}\p{M}\p{N}])?\.)+\p{L}(?:[\p{L}\p{M}\p{N}-]*[\p{L}\p{M}\p{N}])?`

// HANDLE_RE is what follows the `@` of a handle: hosts, separated by `/@`. pups-php's pattern has look-arounds, which
// Go's regular expressions don't; handleMatches() checks them.
var HANDLE_RE = regexp.MustCompile(`^` + HANDLE_HOST + `(?:/@` + HANDLE_HOST + `)*$`)

var (
	removedFallbackRe = regexp.MustCompile(`(?:^|\s)without-extension-actions(?:\s|$)`)
	sharingCardRe     = regexp.MustCompile(`(?:^|\s)sharing-card(?:\s|$)`)
	printableAsciiRe  = regexp.MustCompile(`^[\x21-\x7e]+$`)
	accountRe         = regexp.MustCompile(`^@([^@\s/]+)$`)
	paragraphBreakRe  = regexp.MustCompile(`(?:\r\n|\n|\r|\x0b|\x0c|\x{85}|\x{2028}|\x{2029}){2,}`)
	idnaProfile       = idna.New(idna.MapForLookup(), idna.Transitional(true))
)

// htmlBody parses an HTML fragment. Returns its body element, or nil if there is nothing.
func htmlBody(s string) *html.Node {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	doc, err := html.Parse(strings.NewReader("<!DOCTYPE html><html><body>" + scrub(s) + "</body></html>"))
	if err != nil {
		return nil
	}
	return findElement(doc, "body")
}

// findElement is the first element with a tag name below n, in document order, or nil.
func findElement(n *html.Node, tag string) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == tag {
			return c
		}
		if e := findElement(c, tag); e != nil {
			return e
		}
	}
	return nil
}

// attr is an attribute of an element, or "".
func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val
		}
	}
	return ""
}

// textContent is the DOM's textContent: the text of all descendants.
func textContent(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode || c.Type == html.ElementNode {
			b.WriteString(textContent(c))
		}
	}
	return b.String()
}

// normalizeSpace collapses whitespace and removes unsafe characters.
func normalizeSpace(s string) string {
	return strings.TrimSpace(spacesRe.ReplaceAllString(unsafeRe.ReplaceAllString(scrub(s), " "), " "))
}

// isRemovedFallback: whether an element is fallback HTML that a received post is shown and published without,
// with all it contains: that of feed actions (Feed Actions, `without-extension-actions`), links to the actions of the
// system the post comes from, which are no part of the post and only that system's own. Other fallbacks stay. "" is no
// class.
func isRemovedFallback(className string) bool {
	return removedFallbackRe.MatchString(className)
}

// visibleText is the visible text of HTML, without the fallbacks of isRemovedFallback(). skipCode leaves out `code`,
// `pre` and sharing cards (`sharing-card`, another author's post), as handles there don't count (Mentions).
func visibleText(s string, skipCode bool) string {
	body := htmlBody(s)
	if body == nil {
		return ""
	}
	var out strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case html.TextNode:
				out.WriteString(c.Data)
			case html.ElementNode:
				tag := strings.ToLower(c.Data)
				class := attr(c, "class")
				if isRemovedFallback(class) || skipCode && sharingCardRe.MatchString(class) {
					continue
				}
				block := contains(BLOCK_TAGS, tag)
				if block {
					out.WriteString(" ")
				}
				if !contains(HIDDEN_TAGS, tag) && !(skipCode && (tag == "code" || tag == "pre")) {
					walk(c)
				} else if skipCode {
					out.WriteString(" ")
				}
				if block {
					out.WriteString(" ")
				}
			}
		}
	}
	walk(body)
	return normalizeSpace(out.String())
}

// asciiHost is a host name in the form handles are compared in: lowercase ASCII (IDNA). "" if it can't be converted.
func asciiHost(host string) string {
	if len(host) > 1000 || !isUtf8(host) {
		return ""
	}
	host = strings.ToLower(host)
	ascii := host
	if !printableAsciiRe.MatchString(host) {
		var err error
		if ascii, err = idnaProfile.ToASCII(host); err != nil {
			return ""
		}
	}
	// Only a strict host name: accounts are stored and shown (e.g. in inbox actions), and compared with feed hosts.
	ascii = strings.ToLower(ascii)
	if !isHostName(ascii) {
		return ""
	}
	return ascii
}

// handleMatches are the handles of a text without their `@` (Mentions "Handles"): `@` and a host name. Before it: the
// start, whitespace, or punctuation other than `. _ - + / @` (no e-mail addresses). After it: the end, whitespace, or
// punctuation other than `- _ / @`, where a `.` ends the handle unless a letter or digit follows (no fediverse
// addresses, no paths). A `/` directly between two handles separates them: `@a.example/@b.example` names both. Of the
// possible ends of a handle, the longest wins, as with pups-php's greedy pattern.
func handleMatches(text string) []string {
	r := []rune(text)
	var out []string
	inHandle := func(c rune) bool {
		return unicode.IsLetter(c) || unicode.IsMark(c) || unicode.IsNumber(c) || c == '-' || c == '.' || c == '/' || c == '@'
	}
	for i := 0; i < len(r); i++ {
		if r[i] != '@' {
			continue
		}
		if i > 0 {
			p := r[i-1]
			if !(unicode.IsSpace(p) || unicode.IsPunct(p) || unicode.IsSymbol(p)) || strings.ContainsRune("._-+/@", p) {
				continue
			}
		}
		end := i + 1
		for end < len(r) && end-i <= 2000 && inHandle(r[end]) {
			end++
		}
		for j := end; j > i+1; j-- {
			if !HANDLE_RE.MatchString(string(r[i+1 : j])) {
				continue
			}
			if j < len(r) {
				n := r[j]
				if unicode.IsLetter(n) || unicode.IsMark(n) || unicode.IsNumber(n) || strings.ContainsRune("_-/@", n) ||
					n == '.' && j+1 < len(r) && (unicode.IsLetter(r[j+1]) || unicode.IsNumber(r[j+1])) {
					continue
				}
			}
			out = append(out, string(r[i+1:j]))
			i = j - 1
			break
		}
	}
	return out
}

// handles are the hosts of all handles in a text, in comparable form, each once.
func handles(text string) []string {
	out := []string{}
	for _, m := range handleMatches(text) {
		for _, h := range strings.Split(m, "/@") {
			if a := asciiHost(h); a != "" && !contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// accountHost is the host of an account like `@alice.example.com`, in comparable form, or "".
func accountHost(account string) string {
	if m := accountRe.FindStringSubmatch(strings.TrimSpace(account)); m != nil && utf8.ValidString(account) {
		return asciiHost(m[1])
	}
	return ""
}

// strOrDefault is *p, or def for nil.
func strOrDefault(p *string, def string) string {
	if p == nil {
		return def
	}
	return *p
}

// handleText is the text in which handles are found: the title and the visible text, without code and cards.
func handleText(item FeedItem) string {
	body := visibleText(item.HTML, true)
	if item.HTML == "" {
		text := item.Text
		if text == "" {
			text = item.Markdown
		}
		body = normalizeSpace(text)
	}
	return strings.TrimSpace(item.Title + " " + body)
}

// plainText is the plain text of a post, for excerpts and length rules: Markdown is preferred, as in Feed Submissions.
func plainText(item FeedItem) string {
	switch {
	case item.Markdown != "":
		return normalizeSpace(item.Markdown)
	case item.HTML != "":
		return visibleText(item.HTML, false)
	}
	return normalizeSpace(item.Text)
}

// textHtml is plain text as HTML paragraphs.
func textHtml(text string) string {
	var b strings.Builder
	for _, p := range paragraphBreakRe.Split(scrub(text), -1) {
		if p = strings.Trim(p, " \t\n\r\x00\x0b"); p != "" {
			// The line breaks are unsafe characters, so nothing is left for pups-php's nl2br().
			b.WriteString("<p>" + h(unsafeRe.ReplaceAllString(p, "")) + "</p>")
		}
	}
	return b.String()
}
