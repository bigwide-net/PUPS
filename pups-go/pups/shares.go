package pups

// Shares, quotes and links (Sharing and Linking): the links to feed items in a post's HTML (`data-feed-href`), with the
// kind of the card they are in, and the count of the verified sharing posts of each post of the owner's kept feeds,
// which the items carry in `_shares`. The mention endpoint (mentions.go) verifies them.
//
// Every post that was shared has one record, a JSON file in the owner's private area, like the reactions':
// `/pups/private/shares/<feed path without .json>/<index>.json`, e.g. /pups/private/shares/feed/47.json. It holds the
// sources that link to the post (`sources`), and `capped: true` once SHARE_LIMIT of them were counted: from then on
// the post takes no more shares, and its count stays "100+" (Feed Submissions "Capped counts"). The feeds publish only
// the counts.

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

const SHARES_DIR = "/pups/private/shares"

// SHARE_LIMIT: shares are counted up to this many; then the count is "100+", and the post takes no more.
const SHARE_LIMIT = 100

// CARD_ELEMENTS are the elements that can be cards: `blockquote`, and `div` and `aside`, which readers accept too
// (Sharing and Linking "The patterns").
var CARD_ELEMENTS = []string{"blockquote", "div", "aside"}

var shareTagRe = regexp.MustCompile(`(?s)<!--.*?-->|<(/?)([a-zA-Z][\w-]*)((?:[^>"']|"[^"]*"|'[^']*')*)>`)

// tagAttribute is the value of the attribute name in the attributes of a tag, decoded; "" if it has none.
func tagAttribute(attrs, name string) string {
	re := regexp.MustCompile(`(?i)(?:^|\s)` + regexp.QuoteMeta(name) + `\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	m := re.FindStringSubmatch(attrs)
	if m == nil {
		return ""
	}
	return html.UnescapeString(m[1] + m[2] + m[3])
}

// cardKind is the kind of a card element by its classes (Sharing and Linking "The marker class"); "" if it is no card.
func cardKind(class string) string {
	c := strings.Fields(class)
	switch {
	case !contains(c, "sharing-card") || !contains(c, "h-cite"):
		return ""
	case contains(c, "u-repost-of"):
		return "share"
	case contains(c, "u-quotation-of"):
		return "quote"
	}
	return "link"
}

// ShareLink is a link to a feed item in a post's HTML, and the kind of the card it is in: "share", "quote" or "link".
type ShareLink struct {
	Href string `json:"href"`
	Kind string `json:"kind"`
}

// shareLinks are every `a` with `data-feed-href` in a post's HTML (Sharing and Linking "Links to feeds and feed
// items"), in document order, with the kind of the nearest card that encloses it: `share` for `u-repost-of`, `quote`
// for `u-quotation-of`, `link` for a link card, a plain link, or one in an `h-cite` without the marker `sharing-card`.
// A small tag scanner, enough for the patterns of Sharing and Linking.
func shareLinks(s string) []ShareLink {
	out := []ShareLink{}
	type open struct{ name, kind string }
	stack := []open{}
	for _, t := range shareTagRe.FindAllStringSubmatch(s, -1) {
		if t[2] == "" {
			continue
		}
		closing, name, attrs := t[1] != "", strings.ToLower(t[2]), t[3]
		switch {
		case closing:
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].name == name {
					stack = stack[:i]
					break
				}
			}
		case name == "a":
			if href := strings.Trim(tagAttribute(attrs, "data-feed-href"), phpTrim); href != "" {
				kind := "link"
				for i := len(stack) - 1; i >= 0; i-- {
					if stack[i].kind != "" {
						kind = stack[i].kind
						break
					}
				}
				out = append(out, ShareLink{href, kind})
			}
		case contains(CARD_ELEMENTS, name) && !strings.HasSuffix(strings.Trim(attrs, phpTrim), "/"):
			stack = append(stack, open{name, cardKind(tagAttribute(attrs, "class"))})
		}
	}
	return out
}

// shareKind is the kind of a post's links (shareLinks()) to target: a share or quote wins over a link (Sharing and
// Linking "Receiving"). "" without one.
func shareKind(links []ShareLink, target string) string {
	kinds := []string{}
	for _, l := range links {
		if sameRef(l.Href, target) {
			kinds = append(kinds, l.Kind)
		}
	}
	switch {
	case contains(kinds, "share"):
		return "share"
	case contains(kinds, "quote"):
		return "quote"
	case len(kinds) > 0:
		return kinds[0]
	}
	return ""
}

// sharesPath is the record of the post index of the feed file feedPath.
func sharesPath(feedPath string, index int64) string {
	return fmt.Sprintf("%s%s/%d.json", SHARES_DIR, feedPath[:len(feedPath)-5], index)
}

// ShareRecord is a stored record: the sources (once each), and whether it is capped.
type ShareRecord struct {
	Sources []string `json:"sources"`
	Capped  bool     `json:"capped,omitempty"`
}

// readShares is a stored record; an empty one if there is none, or it can't be read.
func readShares(ctx *Ctx, path string) ShareRecord {
	var doc obj
	if text := ctx.Files.Read(path); text != nil {
		v, _ := jsonDecodeString(*text)
		doc = asObj(v)
	}
	sources := []string{}
	for _, s := range asList(doc["sources"]) {
		if x, ok := s.(string); ok && x != "" && !contains(sources, x) {
			sources = append(sources, x)
		}
	}
	return ShareRecord{Sources: sources, Capped: doc["capped"] == true || len(sources) >= SHARE_LIMIT}
}

// writeShares writes a record, or deletes it if it holds nothing any more. Under the storage lock.
func writeShares(ctx *Ctx, path string, record ShareRecord) {
	if len(record.Sources) == 0 && !record.Capped {
		if ctx.Files.Stat(path) != nil {
			ctx.Files.Delete(path)
		}
		return
	}
	if record.Sources == nil {
		record.Sources = []string{}
	}
	text := jsonPretty(record)
	checkQuota(ctx, map[string]string{path: text})
	ctx.Files.Write(path, text)
}

// sharedPost is the post of a kept feed that target names, as commentThread() finds it; nil for anything else, also
// for a comment.
func sharedPost(ctx *Ctx, target string) *CommentThreadResult {
	if thread := commentThread(ctx, target); thread != nil && thread.Depth == 1 {
		return thread
	}
	return nil
}

// sharesValue is an item's `_shares` for count sharing posts: "100+" from SHARE_LIMIT on; nil for none.
func sharesValue(count int64) obj {
	switch {
	case count == 0:
		return nil
	case count >= SHARE_LIMIT:
		return obj{"count": fmt.Sprintf("%d+", SHARE_LIMIT)}
	}
	return obj{"count": count}
}

// setShares sets or removes an item's `_shares`.
func setShares(item obj, shares obj) {
	if shares != nil {
		item["_shares"] = shares
	} else {
		delete(item, "_shares")
	}
}

// changeShares counts source as a sharing post of target, a post of a kept feed, or with add false no longer, and
// writes the post's `_shares`, under the storage lock. Each source counts once. Once SHARE_LIMIT sources were
// counted, the record is capped for good: a new source is refused ("capped"), removed ones still leave it, and the
// count stays "100+". Returns, as pups-php, whether the record changed (true or false), "capped", or nil if target
// isn't a post of a kept feed.
func changeShares(ctx *Ctx, target, source string, add bool) any {
	return lockedFiles(ctx.Files, func() any {
		thread := sharedPost(ctx, target)
		if thread == nil {
			return nil
		}
		path := sharesPath(thread.Path, thread.Index)
		record := readShares(ctx, path)
		if contains(record.Sources, source) == add {
			return false
		}
		if add && record.Capped {
			return "capped"
		}
		if add {
			record.Sources = append(record.Sources, source)
		} else {
			kept := []string{}
			for _, s := range record.Sources {
				if s != source {
					kept = append(kept, s)
				}
			}
			record.Sources = kept
		}
		record.Capped = record.Capped || len(record.Sources) >= SHARE_LIMIT
		// The record first: the count follows from it.
		writeShares(ctx, path, record)
		count := int64(len(record.Sources))
		if record.Capped {
			count = SHARE_LIMIT
		}
		thread.Feed.SetShareCounts(rcvStr(itemId(thread.Post)), count)
		thread.Feed.Commit()
		return true
	})
}
