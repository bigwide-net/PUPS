// The media of a card feed's posts (Card Feeds "Multimedia"): an item's photos, videos and audio clips from its
// attachments, and which alternate of each fits the box it is shown in ("Choosing an alternate"). No DOM: the
// gallery that shows them is gallery.ts. Works like Downread's multimedia.ts and card-media.ts.
import type { JsonFeed, JsonFeedAttachment, JsonFeedItem } from './jsonfeed';

const KINDS = ['image', 'video', 'audio'] as const;
export type MediaKind = typeof KINDS[number];
const ORIENTATIONS = ['portrait', 'landscape'] as const;
export type Orientation = typeof ORIENTATIONS[number];

/** An image, or with a kind one version of a medium. The size is there only if both numbers are valid. */
export interface MediaImage {
    url: string;
    width?: number;
    height?: number;
}

export interface MediaAlternate extends MediaImage {
    kind: MediaKind;
    /** The MIME type, if the feed gives one. */
    type?: string;
}

export interface MediaCaption {
    url: string;
    language?: string;
    label?: string;
}

/** A medium with a video alternate is a video (its audio alternates are sound-only versions), one with audio and no
 *  video an audio clip, any other a photo. */
export interface Medium {
    kind: MediaKind;
    /** The default first; a video's videos before its sound-only versions. Never empty. */
    alternates: MediaAlternate[];
    /** A video's poster, an audio clip's cover. */
    thumbnails: MediaImage[];
    /** Alt text. */
    description?: string;
    silent: boolean;
    captions: MediaCaption[];
}

/** The area a medium is shown in, in CSS pixels. */
export interface Box {
    width: number;
    height: number;
}

/** Card Feeds: readers show at least 20 media per item, and ignore sizes above 16384. */
const MAX_MEDIA = 20, MAX_SIZE = 16384;

const str = (v: unknown) => typeof v == 'string' && v.trim() ? v.trim() : undefined;

/** The card hint of a feed that is meant to be shown as cards; undefined for all others (`list`, no hint). */
export function cardsOf(feed: JsonFeed): {orientation?: Orientation} | undefined {
    const {layout, orientation} = feed._cards ?? {};
    return layout == 'cards' ? {orientation: ORIENTATIONS.find(o => o == orientation)} : undefined;
}

/* ---------- Reading attachments ---------- */

const STREAM = /^(application|audio)\/(vnd\.apple\.mpegurl|x-mpegurl|mpegurl)\b|^application\/dash\+xml\b/i;
const isStream = (a: {type?: string}) => STREAM.test(a.type ?? '');

/** What an attachment is: the MIME type decides, except for streams, where `medium` tells an audio playlist. */
function kindOf(a: JsonFeedAttachment): MediaKind | undefined {
    const type = str(a.mime_type)?.toLowerCase();
    const known = (v: unknown) => KINDS.find(k => k == v);
    if (isStream({type}))
        return a._media?.medium == 'audio' ? 'audio' : 'video';
    return type ? known(type.split('/')[0]) : known(a._media?.medium);
}

/** Whether an attachment is one of the item's media; others (a PDF) are listed as downloads. */
export const isMedia = (a: JsonFeedAttachment) => !!kindOf(a);

function httpUrl(url: unknown, base: string): string | undefined {
    try {
        const u = new URL(str(url) ?? '', base);
        return str(url) && /^https?:$/.test(u.protocol) ? u.href : undefined;
    } catch {
        return undefined;
    }
}

const isSize = (n: unknown): n is number => Number.isInteger(n) && (n as number) > 0 && (n as number) <= MAX_SIZE;

function captionsOf(list: unknown, base: string): MediaCaption[] {
    return (Array.isArray(list) ? list : []).flatMap(c => {
        const url = httpUrl(c?.url, base);
        return url ? [{url, language: str(c.language), label: str(c.label)}] : [];
    });
}

/** One medium from the attachments of one title, in the feed's order. */
function mediumOf(group: JsonFeedAttachment[], base: string): Medium | undefined {
    const all = group.flatMap((a): (MediaAlternate & {silent: boolean})[] => {
        const url = httpUrl(a.url, base), kind = kindOf(a), {width, height, silent} = a._media ?? {};
        return url && kind ? [{url, kind, type: str(a.mime_type), silent: silent == true, ...isSize(width) && isSize(height) && {width, height}}] : [];
    });
    if (!all.length)
        return undefined;
    const of = (kind: MediaKind) => all.filter(a => a.kind == kind);
    const [images, videos, audios] = [of('image'), of('video'), of('audio')];
    const kind = videos.length ? 'video' : audios.length ? 'audio' : 'image';
    return {
        kind,
        alternates: kind == 'image' ? images : [...videos, ...audios],
        thumbnails: kind == 'image' ? [] : images,
        description: group.map(a => str(a._media?.description)).find(Boolean),
        silent: !!videos[0]?.silent,
        captions: captionsOf(group.find(a => Array.isArray(a._media?.captions))?._media?.captions, base),
    };
}

/** The media of an item, in order: attachments with the same title are alternates of one medium, one without a title is
 *  a medium of its own. An item without media attachments has its `image`, if any. */
export function mediaOf(item: JsonFeedItem, base: string): Medium[] {
    const groups = new Map<unknown, JsonFeedAttachment[]>();
    for (const a of Array.isArray(item.attachments) ? item.attachments : [])
        if (a && kindOf(a)) {
            const key = typeof a.title == 'string' ? a.title : a;
            groups.set(key, [...groups.get(key) ?? [], a]);
        }
    const media = [...groups.values()].map(g => mediumOf(g, base)).filter((m): m is Medium => !!m).slice(0, MAX_MEDIA);
    const url = httpUrl(item.image, base);
    if (!media.length)
        return url ? [{kind: 'image', alternates: [{url, kind: 'image'}], thumbnails: [], description: str(item._image?.alt), silent: false, captions: []}] : [];
    // The item's image is a thumbnail of the first medium (Card Feeds "The item's image").
    if (url && media[0].kind != 'image' && !media[0].thumbnails.length)
        media[0].thumbnails = [{url}];
    return media;
}

/* ---------- Choosing an alternate ---------- */

const aspectOf = (x?: MediaImage) => x?.width && x.height ? x.width / x.height : undefined;

/** The version that fits the box: the closest aspect ratio, a stream before files, then the smallest file that is at
 *  least as large as the box in device pixels, else the largest. Without sizes, the default. */
export function chooseVersion<T extends MediaImage & {type?: string}>(versions: T[], box: Box, dpr = 1): T | undefined {
    const sized = versions.filter(aspectOf);
    if (!sized.length)
        return versions[0];
    const distance = (v: T) => Math.abs(Math.log(aspectOf(v)! / (box.width / box.height)));
    const best = Math.min(...sized.map(distance));
    // Within 2% is the same aspect ratio: 1080×1920 and 1088×1920 are both 9:16.
    const closest = sized.filter(v => distance(v) <= best + 0.02);
    const needed = Math.min(box.width, box.height * aspectOf(closest[0])!) * dpr;
    const large = closest.filter(v => v.width! >= needed);
    return closest.find(isStream)
        ?? (large.length ? large.reduce((a, b) => b.width! < a.width! ? b : a) : closest.reduce((a, b) => b.width! > a.width! ? b : a));
}

/** What a slide of the gallery shows for a medium. */
export interface ChosenMedium {
    medium: Medium;
    /** Undefined if the browser can play none. */
    alternate?: MediaAlternate;
    /** Others to try when the chosen one can't be loaded. */
    fallbacks: MediaAlternate[];
    thumbnail?: MediaImage;
    /** Shown over the thumbnail: why the medium isn't shown as it is. */
    problem?: string;
}

/** The alternate of a medium for the box. A video that the browser can't play is its sound-only version with the
 *  thumbnail and a note, else only those. */
export function chooseMedium(medium: Medium, box: Box, canPlay: (a: MediaAlternate) => boolean, dpr = 1): ChosenMedium {
    const {kind, alternates} = medium;
    const thumbnail = chooseVersion(medium.thumbnails, box, dpr);
    const candidates = alternates.filter(a => a.kind == kind && (kind == 'image' || canPlay(a)));
    const alternate = chooseVersion(candidates, box, dpr);
    if (alternate)
        return {medium, alternate, fallbacks: candidates.filter(c => c != alternate), thumbnail};
    return {medium, alternate: alternates.find(a => a.kind == 'audio' && canPlay(a)), fallbacks: [], thumbnail,
        problem: `This ${kind == 'video' ? 'video' : 'audio clip'} can’t be played here.`};
}

/** The shape of what a slide shows: its photo or video, else its thumbnail. */
const shownAspect = ({alternate, thumbnail}: ChosenMedium) => alternate?.kind != 'audio' && aspectOf(alternate) || aspectOf(thumbnail);

/** The height of the gallery for a column of this width: as tall as its tallest medium, up to `maxHeight`. Media of
 *  unknown shape count as 16:9 in a landscape feed, else as 4:5. */
export function frameHeight(chosen: ChosenMedium[], width: number, maxHeight: number, orientation?: Orientation): number {
    const unknown = orientation == 'landscape' ? 16 / 9 : 4 / 5;
    return Math.round(Math.min(maxHeight, Math.max(...chosen.map(c => width / (shownAspect(c) || unknown)))));
}

/** Whether a medium fills the frame: a photo of nearly its shape, which loses at most 12%. All others show whole. */
export function fillsFrame(c: ChosenMedium, frameAspect: number): boolean {
    const aspect = shownAspect(c);
    return c.medium.kind == 'image' && !!aspect && 1 - Math.min(aspect, frameAspect) / Math.max(aspect, frameAspect) <= 0.12;
}

/** The captions in the visitor's language, else the first. */
export function chooseCaptions({captions}: Medium, languages: readonly string[] = navigator.languages): MediaCaption | undefined {
    const wanted = languages.map(l => l.toLowerCase());
    const base = (l: string) => l.split('-')[0];
    return captions.find(c => c.language && wanted.includes(c.language.toLowerCase()))
        ?? captions.find(c => c.language && wanted.some(w => base(w) == base(c.language!.toLowerCase())))
        ?? captions[0];
}
