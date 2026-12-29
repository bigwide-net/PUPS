package pups

// A minimal WebSub hub (https://www.w3.org/TR/websub/) for the owner's kept feeds (PUPS Feeds "Real-time updates"), a
// port of pups-php's websub.php.
//
//   - Only the feed files of kept feeds are topics: no archives, no comment feeds. While the hub is on, the server
//     writes `hubs` into them (archive.go) and serves them with `Link: <hub>; rel="hub", <feed>; rel="self"`.
//   - Subscribing: /pups/websub checks the request, answers 202, and verifies the intent after the response with the
//     GET of WebSub ("Verifying intent"). Leases are at most 10 days.
//   - Distribution sends no content: each subscriber gets an empty POST with the Link header (a "thin ping") and
//     fetches the feed itself. After an app changed a feed, the pings go out after the response, in parallel; what
//     doesn't fit into one request's time continues with the next request. A subscriber that answers 410 is removed;
//     other failures change nothing.
//   - Limits: at most `maxSubscribers` subscriptions over all feeds, and 5 per callback host and feed. Callbacks on the
//     owner's trusted domains (well-known cloud feed readers) are accepted beyond the total. The callback's domain,
//     unlike a User-Agent or an address, can't be faked: the hub calls the callback, and it must echo a random
//     challenge.
//
// Files, in data/websub/:
//
//	settings.json                                              what the owner chose on the feeds page
//	subscriptions/<topic key>/<host key>-<callback key>.json   one per subscription; its mtime is when it expires
//	pending/<topic key>.json                                   a feed whose subscribers are being notified, with the progress

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const HUB_PATH = "/pups/websub"
const WEBSUB_DEFAULT_MAX = 1000

// WEBSUB_MAX is the highest limit the owner can set.
const WEBSUB_MAX = 10000

// WEBSUB_MAX_PER_HOST are the subscriptions per callback host and feed.
const WEBSUB_MAX_PER_HOST = 5

// Leases, in seconds: what a subscriber asks for, within these bounds; without, the longest.
const WEBSUB_MIN_LEASE = 3600
const WEBSUB_MAX_LEASE = 10 * 24 * 3600

// WEBSUB_MAX_SECRET: WebSub's `hub.secret` must be less than 200 bytes.
const WEBSUB_MAX_SECRET = 199
const WEBSUB_MAX_TRUSTED = 100

// WEBSUB_PING_TIMEOUT is in seconds.
const WEBSUB_PING_TIMEOUT = 5

// WEBSUB_CONCURRENCY are the pings sent at the same time; WEBSUB_BATCH those read from disk at a time.
const WEBSUB_CONCURRENCY = 10
const WEBSUB_BATCH = 50

// TRUSTED_READERS are cloud feed readers whose callbacks are always accepted, as domains (subdomains included). The
// owner can change the list; the log names the callback host of every subscription.
var TRUSTED_READERS = []string{"downread.com", "feedly.com", "inoreader.com", "feedbin.com", "newsblur.com", "theoldreader.com", "bazqux.com"}

// DOMAIN_RE is pups-php's pattern without its look-ahead for the length (1 to 253 characters), which isDomain()
// checks.
var DOMAIN_RE = regexp.MustCompile(`^([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,62}$`)

// isDomain: a domain the owner can trust, such as feedly.com.
func isDomain(d string) bool {
	return len(d) >= 1 && len(d) <= 253 && DOMAIN_RE.MatchString(d)
}

func websubDir(c *Config) string {
	return c.DataDir + "/websub"
}

func hubUrl(c *Config) string {
	return c.Base + HUB_PATH
}

// hubLinks is the Link header of a topic: the hub and the topic itself (WebSub "Discovery").
func hubLinks(c *Config, topic string) string {
	return "<" + hubUrl(c) + `>; rel="hub", <` + topic + `>; rel="self"`
}

// websubSettings are the settings, once read per request (ctx.Websub). What is missing or invalid takes its default.
func websubSettings(ctx *Ctx) *WebsubSettings {
	if ctx.Websub != nil {
		return ctx.Websub
	}
	v, _ := jsonDecodeString(readFileOr(websubDir(ctx.Config)+"/settings.json", "{}"))
	s := asObj(v)
	out := &WebsubSettings{Enabled: s["enabled"] != false, MaxSubscribers: WEBSUB_DEFAULT_MAX, TrustedDomains: append([]string{}, TRUSTED_READERS...)}
	if max, ok := asInt(s["maxSubscribers"]); ok && max >= 0 && max <= WEBSUB_MAX {
		out.MaxSubscribers = max
	}
	if list, ok := s["trustedDomains"].([]any); ok {
		out.TrustedDomains = []string{}
		for _, d := range list {
			if d, ok := d.(string); ok && isDomain(d) {
				out.TrustedDomains = append(out.TrustedDomains, d)
			}
		}
	}
	ctx.Websub = out
	return out
}

func websubOn(ctx *Ctx) bool {
	return websubSettings(ctx).Enabled
}

var (
	websubMaxRe   = regexp.MustCompile(`^\d{1,5}$`)
	domainSplitRe = regexp.MustCompile(`[\s,]+`)
	wildcardRe    = regexp.MustCompile(`^\*?\.`)
	globMetaRe    = regexp.MustCompile(`[*?\[\\]`)
)

// saveWebsubSettings saves the settings of the feeds page (`websub_enabled`, `websub_max`, `websub_trusted`: domains,
// one per line or separated by spaces or commas). Turning the hub on or off rewrites the feed files, for their
// `hubs`. Returns an error message, or "".
func saveWebsubSettings(ctx *Ctx, form Params) string {
	max := strings.TrimSpace(fieldValue(form, "websub_max", 10))
	var n int64
	if websubMaxRe.MatchString(max) {
		fmt.Sscan(max, &n)
	}
	if !websubMaxRe.MatchString(max) || n > WEBSUB_MAX {
		return "The number of subscribers must be a whole number from 0 to 10,000."
	}
	domains := []string{}
	for _, d := range domainSplitRe.Split(strings.ToLower(strOrDefault(textField(form, "websub_trusted", 20000), "")), -1) {
		d = strings.TrimRight(wildcardRe.ReplaceAllString(d, ""), ".")
		if d == "" {
			continue
		}
		if !isDomain(d) {
			r := []rune(d)
			return "“" + string(r[:min(len(r), 100)]) + "” is not a domain, such as feedly.com."
		}
		if !contains(domains, d) {
			domains = append(domains, d)
		}
	}
	if len(domains) > WEBSUB_MAX_TRUSTED {
		return fmt.Sprintf("At most %d trusted domains, please.", WEBSUB_MAX_TRUSTED)
	}
	was := websubOn(ctx)
	s := &WebsubSettings{Enabled: has(form, "websub_enabled"), MaxSubscribers: n, TrustedDomains: domains}
	dir := websubDir(ctx.Config)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		runtimeError("Cannot create %s", dir)
	}
	writeAtomic(dir+"/settings.json", jsonEncode(s), 0o644)
	ctx.Websub = s
	Log.Event("websub.settings", "enabled", s.Enabled, "maxSubscribers", s.MaxSubscribers, "trusted", len(domains))
	if was != s.Enabled {
		rewriteFeedFiles(ctx)
	}
	return ""
}

// isTrustedHost: whether a callback host is one of the trusted domains or below one.
func isTrustedHost(host string, domains []string) bool {
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// keptFeedPaths are the storage paths of the kept feed files: declared feed files, and `<name>.json` in declared
// feed directories.
func keptFeedPaths(ctx *Ctx) []string {
	out := []string{}
	for _, e := range ctx.Config.WellKnown {
		if !contains(e.Rels, FEED_REL) {
			continue
		}
		candidates := []string{e.Path}
		if strings.HasSuffix(e.Path, "/") {
			candidates = nil
			matches, _ := filepath.Glob(websubGlobEscape(strings.TrimRight(ctx.Files.Abs(e.Path), "/")) + "/*.json")
			for _, f := range matches {
				candidates = append(candidates, e.Path+filepath.Base(f))
			}
		}
		for _, p := range candidates {
			if !contains(out, p) && isFeedPath(p, ctx.Config) && isKeptFile(ctx, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// websubGlobEscape escapes the pattern characters of a file name for filepath.Glob.
func websubGlobEscape(s string) string {
	return globMetaRe.ReplaceAllString(s, `\$0`)
}

// websubGlob is filepath.Glob() of dir (escaped) + "/" + pattern, sorted; none on errors.
func websubGlob(dir, pattern string) []string {
	matches, _ := filepath.Glob(websubGlobEscape(dir) + "/" + pattern)
	sort.Strings(matches)
	return matches
}

// rewriteFeedFiles writes the kept feed files again without changing their items, so that their `hubs` follow the
// setting.
func rewriteFeedFiles(ctx *Ctx) {
	for _, path := range keptFeedPaths(ctx) {
		ctx.Files.Locked(func() {
			if stored := parseJsonFeed(ctx.Files.Read(path)); isKept(stored) {
				NewKeptFeed(ctx, path, stored).Commit()
			}
		})
	}
}

// --- Subscriptions -------------------------------------------------------------------------------

// Subscription is a stored subscription, data/websub/subscriptions/<topic key>/<host key>-<callback key>.json.
type Subscription struct {
	Topic     string  `json:"topic"`
	Callback  string  `json:"callback"`
	Host      string  `json:"host"`
	Secret    *string `json:"secret,omitempty"`
	ExpiresAt int64   `json:"expiresAt"`
	CreatedAt int64   `json:"createdAt"`
}

// WebsubIntent is a checked subscription request: Secret is nil for none.
type WebsubIntent struct {
	Mode     string
	Topic    string
	Callback string
	Host     string
	Lease    int64
	Secret   *string
}

// PendingJob is a feed whose subscribers are being notified, data/websub/pending/<topic key>.json.
type PendingJob struct {
	Topic     string `json:"topic"`
	ChangedAt int64  `json:"changedAt"`
	Cursor    string `json:"cursor"`
}

func topicDir(ctx *Ctx, topic string) string {
	return websubDir(ctx.Config) + "/subscriptions/" + refId("topic", topic)
}

func subscriptionFile(ctx *Ctx, topic, host, callback string) string {
	return topicDir(ctx, topic) + "/" + refId("host", host) + "-" + refId("callback", callback) + ".json"
}

// readSubscription is a subscription that hasn't expired, or nil.
func readSubscription(ctx *Ctx, file string) *Subscription {
	text := readFile(file)
	if text == nil {
		return nil
	}
	v, _ := jsonDecodeString(*text)
	var s Subscription
	if _, ok := asObj(v)["callback"].(string); !ok || !jsonUnmarshal([]byte(*text), &s) || s.ExpiresAt <= ctx.Now() {
		return nil
	}
	return &s
}

// countSubscriptions are the subscriptions that haven't expired, by glob: a subscription file's mtime is when it
// expires.
func countSubscriptions(ctx *Ctx, dir, pattern string) int {
	now := ctx.Now() / 1000
	n := 0
	for _, f := range websubGlob(dir, pattern) {
		if st, err := os.Stat(f); err == nil && st.ModTime().Unix() > now {
			n++
		}
	}
	return n
}

// checkRoom panics 403 if a new subscription would exceed a limit. Renewals always pass.
func checkRoom(ctx *Ctx, i WebsubIntent) {
	if readSubscription(ctx, subscriptionFile(ctx, i.Topic, i.Host, i.Callback)) != nil {
		return
	}
	if countSubscriptions(ctx, topicDir(ctx, i.Topic), refId("host", i.Host)+"-*.json") >= WEBSUB_MAX_PER_HOST {
		fail(403, "too_many_subscriptions", fmt.Sprintf("%s has %d subscriptions to this feed already", i.Host, WEBSUB_MAX_PER_HOST))
	}
	s := websubSettings(ctx)
	if !isTrustedHost(i.Host, s.TrustedDomains) && int64(countSubscriptions(ctx, websubDir(ctx.Config)+"/subscriptions", "*/*.json")) >= s.MaxSubscribers {
		fail(403, "subscriber_limit", "This hub takes no more subscribers. Poll the feed instead.")
	}
}

var (
	callbackBadRe    = regexp.MustCompile(`[\s#\x00-\x1f\x7f]`)
	callbackSchemeRe = regexp.MustCompile(`(?i)^https?://`)
)

// callbackHost is the host of a callback URL, if the hub may call it: http(s), no credentials, no fragment, not the
// owner's host. "" if not.
func callbackHost(callback string, c *Config) string {
	if len(callback) > LimitURL || callbackBadRe.MatchString(callback) || !callbackSchemeRe.MatchString(callback) || hasUnsafeChars(callback) {
		return ""
	}
	u, err := url.Parse(callback)
	if err != nil || u.User != nil {
		return ""
	}
	host := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
	if host == "" || host == strings.ToLower(c.RpId) {
		return ""
	}
	return host
}

// websubTopic is a topic as the hub knows it, the feed file's public URL, if url names a kept feed file of this
// server; else "".
func websubTopic(ctx *Ctx, url string) string {
	path := ownerStoragePath(url, ctx.Config)
	if path == nil || !isFeedPath(*path, ctx.Config) || !isKeptFile(ctx, *path) || restrictedFeed(*path, ctx) != nil {
		return ""
	}
	return publicUrl(*path, ctx.Config)
}

var leaseRe = regexp.MustCompile(`^\d{1,10}$`)

// hubEndpoint is /pups/websub (WebSub "Subscriber Sends Subscription Request"): checks the request, answers 202 and
// verifies the intent after the response. Nil (not there) while the hub is off.
func hubEndpoint(req *Request, ctx *Ctx) *Response {
	if !websubOn(ctx) {
		return nil
	}
	if req.Method != "POST" {
		panic(methodNotAllowed("POST"))
	}
	if !req.IsForm() {
		fail(415, "unsupported_type", "Send the request form-encoded (application/x-www-form-urlencoded)")
	}
	form := req.Form()
	// Each value once, with the character set for its kind (field()): the secret, too, is a single line of safe
	// characters.
	one := func(k string) *string {
		max := LimitShort
		switch k {
		case "hub.callback", "hub.topic":
			max = LimitURL
		case "hub.secret":
			max = WEBSUB_MAX_SECRET
		}
		return field(form, k, max)
	}
	mode := strOrDefault(one("hub.mode"), "")
	if mode != "subscribe" && mode != "unsubscribe" {
		fail(400, "invalid_request", "hub.mode must be subscribe or unsubscribe")
	}
	callback := strOrDefault(one("hub.callback"), "")
	host := callbackHost(callback, ctx.Config)
	if host == "" {
		fail(400, "invalid_request", fmt.Sprintf("hub.callback must be an http or https URL of another host, at most %d characters, without a fragment", LimitURL))
	}
	topicUrl := strOrDefault(one("hub.topic"), "")
	topic := ""
	if len(topicUrl) <= LimitURL {
		topic = websubTopic(ctx, topicUrl)
	}
	if topic == "" {
		fail(400, "invalid_request", "hub.topic must be the URL of a feed file of this server, not an archive or a comment feed")
	}
	lease := one("hub.lease_seconds")
	if lease != nil && !leaseRe.MatchString(*lease) {
		fail(400, "invalid_request", "hub.lease_seconds must be a number of seconds")
	}
	secret := one("hub.secret")
	if secret != nil && len(*secret) > WEBSUB_MAX_SECRET {
		fail(400, "invalid_request", fmt.Sprintf("hub.secret must be less than %d bytes", WEBSUB_MAX_SECRET+1))
	}
	intent := WebsubIntent{Mode: mode, Topic: topic, Callback: callback, Host: host, Lease: WEBSUB_MAX_LEASE}
	if lease != nil {
		var l int64
		fmt.Sscan(*lease, &l)
		intent.Lease = min(WEBSUB_MAX_LEASE, max(WEBSUB_MIN_LEASE, l))
	}
	if mode == "subscribe" && secret != nil && *secret != "" {
		intent.Secret = secret
	}
	if mode == "subscribe" {
		checkRoom(ctx, intent)
	}
	ctx.AfterResponse = append(ctx.AfterResponse, func() { verifyIntent(ctx, intent) })
	return newResponse(202, H{"Content-Type": "text/plain; charset=utf-8"}, "The request will be verified at the callback.\n")
}

// verifyIntent verifies an intent (WebSub "Hub Verifies Intent of the Subscriber"): the callback must echo the
// challenge. Then the subscription is stored, renewed or removed; a new one only if there is still room. Returns
// whether it worked.
func verifyIntent(ctx *Ctx, i WebsubIntent) bool {
	challenge := randomToken(24)
	pairs := []string{"hub.mode", i.Mode, "hub.topic", i.Topic, "hub.challenge", challenge}
	if i.Mode == "subscribe" {
		pairs = append(pairs, "hub.lease_seconds", fmt.Sprint(i.Lease))
	}
	sep := "?"
	if strings.Contains(i.Callback, "?") {
		sep = "&"
	}
	log := []any{"topic", i.Topic, "callbackHost", i.Host}
	reason := ""
	func() {
		defer func() {
			if r := recover(); r != nil {
				reason = errorOf(r).Error()
			}
		}()
		r, tooLarge := callHttp(ctx, i.Callback+sep+buildQuery(pairs...))
		ok := r.Status >= 200 && r.Status < 300
		body := r.Body
		if tooLarge {
			body = ""
		}
		if !ok {
			reason = fmt.Sprintf("HTTP %d", r.Status)
		} else if strings.Trim(body, " \t\n\r\x00\x0b") != challenge {
			reason = "wrong challenge"
		}
	}()
	if reason != "" {
		Log.Event("websub.unverified", append(log, "mode", i.Mode, "reason", reason)...)
		return false
	}
	file := subscriptionFile(ctx, i.Topic, i.Host, i.Callback)
	if i.Mode == "unsubscribe" {
		os.Remove(file)
		Log.Event("websub.unsubscribed", log...)
		return true
	}
	if e := try[*HttpError](func() { checkRoom(ctx, i) }); e != nil {
		Log.Event("websub.refused", append(log, "reason", e.Code)...)
		return false
	}
	old := readSubscription(ctx, file)
	now := ctx.Now()
	expires := now + i.Lease*1000
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		runtimeError("Cannot create %s", filepath.Dir(file))
	}
	s := Subscription{Topic: i.Topic, Callback: i.Callback, Host: i.Host, Secret: i.Secret, ExpiresAt: expires, CreatedAt: now}
	if old != nil {
		s.CreatedAt = old.CreatedAt
	}
	writeAtomic(file, jsonEncode(s), 0o600)
	t := time.Unix(expires/1000, 0)
	os.Chtimes(file, t, t)
	event := "websub.subscribed"
	if old != nil {
		event = "websub.renewed"
	}
	Log.Event(event, append(log, "lease", i.Lease, "trusted", isTrustedHost(i.Host, websubSettings(ctx).TrustedDomains))...)
	return true
}

// SubscriptionStats are the subscriptions that haven't expired: their number, how many of them are on trusted
// domains, and their number by feed (Topics: public URL => count), for the feeds page.
type SubscriptionStats struct {
	Total, Trusted int
	Topics         map[string]int
}

// subscriptionStats counts the subscriptions that haven't expired, for the feeds page.
func subscriptionStats(ctx *Ctx) SubscriptionStats {
	out := SubscriptionStats{Topics: map[string]int{}}
	domains := websubSettings(ctx).TrustedDomains
	for _, f := range websubGlob(websubDir(ctx.Config)+"/subscriptions", "*/*.json") {
		if s := readSubscription(ctx, f); s != nil {
			out.Total++
			if isTrustedHost(s.Host, domains) {
				out.Trusted++
			}
			if s.Topic != "" {
				out.Topics[s.Topic]++
			}
		}
	}
	return out
}

// --- Distribution --------------------------------------------------------------------------------

// websubChanged: after an app changed a kept feed, its subscribers are notified after the response (and the next
// requests).
func websubChanged(ctx *Ctx, path string) {
	// A restricted feed is no topic (Restricted Feeds).
	if !websubOn(ctx) || restrictedFeed(path, ctx) != nil {
		return
	}
	topic := publicUrl(path, ctx.Config)
	dir := websubDir(ctx.Config) + "/pending"
	if len(websubGlob(topicDir(ctx, topic), "*.json")) == 0 {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		runtimeError("Cannot create %s", dir)
	}
	writeAtomic(dir+"/"+refId("topic", topic)+".json", jsonEncode(PendingJob{Topic: topic, ChangedAt: ctx.Now()}), 0o644)
}

// websubPending: whether subscribers wait for a ping.
func websubPending(ctx *Ctx) bool {
	return len(websubGlob(websubDir(ctx.Config)+"/pending", "*.json")) > 0 && websubOn(ctx)
}

// websubWorkers are the locks of websubWork(), by data directory: pups-php's flock on worker.lock.
var websubWorkers sync.Map

// websubWork notifies the subscribers of the changed feeds, within a time budget (seconds), in the order of their
// files; the progress is kept, so that the next request continues. A feed that changes again starts over. Only one
// worker runs at a time. Returns the number of pings sent.
func websubWork(ctx *Ctx, budget float64) int {
	dir := websubDir(ctx.Config)
	lock, _ := websubWorkers.LoadOrStore(dir, &sync.Mutex{})
	if !lock.(*sync.Mutex).TryLock() {
		return 0
	}
	defer lock.(*sync.Mutex).Unlock()
	start := time.Now()
	elapsed := func() float64 { return time.Since(start).Seconds() }
	sent := 0
	readJob := func(file string) obj {
		v, _ := jsonDecodeString(readFileOr(file, "null"))
		return asObj(v)
	}
	// At least one batch per run, also without time left.
	for _, pendingFile := range websubGlob(dir+"/pending", "*.json") {
		if sent != 0 && elapsed() >= budget {
			break
		}
		for first := true; first || elapsed() < budget; first = false {
			job := readJob(pendingFile)
			topic, ok := job["topic"].(string)
			if !ok {
				os.Remove(pendingFile)
				break
			}
			cursor, _ := job["cursor"].(string)
			var files []string
			for _, f := range websubGlob(topicDir(ctx, topic), "*.json") {
				if filepath.Base(f) > cursor && len(files) < WEBSUB_BATCH {
					files = append(files, f)
				}
			}
			var subFiles []string
			var subs []*Subscription
			for _, f := range files {
				if s := readSubscription(ctx, f); s != nil {
					subFiles, subs = append(subFiles, f), append(subs, s)
				} else {
					os.Remove(f)
				}
			}
			var statuses []int
			if len(subs) > 0 {
				requests := make([]PingRequest, len(subs))
				for n, s := range subs {
					headers := H{"Link": hubLinks(ctx.Config, topic)}
					if s.Secret != nil {
						m := hmac.New(sha256.New, []byte(*s.Secret))
						headers["X-Hub-Signature"] = "sha256=" + hex.EncodeToString(m.Sum(nil))
					}
					requests[n] = PingRequest{URL: s.Callback, Headers: headers}
				}
				statuses = ctx.Ping(requests)
			}
			for n, f := range subFiles {
				status := 0
				if n < len(statuses) {
					status = statuses[n]
				}
				if status == 410 {
					os.Remove(f)
					Log.Event("websub.gone", "topic", topic, "callbackHost", subs[n].Host)
				} else if status < 200 || status >= 300 {
					Log.Event("websub.failed", "topic", topic, "callbackHost", subs[n].Host, "status", status)
				}
			}
			sent += len(subs)
			// Another change meanwhile: that job starts over and stays.
			if jsonEncode(readJob(pendingFile)["changedAt"]) != jsonEncode(job["changedAt"]) {
				continue
			}
			if len(files) == 0 {
				os.Remove(pendingFile)
				Log.Event("websub.notified", "topic", topic)
				break
			}
			job["cursor"] = filepath.Base(files[len(files)-1])
			writeAtomic(pendingFile, jsonEncode(job), 0o644)
		}
	}
	return sent
}

// websubPinger is the default pings: POSTs with an empty body, public addresses only (unless the configuration
// allows private ones), no redirects, WEBSUB_CONCURRENCY at a time, like pups-php's curl_multi. Returns their
// statuses (0 for errors).
func websubPinger(c *Config) func(requests []PingRequest) []int {
	client := outgoingClient(c, WEBSUB_PING_TIMEOUT*time.Second, 3*time.Second)
	return func(requests []PingRequest) []int {
		out := make([]int, len(requests))
		slots := make(chan struct{}, WEBSUB_CONCURRENCY)
		var wg sync.WaitGroup
		for n, r := range requests {
			wg.Add(1)
			slots <- struct{}{}
			go func(n int, r PingRequest) {
				defer func() {
					recover()
					<-slots
					wg.Done()
				}()
				out[n] = websubPing(client, r)
			}(n, r)
		}
		wg.Wait()
		return out
	}
}

// websubPing sends one ping and returns its status, 0 for errors.
func websubPing(client *http.Client, r PingRequest) int {
	req, err := http.NewRequest("POST", r.URL, http.NoBody)
	if err != nil {
		return 0
	}
	req.Header.Set("User-Agent", "pups-go/"+VERSION)
	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}
	req.ContentLength = 0
	req.Header.Set("Content-Length", "0")
	res, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 1024))
	return res.StatusCode
}
