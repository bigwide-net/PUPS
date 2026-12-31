package pups

// The built-in receiver: mentions of the owner (Mentions) at /pups/mention, linked from host-meta.json, and comments
// on the owner's posts (Feed Submissions) at /pups/comments, named in the feeds' `_submissions` by the client. Both go
// into the inbox (PUPS Inbox). Comments on a feed with `republish: "full"` or `"summary"` wait there for the owner's
// approval, and are then published in the post's comment feed (comments.go), in full or as an abstract; with
// `republish: "no"` (or a value this server doesn't know), the owner only reads them.
//
// Kept feeds may also take reactions (Reactions, reactions.go), submitted like comments: a submission of one emoji that
// the feed lists sets its author's reaction, an empty one removes it. Reactions never go into the inbox; this server
// counts them in the items' `_reactions`.
//
// Mentions whose source links to a post of the owner with `data-feed-href` are shares, quotes or links (Sharing and
// Linking, shares.go): they go into the inbox, and this server counts them in the post's `_shares`.
//
// The endpoints do the cheap checks and queue the rest in data/mentions/queue/. The queue is worked through after
// the response has been sent (see processQueue()), because every check fetches documents from other servers. The
// same queue holds the mentions that the server sends for the comments it publishes (sender.go).

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const MENTION_REL = "https://bigwide.net/ns/mention"

// MAX_QUEUE: at most this many webmentions wait, and at most MAX_QUEUE_PER_HOST from one source host.
const MAX_QUEUE = 100
const MAX_QUEUE_PER_HOST = 5

// MAX_ATTEMPTS: a job that fails this often (e.g. because it crashed the worker) is dropped.
const MAX_ATTEMPTS = 3

// STATUS_KEEP_MS: comment status pages are kept this long (Feed Submissions: at least an hour); PENDING_KEEP_MS those
// of comments waiting for approval.
const STATUS_KEEP_MS int64 = 24 * 3600_000
const PENDING_KEEP_MS int64 = 30 * 24 * 3600_000

// DATE_SLACK_MS: a comment keeps its own date if it is at most this far from the time of submission (Feed Submissions).
const DATE_SLACK_MS int64 = 30 * 60_000

const MAX_TITLE_CHARS = 300

// MAX_COMMENT_CHARS is the longest comment a feed's policy can allow.
const MAX_COMMENT_CHARS = 20000

// QUEUE_BUDGET_SECONDS and QUEUE_MAX_JOBS limit one run of processQueue() (pups-php's default arguments).
const QUEUE_BUDGET_SECONDS = 20.0
const QUEUE_MAX_JOBS = 20

// TimedRule is Feed Submissions' allowEdit or allowDelete: always, never (the zero value), or for a number of minutes
// after publication.
type TimedRule struct {
	Always  bool
	Minutes int64
}

// Any is whether the rule allows changes at all.
func (r TimedRule) Any() bool { return r.Always || r.Minutes > 0 }

// Allows is whether the rule allows a change that was received at (ms) to a published item, or to one that isn't
// published yet (nil).
func (r TimedRule) Allows(published obj, at int64) bool {
	if r.Always || published == nil {
		return r.Any()
	}
	date, err := time.Parse(time.RFC3339, str(published["date_published"]))
	return r.Minutes > 0 && err == nil && float64(at-date.UnixMilli()) <= float64(r.Minutes)*60_000
}

// Policy is a comments policy (Feed Submissions "Policies") with the features of Comment HTML.
type Policy struct {
	Title             string `json:"title"`
	MinLength         int    `json:"minLength"`
	MaxLength         int    `json:"maxLength"`
	RequireSocialSpec bool   `json:"requireSocialSpec"`
	AllowEdit         TimedRule
	AllowDelete       TimedRule
	CommentLimit      int `json:"commentLimit"`
	MaxDepth          int `json:"maxDepth"`
	// The features of Comment HTML: a missing one is off.
	AllowStyle     bool `json:"allowStyle"`
	AllowLinks     bool `json:"allowLinks"`
	AllowCode      bool `json:"allowCode"`
	AllowQuote     bool `json:"allowQuote"`
	AllowImages    bool `json:"allowImages"`
	AllowTables    bool `json:"allowTables"`
	AllowLists     bool `json:"allowLists"`
	AllowHeadlines bool `json:"allowHeadlines"`
	UrlAutoLinking bool `json:"urlAutoLinking"`
}

// POLICY_DEFAULTS are the policy defaults of Feed Submissions "Policies".
var POLICY_DEFAULTS = Policy{Title: "none", MinLength: 2, MaxLength: 2000, CommentLimit: int(COMMENT_POLICY_LIMIT), MaxDepth: int(MAX_DEPTH_DEFAULT)}

// feature is the rule of a Comment HTML feature by its name (COMMENT_FEATURES, urlAutoLinking).
func (p Policy) feature(name string) bool {
	switch name {
	case "allowStyle":
		return p.AllowStyle
	case "allowLinks":
		return p.AllowLinks
	case "allowCode":
		return p.AllowCode
	case "allowQuote":
		return p.AllowQuote
	case "allowImages":
		return p.AllowImages
	case "allowTables":
		return p.AllowTables
	case "allowLists":
		return p.AllowLists
	case "allowHeadlines":
		return p.AllowHeadlines
	case "urlAutoLinking":
		return p.UrlAutoLinking
	}
	return false
}

// QueueEntry is a job of the queue, stored in data/mentions/queue/: a mention or comment to check, or (kind `send`,
// sender.go) a mention to send to Host. Key is the `source_key` of an encrypted comment (Encrypted Submissions), which
// is never logged.
type QueueEntry struct {
	Kind       string `json:"kind"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	ID         string `json:"id,omitempty"`
	Key        string `json:"key,omitempty"`
	Host       string `json:"host,omitempty"`
	ReceivedAt int64  `json:"receivedAt"`
	Attempts   int    `json:"attempts"`
	Tries      int    `json:"tries,omitempty"`
	Due        int64  `json:"due,omitempty"`
}

func mentionUrl(c *Config) string {
	return c.Base + "/pups/mention"
}

func commentUrl(c *Config) string {
	return c.Base + "/pups/comments"
}

func mentionsDir(c *Config) string {
	return c.DataDir + "/mentions"
}

// ownerHost is the owner's host as handles name it.
func ownerHost(c *Config) string {
	return strings.ToLower(c.RpId)
}

// isOwnerUrl: whether a URL is the owner's: on the owner's host, or served by this server for the owner.
func isOwnerUrl(ctx *Ctx, url string) bool {
	return urlHost(url) == ownerHost(ctx.Config) || ownerStoragePath(url, ctx.Config) != nil
}

// refId is a short, stable id for inbox items and jobs.
func refId(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return b64url(h[:])[:16]
}

var refIdRe = regexp.MustCompile(`^[a-z]-[A-Za-z0-9_-]{16}$`)

// isRefId: whether a value is an id made with refId(), behind a one-letter kind: `s-` status, `m-`/`r-` inbox
// items, `d-` domains.
// derefStr is the string a pointer points to, or "" for nil.
func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func isRefId(id any) bool {
	s, ok := id.(string)
	return ok && refIdRe.MatchString(s)
}

var httpUrlStartRe = regexp.MustCompile(`(?i)^https?://[^/?#]+`)
var httpSchemeRe = regexp.MustCompile(`(?i)^https?://`)

// webmentionParams are the `source` and `target` of a webmention, form-encoded or JSON, and its `source_key` (Encrypted
// Submissions) as it was sent, unchecked, or nil. Panics 400.
func webmentionParams(req *Request) (source, target string, key any) {
	if req.Method != "POST" {
		panic(methodNotAllowed("POST, OPTIONS"))
	}
	var s, t any
	if ct := reqHeader(req, "content-type"); ct != nil && strings.HasPrefix(strings.ToLower(*ct), "application/json") {
		body, ok := req.ReadBody(LimitJSONBytes)
		if !ok {
			fail(413, "too_large", "The request body is too large")
		}
		j, _ := jsonDecode(body)
		s, t, key = asObj(j)["source"], asObj(j)["target"], asObj(j)["source_key"]
	} else {
		form := req.Form()
		if v := field(form, "source", LimitURL); v != nil {
			s = *v
		}
		if v := field(form, "target", LimitURL); v != nil {
			t = *v
		}
		// Sent twice, it is invalid.
		if v := form["source_key"]; len(v) == 1 {
			key = v[0]
		} else if len(v) > 1 {
			key = v
		}
	}
	for _, p := range []struct {
		name string
		v    any
	}{{"source", s}, {"target", t}} {
		if !isCleanUrlString(p.v, LimitURL) || !httpUrlStartRe.MatchString(str(p.v)) {
			fail(400, "invalid_request", p.name+" must be an absolute http(s) URL of at most "+strconv.Itoa(LimitURL)+" characters")
		}
	}
	if s == t {
		fail(400, "invalid_request", "source and target must differ")
	}
	return s.(string), t.(string), key
}

// --- Endpoints -----------------------------------------------------------------------------

// mentionEndpoint is POST /pups/mention (Mentions "Receiving"): checks the request, queues it and answers 202. Nil if
// mentions are off.
func mentionEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	if !c.Mentions {
		return nil
	}
	source, target, _ := webmentionParams(req)
	if !strings.Contains(target, "#") && target != "https://"+ownerHost(c)+"/" && target != c.Me {
		fail(400, "invalid_request", "target must be https://"+ownerHost(c)+"/ or a feed item (feed URL + #id)")
	}
	enqueue(ctx, QueueEntry{Kind: "mention", Source: source, Target: target})
	return jsonResponse(obj{"message": "Accepted. The mention is checked shortly."}, 202)
}

// commentEndpoint is POST /pups/comments (Feed Submissions "Submitting"): comments on posts of the owner's feeds whose
// `_submissions.url` is this endpoint, and replies to the comments published in their comment feeds. Answers 201
// with a status page. Nil if comments are off.
func commentEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	if !c.Comments {
		return nil
	}
	source, target, key := webmentionParams(req)
	if key != nil && !isSourceKey(key) {
		fail(400, "invalid_request", "source_key must be 32 bytes in base64url without padding, 43 characters (Encrypted Submissions)")
	}
	if key != nil && !decryptsFeeds(c) {
		fail(400, "encryption-unsupported", "This server can't decrypt comments")
	}
	post := commentTarget(ctx, target)
	id := "s-" + refId(source)
	var existing obj
	if e := try[*ForeignInbox](func() { existing = findInboxItem(ctx, id) }); e != nil {
		// Reactions don't need the inbox.
		if len(post.Reactions) == 0 {
			panic(e)
		}
		existing = nil
	}
	if existing != nil && !sameRef(str(asObj(existing["_inbox"])["target"]), target) {
		fail(400, "in-reply-to-mismatch", "This source was submitted to another post")
	}
	// A published comment may always be sent again, to change notifyReplies (Feed Submissions "Edits and deletes");
	// processComment() decides. So may a reaction, which can always be changed (Reactions): in a feed with reactions,
	// only processComment() can tell.
	if existing != nil && len(post.Reactions) == 0 && !(post.Policy != nil && (post.Policy.AllowEdit.Any() || post.Policy.AllowDelete.Any())) && !isPublished(ctx, target, id) {
		fail(400, "edit-not-allowed", "This comment was submitted already, and the feed allows neither edits nor deletes")
	}
	if post.Deleted && existing == nil && !isPublished(ctx, target, id) {
		fail(400, "target-gone", "The comment was deleted")
	}
	// The owner's own comments don't go into the inbox, nor do reactions; whether it is one is known only later.
	if e := try[*InboxFull](func() {
		if !isOwnerUrl(ctx, source) && len(post.Reactions) == 0 {
			checkRoomForSubmission(ctx, id, urlHost(source))
		}
	}); e != nil {
		fail(400, "moderation-unavailable", e.Error()+" Try again later.")
	}
	writeStatus(ctx, id, obj{"status": "waiting"})
	enqueue(ctx, QueueEntry{Kind: "comment", Source: source, Target: target, ID: id, Key: str(key)})
	statusUrl := commentUrl(c) + "/status/" + id
	return jsonResponse(obj{"status": "waiting", "guid": id, "statusUrl": statusUrl}, 201, H{"Location": statusUrl})
}

// CommentTargetResult is what commentTarget() finds out about the post's feed: the comments policy (nil if it takes
// none; with reactions, with a minLength of at least 2, Reactions), `republish`, the reactions it takes in its order
// if this server counts them (in a kept feed), and the depth a comment would have, 1 on a post.
type CommentTargetResult struct {
	Policy    *Policy
	Republish string
	Reactions []string
	Depth     int
	// Whether it is the stub of a deleted comment: only the replies it has can still be changed and deleted.
	Deleted bool
}

// isArray is PHP's is_array() for a decoded value: an object or an array.
func isArray(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

// commentTarget: what a comment answers, if it may be commented on or reacted to here: a post, or a comment
// published in a comment feed of a kept feed (a reply). Panics 400 otherwise (Feed Submissions: the cheap checks are
// synchronous).
func commentTarget(ctx *Ctx, target string) CommentTargetResult {
	c := ctx.Config
	url, id := splitRef(target)
	if id == nil {
		fail(400, "invalid_request", "Only comments on posts and comments are accepted: target must be a feed URL + #id")
	}
	p := ownerStoragePath(url, c)
	if p == nil {
		fail(400, "invalid_request", "target is not a feed on this server")
	}
	var s obj
	var exists, open, deleted bool
	var depth int
	if path := *p; keptFileOwner(path, c) != "" && archiveOwner(path, c) == "" {
		// A reply: the feed's rules apply, also to the post that the thread belongs to.
		thread := commentThread(ctx, target)
		if thread == nil {
			fail(400, "target-gone", "The comment isn't published (anymore)")
		}
		s = asObj(thread.Feed.Doc["_submissions"])
		exists, open, depth, deleted = true, allowsComments(thread.Post), thread.Depth, isDeletedComment(thread.Parent)
	} else {
		var found FindItemResult
		if e := try[*FetchError](func() { found = findItem(ctx, target) }); e != nil {
			fail(400, "target-gone", "The target feed can't be read: "+e.Error())
		}
		s = submissionsOf(ctx, found.Feed)
		exists, open, depth = found.Item != nil, found.Item != nil && found.Item.AllowComments, 1
	}
	if str(s["url"]) != commentUrl(c) {
		fail(400, "invalid_request", "This feed doesn't accept comments at this endpoint")
	}
	policies := asObj(s["policies"])
	var pol *Policy
	if v := policies["comments"]; isArray(v) {
		x := policy(asObj(v))
		pol = &x
	}
	// Reactions are counted only where this server writes the items: in a kept feed (Reactions "Reactions on the
	// server").
	var reactions []string
	if exists {
		reactions = reactionList(policies["reactions"])
	}
	if len(reactions) > 0 && commentThread(ctx, target) == nil {
		reactions = nil
	}
	if pol == nil && len(reactions) == 0 {
		fail(400, "comments-disabled", "This feed accepts no comments")
	}
	if !exists {
		fail(400, "target-gone", "The post doesn't exist")
	}
	if !open {
		fail(400, "comments-disabled", "The post is closed for comments")
	}
	// With reactions, which have no depth, processComment() checks it once it knows that the submission is a
	// comment (Reactions "Synchronous checks").
	if pol != nil && len(reactions) == 0 && depth > pol.MaxDepth {
		fail(400, "max-depth", "Replies are nested at most "+strconv.Itoa(pol.MaxDepth)+" levels deep here")
	}
	if pol != nil && len(reactions) > 0 {
		pol.MinLength = max(2, pol.MinLength)
	}
	republish, ok := s["republish"].(string)
	if !ok {
		republish = "no"
	}
	return CommentTargetResult{Policy: pol, Republish: republish, Reactions: reactions, Depth: depth, Deleted: deleted}
}

// submissionsOf: the `_submissions` that apply to a feed of the owner. For a JSON Feed archive, those of its feed file
// at `_archive.updates_url`: archives don't carry their own (PUPS Feeds "Receiving comments", JSON Feed Archives).
func submissionsOf(ctx *Ctx, feed *Feed) obj {
	if feed.Updates == "" {
		return feed.Submissions
	}
	main := resolveUrl(feed.URL, feed.Updates)
	if ownerStoragePath(main, ctx.Config) == nil {
		return nil
	}
	var s obj
	if e := try[*FetchError](func() { s = loadFeed(ctx, main).Submissions }); e != nil {
		fail(400, "target-gone", "The feed of the archive can't be read: "+e.Error())
	}
	return s
}

// policyInt is a JSON integer (PHP's is_int() after json_decode()): not a float, not a string.
func policyInt(v any) (int, bool) {
	switch v.(type) {
	case float32, float64:
		return 0, false
	}
	n, ok := asInt(v)
	return int(n), ok
}

// policy is a comments policy with the defaults of Feed Submissions, and values of the wrong type ignored.
func policy(p obj) Policy {
	out := POLICY_DEFAULTS
	if v, ok := p["title"].(string); ok && contains([]string{"required", "allowed", "none"}, v) {
		out.Title = v
	}
	for k, dst := range map[string]*int{"minLength": &out.MinLength, "maxLength": &out.MaxLength, "commentLimit": &out.CommentLimit, "maxDepth": &out.MaxDepth} {
		if v, ok := policyInt(p[k]); ok {
			*dst = v
		}
	}
	for k, dst := range map[string]*bool{"requireSocialSpec": &out.RequireSocialSpec,
		"allowStyle": &out.AllowStyle, "allowLinks": &out.AllowLinks, "allowCode": &out.AllowCode, "allowQuote": &out.AllowQuote, "allowImages": &out.AllowImages,
		"allowTables": &out.AllowTables, "allowLists": &out.AllowLists, "allowHeadlines": &out.AllowHeadlines, "urlAutoLinking": &out.UrlAutoLinking} {
		if v, ok := p[k].(bool); ok {
			*dst = v
		}
	}
	for k, dst := range map[string]*TimedRule{"allowEdit": &out.AllowEdit, "allowDelete": &out.AllowDelete} {
		if v, ok := p[k].(bool); ok {
			dst.Always = v
		} else if n, ok := policyInt(p[k]); ok && n >= 0 {
			dst.Minutes = int64(n)
		}
	}
	out.MaxDepth = int(maxDepthOf(out.MaxDepth))
	// A comment has at most MAX_COMMENT_CHARS characters, whatever the feed says.
	out.MaxLength = max(1, min(MAX_COMMENT_CHARS, out.MaxLength))
	out.MinLength = max(0, min(out.MaxLength, out.MinLength))
	return out
}

var statusIdRe = regexp.MustCompile(`^s-[A-Za-z0-9_-]{16}$`)

// commentStatusEndpoint is GET /pups/comments/status/<id> (Feed Submissions "Response and status").
func commentStatusEndpoint(req *Request, id string, ctx *Ctx) *Response {
	if !ctx.Config.Comments || !statusIdRe.MatchString(id) {
		return nil
	}
	if req.Method != "GET" && req.Method != "HEAD" {
		panic(methodNotAllowed("GET, HEAD"))
	}
	s := readStatus(ctx, id)
	if s == nil {
		fail(404, "not_found", "No such submission, or its status has expired")
	}
	return jsonResponse(s, 200, H{"Cache-Control": "no-store"})
}

// statusFile is the file of a status page. Panics with an *ArgError for an invalid id.
func statusFile(ctx *Ctx, id string) string {
	if !isRefId(id) {
		argError("Invalid status id")
	}
	return mentionsDir(ctx.Config) + "/status/" + id + ".json"
}

// writeStatus writes a status page, kept for keep milliseconds; without keep as long as Feed Submissions asks, and
// longer while it is pending.
func writeStatus(ctx *Ctx, id string, status obj, keep ...int64) {
	file := statusFile(ctx, id)
	os.MkdirAll(filepath.Dir(file), 0o755)
	k := STATUS_KEEP_MS
	if len(keep) > 0 && keep[0] > 0 {
		k = keep[0]
	} else if status["status"] == "pending" {
		k = PENDING_KEEP_MS
	}
	s := obj{"guid": id, "expiresAt": ctx.Now() + k}
	for key, v := range status {
		s[key] = v
	}
	writeAtomic(file, jsonEncode(s), 0o644)
}

// readStatus is a status page that hasn't expired, or nil.
func readStatus(ctx *Ctx, id string) obj {
	v, _ := jsonDecodeString(readFileOr(statusFile(ctx, id), "null"))
	s := asObj(v)
	if s == nil {
		return nil
	}
	if at, _ := asInt(s["expiresAt"]); at < ctx.Now() {
		return nil
	}
	delete(s, "expiresAt")
	return s
}

// --- Queue ---------------------------------------------------------------------------------

// countGlob is the number of files that match a pattern.
func countGlob(pattern string) int {
	m, _ := filepath.Glob(pattern)
	return len(m)
}

// enqueue queues a job. The file name starts with a hash of the source host, so that the limit per host is a glob;
// the same source and target replace a waiting job instead of adding one, unless their key differs: anybody can send a
// webmention with a wrong one (Encrypted Submissions). Panics 429 if the queue is full.
func enqueue(ctx *Ctx, job QueueEntry) {
	dir := mentionsDir(ctx.Config) + "/queue"
	if err := os.MkdirAll(dir, 0o755); err != nil && !isDir(dir) {
		runtimeError("Cannot create %s", dir)
	}
	hostKey := refId(urlHost(job.Source))
	parts := []string{job.Kind, job.Source, job.Target}
	if job.Key != "" {
		parts = append(parts, job.Key)
	}
	file := dir + "/" + hostKey + "-" + refId(parts...) + ".json"
	if !isFile(file) {
		retry := H{"Retry-After": "60"}
		if countGlob(dir+"/*.json")-countGlob(dir+"/"+SEND_PREFIX+"*.json") >= MAX_QUEUE {
			fail(429, "too_many_requests", "Too many webmentions are waiting. Try again later.", retry)
		}
		if countGlob(dir+"/"+hostKey+"-*.json") >= MAX_QUEUE_PER_HOST {
			fail(429, "too_many_requests", "Too many webmentions from this host are waiting. Try again later.", retry)
		}
	}
	job.ReceivedAt, job.Attempts = ctx.Now(), 0
	writeJob(file, job)
	Log.Event("mention.queued", "kind", job.Kind, "source", job.Source, "target", job.Target)
	ctx.WorkPending = true
}

// writeJob stores a job, readable only by the server if it holds a key.
func writeJob(file string, job QueueEntry) {
	mode := os.FileMode(0o644)
	if job.Key != "" {
		mode = 0o600
	}
	writeAtomic(file, jsonEncode(job), mode)
}

func queueLength(ctx *Ctx) int {
	return countGlob(mentionsDir(ctx.Config) + "/queue/*.json")
}

// workerLocks are the locks of the queue workers, by data directory: one worker runs at a time (pups-php's flock of
// worker.lock; there is one server process).
var workerLocks sync.Map

// readJob is a queued job, or nil if the file is missing or isn't one.
func readJob(file string) *QueueEntry {
	text := readFile(file)
	var job QueueEntry
	if text == nil || !jsonUnmarshal([]byte(*text), &job) {
		return nil
	}
	return &job
}

// processQueue works through the queue, oldest first, within a time budget; mentions to send again later wait until
// they are due. Only one worker runs at a time; a request that finds it busy leaves the jobs to it. Returns the
// number of jobs done.
func processQueue(ctx *Ctx) int {
	dir := mentionsDir(ctx.Config)
	if !isDir(dir + "/queue") {
		return 0
	}
	l, _ := workerLocks.LoadOrStore(dir, &sync.Mutex{})
	lock := l.(*sync.Mutex)
	if !lock.TryLock() {
		return 0
	}
	defer lock.Unlock()
	start := time.Now()
	done := 0
	statuses, _ := filepath.Glob(dir + "/status/*.json")
	for _, f := range statuses {
		v, _ := jsonDecodeString(readFileOr(f, "{}"))
		if at, _ := asInt(asObj(v)["expiresAt"]); at < ctx.Now() {
			os.Remove(f)
		}
	}
	for done < QUEUE_MAX_JOBS && time.Since(start).Seconds() < QUEUE_BUDGET_SECONDS {
		files, _ := filepath.Glob(dir + "/queue/*.json")
		mtime := map[string]int64{}
		for _, f := range files {
			if st, err := os.Stat(f); err == nil {
				mtime[f] = st.ModTime().Unix()
			}
		}
		sort.Slice(files, func(i, j int) bool {
			if mtime[files[i]] != mtime[files[j]] {
				return mtime[files[i]] < mtime[files[j]]
			}
			return files[i] < files[j]
		})
		file := ""
		var job *QueueEntry
		for _, f := range files {
			if job = readJob(f); job == nil || job.Due <= ctx.Now() {
				file = f
				break
			}
		}
		if file == "" {
			break
		}
		if job != nil {
			job.Attempts++
		}
		if job == nil || job.Attempts > MAX_ATTEMPTS {
			event := "mention.dropped"
			var logged any
			if job != nil {
				shown := *job
				shown.Key = ""
				logged = shown
				if job.Kind == "send" {
					event = "send.dropped"
				}
			}
			Log.Event(event, "job", logged)
			if job != nil && job.Kind == "comment" {
				writeStatus(ctx, job.ID, obj{"status": "failure", "code": "moderation-unavailable", "text": "The comment could not be processed."})
			}
			os.Remove(file)
			continue
		}
		// Counted before the work, so that a job that crashes the worker is dropped eventually.
		writeJob(file, *job)
		if job.Kind == "send" {
			tries := job.Tries + 1
			if processSend(ctx, job) && tries <= len(RETRY_MS) {
				again := *job
				again.Attempts, again.Tries, again.Due = 0, tries, ctx.Now()+int64(RETRY_MS[tries-1])
				writeJob(file, again)
			} else if j := readJob(file); j != nil && j.ReceivedAt == job.ReceivedAt {
				os.Remove(file)
			}
			done++
			continue
		}
		if e := try[*ForeignInbox](func() {
			if job.Kind == "comment" {
				processComment(ctx, job)
			} else {
				processMention(ctx, job)
			}
		}); e != nil {
			Log.Event("inbox.foreign", "error", e.Error())
			if job.Kind == "comment" {
				writeStatus(ctx, job.ID, obj{"status": "failure", "code": "moderation-unavailable", "text": "The owner's inbox is not available."})
			}
		}
		// A job that was queued again while it ran (an edit) stays for the next round.
		if again := readJob(file); again == nil || again.ReceivedAt == job.ReceivedAt {
			os.Remove(file)
		}
		done++
	}
	return done
}

// pups-php's finishResponse() isn't needed: the server flushes the response before afterResponse() (controller.go).

// --- Mentions (Mentions "Verifying") -------------------------------------------------------------

// processMention verifies a mention and puts it into the inbox, or removes it from there if it no longer
// verifies. A target with `#id` is a share, quote or link if the source links to it with `data-feed-href` (Sharing and
// Linking "Receiving"), counted in the post's `_shares`, and else a reply. Shares, quotes and links have the inbox id
// of a reply, so that a source that changes from one to the other replaces its item; one that no longer verifies as a
// share is no longer counted.
func processMention(ctx *Ctx, job *QueueEntry) {
	c := ctx.Config
	source, target := job.Source, job.Target
	reply := strings.Contains(target, "#")
	id := "m-" + refId(source, target)
	if reply {
		id = "r-" + refId(source, target)
	}
	log := func(result string, extra ...any) {
		Log.Event("mention."+result, append([]any{"source", source, "target", target}, extra...)...)
	}
	// A share that no longer verifies is no longer counted (Sharing and Linking "Share counts").
	uncount := func() {
		if reply && changeShares(ctx, target, source, false) == true {
			Log.Event("share.removed", "source", source, "target", target)
		}
	}
	var found FindItemResult
	if e := try[*FetchError](func() { found = findItem(ctx, source) }); e != nil {
		// A deleted post withdraws its mention; any other error changes nothing (Mentions "Delivering").
		if e.Gone {
			uncount()
		}
		if e.Gone && removeInboxItem(ctx, id) {
			log("removed", "reason", e.Error())
		} else {
			log("invalid", "reason", e.Error())
		}
		return
	}
	post := found.Item
	if post == nil {
		if found.Complete {
			uncount()
		}
		if found.Complete && removeInboxItem(ctx, id) {
			log("removed", "reason", "item not found")
		} else {
			log("invalid", "reason", "item not found")
		}
		return
	}
	if urlHost(source) == ownerHost(c) {
		log("ignored", "reason", "the owner's own post")
		return
	}
	// A link to the target with data-feed-href makes a share, quote or link (Sharing and Linking "Receiving"); only
	// without one is it a reply.
	kind := ""
	if reply {
		kind = shareKind(post.FeedLinks, target)
	}
	if kind == "" {
		uncount()
	}
	typ := kind
	switch {
	case typ != "":
	case reply:
		typ = "reply"
	default:
		typ = "mention"
	}
	var valid *bool
	if reply {
		valid = replyTargetsOwner(ctx, post, found.Feed, target, kind != "")
	} else {
		v := contains(handles(handleText(*post)), ownerHost(c))
		valid = &v
	}
	if valid == nil {
		log("invalid", "reason", "the target could not be checked")
		return
	}
	if !*valid {
		if removeInboxItem(ctx, id) {
			log("removed", "reason", "no longer mentions the owner")
		} else {
			log("invalid", "reason", "doesn't mention the owner")
		}
		return
	}
	// A share is counted, unless the post takes no more (Sharing and Linking "Share counts").
	if kind != "" && changeShares(ctx, target, source, true) == "capped" {
		Log.Event("share.capped", "source", source, "target", target)
		return
	}
	author, account := attribution(post, found.Feed, found.Feed.URL)
	if e := try[*InboxFull](func() {
		putInboxItem(ctx, inboxItem(ctx, id, typ, source, target, post, excerptHtml(post), author, account, "", false))
	}); e != nil {
		log("refused", "reason", e.Error())
		return
	}
	log("delivered", "type", typ)
}

func boolp(b bool) *bool {
	return &b
}

// replyTargetsOwner: does a post answer the target, and is the target the owner's item (Mentions "Verifying a
// reply")? With linked, the post links to the target (Sharing and Linking), and only the target is checked. Nil if that
// can't be decided now.
func replyTargetsOwner(ctx *Ctx, post *FeedItem, feed *Feed, target string, linked bool) *bool {
	c := ctx.Config
	var t FindItemResult
	if e := try[*FetchError](func() { t = findItem(ctx, target) }); e != nil {
		if e.Gone {
			return boolp(false)
		}
		return nil
	}
	if t.Item == nil {
		if t.Complete {
			return boolp(false)
		}
		return nil
	}
	answers := linked
	if !answers && feed.Page {
		// An HTML page links to the target, or to the target item's permalink.
		for _, l := range post.Links {
			answers = answers || sameRef(l, target) || t.Item.URL != "" && l == t.Item.URL
		}
	} else if !answers {
		answers = sameRef(post.InReplyTo, target)
	}
	if !answers {
		return boolp(false)
	}
	url, _ := splitRef(target)
	if urlHost(url) == ownerHost(c) || ownerStoragePath(url, c) != nil {
		return boolp(true)
	}
	// Republished for the owner: the item carries the owner's account, in a feed with submissions.
	if accountHost(t.Item.Account) != ownerHost(c) {
		return boolp(false)
	}
	var republished bool
	if e := try[*FetchError](func() { republished = republishedFeedSubmissions(ctx, t.Feed) != nil }); e != nil {
		if e.Gone {
			return boolp(false)
		}
		return nil
	}
	return &republished
}

// MAX_FEED_HOPS is how many feeds republishedFeedSubmissions() follows: comment feeds up to the deepest reply, an
// archive, the feed file.
const MAX_FEED_HOPS = 13

// republishedFeedSubmissions are the Feed Submissions `_submissions` that apply to a feed on another host (PUPS Feeds
// "Receiving comments"): its own; for a JSON Feed archive, those of its feed file (`_archive.updates_url`); for a PUPS
// Feeds comment feed, which carries none, those of the feed it belongs to, found by following `_pups.inReplyTo` (a post
// in the feed file or an archive, or a comment in the comment feed one level up). Only on the same host. Nil if there
// are none. Panics with a *FetchError.
func republishedFeedSubmissions(ctx *Ctx, feed *Feed) obj {
	host := urlHost(feed.URL)
	seen := map[string]bool{}
	for hop := 0; hop < MAX_FEED_HOPS; hop++ {
		seen[feed.URL] = true
		ref := feed.Updates
		if ref == "" && feed.Submissions == nil {
			ref = feed.Parent
		}
		if ref == "" {
			return feed.Submissions
		}
		next, _ := splitRef(resolveUrl(feed.URL, ref))
		if urlHost(next) != host || seen[next] {
			return nil
		}
		feed = loadFeed(ctx, next)
	}
	return nil
}

// attribution is the author's name and account for the inbox (Mentions "Delivering", Feed Submissions "Authorship");
// the account is "" if it isn't verified. An account on the source's own host is the author's; one on another host only
// if the source is a feed that republishes submissions, which checked it. The feed's account is the author's only in
// a feed without submissions.
func attribution(post *FeedItem, feed *Feed, sourceUrl string) (author, account string) {
	acc := post.Account
	if acc == "" && feed.Submissions == nil {
		acc = feed.Account
	}
	host := accountHost(acc)
	if host != "" && (host == urlHost(sourceUrl) || feed.Submissions != nil) {
		account = "@" + host
	}
	author = post.Author
	if author == "" {
		author = urlHost(sourceUrl)
	}
	return author, account
}

// --- Comments (Feed Submissions) ------------------------------------------------------------------------

// withdrawComment deletes a published comment from the comment feeds (unpublishComment()), where a stub stays if it has
// replies, and from the inbox if auto-moderation published it, and queues its mentions again, so that receivers drop
// them. Returns the comment as it was, or nil.
func withdrawComment(ctx *Ctx, target, id string) *UnpublishCommentResult {
	var answered obj
	if t := commentThread(ctx, target); t != nil {
		answered = t.Parent
	}
	removed := unpublishComment(ctx, target, id)
	if removed == nil {
		return nil
	}
	try[*ForeignInbox](func() {
		modifyInbox(ctx, func(items *[]any) bool {
			before := len(*items)
			kept := []any{}
			for _, i := range *items {
				if o := asObj(i); str(o["id"]) != id || str(asObj(o["_inbox"])["type"]) == "submission" {
					kept = append(kept, i)
				}
			}
			*items = kept
			return len(kept) < before
		})
	})
	queueMentions(ctx, []MentionChange{{Address: removed.Address, Before: removed.Item, Answered: answered}})
	return removed
}

// notifyPublished puts a comment that was published without review into the inbox. It is published already, so a full
// inbox only skips it.
func notifyPublished(ctx *Ctx, item obj) {
	reason := ""
	if e := try[*InboxFull](func() {
		if f := try[*ForeignInbox](func() { putInboxItem(ctx, item) }); f != nil {
			reason = f.Error()
		}
	}); e != nil {
		reason = e.Error()
	}
	if reason != "" {
		Log.Event("comment.not-notified", "id", item["id"], "reason", reason)
	}
}

var moderationLinkRe = regexp.MustCompile(`(?:href|src)="([^"]+)"`)

// isoNow is the time in seconds as ISO 8601 in UTC (gmdate('Y-m-d\TH:i:s\Z')).
func isoNow(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05Z")
}

// processComment checks a queued comment (Feed Submissions) and puts it into the inbox, publishes it, or removes it;
// its status page says what became of it.
func processComment(ctx *Ctx, job *QueueEntry) {
	source, ref, id := job.Source, job.Target, job.ID
	fail := func(code, text string) {
		writeStatus(ctx, id, obj{"status": "failure", "code": code, "text": text})
		Log.Event("comment.rejected", "source", source, "code", code, "text", text)
	}
	var target CommentTargetResult
	if e := try[*HttpError](func() { target = commentTarget(ctx, ref) }); e != nil {
		code := e.Code
		if code == "invalid_request" {
			code = "target-gone"
		}
		fail(code, e.Message)
		return
	}
	policy, reactions := target.Policy, target.Reactions
	var existing obj
	if e := try[*ForeignInbox](func() { existing = findInboxItem(ctx, id) }); e != nil {
		if len(reactions) == 0 {
			panic(e)
		}
		existing = nil
	}
	published := publishedComment(ctx, ref, id)
	var found FindItemResult
	gone := false
	if e := try[*FetchError](func() {
		found = findItem(ctx, source, job.Key)
		gone = found.Item == nil && found.Complete
	}); e != nil {
		// Only a 410 deletes; a 404 or any other error changes nothing (Feed Submissions "Edits and deletes").
		if e.Status != 410 {
			code := e.Failure
			if code == "" {
				code = "fetch-failed"
			}
			fail(code, e.Error())
			return
		}
		gone = true
	}
	if gone {
		// A deleted reaction is removed, if it is still its account's current one (Reactions "One reaction per
		// account").
		if len(reactions) > 0 && unreact(ctx, ref, source, reactions) {
			writeStatus(ctx, id, obj{"status": "deleted"})
			Log.Event("reaction.deleted", "source", source, "target", ref)
			return
		}
		if isDeletedComment(published) {
			writeStatus(ctx, id, obj{"status": "deleted"})
			return
		}
		if (existing != nil || published != nil) && policy != nil && policy.AllowDelete.Allows(published, job.ReceivedAt) {
			removeInboxItem(ctx, id)
			if published != nil {
				withdrawComment(ctx, ref, id)
			}
			writeStatus(ctx, id, obj{"status": "deleted"})
			Log.Event("comment.deleted", "source", source)
			return
		}
		if published != nil && policy != nil && policy.AllowDelete.Any() {
			fail("item-not-found", "It is too late to delete this comment; it stays published.")
		} else {
			fail("item-not-found", "The comment is not in the author feed.")
		}
		return
	}
	post := found.Item
	if post == nil {
		if found.Feed.Page {
			fail("invalid-feed", "The comment could not be found in the author feed.")
		} else {
			fail("ambiguous-source", "The comment could not be found in the author feed.")
		}
		return
	}
	switch {
	case found.Feed.Page:
		fail("invalid-feed", "The author feed must be an RSS 2.0 or JSON Feed.")
		return
	case post.InReplyTo == "":
		fail("in-reply-to-missing", "The comment has no inReplyTo.")
		return
	case !sameRef(post.InReplyTo, ref):
		fail("in-reply-to-mismatch", "The comment's inReplyTo is not the post it was submitted to.")
		return
	}
	// Only those who may read a restricted feed may answer in it (Restricted Feeds); checked after the source, so that
	// an answer never tells who is a member.
	own := isOwnerUrl(ctx, source) && isOwnerUrl(ctx, found.Feed.URL)
	if !own && refusesReader(ctx, ref, urlHost(found.Feed.URL)) {
		fail("restricted", "Only the members of this feed can comment here.")
		return
	}
	// What the owner writes in a restricted feed never gets into another one.
	if own {
		if secret := restrictedUrl(source, ctx); secret != nil {
			if to := restrictedUrl(ref, ctx); to == nil || to.Path != secret.Path {
				fail("fetch-failed", "The author feed is restricted.")
				return
			}
		}
	}
	// Its replies answered what it said: a stub never gets a new text, and takes no new replies or reactions.
	if isDeletedComment(published) {
		fail("edit-not-allowed", "The comment was deleted, and can't be published again.")
		return
	}
	if target.Deleted && published == nil {
		fail("target-gone", "The comment was deleted.")
		return
	}
	if len(reactions) > 0 {
		if kind := submissionKind(post); kind.Kind != "comment" {
			processReaction(ctx, job, reactions, post, found.Feed, kind.Text, existing != nil, fail)
			return
		}
	}
	if policy == nil {
		fail("comments-disabled", "This feed accepts reactions, but no comments.")
		return
	}
	if target.Depth > policy.MaxDepth {
		fail("max-depth", "Replies are nested at most "+strconv.Itoa(policy.MaxDepth)+" levels deep here.")
		return
	}
	editNotAllowed := func() {
		if policy.AllowEdit.Any() {
			fail("edit-not-allowed", "It is too late to edit this comment.")
		} else {
			fail("edit-not-allowed", "This comment was submitted already, and the feed doesn't allow edits.")
		}
	}
	// An edit of a published comment that changes only notifyReplies is allowed anyway, so that is decided below.
	if existing != nil && published == nil && !policy.AllowEdit.Any() {
		editNotAllowed()
		return
	}
	if target.Republish == "summary" && !(post.URL != "" && httpSchemeRe.MatchString(post.URL) && isCleanUrlString(post.URL)) {
		fail("link-missing", "Only an abstract of the comment is published here, so it needs a link to its full text.")
		return
	}
	account := post.Account
	if account == "" {
		account = found.Feed.Account
	}
	sourceHost := urlHost(found.Feed.URL)
	if policy.RequireSocialSpec && account == "" {
		fail("socialspec-missing", "The comment needs a socialspec account.")
		return
	}
	if account != "" && accountHost(account) != sourceHost {
		if policy.RequireSocialSpec {
			fail("socialspec-mismatch", "The socialspec account must be on the host of the author feed.")
			return
		}
		account = ""
	}
	title := sanitizeText(post.Title, 1000)
	switch {
	case policy.Title == "required" && title == nil:
		fail("title-required", "The comment needs a title.")
		return
	case policy.Title == "none" && title != nil:
		fail("title-not-allowed", "Comments here have no title.")
		return
	case title != nil && charCount(*title) > MAX_TITLE_CHARS:
		fail("title-too-long", "The title is longer than "+strconv.Itoa(MAX_TITLE_CHARS)+" characters.")
		return
	}
	// The content as Comment HTML allows it with the policy's features, normalized; it is what the inbox shows and what
	// is published.
	content := commentContent(post, *policy)
	if content.Code != "" {
		text := content.Text
		// The status page is public: it says nothing about what is in an encrypted comment (Encrypted Submissions).
		if job.Key != "" && !contains([]string{"empty-content", "too-short", "too-long"}, content.Code) {
			text = "The formatting of the comment isn't allowed here."
		}
		fail(content.Code, text)
		return
	}

	now := ctx.Now()
	date := isoNow(now)
	if t, err := time.Parse(time.RFC3339, post.Date); post.Date != "" && err == nil && abs64(t.Unix()*1000-now) <= DATE_SLACK_MS {
		date = post.Date
	}
	// Published after the owner approves it, in full or as an abstract, and only in a kept feed, which has comment
	// feeds.
	approve := contains(PUBLISHING, target.Republish) && commentThread(ctx, ref) != nil
	publish := ""
	if approve {
		publish = target.Republish
	}
	acc := ""
	if account != "" {
		acc = "@" + accountHost(account)
	}
	author := post.Author
	if author == "" {
		author = sourceHost
	}
	dated := *post
	dated.Date, dated.Encrypted = date, job.Key != ""
	item := inboxItem(ctx, id, "submission", source, ref, &dated, content.HTML, author, acc, publish, published != nil)
	if content.Markdown != "" {
		src := obj{}
		for k, v := range asObj(item["_source"]) {
			src[k] = v
		}
		src["about"] = SOURCE_ABOUT
		if _, ok := src["markdown"]; !ok {
			src["markdown"] = content.Markdown
		}
		item["_source"] = src
	}
	if !post.NotifyReplies {
		item["_commenting"] = obj{"about": COMMENTING_ABOUT, "notifyReplies": false}
	}
	pubDate := func() any {
		if v := published["date_published"]; v != nil {
			return v
		}
		return date
	}
	if published != nil && isSameComment(item, published, false) {
		// Sent again without a change: nothing to approve.
		removeInboxItem(ctx, id)
		writeStatus(ctx, id, obj{"status": "success", "pubDate": pubDate(), "pubUrl": nonEmpty(commentAddress(ctx, ref, id))})
		Log.Event("comment.unchanged", "source", source, "target", ref)
		return
	}
	// Published without review: the owner's own comment, that of a member of a restricted feed, one that auto-moderation
	// finds acceptable, or a change of notifyReplies. Returns the comment's address once it is published, else "".
	publishNow := func(why string, extra ...any) string {
		removeInboxItem(ctx, id)
		if !approve {
			writeStatus(ctx, id, obj{"status": "success", "pubDate": pubDate()})
			Log.Event("comment."+why, append([]any{"source", source, "target", ref, "published", false}, extra...)...)
			return ""
		}
		var url string
		var after obj
		if e := try[*HttpError](func() { url, after = publishComment(ctx, item) }); e != nil {
			code := e.Code
			if code == "conflict" {
				code = "target-gone"
			}
			fail(code, e.Message)
			return ""
		}
		if why != "notify-replies" {
			var answered obj
			if t := commentThread(ctx, ref); t != nil {
				answered = t.Parent
			}
			queueMentions(ctx, []MentionChange{{Address: url, Before: published, After: after, Answered: answered}})
		}
		writeStatus(ctx, id, obj{"status": "success", "pubDate": pubDate(), "pubUrl": url})
		Log.Event("comment."+why, append([]any{"source", source, "target", ref, "published", true, "url", url}, extra...)...)
		return url
	}
	// A change of notifyReplies alone needs neither approval nor allowEdit (Feed Submissions "Edits and deletes"), and
	// changes no mentions.
	if published != nil && isSameComment(item, published, true) {
		publishNow("notify-replies")
		return
	}
	if published != nil && !policy.AllowEdit.Allows(published, job.ReceivedAt) {
		editNotAllowed()
		return
	}
	// The owner's own comment needs no approval: it is published at once, and never goes into the inbox.
	if isOwnerUrl(ctx, source) && isOwnerUrl(ctx, found.Feed.URL) {
		publishNow("own")
		return
	}
	if approve {
		settings := moderationSettings(ctx)
		// The members of a restricted feed know each other: no approval, and no rating.
		if autoApproves(ctx, ref) {
			if url := publishNow("member"); url != "" && settings.Notify {
				notifyPublished(ctx, publishedItem(ctx, item, url, nil))
			}
			return
		}
		if moderationActive(settings) && (job.Key == "" || settings.Encrypted) {
			links := []string{}
			for _, m := range moderationLinkRe.FindAllStringSubmatch(content.HTML, -1) {
				if l := phpEntityDecode(m[1]); !contains(links, l) {
					links = append(links, l)
				}
			}
			var parent obj
			if t := commentThread(ctx, ref); t != nil {
				parent = t.Post
			}
			postUrl := ""
			if post.URL != "" && isCleanUrlString(post.URL) {
				postUrl = post.URL
			}
			titleText := ""
			if title != nil {
				titleText = *title
			}
			rating := moderateComment(ctx, settings, ModerationComment{
				Text: visibleText(content.HTML, false), Title: titleText, Author: sanitized(post.Author, 100), Account: acc,
				URL: postUrl, Links: links, PostTitle: str(parent["title"]), PostURL: str(parent["url"]),
			})
			if moderationApproves(settings, rating) {
				url := publishNow("auto-approved", "safe", rating.Safe)
				// The owner sees it in the inbox, where they can reject it, unless they turned that off.
				if url != "" && settings.Notify {
					notifyPublished(ctx, publishedItem(ctx, item, url, rating))
				}
				return
			}
			if rating != nil {
				item = withModerationNote(item, rating)
			}
		}
	}
	if e := try[*InboxFull](func() { putInboxItem(ctx, item) }); e != nil {
		fail("moderation-unavailable", e.Error())
		return
	}
	if approve {
		writeStatus(ctx, id, obj{"status": "pending"})
	} else {
		writeStatus(ctx, id, obj{"status": "success", "pubDate": date})
	}
	Log.Event("comment.delivered", "source", source, "target", ref, "edit", existing != nil || published != nil, "approve", approve)
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// processReaction handles a reaction: text, one emoji, sets the reaction of the submission's account to
// the target; without it ("") the submission removes it. It always needs a socialspec account on the host of the
// author feed, which is its author, and is never published or put into the inbox; this server counts it. A comment
// from the same item that waits for approval (waiting) is replaced by it.
func processReaction(ctx *Ctx, job *QueueEntry, order []string, post *FeedItem, feed *Feed, text string, waiting bool, fail func(code, text string)) {
	account := post.Account
	if account == "" {
		account = feed.Account
	}
	if account == "" {
		fail("socialspec-missing", "A reaction needs a socialspec account.")
		return
	}
	host := accountHost(account)
	if host == "" || host != urlHost(feed.URL) {
		fail("socialspec-mismatch", "The socialspec account must be on the host of the author feed.")
		return
	}
	reaction := ""
	if text != "" {
		if reaction = matchReaction(text, order); reaction == "" {
			fail("reaction-not-allowed", "The reactions here are "+strings.Join(order, " ")+".")
			return
		}
	}
	if e := try[*HttpError](func() { react(ctx, job.Target, host, reaction, job.Source, order) }); e != nil {
		fail("target-gone", e.Message)
		return
	}
	if waiting {
		removeInboxItem(ctx, job.ID)
	}
	if reaction == "" {
		writeStatus(ctx, job.ID, obj{"status": "deleted"})
		Log.Event("reaction.removed", "source", job.Source, "target", job.Target, "account", "@"+host)
	} else {
		writeStatus(ctx, job.ID, obj{"status": "success", "reaction": reaction})
		var logged any = reaction
		if job.Key != "" {
			logged = nil
		}
		Log.Event("reaction.counted", "source", job.Source, "target", job.Target, "account", "@"+host, "reaction", logged)
	}
}

// --- Discovery -----------------------------------------------------------------------------

func mentionLink(c *Config) obj {
	return obj{"rel": MENTION_REL, "href": mentionUrl(c)}
}

// ensureMentionLink adds the mention link to a stored host-meta.json, once: at the first request with mentions on.
// If the owner removes it later, it stays removed. Without a stored file, the generated one contains it
// (defaultHostMeta()).
func ensureMentionLink(ctx *Ctx) {
	c := ctx.Config
	marker := c.DataDir + "/mention-link.json"
	if !c.Mentions || isFile(marker) {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			Log.Event("host-meta.mention-link-failed", "error", errorOf(r).Error())
		}
	}()
	modifyHostMeta(ctx, func(doc obj) bool {
		links := asList(doc["links"])
		for _, l := range links {
			if o := asObj(l); o != nil && o["rel"] == MENTION_REL {
				return false
			}
		}
		doc["links"] = append(append([]any{}, links...), mentionLink(c))
		return true
	}, false)
	writeAtomic(marker, jsonEncode(obj{"href": mentionUrl(c), "at": time.Now().UTC().Format("2006-01-02T15:04:05+00:00")}), 0o644)
}
