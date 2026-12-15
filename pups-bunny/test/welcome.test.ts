import { beforeAll, describe, expect, it } from 'vitest'
import { call, form, mockClientFetch, ORIGIN, PASSWORD } from './helpers'

/** The welcome page after the setup, and its homepage choice. Own storage: this file sets up the owner itself. */

beforeAll(() => mockClientFetch())

describe('welcome page', () => {
  it('checks discovery in the browser and installs webpup once, with one click', async () => {
    let r = await call('/pups/setup', { method: 'POST', body: form({ step: 'secret', secret: 'test-bootstrap-secret' }) })
    const setup = /name="setup" value="([^"]+)"/.exec(await r.text())![1]
    r = await call('/pups/setup', { method: 'POST', body: form({ setup, new_password: PASSWORD, new_password2: PASSWORD }) })
    const html = await r.text()
    expect(html).toContain('<h1>Welcome to your Personal Upload Server</h1>')
    expect(html).toContain(`data-discovery="${ORIGIN}/.well-known/host-meta.json"`)
    expect(r.headers.get('content-security-policy')).toContain(`connect-src 'self' ${ORIGIN}`)
    expect(html).toContain('Yes, create my homepage')
    expect(html).not.toContain('Manage your apps')
    const token = /name="homepage_token" value="([^"]+)"/.exec(html)![1]

    expect((await call('/pups/setup', { method: 'POST', body: form({ step: 'homepage', homepage_token: 'forged' }) })).status).toBe(404)
    r = await call('/pups/setup', { method: 'POST', body: form({ step: 'homepage', homepage_token: token }) })
    expect(await r.text()).toContain('<h1>Your homepage is ready</h1>')
    expect(await (await call('/')).text()).toContain('<meta name="generator" content="webpup">')
    expect(await (await call('/webpup-config.json')).json()).toMatchObject({ 'theme-selector': false, 'pups-badge': false })
    // The token works once.
    expect((await call('/pups/setup', { method: 'POST', body: form({ step: 'homepage', homepage_token: token }) })).status).toBe(404)
  })
})
