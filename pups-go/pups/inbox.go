package pups

// The owner's inbox (PUPS Inbox): a private JSON Feed at /pups/private/inbox.json with the mentions and the
// comments waiting for the owner (Feed Submissions). This server writes it as `pups`, under the storage lock. Every
// item has a Dismiss action (Feed Actions) with a capability URL, and a link to a confirmation page for readers without
// actions (Fallback HTML).
// Comments on feeds that republish them (Feed Submissions `republish: "full"` or `"summary"`) also have an Approve
// action, which publishes them in the post's comment feed (comments.go). Comments that auto-moderation published
// (moderation.go) are replies with a Reject action instead, which removes them again.
//
// Items are JSON objects (obj, in a []any) as they are stored; inbox.go keeps only the items that are objects.

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

const INBOX_WRITER = "pups"
const INBOX_ABOUT = "https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Inbox.md"
const ACTIONS_ABOUT = "https://github.com/bigwide-net/RFCs/blob/main/Feed-Extensions/Feed-Actions.md"
const SOURCE_ABOUT = "https://github.com/bigwide-net/RFCs/blob/main/Feed-Extensions/JSON-Feed-Source.md"

// MENTION_KEEP_MS: mentions are kept this long (PUPS Inbox "Size"). Submissions stay until dismissed.
const MENTION_KEEP_MS = 30 * 24 * 3600_000

// MAX_INBOX_ITEMS: the inbox holds at most this many items. A new item pushes out the oldest mention; waiting
// comments are never dropped, so with only comments left, new items are refused.
const MAX_INBOX_ITEMS = 100

// MAX_ITEMS_PER_HOST: at most this many items from one source host, so that no site can fill the inbox.
const MAX_ITEMS_PER_HOST = 10
const EXCERPT_CHARS = 500

// REJECT_CONFIRM is what readers ask before they send Reject Comment (Feed Actions `confirm`).
const REJECT_CONFIRM = "Remove this comment from your site? Its author is told that you rejected it."

// FALLBACK matches the links and notes that inboxItem() adds for readers without actions.
var FALLBACK = regexp.MustCompile(`(?s)<p class="without-extension-actions">.*?</p>`)

// ForeignInbox: the inbox is written by another system, or isn't an inbox (PUPS Inbox "One writer"). Panicked as a
// pointer, caught with try[*ForeignInbox].
type ForeignInbox struct{ Message string }

func (e *ForeignInbox) Error() string { return e.Message }

// InboxFull: there is no room for a new item (MAX_INBOX_ITEMS, MAX_ITEMS_PER_HOST). Panicked as a pointer.
type InboxFull struct{ Message string }

func (e *InboxFull) Error() string { return e.Message }

// itemSourceHost is the host of an item's source, for the limit per host; "" if it has none.
func itemSourceHost(item any) string {
	if s, ok := rcvDig(item, "_inbox", "source").(string); ok {
		return urlHost(s)
	}
	return ""
}

// makeRoom makes room for a new item from host, or panics with InboxFull. Drops the oldest mention if the inbox is
// full; the items must be sorted newest first.
func makeRoom(items *[]any, host string) {
	n := 0
	for _, i := range *items {
		if itemSourceHost(i) == host {
			n++
		}
	}
	if n >= MAX_ITEMS_PER_HOST {
		panic(&InboxFull{fmt.Sprintf("The inbox already has %d items from %s.", MAX_ITEMS_PER_HOST, host)})
	}
	for len(*items) >= MAX_INBOX_ITEMS {
		if !dropOldestMention(items) {
			panic(&InboxFull{fmt.Sprintf("The inbox is full: %d comments are waiting.", MAX_INBOX_ITEMS)})
		}
	}
}

// checkRoomForSubmission panics with InboxFull if a new submission from host would be refused; id may be an edit of
// an item that exists.
func checkRoomForSubmission(ctx *Ctx, id, host string) {
	items := inboxItems(ctx)
	for _, i := range items {
		if s, ok := asObj(i)["id"].(string); ok && s == id {
			return
		}
	}
	kept := []any{}
	for _, i := range items {
		if rcvDig(i, "_inbox", "type") == "submission" || itemSourceHost(i) == host {
			kept = append(kept, i)
		}
	}
	makeRoom(&kept, host)
}

// inboxItems are the inbox's items, or none if there is no inbox. Panics with ForeignInbox.
func inboxItems(ctx *Ctx) []any {
	return objectItems(loadInbox(ctx, ctx.Files.Read(INBOX_PATH))["items"])
}

// loadInbox parses the stored inbox (nil: none yet, a new one). Panics with ForeignInbox.
func loadInbox(ctx *Ctx, text *string) obj {
	if text == nil {
		return newInbox(ctx)
	}
	v, _ := jsonDecodeString(*text)
	feed := asObj(v)
	if feed == nil || rcvDig(feed, "_inbox", "writer") != INBOX_WRITER || !isList(feed["items"]) {
		writer, isStr := rcvDig(feed, "_inbox", "writer").(string)
		if !isStr {
			panic(&ForeignInbox{"The file " + INBOX_PATH + " isn't an inbox that this server wrote"})
		}
		// Cut: the name comes from a file that apps may write.
		panic(&ForeignInbox{"The inbox is managed by " + visible(rcvCut(writer, 100)) + ". Delete " + INBOX_PATH + " to let this server write it."})
	}
	return feed
}

// modifyInbox changes the inbox's items under the storage lock: fn changes them and returns whether it did. Creates
// the inbox, sorts the items newest first, drops old mentions, and keeps the file below max_upload_bytes. Panics
// with ForeignInbox.
func modifyInbox(ctx *Ctx, fn func(items *[]any) bool) bool {
	return lockedFiles(ctx.Files, func() bool {
		feed := loadInbox(ctx, ctx.Files.Read(INBOX_PATH))
		items := objectItems(feed["items"])
		if !fn(&items) {
			return false
		}
		for k, v := range newInbox(ctx) {
			if k != "items" {
				feed[k] = v
			}
		}
		items = pruneInbox(ctx, items)
		feed["items"] = items
		text := jsonPretty(feed)
		for int64(len(text)) > maxUploadBytes(ctx.Config) && dropOldestMention(&items) {
			feed["items"] = items
			text = jsonPretty(feed)
		}
		ctx.Files.Write(INBOX_PATH, text)
		Log.Event("inbox.written", "items", len(items))
		return true
	})
}

// putInboxItem adds an item, or replaces the one with the same id; a replaced item keeps its arrival date. Panics
// with InboxFull if there is no room for a new item.
func putInboxItem(ctx *Ctx, item obj) {
	item = rcvClone(item).(obj)
	modifyInbox(ctx, func(items *[]any) bool {
		for i, x := range *items {
			if old := asObj(x); str(old["id"]) == str(item["id"]) {
				if d, ok := old["date_published"]; ok && d != nil {
					item["date_published"] = d
				}
				if sameJSON(old, item) {
					return false
				}
				(*items)[i] = item
				return true
			}
		}
		*items = pruneInbox(ctx, *items)
		makeRoom(items, itemSourceHost(item))
		*items = append(*items, item)
		return true
	})
}

// removeInboxItem removes an item. Returns whether there was one.
func removeInboxItem(ctx *Ctx, id string) bool {
	return modifyInbox(ctx, func(items *[]any) bool {
		kept := []any{}
		for _, i := range *items {
			if s, ok := asObj(i)["id"].(string); !ok || s != id {
				kept = append(kept, i)
			}
		}
		removed := len(kept) != len(*items)
		*items = kept
		return removed
	})
}

// findInboxItem is the item with the id, or nil.
func findInboxItem(ctx *Ctx, id string) obj {
	for _, item := range inboxItems(ctx) {
		if s, ok := asObj(item)["id"].(string); ok && s == id {
			return asObj(item)
		}
	}
	return nil
}

// newInbox is the feed without items: what this server writes on every change.
func newInbox(ctx *Ctx) obj {
	c := ctx.Config
	// Comments that auto-moderation published are replies, in `mentions`.
	categories := []any{}
	if c.Mentions || c.Comments {
		categories = append(categories, "mentions")
	}
	if c.Comments {
		categories = append(categories, "moderation")
	}
	action := c.Base + "/pups/inbox/action?"
	key := inboxKey(ctx)
	return obj{
		"version":       "https://jsonfeed.org/version/1.1",
		"title":         "Inbox",
		"home_page_url": c.Base + "/pups/apps",
		"_inbox":        obj{"about": INBOX_ABOUT, "writer": INBOX_WRITER, "categories": categories},
		"_actions": obj{"about": ACTIONS_ABOUT, "templates": obj{
			"approve": obj{"type": "button", "label": "Publish Comment", "style": "major", "action": action + "do=approve&id={id}&key=" + key},
			"reject":  obj{"type": "button", "label": "Reject Comment", "confirm": REJECT_CONFIRM, "action": action + "do=reject&id={id}&key=" + key},
			"dismiss": obj{"type": "button", "label": "Dismiss", "action": action + "id={id}&key=" + key},
		}},
		"items": []any{},
	}
}

// inboxKey is the capability key of the inbox actions. Only the owner's apps can read the inbox, and so the key.
func inboxKey(ctx *Ctx) string {
	return hmacB64("inbox-actions", ctx.State.Secret())[:32]
}

// isInboxKey: is key (a form or query value, nil if missing) the inbox's key?
func isInboxKey(ctx *Ctx, key *string) bool {
	return key != nil && safeEqual(inboxKey(ctx), *key)
}

// dismissPageUrl is the page where readers without actions dismiss, approve or reject an item (fallback); do
// is "dismiss", "approve" or "reject".
func dismissPageUrl(ctx *Ctx, id, do string) string {
	return ctx.Config.Base + "/pups/inbox/" + do + "?id=" + rawurlencode(id) + "&key=" + inboxKey(ctx)
}

// fallbackLink is a link of the fallback for readers without actions (Fallback HTML), to the page where the owner
// confirms do. label is HTML.
func fallbackLink(ctx *Ctx, id, do, label string) string {
	return `<p class="without-extension-actions"><a href="` + h(dismissPageUrl(ctx, id, do)) + `">` + label + `</a></p>`
}

func hasAction(item obj, template string) bool {
	for _, a := range asList(rcvDig(item, "_actions", "actions")) {
		if asObj(a)["template"] == template {
			return true
		}
	}
	return false
}

// isApprovable: does an inbox item have the Approve action, a comment that the owner can publish?
func isApprovable(item obj) bool {
	return hasAction(item, "approve")
}

// isRejectable: does an inbox item have the Reject action, a comment that was published without review?
func isRejectable(item obj) bool {
	return hasAction(item, "reject")
}

// pruneInbox sorts the items newest first and drops mentions older than 30 days.
func pruneInbox(ctx *Ctx, items []any) []any {
	date := func(i any) string { return str(asObj(i)["date_published"]) }
	sorted := append([]any{}, items...)
	sort.SliceStable(sorted, func(i, j int) bool { return date(sorted[i]) > date(sorted[j]) })
	cutoff := isoTime(ctx.Now() - MENTION_KEEP_MS)
	out := []any{}
	for _, i := range sorted {
		if rcvDig(i, "_inbox", "type") == "submission" || date(i) >= cutoff {
			out = append(out, i)
		}
	}
	return out
}

// dropOldestMention removes the last item that isn't a submission. False if there is none.
func dropOldestMention(items *[]any) bool {
	for i := len(*items) - 1; i >= 0; i-- {
		if rcvDig((*items)[i], "_inbox", "type") != "submission" {
			*items = append((*items)[:i:i], (*items)[i+1:]...)
			return true
		}
	}
	return false
}

// originText is where an item comes from, for its action area: "Mention from @bob.example.", with the account ("" if
// none was verified), else the host of the source. It links to the source.
func originText(typ, source, account string, edit, toComment bool) string {
	noun := "comment"
	if toComment {
		noun = "reply"
	}
	what := map[string]string{"reply": "Reply", "share": "Share", "quote": "Quote", "link": "Link"}[typ]
	switch {
	case typ == "submission" && edit:
		what = "Edited " + noun
	case typ == "submission":
		what = strings.ToUpper(noun[:1]) + noun[1:]
	case what == "":
		what = "Mention"
	}
	if account == "" {
		account = urlHost(source)
	}
	return what + " from " + account + "."
}

// originHtml is originText() for readers without actions (Fallback HTML), linked to url ("" for no link).
func originHtml(text, url string) string {
	text = h(text)
	if url != "" {
		text = `<a href="` + h(url) + `">` + text + `</a>`
	}
	return `<p class="without-extension-actions">` + text + `</p>`
}

// inboxItem is an inbox item. post is the parsed item (feeds.go); content its HTML for the inbox. author and account
// are "" if there are none; the account is included only as attribution() verified it. A comment that the owner can
// publish gets Publish Comment (template `approve`) after the link to its origin, next to Dismiss, and
// `_pups.republish`: publish, the feed's `republish` (`full` or `summary`) that its author agreed to ("" for a
// mention, which can't be published). edit says that an earlier version is published already. The source of an
// encrypted comment (post.Encrypted) can't be read, so nothing links to it (Encrypted Submissions).
func inboxItem(ctx *Ctx, id, typ, source, target string, post *FeedItem, content, author, account, publish string, edit bool) obj {
	approve := publish != ""
	origin := originText(typ, source, account, edit, typ == "submission" && isCommentRef(ctx, target))
	link := func(do, label string) string { return fallbackLink(ctx, id, do, label) }
	linked := source
	if post.Encrypted {
		linked = ""
	}
	fallback := originHtml(origin, linked)
	if approve {
		fallback += link("approve", "Publish Comment")
	}
	fallback += link("dismiss", "Dismiss")
	originAction := obj{"type": "display", "text": origin, "group": "origin"}
	if linked != "" {
		originAction["url"] = linked
	}
	item := obj{
		"id":             id,
		"content_html":   content + fallback,
		"date_published": isoTime(ctx.Now()),
	}
	if u := post.URL; httpUrlRe.MatchString(u) && isCleanUrlString(u) {
		item["url"] = u
	}
	if title := sanitizeText(post.Title, 200); title != nil {
		item["title"] = *title
	}
	if name := sanitizeText(author, 100); name != nil {
		item["authors"] = []any{obj{"name": *name}}
	}
	if account != "" {
		item["_source"] = obj{"about": SOURCE_ABOUT, "accounts": obj{"socialspec": account}}
	}
	inbox := obj{"about": INBOX_ABOUT}
	for k, v := range map[string]string{"type": typ, "source": source, "target": target, "postDate": post.Date} {
		if !isFalsy(v) {
			inbox[k] = v
		}
	}
	item["_inbox"] = inbox
	actions := []any{originAction, obj{"template": "dismiss", "group": "dismiss"}}
	if approve {
		item["_pups"] = obj{"republish": publish}
		actions = []any{originAction, obj{"template": "approve", "group": "decide"}, obj{"template": "dismiss", "group": "decide"}}
	}
	item["_actions"] = obj{"about": ACTIONS_ABOUT, "actions": actions}
	return item
}

// withModerationNote is an inbox item with the rating of auto-moderation (moderation.go), shown next to the link to
// its origin.
func withModerationNote(item obj, rating *ModerationRating) obj {
	item = rcvClone(item).(obj)
	note := moderationNote(rating, "Auto-moderation")
	pups := asObj(item["_pups"])
	if pups == nil {
		pups = obj{}
	}
	pups["moderation"] = rating.toObj()
	item["_pups"] = pups
	actions := asObj(item["_actions"])
	list := asList(actions["actions"])
	at := min(1, len(list))
	actions["actions"] = append(append(append([]any{}, list[:at]...), obj{"type": "display", "text": note, "group": "origin"}), list[at:]...)
	item["content_html"] = str(item["content_html"]) + `<p class="without-extension-actions"><small>` + h(note) + `</small></p>`
	return item
}

// publishedItem is the inbox item for a comment that was published at url without review, from its item as a
// submission: a reply (PUPS Inbox), which needs no decision, with a link to the comment, Reject Comment and Dismiss.
// rating is auto-moderation's; without one (nil), its author is a member of the restricted feed (autoApproves()).
func publishedItem(ctx *Ctx, item obj, url string, rating *ModerationRating) obj {
	item = rcvClone(item).(obj)
	note := "Published at once, as a comment by a member of the feed."
	if rating != nil {
		note = moderationNote(rating, "Published by auto-moderation")
	}
	origin := asObj(asList(rcvDig(item, "_actions", "actions"))[0])
	id := str(item["id"])
	item["content_html"] = FALLBACK.ReplaceAllString(str(item["content_html"]), "") +
		originHtml(str(origin["text"]), str(origin["url"])) +
		`<p class="without-extension-actions"><small><a href="` + h(url) + `">` + h(note) + `</a></small></p>` +
		fallbackLink(ctx, id, "reject", "Reject Comment") + fallbackLink(ctx, id, "dismiss", "Dismiss")
	asObj(item["_inbox"])["type"] = "reply"
	pups := asObj(item["_pups"])
	if pups == nil {
		pups = obj{}
	}
	delete(pups, "republish")
	pups["published"] = url
	if rating != nil {
		pups["moderation"] = rating.toObj()
	}
	item["_pups"] = pups
	item["_actions"] = obj{"about": ACTIONS_ABOUT, "actions": []any{origin, obj{"type": "display", "text": note, "url": url, "group": "origin"},
		obj{"template": "reject", "group": "decide"}, obj{"template": "dismiss", "group": "decide"}}}
	return item
}

// excerptHtml is a short excerpt of a post for a mention: its plain text, at most 500 characters.
func excerptHtml(post *FeedItem) string {
	return textHtml(sanitized(plainText(*post), EXCERPT_CHARS))
}

// --- Helpers of the receiver (inbox.go, comments.go, reactions.go, shares.go, sender.go, moderation.go) -----------

var httpUrlRe = regexp.MustCompile(`(?i)^https?://`)

// isoTime is a time in ms as PHP's gmdate('Y-m-d\TH:i:s\Z'), in whole seconds.
func isoTime(ms int64) string {
	return time.Unix(ms/1000, 0).UTC().Format("2006-01-02T15:04:05Z")
}

// rcvStr is a string, a *string or nil as a string: "" for nil.
func rcvStr(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case *string:
		if s != nil {
			return *s
		}
	}
	return ""
}

// rcvDig is the value at a path of keys in nested objects, or nil (PHP's `$a['x']['y'] ?? null`).
func rcvDig(v any, keys ...string) any {
	for _, k := range keys {
		o := asObj(v)
		if o == nil {
			return nil
		}
		v = o[k]
	}
	return v
}

// rcvObjects are the objects in a JSON array.
func rcvObjects(v any) []obj {
	out := []obj{}
	for _, x := range asList(v) {
		if o := asObj(x); o != nil {
			out = append(out, o)
		}
	}
	return out
}

// objectItems are the objects in a JSON array, as a JSON array.
func objectItems(v any) []any {
	out := []any{}
	for _, o := range rcvObjects(v) {
		out = append(out, o)
	}
	return out
}

// rcvClone is a deep copy of a JSON value, as it would be decoded (objects as obj, numbers as json.Number).
func rcvClone(v any) any {
	out, _ := jsonDecodeString(jsonEncode(v))
	return out
}

// sameJSON: are two JSON values equal, apart from the order of keys (PHP's == on decoded arrays)?
func sameJSON(a, b any) bool {
	return jsonEncode(rcvClone(a)) == jsonEncode(rcvClone(b))
}

// isFalsy: is a string falsy in PHP ("" or "0"), as array_filter() without a callback drops it?
func isFalsy(s string) bool {
	return s == "" || s == "0"
}

// rcvCut cuts a string to max characters.
func rcvCut(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

// rcvTruthy is PHP's truthiness of a decoded JSON value.
func rcvTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return !isFalsy(x)
	case []any:
		return len(x) > 0
	}
	if n, ok := asInt(v); ok {
		return n != 0
	}
	return true
}
