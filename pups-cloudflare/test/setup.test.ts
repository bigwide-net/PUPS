import { beforeAll, describe, expect, it } from 'vitest'
import { authorizeUrl, call, form, mockClientFetch, PASSWORD, pkce, registerClient } from './helpers'

/** The setup that an app's authorization request starts (RFC-6 "First-run setup"). Own storage: this file sets up the owner itself. */

beforeAll(() => mockClientFetch())

const app = registerClient('app.example')
const config = async () => await (await call('/personal-storage.json')).json() as any
const post = (fields: Record<string, string>) => call('/pups/setup', { method: 'POST', body: form(fields), redirect: 'manual' })
const hidden = (html: string, name: string) => new RegExp(`name="${name}" value="([^"]+)"`).exec(html)?.[1].replace(/&amp;/g, '&')

describe('setup started by an app', () => {
  it('carries no invalid authorization request', async () => {
    for (const q of ['', '?', '?foo=1', `?client_id=${'x'.repeat(8192)}`]) {
      const r = await call(`/oauth/authorize${q}`)
      expect(r.status).toBe(200)
      expect(hidden(await r.text(), 'authorize')).toBeUndefined()
    }
    expect((await post({ step: 'secret', secret: 'wrong', authorize: 'client_id=x\r\nSet-Cookie: a=b' })).status).toBe(400)
  })

  it('goes on with the consent screen after the setup', async () => {
    expect((await config()).setup_required).toBe(true)
    const url = authorizeUrl(app, 'identify', (await pkce()).challenge)
    const authorize = url.split('?')[1]
    let r = await call(url)
    expect(r.status).toBe(200)
    let html = await r.text()
    expect(html).toContain('<h1>Set up your server first</h1>')
    expect(html).toContain('<form method="post" action="/pups/setup">')
    expect(hidden(html, 'authorize')).toBe(authorize)
    // Errors keep the app's request.
    r = await post({ step: 'secret', secret: 'wrong', authorize })
    expect(r.status).toBe(400)
    expect(hidden(await r.text(), 'authorize')).toBe(authorize)
    expect(hidden(await (await post({ setup: 'expired', authorize })).text(), 'authorize')).toBe(authorize)
    html = await (await post({ step: 'secret', secret: 'test-bootstrap-secret', authorize })).text()
    expect(hidden(html, 'authorize')).toBe(authorize)
    const setup = hidden(html, 'setup')!
    expect(hidden(await (await post({ setup, authorize })).text(), 'authorize')).toBe(authorize)
    r = await post({ setup, authorize, new_password: PASSWORD, new_password2: PASSWORD })
    expect(r.status).toBe(303)
    expect(r.headers.get('location')).toBe(url)
    // The setup alone grants nothing: the app's consent screen follows.
    expect(await (await call(url)).text()).toContain('name="decision" value="approve"')
    expect(await config()).not.toHaveProperty('setup_required')
  })
})
