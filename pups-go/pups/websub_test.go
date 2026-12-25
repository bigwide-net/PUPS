package pups

// The WebSub hub (websub.go): subscriptions to the kept feeds, verified at the callback, and thin pings after changes.
// A port of pups-php's tests/websub_test.php.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const hubURL = ORIGIN + "/pups/websub"

// hubWorld records what the hub did: the verification requests (their query), the pings, and the statuses the pings
// get (callback => status, else 204).
type hubWorld struct {
	verified []url.Values
	pings    []PingRequest
	statuses map[string]int
}

// hubApp is a server with a kept feed, whose callbacks echo the challenge unless answers says otherwise (callback URL
// without query => answer).
func hubApp(t *testing.T, answers map[string]HTTPResult) (*TestApp, string, *hubWorld) {
	t.Helper()
	a, tok := feedApp(t, nil)
	eq(t, feedCreate(a, tok, "/feed.json", nil).Status, 201)
	w := &hubWorld{verified: []url.Values{}, statuses: map[string]int{}}
	a.Ctx.HTTP = func(u string) HTTPResult {
		base, query, _ := strings.Cut(u, "?")
		q, _ := url.ParseQuery(query)
		w.verified = append(w.verified, q)
		if r, ok := answers[base]; ok {
			return r
		}
		return HTTPResult{Status: 200, Headers: map[string]string{}, Body: q.Get("hub.challenge")}
	}
	a.Ctx.Ping = func(requests []PingRequest) []int {
		w.pings = append(w.pings, requests...)
		out := []int{}
		for _, r := range requests {
			s, ok := w.statuses[r.URL]
			if !ok {
				s = 204
			}
			out = append(out, s)
		}
		return out
	}
	return a, tok, w
}

// hubReq is a subscription request, and the work after the response.
func hubReq(a *TestApp, fields map[string]string) *Res {
	f := map[string]string{"hub.mode": "subscribe", "hub.topic": feedURL}
	for k, v := range fields {
		f[k] = v
	}
	pairs := F{}
	for k, v := range f {
		pairs = append(pairs, k, v)
	}
	res := a.Req("POST", "/pups/websub", H{"content-type": "application/x-www-form-urlencoded"}, form(pairs))
	for _, fn := range a.Ctx.AfterResponse {
		fn()
	}
	a.Ctx.AfterResponse = nil
	return res
}

func hubSubscriptions(a *TestApp) []*Subscription {
	out := []*Subscription{}
	files, _ := filepath.Glob(a.DataDir + "/websub/subscriptions/*/*.json")
	for _, f := range files {
		if s := readSubscription(a.Ctx, f); s != nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Callback < out[j].Callback })
	return out
}

func hubCallbacks(subs []*Subscription) []string {
	out := []string{}
	for _, s := range subs {
		out = append(out, s.Callback)
	}
	return out
}

func hubSaveFeeds(a *TestApp, fields F) *Res {
	a.Ctx.Websub = nil
	return a.Post("/pups/feed-settings", append(F{"password", PASSWORD, "save_websub", "1"}, fields...))
}

func hubPingUrls(pings []PingRequest) []string {
	out := []string{}
	for _, p := range pings {
		out = append(out, p.URL)
	}
	return out
}

func hubUnique(list []string) int {
	seen := map[string]bool{}
	for _, s := range list {
		seen[s] = true
	}
	return len(seen)
}

// websub: kept feed files name the hub, in hubs and the Link header; archives and other files don't
func TestWebsubDiscovery(t *testing.T) {
	a, tok, _ := hubApp(t, nil)
	feedPost(a, tok, obj{"id": "a", "content_text": "Hi"})
	eq(t, feedStored(a, "/feed.json")["hubs"], []any{obj{"type": "WebSub", "url": hubURL}})
	ok(t, feedStored(a, "/feed/feed.000000.json")["hubs"] == nil, "no hubs in archives")
	eq(t, a.Get("/feed.json").Header("link"), "<"+hubURL+`>; rel="hub", <`+feedURL+`>; rel="self"`)
	ok(t, !a.Get("/feed/feed.000000.json").HasHeader("link"), "no Link header for archives")
	// An app can't set hubs of its own.
	a.Put("/feed.json", tok, feedBody(obj{"hubs": []any{obj{"type": "WebSub", "url": "https://elsewhere.example/hub"}}, "items": feedStored(a, "/feed.json")["items"]}))
	eq(t, feedStored(a, "/feed.json")["hubs"], []any{obj{"type": "WebSub", "url": hubURL}})
}

// websub: checks the request, verifies the intent at the callback, then subscribes, renews and unsubscribes
func TestWebsubSubscribe(t *testing.T) {
	a, _, w := hubApp(t, nil)
	bad := func(f map[string]string) int {
		fields := map[string]string{"hub.callback": "https://reader.example/cb"}
		for k, v := range f {
			fields[k] = v
		}
		return hubReq(a, fields).Status
	}
	eq(t, bad(map[string]string{"hub.mode": "publish"}), 400)
	eq(t, bad(map[string]string{"hub.callback": "ftp://reader.example/"}), 400)
	eq(t, bad(map[string]string{"hub.callback": "https://reader.example/cb#x"}), 400)
	eq(t, bad(map[string]string{"hub.callback": ORIGIN + "/cb"}), 400, "not the owner's host")
	eq(t, bad(map[string]string{"hub.topic": ORIGIN + "/feed/feed.000000.json"}), 400, "no archives")
	eq(t, bad(map[string]string{"hub.topic": ORIGIN + "/feed/comments/1.json"}), 400, "no comment feeds")
	eq(t, bad(map[string]string{"hub.topic": "https://other.example/feed.json"}), 400)
	eq(t, bad(map[string]string{"hub.lease_seconds": "soon"}), 400)
	eq(t, bad(map[string]string{"hub.secret": strings.Repeat("x", 200)}), 400)
	eq(t, a.Req("POST", "/pups/websub", H{"content-type": "application/json"}, "{}").Status, 415)
	eq(t, a.Get("/pups/websub").Status, 405)
	eq(t, len(w.verified), 0, "nothing verified for refused requests")

	res := hubReq(a, map[string]string{"hub.callback": "https://reader.example/cb?feed=1", "hub.lease_seconds": "60", "hub.secret": "s3cret"})
	eq(t, res.Status, 202)
	v := w.verified[0]
	eq(t, []any{v.Get("feed"), v.Get("hub.mode"), v.Get("hub.topic"), v.Get("hub.lease_seconds")}, []any{"1", "subscribe", feedURL, "3600"})
	s := hubSubscriptions(a)[0]
	eq(t, []any{s.Topic, s.Callback, s.Host, strOrDefault(s.Secret, ""), s.ExpiresAt - s.CreatedAt}, []any{feedURL, "https://reader.example/cb?feed=1", "reader.example", "s3cret", 3600_000})
	a.Offset += 5000
	hubReq(a, map[string]string{"hub.callback": "https://reader.example/cb?feed=1"})
	r := hubSubscriptions(a)[0]
	eq(t, []any{len(hubSubscriptions(a)), r.CreatedAt}, []any{1, s.CreatedAt})
	ok(t, math.Abs(float64(r.ExpiresAt-s.CreatedAt-5000-864000_000)) < 1000, "renewed for 10 days")
	eq(t, hubReq(a, map[string]string{"hub.mode": "unsubscribe", "hub.callback": "https://reader.example/cb?feed=1"}).Status, 202)
	eq(t, len(hubSubscriptions(a)), 0)
}

// websub: nobody is subscribed whose callback doesn't echo the challenge
func TestWebsubUnverified(t *testing.T) {
	a, _, _ := hubApp(t, map[string]HTTPResult{
		"https://a.example/cb": {Status: 200, Headers: map[string]string{}, Body: "nope"},
		"https://b.example/cb": {Status: 404, Headers: map[string]string{}, Body: ""},
	})
	eq(t, hubReq(a, map[string]string{"hub.callback": "https://a.example/cb"}).Status, 202)
	eq(t, hubReq(a, map[string]string{"hub.callback": "https://b.example/cb"}).Status, 202)
	eq(t, len(hubSubscriptions(a)), 0)
}

// websub: new subscribers are turned away when the hub is full, except trusted feed readers
func TestWebsubLimits(t *testing.T) {
	a, _, _ := hubApp(t, nil)
	eq(t, hubSaveFeeds(a, F{"websub_enabled", "1", "websub_max", "2", "websub_trusted", "feedly.com\nexample.net"}).Status, 200)
	eq(t, hubReq(a, map[string]string{"hub.callback": "https://a.example/cb"}).Status, 202)
	eq(t, hubReq(a, map[string]string{"hub.callback": "https://b.example/cb"}).Status, 202)
	full := hubReq(a, map[string]string{"hub.callback": "https://c.example/cb"})
	eq(t, []any{full.Status, full.Obj()["error"]}, []any{403, "subscriber_limit"})
	eq(t, hubReq(a, map[string]string{"hub.callback": "https://cloud.feedly.com/push/1"}).Status, 202, "trusted")
	eq(t, hubReq(a, map[string]string{"hub.callback": "https://a.example/cb"}).Status, 202, "renewals pass")
	eq(t, len(hubSubscriptions(a)), 3)
	// At most five per callback host and feed, also for trusted readers.
	for i := 0; i < 5; i++ {
		eq(t, hubReq(a, map[string]string{"hub.callback": fmt.Sprintf("https://r.example.net/cb/%d", i)}).Status, 202)
	}
	eq(t, hubReq(a, map[string]string{"hub.callback": "https://r.example.net/cb/x"}).Obj()["error"], "too_many_subscriptions")
	// Expired subscriptions make room.
	a.Offset += 864000_000 + 1000
	eq(t, hubReq(a, map[string]string{"hub.callback": "https://c.example/cb"}).Status, 202)
}

// websub: a change to a feed pings its subscribers after the response, with an empty POST, the Link header and the
// signature
func TestWebsubPings(t *testing.T) {
	a, tok, w := hubApp(t, nil)
	hubReq(a, map[string]string{"hub.callback": "https://a.example/cb"})
	hubReq(a, map[string]string{"hub.callback": "https://b.example/gone", "hub.secret": "s3cret"})
	hubReq(a, map[string]string{"hub.callback": "https://c.example/down"})
	ok(t, !websubPending(a.Ctx), "nothing to send yet")
	w.statuses = map[string]int{"https://b.example/gone": 410, "https://c.example/down": 503}
	feedPost(a, tok, obj{"id": "a", "content_text": "Hi"})
	ok(t, websubPending(a.Ctx), "pings wait")
	eq(t, websubWork(a.Ctx, 50.0), 3)
	ok(t, !websubPending(a.Ctx), "all sent")
	sort.Slice(w.pings, func(i, j int) bool { return w.pings[i].URL < w.pings[j].URL })
	eq(t, hubPingUrls(w.pings), []string{"https://a.example/cb", "https://b.example/gone", "https://c.example/down"})
	eq(t, w.pings[0].Headers, H{"Link": "<" + hubURL + `>; rel="hub", <` + feedURL + `>; rel="self"`})
	m := hmac.New(sha256.New, []byte("s3cret"))
	eq(t, w.pings[1].Headers["X-Hub-Signature"], "sha256="+hex.EncodeToString(m.Sum(nil)))
	eq(t, hubCallbacks(hubSubscriptions(a)), []string{"https://a.example/cb", "https://c.example/down"}, "410 unsubscribes")
}

// websub: many subscribers are pinged in batches, and a run that runs out of time continues with the next one
func TestWebsubBatches(t *testing.T) {
	a, tok, w := hubApp(t, nil)
	hubSaveFeeds(a, F{"websub_enabled", "1", "websub_max", "200", "websub_trusted", ""})
	for i := 0; i < 120; i++ {
		hubReq(a, map[string]string{"hub.callback": fmt.Sprintf("https://r%d.example/cb", i)})
	}
	eq(t, len(hubSubscriptions(a)), 120)
	feedPost(a, tok, obj{"id": "a", "content_text": "Hi"})
	eq(t, websubWork(a.Ctx, 0.0), 50, "one batch, then out of time")
	ok(t, websubPending(a.Ctx), "the rest waits")
	eq(t, websubWork(a.Ctx, 50.0), 70)
	eq(t, hubUnique(hubPingUrls(w.pings)), 120, "everybody once")
	// A change while the pings go out starts over.
	w.pings = nil
	feedPost(a, tok, obj{"id": "b", "content_text": "Again"})
	websubWork(a.Ctx, 0.0)
	feedPost(a, tok, obj{"id": "c", "content_text": "And again"})
	websubWork(a.Ctx, 50.0)
	eq(t, len(w.pings), 170)
	eq(t, hubUnique(hubPingUrls(w.pings)), 120)
}

// websub: the owner turns the hub off and on on the feeds page; off, feeds lose hubs and nobody is pinged
func TestWebsubOnOff(t *testing.T) {
	a, tok, _ := hubApp(t, nil)
	hubReq(a, map[string]string{"hub.callback": "https://a.example/cb"})
	page := hubSaveFeeds(a, F{"websub_max", "1000", "websub_trusted", "feedly.com"})
	eq(t, page.Status, 200)
	includes(t, page.Text, "WebSub is off")
	notContains(t, page.Text, `name="websub_enabled" value="1" checked`)
	ok(t, feedStored(a, "/feed.json")["hubs"] == nil, "hubs removed at once")
	ok(t, !a.Get("/feed.json").HasHeader("link"), "no Link header while the hub is off")
	eq(t, hubReq(a, map[string]string{"hub.callback": "https://b.example/cb"}).Status, 404)
	feedPost(a, tok, obj{"id": "a", "content_text": "Hi"})
	ok(t, !websubPending(a.Ctx), "no pings")
	ok(t, feedStored(a, "/feed.json")["hubs"] == nil, "still none")
	page = hubSaveFeeds(a, F{"websub_enabled", "1", "websub_max", "1000", "websub_trusted", "feedly.com"})
	includes(t, page.Text, "1 subscription now")
	includes(t, page.Text, `<tr><td><a href="`+feedURL+`"><code>`+feedURL+`</code></a></td><td>Everyone</td><td>1</td></tr>`)
	notContains(t, page.Text, "feed.000000.json")
	eq(t, feedStored(a, "/feed.json")["hubs"], []any{obj{"type": "WebSub", "url": hubURL}})
	eq(t, feedItemIds(feedStored(a, "/feed.json")), []any{"a"})
}

// websub: the feeds page checks the settings and needs the owner's confirmation
func TestWebsubSettings(t *testing.T) {
	a, _, _ := hubApp(t, nil)
	page := hubSaveFeeds(a, F{"websub_enabled", "1", "websub_max", "10001"})
	eq(t, page.Status, 400)
	includes(t, page.Text, "from 0 to 10,000")
	includes(t, hubSaveFeeds(a, F{"websub_max", "5", "websub_trusted", "https://feedly.com/"}).Text, "is not a domain")
	eq(t, websubSettings(a.Ctx), obj{"enabled": true, "maxSubscribers": 1000, "trustedDomains": TRUSTED_READERS})
	a.Ctx.Websub = nil
	a.Post("/pups/feed-settings", F{"save_websub", "1", "websub_max", "5"})
	a.Ctx.Websub = nil
	eq(t, websubSettings(a.Ctx).Enabled, true, "unchanged without confirmation")
	page = hubSaveFeeds(a, F{"websub_enabled", "1", "websub_max", "250", "websub_trusted", "Feedly.com, *.inoreader.com\n\nfeedly.com"})
	eq(t, websubSettings(a.Ctx), obj{"enabled": true, "maxSubscribers": 250, "trustedDomains": []any{"feedly.com", "inoreader.com"}})
	includes(t, page.Text, "feedly.com\ninoreader.com</textarea>")
	includes(t, a.Get("/pups/", H{}).Text, "/pups/feed-settings")
}
