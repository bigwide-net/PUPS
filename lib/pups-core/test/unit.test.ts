import { describe, expect, it } from 'vitest'
import { fromB64url, b64url, hashPassword, randomToken, sign, timingSafeEqual, verify, verifyPassword } from '../src/crypto'
import { checkUploadType, checkUtf8, dataHeaders, fileType, servedType } from '../src/filetypes'
import { HttpError, readLimited } from '../src/http'

describe('crypto', () => {
  it('round-trips base64url', () => {
    const bytes = Uint8Array.from([0, 251, 255, 62, 63])
    expect(b64url(bytes)).toBe('APv_Pj8')
    expect([...fromB64url(b64url(bytes))]).toEqual([...bytes])
    expect(randomToken()).toMatch(/^[A-Za-z0-9_-]{43}$/)
  })

  it('signs and verifies, with expiry', async () => {
    const t = await sign({ a: 1, exp: Date.now() + 1000 }, 's')
    expect(await verify<{ a: number; exp: number }>(t, 's')).toMatchObject({ a: 1 })
    expect(await verify(t, 'other')).toBeNull()
    expect(await verify(await sign({ exp: Date.now() - 1 }, 's'), 's')).toBeNull()
    expect(await verify(`${t}.x`, 's')).toBeNull()
  })

  it('compares in constant time', () => {
    expect(timingSafeEqual('abc', 'abc')).toBe(true)
    expect(timingSafeEqual('abc', 'abd')).toBe(false)
    expect(timingSafeEqual('abc', 'ab')).toBe(false)
    expect(timingSafeEqual('', 'a')).toBe(false)
  })

  it('hashes passwords', async () => {
    const h = await hashPassword('correct horse')
    expect(h).toMatch(/^pbkdf2-sha256\$100000\$/)
    expect(await verifyPassword('correct horse', h)).toBe(true)
    expect(await verifyPassword('wrong', h)).toBe(false)
  })
})

describe('file types', () => {
  it('decides by the last extension and blocks dangerous ones anywhere', () => {
    expect(fileType('/a/b.md')?.served).toBe('text/markdown')
    expect(fileType('/a/b.PNG')?.served).toBe('image/png')
    expect(fileType('/feed.php.json')).toBeUndefined()
    expect(fileType('/index.html')).toBeUndefined()
    expect(fileType('/noext')).toBeUndefined()
    expect(servedType(fileType('/x.vcf')!)).toBe('text/vcard; charset=utf-8')
  })

  it('checks the upload type and UTF-8', () => {
    expect(checkUploadType('/x.json', 'application/feed+json; charset=utf-8').served).toBe('application/json')
    expect(() => checkUploadType('/x.json', 'text/plain')).toThrow(HttpError)
    expect(() => checkUploadType('/x.php.md', 'text/markdown')).toThrow(/\.php are never accepted/)
    expect(() => checkUtf8(fileType('/x.md')!, Uint8Array.from([0xff]))).toThrow(/UTF-8/)
    expect(() => checkUtf8(fileType('/x.png')!, Uint8Array.from([0xff]))).not.toThrow()
  })

  it('serves uploads as sandboxed data', () => {
    expect(dataHeaders('image/svg+xml')).toEqual({
      'Content-Type': 'image/svg+xml', 'X-Content-Type-Options': 'nosniff', 'Content-Security-Policy': 'sandbox', 'Accept-Ranges': 'bytes',
    })
  })
})

describe('http', () => {
  it('reads bodies up to a limit', async () => {
    const body = () => new Response('hello').body
    expect(new TextDecoder().decode((await readLimited(body(), 5))!)).toBe('hello')
    expect(await readLimited(body(), 4)).toBeNull()
    expect((await readLimited(null, 4))!.length).toBe(0)
  })

  it('turns errors into JSON responses', async () => {
    const r = new HttpError(415, 'unsupported_type', 'No', { 'X-A': 'b' }).response()
    expect([r.status, r.headers.get('x-a'), await r.json()]).toEqual([415, 'b', { error: 'unsupported_type', message: 'No' }])
  })
})
