package pups

// Reactions: the emoji a feed takes (`_submissions.policies.reactions`), what a submission to such a feed is
// (a reaction, the removal of one, or a comment), and which account gave which reaction, with the counts that the
// items carry in `_reactions`. Reactions are counted only in the owner's kept feeds, whose items this server writes.
//
// Every post that has reactions, to itself or to its comments, has one record, a JSON file in the owner's private
// area: `/pups/private/reactions/<feed path without .json>/<index>.json`, e.g. /pups/private/reactions/feed/47.json.
// It holds the reactions to the post (`post`) and to each comment (`comments`, by comment id), by account (the host
// of the socialspec account), each with the submission it came from, so that deleting that submission removes it.
// The feeds publish only the counts.

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const REACTIONS_SPEC = "https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md#reactions"
const REACTIONS_DIR = "/pups/private/reactions"

// MAX_REACTIONS (Reactions "Few"): readers show at most this many, and this server takes no more.
const MAX_REACTIONS = 20

var (
	reactionVariantRe = regexp.MustCompile(`[\x{FE0E}\x{FE0F}\x{1F3FB}-\x{1F3FF}]`)
	allSpaceRe        = regexp.MustCompile(`^\s+$`)
)

// graphemes are the user-perceived characters of a text (Unicode UAX #29 extended grapheme clusters, as PCRE's
// `\X`): a base with its combining marks, variation selectors, skin tone modifiers and tags, emoji ZWJ sequences,
// pairs of regional indicators (flags), Hangul syllables of jamo, and CR LF. Invalid UTF-8 counts byte by byte.
func graphemes(s string) []string {
	out := []string{}
	for start := 0; start < len(s); {
		end := start
		prev, size := utf8.DecodeRuneInString(s[end:])
		end += size
		// Whether the cluster so far is an emoji followed by extends (GB11), and the regional indicators in a row (GB12).
		pict, ri := isPictographic(prev), 0
		if isRegional(prev) {
			ri = 1
		}
		for end < len(s) {
			r, n := utf8.DecodeRuneInString(s[end:])
			if !graphemeJoins(prev, r, pict, ri) {
				break
			}
			switch {
			case isRegional(r):
				ri++
			case isPictographic(r):
				pict = true
			case r != 0x200D && !isGraphemeExtend(r):
				pict = false
			}
			prev, end = r, end+n
		}
		out = append(out, s[start:end])
		start = end
	}
	return out
}

// graphemeJoins: is there no cluster boundary between prev and r (UAX #29 GB3-GB13, without GB9b and GB9c)?
func graphemeJoins(prev, r rune, pict bool, ri int) bool {
	switch {
	case prev == '\r' && r == '\n':
		return true
	case isGraphemeControl(prev) || isGraphemeControl(r):
		return false
	case isHangulL(prev) && (isHangulL(r) || isHangulV(r) || isHangulLV(r) || isHangulLVT(r)),
		(isHangulLV(prev) || isHangulV(prev)) && (isHangulV(r) || isHangulT(r)),
		(isHangulLVT(prev) || isHangulT(prev)) && isHangulT(r):
		return true
	case isGraphemeExtend(r) || r == 0x200D || unicode.Is(unicode.Mc, r):
		return true
	case prev == 0x200D && pict && isPictographic(r):
		return true
	case isRegional(prev) && isRegional(r):
		return ri%2 == 1
	}
	return false
}

func isGraphemeControl(r rune) bool {
	return r == utf8.RuneError || r != 0x200C && r != 0x200D && (unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) ||
		unicode.Is(unicode.Cf, r) && !(r >= 0xE0020 && r <= 0xE007F))
}

func isGraphemeExtend(r rune) bool {
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || r == 0x200C || r >= 0x1F3FB && r <= 0x1F3FF ||
		r >= 0xE0020 && r <= 0xE007F || r == 0xFF9E || r == 0xFF9F
}

func isRegional(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

// isPictographic approximates Extended_Pictographic: the emoji blocks and the older symbols that are emoji.
func isPictographic(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF && !isRegional(r) && !(r >= 0x1F3FB && r <= 0x1F3FF), r >= 0x1FC00 && r <= 0x1FFFD,
		r >= 0x2600 && r <= 0x27BF, r >= 0x2194 && r <= 0x2199, r >= 0x23E9 && r <= 0x23FA, r >= 0x2B05 && r <= 0x2B07:
		return true
	}
	return contains([]rune{0xA9, 0xAE, 0x203C, 0x2049, 0x2122, 0x2139, 0x21A9, 0x21AA, 0x231A, 0x231B, 0x2328, 0x2388, 0x23CF, 0x24C2,
		0x25AA, 0x25AB, 0x25B6, 0x25C0, 0x25FB, 0x25FC, 0x25FD, 0x25FE, 0x2934, 0x2935, 0x2B1B, 0x2B1C, 0x2B50, 0x2B55, 0x3030, 0x303D, 0x3297, 0x3299}, r)
}

func isHangulL(r rune) bool   { return r >= 0x1100 && r <= 0x115F || r >= 0xA960 && r <= 0xA97C }
func isHangulV(r rune) bool   { return r >= 0x1160 && r <= 0x11A7 || r >= 0xD7B0 && r <= 0xD7C6 }
func isHangulT(r rune) bool   { return r >= 0x11A8 && r <= 0x11FF || r >= 0xD7CB && r <= 0xD7FB }
func isHangulLV(r rune) bool  { return r >= 0xAC00 && r <= 0xD7A3 && (r-0xAC00)%28 == 0 }
func isHangulLVT(r rune) bool { return r >= 0xAC00 && r <= 0xD7A3 && (r-0xAC00)%28 != 0 }

// reactionKey is a reaction as compared (Reactions "Comparing emoji"): without variation selectors and skin tone
// modifiers.
func reactionKey(s string) string {
	return reactionVariantRe.ReplaceAllString(s, "")
}

// reactionList are the reactions of a `reactions` policy, in its order: each grapheme cluster one, whitespace
// ignored, and a repeated one (also in another spelling) only once. Empty for a missing policy, a value that isn't
// a string, or an empty one.
func reactionList(policy any) []string {
	out := []string{}
	s, ok := policy.(string)
	if !ok || !isUtf8(s) {
		return out
	}
	seen := map[string]bool{}
	for _, g := range graphemes(s) {
		key := reactionKey(g)
		if strings.Trim(g, phpTrim) == "" || allSpaceRe.MatchString(g) || unicodeSpaceOnly(g) || key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if out = append(out, g); len(out) >= MAX_REACTIONS {
			break
		}
	}
	return out
}

// phpTrim are the characters PHP's trim() removes by default.
const phpTrim = " \t\n\r\x00\x0b"

// unicodeSpaceOnly is PCRE's `^\s+$` with /u: Unicode white space only.
func unicodeSpaceOnly(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}

// matchReaction is the reaction of list that text is, spelled as in the policy; "" if it is none of them.
func matchReaction(text string, list []string) string {
	for _, r := range list {
		if reactionKey(r) == reactionKey(text) {
			return r
		}
	}
	return ""
}

// SubmissionKindResult is what a submission is: Kind "removal", "reaction" or "comment", and the reaction's Text.
type SubmissionKindResult struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
}

// submissionKind is what a submission to a feed with reactions is (Reactions "What makes a submission a reaction"), by
// the grapheme clusters of its visible text (Comment HTML): none, a removal (also a comment that is only an image);
// one, a reaction; more, a comment. A submission that isn't valid Comment HTML at all is a comment, whose check then
// says why.
func submissionKind(post *FeedItem) SubmissionKindResult {
	all := Policy{AllowStyle: true, AllowLinks: true, AllowCode: true, AllowQuote: true, AllowImages: true, AllowTables: true, AllowLists: true,
		AllowHeadlines: true, UrlAutoLinking: true, MaxLength: math.MaxInt}
	c := commentContent(post, all)
	if code := c.Code; code != "" {
		if code == "empty-content" {
			return SubmissionKindResult{Kind: "removal"}
		}
		return SubmissionKindResult{Kind: "comment"}
	}
	text := visibleText(c.HTML, false)
	switch len(graphemes(text)) {
	case 0:
		return SubmissionKindResult{Kind: "removal"}
	case 1:
		return SubmissionKindResult{Kind: "reaction", Text: text}
	}
	return SubmissionKindResult{Kind: "comment"}
}

// reactionsPath is the record of the post index of the feed file feedPath.
func reactionsPath(feedPath string, index int64) string {
	return fmt.Sprintf("%s%s/%d.json", REACTIONS_DIR, feedPath[:len(feedPath)-5], index)
}

// ReactionEntry is the reaction of an account, and the submission it came from.
type ReactionEntry struct {
	Reaction string `json:"reaction"`
	Source   string `json:"source"`
}

// ReactionRecord is a stored record: the reactions to the post and to its comments (by comment id), by account.
type ReactionRecord struct {
	Post     map[string]ReactionEntry
	Comments map[string]map[string]ReactionEntry
}

// reactionEntries are the reactions of an item, as stored: only entries with a reaction and a source.
func reactionEntries(v any) map[string]ReactionEntry {
	out := map[string]ReactionEntry{}
	for account, r := range asObj(v) {
		e := asObj(r)
		reaction, ok1 := e["reaction"].(string)
		source, ok2 := e["source"].(string)
		if ok1 && ok2 && reaction != "" {
			out[account] = ReactionEntry{reaction, source}
		}
	}
	return out
}

// readReactions is a stored record; an empty one if there is none, or it can't be read.
func readReactions(ctx *Ctx, path string) ReactionRecord {
	var doc obj
	if text := ctx.Files.Read(path); text != nil {
		v, _ := jsonDecodeString(*text)
		doc = asObj(v)
	}
	comments := map[string]map[string]ReactionEntry{}
	for id, v := range asObj(doc["comments"]) {
		if e := reactionEntries(v); len(e) > 0 {
			comments[id] = e
		}
	}
	return ReactionRecord{Post: reactionEntries(doc["post"]), Comments: comments}
}

// writeReactions writes a record, or deletes it if it holds no reactions any more. Under the storage lock.
func writeReactions(ctx *Ctx, path string, record ReactionRecord) {
	comments := map[string]map[string]ReactionEntry{}
	for id, e := range record.Comments {
		if len(e) > 0 {
			comments[id] = e
		}
	}
	if len(record.Post) == 0 && len(comments) == 0 {
		if ctx.Files.Stat(path) != nil {
			ctx.Files.Delete(path)
		}
		return
	}
	text := jsonPretty(struct {
		About    string                              `json:"about"`
		Post     map[string]ReactionEntry            `json:"post,omitempty"`
		Comments map[string]map[string]ReactionEntry `json:"comments,omitempty"`
	}{REACTIONS_SPEC, record.Post, comments})
	checkQuota(ctx, map[string]string{path: text})
	ctx.Files.Write(path, text)
}

// countReactions are the counts of an item's reactions for `_reactions` (Reactions "Reaction counts"), nil if there are
// none. pups-php writes the emoji of order (the policy's) first, then the others; here they are an object, whose
// keys are written in sorted order.
func countReactions(entries map[string]ReactionEntry, order []string) obj {
	counts := obj{}
	for _, e := range entries {
		n, _ := counts[e.Reaction].(int64)
		counts[e.Reaction] = n + 1
	}
	if len(counts) == 0 {
		return nil
	}
	return counts
}

// setReactions sets or removes an item's `_reactions`.
func setReactions(item obj, counts obj) {
	if counts != nil {
		item["_reactions"] = counts
	} else {
		delete(item, "_reactions")
	}
}

// changeReactions changes the reactions to target, a post of a kept feed or a published comment (Reactions "One
// reaction per account"), and its counts, under the storage lock. change gets the item's reactions by account,
// changes them in place and returns whether it changed them; nothing is written if it didn't. Returns that, or nil
// if target doesn't exist (anymore).
func changeReactions(ctx *Ctx, target string, order []string, change func(e map[string]ReactionEntry) bool) *bool {
	return lockedFiles(ctx.Files, func() *bool {
		thread := commentThread(ctx, target)
		if thread == nil {
			return nil
		}
		path := reactionsPath(thread.Path, thread.Index)
		record := readReactions(ctx, path)
		commentId := ""
		if thread.Depth > 1 {
			commentId = threadFeed(thread).Parent
		}
		entries := record.Post
		if commentId != "" {
			if entries = record.Comments[commentId]; entries == nil {
				entries = map[string]ReactionEntry{}
			}
		}
		changed := change(entries)
		if !changed {
			return &changed
		}
		if commentId == "" {
			record.Post = entries
		} else {
			record.Comments[commentId] = entries
		}
		// The record first: the counts follow from it.
		writeReactions(ctx, path, record)
		counts := countReactions(entries, order)
		if commentId == "" {
			thread.Feed.SetReactionCounts(rcvStr(itemId(thread.Post)), counts)
		} else {
			level := thread.Levels[len(thread.Levels)-2]
			for _, item := range rcvObjects(level.Doc["items"]) {
				if id := itemId(item); id != nil && *id == commentId {
					setReactions(item, counts)
				}
			}
			text := jsonPretty(level.Doc)
			checkQuota(ctx, map[string]string{level.Path: text})
			ctx.Files.Write(level.Path, text)
		}
		thread.Feed.Commit()
		return &changed
	})
}

// react sets the reaction of account (a host) to target, a post or a published comment, as given in the submission
// source, or removes it with reaction "", and writes the item's counts in the order of order, the feed's
// reactions. Panics 409 if target doesn't exist (anymore).
func react(ctx *Ctx, target, account, reaction, source string, order []string) {
	done := changeReactions(ctx, target, order, func(e map[string]ReactionEntry) bool {
		old, had := e[account]
		if reaction == "" {
			delete(e, account)
			return had
		}
		e[account] = ReactionEntry{reaction, source}
		return !had || old != e[account]
	})
	if done == nil {
		fail(409, "conflict", "What the reaction answers doesn't exist anymore, or its feed isn't kept by this server.")
	}
}

// unreact removes the reaction to target that came from the submission source, if it is still the current
// reaction of its account (the Reactions RFC: deleting the item removes it). Returns whether there was one.
func unreact(ctx *Ctx, target, source string, order []string) bool {
	done := changeReactions(ctx, target, order, func(e map[string]ReactionEntry) bool {
		for account, r := range e {
			if r.Source == source {
				delete(e, account)
				return true
			}
		}
		return false
	})
	return done != nil && *done
}

// dropCommentReactions removes the reactions to the comments ids of a post, which were removed. Under the storage
// lock.
func dropCommentReactions(ctx *Ctx, feedPath string, index int64, ids []string) {
	path := reactionsPath(feedPath, index)
	record := readReactions(ctx, path)
	before := len(record.Comments)
	for _, id := range ids {
		delete(record.Comments, id)
	}
	if len(record.Comments) < before {
		writeReactions(ctx, path, record)
	}
}
