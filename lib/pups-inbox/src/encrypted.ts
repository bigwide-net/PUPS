import { FetchError } from './feeds'

/**
 * Encrypted submissions: the author publishes a comment encrypted, and sends the key in the webmention as
 * `source_key`. The author feed is a JWE (RFC 7516) in the flattened JSON serialization, with the key used directly
 * (`alg: dir`) and AES-256-GCM. Kept feeds whose comments come to this server announce it in `_submissions.encryption`.
 */

/** The one content encryption algorithm of Encrypted Submissions, by its JWE name. */
export const FEED_ENCRYPTION = 'A256GCM'

/** What the comment endpoint at `base` can decrypt (FeedHost.encryption of pups-feeds): nothing without HTTPS, since the key is in the webmention. */
export const feedEncryption = (base: string) => base.startsWith('https:') ? [FEED_ENCRYPTION] : []

/** Whether `v` is a key as `source_key` has it: 32 bytes in base64url without padding. */
export const isSourceKey = (v: unknown): v is string => typeof v == 'string' && /^[A-Za-z0-9_-]{43}$/.test(v)

/** The bytes of a base64url string without padding, or undefined. */
function fromB64url(v: unknown): Uint8Array<ArrayBuffer> | undefined {
  if (typeof v != 'string' || !/^[A-Za-z0-9_-]*$/.test(v)) return
  try {
    return Uint8Array.from(atob(v.replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt(0))
  } catch {}
}

function parseObject(json: string): Record<string, unknown> | undefined {
  try {
    const j = JSON.parse(json)
    return j && typeof j == 'object' && !Array.isArray(j) ? j : undefined
  } catch {}
}

/** The members of a JWE in the flattened JSON serialization, or undefined if `body` isn't one. */
function parseJwe(body: string) {
  const j = parseObject(body)
  return j && typeof j.protected == 'string' && typeof j.ciphertext == 'string' && j.version == undefined ? j as typeof j & { protected: string } : undefined
}

/**
 * The feed in the document at `url`: `body` as it is, or decrypted with `key`. Throws FetchError with a failure code of
 * Encrypted Submissions if it can't be decrypted, or if there is a key without encryption or encryption without a key.
 */
export async function decryptedBody(url: string, body: string, key?: string): Promise<string> {
  const jwe = parseJwe(body)
  if (!jwe && !key) return body
  if (!jwe) throw new FetchError(`${url} isn't encrypted, but the webmention has a source_key`, undefined, 'decryption-failed')
  if (!key) throw new FetchError(`${url} is encrypted, and the webmention has no source_key`, undefined, 'source-key-missing')
  const header = parseObject(new TextDecoder().decode(fromB64url(jwe.protected)))
  if (Object.keys(jwe).some(k => !['protected', 'iv', 'ciphertext', 'tag'].includes(k)) || header?.alg !== 'dir' || header.enc !== FEED_ENCRYPTION ||
    header.zip != undefined || header.crit != undefined)
    throw new FetchError(`${url} is encrypted in a way that this server doesn't support`, undefined, 'encryption-unsupported')
  const failed = new FetchError(`${url} can't be decrypted with the source_key`, undefined, 'decryption-failed')
  const [iv, ciphertext, tag] = [jwe.iv, jwe.ciphertext, jwe.tag].map(fromB64url)
  if (iv?.length != 12 || tag?.length != 16 || !ciphertext) throw failed
  const sealed = new Uint8Array(ciphertext.length + 16)
  sealed.set(ciphertext)
  sealed.set(tag, ciphertext.length)
  try {
    const k = await crypto.subtle.importKey('raw', fromB64url(key)!, 'AES-GCM', false, ['decrypt'])
    const text = await crypto.subtle.decrypt({ name: 'AES-GCM', iv, additionalData: new TextEncoder().encode(jwe.protected), tagLength: 128 }, k, sealed)
    return new TextDecoder().decode(text)
  } catch {
    throw failed
  }
}
