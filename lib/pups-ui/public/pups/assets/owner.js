// The only script of the PUPS owner pages. It runs WebAuthn ceremonies, asks for the password,
// and holds the page session; without it, the forms have a password field (passkeys don't
// work), and every page view is confirmed.
//
// - A form with `[data-confirm]` is confirmed when it is submitted: with the passkey, if the
//   page offers passkey options (the password is not accepted then), otherwise with the
//   password, asked for in a dialog. A filled password field in the page (the login page)
//   needs no dialog. Submit buttons with `data-skip-confirm` (e.g. Deny) and `data-view`
//   (e.g. Reload, which needs no confirmation with a session) submit without asking.
// - A button with `data-passkey-create` registers a new passkey (setup and sign-in pages);
//   in a form with `[data-confirm]` it first confirms as above.
// - A setup link (/pups/setup#<secret>) fills in the field with `data-setup-secret`.
// - The page session (PUPS "Deployment modes"): forms with `data-session` (the management
//   pages) are sent with fetch and the header PUPS-Session, the session or `new`. After a
//   confirmation, or with a valid session, the server answers with a renewed session in the
//   same header, and the answer replaces the page. The links of the owner navigation load
//   the same way while there is a session. The session lives in a variable of this script
//   only: never in a cookie or storage, so reloading the page or opening another tab needs a
//   new confirmation.
(() => {
  const HEADER = 'PUPS-Session'
  let session = null

  const b64u = {
    dec: s => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((s.length + 3) % 4)), c => c.charCodeAt(0)).buffer,
    enc: b => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, ''),
  }
  const options = id => {
    const el = document.getElementById(id)
    return el && JSON.parse(el.textContent)
  }
  const toJSON = cred => {
    if (cred.toJSON) return cred.toJSON()
    const r = cred.response
    const out = {
      id: cred.id, rawId: b64u.enc(cred.rawId), type: cred.type, response: {},
      clientExtensionResults: cred.getClientExtensionResults(), authenticatorAttachment: cred.authenticatorAttachment,
    }
    for (const k of ['clientDataJSON', 'authenticatorData', 'signature', 'userHandle', 'attestationObject'])
      if (r[k]) out.response[k] = b64u.enc(r[k])
    if (r.getTransports) out.response.transports = r.getTransports()
    return out
  }
  const requestOptions = o => PublicKeyCredential.parseRequestOptionsFromJSON
    ? PublicKeyCredential.parseRequestOptionsFromJSON(o)
    : { ...o, challenge: b64u.dec(o.challenge), allowCredentials: (o.allowCredentials || []).map(c => ({ ...c, id: b64u.dec(c.id) })) }
  const creationOptions = o => PublicKeyCredential.parseCreationOptionsFromJSON
    ? PublicKeyCredential.parseCreationOptionsFromJSON(o)
    : { ...o, challenge: b64u.dec(o.challenge), user: { ...o.user, id: b64u.dec(o.user.id) },
        excludeCredentials: (o.excludeCredentials || []).map(c => ({ ...c, id: b64u.dec(c.id) })) }

  // Browsers' WebAuthn messages are technical (and some contain spec URLs): say in plain words what happened.
  const passkeyError = (err, what) => what + ' ' + ({
    NotAllowedError: 'It was cancelled or took too long. Try again.',
    AbortError: 'It was cancelled. Try again.',
    InvalidStateError: 'This device already has a passkey for this site.',
    SecurityError: 'This browser does not allow passkeys for this site.',
    NotSupportedError: 'This browser or device does not support passkeys.',
  }[err && err.name] || 'Try again, or use your password.')

  const showError = (form, message) => {
    let el = form.querySelector('[data-passkey-error]')
    if (!el) {
      el = document.createElement('p')
      el.setAttribute('role', 'alert')
      el.setAttribute('data-passkey-error', '')
      form.prepend(el)
    }
    el.textContent = message
  }

  // Asks for the password in a dialog. Resolves to the password, or null if cancelled.
  const askPassword = confirm => new Promise(resolve => {
    const dialog = document.createElement('dialog')
    dialog.innerHTML = '<form method="dialog"><h2></h2><label><span></span> <input type="password" name="password" autocomplete="current-password" required></label>' +
      '<p><button value="ok">Confirm</button> <button value="cancel" formnovalidate>Cancel</button></p></form>'
    dialog.querySelector('h2').textContent = confirm.dataset.legend || 'Confirm that it is you'
    dialog.querySelector('span').textContent = confirm.dataset.label || 'Password'
    const input = dialog.querySelector('input')
    dialog.addEventListener('close', () => {
      resolve(dialog.returnValue == 'ok' ? input.value : null)
      dialog.remove()
    })
    document.body.append(dialog)
    dialog.showModal()
  })

  // The confirmation of a form: {passkey} or {password}, {} if the page's password field is
  // filled, or null if the owner cancelled. Throws if the passkey didn't work.
  const confirmation = async (form, confirm) => {
    const typed = form.querySelector('input[name="password"]')
    if (typed && typed.value) return {}
    const getOptions = options('passkey-get-options')
    if (getOptions) return { passkey: JSON.stringify(toJSON(await navigator.credentials.get({ publicKey: requestOptions(getOptions) }))) }
    const password = await askPassword(confirm)
    return password == null ? null : { password }
  }

  // Only public artwork goes in sessionStorage. The owner session stays in memory.
  const lifetime = 15 * 60_000
  const favicon = document.querySelector('link[rel=icon]')
  const sun = favicon?.href
  let profile

  function imageUrl(value, origin) {
    if (typeof value !== 'string' || !value.trim()) return
    try {
      const url = new URL(value, origin)
      if (url.username || url.password) return
      if (url.protocol === 'https:' || (url.protocol === 'http:' && url.origin === location.origin)) return url.href
    } catch { /* malformed property */ }
  }

  function storeArtwork(key, art) {
    try { sessionStorage.setItem(key, JSON.stringify(art)) } catch { /* disabled or full */ }
  }

  async function artwork(url, key) {
    if (profile?.expires > Date.now()) return profile
    try {
      const cached = JSON.parse(sessionStorage.getItem(key))
      if (cached?.expires > Date.now()) return profile = cached
    } catch { /* storage is optional */ }
    const res = await fetch(url, { credentials: 'omit', redirect: 'error', signal: AbortSignal.timeout(6000) })
    if (!res.ok) return
    const props = (await res.json())?.properties
    const get = name => props?.['https://bigwide.net/ns/' + name]
    const shape = get('avatar-shape')
    profile = {
      expires: Date.now() + lifetime,
      avatar: imageUrl(get('avatar'), url.origin),
      banner: imageUrl(get('banner'), url.origin),
      shape: typeof shape === 'string' ? shape.trim().toLowerCase() : '',
    }
    storeArtwork(key, profile)
    return profile
  }

  // PUPS serves uploads with no-cache. Save a display-sized copy when the
  // browser permits it so even a full navigation needs no image revalidation.
  function thumbnail(img, size) {
    const canvas = document.createElement('canvas')
    const scale = Math.min(1, size / Math.max(img.naturalWidth, img.naturalHeight))
    canvas.width = Math.max(1, Math.round(img.naturalWidth * scale))
    canvas.height = Math.max(1, Math.round(img.naturalHeight * scale))
    try {
      canvas.getContext('2d').drawImage(img, 0, 0, canvas.width, canvas.height)
      return canvas.toDataURL('image/webp', .92)
    } catch { /* a third-party image may only be displayed by URL */ }
  }

  async function showProfile() {
    const brand = document.querySelector('header b[data-profile]')
    const cover = document.querySelector('[data-overview], header:not(:has(nav))')
    try {
      if (!brand || !favicon) return
      const url = new URL(brand.dataset.profile, location.href)
      if (url.host === location.host) url.protocol = location.protocol
      const key = 'pups:art:' + url.origin
      const art = await artwork(url, key)
      if (!brand.isConnected || !art) return
      const image = (name, parent) => {
        const src = imageUrl(art[name], url.origin)
        if (!parent || !src) return
        const preview = art[name + 'Preview']
        const cached = typeof preview === 'string' && /^data:image\/(webp|png);base64,/.test(preview)
        const img = new Image()
        img.alt = ''
        img.referrerPolicy = 'no-referrer'
        if (name === 'avatar') img.dataset.shape = art.shape
        if (!cached && new URL(src).origin !== location.origin) img.crossOrigin = 'anonymous'
        img.onload = () => {
          if (!img.isConnected) return
          let icon = img.src
          if (!cached) {
            const copy = thumbnail(img, name === 'avatar' ? 128 : 1728)
            if (copy && copy.length < 1500000) {
              icon = copy
              art[name + 'Preview'] = copy
              storeArtwork(key, art)
            }
          }
          if (name === 'avatar') favicon.href = icon
        }
        img.onerror = () => {
          if (img.crossOrigin) {
            img.removeAttribute('crossorigin')
            img.src = src
            return
          }
          img.remove()
          if (name === 'avatar') favicon.href = sun
        }
        img.src = cached ? preview : src
        parent.prepend(img)
      }
      if (!art.avatar) favicon.href = sun
      image('avatar', brand)
      image('banner', cover)
    } catch { /* discovery is optional */ }
    finally { delete document.documentElement.dataset.profilePending }
  }
  // Run in the head so the sun and hills never flash before cached art.
  document.documentElement.dataset.profilePending = ''
  document.addEventListener('DOMContentLoaded', showProfile)

  // Loads an owner page with the session, and shows it in place of this one.
  const load = async (url, init, push, form) => {
    let res
    try {
      res = await fetch(url, { ...init, headers: { [HEADER]: session || 'new' }, cache: 'no-store' })
    } catch (err) {
      if (form) showError(form, 'The server could not be reached. Check your connection and try again.')
      return
    }
    session = res.headers.get(HEADER)
    const doc = new DOMParser().parseFromString(await res.text(), 'text/html')
    document.title = doc.title
    document.body.replaceWith(document.adoptNode(doc.body))
    showProfile()
    // A parsed page has the content of noscript as elements: the password fields for pages without script.
    for (const n of document.querySelectorAll('noscript')) n.remove()
    history[push ? 'pushState' : 'replaceState'](null, '', res.url)
    scrollTo(0, 0)
    const first = document.querySelector('main [role=alert], main [role=status], main h1')
    if (first) {
      first.tabIndex = -1
      first.focus()
    }
  }

  // Submits the form as if `submitter` had been clicked, with the fields in `values` set.
  const send = (form, submitter, values) => {
    if (form.hasAttribute('data-session')) {
      const body = new URLSearchParams(new FormData(form))
      if (submitter && submitter.name) body.append(submitter.name, submitter.value)
      for (const [name, value] of Object.entries(values)) body.set(name, value)
      return load(new URL(form.getAttribute('action') || '', location.href), { method: 'POST', body }, false, form)
    }
    const hidden = (name, value) => {
      const i = document.createElement('input')
      i.type = 'hidden'
      i.name = name
      i.value = value
      form.append(i)
    }
    for (const [name, value] of Object.entries(values)) {
      const i = form.querySelector(`input[name="${name}"]`)
      if (i) i.value = value
      else hidden(name, value)
    }
    if (submitter && submitter.name) hidden(submitter.name, submitter.value)
    form.submit()
  }

  document.addEventListener('submit', async e => {
    const form = e.target
    const submitter = e.submitter
    const confirm = form.querySelector('[data-confirm]')
    const ask = confirm && !(submitter && (submitter.hasAttribute('data-skip-confirm') || submitter.hasAttribute('data-view')))
    if (!ask && !form.hasAttribute('data-session')) return
    e.preventDefault()
    if (!ask) return send(form, submitter, {})
    try {
      const values = await confirmation(form, confirm)
      if (values) send(form, submitter, values)
    } catch (err) {
      showError(form, passkeyError(err, 'The passkey did not work.'))
    }
  })

  // The navigation stays expanded without script. Session navigation replaces the body.
  document.documentElement.dataset.ownerMenu = ''
  document.addEventListener('click', async e => {
    const menu = e.target.closest('nav button[aria-controls="owner-links"]')
    if (menu) {
      menu.setAttribute('aria-expanded', String(menu.getAttribute('aria-expanded') !== 'true'))
      return
    }
    const link = e.target.closest && e.target.closest('nav[aria-label="Owner pages"] a[href]')
    if (link && session && !e.defaultPrevented && !e.button && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey && link.origin == location.origin) {
      e.preventDefault()
      return load(link.href, {}, true)
    }
    const button = e.target.closest && e.target.closest('[data-passkey-create]')
    if (!button) return
    const form = button.form
    try {
      // Adding a passkey to an existing owner needs a confirmation first: one of the existing
      // passkeys, or the password.
      const confirm = form.querySelector('[data-confirm]')
      const values = confirm ? await confirmation(form, confirm) : {}
      if (!values) return
      values.passkey_registration = JSON.stringify(toJSON(await navigator.credentials.create({ publicKey: creationOptions(options('passkey-create-options')) })))
      send(form, null, values)
    } catch (err) {
      showError(form, passkeyError(err, 'The passkey could not be registered.'))
    }
  })

  // A setup link, /pups/setup#<secret>, fills in the secret. Browsers never send the part after #; it also leaves the
  // address bar at once.
  const setupLink = () => {
    const field = document.querySelector('input[data-setup-secret]')
    const secret = location.hash.slice(1)
    if (!field || !secret) return
    try {
      field.value = decodeURIComponent(secret)
    } catch {
      field.value = secret
    }
    history.replaceState(null, '', location.pathname + location.search)
  }
  document.addEventListener('DOMContentLoaded', setupLink)
  addEventListener('hashchange', setupLink)

  // The welcome page checks discovery (PUPS) as an app would: host-meta.json on the owner's domain must link the
  // configuration document, and that must load.
  document.addEventListener('DOMContentLoaded', async () => {
    const discovery = document.querySelector('[data-discovery]')
    if (!discovery) return
    const show = (role, text) => {
      discovery.setAttribute('role', role)
      discovery.textContent = text
      discovery.hidden = false
    }
    // Plain words only: the owner shouldn't have to read URLs or status codes.
    const fail = reason => { throw new Error(reason) }
    try {
      const res = await fetch(discovery.dataset.discovery, { cache: 'no-store' }).catch(() => fail('your domain does not answer'))
      if (!res.ok) fail('your domain does not point to this server yet')
      const links = ((await res.json().catch(() => fail('your domain does not point to this server yet'))).links || [])
      const link = links.find(l => l.rel == 'https://bigwide.net/ns/personal-storage')
      if (!link) fail('your domain does not point to this server yet')
      if (link.href != discovery.dataset.config) fail('your domain points to another server')
      const config = await fetch(link.href, { cache: 'no-store' }).catch(() => fail('the server does not answer'))
      if (!config.ok) fail('the server is not fully set up')
      show('status', 'Apps can find your server. All good!')
    } catch (err) {
      show('alert', `Apps can't find your server yet: ${err.message}. Check how the server is connected to your domain (see the installation guide), then reload this page.`)
    }
  })

  // The backup page makes the content of a backup file (Site Profiles "Backup files"). Events are handled on the
  // document, because the page may have been loaded with the session.
  const originOf = input => {
    const s = input.value.trim()
    try {
      const u = new URL(/^https?:\/\//i.test(s) ? s : `https://${s}`)
      if (u.hostname.includes('.')) return `https://${u.host}/`
    } catch { /* not a domain (yet) */ }
  }
  document.addEventListener('input', e => {
    const generator = e.target.closest('[data-backup-generator]')
    if (!generator) return
    const [subject, primary] = ['subject', 'primary'].map(name => {
      const input = generator.querySelector(`input[name="${name}"]`)
      const origin = originOf(input)
      input.setAttribute('aria-invalid', String(!origin))
      return origin
    })
    const valid = subject && primary
    const json = value => JSON.stringify(value, null, 2)
    generator.querySelector('[data-backup-file]').textContent = valid
      ? json({ subject, links: [{ rel: 'https://bigwide.net/ns/primary', href: primary }] }) : 'Enter a domain, such as example.com.'
    for (const b of generator.querySelectorAll('button')) b.disabled = !valid
    const moved = generator.querySelector('[data-backup-moved]')
    moved.hidden = !valid || subject == primary
    moved.querySelector('pre').textContent = valid ? json({ rel: 'https://bigwide.net/ns/former-profile', href: subject }) : ''
  })
  document.addEventListener('click', async e => {
    const button = e.target.closest('[data-backup-copy], [data-backup-download]')
    if (!button) return
    const text = button.closest('[data-backup-generator]').querySelector('[data-backup-file]').textContent + '\n'
    if (button.hasAttribute('data-backup-copy')) {
      button.textContent = await navigator.clipboard.writeText(text).then(() => 'Copied', () => 'Select the text to copy it')
      setTimeout(() => button.textContent = 'Copy', 2000)
      return
    }
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([text], { type: 'application/json' }))
    a.download = 'backup.json'
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 1000)
  })

  // Back and forward between pages loaded with the session.
  addEventListener('popstate', () => session ? load(location.href) : location.reload())
})()
