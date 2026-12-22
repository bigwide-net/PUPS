package pups

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

func b64url(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

var b64urlRe = regexp.MustCompile(`^[A-Za-z0-9_-]*$`)

// fromB64url decodes base64url (with or without padding). ok is false if the input isn't base64url.
func fromB64url(s string) (b []byte, ok bool) {
	if !b64urlRe.MatchString(s) {
		return nil, false
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	return b, err == nil
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// randomToken is a random token, by default with 256 bits of entropy (32 bytes).
func randomToken(bytes ...int) string {
	n := 32
	if len(bytes) > 0 {
		n = bytes[0]
	}
	return b64url(randomBytes(n))
}

// sha256Raw is the binary SHA-256 of data.
func sha256Raw(data string) []byte {
	h := sha256.Sum256([]byte(data))
	return h[:]
}

// sha256b64 is the base64url SHA-256 of data (pups-php's sha256()).
func sha256b64(data string) string {
	return b64url(sha256Raw(data))
}

// sha256Hex is the hex SHA-256 of data.
func sha256Hex(data string) string {
	return hex.EncodeToString(sha256Raw(data))
}

// hashToken: tokens and codes are stored only as SHA-256 hashes.
func hashToken(token string) string {
	return sha256b64(token)
}

// s256 is the PKCE S256 transformation.
func s256(verifier string) string {
	return sha256b64(verifier)
}

// safeEqual compares two strings in constant time (compares their hashes, so lengths don't leak).
func safeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare(sha256Raw(a), sha256Raw(b)) == 1
}

func hmacB64(payload, secret string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(payload))
	return b64url(m.Sum(nil))
}

// sign signs a JSON value: `base64url(json).base64url(hmac)`.
func sign(value any, secret string) string {
	payload := b64url([]byte(jsonEncode(value)))
	return payload + "." + hmacB64(payload, secret)
}

var signedRe = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)

// verify verifies a value from sign() and checks its `exp` (ms since epoch). Nil if invalid or expired.
func verify(token *string, secret string, now int64) obj {
	if token == nil || len(*token) > LimitSigned || !signedRe.MatchString(*token) {
		return nil
	}
	payload, mac, _ := strings.Cut(*token, ".")
	if payload == "" || !safeEqual(mac, hmacB64(payload, secret)) {
		return nil
	}
	raw, ok := fromB64url(payload)
	if !ok {
		return nil
	}
	v, _ := jsonDecode(raw)
	o := asObj(v)
	if exp, ok := asInt(o["exp"]); !ok || exp <= now {
		return nil
	}
	return o
}

// verifyString is verify() for a token that is present.
func verifyString(token string, secret string, now int64) obj {
	return verify(&token, secret, now)
}

// Argon2id parameters of PHP's password_hash() defaults, in its encoding, so that pups-php's data works here too.
const (
	argonMemory  = 65536
	argonTime    = 4
	argonThreads = 1
)

// hashPassword hashes a new owner password with Argon2id. The password is pre-hashed with SHA-256, like pups-php
// does (for bcrypt, which ignores everything after 72 bytes).
func hashPassword(password string) string {
	salt := randomBytes(16)
	key := argon2.IDKey([]byte(preHash(password)), salt, argonTime, argonMemory, argonThreads, 32)
	enc := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads, enc(salt), enc(key))
}

var argonRe = regexp.MustCompile(`^\$argon2id\$v=19\$m=(\d+),t=(\d+),p=(\d+)\$([A-Za-z0-9+/]+)\$([A-Za-z0-9+/]+)$`)

// verifyPassword checks a password against hashPassword()'s hash, or a bcrypt or Argon2id hash of pups-php.
func verifyPassword(password, hash string) bool {
	pre := []byte(preHash(password))
	if strings.HasPrefix(hash, "$2") {
		return bcrypt.CompareHashAndPassword([]byte(hash), pre) == nil
	}
	m := argonRe.FindStringSubmatch(hash)
	if m == nil {
		return false
	}
	var mem, t, p uint32
	fmt.Sscan(m[1], &mem)
	fmt.Sscan(m[2], &t)
	fmt.Sscan(m[3], &p)
	salt, err1 := base64.RawStdEncoding.DecodeString(m[4])
	want, err2 := base64.RawStdEncoding.DecodeString(m[5])
	if err1 != nil || err2 != nil || p == 0 || p > 255 || mem > 1<<22 || t > 100 {
		return false
	}
	got := argon2.IDKey(pre, salt, t, mem, uint8(p), uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func preHash(password string) string {
	return base64.StdEncoding.EncodeToString(sha256Raw(password))
}
