package pups

import (
	"fmt"
	"math"
	"strings"
)

const MIN_PASSWORD_LENGTH = 12

// PAGE_HEADER is the header in which owner.js sends its page session, or `new`, and gets the renewed one.
const PAGE_HEADER = "PUPS-Session"

// A page session ends after PAGE_IDLE_MS without use, and PAGE_MAX_MS after the confirmation (RFC-6 "Deployment
// modes").
const PAGE_IDLE_MS = 15 * 60_000
const PAGE_MAX_MS = 3600_000

// credentialsVersion is derived from the owner's password and passkeys, so that changing them ends every page
// session.
func credentialsVersion(ctx *Ctx) string {
	parts := []string{""}
	if o := ctx.State.Owner(); o != nil {
		if o.PasswordHash != nil {
			parts[0] = *o.PasswordHash
		}
		for _, p := range o.Passkeys {
			parts = append(parts, p.ID)
		}
	}
	return b64url(sha256Raw(strings.Join(parts, " ")))[:16]
}

// pageSession is the time of the confirmation that started the request's page session, if it has a valid one: a
// signed value `{t: 'page', start, v, exp}`, not stored. owner.js keeps it in memory only.
func pageSession(req *Request, ctx *Ctx) *int64 {
	token := req.Header(PAGE_HEADER)
	if token == nil || *token == "new" || len(*token) > 1024 {
		return nil
	}
	p := verify(token, ctx.State.Secret(), ctx.Now())
	start, ok := asInt(p["start"])
	if p["t"] != "page" || !ok || start+PAGE_MAX_MS <= ctx.Now() || p["v"] != credentialsVersion(ctx) {
		return nil
	}
	return &start
}

// pageSessionToken is the renewed page session of a confirmation at start, now or when the session began.
func pageSessionToken(ctx *Ctx, start int64) string {
	return sign(obj{"t": "page", "start": start, "v": credentialsVersion(ctx), "exp": min(ctx.Now()+PAGE_IDLE_MS, start+PAGE_MAX_MS)}, ctx.State.Secret())
}

// verifyCredential verifies a fresh owner credential from a form: a passkey assertion (field `passkey`) or the
// password (field `password`), which is not accepted while the owner has a passkey. The server runs in same-domain
// mode only, so it never sets a cookie: a page session (above) is enough for viewing, every change carries a
// credential (RFC-6 "Deployment modes"). Failed attempts are rate-limited: 5 per 15 minutes, then growing delays.
// Every attempt is logged. details are more key-value pairs for the log. Returns "" on success, otherwise an error
// message.
func verifyCredential(form Params, ctx *Ctx, action string, details ...any) string {
	state := ctx.State
	ev := func(event string, extra ...any) {
		Log.Event(event, append(append([]any{"action", action}, details...), extra...)...)
	}
	if delay := state.LoginDelay(); delay != 0 {
		ev("login.blocked", "retryInSeconds", int64(math.Ceil(float64(delay)/1000)))
		return fmt.Sprintf("Too many failed attempts. Try again in %d minute(s).", int64(math.Ceil(float64(delay)/60_000)))
	}
	owner := state.Owner()
	if owner == nil {
		return "No owner is set up."
	}
	passkey := field(form, "passkey", LimitSigned)
	password := field(form, "password", LimitPassword)
	var method, reason string
	switch {
	case passkey != nil:
		method = "passkey"
		if e := try[*RuntimeError](func() { verifyPasskeyAssertion(*passkey, ctx.Config, state) }); e != nil {
			reason = e.Message
		}
	case password != nil && len(owner.Passkeys) > 0:
		// The password is kept for the day the passkeys are lost and removed (RFC-6 "Owner authentication").
		ev("login.failed", "reason", "password while a passkey exists")
		return "Confirm with your passkey. The password works only while you have no passkey."
	case password != nil:
		method = "password"
		if owner.PasswordHash == nil || *owner.PasswordHash == "" || !verifyPassword(*password, *owner.PasswordHash) {
			reason = "wrong password"
		}
	default:
		ev("login.failed", "reason", "no credential")
		return "Please confirm with your passkey or password."
	}
	if reason != "" {
		failures := state.LoginFailed()
		Log.Event("login.failed", append(append([]any{"action", action, "method", method}, details...), "reason", reason, "recentFailures", failures)...)
		return "The confirmation failed."
	}
	state.LoginSucceeded()
	Log.Event("login.ok", append([]any{"action", action, "method", method}, details...)...)
	return ""
}

// checkNewPassword returns "" if the new password is fine, else what is wrong with it.
func checkNewPassword(password, repeat *string) string {
	if password == nil || charCount(*password) < MIN_PASSWORD_LENGTH {
		return fmt.Sprintf("The password must have at least %d characters.", MIN_PASSWORD_LENGTH)
	}
	if repeat == nil || *password != *repeat {
		return "The passwords do not match."
	}
	return ""
}
