package pups

// The upload API (RFC-6 "Upload API"): PUT and DELETE with preconditions, the POST fallback, and reads of uploaded
// files with ETags, conditional and range requests, also of private files.

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func invalidToken(message string) *HttpError {
	return httpError(401, "invalid_token", message, H{"WWW-Authenticate": `Bearer error="invalid_token"`})
}

var bearerRe = regexp.MustCompile(`(?i)^Bearer\s+([A-Za-z0-9\-._~+/]+=*)$`)

// authenticate authenticates the bearer token from the Authorization header (never from the URL or the body). With
// write, also counts the request against the per-grant write rate limit.
func authenticate(req *Request, ctx *Ctx, write bool) Grant {
	auth := req.HeaderValue("authorization")
	m := bearerRe.FindStringSubmatch(auth)
	if len(auth) > LimitHeader || m == nil {
		panic(invalidToken("A bearer token is required"))
	}
	var writes int64
	if write {
		writes = ctx.Config.WritesPerMinute
	}
	r := ctx.State.Authenticate(m[1], writes)
	if r == nil {
		Log.Event("api.invalid-token", "token", fps(m[1]), "url", req.Target)
		panic(invalidToken("The access token is invalid, expired or revoked"))
	}
	if r.RateLimited {
		Log.Event("api.rate-limited", "client", r.Grant.ClientID, "grant", r.Grant.ID)
		fail(429, "rate_limited", "Too many writes; slow down", H{"Retry-After": "60"})
	}
	return r.Grant
}

// requireScope panics 403 unless a write scope of the grant covers the path (or, with read, a read scope does too).
func requireScope(grant Grant, path string, read bool) {
	prefixes := writePrefixes(grant.Scope)
	if read {
		prefixes = readPrefixes(grant.Scope)
	}
	for _, prefix := range prefixes {
		if covers(prefix, path) {
			return
		}
	}
	fail(403, "insufficient_scope", "The path is outside the granted scope", H{"WWW-Authenticate": `Bearer error="insufficient_scope"`})
}

func etagMatches(header, etag string) bool {
	for _, x := range strings.Split(header, ",") {
		x = strings.TrimPrefix(strings.TrimSpace(x), "W/")
		if x == "*" || x == etag {
			return true
		}
	}
	return false
}

// writeFile is the PUT or DELETE of a file (RFC-6 "Upload API"). rawPath is percent-encoded and relative to
// storage_base, starting with `/`. Shared by the direct API and the POST fallback.
func writeFile(req *Request, method, rawPath string, ctx *Ctx) *Response {
	c := ctx.Config
	grant := authenticate(req, ctx, true)
	path := parsePath(rawPath, c)
	requireScope(grant, path, false)
	ifMatch := reqHeader(req, "if-match")
	ifNoneMatch := reqHeader(req, "if-none-match")
	files := ctx.Files
	if owner := keptFileOwner(path, c); owner != "" && isKeptFile(ctx, owner) {
		fail(403, "forbidden", fmt.Sprintf("This server writes the archives and comment feeds of %s (RFC-7). Change its items with PUT or POST of %s.", owner, owner))
	}

	if method == "DELETE" {
		return lockedFiles(files, func() *Response {
			existing := files.Stat(path)
			if existing == nil {
				fail(404, "not_found", "The file does not exist")
			}
			if ifMatch != nil && !etagMatches(*ifMatch, existing.ETag) {
				fail(412, "precondition_failed", "The file has changed")
			}
			deleteRestrictedFiles(ctx, path)
			files.Delete(path)
			Log.Event("file.deleted", "client", grant.ClientID, "grant", grant.ID, "path", path, "ifMatch", ifMatch, "etag", existing.ETag)
			return newResponse(204, nil, "")
		})
	}

	// Check the type and the size before storing a single byte.
	contentType := reqHeader(req, "content-type")
	t := checkUploadType(path, contentType)
	tooLarge := httpError(413, "too_large", fmt.Sprintf("Files may be at most %d bytes", c.MaxUploadBytes))
	if n, _ := strconv.ParseInt(strings.TrimSpace(req.HeaderValue("content-length")), 10, 64); n > c.MaxUploadBytes {
		panic(tooLarge)
	}
	tmp := files.TempFile()
	defer func() {
		if isFile(tmp) {
			os.Remove(tmp)
		}
	}()
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		runtimeError("Cannot write %s", tmp)
	}
	bytes, err := io.Copy(out, io.LimitReader(req.Body, c.MaxUploadBytes+1))
	out.Close()
	if err != nil {
		runtimeError("Cannot read the upload: %v", err)
	}
	if bytes > c.MaxUploadBytes {
		panic(tooLarge)
	}
	var kept *string
	if t.Text || isFeedPath(path, c) {
		content := readFileOr(tmp, "")
		if t.Text && !isUtf8(content) {
			fail(415, "unsupported_type", "Text files must be UTF-8")
		}
		// A feed file with the marker is kept by the server (RFC-7 "Kept feeds").
		if isFeedPath(path, c) {
			if doc, _ := jsonDecodeString(content); isKept(doc) {
				kept = &content
			}
		}
	}

	// Under the lock, no other request can change the file between the precondition check and the write.
	return lockedFiles(files, func() *Response {
		existing := files.Stat(path)
		if ifNoneMatch != nil && (strings.TrimSpace(*ifNoneMatch) == "*" && existing != nil || existing != nil && etagMatches(*ifNoneMatch, existing.ETag)) {
			fail(412, "precondition_failed", "The file already exists")
		}
		if ifMatch != nil && (existing == nil || !etagMatches(*ifMatch, existing.ETag)) {
			msg := "The file does not exist"
			if existing != nil {
				msg = "The file has changed"
			}
			fail(412, "precondition_failed", msg)
		}
		if kept != nil {
			return putKeptFeed(ctx, path, rawPath, *kept, existing, grant)
		}
		// An ordinary file can't be restricted, nor replace a restricted feed (RFC-18).
		if isFeedPath(path, c) {
			doc, _ := jsonDecodeString(readFileOr(tmp, ""))
			checkAccess(doc, false, files.Read(path))
			checkRemains(ctx, path, doc, false, files.Read(path))
		}
		var oldSize int64
		if existing != nil {
			oldSize = existing.Size
		}
		if c.MaxStorageBytes != 0 && files.Used()-oldSize+bytes > c.MaxStorageBytes {
			fail(507, "insufficient_storage", "The storage quota is reached")
		}
		etag := files.Commit(path, tmp)
		event := "file.created"
		var oldEtag *string
		if existing != nil {
			event, oldEtag = "file.replaced", &existing.ETag
		}
		details := []any{"client", grant.ClientID, "grant", grant.ID, "path", path, "bytes", bytes, "contentType", contentType,
			"ifMatch", ifMatch, "ifNoneMatch", ifNoneMatch, "oldEtag", oldEtag, "etag", etag}
		// Private files have no public URL.
		if !isPrivate(path) {
			details = append(details, "url", publicUrl(path, c))
		}
		Log.Event(event, details...)
		if existing != nil {
			return newResponse(200, H{"ETag": etag}, "")
		}
		return newResponse(201, H{"ETag": etag, "Location": c.StorageBase + rawPath[1:]}, "")
	})
}

// postEndpoint is the POST fallback for hosts that block PUT and DELETE (only when declared). `method=POST` posts an
// item to a feed.
func postEndpoint(req *Request, ctx *Ctx) *Response {
	if req.Method != "POST" {
		panic(methodNotAllowed("POST, OPTIONS"))
	}
	q := req.Query()
	method := fieldValue(q, "method")
	path := field(q, "path", LimitRawPath)
	if method != "PUT" && method != "DELETE" && method != "POST" {
		fail(400, "invalid_request", "method must be PUT, DELETE or POST")
	}
	if path == nil {
		fail(400, "invalid_path", "path is required")
	}
	// `path` was percent-decoded once by the query parser; re-encode it so that it is decoded exactly once.
	if method == "POST" {
		return postItem(req, encodePath(*path), ctx)
	}
	return writeFile(req, method, encodePath(*path), ctx)
}

// fileHeaders are the headers on every uploaded file: they make sure an upload is always treated as data (RFC-6
// "Serving files"). A fresh read must not be stored by any cache; `Vary` keeps a cache that stored a public read from
// answering a request with a token with it.
func fileHeaders(contentType string, fresh bool) H {
	cache := "no-cache"
	if fresh {
		cache = "private, no-store"
	}
	return H{
		"Content-Type":            contentType,
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"Cache-Control":           cache,
		"Vary":                    "Authorization",
		"Accept-Ranges":           "bytes",
	}
}

// PRIVATE_HEADERS are on every response for a private path, errors included: no cache may store it, or a 404 that
// would later hide it.
var PRIVATE_HEADERS = H{"Cache-Control": "no-store", "Vary": "Authorization"}

// serveFile is the read of an uploaded file, with conditional and range requests. rawPath is percent-encoded. With a
// bearer token of any scope, it is a fresh read (RFC-6 "Fresh reads"): caches pass it on, and an invalid token gets
// 401 instead of a public read. Files come from disk either way. Private files (RFC-6 "Private areas") need a token
// whose scope covers them, which is checked before looking for the file, so that the answer never tells whether it
// exists. The same goes for the files of a restricted feed (RFC-18), which its members can read with identity tokens.
func serveFile(req *Request, rawPath string, ctx *Ctx) (res *Response) {
	path := tryParsePath(rawPath, ctx.Config)
	// Also for a path that is invalid, so that even its 404 is never cached.
	checked := strOrDefault(path, rawurldecode(rawPath))
	private := isPrivate(checked)
	var feed *RestrictedFeed
	if path != nil && !private {
		feed = restrictedFeed(*path, ctx)
	}
	e := try[*HttpError](func() {
		if feed != nil {
			authorizeReader(req, feed, ctx)
			res = fileResponse(req, path, true, ctx)
			return
		}
		// Other schemes (Basic, from a password-protected site) are no fresh reads.
		auth := req.HeaderValue("authorization")
		fresh := len(auth) >= 6 && strings.EqualFold(auth[:6], "Bearer")
		if private && !fresh {
			fail(401, "invalid_token", "A bearer token is required for private files", H{"WWW-Authenticate": "Bearer"})
		}
		if fresh {
			grant := authenticate(req, ctx, false)
			if private {
				requireScope(grant, checked, true)
			}
		}
		res = fileResponse(req, path, fresh, ctx)
	})
	if e == nil {
		return res
	}
	if !private && feed == nil {
		panic(e)
	}
	headers := H{}
	for k, v := range e.Headers {
		headers[k] = v
	}
	for k, v := range PRIVATE_HEADERS {
		headers[k] = v
	}
	panic(httpError(e.Status, e.Code, e.Message, headers))
}

var rangeRe = regexp.MustCompile(`^bytes=(\d*)-(\d*)$`)

// parseHttpDate is strtotime() of an HTTP date (If-Modified-Since): the formats of RFC 9110, else parseFeedDate()'s.
func parseHttpDate(s string) (time.Time, bool) {
	if t, err := http.ParseTime(strings.TrimSpace(s)); err == nil {
		return t, true
	}
	return parseFeedDate(s)
}

// fileResponse is serveFile() after the token checks. path is normalized, or nil if it is invalid.
func fileResponse(req *Request, path *string, fresh bool, ctx *Ctx) *Response {
	// Uploads never contain JavaScript; refusing service worker scripts is defence in depth.
	if strings.ToLower(req.HeaderValue("service-worker")) == "script" {
		fail(403, "forbidden", "Uploaded files can never be service workers")
	}
	var t *FileType
	var info *FileInfo
	if path != nil {
		if t = fileType(*path); t != nil {
			info = ctx.Files.Stat(*path)
		}
	}
	if info == nil {
		fail(404, "not_found", "Not found")
	}
	headers := fileHeaders(servedType(t), fresh)
	headers["ETag"] = info.ETag
	headers["Last-Modified"] = time.Unix(info.Mtime, 0).UTC().Format(http.TimeFormat)
	// WebSub discovery for the feed files of kept feeds.
	if isFeedPath(*path, ctx.Config) && websubOn(ctx) && isKeptFile(ctx, *path) && restrictedFeed(*path, ctx) == nil {
		headers["Link"] = hubLinks(ctx.Config, publicUrl(*path, ctx.Config))
	}
	inm := reqHeader(req, "if-none-match")
	var ims *string
	if inm == nil {
		ims = reqHeader(req, "if-modified-since")
	}
	if inm != nil && etagMatches(*inm, info.ETag) {
		return newResponse(304, headers, "")
	}
	if ims != nil {
		if since, ok := parseHttpDate(*ims); ok && since.Unix() != 0 && info.Mtime <= since.Unix() {
			return newResponse(304, headers, "")
		}
	}
	if ifMatch := reqHeader(req, "if-match"); ifMatch != nil && !etagMatches(*ifMatch, info.ETag) {
		return newResponse(412, headers, "")
	}
	size := info.Size
	var offset int64
	length := size
	status := 200
	rng := reqHeader(req, "range")
	ifRange := reqHeader(req, "if-range")
	if rng != nil && (ifRange == nil || *ifRange == info.ETag) {
		if m := rangeRe.FindStringSubmatch(strings.TrimSpace(*rng)); m != nil && m[1]+m[2] != "" {
			if m[1] == "" {
				suffix, _ := strconv.ParseInt(m[2], 10, 64)
				offset = max(0, size-suffix)
			} else {
				offset, _ = strconv.ParseInt(m[1], 10, 64)
				end := size - 1
				if m[2] != "" {
					e, _ := strconv.ParseInt(m[2], 10, 64)
					end = min(e, size-1)
				}
				if offset >= size || end < offset {
					headers["Content-Range"] = fmt.Sprintf("bytes */%d", size)
					return newResponse(416, headers, "")
				}
				length = end - offset + 1
			}
			length = min(length, size-offset)
			if offset != 0 || length < size {
				status = 206
				headers["Content-Range"] = fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, size)
			}
		}
	}
	headers["Content-Length"] = strconv.FormatInt(length, 10)
	r := newResponse(status, headers, "")
	r.File = &FileRange{Path: info.Abs, Offset: offset, Length: length}
	return r
}

// fileRoutes are the upload API at storage_base and public reads. Declared well-known paths whose public URL differs
// from their storage path (e.g. /.well-known/about.md when PUPS is installed in a folder) are read at that URL.
// Returns nil if the path is none of these.
func fileRoutes(req *Request, abs string, rel *string, ctx *Ctx) *Response {
	c := ctx.Config
	switch req.Method {
	case "PUT", "DELETE":
		if rel == nil {
			return nil
		}
		return writeFile(req, req.Method, *rel, ctx)
	case "POST":
		// Only feed files take POST; for everything else, the path doesn't exist as an endpoint.
		if rel == nil {
			return nil
		}
		if path := tryParsePath(*rel, c); path != nil && isFeedPath(*path, c) {
			return postItem(req, *rel, ctx)
		}
		return nil
	case "GET", "HEAD":
		for _, e := range c.WellKnown {
			if e.URL == nil {
				continue
			}
			urlPath := (*e.URL)[len(c.Origin):]
			if covers(urlPath, abs) && *e.URL != c.StorageBase+e.Path[1:] {
				return serveFile(req, e.Path+abs[len(urlPath):], ctx)
			}
		}
		if rel == nil {
			return nil
		}
		return serveFile(req, *rel, ctx)
	}
	return nil
}
