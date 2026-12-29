package pups

// Identity tokens: an app with the scope `identity-tokens` exchanges its access token at the token endpoint
// (RFC 8693) for a token that says that the owner acts, through the app, at one other site: a JWT as in RFC 9068,
// signed with RS256 and valid for a minute. The server makes its RSA key pair on first use and keeps it in
// data/identity-key.json, outside the storage, where nothing serves it; the public key is the JWK Set at
// /pups/jwks.json. Every issued token is logged in data/identity-log.json for 30 days, and the apps page shows where
// each app acted as the owner. Config.IdentityTokens is always on in pups-go (Go has RSA built in); tests turn it
// off. The servers in TypeScript share the same rules in pups-ui's identity-tokens.ts.
//
// IDENTITY_SCOPE is in paths.go.

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"time"
)

const TOKEN_EXCHANGE = "urn:ietf:params:oauth:grant-type:token-exchange"
const ACCESS_TOKEN_TYPE = "urn:ietf:params:oauth:token-type:access_token"
const JWT_TOKEN_TYPE = "urn:ietf:params:oauth:token-type:jwt"

// IDENTITY_TOKEN_TTL in seconds: Identity Tokens recommends 60, and allows at most 300.
const IDENTITY_TOKEN_TTL = 60

// READ_TOKEN_TTL: seconds that a read token lives, for fetching personal feeds (Identity Tokens "Read tokens": at most
// 86,400, recommended).
const READ_TOKEN_TTL = 86_400

// IDENTITY_TOKENS_PER_MINUTE: identity tokens per grant and minute; more get 429.
const IDENTITY_TOKENS_PER_MINUTE = 60

// IDENTITY_LOG_MS: how long the log of issued tokens is kept (Identity Tokens "Log": at least 30 days).
const IDENTITY_LOG_MS = 30 * 24 * 3600_000

// JWKS_MAX_AGE: seconds that verifiers may cache the JWK Set (Identity Tokens: at most 3600).
const JWKS_MAX_AGE = 600

// JWKS_PATH is where the JWK Set is, relative to the base. No app can write there: well-known paths can't be in
// /pups/ (config.go).
const JWKS_PATH = "/pups/jwks.json"

var (
	audienceRe      = regexp.MustCompile(`^https://((?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)(?::(0|[1-9][0-9]{0,4}))?$`)
	localAudienceRe = regexp.MustCompile(`\.(local|localhost)$|(^|\.)([0-9]+|0x[0-9a-f]*)$`)
	subjectTokenRe  = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,256}$`)
)

// isAudience: whether value is an audience that Identity Tokens allows: exactly one https origin as the URL parser
// writes it (lowercase host in ASCII form, a port only if it isn't 443), without path, `/`, query, user info or
// fragment, and not a local name or an IP address. Stricter than the URL parser in one way: the labels of the host are
// letters, digits and inner hyphens only.
func isAudience(value string) bool {
	if len(value) > LimitURL {
		return false
	}
	m := audienceRe.FindStringSubmatch(value)
	if m == nil {
		return false
	}
	port, _ := strconv.Atoi(m[2])
	// A host whose last label is a number is an IPv4 address to the URL parser.
	return m[2] != "443" && port <= 65535 && !localAudienceRe.MatchString(m[1])
}

// ExchangeRequestResult is a checked token exchange request: SubjectToken, Audience and Read (a read token), or the
// Error and its Description.
type ExchangeRequestResult struct {
	SubjectToken string
	Audience     string
	Read         bool
	Error        string
	Description  string
}

// exchangeRequest checks a token exchange request (Identity Tokens "Token exchange"), apart from the subject token,
// which the caller looks up: an access token as subject, no `resource`, `actor_token` or other `requested_token_type`
// than a JWT, one audience, and no `scope` but `read`, which asks for a read token.
func exchangeRequest(form Params) ExchangeRequestResult {
	fail := func(err, description string) ExchangeRequestResult {
		return ExchangeRequestResult{Error: err, Description: description}
	}
	subjectToken := field(form, "subject_token", LimitToken)
	if subjectToken == nil {
		return fail("invalid_request", "subject_token is required")
	}
	// Access tokens are URL-safe strings (ours: 43 base64url characters).
	if !subjectTokenRe.MatchString(*subjectToken) {
		return fail("invalid_request", "subject_token is not an access token")
	}
	if fieldValue(form, "subject_token_type", LimitURL) != ACCESS_TOKEN_TYPE {
		return fail("invalid_request", "subject_token_type must be "+ACCESS_TOKEN_TYPE)
	}
	for _, name := range []string{"resource", "actor_token", "actor_token_type"} {
		if has(form, name) {
			return fail("invalid_request", name+" is not supported")
		}
	}
	// Only the exact value `read` is accepted, so no other value goes anywhere.
	scopes := form["scope"]
	if len(scopes) > 1 || len(scopes) == 1 && scopes[0] != "read" {
		return fail("invalid_scope", "scope may only be read, for a read token")
	}
	if has(form, "requested_token_type") && fieldValue(form, "requested_token_type", LimitURL) != JWT_TOKEN_TYPE {
		return fail("invalid_request", "requested_token_type must be "+JWT_TOKEN_TYPE)
	}
	audiences := form["audience"]
	if len(audiences) != 1 || !isAudience(audiences[0]) {
		return fail("invalid_target", "audience must be one https origin, such as https://polls.example.com, without a path")
	}
	return ExchangeRequestResult{SubjectToken: *subjectToken, Audience: audiences[0], Read: len(scopes) > 0}
}

// --- The key ---------------------------------------------------------------------------------------

func identityKeyFile(c *Config) string {
	return c.DataDir + "/identity-key.json"
}

// SigningKey is data/identity-key.json: the key that signs identity tokens. Pem is the private key (PKCS #8), N and E
// the public key (base64url).
type SigningKey struct {
	Kid       string `json:"kid"`
	CreatedAt int64  `json:"createdAt"`
	Pem       string `json:"pem"`
	N         string `json:"n"`
	E         string `json:"e"`
}

func readSigningKey(file string) *SigningKey {
	var k SigningKey
	if !jsonUnmarshal([]byte(readFileOr(file, "null")), &k) || k.Kid == "" || k.Pem == "" {
		return nil
	}
	return &k
}

// signingKey is the key that signs identity tokens, made on first use; with replace, a new one in place of it, at
// once (Identity Tokens "Compromise"). It is made under the state lock, so that parallel requests don't make two, and
// stored with mode 0600.
func signingKey(ctx *Ctx, replace bool) SigningKey {
	file := identityKeyFile(ctx.Config)
	if !replace {
		if k := readSigningKey(file); k != nil {
			return *k
		}
	}
	return stateLocked(ctx.State, func() SigningKey {
		if k := readSigningKey(file); !replace && k != nil {
			return *k
		}
		pair, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			runtimeError("Cannot make the signing key: %v", err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(pair)
		if err != nil {
			runtimeError("Cannot make the signing key: %v", err)
		}
		now := ctx.Now()
		k := SigningKey{Kid: time.UnixMilli(now).UTC().Format("2006-01-02") + "-" + randomToken(6), CreatedAt: now,
			Pem: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
			N:   b64url(pair.N.Bytes()), E: b64url(big.NewInt(int64(pair.E)).Bytes())}
		writeAtomic(file, jsonPretty(k), 0o600)
		event := "identity.key-created"
		if replace {
			event = "identity.key-replaced"
		}
		Log.Event(event, "kid", k.Kid)
		return k
	})
}

// JWK is a public key of the JWK Set, its members in RFC 7517's order.
type JWK struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// JWKSet is the JWK Set (RFC 7517) with the public key.
type JWKSet struct {
	Keys []JWK `json:"keys"`
}

// jwkSet is the JWK Set with the public key.
func jwkSet(key SigningKey) JWKSet {
	return JWKSet{Keys: []JWK{{Kty: "RSA", Use: "sig", Alg: "RS256", Kid: key.Kid, N: key.N, E: key.E}}}
}

// IdentityClaims are the claims of an identity token (Identity Tokens "The token"), in their order. Callers set Iss,
// Sub, Aud and ClientID; signIdentityToken() the rest.
type IdentityClaims struct {
	Iss      string `json:"iss"`
	Sub      string `json:"sub"`
	Aud      string `json:"aud"`
	ClientID string `json:"client_id"`
	Scope    string `json:"scope,omitempty"`
	Iat      int64  `json:"iat"`
	Exp      int64  `json:"exp"`
	Jti      string `json:"jti"`
}

type jwtHeader struct {
	Typ string `json:"typ"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// privateKey parses the PEM of a signing key (PKCS #8, or PKCS #1).
func privateKey(p string) *rsa.PrivateKey {
	block, _ := pem.Decode([]byte(p))
	if block == nil {
		runtimeError("Cannot sign the identity token: the key is not PEM")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if r, ok := k.(*rsa.PrivateKey); ok {
			return r
		}
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		runtimeError("Cannot sign the identity token: %v", err)
	}
	return k
}

// signIdentityToken signs an identity token (Identity Tokens "The token"), valid for IDENTITY_TOKEN_TTL seconds; with
// read, a read token, with `"scope": "read"`, valid for READ_TOKEN_TTL seconds. claims: Iss, Sub, Aud, ClientID.
func signIdentityToken(key SigningKey, claims IdentityClaims, now int64, read bool) string {
	part := func(v any) string { return b64url([]byte(jsonEncode(v))) }
	iat := now / 1000
	claims.Scope, claims.Iat, claims.Exp, claims.Jti = "", iat, iat+IDENTITY_TOKEN_TTL, randomToken(16)
	if read {
		claims.Scope, claims.Exp = "read", iat+READ_TOKEN_TTL
	}
	input := part(jwtHeader{Typ: "at+jwt", Alg: "RS256", Kid: key.Kid}) + "." + part(claims)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, privateKey(key.Pem), crypto.SHA256, digest[:])
	if err != nil {
		runtimeError("Cannot sign the identity token: %v", err)
	}
	return input + "." + b64url(signature)
}

// --- The log ---------------------------------------------------------------------------------------

func identityLogFile(c *Config) string {
	return c.DataDir + "/identity-log.json"
}

// IdentityLogEntry is an issued identity token in data/identity-log.json; Read for a read token.
type IdentityLogEntry struct {
	At       int64  `json:"at"`
	Grant    string `json:"grant"`
	ClientID string `json:"clientId"`
	Audience string `json:"audience"`
	Read     bool   `json:"read,omitempty"`
}

// identityLog are the issued identity tokens of the last 30 days, oldest first.
func identityLog(ctx *Ctx) []IdentityLogEntry {
	var raw []json.RawMessage
	jsonUnmarshal([]byte(readFileOr(identityLogFile(ctx.Config), "[]")), &raw)
	since := ctx.Now() - IDENTITY_LOG_MS
	out := []IdentityLogEntry{}
	for _, r := range raw {
		v, _ := jsonDecode(r)
		e := asObj(v)
		at, isInt := asInt(e["at"])
		grant, isGrant := e["grant"].(string)
		audience, isAudience := e["audience"].(string)
		if isInt && at > since && isGrant && isAudience {
			out = append(out, IdentityLogEntry{At: at, Grant: grant, ClientID: str(e["clientId"]), Audience: audience, Read: e["read"] == true})
		}
	}
	return out
}

// logIdentityToken logs an identity token of the grant for the audience (read: a read token), under the state lock.
// False, and nothing logged, if the grant had IDENTITY_TOKENS_PER_MINUTE tokens in the last minute.
func logIdentityToken(ctx *Ctx, grant Grant, audience string, read bool) bool {
	return stateLocked(ctx.State, func() bool {
		now := ctx.Now()
		log := identityLog(ctx)
		recent := 0
		for _, e := range log {
			if e.Grant == grant.ID && e.At > now-60_000 {
				recent++
			}
		}
		if recent >= IDENTITY_TOKENS_PER_MINUTE {
			return false
		}
		log = append(log, IdentityLogEntry{At: now, Grant: grant.ID, ClientID: grant.ClientID, Audience: audience, Read: read})
		writeAtomic(identityLogFile(ctx.Config), jsonEncode(log), 0o600)
		return true
	})
}

// IdentityUse is where an app acted as the owner: per audience, how often (Reads of them read tokens) and when it
// last did (ms).
type IdentityUse struct {
	Audience string
	Count    int
	Reads    int
	Last     int64
}

// identityUses: where the grant's app acted as the owner, the latest first.
func identityUses(log []IdentityLogEntry, grantId string) []IdentityUse {
	uses := []IdentityUse{}
	index := map[string]int{}
	for _, e := range log {
		if e.Grant != grantId {
			continue
		}
		i, ok := index[e.Audience]
		if !ok {
			i = len(uses)
			index[e.Audience] = i
			uses = append(uses, IdentityUse{Audience: e.Audience})
		}
		u := &uses[i]
		u.Count++
		if e.Read {
			u.Reads++
		}
		u.Last = max(u.Last, e.At)
	}
	sort.SliceStable(uses, func(i, j int) bool { return uses[i].Last > uses[j].Last })
	return uses
}
