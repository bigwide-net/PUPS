package pups

// Sending mentions for published comments (sender.go): reply mentions, mentions by name, notifyReplies, edits,
// deletes, retries. Ported from pups-php's tests/sender_test.php.

import (
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// senderMentionable gives host a host-meta.json with a mention endpoint, which answers status.
func senderMentionable(a *TestApp, host string, status int) {
	a.Web["https://"+host+"/.well-known/host-meta.json"] = HTTPResult{Status: 200, Headers: map[string]string{"content-type": "application/json"},
		Body: jsonEncode(obj{"links": []any{obj{"rel": "other", "href": "https://x.example/"}, obj{"rel": MENTION_REL, "href": "https://" + host + "/mention"}}})}
	a.Web["https://"+host+"/mention"] = HTTPResult{Status: status, Headers: map[string]string{}}
}

// senderSent are the mentions sent: [endpoint, {source, target}].
func senderSent(a *TestApp) []any {
	out := []any{}
	for _, p := range a.Posted {
		q, _ := url.ParseQuery(p.Body)
		f := obj{}
		for k := range q {
			f[k] = q.Get(k)
		}
		out = append(out, []any{p.URL, f})
	}
	return out
}

// senderQueue are the files in the queue.
func senderQueue(a *TestApp) []string {
	files, _ := filepath.Glob(a.DataDir + "/mentions/queue/*.json")
	return append([]string{}, files...)
}

// senderWithBob is a post with Bob's approved comment on it (policy, and bobItem merged into Bob's item): the app,
// Bob's id, Bob's address, and a function that resubmits Bob's comment with extra fields and returns its status.
func senderWithBob(t *testing.T, policy obj, bobItem obj) (*TestApp, string, string, func(extra obj) obj) {
	t.Helper()
	a, tok := cfSetup(t, policy, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "A post"})
	submit := func(extra obj) obj {
		cfServe(a, "https://bob.example/comments.json", []any{cfMerge(cfMerge(extra, bobItem), obj{"id": "c-17", "authors": []any{obj{"name": "Bob"}}, "content_html": "<p>Agreed.</p>",
			"_source": obj{"accounts": obj{"socialspec": "@bob.example"}, "inReplyTo": ORIGIN + "/feed.json#p-12"}})})
		res := cfWebmention(a, cfComments, "https://bob.example/comments.json#c-17", ORIGIN+"/feed.json#p-12")
		eq(t, res.Status, 201, res.Text)
		processQueue(a.Ctx)
		return a.Get(cfLocal(res.Header("location"))).Obj()
	}
	submit(obj{})
	bob := str(cfAt(cfInboxItems(a), 0, "id"))
	cfInboxAction(a, bob, "approve")
	processQueue(a.Ctx)
	return a, bob, ORIGIN + "/feed/comments/0.json#" + bob, submit
}

func senderApproveFirst(a *TestApp) {
	cfInboxAction(a, str(cfAt(cfInboxItems(a), 0, "id")), "approve")
	processQueue(a.Ctx)
}

// sending mentions: a published reply notifies the author of the comment it answers, and the handles it names
func TestSenderReplyAndHandles(t *testing.T) {
	a, bob, bobs, _ := senderWithBob(t, obj{"allowCode": true}, obj{})
	eq(t, len(a.Posted), 0, "Bob answers the owner, who is not notified")
	senderMentionable(a, "bob.example", 202)
	senderMentionable(a, "dave.example", 202)
	status := cfReplyTo(t, a, "carol.example", bobs, "r-1", "<p>Right, ask @dave.example, not @carol.example or @alice.pups.test. <code>@erin.example</code></p>")
	eq(t, len(a.Posted), 0, "nothing before the owner approves")
	senderApproveFirst(a)
	carol := str(a.Get(status).Obj()["pubUrl"])
	ok(t, strings.HasPrefix(carol, ORIGIN+"/feed/comments/0/"+bob+".json#s-"), carol)
	eq(t, senderSent(a), []any{
		[]any{"https://bob.example/mention", obj{"source": carol, "target": bobs}},
		[]any{"https://dave.example/mention", obj{"source": carol, "target": "https://dave.example/"}},
	})
	eq(t, senderQueue(a), []string{})
}

// sending mentions: notifyReplies false is republished, and stops reply mentions but not mentions by name
func TestSenderNotifyRepliesFalse(t *testing.T) {
	a, _, bobs, _ := senderWithBob(t, obj{}, obj{"_commenting": obj{"notifyReplies": false}})
	eq(t, cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0, "_commenting"), obj{"about": COMMENTING_ABOUT, "notifyReplies": false})
	senderMentionable(a, "bob.example", 202)
	cfReplyTo(t, a, "carol.example", bobs, "r-1", "<p>I agree.</p>")
	senderApproveFirst(a)
	eq(t, len(a.Posted), 0)
	cfReplyTo(t, a, "carol.example", bobs, "r-2", "<p>Did you see this, @bob.example?</p>")
	senderApproveFirst(a)
	targets := []any{}
	for _, s := range senderSent(a) {
		targets = append(targets, cfAt(s, 1, "target"))
	}
	eq(t, targets, []any{"https://bob.example/"})
}

// sending mentions: notifyReplies can be changed without allowEdit and without approval; other changes cannot
func TestSenderNotifyRepliesChange(t *testing.T) {
	a, _, _, submit := senderWithBob(t, obj{}, obj{})
	s := submit(obj{"_commenting": obj{"notifyReplies": false}})
	eq(t, []any{s["status"], cfInboxItems(a), cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0, "_commenting", "notifyReplies")}, []any{"success", []any{}, false})
	eq(t, senderQueue(a), []string{}, "no mentions for the change")
	s = submit(obj{"content_html": "<p>Agreed, mostly.</p>"})
	eq(t, []any{s["status"], s["code"]}, []any{"failure", "edit-not-allowed"})
	eq(t, cfAt(cfStored(a, "/feed/comments/0.json"), "items", 0, "_commenting", "notifyReplies"), false)
}

// sending mentions: edits and deletes send the mentions again, but not for the replies that stay
func TestSenderEditsAndDeletes(t *testing.T) {
	a, bob, bobs, _ := senderWithBob(t, obj{"allowEdit": true, "allowDelete": true}, obj{})
	senderMentionable(a, "bob.example", 202)
	senderMentionable(a, "dave.example", 202)
	cfReplyTo(t, a, "carol.example", bobs, "r-1", "<p>Ask @dave.example.</p>")
	senderApproveFirst(a)
	carol := cfAt(senderSent(a), 0, 1, "source")
	a.Posted = nil
	cfReplyTo(t, a, "carol.example", bobs, "r-1", "<p>Ask someone else.</p>")
	senderApproveFirst(a)
	eq(t, senderSent(a), []any{
		[]any{"https://bob.example/mention", obj{"source": carol, "target": bobs}},
		[]any{"https://dave.example/mention", obj{"source": carol, "target": "https://dave.example/"}},
	}, "Dave is told again, and finds no mention anymore")
	a.Posted = nil
	cfServe(a, "https://bob.example/comments.json", []any{})
	cfWebmention(a, cfComments, "https://bob.example/comments.json#c-17", ORIGIN+"/feed.json#p-12")
	processQueue(a.Ctx)
	ok(t, a.Ctx.Files.Stat("/feed/comments/0/"+bob+".json") != nil && len(a.Posted) == 0, "the reply stays")
	cfServe(a, "https://carol.example/comments.json", []any{})
	cfWebmention(a, cfComments, "https://carol.example/comments.json#r-1", bobs)
	processQueue(a.Ctx)
	ok(t, a.Ctx.Files.Stat("/feed/comments/0/"+bob+".json") == nil && len(a.Posted) == 0, "the stub names nobody to tell")
}

// sending mentions: retries after 5xx, not after 4xx; remembers domains without an endpoint
func TestSenderRetries(t *testing.T) {
	a, _, bobs, _ := senderWithBob(t, obj{}, obj{})
	senderMentionable(a, "bob.example", 503)
	senderMentionable(a, "erin.example", 400)
	cfReplyTo(t, a, "carol.example", bobs, "r-1", "<p>Hello @dave.example and @erin.example.</p>")
	senderApproveFirst(a)
	endpoints := []string{}
	for _, s := range senderSent(a) {
		endpoints = append(endpoints, str(cfAt(s, 0)))
	}
	sort.Strings(endpoints)
	eq(t, endpoints, []string{"https://bob.example/mention", "https://erin.example/mention"})
	queued := []any{}
	for _, f := range senderQueue(a) {
		b, _ := os.ReadFile(f)
		v, _ := jsonDecode(b)
		queued = append(queued, []any{asObj(v)["host"], asObj(v)["tries"]})
	}
	eq(t, queued, []any{[]any{"bob.example", 1}})
	processQueue(a.Ctx)
	eq(t, len(a.Posted), 2, "not due yet")
	a.Offset += RETRY_MS[0]
	senderMentionable(a, "bob.example", 202)
	processQueue(a.Ctx)
	eq(t, []any{len(a.Posted), senderQueue(a)}, []any{3, []string{}})
	hostMeta := func() int {
		n := 0
		for _, u := range a.Fetched {
			if u == "https://dave.example/.well-known/host-meta.json" {
				n++
			}
		}
		return n
	}
	eq(t, hostMeta(), 1)
	cfReplyTo(t, a, "carol.example", bobs, "r-2", "<p>Hello again @dave.example.</p>")
	senderApproveFirst(a)
	eq(t, hostMeta(), 1, "remembered")
}

// sending mentions: the owner's own reply notifies the commenter at once
func TestSenderOwnReply(t *testing.T) {
	a, tok := cfSetup(t, obj{}, "full")
	cfPostTo(a, tok, obj{"id": "p-12", "content_text": "A post"})
	cfComment(t, a)
	bob := str(cfAt(cfInboxItems(a), 0, "id"))
	cfInboxAction(a, bob, "approve")
	bobs := ORIGIN + "/feed/comments/0.json#" + bob
	senderMentionable(a, "bob.example", 202)
	a.Put("/feed/mine.json", tok, jsonEncode(obj{"version": "https://jsonfeed.org/version/1.1", "title": "Mine", "items": []any{
		obj{"id": "a-1", "content_html": "<p>Thanks, Bob!</p>", "authors": []any{obj{"name": "Alice"}}, "_source": obj{"inReplyTo": bobs}}}}))
	res := cfWebmention(a, cfComments, ORIGIN+"/feed/mine.json#a-1", bobs)
	processQueue(a.Ctx)
	mine := a.Get(cfLocal(res.Header("location"))).Obj()["pubUrl"]
	eq(t, senderSent(a), []any{[]any{"https://bob.example/mention", obj{"source": mine, "target": bobs}}})
}

// sending mentions: notifyReplies is read from JSON Feed and RSS
func TestSenderNotifyRepliesParsed(t *testing.T) {
	json := parseFeed(`{"version":"https://jsonfeed.org/version/1.1","items":[{"id":"a","_commenting":{"notifyReplies":false}},{"id":"b"}]}`)
	eq(t, []bool{json.Items[0].NotifyReplies, json.Items[1].NotifyReplies}, []bool{false, true})
	rss := parseFeed(`<rss version="2.0" xmlns:rm="https://rssmention.bigwide.net/"><channel><title>T</title>` +
		`<item><guid>a</guid><rm:commenting><rm:notifyReplies>false</rm:notifyReplies></rm:commenting></item><item><guid>b</guid></item></channel></rss>`)
	got := [][]bool{}
	for _, i := range rss.Items {
		got = append(got, []bool{i.NotifyReplies, i.AllowComments})
	}
	eq(t, got, [][]bool{{false, true}, {true, true}})
}
