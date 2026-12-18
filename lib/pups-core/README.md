# pups-core

Code shared by the Big Wide servers written in TypeScript: [pups-cloudflare](../../pups-cloudflare), [pups-bunny](../../pups-bunny), and [Masthead](../../../masthead). It does no I/O and runs on Workers, Bunny and Node.

| Module | What |
| --- | --- |
| `crypto.ts` | base64url, random tokens, SHA-256 token hashes, PKCE S256, HMAC-signed values with expiry, constant-time comparison, PBKDF2 password hashes (100,000 iterations, the most Workers allow) |
| `passkeys.ts` | Passkey ceremonies with `@simplewebauthn/server`, without knowing whose passkeys they are: `registrationOptions`, `verifyRegistration`, `authenticationOptions`, `verifyAssertion`. User verification is always required |
| `filetypes.ts` | The file-type allowlist of RFC-6 ("the extension decides the type"), blocked extensions anywhere in the name, upload type and UTF-8 checks, and `dataHeaders()`: the type, `nosniff` and `sandbox` that keep every upload data |
| `http.ts` | `HttpError` (a JSON error response), `json()`, `methodNotAllowed()`, `readLimited()` for size-limited bodies |

## Passkeys

The server keeps the passkeys and decides how challenges are kept, through a `ChallengeStore`:

```ts
const challenges: ChallengeStore = {
  async issue(purpose) {              // 'auth' or 'register'
    const c = randomToken()
    await db.addChallenge(c, purpose, CHALLENGE_TTL)
    return c
  },
  take: (c, purpose) => db.takeChallenge(c, purpose),   // true once, then never again
}
const rp = { id: 'tim.example.com', name: 'PUPS tim.example.com', origin: 'https://id.tim.example.com' }

const options = await authenticationOptions(rp, passkeys, challenges)          // to the browser
const v = await verifyAssertion(parsePasskeyResponse(json)!, rp, passkeys, challenges)
if (v) await db.updateCounter(v.passkey.id, v.counter)
```

A challenge can be any UTF-8 string: pups-cloudflare stores random tokens in its Durable Object, and pups-bunny signs `{purpose, nonce, exp}` and only remembers used nonces.

## Testing other packages

`pups-core/testing` exports `Authenticator`, a software authenticator (ES256, attestation `none`) that answers the options of `registrationOptions()` and `authenticationOptions()` like a browser, so that servers can test their sign-in with real ceremonies.

## Development

```
npm install
npm test        # includes passkey round-trips with a software authenticator (test/authenticator.ts)
npm run typecheck
```
