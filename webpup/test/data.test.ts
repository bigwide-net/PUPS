import { archivesOf, archiveUrl, feedNameOf, findItem, LEGACY_PAGES_REL, loadMarkdown, loadSite, MAX_LINKS, MD_ACCEPT, PAGES_REL, PROFILE_LINK_REL, profileLinksOf, WEB_LINK_REL, type SiteFeed } from '../src/data';
import { followData } from '../src/view';
import { feedTitle } from '../src/posts';

const O = 'https://tim.example';
const feed = (title: string, extra = {}) => JSON.stringify({version: 'https://jsonfeed.org/version/1.1', title, items: [{id: '1', content_text: 'x'}], ...extra});

/** A file is its text, or its answer: status, Content-Type and text. */
type MockFile = string | {status?: number, type?: string, text?: string};

function mockFetch(files: Record<string, MockFile | ((accept: string) => MockFile)>) {
    globalThis.fetch = jest.fn(async (url: string, init?: RequestInit) => {
        const f = files[url.replace(O, '')];
        const file = typeof f == 'function' ? f((init?.headers as Record<string, string>)?.Accept) : f;
        const {status = file == undefined ? 404 : 200, type = undefined, text = undefined} = typeof file == 'string' ? {text: file} : file ?? {};
        return {ok: status >= 200 && status < 300, status, headers: new Headers(type ? {'Content-Type': type} : {}), text: async () => text};
    }) as any;
}

const acceptOf = (path: string) => ((globalThis.fetch as jest.Mock).mock.calls.find(c => c[0] == O + path)?.[1]?.headers as Record<string, string>)?.Accept;
const pageLink = (href: string, properties?: Record<string, string>, rel = PAGES_REL) => ({rel, href: O + href, properties});

describe('feed names', () => {
    it.each([
        ['https://tim.example/feed.json', ''],
        ['/feed.json', ''],
        ['https://tim.example/feed/photos.json', 'photos'],
        ['https://tim.example/feed/feed.000001.json', undefined], // an archive, not a feed
        ['https://tim.example/feed/images.json', undefined],
        ['https://tim.example/feed/a/b.json', undefined],
        ['https://other.example/feed.json', undefined],
        ['https://tim.example/blog.xml', undefined],
    ])('%s → %j', (url, name) => expect(feedNameOf(url, O)).toBe(name));
});

describe('archives', () => {
    it('come from _archive, with its template and size', () => {
        const json = {version: 'https://jsonfeed.org/version/1.1', items: [],
            _archive: {archive_url: `${O}/a/7.json`, archive_template: `${O}/a/{number}.json`, archive_size: 50}};
        expect(archivesOf({...json, _archive: {...json._archive, archive_url: `${O}/a/000007.json`}}, O)).toEqual({template: `${O}/a/{number}.json`, newest: 7, size: 50});
        expect(archivesOf(json, O)).toBeUndefined();
        expect(archivesOf({...json, _archive: {archive_url: `${O}/feed/feed.000003.json`, archive_template: 'https://cdn.example/{number}.json'}}, O))
            .toEqual({template: `${O}/feed/feed.{number}.json`, newest: 3, size: 20});
    });

    it('come from _pups.archive_url of earlier drafts, on this site only', () => {
        const json = {version: 'https://jsonfeed.org/version/1.1', items: [], _pups: {archive_url: `${O}/feed/photos/feed.000012.json`}};
        const archives = archivesOf(json, O);
        expect(archives).toEqual({template: `${O}/feed/photos/feed.{number}.json`, newest: 12, size: 20});
        expect(archiveUrl({url: '', json, archives}, 3)).toBe(`${O}/feed/photos/feed.000003.json`);
        expect(archivesOf({...json, _pups: {archive_url: 'https://cdn.example/feed/feed.000001.json'}}, O)).toBeUndefined();
        expect(archivesOf({...json, _pups: {}}, O)).toBeUndefined();
        expect(archivesOf({...json, _pups: undefined, next_url: `${O}/feed/feed.000001.json`}, O)).toBeUndefined();
    });
});

describe('findItem', () => {
    // 47 items: archive 0 holds 0–19, 1 holds 20–39, 2 holds 40–46; the feed file the newest 30.
    const item = (i: number) => ({id: `p${i}`, content_text: `Post ${i}`, _archive: {index: i}});
    const range = (from: number, to: number) => Array.from({length: to - from + 1}, (_, k) => item(to - k));
    const archive = (from: number, to: number) => JSON.stringify({version: 'https://jsonfeed.org/version/1.1', items: range(from, to)});
    const withArchives = (prefix = `${O}/feed/feed.`): SiteFeed => ({url: `${O}/feed.json`, archives: {template: `${prefix}{number}.json`, newest: 2, size: 20},
        json: {version: 'https://jsonfeed.org/version/1.1', items: range(17, 46)}});

    it('finds the item in the feed file, then in the archive of its index', async () => {
        mockFetch({'/feed/feed.000000.json': archive(0, 19), '/feed/feed.000001.json': archive(20, 39), '/feed/feed.000002.json': archive(40, 46)});
        expect((await findItem(withArchives(), 30))?.id).toBe('p30');
        expect(globalThis.fetch).not.toHaveBeenCalled();
        expect((await findItem(withArchives(), 3))?.id).toBe('p3');
        expect((globalThis.fetch as jest.Mock).mock.calls.map(c => c[0])).toEqual([`${O}/feed/feed.000000.json`]);
        expect(await findItem(withArchives(), 99)).toBeUndefined();
    });

    it('goes down or up when the archives don’t start at multiples of 20', async () => {
        // Indexed after deletions: archive 0 holds 0–9, 1 holds 10–29, 2 holds 30–46.
        mockFetch({'/f2/feed.000000.json': archive(0, 9), '/f2/feed.000001.json': archive(10, 29), '/f2/feed.000002.json': archive(30, 46)});
        expect((await findItem(withArchives(`${O}/f2/feed.`), 12))?.id).toBe('p12'); // ⌊12/20⌋ = 0, then up
        mockFetch({'/f3/feed.000000.json': archive(0, 25), '/f3/feed.000001.json': archive(26, 39), '/f3/feed.000002.json': archive(40, 46)});
        expect((await findItem(withArchives(`${O}/f3/feed.`), 22))?.id).toBe('p22'); // ⌊22/20⌋ = 1, then down
    });

    it('looks only in the feed file of a feed without archives', async () => {
        mockFetch({});
        const f: SiteFeed = {url: `${O}/feed.json`, json: {version: 'https://jsonfeed.org/version/1.1', items: [item(5), {id: 'x', content_text: 'no index'}]}};
        expect((await findItem(f, 5))?.id).toBe('p5');
        expect(await findItem(f, 4)).toBeUndefined();
    });
});

describe('named links (Site Profiles)', () => {
    const web = (href: unknown, titles?: Record<string, string>) => ({rel: WEB_LINK_REL, href, titles}) as any;
    const profile = (href: unknown, titles?: Record<string, string>) => ({rel: PROFILE_LINK_REL, href, titles}) as any;

    it('reads web and profile links in one list, in their order, labels in the site\'s language', () => {
        expect(profileLinksOf({links: [
            web('https://shop.example.com/', {default: 'My shop', de: 'Mein Laden'}),
            {rel: 'https://bigwide.net/ns/feed', href: `${O}/feed.json`},
            profile('https://TwoWaves.example/', {default: 'Editor at'}),
            web('http://old.example.com/cv.html'),
            profile('https://club.example.org'),
        ]}, 'de')).toEqual([
            {kind: 'web', url: 'https://shop.example.com/', label: 'Mein Laden'},
            {kind: 'profile', domain: 'twowaves.example', label: 'Editor at'},
            {kind: 'web', url: 'http://old.example.com/cv.html'},
            {kind: 'profile', domain: 'club.example.org'},
        ]);
    });

    it('skips links it can\'t show, duplicates, and those past MAX_LINKS', () => {
        expect(profileLinksOf({links: [
            web('javascript:alert(1)'), web('/cv.html'), web(42),
            profile('example.com'), profile('http://example.com/'), profile('https://example.com/page'), profile('https://example.com:8443/'),
            web('https://a.example/'), web('https://a.example/'), profile('https://a.example/'), profile('https://a.example'),
        ]})).toEqual([{kind: 'web', url: 'https://a.example/'}, {kind: 'profile', domain: 'a.example'}]);
        expect(profileLinksOf(undefined)).toEqual([]);
        expect(profileLinksOf({links: Array.from({length: MAX_LINKS + 3}, (_, i) => web(`https://e.example/${i}`))})).toHaveLength(MAX_LINKS);
    });

    it('come with the site', async () => {
        mockFetch({'/.well-known/host-meta.json': JSON.stringify({links: [web('https://shop.example.com/', {default: 'Shop'})]}), '/feed.json': feed('Notes')});
        expect((await loadSite(O)).links).toEqual([{kind: 'web', url: 'https://shop.example.com/', label: 'Shop'}]);
        mockFetch({'/feed.json': feed('Notes')});
        expect((await loadSite(O)).links).toBeUndefined();
    });
});

describe('loadSite', () => {
    it('loads the main feed, the registered feeds of this site and the properties', async () => {
        mockFetch({
            '/.well-known/host-meta.json': JSON.stringify({
                links: [
                    {rel: 'https://bigwide.net/ns/personal-storage', href: `${O}/personal-storage.json`},
                    {rel: 'https://bigwide.net/ns/feed', href: `${O}/feed/photos.json`},
                    {rel: 'https://bigwide.net/ns/feed', href: `${O}/feed.json`},
                    {rel: 'https://bigwide.net/ns/feed', href: 'https://elsewhere.example/feed.json'},
                    {rel: 'https://bigwide.net/ns/feed', href: `${O}/feed/missing.json`},
                ],
                properties: {
                    'https://bigwide.net/ns/name': 'Tim', 'https://bigwide.net/ns/title': ' ', 'https://bigwide.net/ns/avatar': `${O}/pups/images/a.png`,
                    'https://bigwide.net/ns/banner': 'javascript:alert(1)', 'https://bigwide.net/ns/theme-color': '#336699',
                    'https://bigwide.net/ns/avatar-shape': 'Circle',
                },
            }),
            '/feed.json': feed('Notes', {_pups: {pupsControlled: true}, _archive: {archive_url: `${O}/feed/feed.000002.json`}}),
            '/feed/photos.json': feed('Photos'),
            '/.well-known/about.md': '---\nsummary: Hi there\n---\n# About',
            '/webpup-config.json': '{"embeds":"consent"}',
        });
        const site = await loadSite(O);
        expect(site.feeds.map(f => [f.name, f.json.title, !!f.archives])).toEqual([[undefined, 'Notes', true], ['photos', 'Photos', false]]);
        expect(site.props).toEqual({name: 'Tim', title: undefined, summary: undefined, avatar: `${O}/pups/images/a.png`, avatarShape: 'circle', banner: undefined, themeColor: '#336699', language: undefined});
        expect(site.about?.summary).toBe('Hi there');
        expect(site.following).toBeUndefined();
        expect(site.config).toEqual({embeds: 'consent', themeSelector: false});
    });

    it('leaves out feeds that need an identity token (Restricted Feeds), and shows optional ones', async () => {
        const access = (href: string, level: string) => ({rel: 'https://bigwide.net/ns/feed', href, properties: {'https://bigwide.net/ns/access': level}});
        mockFetch({
            '/.well-known/host-meta.json': JSON.stringify({links: [
                access(`${O}/feed.json`, 'restricted'), access(`${O}/feed/queue.json`, 'personal'), access(`${O}/feed/poll.json`, 'optional'),
                access(`${O}/feed/odd.json`, 'friends-only'), access(`${O}/feed/photos.json`, 'public'),
            ]}),
            '/feed.json': feed('Notes'), '/feed/queue.json': feed('Queue'), '/feed/poll.json': feed('Poll'),
            '/feed/odd.json': feed('Odd'), '/feed/photos.json': feed('Photos'),
        });
        expect((await loadSite(O)).feeds.map(f => f.json.title)).toEqual(['Poll', 'Photos']);
    });

    it('leaves out feeds whose file restricts them (Restricted Feeds), whatever the links say', async () => {
        const restricted = {level: 'restricted', domains: ['alice.example']};
        const files: Record<string, unknown> = {family: restricted, broken: null, word: 'public', odd: {level: 'friends'}, nolevel: {}, open: {level: 'public'}};
        mockFetch({
            '/.well-known/host-meta.json': JSON.stringify({links: Object.keys(files).map(n => ({rel: 'https://bigwide.net/ns/feed', href: `${O}/feed/${n}.json`}))}),
            '/feed.json': feed('Notes', {_access: restricted}),
            ...Object.fromEntries(Object.entries(files).map(([n, _access]) => [`/feed/${n}.json`, feed(n, {_access})])),
        });
        expect((await loadSite(O)).feeds.map(f => f.name)).toEqual(['open']);
    });

    it('leaves out a feed if one of its links says that it is restricted', async () => {
        const link = {rel: 'https://bigwide.net/ns/feed', href: `${O}/feed/family.json`};
        const marked = {...link, properties: {'https://bigwide.net/ns/access': 'restricted'}};
        for (const links of [[link, marked], [marked, link]]) {
            mockFetch({'/.well-known/host-meta.json': JSON.stringify({links}), '/feed.json': feed('Notes'), '/feed/family.json': feed('Family')});
            expect((await loadSite(O)).feeds.map(f => f.json.title)).toEqual(['Notes']);
        }
    });

    it('takes the feeds\' titles from their links, in the site\'s language, else the feed\'s own', async () => {
        const link = (href: string, titles?: Record<string, string>) => ({rel: 'https://bigwide.net/ns/feed', href, titles});
        mockFetch({
            '/.well-known/host-meta.json': JSON.stringify({
                links: [link(`${O}/feed.json`, {default: 'Notes from Tim'}), link(`${O}/feed/photos.json`, {default: 'Photos', de: 'Fotos'}), link(`${O}/feed/links.json`)],
                properties: {'https://bigwide.net/ns/language': 'de'},
            }),
            '/feed.json': feed('Notes'), '/feed/photos.json': feed('Pictures'), '/feed/links.json': feed('Links'),
        });
        const feeds = (await loadSite(O)).feeds;
        expect(feeds.map(f => [f.title, feedTitle(f)])).toEqual([['Notes from Tim', 'Notes from Tim'], ['Fotos', 'Fotos'], [undefined, 'Links']]);
    });

    it('lets readers follow a feed on another host if host-meta.json names it and it is the feed\'s own address', async () => {
        const proxy = 'https://proxy.example/photos.json', link = {rel: 'https://bigwide.net/ns/feed', href: proxy, titles: {default: 'Photos'}};
        const load = async (links: object[], feed_url: string) => {
            mockFetch({'/.well-known/host-meta.json': JSON.stringify({links}), '/feed.json': feed('Notes', {feed_url})});
            const site = await loadSite(O);
            return [site.feeds[0].url, followData(site, site.feeds[0]).url, site.feeds[0].title];
        };
        expect(await load([link], proxy)).toEqual([`${O}/feed.json`, proxy, 'Photos']);
        for (const [links, feedUrl] of [
            [[], proxy], [[link], `${O}/feed.json`], [[link], 'https://old.example/feed.json'],
            [[{...link, properties: {'https://bigwide.net/ns/access': 'restricted'}}], proxy],
        ] as [object[], string][])
            expect(await load(links, feedUrl)).toEqual([`${O}/feed.json`, `${O}/feed.json`, undefined]);
    });

    it('works without host-meta.json and config: /feed.json only, embeds on', async () => {
        mockFetch({'/feed.json': feed('Notes'), '/webpup-config.json': '{"embeds": "maybe"}'});
        const site = await loadSite(O);
        expect(site.feeds.length).toBe(1);
        expect(site.config.embeds).toBe('on');
        expect(site.props.name).toBeUndefined();
    });

    it('loads the pages in the order of host-meta.json, with titles, unique names and hidden ones, and the footer', async () => {
        mockFetch({
            '/.well-known/host-meta.json': JSON.stringify({
                links: [
                    {rel: 'https://bigwide.net/ns/pages', href: `${O}/pups/pages/Über uns.md`},
                    {rel: 'https://bigwide.net/ns/pages', href: `${O}/a/imprint.md`, titles: {default: 'Impressum', en: 'Imprint'},
                        properties: {'https://bigwide.net/ns/webpup-hidden': 'true'}},
                    {rel: 'https://bigwide.net/ns/pages', href: `${O}/b/imprint.md`},
                    {rel: 'https://bigwide.net/ns/pages', href: `${O}/missing.md`},
                    {rel: 'https://bigwide.net/ns/pages', href: 'https://elsewhere.example/x.md'},
                ],
                properties: {'https://bigwide.net/ns/webpup-footer': `${O}/pups/footer.md`, 'https://bigwide.net/ns/language': 'en'},
            }),
            '/pups/pages/%C3%9Cber%20uns.md': '# About *us*\n\nText',
            '/a/imprint.md': 'Address',
            '/b/imprint.md': 'No heading',
            '/pups/footer.md': '© Tim',
        });
        const site = await loadSite(O);
        expect(site.pages.map(p => [p.name, p.title, p.hidden])).toEqual([
            ['uber-uns', 'About us', false],
            ['imprint', 'Imprint', true],
            ['imprint-2', 'Imprint', false],
        ]);
        expect(site.footer).toEqual({url: `${O}/pups/footer.md`, markdown: '© Tim'});
    });

    it('takes links with the former rel as pages too, in one list in document order', async () => {
        expect(PAGES_REL).toBe('https://bigwide.net/ns/pages');
        const hostMeta = JSON.stringify({links: [
            pageLink('/pups/pages/a.md', undefined, LEGACY_PAGES_REL),
            pageLink('/pups/pages/b.md'),
            pageLink('/pups/pages/c.md', {'https://bigwide.net/ns/webpup-homepage': 'true'}, LEGACY_PAGES_REL),
            {rel: 'https://bigwide.net/ns/feed', href: `${O}/feed/x.md`},
        ]});
        const files = {'/.well-known/host-meta.json': hostMeta, '/pups/pages/a.md': '# A', '/pups/pages/b.md': '# B', '/pups/pages/c.md': '# C'};
        mockFetch(files);
        let site = await loadSite(O);
        expect(site.pages.map(p => p.name)).toEqual(['a', 'b', 'c']);
        expect(site.home).toBe(site.pages[2]);
        // The config's home page is a registered page under the former rel: loaded once.
        mockFetch({...files, '/webpup-config.json': '{"homepage": "/pups/pages/a.md"}'});
        site = await loadSite(O);
        expect(site.home).toBe(site.pages[0]);
        expect((globalThis.fetch as jest.Mock).mock.calls.filter(c => c[0] == `${O}/pups/pages/a.md`).length).toBe(1);
    });

    it('shows the theme selector without a webpup-config.json, and with one only if it says so', async () => {
        mockFetch({});
        expect((await loadSite(O)).config.themeSelector).toBe(true);
        mockFetch({'/webpup-config.json': '{}'});
        expect((await loadSite(O)).config.themeSelector).toBe(false);
        mockFetch({'/webpup-config.json': '{"theme-selector": true}'});
        expect((await loadSite(O)).config.themeSelector).toBe(true);
    });

    it('takes the owner link and the settings URL only as paths on the site', async () => {
        mockFetch({'/webpup-config.json': '{"owner-link": "/pups/", "settings-url": "/pups/homepage"}'});
        expect((await loadSite(O)).config).toEqual({embeds: 'on', themeSelector: false, ownerLink: '/pups/', settingsUrl: '/pups/homepage'});
        mockFetch({'/webpup-config.json': '{"owner-link": "//evil.example/", "settings-url": "https://evil.example/"}'});
        expect((await loadSite(O)).config).toEqual({embeds: 'on', themeSelector: false});
    });

    it('shows the PUPS badge only if the config says true', async () => {
        mockFetch({'/webpup-config.json': '{"pups-badge": true}'});
        expect((await loadSite(O)).config.pupsBadge).toBe(true);
        for (const text of ['{}', '{"pups-badge": "yes"}']) {
            mockFetch({'/webpup-config.json': text});
            expect((await loadSite(O)).config.pupsBadge).toBeUndefined();
        }
    });

    it('shows the Markdown file of the config’s homepage at /, asked for as text/markdown', async () => {
        mockFetch({
            '/webpup-config.json': '{"homepage": "/index.md"}',
            '/index.md': {type: 'text/markdown; charset=utf-8', text: '# Welcome\n\nHi.'},
            '/feed.json': feed('Notes'),
        });
        const site = await loadSite(O);
        expect(site.config.homepage).toBe('/index.md');
        expect(site.home).toEqual({name: 'index', url: `${O}/index.md`, markdown: '# Welcome\n\nHi.', title: 'Welcome', hidden: true});
        expect(site.pages).toEqual([]);
        expect(acceptOf('/index.md')).toBe(MD_ACCEPT);
        expect(MD_ACCEPT.startsWith('text/markdown')).toBe(true);
    });

    it('takes the first page marked as the home page in host-meta.json, unless the config names another', async () => {
        const hostMeta = JSON.stringify({links: [
            pageLink('/pups/pages/now.md'),
            pageLink('/pups/pages/missing.md', {'https://bigwide.net/ns/webpup-homepage': 'true'}),
            pageLink('/pups/pages/home.md', {'https://bigwide.net/ns/webpup-homepage': 'TRUE'}),
            pageLink('/pups/pages/other.md', {'https://bigwide.net/ns/webpup-homepage': 'true'}),
        ]});
        const files = {'/.well-known/host-meta.json': hostMeta, '/pups/pages/now.md': '# Now', '/pups/pages/home.md': '# Hello', '/pups/pages/other.md': 'Other'};
        mockFetch(files);
        let site = await loadSite(O);
        expect(site.home?.name).toBe('home');
        expect(site.home).toBe(site.pages[1]);
        mockFetch({...files, '/webpup-config.json': '{"homepage": "/pups/pages/now.md"}'});
        site = await loadSite(O);
        expect(site.home).toBe(site.pages[0]);
        expect((globalThis.fetch as jest.Mock).mock.calls.filter(c => c[0] == `${O}/pups/pages/now.md`).length).toBe(1);
    });

    it('has no Markdown home page when the file is missing, empty, a web page or elsewhere', async () => {
        for (const [homepage, file] of [['/index.md', undefined], ['/index.md', '  \n'], ['/index.md', {type: 'text/html', text: '<!doctype html>'}],
            ['//evil.example/x.md', 'x'], ['https://evil.example/x.md', 'x']] as [string, MockFile | undefined][]) {
            mockFetch({'/webpup-config.json': JSON.stringify({homepage}), ...file != undefined && {'/index.md': file}, '/feed.json': feed('Notes')});
            expect((await loadSite(O)).home).toBeUndefined();
        }
    });

    it('asks again for anything when the server has no Markdown for the URL (406), like bonBon', async () => {
        mockFetch({'/docs/a.md': accept => accept == MD_ACCEPT ? {status: 406} : {type: 'text/plain', text: '# A'}});
        expect(await loadMarkdown(`${O}/docs/a.md`)).toBe('# A');
        expect((globalThis.fetch as jest.Mock).mock.calls.map(c => c[1].headers.Accept)).toEqual([MD_ACCEPT, '*/*']);
    });

    it('loads linked Markdown files once, and not when they are web pages', async () => {
        mockFetch({'/docs/b.md': '# B', '/docs/c.md': {type: 'text/html', text: '<!doctype html>'}});
        expect(await loadMarkdown(`${O}/docs/b.md`)).toBe('# B');
        expect(await loadMarkdown(`${O}/docs/b.md`)).toBe('# B');
        expect(await loadMarkdown(`${O}/docs/c.md`)).toBeUndefined();
        expect(globalThis.fetch).toHaveBeenCalledTimes(2);
        expect(acceptOf('/docs/b.md')).toBe(MD_ACCEPT);
    });
});
