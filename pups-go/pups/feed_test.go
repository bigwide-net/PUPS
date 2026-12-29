package pups

// Kept feeds (PUPS Feeds): the server keeps the archives (JSON Feed Archives) of feed files with the _pups marker. A
// port of pups-php's tests/feed_test.php.

import (
	"fmt"
	"strings"
	"testing"
)

const feedURL = ORIGIN + "/feed.json"

// feedArchive is the URL of archive n of the main feed.
func feedArchive(n int) string {
	return fmt.Sprintf(ORIGIN+"/feed/feed.%06d.json", n)
}

// feedApp is a server and a token with the main feed's scopes.
func feedApp(t *testing.T, config map[string]any) (*TestApp, string) {
	t.Helper()
	c := map[string]any{"writes_per_minute": 10000}
	for k, v := range config {
		c[k] = v
	}
	a := newApp(t, TestOpts{Config: c})
	return a, str(a.Connect(a.RegisterClient("app.example"), "write:/feed.json write:/feed/ write:/appdata/app.example/")["access_token"])
}

func feedBody(extra obj) string {
	doc := obj{"version": "https://jsonfeed.org/version/1.1", "title": "Notes", "items": []any{}, "_pups": obj{"pupsControlled": true}}
	for k, v := range extra {
		doc[k] = v
	}
	return jsonEncode(doc)
}

func feedCreate(a *TestApp, tok, path string, extra obj) *Res {
	return a.Put(path, tok, feedBody(extra), H{"if-none-match": "*"})
}

func feedPost(a *TestApp, tok string, item obj, path ...string) *Res {
	p := "/feed.json"
	if len(path) > 0 {
		p = path[0]
	}
	return a.Req("POST", p, H{"authorization": "Bearer " + tok, "content-type": "application/json"}, jsonEncode(item))
}

func feedStored(a *TestApp, path string) obj {
	v, _ := jsonDecodeString(strOrDefault(a.Ctx.Files.Read(path), "null"))
	return asObj(v)
}

func feedItemIds(doc obj) []any {
	out := []any{}
	for _, i := range asList(doc["items"]) {
		out = append(out, asObj(i)["id"])
	}
	return out
}

func feedIndexes(doc obj) []any {
	out := []any{}
	for _, i := range asList(doc["items"]) {
		out = append(out, asObj(asObj(i)["_archive"])["index"])
	}
	return out
}

func feedPostMany(t *testing.T, a *TestApp, tok string, from, to int) {
	t.Helper()
	for i := from; i <= to; i++ {
		eq(t, feedPost(a, tok, obj{"id": fmt.Sprintf("p%d", i), "content_text": fmt.Sprintf("Post %d", i)}).Status, 201, fmt.Sprintf("post %d", i))
	}
}

// feedRange is PHP's range(from, to), counting down if to < from; with prefix, as strings.
func feedRange(from, to int, prefix ...string) []any {
	out := []any{}
	step := 1
	if to < from {
		step = -1
	}
	for i := from; ; i += step {
		if len(prefix) > 0 {
			out = append(out, fmt.Sprintf("%s%d", prefix[0], i))
		} else {
			out = append(out, i)
		}
		if i == to {
			return out
		}
	}
}

func feedItem(doc obj, i int) obj {
	return asObj(asList(doc["items"])[i])
}

// kept feeds: creating a feed sets the fixed fields and answers with the feed as stored
func TestFeedCreate(t *testing.T) {
	a, tok := feedApp(t, nil)
	res := feedCreate(a, tok, "/feed.json", obj{"home_page_url": "https://elsewhere.example/", "description": "Mine"})
	eq(t, res.Status, 201)
	doc := res.Obj()
	eq(t, []any{doc["home_page_url"], doc["feed_url"], doc["description"], doc["items"], asObj(doc["_pups"])["pupsControlled"]}, []any{ORIGIN + "/", feedURL, "Mine", []any{}, true})
	includes(t, str(doc["user_comment"]), "Personal Upload Server")
	ok(t, doc["_archive"] == nil, "no archives without items")
	ok(t, !res.HasHeader("etag"), "no ETag: the server changed what was sent")
	eq(t, res.Header("content-location"), feedURL)
	eq(t, feedStored(a, "/feed.json"), doc)
	kept := a.Get("/personal-storage.json").Obj()["kept_feeds"]
	ok(t, kept != nil && kept != false, "the configuration document says so")
}

// kept feeds: posted items get indexes and go into archives of 20; the feed file keeps the newest 30
func TestFeedArchives(t *testing.T) {
	a, tok := feedApp(t, nil)
	feedCreate(a, tok, "/feed.json", nil)
	res := feedPost(a, tok, obj{"id": "p0", "content_text": "Post 0"})
	item := asObj(res.Obj()["item"])
	eq(t, []any{res.Status, res.Header("location"), res.Obj()["address"], asObj(item["_archive"])["index"]},
		[]any{201, feedArchive(0) + "#p0", feedArchive(0) + "#p0", 0})
	_, isStr := item["date_published"].(string)
	ok(t, isStr, "date_published is set")
	feedPostMany(t, a, tok, 1, 44)

	feed := feedStored(a, "/feed.json")
	eq(t, feedItemIds(feed), feedRange(44, 15, "p"))
	eq(t, feed["_archive"], obj{"about": ARCHIVE_SPEC, "archive_url": feedArchive(2), "archive_template": ORIGIN + "/feed/feed.{number}.json", "archive_size": 20})
	ok(t, feed["next_url"] == nil, "no next_url")
	arch := []obj{feedStored(a, "/feed/feed.000000.json"), feedStored(a, "/feed/feed.000001.json"), feedStored(a, "/feed/feed.000002.json")}
	eq(t, []any{feedIndexes(arch[0]), feedIndexes(arch[1]), feedIndexes(arch[2])}, []any{feedRange(19, 0), feedRange(39, 20), feedRange(44, 40)})
	_, has0 := arch[0]["next_url"]
	eq(t, []any{arch[0]["_archive"], asObj(arch[2]["_archive"])["next_index"], arch[2]["next_url"], arch[1]["next_url"], has0},
		[]any{obj{"about": ARCHIVE_SPEC, "updates_url": feedURL, "number": 0}, 45, feedArchive(1), feedArchive(0), false})
	ok(t, asObj(arch[1]["_archive"])["next_index"] == nil, "only the newest archive has the counter")
	eq(t, []any{arch[1]["feed_url"], arch[1]["title"], asObj(arch[1]["_pups"])["pupsControlled"]}, []any{feedArchive(1), "Notes", true})
	includes(t, str(arch[1]["user_comment"]), "This is an archive of "+feedURL)
}

// kept feeds: an item is replaced by its index, or by its id while it is among the newest
func TestFeedReplace(t *testing.T) {
	a, tok := feedApp(t, nil)
	feedCreate(a, tok, "/feed.json", nil)
	feedPostMany(t, a, tok, 0, 44)
	old := feedItem(feedStored(a, "/feed/feed.000000.json"), 19)
	eq(t, old["id"], "p0")

	// An old item, named by its index.
	edited := copyObj(old)
	edited["content_text"] = "Edited"
	res := feedPost(a, tok, edited)
	item := asObj(res.Obj()["item"])
	eq(t, []any{res.Status, res.Obj()["address"], item["content_text"], item["date_published"]}, []any{200, feedArchive(0) + "#p0", "Edited", old["date_published"]})
	ok(t, item["date_modified"] != nil, "date_modified is set")
	eq(t, feedItem(feedStored(a, "/feed/feed.000000.json"), 19)["content_text"], "Edited")

	// Sent again unchanged: nothing is written.
	etag := a.Ctx.Files.Stat("/feed/feed.000000.json").ETag
	eq(t, feedPost(a, tok, feedItem(feedStored(a, "/feed/feed.000000.json"), 19)).Status, 200)
	eq(t, a.Ctx.Files.Stat("/feed/feed.000000.json").ETag, etag, "unchanged")

	// A repeated request for a new item replaces it instead of adding it twice.
	eq(t, feedPost(a, tok, obj{"id": "p44", "content_text": "Post 44 again"}).Status, 200)
	a2 := feedStored(a, "/feed/feed.000002.json")
	eq(t, []any{len(asList(a2["items"])), asObj(a2["_archive"])["next_index"]}, []any{5, 45})
	eq(t, feedItem(feedStored(a, "/feed.json"), 0)["content_text"], "Post 44 again", "the feed file has the new version")

	// An index that no item has, or that belongs to another item.
	eq(t, feedPost(a, tok, obj{"id": "p3", "content_text": "x", "_archive": obj{"index": 4}}).Status, 404)
	eq(t, feedPost(a, tok, obj{"content_text": "no content", "id": "p5", "_archive": obj{"index": 5}}).Status, 200)
	eq(t, feedPost(a, tok, obj{"id": "p6"}).Obj()["error"], "invalid_request", "content is required")
}

// kept feeds: deleting an item leaves a gap and fills the feed file up again from the archives
func TestFeedDelete(t *testing.T) {
	a, tok := feedApp(t, nil)
	feedCreate(a, tok, "/feed.json", nil)
	feedPostMany(t, a, tok, 0, 44)
	res := feedPost(a, tok, obj{"id": "p30", "_pups": obj{"delete": true}})
	eq(t, []any{res.Status, res.Obj()["address"], asObj(res.Obj()["item"])["content_text"]}, []any{200, feedArchive(1) + "#p30", "Post 30"})
	feed := feedStored(a, "/feed.json")
	items := asList(feed["items"])
	eq(t, []any{len(items), asObj(items[len(items)-1])["id"], contains(feedItemIds(feed), any("p30"))}, []any{30, "p14", false})
	eq(t, len(asList(feedStored(a, "/feed/feed.000001.json")["items"])), 19, "never rebalanced")
	// An old item, found without its index.
	eq(t, feedPost(a, tok, obj{"id": "p2", "_pups": obj{"delete": true}}).Status, 200)
	eq(t, len(asList(feedStored(a, "/feed/feed.000000.json")["items"])), 19)
	eq(t, feedPost(a, tok, obj{"id": "p2", "_pups": obj{"delete": true}}).Status, 404)
	eq(t, feedPost(a, tok, obj{"id": "p2", "content_text": "Back", "_archive": obj{"index": 2}}).Status, 404, "a deleted item stays deleted")
	eq(t, asObj(asObj(feedPost(a, tok, obj{"id": "p45", "content_text": "New"}).Obj()["item"])["_archive"])["index"], 45, "indexes are not used again")
}

// kept feeds: a PUT of the feed file adds, changes and deletes items, and changes the settings
func TestFeedPut(t *testing.T) {
	a, tok := feedApp(t, nil)
	feedCreate(a, tok, "/feed.json", nil)
	feedPostMany(t, a, tok, 0, 24)
	feed := feedStored(a, "/feed.json")
	etag := a.Get("/feed.json").Header("etag")
	feed["title"] = "Renamed"
	feed["_submissions"] = obj{"url": "https://rm.example/m"}
	items := asList(feed["items"])
	asObj(items[1])["content_text"] = "Changed"  // p23, in archive 1
	items = append(items[:10:10], items[11:]...) // p14, in archive 0
	items = append([]any{obj{"id": "n1", "content_text": "New 1"}, obj{"id": "n2", "content_text": "New 2"}}, items...)
	feed["items"] = items
	asObj(feed["_archive"])["archive_url"] = "https://evil.example/x.json"
	res := a.Put("/feed.json", tok, jsonEncode(feed), H{"if-match": etag})
	eq(t, res.Status, 200)
	doc := res.Obj()
	eq(t, []any{doc["title"], asObj(doc["_archive"])["archive_url"], asObj(doc["_submissions"])["url"]}, []any{"Renamed", feedArchive(1), "https://rm.example/m"})
	eq(t, feedItemIds(doc)[:3], []any{"n1", "n2", "p24"}, "in the order of the feed")
	eq(t, feedIndexes(doc)[:2], []any{26, 25})
	a0 := feedStored(a, "/feed/feed.000000.json")
	a1 := feedStored(a, "/feed/feed.000001.json")
	eq(t, []any{contains(feedItemIds(a0), any("p14")), feedItem(a1, 3)["content_text"], feedItemIds(a1)[0]}, []any{false, "Changed", "n1"})
	ok(t, feedItem(a1, 3)["date_modified"] != nil, "date_modified is set")
	ok(t, a1["_submissions"] == nil, "archives never carry _submissions")
	eq(t, a.Put("/feed.json", tok, jsonEncode(feed), H{"if-match": etag}).Status, 412, "ETags as always")

	// Duplicate ids are refused.
	asObj(asList(doc["items"])[1])["id"] = asObj(asList(doc["items"])[0])["id"]
	eq(t, a.Put("/feed.json", tok, jsonEncode(doc), H{"if-match": a.Get("/feed.json").Header("etag")}).Status, 400)
}

// kept feeds: apps never write archives; feeds without the marker are ordinary files
func TestFeedPlainFiles(t *testing.T) {
	a, tok := feedApp(t, nil)
	feedCreate(a, tok, "/feed.json", nil)
	feedPost(a, tok, obj{"id": "p0", "content_text": "Post 0"})
	eq(t, a.Put("/feed/feed.000000.json", tok, feedBody(nil)).Status, 403)
	eq(t, a.Req("DELETE", "/feed/feed.000000.json", H{"authorization": "Bearer " + tok}, "").Status, 403)

	plain := jsonEncode(obj{"version": "https://jsonfeed.org/version/1.1", "title": "By hand", "items": []any{obj{"id": "x", "content_text": "X"}}})
	eq(t, a.Put("/feed/photos.json", tok, plain).Status, 201)
	eq(t, strOrDefault(a.Ctx.Files.Read("/feed/photos.json"), ""), plain, "stored as sent")
	eq(t, feedPost(a, tok, obj{"content_text": "Hi"}, "/feed/photos.json").Obj()["error"], "not_pups_controlled")
	eq(t, a.Put("/feed/photos/feed.000000.json", tok, plain).Status, 201, "archives of a feed without the marker are files too")
	eq(t, feedPost(a, tok, obj{"content_text": "Hi"}, "/feed/nothing.json").Status, 404)
	eq(t, feedPost(a, tok, obj{"content_text": "Hi"}, "/appdata/app.example/feed.json").Status, 404, "POST only on feed files")
	eq(t, a.Put("/feed.json", tok, jsonEncode(obj{"_pups": obj{"pupsControlled": true}, "title": "x"})).Status, 400, "a kept feed file must be a JSON Feed")
}

// kept feeds: a handed-over feed gets archives with its items, oldest first, continuing its next_url
func TestFeedHandedOver(t *testing.T) {
	a, tok := feedApp(t, nil)
	items := []any{}
	for i := 24; i >= 0; i-- {
		items = append(items, obj{"id": fmt.Sprintf("h%d", i), "content_text": fmt.Sprintf("Hand %d", i)})
	}
	a.Ctx.Files.Write("/feed.json", jsonEncode(obj{"version": "https://jsonfeed.org/version/1", "title": "By hand", "author": obj{"name": "Alice"},
		"next_url": "https://alice.pups.test/old/page2.json", "_pups": obj{"pupsControlled": true}, "items": items}))
	eq(t, asObj(asObj(feedPost(a, tok, obj{"id": "new", "content_text": "New"}).Obj()["item"])["_archive"])["index"], 25)
	a0 := feedStored(a, "/feed/feed.000000.json")
	last := asObj(asList(a0["items"])[len(asList(a0["items"]))-1])
	eq(t, []any{feedIndexes(a0)[0], last["id"], asObj(last["_archive"])["index"], a0["next_url"]}, []any{19, "h0", 0, "https://alice.pups.test/old/page2.json"})
	eq(t, feedItemIds(feedStored(a, "/feed/feed.000001.json")), []any{"new", "h24", "h23", "h22", "h21", "h20"})
	feed := feedStored(a, "/feed.json")
	_, hasAuthor := feed["author"]
	_, hasNext := feed["next_url"]
	eq(t, []any{feed["version"], feed["authors"], hasAuthor, hasNext, feedItem(feed, 0)["id"]},
		[]any{"https://jsonfeed.org/version/1.1", []any{obj{"name": "Alice"}}, false, false, "new"})
}

// kept feeds: new items get the URL of their page from the post URL template
func TestFeedPostUrls(t *testing.T) {
	a, tok := feedApp(t, nil)
	a.Ctx.Files.Write("/.well-known/host-meta.json", jsonEncode(obj{"links": []any{}, "properties": obj{"https://bigwide.net/ns/post-url-template": ORIGIN + "/p/{feed}/post/{index}"}}))
	feedCreate(a, tok, "/feed/photos.json", nil)
	res := feedPost(a, tok, obj{"id": "a", "content_text": "A"}, "/feed/photos.json")
	eq(t, res.JSON(), obj{
		"item": obj{"id": "a", "content_text": "A", "date_published": feedItem(feedStored(a, "/feed/photos/feed.000000.json"), 0)["date_published"],
			"_archive": obj{"index": 0}, "url": ORIGIN + "/p/feed/photos/post/0"},
		"address": ORIGIN + "/feed/photos/feed.000000.json#a",
	})
	eq(t, asObj(feedPost(a, tok, obj{"id": "b", "content_text": "B", "url": "https://elsewhere.example/b"}, "/feed/photos.json").Obj()["item"])["url"], "https://elsewhere.example/b")
	eq(t, asObj(feedStored(a, "/feed/photos.json")["_archive"])["archive_template"], ORIGIN+"/feed/photos/feed.{number}.json")
}

// kept feeds: name the mention endpoint in _mentions while mentions are on (Mentions), the server's, not in archives
func TestFeedMentions(t *testing.T) {
	mentions := obj{"about": "https://github.com/bigwide-net/RFCs/blob/main/Interactions/Mentions.md", "url": ORIGIN + "/pups/mention"}
	a, tok := feedApp(t, map[string]any{"mentions": true})
	feedCreate(a, tok, "/feed.json", obj{"_mentions": obj{"url": "https://elsewhere.example/mention"}})
	feedPost(a, tok, obj{"id": "a", "content_text": "A"})
	eq(t, feedStored(a, "/feed.json")["_mentions"], mentions)
	ok(t, feedStored(a, "/feed/feed.000000.json")["_mentions"] == nil, "no _mentions in archives")
	feedCreate(a, tok, "/feed/photos.json", nil)
	eq(t, feedStored(a, "/feed/photos.json")["_mentions"], mentions)

	a, tok = feedApp(t, nil)
	feedCreate(a, tok, "/feed.json", obj{"_mentions": obj{"url": "https://elsewhere.example/mention"}})
	feedPost(a, tok, obj{"id": "a", "content_text": "A"})
	ok(t, feedStored(a, "/feed.json")["_mentions"] == nil, "none while mentions are off")
	ok(t, feedStored(a, "/feed/feed.000000.json")["_mentions"] == nil, "none in archives")
}

// kept feeds: items through the POST fallback
func TestFeedPostFallback(t *testing.T) {
	a, tok := feedApp(t, map[string]any{"post_fallback": true})
	eq(t, a.Req("POST", "/pups/post?method=PUT&path=%2Ffeed.json", H{"authorization": "Bearer " + tok, "content-type": "application/json", "if-none-match": "*"}, feedBody(nil)).Status, 201)
	res := a.Req("POST", "/pups/post?method=POST&path=%2Ffeed.json", H{"authorization": "Bearer " + tok, "content-type": "application/json"}, `{"content_text":"Hi"}`)
	item := asObj(res.Obj()["item"])
	eq(t, []any{res.Status, asObj(item["_archive"])["index"]}, []any{201, 0})
	ok(t, strings.HasPrefix(str(item["id"]), "p-"), "the server gives an id")
}

// kept feeds: the storage quota applies to the files the server writes
func TestFeedQuota(t *testing.T) {
	a, tok := feedApp(t, map[string]any{"max_storage_bytes": 6000})
	feedCreate(a, tok, "/feed.json", nil)
	res := feedPost(a, tok, obj{"id": "big", "content_text": strings.Repeat("x", 5000)})
	eq(t, []any{res.Status, res.Obj()["error"]}, []any{507, "insufficient_storage"})
	eq(t, feedStored(a, "/feed.json")["items"], []any{}, "nothing was written")
	ok(t, a.Ctx.Files.Stat("/feed/feed.000000.json") == nil, "no archive")
}
