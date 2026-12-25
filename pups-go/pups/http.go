package pups

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Errors are panics, as pups-php's exceptions are: a handler panics with an *HttpError (a JSON error response), a
// *RuntimeError (a failure of the server, 500) or an *ArgError (invalid configuration or arguments); handle()
// recovers them. try() catches one kind, like PHP's catch.

// HttpError becomes a JSON response {"error", "message"} (RFC-6 "Errors").
type HttpError struct {
	Status  int
	Code    string
	Message string
	Headers H
}

func (e *HttpError) Error() string { return e.Message }

// RuntimeError is pups-php's \RuntimeException.
type RuntimeError struct{ Message string }

func (e *RuntimeError) Error() string { return e.Message }

// ArgError is pups-php's \InvalidArgumentException.
type ArgError struct{ Message string }

func (e *ArgError) Error() string { return e.Message }

// httpError makes an HttpError; panic with it.
func httpError(status int, code, message string, headers ...H) *HttpError {
	e := &HttpError{Status: status, Code: code, Message: message}
	if len(headers) > 0 {
		e.Headers = headers[0]
	}
	return e
}

// fail panics with an HttpError.
func fail(status int, code, message string, headers ...H) {
	panic(httpError(status, code, message, headers...))
}

// runtimeError panics with a RuntimeError.
func runtimeError(format string, args ...any) {
	panic(&RuntimeError{fmt.Sprintf(format, args...)})
}

// argError panics with an ArgError.
func argError(format string, args ...any) {
	panic(&ArgError{fmt.Sprintf(format, args...)})
}

// try runs fn and returns the panic of type E it raised, or the zero value. Other panics go on.
func try[E error](fn func()) (caught E) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(E); ok {
				caught = e
				return
			}
			panic(r)
		}
	}()
	fn()
	return
}

// errorOf turns a recovered panic value into an error.
func errorOf(r any) error {
	if e, ok := r.(error); ok {
		return e
	}
	return fmt.Errorf("%v", r)
}

func methodNotAllowed(allow string) *HttpError {
	return httpError(405, "method_not_allowed", "Method not allowed", H{"Allow": allow})
}

// Size limits, in characters, for every string read from a request. Values over a limit are rejected, never
// truncated, so nothing is silently changed.
const (
	// LimitURL: client_id, redirect_uri, hrefs and other URLs.
	LimitURL = 2048
	// LimitScope: the whole scope parameter (at most 20 scopes, see paths.go).
	LimitScope = 2048
	// LimitState: OAuth state, echoed back to the app.
	LimitState = 512
	// LimitToken: authorization codes, access and refresh tokens (ours have 43 characters).
	LimitToken    = 256
	LimitPassword = 1024
	// LimitSigned: signed form fields and passkey responses.
	LimitSigned = 16384
	// LimitQuery: the query of an authorization request, while the setup forms carry it.
	LimitQuery = 8192
	// LimitHeader: request headers we read: Authorization, If-Match, If-None-Match, Content-Type, Range.
	LimitHeader = 1024
	// LimitRawPath: a request path or the POST fallback's path parameter, before percent-decoding.
	LimitRawPath = 2048
	// LimitRepeated: repeated form fields (scope checkboxes: at most 20 scopes).
	LimitRepeated = 100
	// LimitShort: everything else: grant_type, decision, action, method, IDs.
	LimitShort = 256
	// LimitFormBytes: form bodies.
	LimitFormBytes = 65536
	// LimitJSONBytes: host_meta_endpoint bodies.
	LimitJSONBytes = 16384
)

// Params are parsed urlencoded pairs: name => values, in order (pups-php's parseUrlencoded()).
type Params = map[string][]string

// H are response headers.
type H = map[string]string

// Request is the request as the handlers see it.
type Request struct {
	Method string
	// Target is the request target: path and query, still percent-encoded.
	Target string
	// Headers by lowercase name.
	Headers map[string]string
	Body    io.Reader
	form    Params
}

// NewRequest makes a request; header names are lowercased.
func NewRequest(method, target string, headers map[string]string, body io.Reader) *Request {
	h := make(map[string]string, len(headers))
	for k, v := range headers {
		h[strings.ToLower(k)] = v
	}
	if body == nil {
		body = bytes.NewReader(nil)
	}
	return &Request{Method: method, Target: target, Headers: h, Body: body}
}

var absoluteForm = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://[^/]*(/.*)?$`)

// Path is the path, still percent-encoded, without the query.
func (r *Request) Path() string {
	p, _, _ := strings.Cut(r.Target, "?")
	if m := absoluteForm.FindStringSubmatch(p); m != nil {
		if m[1] == "" {
			return "/"
		}
		return m[1]
	}
	return p
}

func (r *Request) QueryString() string {
	_, q, _ := strings.Cut(r.Target, "?")
	return q
}

// Header is a request header, or nil.
func (r *Request) Header(name string) *string {
	v, ok := r.Headers[strings.ToLower(name)]
	if !ok {
		return nil
	}
	return &v
}

// HeaderValue is a request header, or "".
func (r *Request) HeaderValue(name string) string {
	return r.Headers[strings.ToLower(name)]
}

// ReadBody reads the body up to max bytes. ok is false if it is larger.
func (r *Request) ReadBody(max int64) (body []byte, ok bool) {
	if n, err := strconv.ParseInt(r.HeaderValue("content-length"), 10, 64); err == nil && n > max {
		return nil, false
	}
	data, _ := io.ReadAll(io.LimitReader(r.Body, max+1))
	if int64(len(data)) > max {
		return nil, false
	}
	return data, true
}

// Form is the urlencoded form body (an empty form for other types). Panics 413 above 64 KB.
func (r *Request) Form() Params {
	if r.form != nil {
		return r.form
	}
	if !r.IsForm() {
		r.form = Params{}
		return r.form
	}
	body, ok := r.ReadBody(LimitFormBytes)
	if !ok {
		fail(413, "too_large", "The request body is too large")
	}
	r.form = parseUrlencoded(string(body))
	return r.form
}

func (r *Request) IsForm() bool {
	return mediaType(r.HeaderValue("content-type")) == "application/x-www-form-urlencoded"
}

// mediaType is the lowercase media type of a Content-Type, without parameters.
func mediaType(contentType string) string {
	t, _, _ := strings.Cut(contentType, ";")
	return strings.ToLower(strings.TrimSpace(t))
}

func (r *Request) Query() Params {
	return parseUrlencoded(r.QueryString())
}

// parseUrlencoded parses `a=1&b=2&b=3` into {a: [1], b: [2, 3]}, keeping repeated names, like pups-php's.
func parseUrlencoded(s string) Params {
	out := Params{}
	for _, pair := range strings.Split(s, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		out[urldecode(k)] = append(out[urldecode(k)], urldecode(v))
	}
	return out
}

// urldecode is PHP's urldecode(): + is a space, invalid escapes stay as they are.
func urldecode(s string) string {
	return rawurldecode(strings.ReplaceAll(s, "+", " "))
}

// rawurldecode is PHP's rawurldecode(): %XX sequences are decoded, invalid ones stay as they are.
func rawurldecode(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			n, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
			b.WriteByte(byte(n))
			i += 2
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// rawurlencode is PHP's rawurlencode(): everything but A-Z a-z 0-9 - _ . ~ is percent-encoded.
func rawurlencode(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// buildQuery is http_build_query() with RFC 3986 encoding, in the given order of keys.
func buildQuery(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, rawurlencode(pairs[i])+"="+rawurlencode(pairs[i+1]))
	}
	return strings.Join(parts, "&")
}

func tooLong(name string, max int) *HttpError {
	return httpError(400, "invalid_request", fmt.Sprintf("%s is longer than %d characters", name, max))
}

// limited is a string value with a size limit. Panics 400 if it is longer. Nil if empty or missing.
func limited(value *string, name string, max int) *string {
	if value == nil || *value == "" {
		return nil
	}
	if len(*value) > max {
		panic(tooLong(name, max))
	}
	return value
}

// noSpaceFields have URLs or tokens as values: no spaces either.
var noSpaceFields = []string{"client_id", "redirect_uri", "return_to", "hub.callback", "hub.topic", "code", "refresh_token", "token", "code_verifier", "request", "setup", "moderation_key", "moderation_endpoint"}

var vschar = regexp.MustCompile(`^[\x20-\x7e]*$`)

// checkedValue is a form or query value with a size limit and the character set for its name: valid UTF-8 on a
// single line without control, invisible or specials characters; multiLine allows line breaks and tabs (textareas).
// URLs and tokens have no spaces, OAuth state is printable ASCII (RFC 6749 VSCHAR). Panics 400. Nil if empty or
// missing.
func checkedValue(value *string, name string, max int, multiLine bool) *string {
	value = limited(value, name, max)
	if value == nil {
		return nil
	}
	v := *value
	var ok bool
	switch {
	case name == "state":
		ok = vschar.MatchString(v)
	case multiLine:
		ok = isFreeText(v, max)
	default:
		ok = !hasUnsafeChars(v) && !(contains(noSpaceFields, name) && strings.Contains(v, " "))
	}
	if !ok {
		fail(400, "invalid_request", name+" has characters that are not allowed")
	}
	return value
}

// field is a form field or query parameter that must appear at most once (nil if repeated), at most max characters
// long (checkedValue()). max defaults to LimitShort.
func field(params Params, name string, max ...int) *string {
	return fieldOf(params, name, limitOr(max), false)
}

// textField is field() for a textarea: line breaks and tabs are allowed.
func textField(params Params, name string, max int) *string {
	return fieldOf(params, name, max, true)
}

func fieldOf(params Params, name string, max int, multiLine bool) *string {
	v := params[name]
	if len(v) != 1 {
		return nil
	}
	return checkedValue(&v[0], name, max, multiLine)
}

// fieldValue is field(), or "" if it is missing.
func fieldValue(params Params, name string, max ...int) string {
	if v := field(params, name, max...); v != nil {
		return *v
	}
	return ""
}

// has is isset($form[name]).
func has(params Params, name string) bool {
	_, ok := params[name]
	return ok
}

func limitOr(max []int) int {
	if len(max) > 0 {
		return max[0]
	}
	return LimitShort
}

// fields are all values of a repeated field: at most LimitRepeated values of at most max characters (checkedValue()).
func fields(params Params, name string, max ...int) []string {
	v := params[name]
	if len(v) > LimitRepeated {
		fail(400, "invalid_request", fmt.Sprintf("More than %d values for %s", LimitRepeated, name))
	}
	out := []string{}
	for i := range v {
		if x := checkedValue(&v[i], name, limitOr(max), false); x != nil {
			out = append(out, *x)
		}
	}
	return out
}

// reqHeader is a request header, at most max characters long (default LimitHeader). Nil if missing or empty.
func reqHeader(r *Request, name string, max ...int) *string {
	m := LimitHeader
	if len(max) > 0 {
		m = max[0]
	}
	return limited(r.Header(name), name, m)
}

// FileRange is a file to send instead of the body.
type FileRange struct {
	Path   string
	Offset int64
	Length int64
}

// Response is what a handler returns; emit() sends it.
type Response struct {
	Status int
	// names keeps the spelling of each header: lowercase name => name.
	names  map[string]string
	values map[string]string
	Body   string
	// File is sent instead of Body.
	File *FileRange
	// Error is why the request failed, for the request log line.
	Error string
}

// newResponse makes a response.
func newResponse(status int, headers H, body string) *Response {
	r := &Response{Status: status, names: map[string]string{}, values: map[string]string{}, Body: body}
	r.Set(headers)
	return r
}

func (r *Response) Set(headers H) *Response {
	for k, v := range headers {
		r.names[strings.ToLower(k)] = k
		r.values[strings.ToLower(k)] = v
	}
	return r
}

// Get is a header, or "".
func (r *Response) Get(name string) string {
	return r.values[strings.ToLower(name)]
}

func (r *Response) Has(name string) bool {
	_, ok := r.values[strings.ToLower(name)]
	return ok
}

func (r *Response) Remove(name string) {
	delete(r.names, strings.ToLower(name))
	delete(r.values, strings.ToLower(name))
}

// Headers are the headers with their spelling.
func (r *Response) Headers() H {
	out := H{}
	for k, n := range r.names {
		out[n] = r.values[k]
	}
	return out
}

func (r *Response) NoteError(code, message string) *Response {
	r.Error = code + ": " + message
	return r
}

// jsonResponse is pups-php's json().
func jsonResponse(body any, status int, headers ...H) *Response {
	r := newResponse(status, H{"Content-Type": "application/json; charset=utf-8"}, jsonEncode(body))
	for _, h := range headers {
		r.Set(h)
	}
	return r
}

// jsonOK is jsonResponse(body, 200).
func jsonOK(body any) *Response {
	return jsonResponse(body, 200)
}

// jsonDocument is a JSON document for people and tools to read (discovery).
func jsonDocument(body any) *Response {
	return newResponse(200, H{"Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-cache", "X-Content-Type-Options": "nosniff"}, jsonPretty(body))
}

func errorResponse(e *HttpError) *Response {
	return jsonResponse(map[string]any{"error": e.Code, "message": e.Message}, e.Status, e.Headers).NoteError(e.Code, e.Message)
}

const EXPOSE_HEADERS = "ETag, Location, WWW-Authenticate, Retry-After"

// corsHeaders are for everything but the owner pages (RFC-6 "CORS"). Safe as a wildcard: auth uses bearer tokens,
// never cookies.
func corsHeaders() H {
	return H{"Access-Control-Allow-Origin": "*", "Access-Control-Expose-Headers": EXPOSE_HEADERS}
}

func preflight() *Response {
	return newResponse(204, H{
		"Access-Control-Allow-Origin":   "*",
		"Access-Control-Expose-Headers": EXPOSE_HEADERS,
		"Access-Control-Allow-Methods":  "GET, HEAD, PUT, DELETE, POST, OPTIONS",
		"Access-Control-Allow-Headers":  "Authorization, Content-Type, If-Match, If-None-Match, Range",
		"Access-Control-Max-Age":        "86400",
	}, "")
}

// contains reports whether list has s.
func contains[T comparable](list []T, s T) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
