import { describe, expect, it } from 'vitest'
import {
  appsPage, confirmFields, consentPage, credentialForm, feedsPage, isPrivate, loginPage, mentionsPage, ownerNav, page, parseSenders, permissionList, secretForm, senderHost, sendersError, t,
  type ScopeView,
} from '../src'
import { ownerJs } from '../src/assets'

const site = { ownerHost: 'tim.example.com', ownerOrigin: 'https://tim.example.com', subdomainMode: false }
const inbox = { path: '/pups/private/inbox/', rels: [], properties: [], description: 'your inbox' }
const feed = { path: '/feed.json', rels: ['https://bigwide.net/ns/feed'], properties: [] }
const scopes = (...xs: [string, ScopeView][]) => new Map(xs)

describe('page', () => {
  it('sends the security headers and only plain origins as form-action', async () => {
    const res = page('T', '<p>x</p>', { formAction: ['https://app.example', "https://x; script-src 'unsafe-inline'"] })
    expect(res.headers.get('x-frame-options')).toBe('DENY')
    expect(res.headers.get('content-security-policy')).toContain("form-action 'self' https://app.example; frame-ancestors 'none'")
    expect(await res.text()).toContain('<link rel="stylesheet" href="/pups/assets/owner.css">')
  })

  it('uses the owner domain for profile discovery on the auth host', async () => {
    const login = loginPage({ ...site, subdomainMode: true }, '/pups/apps', { hasPassword: true })
    const profile = site.ownerOrigin + '/.well-known/host-meta.json'
    expect(login.headers.get('content-security-policy')).toContain(`connect-src 'self' ${profile};`)
    const html = await login.text()
    expect(html).toContain(`data-profile="${profile}"`)
    expect(html).toContain('<link rel="icon" href="/pups/assets/sun.svg">')
    const invalid = page('T', '', { site: 'foo.example; script-src *' })
    expect(invalid.headers.get('content-security-policy')).toContain("connect-src 'self';")
    expect(await invalid.text()).not.toContain('data-profile')
  })

  it('isolates the management pages from their opener, but not the consent screen', () => {
    expect(page('T', '', { nav: '<nav></nav>' }).headers.get('cross-origin-opener-policy')).toBe('same-origin')
    const consent = page('T', '', { formAction: ['https://app.example'] })
    expect(consent.headers.get('cross-origin-opener-policy')).toBeNull()
    expect(consent.headers.get('content-security-policy')).toContain("connect-src 'self'")
  })
})

describe('confirmation', () => {
  it('shows nothing with a passkey, and the password field only without script', async () => {
    const withPasskey = confirmFields({ passkeyOptions: { challenge: 'c' }, hasPassword: true })
    expect(withPasskey).toContain('<div data-confirm hidden>')
    expect(withPasskey).not.toContain('name="password"')
    const password = confirmFields({ hasPassword: true, legend: 'Confirm changes' })
    expect(password).toMatch(/^<div data-confirm data-legend="Confirm changes" data-label="Password">\n<noscript><fieldset>/)
    // The login page keeps its field.
    const login = await loginPage(site, '/pups/apps', { hasPassword: true }).text()
    expect(login).toContain('<input type="password" name="password" autocomplete="current-password" required>')
    expect(login).not.toContain('<noscript><fieldset>')
  })
})

describe('isPrivate', () => {
  it.each(['/pups/private/inbox/a.json', '/appdata/app.example/private/a.json', '/APPDATA/app.example/PRIVATE/a.json'])(
    '%s is private', p => expect(isPrivate(p)).toBe(true))
  it.each(['/pups/privatex/a.json', '/appdata/app.example/private', '/appdata/app.example/x/private/a.json'])(
    '%s is public', p => expect(isPrivate(p)).toBe(false))
})

describe('consent page', () => {
  const base = {
    clientHost: 'app.example', redirectUri: 'https://app.example/cb', ownerHost: site.ownerHost, approvedBefore: true, request: 'signed',
  }

  it('groups the scopes, with read-only private data', async () => {
    const html = await consentPage({
      ...base, scopes: scopes(['identify', { kind: 'identify' }], ['write:/feed.json', { kind: 'write', prefix: '/feed.json', wellKnown: feed }],
        ['read:/pups/private/inbox/', { kind: 'read', prefix: '/pups/private/inbox/', wellKnown: inbox }]),
      confirm: { hasPassword: true },
    }).text()
    expect(html).toContain('<title>Allow app.example to write to tim.example.com?</title>')
    expect(html).toContain('<p>Give <strong>app.example</strong> access to your domain <strong>tim.example.com</strong>?</p>')
    // One checkbox for all path scopes; the groups are in its details.
    expect(html).toContain('<input type="checkbox" name="scope" value="write:/feed.json read:/pups/private/inbox/" checked> <span>Fully access your domain</span>')
    expect(html.match(/name="scope"/g)).toHaveLength(2)
    expect(html).toContain('<p><strong>Manage your feeds</strong></p>')
    expect(html).toContain('<li>read your inbox (<code>/pups/private/inbox/</code>)</li>')
    expect(html.indexOf('Manage your feeds')).toBeLessThan(html.indexOf('Read non-public content'))
    expect(html).not.toContain('Everything the app stores is public')
    expect(html).toContain('<legend>Confirm that it is you</legend>')
  })

  it('says "access" without write scopes, and escapes self-declared values', async () => {
    const html = await consentPage({
      ...base, clientName: '<b>App</b>', scopes: scopes(['read:/pups/private/inbox/', { kind: 'read', prefix: '/pups/private/inbox/', wellKnown: inbox }]),
    }).text()
    expect(html).toContain('<title>Allow app.example to access tim.example.com?</title>')
    expect(html).toContain('Give <strong><bdi>&lt;b&gt;App&lt;/b&gt;</bdi></strong> access to your domain')
    expect(html).not.toContain('data-confirm')
  })
})

describe('apps page', () => {
  it('is sent by owner.js with the page session, and Reload is a view', async () => {
    const html = await appsPage(site, { apps: [], links: [], properties: [], hostMetaStored: true, confirm: { hasPassword: true } }).text()
    expect(html).toContain('<form method="post" data-session>')
    expect(html).toContain('<button type="submit" name="show" value="1" data-view>Reload</button>')
  })

  it('lists the apps with their permissions, links and properties', async () => {
    const permissions = permissionList([['write:/appdata/app.example/', { kind: 'write', prefix: '/appdata/app.example/' }], ['write:/gone/', undefined]], site.ownerHost)
    const html = await appsPage(site, {
      apps: [{ id: 'g1', clientHost: 'app.example', clientName: 'App', permissions, createdAt: 0, lastUsedAt: null, hasFiles: true }],
      links: [{ rel: 'https://bigwide.net/ns/feed', href: 'https://tim.example.com/feed.json' }],
      properties: [['https://bigwide.net/ns/name', 'Tim']], hostMetaStored: true, usedBytes: 1048576, confirm: { hasPassword: true },
    }).text()
    expect(html).toContain('<li>Store its own data')
    expect(html).toContain('<li><code>write:/gone/</code></li>')
    expect(html).toContain('name="revoke_delete" value="g1"')
    expect(html).toContain('name="remove_link" value="[&quot;https://bigwide.net/ns/feed&quot;,&quot;https://tim.example.com/feed.json&quot;]"')
    expect(html).not.toContain('Added by')
    expect(html).toContain('These pages share the origin of your website.')
    expect(html).toContain('Storage used: 1.0 MiB.')
  })
})

describe('texts', () => {
  it('replaces placeholders and leaves unknown ones', () => {
    expect(t('scope.read', { what: '<code>/x</code>' })).toBe('read <code>/x</code>')
    expect(t('scope.read')).toBe('read {what}')
  })
})

describe('feeds page', () => {
  const site = { ownerHost: 'tim.example', ownerOrigin: 'https://tim.example', subdomainMode: false }
  const websub = { enabled: true, max: 1000, domains: 'feedly.com\n<b>.example', total: 3, trusted: 1, maxLimit: 10000, maxPerHost: 5 }
  const feeds = [{ url: 'https://tim.example/feed.json', subscribers: 1200 }, { url: 'https://tim.example/feed/a&b.json', readers: ['alice.example.com', 'bob.example.net', 'alice.example.com'], subscribers: 0 },
    { url: 'https://tim.example/feed/diary.json', readers: [], subscribers: 0 }]

  it('shows the WebSub settings and the subscriptions, escaped', async () => {
    const html = await feedsPage(site, { feeds, websub, confirm: { hasPassword: true } }).text()
    expect(html).toContain('name="websub_enabled" value="1" checked')
    expect(html).toContain('max="10000" step="1" value="1000"')
    expect(html).toContain('feedly.com\n&lt;b&gt;.example</textarea>')
    expect(html).toContain('3 subscriptions now, 1 of them from trusted feed readers.')
    expect(html).toContain('<a href="/pups/feed-settings" aria-current="page">Feeds</a>')
    const off = await feedsPage(site, { feeds: [], websub: { ...websub, enabled: false, total: 1 }, confirm: { hasPassword: true }, error: 'Bad' })
    expect(off.status).toBe(400)
    const text = await off.text()
    expect(text).not.toContain('checked')
    expect(text).toContain('1 subscription now, 1 of them')
    expect(text).toContain('No app has written a feed yet.')
  })

  it('lists the kept feeds with their subscribers', async () => {
    const html = await feedsPage(site, { feeds, websub, confirm: { hasPassword: true } }).text()
    expect(html).toContain('<tr><td><a href="https://tim.example/feed.json"><code>https://tim.example/feed.json</code></a></td><td>Everyone</td><td>1,200</td></tr>')
    expect(html).toContain('<a href="https://tim.example/feed/a&amp;b.json">')
    // The members of restricted feeds (RFC-18).
    expect(html).toContain('<td>Only you and:<ul><li><a href="https://alice.example.com/">alice.example.com</a></li><li><a href="https://bob.example.net/">bob.example.net</a></li></ul></td>')
    expect(html).toContain('/feed/diary.json</code></a></td><td>Only you</td>')
    expect(html.indexOf('Your feeds')).toBeLessThan(html.indexOf('<form'))
  })

  it('is in the owner navigation, after Homepage', () => {
    expect(ownerNav(site, '').indexOf('Feeds')).toBeGreaterThan(ownerNav(site, '').indexOf('Homepage'))
  })
})

describe('mentions page', () => {
  const site = { ownerHost: 'tim.example', ownerOrigin: 'https://tim.example', subdomainMode: false, mentions: true }
  const isHost = (s: unknown) => typeof s == 'string' && /^[a-z0-9.-]+\.[a-z]+$/.test(s)

  it('lists the allowed senders with Remove buttons, escaped, and has Add as the first button', async () => {
    const html = await mentionsPage(site, { senders: ['acme.example.org', '<b>.example'], confirm: { hasPassword: true } }).text()
    expect(html).toContain('<h2 id="senders-heading">Allowed senders</h2>')
    expect(html).toContain('<button type="submit" name="remove_sender" value="acme.example.org">Remove</button>')
    expect(html).toContain('<code>&lt;b&gt;.example</code>')
    expect(html.indexOf('name="add_sender"')).toBeLessThan(html.indexOf('name="remove_sender"'))
    expect(html).toContain('<a href="/pups/mention-settings" aria-current="page">Mentions</a>')
    const refused = mentionsPage(site, { senders: [], host: 'a b', confirm: { hasPassword: true }, error: 'Bad' })
    expect(refused.status).toBe(400)
    const text = await refused.text()
    expect(text).toContain('No site may forward mentions to you.')
    expect(text).toContain('value="a b"')
  })

  it('is in the owner navigation only with mentions on', () => {
    expect(ownerNav(site, '')).toContain('/pups/mention-settings')
    expect(ownerNav({ ...site, mentions: false }, '')).not.toContain('/pups/mention-settings')
  })

  it('normalizes a host the owner typed or pasted', () => {
    expect([' Acme.Example.ORG ', 'https://Acme.example.org/', 'https://acme.example.org/about', 'https://acme.example.org:8443/'].map(senderHost))
      .toEqual(['acme.example.org', 'acme.example.org', 'acme.example.org', 'acme.example.org:8443'])
  })

  it('checks and reads the list', () => {
    expect(sendersError(['acme.example.org', 'twowaves.example'], isHost)).toBeUndefined()
    expect(sendersError({}, isHost)).toMatch(/must be a JSON array/)
    expect(sendersError(['Acme.example.org'], isHost)).toMatch(/must be a JSON array/)
    expect(sendersError(Array.from({ length: 101 }, (_, i) => `s${i}.example`), isHost)).toMatch(/at most 100/)
    expect(sendersError(['a.example', 'a.example'], isHost)).toMatch(/twice/)
    expect([parseSenders(undefined), parseSenders('{'), parseSenders('{}'), parseSenders('["a.example", 1]')]).toEqual([[], [], [], ['a.example']])
  })
})

describe('setup', () => {
  it('carries the request of the app that started it, escaped, and only then says so', async () => {
    const r = secretForm(site, undefined, false, 'client_id=x&state="><b>')
    expect(r.status).toBe(200)
    const html = await r.text()
    expect(html).toContain('<h1>Set up your server first</h1>')
    expect(html).toContain('name="authorize" value="client_id=x&amp;state=&quot;&gt;&lt;b&gt;"')
    expect(await credentialForm(site, 'token', {}, undefined, 'client_id=x').text()).toContain('name="authorize" value="client_id=x"')
    const plain = await secretForm(site).text()
    expect(plain).toContain('<h1>Set up your Personal Upload Server</h1>')
    expect(plain).not.toContain('name="authorize"')
  })

  it('takes the secret from a setup link, but not on the recovery page', async () => {
    expect(await secretForm(site).text()).toContain('data-setup-secret')
    expect(await secretForm(site, undefined, true).text()).not.toContain('data-setup-secret')
    const open = (hash: string) => {
      const handlers: (() => void)[] = []
      const field = { value: '' }
      const replaced: string[] = []
      const add = (type: string, f: () => void) => { if (type == 'DOMContentLoaded') handlers.push(f) }
      const document = { documentElement: { dataset: {} }, addEventListener: add, querySelector: (q: string) => q == 'input[data-setup-secret]' ? field : null, querySelectorAll: () => [], getElementById: () => null }
      new Function('document', 'location', 'history', 'addEventListener', ownerJs)(
        document, { hash, pathname: '/pups/setup', search: '' }, { replaceState: (_: unknown, __: string, url: string) => replaced.push(url) }, add)
      for (const f of handlers) f()
      return [field.value, ...replaced]
    }
    expect(open('#a%2Bb')).toEqual(['a+b', '/pups/setup'])
    expect(open('#100%')).toEqual(['100%', '/pups/setup'])
    expect(open('')).toEqual([''])
  })
})
