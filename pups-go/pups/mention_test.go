package pups

// The built-in receiver: mentions and comments (Feed Submissions) into the inbox (PUPS Inbox), with Dismiss (Feed
// Actions, Fallback HTML).
// The helpers keep the names of pups-php's tests/mention_test.php, which other tests use too.

import (
	"html"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const MENTION = ORIGIN + "/pups/mention"
const COMMENTS = ORIGIN + "/pups/comments"
const SRC = "http://source.scripting.com/"

// receiver is a server with the receiver on, as it is by default.
func receiver(tb testing.TB, config ...map[string]any) *TestApp {
	c := map[string]any{}
	if len(config) > 0 {
		for k, v := range config[0] {
			c[k] = v
		}
	}
	c["mentions"], c["comments"] = true, true
	return newApp(tb, TestOpts{Config: c})
}

// withKey is the URL with its key swapped for key. The key is read from the query, not matched by a pattern: it is
// base64url and may start with `-` or `_`. Fails if the URL has no key.
func withKey(tb testing.TB, u, key string) string {
	tb.Helper()
	_, query, _ := strings.Cut(u, "?")
	q, _ := url.ParseQuery(query)
	old := q.Get("key")
	ok(tb, old != "" && strings.Count(u, "key="+old) == 1, "one key in "+u)
	return strings.Replace(u, "key="+old, "key="+rawurlencode(key), 1)
}

// jsonFeedDoc is a JSON Feed with items; extra are more top-level fields.
func jsonFeedDoc(items []any, extra ...obj) string {
	if items == nil {
		items = []any{}
	}
	doc := obj{"items": items}
	for _, e := range extra {
		for k, v := range e {
			doc[k] = v
		}
	}
	doc["version"], doc["title"] = "https://jsonfeed.org/version/1.1", "A feed"
	return jsonEncode(doc)
}

// serve puts a JSON Feed on the fake network.
func serve(a *TestApp, u string, items []any, extra ...obj) {
	a.Web[u] = HTTPResult{Status: 200, Headers: map[string]string{"content-type": "application/feed+json"}, Body: jsonFeedDoc(items, extra...)}
}

// webStatus changes the status a document on the fake network answers.
func webStatus(a *TestApp, u string, status int) {
	r := a.Web[u]
	r.Status = status
	a.Web[u] = r
}

func webmention(a *TestApp, endpoint, source, target string) *Res {
	return a.Post(endpoint, F{"source", source, "target", target})
}

// inbox is the inbox as stored, or nil.
func inbox(a *TestApp) obj {
	text := a.Ctx.Files.Read("/pups/private/inbox.json")
	if text == nil {
		return nil
	}
	v, _ := jsonDecodeString(*text)
	return asObj(v)
}

// inboxList are the inbox's items.
func inboxList(a *TestApp) []any {
	return asList(inbox(a)["items"])
}

func inboxIds(a *TestApp) []string {
	ids := []string{}
	for _, i := range inboxList(a) {
		ids = append(ids, str(asObj(i)["id"]))
	}
	return ids
}

// ownerFeed is the owner's main feed, with comments at the built-in endpoint.
func ownerFeed(a *TestApp, policy obj, items []any, extra ...obj) {
	if len(items) == 0 {
		items = []any{obj{"id": "p-12", "title": "Is RSS the better social network?", "content_html": "<p>I think so.</p>"}}
	}
	p := obj{"minLength": 2, "maxLength": 200, "title": "none", "allowStyle": true}
	for k, v := range policy {
		p[k] = v
	}
	more := obj{"_submissions": obj{"url": COMMENTS, "republish": "no", "policies": obj{"comments": p}}}
	for _, e := range extra {
		for k, v := range e {
			more[k] = v
		}
	}
	a.Ctx.Files.Write("/feed.json", jsonFeedDoc(items, more))
}

func bobComment(extra ...obj) obj {
	c := obj{"id": "c-17", "authors": []any{obj{"name": "Bob"}}, "content_html": `<P>Agreed, but discovery is <strong class="x" onclick="x">hard</strong>.</P>`,
		"_source": obj{"accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": ORIGIN + "/feed.json#p-12"}}
	for _, e := range extra {
		for k, v := range e {
			c[k] = v
		}
	}
	return c
}

// mdig is the value at a path of keys (strings) and indexes (ints) in a decoded document, or nil.
func mdig(v any, path ...any) any {
	for _, k := range path {
		switch key := k.(type) {
		case string:
			v = asObj(v)[key]
		case int:
			l := asList(v)
			if key >= len(l) {
				return nil
			}
			v = l[key]
		}
	}
	return v
}

// mentionSameJSON: whether two values are equal as JSON (PHP's === on arrays, but for key order).
func mentionSameJSON(a, b any) bool {
	return jsonEncode(normalize(a)) == jsonEncode(normalize(b))
}

// itemBySource is the inbox item from a source.
func itemBySource(a *TestApp, source string) obj {
	for _, i := range inboxList(a) {
		if mdig(i, "_inbox", "source") == source {
			return asObj(i)
		}
	}
	return nil
}

// inboxSources are the sources of the inbox's items, sorted.
func inboxSources(a *TestApp) []string {
	out := []string{}
	for _, i := range inboxList(a) {
		out = append(out, str(mdig(i, "_inbox", "source")))
	}
	sort.Strings(out)
	return out
}

// receiver: on by default; announced in host-meta.json once and in the configuration document
func TestReceiverOnByDefault(t *testing.T) {
	a := newApp(t, TestOpts{Config: map[string]any{"mentions": true, "comments": true}})
	plain := newApp(t)
	cfg := a.Get("/personal-storage.json").Obj()
	eq(t, []any{cfg["mention_endpoint"], cfg["comment_endpoint"]}, []any{MENTION, COMMENTS})
	declared := false
	for _, p := range asList(cfg["well_known_paths"]) {
		declared = declared || mentionSameJSON(p, obj{"path": "/pups/private/inbox.json"})
	}
	ok(t, declared, "the inbox is declared")
	_, has := plain.Get("/personal-storage.json").Obj()["mention_endpoint"]
	ok(t, !has, "not without the receiver")
	eq(t, ConfigFromMap(map[string]any{"origin": ORIGIN, "data_dir": t.TempDir()}, nil, "").Mentions, true, "default")
	eq(t, mdig(a.Get("/.well-known/host-meta.json").Obj(), "links", 2), obj{"rel": "https://bigwide.net/ns/mention", "href": MENTION})

	// A stored host-meta.json gets the link once; if the owner removes it, it stays removed.
	u := newApp(t, TestOpts{Config: map[string]any{"mentions": true}})
	file := "/.well-known/host-meta.json"
	u.Ctx.Files.Write(file, jsonEncode(obj{"links": []any{obj{"rel": "me", "href": "https://x.example/"}}}))
	os.Remove(u.DataDir + "/mention-link.json")
	u.Get("/")
	stored, _ := jsonDecodeString(*u.Ctx.Files.Read(file))
	var rels []any
	for _, l := range asList(asObj(stored)["links"]) {
		rels = append(rels, asObj(l)["rel"])
	}
	eq(t, rels, []any{"me", "https://bigwide.net/ns/identity-keys", "https://bigwide.net/ns/mention"})
	u.Ctx.Files.Write(file, jsonEncode(obj{"links": []any{}}))
	u.Get("/")
	stored, _ = jsonDecodeString(*u.Ctx.Files.Read(file))
	eq(t, asObj(stored)["links"], []any{}, "not added again")
}

// handles: found as the Mentions RFC describes, not in e-mail and fediverse addresses or paths
func TestMentionHandles(t *testing.T) {
	eq(t, handles("Great talk by @Tim.Example.com yesterday. Thanks, @alice.pups.test."), []string{"tim.example.com", "alice.pups.test"})
	eq(t, handles(`(@a.example), "@b.example"! @c.example: @d.example;`), []string{"a.example", "b.example", "c.example", "d.example"})
	eq(t, len(handles("tim@tim.example.com @tim@social.example @x.example/path @x-.example @nolabel @1.2 x@y.example.com .@z.example")), 0)
	eq(t, handles("@x.example.com- @x.example_y @a.example.com.au @b.example.com-y"), []string{"a.example.com.au", "b.example.com-y"})
	eq(t, handles("@foo.com,@bar.com;@baz.com (@x.example, @y.example)."), []string{"foo.com", "bar.com", "baz.com", "x.example", "y.example"})
	eq(t, handles("I did this thanks to @foo.com. And @bar.com!\nAlso @baz.com."), []string{"foo.com", "bar.com", "baz.com"})
	eq(t, handles("Thanks to @a.example/@b.example/@c.example! @d.example/@e.example/path x/@f.example @g.example/@nodot"), []string{"a.example", "b.example", "c.example"})
	eq(t, visibleText(`<p>Hi <a href="https://alice.pups.test/">@alice.pups.test</a></p><pre>@code.example</pre>`, true), "Hi @alice.pups.test")
	// Feed Actions' action fallbacks are no part of the post.
	eq(t, visibleText(`<blockquote class="sharing-card h-cite u-repost-of"><p>By @b.example</p></blockquote><p>Hi @alice.pups.test</p>`, true), "Hi @alice.pups.test")
	eq(t, visibleText(`<p>Vote!</p><p class="poll without-extension-actions"><a href="https://polls.example/p">Vote on the website</a></p>`, false), "Vote!")
}

// mentions: a post that names the owner reaches the inbox, attributed and with Dismiss
func TestMentionReachesInbox(t *testing.T) {
	a := receiver(t)
	src := "https://bob.example/feed/feed.000004.json"
	serve(a, src, []any{obj{"id": "p-81", "url": "https://bob.example/2026/feeds", "title": "Feeds are back", "date_published": "2026-11-19T09:00:00Z",
		"content_html": `<p>Great talk by <a href="https://alice.pups.test/">@alice.pups.test</a> yesterday.</p>`, "authors": []any{obj{"name": "Bob"}},
		"_source": obj{"accounts": obj{"socialspec": "@bob.example"}}}})
	res := webmention(a, MENTION, src+"#p-81", ORIGIN+"/")
	eq(t, []any{res.Status, res.Header("access-control-allow-origin")}, []any{202, "*"})
	ok(t, a.Ctx.WorkPending, "the queue is worked through after the response")
	eq(t, inbox(a), nil, "nothing before the check")
	eq(t, processQueue(a.Ctx), 1)
	feed := inbox(a)
	eq(t, []any{mdig(feed, "_inbox", "writer"), mdig(feed, "_inbox", "categories")}, []any{"pups", []any{"mentions", "moderation"}})
	item := asObj(mdig(feed, "items", 0))
	eq(t, []any{mdig(item, "_inbox", "type"), mdig(item, "_inbox", "source"), mdig(item, "_inbox", "target"), mdig(item, "_inbox", "postDate")},
		[]any{"mention", src + "#p-81", ORIGIN + "/", "2026-11-19T09:00:00Z"})
	eq(t, []any{item["title"], item["url"], mdig(item, "authors", 0, "name"), mdig(item, "_source", "accounts", "socialspec")},
		[]any{"Feeds are back", "https://bob.example/2026/feeds", "Bob", "@bob.example"})
	includes(t, str(item["content_html"]), `<p>Great talk by @alice.pups.test yesterday.</p><p class="without-extension-actions">`+
		`<a href="`+src+`#p-81">Mention from @bob.example.</a></p>`+
		`<p class="without-extension-actions"><a href="`+ORIGIN+`/pups/inbox/dismiss?id=`+str(item["id"])+`&amp;key=`)
	eq(t, mdig(item, "_actions", "actions"), []any{obj{"type": "display", "text": "Mention from @bob.example.", "url": src + "#p-81", "group": "origin"},
		obj{"template": "dismiss", "group": "dismiss"}})
	includes(t, str(mdig(feed, "_actions", "templates", "dismiss", "action")), ORIGIN+"/pups/inbox/action?id={id}&key=")

	// The same webmention again changes nothing; once the handle is gone, the mention is removed.
	webmention(a, MENTION, src+"#p-81", ORIGIN+"/")
	processQueue(a.Ctx)
	eq(t, len(inboxList(a)), 1)
	serve(a, src, []any{obj{"id": "p-81", "content_html": "<p>Great talk yesterday.</p>"}})
	webmention(a, MENTION, src+"#p-81", ORIGIN+"/")
	processQueue(a.Ctx)
	eq(t, inbox(a)["items"], []any{})
}

// mentions: invalid ones never reach the inbox; deleted posts withdraw theirs; errors change nothing
func TestMentionInvalidAndDeleted(t *testing.T) {
	a := receiver(t)
	src := "https://bob.example/feed.json"
	serve(a, src, []any{obj{"id": "a", "content_html": "<p>mail me: x@alice.pups.test, <code>@alice.pups.test</code></p>"},
		obj{"id": "b", "content_text": "Hello @alice.pups.test", "_source": obj{"accounts": obj{"socialspec": "@mallory.example"}}}})
	webmention(a, MENTION, src+"#a", ORIGIN+"/")
	webmention(a, MENTION, src+"#missing", ORIGIN+"/")
	webmention(a, MENTION, src+"#b", ORIGIN+"/")
	processQueue(a.Ctx)
	items := inboxList(a)
	eq(t, len(items), 1)
	_, hasSource := asObj(items[0])["_source"]
	ok(t, !hasSource, "an account on another host is not shown")
	eq(t, mdig(items[0], "authors", 0, "name"), "bob.example", "the host stands in for a missing name")

	webStatus(a, src, 500)
	webmention(a, MENTION, src+"#b", ORIGIN+"/")
	processQueue(a.Ctx)
	eq(t, len(inboxList(a)), 1, "a server error removes nothing")
	webStatus(a, src, 410)
	webmention(a, MENTION, src+"#b", ORIGIN+"/")
	processQueue(a.Ctx)
	eq(t, inbox(a)["items"], []any{}, "gone")

	// The owner's own posts, and documents that aren't feeds, are ignored.
	serve(a, ORIGIN+"/x.json", []any{obj{"id": "x", "content_text": "@alice.pups.test"}})
	a.Web["https://bob.example/x.txt"] = HTTPResult{Status: 200, Headers: map[string]string{"content-type": "text/plain"}, Body: "hi @alice.pups.test"}
	webmention(a, MENTION, ORIGIN+"/elsewhere.json#x", ORIGIN+"/")
	webmention(a, MENTION, "https://bob.example/x.txt", ORIGIN+"/")
	processQueue(a.Ctx)
	eq(t, inbox(a)["items"], []any{})
}

// mentions: the request is checked at once; the queue is limited per host and in total
func TestMentionChecksAndLimits(t *testing.T) {
	a := receiver(t)
	for _, st := range [][2]string{{"https://bob.example/f.json", "https://bob.example/f.json"}, {"ftp://bob.example/f", ORIGIN + "/"},
		{"https://bob.example/f.json#1", ORIGIN + "/about"}, {"https://bob.example/f.json#1", "https://other.example/"}, {"https://bob.example/f\u202e.json", ORIGIN + "/"}} {
		res := webmention(a, MENTION, st[0], st[1])
		_, hasMessage := res.Obj()["message"]
		eq(t, []any{res.Status, hasMessage}, []any{400, true}, st[0]+" → "+st[1])
	}
	eq(t, a.Get(MENTION).Status, 405)
	res := a.Req("POST", "/pups/mention", H{"content-type": "application/json"}, jsonEncode(obj{"source": "https://bob.example/f.json#1", "target": ORIGIN + "/"}))
	eq(t, res.Status, 202, "JSON body")
	eq(t, a.Req("OPTIONS", "/pups/mention", H{"origin": "https://app.example", "access-control-request-method": "POST"}, "").Header("access-control-allow-origin"), "*")
	for i := 2; i <= 5; i++ {
		eq(t, webmention(a, MENTION, "https://bob.example/f.json#"+strconv.Itoa(i), ORIGIN+"/").Status, 202)
	}
	eq(t, webmention(a, MENTION, "https://bob.example/f.json#1", ORIGIN+"/").Status, 202, "the same job again")
	res = webmention(a, MENTION, "https://bob.example/f.json#6", ORIGIN+"/")
	eq(t, []any{res.Status, res.Header("retry-after")}, []any{429, "60"})
	eq(t, webmention(a, MENTION, "https://carol.example/f.json#1", ORIGIN+"/").Status, 202, "another host")
	off := newApp(t, TestOpts{Config: map[string]any{"mentions": false}})
	eq(t, off.Post("/pups/mention", F{"source", "https://bob.example/f.json#1", "target", ORIGIN + "/"}).Status, 404)
}

// mentions: RSS sources, HTML pages with h-entry, redirects; never the own endpoints
func TestMentionSourcesAndRedirects(t *testing.T) {
	a := receiver(t)
	a.Web["https://bob.example/rss.xml"] = HTTPResult{Status: 200, Headers: map[string]string{"content-type": "application/rss+xml"}, Body: `<?xml version="1.0"?>
<rss version="2.0" xmlns:source="` + SRC + `" xmlns:dc="http://purl.org/dc/elements/1.1/"><channel><title>Bob</title>
<source:account service="socialspec">@bob.example</source:account>
<item><guid>r1</guid><title>Hello</title><dc:creator>Bob</dc:creator><description>&lt;p&gt;Hi @alice.pups.test!&lt;/p&gt;</description><pubDate>Thu, 19 Nov 2026 09:00:00 GMT</pubDate></item>
</channel></rss>`}
	a.Web["https://carol.example/post"] = HTTPResult{Status: 200, Headers: map[string]string{"content-type": "text/html; charset=utf-8"}, Body: `<!doctype html><html><head><title>Carol's blog</title></head>
<body><nav>@nav.example</nav><article class="h-entry"><h1 class="p-name">Shout-out</h1><a class="p-author h-card" href="/"><span class="p-name">Carol</span></a>
<div class="e-content"><p>Thanks <a href="https://alice.pups.test/">@alice.pups.test</a>!</p></div></article></body></html>`}
	a.Web["https://dave.example/old"] = HTTPResult{Status: 301, Headers: map[string]string{"location": "/new"}, Body: ""}
	serve(a, "https://dave.example/new", []any{obj{"id": "d", "content_text": "cc @alice.pups.test"}})
	a.Web["https://loop.example/a"] = HTTPResult{Status: 302, Headers: map[string]string{"location": "https://loop.example/a"}, Body: ""}
	for _, s := range []string{"https://bob.example/rss.xml#r1", "https://carol.example/post", "https://dave.example/old#d", "https://loop.example/a#x", MENTION + "?x#y"} {
		webmention(a, MENTION, s, ORIGIN+"/")
	}
	processQueue(a.Ctx)
	eq(t, inboxSources(a), []string{"https://bob.example/rss.xml#r1", "https://carol.example/post", "https://dave.example/old#d"})
	bob, carol := itemBySource(a, "https://bob.example/rss.xml#r1"), itemBySource(a, "https://carol.example/post")
	eq(t, []any{bob["title"], mdig(bob, "_source", "accounts", "socialspec"), mdig(bob, "_inbox", "postDate")}, []any{"Hello", "@bob.example", "2026-11-19T09:00:00Z"})
	eq(t, []any{carol["title"], mdig(carol, "authors", 0, "name"), carol["url"]}, []any{"Shout-out", "Carol", "https://carol.example/post"})
	loops := 0
	for _, u := range a.Fetched {
		if u == "https://loop.example/a" {
			loops++
		}
	}
	eq(t, loops, 4, "at most 3 redirects")
	ok(t, !contains(a.Fetched, MENTION+"?x"), "never fetches its own endpoint")
}

// replies: to the owner's items, also in archives, and to items republished for the owner
func TestMentionReplies(t *testing.T) {
	a := receiver(t)
	a.Ctx.Files.Write("/feed.json", jsonFeedDoc([]any{obj{"id": "p-12", "content_text": "Mine"}}, obj{"_archive": obj{"archive_url": ORIGIN + "/feed/feed.000000.json"}}))
	a.Ctx.Files.Write("/feed/feed.000000.json", jsonFeedDoc([]any{obj{"id": "p-1", "url": "https://alice.pups.test/2025/old", "content_text": "Old"}}))
	group := "https://rm.example/groups/two/posts.json"
	serve(a, group, []any{obj{"id": "g1", "content_text": "By Alice", "_source": obj{"accounts": obj{"socialspec": "@alice.pups.test"}}},
		obj{"id": "g2", "content_text": "By someone else", "_source": obj{"accounts": obj{"socialspec": "@x.example"}}}}, obj{"_submissions": obj{"url": "https://rm.example/m"}})
	serve(a, "https://plain.example/feed.json", []any{obj{"id": "g1", "content_text": "No submissions", "_source": obj{"accounts": obj{"socialspec": "@alice.pups.test"}}}})
	replies := []any{obj{"id": "r1", "content_html": "<p>Re</p>", "_source": obj{"inReplyTo": ORIGIN + "/feed.json#p-12"}},
		obj{"id": "r2", "content_text": "Re old", "_source": obj{"inReplyTo": ORIGIN + "/feed/feed.000000.json#p-1"}},
		obj{"id": "r3", "authors": []any{obj{"name": "Bob"}}, "content_text": "Re group", "_source": obj{"inReplyTo": group + "#g1", "accounts": obj{"socialspec": "@bob.example"}}},
		obj{"id": "r4", "content_text": "Re other", "_source": obj{"inReplyTo": group + "#g2"}},
		obj{"id": "r5", "content_text": "Re plain", "_source": obj{"inReplyTo": "https://plain.example/feed.json#g1"}},
		obj{"id": "r6", "content_text": "Wrong target", "_source": obj{"inReplyTo": ORIGIN + "/feed.json#p-99"}}}
	comments := "https://rm.example/groups/two/comments/g1.json"
	serve(a, comments, replies, obj{"_submissions": obj{"url": "https://rm.example/m"}})
	page := "https://erin.example/reply"
	a.Web[page] = HTTPResult{Status: 200, Headers: map[string]string{"content-type": "text/html"}, Body: `<html><body><div class="h-entry"><div class="e-content">
<p>In reply to <a class="u-in-reply-to" href="https://alice.pups.test/2025/old">this</a>.</p></div></div></body></html>`}
	for _, it := range [][2]string{{"r1", ORIGIN + "/feed.json#p-12"}, {"r2", ORIGIN + "/feed/feed.000000.json#p-1"}, {"r3", group + "#g1"}, {"r4", group + "#g2"},
		{"r5", "https://plain.example/feed.json#g1"}, {"r6", ORIGIN + "/feed.json#p-99"}} {
		webmention(a, MENTION, comments+"#"+it[0], it[1])
	}
	webmention(a, MENTION, page, ORIGIN+"/feed/feed.000000.json#p-1")
	processQueue(a.Ctx)
	eq(t, inboxSources(a), []string{page, comments + "#r1", comments + "#r2", comments + "#r3"})
	for _, i := range inboxList(a) {
		eq(t, mdig(i, "_inbox", "type"), "reply")
	}
	ok(t, !contains(a.Fetched, ORIGIN+"/feed.json"), "the owner's feeds are read from storage")
	r3, r1 := itemBySource(a, comments+"#r3"), itemBySource(a, comments+"#r1")
	eq(t, mdig(r3, "_source", "accounts", "socialspec"), "@bob.example", "stated by the server that republished it")
	eq(t, []any{mdig(r3, "_actions", "actions", 0, "text"), mdig(r1, "_actions", "actions", 0, "text")}, []any{"Reply from @bob.example.", "Reply from rm.example."},
		"the host without a verified account")
	ok(t, strings.HasPrefix(str(r1["content_html"]), `<p>Re</p><p class="without-extension-actions">`), "the excerpt, then the inbox's fallback")
}

// replies: to the owner's comments in PUPS Feeds comment feeds, whose feed file has the submissions
func TestMentionRepliesInCommentFeeds(t *testing.T) {
	// As on rhinoreader.com: the owner commented on a post that is in an archive by now. The comment feeds carry no
	// _submissions; their _pups.inReplyTo leads to the archive, whose updates_url leads to the feed file that has them.
	a := receiver(t)
	r := "https://rhino.example"
	pups := func(parent string) obj { return obj{"_pups": obj{"pupsControlled": true, "inReplyTo": parent}} }
	mine := func(id string) obj {
		return obj{"id": id, "content_html": "<p>Mine</p>", "_source": obj{"accounts": obj{"socialspec": "@alice.pups.test"}}}
	}
	serve(a, r+"/feed.json", []any{obj{"id": "new", "content_text": "New"}}, obj{"_submissions": obj{"url": r + "/pups/comments"}, "_archive": obj{"archive_url": r + "/feed/feed.000000.json"}})
	serve(a, r+"/feed/feed.000000.json", []any{obj{"id": "t2w", "content_text": "Post 4"}}, obj{"_archive": obj{"updates_url": r + "/feed.json"}})
	serve(a, r+"/feed/comments/3.json", []any{mine("s-x")}, pups(r+"/feed/feed.000000.json#t2w"))
	// A reply to the owner's comment, and the owner's answer to it, one level deeper.
	serve(a, r+"/feed/comments/3/s-x.json", []any{obj{"id": "s-y", "content_text": "Yes, it worked.", "_source": obj{"inReplyTo": r + "/feed/comments/3.json#s-x"}},
		mine("s-z")}, pups(r+"/feed/comments/3.json#s-x"))
	serve(a, r+"/feed/comments/3/s-x/s-z.json", []any{obj{"id": "s-w", "content_text": "And again.", "_source": obj{"inReplyTo": r + "/feed/comments/3/s-x.json#s-z"}}},
		pups(r+"/feed/comments/3/s-x.json#s-z"))
	// Not republished for the owner: a comment feed of a feed without submissions, and one whose _pups.inReplyTo
	// leaves the host.
	serve(a, "https://plain.example/feed.json", []any{obj{"id": "p", "content_text": "Post"}})
	serve(a, "https://plain.example/comments/1.json", []any{mine("c")}, pups("https://plain.example/feed.json#p"))
	serve(a, "https://plain.example/comments/1/c.json", []any{obj{"id": "d", "content_text": "Re", "_source": obj{"inReplyTo": "https://plain.example/comments/1.json#c"}}},
		pups("https://plain.example/comments/1.json#c"))
	serve(a, "https://away.example/comments/1.json", []any{mine("c")}, pups(r+"/feed.json#new"))
	serve(a, "https://away.example/comments/1/c.json", []any{obj{"id": "d", "content_text": "Re", "_source": obj{"inReplyTo": "https://away.example/comments/1.json#c"}}},
		pups("https://away.example/comments/1.json#c"))
	for _, st := range [][2]string{{r + "/feed/comments/3/s-x.json#s-y", r + "/feed/comments/3.json#s-x"}, {r + "/feed/comments/3/s-x/s-z.json#s-w", r + "/feed/comments/3/s-x.json#s-z"},
		{"https://plain.example/comments/1/c.json#d", "https://plain.example/comments/1.json#c"},
		{"https://away.example/comments/1/c.json#d", "https://away.example/comments/1.json#c"}} {
		webmention(a, MENTION, st[0], st[1])
	}
	processQueue(a.Ctx)
	eq(t, inboxSources(a), []string{r + "/feed/comments/3/s-x.json#s-y", r + "/feed/comments/3/s-x/s-z.json#s-w"})
	for _, i := range inboxList(a) {
		eq(t, mdig(i, "_inbox", "type"), "reply")
	}
}

// comments: on the owner's posts, checked against the feed's rules, into the inbox, not published
func TestCommentsIntoInbox(t *testing.T) {
	a := receiver(t)
	ownerFeed(a, obj{"requireSocialSpec": true}, nil)
	serve(a, "https://bob.example/comments.json", []any{bobComment(), bobComment(obj{"id": "c-18", "content_text": "x", "content_html": nil}),
		bobComment(obj{"id": "c-19", "_source": obj{"inReplyTo": ORIGIN + "/feed.json#p-12", "accounts": obj{"socialspec": "@mallory.example"}}}),
		bobComment(obj{"id": "c-20", "_source": obj{"accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": ORIGIN + "/feed.json#other"}}),
		bobComment(obj{"id": "c-21", "title": "A title"}), bobComment(obj{"id": "c-22", "content_html": "<p>Hi <script>alert(1)</script></p>"}),
		bobComment(obj{"id": "c-23", "content_html": `<p>See <a href="https://x.example/">this</a></p>`})})
	res := webmention(a, COMMENTS, "https://bob.example/comments.json#c-17", ORIGIN+"/feed.json#p-12")
	eq(t, []any{res.Status, res.Obj()["status"], res.HasHeader("access-control-expose-headers")}, []any{201, "waiting", true})
	statusUrl := res.Header("location")
	eq(t, res.Obj()["statusUrl"], statusUrl)
	status := func(u string) obj { return a.Get(u[len(ORIGIN):]).Obj() }
	eq(t, status(statusUrl)["status"], "waiting")
	urls := map[string]string{}
	// At most 5 webmentions from one site wait at a time.
	for _, ids := range [][]string{{"c-18", "c-19", "c-20", "c-21"}, {"c-22", "c-23"}} {
		for _, id := range ids {
			urls[id] = webmention(a, COMMENTS, "https://bob.example/comments.json#"+id, ORIGIN+"/feed.json#p-12").Header("location")
		}
		processQueue(a.Ctx)
	}
	s := status(statusUrl)
	_, hasPubUrl := s["pubUrl"]
	eq(t, []any{s["status"], hasPubUrl}, []any{"success", false}, "republish: no")
	codes := obj{}
	for id, u := range urls {
		codes[id] = status(u)["code"]
	}
	eq(t, codes, obj{"c-18": "too-short", "c-19": "socialspec-mismatch", "c-20": "in-reply-to-mismatch", "c-21": "title-not-allowed",
		"c-22": "forbidden-element", "c-23": "forbidden-element"}, "Comment HTML: no script, and no links without allowLinks")
	items := inboxList(a)
	eq(t, len(items), 1)
	item := asObj(items[0])
	eq(t, []any{mdig(item, "_inbox", "type"), mdig(item, "_inbox", "target"), mdig(item, "authors", 0, "name"), mdig(item, "_source", "accounts", "socialspec")},
		[]any{"submission", ORIGIN + "/feed.json#p-12", "Bob", "@bob.example"})
	includes(t, str(item["content_html"]), "<p>Agreed, but discovery is <strong>hard</strong>.</p>", "normalized: lower-case, without unknown attributes")
	eq(t, mdig(item, "_actions", "actions", 0), obj{"type": "display", "text": "Comment from @bob.example.", "url": "https://bob.example/comments.json#c-17", "group": "origin"})
	notContains(t, str(item["content_html"]), `class="x"`)
	notContains(t, str(item["content_html"]), "onclick")
	feed, _ := jsonDecodeString(*a.Ctx.Files.Read("/feed.json"))
	notContains(t, str(mdig(feed, "items", 0, "content_html")), "Agreed", "nothing is published")

	// Without allowEdit, the same source can't be sent again.
	eq(t, webmention(a, COMMENTS, "https://bob.example/comments.json#c-17", ORIGIN+"/feed.json#p-12").Obj()["error"], "edit-not-allowed")
}

// comments: only on posts of feeds that name the endpoint; edits and deletes as the feed allows
func TestCommentsTargetsEditsDeletes(t *testing.T) {
	a := receiver(t)
	ownerFeed(a, obj{"allowEdit": true, "allowDelete": true}, []any{obj{"id": "p-12", "content_text": "Open"},
		obj{"id": "p-13", "content_text": "Closed", "_commenting": obj{"allowComments": false}}})
	a.Ctx.Files.Write("/feed/photos.json", jsonFeedDoc([]any{obj{"id": "q", "content_text": "No comments here"}}))
	src := "https://bob.example/comments.json#c-17"
	for _, tc := range [][2]string{{ORIGIN + "/feed.json", "invalid_request"}, {ORIGIN + "/feed.json#p-13", "comments-disabled"}, {ORIGIN + "/feed.json#p-99", "target-gone"},
		{ORIGIN + "/feed/photos.json#q", "invalid_request"}, {"https://other.example/feed.json#p-12", "invalid_request"}} {
		res := webmention(a, COMMENTS, src, tc[0])
		eq(t, []any{res.Status, res.Obj()["error"]}, []any{400, tc[1]}, tc[0])
	}
	serve(a, "https://bob.example/comments.json", []any{bobComment()})
	webmention(a, COMMENTS, src, ORIGIN+"/feed.json#p-12")
	processQueue(a.Ctx)
	first := asObj(inboxList(a)[0])
	serve(a, "https://bob.example/comments.json", []any{bobComment(obj{"content_html": "<p>Edited.</p>"})})
	a.Offset += 60_000
	eq(t, webmention(a, COMMENTS, src, ORIGIN+"/feed.json#p-12").Status, 201)
	processQueue(a.Ctx)
	edited := asObj(inboxList(a)[0])
	eq(t, []any{edited["id"], edited["date_published"]}, []any{first["id"], first["date_published"]}, "same item, same arrival")
	includes(t, str(edited["content_html"]), "<p>Edited.</p>")
	resend := func() obj {
		a.Offset += 60_000
		res := webmention(a, COMMENTS, src, ORIGIN+"/feed.json#p-12")
		processQueue(a.Ctx)
		return a.Get(res.Header("location")[len(ORIGIN):]).Obj()
	}
	// A 404, or any other error but 410, deletes nothing (Feed Submissions "Edits and deletes"); the empty feed is in
	// comment_feed_test.go.
	for _, status := range []int{404, 403, 500} {
		webStatus(a, "https://bob.example/comments.json", status)
		s := resend()
		eq(t, []any{s["status"], s["code"], len(inboxList(a))}, []any{"failure", "fetch-failed", 1}, "HTTP "+strconv.Itoa(status))
	}
	webStatus(a, "https://bob.example/comments.json", 410)
	eq(t, []any{resend()["status"], inbox(a)["items"]}, []any{"deleted", []any{}})
	eq(t, a.Get("/pups/comments/status/s-AAAAAAAAAAAAAAAA").Status, 404)
}

// comments: on archived posts as the feed file says, whatever the archive says (PUPS Feeds)
func TestCommentsOnArchivedPosts(t *testing.T) {
	a := receiver(t)
	archive := ORIGIN + "/feed/feed.000000.json"
	ownerFeed(a, nil, nil, obj{"_archive": obj{"archive_url": archive}})
	a.Ctx.Files.Write("/feed/feed.000000.json", jsonFeedDoc([]any{obj{"id": "p-1", "content_text": "Old"}}, obj{"_archive": obj{"updates_url": ORIGIN + "/feed.json"}}))
	serve(a, "https://bob.example/comments.json", []any{bobComment(obj{"_source": obj{"accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": archive + "#p-1"}})})
	eq(t, webmention(a, COMMENTS, "https://bob.example/comments.json#c-17", archive+"#p-1").Status, 201, "the archive has no _submissions")
	processQueue(a.Ctx)
	var targets []any
	for _, i := range inboxList(a) {
		targets = append(targets, mdig(i, "_inbox", "target"))
	}
	eq(t, targets, []any{archive + "#p-1"})

	// Comments turned off in the feed file; the archive still has a copy from earlier.
	a.Ctx.Files.Write("/feed.json", jsonFeedDoc([]any{}, obj{"_archive": obj{"archive_url": archive}}))
	a.Ctx.Files.Write("/feed/feed.000000.json", jsonFeedDoc([]any{obj{"id": "p-2", "content_text": "Old"}},
		obj{"_archive": obj{"updates_url": ORIGIN + "/feed.json"}, "_submissions": obj{"url": COMMENTS, "republish": "no", "policies": obj{"comments": []any{}}}}))
	res := webmention(a, COMMENTS, "https://bob.example/comments.json#c-18", archive+"#p-2")
	eq(t, []any{res.Status, res.Obj()["error"]}, []any{400, "invalid_request"})
}

// inbox limits: 100 items, 10 per source host; old mentions make room, waiting comments never
func TestInboxLimits(t *testing.T) {
	a := receiver(t)
	put := func(id, host string, typ ...string) {
		kind := "mention"
		if len(typ) > 0 {
			kind = typ[0]
		}
		putInboxItem(a.Ctx, inboxItem(a.Ctx, id, kind, "https://"+host+"/f.json#"+id, ORIGIN+"/", &FeedItem{ID: id}, "<p>x</p>", "", "", "", false))
	}
	for i := 0; i < 10; i++ {
		put("m"+strconv.Itoa(i), "spam.example")
	}
	throws(t, func() { put("m10", "spam.example") }, "already has 10 items from spam.example")
	for h := 0; h < 9; h++ {
		for i := 0; i < 10; i++ {
			a.Offset += 1000
			kind := "mention"
			if h < 5 {
				kind = "submission"
			}
			put("h"+strconv.Itoa(h)+"-"+strconv.Itoa(i), "host"+strconv.Itoa(h)+".example", kind)
		}
	}
	eq(t, len(inboxList(a)), 100)
	a.Offset += 1000
	put("new", "fresh.example")
	ids := inboxIds(a)
	mentions := 0
	for _, id := range ids {
		if id[0] == 'm' {
			mentions++
		}
	}
	eq(t, []any{len(ids), contains(ids, "new"), mentions}, []any{100, true, 9}, "one of the oldest mentions made room")
	submissions := 0
	for _, i := range inboxList(a) {
		if mdig(i, "_inbox", "type") == "submission" {
			submissions++
		}
	}
	ok(t, submissions == 50, "no comment was dropped")

	// A comment from a host with 10 items is refused at once.
	ownerFeed(a, nil, nil)
	res := webmention(a, COMMENTS, "https://host0.example/c.json#c", ORIGIN+"/feed.json#p-12")
	eq(t, []any{res.Status, res.Obj()["error"]}, []any{400, "moderation-unavailable"})
}

var dismissLinkRe = regexp.MustCompile(`href="([^"]+)">Dismiss<`)

// dismiss: the feed action with the inbox key, and the fallback page that asks first
func TestMentionDismiss(t *testing.T) {
	a := receiver(t)
	serve(a, "https://bob.example/f.json", []any{obj{"id": "a", "title": "Hi", "content_text": "Hello @alice.pups.test"}, obj{"id": "b", "content_text": "Again @alice.pups.test"}})
	webmention(a, MENTION, "https://bob.example/f.json#a", ORIGIN+"/")
	webmention(a, MENTION, "https://bob.example/f.json#b", ORIGIN+"/")
	processQueue(a.Ctx)
	ia, ib := itemBySource(a, "https://bob.example/f.json#a"), itemBySource(a, "https://bob.example/f.json#b")
	action := strings.ReplaceAll(str(mdig(inbox(a), "_actions", "templates", "dismiss", "action")), "{id}", rawurlencode(str(ia["id"])))
	path := action[len(ORIGIN):]
	eq(t, a.Req("POST", withKey(t, path, "wrong"), H{"content-type": "application/json"}, "{}").Status, 403)
	eq(t, a.Req("OPTIONS", path, H{"access-control-request-headers": "content-type"}, "").Header("access-control-allow-origin"), "*")
	res := a.Req("POST", path, H{"content-type": "application/json"}, jsonEncode(obj{"id": ia["id"]}))
	eq(t, []any{res.Status, res.Obj()["actions"], res.Header("access-control-allow-origin")}, []any{200, []any{obj{"type": "display", "text": "Dismissed"}}, "*"})
	eq(t, inboxIds(a), []string{str(ib["id"])})
	eq(t, a.Req("POST", path, H{"content-type": "application/json"}, "{}").Status, 200, "idempotent")

	m := dismissLinkRe.FindStringSubmatch(str(ib["content_html"]))
	ok(t, m != nil, "a Dismiss link")
	link := html.UnescapeString(m[1])[len(ORIGIN):]
	page := a.Get(link)
	eq(t, []any{page.Status, page.HasHeader("access-control-allow-origin")}, []any{200, false})
	includes(t, page.Text, "Dismiss this mention?")
	includes(t, page.Text, "Again @alice.pups.test")
	eq(t, inboxIds(a), []string{str(ib["id"])}, "the link alone dismisses nothing")
	done := a.Post("/pups/inbox/dismiss", F{"id", hidden(t, page.Text, "id"), "key", hidden(t, page.Text, "key")})
	includes(t, done.Text, "The item was removed from your inbox.")
	eq(t, inbox(a)["items"], []any{})
	eq(t, a.Get(withKey(t, link, "nope")).Status, 403)
}

// inbox: the owner's reader reads it with a read scope; another writer's inbox is left alone
func TestInboxReaderAndForeignWriter(t *testing.T) {
	a := receiver(t)
	serve(a, "https://bob.example/f.json", []any{obj{"id": "a", "content_text": "Hello @alice.pups.test"}})
	webmention(a, MENTION, "https://bob.example/f.json#a", ORIGIN+"/")
	processQueue(a.Ctx)
	reader := a.RegisterClient("reader.example")
	tok := str(a.Connect(reader, "read:/pups/private/inbox.json")["access_token"])
	res := a.Get("/pups/private/inbox.json", H{"authorization": "Bearer " + tok})
	eq(t, []any{res.Status, res.Header("cache-control"), len(asList(res.Obj()["items"]))}, []any{200, "private, no-store", 1})
	eq(t, a.Get("/pups/private/inbox.json").Status, 401)

	a.Ctx.Files.Write("/pups/private/inbox.json", jsonFeedDoc([]any{}, obj{"_inbox": obj{"writer": "https://other.example/client.json", "categories": []any{}}}))
	serve(a, "https://bob.example/f.json", []any{obj{"id": "b", "content_text": "Hello again @alice.pups.test"}})
	webmention(a, MENTION, "https://bob.example/f.json#b", ORIGIN+"/")
	processQueue(a.Ctx)
	eq(t, inbox(a)["items"], []any{}, "not written")
	eq(t, mdig(inbox(a), "_inbox", "writer"), "https://other.example/client.json")
}
