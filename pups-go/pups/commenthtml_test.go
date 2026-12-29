package pups

// Comment HTML and Markdown (Comment HTML): commenthtml.go and markdown.go against the cases that pups-inbox
// (markdown-it) runs too, and the rules applied to comments.

import (
	"os"
	"strings"
	"testing"
)

const PUPS_INBOX_TESTS = "../../lib/pups-inbox/test"

// commentTestPolicy is a policy as the cases give it: missing rules are off (0 for the lengths), no defaults.
func commentTestPolicy(o obj) Policy {
	p := Policy{}
	n := func(k string) int { v, _ := asInt(o[k]); return int(v) }
	b := func(k string) bool { return o[k] == true }
	p.MinLength, p.MaxLength = n("minLength"), n("maxLength")
	p.AllowStyle, p.AllowLinks, p.AllowCode, p.AllowQuote = b("allowStyle"), b("allowLinks"), b("allowCode"), b("allowQuote")
	p.AllowImages, p.AllowTables, p.AllowLists, p.AllowHeadlines = b("allowImages"), b("allowTables"), b("allowLists"), b("allowHeadlines")
	p.UrlAutoLinking = b("urlAutoLinking")
	return p
}

// commentResult is commentContent()'s answer as pups-php's array: html, markdown and length, or code and text.
func commentResult(r CommentContentResult) obj {
	if r.Code != "" {
		return obj{"code": r.Code, "text": r.Text}
	}
	md := any(nil)
	if r.Markdown != "" {
		md = r.Markdown
	}
	return obj{"html": r.HTML, "markdown": md, "length": r.Length}
}

// commentTestCases are the cases of a JSON file of pups-inbox, or nil if it isn't checked out.
func commentTestCases(tb testing.TB, name string) []any {
	data, err := os.ReadFile(PUPS_INBOX_TESTS + "/" + name)
	if err != nil {
		return nil
	}
	v, ok := jsonDecode(data)
	if !ok {
		tb.Fatalf("%s is no JSON", name)
	}
	return asList(v)
}

// markdown: renders like markdown-it, if pups-inbox is checked out
func TestMarkdownLikeMarkdownIt(t *testing.T) {
	for _, c := range commentTestCases(t, "markdown-cases.json") {
		pair := asList(c)
		eq(t, markdownHtml(str(pair[0])), str(pair[1]), jsonEncode(pair[0]))
	}
}

// comment html: the same result as pups-inbox for every case, if it is checked out
func TestCommentHtmlCases(t *testing.T) {
	for _, x := range commentTestCases(t, "comment-html-cases.json") {
		c := asObj(x)
		src := asObj(c["source"])
		r := commentContent(&FeedItem{Markdown: str(src["markdown"]), HTML: str(src["html"]), Text: str(src["text"])}, commentTestPolicy(asObj(c["policy"])))
		got := obj{"code": r.Code, "text": r.Text}
		if r.Code == "" {
			got = obj{"html": r.HTML, "length": r.Length}
		}
		eq(t, got, c["expect"], str(c["name"]))
	}
}

// comment html: the examples of Comment HTML
func TestCommentHtmlRfcExamples(t *testing.T) {
	all := obj{"minLength": 2, "maxLength": 2000, "allowStyle": true, "allowLinks": true, "allowCode": true}
	md := "Works for me with `curl -I`.\n\nSee [RFC 5005](https://www.rfc-editor.org/rfc/rfc5005), *section 2*."
	html := "<p>Works for me with <code>curl -I</code>.</p>\n<p>See <a href=\"https://www.rfc-editor.org/rfc/rfc5005\">RFC 5005</a>, <em>section 2</em>.</p>"
	eq(t, commentResult(commentContent(&FeedItem{Markdown: md, HTML: "<p>ignored</p>"}, commentTestPolicy(all))), obj{"html": html, "markdown": md, "length": 51})
	eq(t, commentContent(&FeedItem{HTML: html}, commentTestPolicy(all)).HTML, html)
	withLists := commentTestPolicy(all)
	withLists.AllowLists = true
	for in, code := range map[string]string{"<p>Hello<p>World": "malformed-html", "<p><b>Important</b></p>": "forbidden-element", `<p>Read <a href="/about">this</a></p>`: "invalid-url",
		"<ul>Things<li>one</li></ul>": "bad-nesting", "<p>A</p><hr><p>B</p>": "forbidden-element", "<h2>Update</h2>": "forbidden-element"} {
		eq(t, commentContent(&FeedItem{HTML: in}, withLists).Code, code, in)
	}
	eq(t, commentResult(commentContent(&FeedItem{Markdown: "1. Step"}, commentTestPolicy(all))),
		obj{"code": "forbidden-element", "text": "The element <ol> is not allowed: this feed doesn't accept lists."})
	eq(t, commentContent(&FeedItem{HTML: `<P CLASS="note">Docs: https://example.com/docs <!-- todo --><BR/>Thanks!</P>`},
		commentTestPolicy(obj{"minLength": 2, "maxLength": 2000, "urlAutoLinking": true})).HTML,
		`<p>Docs: <a href="https://example.com/docs">https://example.com/docs</a> <br>Thanks!</p>`)
}

// mentionCommentSetup is pups-php's commentSetup() (comment_feed_test.php): a server with the receiver, an app for
// the main feed, and the feed with comments at the built-in endpoint.
func mentionCommentSetup(t *testing.T, policy obj) (*TestApp, string) {
	a := newApp(t, TestOpts{Config: map[string]any{"mentions": true, "comments": true, "writes_per_minute": 10000}})
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/feed.json write:/feed/")["access_token"])
	p := obj{"minLength": 2, "maxLength": 200, "allowStyle": true, "allowLinks": true}
	for k, v := range policy {
		p[k] = v
	}
	body := jsonEncode(obj{"version": "https://jsonfeed.org/version/1.1", "title": "Notes", "items": []any{}, "_pups": obj{"pupsControlled": true},
		"_submissions": obj{"url": COMMENTS, "republish": "full", "policies": obj{"comments": p}}})
	eq(t, a.Put("/feed.json", tok, body, H{"if-none-match": "*"}).Status, 201, "the feed")
	return a, tok
}

// mentionPostTo is pups-php's postTo() (feed_test.php): posts an item to a kept feed.
func mentionPostTo(a *TestApp, tok string, item obj) *Res {
	return a.Req("POST", "/feed.json", H{"authorization": "Bearer " + tok, "content-type": "application/json"}, jsonEncode(item))
}

// mentionStored is pups-php's stored(): a stored JSON file.
func mentionStored(a *TestApp, path string) obj {
	v, _ := jsonDecodeString(*a.Ctx.Files.Read(path))
	return asObj(v)
}

// mentionComment is pups-php's comment(): Bob's comment on p-12 at https://bob.example/comments.json#<id>,
// submitted and processed. Returns the status URL path.
func mentionComment(t *testing.T, a *TestApp, id, html string) string {
	mine := obj{"id": id, "authors": []any{obj{"name": "Bob"}}, "url": "https://bob.example/c/" + id, "content_html": html,
		"_source": obj{"accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": ORIGIN + "/feed.json#p-12"}}
	serve(a, "https://bob.example/comments.json", []any{mine})
	res := webmention(a, COMMENTS, "https://bob.example/comments.json#"+id, ORIGIN+"/feed.json#p-12")
	eq(t, res.Status, 201, res.Text)
	processQueue(a.Ctx)
	return res.Header("location")[len(ORIGIN):]
}

// mentionInboxAction is pups-php's inboxAction(): performs an action of the inbox on an item.
func mentionInboxAction(a *TestApp, id, do string) *Res {
	action := str(mdig(inbox(a), "_actions", "templates", do, "action"))
	action = strings.ReplaceAll(action, "{id}", rawurlencode(id))
	return a.Req("POST", action[len(ORIGIN):], H{"content-type": "application/json"}, "{}")
}

// comments: checked against the features of the policy (Comment HTML); published with their Markdown
func TestCommentsFeaturesAndMarkdown(t *testing.T) {
	a, tok := mentionCommentSetup(t, obj{"allowLists": true, "urlAutoLinking": true})
	mentionPostTo(a, tok, obj{"id": "p-12", "content_text": "A post"})
	md := "Two things:\n\n- **feeds**\n- see https://bob.example/why"
	serve(a, "https://bob.example/comments.json", []any{obj{"id": "c-1", "authors": []any{obj{"name": "Bob"}}, "content_html": "<p>ignored</p>",
		"_source": obj{"markdown": md, "accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": ORIGIN + "/feed.json#p-12"}}})
	status := webmention(a, COMMENTS, "https://bob.example/comments.json#c-1", ORIGIN+"/feed.json#p-12").Header("location")
	processQueue(a.Ctx)
	eq(t, a.Get(status[len(ORIGIN):]).Obj()["status"], "pending")
	item := asObj(inboxList(a)[0])
	html := "<p>Two things:</p>\n<ul>\n<li><strong>feeds</strong></li>\n<li>see <a href=\"https://bob.example/why\">https://bob.example/why</a></li>\n</ul>"
	includes(t, str(item["content_html"]), html+`<p class="without-extension-actions">`)
	eq(t, mdig(item, "_source", "markdown"), md)
	mentionInboxAction(a, str(item["id"]), "approve")
	published := mdig(mentionStored(a, "/feed/comments/0.json"), "items", 0)
	eq(t, []any{mdig(published, "content_html"), mdig(published, "_source", "markdown")}, []any{html, md}, "the normalized HTML, and the Markdown, unchanged")

	// Images are off: rejected with the reason, and nothing reaches the inbox.
	s := mentionComment(t, a, "c-2", `<p>Look: <img src="https://bob.example/cat.jpg" alt="cat"></p>`)
	eq(t, a.Get(s).Obj(), obj{"status": "failure", "code": "forbidden-element",
		"text": "The element <img> is not allowed: this feed doesn't accept images.", "guid": a.Get(s).Obj()["guid"]})
	eq(t, inbox(a)["items"], []any{})
}
