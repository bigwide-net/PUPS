import { env } from 'cloudflare:workers'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { HOST_META_KEY } from '../src/hostmeta'
import { bearer, call, connect, mockClientFetch, ORIGIN, registerClient, setupOwner, useEnv } from './helpers'

/** The host-meta endpoint's action `remove-property` (PUPS, Properties). */

const NS = 'https://bigwide.net/ns/'
const NAME = `${NS}name`, BANNER = `${NS}banner`, COLOR = `${NS}theme-color`, OTHER = 'https://other.example/x'
const WELL_KNOWN = JSON.stringify([
  { path: '/.well-known/about.md', url: `${ORIGIN}/.well-known/about.md`, properties: [NAME, COLOR, OTHER] },
  { path: '/pups/images/', url: `${ORIGIN}/pups/images/`, properties: [BANNER], url_properties: [BANNER] },
])

const app = registerClient('remove-app.example')
let token: string

beforeAll(async () => {
  useEnv({ ...env, WELL_KNOWN_PATHS: WELL_KNOWN })
  mockClientFetch()
  await setupOwner()
  token = (await connect(app, 'write:/.well-known/about.md')).access_token
})
afterAll(() => useEnv(undefined))

const edit = (body: object) =>
  call('/pups/host-meta', { method: 'POST', body: JSON.stringify(body), headers: bearer(token, { 'content-type': 'application/json' }) })
const remove = async (property: unknown) => (await edit({ action: 'remove-property', property })).status
const properties = async () => (await (await call('/.well-known/host-meta.json')).json() as any).properties
/** The owner's file: the properties are the owner's, not set by the app. */
const write = (props: object) => env.FILES.put(HOST_META_KEY, JSON.stringify({ links: [], properties: props }))

describe('remove-property', () => {
  it('is announced in the configuration document', async () => {
    expect((await (await call('/personal-storage.json')).json() as any).property_removal).toBe(true)
  })

  it('removes only bigwide.net properties of granted well-known paths', async () => {
    const props = {
      [NAME]: 'Tim', [BANNER]: `${ORIGIN}/pups/images/b.png`, [`${NS}post-url-template`]: `${ORIGIN}/p/{feed}/{index}`,
      [`${NS}redirect-profile`]: 'https://new.example/', [`${NS}pups#x`]: 'a', [OTHER]: 'b', 'https://unknown.example/y': 'c',
    }
    await write(props)
    // Declared, so it may be set, but not removed.
    expect((await edit({ action: 'set-property', property: OTHER, value: 'b' })).status).toBe(201)
    for (const p of Object.keys(props).filter(p => p != NAME)) expect(await remove(p), p).toBe(403)
    for (const p of ['', null, [], 'x'.repeat(600)]) expect(await remove(p)).toBe(400)
    // Not set: fine, and nothing changes.
    expect(await remove(COLOR)).toBe(204)
    expect(await properties()).toEqual(props)
    expect(await remove(NAME)).toBe(204)
    const { [NAME]: _, ...rest } = props
    expect(await properties()).toEqual(rest)
  })

  it('leaves no empty properties behind', async () => {
    await write({ [NAME]: 'Tim' })
    expect(await remove(NAME)).toBe(204)
    expect(await properties()).toBeUndefined()
  })
})
