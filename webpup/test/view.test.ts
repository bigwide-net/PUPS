import type { Site, SiteFeed } from '../src/data';
import { createConsent } from '../src/posts';
import { renderPage, resolveRoute, siteMarkdown, siteName, tabsOf } from '../src/view';

const O = 'https://tim.example';
const feed = (name: string | undefined, items: object[], extra = {}): SiteFeed =>
    ({name, url: name ? `${O}/feed/${name}.json` : `${O}/feed.json`, json: {version: 'https://jsonfeed.org/version/1.1', title: name ?? 'Notes', items, ...extra}});
const VIDEO = {id: 'v1', title: 'Video', content_html: '<p>x</p><iframe src="https://www.youtube.com/embed/abc"></iframe>'};

function site(over: Partial<Site> = {}): Site {
    return {origin: O, host: 'tim.example', config: {embeds: 'on', themeSelector: false}, props: {}, feeds: [feed(undefined, [VIDEO, {id: 'p2', content_text: 'Hello'}])], pages: [], ...over};
}

function render(s: Site, route: Parameters<typeof renderPage>[2]) {
    const app = document.createElement('div');
    const result = renderPage(app, s, route, {site: s, consent: createConsent(s.config.embeds)}, () => {});
    return {app, result};
}

describe('view', () => {
    it('names the site by title, name, contact card, main feed title, domain', () => {
        expect(siteName(site({props: {title: 'T', name: 'N'}}))).toBe('T');
        expect(siteName(site({props: {name: 'N'}}))).toBe('N');
        expect(siteName(site({contact: {name: 'C', entries: []}}))).toBe('C');
        expect(siteName(site())).toBe('Notes');
        expect(siteName(site({feeds: []}))).toBe('tim.example');
    });

    it('shows the configured avatar and banner, else leaves them empty', () => {
        const {app} = render(site({props: {avatar: `${O}/pups/images/a.png`}}), {page: 'feed'});
        expect(app.querySelector('.wp-avatar img')?.getAttribute('src')).toBe(`${O}/pups/images/a.png`);
        expect(app.querySelector('.wp-banner-plain')).not.toBeNull();
        const empty = render(site(), {page: 'feed'}).app;
        expect(empty.querySelector('.wp-avatar-empty')?.children.length).toBe(0);
    });

    it('shows the avatar in the shape the site chose: rounded unless it says circle or square', () => {
        const avatar = (avatarShape?: 'circle' | 'square') =>
            render(site({props: {avatar: `${O}/pups/images/a.png`, avatarShape}}), {page: 'feed'}).app.querySelector('.wp-avatar')!.className;
        expect(avatar()).toBe('wp-avatar');
        expect(avatar('circle')).toBe('wp-avatar wp-avatar-circle');
        expect(avatar('square')).toBe('wp-avatar wp-avatar-square');
        expect(render(site({props: {avatarShape: 'circle'}}), {page: 'feed'}).app.querySelector('.wp-avatar')!.className).toBe('wp-avatar wp-avatar-empty');
    });

    it('shows the named links below the summary: web links with their label, profile links after it', () => {
        const {app} = render(site({props: {summary: 'Hi'}, links: [
            {kind: 'web', url: 'https://shop.example.com/', label: 'My <b>shop</b>'},
            {kind: 'profile', domain: 'twowaves.example', label: 'Editor at'},
            {kind: 'web', url: 'https://tim.example/cv.html'},
            {kind: 'profile', domain: 'club.example.org'},
        ]}), {page: 'feed'});
        const list = app.querySelector('.wp-id .wp-links')!;
        expect(list.previousElementSibling?.className).toBe('wp-summary');
        expect(Array.from(list.children).map(li => li.textContent)).toEqual(['My <b>shop</b>', 'Editor at: twowaves.example', 'tim.example/cv.html', 'club.example.org']);
        expect(list.querySelector('b')).toBeNull();
        expect(Array.from(list.querySelectorAll('a')).map(a => a.getAttribute('href')))
            .toEqual(['https://shop.example.com/', 'https://twowaves.example/', 'https://tim.example/cv.html', 'https://club.example.org/']);
        expect(render(site(), {page: 'feed'}).app.querySelector('.wp-links')).toBeNull();
    });

    it('shows a brief header on a post page: the name next to the avatar, no summary and links', () => {
        const s = site({props: {summary: 'Hi'}, links: [{kind: 'web', url: 'https://shop.example.com/'}]});
        const {app} = render(s, {page: 'post', index: 1});
        expect(app.querySelector('.wp-name')?.textContent).toBe('Notes');
        expect(app.querySelector('.wp-handle')?.textContent).toBe('@tim.example');
        expect(app.querySelector('.wp-actions .wp-follow, .wp-actions [data-follow]')).not.toBeNull();
        expect(app.querySelector('.wp-summary, .wp-links')).toBeNull();
        expect(Array.from(app.querySelector('.wp-header-brief .wp-head')!.children).map(e => e.classList[0])).toEqual(['wp-avatar', 'wp-id', 'wp-actions']);
        expect(render(s, {page: 'feed'}).app.querySelectorAll('.wp-summary, .wp-links').length).toBe(2);
    });

    it('has a tab per feed and per SocialSpec file, hidden when there is only one', () => {
        const s = site({feeds: [feed(undefined, []), feed('photos', [])], about: {fields: {}, markdown: 'Hi'}});
        expect(tabsOf(s).map(t => t.label)).toEqual(['Posts', 'photos', 'About']);
        const {app, result} = render(s, {page: 'about'});
        expect(app.querySelector('.wp-tab[aria-current="page"]')?.textContent).toBe('About');
        expect(result.title).toBe('About · Notes');
        expect(app.querySelector('.wp-about')?.textContent).toContain('Hi');
        expect(render(site(), {page: 'feed'}).app.querySelector<HTMLElement>('.wp-tabs')!.hidden).toBe(true);
    });

    it('resolves relative links and images of about.md against its URL (AboutSpec)', () => {
        const {app} = render(site({about: {fields: {}, markdown: '![me](images/me.jpg) [cv](../cv.pdf) [shop](/shop)'}}), {page: 'about'});
        expect(app.querySelector('.wp-about img')?.getAttribute('src')).toBe(`${O}/.well-known/images/me.jpg`);
        expect(Array.from(app.querySelectorAll('.wp-about a')).map(a => a.getAttribute('href'))).toEqual([`${O}/cv.pdf`, `${O}/shop`]);
    });

    it('starts with the first tab when there is no main feed', () => {
        const s = site({feeds: [feed('photos', [])]});
        expect(resolveRoute(s, {page: 'feed'})).toEqual({page: 'feed', feed: 'photos', archive: undefined});
        expect(render(site({feeds: []}), {page: 'feed'}).app.querySelector('.wp-notfound h2')?.textContent).toBe('Nothing published yet');
    });

    it('renders the posts with ids, links and the Follow button', () => {
        const {app, result} = render(site(), {page: 'feed'});
        expect([...app.querySelectorAll('.postCard')].map(c => c.id)).toEqual(['v1', 'p2']);
        expect(app.querySelector('#p2 .wp-post-action')?.getAttribute('href')).toBe('/index.html#p2');
        expect(JSON.parse(app.querySelector<HTMLElement>('[data-follow]')!.dataset.follow!)).toMatchObject({url: `${O}/feed.json`, title: 'Notes', site: 'tim.example'});
        expect(result.feed?.name).toBeUndefined();
    });

    it('shows what a reply answers in the byline, unless its share card names the same post (Sharing and Linking)', () => {
        const inReplyTo = {value: 'https://alice.example/feed.json#p1', feedTitle: 'Alice'};
        const card = '<blockquote class="sharing-card h-cite u-repost-of"><p><a class="u-url p-name" href="https://alice.example/p/1" data-feed-href="https://alice.example/feed.json#p1">Hello</a></p></blockquote>';
        const reply = {id: 'r1', _source: {inReplyTo}, content_html: '<p>Agreed.</p>'};
        const share = {id: 's1', _source: {inReplyTo}, content_html: `${card}<p>Agreed.</p>`};
        const {app} = render(site({feeds: [feed(undefined, [reply, share])]}), {page: 'feed'});
        expect(app.querySelector('#r1 .postInReplyTo')?.textContent).toBe('In reply to Alice');
        expect(app.querySelector('#r1 .postBody')?.innerHTML).toBe('<p>Agreed.</p>');
        expect(app.querySelector('#s1 .postInReplyTo')).toBeNull();
        expect(app.querySelector('#s1 .postBody a.sharingCard .sharingTitle')?.textContent).toBe('Hello');
    });

    it('follows the sites on Following with the follow dialog, and offers the OPML', () => {
        const following = [{name: 'Alice', handle: '@alice.example', host: 'alice.example', feedUrl: 'https://alice.example/feed.xml', siteUrl: 'https://alice.example/'},
            {name: 'Dave', handle: '@dave.example', host: 'dave.example', siteUrl: 'https://dave.example/'}];
        const {app} = render(site({following}), {page: 'following'});
        const buttons = app.querySelectorAll<HTMLElement>('.wp-follow-row [data-follow-open]');
        expect(buttons).toHaveLength(1);
        expect(JSON.parse(buttons[0].dataset.follow!)).toEqual({title: 'Alice', url: 'https://alice.example/feed.xml', meta: '@alice.example', site: 'alice.example'});
        expect(app.querySelector('.wp-follow-row a[href="https://alice.example/feed.xml"]')).toBeNull();
        const opml = app.querySelector<HTMLAnchorElement>('.wp-opml')!;
        expect(opml.getAttribute('href')).toBe(`${O}/.well-known/following.opml`);
        expect(opml.getAttribute('download')).toBe('following.opml');
    });

    it('shows embeds by default, behind a consent overlay with "consent", and not at all with "off"', () => {
        expect(render(site(), {page: 'feed'}).app.querySelector('iframe')?.getAttribute('src')).toBe('https://www.youtube.com/embed/abc');
        const consent = render(site({config: {embeds: 'consent', themeSelector: false}}), {page: 'feed'}).app;
        expect(consent.querySelector('.embedGateOverlay')).not.toBeNull();
        expect(consent.querySelector('iframe')?.hasAttribute('src')).toBe(false);
        const off = render(site({config: {embeds: 'off', themeSelector: false}}), {page: 'feed'}).app;
        expect(off.querySelector('iframe, .embedGate, .embedGateOverlay')).toBeNull();
        expect(off.querySelector('#v1 .postBody')?.textContent).toContain('x');
    });

    it('says when a page or feed does not exist', () => {
        expect(render(site(), {page: 'contact'}).app.querySelector('.wp-notfound h2')?.textContent).toBe('Page not found');
        expect(render(site(), {page: 'feed', feed: 'nope'}).result.title).toBe('Page not found · Notes');
        expect(render(site(), {page: 'feed', archive: 1}).result.title).toBe('Page not found · Notes'); // no archives
    });

    const page = (name: string, title: string, hidden = false) => ({name, title, hidden, url: `${O}/pups/pages/${name}.md`, markdown: `# ${title}\n\nText of ${name}.`});

    it('makes one listed page a tab of its own, and lists several on the Pages tab; hidden pages on neither', () => {
        expect(tabsOf(site({pages: [page('now', 'Now'), page('imprint', 'Imprint', true)], contact: {entries: []}})).map(t => t.label))
            .toEqual(['Posts', 'Now', 'Contact']);
        const s = site({pages: [page('now', 'Now'), page('uses', 'Uses'), page('imprint', 'Imprint', true)]});
        expect(tabsOf(s).map(t => t.label)).toEqual(['Posts', 'Pages']);
        const list = render(s, {page: 'pages'}).app;
        expect([...list.querySelectorAll('.wp-page-list a')].map(a => a.textContent)).toEqual(['Now', 'Uses']);
        const now = render(s, {page: 'page', name: 'now'});
        expect(now.result.title).toBe('Now · Notes');
        expect(now.app.querySelector('.wp-tab[aria-current]')?.textContent).toBe('Pages');
        expect(now.app.querySelector('.wp-page-back a')?.getAttribute('href')).toBe('/index.html?show=pages');
        const imprint = render(s, {page: 'page', name: 'imprint'}).app;
        expect(imprint.querySelector('.wp-page')?.textContent).toContain('Text of imprint.');
        expect(imprint.querySelector('.wp-tab[aria-current]')).toBeNull();
        expect(imprint.querySelector('.wp-page-back')).toBeNull();
        expect(render(s, {page: 'page', name: 'nope'}).result.title).toBe('Page not found · Notes');
    });

    it('shows the footer on every page, and opens links to the site and its pages in place', () => {
        const s = site({pages: [page('imprint', 'Imprint', true)], footer: {url: `${O}/pups/footer.md`,
            markdown: `© Tim · [Imprint](${O}/pups/pages/imprint.md) · [Feed](/feed.json) · [Other](https://other.example/)`}});
        const links = [...render(s, {page: 'feed'}).app.querySelectorAll<HTMLAnchorElement>('.wp-footer-text a')]
            .map(a => [a.getAttribute('href'), a.getAttribute('target')]);
        expect(links).toEqual([['/index.html?show=page&name=imprint', null], [`${O}/feed.json`, null], ['https://other.example/', '_blank']]);
        expect(siteMarkdown(s, '[x](imprint.md#a)', `${O}/pups/pages/`).querySelector('a')?.getAttribute('href')).toBe('/index.html?show=page&name=imprint#a');
    });

    it('shows the Markdown home page at /, with a Home tab, and the main feed on Posts', () => {
        const home = page('index', 'Welcome', true);
        const s = site({home, pages: [page('now', 'Now')], about: {markdown: 'Me'} as Site['about']});
        expect(tabsOf(s).map(t => [t.label, t.route.page])).toEqual([['Home', 'home'], ['Posts', 'feed'], ['About', 'about'], ['Now', 'page']]);
        const {app, result} = render(s, {page: 'home'});
        expect(result.title).toBe('Notes');
        expect(app.querySelector('.wp-page h2')?.textContent).toBe('Welcome');
        expect(app.querySelector('.wp-tab[aria-current]')?.textContent).toBe('Home');
        expect(app.querySelector('.postCard')).toBeNull();
        expect(render(s, {page: 'feed'}).app.querySelector('.wp-tab[aria-current]')?.textContent).toBe('Posts');
        // Without one, / is the main feed, else the first tab.
        expect(resolveRoute(site(), {page: 'home'})).toEqual({page: 'feed'});
        expect(resolveRoute(site({feeds: [], contact: {entries: []}}), {page: 'home'})).toEqual({page: 'contact'});
    });

    it('lists a registered home page on neither the Pages tab nor a tab of its own', () => {
        const home = page('start', 'Start');
        const s = site({home, pages: [home, page('now', 'Now'), page('uses', 'Uses')]});
        expect(tabsOf(s).map(t => t.label)).toEqual(['Home', 'Posts', 'Pages']);
        expect([...render(s, {page: 'pages'}).app.querySelectorAll('.wp-page-list a')].map(a => a.textContent)).toEqual(['Now', 'Uses']);
        expect(render(s, {page: 'page', name: 'start'}).app.querySelector('.wp-tab[aria-current]')?.textContent).toBe('Home');
    });

    it('links Markdown files of the site to the pages that show them', () => {
        const s = site({home: page('index', 'Welcome', true), pages: [page('now', 'Now')], about: {markdown: 'Me'} as Site['about']});
        const md = '[home](/pups/pages/index.md) [now](now.md#x) [about](/.well-known/about.md) [docs](/docs/intro.md#y) [rel](../guide/Über.markdown) '
            + '[query](/a.md?v=2) [html](/a.html) [other](https://other.example/x.md)';
        const links = [...siteMarkdown(s, md, `${O}/pups/pages/index.md`).querySelectorAll('a')].map(a => a.getAttribute('href'));
        expect(links).toEqual(['/index.html', '/index.html?show=page&name=now#x', '/index.html?show=about', '/index.html?show=md&path=/docs/intro.md#y',
            '/index.html?show=md&path=/pups/guide/%C3%9Cber.markdown', `${O}/a.md?v=2`, `${O}/a.html`, 'https://other.example/x.md']);
    });

    it('shows a linked Markdown file of the site on a page of its own, with links relative to it', async () => {
        globalThis.fetch = jest.fn(async (url: string) => url == `${O}/docs/intro.md`
            ? {ok: true, status: 200, headers: new Headers({'Content-Type': 'text/markdown'}), text: async () => '# Intro\n\nSee [next](next.md).'}
            : {ok: false, status: 404, headers: new Headers(), text: async () => ''}) as any;
        const s = site();
        const ready = jest.fn();
        const app = document.createElement('div');
        renderPage(app, s, {page: 'md', path: '/docs/intro.md'}, {site: s, consent: createConsent('on')}, ready);
        expect(app.querySelector('.wp-loading')).not.toBeNull();
        await new Promise(r => setTimeout(r));
        expect(ready).toHaveBeenCalled();
        expect(app.querySelector('.wp-page h2')?.textContent).toBe('Intro');
        expect(document.title).toBe('Intro · Notes');
        expect(app.querySelector('.wp-page p a')?.getAttribute('href')).toBe('/index.html?show=md&path=/docs/next.md');
        expect(app.querySelector('.wp-tab[aria-current]')).toBeNull();

        const missing = document.createElement('div');
        renderPage(missing, s, {page: 'md', path: '/docs/gone.md'}, {site: s, consent: createConsent('on')}, () => {});
        await new Promise(r => setTimeout(r));
        expect(missing.querySelector('.wp-page h2')?.textContent).toBe('Page not found');
    });

    it('ends the page with the owner link, if the config has one', () => {
        expect(render(site(), {page: 'feed'}).app.querySelector('.wp-owner-link')).toBeNull();
        const app = render(site({config: {embeds: 'on', themeSelector: false, ownerLink: '/pups/'}}), {page: 'feed'}).app;
        const link = app.querySelector<HTMLAnchorElement>('footer > p.wp-owner-link:last-child a')!;
        expect([link.getAttribute('href'), link.textContent, link.target]).toEqual(['/pups/', 'Owner', '']);
    });

    it('shows the PUPS badge above the owner link, if the config says so', () => {
        expect(render(site(), {page: 'feed'}).app.querySelector('.wp-pups-badge')).toBeNull();
        const app = render(site({config: {embeds: 'on', themeSelector: false, pupsBadge: true, ownerLink: '/pups/'}}), {page: 'feed'}).app;
        const badge = app.querySelector('footer > p.wp-pups-badge + p.wp-owner-link')!.previousElementSibling!;
        expect([badge.querySelector('a')!.getAttribute('href'), badge.querySelector('img')!.getAttribute('src'), badge.querySelector('img')!.alt])
            .toEqual(['https://bigwide.net/software/pups/', '/pups-badge.png', 'Running on PUPS']);
    });

    it('shows a post on a page of its own, found by its index, and links posts to that page', async () => {
        const items = [{id: 'p2', title: 'Second', content_text: 'B', url: `${O}/p/feed/post/2`, _archive: {index: 2}}, {id: 'p1', title: 'First', content_text: 'A', _pups: {index: 1}}];
        const s = site({feeds: [feed(undefined, items)]});
        const ready = jest.fn();
        const app = document.createElement('div');
        const result = renderPage(app, s, {page: 'post', index: 1}, {site: s, consent: createConsent('on')}, ready);
        expect(result.title).toBe('Posts · Notes');
        await new Promise(r => setTimeout(r));
        expect(ready).toHaveBeenCalled();
        expect([...app.querySelectorAll('.postCard')].map(c => c.id)).toEqual(['p1']);
        expect(app.querySelector('.wp-tab[aria-current]')?.textContent).toBe('Posts'); // the post's feed
        expect(app.querySelector('.wp-pager a')?.textContent).toBe('← All posts');

        const list = render(s, {page: 'feed'}).app;
        const links = [...list.querySelectorAll<HTMLAnchorElement>('.wp-post-action')].map(a => [a.textContent, a.getAttribute('href')]);
        // The item's url on this site is the post page: no "Open" next to "Link".
        expect(links).toEqual([['Link', '/index.html?show=post&feed=feed&index=2'], ['Link', '/index.html?show=post&feed=feed&index=1']]);
    });

    it('says so when the post isn’t there any more', async () => {
        const app = document.createElement('div');
        const s = site();
        renderPage(app, s, {page: 'post', index: 9}, {site: s, consent: createConsent('on')}, () => {});
        await new Promise(r => setTimeout(r));
        expect(app.querySelector('.wp-post .wp-empty')?.textContent).toBe('This post isn’t on this site any more.');
    });

    it('puts the theme selector between the panel and the footer', () => {
        const selector = document.createElement('section');
        const s = site();
        const app = document.createElement('div');
        renderPage(app, s, {page: 'feed'}, {site: s, consent: createConsent('on')}, () => {}, selector);
        expect([...app.children].map(c => c.tagName.toLowerCase())).toEqual(['header', 'nav', 'main', 'section', 'footer']);
    });

    it('shows duration, format, size and a download link under the player, and the other attachments', () => {
        const episode = {id: 'e1', title: 'Episode', content_html: '<p>Notes</p>', image: `${O}/cover.jpg`, attachments: [
            {url: `${O}/ep.mp3`, mime_type: 'audio/mpeg', size_in_bytes: 43200000, duration_in_seconds: 3600},
            {url: `${O}/cover.jpg`, mime_type: 'image/jpeg'},
            {url: `${O}/transcript.txt`, mime_type: 'text/plain', title: 'Transcript', size_in_bytes: 2048},
        ]};
        const card = render(site({feeds: [feed(undefined, [episode])]}), {page: 'feed'}).app.querySelector('.postCard')!;
        expect(card.querySelector('.wp-media-info')?.textContent).toBe('1:00:00 · MP3 · 41 MB · Download');
        expect(card.querySelector('.wp-media-info a')?.getAttribute('href')).toBe(`${O}/ep.mp3`);
        expect([...card.querySelectorAll('.wp-attachments li')].map(li => li.textContent)).toEqual(['TranscriptTXT · 2.0 KB']);
        expect(card.querySelector('.postMedia + .wp-media-info')).not.toBeNull();
    });
});
