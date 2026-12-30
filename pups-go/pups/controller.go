package pups

// The Personal Upload Server in Go: routing, error handling and sending the response. The server (server.go)
// calls ServeHTTP; the tests call handle() directly.

import (
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// OWNER_PAGES are paths (relative to the base) that are never CORS-enabled: the owner pages and their assets.
var OWNER_PAGES = []string{"/pups/", "/pups/homepage", "/oauth/authorize", "/pups/apps", "/pups/comment-settings", "/pups/feed-settings", "/pups/backup-settings", "/pups/sign-in", "/pups/server", "/pups/setup", "/pups/inbox/dismiss", "/pups/inbox/approve", "/pups/inbox/reject", "/pups/assets/sun.svg", "/pups/assets/owner.css", "/pups/assets/owner.js"}

// handle handles one request. Never panics.
func handle(req *Request, ctx *Ctx) (res *Response) {
	c := ctx.Config
	ctx.reset()
	abs := req.Path()
	b := c.BasePath
	// The path relative to the base, or nil if the request is outside it (/.well-known/ in a folder installation).
	var rel *string
	switch {
	case b == "":
		rel = &abs
	case abs == b:
		r := "/"
		rel = &r
	case strings.HasPrefix(abs, b+"/"):
		r := abs[len(b):]
		rel = &r
	}
	ownerPage := rel != nil && contains(OWNER_PAGES, *rel)
	func() {
		defer func() {
			if r := recover(); r != nil {
				res = serverError(req, r)
			}
		}()
		ensureIdentityLink(ctx)
		ensureMentionLink(ctx)
		ensureEncryption(ctx)
		ensureProfileType(ctx)
		ensurePagesRel(ctx)
		ensurePostUrlTemplate(ctx)
	}()
	if res != nil {
		return res
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				if e, ok := r.(*HttpError); ok {
					res = errorResponse(e)
				} else {
					res = serverError(req, r)
				}
			}
		}()
		if req.Method == "OPTIONS" && !ownerPage {
			res = preflight()
		} else if res = dispatch(req, abs, rel, ctx); res == nil {
			fail(404, "not_found", "Not found")
		}
	}()
	if !ownerPage {
		res.Set(corsHeaders())
	} else if ctx.PageSession != nil && req.Header(PAGE_HEADER) != nil {
		res.Set(H{PAGE_HEADER: pageSessionToken(ctx, *ctx.PageSession)})
	}
	if strings.HasPrefix(c.Origin, "https:") {
		res.Set(H{"Strict-Transport-Security": "max-age=31536000"})
	}
	return res
}

func serverError(req *Request, r any) *Response {
	err := errorOf(r)
	Log.Event("error", "url", req.Target, "error", err.Error())
	return jsonResponse(obj{"error": "server_error", "message": "Internal server error"}, 500).NoteError("server_error", err.Error())
}

var themeRe = regexp.MustCompile(`^/pups/assets/themes/(.+)\.jpg$`)

func dispatch(req *Request, abs string, rel *string, ctx *Ctx) *Response {
	c := ctx.Config
	m := req.Method
	if m == "HEAD" {
		m = "GET"
	}
	// Served at the domain root, also in a folder installation.
	if abs == HOST_META_PATH && m == "GET" {
		return hostMetaDocument(ctx)
	}
	if abs == OAUTH_METADATA_PATH && m == "GET" {
		return jsonDocument(oauthMetadata(c))
	}
	if rel == nil {
		return fileRoutes(req, abs, rel, ctx)
	}
	get := func(f func() *Response) *Response {
		if m == "GET" {
			return f()
		}
		return nil
	}
	switch r := *rel; r {
	case "/pups/":
		return get(func() *Response { return startPage(ctx) })
	case "/pups/homepage":
		return homepageEndpoint(req, ctx)
	case CONFIG_PATH:
		return get(func() *Response { return jsonDocument(configDocument(c, ctx.State.Owner() != nil)) })
	case "/oauth/authorize":
		return htmlErrors(c, func() *Response {
			switch m {
			case "GET":
				return authorize(req, ctx)
			case "POST":
				return decide(req, ctx)
			}
			return errorPage(c, "Method not allowed", "Use GET or POST.", 405)
		})
	case "/oauth/token":
		return token(req, ctx)
	case "/oauth/revoke":
		return revoke(req, ctx)
	case JWKS_PATH:
		return jwksEndpoint(req, ctx)
	case "/pups/setup":
		return setupEndpoint(req, ctx)
	case "/pups/apps":
		return appsEndpoint(req, ctx)
	case "/pups/comment-settings":
		if c.Comments {
			return commentsEndpoint(req, ctx)
		}
		return nil
	case "/pups/feed-settings":
		return feedsEndpoint(req, ctx)
	case "/pups/backup-settings":
		return backupEndpoint(req, ctx)
	case HUB_PATH:
		return hubEndpoint(req, ctx)
	case "/pups/sign-in":
		return signInEndpoint(req, ctx)
	case "/pups/server":
		return serverEndpoint(req, ctx)
	case "/pups/host-meta":
		return hostMetaEndpoint(req, ctx)
	case "/pups/probe":
		return probeEndpoint(req)
	case "/pups/post":
		if c.PostFallback {
			return postEndpoint(req, ctx)
		}
		return nil
	case "/pups/assets/sun.svg", "/pups/assets/owner.css", "/pups/assets/owner.js":
		return asset(r[13:])
	case "/pups/mention":
		return mentionEndpoint(req, ctx)
	case "/pups/comments":
		return commentEndpoint(req, ctx)
	case "/pups/inbox/action":
		return inboxActionEndpoint(req, ctx)
	case "/pups/inbox/dismiss":
		return htmlErrors(c, func() *Response { return dismissPage(req, ctx, "") })
	case "/pups/inbox/approve":
		return htmlErrors(c, func() *Response { return dismissPage(req, ctx, "approve") })
	case "/pups/inbox/reject":
		return htmlErrors(c, func() *Response { return dismissPage(req, ctx, "reject") })
	}
	if strings.HasPrefix(*rel, "/pups/comments/status/") {
		return commentStatusEndpoint(req, (*rel)[22:], ctx)
	}
	if t := themeRe.FindStringSubmatch(*rel); t != nil {
		return get(func() *Response { return themeThumbnail(t[1]) })
	}
	if m == "GET" {
		if home := homepageRoute(req, *rel, ctx); home != nil {
			return home
		}
	}
	return fileRoutes(req, abs, rel, ctx)
}

func asset(name string) *Response {
	types := map[string]string{"sun.svg": "image/svg+xml", "owner.js": "text/javascript; charset=utf-8", "owner.css": "text/css; charset=utf-8"}
	return newResponse(200, H{"Content-Type": types[name], "Cache-Control": "public, max-age=86400", "X-Content-Type-Options": "nosniff"},
		string(sharedFile("assets/"+name)))
}

// emit sends a response. Returns the number of body bytes sent.
func emit(res *Response, req *Request, w http.ResponseWriter) int64 {
	hdr := w.Header()
	for k, v := range res.Headers() {
		hdr.Set(k, v)
	}
	if res.File == nil {
		hdr.Set("Content-Length", strconv.Itoa(len(res.Body)))
	} else if !res.Has("Content-Length") {
		hdr.Set("Content-Length", strconv.FormatInt(res.File.Length, 10))
	}
	w.WriteHeader(res.Status)
	if req.Method == "HEAD" {
		return 0
	}
	if res.File == nil {
		n, _ := io.WriteString(w, res.Body)
		return int64(n)
	}
	f, err := os.Open(res.File.Path)
	if err != nil {
		return 0
	}
	defer f.Close()
	if _, err := f.Seek(res.File.Offset, io.SeekStart); err != nil {
		return 0
	}
	n, _ := io.CopyN(w, f, res.File.Length)
	return n
}

// Handler serves an installation.
type Handler struct {
	Ctx *Ctx
}

func (hd *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	headers := map[string]string{}
	for k, v := range r.Header {
		headers[strings.ToLower(k)] = strings.Join(v, ", ")
	}
	if r.ContentLength >= 0 && r.Header.Get("Content-Length") == "" && r.ContentLength > 0 {
		headers["content-length"] = strconv.FormatInt(r.ContentLength, 10)
	}
	if r.Host != "" {
		headers["host"] = r.Host
	}
	req := NewRequest(r.Method, r.RequestURI, headers, r.Body)
	ctx := hd.Ctx.ForRequest()
	res := handle(req, ctx)
	out := emit(res, req, w)
	Log.Event("http", "method", req.Method, "url", req.Target, "status", res.Status, "ms", time.Since(start).Milliseconds(),
		"in", req.Header("content-length"), "out", out, "error", nonEmpty(res.Error), "ua", req.Header("user-agent"))
	// Webmentions are checked, WebSub subscriptions verified and their pings sent after the response, as they mean
	// requests to other servers.
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	afterResponse(ctx)
}

// afterResponse does the work that a request left for after its response.
func afterResponse(ctx *Ctx) {
	pings := websubPending(ctx)
	if !ctx.WorkPending && len(ctx.AfterResponse) == 0 && !pings {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			Log.Event("error", "error", "after the response: "+errorOf(r).Error())
		}
	}()
	for _, fn := range ctx.AfterResponse {
		fn()
	}
	if ctx.WorkPending {
		Log.Event("mention.worker", "done", processQueue(ctx))
	}
	if pings {
		websubWork(ctx, 50.0)
	}
}

// nonEmpty is s, or nil if it is empty.
func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
