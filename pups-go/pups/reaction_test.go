package pups

// Reactions (RFC-16): one-emoji submissions to a kept feed, counted in the items' _reactions. Ported from pups-php's
// tests/reaction_test.php.

import (
	"strings"
	"testing"
)

const reactPost = ORIGIN + "/feed.json#p-12"
const reactRecord = "/pups/private/reactions/feed/0.json"

// reactSetup is a server whose main feed takes policies (by default 👍 ❤️ 😂 besides comments with policy), with the
// post p-12.
func reactSetup(t *testing.T, policy obj, policies obj) (*TestApp, string) {
	t.Helper()
	a := newApp(t, TestOpts{Config: map[string]any{"mentions": true, "comments": true, "writes_per_minute": 10000}})
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/feed.json write:/feed/")["access_token"])
	s := cfSubmissions(policy, "full")
	if policies == nil {
		policies = cfMerge(asObj(s["policies"]), obj{"reactions": "👍❤️😂"})
	}
	s["policies"] = policies
	cfCreateFeed(a, tok, "/feed.json", obj{"_submissions": s})
	cfPostTo(a, tok, obj{"id": "p-12", "title": "Is RSS the better social network?", "content_text": "I think so."})
	return a, tok
}

// reactTo is an item by host with content, in reply to target (default the post; id default x-1; extra fields
// merged), submitted and processed. Returns the status without guid.
func reactTo(t *testing.T, a *TestApp, host, content string, more ...any) obj {
	t.Helper()
	target, id, extra := reactPost, "x-1", obj{}
	if len(more) > 0 {
		target = more[0].(string)
	}
	if len(more) > 1 {
		id = more[1].(string)
	}
	if len(more) > 2 {
		extra = more[2].(obj)
	}
	feed := "https://" + host + "/comments.json"
	item := cfMerge(cfMerge(obj{"id": id, "content_text": content}, extra), obj{"_source": obj{"accounts": obj{"socialspec": "@" + host}, "inReplyTo": target}})
	cfServe(a, feed, []any{item})
	res := cfWebmention(a, cfComments, feed+"#"+id, target)
	eq(t, res.Status, 201, res.Text)
	processQueue(a.Ctx)
	return cfWithout(a.Get(cfLocal(res.Header("location"))).Obj(), "guid")
}

// reactDelete deletes the item id of host's feed, and tells the server.
func reactDelete(a *TestApp, host, id string, target ...string) {
	tg := reactPost
	if len(target) > 0 {
		tg = target[0]
	}
	cfServe(a, "https://"+host+"/comments.json", []any{})
	cfWebmention(a, cfComments, "https://"+host+"/comments.json#"+id, tg)
	processQueue(a.Ctx)
}

// reactions: are the grapheme clusters of the policy, compared without variation selectors and skin tones
func TestReactionList(t *testing.T) {
	eq(t, reactionList("👍❤️😂😮"), []string{"👍", "❤️", "😂", "😮"})
	eq(t, reactionList(" 👍 👍🏽 ❤ ❤️ 👨‍👩‍👧 "), []string{"👍", "❤", "👨‍👩‍👧"})
	eq(t, [][]string{reactionList(""), reactionList([]any{"👍"}), reactionList(nil), reactionList(strings.Repeat("x", 30))}, [][]string{{}, {}, {}, {"x"}})
	eq(t, []string{matchReaction("👍🏽", []string{"👍"}), matchReaction("❤", []string{"👍", "❤️"}), matchReaction("😮", []string{"👍"})}, []string{"👍", "❤️", ""})
	eq(t, []SubmissionKindResult{submissionKind(&FeedItem{Text: ""}), submissionKind(&FeedItem{Text: "👍"}), submissionKind(&FeedItem{HTML: "<p><strong>👨‍👩‍👧</strong></p>"}),
		submissionKind(&FeedItem{Markdown: "ok"})},
		[]any{obj{"kind": "removal"}, obj{"kind": "reaction", "text": "👍"}, obj{"kind": "reaction", "text": "👨‍👩‍👧"}, obj{"kind": "comment"}})
	// A comment that is only an image is a removal; HTML that RFC-5 refuses is a comment, whose check says why.
	eq(t, []SubmissionKindResult{submissionKind(&FeedItem{HTML: `<p><img src="https://x.example/a.png" alt=""></p>`}), submissionKind(&FeedItem{HTML: "<p>👍"})},
		[]any{obj{"kind": "removal"}, obj{"kind": "comment"}})
}

// reactions: are counted per account, changed and removed, and never reach the inbox
func TestReactionCounted(t *testing.T) {
	a, _ := reactSetup(t, obj{}, nil)
	eq(t, reactTo(t, a, "bob.example", "👍"), obj{"status": "success", "reaction": "👍"})
	eq(t, cfPost(a)["_reactions"], obj{"👍": 1})
	eq(t, cfInboxItems(a), []any{})
	// ❤ is ❤️, counted as the policy spells it, in the policy's order.
	eq(t, reactTo(t, a, "carol.example", "❤", reactPost, "c-9"), obj{"status": "success", "reaction": "❤️"})
	eq(t, reactTo(t, a, "dave.example", "👍🏽"), obj{"status": "success", "reaction": "👍"})
	eq(t, cfPost(a)["_reactions"], obj{"👍": 2, "❤️": 1})
	eq(t, cfAt(cfStored(a, "/feed/feed.000000.json"), "items", 0, "_reactions"), cfPost(a)["_reactions"], "in the archive too")
	// Who reacted is only in the private record, never in a feed.
	eq(t, cfStored(a, reactRecord)["post"], obj{
		"bob.example":   obj{"reaction": "👍", "source": "https://bob.example/comments.json#x-1"},
		"carol.example": obj{"reaction": "❤️", "source": "https://carol.example/comments.json#c-9"},
		"dave.example":  obj{"reaction": "👍", "source": "https://dave.example/comments.json#x-1"},
	})
	eq(t, a.Get(reactRecord).Status, 401, "private")
	eq(t, cfAt(cfPost(a), "_source", "comments"), obj{"count": 0, "total": 0})

	// Another item of the same account replaces its reaction; an empty one removes it.
	eq(t, reactTo(t, a, "bob.example", "😂", reactPost, "x-2"), obj{"status": "success", "reaction": "😂"})
	eq(t, cfPost(a)["_reactions"], obj{"👍": 1, "❤️": 1, "😂": 1})
	eq(t, reactTo(t, a, "bob.example", "", reactPost, "x-3"), obj{"status": "deleted"})
	eq(t, reactTo(t, a, "bob.example", "", reactPost, "x-3"), obj{"status": "deleted"})
	eq(t, cfPost(a)["_reactions"], obj{"👍": 1, "❤️": 1})
}

// reactions: a deleted item removes its reaction only while it is the current one
func TestReactionDeletedItem(t *testing.T) {
	a, _ := reactSetup(t, obj{}, nil)
	reactTo(t, a, "carol.example", "❤️", reactPost, "c-1")
	reactTo(t, a, "carol.example", "😂", reactPost, "c-2")
	reactDelete(a, "carol.example", "c-1")
	eq(t, cfPost(a)["_reactions"], obj{"😂": 1})
	reactDelete(a, "carol.example", "c-2")
	ok(t, cfPost(a)["_reactions"] == nil && a.Ctx.Files.Stat(reactRecord) == nil, "no reactions, no record")
}

// reactions: are refused unless allowed and given by an account on the host of the author feed
func TestReactionRefused(t *testing.T) {
	a, _ := reactSetup(t, obj{}, nil)
	eq(t, reactTo(t, a, "bob.example", "😮"), obj{"status": "failure", "code": "reaction-not-allowed", "text": "The reactions here are 👍 ❤️ 😂."})
	// One character is never a comment in a feed with reactions, whatever minLength says.
	eq(t, reactTo(t, a, "bob.example", "x")["code"], "reaction-not-allowed")
	eq(t, reactTo(t, a, "bob.example", "👍", reactPost, "x-1", obj{"_source": obj{"inReplyTo": reactPost}})["code"], "socialspec-missing")
	eq(t, reactTo(t, a, "bob.example", "👍", reactPost, "x-1", obj{"_source": obj{"accounts": obj{"socialspec": "@eve.example"}, "inReplyTo": reactPost}})["code"], "socialspec-mismatch")
	eq(t, reactTo(t, a, "bob.example", "👍", reactPost, "x-1", obj{"_source": obj{"accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": ORIGIN + "/feed.json#p-13"}})["code"],
		"in-reply-to-mismatch")
	ok(t, cfPost(a)["_reactions"] == nil, "nothing counted")
}

// reactions: leave longer submissions to the comments policy, with a minLength of at least 2
func TestReactionLongerSubmissions(t *testing.T) {
	a, _ := reactSetup(t, obj{"minLength": 1}, nil)
	eq(t, reactTo(t, a, "bob.example", "ok"), obj{"status": "pending"})
	eq(t, cfColumn(cfColumn(cfInboxItems(a), "_inbox"), "type"), []any{"submission"})
	// The comment that waits is replaced when its item becomes a reaction.
	eq(t, reactTo(t, a, "bob.example", "👍"), obj{"status": "success", "reaction": "👍"})
	eq(t, cfInboxItems(a), []any{})
}

// reactions: to published comments are counted on the comment, and go with it
func TestReactionToComments(t *testing.T) {
	a, _ := reactSetup(t, obj{"allowEdit": true, "allowDelete": true}, nil)
	cfComment(t, a)
	id := str(cfAt(cfInboxItems(a), 0, "id"))
	cfInboxAction(a, id, "approve")
	target := ORIGIN + "/feed/comments/0.json#" + id
	eq(t, reactTo(t, a, "carol.example", "😂", target), obj{"status": "success", "reaction": "😂"})
	eq(t, cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0, "_reactions"), obj{"😂": 1})
	ok(t, cfPost(a)["_reactions"] == nil, "not on the post")
	eq(t, cfStored(a, reactRecord), obj{"about": REACTIONS_SPEC, "comments": obj{id: obj{"carol.example": obj{"reaction": "😂", "source": "https://carol.example/comments.json#x-1"}}}})

	// An approved edit keeps them.
	cfComment(t, a, "c-17", "<p>Agreed, discovery is hard.</p>")
	cfInboxAction(a, id, "approve")
	item := asObj(cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0))
	includes(t, str(item["content_html"]), "discovery is hard.")
	eq(t, item["_reactions"], obj{"😂": 1})

	// Bob deletes the comment: its reactions go too, the post's stay.
	reactTo(t, a, "dave.example", "👍")
	reactDelete(a, "bob.example", "c-17")
	ok(t, a.Ctx.Files.Stat("/feed/comments/0.json") == nil, "the comment feed is gone")
	eq(t, cfStored(a, reactRecord), obj{"about": REACTIONS_SPEC, "post": obj{"dave.example": obj{"reaction": "👍", "source": "https://dave.example/comments.json#x-1"}}})
}

// reactions: apps can't set _reactions, edits keep them, and deleting a post deletes its record
func TestReactionAppsAndEdits(t *testing.T) {
	a, tok := reactSetup(t, obj{}, nil)
	cfPostTo(a, tok, obj{"id": "p-20", "content_text": "New", "_reactions": obj{"👍": 99}})
	ok(t, cfPost(a, "p-20")["_reactions"] == nil, "not set by the app")
	reactTo(t, a, "bob.example", "👍")
	cfPostTo(a, tok, obj{"id": "p-12", "_archive": obj{"index": 0}, "title": "Changed", "content_text": "I still think so.", "_reactions": obj{"😂": 5}})
	eq(t, []any{cfPost(a)["title"], cfPost(a)["_reactions"]}, []any{"Changed", obj{"👍": 1}})
	ok(t, a.Ctx.Files.Stat(reactRecord) != nil, "the record")
	cfPostTo(a, tok, obj{"id": "p-12", "_archive": obj{"index": 0}, "_pups": obj{"delete": true}})
	eq(t, cfItemIds(cfStored(a, "/feed.json")), []any{"p-20"})
	ok(t, a.Ctx.Files.Stat(reactRecord) == nil, "the record is gone")
}

// reactions: in a feed without comments, and not on closed posts
func TestReactionWithoutComments(t *testing.T) {
	a, tok := reactSetup(t, obj{}, obj{"reactions": "👍"})
	eq(t, reactTo(t, a, "bob.example", "👍"), obj{"status": "success", "reaction": "👍"})
	eq(t, reactTo(t, a, "bob.example", "A comment", reactPost, "x-2"), obj{"status": "failure", "code": "comments-disabled", "text": "This feed accepts reactions, but no comments."})
	eq(t, cfPost(a)["_reactions"], obj{"👍": 1})
	cfPostTo(a, tok, obj{"id": "p-30", "content_text": "Closed", "_commenting": obj{"allowComments": false}})
	res := cfWebmention(a, cfComments, "https://bob.example/comments.json#x-9", ORIGIN+"/feed.json#p-30")
	eq(t, []any{res.Status, res.Obj()["error"]}, []any{400, "comments-disabled"})
}

// reactions: only where the server writes the items: elsewhere a one-emoji comment is a comment
func TestReactionOnlyKeptFeeds(t *testing.T) {
	a := newApp(t, TestOpts{Config: map[string]any{"mentions": true, "comments": true}})
	a.Ctx.Files.Write("/notes.json", jsonEncode(obj{"version": "https://jsonfeed.org/version/1.1", "title": "Notes", "items": []any{obj{"id": "n-1", "content_text": "Hi"}},
		"_submissions": obj{"url": cfComments, "republish": "no", "policies": obj{"comments": obj{"minLength": 1}, "reactions": "👍"}}}))
	cfServe(a, "https://bob.example/c.json", []any{obj{"id": "x", "content_text": "👍", "_source": obj{"accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": ORIGIN + "/notes.json#n-1"}}})
	res := cfWebmention(a, cfComments, "https://bob.example/c.json#x", ORIGIN+"/notes.json#n-1")
	eq(t, res.Status, 201, res.Text)
	processQueue(a.Ctx)
	includes(t, str(cfAt(cfInboxItems(a), 0, "content_html")), "<p>👍</p>")
}
