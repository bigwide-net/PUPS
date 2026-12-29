package pups

// Reading the posts that mentions and comments point to: fetching them with limits, parsing JSON Feed, RSS 2.0 and
// HTML pages (h-entry) into one shape, and finding an item by its id, also in archive pages (Feed Submissions "Archived
// items", Mentions "Fetching the source"). The owner's own feeds are read from storage, not over HTTP.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const FEED_MAX_BYTES = 1024 * 1024

// FEED_TIMEOUT is in seconds.
const FEED_TIMEOUT = 10
const MAX_REDIRECTS = 3

// MAX_PAGES are the pages of a feed searched for an item, the feed itself included (Feed Submissions asks for at least
// 10).
const MAX_PAGES = 11
const NS_SOURCE = "http://source.scripting.com/"

var NS_RM = []string{"https://rssmention.bigwide.net/", "http://rssmention.bigwide.net/"}

const NS_ATOM = "http://www.w3.org/2005/Atom"
const NS_DC = "http://purl.org/dc/elements/1.1/"
const NS_CONTENT = "http://purl.org/rss/1.0/modules/content/"

// Feed is a parsed feed or HTML page. "" stands for pups-php's null.
type Feed struct {
	URL     string
	Title   string
	Account string
	// Submissions is the feed's `_submissions` (Feed Submissions), or nil. pups-php keeps any array here; a JSON array
	// becomes an empty object, so that it still counts as present.
	Submissions obj
	Next        string
	// Updates is the feed file of a JSON Feed archive.
	Updates string
	// Parent is the item a PUPS Feeds comment feed answers, `_pups.inReplyTo`.
	Parent string
	// Page is true for an HTML page.
	Page  bool
	Items []FeedItem
}

// FeedItem is an item of a parsed feed. FeedLinks are the links of the HTML content to feed items, with the kind of
// the card they are in (shareLinks(), Sharing and Linking). NotifyReplies is false if the author wants no reply
// mentions (Feed Submissions `commenting`, Mentions "Opting out"). "" stands for pups-php's null (ID is "" for the post
// of an HTML page).
type FeedItem struct {
	ID            string
	URL           string
	Title         string
	HTML          string
	Text          string
	Markdown      string
	Author        string
	Account       string
	InReplyTo     string
	Date          string
	AllowComments bool
	NotifyReplies bool
	Links         []string
	FeedLinks     []ShareLink
	// Encrypted: the item came encrypted (Encrypted Submissions); only processComment() sets it.
	Encrypted bool
}

// FetchError is a document that can't be read (a panic). Status is the HTTP status it answered, 404 for a missing
// file of the owner, 0 for none. Gone: it answered 404 or 410, enough to withdraw a mention; only 410 deletes
// a comment (Feed Submissions). Failure is the failure code of a submission, if it isn't `fetch-failed` (Encrypted
// Submissions).
type FetchError struct {
	Message string
	Status  int
	Gone    bool
	Failure string
}

func (e *FetchError) Error() string { return e.Message }

// newFetchError makes a FetchError; status 0 is none.
func newFetchError(message string, status int) *FetchError {
	return &FetchError{Message: message, Status: status, Gone: status == 404 || status == 410}
}

// TooLargeError is the panic of httpFetch() for a body larger than its limit (pups-php's `'body' => null`), with the
// status and headers it answered.
type TooLargeError struct {
	Result HTTPResult
	Max    int64
}

func (e *TooLargeError) Error() string { return fmt.Sprintf("larger than %d bytes", e.Max) }

var outgoingUrlRe = regexp.MustCompile(`(?i)^(https?)://([a-z0-9.-]+|\[[0-9a-f:]+\])(?::(\d+))?(/[^\s#]*)?$`)

// outgoingClient is an HTTP client for requests to other servers, like pups-php's httpRequest(): it connects to an
// address it resolved and checked itself (public addresses only, unless the configuration allows private ones), so
// DNS rebinding can't get around the check, verifies the certificate against the host name (with the configured extra
// CA), and never follows redirects. timeout is for the whole request, connectTimeout for the connection.
func outgoingClient(c *Config, timeout, connectTimeout time.Duration) *http.Client {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.ExtraCa != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if pem, err := os.ReadFile(c.ExtraCa); err == nil {
			pool.AppendCertsFromPEM(pem)
		}
		tlsConfig.RootCAs = pool
	}
	dialer := &net.Dialer{Timeout: connectTimeout}
	transport := &http.Transport{
		Proxy:           nil,
		TLSClientConfig: tlsConfig,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips := []string{host}
			if net.ParseIP(host) == nil {
				if ips, err = net.DefaultResolver.LookupHost(ctx, host); err != nil || len(ips) == 0 {
					return nil, fmt.Errorf("%s could not be resolved", host)
				}
			}
			for _, ip := range ips {
				if !c.AllowPrivateClients && !isPublicAddress(ip) {
					return nil, fmt.Errorf("%s resolves to a non-public address", host)
				}
			}
			// IPv4 first, like pups-php.
			sort.SliceStable(ips, func(i, j int) bool { return !strings.Contains(ips[i], ":") && strings.Contains(ips[j], ":") })
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0], port))
		},
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          20,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{Transport: transport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// outgoingRequest makes a request with outgoingClient(): headers lowercased in the answer, the body only up to
// maxBytes (tooLarge if it is larger). Panics with a *RuntimeError if the URL is invalid or the request fails.
func outgoingRequest(client *http.Client, method, url string, headers H, body string, maxBytes int64) (r HTTPResult, tooLarge bool) {
	if !outgoingUrlRe.MatchString(url) {
		runtimeError("Invalid URL")
	}
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		runtimeError("Invalid URL")
	}
	req.Header.Set("User-Agent", "pups-go/"+VERSION)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.ContentLength = int64(len(body))
	res, err := client.Do(req)
	if err != nil {
		var ue interface{ Unwrap() error }
		if errors.As(err, &ue) && ue.Unwrap() != nil {
			err = ue.Unwrap()
		}
		runtimeError("%s", err.Error())
	}
	defer res.Body.Close()
	r = HTTPResult{Status: res.StatusCode, Headers: map[string]string{}}
	for k, v := range res.Header {
		r.Headers[strings.ToLower(k)] = v[len(v)-1]
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		runtimeError("%s", err.Error())
	}
	if int64(len(data)) > maxBytes {
		return r, true
	}
	r.Body = string(data)
	return r, false
}

// httpFetch is the default fetch: GET with limits, public addresses only, no redirects (fetchDoc() follows them).
// A body larger than FEED_MAX_BYTES panics with a *TooLargeError, failures with a *RuntimeError.
func httpFetch(c *Config) func(url string) HTTPResult {
	client := outgoingClient(c, FEED_TIMEOUT*time.Second, FEED_TIMEOUT*time.Second)
	return func(url string) HTTPResult {
		r, tooLarge := outgoingRequest(client, "GET", url, H{
			"Accept": "application/feed+json, application/json, application/rss+xml, application/xml;q=0.9, text/html;q=0.8",
		}, "", FEED_MAX_BYTES)
		if tooLarge {
			panic(&TooLargeError{Result: r, Max: FEED_MAX_BYTES})
		}
		return r
	}
}

// callHttp calls ctx.HTTP. tooLarge is pups-php's `'body' => null`. Other panics go on.
func callHttp(ctx *Ctx, url string) (r HTTPResult, tooLarge bool) {
	if e := try[*TooLargeError](func() { r = ctx.HTTP(url) }); e != nil {
		return e.Result, true
	}
	return r, false
}

// splitRef splits `feed URL#id` into the URL and the decoded id (nil without a fragment).
func splitRef(ref string) (string, *string) {
	url, fragment, ok := strings.Cut(ref, "#")
	if !ok || fragment == "" {
		return url, nil
	}
	id := rawurldecode(fragment)
	return url, &id
}

// replyRef is what a JSON Feed Source `_source.inReplyTo` answers: the string, or the `value` of the object form (with
// `feedUrl` and `feedTitle`); "" for none.
func replyRef(v any) string {
	if o := asObj(v); o != nil {
		v = o["value"]
	}
	return str(v)
}

// sameRef: do two references name the same item? The fragments are compared decoded (Feed Submissions). "" is no
// reference.
func sameRef(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ua, ia := splitRef(a)
	ub, ib := splitRef(b)
	return ua == ub && (ia == nil) == (ib == nil) && (ia == nil || *ia == *ib)
}

var urlHostRe = regexp.MustCompile(`^(?:[a-zA-Z][a-zA-Z0-9+.-]*:)?//(?:[^@/?#]*@)?(\[[^\]/?#]*\]|[^:/?#]*)`)

// urlHost is the host of a URL in comparable form (asciiHost()), or "".
func urlHost(url string) string {
	m := urlHostRe.FindStringSubmatch(url)
	if m == nil || m[1] == "" {
		return ""
	}
	return asciiHost(strings.Trim(m[1], "[]"))
}

var (
	schemeRe  = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*:`)
	baseUrlRe = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.-]*)://(?:[^@/?#]*@)?([^/?#]*)([^?#]*)`)
	lastSegRe = regexp.MustCompile(`/[^/]*$`)
)

// resolveUrl resolves a URL from a document (a redirect, next_url) against the document's URL.
func resolveUrl(base, ref string) string {
	if schemeRe.MatchString(ref) {
		return ref
	}
	m := baseUrlRe.FindStringSubmatch(base)
	if m == nil {
		return ref
	}
	origin := m[1] + "://" + m[2]
	if strings.HasPrefix(ref, "//") {
		return m[1] + ":" + ref
	}
	if strings.HasPrefix(ref, "/") {
		return origin + ref
	}
	path := m[3]
	if path == "" {
		path = "/"
	}
	return origin + lastSegRe.ReplaceAllString(path, "/") + ref
}

// isOwnEndpoint: URLs of this server that it must never fetch: its own receiving endpoints.
func isOwnEndpoint(url string, c *Config) bool {
	for _, p := range []string{"/pups/mention", "/pups/comments", "/pups/inbox"} {
		if strings.HasPrefix(strings.ToLower(url), strings.ToLower(c.Base+p)) {
			return true
		}
	}
	return false
}

// ownerStoragePath is the storage path of a URL that this server serves publicly (the owner's feeds and other
// files), or nil. Private files never count.
func ownerStoragePath(url string, c *Config) *string {
	url, _, _ = strings.Cut(url, "#")
	if strings.Contains(url, "?") {
		return nil
	}
	var raw *string
	for _, e := range c.WellKnown {
		if e.URL != nil && (url == *e.URL || strings.HasSuffix(*e.URL, "/") && strings.HasPrefix(url, *e.URL)) {
			r := encodePath(e.Path) + url[len(*e.URL):]
			raw = &r
		}
	}
	for _, base := range []string{c.PublicBase, c.StorageBase} {
		if raw == nil && strings.HasPrefix(url, base) {
			r := "/" + url[len(base):]
			raw = &r
		}
	}
	if raw == nil {
		return nil
	}
	path := tryParsePath(*raw, c)
	if path == nil || isPrivate(*path) {
		return nil
	}
	return path
}

// FetchDocResult is a fetched document: its URL after redirects, the lowercase media type and the body.
type FetchDocResult struct {
	URL         string
	ContentType string
	Body        string
}

var fetchableRe = regexp.MustCompile(`(?i)^https?://[^/?#]+`)

// fetchDoc fetches a document, following at most 3 redirects. Panics with a *FetchError.
func fetchDoc(ctx *Ctx, url string) FetchDocResult {
	for i := 0; ; i++ {
		if !fetchableRe.MatchString(url) || isOwnEndpoint(url, ctx.Config) {
			panic(newFetchError("Refusing to fetch "+url, 0))
		}
		var r HTTPResult
		var tooLarge bool
		func() {
			defer func() {
				if e := recover(); e != nil {
					panic(newFetchError(fmt.Sprintf("%s could not be fetched: %s", url, errorOf(e).Error()), 0))
				}
			}()
			r, tooLarge = callHttp(ctx, url)
		}()
		location, hasLocation := r.Headers["location"]
		if contains([]int{301, 302, 303, 307, 308}, r.Status) && hasLocation {
			if i >= MAX_REDIRECTS {
				panic(newFetchError(fmt.Sprintf("%s redirects more than %d times", url, MAX_REDIRECTS), 0))
			}
			url = resolveUrl(url, location)
			continue
		}
		if r.Status != 200 {
			panic(newFetchError(fmt.Sprintf("%s answered HTTP %d", url, r.Status), r.Status))
		}
		if tooLarge {
			panic(newFetchError(fmt.Sprintf("%s is larger than %d bytes", url, FEED_MAX_BYTES), 0))
		}
		return FetchDocResult{URL: url, ContentType: mediaType(r.Headers["content-type"]), Body: r.Body}
	}
}

var htmlStartRe = regexp.MustCompile(`(?i)^\s*<(!doctype html|html)`)

// loadFeed is a feed or HTML page by URL: read from storage if this server serves it, else fetched. With key, it
// must be an encrypted feed (Encrypted Submissions), which has at most one item and no further pages. Panics with a
// *FetchError.
func loadFeed(ctx *Ctx, url string, key ...string) *Feed {
	secret := strings.Join(key, "")
	var doc FetchDocResult
	if path := ownerStoragePath(url, ctx.Config); path != nil {
		body := ctx.Files.Read(*path)
		if body == nil {
			panic(newFetchError(url+" doesn't exist", 404))
		}
		doc = FetchDocResult{URL: url, Body: *body}
	} else {
		doc = fetchDoc(ctx, url)
	}
	doc.Body = decryptedBody(doc.URL, doc.Body, secret)
	feed := parseFeed(doc.Body)
	if feed == nil && (strings.Contains(doc.ContentType, "html") || htmlStartRe.MatchString(doc.Body)) {
		feed = parseHtmlPage(doc.Body)
	}
	if feed == nil {
		panic(newFetchError(url+" is neither a JSON Feed, an RSS 2.0 feed nor an HTML page", 0))
	}
	if feed.Page {
		for i := range feed.Items {
			item := &feed.Items[i]
			for j, l := range item.Links {
				item.Links[j] = resolveUrl(doc.URL, l)
			}
			for j := range item.FeedLinks {
				item.FeedLinks[j].Href = resolveUrl(doc.URL, item.FeedLinks[j].Href)
			}
			if item.InReplyTo != "" {
				item.InReplyTo = resolveUrl(doc.URL, item.InReplyTo)
			}
			if item.URL == "" {
				item.URL = doc.URL
			} else {
				item.URL = resolveUrl(doc.URL, item.URL)
			}
		}
	}
	if secret != "" {
		if len(feed.Items) > 1 {
			panic(&FetchError{Message: "An encrypted feed must have only one item", Failure: "ambiguous-source"})
		}
		feed.Next = ""
	}
	feed.URL = doc.URL
	return feed
}

// FindItemResult is findItem()'s answer: the first page of the feed, the item (nil if not found), and whether the
// search was complete.
type FindItemResult struct {
	Feed     *Feed
	Item     *FeedItem
	Complete bool
}

// findItem finds the item that a reference (`feed URL#id`) names. Without a fragment, it is the only item of the
// feed, or the post of an HTML page. Complete is false if the search gave up early (a page limit, an error, another
// host, no fragment in a feed with several items), so that a missing item isn't taken as deleted. Panics with a
// *FetchError if the feed itself can't be read. With key, the feed must be encrypted, see loadFeed().
func findItem(ctx *Ctx, ref string, key ...string) FindItemResult {
	url, id := splitRef(ref)
	first := loadFeed(ctx, url, key...)
	feed := first
	if feed.Page || id == nil {
		var item *FeedItem
		if (feed.Page || len(feed.Items) == 1) && len(feed.Items) > 0 {
			item = &feed.Items[0]
		}
		return FindItemResult{first, item, feed.Page || len(feed.Items) <= 1}
	}
	seen := map[string]bool{feed.URL: true}
	for page := 1; ; page++ {
		for i := range feed.Items {
			if it := &feed.Items[i]; it.ID == *id {
				return FindItemResult{first, it, true}
			}
		}
		if feed.Next == "" {
			return FindItemResult{first, nil, true}
		}
		next := resolveUrl(feed.URL, feed.Next)
		if seen[next] {
			return FindItemResult{first, nil, true}
		}
		if page >= MAX_PAGES || urlHost(next) != urlHost(url) {
			return FindItemResult{first, nil, false}
		}
		var loaded *Feed
		if try[*FetchError](func() { loaded = loadFeed(ctx, next) }) != nil {
			return FindItemResult{first, nil, false}
		}
		feed = loaded
		seen[next], seen[feed.URL] = true, true
	}
}

// US time zone abbreviations that strtotime() knows; Go's time.Parse gives unknown abbreviations offset 0.
var zoneOffsets = map[string]int{"EST": -5, "EDT": -4, "CST": -6, "CDT": -5, "MST": -7, "MDT": -6, "PST": -8, "PDT": -7}

var dateLayouts = []string{
	time.RFC3339Nano, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05.999999999", "2006-01-02T15:04",
	"2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05 -0700", "2006-01-02 15:04:05 MST", "2006-01-02 15:04",
	"2006-01-02", time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", "Mon, 2 Jan 2006 15:04 -0700",
	"Mon, 2 Jan 2006 15:04 MST", "Mon, 2 Jan 2006 15:04:05", "2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04:05 MST", "2 Jan 2006 15:04 -0700",
	"2 Jan 2006", "January 2, 2006", "Jan 2, 2006", "January 2 2006", time.RFC850, time.ANSIC, time.UnixDate, "20060102T150405Z0700", "20060102",
}

// parseFeedDate parses a date as pups-php's strtotime() does for the formats found in feeds and HTTP headers: RFC
// 3339, ISO 8601, RFC 822/1123/850 and asctime. Times without a zone are UTC. ok is false for anything else (relative
// formats such as "tomorrow" aren't dates here).
func parseFeedDate(s string) (t time.Time, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 100 {
		return t, false
	}
	for _, l := range dateLayouts {
		if p, err := time.Parse(l, s); err == nil {
			if name, off := p.Zone(); off == 0 {
				if h, known := zoneOffsets[strings.ToUpper(name)]; known {
					p = time.Date(p.Year(), p.Month(), p.Day(), p.Hour(), p.Minute(), p.Second(), p.Nanosecond(), time.FixedZone(name, h*3600))
				}
			}
			return p, true
		}
	}
	return t, false
}

// isoDate is a date as ISO 8601 in UTC, or "".
func isoDate(date string) string {
	t, ok := parseFeedDate(date)
	if !ok {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// jsonStr is v if it is a string, else nil.
func jsonStr(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

var rssStartRe = regexp.MustCompile(`<rss[\s>]`)

// parseFeed parses a JSON Feed or an RSS 2.0 feed. Nil if it is neither.
func parseFeed(body string) *Feed {
	t := body
	for len(t) > 0 && strings.IndexByte("\xef\xbb\xbf \t\r\n", t[0]) >= 0 {
		t = t[1:]
	}
	var feed *Feed
	if strings.HasPrefix(t, "{") {
		j, _ := jsonDecodeString(t)
		if o := asObj(j); o != nil {
			if v, ok := o["version"].(string); ok && strings.HasPrefix(v, "https://jsonfeed.org/version/") {
				feed = jsonFeed(o)
			}
		}
	} else if strings.HasPrefix(t, "<") && rssStartRe.MatchString(t[:min(len(t), 4096)]) {
		feed = rssFeed(t)
	}
	if feed != nil {
		for i := range feed.Items {
			feed.Items[i].FeedLinks = shareLinks(feed.Items[i].HTML)
		}
	}
	return feed
}

// jsonFeed is a decoded JSON Feed as a Feed.
func jsonFeed(j obj) *Feed {
	authorName := func(o obj) string {
		if l := asList(o["authors"]); len(l) > 0 && asObj(l[0]) != nil {
			if n := str(asObj(l[0])["name"]); n != "" {
				return n
			}
		}
		return str(asObj(o["author"])["name"])
	}
	socialspec := func(src obj) string { return str(asObj(src["accounts"])["socialspec"]) }
	feedAuthor := authorName(j)
	items := []FeedItem{}
	for _, x := range asList(j["items"]) {
		it := asObj(x)
		var id string
		if s, ok := it["id"].(string); ok {
			id = s
		} else if n, ok := asInt(it["id"]); ok {
			id = strconv.FormatInt(n, 10)
		} else {
			continue
		}
		src := asObj(it["_source"])
		author := authorName(it)
		if author == "" {
			author = feedAuthor
		}
		commenting := asObj(it["_commenting"])
		items = append(items, FeedItem{
			ID: id, URL: str(it["url"]), Title: str(it["title"]),
			HTML: str(it["content_html"]), Text: str(it["content_text"]), Markdown: str(src["markdown"]),
			Author: author, Account: socialspec(src),
			InReplyTo: replyRef(src["inReplyTo"]), Date: isoDate(str(it["date_published"])),
			AllowComments: commenting["allowComments"] != false,
			NotifyReplies: commenting["notifyReplies"] != false,
			Links:         []string{},
		})
	}
	src := asObj(j["_source"])
	// JSON Feed archive fields.
	archive := func(k string) string { return str(asObj(j["_archive"])[k]) }
	var submissions obj
	switch s := j["_submissions"].(type) {
	case map[string]any:
		submissions = s
	case []any:
		submissions = obj{}
	}
	// Feed files point to their newest archive with _archive.archive_url.
	next := str(j["next_url"])
	if next == "" {
		next = archive("archive_url")
	}
	return &Feed{
		Title: str(j["title"]), Account: socialspec(src), Submissions: submissions, Next: next,
		// Archives point to their feed file with _archive.updates_url.
		Updates: archive("updates_url"),
		// PUPS Feeds comment feeds name the item they answer: a post, or a comment one level up.
		Parent: str(asObj(j["_pups"])["inReplyTo"]),
		Items:  items,
	}
}

// xmlNode is an element of a parsed XML document, enough for what pups-php reads with SimpleXML.
type xmlNode struct {
	Space, Local string
	Attrs        []xml.Attr
	Children     []*xmlNode
	// Text is the element's own text (SimpleXML's string value), CDATA included.
	Text string
}

// child is the first child element in namespace ns ("" for none) with a local name, or nil.
func (n *xmlNode) child(ns, local string) *xmlNode {
	if l := n.children(ns, local); len(l) > 0 {
		return l[0]
	}
	return nil
}

func (n *xmlNode) children(ns, local string) []*xmlNode {
	var out []*xmlNode
	if n == nil {
		return out
	}
	for _, c := range n.Children {
		if c.Space == ns && c.Local == local {
			out = append(out, c)
		}
	}
	return out
}

// attr is an attribute without namespace, or "".
func (n *xmlNode) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Space == "" && a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// text is the trimmed text of an element, or "" if it is missing.
func (n *xmlNode) text() string {
	if n == nil {
		return ""
	}
	return strings.TrimSpace(n.Text)
}

// parseXml parses an XML document into its root element. Nil on errors, and for documents nested deeper than 256.
func parseXml(s string) *xmlNode {
	d := xml.NewDecoder(strings.NewReader(s))
	d.CharsetReader = charset.NewReaderLabel
	var stack []*xmlNode
	var root *xmlNode
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xmlNode{Space: t.Name.Space, Local: t.Name.Local, Attrs: t.Attr}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.Children = append(p.Children, n)
			} else if root == nil {
				root = n
			}
			if stack = append(stack, n); len(stack) > 256 {
				return nil
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(t)
			}
		case xml.Directive:
			return nil
		}
	}
	return root
}

// rssAccount is the socialspec account of an RSS channel or item, or "".
func rssAccount(e *xmlNode) string {
	for _, a := range e.children(NS_SOURCE, "account") {
		if a.attr("service") == "socialspec" {
			return strings.TrimSpace(a.Text)
		}
	}
	return ""
}

var doctypeRe = regexp.MustCompile(`(?i)<!DOCTYPE`)

// rssFeed parses an RSS 2.0 feed, or nil.
func rssFeed(s string) *Feed {
	// No DTDs: they are the way to entity expansion attacks, and RSS doesn't need them.
	if doctypeRe.MatchString(s) {
		return nil
	}
	x := parseXml(s)
	if x == nil || x.Local != "rss" || x.child("", "channel") == nil {
		return nil
	}
	ch := x.child("", "channel")
	next := ""
	for _, l := range ch.children(NS_ATOM, "link") {
		if l.attr("rel") == "next" && next == "" {
			next = strings.TrimSpace(l.attr("href"))
		}
	}
	var submissions obj
	for _, ns := range NS_RM {
		if sub := ch.child(ns, "submissions"); submissions == nil && sub != nil {
			submissions = obj{"url": nil}
			if u := sub.child(ns, "url").text(); u != "" {
				submissions["url"] = u
			}
		}
	}
	items := []FeedItem{}
	for _, it := range ch.children("", "item") {
		id := it.child("", "guid").text()
		if id == "" {
			continue
		}
		off := func(field string) bool {
			for _, ns := range NS_RM {
				if c := it.child(ns, "commenting"); c != nil {
					if f := c.child(ns, field); f != nil && strings.ToLower(strings.TrimSpace(f.Text)) == "false" {
						return true
					}
				}
			}
			return false
		}
		content := it.child(NS_CONTENT, "encoded").text()
		if content == "" {
			content = it.child("", "description").text()
		}
		author := it.child(NS_DC, "creator").text()
		if author == "" {
			author = it.child("", "author").text()
		}
		items = append(items, FeedItem{
			ID: id, URL: it.child("", "link").text(), Title: it.child("", "title").text(),
			HTML: content, Markdown: it.child(NS_SOURCE, "markdown").text(),
			Author: author, Account: rssAccount(it), InReplyTo: it.child(NS_SOURCE, "inReplyTo").text(),
			Date: isoDate(it.child("", "pubDate").text()), AllowComments: !off("allowComments"), NotifyReplies: !off("notifyReplies"), Links: []string{},
		})
	}
	return &Feed{Title: ch.child("", "title").text(), Account: rssAccount(ch), Submissions: submissions, Next: next, Items: items}
}

// classes are the class tokens of an element.
func classes(e *html.Node) []string {
	return strings.Fields(attr(e, "class"))
}

// descendants are the elements below root, in document order (getElementsByTagName('*')).
func descendants(root *html.Node, tag string) []*html.Node {
	var out []*html.Node
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				if tag == "*" || c.Data == tag {
					out = append(out, c)
				}
				walk(c)
			}
		}
	}
	walk(root)
	return out
}

// firstWithClass is the first descendant (or the element itself) with a class, in document order.
func firstWithClass(root *html.Node, class string) *html.Node {
	if contains(classes(root), class) {
		return root
	}
	for _, e := range descendants(root, "*") {
		if contains(classes(e), class) {
			return e
		}
	}
	return nil
}

func innerHtml(e *html.Node) string {
	var b strings.Builder
	for c := e.FirstChild; c != nil; c = c.NextSibling {
		html.Render(&b, c)
	}
	return b.String()
}

// phpTruthy is a string as PHP's `?:` sees it: "" and "0" are false.
func phpTruthy(s string) bool {
	return s != "" && s != "0"
}

// parseHtmlPage is an HTML page as a feed with one post: the first h-entry, with its text in e-content and its title
// in p-name; without one, the body and the page title (Mentions). Links holds the reply links (u-in-reply-to,
// rel=in-reply-to) first, then every other link of the post.
func parseHtmlPage(s string) *Feed {
	doc, err := html.Parse(strings.NewReader(scrub(s)))
	var body *html.Node
	pageTitle := ""
	if err == nil {
		body = findElement(doc, "body")
		if t := findElement(doc, "title"); t != nil {
			pageTitle = normalizeSpace(textContent(t))
		}
	}
	feed := &Feed{Title: pageTitle, Page: true, Items: []FeedItem{}}
	if body == nil {
		return feed
	}
	entry := firstWithClass(body, "h-entry")
	root := body
	if entry != nil {
		root = entry
	}
	text := func(e *html.Node) string {
		if e == nil {
			return ""
		}
		if s := normalizeSpace(textContent(e)); phpTruthy(s) {
			return s
		}
		return ""
	}
	var content, author, url *html.Node
	if entry != nil {
		content, author, url = firstWithClass(entry, "e-content"), firstWithClass(entry, "p-author"), firstWithClass(entry, "u-url")
	}
	authorName := ""
	if author != nil {
		if contains(classes(author), "h-card") {
			authorName = text(firstWithClass(author, "p-name"))
		}
		if authorName == "" {
			authorName = text(author)
		}
	}
	var reply, other []string
	for _, a := range descendants(root, "a") {
		if href := strings.TrimSpace(attr(a, "href")); href != "" {
			if contains(classes(a), "u-in-reply-to") || contains(spacesRe.Split(strings.ToLower(attr(a, "rel")), -1), "in-reply-to") {
				reply = append(reply, href)
			} else {
				other = append(other, href)
			}
		}
	}
	links := []string{}
	for _, l := range append(reply, other...) {
		if !contains(links, l) {
			links = append(links, l)
		}
	}
	item := FeedItem{Title: pageTitle, AllowComments: true, NotifyReplies: true, Links: links}
	if url != nil && phpTruthy(attr(url, "href")) {
		item.URL = attr(url, "href")
	}
	if entry != nil {
		item.Title = text(firstWithClass(entry, "p-name"))
	}
	inner := root
	if content != nil {
		inner = content
	}
	item.HTML = innerHtml(inner)
	item.Author = authorName
	if len(reply) > 0 {
		item.InReplyTo = reply[0]
	}
	item.FeedLinks = shareLinks(item.HTML)
	// A p-name that is the whole entry (an h-entry without e-content) is no title.
	if entry != nil && content == nil && item.Title == text(entry) {
		item.Title = ""
	}
	feed.Items = []FeedItem{item}
	return feed
}
