import { cardText, titleIntoBody } from '../src/cardtext';
import type { JsonFeed, JsonFeedAttachment } from '../src/jsonfeed';
import { cardsOf, chooseCaptions, chooseMedium, chooseVersion, fillsFrame, frameHeight, mediaOf, type Medium } from '../src/media';

const O = 'https://tim.example/';
const HLS = 'application/vnd.apple.mpegurl';
const att = (url: string, mime_type: string, title?: string, width?: number, height?: number, more = {}): JsonFeedAttachment =>
    ({url: O + url, mime_type, title, _media: {width, height, ...more}});
const media = (...attachments: JsonFeedAttachment[]) => mediaOf({attachments}, O);
const PORTRAIT = {width: 390, height: 487}, WIDE = {width: 660, height: 371};
const VIDEO = [
    att('p.mp4', 'video/mp4', 'v', 1080, 1920, {silent: true, description: 'Dolphins', captions: [{url: '/de.vtt', language: 'de'}, {url: 'javascript:x'}]}),
    att('l.mp4', 'video/mp4', 'v', 1920, 1080), att('s.m4a', 'audio/mp4', 'v'), att('p.jpg', 'image/jpeg', 'v', 1080, 1920), att('l.jpg', 'image/jpeg', 'v', 1920, 1080),
];

it('cardsOf: only layout "cards"', () => {
    const cards = (_cards: unknown) => cardsOf({_cards} as JsonFeed);
    expect(cards({layout: 'cards', orientation: 'landscape'})).toEqual({orientation: 'landscape'});
    expect(cards({layout: 'cards', orientation: 'up'})).toEqual({orientation: undefined});
    expect([cards({layout: 'list'}), cards({}), cards(undefined), cards(null)]).toEqual([undefined, undefined, undefined, undefined]);
});

describe('mediaOf', () => {
    it('groups attachments by title, in order; untitled ones are media of their own', () => {
        const m = media(...VIDEO.slice(0, 1), att('a.jpg', 'image/jpeg'), ...VIDEO.slice(1), att('b.jpg', 'image/jpeg'), att('c.pdf', 'application/pdf'));
        expect(m.map(x => [x.kind, x.alternates.length, x.thumbnails.length])).toEqual([['video', 3, 2], ['image', 1, 0], ['image', 1, 0]]);
        expect(m[0]).toMatchObject({description: 'Dolphins', silent: true, captions: [{url: O + 'de.vtt', language: 'de'}]});
    });

    it('ignores bad URLs and sizes, and reads streams', () => {
        expect(mediaOf({attachments: [{url: 'javascript:alert(1)', mime_type: 'image/png'}, {mime_type: 'image/png'}, null as any]}, O)).toEqual([]);
        expect(media(att('a.jpg', 'image/jpeg', '1', 99999, 10))[0].alternates[0].width).toBeUndefined();
        expect(media(att('a.m3u8', HLS), att('b.m3u8', HLS, undefined, undefined, undefined, {medium: 'audio'})).map(m => m.kind)).toEqual(['video', 'audio']);
    });

    it('uses the image of an item without media, or as the cover of the first', () => {
        expect(mediaOf({image: '/i.jpg', _image: {alt: 'Alt'}}, O)).toMatchObject([{kind: 'image', alternates: [{url: O + 'i.jpg'}], description: 'Alt'}]);
        expect(mediaOf({image: '/i.jpg', attachments: [att('a.mp3', 'audio/mpeg')]}, O)).toMatchObject([{kind: 'audio', thumbnails: [{url: O + 'i.jpg'}]}]);
        expect(mediaOf({image: '/small.jpg', attachments: [att('a.jpg', 'image/jpeg')]}, O)).toHaveLength(1);
        expect(mediaOf({content_text: 'x'}, O)).toEqual([]);
    });
});

describe('choosing an alternate', () => {
    const v = (url: string, width?: number, height?: number, type?: string) => ({url, width, height, type});

    it('takes the closest shape, then a stream, then the smallest that is large enough', () => {
        const list = [v('p', 1080, 1350), v('ps', 360, 450), v('l', 1920, 1080), v('ls', 640, 360)];
        expect(chooseVersion(list, PORTRAIT, 2)!.url).toBe('p');
        expect(chooseVersion(list, {width: 300, height: 375})!.url).toBe('ps');
        expect(chooseVersion(list, WIDE, 2)!.url).toBe('l');
        expect(chooseVersion([...list, v('stream', 1920, 1080, HLS)], WIDE)!.url).toBe('stream');
        expect(chooseVersion([v('a'), v('b')], WIDE)!.url).toBe('a');
        expect(chooseVersion([], WIDE)).toBeUndefined();
    });

    it('falls back to other videos, then the sound, then the thumbnail', () => {
        const [video] = media(...VIDEO);
        expect(chooseMedium(video, WIDE, () => true)).toMatchObject({alternate: {url: O + 'l.mp4'}, fallbacks: [{url: O + 'p.mp4'}], thumbnail: {url: O + 'l.jpg'}});
        expect(chooseMedium(video, WIDE, a => a.kind == 'audio')).toMatchObject({alternate: {url: O + 's.m4a'}, problem: 'This video can’t be played here.'});
        expect(chooseMedium(video, WIDE, () => false)).toMatchObject({alternate: undefined, thumbnail: {url: O + 'l.jpg'}});
    });

    it('sizes the frame by the tallest medium, and crops only photos of nearly its shape', () => {
        const chosen = media(att('a', 'image/png', '1', 1920, 1080), att('b', 'image/png', '2', 1080, 1440), att('c', 'image/png', '3'), att('d', 'video/mp4', '4', 1080, 1350))
            .map(m => chooseMedium(m, PORTRAIT, () => true));
        expect(frameHeight(chosen.slice(0, 1), 390, 487)).toBe(219);
        expect(frameHeight(chosen.slice(0, 2), 390, 487)).toBe(487);
        expect([frameHeight(chosen.slice(2, 3), 400, 1000), frameHeight(chosen.slice(2, 3), 400, 1000, 'landscape')]).toEqual([500, 225]);
        expect(chosen.map(c => fillsFrame(c, 0.8))).toEqual([false, true, false, false]);
    });

    it('chooses captions by language', () => {
        const m = {captions: [{url: 'en', language: 'en'}, {url: 'de', language: 'de'}]} as Medium;
        expect(['de-AT', 'fr'].map(l => chooseCaptions(m, [l])!.url)).toEqual(['de', 'en']);
    });
});

describe('cardText', () => {
    it('reduces the body to a caption', () => {
        expect(cardText('<h2 class="x">Head</h2><ul><li>One</li><li>Two</li></ul><p><b>b</b> <a href="/x">rel</a> <a href="https://a.example/" target="_blank">abs</a></p><p><img src="x"></p><table><tr><td>t</td></tr></table>', true))
            .toBe('<p>Head</p><p>One</p><p>Two</p><p><strong>b</strong> rel <a href="https://a.example/">abs</a></p>');
    });

    it('removes the multimedia fallback if the card shows the media, and keeps others', () => {
        const html = '<div class="without-extension-multimedia"><p><img src="a.png"></p></div><p>Text</p>';
        expect(cardText(html, true)).toBe('<p>Text</p>');
        expect(cardText(html, false)).toBe(html);
        expect(cardText('<div class="without-extension-actions"><a href="/x">Act</a></div>', true)).toContain('without-extension-actions');
    });

    it('puts the title in front of the text', () => {
        const run = (body: string) => {
            const div = document.createElement('div');
            div.innerHTML = `<h1 class="postTitle">T</h1><div class="postBody">${body}</div>`;
            titleIntoBody([...div.children] as HTMLElement[]);
            return div.querySelector('.postBody')!.innerHTML;
        };
        const title = '<strong class="wp-card-title">T</strong>';
        expect(run('<p>x</p>')).toBe(`<p>${title} x</p>`);
        expect(run('x')).toBe(`${title} x`);
        expect(run('')).toBe(`<p>${title}</p>`);
    });
});
