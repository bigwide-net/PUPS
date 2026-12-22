package pups

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ClientError is a client metadata document that can't be used; shown to the owner.
type ClientError struct{ Message string }

func (e *ClientError) Error() string { return e.Message }

func clientError(format string, args ...any) {
	panic(&ClientError{fmt.Sprintf(format, args...)})
}

const MAX_DOC_BYTES = 64 * 1024

// FETCH_TIMEOUT is in seconds.
const FETCH_TIMEOUT = 5
const MAX_CACHE_MS = 24 * 3600_000
const MAX_REDIRECT_URIS = 20

// MAX_NAME_CHARS: client_name may have this many characters; at most 100 are shown.
const MAX_NAME_CHARS = 1000

// --- SSRF protection -------------------------------------------------------------------------

var (
	privateV4 = prefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24",
		"192.0.2.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4")
	privateV6 = prefixes("::/128", "::1/128", "64:ff9b::/96", "100::/64", "2001:db8::/32", "fc00::/7", "fe80::/10", "ff00::/8")
)

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, p := range list {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}

// isPublicAddress: is an IP address public? Private, loopback, link-local, CGNAT, documentation, multicast and reserved
// ranges are not.
func isPublicAddress(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Zone() != "" {
		return false
	}
	if a.Is4In6() {
		return isPublicAddress(a.Unmap().String())
	}
	ranges := privateV6
	if a.Is4() {
		ranges = privateV4
	}
	for _, p := range ranges {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// resolveHost is all IPv4 and IPv6 addresses of a host name (/etc/hosts included).
func resolveHost(host string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), FETCH_TIMEOUT*time.Second)
	defer cancel()
	addrs, _ := net.DefaultResolver.LookupIPAddr(ctx, host)
	out := []string{}
	for _, a := range addrs {
		if s := a.IP.String(); a.Zone == "" && !contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// HttpRequestOpts are httpRequest()'s options. Zero values mean the defaults: Timeout FETCH_TIMEOUT seconds,
// MaxBytes MAX_DOC_BYTES, no extra CA, private addresses allowed.
type HttpRequestOpts struct {
	// PublicOnly: refuse hosts that resolve to a non-public address (SSRF protection).
	PublicOnly bool
	// ExtraCa is the path of a PEM file with an extra CA (e.g. mkcert's), trusted besides the system's.
	ExtraCa string
	// Timeout in seconds, for the connection and for the whole request.
	Timeout float64
	// MaxBytes: larger bodies are not returned.
	MaxBytes int64
}

// HttpRequestResult is httpRequest()'s answer: headers by lowercase name; Body is nil if it was larger than MaxBytes.
type HttpRequestResult struct {
	Status  int
	Headers map[string]string
	Body    *string
}

var httpURLRe = regexp.MustCompile(`(?i)^(https?)://([a-z0-9.-]+|\[[0-9a-f:]+\])(?::(\d+))?(/[^\s#]*)?$`)

// httpRequest is a minimal HTTP client without redirects. It connects to an address it resolved and checked itself,
// so DNS rebinding can't get around the address check, and verifies the certificate against the host name. Panics
// with a RuntimeError on network errors.
func httpRequest(method, rawURL string, headers H, body string, opts HttpRequestOpts) HttpRequestResult {
	m := httpURLRe.FindStringSubmatch(rawURL)
	if m == nil {
		runtimeError("Invalid URL")
	}
	scheme, host := strings.ToLower(m[1]), m[2]
	port := m[3]
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[scheme]
	}
	target := m[4]
	if target == "" {
		target = "/"
	}
	bare := strings.Trim(host, "[]")
	ips := []string{bare}
	if net.ParseIP(bare) == nil {
		ips = resolveHost(host)
	}
	if len(ips) == 0 {
		runtimeError("%s could not be resolved", host)
	}
	if opts.PublicOnly {
		for _, ip := range ips {
			if !isPublicAddress(ip) {
				runtimeError("%s resolves to a non-public address", host)
			}
		}
	}
	// IPv4 first.
	sort.SliceStable(ips, func(i, j int) bool { return !strings.Contains(ips[i], ":") && strings.Contains(ips[j], ":") })
	ip := ips[0]
	timeout := time.Duration(float64(time.Second) * opts.Timeout)
	if opts.Timeout <= 0 {
		timeout = FETCH_TIMEOUT * time.Second
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = MAX_DOC_BYTES
	}
	dialer := &net.Dialer{Timeout: timeout}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil,
			// Pinned to the address that was checked.
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip, port))
			},
			TLSClientConfig:       &tls.Config{ServerName: bare, RootCAs: caBundle(opts.ExtraCa)},
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			DisableKeepAlives:     true,
			DisableCompression:    true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	authority := host
	if m[3] != "" {
		authority += ":" + m[3]
	}
	u, err := url.Parse(scheme + "://" + authority + target)
	if err != nil {
		runtimeError("Invalid URL")
	}
	req, err := http.NewRequest(method, u.String(), strings.NewReader(body))
	if err != nil {
		runtimeError("Invalid URL")
	}
	req.Header.Set("User-Agent", "pups-go/"+VERSION)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			runtimeError("timeout")
		}
		runtimeError("Connection to %s failed: %v", host, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		runtimeError("timeout")
	}
	out := HttpRequestResult{Status: res.StatusCode, Headers: map[string]string{}}
	for k, v := range res.Header {
		out.Headers[strings.ToLower(k)] = strings.TrimSpace(v[len(v)-1])
	}
	if int64(len(data)) <= maxBytes {
		s := string(data)
		out.Body = &s
	}
	return out
}

var (
	caMu    sync.Mutex
	caCache = map[string]*x509.CertPool{}
)

// caBundle is the system's CAs plus an extra CA (e.g. mkcert's), or nil (the system's) without one. pups-php writes
// them into one file; here it is a pool, cached per file and modification time.
func caBundle(extraCa string) *x509.CertPool {
	if extraCa == "" {
		return nil
	}
	st, err := os.Stat(extraCa)
	if err != nil {
		return nil
	}
	key := fmt.Sprintf("%s %d", extraCa, st.ModTime().UnixNano())
	caMu.Lock()
	defer caMu.Unlock()
	if p := caCache[key]; p != nil {
		return p
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	pool.AppendCertsFromPEM([]byte(readFileOr(extraCa, "")))
	caCache[key] = pool
	return pool
}

// httpsFetchDoc fetches a client metadata document over HTTPS: 5 s timeout, 64 KB limit, no redirects, public
// addresses only.
func httpsFetchDoc(c *Config) func(url string) ClientFetchResult {
	return func(url string) ClientFetchResult {
		r := httpRequest("GET", url, H{"Accept": "application/json"}, "", HttpRequestOpts{PublicOnly: !c.AllowPrivateClients, ExtraCa: c.ExtraCa})
		out := ClientFetchResult{Status: r.Status, CacheControl: r.Headers["cache-control"], TooLarge: r.Body == nil}
		if r.Body != nil {
			out.Body = *r.Body
		}
		return out
	}
}

// --- Validation ------------------------------------------------------------------------------

// URL_CHARS are URL path and query characters that are already in canonical form (no percent-encoding needed), for
// a regular expression's character class.
const URL_CHARS = `A-Za-z0-9\-._~!$&'()*+,;=:@/%`

var (
	clientSchemeRe = regexp.MustCompile(`(?i)^([a-z][a-z0-9+.-]*):`)
	clientIdRe     = regexp.MustCompile(`^https://([^/?#]*)(/[^?#]*)?$`)
	portSuffixRe   = regexp.MustCompile(`:\d*$`)
	ipv4Re         = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}$`)
	urlPathRe      = regexp.MustCompile(`^[` + URL_CHARS + `]*$`)
	dotSegmentRe   = regexp.MustCompile(`(?i)/(\.|%2e){1,2}(/|$)`)
	onClientHostRe = regexp.MustCompile(`^https://([a-z0-9.-]+)(/[` + URL_CHARS + `?]*)?$`)
	loopbackRe     = regexp.MustCompile(`(?s)^(http://(?:127\.0\.0\.1|\[::1\]))(?::\d{1,5})?(/.*)?$`)
	redirectUriRe  = regexp.MustCompile(`^(?:https://([a-z0-9.-]+)(?::\d{1,5})?|http://(?:127\.0\.0\.1|\[::1\])(?::\d{1,5})?)(/[` + URL_CHARS + `?]*)?$`)
	noCacheRe      = regexp.MustCompile(`(?i)no-store|no-cache|private`)
	maxAgeRe       = regexp.MustCompile(`(?i)max-age=(\d+)`)
)

// parseClientId validates a client_id URL: HTTPS, a domain name, a path, nothing else, and in canonical form.
// Returns its host. Panics with a ClientError.
func parseClientId(clientId string, c *Config) string {
	if m := clientSchemeRe.FindStringSubmatch(clientId); m == nil || strings.ToLower(m[1]) != "https" {
		clientError("client_id must be an HTTPS URL")
	}
	m := clientIdRe.FindStringSubmatch(clientId)
	if m == nil {
		clientError("client_id must not contain user info, a port, a query or a fragment")
	}
	host, path := m[1], m[2]
	if strings.Contains(host, "@") || portSuffixRe.MatchString(host) {
		clientError("client_id must not contain user info, a port, a query or a fragment")
	}
	if path == "" || path == "/" {
		clientError("client_id must have a path")
	}
	if ipv4Re.MatchString(host) || strings.HasPrefix(host, "[") || !strings.Contains(host, ".") || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		clientError("client_id must be on a domain name")
	}
	if !isHostName(host) {
		clientError("The host of client_id may contain only lowercase letters, digits, hyphens and dots (IDNs in punycode)")
	}
	if !urlPathRe.MatchString(path) || badPercent.MatchString(path) || dotSegmentRe.MatchString(path) {
		clientError("client_id is not in canonical form (normalized, percent-encoded path)")
	}
	if host == c.Host {
		clientError("client_id can't be on this server's own host")
	}
	return host
}

// onClientHost: client_uri and logo_uri must be on the client host, with or without a leading `www.`.
func onClientHost(url any, clientHost string) bool {
	if !isCleanUrlString(url) {
		return false
	}
	m := onClientHostRe.FindStringSubmatch(url.(string))
	if m == nil {
		return false
	}
	h := m[1]
	return h == clientHost || h == "www."+clientHost || strings.HasPrefix(clientHost, "www.") && h == clientHost[4:]
}

// loopbackWithoutPort is a loopback redirect URI without its port, or nil.
func loopbackWithoutPort(uri string) *string {
	m := loopbackRe.FindStringSubmatch(uri)
	if m == nil {
		return nil
	}
	path := m[2]
	if path == "" {
		path = "/"
	}
	s := m[1] + path
	return &s
}

func validRedirectUri(r any) bool {
	if !isCleanUrlString(r) || strings.Contains(r.(string), "#") {
		return false
	}
	m := redirectUriRe.FindStringSubmatch(r.(string))
	return m != nil && (m[1] == "" || isHostName(m[1]))
}

// ValidateMetadataResult is a client, from its validated metadata document. Name is sanitized for display (nil if
// none); URI and Logo are "" if missing.
type ValidateMetadataResult struct {
	ClientID     string
	ClientHost   string
	RedirectURIs []string
	Name         *string
	URI          string
	Logo         string
}

// validateMetadata validates a fetched client metadata document. Panics with a ClientError.
func validateMetadata(doc any, clientId, clientHost string) ValidateMetadataResult {
	d := asObj(doc)
	if d == nil {
		if l, isList := doc.([]any); !isList || len(l) > 0 {
			clientError("The client metadata document is not a JSON object")
		}
		d = obj{}
	}
	if str(d["client_id"]) != clientId {
		clientError("client_id in the client metadata document does not match its URL")
	}
	uris, isList := d["redirect_uris"].([]any)
	valid := isList && len(uris) > 0 && len(uris) <= MAX_REDIRECT_URIS
	redirectUris := []string{}
	for _, r := range uris {
		valid = valid && validRedirectUri(r)
		if s, ok := r.(string); ok {
			redirectUris = append(redirectUris, s)
		}
	}
	if !valid {
		clientError("redirect_uris must be a non-empty array of at most %d HTTPS URLs with a DNS host name, or loopback (http://127.0.0.1, http://[::1]) URLs, without whitespace or control characters, each at most 2048 characters", MAX_REDIRECT_URIS)
	}
	for _, f := range []string{"client_uri", "logo_uri"} {
		if d[f] != nil && !onClientHost(d[f], clientHost) {
			clientError("%s must be an HTTPS URL on the client host %s (optionally with or without www.)", f, clientHost)
		}
	}
	name := d["client_name"]
	if s, isStr := name.(string); name != nil && (!isStr || charCount(s) > MAX_NAME_CHARS) {
		clientError("client_name must be a string of at most %d characters", MAX_NAME_CHARS)
	}
	if m := d["token_endpoint_auth_method"]; m != nil && m != "none" {
		clientError(`Only public clients (token_endpoint_auth_method "none") are supported`)
	}
	// The name is self-declared text: sanitized for display.
	return ValidateMetadataResult{ClientID: clientId, ClientHost: clientHost, RedirectURIs: redirectUris, Name: sanitizeText(name, 100),
		URI: str(d["client_uri"]), Logo: str(d["logo_uri"])}
}

// cacheMs is how long Cache-Control allows to cache a document, at most MAX_CACHE_MS.
func cacheMs(cacheControl string) int64 {
	if cacheControl == "" || noCacheRe.MatchString(cacheControl) {
		return 0
	}
	m := maxAgeRe.FindStringSubmatch(cacheControl)
	if m == nil {
		return 0
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || n > MAX_CACHE_MS/1000 {
		return MAX_CACHE_MS
	}
	return n * 1000
}

// jsonDecodeDepth is json_decode() with a maximum depth (nested arrays and objects), like PHP's depth argument.
func jsonDecodeDepth(data []byte, depth int) (any, bool) {
	v, ok := jsonDecode(data)
	return v, ok && jsonDepth(v) <= depth
}

func jsonDepth(v any) int {
	d := 0
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			d = max(d, jsonDepth(e))
		}
	case map[string]any:
		for _, e := range x {
			d = max(d, jsonDepth(e))
		}
	default:
		return 0
	}
	return d + 1
}

// CachedClient is an entry of data/clients.json: a client metadata document and when it expires.
type CachedClient struct {
	Doc       json.RawMessage `json:"doc"`
	ExpiresAt int64           `json:"expiresAt"`
}

// clientCache is data/clients.json in its order: client IDs and entries.
type clientCache struct {
	ids     []string
	entries map[string]CachedClient
}

func readClientCache(file string) clientCache {
	cc := clientCache{entries: map[string]CachedClient{}}
	d := json.NewDecoder(strings.NewReader(readFileOr(file, "{}")))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return cc
	}
	for d.More() {
		t, err := d.Token()
		k, isStr := t.(string)
		var e CachedClient
		if err != nil || !isStr || d.Decode(&e) != nil {
			return clientCache{entries: map[string]CachedClient{}}
		}
		if _, dup := cc.entries[k]; !dup {
			cc.ids = append(cc.ids, k)
		}
		cc.entries[k] = e
	}
	return cc
}

func (cc clientCache) encode() string {
	var b bytes.Buffer
	b.WriteString("{")
	for i, k := range cc.ids {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(jsonEncode(k) + ":" + jsonEncode(cc.entries[k]))
	}
	b.WriteString("}")
	return b.String()
}

// ClientLoader loads client metadata documents, with a cache in data/clients.json that follows Cache-Control (at
// most 24 hours).
type ClientLoader struct {
	config *Config
	state  *State
	fetch  func(url string) ClientFetchResult
	// mu protects clients.json.
	mu sync.Mutex
}

// NewClientLoader makes the loader; a nil fetch is the real HTTPS fetch (httpsFetchDoc()).
func NewClientLoader(config *Config, state *State, fetch func(url string) ClientFetchResult) *ClientLoader {
	if fetch == nil {
		fetch = httpsFetchDoc(config)
	}
	return &ClientLoader{config: config, state: state, fetch: fetch}
}

func (l *ClientLoader) cacheFile() string {
	return l.config.DataDir + "/clients.json"
}

// Load is the client of a client_id: from the cache, or fetched and validated. Panics with a ClientError.
func (l *ClientLoader) Load(clientId string) ValidateMetadataResult {
	host := parseClientId(clientId, l.config)
	now := l.state.Now()
	l.mu.Lock()
	cache := readClientCache(l.cacheFile())
	l.mu.Unlock()
	if cached, ok := cache.entries[clientId]; ok && cached.ExpiresAt > now {
		Log.Event("cimd.cached", "clientId", clientId, "expires", time.Unix(cached.ExpiresAt/1000, 0).UTC().Format("2006-01-02T15:04:05+00:00"))
		doc, _ := jsonDecode(cached.Doc)
		return validateMetadata(doc, clientId, host)
	}
	var res ClientFetchResult
	func() {
		defer func() {
			if r := recover(); r != nil {
				msg := errorOf(r).Error()
				Log.Event("cimd.fetch-failed", "clientId", clientId, "error", msg)
				clientError("The client metadata document at %s could not be fetched: %s", clientId, msg)
			}
		}()
		res = l.fetch(clientId)
	}()
	var body any
	if !res.TooLarge {
		body = res.Body
	}
	Log.Event("cimd.fetched", "clientId", clientId, "status", res.Status, "cacheControl", nonEmpty(res.CacheControl), "body", body)
	if res.Status >= 300 && res.Status < 400 {
		clientError("The client metadata document must be served without redirects")
	}
	if res.Status != 200 {
		clientError("Fetching the client metadata document returned HTTP %d", res.Status)
	}
	if res.TooLarge || len(res.Body) > MAX_DOC_BYTES {
		clientError("The client metadata document is larger than 64 KB")
	}
	doc, ok := jsonDecodeDepth([]byte(res.Body), 64)
	if !ok {
		clientError("The client metadata document is not valid JSON")
	}
	var client ValidateMetadataResult
	if e := try[*ClientError](func() { client = validateMetadata(doc, clientId, host) }); e != nil {
		Log.Event("cimd.invalid", "clientId", clientId, "error", e.Message)
		panic(e)
	}
	if ttl := cacheMs(res.CacheControl); ttl != 0 {
		l.mu.Lock()
		defer l.mu.Unlock()
		cache = readClientCache(l.cacheFile())
		// Anyone can make the server fetch documents, so the cache keeps only the newest 50.
		var ids []string
		for _, k := range cache.ids {
			if cache.entries[k].ExpiresAt > now {
				ids = append(ids, k)
			}
		}
		kept := clientCache{entries: map[string]CachedClient{}}
		for _, k := range ids[max(0, len(ids)-49):] {
			if k != clientId {
				kept.ids = append(kept.ids, k)
				kept.entries[k] = cache.entries[k]
			}
		}
		kept.ids = append(kept.ids, clientId)
		kept.entries[clientId] = CachedClient{Doc: json.RawMessage(res.Body), ExpiresAt: now + ttl}
		writeAtomic(l.cacheFile(), kept.encode())
	}
	return client
}

// redirectUriAllowed: an exact match; for loopback redirect URIs the port is ignored (RFC 8252).
func redirectUriAllowed(client ValidateMetadataResult, redirectUri string) bool {
	if contains(client.RedirectURIs, redirectUri) {
		return true
	}
	if !validRedirectUri(redirectUri) {
		return false
	}
	req := loopbackWithoutPort(redirectUri)
	if req == nil {
		return false
	}
	for _, r := range client.RedirectURIs {
		if l := loopbackWithoutPort(r); l != nil && *l == *req {
			return true
		}
	}
	return false
}
