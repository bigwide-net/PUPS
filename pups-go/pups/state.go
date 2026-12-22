package pups

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
)

const CODE_TTL = 60_000
const ACCESS_TTL = 3600_000
const REFRESH_TTL = 180 * 24 * 3600_000

// REFRESH_GRACE is how long a replaced refresh token can be retried while its successors are unused (RFC-6 "Grace
// period").
const REFRESH_GRACE = 60_000

// CODE_KEEP: used codes are kept this long after they expire, so that reuse is still detected.
const CODE_KEEP = 24 * 3600_000
const LOGIN_WINDOW = 15 * 60_000
const LOGIN_FREE_FAILURES = 5

// wantsRefresh: identify-only grants get no refresh token: there is nothing to refresh for.
func wantsRefresh(scope string) bool {
	for _, x := range strings.Split(scope, " ") {
		if x != "identify" {
			return true
		}
	}
	return false
}

// Passkey is a registered passkey of the owner (webauthn.go).
type Passkey struct {
	ID         string   `json:"id"`
	Alg        int      `json:"alg"`
	PublicKey  string   `json:"publicKey"`
	Counter    int64    `json:"counter"`
	Transports []string `json:"transports"`
	CreatedAt  int64    `json:"createdAt"`
	LastUsedAt *int64   `json:"lastUsedAt,omitempty"`
}

// Owner holds the owner's credentials.
type Owner struct {
	PasswordHash *string   `json:"passwordHash"`
	Passkeys     []Passkey `json:"passkeys"`
	CreatedAt    int64     `json:"createdAt"`
}

// CodeData is what an authorization code stands for, as the consent screen made it.
type CodeData struct {
	ClientID      string  `json:"clientId"`
	ClientHost    string  `json:"clientHost"`
	ClientName    *string `json:"clientName"`
	RedirectURI   string  `json:"redirectUri"`
	CodeChallenge string  `json:"codeChallenge"`
	Scope         string  `json:"scope"`
}

type Code struct {
	CodeData
	ExpiresAt int64  `json:"expiresAt"`
	UsedAt    *int64 `json:"usedAt"`
}

// Grant is an app's permission, made when its code is redeemed.
type Grant struct {
	ID         string  `json:"id"`
	ClientID   string  `json:"clientId"`
	ClientHost string  `json:"clientHost"`
	ClientName *string `json:"clientName"`
	Scope      string  `json:"scope"`
	CodeHash   string  `json:"codeHash"`
	CreatedAt  int64   `json:"createdAt"`
	LastUsedAt *int64  `json:"lastUsedAt"`
}

type AccessToken struct {
	GrantID   string `json:"grantId"`
	ExpiresAt int64  `json:"expiresAt"`
	Used      bool   `json:"used"`
}

// TokenHashes are the hashes of the tokens a refresh issued.
type TokenHashes struct {
	Access  string  `json:"access"`
	Refresh *string `json:"refresh"`
}

type RefreshToken struct {
	GrantID    string       `json:"grantId"`
	ExpiresAt  int64        `json:"expiresAt"`
	ReplacedAt *int64       `json:"replacedAt"`
	Successor  *TokenHashes `json:"successor"`
}

type Challenge struct {
	Purpose   string `json:"purpose"`
	ExpiresAt int64  `json:"expiresAt"`
}

// Tokens are newly issued tokens; Refresh is nil for identify-only grants.
type Tokens struct {
	Access  string
	Refresh *string
}

// stateData is data/state.json. The field names are pups-php's, so that its data directory works here too.
type stateData struct {
	Secret          string                     `json:"secret"`
	Owner           *Owner                     `json:"owner"`
	Grants          Map[*Grant]                `json:"grants"`
	Codes           Map[*Code]                 `json:"codes"`
	AccessTokens    Map[*AccessToken]          `json:"accessTokens"`
	RefreshTokens   Map[*RefreshToken]         `json:"refreshTokens"`
	ApprovedClients Map[int64]                 `json:"approvedClients"`
	UsedNonces      Map[int64]                 `json:"usedNonces"`
	Challenges      Map[*Challenge]            `json:"challenges"`
	ChallengeOrder  []string                   `json:"challengeOrder,omitempty"`
	LoginFailures   []int64                    `json:"loginFailures"`
	WriteCounters   Map[[2]int64]              `json:"writeCounters"`
	Extra           map[string]json.RawMessage `json:"-"`
}

// State is all state of the installation in one JSON file, data/state.json: the owner's credentials, grants, hashed
// tokens and codes, rate limits. Every method runs as a transaction under the state's mutex: it changes the state in
// memory and writes the file back atomically (temp file + rename) if it changed. A code can therefore be redeemed
// only once, a refresh token rotated only once. One server process owns the data directory.
//
// Tokens and codes are stored only as SHA-256 hashes.
type State struct {
	file  string
	clock func() int64
	mu    sync.Mutex
	d     *stateData
	saved string
	// lockMu is the lock of Locked(), separate from mu, so that fn can call the other methods.
	lockMu sync.Mutex
}

func NewState(dataDir string, clock func() int64) *State {
	return &State{file: dataDir + "/state.json", clock: clock}
}

func (s *State) Now() int64 {
	return s.clock()
}

// tx runs fn with the state loaded and locked; saves it if it changed.
func stateTx[T any](s *State, fn func(d *stateData) T) T {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.d == nil {
		s.load()
	}
	result := fn(s.d)
	s.prune()
	if text := jsonPretty(s.d); text != s.saved {
		writeAtomic(s.file, text)
		s.saved = text
	}
	return result
}

func (s *State) tx(fn func(d *stateData)) {
	stateTx(s, func(d *stateData) struct{} { fn(d); return struct{}{} })
}

func (s *State) load() {
	d := &stateData{}
	text := readFileOr(s.file, "")
	if text != "" {
		if err := json.Unmarshal([]byte(text), d); err != nil {
			runtimeError("Cannot read %s: %v", s.file, err)
		}
	}
	if d.Secret == "" {
		d.Secret = randomToken()
	}
	for _, m := range []func(){
		func() { initMap(&d.Grants) }, func() { initMap(&d.Codes) }, func() { initMap(&d.AccessTokens) },
		func() { initMap(&d.RefreshTokens) }, func() { initMap(&d.ApprovedClients) }, func() { initMap(&d.UsedNonces) },
		func() { initMap(&d.Challenges) }, func() { initMap(&d.WriteCounters) },
	} {
		m()
	}
	if d.LoginFailures == nil {
		d.LoginFailures = []int64{}
	}
	s.d, s.saved = d, text
}

func initMap[V any](m *Map[V]) {
	if *m == nil {
		*m = Map[V]{}
	}
}

// Locked runs fn under the state's lock, e.g. to create a file in the data directory only once (identity.go's
// signing key). fn may call the other methods.
func (s *State) Locked(fn func()) {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	fn()
}

// stateLocked is Locked() with a result.
func stateLocked[T any](s *State, fn func() T) T {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	return fn()
}

// prune removes expired records.
func (s *State) prune() {
	now := s.Now()
	d := s.d
	for k, c := range d.Codes {
		if c.ExpiresAt+CODE_KEEP < now {
			delete(d.Codes, k)
		}
	}
	for k, t := range d.AccessTokens {
		if _, ok := d.Grants[t.GrantID]; t.ExpiresAt < now || !ok {
			delete(d.AccessTokens, k)
		}
	}
	for k, t := range d.RefreshTokens {
		if _, ok := d.Grants[t.GrantID]; t.ExpiresAt < now || !ok {
			delete(d.RefreshTokens, k)
		}
	}
	for k, exp := range d.UsedNonces {
		if exp < now {
			delete(d.UsedNonces, k)
		}
	}
	for k, c := range d.Challenges {
		if c.ExpiresAt < now {
			delete(d.Challenges, k)
		}
	}
	failures := []int64{}
	for _, t := range d.LoginFailures {
		if t > now-24*3600_000 {
			failures = append(failures, t)
		}
	}
	d.LoginFailures = failures
	minute := now / 60_000
	for k, c := range d.WriteCounters {
		if c[0] < minute-1 {
			delete(d.WriteCounters, k)
		}
	}
	order := []string{}
	for _, k := range d.ChallengeOrder {
		if _, ok := d.Challenges[k]; ok {
			order = append(order, k)
		}
	}
	d.ChallengeOrder = order
}

// Secret is the HMAC key for signed form fields.
func (s *State) Secret() string {
	return stateTx(s, func(d *stateData) string { return d.Secret })
}

// --- Owner ---------------------------------------------------------------------------

// Owner is a copy of the owner's credentials, or nil before setup.
func (s *State) Owner() *Owner {
	return stateTx(s, func(d *stateData) *Owner {
		if d.Owner == nil {
			return nil
		}
		o := *d.Owner
		o.Passkeys = append([]Passkey{}, d.Owner.Passkeys...)
		return &o
	})
}

// CreateOwner creates the owner. False if it exists already (setup is single-use).
func (s *State) CreateOwner(passwordHash *string, passkey *Passkey) bool {
	return stateTx(s, func(d *stateData) bool {
		if d.Owner != nil || passwordHash == nil && passkey == nil {
			return false
		}
		o := &Owner{PasswordHash: passwordHash, Passkeys: []Passkey{}, CreatedAt: s.Now()}
		if passkey != nil {
			o.Passkeys = append(o.Passkeys, *passkey)
		}
		d.Owner = o
		return true
	})
}

func (s *State) SetPassword(hash string) {
	s.tx(func(d *stateData) { d.Owner.PasswordHash = &hash })
}

func (s *State) AddPasskey(p Passkey) {
	s.tx(func(d *stateData) { d.Owner.Passkeys = append(d.Owner.Passkeys, p) })
}

func (s *State) RemovePasskey(id string) bool {
	return stateTx(s, func(d *stateData) bool {
		kept := []Passkey{}
		for _, p := range d.Owner.Passkeys {
			if p.ID != id {
				kept = append(kept, p)
			}
		}
		removed := len(kept) != len(d.Owner.Passkeys)
		d.Owner.Passkeys = kept
		return removed
	})
}

// UpdatePasskeyCounter stores a passkey's new signature counter. False if it didn't increase (a cloned
// authenticator).
func (s *State) UpdatePasskeyCounter(id string, counter int64) bool {
	return stateTx(s, func(d *stateData) bool {
		for i := range d.Owner.Passkeys {
			p := &d.Owner.Passkeys[i]
			if p.ID == id {
				if (counter != 0 || p.Counter != 0) && counter <= p.Counter {
					return false
				}
				p.Counter = counter
				now := s.Now()
				p.LastUsedAt = &now
			}
		}
		return true
	})
}

// --- Challenges, nonces and login rate limiting ---------------------------------------

// AddChallenge stores a WebAuthn challenge. Every owner page makes one, so only the newest 100 are kept.
func (s *State) AddChallenge(challenge, purpose string, ttl int64) {
	s.tx(func(d *stateData) {
		d.Challenges[challenge] = &Challenge{Purpose: purpose, ExpiresAt: s.Now() + ttl}
		d.ChallengeOrder = append(d.ChallengeOrder, challenge)
		for len(d.ChallengeOrder) > 100 {
			delete(d.Challenges, d.ChallengeOrder[0])
			d.ChallengeOrder = d.ChallengeOrder[1:]
		}
	})
}

// TakeChallenge consumes a WebAuthn challenge. True if it existed, was unexpired and had this purpose.
func (s *State) TakeChallenge(challenge, purpose string) bool {
	return stateTx(s, func(d *stateData) bool {
		c := d.Challenges[challenge]
		delete(d.Challenges, challenge)
		return c != nil && c.Purpose == purpose && c.ExpiresAt > s.Now()
	})
}

// UseNonce marks a nonce as used. False if it was used before.
func (s *State) UseNonce(nonce string, expiresAt int64) bool {
	return stateTx(s, func(d *stateData) bool {
		if _, ok := d.UsedNonces[nonce]; ok {
			return false
		}
		d.UsedNonces[nonce] = expiresAt
		return true
	})
}

// LoginDelay is the number of milliseconds until the next login attempt is allowed; 0 if allowed now.
func (s *State) LoginDelay() int64 {
	return stateTx(s, func(d *stateData) int64 {
		now := s.Now()
		all := d.LoginFailures
		recent := 0
		for _, t := range all {
			if t > now-LOGIN_WINDOW {
				recent++
			}
		}
		if recent < LOGIN_FREE_FAILURES {
			return 0
		}
		// 5 failures in 15 minutes, then growing delays: 1, 2, 4, … minutes, at most a day.
		delay := math.Min(60_000*math.Pow(2, math.Max(0, float64(len(all)-LOGIN_FREE_FAILURES))), 24*3600_000)
		return max(0, all[len(all)-1]+int64(delay)-now)
	})
}

func (s *State) LoginFailed() int {
	return stateTx(s, func(d *stateData) int {
		d.LoginFailures = append(d.LoginFailures, s.Now())
		return len(d.LoginFailures)
	})
}

func (s *State) LoginSucceeded() {
	s.tx(func(d *stateData) { d.LoginFailures = []int64{} })
}

func (s *State) ClientApproved(clientID string) bool {
	return stateTx(s, func(d *stateData) bool {
		_, ok := d.ApprovedClients[clientID]
		return ok
	})
}

// --- Codes and grants ----------------------------------------------------------------

// CreateCode stores a new authorization code and returns it.
func (s *State) CreateCode(data CodeData) string {
	return stateTx(s, func(d *stateData) string {
		code := randomToken()
		now := s.Now()
		d.Codes[hashToken(code)] = &Code{CodeData: data, ExpiresAt: now + CODE_TTL}
		if _, ok := d.ApprovedClients[data.ClientID]; !ok {
			d.ApprovedClients[data.ClientID] = now
		}
		return code
	})
}

func (s *State) issueTokens(d *stateData, grantID string, withRefresh bool) (Tokens, TokenHashes) {
	now := s.Now()
	access := randomToken()
	t := Tokens{Access: access}
	h := TokenHashes{Access: hashToken(access)}
	d.AccessTokens[h.Access] = &AccessToken{GrantID: grantID, ExpiresAt: now + ACCESS_TTL}
	if withRefresh {
		refresh := randomToken()
		rh := hashToken(refresh)
		t.Refresh, h.Refresh = &refresh, &rh
		d.RefreshTokens[rh] = &RefreshToken{GrantID: grantID, ExpiresAt: now + REFRESH_TTL}
	}
	return t, h
}

// Redeemed is RedeemCode()'s answer: OK with Grant and Tokens, or the Description of the failure.
type Redeemed struct {
	OK          bool
	Grant       *Grant
	Tokens      Tokens
	Description string
}

// RedeemCode redeems a code. A code is single-use: any second attempt fails and revokes the grant (and so every
// token) issued from it.
func (s *State) RedeemCode(code, clientID, redirectURI, challenge string) Redeemed {
	return stateTx(s, func(d *stateData) Redeemed {
		now := s.Now()
		codeHash := hashToken(code)
		c := d.Codes[codeHash]
		fail := func(description string) Redeemed { return Redeemed{Description: description} }
		if c == nil {
			return fail("Unknown authorization code")
		}
		if c.UsedAt != nil {
			for id, g := range d.Grants {
				if g.CodeHash == codeHash {
					delete(d.Grants, id)
				}
			}
			return fail("The authorization code was already used; tokens issued from it are revoked")
		}
		c.UsedAt = &now
		switch {
		case c.ExpiresAt < now:
			return fail("The authorization code has expired")
		case c.ClientID != clientID:
			return fail("client_id does not match the authorization request")
		case c.RedirectURI != redirectURI:
			return fail("redirect_uri does not match the authorization request")
		case !safeEqual(c.CodeChallenge, challenge):
			return fail("PKCE verification failed")
		}
		grant := &Grant{ID: randomToken(16), ClientID: clientID, ClientHost: c.ClientHost, ClientName: c.ClientName,
			Scope: c.Scope, CodeHash: codeHash, CreatedAt: now}
		d.Grants[grant.ID] = grant
		tokens, _ := s.issueTokens(d, grant.ID, wantsRefresh(c.Scope))
		g := *grant
		return Redeemed{OK: true, Grant: &g, Tokens: tokens}
	})
}

// successorUsed: has anything issued by a refresh been used: the new refresh token or the new access token?
func successorUsed(d *stateData, s *TokenHashes) bool {
	if s == nil {
		return true
	}
	access := d.AccessTokens[s.Access]
	var refresh *RefreshToken
	if s.Refresh != nil {
		refresh = d.RefreshTokens[*s.Refresh]
	}
	return access == nil || refresh == nil || access.Used || refresh.ReplacedAt != nil
}

// Refreshed is Refresh()'s answer: OK with Grant, Tokens and GraceRetry, or the Reason and the Revoked grant.
type Refreshed struct {
	OK         bool
	Grant      *Grant
	Tokens     Tokens
	GraceRetry bool
	Reason     string
	Revoked    *Grant
}

// Refresh rotates a refresh token (RFC-6 "Refresh"). Reusing a token that was already replaced revokes the whole
// grant, because it means the token was copied, except during the grace period while nothing issued by the
// replacement has been used: then the unused successors are revoked and a fresh pair is issued.
func (s *State) Refresh(refreshToken, clientID string) Refreshed {
	return stateTx(s, func(d *stateData) Refreshed {
		now := s.Now()
		hash := hashToken(refreshToken)
		r := d.RefreshTokens[hash]
		var grant *Grant
		if r != nil {
			grant = d.Grants[r.GrantID]
		}
		switch {
		case grant == nil:
			return Refreshed{Reason: "unknown or revoked refresh token"}
		case grant.ClientID != clientID:
			return Refreshed{Reason: "refresh token belongs to " + grant.ClientID}
		case r.ExpiresAt < now:
			return Refreshed{Reason: "refresh token expired"}
		}
		graceRetry := r.ReplacedAt != nil
		if r.ReplacedAt != nil {
			late := now-*r.ReplacedAt > REFRESH_GRACE
			if late || successorUsed(d, r.Successor) {
				delete(d.Grants, grant.ID)
				reason := "replaced refresh token reused after its successor was used"
				if late {
					reason = fmt.Sprintf("replaced refresh token reused %d s after its replacement (grace period %d s)",
						int64(math.Round(float64(now-*r.ReplacedAt)/1000)), REFRESH_GRACE/1000)
				}
				g := *grant
				return Refreshed{Reason: reason, Revoked: &g}
			}
			delete(d.AccessTokens, r.Successor.Access)
			if r.Successor.Refresh != nil {
				delete(d.RefreshTokens, *r.Successor.Refresh)
			}
		} else {
			r.ReplacedAt = &now
		}
		tokens, hashes := s.issueTokens(d, grant.ID, true)
		r.Successor = &hashes
		g := *grant
		return Refreshed{OK: true, Grant: &g, Tokens: tokens, GraceRetry: graceRetry}
	})
}

// RevokeToken is RFC 7009 revocation. An access token is revoked alone; a refresh token revokes its grant, which is
// returned so the caller can clean up.
func (s *State) RevokeToken(token, clientID string) *Grant {
	return stateTx(s, func(d *stateData) *Grant {
		hash := hashToken(token)
		if a := d.AccessTokens[hash]; a != nil {
			if g := d.Grants[a.GrantID]; g != nil && g.ClientID == clientID {
				delete(d.AccessTokens, hash)
			}
			return nil
		}
		r := d.RefreshTokens[hash]
		if r == nil {
			return nil
		}
		g := d.Grants[r.GrantID]
		if g == nil || g.ClientID != clientID {
			return nil
		}
		delete(d.Grants, g.ID)
		return g
	})
}

// RevokeGrant revokes a grant and all its tokens (they are pruned on save). Returns the revoked grant.
func (s *State) RevokeGrant(grantID string) *Grant {
	return stateTx(s, func(d *stateData) *Grant {
		g := d.Grants[grantID]
		delete(d.Grants, grantID)
		return g
	})
}

func (s *State) ClientHasGrant(clientID string) bool {
	return stateTx(s, func(d *stateData) bool {
		for _, g := range d.Grants {
			if g.ClientID == clientID {
				return true
			}
		}
		return false
	})
}

// ActiveGrants are copies of all grants, newest first.
func (s *State) ActiveGrants() []Grant {
	return stateTx(s, func(d *stateData) []Grant {
		out := []Grant{}
		for _, g := range d.Grants {
			out = append(out, *g)
		}
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].CreatedAt != out[j].CreatedAt {
				return out[i].CreatedAt > out[j].CreatedAt
			}
			return out[i].ID < out[j].ID
		})
		return out
	})
}

// Authenticated is Authenticate()'s answer.
type Authenticated struct {
	Grant       Grant
	RateLimited bool
}

// Authenticate looks up an access token at the upload API and marks it as used. With writesPerMinute, also counts a
// write against the grant's rate limit. Nil if the token is unknown or expired.
func (s *State) Authenticate(accessToken string, writesPerMinute int64) *Authenticated {
	return stateTx(s, func(d *stateData) *Authenticated {
		now := s.Now()
		hash := hashToken(accessToken)
		t := d.AccessTokens[hash]
		if t == nil || t.ExpiresAt <= now {
			return nil
		}
		grant := d.Grants[t.GrantID]
		if grant == nil {
			return nil
		}
		// Saved at once when the token is first used (the refresh grace period depends on it), else at most once a
		// minute, so that fresh reads don't write the state file every time.
		if last := grant.LastUsedAt; !t.Used || last == nil || now-*last > 60_000 {
			t.Used = true
			grant.LastUsedAt = &now
		}
		rateLimited := false
		if writesPerMinute != 0 {
			minute := now / 60_000
			c, ok := d.WriteCounters[grant.ID]
			if ok && c[0] == minute {
				c[1]++
			} else {
				c = [2]int64{minute, 1}
			}
			d.WriteCounters[grant.ID] = c
			rateLimited = c[1] > writesPerMinute
		}
		return &Authenticated{Grant: *grant, RateLimited: rateLimited}
	})
}

// removeFile deletes a file if it exists.
func removeFile(p string) {
	os.Remove(p)
}
