package pups

// Shares, quotes and links (Sharing and Linking): mentions whose source links to the owner's post with data-feed-href,
// counted in _shares. Ported from pups-php's tests/share_test.php.

import (
	"fmt"
	"sort"
	"testing"
)

const shareShared = ORIGIN + "/feed.json#p-12"
const shareRecord = "/pups/private/shares/feed/0.json"

// shareSetup is a server with a kept main feed that takes no comments here, with the post p-12.
func shareSetup(t *testing.T) (*TestApp, string) {
	t.Helper()
	a := newApp(t, TestOpts{Config: map[string]any{"mentions": true, "comments": true, "writes_per_minute": 10000}})
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/feed.json write:/feed/")["access_token"])
	cfCreateFeed(a, tok, "/feed.json", obj{})
	cfPostTo(a, tok, obj{"id": "p-12", "title": "Why RSS readers are having a moment", "content_text": "They are."})
	return a, tok
}

// shareCard is a card of a kind (the classes after h-cite) that links to target (default the post).
func shareCard(classes string, target ...string) string {
	tg := shareShared
	if len(target) > 0 {
		tg = target[0]
	}
	return `<blockquote class="sharing-card h-cite ` + classes + `" cite="https://alice.pups.test/rss"><a class="u-url p-name" href="https://alice.pups.test/rss" data-feed-href="` + tg + `">Why RSS</a></blockquote>`
}

// share is the item id (default s-1) of host's feed with the HTML and extra fields, mentioned to the post and
// processed. Returns the answer of the endpoint.
func share(a *TestApp, host, content string, more ...any) *Res {
	id, extra := "s-1", obj{}
	if len(more) > 0 {
		id = more[0].(string)
	}
	if len(more) > 1 {
		extra = more[1].(obj)
	}
	cfServe(a, "https://"+host+"/feed.json", []any{cfMerge(obj{"id": id, "content_html": content}, extra)})
	res := cfWebmention(a, cfMention, "https://"+host+"/feed.json#"+id, shareShared)
	processQueue(a.Ctx)
	return res
}

// shareTypes are the inbox items' types by source, sorted by source.
func shareTypes(a *TestApp) [][2]any {
	out := [][2]any{}
	for _, i := range cfInboxItems(a) {
		out = append(out, [2]any{cfAt(i, "_inbox", "source"), cfAt(i, "_inbox", "type")})
	}
	sort.Slice(out, func(i, j int) bool { return str(out[i][0]) < str(out[j][0]) })
	return out
}

func shareSources(a *TestApp) []any {
	return cfColumn(cfColumn(cfInboxItems(a), "_inbox"), "source")
}

// shares: the links to feed items, with the kind of the card they are in
func TestShareLinks(t *testing.T) {
	eq(t, shareLinks(shareCard("u-repost-of")+shareCard("u-quotation-of", "https://x.example/f.json#a")+shareCard("", "https://x.example/f.json#b")), []any{
		obj{"href": shareShared, "kind": "share"}, obj{"href": "https://x.example/f.json#a", "kind": "quote"}, obj{"href": "https://x.example/f.json#b", "kind": "link"}})
	// A plain link, an h-cite without the marker class, entities, and a link in the commentary after a card.
	eq(t, shareLinks(`<p>As <a href="https://m.example/p" data-feed-href="https://m.example/f.json#x&amp;y">Mara wrote</a></p>`+
		`<blockquote class="h-cite u-repost-of"><a data-feed-href='https://m.example/f.json#post%2042'>x</a></blockquote>`+
		`<blockquote class="u-repost-of sharing-card h-cite"><blockquote><a data-feed-href="https://m.example/f.json#n">nested</a></blockquote></blockquote>`+
		`<div class="sharing-card h-cite u-quotation-of"><div><br/></div><a data-feed-href="https://m.example/f.json#d">div</a></div>`+
		`<!-- <a data-feed-href="https://m.example/f.json#c"> --><a href="https://m.example/" DATA-FEED-HREF="https://m.example/f.json#z">after</a><a href="https://m.example/q">no</a>`), []any{
		obj{"href": "https://m.example/f.json#x&y", "kind": "link"}, obj{"href": "https://m.example/f.json#post%2042", "kind": "link"},
		obj{"href": "https://m.example/f.json#n", "kind": "share"}, obj{"href": "https://m.example/f.json#d", "kind": "quote"},
		obj{"href": "https://m.example/f.json#z", "kind": "link"}})
}

// shares: a share is counted once per source in _shares, delivered as a share, and goes when its source is gone
func TestShareCounted(t *testing.T) {
	a, _ := shareSetup(t)
	eq(t, share(a, "bob.example", "<p>Read this!</p>"+shareCard("u-repost-of"), "s-1", obj{"authors": []any{obj{"name": "Bob"}}}).Status, 202)
	item := asObj(cfInboxItems(a)[0])
	eq(t, []any{cfAt(item, "_inbox", "type"), cfAt(item, "_actions", "actions", 0, "text")}, []any{"share", "Share from bob.example."})
	eq(t, cfPost(a)["_shares"], obj{"count": 1})
	eq(t, cfAt(cfStored(a, "/feed/feed.000000.json"), "items", 0, "_shares"), obj{"count": 1}, "in the archive too")
	eq(t, cfStored(a, shareRecord)["sources"], []any{"https://bob.example/feed.json#s-1"})
	eq(t, a.Get(shareRecord).Status, 401, "private")

	// The same source again still counts once; quotes and links count alike, and a share or quote wins over a link.
	share(a, "bob.example", "<p>Really!</p>"+shareCard("u-repost-of"))
	share(a, "carol.example", shareCard("", shareShared)+shareCard("u-quotation-of"))
	share(a, "dave.example", `<p>As <a href="https://alice.pups.test/rss" data-feed-href="`+shareShared+`">Alice wrote</a>.</p>`)
	eq(t, cfPost(a)["_shares"], obj{"count": 3})
	eq(t, shareTypes(a), [][2]any{{"https://bob.example/feed.json#s-1", "share"}, {"https://carol.example/feed.json#s-1", "quote"}, {"https://dave.example/feed.json#s-1", "link"}})

	// Gone (410): uncounted, and out of the inbox; a source without the link any more too, which isn't a reply either.
	gone := a.Web["https://bob.example/feed.json"]
	gone.Status = 410
	a.Web["https://bob.example/feed.json"] = gone
	cfWebmention(a, cfMention, "https://bob.example/feed.json#s-1", shareShared)
	processQueue(a.Ctx)
	share(a, "carol.example", "<p>Changed my mind.</p>")
	eq(t, cfPost(a)["_shares"], obj{"count": 1})
	eq(t, shareSources(a), []any{"https://dave.example/feed.json#s-1"})
	gone = a.Web["https://dave.example/feed.json"]
	gone.Status = 404
	a.Web["https://dave.example/feed.json"] = gone
	cfWebmention(a, cfMention, "https://dave.example/feed.json#s-1", shareShared)
	processQueue(a.Ctx)
	ok(t, cfPost(a)["_shares"] == nil, "no count")
	eq(t, cfInboxItems(a), []any{})
	ok(t, a.Ctx.Files.Stat(shareRecord) == nil, "no record")
}

// shares: a page with a card is a share; links to other posts or to posts that aren't the owner's are none
func TestSharePagesAndOtherPosts(t *testing.T) {
	a, _ := shareSetup(t)
	page := "https://erin.example/2026/rss"
	a.Web[page] = HTTPResult{Status: 200, Headers: map[string]string{"content-type": "text/html"},
		Body: `<html><body><article class="h-entry"><div class="e-content"><p>Good one.</p>` + shareCard("u-repost-of") + `</div></article></body></html>`}
	cfWebmention(a, cfMention, page, shareShared)
	share(a, "bob.example", shareCard("u-repost-of", ORIGIN+"/feed.json#p-13"), "s-1", obj{"_source": obj{"inReplyTo": shareShared}})
	processQueue(a.Ctx)
	eq(t, shareTypes(a), [][2]any{{"https://bob.example/feed.json#s-1", "reply"}, {page, "share"}}, "a card of another post leaves a reply a reply")
	eq(t, cfPost(a)["_shares"], obj{"count": 1})
}

// shares: at 100 sources the post takes no more, and stays at "100+"
func TestShareCapped(t *testing.T) {
	a, _ := shareSetup(t)
	share(a, "bob.example", shareCard("u-repost-of"))
	sources := []any{}
	for i := 1; i <= 98; i++ {
		sources = append(sources, fmt.Sprintf("https://s%d.example/feed.json#x", i))
	}
	sources = append(sources, "https://bob.example/feed.json#s-1")
	a.Ctx.Files.Write(shareRecord, jsonEncode(obj{"sources": sources}))
	share(a, "carol.example", shareCard("u-quotation-of"))
	eq(t, []any{cfPost(a)["_shares"], cfStored(a, shareRecord)["capped"]}, []any{obj{"count": "100+"}, true}, "the 100th")
	// A new source is accepted by the endpoint, but dropped in the queue: not counted, and not in the inbox.
	eq(t, share(a, "dave.example", shareCard("u-repost-of")).Status, 202)
	eq(t, []any{len(asList(cfStored(a, shareRecord)["sources"])), cfPost(a)["_shares"]}, []any{100, obj{"count": "100+"}})
	ok(t, !contains(shareSources(a), any("https://dave.example/feed.json#s-1")), "dropped")
	// 100 sources without the flag are capped too.
	a.Ctx.Files.Write(shareRecord, jsonEncode(obj{"sources": append(append([]any{}, sources...), "https://carol.example/feed.json#s-1")}))
	share(a, "erin.example", shareCard("u-repost-of"))
	eq(t, len(asList(cfStored(a, shareRecord)["sources"])), 100, "seeded")
	// A counted source that is gone is removed, but the count stays capped.
	gone := a.Web["https://bob.example/feed.json"]
	gone.Status = 410
	a.Web["https://bob.example/feed.json"] = gone
	eq(t, cfWebmention(a, cfMention, "https://bob.example/feed.json#s-1", shareShared).Status, 202)
	processQueue(a.Ctx)
	eq(t, []any{len(asList(cfStored(a, shareRecord)["sources"])), cfPost(a)["_shares"]}, []any{99, obj{"count": "100+"}})
	ok(t, !contains(shareSources(a), any("https://bob.example/feed.json#s-1")), "out of the inbox")
	share(a, "dave.example", shareCard("u-repost-of"))
	eq(t, []any{len(asList(cfStored(a, shareRecord)["sources"])), cfPost(a)["_shares"]}, []any{99, obj{"count": "100+"}}, "still capped")
	// Replies to the post still arrive.
	share(a, "frank.example", "<p>Hm.</p>", "r-1", obj{"_source": obj{"inReplyTo": shareShared}})
	ok(t, contains(shareSources(a), any("https://frank.example/feed.json#r-1")), "a reply")
}

// shares: a source that is processed after the cap is dropped without an inbox item
func TestShareAfterCap(t *testing.T) {
	a, _ := shareSetup(t)
	share(a, "bob.example", shareCard("u-repost-of"))
	cfServe(a, "https://carol.example/feed.json", []any{obj{"id": "s-1", "content_html": shareCard("u-repost-of")}})
	eq(t, cfWebmention(a, cfMention, "https://carol.example/feed.json#s-1", shareShared).Status, 202)
	a.Ctx.Files.Write(shareRecord, jsonEncode(obj{"sources": []any{"https://bob.example/feed.json#s-1"}, "capped": true}))
	processQueue(a.Ctx)
	eq(t, shareSources(a), []any{"https://bob.example/feed.json#s-1"})
	eq(t, cfStored(a, shareRecord)["sources"], []any{"https://bob.example/feed.json#s-1"})
}

// shares: apps can't set _shares, edits keep them, and deleting a post deletes its record
func TestShareAppsAndEdits(t *testing.T) {
	a, tok := shareSetup(t)
	cfPostTo(a, tok, obj{"id": "p-20", "content_text": "New", "_shares": obj{"count": 99}})
	ok(t, cfPost(a, "p-20")["_shares"] == nil, "not set by the app")
	share(a, "bob.example", shareCard("u-repost-of"))
	cfPostTo(a, tok, obj{"id": "p-12", "_archive": obj{"index": 0}, "title": "Changed", "content_text": "Still.", "_shares": obj{"count": 5}})
	eq(t, []any{cfPost(a)["title"], cfPost(a)["_shares"]}, []any{"Changed", obj{"count": 1}})
	cfPostTo(a, tok, obj{"id": "p-12", "_archive": obj{"index": 0}, "title": "Again", "content_text": "Still."})
	eq(t, cfPost(a)["_shares"], obj{"count": 1}, "also when the app leaves it out")
	cfPostTo(a, tok, obj{"id": "p-12", "_archive": obj{"index": 0}, "_pups": obj{"delete": true}})
	eq(t, cfItemIds(cfStored(a, "/feed.json")), []any{"p-20"})
	ok(t, a.Ctx.Files.Stat(shareRecord) == nil, "the record is gone")
}

// shares: a plain reply to a kept post is still a reply, and counts nothing
func TestShareReplyCountsNothing(t *testing.T) {
	a, _ := shareSetup(t)
	share(a, "bob.example", "<p>I disagree.</p>", "r-1", obj{"_source": obj{"inReplyTo": shareShared}})
	eq(t, cfColumn(cfColumn(cfInboxItems(a), "_inbox"), "type"), []any{"reply"})
	ok(t, cfPost(a)["_shares"] == nil, "no count")
	ok(t, a.Ctx.Files.Stat(shareRecord) == nil, "no record")
}
