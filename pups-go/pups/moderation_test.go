package pups

// Auto-moderation of comments (moderation.go): the owner's settings, and comments that a model rates. Ported from
// pups-php's tests/moderation_test.php.

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// moderationCall is a call of the model's API.
type moderationCall struct {
	URL     string
	Headers H
	Body    obj
}

// moderator replaces the model's API: answers with answer as the rating (an obj), or a string as the message (raw:
// as the body), or panics with it (an error). Returns the calls.
func moderator(a *TestApp, answer any, status int, raw bool) *[]moderationCall {
	calls := &[]moderationCall{}
	a.Ctx.LLM = func(url string, headers H, body string) HTTPResult {
		v, _ := jsonDecodeString(body)
		*calls = append(*calls, moderationCall{url, headers, asObj(v)})
		if e, isErr := answer.(error); isErr {
			panic(e)
		}
		if raw {
			return HTTPResult{Status: status, Headers: map[string]string{}, Body: answer.(string)}
		}
		content, isStr := answer.(string)
		if !isStr {
			content = jsonEncode(answer)
		}
		return HTTPResult{Status: status, Headers: map[string]string{}, Body: jsonEncode(obj{"choices": []any{obj{"message": obj{"role": "assistant", "content": content}}}})}
	}
	return calls
}

func saveModeration(a *TestApp, fields F) *Res {
	return a.Post("/pups/comment-settings", append(F{"password", PASSWORD, "save_moderation", "1"}, fields...))
}

// moderationStatus is the status of a comment submitted with cfComment().
func moderationStatus(t *testing.T, a *TestApp, args ...string) obj {
	t.Helper()
	return a.Get(cfComment(t, a, args...)).Obj()
}

// auto-moderation: off by default; the owner enables it with an API key, which the page never shows
func TestModerationSettings(t *testing.T) {
	a := newApp(t)
	ok(t, !strings.Contains(a.Get("/pups/apps").Text, "/pups/comment-settings"), "no comments page without comments")
	eq(t, a.Get("/pups/comment-settings").Status, 404)

	a, _ = cfSetup(t, obj{}, "full")
	includes(t, a.Get("/pups/apps").Text, `<li><a href="/pups/comment-settings">Comments</a></li>`)
	apps := a.Post("/pups/apps", F{"password", PASSWORD}).Text
	ok(t, !strings.Contains(apps, "Auto-moderation") && !strings.Contains(apps, "comments waiting"), "not on the apps page")
	eq(t, a.Post("/pups/comment-settings", F{"password", "nope"}).Status, 401)
	pg := a.Post("/pups/comment-settings", F{"password", PASSWORD})
	includes(t, pg.Text, `<li><a href="/pups/comment-settings" aria-current="page">Comments</a></li>`)
	includes(t, pg.Text, "0 comments waiting for you")
	includes(t, pg.Text, `<h2 id="moderation-heading">Auto-moderation</h2>`)
	ok(t, !strings.Contains(pg.Text, `name="moderation_enabled" value="1" checked`), "off")
	includes(t, pg.Text, `value="https://openrouter.ai/api/v1"`)
	includes(t, pg.Text, `value="openai/gpt-5.4-nano"`)
	includes(t, pg.Text, "Create a new key for this domain only, with a low spending limit")
	includes(t, pg.Text, `name="moderation_threshold" min="50" max="100" step="1" value="90"`)

	includes(t, saveModeration(a, F{"moderation_enabled", "1"}).Text, "Auto-moderation needs an API key.")
	includes(t, saveModeration(a, F{"moderation_key", "k", "moderation_threshold", "30"}).Text, "The threshold must be a whole number from 50 to 100.")
	includes(t, saveModeration(a, F{"moderation_key", "k", "moderation_endpoint", "ftp://x.example"}).Text, "The API endpoint must be an https URL")
	includes(t, saveModeration(a, F{"moderation_key", "k", "moderation_criteria", strings.Repeat("x", 2001)}).Text, "at most 2000 characters")
	ok(t, !isFile(a.DataDir+"/moderation.json"), "nothing saved")

	includes(t, pg.Text, `name="moderation_notify" value="1" checked`)
	res := saveModeration(a, F{"moderation_enabled", "1", "moderation_notify", "1", "moderation_key", "sk-or-v1-secret1234", "moderation_threshold", "85", "moderation_criteria", "No cats."})
	includes(t, res.Text, "Auto-moderation is on: comments rated at least 85 % likely acceptable are published at once, and shown in your inbox.")
	ok(t, !strings.Contains(res.Text, "secret1234") && strings.Contains(res.Text, "ending in …1234"), "only the end of the key")
	includes(t, res.Text, ">No cats.</textarea>")
	st, err := os.Stat(a.DataDir + "/moderation.json")
	ok(t, err == nil && st.Mode().Perm() == 0o600, "readable only by the server")
	stored, _ := jsonDecodeString(readFileOr(a.DataDir+"/moderation.json", ""))
	eq(t, cfAt(stored, "apiKey"), "sk-or-v1-secret1234")

	// Saved again without a key: the stored one stays; forgotten, it is gone, and moderation can't be on.
	res = saveModeration(a, F{"moderation_enabled", "1", "moderation_threshold", "90"})
	includes(t, res.Text, "are published at once.</p>")
	ok(t, !strings.Contains(res.Text, `name="moderation_notify" value="1" checked`), "an unchecked box turns the notifications off")
	eq(t, []any{moderationSettings(a.Ctx).ApiKey, moderationSettings(a.Ctx).Notify}, []any{"sk-or-v1-secret1234", false})
	includes(t, saveModeration(a, F{"moderation_forget_key", "1"}).Text, "Auto-moderation is off.")
	eq(t, moderationSettings(a.Ctx).ApiKey, "")
	ok(t, !strings.Contains(readFileOr(a.DataDir+"/moderation.json", ""), "secret"), "gone from the file")

	// Without the owner's confirmation, nothing changes.
	a.Post("/pups/comment-settings", F{"save_moderation", "1", "moderation_enabled", "1", "moderation_key", "stolen"})
	eq(t, moderationSettings(a.Ctx).ApiKey, "")
}

// auto-moderation: comments rated likely acceptable are published at once, others wait with the rating
func TestModerationRating(t *testing.T) {
	a, tok := cfSetup(t, obj{}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "title": "Is RSS the better social network?", "content_text": "I think so."})
	saveModeration(a, F{"moderation_enabled", "1", "moderation_key", "sk-test", "moderation_criteria", "Only comments in English."})

	calls := moderator(a, obj{"safe": 0.97, "categories": []any{}, "reason": "A genuine remark."}, 200, false)
	status := moderationStatus(t, a)
	eq(t, []any{cfInboxItems(a), status["status"]}, []any{[]any{}, "success"}, "published without review")
	eq(t, status["pubUrl"], ORIGIN+"/feed/comments/0.json#"+str(status["guid"]))
	eq(t, cfItemIds(cfStored(a, "/feed/comments/0.json")), []any{status["guid"]})
	eq(t, []any{len(*calls), (*calls)[0].URL, (*calls)[0].Headers["Authorization"]}, []any{1, "https://openrouter.ai/api/v1/chat/completions", "Bearer sk-test"})
	req := (*calls)[0].Body
	_, temperature := req["temperature"]
	eq(t, []any{req["model"], req["reasoning"], req["max_tokens"], temperature, cfColumn(req["messages"], "role")},
		[]any{"openai/gpt-5.4-nano", obj{"effort": "minimal"}, 1000, false, []any{"system", "user"}})
	includes(t, str(cfAt(req, "messages", 0, "content")), "spam")
	includes(t, str(cfAt(req, "messages", 0, "content")), "<owner-criteria>\nOnly comments in English.\n</owner-criteria>")
	data, _ := jsonDecodeString(str(cfAt(req, "messages", 1, "content")))
	eq(t, []any{cfAt(data, "post", "title"), cfAt(data, "comment", "text"), cfAt(data, "comment", "account"), cfAt(data, "comment", "author")},
		[]any{"Is RSS the better social network?", "Agreed, but discovery is hard.", "@bob.example", "Bob"})

	// Rated lower than the threshold: into the inbox, with the rating.
	moderator(a, obj{"safe": 0.4, "categories": []any{"spam"}, "reason": "Promotes a shop."}, 200, false)
	status = moderationStatus(t, a, "c-18", `<p>Buy cheap <a href="https://shop.example/">shoes</a>!</p>`)
	eq(t, status["status"], "pending")
	item := asObj(cfInboxItems(a)[0])
	eq(t, cfAt(item, "_actions", "actions", 1), obj{"type": "display", "text": "Auto-moderation: 40 % likely acceptable. Promotes a shop.", "group": "origin"})
	eq(t, cfColumn(cfAt(item, "_actions", "actions"), "template"), []any{"approve", "dismiss"})
	eq(t, cfAt(item, "_pups", "moderation"), obj{"safe": 0.4, "categories": []any{"spam"}, "reason": "Promotes a shop."})
	includes(t, str(item["content_html"]), "<small>Auto-moderation: 40 % likely acceptable. Promotes a shop.</small>")
	cfInboxAction(a, str(item["id"]), "approve")
	published := cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0)
	ok(t, !strings.Contains(jsonEncode(published), "Auto-moderation"), "the note isn't published")

	// The threshold is the owner's, and so is the API: OpenAI's own gets no OpenRouter fields.
	saveModeration(a, F{"moderation_enabled", "1", "moderation_threshold", "80", "moderation_endpoint", "https://api.openai.com/v1", "moderation_model", "gpt-5.4-nano"})
	calls = moderator(a, obj{"safe": 0.85, "reason": "Fine."}, 200, false)
	eq(t, moderationStatus(t, a, "c-19", "<p>Nice one.</p>")["status"], "success")
	_, reasoning := (*calls)[0].Body["reasoning"]
	eq(t, []any{(*calls)[0].URL, (*calls)[0].Body["model"], reasoning}, []any{"https://api.openai.com/v1/chat/completions", "gpt-5.4-nano", false})
}

// auto-moderation: the comments it publishes are in the inbox, where the owner can reject or dismiss them
func TestModerationPublishedInInbox(t *testing.T) {
	a, tok := cfSetup(t, obj{}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "title": "Is RSS the better social network?", "content_text": "I think so."})
	saveModeration(a, F{"moderation_enabled", "1", "moderation_notify", "1", "moderation_key", "sk-test"})
	moderator(a, obj{"safe": 0.97, "reason": "A genuine remark."}, 200, false)
	comments := func() []any { return cfItemIds(cfStored(a, "/feed/comments/0.json")) }

	// Published, and in the inbox as a reply: nothing to decide, but it can be rejected.
	s := moderationStatus(t, a)
	guid := str(s["guid"])
	eq(t, []any{s["status"], comments()}, []any{"success", []any{guid}})
	feed := cfInbox(a)
	eq(t, cfAt(feed, "_inbox", "categories"), []any{"mentions", "moderation"})
	eq(t, []any{cfAt(feed, "_actions", "templates", "reject", "label"), cfAt(feed, "_actions", "templates", "reject", "confirm")},
		[]any{"Reject Comment", "Remove this comment from your site? Its author is told that you rejected it."})
	includes(t, str(cfAt(feed, "_actions", "templates", "reject", "action")), "/pups/inbox/action?do=reject&id={id}&key=")
	item := asObj(cfAt(feed, "items", 0))
	eq(t, []any{item["id"], cfAt(item, "_inbox", "type"), cfAt(item, "_inbox", "target"), item["_pups"]}, []any{guid, "reply", ORIGIN + "/feed.json#p-12", obj{
		"published": s["pubUrl"], "moderation": obj{"safe": 0.97, "categories": []any{}, "reason": "A genuine remark."}}})
	eq(t, cfAt(item, "_actions", "actions"), []any{
		obj{"type": "display", "text": "Comment from @bob.example.", "url": "https://bob.example/comments.json#c-17", "group": "origin"},
		obj{"type": "display", "text": "Published by auto-moderation: 97 % likely acceptable. A genuine remark.", "url": s["pubUrl"], "group": "origin"},
		obj{"template": "reject", "group": "decide"}, obj{"template": "dismiss", "group": "decide"},
	})
	ok(t, strings.HasPrefix(str(item["content_html"]), `<p>Agreed, but discovery is <strong>hard</strong>.</p><p class="without-extension-actions">`), "the comment, then the fallback")
	ok(t, !strings.Contains(str(item["content_html"]), "Publish Comment"), "nothing to publish")
	includes(t, str(item["content_html"]), ">Reject Comment</a>")

	// Dismiss only removes it from the inbox.
	cfInboxAction(a, guid, "dismiss")
	eq(t, []any{cfInboxItems(a), comments(), a.Get("/pups/comments/status/" + guid).Obj()["status"]}, []any{[]any{}, []any{guid}, "success"})
	eq(t, cfInboxAction(a, guid, "reject").Status, 404)

	// Reject removes it from the site, where a stub keeps the reply to it, from the inbox too, and tells the author.
	s2 := moderationStatus(t, a, "c-18", "<p>Me too.</p>")
	guid2 := str(s2["guid"])
	cfReplyTo(t, a, "carol.example", str(s2["pubUrl"]))
	eq(t, cfColumn(cfColumn(cfInboxItems(a), "_inbox"), "type"), []any{"reply", "reply"})
	res := cfInboxAction(a, guid2, "reject")
	eq(t, []any{res.Status, res.Obj()}, []any{200, obj{"message": "Rejected", "actions": []any{obj{"type": "display", "text": "Comment rejected and removed."}}}})
	eq(t, comments(), []any{guid2, guid})
	eq(t, cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0, "_pups", "deleted"), true)
	s2 = a.Get("/pups/comments/status/" + guid2).Obj()
	eq(t, obj{"status": s2["status"], "code": s2["code"]}, obj{"status": "failure", "code": "moderation-rejected"})
	cfInboxAction(a, str(cfAt(cfInboxItems(a), 0, "id")), "reject")
	eq(t, []any{comments(), cfInboxItems(a)}, []any{[]any{guid}, []any{}}, "the stub goes with the last reply")

	// On the fallback page, after a confirmation.
	s3 := moderationStatus(t, a, "c-19", "<p>Nice one.</p>")
	pg := a.Get(cfFallbackLink(t, str(cfAt(cfInboxItems(a), 0, "content_html")), "Reject Comment"))
	includes(t, pg.Text, "Reject this comment?")
	includes(t, pg.Text, "It was published without your review.")
	eq(t, comments(), []any{s3["guid"], guid}, "the link alone rejects nothing")
	includes(t, a.Post("/pups/inbox/reject", F{"id", hidden(t, pg.Text, "id"), "key", hidden(t, pg.Text, "key")}).Text, "The comment was removed from your site.")
	eq(t, comments(), []any{guid})

	// Comments waiting for approval can't be rejected, published ones can't be approved.
	moderator(a, obj{"safe": 0.4}, 200, false)
	s4 := moderationStatus(t, a, "c-20", "<p>Hmm.</p>")
	eq(t, []any{cfInboxAction(a, str(s4["guid"]), "reject").Status, s4["status"]}, []any{409, "pending"})
	moderator(a, obj{"safe": 0.99}, 200, false)
	s5 := moderationStatus(t, a, "c-21", "<p>Great.</p>")
	eq(t, cfInboxAction(a, str(s5["guid"]), "approve").Status, 409)

	// Turned off: published, not in the inbox.
	saveModeration(a, F{"moderation_enabled", "1"})
	s6 := moderationStatus(t, a, "c-22", "<p>Fine.</p>")
	ids := []string{}
	for _, id := range cfInboxIds(a) {
		ids = append(ids, str(id))
	}
	sort.Strings(ids)
	expected := []string{str(s4["guid"]), str(s5["guid"])}
	sort.Strings(expected)
	eq(t, []any{s6["status"], ids}, []any{"success", expected})
}

// auto-moderation: when the model fails, the comment waits in the inbox; nothing is asked when nothing is published
func TestModerationFailures(t *testing.T) {
	a, tok := cfSetup(t, obj{}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "A post"})
	saveModeration(a, F{"moderation_enabled", "1", "moderation_key", "sk-test"})
	n := 17
	for _, c := range []struct {
		answer any
		status int
	}{
		{jsonEncode(obj{"error": obj{"message": "Invalid API key"}}), 401},
		{"not json", 200},
		{obj{"verdict": "fine"}, 200},
		{obj{"safe": 7.5e3}, 200},
		{&RuntimeError{"Connection to openrouter.ai failed"}, 200},
	} {
		_, raw := c.answer.(string)
		moderator(a, c.answer, c.status, raw)
		status := moderationStatus(t, a, "c-"+strconv.Itoa(n))
		n++
		eq(t, status["status"], "pending", jsonEncode(c.answer))
	}
	eq(t, len(cfInboxItems(a)), 5)
	ok(t, cfAt(cfInboxItems(a), 0, "_pups", "moderation") == nil, "no rating")

	// The answer may wrap the JSON in text, and give a percentage.
	moderator(a, "Here you are:\n```json\n"+`{"safe": 95, "reason": "ok"}`+"\n```", 200, false)
	eq(t, moderationStatus(t, a, "c-30")["status"], "success")

	// Off, or in a feed that doesn't publish comments: the model isn't asked.
	moderator(a, obj{"safe": 1}, 200, false)
	saveModeration(a, F{"moderation_key", ""})
	eq(t, moderationStatus(t, a, "c-31")["status"], "pending")
	u, tok2 := cfSetup(t, obj{}, "no")
	cfPostTo(u, tok2, obj{"id": "p-12", "content_text": "A post"})
	saveModeration(u, F{"moderation_enabled", "1", "moderation_key", "sk-test"})
	calls := moderator(u, obj{"safe": 1}, 200, false)
	cfComment(t, u)
	eq(t, []any{len(*calls), len(cfInboxItems(u))}, []any{0, 1})
}

// auto-moderation: at most the tokens per day that the owner allows
func TestModerationDailyTokens(t *testing.T) {
	a, tok := cfSetup(t, obj{}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "A post"})
	includes(t, a.Post("/pups/comment-settings", F{"password", PASSWORD}).Text, `name="moderation_daily_tokens" min="1" max="10000" step="1" value="500"`)
	includes(t, saveModeration(a, F{"moderation_key", "k", "moderation_daily_tokens", "10001"}).Text, "from 1 to 10000.")
	includes(t, saveModeration(a, F{"moderation_key", "k", "moderation_daily_tokens", "0"}).Text, "from 1 to 10000.")
	saveModeration(a, F{"moderation_enabled", "1", "moderation_key", "sk-test", "moderation_daily_tokens", "2"})

	// The API counts 1500 tokens per call: the second call reaches 2000, the third isn't made.
	calls := 0
	a.Ctx.LLM = func(url string, headers H, body string) HTTPResult {
		calls++
		return HTTPResult{Status: 200, Body: jsonEncode(obj{"choices": []any{obj{"message": obj{"content": `{"safe": 0.99}`}}}, "usage": obj{"total_tokens": 1500}})}
	}
	eq(t, moderationStatus(t, a, "c-1")["status"], "success")
	eq(t, moderationStatus(t, a, "c-2")["status"], "success")
	eq(t, []any{moderationStatus(t, a, "c-3")["status"], calls}, []any{"pending", 2}, "used up: into the inbox")
	includes(t, a.Post("/pups/comment-settings", F{"password", PASSWORD}).Text, "Used today (UTC): 3,000 tokens.")

	// A new day, new tokens.
	a.Offset += 24 * 3600_000
	eq(t, []any{moderationStatus(t, a, "c-4")["status"], calls}, []any{"success", 3})
	eq(t, moderationTokensToday(a.Ctx), 1500)

	// Without a count in the answer, the server estimates.
	a.Ctx.LLM = func(string, H, string) HTTPResult {
		return HTTPResult{Status: 200, Body: jsonEncode(obj{"choices": []any{obj{"message": obj{"content": `{"safe": 0.99}`}}}})}
	}
	cfComment(t, a, "c-5")
	ok(t, moderationTokensToday(a.Ctx) > 1500+300, "estimated")
}

// inbox actions: an item id must be an id the server made, never a path
func TestModerationInboxIds(t *testing.T) {
	a, tok := cfSetup(t, obj{}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "title": "Is RSS the better social network?", "content_text": "I think so."})
	saveModeration(a, F{"moderation_enabled", "1", "moderation_key", "sk-test"})
	moderator(a, obj{"safe": 0.4, "reason": "Unsure."}, 200, false)
	eq(t, moderationStatus(t, a)["status"], "pending")
	// An app that may write the inbox plants an approvable item whose id leads out of the status folder.
	state := readFileOr(a.DataDir+"/state.json", "")
	feed := cfInbox(a)
	asObj(cfAt(feed, "items", 0))["id"] = "../../state"
	a.Ctx.Files.Write(INBOX_PATH, jsonEncode(feed))
	for _, do := range []string{"dismiss", "reject", "approve"} {
		eq(t, cfInboxAction(a, "../../state", do).Status, 400, do)
	}
	eq(t, readFileOr(a.DataDir+"/state.json", ""), state, "state.json untouched")
	throws(t, func() { statusFile(a.Ctx, "../x") }, "Invalid status id")
}
