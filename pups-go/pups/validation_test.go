package pups

// Character sets and lengths of input: paths, form and query fields, items from apps, comments; unit and request
// tests. Ported from pups-php's tests/validation_test.php.

import (
	"net/url"
	"strings"
	"testing"
)

// validationFeedApp is a server and a token with the main feed's scopes (feed_test.php's feedApp()).
func validationFeedApp(t *testing.T) (*TestApp, string) {
	a := newApp(t, TestOpts{Config: map[string]any{"writes_per_minute": 10000}})
	c := a.RegisterClient("app.example")
	return a, str(a.Connect(c, "write:/feed.json write:/feed/ write:/appdata/app.example/")["access_token"])
}

// validationCreateFeed creates the kept main feed (feed_test.php's createFeed()).
func validationCreateFeed(a *TestApp, tok string) *Res {
	body := jsonEncode(obj{"version": "https://jsonfeed.org/version/1.1", "title": "Notes", "items": []any{}, "_pups": obj{"pupsControlled": true}})
	return a.Put("/feed.json", tok, body, H{"if-none-match": "*"})
}

// validationPostTo posts an item to the main feed (feed_test.php's postTo()).
func validationPostTo(a *TestApp, tok string, item obj) *Res {
	return a.Req("POST", "/feed.json", H{"authorization": "Bearer " + tok, "content-type": "application/json"}, jsonEncode(item))
}

func TestValidationValues(t *testing.T) {
	// validation: single-line, multi-line and id values
	eq(t, []any{isSingleLine("a b", 3), isSingleLine("a\nb", 3), isSingleLine("abcd", 3), isSingleLine(3, 3), isSingleLine("a\xffb", 9)}, []any{true, false, false, false, false})
	eq(t, []any{isFreeText("a\n\tb", 9), isFreeText("a"+ch(0x202e)+"b", 9), isFreeText("a\x1bb", 9), isFreeText(ch(0xfdd0), 9)}, []any{true, false, false, false})
	eq(t, cleanText("a\n"+ch(0x202e)+"b\x00c"), "a\nbc")
	eq(t, []any{isId("m-a1_b.c:d"), isId("a/b"), isId(""), isId(strings.Repeat("x", 65))}, []any{true, false, false, false})
}

func TestValidationPaths(t *testing.T) {
	// validation: paths in NFC only, without look-alikes of dots and slashes, device names or long names
	a := newApp(t)
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")["access_token"])
	for _, p := range []string{"/appdata/app.example/cafe%CC%81.json", "/appdata/app.example/%EF%BC%8E%EF%BC%8E/x.json", "/appdata/app.example/a%EF%BC%8Fb.json",
		"/appdata/app.example/x%E2%80%A4json", "/appdata/app.example/CON.json", "/appdata/app.example/nul", "/appdata/app.example/Lpt1.txt",
		"/appdata/app.example/" + strings.Repeat("x", 256) + ".json"} {
		eq(t, []any{p, a.Put(p, tok, "{}").Status}, []any{p, 400})
	}
	for _, p := range []string{"/appdata/app.example/caf%C3%A9.json", "/appdata/app.example/console.json"} {
		eq(t, []any{p, a.Put(p, tok, "{}").Status}, []any{p, 201})
	}
	for _, p := range []string{"/appdata/app.example/a.var", "/appdata/app.example/a.phtm", "/appdata/app.example/a.fcgi"} {
		eq(t, []any{p, a.Put(p, tok, "{}").Status}, []any{p, 415})
	}
}

func TestValidationCase(t *testing.T) {
	// validation: a name that exists in other upper and lower case is refused
	a := newApp(t)
	tok := str(a.Connect(a.RegisterClient("app.example"), "write:/appdata/app.example/")["access_token"])
	eq(t, a.Put("/appdata/app.example/Notes.json", tok, "{}").Status, 201)
	res := a.Put("/appdata/app.example/notes.json", tok, "{}")
	eq(t, []any{res.Status, res.Obj()["error"]}, []any{409, "conflict"})
	eq(t, a.Put("/appdata/app.example/Dir/a.json", tok, "{}").Status, 201)
	eq(t, a.Put("/appdata/app.example/dir/b.json", tok, "{}").Status, 409, "a folder in other case")
	eq(t, a.Put("/appdata/app.example/Notes.json", tok, `{"v":2}`).Status, 200, "the name as it is")
}

func TestValidationFields(t *testing.T) {
	// validation: form and query fields are single lines, URLs and tokens without spaces, state printable ASCII
	a := newApp(t)
	c := a.RegisterClient("chars.example")
	for _, state := range []string{"a" + "\n" + "b", "caf" + ch(0xe9)} {
		q := url.Values{"client_id": {c.ClientID}, "redirect_uri": {c.RedirectURI}, "response_type": {"code"}, "scope": {"identify"}, "state": {state},
			"code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"}}
		res := a.Get("/oauth/authorize?" + q.Encode())
		eq(t, []any{jsonEncode(state), res.Status}, []any{jsonEncode(state), 400})
		includes(t, res.Text, "not allowed")
	}
	res := a.Post("/oauth/token", F{"grant_type", "refresh_token", "client_id", c.ClientID, "refresh_token", "a b"})
	message := res.Obj()["message"]
	if message == nil {
		message = res.Obj()["error_description"]
	}
	eq(t, []any{res.Status, message}, []any{400, "refresh_token has characters that are not allowed"})
}

func TestValidationItems(t *testing.T) {
	// validation: items from apps have clean ids, single-line fields within limits, URLs, dates, authors and tags
	a, tok := validationFeedApp(t)
	validationCreateFeed(a, tok)
	for _, item := range []obj{
		{"id": "a" + ch(0x202e) + "b", "content_text": "x"}, {"id": "a\nb", "content_text": "x"},
		{"title": "Two\nlines", "content_text": "x"}, {"title": strings.Repeat("t", 501), "content_text": "x"}, {"content_text": "Nul\x00"},
		{"content_html": "<p>\x1b[31m</p>"}, {"url": "https://a.example/ x", "content_text": "x"}, {"date_published": "not a date", "content_text": "x"},
		{"authors": []any{obj{"name": "A\nB"}}, "content_text": "x"}, {"authors": "Alice", "content_text": "x"}, {"tags": []any{"a", 7}, "content_text": "x"},
	} {
		eq(t, []any{jsonEncode(item), validationPostTo(a, tok, item).Status}, []any{jsonEncode(item), 400})
	}
	eq(t, validationPostTo(a, tok, obj{"id": "rtl", "title": "Hebrew", "content_text": "שלום" + ch(0x200f) + "\n\tworld", "date_published": "2026-12-01T10:00:00Z"}).Status, 201)
}

func TestValidationCommentMarkdown(t *testing.T) {
	// validation: comment Markdown is kept without control and invisible characters, as the HTML
	markdown := " ok \x1b[31m " + ch(0x202e) + "evil\x00 **x**\n\nnext" + ch(0x200b) + " "
	r := commentContent(&FeedItem{Markdown: markdown}, Policy{MinLength: 2, MaxLength: 2000, AllowStyle: true})
	eq(t, []any{r.Markdown, r.Length}, []any{"ok [31m evil **x**\n\nnext", 19})
}

func TestValidationAccounts(t *testing.T) {
	// validation: accounts are strict host names
	eq(t, accountHost("@alice.example"), "alice.example")
	eq(t, accountHost("@Bücher.example"), "xn--bcher-kva.example")
	for _, v := range []string{`@a"><img src=x>`, "@a$b.example", "@" + strings.Repeat("a", 300) + ".example", "@-a.example"} {
		eq(t, []any{v, accountHost(v)}, []any{v, ""})
	}
}
