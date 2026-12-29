package pups

// Comment Markdown (Comment HTML): CommonMark with the tables and strikethrough of GitHub Flavored Markdown, raw HTML
// as text, and no other extension. Renders like markdown-it (the TypeScript servers use it), which the tests compare it
// with; commenthtml.go then checks the HTML. Not a complete CommonMark implementation: rare constructs (lazy setext
// underlines, tabs inside container prefixes, link labels with nested brackets) may render differently, but the result
// is always checked as Comment HTML, so a difference can only reject a comment or change its formatting.
//
// Like pups-php's, the parser works on bytes; where it looks at characters (emphasis flanking, labels), it decodes
// UTF-8.

import (
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

const MD_PUNCT = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"
const MD_MAX_NESTING = 20

// phpTrimChars are the characters PHP's trim() removes by default.
const phpTrimChars = " \t\n\r\x00\x0b"

var (
	mdListRe        = regexp.MustCompile(`^([*+-]|(\d{1,9})([.)]))([ \t]+|$)(.*)$`)
	mdBreakRe       = regexp.MustCompile(`^ *(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$`)
	mdFenceRe       = regexp.MustCompile("^( {0,3})(`{3,}|~{3,})(.*)$")
	mdAtxRe         = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*))?$`)
	mdAtxCloseRe    = regexp.MustCompile(`(?:^|[ \t]+)#+[ \t]*$`)
	mdDelimRowRe    = regexp.MustCompile(`^[|:-][|:\- \t]*$`)
	mdAlignRe       = regexp.MustCompile(`^(:)?-+(:)?$`)
	mdSetextRe      = regexp.MustCompile(`^ {0,3}(=+|-+)[ \t]*$`)
	mdRefTitleRe    = regexp.MustCompile(`(?s)^[ \t]*\n?[ \t]*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|\((?:[^()\\]|\\.)*\))[ \t]*(?:\n|$)`)
	mdRefStartWsRe  = regexp.MustCompile(`^[ \t\n]`)
	mdRefEolRe      = regexp.MustCompile(`^[ \t]*(?:\n|$)`)
	mdLabelSpaceRe  = regexp.MustCompile(`[\s\p{Z}\x{85}\x{0b}]+`)
	mdInfoSplitRe   = regexp.MustCompile(`[ \t\n\r\f\x0b]+`)
	mdUnescapeRe    = regexp.MustCompile(`\\([` + regexp.QuoteMeta(MD_PUNCT) + `])|&(#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)
	mdEntityRe      = regexp.MustCompile(`^&(#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)
	mdIdnUrlRe      = regexp.MustCompile(`(?is)^(https?://)([^/?#:@]+)(.*)$`)
	mdBadSchemeRe   = regexp.MustCompile(`^(vbscript|javascript|file|data):`)
	mdDataImageRe   = regexp.MustCompile(`^data:image/(gif|png|jpeg|webp);`)
	mdAutoLinkRe    = regexp.MustCompile(`^<([a-zA-Z][a-zA-Z0-9+.\-]{1,31}:[^<>\x00-\x20]*)>`)
	mdEmailLinkRe   = regexp.MustCompile("^<([a-zA-Z0-9.!#$%&'*+/=?^_`{|}~\\-]+@[a-zA-Z0-9](?:[a-zA-Z0-9\\-]{0,61}[a-zA-Z0-9])?(?:\\.[a-zA-Z0-9](?:[a-zA-Z0-9\\-]{0,61}[a-zA-Z0-9])?)*)>")
	mdPointyDestRe  = regexp.MustCompile(`^<((?:[^<>\n\\]|\\.)*)>`)
	mdLinkTitleRe   = regexp.MustCompile(`(?s)^("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|\((?:[^()\\]|\\.)*\))`)
	mdIdnaConverter = idna.New(idna.MapForLookup(), idna.Transitional(true))
)

// mdEsc escapes as markdown-it does: `&`, `<`, `>` and `"`.
func mdEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// markdownHtml renders Comment Markdown as HTML.
func markdownHtml(md string) string {
	md = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\x00", "\uFFFD").Replace(scrub(md))
	lines := strings.Split(md, "\n")
	for i, l := range lines {
		lines[i] = mdExpandIndent(l)
	}
	refs := map[string]mdRef{}
	blocks, _ := mdBlocks(lines, refs, 0)
	return mdRenderBlocks(blocks, refs, false)
}

// --- Blocks ------------------------------------------------------------------------------------

// mdRef is a link reference definition.
type mdRef struct {
	href  string
	title string
}

// mdBlock is a block: p (text), h (level, text), code (text, info), hr, quote (children), list (ordered, start,
// tight, items) or table (head, aligns, rows).
type mdBlock struct {
	kind     string
	level    int
	text     string
	info     string
	children []mdBlock
	ordered  bool
	start    int
	tight    bool
	items    [][]mdBlock
	head     []string
	aligns   []string
	rows     [][]string
}

// mdExpandIndent replaces tabs in the indentation of a line with spaces (tab stops every 4 columns).
func mdExpandIndent(line string) string {
	n := len(line) - len(strings.TrimLeft(line, " \t"))
	if n == 0 || !strings.Contains(line[:n], "\t") {
		return line
	}
	out := ""
	for _, c := range []byte(line[:n]) {
		if c == '\t' {
			out += strings.Repeat(" ", 4-len(out)%4)
		} else {
			out += " "
		}
	}
	return out + line[n:]
}

func mdIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func mdBlank(line string) bool {
	return strings.Trim(line, " \t") == ""
}

// mdMarker is a list marker: its type, start number (ordered lists), indentation, the width of marker and spaces,
// and the content after it.
type mdMarker struct {
	typ     string
	ordered bool
	start   int
	indent  int
	width   int
	content string
}

// mdListMarker is the list marker at the start of a line, or nil.
func mdListMarker(line string) *mdMarker {
	ind := mdIndent(line)
	if ind > 3 {
		return nil
	}
	m := mdListRe.FindStringSubmatch(line[ind:])
	if m == nil {
		return nil
	}
	marker := len(m[1])
	col := ind + marker
	for _, c := range []byte(m[4]) {
		if c == '\t' {
			col += 4 - col%4
		} else {
			col++
		}
	}
	spaces := col - ind - marker
	rest := m[5]
	typ := "u" + m[1]
	if m[2] != "" {
		typ = "o" + m[3]
	}
	var width int
	switch {
	case rest == "":
		width = marker + 1
	case spaces >= 5:
		width = marker + 1
		rest = strings.Repeat(" ", spaces-1) + rest
	default:
		width = marker + spaces
	}
	li := &mdMarker{typ: typ, ordered: m[2] != "", indent: ind, width: ind + width, content: rest}
	if li.ordered {
		li.start, _ = strconv.Atoi(m[2])
	}
	return li
}

func mdThematicBreak(line string) bool {
	return mdIndent(line) <= 3 && mdBreakRe.MatchString(line)
}

// mdFenceInfo is an opening code fence.
type mdFenceInfo struct {
	indent int
	fence  string
	info   string
}

func mdFence(line string) *mdFenceInfo {
	m := mdFenceRe.FindStringSubmatch(line)
	if m == nil || m[2][0] == '`' && strings.Contains(m[3], "`") {
		return nil
	}
	return &mdFenceInfo{len(m[1]), m[2], strings.Trim(m[3], phpTrimChars)}
}

// mdIsClosingFence: a line of at least as many fence characters as the opening fence, indented at most 3 spaces.
func mdIsClosingFence(l string, f *mdFenceInfo) bool {
	i := 0
	for i < len(l) && i < 3 && l[i] == ' ' {
		i++
	}
	j := i
	for j < len(l) && l[j] == f.fence[0] {
		j++
	}
	return j-i >= len(f.fence) && strings.Trim(l[j:], " \t") == ""
}

// mdHeading is an ATX heading.
type mdHeading struct {
	level int
	text  string
}

func mdAtxHeading(line string) *mdHeading {
	m := mdAtxRe.FindStringSubmatch(line)
	if m == nil {
		return nil
	}
	text := mdAtxCloseRe.ReplaceAllString(strings.TrimRight(m[2], " \t"), "")
	return &mdHeading{len(m[1]), strings.Trim(text, " \t")}
}

// mdTableCells are the cells of a table row, split at unescaped pipes; an escaped pipe loses its backslash.
func mdTableCells(line string) []string {
	line = strings.Trim(line, " \t")
	var cells []string
	cur := ""
	for i, n := 0, len(line); i < n; i++ {
		c := line[i]
		switch {
		case c == '\\' && i+1 < n && line[i+1] == '|':
			cur += "|"
			i++
		case c == '|':
			cells = append(cells, cur)
			cur = ""
		default:
			cur += line[i : i+1]
		}
	}
	cells = append(cells, cur)
	if line != "" && line[0] == '|' {
		cells = cells[1:]
	}
	if len(cells) > 0 && cells[len(cells)-1] == "" && strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		cells = cells[:len(cells)-1]
	}
	for i, c := range cells {
		cells[i] = strings.Trim(c, " \t")
	}
	return cells
}

// mdTable is the start of a table: its header and alignments.
type mdTable struct {
	head   []string
	aligns []string
}

// mdTableStart is a table starting at line i, or nil.
func mdTableStart(lines []string, i int) *mdTable {
	if i+1 >= len(lines) {
		return nil
	}
	head, delim := lines[i], lines[i+1]
	if strings.HasPrefix(head, "\x00") || strings.HasPrefix(delim, "\x00") || mdIndent(head) > 3 || mdIndent(delim) > 3 || !strings.Contains(head, "|") {
		return nil
	}
	d := strings.TrimLeft(delim, " ")
	if !mdDelimRowRe.MatchString(d) || d[0] == '-' && len(d) > 1 && (d[1] == ' ' || d[1] == '\t') || len(d) < 2 && d != "-" {
		return nil
	}
	aligns := []string{}
	for _, c := range mdTableCells(d) {
		m := mdAlignRe.FindStringSubmatch(c)
		if m == nil {
			return nil
		}
		switch {
		case m[1] != "" && m[2] != "":
			aligns = append(aligns, "center")
		case m[1] != "":
			aligns = append(aligns, "left")
		case m[2] != "":
			aligns = append(aligns, "right")
		default:
			aligns = append(aligns, "")
		}
	}
	cells := mdTableCells(head)
	if len(cells) == 0 || len(cells) != len(aligns) {
		return nil
	}
	return &mdTable{cells, aligns}
}

// mdInterruptsParagraph: does a line start a block that ends a paragraph?
func mdInterruptsParagraph(lines []string, i int) bool {
	line := lines[i]
	if mdIndent(line) > 3 {
		return false
	}
	rest := strings.TrimLeft(line, " ")
	if rest == "" || mdThematicBreak(line) || mdFence(line) != nil || mdAtxHeading(line) != nil || rest[0] == '>' || mdTableStart(lines, i) != nil {
		return true
	}
	li := mdListMarker(line)
	return li != nil && !mdBlank(li.content) && (!li.ordered || li.start == 1)
}

// mdEndsContainer: does a line start a block that ends a table body or the lazy continuation of a quote? Any list
// item does.
func mdEndsContainer(line string) bool {
	if mdIndent(line) > 3 {
		return false
	}
	rest := strings.TrimLeft(line, " ")
	return rest == "" || mdThematicBreak(line) || mdFence(line) != nil || mdAtxHeading(line) != nil || rest[0] == '>' || mdListMarker(line) != nil
}

// mdBlocks parses lines into blocks. refs collects the link reference definitions. gap says whether a blank line
// separates two of the blocks.
func mdBlocks(lines []string, refs map[string]mdRef, depth int) (out []mdBlock, gap bool) {
	blankBefore := false
	n := len(lines)
	i := 0
	push := func(b mdBlock) {
		if len(out) > 0 && blankBefore {
			gap = true
		}
		blankBefore = false
		out = append(out, b)
	}
	for i < n {
		line := lines[i]
		if mdBlank(line) {
			blankBefore = true
			i++
			continue
		}
		if mdIndent(line) >= 4 {
			var code []string
			for i < n && (mdBlank(lines[i]) || mdIndent(lines[i]) >= 4) {
				l := lines[i]
				i++
				code = append(code, l[min(4, len(l)):])
			}
			for len(code) > 0 && mdBlank(code[len(code)-1]) {
				code = code[:len(code)-1]
			}
			push(mdBlock{kind: "code", text: strings.Join(code, "\n") + "\n"})
			continue
		}
		if f := mdFence(line); f != nil {
			var code []string
			closed := false
			i++
			for i < n {
				l := lines[i]
				i++
				if closed = mdIsClosingFence(l, f); closed {
					break
				}
				code = append(code, l[min(f.indent, mdIndent(l)):])
			}
			// An unclosed fence runs to the end, without a line break after the last line.
			text := ""
			if len(code) > 0 {
				text = strings.Join(code, "\n")
				if closed {
					text += "\n"
				}
			}
			push(mdBlock{kind: "code", text: text, info: f.info})
			continue
		}
		if h := mdAtxHeading(line); h != nil {
			push(mdBlock{kind: "h", level: h.level, text: h.text})
			i++
			continue
		}
		if mdThematicBreak(line) {
			push(mdBlock{kind: "hr"})
			i++
			continue
		}
		rest := strings.TrimLeft(line, " ")
		if rest[0] == '>' && depth < MD_MAX_NESTING {
			var inner []string
			for i < n {
				l := lines[i]
				if t := strings.TrimLeft(l, " "); mdIndent(l) <= 3 && t != "" && t[0] == '>' {
					t = t[1:]
					switch {
					case strings.HasPrefix(t, " "):
						t = t[1:]
					case strings.HasPrefix(t, "\t"):
						t = "  " + t[1:]
					}
					inner = append(inner, mdExpandIndent(t))
					i++
				} else if !mdBlank(l) && len(inner) > 0 && !mdBlank(inner[len(inner)-1]) && !mdEndsContainer(l) && mdTableStart(lines, i) == nil && mdOpenParagraph(inner) {
					inner = append(inner, mdLazy(l))
					i++
				} else {
					break
				}
			}
			children, _ := mdBlocks(inner, refs, depth+1)
			push(mdBlock{kind: "quote", children: children})
			continue
		}
		if li := mdListMarker(line); li != nil && depth < MD_MAX_NESTING {
			var list mdBlock
			list, i = mdList(lines, i, li, refs, depth)
			push(list)
			continue
		}
		if t := mdTableStart(lines, i); t != nil {
			rows := [][]string{}
			i += 2
			for i < n && mdIndent(lines[i]) <= 3 && !mdEndsContainer(lines[i]) && !strings.HasPrefix(lines[i], "\x00") {
				cells := mdTableCells(lines[i])
				i++
				row := make([]string, len(t.aligns))
				for k := range t.aligns {
					if k < len(cells) {
						row[k] = cells[k]
					}
				}
				rows = append(rows, row)
			}
			push(mdBlock{kind: "table", head: t.head, aligns: t.aligns, rows: rows})
			continue
		}
		// Link reference definitions, as markdown-it: a block of their own, which can't interrupt a paragraph.
		if rest[0] == '[' {
			j := i
			for j < n && !mdBlank(lines[j]) {
				j++
			}
			chunk := strings.Join(lines[i:j], "\n")
			if left := mdTakeReferences(chunk, refs); left != chunk {
				if left == "" {
					i = j
				} else {
					i += strings.Count(chunk[:len(chunk)-len(left)], "\n")
				}
				continue
			}
		}
		// A paragraph or a setext heading.
		para := []string{strings.TrimLeft(strings.TrimLeft(line, " "), "\x00")}
		i++
		heading := 0
		for i < n && !mdBlank(lines[i]) {
			l := lines[i]
			if strings.HasPrefix(l, "\x00") {
				para = append(para, strings.TrimLeft(l, "\x00"))
				i++
				continue
			}
			if m := mdSetextRe.FindStringSubmatch(l); mdIndent(l) <= 3 && m != nil {
				heading = 2
				if m[1][0] == '=' {
					heading = 1
				}
				i++
				break
			}
			if mdInterruptsParagraph(lines, i) {
				break
			}
			para = append(para, strings.TrimLeft(l, " "))
			i++
		}
		text := strings.Join(para, "\n")
		if heading == 0 {
			push(mdBlock{kind: "p", text: strings.TrimRight(text, " \t")})
		} else {
			push(mdBlock{kind: "h", level: heading, text: strings.Trim(text, " \t\n")})
		}
	}
	return out, gap
}

// mdLazy is a lazy continuation line: paragraph text, whatever it looks like. It starts with NUL, which the input
// never contains (markdownHtml() replaces it), so that parsing it again doesn't start a block.
func mdLazy(line string) string {
	return "\x00" + strings.TrimLeft(strings.TrimLeft(line, " "), "\x00")
}

// mdOpenParagraph: whether the last block of the lines would be a paragraph that a lazy line can continue.
func mdOpenParagraph(lines []string) bool {
	blocks, _ := mdBlocks(lines, map[string]mdRef{}, 0)
	return len(blocks) > 0 && mdLastIsParagraph(blocks[len(blocks)-1])
}

func mdLastIsParagraph(block mdBlock) bool {
	var children []mdBlock
	switch block.kind {
	case "p":
		return true
	case "quote":
		children = block.children
	case "list":
		if len(block.items) == 0 {
			return false
		}
		children = block.items[len(block.items)-1]
	default:
		return false
	}
	return len(children) > 0 && mdLastIsParagraph(children[len(children)-1])
}

// mdList is a list starting at line i with the marker first. Returns the block and the next line.
func mdList(lines []string, i int, first *mdMarker, refs map[string]mdRef, depth int) (mdBlock, int) {
	n := len(lines)
	var items [][]mdBlock
	tight := true
	li := first
	for {
		width := li.width
		item := []string{li.content}
		startsBlank := mdBlank(li.content)
		i++
		for i < n {
			l := lines[i]
			if mdBlank(l) {
				if startsBlank && len(item) == 1 {
					break
				}
				item = append(item, "")
				i++
				continue
			}
			if mdIndent(l) >= width {
				item = append(item, l[width:])
				i++
				continue
			}
			// Lazy continuation of a paragraph.
			if !mdBlank(item[len(item)-1]) && !mdInterruptsParagraph(lines, i) && mdListMarker(l) == nil && mdOpenParagraph(item) {
				item = append(item, mdLazy(l))
				i++
				continue
			}
			break
		}
		trailing := 0
		for len(item) > 1 && mdBlank(item[len(item)-1]) {
			item = item[:len(item)-1]
			trailing++
		}
		src := item
		if startsBlank {
			src = item[1:]
		}
		blocks, gap := mdBlocks(src, refs, depth+1)
		if gap {
			tight = false
		}
		items = append(items, blocks)
		var next *mdMarker
		if i < n {
			next = mdListMarker(lines[i])
		}
		if next == nil || next.typ != first.typ || mdThematicBreak(lines[i]) {
			break
		}
		if trailing > 0 {
			tight = false
		}
		li = next
	}
	// Blank lines before the next item; at the end of the list they don't count.
	return mdBlock{kind: "list", ordered: first.ordered, start: first.start, tight: tight, items: items}, i
}

// mdRefLabel matches `[label]` at the start of s: at most 999 bytes, which are no brackets unless escaped. Returns
// the label and the length of the match, or -1. Without dotAll, an escaped line break ends the match (PCRE's `.`).
func mdRefLabel(s string, dotAll bool) (string, int) {
	if !strings.HasPrefix(s, "[") {
		return "", -1
	}
	units := 0
	for i := 1; i < len(s); {
		switch {
		case s[i] == ']':
			return s[1:i], i + 1
		case s[i] == '[' || units == 999:
			return "", -1
		case s[i] == '\\' && i+1 < len(s) && (dotAll || s[i+1] != '\n'):
			i += 2
		case s[i] == '\\':
			return "", -1
		default:
			i++
		}
		units++
	}
	return "", -1
}

// isSpaceByte is PCRE's \s without the u flag.
func isSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\x0b'
}

// mdRefDest matches what follows `[label]` in a definition: `:`, optional whitespace with at most one line break,
// and the destination (`<…>` or a run of non-space characters). Returns the destination and the end, or -1.
func mdRefDest(s string, at int) (string, int) {
	if at >= len(s) || s[at] != ':' {
		return "", -1
	}
	p := at + 1
	for p < len(s) && (s[p] == ' ' || s[p] == '\t') {
		p++
	}
	if p < len(s) && s[p] == '\n' {
		p++
	}
	for p < len(s) && (s[p] == ' ' || s[p] == '\t') {
		p++
	}
	if p >= len(s) {
		return "", -1
	}
	if s[p] == '<' {
		for q := p + 1; q < len(s); q++ {
			switch {
			case s[q] == '>':
				return s[p : q+1], q + 1
			case s[q] == '\\' && q+1 < len(s):
				q++
			case s[q] == '<' || s[q] == '\n' || s[q] == '\\':
				// `<` doesn't start a plain destination either.
				return "", -1
			}
		}
		return "", -1
	}
	q := p
	for q < len(s) && !isSpaceByte(s[q]) {
		q++
	}
	return s[p:q], q
}

// mdTakeReferences removes the link reference definitions at the start of a paragraph into refs; returns the rest.
func mdTakeReferences(text string, refs map[string]mdRef) string {
	for text != "" && text[0] == '[' {
		label, end := mdRefLabel(text, true)
		if end < 0 || strings.Trim(label, phpTrimChars) == "" {
			break
		}
		raw, stop := mdRefDest(text, end)
		if stop < 0 {
			break
		}
		dest := raw
		if raw[0] == '<' {
			dest = raw[1 : len(raw)-1]
		} else if !mdBalancedParens(dest) {
			break
		}
		rest := text[stop:]
		// An optional title after whitespace, then the end of the line.
		title := ""
		if t := mdRefTitleRe.FindStringSubmatch(rest); t != nil && mdRefStartWsRe.MatchString(rest) {
			rest = rest[len(t[0]):]
			title = mdUnescape(t[1][1 : len(t[1])-1])
		} else if loc := mdRefEolRe.FindStringIndex(rest); loc != nil {
			rest = rest[loc[1]:]
		} else {
			break
		}
		key := mdNormalizeLabel(label)
		if _, ok := refs[key]; !ok {
			refs[key] = mdRef{mdUnescape(dest), title}
		}
		text = rest
	}
	return text
}

func mdBalancedParens(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(':
			if depth++; depth > 32 {
				return false
			}
		case ')':
			if depth--; depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

func mdNormalizeLabel(label string) string {
	s := mdLabelSpaceRe.ReplaceAllString(strings.Trim(label, phpTrimChars), " ")
	// mb_strtoupper() maps ß to SS, as Unicode's full case mapping does.
	return strings.NewReplacer("ß", "SS", "ẞ", "SS").Replace(strings.ToUpper(strings.ToLower(s)))
}

// --- Rendering -----------------------------------------------------------------------------------

func mdRenderBlocks(blocks []mdBlock, refs map[string]mdRef, tight bool) string {
	var out strings.Builder
	prevHidden := false
	for _, b := range blocks {
		// As markdown-it: a line break between a hidden paragraph and a block other than code.
		if prevHidden && b.kind != "p" && b.kind != "code" {
			out.WriteString("\n")
		}
		prevHidden = false
		switch b.kind {
		case "p":
			if tight {
				out.WriteString(mdInline(b.text, refs))
				prevHidden = true
			} else {
				out.WriteString("<p>" + mdInline(b.text, refs) + "</p>\n")
			}
		case "h":
			l := strconv.Itoa(b.level)
			out.WriteString("<h" + l + ">" + mdInline(b.text, refs) + "</h" + l + ">\n")
		case "hr":
			out.WriteString("<hr>\n")
		case "code":
			lang := ""
			if b.info != "" {
				lang = mdInfoSplitRe.Split(mdUnescape(b.info), -1)[0]
			}
			class := ""
			if lang != "" {
				class = ` class="language-` + mdEsc(lang) + `"`
			}
			out.WriteString("<pre><code" + class + ">" + mdEsc(b.text) + "</code></pre>\n")
		case "quote":
			inner := mdRenderBlocks(b.children, refs, false)
			if inner != "" {
				inner = "\n" + inner
			}
			out.WriteString("<blockquote>" + inner + "</blockquote>\n")
		case "list":
			tag := "ul"
			if b.ordered {
				tag = "ol"
			}
			out.WriteString("<" + tag)
			if b.ordered && b.start != 1 {
				out.WriteString(` start="` + strconv.Itoa(b.start) + `"`)
			}
			out.WriteString(">\n")
			for _, item := range b.items {
				inner := mdRenderBlocks(item, refs, b.tight)
				sep := "\n"
				if inner == "" || b.tight && len(item) > 0 && item[0].kind == "p" {
					sep = ""
				}
				out.WriteString("<li>" + sep + inner + "</li>\n")
			}
			out.WriteString("</" + tag + ">\n")
		case "table":
			cell := func(tag, text, align string) string {
				style := ""
				if align != "" {
					style = ` style="text-align:` + align + `"`
				}
				return "<" + tag + style + ">" + mdInline(text, refs) + "</" + tag + ">\n"
			}
			out.WriteString("<table>\n<thead>\n<tr>\n")
			for k, t := range b.head {
				out.WriteString(cell("th", t, b.aligns[k]))
			}
			out.WriteString("</tr>\n</thead>\n")
			if len(b.rows) > 0 {
				out.WriteString("<tbody>\n")
				for _, r := range b.rows {
					out.WriteString("<tr>\n")
					for k, t := range r {
						out.WriteString(cell("td", t, b.aligns[k]))
					}
					out.WriteString("</tr>\n")
				}
				out.WriteString("</tbody>\n")
			}
			out.WriteString("</table>\n")
		}
	}
	return out.String()
}

// --- Inlines -------------------------------------------------------------------------------------

// mdUnescape resolves backslash escapes and entities, as in link destinations and info strings.
func mdUnescape(s string) string {
	return mdUnescapeRe.ReplaceAllStringFunc(s, func(m string) string {
		if m[0] == '\\' {
			return m[1:]
		}
		if e, ok := mdEntity(m[1 : len(m)-1]); ok {
			return e
		}
		return m
	})
}

// mdEntity is the character of an entity (without & and ;); ok is false if it is none.
func mdEntity(e string) (string, bool) {
	if e[0] == '#' {
		var code int64
		if e[1] == 'x' || e[1] == 'X' {
			code, _ = strconv.ParseInt(e[2:], 16, 64)
		} else {
			code, _ = strconv.ParseInt(e[1:], 10, 64)
		}
		valid := !(code >= 0xD800 && code <= 0xDFFF || code >= 0xFDD0 && code <= 0xFDEF || code&0xFFFF == 0xFFFF || code&0xFFFE == 0xFFFE ||
			code <= 8 || code == 0x0B || code >= 0x0E && code <= 0x1F || code >= 0x7F && code <= 0x9F || code > 0x10FFFF)
		if !valid {
			code = 0xFFFD
		}
		return string(rune(code)), true
	}
	return htmlNamedEntity(e)
}

// htmlNamedEntity is the text of a named HTML5 entity (without & and ;), as html_entity_decode() decodes it; ok is
// false for an unknown name. html.UnescapeString() also decodes a known prefix of a longer name, which is no match.
func htmlNamedEntity(name string) (string, bool) {
	raw := "&" + name + ";"
	c := html.UnescapeString(raw)
	if c == raw || name != "semi" && strings.HasSuffix(c, ";") {
		return "", false
	}
	return c, true
}

// mdNormalizeUrl is a link destination as markdown-it writes it: percent-encoded, existing escapes kept.
func mdNormalizeUrl(u string) string {
	if m := mdIdnUrlRe.FindStringSubmatch(u); m != nil && strings.IndexFunc(m[2], func(r rune) bool { return r > 0x7f }) >= 0 {
		if host, err := mdIdnaConverter.ToASCII(strings.ToLower(m[2])); err == nil {
			u = m[1] + host + m[3]
		}
	}
	const allowed = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789;/?:@&=+$,-_.!~*'()#"
	var b strings.Builder
	for i := 0; i < len(u); i++ {
		c := u[i]
		switch {
		case c == '%' && i+2 < len(u) && isHex(u[i+1]) && isHex(u[i+2]):
			b.WriteString(u[i : i+3])
			i += 2
		case c != '%' && strings.IndexByte(allowed, c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return b.String()
}

func mdValidUrl(u string) bool {
	l := strings.ToLower(strings.Trim(u, phpTrimChars))
	return !mdBadSchemeRe.MatchString(l) || mdDataImageRe.MatchString(l)
}

// mdNode is an inline node: text (v), rendered HTML (v), or an element (em, strong, s, a, img) with children c and
// href or src.
type mdNode struct {
	t     string
	v     string
	href  string
	src   string
	title string
	c     []*mdNode
}

// mdDelim is an emphasis delimiter run (CommonMark's delimiter stack).
type mdDelim struct {
	ch          byte
	node        *mdNode
	count, orig int
	open, close bool
	run         int
	lone        *mdNode
}

type mdBracket struct {
	node   *mdNode
	image  bool
	active bool
	delims int
	pos    int
}

// mdIsWs: whitespace for the flanking rules (PCRE's \s with Unicode properties, and the spaces markdown-it adds).
func mdIsWs(r rune) bool {
	return unicode.IsSpace(r) || r == 0x1680 || r >= 0x2000 && r <= 0x200a || r == 0x202f || r == 0x205f || r == 0x3000 || r == 0xa0
}

// mdIsPunct: Unicode punctuation and symbols.
func mdIsPunct(r rune) bool {
	return unicode.IsPunct(r) || unicode.IsSymbol(r)
}

// spanOf is the length of the run of c at i (strspn()).
func spanOf(s string, c byte, i int) int {
	j := i
	for j < len(s) && s[j] == c {
		j++
	}
	return j - i
}

// indexNode is the position of a node in a list (by identity), or -1.
func indexNode(nodes []*mdNode, n *mdNode) int {
	for i, x := range nodes {
		if x == n {
			return i
		}
	}
	return -1
}

// spliceNodes is array_splice(): it replaces count nodes at i with repl, in a new slice.
func spliceNodes(nodes []*mdNode, i, count int, repl ...*mdNode) []*mdNode {
	out := make([]*mdNode, 0, len(nodes)-count+len(repl))
	out = append(out, nodes[:i]...)
	out = append(out, repl...)
	return append(out, nodes[i+count:]...)
}

func spliceDelims(d []*mdDelim, i, count int) []*mdDelim {
	out := make([]*mdDelim, 0, len(d)-count)
	out = append(out, d[:i]...)
	return append(out, d[i+count:]...)
}

// mdInline renders inline content as HTML.
func mdInline(text string, refs map[string]mdRef) string {
	var nodes []*mdNode
	var delims []*mdDelim
	var brackets []*mdBracket
	text = strings.TrimRight(text, " \t")
	n := len(text)
	buf := ""
	flush := func() {
		if buf != "" {
			nodes = append(nodes, &mdNode{t: "text", v: buf})
			buf = ""
		}
	}
	i := 0
	for i < n {
		c := text[i]
		if c == '\\' {
			if i+1 < n && text[i+1] == '\n' {
				flush()
				nodes = append(nodes, &mdNode{t: "html", v: "<br>\n"})
				i += 2
				for i < n && text[i] == ' ' {
					i++
				}
				continue
			}
			if i+1 < n && strings.IndexByte(MD_PUNCT, text[i+1]) >= 0 {
				buf += text[i+1 : i+2]
				i += 2
				continue
			}
			buf += `\`
			i++
			continue
		}
		if c == '\n' {
			trimmed := strings.TrimRight(buf, " ")
			trail := len(buf) - len(trimmed)
			buf = trimmed
			flush()
			v := "\n"
			if trail >= 2 {
				v = "<br>\n"
			}
			nodes = append(nodes, &mdNode{t: "html", v: v})
			i++
			for i < n && text[i] == ' ' {
				i++
			}
			continue
		}
		if c == '`' {
			run := spanOf(text, '`', i)
			j := i + run
			found := -1
			fence := strings.Repeat("`", run)
			for {
				k := strings.Index(text[j:], fence)
				if k < 0 {
					break
				}
				k += j
				l := spanOf(text, '`', k)
				if l == run {
					found = k
					break
				}
				j = k + l
			}
			if found < 0 {
				buf += fence
				i += run
				continue
			}
			code := strings.ReplaceAll(text[i+run:found], "\n", " ")
			if len(code) > 2 && code[0] == ' ' && code[len(code)-1] == ' ' && strings.Trim(code, " ") != "" {
				code = code[1 : len(code)-1]
			}
			flush()
			nodes = append(nodes, &mdNode{t: "html", v: "<code>" + mdEsc(code) + "</code>"})
			i = found + run
			continue
		}
		if c == '&' {
			if m := mdEntityRe.FindStringSubmatch(text[i:min(n, i+40)]); m != nil {
				if e, ok := mdEntity(m[1]); ok {
					buf += e
					i += len(m[0])
					continue
				}
			}
		}
		if c == '<' {
			var m []string
			href := ""
			if m = mdAutoLinkRe.FindStringSubmatch(text[i:]); m != nil {
				href = mdNormalizeUrl(m[1])
			} else if m = mdEmailLinkRe.FindStringSubmatch(text[i:]); m != nil {
				href = mdNormalizeUrl("mailto:" + m[1])
			}
			if m != nil && mdValidUrl(href) {
				flush()
				nodes = append(nodes, &mdNode{t: "a", href: href, c: []*mdNode{{t: "text", v: m[1]}}})
				i += len(m[0])
				continue
			}
		}
		if c == '*' || c == '_' || c == '~' {
			run := spanOf(text, c, i)
			if c == '~' && run < 2 {
				buf += strings.Repeat("~", run)
				i += run
				continue
			}
			before, after := '\n', '\n'
			if i > 0 {
				before, _ = utf8.DecodeLastRuneInString(text[:i])
			}
			if i+run < n {
				after, _ = utf8.DecodeRuneInString(text[i+run:])
			}
			left := !mdIsWs(after) && (!mdIsPunct(after) || mdIsWs(before) || mdIsPunct(before))
			right := !mdIsWs(before) && (!mdIsPunct(before) || mdIsWs(after) || mdIsPunct(after))
			open, close := left, right
			if c == '_' {
				open = left && (!right || mdIsPunct(before))
				close = right && (!left || mdIsPunct(after))
			}
			flush()
			i += run
			// As markdown-it: a run of tildes is pairs, each a delimiter, after a single one if the run is odd.
			// Delimiters of one run never pair with each other.
			if c == '~' {
				var lone *mdNode
				if run%2 == 1 {
					lone = &mdNode{t: "text", v: "~"}
					nodes = append(nodes, lone)
					run--
				}
				for k := 0; k < run; k += 2 {
					node := &mdNode{t: "text", v: "~~"}
					nodes = append(nodes, node)
					delims = append(delims, &mdDelim{ch: '~', node: node, count: 2, orig: 2, open: open, close: close, run: i, lone: lone})
				}
			} else {
				node := &mdNode{t: "text", v: strings.Repeat(string(c), run)}
				nodes = append(nodes, node)
				delims = append(delims, &mdDelim{ch: c, node: node, count: run, orig: run, open: open, close: close, run: i})
			}
			continue
		}
		if c == '[' || c == '!' && i+1 < n && text[i+1] == '[' {
			flush()
			image := c == '!'
			v, w := "[", 1
			if image {
				v, w = "![", 2
			}
			node := &mdNode{t: "text", v: v}
			nodes = append(nodes, node)
			brackets = append(brackets, &mdBracket{node: node, image: image, active: true, delims: len(delims), pos: i + w})
			i += w
			continue
		}
		if c == ']' {
			flush()
			var opener *mdBracket
			if len(brackets) > 0 {
				opener = brackets[len(brackets)-1]
				brackets = brackets[:len(brackets)-1]
			}
			if opener == nil || !opener.active {
				buf += "]"
				i++
				continue
			}
			label := text[opener.pos:i]
			dest, end, title, ok := mdLinkTail(text, i+1, label, refs)
			if !ok {
				buf += "]"
				i++
				continue
			}
			at := indexNode(nodes, opener.node)
			children := append([]*mdNode{}, nodes[at+1:]...)
			inner := append([]*mdDelim{}, delims[opener.delims:]...)
			delims = delims[:opener.delims:opener.delims]
			children = mdEmphasis(children, inner)
			nodes = nodes[:at:at]
			if opener.image {
				nodes = append(nodes, &mdNode{t: "img", src: dest, title: title, c: children})
			} else {
				nodes = append(nodes, &mdNode{t: "a", href: dest, title: title, c: children})
				for _, b := range brackets {
					if !b.image {
						b.active = false
					}
				}
			}
			i = end
			continue
		}
		buf += text[i : i+1]
		i++
	}
	flush()
	return mdRenderInline(mdEmphasis(nodes, delims))
}

// mdLinkTail is what follows the `]` of a link at byte pos: an inline destination, or a reference. Returns the
// normalized destination, the position after the link and the title; ok is false if there is no link.
func mdLinkTail(text string, pos int, label string, refs map[string]mdRef) (dest string, end int, title string, ok bool) {
	n := len(text)
	spaces := func(p int) int {
		q := p
		for q < n && (text[q] == ' ' || text[q] == '\t' || text[q] == '\n') {
			q++
		}
		return q - p
	}
	if pos < n && text[pos] == '(' {
		p := pos + 1
		p += spaces(p)
		raw := ""
		good := true
		if p < n && text[p] == '<' {
			if m := mdPointyDestRe.FindStringSubmatch(text[p:]); m != nil {
				raw = m[1]
				p += len(m[0])
			} else {
				good = false
			}
		} else {
			start := p
			depth := 0
		scan:
			for p < n {
				ch := text[p]
				switch {
				case ch == '\\' && p+1 < n && strings.IndexByte(MD_PUNCT, text[p+1]) >= 0:
					p += 2
					continue
				case ch <= 0x20 || ch == 0x7f:
					break scan
				case ch == '(':
					if depth++; depth > 32 {
						break scan
					}
				case ch == ')':
					if depth == 0 {
						depth--
						break scan
					}
					depth--
				}
				p++
			}
			raw = text[start:p]
			if depth > 0 {
				good = false
			}
		}
		if good {
			href := mdNormalizeUrl(mdUnescape(raw))
			if mdValidUrl(href) {
				q := p + spaces(p)
				t := ""
				if q > p && q < n {
					if m := mdLinkTitleRe.FindString(text[q:]); m != "" {
						t = mdUnescape(m[1 : len(m)-1])
						q += len(m) + spaces(q+len(m))
					}
				}
				if q < n && text[q] == ')' {
					return href, q + 1, t, true
				}
			}
		}
	}
	// A reference: full ([text][label]), collapsed ([text][]) or shortcut ([text]).
	ref := label
	end = pos
	if pos < n && text[pos] == '[' {
		if l, e := mdRefLabel(text[pos:], false); e >= 0 {
			if strings.Trim(l, phpTrimChars) != "" {
				ref = l
			}
			end = pos + e
		}
	}
	r, found := refs[mdNormalizeLabel(ref)]
	if strings.Trim(ref, phpTrimChars) == "" || !found {
		return "", pos, "", false
	}
	href := mdNormalizeUrl(r.href)
	if !mdValidUrl(href) {
		return "", pos, "", false
	}
	return href, end, r.title, true
}

// mdEmphasis processes the delimiters (CommonMark "process emphasis") of the nodes; returns the nodes with em,
// strong and s.
func mdEmphasis(nodes []*mdNode, delims []*mdDelim) []*mdNode {
	bottom := map[string]int{}
	k := 0
	for k < len(delims) {
		closer := delims[k]
		if !closer.close {
			k++
			continue
		}
		openBit := "0"
		if closer.open {
			openBit = "1"
		}
		key := string(closer.ch) + openBit + strconv.Itoa(closer.orig%3)
		found := -1
		for j := k - 1; j >= bottom[key]; j-- {
			o := delims[j]
			if o.ch != closer.ch || !o.open || o.run == closer.run {
				continue
			}
			if o.ch != '~' && (o.close || closer.open) && (o.orig+closer.orig)%3 == 0 && !(o.orig%3 == 0 && closer.orig%3 == 0) {
				continue
			}
			found = j
			break
		}
		if found < 0 {
			bottom[key] = k
			if !closer.open {
				delims = spliceDelims(delims, k, 1)
				continue
			}
			k++
			continue
		}
		opener := delims[found]
		use := 1
		if closer.ch == '~' || closer.count >= 2 && opener.count >= 2 {
			use = 2
		}
		tag := "em"
		switch {
		case closer.ch == '~':
			tag = "s"
		case use == 2:
			tag = "strong"
		}
		opener.count -= use
		closer.count -= use
		opener.node.v = opener.node.v[:len(opener.node.v)-use]
		closer.node.v = closer.node.v[use:]
		a := indexNode(nodes, opener.node)
		b := indexNode(nodes, closer.node)
		el := &mdNode{t: tag, c: append([]*mdNode{}, nodes[a+1:b]...)}
		var after []*mdNode
		// markdown-it moves the single tilde of an odd closing run after the </s>.
		if closer.lone != nil && len(el.c) > 0 && el.c[len(el.c)-1] == closer.lone {
			after = append(after, el.c[len(el.c)-1])
			el.c = el.c[:len(el.c)-1]
		}
		nodes = spliceNodes(nodes, a+1, b-a-1, append([]*mdNode{el}, after...)...)
		// Delimiters between them are done.
		delims = spliceDelims(delims, found+1, k-found-1)
		k = found + 1
		if opener.count == 0 {
			delims = spliceDelims(delims, found, 1)
			k--
			nodes = spliceNodes(nodes, indexNode(nodes, opener.node), 1)
		}
		if closer.count == 0 {
			delims = spliceDelims(delims, k, 1)
			nodes = spliceNodes(nodes, indexNode(nodes, closer.node), 1)
		}
	}
	return nodes
}

func mdRenderInline(nodes []*mdNode) string {
	var out strings.Builder
	for _, node := range nodes {
		switch node.t {
		case "text":
			out.WriteString(mdEsc(node.v))
		case "html":
			out.WriteString(node.v)
		case "a":
			out.WriteString(`<a href="` + mdEsc(node.href) + `"` + mdTitle(node) + ">" + mdRenderInline(node.c) + "</a>")
		case "img":
			out.WriteString(`<img src="` + mdEsc(node.src) + `" alt="` + mdEsc(mdPlainText(node.c)) + `"` + mdTitle(node) + ">")
		default:
			out.WriteString("<" + node.t + ">" + mdRenderInline(node.c) + "</" + node.t + ">")
		}
	}
	return out.String()
}

func mdTitle(node *mdNode) string {
	if node.title == "" {
		return ""
	}
	return ` title="` + mdEsc(node.title) + `"`
}

// mdPlainText is the text of nodes, for the alt text of images.
func mdPlainText(nodes []*mdNode) string {
	var out strings.Builder
	for _, node := range nodes {
		switch node.t {
		case "text":
			out.WriteString(node.v)
		case "html":
			if strings.HasPrefix(node.v, "<code>") {
				out.WriteString(phpEntityDecode(strings.TrimSuffix(strings.TrimPrefix(node.v, "<code>"), "</code>")))
			} else {
				out.WriteString("\n")
			}
		default:
			out.WriteString(mdPlainText(node.c))
		}
	}
	return out.String()
}
