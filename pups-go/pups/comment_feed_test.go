package pups

// Comment feeds (PUPS Feeds "Publishing comments"): posts' `_source.comments`, approving comments in the inbox, edits
// and deletes. Ported from pups-php's tests/comment_feed_test.php. The helpers here (prefix cf) are also used by the
// reaction, share, sender and moderation tests.

import (
	"html"
	"regexp"
	"strings"
	"testing"
)

const cfMention = ORIGIN + "/pups/mention"
const cfComments = ORIGIN + "/pups/comments"

// --- Helpers: feeds (feed_test.php), the receiver (mention_test.php) and comment feeds ------------------------

// cfMerge is PHP's `$a + $b`: the keys of a, and those of b that a hasn't.
func cfMerge(a, b obj) obj {
	out := obj{}
	for k, v := range b {
		out[k] = v
	}
	for k, v := range a {
		out[k] = v
	}
	return out
}

// cfWithout is the object without the keys.
func cfWithout(o obj, keys ...string) obj {
	out := obj{}
	for k, v := range o {
		if !contains(keys, k) {
			out[k] = v
		}
	}
	return out
}

// cfAt is the value at a path of object keys and list indexes, or nil.
func cfAt(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			v = asObj(v)[k]
		case int:
			l := asList(v)
			if k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}

// cfColumn is array_column(): the values of key in a list of objects.
func cfColumn(list any, key string) []any {
	out := []any{}
	for _, x := range asList(list) {
		if v, has := asObj(x)[key]; has {
			out = append(out, v)
		}
	}
	return out
}

func cfFeedBody(extra obj) string {
	return jsonEncode(cfMerge(extra, obj{"version": "https://jsonfeed.org/version/1.1", "title": "Notes", "items": []any{}, "_pups": obj{"pupsControlled": true}}))
}

// cfCreateFeed creates a kept feed.
func cfCreateFeed(a *TestApp, tok, path string, extra obj) *Res {
	return a.Put(path, tok, cfFeedBody(extra), H{"if-none-match": "*"})
}

// cfPostTo posts an item to a kept feed.
func cfPostTo(a *TestApp, tok string, item obj, path ...string) *Res {
	p := "/feed.json"
	if len(path) > 0 {
		p = path[0]
	}
	return a.Req("POST", p, H{"authorization": "Bearer " + tok, "content-type": "application/json"}, jsonEncode(item))
}

// cfStored is a stored JSON file, decoded; nil if there is none.
func cfStored(a *TestApp, path string) obj {
	p := a.Ctx.Files.Read(path)
	if p == nil {
		return nil
	}
	v, _ := jsonDecodeString(*p)
	return asObj(v)
}

func cfItemIds(doc obj) []any {
	return cfColumn(doc["items"], "id")
}

// cfServe puts a JSON Feed on the fake network.
func cfServe(a *TestApp, url string, items []any) {
	a.Web[url] = HTTPResult{Status: 200, Headers: map[string]string{"content-type": "application/feed+json"},
		Body: jsonEncode(obj{"version": "https://jsonfeed.org/version/1.1", "title": "A feed", "items": items})}
}

func cfWebmention(a *TestApp, endpoint, source, target string) *Res {
	return a.Post(endpoint, F{"source", source, "target", target})
}

// cfInbox is the inbox, or nil.
func cfInbox(a *TestApp) obj {
	return cfStored(a, INBOX_PATH)
}

func cfInboxItems(a *TestApp) []any {
	if l := asList(cfInbox(a)["items"]); l != nil {
		return l
	}
	return []any{}
}

func cfInboxIds(a *TestApp) []any {
	return cfColumn(cfInboxItems(a), "id")
}

// cfLocal is the path of one of the server's URLs.
func cfLocal(url string) string {
	return strings.TrimPrefix(url, ORIGIN)
}

// cfSubmissions is the main feed's `_submissions`: comments at the built-in endpoint with policy.
func cfSubmissions(policy obj, republish string) obj {
	return obj{"url": cfComments, "republish": republish,
		"policies": obj{"comments": cfMerge(policy, obj{"minLength": 2, "maxLength": 200, "allowStyle": true, "allowLinks": true})}}
}

// cfSetup is a server with the receiver, an app for the main feed, and the feed with comments at the built-in endpoint.
func cfSetup(t *testing.T, policy obj, republish string) (*TestApp, string) {
	t.Helper()
	a := newApp(t, TestOpts{Config: map[string]any{"mentions": true, "comments": true, "writes_per_minute": 10000}})
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/feed.json write:/feed/")["access_token"])
	cfCreateFeed(a, tok, "/feed.json", obj{"_submissions": cfSubmissions(policy, republish)})
	return a, tok
}

// cfComment is Bob's comment (id, html, and the post p, by default c-17, a fixed text and p-12) at
// https://bob.example/comments.json#<id>, submitted and processed. Returns the status URL path.
func cfComment(t *testing.T, a *TestApp, args ...string) string {
	t.Helper()
	id, text, p := "c-17", "<p>Agreed, but discovery is <strong>hard</strong>.</p>", "p-12"
	if len(args) > 0 {
		id = args[0]
	}
	if len(args) > 1 {
		text = args[1]
	}
	if len(args) > 2 {
		p = args[2]
	}
	mine := obj{"id": id, "authors": []any{obj{"name": "Bob"}}, "url": "https://bob.example/c/" + id, "content_html": text,
		"_source": obj{"accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": ORIGIN + "/feed.json#" + p}}
	cfServe(a, "https://bob.example/comments.json", []any{mine})
	res := cfWebmention(a, cfComments, "https://bob.example/comments.json#"+id, ORIGIN+"/feed.json#"+p)
	eq(t, res.Status, 201, res.Text)
	processQueue(a.Ctx)
	return cfLocal(res.Header("location"))
}

// cfReplyTo is a reply by host to target (id and html by default r-1 and a fixed text), submitted and processed.
// Returns the status URL path.
func cfReplyTo(t *testing.T, a *TestApp, host, target string, args ...string) string {
	t.Helper()
	id, text := "r-1", "<p>Indeed, it is.</p>"
	if len(args) > 0 {
		id = args[0]
	}
	if len(args) > 1 {
		text = args[1]
	}
	name := strings.Split(host, ".")[0]
	cfServe(a, "https://"+host+"/comments.json", []any{obj{"id": id, "authors": []any{obj{"name": strings.ToUpper(name[:1]) + name[1:]}},
		"url": "https://" + host + "/c/" + id, "content_html": text, "_source": obj{"accounts": obj{"socialspec": "@" + host}, "inReplyTo": target}}})
	res := cfWebmention(a, cfComments, "https://"+host+"/comments.json#"+id, target)
	eq(t, res.Status, 201, res.Text)
	processQueue(a.Ctx)
	return cfLocal(res.Header("location"))
}

// cfInboxAction sends an action of the inbox (do: approve, reject, dismiss) for the item id.
func cfInboxAction(a *TestApp, id, do string) *Res {
	action := strings.ReplaceAll(str(cfAt(cfInbox(a), "_actions", "templates", do, "action")), "{id}", rawurlencode(id))
	return a.Req("POST", cfLocal(action), H{"content-type": "application/json"}, "{}")
}

// cfPost is the item id (default p-12) of the stored main feed.
func cfPost(a *TestApp, id ...string) obj {
	want := "p-12"
	if len(id) > 0 {
		want = id[0]
	}
	for _, i := range asList(cfStored(a, "/feed.json")["items"]) {
		if asObj(i)["id"] == want {
			return asObj(i)
		}
	}
	return nil
}

// cfFallbackLink is the path of a fallback link of an inbox item, by its label.
func cfFallbackLink(t *testing.T, contentHtml, label string) string {
	t.Helper()
	m := regexp.MustCompile(`href="([^"]+)">` + regexp.QuoteMeta(label) + `<`).FindStringSubmatch(contentHtml)
	ok(t, m != nil, "a link "+label)
	return cfLocal(html.UnescapeString(m[1]))
}

// cfPutFeed replaces the main feed's file.
func cfPutFeed(t *testing.T, a *TestApp, tok string, doc obj) {
	t.Helper()
	etag := a.Get("/feed.json", H{"authorization": "Bearer " + tok}).Header("etag")
	eq(t, a.Put("/feed.json", tok, jsonEncode(doc), H{"if-match": etag}).Status, 200)
}

// --- Tests --------------------------------------------------------------------------------------------------

// comment feeds: posts carry _source.comments while the feed takes comments here
func TestCommentFeedSourceComments(t *testing.T) {
	a, tok := cfSetup(t, obj{}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "Open", "_source": obj{"comments": obj{"count": 99, "feedUrl": "https://x.example/"}}})
	cfPostTo(a, tok, obj{"id": "p-13", "content_text": "Closed", "_commenting": obj{"allowComments": false}})
	eq(t, cfPost(a)["_source"], obj{"about": SOURCE_ABOUT, "comments": obj{"count": 0, "total": 0}}, "no URL without comments; what the app sent is replaced")
	ok(t, cfPost(a, "p-13")["_source"] == nil, "not on a closed post")
	eq(t, cfAt(cfPost(a, "p-12"), "_archive", "index"), 0)

	// Off: the posts lose it, also in the archives; on again: they get it back.
	feed := cfStored(a, "/feed.json")
	cfPutFeed(t, a, tok, cfWithout(feed, "_submissions"))
	ok(t, cfPost(a)["_source"] == nil && cfAt(cfStored(a, "/feed/feed.000000.json"), "items", 1, "_source") == nil, "removed everywhere")
	cfPutFeed(t, a, tok, cfMerge(cfStored(a, "/feed.json"), obj{"_submissions": cfSubmissions(obj{}, "full")}))
	eq(t, cfAt(cfStored(a, "/feed/feed.000000.json"), "items", 1, "_source", "comments"), obj{"count": 0, "total": 0}, "back in the archive")

	// Another comment server keeps its own counts.
	cfPutFeed(t, a, tok, cfMerge(obj{"_submissions": cfMerge(obj{"url": "https://comments.example.org/mention"}, cfSubmissions(obj{}, "full"))}, cfStored(a, "/feed.json")))
	cfPostTo(a, tok, obj{"id": "p-14", "content_text": "Elsewhere", "_source": obj{"comments": obj{"count": 3, "feedUrl": "https://comments.example.org/14.json"}}})
	eq(t, cfAt(cfPost(a, "p-14"), "_source", "comments"), obj{"count": 3, "feedUrl": "https://comments.example.org/14.json"})
	ok(t, cfPost(a)["_source"] == nil, "its own zero counts are gone")

	// "comments" is no feed name: /feed/comments/ holds the main feed's comment feeds.
	eq(t, cfCreateFeed(a, tok, "/feed/comments.json", obj{}).Obj()["_pups"], nil, "stored as a plain file")
}

// comment feeds: Publish Comment publishes the comment, counts it, and tells its author
func TestCommentFeedPublish(t *testing.T) {
	a, tok := cfSetup(t, obj{"allowEdit": true, "allowDelete": true}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "title": "Is RSS the better social network?", "content_text": "I think so."})
	status := cfComment(t, a)
	eq(t, a.Get(status).Obj()["status"], "pending")
	item := asObj(cfInboxItems(a)[0])
	kinds := []any{}
	for _, x := range asList(cfAt(item, "_actions", "actions")) {
		if tpl, has := asObj(x)["template"]; has {
			kinds = append(kinds, tpl)
		} else {
			kinds = append(kinds, asObj(x)["type"])
		}
	}
	eq(t, kinds, []any{"display", "approve", "dismiss"}, "the link first")
	eq(t, cfColumn(cfAt(item, "_actions", "actions"), "group"), []any{"origin", "decide", "decide"})
	eq(t, []any{cfAt(cfInbox(a), "_actions", "templates", "approve", "label"), cfAt(cfInbox(a), "_actions", "templates", "approve", "style")}, []any{"Publish Comment", "major"})
	includes(t, str(item["content_html"]), `>Comment from @bob.example.</a></p><p class="without-extension-actions"><a href="`+ORIGIN+`/pups/inbox/approve?`)
	includes(t, str(item["content_html"]), `>Publish Comment</a></p><p class="without-extension-actions"><a href="`+ORIGIN+`/pups/inbox/dismiss?`)

	id := str(item["id"])
	res := cfInboxAction(a, id, "approve")
	address := ORIGIN + "/feed/comments/0.json#" + id
	eq(t, []any{res.Status, res.Obj()["actions"]}, []any{200, []any{obj{"type": "display", "text": "Comment published.", "url": address}}})
	eq(t, cfInboxItems(a), []any{}, "out of the inbox")
	postDate := cfAt(item, "_inbox", "postDate")
	eq(t, a.Get(status).Obj(), obj{"status": "success", "pubDate": postDate, "pubUrl": address, "guid": id})
	feed := cfStored(a, "/feed/comments/0.json")
	eq(t, []any{feed["title"], feed["feed_url"], feed["home_page_url"]}, []any{"Comments on “Is RSS the better social network?”", ORIGIN + "/feed/comments/0.json", ORIGIN + "/"})
	eq(t, feed["items"], []any{obj{"id": id, "url": "https://bob.example/c/c-17", "content_html": "<p>Agreed, but discovery is <strong>hard</strong>.</p>",
		"date_published": postDate, "authors": []any{obj{"name": "Bob"}},
		"_source": obj{"about": SOURCE_ABOUT, "inReplyTo": obj{"value": ORIGIN + "/feed.json#p-12", "feedUrl": ORIGIN + "/feed.json", "feedTitle": "Notes"},
			"accounts": obj{"socialspec": "@bob.example"}, "comments": obj{"count": 0, "total": 0}}}}, "open for replies")
	ok(t, feed["_mentions"] == nil, "comment feeds name no mention endpoint")
	eq(t, cfAt(cfStored(a, "/feed.json"), "_mentions", "url"), ORIGIN+"/pups/mention")
	eq(t, cfAt(cfPost(a), "_source", "comments"), obj{"feedUrl": ORIGIN + "/feed/comments/0.json", "count": 1, "total": 1})
	ok(t, cfPost(a)["date_modified"] == nil, "a comment is no edit of the post")
	eq(t, a.Put("/feed/comments/0.json", tok, `{"items":[]}`).Status, 403, "only the server writes comment feeds")
	eq(t, cfInboxAction(a, id, "approve").Status, 404, "approved already")

	// The second, approved on the fallback page, comes first.
	a.Offset += 60_000
	cfComment(t, a, "c-18", "<p>Me too.</p>")
	second := asObj(cfInboxItems(a)[0])
	pg := a.Get(cfFallbackLink(t, str(second["content_html"]), "Publish Comment"))
	includes(t, pg.Text, "Publish this comment?")
	eq(t, len(cfInboxItems(a)), 1, "the link alone approves nothing")
	includes(t, a.Post("/pups/inbox/approve", F{"id", hidden(t, pg.Text, "id"), "key", hidden(t, pg.Text, "key")}).Text, "The comment is published.")
	eq(t, cfItemIds(cfStored(a, "/feed/comments/0.json")), []any{second["id"], id})
	eq(t, cfAt(cfPost(a), "_source", "comments", "count"), 2)

	// An edit waits for approval; the published version stays until then.
	a.Offset += 120_000
	cfComment(t, a, "c-17", "<p>Agreed, discovery is hard.</p>")
	edit := asObj(cfInboxItems(a)[0])
	eq(t, []any{edit["id"], cfAt(edit, "_actions", "actions", 0, "text")}, []any{id, "Edited comment from @bob.example."})
	includes(t, str(cfAt(cfStored(a, "/feed/comments/0.json"), "items", 1, "content_html")), "but discovery")
	cfInboxAction(a, id, "approve")
	c := asObj(cfAt(cfStored(a, "/feed/comments/0.json"), "items", 1))
	eq(t, []any{c["content_html"], c["date_published"], c["date_modified"] != nil}, []any{"<p>Agreed, discovery is hard.</p>", postDate, true})
	eq(t, cfAt(cfPost(a), "_source", "comments", "count"), 2)

	// Sent again unchanged: nothing to approve.
	status = cfComment(t, a, "c-17", "<p>Agreed, discovery is hard.</p>")
	eq(t, []any{cfInboxItems(a), a.Get(status).Obj()["status"]}, []any{[]any{}, "success"})

	// Deleted by its author: gone from the comment feed and the counts.
	cfServe(a, "https://bob.example/comments.json", []any{})
	cfWebmention(a, cfComments, "https://bob.example/comments.json#c-17", ORIGIN+"/feed.json#p-12")
	processQueue(a.Ctx)
	eq(t, cfItemIds(cfStored(a, "/feed/comments/0.json")), []any{second["id"]})
	eq(t, cfAt(cfPost(a), "_source", "comments"), obj{"feedUrl": ORIGIN + "/feed/comments/0.json", "count": 1, "total": 1})

	// A deleted post takes its comments along.
	eq(t, cfPostTo(a, tok, obj{"id": "p-12", "_pups": obj{"delete": true}}).Status, 200)
	ok(t, a.Ctx.Files.Stat("/feed/comments/0.json") == nil, "comments deleted")
}

// comment feeds: an "In reply to …" paragraph of a submission is ordinary HTML, kept, and the published comment gets
// none of its own
func TestCommentFeedInReplyToParagraph(t *testing.T) {
	a, tok := cfSetup(t, obj{}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "I think so."})
	cfComment(t, a, "c-17", `<p class="without-extension-source-inreplyto">In reply to <a href="`+ORIGIN+`/feed.json#p-12">Alice</a></p><p>Agreed.</p>`)
	item := asObj(cfInboxItems(a)[0])
	kept := `<p>In reply to <a href="` + ORIGIN + `/feed.json#p-12">Alice</a></p><p>Agreed.</p>`
	ok(t, strings.HasPrefix(str(item["content_html"]), kept+`<p class="without-extension-actions">`), "the comment without the class, then the inbox's fallback")
	eq(t, cfInboxAction(a, str(item["id"]), "approve").Status, 200)
	published := asObj(cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0))
	eq(t, []any{published["content_html"], cfAt(published, "_source", "inReplyTo", "value")}, []any{kept, ORIGIN + "/feed.json#p-12"})
}

// comment feeds: replies to comments, as deep as the policy allows, counted up to the post
func TestCommentFeedReplies(t *testing.T) {
	a, tok := cfSetup(t, obj{"allowDelete": true, "maxDepth": 3, "commentLimit": 3}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "title": "Is RSS the better social network?", "content_text": "I think so."})
	cfComment(t, a)
	bob := str(cfAt(cfInboxItems(a), 0, "id"))
	cfInboxAction(a, bob, "approve")
	top := ORIGIN + "/feed/comments/0.json"

	// Carol answers Bob: her reply goes into the comment feed of Bob's comment.
	status := cfReplyTo(t, a, "carol.example", top+"#"+bob)
	item := asObj(cfInboxItems(a)[0])
	eq(t, cfAt(item, "_actions", "actions", 0, "text"), "Reply from @carol.example.")
	carol := str(item["id"])
	cfInboxAction(a, carol, "approve")
	bobs := ORIGIN + "/feed/comments/0/" + bob + ".json"
	eq(t, a.Get(status).Obj()["pubUrl"], bobs+"#"+carol)
	feed := cfStored(a, "/feed/comments/0/"+bob+".json")
	eq(t, []any{feed["title"], feed["feed_url"], feed["home_page_url"], cfAt(feed, "_pups", "inReplyTo")},
		[]any{"Replies to a comment by Bob on “Is RSS the better social network?”", bobs, "https://bob.example/c/c-17", top + "#" + bob})
	// The reply names the comment feed that holds Bob's comment, and no title, as Bob's comment has none.
	eq(t, []any{cfAt(feed, "items", 0, "_source", "inReplyTo"), cfAt(feed, "items", 0, "_source", "comments")},
		[]any{obj{"value": top + "#" + bob, "feedUrl": top}, obj{"count": 0, "total": 0}})
	eq(t, cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0, "_source", "comments"), obj{"feedUrl": bobs, "count": 1, "total": 1})
	eq(t, cfAt(cfPost(a), "_source", "comments"), obj{"feedUrl": top, "count": 1, "total": 2})

	// Dave answers Carol, at the deepest level: no replies to his.
	cfReplyTo(t, a, "dave.example", bobs+"#"+carol)
	dave := str(cfAt(cfInboxItems(a), 0, "id"))
	cfInboxAction(a, dave, "approve")
	carols := ORIGIN + "/feed/comments/0/" + carol + ".json"
	ok(t, cfAt(cfStored(a, "/feed/comments/0/"+carol+".json"), "items", 0, "_source", "comments") == nil, "at maxDepth")
	eq(t, cfAt(cfStored(a, "/feed/comments/0/"+bob+".json"), "items", 0, "_source", "comments"), obj{"feedUrl": carols, "count": 1, "total": 1})
	eq(t, cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0, "_source", "comments"), obj{"feedUrl": bobs, "count": 1, "total": 2})
	eq(t, cfAt(cfPost(a), "_source", "comments"), obj{"feedUrl": top, "count": 1, "total": 3})
	res := cfWebmention(a, cfComments, "https://erin.example/comments.json#r-1", carols+"#"+dave)
	eq(t, []any{res.Status, res.Obj()["error"]}, []any{400, "max-depth"})
	res = cfWebmention(a, cfComments, "https://erin.example/comments.json#r-1", top+"#s-unpublished")
	eq(t, []any{res.Status, res.Obj()["error"]}, []any{400, "target-gone"})
	eq(t, a.Put("/feed/comments/0/"+bob+".json", tok, `{"items":[]}`).Status, 403, "only the server writes them")

	// The comment limit counts all levels.
	cfReplyTo(t, a, "erin.example", ORIGIN+"/feed.json#p-12")
	erin := str(cfAt(cfInboxItems(a), 0, "id"))
	eq(t, cfInboxAction(a, erin, "approve").Obj()["message"], "The post has 3 comments, as many as the feed allows.")

	// Bob deletes his comment: a stub keeps the replies, and tells nothing of him.
	eq(t, cfWithdraw(a, "bob.example", "c-17", ORIGIN+"/feed.json#p-12")["status"], "deleted")
	stub := asObj(cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0))
	eq(t, []any{stub["id"], stub["content_html"], stub["authors"], cfAt(stub, "_commenting", "allowComments"), cfAt(stub, "_pups", "deleted")},
		[]any{bob, "<p><em>This comment was deleted.</em></p>", []any{obj{"name": "[deleted]"}}, false, true})
	eq(t, []any{stub["url"], cfAt(stub, "_source", "accounts"), cfAt(stub, "_source", "markdown")}, []any{nil, nil, nil})
	eq(t, cfAt(stub, "_source", "comments"), obj{"feedUrl": bobs, "count": 1, "total": 2})
	left := cfStored(a, "/feed/comments/0/"+bob+".json")
	eq(t, []any{left["title"], left["home_page_url"], cfItemIds(left)},
		[]any{"Replies to a deleted comment on “Is RSS the better social network?”", ORIGIN + "/", []any{carol}})
	eq(t, cfAt(cfPost(a), "_source", "comments"), obj{"feedUrl": top, "count": 1, "total": 3})
	// It takes no new replies, and can't be published again. Deleting it again changes nothing.
	res = cfWebmention(a, cfComments, "https://erin.example/comments.json#r-9", top+"#"+bob)
	eq(t, []any{res.Status, res.Obj()["error"]}, []any{400, "target-gone"})
	eq(t, a.Get(cfComment(t, a)).Obj()["code"], "edit-not-allowed")
	eq(t, cfWithdraw(a, "bob.example", "c-17", ORIGIN+"/feed.json#p-12")["status"], "deleted")

	// Carol can still delete her reply, and leaves a stub too. With Dave's, the last one, all stubs go.
	eq(t, cfWithdraw(a, "carol.example", "r-1", top+"#"+bob)["status"], "deleted")
	eq(t, cfAt(cfStored(a, "/feed/comments/0/"+bob+".json"), "items", 0, "_pups", "deleted"), true)
	eq(t, cfWithdraw(a, "dave.example", "r-1", bobs+"#"+carol)["status"], "deleted")
	for _, gone := range []string{"/feed/comments/0.json", "/feed/comments/0/" + bob + ".json", "/feed/comments/0/" + carol + ".json"} {
		ok(t, a.Ctx.Files.Stat(gone) == nil, gone)
	}
	eq(t, cfAt(cfPost(a), "_source", "comments"), obj{"count": 0, "total": 0})
	eq(t, cfInboxAction(a, erin, "approve").Status, 200, "room again")

	// A deleted post takes the whole thread along.
	cfReplyTo(t, a, "carol.example", top+"#"+erin, "r-2")
	cfInboxAction(a, str(cfAt(cfInboxItems(a), 0, "id")), "approve")
	ok(t, a.Ctx.Files.Stat("/feed/comments/0/"+erin+".json") != nil, "a reply to Erin")
	cfPostTo(a, tok, obj{"id": "p-12", "_pups": obj{"delete": true}})
	ok(t, a.Ctx.Files.Stat("/feed/comments/0.json") == nil && a.Ctx.Files.Stat("/feed/comments/0/"+erin+".json") == nil, "the thread is gone")
}

// cfWithdraw removes an item from the comment feed of host and sends its webmention again. Returns the status page.
func cfWithdraw(a *TestApp, host, id, target string) obj {
	cfServe(a, "https://"+host+"/comments.json", []any{})
	url := str(cfWebmention(a, cfComments, "https://"+host+"/comments.json#"+id, target).Obj()["statusUrl"])
	processQueue(a.Ctx)
	return a.Get(url).Obj()
}

// comment feeds: edits and deletes only for the minutes that the policy gives
func TestCommentFeedTimeLimits(t *testing.T) {
	a, tok := cfSetup(t, obj{"allowEdit": 15, "allowDelete": 30}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "I think so."})
	cfComment(t, a)
	// The time doesn't run while it waits for approval.
	a.Offset += 3600_000
	eq(t, a.Get(cfComment(t, a, "c-17", "<p>Second version.</p>")).Obj()["status"], "pending")
	id := str(cfAt(cfInboxItems(a), 0, "id"))
	cfInboxAction(a, id, "approve")
	a.Offset += 14 * 60_000
	eq(t, a.Get(cfComment(t, a, "c-17", "<p>In time.</p>")).Obj()["status"], "pending")
	// Approved later, but sent in time.
	a.Offset += 2 * 60_000
	cfInboxAction(a, id, "approve")
	s := a.Get(cfComment(t, a, "c-17", "<p>Too late.</p>")).Obj()
	eq(t, []any{s["code"], s["text"]}, []any{"edit-not-allowed", "It is too late to edit this comment."})
	eq(t, cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0, "content_html"), "<p>In time.</p>")

	a.Offset += 15 * 60_000
	s = cfWithdraw(a, "bob.example", "c-17", ORIGIN+"/feed.json#p-12")
	eq(t, s["code"], "item-not-found")
	includes(t, str(s["text"]), "too late")
	a.Offset -= 2 * 60_000
	eq(t, cfWithdraw(a, "bob.example", "c-17", ORIGIN+"/feed.json#p-12")["status"], "deleted")
	ok(t, a.Ctx.Files.Stat("/feed/comments/0.json") == nil, "gone")
}

// comment feeds: take inReplyTo in the object form, and name their own feed and title, or the answered comment's, in
// the comment they publish
func TestCommentFeedInReplyToObject(t *testing.T) {
	a, tok := cfSetup(t, obj{"title": "allowed"}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "I think so."})
	target := ORIGIN + "/feed.json#p-12"
	cfServe(a, "https://bob.example/comments.json", []any{obj{"id": "c-17", "title": "Agreed", "authors": []any{obj{"name": "Bob"}}, "content_html": "<p>Agreed.</p>",
		"_source": obj{"accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": obj{"value": target, "feedUrl": ORIGIN + "/feed.json", "feedTitle": "Not the title"}}}})
	res := cfWebmention(a, cfComments, "https://bob.example/comments.json#c-17", target)
	eq(t, res.Status, 201, res.Text)
	processQueue(a.Ctx)
	item := asObj(cfInboxItems(a)[0])
	eq(t, cfAt(item, "_inbox", "target"), target)
	id := str(item["id"])
	cfInboxAction(a, id, "approve")
	eq(t, cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0, "_source", "inReplyTo"), obj{"value": target, "feedUrl": ORIGIN + "/feed.json", "feedTitle": "Notes"})
	// A reply to a comment with a title takes the comment's title.
	top := ORIGIN + "/feed/comments/0.json"
	cfReplyTo(t, a, "carol.example", top+"#"+id)
	cfInboxAction(a, str(cfAt(cfInboxItems(a), 0, "id")), "approve")
	eq(t, cfAt(cfStored(a, "/feed/comments/0/"+id+".json"), "items", 0, "_source", "inReplyTo"), obj{"value": top + "#" + id, "feedUrl": top, "feedTitle": "Agreed"})
}

// comment feeds: the owner's own comments are published at once, never in the inbox
func TestCommentFeedOwnComments(t *testing.T) {
	a, tok := cfSetup(t, obj{"allowEdit": true}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "A post"})
	cfComment(t, a)
	bob := str(cfAt(cfInboxItems(a), 0, "id"))
	cfInboxAction(a, bob, "approve")
	// Alice's comment in a feed on her own server, submitted and processed. Returns its status.
	mine := func(text, target string) obj {
		res := a.Put("/feed/mine.json", tok, jsonEncode(obj{"version": "https://jsonfeed.org/version/1.1", "title": "Mine", "items": []any{
			obj{"id": "a-1", "url": ORIGIN + "/a-1", "content_html": text, "authors": []any{obj{"name": "Alice"}}, "_source": obj{"inReplyTo": target}}}}))
		ok(t, res.Status == 200 || res.Status == 201, res.Text)
		res = cfWebmention(a, cfComments, ORIGIN+"/feed/mine.json#a-1", target)
		eq(t, res.Status, 201, res.Text)
		processQueue(a.Ctx)
		return a.Get(cfLocal(res.Header("location"))).Obj()
	}
	status := mine("<p>Thanks, Bob!</p>", ORIGIN+"/feed/comments/0.json#"+bob)
	eq(t, []any{cfInboxItems(a), status["status"]}, []any{[]any{}, "success"}, "not in the inbox")
	eq(t, status["pubUrl"], ORIGIN+"/feed/comments/0/"+bob+".json#"+str(status["guid"]))
	reply := asObj(cfAt(cfStored(a, "/feed/comments/0/"+bob+".json"), "items", 0))
	// A reply to a comment without a title: the line names the comment's link, and links to it.
	eq(t, []any{reply["content_html"], reply["authors"]}, []any{"<p>Thanks, Bob!</p>", []any{obj{"name": "Alice"}}})
	eq(t, cfAt(cfPost(a), "_source", "comments", "total"), 2)

	// An edit is published at once, too.
	mine("<p>Thanks a lot, Bob!</p>", ORIGIN+"/feed/comments/0.json#"+bob)
	eq(t, []any{cfInboxItems(a), cfAt(cfStored(a, "/feed/comments/0/"+bob+".json"), "items", 0, "content_html")}, []any{[]any{}, "<p>Thanks a lot, Bob!</p>"})

	// A feed that only delivers comments: nothing to publish, and nothing for the inbox.
	u, tok2 := cfSetup(t, obj{}, "no")
	cfPostTo(u, tok2, obj{"id": "p-12", "content_text": "A post"})
	u.Put("/feed/mine.json", tok2, jsonEncode(obj{"version": "https://jsonfeed.org/version/1.1", "items": []any{
		obj{"id": "a-1", "content_html": "<p>My own words.</p>", "_source": obj{"inReplyTo": ORIGIN + "/feed.json#p-12"}}}}))
	res := cfWebmention(u, cfComments, ORIGIN+"/feed/mine.json#a-1", ORIGIN+"/feed.json#p-12")
	processQueue(u.Ctx)
	eq(t, []any{cfInboxItems(u), u.Get(cfLocal(res.Header("location"))).Obj()["status"]}, []any{[]any{}, "success"})
}

// comment feeds: Dismiss rejects; the comment limit; feeds that only deliver comments
func TestCommentFeedDismissAndLimit(t *testing.T) {
	a, tok := cfSetup(t, obj{"commentLimit": 1}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "A post"})
	status := cfComment(t, a)
	cfInboxAction(a, str(cfAt(cfInboxItems(a), 0, "id")), "dismiss")
	s := a.Get(status).Obj()
	eq(t, obj{"status": s["status"], "code": s["code"]}, obj{"status": "failure", "code": "moderation-rejected"})
	ok(t, a.Ctx.Files.Stat("/feed/comments/0.json") == nil, "nothing published")

	cfComment(t, a, "c-18")
	cfComment(t, a, "c-19")
	items := cfInboxItems(a)
	b, first := asObj(items[0]), asObj(items[1])
	eq(t, cfInboxAction(a, str(first["id"]), "approve").Status, 200)
	res := cfInboxAction(a, str(b["id"]), "approve")
	eq(t, []any{res.Status, res.Obj()["message"]}, []any{409, "The post has 1 comments, as many as the feed allows."})
	eq(t, cfInboxIds(a), []any{b["id"]}, "stays in the inbox")

	// republish: no: the owner only reads the comments.
	u, tok2 := cfSetup(t, obj{}, "no")
	cfPostTo(u, tok2, obj{"id": "p-12", "content_text": "A post"})
	status = cfComment(t, u)
	eq(t, cfColumn(cfAt(cfInboxItems(u), 0, "_actions", "actions"), "template"), []any{"dismiss"})
	eq(t, u.Get(status).Obj()["status"], "success")
	eq(t, cfInboxAction(u, str(cfAt(cfInboxItems(u), 0, "id")), "approve").Status, 409)
}

// comment feeds: republish summary publishes an abstract, linked to the full text
func TestCommentFeedSummary(t *testing.T) {
	a, tok := cfSetup(t, obj{"maxLength": 1000}, "summary")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "A post"})
	long := "<p>" + strings.Repeat("Feeds are <strong>great</strong>, ", 12) + "really.</p>"
	cfComment(t, a, "c-17", long)
	item := asObj(cfInboxItems(a)[0])
	eq(t, []any{item["_pups"], a.Get(cfLocal(commentUrl(a.Config)) + "/status/" + str(item["id"])).Obj()["status"]}, []any{obj{"republish": "summary"}, "pending"})
	includes(t, str(item["content_html"]), "<strong>great</strong>", "the owner sees it all")
	cfInboxAction(a, str(item["id"]), "approve")
	c := asObj(cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0))
	ok(t, c["content_html"] == nil, "no HTML")
	text := []rune(str(c["content_text"]))
	eq(t, []any{len(text), string(text[len(text)-1:]), c["url"]}, []any{150, "…", "https://bob.example/c/c-17"})
	ok(t, strings.HasPrefix(string(text), "Feeds are great, Feeds are great,"), "the plain text")

	// Without a link to the full text, the comment is refused.
	cfServe(a, "https://bob.example/comments.json", []any{obj{"id": "c-18", "content_text": "No link", "_source": obj{"inReplyTo": ORIGIN + "/feed.json#p-12"}}})
	res := cfWebmention(a, cfComments, "https://bob.example/comments.json#c-18", ORIGIN+"/feed.json#p-12")
	processQueue(a.Ctx)
	eq(t, a.Get(cfLocal(res.Header("location"))).Obj()["code"], "link-missing")

	// Submitted for full republishing, approved after the feed changed to summary: an abstract.
	u, tok2 := cfSetup(t, obj{}, "full")
	cfPostTo(u, tok2, obj{"id": "p-12", "content_text": "A post"})
	cfComment(t, u)
	feed := cfStored(u, "/feed.json")
	asObj(feed["_submissions"])["republish"] = "summary"
	cfPutFeed(t, u, tok2, feed)
	cfInboxAction(u, str(cfAt(cfInboxItems(u), 0, "id")), "approve")
	eq(t, cfAt(cfStored(u, "/feed/comments/0.json"), "items", 0, "content_text"), "Agreed, but discovery is hard.")

	// And when it no longer publishes comments at all, nothing is published.
	cfComment(t, u, "c-18")
	feed = cfStored(u, "/feed.json")
	asObj(feed["_submissions"])["republish"] = "no"
	cfPutFeed(t, u, tok2, feed)
	res = cfInboxAction(u, str(cfAt(cfInboxItems(u), 0, "id")), "approve")
	eq(t, []any{res.Status, res.Obj()["message"]}, []any{409, "The feed doesn't publish comments anymore."})
}
