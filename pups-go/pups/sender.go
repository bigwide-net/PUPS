package pups

// Sending mentions (Mentions "Sending") for the comments that the server publishes: a reply mention to the author of
// the item a comment answers, unless that item opted out with Feed Submissions `notifyReplies: false`, and a mention by
// name to every handle in the comment. They wait in the receiver's queue (mentions.go) as jobs of the kind `send`,
// whose files start with `out.`, and are sent when it is worked through; a delivery that fails for a reason that may
// pass is tried again later.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// MAX_MENTION_ACCOUNTS: at most this many accounts are notified per comment (Mentions "Both").
const MAX_MENTION_ACCOUNTS = 20

// MAX_SENDS: at most this many mentions wait to be sent.
const MAX_SENDS = 200

// SEND_PREFIX: the file names of send jobs start with this; those of incoming webmentions with a base64url hash,
// which has no dot.
const SEND_PREFIX = "out."

// DISCOVERY_KEEP_MS is how long a domain's mention endpoint, or that it has none, is remembered (Mentions "Discovery").
const DISCOVERY_KEEP_MS = 3600_000

// RETRY_MS are the waits before the retries of a delivery that failed with a network error, a 5xx or a 429: about a
// day (Mentions "When").
var RETRY_MS = []int64{120_000, 900_000, 3600_000, 14_400_000, 43_200_000}

const SEND_TIMEOUT = 10

// MENTION_MAX_ANSWER_BYTES: the answers of mention endpoints are read up to this size.
const MENTION_MAX_ANSWER_BYTES = 16_384

// mentionHttp is the default POST of a mention: public addresses only (unless allow_private_clients), no redirects,
// 10 s, answers up to 16 KB (a larger body is ""). Panics with a RuntimeError on network errors.
func mentionHttp(c *Config) func(url string, headers H, body string) HTTPResult {
	return func(url string, headers H, body string) HTTPResult {
		return postResult(httpRequest("POST", url, headers, body, HttpRequestOpts{PublicOnly: !c.AllowPrivateClients, ExtraCa: c.ExtraCa,
			MaxBytes: MENTION_MAX_ANSWER_BYTES, Timeout: SEND_TIMEOUT}))
	}
}

// postResult is httpRequest()'s answer as an HTTPResult: a body over the limit is "".
func postResult(r HttpRequestResult) HTTPResult {
	return HTTPResult{Status: r.Status, Headers: r.Headers, Body: rcvStr(r.Body)}
}

// NotifiedAccount is an account that a comment notifies: its host, and the target of the mention.
type NotifiedAccount struct {
	Host   string
	Target string
}

// notified are whom a published comment notifies, in order (Mentions "Who is mentioned"): the author of the item it
// answers, with that item as the target, unless the item opted out; and the handles in its title and text, with the
// domain's root. Never the comment's own author nor the owner, every host once, at most 20. answered may be nil.
func notified(ctx *Ctx, comment obj, answered obj) []NotifiedAccount {
	skip := []string{ownerHost(ctx.Config), accountHost(str(rcvDig(comment, "_source", "accounts", "socialspec")))}
	out := []NotifiedAccount{}
	has := func(host string) bool {
		for _, n := range out {
			if n.Host == host {
				return true
			}
		}
		return false
	}
	inReplyTo := replyRef(rcvDig(comment, "_source", "inReplyTo"))
	author := accountHost(str(rcvDig(answered, "_source", "accounts", "socialspec")))
	if _, id := splitRef(inReplyTo); id != nil && author != "" && !contains(skip, author) && rcvDig(answered, "_commenting", "notifyReplies") != false {
		out = append(out, NotifiedAccount{author, inReplyTo})
	}
	text := handleText(FeedItem{Title: str(comment["title"]), HTML: str(comment["content_html"]), Text: str(comment["content_text"])})
	for _, host := range handles(text) {
		if host != "" && !contains(skip, host) && !has(host) {
			out = append(out, NotifiedAccount{host, "https://" + host + "/"})
		}
	}
	return out[:min(len(out), MAX_MENTION_ACCOUNTS)]
}

// MentionChange is a comment that was published, changed or deleted (queueMentions()): its address, the versions
// before and after (nil if there is none), and the item it answers (nil if unknown).
type MentionChange struct {
	Address  string
	Before   obj
	After    obj
	Answered obj
}

// sendJob is a queued mention as stored, in pups-php's format.
type sendJob struct {
	Kind       string `json:"kind"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	Host       string `json:"host"`
	ReceivedAt int64  `json:"receivedAt"`
	Attempts   int    `json:"attempts"`
}

// queueMentions queues the mentions of comments that were published, changed or deleted: to every account that the
// version before or after notifies, so that the receivers add, update or remove them (Mentions "Edits and deletes").
func queueMentions(ctx *Ctx, changes []MentionChange) {
	dir := mentionsDir(ctx.Config) + "/queue"
	for _, ch := range changes {
		// Those mentioned couldn't read a comment in a restricted feed, and would learn who writes there (Restricted
		// Feeds).
		if restrictedUrl(ch.Address, ctx) != nil {
			continue
		}
		all := []NotifiedAccount{}
		for _, v := range []obj{ch.Before, ch.After} {
			if v == nil {
				continue
			}
			for _, n := range notified(ctx, v, ch.Answered) {
				if !contains(all, n) {
					all = append(all, n)
				}
			}
		}
		for _, n := range all {
			if !isDir(dir) && os.MkdirAll(dir, 0o755) != nil && !isDir(dir) {
				runtimeError("Cannot create %s", dir)
			}
			file := dir + "/" + SEND_PREFIX + refId("send", ch.Address, n.Target) + ".json"
			if waiting, _ := filepath.Glob(dir + "/" + SEND_PREFIX + "*.json"); !isFile(file) && len(waiting) >= MAX_SENDS {
				Log.Event("send.dropped", "source", ch.Address, "target", n.Target, "reason", "too many mentions waiting")
				continue
			}
			writeAtomic(file, jsonEncode(sendJob{"send", ch.Address, n.Target, n.Host, ctx.Now(), 0}), 0o644)
			ctx.WorkPending = true
		}
	}
}

var httpsHostRe = regexp.MustCompile(`(?i)^https://[^/?#]+`)

// mentionEndpointOf is a domain's mention endpoint (Mentions "Discovery"), or "": the first link with the relation in
// its host-meta.json, fetched over HTTPS and from the domain itself. Remembered for an hour, as is a domain without
// one, with the status pages.
func mentionEndpointOf(ctx *Ctx, host string) string {
	key := "d-" + refId(host)
	if known := readStatus(ctx, key); known != nil {
		return str(known["endpoint"])
	}
	endpoint := ""
	try[*FetchError](func() {
		doc := fetchDoc(ctx, "https://"+host+"/.well-known/host-meta.json")
		if !strings.HasPrefix(doc.URL, "https://") || urlHost(doc.URL) != host {
			return
		}
		v, _ := jsonDecodeString(doc.Body)
		for _, l := range asList(asObj(v)["links"]) {
			if link := asObj(l); link != nil && link["rel"] == MENTION_REL {
				if href, ok := link["href"].(string); ok && isCleanUrlString(href, 2048) && httpsHostRe.MatchString(href) && !isOwnEndpoint(href, ctx.Config) {
					endpoint = href
				}
				break
			}
		}
	})
	status := obj{"status": "discovered"}
	if endpoint != "" {
		status["endpoint"] = endpoint
	}
	writeStatus(ctx, key, status, DISCOVERY_KEEP_MS)
	return endpoint
}

// processSend sends a queued mention (Mentions "Request"). Returns whether to try again later: after a network error,
// a 5xx or a 429.
func processSend(ctx *Ctx, job *QueueEntry) bool {
	source, target, host := job.Source, job.Target, job.Host
	log := func(result string, extra ...any) {
		Log.Event("send."+result, append([]any{"source", source, "target", target, "host", host}, extra...)...)
	}
	endpoint := mentionEndpointOf(ctx, host)
	if endpoint == "" {
		log("no-endpoint")
		return false
	}
	status := 0
	var errMsg *string
	func() {
		defer func() {
			if r := recover(); r != nil {
				m := errorOf(r).Error()
				errMsg = &m
			}
		}()
		status = ctx.Send(endpoint, H{"Content-Type": "application/x-www-form-urlencoded"}, buildQuery("source", source, "target", target)).Status
	}()
	if status >= 200 && status < 300 {
		log("sent", "status", status)
		return false
	}
	again := status == 0 || status == 429 || status >= 500
	result := "rejected"
	if again {
		result = "failed"
	}
	log(result, "status", status, "error", errMsg)
	return again
}
