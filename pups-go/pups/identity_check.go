package pups

// Checking the identity tokens of others (Identity Tokens "Checking a token"), for restricted feeds. The keys come
// from the host-meta.json of the token's domain and the JWK Set it names, and are kept in memory. The servers in
// TypeScript share the same rules in pups-ui's identity-check.ts.

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IDENTITY_SKEW: seconds of clock skew.
const IDENTITY_SKEW = 60

// IDENTITY_MAX_TTL and IDENTITY_MAX_READ_TTL are the lifetimes that Identity Tokens allows, in seconds: without a
// scope, and of a read token.
const IDENTITY_MAX_TTL = 300
const IDENTITY_MAX_READ_TTL = 86_400

// IDENTITY_MIN_KEEP and IDENTITY_MAX_KEEP: how long keys are kept (ms): as their HTTP headers say, but within these
// limits.
const IDENTITY_MIN_KEEP = 300_000
const IDENTITY_MAX_KEEP = 3600_000

// IDENTITY_FAILURE_KEEP: how long a domain without usable keys is remembered (ms).
const IDENTITY_FAILURE_KEEP = 60_000

// IDENTITY_REFETCH: after a token with an unknown `kid`, the keys are fetched again at most this often (ms).
const IDENTITY_REFETCH = 300_000

// IDENTITY_DISCOVERIES started per minute, over all domains: nobody can use the server to flood others with requests.
const IDENTITY_DISCOVERIES = 60
const IDENTITY_MAX_CACHED = 1000

// IDENTITY_DEADLINE: after this time, a discovery starts no further request.
const IDENTITY_DEADLINE = 10 * time.Second

var (
	atJwtRe       = regexp.MustCompile(`(?i)^(application/)?at\+jwt$`)
	subjectRe     = regexp.MustCompile(`^https://([^/]+)/$`)
	noStoreRe     = regexp.MustCompile(`(?i)no-store|no-cache`)
	maxAgeHeadRe  = regexp.MustCompile(`(?i)max-age=(\d{1,9})`)
	httpsPrefixRe = regexp.MustCompile(`(?i)^https://`)
)

// DomainIdentity are the issuer and the keys (by kid) of a domain; Issuer is "" if it has none that can be used.
type DomainIdentity struct {
	Issuer    string
	Keys      map[string]*rsa.PublicKey
	At, Until int64
}

// IdentityCache are the identities of other domains, shared by all requests, with the count of discoveries.
type IdentityCache struct {
	mu      sync.Mutex
	hosts   map[string]*DomainIdentity
	minute  int64
	started int
}

// identityHttp is the GET of host-meta.json files and JWK Sets: HTTPS from public addresses, 5 seconds, 64 KB.
func identityHttp(c *Config) func(url string) HTTPResult {
	return func(url string) HTTPResult {
		r := httpRequest("GET", url, H{"Accept": "application/json"}, "", HttpRequestOpts{PublicOnly: !c.AllowPrivateClients, ExtraCa: c.ExtraCa})
		if r.Body == nil {
			runtimeError("%s is larger than %d bytes", url, MAX_DOC_BYTES)
		}
		return HTTPResult{Status: r.Status, Headers: r.Headers, Body: *r.Body}
	}
}

// identityJson fetches a JSON document over HTTPS, with at most 3 redirects. Returns it with how long it may be kept
// (ms). Panics.
func identityJson(ctx *Ctx, url string, deadline time.Time) (obj, int64) {
	c := ctx.Config
	// What this server serves itself, it never fetches.
	var own any
	switch url {
	case c.Origin + "/.well-known/host-meta.json":
		own = currentHostMeta(ctx).Doc
	case c.Base + JWKS_PATH:
		own = jwkSet(signingKey(ctx, false))
	}
	if own != nil {
		v, _ := jsonDecodeString(jsonEncode(own))
		return asObj(v), 0
	}
	for i := 0; i <= MAX_REDIRECTS; i++ {
		if !httpsPrefixRe.MatchString(url) || time.Now().After(deadline) {
			runtimeError("not an https URL, or too slow")
		}
		r := ctx.IdentityHTTP(url)
		if location := r.Headers["location"]; r.Status >= 300 && r.Status < 400 && location != "" {
			url = resolveUrl(url, location)
			continue
		}
		if r.Status != 200 {
			runtimeError("%s answered HTTP %d", url, r.Status)
		}
		v, ok := jsonDecodeDepth([]byte(r.Body), 32)
		if !ok {
			runtimeError("%s is not valid JSON", url)
		}
		var age int64
		cc := r.Headers["cache-control"]
		if m := maxAgeHeadRe.FindStringSubmatch(cc); m != nil && !noStoreRe.MatchString(cc) {
			age, _ = strconv.ParseInt(m[1], 10, 64)
		}
		return asObj(v), min(IDENTITY_MAX_KEEP, max(IDENTITY_MIN_KEEP, age*1000))
	}
	runtimeError("too many redirects")
	return nil, 0
}

// rsaKey is a JWK as a key that may sign identity tokens, or nil.
func rsaKey(k obj) *rsa.PublicKey {
	optional := func(name, value string) bool {
		v, has := k[name]
		return !has || v == value
	}
	n, okN := fromB64url(str(k["n"]))
	e, okE := fromB64url(str(k["e"]))
	if k["kty"] != "RSA" || !optional("use", "sig") || !optional("alg", "RS256") || !okN || !okE || len(e) > 4 {
		return nil
	}
	key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	if bits := key.N.BitLen(); bits < 2048 || bits > 8192 {
		return nil
	}
	return key
}

// discoverIdentity fetches a domain's issuer and keys (Identity Tokens "Announcing the keys").
func discoverIdentity(ctx *Ctx, host string) *DomainIdentity {
	now := ctx.Now()
	out := &DomainIdentity{At: now, Until: now + IDENTITY_FAILURE_KEEP}
	if e := try[error](func() {
		deadline := time.Now().Add(IDENTITY_DEADLINE)
		meta, keep := identityJson(ctx, "https://"+host+"/.well-known/host-meta.json", deadline)
		var link obj
		for _, l := range asList(meta["links"]) {
			if o := asObj(l); o["rel"] == IDENTITY_KEYS_REL {
				link = o
				break
			}
		}
		issuer, href := str(asObj(link["properties"])[ISSUER_PROP]), str(link["href"])
		if issuer == "" || !httpsPrefixRe.MatchString(href) {
			runtimeError("no link to identity keys")
		}
		set, keepKeys := identityJson(ctx, href, deadline)
		keys := map[string]*rsa.PublicKey{}
		list := asList(set["keys"])
		for _, x := range list[:min(len(list), 20)] {
			k := asObj(x)
			kid := str(k["kid"])
			if key := rsaKey(k); kid != "" && key != nil && keys[kid] == nil {
				keys[kid] = key
			}
		}
		out.Issuer, out.Keys, out.Until = issuer, keys, now+min(keep, keepKeys)
	}); e != nil {
		Log.Event("identity.discovery-failed", "host", host, "error", e.Error())
	}
	return out
}

// identityOf is the identity of a domain, from the cache, or fetched, also if it is old and lacks the key kid. Panics
// 429.
func identityOf(ctx *Ctx, host, kid string) *DomainIdentity {
	if "https://"+host == ctx.Config.Origin {
		return discoverIdentity(ctx, host)
	}
	cache := ctx.Identities
	now := ctx.Now()
	cache.mu.Lock()
	known := cache.hosts[host]
	if known != nil && known.Until > now && (known.Issuer == "" || known.Keys[kid] != nil || now-known.At < IDENTITY_REFETCH) {
		cache.mu.Unlock()
		return known
	}
	if minute := now / 60_000; cache.minute != minute {
		cache.minute, cache.started = minute, 0
	}
	busy := cache.started >= IDENTITY_DISCOVERIES
	if !busy {
		cache.started++
	}
	cache.mu.Unlock()
	if busy {
		fail(429, "rate_limited", "Too many domains to check; try again in a minute", H{"Retry-After": "60"})
	}
	// Not under the lock: other requests go on while the domain answers.
	fresh := discoverIdentity(ctx, host)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if len(cache.hosts) >= IDENTITY_MAX_CACHED {
		oldest := ""
		for h, k := range cache.hosts {
			if k.Until <= now {
				delete(cache.hosts, h)
			} else if oldest == "" || k.At < cache.hosts[oldest].At {
				oldest = h
			}
		}
		if len(cache.hosts) >= IDENTITY_MAX_CACHED {
			delete(cache.hosts, oldest)
		}
	}
	cache.hosts[host] = fresh
	return fresh
}

// checkIdentityToken checks an identity token, the cheap checks first, so that a bad token never makes the server
// fetch anything. Returns the domain that acts, or "" for a token that isn't valid. Tokens with the scope `read` are
// for GET and HEAD of feeds only; the caller sees to that. Panics 429 if there are too many unknown domains.
func checkIdentityToken(ctx *Ctx, token string) string {
	c := ctx.Config
	parts := strings.Split(token, ".")
	if len(token) > LimitHeader || len(parts) != 3 {
		return ""
	}
	part := func(s string) obj {
		b, ok := fromB64url(s)
		if !ok {
			return nil
		}
		v, _ := jsonDecodeDepth(b, 8)
		return asObj(v)
	}
	header, claims := part(parts[0]), part(parts[1])
	signature, ok := fromB64url(parts[2])
	if header == nil || claims == nil || !ok {
		return ""
	}
	kid := str(header["kid"])
	if _, crit := header["crit"]; crit || kid == "" || header["alg"] != "RS256" || !atJwtRe.MatchString(str(header["typ"])) || claims["aud"] != c.Origin {
		return ""
	}
	seconds := float64(ctx.Now()) / 1000
	number := func(name string) (float64, bool) {
		n, ok := claims[name].(json.Number)
		if !ok {
			return 0, false
		}
		f, err := n.Float64()
		return f, err == nil
	}
	iat, hasIat := number("iat")
	exp, hasExp := number("exp")
	nbf, hasNbf := number("nbf")
	if !hasIat || !hasExp || exp <= seconds-IDENTITY_SKEW || iat > seconds+IDENTITY_SKEW || hasNbf && nbf > seconds+IDENTITY_SKEW {
		return ""
	}
	ttl := float64(IDENTITY_MAX_TTL)
	if scope, read := claims["scope"]; read {
		if scope != "read" {
			return ""
		}
		ttl = IDENTITY_MAX_READ_TTL
	}
	sub := str(claims["sub"])
	m := subjectRe.FindStringSubmatch(sub)
	if exp-iat > ttl || str(claims["iss"]) == "" || str(claims["client_id"]) == "" || str(claims["jti"]) == "" || m == nil {
		return ""
	}
	host := m[1]
	// The server's own domain is good as it is, also with a port in a test installation.
	if !isMemberDomain(host) && sub != c.Me {
		return ""
	}
	known := identityOf(ctx, host, kid)
	key := known.Keys[kid]
	if key == nil || known.Issuer != claims["iss"] {
		return ""
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) != nil {
		return ""
	}
	return host
}
