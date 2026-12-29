package pups

// The owner's feeds, kept by this server (PUPS Feeds "Kept feeds"). Apps write a feed file with PUT, or send single
// items with POST; the server keeps the archives of JSON Feed Archives. It gives new items their index and post URL,
// puts every item into exactly one archive, starts a new archive when the newest is full, applies edits and deletes in
// the item's archive, and writes the feed file with copies of the newest items. Apps never write archives.
//
// If the feed's `_submissions` names this server's comment endpoint, the server also keeps the posts'
// `_source.comments` (JSON Feed Source): the comment feed and the counts that comments.go writes.
//
// Only feed files with `"_pups": { "pupsControlled": true }` are kept; others are ordinary files. Documents are
// handled as decoded JSON (obj), so that `{}` stays `{}` and fields the server doesn't know survive unchanged (their
// key order does not: Go maps are written sorted).

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const FEED_REL = "https://bigwide.net/ns/feed"
const FEED_SPEC = "https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Feeds.md"
const ARCHIVE_SPEC = "https://github.com/bigwide-net/RFCs/blob/main/Feed-Extensions/JSON-Feed-Archives.md"
const MENTIONS_SPEC = "https://github.com/bigwide-net/RFCs/blob/main/Interactions/Mentions.md"
const JSON_FEED_VERSION = "https://jsonfeed.org/version/1.1"

// FEED_ITEMS are the items in the feed file (PUPS Feeds "Feed size").
const FEED_ITEMS = 30

// ARCHIVE_SIZE are the items in an archive of a new feed (PUPS Feeds "Archives").
const ARCHIVE_SIZE = 20
const FEED_NAME = `[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?`
const MAX_ITEM_ID = 200
const FEED_COMMENT = "This feed is kept by a Personal Upload Server (PUPS), following " + FEED_SPEC +
	". It contains the newest items; all items are in the archives, starting with the one at _archive.archive_url."

// MANAGED_FIELDS are top-level fields of the feed file that the server sets, not the apps.
var MANAGED_FIELDS = []string{"version", "home_page_url", "feed_url", "user_comment", "next_url", "items", "_archive", "hubs", "_mentions"}

// RESERVED_FEED_NAMES are names in `/feed/` that belong to the main feed, so no named feed can have them (PUPS Feeds
// "Named feeds").
var RESERVED_FEED_NAMES = []string{"images", "media", "comments"}

// COMMENT_ID are the ids of comments that this server publishes, and that name the files of their replies.
const COMMENT_ID = `[A-Za-z0-9_-]{1,64}`

// UNSAFE_CONTENT is what content may not contain: control characters other than tab and line breaks, U+FFFE and
// U+FFFF (invalid UTF-8 is refused too). Bidi and other invisible characters stay: right-to-left text needs them.
const UNSAFE_CONTENT = `[\x{0000}-\x{0008}\x{000b}\x{000c}\x{000e}-\x{001f}\x{007f}\x{fffe}\x{ffff}]`

var (
	feedFileRe       = regexp.MustCompile(`^(` + FEED_NAME + `)\.json$`)
	archivePathRe    = regexp.MustCompile(`^(/.+)/feed\.\d{6,}\.json$`)
	commentsPathRe   = regexp.MustCompile(`^(/.+?)/comments/.+$`)
	commentIdPattern = regexp.MustCompile(`^` + COMMENT_ID + `$`)
	commentFeedRe    = regexp.MustCompile(`^(/.+?)/comments/(\d{1,9})(?:/(` + COMMENT_ID + `))?\.json$`)
	unsafeContent    = regexp.MustCompile(UNSAFE_CONTENT)
	templateVarRe    = regexp.MustCompile(`\{(index|id)\}`)
)

// isFeedPath: whether path is a feed file (PUPS Feeds "Feeds and their files"): a declared file with the feed relation,
// such as /feed.json, or `<name>.json` directly in a declared directory with it.
func isFeedPath(path string, c *Config) bool {
	for _, e := range c.WellKnown {
		if !contains(e.Rels, FEED_REL) {
			continue
		}
		if e.Path == path && strings.HasSuffix(path, ".json") {
			return true
		}
		if strings.HasSuffix(e.Path, "/") && strings.HasPrefix(path, e.Path) {
			if m := feedFileRe.FindStringSubmatch(path[len(e.Path):]); m != nil && !contains(RESERVED_FEED_NAMES, m[1]) {
				return true
			}
		}
	}
	return false
}

// archiveOwner is the feed file that path is an archive of (`/feed/feed.000002.json` → `/feed.json`), or "".
func archiveOwner(path string, c *Config) string {
	if m := archivePathRe.FindStringSubmatch(path); m != nil && isFeedPath(m[1]+".json", c) {
		return m[1] + ".json"
	}
	return ""
}

// keptFileOwner is the feed file whose archives or comment feeds path belongs to, if it were kept
// (`/feed/feed.000002.json`, `/feed/comments/47.json` → `/feed.json`), or "". Only the server writes these.
func keptFileOwner(path string, c *Config) string {
	if o := archiveOwner(path, c); o != "" {
		return o
	}
	if m := commentsPathRe.FindStringSubmatch(path); m != nil && isFeedPath(m[1]+".json", c) {
		return m[1] + ".json"
	}
	return ""
}

// commentFeedPath is a comment feed (PUPS Feeds "Publishing comments"): with the post's index alone (commentId nil),
// that of the post, `<feed dir>/comments/<index>.json`, e.g. /feed/comments/47.json; with a comment's id, the replies
// to that comment, on any level, `<feed dir>/comments/<index>/<comment id>.json`. Panics with an *ArgError for an
// invalid comment id.
func commentFeedPath(feedPath string, index int64, commentId *string) string {
	if commentId != nil && !commentIdPattern.MatchString(*commentId) {
		argError("Not a comment id: %s", *commentId)
	}
	out := feedPath[:len(feedPath)-5] + "/comments/" + strconv.FormatInt(index, 10)
	if commentId != nil {
		out += "/" + *commentId
	}
	return out + ".json"
}

// CommentFeedPartsResult are the parts of a comment feed's path: the feed file, the post's index and the comment's id
// (nil for the post's comment feed).
type CommentFeedPartsResult struct {
	Feed      string
	Index     int64
	CommentID *string
}

// commentFeedParts are the parts of a comment feed's path, if path is one of a feed file (see commentFeedPath()),
// else nil.
func commentFeedParts(path string, c *Config) *CommentFeedPartsResult {
	m := commentFeedRe.FindStringSubmatch(path)
	if m == nil || !isFeedPath(m[1]+".json", c) {
		return nil
	}
	index, _ := strconv.ParseInt(m[2], 10, 64)
	r := &CommentFeedPartsResult{Feed: m[1] + ".json", Index: index}
	if m[3] != "" {
		id := m[3]
		r.CommentID = &id
	}
	return r
}

// commentsOf is an item's `_source.comments` (JSON Feed Source), if it has a valid `count`.
func commentsOf(item obj) obj {
	c := asObj(asObj(item["_source"])["comments"])
	if n, ok := asInt(c["count"]); ok && n >= 0 {
		return c
	}
	return nil
}

// copyObj is a shallow copy of an object (PHP's `clone` and `(array)`).
func copyObj(o obj) obj {
	out := make(obj, len(o))
	for k, v := range o {
		out[k] = v
	}
	return out
}

// setComments sets or removes an item's `_source.comments`; `_source` goes when nothing else is left in it.
func setComments(item obj, comments obj) {
	source := asObj(item["_source"])
	if source == nil {
		source = obj{"about": SOURCE_ABOUT}
	}
	if comments != nil {
		source = copyObj(source)
		source["about"] = SOURCE_ABOUT
		source["comments"] = comments
	} else {
		delete(source, "comments")
	}
	for k := range source {
		if k != "about" {
			item["_source"] = source
			return
		}
	}
	delete(item, "_source")
}

// allowsComments: whether an item accepts comments, as far as it says (Feed Submissions `_commenting`, default true).
func allowsComments(item obj) bool {
	return asObj(item["_commenting"])["allowComments"] != false
}

// checkQuota panics 507 if writing files (path => text) would exceed the storage quota.
func checkQuota(ctx *Ctx, files map[string]string) {
	max := ctx.Config.MaxStorageBytes
	if max == 0 {
		return
	}
	var growth int64
	for p, t := range files {
		growth += int64(len(t))
		if info := ctx.Files.Stat(p); info != nil {
			growth -= info.Size
		}
	}
	if growth > 0 && ctx.Files.Used()+growth > max {
		fail(507, "insufficient_storage", "The storage quota is reached")
	}
}

func archivePath(feedPath string, n int) string {
	return feedPath[:len(feedPath)-5] + fmt.Sprintf("/feed.%06d.json", n)
}

// parseJsonFeed is a JSON Feed as an object, or nil if text isn't one.
func parseJsonFeed(text *string) obj {
	if text == nil {
		return nil
	}
	v, _ := jsonDecodeString(*text)
	doc := asObj(v)
	if version, ok := doc["version"].(string); !ok || !strings.HasPrefix(version, "https://jsonfeed.org/version/1") || !isList(doc["items"]) {
		return nil
	}
	return doc
}

// isKept: whether a document carries the marker of PUPS Feeds.
func isKept(doc any) bool {
	return asObj(asObj(doc)["_pups"])["pupsControlled"] == true
}

// isKeptFile: whether a stored feed file is kept by this server.
func isKeptFile(ctx *Ctx, path string) bool {
	return isKept(parseJsonFeed(ctx.Files.Read(path)))
}

// itemIndex is an item's `_archive.index`, or nil.
func itemIndex(item any) *int64 {
	i, ok := asInt(asObj(asObj(item)["_archive"])["index"])
	if !ok || i < 0 {
		return nil
	}
	return &i
}

// itemId is an item's id (a string or an integer), or nil.
func itemId(item any) *string {
	o := asObj(item)
	if s, ok := o["id"].(string); ok {
		return &s
	}
	if n, ok := asInt(o["id"]); ok {
		s := strconv.FormatInt(n, 10)
		return &s
	}
	return nil
}

// setIndex sets or (with nil) removes an item's `_archive.index`; `_archive` goes when nothing is left in it.
func setIndex(item obj, index *int64) {
	archive := asObj(item["_archive"])
	if archive == nil {
		archive = obj{}
	}
	if index == nil {
		delete(archive, "index")
	} else {
		archive["index"] = *index
	}
	if len(archive) > 0 {
		item["_archive"] = archive
	} else {
		delete(item, "_archive")
	}
}

// canonical is a JSON value with the keys of every object sorted, for comparing items. Go writes maps sorted anyway.
func canonical(v any) string {
	return jsonEncode(v)
}

// deepCopy is a copy of a JSON value.
func deepCopy(v any) any {
	out, _ := jsonDecodeString(jsonEncode(v))
	return out
}

// deepCopyObj is deepCopy() of an object.
func deepCopyObj(o obj) obj {
	return asObj(deepCopy(o))
}

// checkItem checks a new or changed item from an app, and gives it an id if it has none (16 random URL-safe
// characters). Panics 400.
func checkItem(item any) obj {
	o := asObj(item)
	if o == nil {
		fail(400, "invalid_request", "An item must be a JSON object")
	}
	if o["id"] == nil {
		o = copyObj(o)
		o["id"] = "p-" + randomToken(12)
	} else if id, ok := o["id"].(string); !ok || id == "" || len(id) > MAX_ITEM_ID || !isSingleLine(id, MAX_ITEM_ID) {
		fail(400, "invalid_request", fmt.Sprintf("An item id must be a single line of 1 to %d characters without control or invisible characters", MAX_ITEM_ID))
	}
	id := o["id"].(string)
	if _, html := o["content_html"].(string); !html {
		if _, text := o["content_text"].(string); !text {
			fail(400, "invalid_request", fmt.Sprintf(`The item "%s" needs content_html or content_text (JSON Feed)`, id))
		}
	}
	if problem := itemProblem(o); problem != "" {
		fail(400, "invalid_request", fmt.Sprintf(`The item "%s": %s`, id, problem))
	}
	return o
}

// itemProblem is why a JSON Feed item from an app is not acceptable, or "": content without control characters,
// single-line fields within their lengths, URLs without whitespace, dates that parse, at most 10 authors and 50 tags.
// Other fields are the app's own and kept as they are. The same as pups-feeds' chars.ts.
func itemProblem(item obj) string {
	for _, name := range []string{"content_html", "content_text"} {
		if v := item[name]; v != nil {
			if s, ok := v.(string); !ok || !isUtf8(s) || unsafeContent.MatchString(s) {
				return name + " must be a string without control characters"
			}
		}
	}
	for _, f := range []struct {
		name string
		max  int
	}{{"title", 500}, {"summary", 2000}, {"language", 35}, {"date_published", 64}, {"date_modified", 64}} {
		if v := item[f.name]; v != nil && !isSingleLine(v, f.max) {
			return fmt.Sprintf("%s must be a single line of at most %d characters", f.name, f.max)
		}
	}
	for _, name := range []string{"date_published", "date_modified"} {
		if v := item[name]; v != nil {
			if _, ok := parseFeedDate(v.(string)); !ok {
				return name + " must be a date (RFC 3339)"
			}
		}
	}
	for _, name := range []string{"url", "external_url", "image", "banner_image"} {
		if v := item[name]; v != nil && (!isSingleLine(v, 2048) || whitespaceRe.MatchString(v.(string))) {
			return name + " must be a URL of at most 2048 characters"
		}
	}
	if v := item["authors"]; v != nil {
		authors, ok := v.([]any)
		if !ok || len(authors) > 10 {
			return "authors must be a list of at most 10 authors"
		}
		for _, a := range authors {
			o := asObj(a)
			if o == nil {
				return "Each author must be an object"
			}
			for _, f := range []struct {
				name string
				max  int
			}{{"name", 100}, {"url", 2048}, {"avatar", 2048}} {
				if x := o[f.name]; x != nil && !isSingleLine(x, f.max) {
					return fmt.Sprintf("An author's %s must be a single line of at most %d characters", f.name, f.max)
				}
			}
		}
	}
	if v := item["tags"]; v != nil {
		tags, ok := v.([]any)
		bad := !ok || len(tags) > 50
		for _, t := range tags {
			bad = bad || !isSingleLine(t, 100)
		}
		if bad {
			return "tags must be a list of at most 50 single-line tags of at most 100 characters"
		}
	}
	return ""
}

// KeptFeed is a feed file and its archives while the server changes them, under the storage lock. Archives are read
// when needed; Commit() writes the changed archives, from the oldest to the newest, and then the feed file (JSON Feed
// Archives "The archive comes first").
type KeptFeed struct {
	ctx  *Ctx
	Path string
	// Doc are the feed file's fields. Its items are rebuilt from the archives on Commit().
	Doc obj
	// window are the items of the stored feed file, newest first: where items are looked for first.
	window []any
	size   int64
	// newest is the number of the newest archive, or nil for a feed without archives (no item yet).
	newest *int
	// next is the index of the next new item (JSON Feed Archives "Indexes").
	next int64
	// oldChain is `next_url` of a handed-over feed without archives: the oldest archive continues it.
	oldChain *string
	// archives by number; nil for a missing one.
	archives map[int]obj
	changed  map[int]bool
	// template is the post URL template, once read (templateRead).
	template     *string
	templateRead bool
	// refresh: whether every post's `_source.comments` must be brought up to date on Commit().
	refresh bool
	// dropped are the indexes of deleted posts, whose comment feeds go on Commit().
	dropped []int64
	// guard is a feed file to write before everything else, if a change restricts the feed (Restricted Feeds): the old
	// one with the new `_access`, so that no new item is readable for everybody, also if the server stops halfway.
	guard obj
	// marked: whether the archives were marked as restricted when the feed was opened, as far as the newest one tells.
	marked bool
}

// foreignArchive is an archive on this server that the feed, or what an app sent for it, links to, but that isn't one of
// the feed's own: the server couldn't restrict it (Restricted Feeds). "" if there is none.
func (k *KeptFeed) foreignArchive(body obj) string {
	c := k.ctx.Config
	own := publicUrl(k.Path, c)
	for _, doc := range []obj{body, k.Doc, k.archive(0)} {
		for _, link := range []string{str(doc["next_url"]), str(asObj(doc["_archive"])["archive_url"])} {
			if link == "" {
				continue
			}
			url, _, _ := strings.Cut(resolveUrl(own, link), "#")
			path := ownerStoragePath(url, c)
			if path == nil && urlHost(url) == urlHost(own) || path != nil && archiveOwner(*path, c) != k.Path && k.ctx.Files.Stat(*path) != nil {
				return url
			}
		}
	}
	return ""
}

// Restricted: whether the feed is restricted to some domains (Restricted Feeds).
func (k *KeptFeed) Restricted() bool {
	_, restricted := readersOf(k.Doc)
	return restricted
}

// NewKeptFeed is `new KeptFeed($ctx, $path, $stored)`: stored is the stored feed file, or nil for a new feed. A feed
// without archives gets them now.
func NewKeptFeed(ctx *Ctx, path string, stored obj) *KeptFeed {
	k := openKeptFeed(ctx, path, stored)
	k.marked = k.Restricted()
	if len(k.changed) == 0 && k.newest != nil {
		if a := k.archive(*k.newest); a != nil {
			_, k.marked = readersOf(a)
		}
	}
	return k
}

func openKeptFeed(ctx *Ctx, path string, stored obj) *KeptFeed {
	k := &KeptFeed{ctx: ctx, Path: path, Doc: stored, size: ARCHIVE_SIZE, archives: map[int]obj{}, changed: map[int]bool{}}
	if k.Doc == nil {
		k.Doc = obj{"version": JSON_FEED_VERSION, "items": []any{}}
	}
	archive := asObj(k.Doc["_archive"])
	url, isStr := archive["archive_url"].(string)
	var m []string
	if isStr {
		m = regexp.MustCompile(`^` + regexp.QuoteMeta(path[:len(path)-5]) + `/feed\.(\d{6,})\.json$`).FindStringSubmatch(strOrDefault(pathFromPublicUrl(url, ctx.Config), ""))
	}
	n := 0
	if m != nil {
		var err error
		if n, err = strconv.Atoi(m[1]); err != nil {
			m = nil
		}
	}
	if m == nil {
		k.start()
		return k
	}
	k.newest = &n
	if size, ok := asInt(archive["archive_size"]); ok && size > 0 {
		k.size = size
	}
	k.window = k.items(k.Doc)
	newestDoc := k.archive(n)
	if counter, ok := asInt(asObj(newestDoc["_archive"])["next_index"]); ok && counter >= 0 {
		k.next = counter
	} else {
		k.next = k.nextFree(append(append([]any{}, k.window...), asList(newestDoc["items"])...), 0)
	}
	return k
}

// start starts the archives of a feed that has none (JSON Feed Archives "Starting the archives"): its items get
// indexes, from the oldest to the newest, and go into archives of 20, the oldest first.
func (k *KeptFeed) start() {
	items := k.items(k.Doc)
	var counter int64
	if c, ok := asInt(asObj(k.Doc["_archive"])["next_index"]); ok {
		counter = c
	}
	next := k.nextFree(items, counter)
	for i := len(items) - 1; i >= 0; i-- {
		if itemIndex(items[i]) == nil {
			n := next
			setIndex(asObj(items[i]), &n)
			next++
		}
	}
	k.next = next
	k.window = items
	k.oldChain = jsonStr(k.Doc["next_url"])
	// Oldest first, in chunks of size, each newest first.
	for n, start := 0, int64(len(items)); start > 0; n, start = n+1, start-k.size {
		chunk := append([]any{}, items[max(0, start-k.size):start]...)
		k.create(n, chunk)
	}
	k.refresh = true
}

// items are the items of a document that are objects with an id. Items without an id get one.
func (k *KeptFeed) items(doc obj) []any {
	items := []any{}
	for _, item := range asList(doc["items"]) {
		if o := asObj(item); o != nil {
			if itemId(o) == nil {
				o = copyObj(o)
				o["id"] = "p-" + randomToken(12)
			}
			items = append(items, o)
		}
	}
	doc["items"] = items
	return items
}

func (k *KeptFeed) nextFree(items []any, counter int64) int64 {
	for _, item := range items {
		if i := itemIndex(item); i != nil {
			counter = max(counter, *i+1)
		}
	}
	return counter
}

func (k *KeptFeed) archiveUrl(n int) string {
	return publicUrl(archivePath(k.Path, n), k.ctx.Config)
}

// Address is the item's address: its archive's URL + `#id` (JSON Feed Archives "Items").
func (k *KeptFeed) Address(n int, id string) string {
	return k.archiveUrl(n) + "#" + rawurlencode(id)
}

// archive is an archive, or nil if it is missing or isn't a JSON Feed.
func (k *KeptFeed) archive(n int) obj {
	doc, ok := k.archives[n]
	if !ok {
		if doc = parseJsonFeed(k.ctx.Files.Read(archivePath(k.Path, n))); doc != nil {
			k.items(doc)
		}
		k.archives[n] = doc
	}
	return doc
}

// archiveItems are the items of archive n (none if it is missing).
func (k *KeptFeed) archiveItems(n int) []any {
	return asList(k.archive(n)["items"])
}

// newestArchive is the newest archive; if the owner deleted it, it is created again.
func (k *KeptFeed) newestArchive() obj {
	if a := k.archive(*k.newest); a != nil {
		return a
	}
	return k.create(*k.newest, []any{})
}

// create creates archive n with the feed fields of the feed file (JSON Feed Archives "Feed fields of an archive"),
// without the fields that describe the live feed.
func (k *KeptFeed) create(n int, items []any) obj {
	c := k.ctx.Config
	a := obj{"version": JSON_FEED_VERSION}
	skip := append(append([]string{}, MANAGED_FIELDS...), "author", "_pups", "_submissions", "_access")
	for key, v := range k.Doc {
		if !contains(skip, key) {
			a[key] = deepCopy(v)
		}
	}
	if p := asObj(a["_podcast"]); p != nil {
		delete(p, "liveItems")
	}
	a["home_page_url"] = c.Me
	a["feed_url"] = k.archiveUrl(n)
	a["user_comment"] = "This is an archive of " + publicUrl(k.Path, c) + ", kept by a Personal Upload Server (PUPS) following " +
		FEED_SPEC + ". New items appear in the feed at _archive.updates_url, older ones are in the archive at next_url."
	next := k.oldChain
	if n > 0 {
		u := k.archiveUrl(n - 1)
		next = &u
	}
	if next != nil {
		a["next_url"] = *next
	}
	a["_pups"] = obj{"about": FEED_SPEC, "pupsControlled": true}
	a["_archive"] = obj{}
	a["items"] = items
	// Only the newest archive holds the counter: the one before loses it on Commit().
	if k.newest != nil && n > *k.newest && k.archive(*k.newest) != nil {
		k.changed[*k.newest] = true
	}
	if k.newest == nil || n > *k.newest {
		nn := n
		k.newest = &nn
	}
	k.changed[n] = true
	k.archives[n] = a
	return a
}

// bounds are the lowest and highest index in archive n, or nil, nil if it holds none.
func (k *KeptFeed) bounds(n int) (lo, hi *int64) {
	for _, item := range k.archiveItems(n) {
		if i := itemIndex(item); i != nil {
			if lo == nil || *i < *lo {
				lo = i
			}
			if hi == nil || *i > *hi {
				hi = i
			}
		}
	}
	return lo, hi
}

// position is the position of the item id in archive n; with index, only if it has that index; without id, the item
// with index. -1 if there is none.
func (k *KeptFeed) position(n int, id *string, index *int64) int {
	for p, item := range k.archiveItems(n) {
		if (id == nil || eqPtr(itemId(item), id)) && (index == nil || eqPtr(itemIndex(item), index)) {
			return p
		}
	}
	return -1
}

// withIndex calls a function of the receiver group with a feed path and a post index, whichever integer type it
// takes for the index.
func withIndex[T int | int64](f func(string, T) string, feedPath string, index int64) string {
	return f(feedPath, T(index))
}

// withCount calls a function of the receiver group with a count, whichever integer type it takes.
func withCount[T int | int64, R any](f func(T) R, count int64) R {
	return f(T(count))
}

// eqPtr: are two optional values equal (both nil, or both set and equal)?
func eqPtr[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// Find finds an item: with its index as JSON Feed Archives "Finding an item by index" describes, else in the feed file
// and the newest archive, and with everywhere in all archives. Without id, the item with index. Returns the archive
// number and the position; ok is false if there is no such item.
func (k *KeptFeed) Find(id *string, index *int64, everywhere bool) (n, p int, ok bool) {
	if k.newest == nil || id == nil && index == nil {
		return 0, 0, false
	}
	newest := *k.newest
	if index == nil {
		for _, item := range k.window {
			if eqPtr(itemId(item), id) {
				if index = itemIndex(item); index != nil {
					break
				}
			}
		}
	}
	if index != nil {
		start := int(min(int64(newest), *index/k.size))
		for n := start; n >= 0; n-- {
			if p := k.position(n, id, index); p >= 0 {
				return n, p, true
			}
			if _, hi := k.bounds(n); hi != nil && *hi < *index {
				break
			}
		}
		for n := start + 1; n <= newest; n++ {
			if p := k.position(n, id, index); p >= 0 {
				return n, p, true
			}
			if lo, _ := k.bounds(n); lo != nil && *lo > *index {
				break
			}
		}
		return 0, 0, false
	}
	last := newest
	if everywhere {
		last = 0
	}
	for n := newest; n >= last; n-- {
		if p := k.position(n, id, nil); p >= 0 {
			return n, p, true
		}
	}
	return 0, 0, false
}

// itemAt is the item at a position of an archive.
func (k *KeptFeed) itemAt(n, p int) obj {
	return asObj(asList(k.archives[n]["items"])[p])
}

// postUrlTemplate is the post URL template from host-meta.json (PUPS "Post URLs"), or nil. pups-php's template().
func (k *KeptFeed) postUrlTemplate() *string {
	if !k.templateRead {
		k.templateRead = true
		var t any
		// Like pups-php's readHostMeta() and parseHostMeta(): a host-meta.json that is too large or invalid has none.
		if info := k.ctx.Files.Stat(HOST_META_PATH); info != nil && info.Size <= MAX_HOST_META_BYTES {
			if text := readFile(info.Abs); text != nil {
				doc, _ := jsonDecodeString(*text)
				if d := asObj(doc); d != nil && (d["links"] == nil || isList(d["links"])) && (d["properties"] == nil || asObj(d["properties"]) != nil) {
					t = asObj(d["properties"])[POST_URL_TEMPLATE_PROP]
				}
			}
		}
		if s, ok := t.(string); ok && strings.HasPrefix(s, "https://") && templateVarRe.MatchString(s) {
			k.template = &s
		}
	}
	return k.template
}

// withPostUrl gives an item without `url` the URL of its page (PUPS Feeds "Post URLs").
func (k *KeptFeed) withPostUrl(item obj) {
	index := itemIndex(item)
	if u, ok := item["url"].(string); ok && u != "" || index == nil {
		return
	}
	t := k.postUrlTemplate()
	if t == nil {
		return
	}
	item["url"] = strings.NewReplacer("{feed}", k.Path[1:len(k.Path)-5], "{index}", strconv.FormatInt(*index, 10), "{id}", rawurlencode(*itemId(item))).Replace(*t)
}

// ownsComments: whether this server keeps the posts' `_source.comments`: `_submissions` names its comment endpoint.
func (k *KeptFeed) ownsComments() bool {
	s := asObj(k.Doc["_submissions"])
	return k.ctx.Config.Comments && s != nil && s["url"] == commentUrl(k.ctx.Config)
}

// commentsOpen: whether the feed accepts comments at this server: it has a comments policy.
func (k *KeptFeed) commentsOpen() bool {
	policies := asObj(asObj(k.Doc["_submissions"])["policies"])
	return k.ownsComments() && policies != nil && asObj(policies["comments"]) != nil
}

// withComments sets an item's `_source.comments` as this server keeps it: the comment feed and counts of old, the
// stored item, if it has comments; else `{count: 0, total: 0}` while the post accepts comments, and nothing
// otherwise. Unless always, only in a feed whose comments this server keeps; elsewhere the item keeps what the app
// sent.
func (k *KeptFeed) withComments(item, old obj, always bool) {
	if !always && !k.ownsComments() {
		return
	}
	var c obj
	if old != nil {
		c = commentsOf(old)
	}
	if n, _ := asInt(c["count"]); c != nil && n != 0 {
		setComments(item, deepCopyObj(c))
	} else if k.commentsOpen() && allowsComments(item) {
		setComments(item, obj{"count": 0, "total": 0})
	} else {
		setComments(item, nil)
	}
}

// withReactions gives an item the `_reactions` of old, the stored item, in a feed whose comments this server keeps:
// they are the server's (Reactions), and what the app sent is ignored. Elsewhere the item keeps what the app sent.
func (k *KeptFeed) withReactions(item, old obj) {
	if k.ownsComments() {
		var r obj
		if o := asObj(old["_reactions"]); o != nil {
			r = deepCopyObj(o)
		}
		setReactions(item, r)
	}
}

// changeItem applies change to the post id, in any archive, and marks the archive as changed if the post changed.
// False if there is no such post.
func (k *KeptFeed) changeItem(id string, change func(item obj)) bool {
	n, p, ok := k.Find(&id, nil, true)
	if !ok {
		return false
	}
	item := k.itemAt(n, p)
	before := canonical(item)
	change(item)
	if canonical(item) != before {
		k.changed[n] = true
	}
	return true
}

// SetReactionCounts sets a post's `_reactions` (Reactions) after its reactions changed. The post isn't modified
// otherwise and gets no `date_modified`. Returns false if there is no such post.
func (k *KeptFeed) SetReactionCounts(id string, counts obj) bool {
	return k.changeItem(id, func(item obj) { setReactions(item, counts) })
}

// withShares gives an item the `_shares` of old, the stored item: they are the server's (Sharing and Linking), and what
// the app sent is ignored.
func (k *KeptFeed) withShares(item, old obj) {
	var s obj
	if o := asObj(old["_shares"]); o != nil {
		s = deepCopyObj(o)
	}
	setShares(item, s)
}

// SetShareCounts sets a post's `_shares` (Sharing and Linking) for count sharing posts, after they changed. The post
// isn't modified otherwise and gets no `date_modified`. Returns false if there is no such post.
func (k *KeptFeed) SetShareCounts(id string, count int64) bool {
	return k.changeItem(id, func(item obj) { setShares(item, withCount(sharesValue, count)) })
}

// refreshComments brings every post's `_source.comments` up to date, e.g. after the feed was opened for comments.
func (k *KeptFeed) refreshComments() {
	if k.newest == nil {
		return
	}
	for n := 0; n <= *k.newest; n++ {
		for _, x := range k.archiveItems(n) {
			item := asObj(x)
			before := canonical(item)
			k.withComments(item, deepCopyObj(item), true)
			if canonical(item) != before {
				k.changed[n] = true
			}
		}
	}
}

// KeptItem is an item of a kept feed and its address.
type KeptItem struct {
	Item    obj    `json:"item"`
	Address string `json:"address"`
}

// Get is an item by its id or its index, in any archive, or nil.
func (k *KeptFeed) Get(id *string, index *int64) *KeptItem {
	n, p, ok := k.Find(id, index, true)
	if !ok {
		return nil
	}
	item := k.itemAt(n, p)
	if item == nil {
		return nil
	}
	return &KeptItem{item, k.Address(n, *itemId(item))}
}

// SetCommentCounts sets a post's comment feed and counts (JSON Feed Source `_source.comments`) after a comment was
// published or removed. The post isn't modified otherwise and gets no `date_modified`. Returns false if there is no
// such post.
func (k *KeptFeed) SetCommentCounts(id, feedUrl string, count, total int64) bool {
	return k.changeItem(id, func(item obj) {
		if count != 0 {
			setComments(item, obj{"feedUrl": feedUrl, "count": count, "total": total})
		} else {
			k.withComments(item, nil, true)
		}
	})
}

func (k *KeptFeed) now() string {
	return time.UnixMilli(k.ctx.Now()).UTC().Format("2006-01-02T15:04:05Z")
}

// PutResult is KeptFeed.Put()'s answer: the item as stored, its address, and whether it was created or changed.
type PutResult struct {
	Item    obj
	Address string
	Created bool
	Changed bool
}

// Put adds an item, or replaces the one it names: by `_archive.index`, or by id if the feed file or the newest
// archive has it (a repeated request). An item with an index that no item has any more is refused with missing (404
// or 409).
func (k *KeptFeed) Put(x any, missing int) PutResult {
	item := checkItem(x)
	id := *itemId(item)
	index := itemIndex(item)
	n, p, found := k.Find(&id, index, false)
	if !found && index != nil {
		code := "conflict"
		if missing == 404 {
			code = "not_found"
		}
		fail(missing, code, fmt.Sprintf(`The feed has no item "%s" with the index %d; it may have been deleted`, id, *index))
	}
	if found {
		changed := k.replace(n, p, item)
		return PutResult{k.itemAt(n, p), k.Address(n, id), false, changed}
	}
	if _, ok := item["date_published"].(string); !ok {
		item["date_published"] = k.now()
	}
	i := k.next
	k.next++
	setIndex(item, &i)
	k.withPostUrl(item)
	k.withComments(item, nil, false)
	k.withReactions(item, nil)
	k.withShares(item, nil)
	if k.newest != nil && int64(len(asList(k.newestArchive()["items"]))) < k.size {
		a := k.archives[*k.newest]
		a["items"] = append([]any{item}, asList(a["items"])...)
		k.changed[*k.newest] = true
	} else {
		next := 0
		if k.newest != nil {
			next = *k.newest + 1
		}
		k.create(next, []any{item})
	}
	return PutResult{item, k.Address(*k.newest, id), true, true}
}

// replace replaces the item at a position with item, which keeps the old index and, if it has none, the old
// `date_published`. Sets `date_modified` unless the app changed it. Returns whether the item changed.
func (k *KeptFeed) replace(n, p int, item obj) bool {
	old := k.itemAt(n, p)
	item["id"] = old["id"]
	setIndex(item, itemIndex(old))
	if _, ok := old["date_published"].(string); ok {
		if _, has := item["date_published"].(string); !has {
			item["date_published"] = old["date_published"]
		}
	}
	k.withPostUrl(item)
	k.withComments(item, old, false)
	k.withReactions(item, old)
	k.withShares(item, old)
	probe := copyObj(item)
	if probe["date_modified"] == nil && old["date_modified"] != nil {
		probe["date_modified"] = old["date_modified"]
	}
	if canonical(probe) == canonical(old) {
		return false
	}
	if canonical(item["date_modified"]) == canonical(old["date_modified"]) {
		item["date_modified"] = k.now()
	}
	asList(k.archives[n]["items"])[p] = item
	k.changed[n] = true
	return true
}

// Delete deletes an item, found by its index or, without one, in all archives. Nil if there is no such item.
func (k *KeptFeed) Delete(id string, index *int64) *KeptItem {
	n, p, ok := k.Find(&id, index, true)
	if !ok {
		return nil
	}
	items := asList(k.archives[n]["items"])
	item := asObj(items[p])
	k.archives[n]["items"] = append(append([]any{}, items[:p]...), items[p+1:]...)
	k.changed[n] = true
	if i := itemIndex(item); i != nil {
		k.dropped = append(k.dropped, *i)
	}
	return &KeptItem{item, k.Address(n, id)}
}

// SetFields replaces the owner's fields of the feed file with those of body (PUPS Feeds "Fields").
func (k *KeptFeed) SetFields(body obj) {
	doc := obj{}
	for key, v := range body {
		if !contains(MANAGED_FIELDS, key) {
			doc[key] = v
		}
	}
	for _, key := range []string{"_archive", "next_url"} {
		if v := k.Doc[key]; v != nil {
			doc[key] = v
		}
	}
	k.Doc = doc
}

// Apply applies a feed file that an app PUT: its items are compared with those of the stored feed file.
func (k *KeptFeed) Apply(body obj) {
	items, ok := body["items"].([]any)
	if !ok {
		fail(400, "invalid_request", "items must be an array")
	}
	before := map[string]obj{}
	var order []string
	for _, item := range k.window {
		id := *itemId(item)
		if _, dup := before[id]; !dup {
			order = append(order, id)
		}
		before[id] = asObj(item)
	}
	seen := map[string]bool{}
	var put []any
	for _, item := range items {
		id := itemId(item)
		if id != nil && seen[*id] {
			fail(400, "invalid_request", fmt.Sprintf(`Two items have the id "%s"`, *id))
		}
		if id != nil {
			seen[*id] = true
		}
		if id == nil || before[*id] == nil || canonical(item) != canonical(before[*id]) {
			put = append(put, item)
		}
	}
	owns, open := k.ownsComments(), k.commentsOpen()
	if _, restricted := readersOf(body); restricted && !k.Restricted() {
		k.guard = copyObj(k.Doc)
		k.guard["_access"] = body["_access"]
		if k.guard["_pups"] == nil {
			k.guard["_pups"] = body["_pups"]
		}
	}
	k.SetFields(body)
	if owns != k.ownsComments() || open != k.commentsOpen() {
		k.refresh = true
	}
	// Items the app removed from the feed file are deleted.
	for _, id := range order {
		if !seen[id] {
			k.Delete(id, itemIndex(before[id]))
		}
	}
	// The oldest first, so that new items get their indexes in the order of the feed.
	for i := len(put) - 1; i >= 0; i-- {
		k.Put(put[i], 409)
	}
}

// feedFile is the feed file as it is written: the fixed fields, the archive fields, and the newest items.
func (k *KeptFeed) feedFile() obj {
	c := k.ctx.Config
	d := obj{"version": JSON_FEED_VERSION}
	for key, v := range k.Doc {
		if !contains([]string{"version", "items", "author", "next_url", "_archive", "hubs", "_mentions"}, key) {
			d[key] = v
		}
	}
	if author := asObj(k.Doc["author"]); author != nil && d["authors"] == nil {
		d["authors"] = []any{author}
	}
	// While the WebSub hub is on (websub.go). A restricted feed is no topic (Restricted Feeds).
	if websubOn(k.ctx) && !k.Restricted() {
		d["hubs"] = []any{obj{"type": "WebSub", "url": hubUrl(c)}}
	}
	// While the built-in receiver takes mentions (Mentions "In the feed").
	if c.Mentions {
		d["_mentions"] = obj{"about": MENTIONS_SPEC, "url": mentionUrl(c)}
	}
	// Whether the comments that come here may be encrypted (Encrypted Submissions).
	if k.ownsComments() {
		d["_submissions"] = withEncryption(asObj(k.Doc["_submissions"]), c)
	}
	d["home_page_url"] = c.Me
	d["feed_url"] = publicUrl(k.Path, c)
	d["user_comment"] = FEED_COMMENT
	pups := copyObj(asObj(d["_pups"]))
	pups["about"] = FEED_SPEC
	if _, ok := pups["pupsControlled"]; !ok {
		pups["pupsControlled"] = true
	}
	d["_pups"] = pups
	archive := copyObj(asObj(k.Doc["_archive"]))
	delete(archive, "updates_url")
	delete(archive, "number")
	delete(archive, "next_index")
	items := []any{}
	if k.newest == nil {
		if k.oldChain != nil {
			d["next_url"] = *k.oldChain
		}
		if k.next != 0 {
			archive["next_index"] = k.next
		}
	} else {
		archive["archive_url"] = k.archiveUrl(*k.newest)
		archive["archive_template"] = strings.Replace(k.archiveUrl(0), "000000.json", "{number}.json", -1)
		archive["archive_size"] = k.size
		for n := *k.newest; n >= 0 && len(items) < FEED_ITEMS; n-- {
			for _, item := range k.archiveItems(n) {
				if len(items) < FEED_ITEMS {
					items = append(items, item)
				}
			}
		}
	}
	if len(archive) > 0 {
		archive["about"] = ARCHIVE_SPEC
		d["_archive"] = archive
	}
	d["items"] = items
	return d
}

// CommitResult is KeptFeed.Commit()'s answer: the text of the feed file and its ETag.
type CommitResult struct {
	Text string
	ETag string
}

// Commit writes the changed archives, from the oldest to the newest, and then the feed file. Panics 507 if the
// storage quota would be exceeded.
func (k *KeptFeed) Commit() CommitResult {
	if k.refresh {
		k.refreshComments()
	}
	k.refresh = false
	numbers := []int{}
	for n := range k.changed {
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)
	updates := publicUrl(k.Path, k.ctx.Config)
	var paths []string
	files := map[string]string{}
	for _, n := range numbers {
		a := k.archives[n]
		fields := copyObj(asObj(a["_archive"]))
		delete(fields, "next_index")
		fields["about"], fields["updates_url"], fields["number"] = ARCHIVE_SPEC, updates, n
		if k.newest != nil && n == *k.newest {
			fields["next_index"] = k.next
		}
		a["_archive"] = fields
		markAccess(a, k.Restricted())
		p := archivePath(k.Path, n)
		paths = append(paths, p)
		files[p] = jsonPretty(a)
	}
	text := jsonPretty(k.feedFile())
	paths = append(paths, k.Path)
	files[k.Path] = text
	checkQuota(k.ctx, files)
	if k.guard != nil && len(files) > 1 {
		k.ctx.Files.Write(k.Path, jsonPretty(k.guard))
	}
	k.guard = nil
	if k.marked != k.Restricted() {
		k.marked = k.Restricted()
		syncAccess(k.ctx, k.Path, k.marked)
	}
	var etag string
	for _, p := range paths {
		etag = k.ctx.Files.Write(p, files[p])
	}
	// A deleted post's comments go with it, the reactions to all of them, and its shares.
	for _, index := range k.dropped {
		comments := commentFeedPath(k.Path, index, nil)
		for _, p := range []string{comments, withIndex(reactionsPath, k.Path, index), withIndex(sharesPath, k.Path, index)} {
			if k.ctx.Files.Stat(p) != nil {
				k.ctx.Files.Delete(p)
			}
		}
		k.ctx.Files.DeleteDir(comments[:len(comments)-5] + "/")
	}
	k.dropped = nil
	Log.Event("feed.written", "path", k.Path, "archives", numbers, "newest", k.newest, "next", k.next)
	k.changed = map[int]bool{}
	return CommitResult{text, etag}
}

// putKeptFeed is the PUT of a kept feed file (PUPS Feeds "Writing the feed file"), under the storage lock and after the
// preconditions: applies the feed file to the stored one and its archives. The response holds the feed file as
// stored; it has an ETag only if that is the body that was sent. existing is the stored file, or nil.
func putKeptFeed(ctx *Ctx, path, rawPath, text string, existing *FileInfo, grant Grant) *Response {
	body := parseJsonFeed(&text)
	if body == nil {
		fail(400, "invalid_request", "A feed file with the _pups marker must be a JSON Feed (PUPS Feeds)")
	}
	old := ctx.Files.Read(path)
	checkAccess(body, true, old)
	if _, restricted := readersOf(body); restricted && !canRestrict(path, ctx.Config) {
		fail(409, "access_unsupported", "This server can't restrict "+path+": the feed's public URL isn't on "+ctx.Config.Me+" (Restricted Feeds)")
	}
	checkRemains(ctx, path, body, true, old)
	feed := NewKeptFeed(ctx, path, parseJsonFeed(old))
	if _, was := readersOfText(old); !was {
		if _, restricted := readersOf(body); restricted {
			if foreign := feed.foreignArchive(body); foreign != "" {
				fail(409, "access_unsupported", "The feed links to "+foreign+", an archive that this server didn't make and can't restrict. Move its items to the feed and delete it first (Restricted Feeds).")
			}
		}
	}
	feed.Apply(body)
	result := feed.Commit()
	websubChanged(ctx, path)
	announceAccess(ctx, path, feed.Restricted())
	event := "file.created"
	if existing != nil {
		event = "file.replaced"
	}
	Log.Event(event, "client", grant.ClientID, "grant", grant.ID, "path", path, "kept", true, "etag", result.ETag)
	c := ctx.Config
	status := 201
	headers := H{"Content-Type": "application/json; charset=utf-8", "Content-Location": c.StorageBase + rawPath[1:]}
	if result.Text == text {
		headers["ETag"] = result.ETag
	}
	if existing != nil {
		status = 200
	} else {
		headers["Location"] = c.StorageBase + rawPath[1:]
	}
	return newResponse(status, headers, result.Text)
}

// postItem is the POST of an item to a kept feed file (PUPS Feeds "Posting items"): adds the item, replaces the one it
// names, or, with `"_pups": { "delete": true }`, deletes it. Answers with the item as stored (or deleted) and its
// address; a new item gets 201 and its address as Location.
func postItem(req *Request, rawPath string, ctx *Ctx) *Response {
	c := ctx.Config
	grant := authenticate(req, ctx, true)
	path := parsePath(rawPath, c)
	requireScope(grant, path, false)
	if !isFeedPath(path, c) {
		fail(405, "method_not_allowed", "POST is accepted only on feed files", H{"Allow": "GET, HEAD, PUT, DELETE, OPTIONS"})
	}
	if t := mediaType(strOrDefault(reqHeader(req, "content-type"), "")); t != "application/json" && t != "application/feed+json" {
		fail(415, "unsupported_type", "An item is sent as application/json")
	}
	text, ok := req.ReadBody(c.MaxUploadBytes)
	if !ok {
		fail(413, "too_large", fmt.Sprintf("Items may be at most %d bytes", c.MaxUploadBytes))
	}
	v, _ := jsonDecode(text)
	item := asObj(v)
	if item == nil {
		fail(400, "invalid_request", "The body must be a JSON Feed item")
	}
	return lockedFiles(ctx.Files, func() *Response {
		stored := parseJsonFeed(ctx.Files.Read(path))
		if stored == nil {
			fail(404, "not_found", "There is no feed at "+path)
		}
		if !isKept(stored) {
			fail(409, "not_pups_controlled", path+` has no "_pups": { "pupsControlled": true }, so this server doesn't keep it (PUPS Feeds)`)
		}
		feed := NewKeptFeed(ctx, path, stored)
		log := []any{"client", grant.ClientID, "grant", grant.ID, "path", path}
		if asObj(item["_pups"])["delete"] == true {
			id := itemId(item)
			if id == nil {
				fail(400, "invalid_request", "A delete names the item by its id")
			}
			deleted := feed.Delete(*id, itemIndex(item))
			if deleted == nil {
				fail(404, "not_found", fmt.Sprintf(`The feed has no item "%s"`, *id))
			}
			feed.Commit()
			websubChanged(ctx, path)
			Log.Event("item.deleted", append(log, "id", *id)...)
			return jsonOK(deleted)
		}
		r := feed.Put(item, 404)
		if r.Changed {
			feed.Commit()
			websubChanged(ctx, path)
		}
		event := "item.unchanged"
		switch {
		case r.Created:
			event = "item.created"
		case r.Changed:
			event = "item.replaced"
		}
		Log.Event(event, append(log, "id", itemId(r.Item))...)
		if r.Created {
			return jsonResponse(obj{"item": r.Item, "address": r.Address}, 201, H{"Location": r.Address})
		}
		return jsonResponse(obj{"item": r.Item, "address": r.Address}, 200)
	})
}
