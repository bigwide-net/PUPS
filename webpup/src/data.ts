// Loads what the site shows, all from its own origin: /.well-known/host-meta.json (the feeds and the
// site's properties), the SocialSpec files, the feeds' JSON files (archives on demand) and the
// optional /webpup-config.json.
import { parseAbout, type About } from '@lib/socialspec/src/about';
import { httpUrl } from '@lib/socialspec/src/domain';
import { parseOpml, type FollowEntry } from '@lib/socialspec/src/opml';
import { parseVcard, type Contact } from '@lib/socialspec/src/vcard';
import { itemIndex, parseJsonFeed, type JsonFeed, type JsonFeedItem } from './jsonfeed';
import { isFeedName } from './router';

export const FEED_REL = 'https://bigwide.net/ns/feed';
/** Links to Markdown files that webpup shows as pages, in the order of the links. A link with the
 *  property HIDDEN_PROP "true" is a page that is only linked (e.g. an imprint, from the footer): it
 *  is neither a tab nor on the Pages tab. */
export const PAGES_REL = 'https://bigwide.net/ns/pages';
/** The former name of PAGES_REL (Site Profiles): its links count as pages too, in one list with the others.
 *  Accepted until a later version. */
export const LEGACY_PAGES_REL = 'https://bigwide.net/ns/webpup-pages';
const isPageLink = (l: HostMetaLink | undefined) => l?.rel == PAGES_REL || l?.rel == LEGACY_PAGES_REL;
export const HIDDEN_PROP = 'https://bigwide.net/ns/webpup-hidden';
/** A page link with this property "true" is the site's home page: shown at / instead of the main
 *  feed. The first such link counts. webpup-config.json's "homepage" overrides it. */
export const HOMEPAGE_PROP = 'https://bigwide.net/ns/webpup-homepage';
/** The link property of Restricted Feeds that marks a feed that needs an identity token: "restricted",
 *  "personal" or "optional". Visitors can read only public and optional feeds. */
export const ACCESS_PROP = 'https://bigwide.net/ns/access';
const NS = 'https://bigwide.net/ns/';
/** The named links of Site Profiles ("Links"), shown below the summary: a web page, or another domain's profile. */
export const WEB_LINK_REL = 'https://bigwide.net/ns/web-link';
export const PROFILE_LINK_REL = 'https://bigwide.net/ns/profile-link';
/** At most this many links are shown. */
export const MAX_LINKS = 20;

/** A named link (Site Profiles): a web page (`url`), or the profile of another domain (`domain`). */
export type ProfileLink =
    | {kind: 'web', url: string, label?: string}
    | {kind: 'profile', domain: string, label?: string};

/** The host-meta.json properties webpup uses (PUPS, The list of well-known paths). */
export interface SiteProps {
    name?: string;
    title?: string;
    summary?: string;
    /** URLs of images in /pups/images/. */
    avatar?: string;
    /** How the avatar is shown (Site Profiles, Avatar shape): undefined is `rounded`, the default. */
    avatarShape?: 'circle' | 'square';
    banner?: string;
    themeColor?: string;
    language?: string;
    /** URL of a Markdown file shown at the bottom of every page (https://bigwide.net/ns/webpup-footer). */
    footer?: string;
}

/** webpup-config.json. embeds: 'on' shows embedded videos and posts at once, 'consent' after the
 *  visitor allowed the service (remembered in the browser), 'off' never. themeSelector
 *  ("theme-selector"): the row of themes to try at the bottom of the page. On while the site has no
 *  webpup-config.json, so a new site shows it; a config file turns it off unless it says true.
 *  ownerLink ("owner-link"): a link to the owner pages at the very bottom of the page. settingsUrl
 *  ("settings-url"): where the owner changes the theme (the theme selector says so); both are
 *  paths on this site, set by a server that installs webpup, like pups-php. homepage: the path of a
 *  Markdown file on this site, e.g. "/index.md", shown at / instead of the main feed. pupsBadge
 *  ("pups-badge"): the "Running on PUPS" badge in the footer; off unless it says true. */
export interface Config {
    embeds: 'on' | 'consent' | 'off';
    themeSelector: boolean;
    ownerLink?: string;
    settingsUrl?: string;
    homepage?: string;
    pupsBadge?: boolean;
}

/** A Markdown file of the site: a page, or the footer. */
export interface MarkdownFile {
    url: string;
    markdown: string;
}

export interface SitePage extends MarkdownFile {
    /** Its name in URLs (router isPageName). */
    name: string;
    title: string;
    /** Not listed: only reachable by links. */
    hidden: boolean;
}

export interface SiteFeed {
    /** The name of a named feed (/feed/<name>.json), undefined for the main feed (/feed.json). */
    name?: string;
    url: string;
    /** Where readers follow it, if not at `url`: its feed_url on another host that host-meta.json names, e.g. a proxy that
     *  adds comments. */
    followUrl?: string;
    json: JsonFeed;
    /** The title of its link in host-meta.json (PUPS Feeds, Registering feeds), if it has one. */
    title?: string;
    /** From _archive (JSON Feed Archives): the archive URL template with `{number}`, the newest's number, and the archive size. */
    archives?: {template: string, newest: number, size: number};
}

export interface Site {
    origin: string;
    host: string;
    config: Config;
    props: SiteProps;
    /** The main feed first, then the other feeds in the order of host-meta.json. */
    feeds: SiteFeed[];
    about?: About;
    following?: FollowEntry[];
    contact?: Contact;
    /** In the order of host-meta.json. */
    pages: SitePage[];
    /** The named links below the summary (Site Profiles), in the order of host-meta.json; undefined without any. */
    links?: ProfileLink[];
    /** The Markdown home page, shown at / instead of the main feed: webpup-config.json's homepage,
     *  else the page marked with HOMEPAGE_PROP. One of `pages` if it is registered. */
    home?: SitePage;
    footer?: MarkdownFile;
}

/** The text of a file of the site; undefined if it doesn't exist or can't be read. `accepts` checks
 *  the response's Content-Type (lowercase, without parameters). */
async function getText(url: string, accept: string, accepts?: (type: string) => boolean): Promise<string | undefined> {
    try {
        let res = await fetch(url, {headers: {Accept: accept}, credentials: 'omit', cache: 'no-cache'});
        // Like bonBon: a server that has no Markdown for the URL may say 406; then anything goes.
        if (res.status == 406)
            res = await fetch(url, {headers: {Accept: '*/*'}, credentials: 'omit', cache: 'no-cache'});
        const type = res.headers?.get('Content-Type')?.split(';')[0].trim().toLowerCase() ?? '';
        if (res.ok && (!accepts || accepts(type)))
            return await res.text();
        if (res.ok)
            console.warn(`webpup: ${url}: not Markdown but ${type}`);
        else if (res.status != 404 && res.status != 410)
            console.warn(`webpup: ${url}: HTTP ${res.status}`);
    } catch (e) {
        console.warn(`webpup: ${url}:`, e);
    }
    return undefined;
}

/** Markdown files are asked for as text/markdown, so that a server that also serves the URL as HTML
 *  (to browsers) answers with the Markdown, as for bonBon (github.com/scripting/bonBon). */
export const MD_ACCEPT = 'text/markdown, text/plain;q=0.9';

/** An answer that is a web page isn't Markdown: e.g. a server that answers unknown paths with
 *  index.html. Everything else is (text/markdown, text/plain, no type...). */
const isMarkdownType = (type: string) => type != 'text/html' && type != 'application/xhtml+xml';

/** A Markdown file of the site, asked for as text/markdown; undefined if there is none at the URL. */
const getMarkdown = (url: string) => getText(url, MD_ACCEPT, isMarkdownType);

const markdownCache = new Map<string, Promise<string | undefined>>();

/** A Markdown file of the site that isn't registered, e.g. one that a page links; loaded once per page view. */
export function loadMarkdown(url: string): Promise<string | undefined> {
    let p = markdownCache.get(url);
    if (!p) {
        p = getMarkdown(url);
        markdownCache.set(url, p);
    }
    return p;
}

/** The feed name of a feed URL of this site: '' for /feed.json, the name for /feed/<name>.json.
 *  Undefined for anything else, also for feeds on other hosts: webpup shows only the site's own
 *  feeds, as PUPS Feeds lays them out. */
export function feedNameOf(url: string, origin: string): string | undefined {
    let u: URL;
    try {
        u = new URL(url, origin);
    } catch {
        return undefined;
    }
    if (u.origin != origin)
        return undefined;
    if (u.pathname == '/feed.json')
        return '';
    const name = /^\/feed\/([^/]+)\.json$/.exec(u.pathname)?.[1];
    return isFeedName(name) ? name : undefined;
}

const ARCHIVE = /^(.*\/feed\.)(\d{6})\.json$/;
const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

/**
 * The archives of a feed with _archive.archive_url (JSON Feed Archives), on this site: their URLs from
 * _archive.archive_template, or, without one, feed.000000.json... next to the newest (PUPS Feeds names; also feeds of
 * earlier drafts, which kept archive_url in _pups).
 */
export function archivesOf(json: JsonFeed, origin: string): SiteFeed['archives'] {
    const url = httpUrl(json._archive?.archive_url ?? json._pups?.archive_url, origin);
    if (!url || new URL(url).origin != origin) return undefined;
    // Normalized like the URL, with a placeholder that URL parsing leaves alone (it would encode the braces).
    const raw = json._archive?.archive_template;
    const declared = typeof raw == 'string' && raw.split('{number}').length == 2 ? httpUrl(raw.replace('{number}', 'N0MBER'), origin) : undefined;
    const template = declared && declared.split('N0MBER').length == 2 && new URL(declared).origin == origin ? declared.replace('N0MBER', '{number}')
        : ARCHIVE.test(url) ? url.replace(ARCHIVE, '$1{number}.json') : undefined;
    const [before, after] = template?.split('{number}') ?? [];
    const m = template && new RegExp(`^${escape(before)}(\\d{6,})${escape(after)}$`).exec(url);
    const size = json._archive?.archive_size;
    return m ? {template: template!, newest: Number(m[1]), size: Number.isInteger(size) && size! > 0 ? size! : 20} : undefined;
}

export const archiveUrl = (feed: SiteFeed, n: number) => feed.archives!.template.replace('{number}', String(n).padStart(6, '0'));

const archiveCache = new Map<string, Promise<JsonFeed | undefined>>();

/** Archive `n` of a feed; undefined if it doesn't exist. Loaded once per page view. */
export function loadArchive(feed: SiteFeed, n: number): Promise<JsonFeed | undefined> {
    const url = archiveUrl(feed, n);
    let p = archiveCache.get(url);
    if (!p) {
        p = getText(url, 'application/feed+json, application/json').then(t => t ? parseJsonFeed(t) : undefined);
        archiveCache.set(url, p);
    }
    return p;
}

/** The item with index `index` (JSON Feed Archives, "Finding an item by index"): in the feed file, else in archive
 *  min(newest, ⌊index / archive size⌋), going down or up from there. Undefined if no file has it. */
export async function findItem(feed: SiteFeed, index: number): Promise<JsonFeedItem | undefined> {
    const has = (items: JsonFeedItem[]) => items.find(i => itemIndex(i) == index);
    const inFeed = has(feed.json.items);
    if (inFeed || !feed.archives)
        return inFeed;
    const {newest, size} = feed.archives;
    let direction = 0;
    for (let n = Math.min(newest, Math.floor(index / size)); n >= 0 && n <= newest; n += direction) {
        const archive = await loadArchive(feed, n);
        if (!archive)
            return undefined;
        const found = has(archive.items);
        if (found)
            return found;
        const indexes = archive.items.map(itemIndex).filter((i): i is number => i != undefined);
        // Every archive's indexes are above those of the one before: lower ones are further down.
        const step = indexes.length && Math.min(...indexes) > index ? -1 : indexes.length && Math.max(...indexes) < index ? 1 : 0;
        if (!step || direction && step != direction)
            return undefined;
        direction = step;
    }
    return undefined;
}

interface HostMetaLink {
    rel?: string;
    href?: string;
    titles?: Record<string, unknown>;
    properties?: Record<string, unknown>;
}

interface HostMeta {
    links?: HostMetaLink[];
    properties?: Record<string, unknown>;
}

/** Whether a visitor's browser can read the feed of a link: not for Restricted Feeds' restricted and
 *  personal feeds, nor for access levels webpup doesn't know. */
function isPublicFeed(link: HostMetaLink): boolean {
    const access = link.properties && typeof link.properties == 'object' ? link.properties[ACCESS_PROP] : undefined;
    return access == undefined || access == 'public' || access == 'optional';
}

/** Whether everybody may read a feed, by its own `_access` (Restricted Feeds). As the RFC demands, every doubt counts as
 *  restricted: an unknown level, or an `_access` that isn't valid. */
export const isPublicFile = (json: JsonFeed) =>
    !('_access' in json) || (json._access as {level?: unknown} | null)?.level == 'public';

/** The domain of a profile link's href: an https origin, without path (but '/'), port, query or fragment. */
function profileLinkDomain(href: string): string | undefined {
    if (!/^https:\/\//i.test(href))
        return undefined;
    try {
        const u = new URL(href);
        return u.pathname == '/' && !u.search && !u.hash && !u.port && !u.username && !u.password ? u.hostname.toLowerCase().replace(/\.$/, '') : undefined;
    } catch {
        return undefined;
    }
}

/** The named links of host-meta.json (Site Profiles "Links"): web links with an http(s) URL and profile links with an
 *  https origin, in one list in their order, each once, at most MAX_LINKS. */
export function profileLinksOf(hostMeta: HostMeta | undefined, language?: string): ProfileLink[] {
    const seen = new Set<string>();
    const links: ProfileLink[] = [];
    for (const l of Array.isArray(hostMeta?.links) ? hostMeta!.links : []) {
        if (links.length >= MAX_LINKS)
            break;
        if ((l?.rel != WEB_LINK_REL && l?.rel != PROFILE_LINK_REL) || typeof l.href != 'string')
            continue;
        const href = l.href.trim();
        const web = l.rel == WEB_LINK_REL;
        const target = web ? (/^https?:\/\/[^\s/]+\S*$/i.test(href) ? href : undefined) : profileLinkDomain(href);
        const key = `${web ? 'web' : 'profile'} ${target}`;
        if (!target || seen.has(key))
            continue;
        seen.add(key);
        const label = titleOfLink(l, language);
        links.push(web ? {kind: 'web', url: target, ...label && {label}} : {kind: 'profile', domain: target, ...label && {label}});
    }
    return links;
}

/** An http(s) URL of this site, without its #fragment; undefined for anything else. */
function ownUrl(url: string | undefined, origin: string): string | undefined {
    const u = httpUrl(url, origin);
    return u && new URL(u).origin == origin ? u.replace(/#.*$/, '') : undefined;
}

/** `circle` or `square`; anything else, and nothing, is the default `rounded`. */
function avatarShapeOf(v: string | undefined): SiteProps['avatarShape'] {
    const shape = v?.toLowerCase();
    return shape == 'circle' || shape == 'square' ? shape : undefined;
}

function propsOf(hm: HostMeta | undefined, origin: string): SiteProps {
    const p = hm?.properties && typeof hm.properties == 'object' ? hm.properties : {};
    const get = (key: string) => typeof p[NS + key] == 'string' ? (p[NS + key] as string).trim() || undefined : undefined;
    return {
        name: get('name'),
        title: get('title'),
        summary: get('summary'),
        avatar: httpUrl(get('avatar'), origin),
        avatarShape: avatarShapeOf(get('avatar-shape')),
        banner: httpUrl(get('banner'), origin),
        themeColor: get('theme-color'),
        language: get('language'),
        footer: ownUrl(get('webpup-footer'), origin),
    };
}

/** A path on this site, like /pups/: other origins are ignored. */
const sitePath = (v: unknown) => typeof v == 'string' && /^\/(?![/\\])/.test(v) ? v : undefined;

function configOf(text: string | undefined): Config {
    let json: any;
    try {
        json = text != undefined ? JSON.parse(text) : undefined;
    } catch {
        console.warn('webpup: webpup-config.json is not valid JSON');
    }
    return {
        embeds: ['on', 'consent', 'off'].includes(json?.embeds) ? json.embeds : 'on',
        themeSelector: text == undefined || json?.['theme-selector'] == true,
        ...sitePath(json?.['owner-link']) && {ownerLink: sitePath(json['owner-link'])},
        ...sitePath(json?.['settings-url']) && {settingsUrl: sitePath(json['settings-url'])},
        ...sitePath(json?.homepage) && {homepage: sitePath(json.homepage)},
        ...json?.['pups-badge'] == true && {pupsBadge: true},
    };
}

/** "imprint" for .../imprint.md: the page's name in URLs. */
const nameOfPage = (url: string) =>
    decodeURIComponent(new URL(url).pathname.split('/').pop() ?? '').replace(/\.(md|markdown|txt)$/i, '')
        .normalize('NFD').replace(/[\u0300-\u036f]/g, '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 64).replace(/-+$/, '') || 'page';

/** A link's title from its `titles` (RFC 7033): in the site's language, else "default", else any. */
function titleOfLink(link: HostMetaLink, language?: string): string | undefined {
    const titles = link.titles && typeof link.titles == 'object' ? link.titles : {};
    const pick = (k: string | undefined) => k && typeof titles[k] == 'string' ? (titles[k] as string).trim() : '';
    return pick(language) || pick('default') || Object.values(titles).find((t): t is string => typeof t == 'string' && !!t.trim())?.trim() || undefined;
}

/** The first heading of a Markdown file, as text. */
export const headingOf = (markdown: string) => /^#{1,6}[ \t]+(.+?)[ \t#]*$/m.exec(markdown)?.[1]?.replace(/[*_`]/g, '').trim() || undefined;

/** The page's title: the link's title, else its first heading, else its name. */
function titleOfPage(link: HostMetaLink, markdown: string, name: string, language?: string): string {
    return titleOfLink(link, language) || headingOf(markdown) || name.replace(/-/g, ' ').replace(/^./, c => c.toUpperCase());
}

const isTrue = (link: HostMetaLink, prop: string) =>
    String(link.properties && typeof link.properties == 'object' ? link.properties[prop] : '').trim().toLowerCase() == 'true';

/** The pages registered in host-meta.json, loaded, and the URL of the one marked as the home page.
 *  Unique names: a second imprint.md is imprint-2. */
async function loadPages(hostMeta: HostMeta | undefined, origin: string, language?: string): Promise<{pages: SitePage[], home?: string}> {
    const links = (Array.isArray(hostMeta?.links) ? hostMeta!.links : []).filter(isPageLink);
    const urls = new Set<string>();
    const found = links.map(link => ({link, url: ownUrl(link.href, origin)}))
        .filter((p): p is {link: HostMetaLink, url: string} => !!p.url && !urls.has(p.url) && !!urls.add(p.url));
    const texts = await Promise.all(found.map(p => getMarkdown(p.url)));
    const names = new Set<string>();
    const pages: SitePage[] = [];
    found.forEach(({link, url}, i) => {
        const markdown = texts[i];
        if (markdown == undefined)
            return;
        let name = nameOfPage(url);
        for (let n = 2; names.has(name); n++)
            name = `${nameOfPage(url).slice(0, 60)}-${n}`;
        names.add(name);
        pages.push({name, url, markdown, title: titleOfPage(link, markdown, nameOfPage(url), language), hidden: isTrue(link, HIDDEN_PROP)});
    });
    return {pages, home: found.find(({link, url}) => isTrue(link, HOMEPAGE_PROP) && pages.some(p => p.url == url))?.url};
}

/** The home page: the configured file (`configured`: its URL and, unless it is a registered page,
 *  its text), else the page marked in host-meta.json. None if the file is missing or empty: then the
 *  main feed is the home page. */
async function homeOf(configured: {url: string, text?: Promise<string | undefined>} | undefined, pages: SitePage[], marked: string | undefined)
    : Promise<SitePage | undefined> {
    const url = configured?.url ?? marked;
    const page = pages.find(p => p.url == url);
    const markdown = page ? page.markdown : await configured?.text;
    if (!url || !markdown?.trim())
        return undefined;
    return page ?? {name: nameOfPage(url), url, markdown, title: headingOf(markdown) ?? 'Home', hidden: true};
}

function parseJson<T>(text: string | undefined): T | undefined {
    try {
        return text ? JSON.parse(text) : undefined;
    } catch {
        return undefined;
    }
}

const FEED_ACCEPT = 'application/feed+json, application/json';

/** Loads everything but the archives, in parallel. */
export async function loadSite(origin = location.origin): Promise<Site> {
    const [hostMetaText, configText, aboutText, followingText, contactText, mainText] = await Promise.all([
        getText(`${origin}/.well-known/host-meta.json`, 'application/json'),
        getText(`${origin}/webpup-config.json`, 'application/json'),
        getMarkdown(`${origin}/.well-known/about.md`),
        getText(`${origin}/.well-known/following.opml`, 'text/x-opml, application/xml;q=0.9'),
        getText(`${origin}/.well-known/contact.vcf`, 'text/vcard, text/plain;q=0.9'),
        getText(`${origin}/feed.json`, FEED_ACCEPT),
    ]);
    const hostMeta = parseJson<HostMeta>(hostMetaText);
    const props = propsOf(hostMeta, origin);
    const pagesLoading = loadPages(hostMeta, origin, props.language);
    const config = configOf(configText);
    // The configured home page loads with the pages, unless it is one of them.
    const homeUrl = config.homepage ? ownUrl(config.homepage, origin) : undefined;
    const registered = (Array.isArray(hostMeta?.links) ? hostMeta!.links : []).some(l => isPageLink(l) && ownUrl(l.href, origin) == homeUrl);
    const configured = homeUrl ? {url: homeUrl, ...!registered && {text: getMarkdown(homeUrl)}} : undefined;
    const footerLoading = props.footer ? getMarkdown(props.footer) : Promise.resolve(undefined);

    // The main feed is at /feed.json, registered or not (PUPS Feeds, Reading); the named feeds come
    // from host-meta.json, with the titles of their links. Feeds that not everybody may read are
    // left out: by a link's property (Restricted Feeds; one of several links is enough), or by the feed's own
    // `_access` (Restricted Feeds), which counts even if the server gave us the file.
    const names = new Set<string>();
    const restricted = new Set<string>();
    const titles = new Map<string, string>();
    // The feeds on other hosts, with the titles of their links.
    const elsewhere = new Map<string, string | undefined>();
    for (const link of Array.isArray(hostMeta?.links) ? hostMeta!.links : [])
        if (link?.rel == FEED_REL && typeof link.href == 'string') {
            const name = feedNameOf(link.href, origin);
            if (name == undefined) {
                const url = isPublicFeed(link) && httpUrl(link.href, origin);
                if (url)
                    elsewhere.set(url, titleOfLink(link, props.language));
                continue;
            }
            if (!isPublicFeed(link)) {
                restricted.add(name);
                continue;
            }
            if (name)
                names.add(name);
            const title = titleOfLink(link, props.language);
            if (title && !titles.has(name))
                titles.set(name, title);
        }
    const named = await Promise.all([...names].filter(n => !restricted.has(n)).map(async name => {
        const url = `${origin}/feed/${name}.json`;
        const text = await getText(url, FEED_ACCEPT);
        const json = text ? parseJsonFeed(text) : undefined;
        if (text && !json)
            console.warn(`webpup: ${url} is not a JSON Feed`);
        return json && {name, url, json};
    }));
    const main = mainText && !restricted.has('') ? parseJsonFeed(mainText) : undefined;
    const feeds = [main && {url: `${origin}/feed.json`, json: main}, ...named]
        .filter((f): f is Omit<SiteFeed, 'archives'> => !!f && isPublicFile(f.json))
        .map(f => {
            const own = httpUrl(f.json.feed_url, origin), followUrl = own && elsewhere.has(own) ? own : undefined;
            const title = titles.get(f.name ?? '') ?? (followUrl && elsewhere.get(followUrl));
            return {...f, ...followUrl && {followUrl}, ...title && {title}, archives: archivesOf(f.json, origin)};
        });

    const about = aboutText != undefined ? parseAbout(aboutText) : undefined;
    const [{pages, home: marked}, footerText] = await Promise.all([pagesLoading, footerLoading]);
    const home = await homeOf(configured, pages, marked);
    const links = profileLinksOf(hostMeta, props.language);
    return {
        origin,
        host: new URL(origin).host,
        config,
        props,
        feeds,
        pages,
        ...links.length && {links},
        ...home && {home},
        footer: props.footer && footerText != undefined ? {url: props.footer, markdown: footerText} : undefined,
        about,
        following: followingText != undefined ? parseOpml(followingText, origin + '/') : undefined,
        contact: contactText != undefined ? parseVcard(contactText) : undefined,
    };
}

export const feedOfRoute = (site: Site, name: string | undefined) => site.feeds.find(f => f.name == name);
