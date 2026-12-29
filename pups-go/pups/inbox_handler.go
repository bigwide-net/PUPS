package pups

// Dismissing, approving and rejecting inbox items: the feed actions that readers send (POST /pups/inbox/action,
// with `do=approve` for Approve, `do=reject` for Reject), and, for readers without actions, the pages that the
// fallback links open (/pups/inbox/dismiss, /pups/inbox/approve, /pups/inbox/reject), where the owner confirms. All
// are authorized by the inbox's capability key, which only apps that can read the private inbox know.

// dismissItem removes an item from the inbox. A comment that could have been approved is rejected: its status page
// says so (Feed Submissions `moderation-rejected`). Returns whether the item was there.
func dismissItem(ctx *Ctx, id, via string) bool {
	item := findInboxItem(ctx, id)
	removed := removeInboxItem(ctx, id)
	if item != nil && isApprovable(item) {
		writeStatus(ctx, id, obj{"status": "failure", "code": "moderation-rejected", "text": "The owner didn't approve the comment."})
	}
	Log.Event("inbox.dismissed", "id", id, "removed", removed, "via", via)
	return removed
}

// approveItem publishes a comment from the inbox in its post's comment feed (comments.go), removes it from the inbox,
// tells its author on the status page, and queues the mentions to those it answers or names (sender.go). Returns the
// comment's address. Panics 404 if the item isn't in the inbox, 409 if it can't be approved.
func approveItem(ctx *Ctx, id, via string) string {
	item := findInboxItem(ctx, id)
	if item == nil {
		fail(404, "not_found", "The comment is not in your inbox anymore.")
	}
	if !isApprovable(item) {
		fail(409, "conflict", "This item can't be approved.")
	}
	target := str(rcvDig(item, "_inbox", "target"))
	before := publishedComment(ctx, target, id)
	url, after := publishComment(ctx, item)
	var answered obj
	if thread := commentThread(ctx, target); thread != nil {
		answered = thread.Parent
	}
	queueMentions(ctx, []MentionChange{{Address: url, Before: before, After: after, Answered: answered}})
	removeInboxItem(ctx, id)
	pubDate := rcvDig(item, "_inbox", "postDate")
	if pubDate == nil {
		pubDate = item["date_published"]
	}
	writeStatus(ctx, id, obj{"status": "success", "pubDate": pubDate, "pubUrl": url})
	Log.Event("inbox.approved", "id", id, "url", url, "via", via)
	return url
}

// rejectItem removes a comment that auto-moderation published, and the replies to it, from the comment feeds
// (withdrawComment()), removes it from the inbox, and tells its author on the status page (Feed Submissions
// `moderation-rejected`). Returns whether the comment was still published. Panics 404 if the item isn't in the
// inbox, 409 if it can't be rejected.
func rejectItem(ctx *Ctx, id, via string) bool {
	item := findInboxItem(ctx, id)
	if item == nil {
		fail(404, "not_found", "The comment is not in your inbox anymore.")
	}
	if !isRejectable(item) {
		fail(409, "conflict", "This item can't be rejected.")
	}
	removed := withdrawComment(ctx, str(rcvDig(item, "_inbox", "target")), id)
	removeInboxItem(ctx, id)
	writeStatus(ctx, id, obj{"status": "failure", "code": "moderation-rejected", "text": "The owner removed the comment."})
	Log.Event("inbox.rejected", "id", id, "removed", len(removed), "via", via)
	return len(removed) > 0
}

// inboxActionEndpoint is POST /pups/inbox/action?id=…&key=… (Feed Actions "Performing an action").
func inboxActionEndpoint(req *Request, ctx *Ctx) (res *Response) {
	if req.Method != "POST" {
		panic(methodNotAllowed("POST, OPTIONS"))
	}
	q := req.Query()
	if !isInboxKey(ctx, field(q, "key")) {
		return jsonResponse(obj{"message": "This action is no longer valid."}, 403).NoteError("forbidden", "wrong inbox key")
	}
	id := rcvStr(field(q, "id"))
	if id == "" {
		if body, ok := req.ReadBody(LimitJSONBytes); ok {
			v, _ := jsonDecode(body)
			id = str(asObj(v)["id"])
		}
	}
	if !isRefId(id) {
		fail(400, "invalid_request", "id is missing or invalid")
	}
	noStore := H{"Cache-Control": "no-store"}
	defer func() {
		if r := recover(); r != nil {
			switch e := r.(type) {
			case *ForeignInbox:
				res = jsonResponse(obj{"message": e.Message}, 409).NoteError("conflict", e.Message)
			case *HttpError:
				res = jsonResponse(obj{"message": e.Message}, e.Status).NoteError(e.Code, e.Message)
			default:
				panic(r)
			}
		}
	}()
	switch rcvStr(field(q, "do")) {
	case "approve":
		url := approveItem(ctx, id, "action")
		return jsonResponse(obj{"message": "Published", "actions": []any{obj{"type": "display", "text": "Comment published.", "url": url}}}, 200, noStore)
	case "reject":
		rejectItem(ctx, id, "action")
		return jsonResponse(obj{"message": "Rejected", "actions": []any{obj{"type": "display", "text": "Comment rejected and removed."}}}, 200, noStore)
	}
	// Idempotent: dismissing a dismissed item dismisses it.
	dismissItem(ctx, id, "action")
	return jsonResponse(obj{"message": "Removed from your inbox", "actions": []any{obj{"type": "display", "text": "Dismissed"}}}, 200, noStore)
}

// dismissPage is the page of the fallback links: GET shows the item and a button, POST dismisses, approves or
// rejects it (Feed Actions: a link never acts by itself). do is "approve", "reject", or "" or "dismiss" to dismiss. The
// values shown come from the inbox file, which apps with access may write: they are cut to sensible lengths.
func dismissPage(req *Request, ctx *Ctx, do string) (res *Response) {
	if do == "" {
		do = "dismiss"
	}
	c := ctx.Config
	params := req.Query()
	if req.Method == "POST" {
		params = req.Form()
	}
	id := field(params, "id")
	key := field(params, "key")
	if !isInboxKey(ctx, key) || !isRefId(rcvStr(id)) {
		return errorPage(c, "Link not valid", "This link is not valid, or it is outdated.", 403)
	}
	var item obj
	if e := try[*ForeignInbox](func() { res, item = dismissAction(req, ctx, do, *id) }); e != nil {
		return errorPage(c, "Inbox not available", e.Message, 409)
	}
	if res != nil {
		return res
	}
	if item == nil {
		return page(c, "Not in your inbox", "<h1>Not in your inbox</h1>\n"+status("The item is not in your inbox anymore."))
	}
	if do == "approve" && !isApprovable(item) {
		return errorPage(c, "Not published", "This item can't be approved.", 409)
	}
	if do == "reject" && !isRejectable(item) {
		return errorPage(c, "Not rejected", "This item can't be rejected.", 409)
	}
	what := map[string]string{"submission": "comment", "reply": "reply"}[str(rcvDig(item, "_inbox", "type"))]
	if isRejectable(item) {
		what = "comment"
	} else if what == "" {
		what = "mention"
	}
	verb, question := "Dismiss", "Dismiss this "+what+"?"
	switch do {
	case "approve":
		verb, question = "Publish Comment", "Publish this "+what+"?"
	case "reject":
		verb, question = "Reject Comment", "Reject this "+what+"?"
	}
	from := ""
	if author := firstAuthorName(item); rcvTruthy(author) {
		from = "From <strong>" + h(visible(rcvCut(author, 100))) + "</strong>"
		if account := rcvDig(item, "_source", "accounts", "socialspec"); rcvTruthy(account) {
			from += " (" + h(visible(rcvCut(str(account), LimitShort))) + ")"
		}
		from += ", "
	}
	intro := ""
	if do == "reject" {
		intro = "<p>It was published without your review. Rejecting removes it, and the replies to it, from your site, and tells its author that you rejected it.</p>\n"
	}
	title := ""
	if t := item["title"]; t != nil {
		title = "<p><strong>" + h(visible(rcvCut(str(t), 500))) + "</strong></p>"
	}
	excerpt := sanitized(visibleText(FALLBACK.ReplaceAllString(str(item["content_html"]), ""), false), 300)
	return page(c, question, "<h1>"+h(question)+"</h1>\n"+intro+"<p>"+from+"source <code>"+h(visible(rcvCut(str(rcvDig(item, "_inbox", "source")), LimitURL)))+"</code></p>\n"+
		title+`
<blockquote>`+h(excerpt)+`</blockquote>
<form method="post">
<input type="hidden" name="id" value="`+h(*id)+`">
<input type="hidden" name="key" value="`+h(*key)+`">
<p><button type="submit">`+verb+`</button></p>
</form>`)
}

// dismissAction does what a POST to the fallback pages asks, and is its page; for a GET or HEAD, the page is nil and
// the item is the one to show (nil if it isn't in the inbox). Panics with ForeignInbox.
func dismissAction(req *Request, ctx *Ctx, do, id string) (*Response, obj) {
	c := ctx.Config
	switch {
	case req.Method == "POST" && do == "approve":
		var url string
		if e := try[*HttpError](func() { url = approveItem(ctx, id, "page") }); e != nil {
			return errorPage(c, "Not published", e.Message, e.Status), nil
		}
		return page(c, "Comment published", "<h1>Comment published</h1>\n"+status("The comment is published.")+"\n<p><a href=\""+h(url)+"\">"+h(visible(url))+"</a></p>"), nil
	case req.Method == "POST" && do == "reject":
		var removed bool
		if e := try[*HttpError](func() { removed = rejectItem(ctx, id, "page") }); e != nil {
			return errorPage(c, "Not rejected", e.Message, e.Status), nil
		}
		text := "The comment was not published anymore."
		if removed {
			text = "The comment was removed from your site."
		}
		return page(c, "Comment rejected", "<h1>Comment rejected</h1>\n"+status(text)), nil
	case req.Method == "POST":
		text := "The item was not in your inbox anymore."
		if dismissItem(ctx, id, "page") {
			text = "The item was removed from your inbox."
		}
		return page(c, "Dismissed", "<h1>Dismissed</h1>\n"+status(text)), nil
	case req.Method != "GET" && req.Method != "HEAD":
		return errorPage(c, "Method not allowed", "Use GET or POST.", 405), nil
	}
	return nil, findInboxItem(ctx, id)
}
