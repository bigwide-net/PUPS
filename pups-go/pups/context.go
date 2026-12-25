package pups

import (
	"os"
	"time"
)

// HTTPResult is the answer of an outgoing request: status, headers (lowercase names) and body.
type HTTPResult struct {
	Status  int
	Headers map[string]string
	Body    string
}

// ClientFetchResult is the answer of the fetch of a client metadata document.
type ClientFetchResult struct {
	Status       int
	Body         string
	CacheControl string
	// TooLarge: the body was larger than MAX_DOC_BYTES and is not there (pups-php's null body).
	TooLarge bool
}

// PingRequest is a ping of the WebSub hub: an empty POST with headers.
type PingRequest struct {
	URL     string
	Headers H
}

// WebsubSettings are the WebSub hub's settings (websub.go).
type WebsubSettings struct {
	Enabled        bool     `json:"enabled"`
	MaxSubscribers int64    `json:"maxSubscribers"`
	TrustedDomains []string `json:"trustedDomains"`
}

// Ctx is everything the handlers share. The server makes one per request with ForRequest(): the configuration,
// state, storage and outgoing requests are shared, the other fields belong to the request.
type Ctx struct {
	Config  *Config
	State   *State
	Files   *FileStore
	Clients *ClientLoader
	// HTTP is the GET of webmention sources and targets.
	HTTP func(url string) HTTPResult
	// IdentityHTTP is the GET of the keys of other domains (identity_check.go), and Identities what is known of them.
	IdentityHTTP func(url string) HTTPResult
	Identities   *IdentityCache
	// LLM is the POST to the auto-moderation model (moderation.go): url, headers, body.
	LLM func(url string, headers H, body string) HTTPResult
	// Send is the POST of the mentions the server sends (sender.go): url, headers, body.
	Send func(url string, headers H, body string) HTTPResult
	// Ping sends the pings of the WebSub hub (websub.go) and returns their statuses.
	Ping func(requests []PingRequest) []int

	// WorkPending is set when a webmention was queued: the server works through the queue after the response.
	WorkPending bool
	// AfterResponse is work after the response, e.g. verifying a WebSub subscription.
	AfterResponse []func()
	// Websub are the WebSub settings, once read (websubSettings()).
	Websub *WebsubSettings
	// PageSession is the start of the page session of the current request (guardOwner), which handle() renews in
	// the response.
	PageSession *int64
	// lastPasskeyOptions are the passkey options made last in this request (passkeyGetOptions()).
	lastPasskeyOptions obj
}

// NewCtx makes the context of an installation. fetch replaces the HTTPS fetch of client metadata documents, clock
// gives milliseconds since the epoch, http replaces the fetch of webmention sources and targets, and of identity
// keys; nil means the real ones.
func NewCtx(config *Config, fetch func(url string) ClientFetchResult, clock func() int64, http func(url string) HTTPResult) *Ctx {
	prepareDataDir(config.DataDir)
	if clock == nil {
		clock = func() int64 { return time.Now().UnixMilli() }
	}
	ctx := &Ctx{Config: config}
	ctx.State = NewState(config.DataDir, clock)
	ctx.Files = NewFileStore(config.DataDir + "/files")
	ctx.Clients = NewClientLoader(config, ctx.State, fetch)
	ctx.HTTP, ctx.IdentityHTTP = http, http
	ctx.Identities = &IdentityCache{hosts: map[string]*DomainIdentity{}}
	if http == nil {
		ctx.HTTP, ctx.IdentityHTTP = httpFetch(config), identityHttp(config)
	}
	ctx.LLM = moderationHttp(config)
	ctx.Send = mentionHttp(config)
	ctx.Ping = websubPinger(config)
	return ctx
}

// Now is the time in milliseconds since the epoch.
func (ctx *Ctx) Now() int64 {
	return ctx.State.Now()
}

// ForRequest is a context for one request: shared parts, fresh per-request fields.
func (ctx *Ctx) ForRequest() *Ctx {
	c := *ctx
	c.reset()
	return &c
}

func (ctx *Ctx) reset() {
	ctx.WorkPending = false
	ctx.AfterResponse = nil
	ctx.Websub = nil
	ctx.PageSession = nil
	ctx.lastPasskeyOptions = nil
}

// prepareDataDir creates the data directory. Unlike pups-php's, it never lies in a web root: nothing in it is
// served directly, the server serves the uploads.
func prepareDataDir(dir string) {
	if err := os.MkdirAll(dir+"/files", 0o700); err != nil {
		runtimeError("Cannot create the data directory %s. Create it and make it writable for PUPS.", dir)
	}
	f, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		runtimeError("The data directory %s is not writable for PUPS.", dir)
	}
	f.Close()
	os.Remove(f.Name())
}
