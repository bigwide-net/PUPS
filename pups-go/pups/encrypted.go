package pups

// Encrypted submissions: the author publishes a comment encrypted, and sends the key in the webmention as
// `source_key`. The author feed is a JWE (RFC 7516) in the flattened JSON serialization, with the key used directly
// (`alg: dir`) and AES-256-GCM. Kept feeds whose comments come to this server announce it in
// `_submissions.encryption`.

import (
	"crypto/aes"
	"crypto/cipher"
	"regexp"
	"strings"
)

// FEED_ENCRYPTION is the one content encryption algorithm of Encrypted Submissions, by its JWE name.
const FEED_ENCRYPTION = "A256GCM"

var sourceKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// decryptsFeeds: whether this server can decrypt submissions: it needs HTTPS, since the key is in the webmention.
func decryptsFeeds(c *Config) bool {
	return strings.HasPrefix(c.Base, "https:")
}

// isSourceKey: whether v is a key as `source_key` has it: 32 bytes in base64url without padding.
func isSourceKey(v any) bool {
	s, ok := v.(string)
	if !ok || !sourceKeyRe.MatchString(s) {
		return false
	}
	b, ok := fromB64url(s)
	return ok && len(b) == 32
}

// parseJwe are the members of a JWE in the flattened JSON serialization, or nil if body isn't one.
func parseJwe(body string) obj {
	v, _ := jsonDecodeString(body)
	j := asObj(v)
	_, protected := j["protected"].(string)
	_, ciphertext := j["ciphertext"].(string)
	if !protected || !ciphertext || j["version"] != nil {
		return nil
	}
	return j
}

// decryptedBody is the feed in the document at url: body as it is, or decrypted with key ("" for none). Panics with a
// *FetchError with a failure code of Encrypted Submissions if it can't be decrypted, or if there is a key without
// encryption or encryption without a key.
func decryptedBody(url, body, key string) string {
	bad := func(code, message string) { panic(&FetchError{Message: url + message, Failure: code}) }
	jwe := parseJwe(body)
	if jwe == nil && key == "" {
		return body
	}
	if jwe == nil {
		bad("decryption-failed", " isn't encrypted, but the webmention has a source_key")
	}
	if key == "" {
		bad("source-key-missing", " is encrypted, and the webmention has no source_key")
	}
	unsupported := func() { bad("encryption-unsupported", " is encrypted in a way that this server doesn't support") }
	for k := range jwe {
		if !contains([]string{"protected", "iv", "ciphertext", "tag"}, k) {
			unsupported()
		}
	}
	protected := str(jwe["protected"])
	raw, _ := fromB64url(protected)
	v, _ := jsonDecode(raw)
	if header := asObj(v); header["alg"] != "dir" || header["enc"] != FEED_ENCRYPTION || header["zip"] != nil || header["crit"] != nil {
		unsupported()
	}
	secret, _ := fromB64url(key)
	iv, _ := fromB64url(str(jwe["iv"]))
	tag, _ := fromB64url(str(jwe["tag"]))
	ciphertext, valid := fromB64url(str(jwe["ciphertext"]))
	if valid && len(secret) == 32 && len(iv) == 12 && len(tag) == 16 {
		block, err := aes.NewCipher(secret)
		if err != nil {
			panic(err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			panic(err)
		}
		if text, err := gcm.Open(nil, iv, append(ciphertext, tag...), []byte(protected)); err == nil {
			return string(text)
		}
	}
	bad("decryption-failed", " can't be decrypted with the source_key")
	return ""
}

// feedEncryption is what the feeds announce in `_submissions.encryption`: nothing if this server can't decrypt.
func feedEncryption(c *Config) []any {
	if decryptsFeeds(c) {
		return []any{FEED_ENCRYPTION}
	}
	return []any{}
}

// withEncryption sets `encryption` in the `_submissions` of a feed whose comments come to this server: only the server
// knows whether it can decrypt them.
func withEncryption(submissions obj, c *Config) obj {
	s := copyObj(submissions)
	delete(s, "encryption")
	if e := feedEncryption(c); len(e) > 0 {
		s["encryption"] = e
	}
	return s
}

// ensureEncryption lets the feed files that exist say whether this server decrypts submissions: once, and again if
// that changes.
func ensureEncryption(ctx *Ctx) {
	c := ctx.Config
	marker := c.DataDir + "/encryption.json"
	now := jsonEncode(obj{"encryption": feedEncryption(c)})
	if !c.Comments || readFileOr(marker, "") == now {
		return
	}
	if e := try[error](func() {
		writeAtomic(marker, now, 0o644)
		rewriteFeedFiles(ctx)
	}); e != nil {
		Log.Event("feeds.encryption-failed", "error", e.Error())
	}
}
