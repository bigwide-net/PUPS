package pups

// Comment feeds (PUPS Feeds "Publishing comments"): the comments on the owner's posts, and the replies to them, that
// the owner approved in the inbox, republished by this server (Feed Submissions `republish: "full"` or `"summary"`).
// Every post or comment with replies has one comment feed of its direct replies, newest first: a post's is
// `<feed dir>/comments/<index>.json`, a comment's `<feed dir>/comments/<index>/<comment id>.json`, whatever its depth
// (see commentFeedPath()). The item's `_source.comments` (JSON Feed Source) names it with the counts, and the comment
// feed names the item it answers in `_pups.inReplyTo`. Replies are nested as deep as the feed's policy allows (Feed
// Submissions `maxDepth`), and at most MAX_DEPTH_LIMIT levels.

import (
	"fmt"
	"regexp"
	"strings"
)

// COMMENT_POLICY_LIMIT is Feed Submissions' default `commentLimit`: the comments a post may have, on all levels.
const COMMENT_POLICY_LIMIT = 1000

// MAX_DEPTH_DEFAULT is Feed Submissions' default `maxDepth`; MAX_DEPTH_LIMIT the deepest nesting this server publishes.
const MAX_DEPTH_DEFAULT = 5
const MAX_DEPTH_LIMIT = 10

// PUBLISHING are the values of Feed Submissions `republish` under which approved comments are published.
var PUBLISHING = []string{"full", "summary"}

// COMMENTING_ABOUT is Feed Submissions, whose `_commenting` carries `notifyReplies`.
const COMMENTING_ABOUT = "https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md"

// SUMMARY_CHARS: an abstract (`republish: "summary"`) has at most this many characters.
const SUMMARY_CHARS = 150

var commentIdRe = regexp.MustCompile(`^` + COMMENT_ID + `$`)

// maxDepthOf is a policy's `maxDepth` as this server applies it: Feed Submissions' default if it is missing, and
// between 1 and MAX_DEPTH_LIMIT.
func maxDepthOf(v any) int {
	if n, ok := asInt(v); ok {
		return int(max(1, min(MAX_DEPTH_LIMIT, n)))
	}
	return MAX_DEPTH_DEFAULT
}

// commentPolicyOf is the comments policy of a kept feed, or nil.
func commentPolicyOf(feed *KeptFeed) obj {
	return asObj(rcvDig(feed.Doc, "_submissions", "policies", "comments"))
}

// CommentThreadLevel is a comment feed of a thread: its path, the id of the item it answers, and the document as
// stored (nil if there is none yet).
type CommentThreadLevel struct {
	Path   string
	Parent string
	Doc    obj
}

// CommentThreadResult is where a comment goes (commentThread()):
//   - Path (the feed file), Feed, Post, Index and Address (the post's);
//   - Parent: the item that the comment answers, the post or a comment, and ParentAddress;
//   - Depth: the new comment's, 1 for a comment on the post;
//   - Levels: the comment feeds from the post's down to the one for the comment. Level k holds comments of depth
//     k + 1, and the item it answers is in level k - 1.
type CommentThreadResult struct {
	Path          string
	Feed          *KeptFeed
	Post          obj
	Index         int64
	Address       string
	Parent        obj
	ParentAddress string
	Levels        []CommentThreadLevel
	Depth         int
}

// commentThread is where a comment on target goes: target is a post of a kept feed of the owner, or a comment
// published in one of its comment feeds. Nil otherwise, also for a comment that isn't published (anymore). Under
// the storage lock if anything is to be changed.
func commentThread(ctx *Ctx, target string) *CommentThreadResult {
	c := ctx.Config
	url, id := splitRef(target)
	if id == nil {
		return nil
	}
	path := rcvStr(ownerStoragePath(url, c))
	if path == "" {
		return nil
	}
	partsFeed, partsIndex, _, isPart := rcvFeedParts(path, c)
	feedPath := partsFeed
	if !isPart {
		if isFeedPath(path, c) {
			feedPath = path
		} else {
			feedPath = archiveOwner(path, c)
		}
	}
	var stored obj
	if feedPath != "" {
		stored = parseJsonFeed(ctx.Files.Read(feedPath))
	}
	if !isKept(stored) {
		return nil
	}
	feed := NewKeptFeed(ctx, feedPath, stored)
	var found obj
	var address string
	if isPart {
		found, address = rcvKeptGet(feed, nil, &partsIndex)
	} else {
		found, address = rcvKeptGet(feed, id, nil)
	}
	if found == nil {
		return nil
	}
	idx := itemIndex(found)
	if idx == nil {
		return nil
	}
	index := *idx
	postId := rcvStr(itemId(found))
	thread := &CommentThreadResult{Path: feedPath, Feed: feed, Post: found, Index: index, Address: address, Parent: found, ParentAddress: address}
	levels := []CommentThreadLevel{}
	if isPart {
		// The comment feed that holds the comment, and above it those of its ancestors, up to the post's.
		for p := path; ; {
			doc := parseJsonFeed(ctx.Files.Read(p))
			f, i, answers, ok := rcvFeedParts(p, c)
			if doc == nil || !ok || f != feedPath || i != index || len(levels) >= MAX_DEPTH_LIMIT {
				return nil
			}
			parent := answers
			if parent == "" {
				parent = postId
			}
			levels = append([]CommentThreadLevel{{Path: p, Parent: parent, Doc: doc}}, levels...)
			if answers == "" {
				break
			}
			up, isStr := rcvDig(doc, "_pups", "inReplyTo").(string)
			if !isStr {
				return nil
			}
			u, upId := splitRef(up)
			if upId == nil || *upId != answers {
				return nil
			}
			if p = rcvStr(ownerStoragePath(u, c)); p == "" {
				return nil
			}
		}
		var comment obj
		for _, item := range rcvObjects(levels[len(levels)-1].Doc["items"]) {
			if s := itemId(item); s != nil && *s == *id {
				comment = item
			}
		}
		if comment == nil || !commentIdRe.MatchString(*id) {
			return nil
		}
		levels = append(levels, CommentThreadLevel{Path: rcvCommentFeedPath(feedPath, index, *id), Parent: *id})
		thread.Parent = comment
		thread.ParentAddress = publicUrl(path, c) + "#" + rawurlencode(*id)
	} else {
		levels = append(levels, CommentThreadLevel{Path: rcvCommentFeedPath(feedPath, index, ""), Parent: postId})
	}
	last := len(levels) - 1
	levels[last].Doc = parseJsonFeed(ctx.Files.Read(levels[last].Path))
	thread.Levels, thread.Depth = levels, len(levels)
	return thread
}

// threadFeed is the comment feed for comments on what thread answers.
func threadFeed(thread *CommentThreadResult) *CommentThreadLevel {
	return &thread.Levels[len(thread.Levels)-1]
}

// isCommentRef: is target, a URL with or without `#id`, in a comment feed of the owner? A comment on it would be a
// reply to a comment.
func isCommentRef(ctx *Ctx, target string) bool {
	url, _ := splitRef(target)
	path := rcvStr(ownerStoragePath(url, ctx.Config))
	if path == "" {
		return false
	}
	_, _, _, ok := rcvFeedParts(path, ctx.Config)
	return ok
}

// publishedComment is the comment id as published in answer to target, or nil.
func publishedComment(ctx *Ctx, target, id string) obj {
	thread := commentThread(ctx, target)
	if thread == nil {
		return nil
	}
	return commentIn(threadFeed(thread).Doc, id)
}

// commentIn is the comment id in a comment feed, or nil.
func commentIn(doc obj, id string) obj {
	for _, item := range asList(doc["items"]) {
		if s := itemId(item); s != nil && *s == id {
			return asObj(item)
		}
	}
	return nil
}

func isPublished(ctx *Ctx, target, id string) bool {
	return publishedComment(ctx, target, id) != nil
}

// isSameComment: is a comment as it would be republished from inboxItem the published one, apart from its dates,
// replies and reactions, and with exceptNotify also apart from `notifyReplies`?
func isSameComment(inboxItem obj, published obj, exceptNotify bool) bool {
	strip := func(c obj) string {
		c = asObj(deepCopy(c))
		delete(c, "date_published")
		delete(c, "date_modified")
		delete(c, "_reactions")
		// The server adds the feed and its title to the target when it publishes (setInReplyTo()).
		if source := asObj(c["_source"]); source != nil && source["inReplyTo"] != nil {
			if r := replyRef(source["inReplyTo"]); r != "" {
				source["inReplyTo"] = r
			} else {
				source["inReplyTo"] = nil
			}
		}
		if exceptNotify {
			delete(c, "_commenting")
		}
		setComments(c, nil)
		return canonical(c)
	}
	return strip(commentItem(inboxItem, "")) == strip(published)
}

// commentAddress is the address of the comment id in answer to target: its comment feed's URL + `#id`; "" if target
// can't be answered.
func commentAddress(ctx *Ctx, target, id string) string {
	if thread := commentThread(ctx, target); thread != nil {
		return publicUrl(threadFeed(thread).Path, ctx.Config) + "#" + rawurlencode(id)
	}
	return ""
}

// threadName is what the titles of comment feeds call the post, or "" if neither it nor its feed has a title.
func threadName(thread *CommentThreadResult) string {
	if title, _ := thread.Post["title"].(string); title != "" {
		return "“" + title + "”"
	}
	if feedTitle, ok := thread.Feed.Doc["title"].(string); ok {
		return "a post in “" + feedTitle + "”"
	}
	return ""
}

// newCommentFeed is a new comment feed, for the comments on what thread answers.
func newCommentFeed(ctx *Ctx, thread *CommentThreadResult) obj {
	c := ctx.Config
	post := thread.Post
	on := threadName(thread)
	var feedName string
	if thread.Depth == 1 {
		feedName = "Comments"
		if on != "" {
			feedName = "Comments on " + on
		}
	} else {
		feedName = "Replies to a comment"
		if by := firstAuthorName(thread.Parent); by != "" {
			feedName += " by " + by
		}
		if on != "" {
			feedName += " on " + on
		}
	}
	url := thread.Parent["url"]
	if s, ok := url.(string); !ok || !httpUrlRe.MatchString(s) {
		url = post["url"]
	}
	home := c.Me
	if s, ok := url.(string); ok && httpUrlRe.MatchString(s) {
		home = s
	}
	what := "The replies to "
	if thread.Depth == 1 {
		what = "The comments on "
	}
	doc := obj{
		"version":       JSON_FEED_VERSION,
		"title":         feedName,
		"home_page_url": home,
		"feed_url":      publicUrl(threadFeed(thread).Path, c),
		"user_comment": what + thread.ParentAddress + " that the owner approved, " +
			"republished by a Personal Upload Server (PUPS) following " + FEED_SPEC + " and https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md.",
		"_pups": obj{"about": FEED_SPEC, "pupsControlled": true, "inReplyTo": thread.ParentAddress},
		"items": []any{},
	}
	// As the archives of a restricted feed.
	markAccess(doc, thread.Feed.Restricted())
	return doc
}

// firstAuthorName is the name of an item's first author, or "".
func firstAuthorName(item obj) string {
	if authors := asList(item["authors"]); len(authors) > 0 {
		return str(asObj(authors[0])["name"])
	}
	return ""
}

// commentItem is the comment as republished (Feed Submissions "What is republished"), from its inbox item: the title,
// the content as the inbox keeps it (Comment HTML) and the Markdown it came from, the author's name, link and
// verified account, its date, `_source.inReplyTo`, and `_commenting.notifyReplies` if its author opted out of reply
// mentions. Its id is the guid of the submission. With `republish: "summary"` (mode, by default ("") what the author
// agreed to), the content is an abstract: the plain text, cut off after 150 characters, as `content_text`; `url`
// links to the full text.
func commentItem(inboxItem obj, mode string) obj {
	html := str(inboxItem["content_html"])
	if cut := strings.Index(html, `<p class="without-extension-actions">`); cut >= 0 {
		html = html[:cut]
	}
	if mode == "" {
		mode = "full"
		if r := rcvDig(inboxItem, "_pups", "republish"); r != nil {
			mode = str(r)
		}
	}
	summary := mode == "summary"
	source := obj{"about": SOURCE_ABOUT, "inReplyTo": rcvDig(inboxItem, "_inbox", "target")}
	if account := rcvDig(inboxItem, "_source", "accounts", "socialspec"); rcvTruthy(account) {
		source["accounts"] = obj{"socialspec": account}
	}
	if markdown := rcvDig(inboxItem, "_source", "markdown"); !summary && markdown != nil {
		source["markdown"] = markdown
	}
	out := obj{"id": inboxItem["id"], "_source": source}
	for _, k := range []string{"url", "title", "authors"} {
		if v := inboxItem[k]; v != nil {
			out[k] = v
		}
	}
	if summary {
		out["content_text"] = sanitized(visibleText(html, false), SUMMARY_CHARS)
	} else {
		out["content_html"] = html
	}
	if d := rcvDig(inboxItem, "_inbox", "postDate"); d != nil {
		out["date_published"] = d
	} else if d := inboxItem["date_published"]; d != nil {
		out["date_published"] = d
	}
	if rcvDig(inboxItem, "_commenting", "notifyReplies") == false {
		out["_commenting"] = obj{"about": COMMENTING_ABOUT, "notifyReplies": false}
	}
	return rcvClone(out).(obj)
}

// setInReplyTo turns the target in a comment's `_source.inReplyTo` into JSON Feed Source's object form, with the feed
// that holds what it answers (the target without its `#id`) and a title, which a reader shows as "In reply to …": for a
// comment on a post, the title of the post's feed; for a reply, the title of the comment it answers, if it has one,
// else none, so that the reader names it. The comment's content is left as it is: `inReplyTo` alone says what it
// answers.
func setInReplyTo(comment obj, thread *CommentThreadResult) {
	source := asObj(comment["_source"])
	target, ok := source["inReplyTo"].(string)
	if !ok {
		return
	}
	named := thread.Feed.Doc["title"]
	if thread.Depth > 1 {
		named = thread.Parent["title"]
	}
	feedUrl, _ := splitRef(target)
	ref := obj{"value": target, "feedUrl": feedUrl}
	if title, _ := named.(string); title != "" {
		ref["feedTitle"] = title
	}
	source["inReplyTo"] = ref
}

// commentCounts are the counts of a comment feed for `_source.comments` (JSON Feed Source): its items, and with all
// replies to them, as far as the items say.
func commentCounts(doc obj) (count, total int64) {
	items := asList(doc["items"])
	for _, item := range items {
		total++
		if o := asObj(item); o != nil {
			if c := commentsOf(o); c != nil {
				if t, ok := asInt(c["total"]); ok {
					total += t
				} else {
					n, _ := asInt(c["count"])
					total += n
				}
			}
		}
	}
	return int64(len(items)), total
}

// writeThread writes the comment feeds of a thread after the deepest one changed, from the bottom up: each one, or
// its deletion when it is empty, then the counts of the item it answers in the level above, and last the post's. A
// comment without replies has `{count: 0, total: 0}` while it can get replies, at a depth below the policy's
// `maxDepth`. Under the storage lock.
func writeThread(ctx *Ctx, thread *CommentThreadResult) {
	c := ctx.Config
	maxDepth := maxDepthOf(commentPolicyOf(thread.Feed)["maxDepth"])
	levels := thread.Levels
	for k := len(levels) - 1; k >= 0; k-- {
		l := levels[k]
		count, total := commentCounts(l.Doc)
		if count > 0 {
			text := jsonPretty(l.Doc)
			checkQuota(ctx, map[string]string{l.Path: text})
			ctx.Files.Write(l.Path, text)
		} else if ctx.Files.Stat(l.Path) != nil {
			ctx.Files.Delete(l.Path)
		}
		url := publicUrl(l.Path, c)
		if k == 0 {
			thread.Feed.SetCommentCounts(l.Parent, url, count, total)
			thread.Feed.Commit()
		} else {
			for _, item := range rcvObjects(levels[k-1].Doc["items"]) {
				if id := itemId(item); id == nil || *id != l.Parent {
					continue
				}
				switch {
				case count > 0:
					setComments(item, obj{"feedUrl": url, "count": count, "total": total})
				case k < maxDepth:
					setComments(item, obj{"count": 0, "total": 0})
				default:
					setComments(item, nil)
				}
			}
		}
		Log.Event("comments.written", "path", l.Path, "count", count)
	}
}

// publishComment publishes an approved comment in the comment feed of the post or comment it answers, or replaces it
// there (an approved edit), and updates the counts up to the post. It is published as its author agreed: in full, or
// as an abstract if either the submission or the feed now says `summary`. Returns the comment's address (the comment
// feed's URL + `#id`) and the comment as published (pups-php's `built`). Panics 409 if the post or the comment it
// answers is gone, its feed isn't kept by this server or doesn't publish comments anymore, or the post has as many
// comments, on all levels, as its policy allows.
func publishComment(ctx *Ctx, inboxItem obj) (string, obj) {
	var built obj
	url := lockedFiles(ctx.Files, func() string {
		thread := commentThread(ctx, str(rcvDig(inboxItem, "_inbox", "target")))
		if thread == nil {
			fail(409, "conflict", "What the comment answers doesn't exist anymore, or its feed isn't kept by this server.")
		}
		now, _ := rcvDig(thread.Feed.Doc, "_submissions", "republish").(string)
		if !contains(PUBLISHING, now) {
			fail(409, "conflict", "The feed doesn't publish comments anymore.")
		}
		policy := commentPolicyOf(thread.Feed)
		maxDepth := maxDepthOf(policy["maxDepth"])
		if thread.Depth > maxDepth {
			fail(409, "max-depth", "The feed doesn't take replies this deep anymore.")
		}
		level := len(thread.Levels) - 1
		if thread.Levels[level].Doc == nil {
			thread.Levels[level].Doc = newCommentFeed(ctx, thread)
		}
		doc := thread.Levels[level].Doc
		mode := ""
		if now == "summary" {
			mode = "summary"
		}
		comment := commentItem(inboxItem, mode)
		built = comment
		setInReplyTo(comment, thread)
		var open obj
		if thread.Depth < maxDepth {
			open = obj{"count": 0, "total": 0}
		}
		id := str(comment["id"])
		items := asList(doc["items"])
		at := -1
		for p, item := range items {
			if s := itemId(item); s != nil && *s == id {
				at = p
			}
		}
		if at >= 0 && isDeletedComment(asObj(items[at])) {
			fail(409, "conflict", "The comment was deleted.")
		}
		if at < 0 {
			if isDeletedComment(thread.Parent) {
				fail(409, "conflict", "What the comment answers was deleted.")
			}
			limit, ok := asInt(policy["commentLimit"])
			if !ok {
				limit = COMMENT_POLICY_LIMIT
			}
			if _, total := commentCounts(thread.Levels[0].Doc); total >= limit {
				fail(409, "comment-limit", fmt.Sprintf("The post has %d comments, as many as the feed allows.", limit))
			}
			setComments(comment, open)
			doc["items"] = append([]any{comment}, items...)
		} else {
			// An edit keeps the date of publication, the replies (Feed Submissions "Edits and deletes") and the
			// reactions.
			old := asObj(items[at])
			if d, ok := old["date_published"].(string); ok {
				comment["date_published"] = d
			}
			if comments := commentsOf(old); comments != nil {
				setComments(comment, comments)
			} else {
				setComments(comment, open)
			}
			setReactions(comment, asObj(old["_reactions"]))
			oldWithout := obj{}
			for k, v := range old {
				if k != "date_modified" {
					oldWithout[k] = v
				}
			}
			if canonical(comment) != canonical(oldWithout) {
				comment["date_modified"] = isoTime(ctx.Now())
			} else if d, ok := old["date_modified"]; ok && d != nil {
				comment["date_modified"] = d
			}
			items[at] = comment
		}
		writeThread(ctx, thread)
		return publicUrl(thread.Levels[level].Path, ctx.Config) + "#" + rawurlencode(id)
	})
	return url, built
}

// isDeletedComment is whether an item is the stub of a deleted comment: see unpublishComment().
func isDeletedComment(item obj) bool {
	deleted, _ := asObj(item["_pups"])["deleted"].(bool)
	return deleted
}

// deletedStub is what stays of a deleted comment with replies: its place in the thread, without its content, author and
// link.
func deletedStub(ctx *Ctx, item obj) obj {
	source := obj{"about": SOURCE_ABOUT}
	if ref := asObj(item["_source"])["inReplyTo"]; ref != nil {
		source["inReplyTo"] = ref
	}
	stub := obj{
		"id":             item["id"],
		"content_html":   "<p><em>This comment was deleted.</em></p>",
		"date_published": item["date_published"],
		"date_modified":  isoTime(ctx.Now()),
		"authors":        []any{obj{"name": "[deleted]"}},
		"_source":        source,
		"_commenting":    obj{"about": COMMENTING_ABOUT, "allowComments": false},
		"_pups":          obj{"about": FEED_SPEC, "deleted": true},
	}
	setComments(stub, commentsOf(item))
	return stub
}

// UnpublishCommentResult is a comment that unpublishComment() deleted, as it was, and its address.
type UnpublishCommentResult struct {
	Item    obj
	Address string
}

// unpublishComment deletes a published comment from the comment feed of what it answers, target, and updates the counts
// up to the post. One with replies is replaced with a stub, so that the replies stay. One without is removed, and so are
// the stubs above it that have no other replies. Returns the comment as it was; nil if it wasn't there or was deleted
// already.
func unpublishComment(ctx *Ctx, target, id string) *UnpublishCommentResult {
	return lockedFiles(ctx.Files, func() *UnpublishCommentResult {
		thread := commentThread(ctx, target)
		if thread == nil {
			return nil
		}
		level := threadFeed(thread)
		comment := commentIn(level.Doc, id)
		if comment == nil || isDeletedComment(comment) {
			return nil
		}
		var path string
		var replies obj
		if commentIdRe.MatchString(id) {
			path = rcvCommentFeedPath(thread.Path, thread.Index, id)
			replies = parseJsonFeed(ctx.Files.Read(path))
		}
		if len(asList(replies["items"])) > 0 {
			// The comment feed of the replies names the comment's author, link and title.
			replies["title"] = "Replies to a deleted comment"
			if on := threadName(thread); on != "" {
				replies["title"] = "Replies to a deleted comment on " + on
			}
			replies["home_page_url"] = ctx.Config.Me
			if s, ok := thread.Post["url"].(string); ok && httpUrlRe.MatchString(s) {
				replies["home_page_url"] = s
			}
			for _, reply := range rcvObjects(replies["items"]) {
				if ref := asObj(asObj(reply["_source"])["inReplyTo"]); ref != nil {
					delete(ref, "feedTitle")
				}
			}
			text := jsonPretty(replies)
			checkQuota(ctx, map[string]string{path: text})
			ctx.Files.Write(path, text)
			items := asList(level.Doc["items"])
			for i, item := range items {
				if s := itemId(asObj(item)); s != nil && *s == id {
					items[i] = deletedStub(ctx, comment)
				}
			}
		} else {
			gone := id
			for k := len(thread.Levels) - 1; k >= 0; k-- {
				l := thread.Levels[k]
				kept := []any{}
				for _, item := range asList(l.Doc["items"]) {
					if s := itemId(item); s == nil || *s != gone {
						kept = append(kept, item)
					}
				}
				l.Doc["items"] = kept
				if len(kept) > 0 || k == 0 || !isDeletedComment(commentIn(thread.Levels[k-1].Doc, l.Parent)) {
					break
				}
				gone = l.Parent
			}
		}
		writeThread(ctx, thread)
		// Its reactions go with it (Reactions "Reactions on the server").
		dropCommentReactions(ctx, thread.Path, thread.Index, []string{id})
		return &UnpublishCommentResult{comment, publicUrl(level.Path, ctx.Config) + "#" + rawurlencode(id)}
	})
}

// --- Comment feed paths and kept items (archive.go) in the forms used here ---------------------------------------

// rcvFeedParts are commentFeedParts(): the feed file, the post's index and the comment id ("" for a post's comment
// feed), and whether path is a comment feed at all.
func rcvFeedParts(path string, c *Config) (feed string, index int64, commentId string, ok bool) {
	p := commentFeedParts(path, c)
	if p == nil {
		return "", 0, "", false
	}
	return p.Feed, p.Index, rcvStr(p.CommentID), true
}

// rcvCommentFeedPath is commentFeedPath(); commentId "" for the post's comment feed.
func rcvCommentFeedPath(feedPath string, index int64, commentId string) string {
	if commentId == "" {
		return commentFeedPath(feedPath, index, nil)
	}
	return commentFeedPath(feedPath, index, &commentId)
}

// rcvKeptGet is KeptFeed.Get(): an item by its id or its index, in any archive, and its address; nil if there is none.
func rcvKeptGet(feed *KeptFeed, id *string, index *int64) (obj, string) {
	r := feed.Get(id, index)
	if r == nil {
		return nil, ""
	}
	return r.Item, r.Address
}
