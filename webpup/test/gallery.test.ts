import type { Site, SiteFeed } from '../src/data';
import { createGallery } from '../src/gallery';
import type { JsonFeedItem } from '../src/jsonfeed';
import { mediaOf } from '../src/media';
import { createConsent } from '../src/posts';
import { renderPage } from '../src/view';

const O = 'https://tim.example';
const photo = (n: string) => ({url: `${O}/${n}.jpg`, mime_type: 'image/jpeg', title: n, _media: {width: 1080, height: 1350, description: `Photo ${n}`}});
const video = {url: `${O}/v.mp4`, mime_type: 'video/mp4', title: 'v'};
const audio = {url: `${O}/a.mp3`, mime_type: 'audio/mpeg', title: 'a'};

let observe: (entries: object[]) => void;
let playing: Set<HTMLMediaElement>;
beforeAll(() => {
    (globalThis as any).IntersectionObserver = class {
        constructor(cb: typeof observe) { observe = cb; }
        observe() {}
        unobserve() {}
    };
    Element.prototype.scrollTo = () => {};
    HTMLMediaElement.prototype.load = () => {};
    HTMLMediaElement.prototype.canPlayType = () => 'maybe';
    HTMLMediaElement.prototype.play = function () { playing.add(this); return Promise.resolve(); };
    HTMLMediaElement.prototype.pause = function () { playing.delete(this); };
});
beforeEach(() => { playing = new Set(); document.body.replaceChildren(); });

function gallery(...attachments: object[]) {
    const root = createGallery(mediaOf({attachments}, O));
    document.body.append(root);
    return {root, view: (ratio: number) => observe([{target: root, isIntersecting: !!ratio, intersectionRatio: ratio}]),
        click: (sel: string) => root.querySelector<HTMLElement>(sel)!.click(),
        current: () => [...root.querySelectorAll('.wp-gallery-dots span')].findIndex(d => d.classList.contains('wp-current-dot'))};
}

it('moves between media with arrows and keys, around the ends', () => {
    const g = gallery(photo('1'), photo('2'), photo('3'));
    g.click('.wp-gallery-next');
    expect(g.current()).toBe(1);
    g.root.querySelector('.wp-gallery-viewport')!.dispatchEvent(new KeyboardEvent('keydown', {key: 'ArrowRight'}));
    expect(g.current()).toBe(2);
    g.click('.wp-gallery-next');
    g.click('.wp-gallery-previous');
    expect(g.current()).toBe(2);
});

it('has no arrows or dots for one medium, and a counter for many', () => {
    expect(gallery(photo('1')).root.querySelector('.wp-gallery-arrow, .wp-gallery-dots, .wp-gallery-counter')).toBeNull();
    expect(gallery(...Array.from({length: 12}, (_, i) => photo(String(i)))).root.querySelector('.wp-gallery-counter')!.textContent).toBe('1 / 12');
});

it('plays a video, muted, only while it is in view; a tap pauses it', () => {
    const g = gallery(video);
    const el = g.root.querySelector('video')!;
    expect(el.getAttribute('src')).toBeNull();
    g.view(0.3);
    expect(playing.size).toBe(0);
    g.view(1);
    expect([playing.has(el), el.muted, el.src]).toEqual([true, true, video.url]);
    g.click('.wp-gallery-viewport');
    expect([playing.size, g.root.classList.contains('wp-gallery-waiting')]).toEqual([0, true]);
    g.click('.wp-gallery-viewport');
    expect(playing.has(el)).toBe(true);
    g.view(0);
    expect(playing.size).toBe(0);
});

it('plays only the gallery that is mostly in view', () => {
    const [a, b] = [gallery(video), gallery(video)];
    a.view(1);
    a.view(0.7);
    b.view(1);
    expect([...playing]).toEqual([b.root.querySelector('video')]);
});

it('goes on after a video, and an audio clip waits for a tap, which switches the sound on', () => {
    const g = gallery(video, audio);
    g.view(1);
    g.root.querySelector('video')!.dispatchEvent(new Event('ended'));
    expect([g.current(), playing.size]).toEqual([1, 0]);
    g.click('.wp-gallery-viewport');
    const el = g.root.querySelector('audio')!;
    expect([playing.has(el), el.muted]).toEqual([true, false]);
});

describe('a card feed\'s page', () => {
    const render = (_cards: object | undefined, item: JsonFeedItem) => {
        const feed: SiteFeed = {name: 'pics', url: `${O}/feed/pics.json`, json: {version: 'https://jsonfeed.org/version/1.1', title: 'Pics', items: [item], _cards}};
        const site: Site = {origin: O, host: 'tim.example', config: {embeds: 'on', themeSelector: false}, props: {}, feeds: [feed], pages: []};
        const app = document.createElement('div');
        renderPage(app, site, {page: 'feed', feed: 'pics'}, {site, consent: createConsent('on')}, () => {});
        return app.querySelector('.postCard')!;
    };
    const item = {id: '1', title: 'Two', image: photo('1').url, attachments: [photo('1'), photo('2'), {url: `${O}/x.pdf`, mime_type: 'application/pdf'}],
        content_html: `<div class="without-extension-multimedia"><img src="${photo('1').url}"><img src="${photo('2').url}"></div><p>Text</p>`};

    it('shows a gallery, then the title and the text, and other files as downloads', () => {
        const card = render({layout: 'cards'}, item);
        expect([...card.querySelectorAll('img:not(.wp-gallery-backdrop)')].map(i => i.getAttribute('alt'))).toEqual(['Photo 1', 'Photo 2']);
        expect(card.querySelector('.postTitle, .postImage')).toBeNull();
        expect(card.querySelector('.postBody')!.textContent).toBe('Two Text');
        expect(card.querySelectorAll('.wp-attachments li')).toHaveLength(1);
    });

    it('shows a post without media as text', () => {
        const card = render({layout: 'cards'}, {id: '2', content_html: '<p>Only text</p>'});
        expect([card.querySelector('.wp-gallery'), card.querySelector('.postBody')!.textContent]).toEqual([null, 'Only text']);
    });

    it.each([undefined, {layout: 'list'}])('is a regular feed with %j', cards => {
        const card = render(cards, item);
        expect([card.querySelector('.wp-gallery'), card.querySelector('.postTitle')!.textContent]).toEqual([null, 'Two']);
    });
});
