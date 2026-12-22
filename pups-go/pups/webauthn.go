package pups

// Passkeys (WebAuthn), verified with Go's crypto packages. Attestation is not checked (attestation type "none"):
// the owner registers the passkey during setup, so its origin is known. Supported keys: ES256, Ed25519 and RS256.

import (
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"math/big"
	"regexp"
)

const CHALLENGE_TTL = 10 * 60_000

// passkeyAlgorithms are the algorithms verified here, in order of preference (COSE identifiers).
func passkeyAlgorithms() []int {
	return []int{-7, -8, -257}
}

func credentialDescriptors(passkeys []Passkey) []any {
	out := []any{}
	for _, p := range passkeys {
		transports := p.Transports
		if transports == nil {
			transports = []string{}
		}
		out = append(out, obj{"type": "public-key", "id": p.ID, "transports": transports})
	}
	return out
}

// passkeyCreateOptions are the options for navigator.credentials.create(), as JSON for owner.js.
func passkeyCreateOptions(c *Config, state *State, existing []Passkey) obj {
	challenge := randomToken()
	state.AddChallenge(challenge, "register", CHALLENGE_TTL)
	params := []any{}
	for _, alg := range passkeyAlgorithms() {
		params = append(params, obj{"type": "public-key", "alg": alg})
	}
	return obj{
		"challenge":              challenge,
		"rp":                     obj{"name": "PUPS " + c.Host, "id": c.RpId},
		"user":                   obj{"id": b64url(sha256Raw(c.Origin)[:16]), "name": c.Host, "displayName": c.Host},
		"pubKeyCredParams":       params,
		"timeout":                300_000,
		"attestation":            "none",
		"authenticatorSelection": obj{"residentKey": "preferred", "userVerification": "required"},
		"excludeCredentials":     credentialDescriptors(existing),
	}
}

// passkeyGetOptions are the options for navigator.credentials.get(), or nil if the owner has no passkey. With
// reuse, the last options of this request (a page with two forms).
func passkeyGetOptions(ctx *Ctx, reuse bool) obj {
	o := ctx.State.Owner()
	if o == nil || len(o.Passkeys) == 0 {
		return nil
	}
	if reuse && ctx.lastPasskeyOptions != nil {
		return ctx.lastPasskeyOptions
	}
	challenge := randomToken()
	ctx.State.AddChallenge(challenge, "auth", CHALLENGE_TTL)
	ctx.lastPasskeyOptions = obj{
		"challenge":        challenge,
		"rpId":             ctx.Config.RpId,
		"allowCredentials": credentialDescriptors(o.Passkeys),
		"userVerification": "required",
		"timeout":          120_000,
	}
	return ctx.lastPasskeyOptions
}

type ceremony struct {
	clientDataJSON []byte
	authData       []byte
	flags          byte
	counter        int64
}

// checkCeremony checks clientDataJSON and authenticatorData shared by both ceremonies. Panics with a RuntimeError.
func checkCeremony(response obj, typ, purpose string, c *Config, state *State) ceremony {
	r := asObj(response["response"])
	clientDataJSON, ok1 := fromB64url(str(r["clientDataJSON"]))
	key := "authenticatorData"
	if typ == "webauthn.create" {
		key = "attestationObject"
	}
	authData, ok2 := fromB64url(str(r[key]))
	cd, _ := jsonDecode(clientDataJSON)
	clientData := asObj(cd)
	if !ok1 || !ok2 || clientData == nil {
		runtimeError("Malformed passkey response")
	}
	if clientData["type"] != typ {
		runtimeError("Wrong ceremony type")
	}
	if ch, ok := clientData["challenge"].(string); !ok || !state.TakeChallenge(ch, purpose) {
		runtimeError("The passkey request expired; try again")
	}
	if clientData["origin"] != c.Origin {
		runtimeError("Wrong origin")
	}
	if typ == "webauthn.create" {
		pos := 0
		att, _ := cborDecode(authData, &pos, 0).(map[any]any)
		ad, ok := att["authData"].([]byte)
		if !ok {
			runtimeError("Malformed attestation")
		}
		authData = ad
	}
	if len(authData) < 37 || subtle.ConstantTimeCompare(sha256Raw(c.RpId), authData[:32]) != 1 {
		runtimeError("Wrong relying party")
	}
	flags := authData[32]
	if flags&0x01 == 0 || flags&0x04 == 0 {
		runtimeError("User presence and verification are required")
	}
	return ceremony{clientDataJSON, authData, flags, int64(binary.BigEndian.Uint32(authData[33:37]))}
}

var transportRe = regexp.MustCompile(`^[a-z-]{1,20}$`)

// verifyPasskeyRegistration verifies a registration (setup and passkey pages). Returns the passkey to store. Panics
// with a RuntimeError on failure.
func verifyPasskeyRegistration(jsonText string, c *Config, state *State) Passkey {
	v, _ := jsonDecodeString(jsonText)
	response := asObj(v)
	if response == nil {
		runtimeError("Invalid passkey registration")
	}
	cer := checkCeremony(response, "webauthn.create", "register", c, state)
	authData := cer.authData
	if cer.flags&0x40 == 0 || len(authData) < 55 {
		runtimeError("No credential in the registration")
	}
	idLength := int(binary.BigEndian.Uint16(authData[53:55]))
	if 55+idLength > len(authData) {
		runtimeError("Malformed CBOR")
	}
	id := authData[55 : 55+idLength]
	pos := 55 + idLength
	cose, _ := cborDecode(authData, &pos, 0).(map[any]any)
	alg, key := coseToKey(cose)
	transports := []string{}
	for _, t := range asList(asObj(response["response"])["transports"]) {
		if s, ok := t.(string); ok && transportRe.MatchString(s) {
			transports = append(transports, s)
		}
	}
	return Passkey{ID: b64url(id), Alg: alg, PublicKey: key, Counter: cer.counter, Transports: transports, CreatedAt: state.Now()}
}

// verifyPasskeyAssertion verifies an assertion against the owner's passkeys. Panics with a RuntimeError on failure.
func verifyPasskeyAssertion(jsonText string, c *Config, state *State) {
	v, _ := jsonDecodeString(jsonText)
	response := asObj(v)
	id, ok := response["id"].(string)
	if response == nil || !ok {
		runtimeError("Invalid passkey response")
	}
	var passkey *Passkey
	if o := state.Owner(); o != nil {
		for i := range o.Passkeys {
			if o.Passkeys[i].ID == id {
				passkey = &o.Passkeys[i]
			}
		}
	}
	if passkey == nil {
		runtimeError("Unknown passkey")
	}
	cer := checkCeremony(response, "webauthn.get", "auth", c, state)
	signature, _ := fromB64url(str(asObj(response["response"])["signature"]))
	hash := sha256.Sum256(cer.clientDataJSON)
	signed := append(append([]byte{}, cer.authData...), hash[:]...)
	if !verifySignature(passkey, signed, signature) {
		runtimeError("Invalid signature")
	}
	if !state.UpdatePasskeyCounter(passkey.ID, cer.counter) {
		runtimeError("The signature counter went backwards; the passkey may have been cloned")
	}
}

func verifySignature(p *Passkey, signed, signature []byte) bool {
	if p.Alg == -8 {
		key, ok := fromB64url(p.PublicKey)
		return ok && len(key) == ed25519.PublicKeySize && len(signature) == ed25519.SignatureSize && ed25519.Verify(key, signed, signature)
	}
	block, _ := pem.Decode([]byte(p.PublicKey))
	if block == nil {
		return false
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return false
	}
	digest := sha256.Sum256(signed)
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		return p.Alg == -7 && ecdsa.VerifyASN1(k, digest[:], signature)
	case *rsa.PublicKey:
		return p.Alg == -257 && rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], signature) == nil
	}
	return false
}

// coseToKey turns a COSE public key into its algorithm and a PEM (or a base64url raw key for Ed25519).
func coseToKey(k map[any]any) (int, string) {
	get := func(n int64) any { return k[n] }
	b := func(n int64) []byte { x, _ := get(n).([]byte); return x }
	kty, alg := get(1), get(3)
	switch {
	case kty == int64(2) && alg == int64(-7) && get(-1) == int64(1) && len(b(-2)) == 32 && len(b(-3)) == 32:
		raw := append(append([]byte{4}, b(-2)...), b(-3)...)
		if _, err := ecdh.P256().NewPublicKey(raw); err != nil {
			runtimeError("Unsupported passkey algorithm")
		}
		key := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(b(-2)), Y: new(big.Int).SetBytes(b(-3))}
		return -7, pemOf(key)
	case kty == int64(3) && alg == int64(-257) && len(b(-1)) > 0 && len(b(-2)) > 0:
		e := new(big.Int).SetBytes(b(-2))
		if !e.IsInt64() || e.Int64() > 1<<31 {
			runtimeError("Unsupported passkey algorithm")
		}
		return -257, pemOf(&rsa.PublicKey{N: new(big.Int).SetBytes(b(-1)), E: int(e.Int64())})
	case kty == int64(1) && alg == int64(-8) && get(-1) == int64(6) && len(b(-2)) == 32:
		return -8, b64url(b(-2))
	}
	runtimeError("Unsupported passkey algorithm")
	return 0, ""
}

func pemOf(key any) string {
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		runtimeError("Unsupported passkey algorithm")
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// cborDecode decodes one CBOR item at pos (definite lengths only, as authenticators send). Integers are int64, byte
// strings []byte, text strings string, maps map[any]any. Panics with a RuntimeError.
func cborDecode(data []byte, pos *int, depth int) any {
	if *pos >= len(data) || depth > 16 {
		runtimeError("Malformed CBOR")
	}
	b := data[*pos]
	*pos++
	major, info := b>>5, b&31
	read := func(n uint64) []byte {
		if n > uint64(len(data)-*pos) {
			runtimeError("Malformed CBOR")
		}
		s := data[*pos : *pos+int(n)]
		*pos += int(n)
		return s
	}
	if major == 7 {
		switch info {
		case 20:
			return false
		case 21:
			return true
		case 22, 23:
			return nil
		}
		runtimeError("Unsupported CBOR value")
	}
	var n uint64
	switch {
	case info < 24:
		n = uint64(info)
	case info == 24:
		n = uint64(read(1)[0])
	case info == 25:
		n = uint64(binary.BigEndian.Uint16(read(2)))
	case info == 26:
		n = uint64(binary.BigEndian.Uint32(read(4)))
	case info == 27:
		n = binary.BigEndian.Uint64(read(8))
	default:
		runtimeError("Unsupported CBOR length")
	}
	switch major {
	case 0:
		if n > 1<<62 {
			runtimeError("Unsupported CBOR value")
		}
		return int64(n)
	case 1:
		if n > 1<<62 {
			runtimeError("Unsupported CBOR value")
		}
		return -1 - int64(n)
	case 2:
		return read(n)
	case 3:
		return string(read(n))
	case 4:
		if n > 1000 {
			runtimeError("Malformed CBOR")
		}
		out := []any{}
		for i := uint64(0); i < n; i++ {
			out = append(out, cborDecode(data, pos, depth+1))
		}
		return out
	case 5:
		if n > 1000 {
			runtimeError("Malformed CBOR")
		}
		out := map[any]any{}
		for i := uint64(0); i < n; i++ {
			k := cborDecode(data, pos, depth+1)
			switch k.(type) {
			case int64, string:
			default:
				runtimeError("Unsupported CBOR map key")
			}
			out[k] = cborDecode(data, pos, depth+1)
		}
		return out
	}
	runtimeError("Unsupported CBOR type")
	return nil
}
