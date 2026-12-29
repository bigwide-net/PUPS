// The media of a card feed's post (Card Feeds) as a gallery to swipe through, like Downread's (media-gallery.ts) but
// without its full-screen mode: one medium per slide, dots below, arrows where there is a mouse, arrow keys.
//
// Videos start by themselves, muted, with captions while the sound is off, and without visible controls: a tap pauses,
// a sound button shows on hover or after a tap. When a video or audio clip ends, the next medium follows, after the
// last the first. Photos stay until the visitor swipes. Only the gallery mostly in view plays, and only while the page
// is visible. With reduced motion or data saving, nothing starts without a tap.
import { addHtml, newHtml, newSvg } from '@lib/postviewer/src/dom';
import { chooseCaptions, chooseMedium, fillsFrame, frameHeight, type Box, type ChosenMedium, type MediaAlternate, type Medium, type Orientation } from './media';

/** More media than this get a counter ("3 / 12") instead of dots. */
const MAX_DOTS = 10;
/** How long the sound button stays after a tap. */
const CONTROLS_MS = 2500;
/** The share of a gallery that must be in view for it to play. */
const PLAY_RATIO = 0.6;
/** How long a gallery is out of view before its videos are unloaded. */
const UNLOAD_MS = 2000;

/* ---------- Icons ---------- */

const svg = (size: number, d: string, attrs = {}) => newSvg('svg', {width: size, height: size, viewBox: '0 0 16 16', fill: 'none', 'aria-hidden': 'true'},
    newSvg('path', {d, stroke: 'currentColor', 'stroke-width': '1.5', 'stroke-linecap': 'round', 'stroke-linejoin': 'round', ...attrs}));
const playIcon = () => svg(30, 'M5 3.2 L13 8 L5 12.8 Z', {fill: 'currentColor'});
const pauseIcon = () => svg(30, 'M5.5 4 V12 M10.5 4 V12', {'stroke-width': '3'});
const speakerIcon = (muted: boolean) => svg(18, 'M2.5 6 H5 L8.5 3 V13 L5 10 H2.5 Z' + (muted ? ' M11 6 L14.5 9.5 M14.5 6 L11 9.5' : ' M11 5.5 Q12.8 8 11 10.5 M12.8 3.8 Q15.8 8 12.8 12.2'));

/* ---------- Playing ---------- */

const SOUND_KEY = 'webpup.sound';
/** Switched on by the visitor, remembered for the session. */
let soundOn = (() => {
    try {
        return sessionStorage.getItem(SOUND_KEY) == '1';
    } catch {
        return false;
    }
})();

function setSound(on: boolean): void {
    soundOn = on;
    try {
        sessionStorage.setItem(SOUND_KEY, on ? '1' : '0');
    } catch { /* for this page view only */ }
    galleries.forEach(g => g.soundChanged());
}

const noAutoplay = () => !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    || !!(navigator as Navigator & {connection?: {saveData?: boolean}}).connection?.saveData;

let probe: HTMLVideoElement | undefined;
/** Whether the browser plays an alternate by itself: HLS where it is built in, not with a library. Without a type, the
 *  element finds out. */
const canPlay = (a: MediaAlternate) => !a.type || !!(probe ??= document.createElement('video')).canPlayType(a.type);

interface Gallery {
    setActive(active: boolean): void;
    setVisible(visible: boolean): void;
    soundChanged(): void;
}

const galleries = new Map<Element, Gallery>();
/** How much of each gallery is in view. */
const ratios = new Map<Element, number>();
let observer: IntersectionObserver | undefined;

/** Lets the gallery mostly in view play and stops the others. Forgets those of pages that were left. */
function pickActive(): void {
    let best: Element | undefined;
    for (const [root, gallery] of galleries) {
        const ratio = ratios.get(root) ?? 0;
        if (!root.isConnected) {
            gallery.setActive(false);
            gallery.setVisible(false);
            galleries.delete(root);
            ratios.delete(root);
            observer?.unobserve(root);
        } else if (ratio >= PLAY_RATIO && (!best || ratio > ratios.get(best)!))
            best = root;
    }
    galleries.forEach((g, root) => g.setActive(root == best && document.visibilityState == 'visible'));
}

function register(root: Element, gallery: Gallery): void {
    if (!observer) {
        observer = new IntersectionObserver(entries => {
            for (const e of entries) {
                ratios.set(e.target, e.isIntersecting ? e.intersectionRatio : 0);
                galleries.get(e.target)?.setVisible(e.isIntersecting);
            }
            pickActive();
        }, {threshold: [0, 0.3, PLAY_RATIO, 0.8, 1]});
        document.addEventListener('visibilitychange', pickActive);
    }
    galleries.set(root, gallery);
    observer.observe(root);
}

/* ---------- Slides ---------- */

interface Slide {
    el: HTMLElement;
    chosen: ChosenMedium;
    /** The video or audio element, for media that play. */
    media?: HTMLMediaElement;
    /** Sets its source, if it has none yet; `unload` removes it. */
    load?: () => void;
    unload?: () => void;
}

const image = (url: string, alt: string, cls: string, first: boolean) =>
    newHtml('img', {src: url, alt, class: cls, decoding: 'async', loading: first ? 'eager' : 'lazy', draggable: 'false'});

function createSlide(chosen: ChosenMedium, first: boolean, frameAspect: number, onEnded: () => void): Slide {
    const {medium, alternate, thumbnail, problem} = chosen;
    const alt = medium.description ?? '';
    const fit = `wp-gallery-media${fillsFrame(chosen, frameAspect) ? ' wp-gallery-fill' : ''}`;
    const el = newHtml('div', {class: 'wp-gallery-slide', role: 'group', 'aria-roledescription': 'slide'});
    const note = (text: string) => addHtml(el, 'div', {class: 'wp-gallery-note'}, text);

    // A blurred copy behind a photo or video that doesn't fill the frame, instead of bars.
    const behind = thumbnail ?? (medium.kind == 'image' ? alternate : undefined);
    if (behind && medium.kind != 'audio' && !fillsFrame(chosen, frameAspect))
        el.appendChild(image(behind.url, '', 'wp-gallery-backdrop', first)).setAttribute('aria-hidden', 'true');
    if (medium.kind == 'image') {
        el.appendChild(image(alternate!.url, alt, fit, first));
        return {el, chosen};
    }

    // An audio clip, a video's sound or a video that can't be played: the cover.
    const isVideo = alternate?.kind == 'video';
    if (!isVideo && thumbnail)
        el.appendChild(image(thumbnail.url, alt, `wp-gallery-media${medium.kind == 'audio' ? ' wp-gallery-fill' : ''}`, first));
    if (problem)
        note(problem);
    if (!alternate)
        return {el, chosen};

    const media = newHtml(alternate.kind, {preload: 'none', 'aria-label': alt || undefined,
        ...isVideo && {class: fit, playsinline: '', disablepictureinpicture: '', disableremoteplayback: '', poster: thumbnail?.url}}) as HTMLMediaElement;
    el.appendChild(media);
    const captions = isVideo ? chooseCaptions(medium) : undefined;
    if (captions) {
        // Captions of another origin are only loaded if the video is loaded with CORS, too.
        media.crossOrigin = 'anonymous';
        addHtml(media, 'track', {kind: 'captions', src: captions.url, srclang: captions.language, label: captions.label ?? captions.language ?? 'Captions'});
    }
    if (!isVideo) {
        const progress = newHtml('div');
        addHtml(el, 'div', {class: 'wp-gallery-progress'}, progress);
        media.addEventListener('timeupdate', () => progress.style.width = `${media.currentTime / (media.duration || 1) * 100}%`);
    }

    const candidates = [alternate, ...chosen.fallbacks];
    let tried = 0;
    const tryNext = () => {
        const next = candidates[tried++];
        if (next)
            media.src = next.url;
        else
            note(`This ${isVideo ? 'video' : 'audio clip'} could not be loaded.`);
    };
    media.addEventListener('error', () => {
        // Plain files needn't allow CORS (Card Feeds): once more without it, and so without captions.
        if (media.crossOrigin != null) {
            media.removeAttribute('crossorigin');
            media.querySelector('track')?.remove();
            tried--;
        }
        const wasLast = tried >= candidates.length;
        tryNext();
        if (!wasLast)
            media.play()?.catch(() => { /* the visitor taps */ });
    });
    media.addEventListener('ended', onEnded);
    return {
        el, chosen, media,
        load: () => {
            if (!tried)
                tryNext();
        },
        unload: () => {
            // One that failed stays as it is, with its note.
            if (!tried || tried > candidates.length)
                return;
            tried = 0;
            media.removeAttribute('src');
            media.load();
        },
    };
}

/* ---------- The gallery ---------- */

/** The column the gallery will be shown in; it isn't in the page yet. */
function estimatedBox(): Box {
    const width = Math.min(innerWidth, 700);
    return {width, height: Math.min(width * 5 / 4, innerHeight * 0.75)};
}

/** The gallery of a post's media (at least one). A `.postMedia` element, as postviewer's createPostParts expects of a
 *  media player. `orientation`: the feed's, for media of unknown shape. */
export function createGallery(media: Medium[], orientation?: Orientation): HTMLElement {
    const box = estimatedBox();
    const chosen = media.map(m => chooseMedium(m, box, canPlay, devicePixelRatio || 1));
    const height = frameHeight(chosen, box.width, box.height, orientation);
    const many = media.length > 1;
    const root = newHtml('div', {class: 'postMedia wp-gallery', role: 'region', 'aria-roledescription': 'carousel',
        'aria-label': many ? `${media.length} photos, videos or audio clips` : {image: 'Photo', video: 'Video', audio: 'Audio clip'}[media[0].kind],
        style: {aspectRatio: `${box.width} / ${height}`}});

    let index = 0;
    let active = false;
    /** Paused by a tap, until the next one or another slide. */
    let paused = false;
    /** Started by a tap, where nothing starts by itself. */
    let tapped = false;
    let controlsTimer: number | undefined, unloadTimer: number | undefined, scrollTimer: number | undefined;

    const slides = chosen.map((c, i) => createSlide(c, !i, box.width / height, () => {
        if (i == index)
            many ? goTo(index + 1) : play();
    }));
    const viewport = addHtml(root, 'div', {class: 'wp-gallery-viewport', tabindex: '0'}, slides.map(s => s.el));
    const center = addHtml(root, 'div', {class: 'wp-gallery-center', 'aria-hidden': 'true'});
    const sound = addHtml(root, 'button', {type: 'button', class: 'wp-gallery-sound'});

    const arrow = (step: number, label: string, d: string) =>
        addHtml(root, 'button', {type: 'button', class: `wp-gallery-arrow wp-gallery-${label.toLowerCase()}`, title: label, 'aria-label': label}, newHtml('span', {}, svg(18, d)))
            .addEventListener('click', () => goTo(index + step));
    let dots: HTMLElement[] = [];
    let counter: HTMLElement | undefined;
    if (many) {
        arrow(-1, 'Previous', 'M10 3.5 L5.5 8 L10 12.5');
        arrow(1, 'Next', 'M6 3.5 L10.5 8 L6 12.5');
        if (media.length <= MAX_DOTS) {
            dots = media.map(() => newHtml('span'));
            addHtml(root, 'div', {class: 'wp-gallery-dots', 'aria-hidden': 'true'}, dots);
        } else
            counter = addHtml(root, 'div', {class: 'wp-gallery-counter'});
    }

    /** Sound only starts by itself once the visitor has switched it on. */
    const waits = () => paused || !tapped && (noAutoplay() || slides[index].chosen.alternate?.kind == 'audio' && !soundOn);

    function update(): void {
        const {media: m, chosen: {medium}} = slides[index];
        root.classList.toggle('wp-gallery-waiting', !!m && waits());
        root.classList.toggle('wp-gallery-plays', !!m);
        center.replaceChildren(waits() ? playIcon() : pauseIcon());
        sound.hidden = !m || medium.silent;
        sound.title = soundOn ? 'Sound off' : 'Sound on';
        sound.setAttribute('aria-label', sound.title);
        sound.replaceChildren(speakerIcon(!soundOn));
    }

    function applySound({media: m, chosen: {medium}}: Slide): void {
        if (!m)
            return;
        m.muted = !soundOn || medium.silent;
        for (const t of m.textTracks ?? [])
            t.mode = m.muted ? 'showing' : 'hidden';
    }

    function play(): void {
        const slide = slides[index], m = slide.media;
        if (!m || !active || waits())
            return;
        applySound(slide);
        m.loop = !many;
        slide.load!();
        m.play()?.catch(e => {
            // The browser wants a tap first, e.g. for sound after a reload.
            if (e?.name == 'NotAllowedError' && slide == slides[index]) {
                paused = true;
                update();
            }
        });
    }

    const pauseAll = () => slides.forEach(s => s.media?.pause());

    function show(i: number): void {
        pauseAll();
        index = i;
        paused = tapped = false;
        dots.forEach((d, j) => d.classList.toggle('wp-current-dot', j == i));
        if (counter)
            counter.textContent = `${i + 1} / ${media.length}`;
        slides.forEach((s, j) => s.el.setAttribute('aria-hidden', String(j != i)));
        update();
        play();
    }

    function goTo(i: number): void {
        const target = (i + slides.length) % slides.length;
        viewport.scrollTo({left: target * viewport.clientWidth, behavior: noAutoplay() ? 'auto' : 'smooth'});
        show(target);
    }

    /** A tap, or Space or Enter: pauses or plays. */
    function toggle(): void {
        const {media: m, chosen: {alternate}} = slides[index];
        if (!m)
            return;
        if (waits()) {
            paused = false;
            tapped = true;
            // Whoever starts an audio clip wants to hear it.
            if (alternate!.kind == 'audio' && !soundOn)
                setSound(true);
            play();
        } else {
            paused = true;
            m.pause();
        }
        update();
        root.classList.add('wp-gallery-controls');
        clearTimeout(controlsTimer);
        controlsTimer = window.setTimeout(() => root.classList.remove('wp-gallery-controls'), CONTROLS_MS);
    }

    sound.addEventListener('click', () => {
        setSound(!soundOn);
        play();
    });
    viewport.addEventListener('click', toggle);
    viewport.addEventListener('keydown', e => {
        const step = {ArrowLeft: -1, ArrowRight: 1}[e.key];
        if (e.altKey || e.ctrlKey || e.metaKey || !(step ? many : (e.key == ' ' || e.key == 'Enter') && slides[index].media))
            return;
        e.preventDefault();
        step ? goTo(index + step) : toggle();
    });
    // Swiping: the slide that snapped into place.
    viewport.addEventListener('scroll', () => {
        clearTimeout(scrollTimer);
        scrollTimer = window.setTimeout(() => {
            const i = Math.round(viewport.scrollLeft / (viewport.clientWidth || 1));
            if (i != index && slides[i])
                show(i);
        }, 80);
    }, {passive: true});

    show(0);
    register(root, {
        setActive(on) {
            if (on == active)
                return;
            active = on;
            on ? play() : pauseAll();
        },
        setVisible(visible) {
            clearTimeout(unloadTimer);
            if (!visible)
                unloadTimer = window.setTimeout(() => slides.forEach(s => s.unload?.()), UNLOAD_MS);
        },
        soundChanged() {
            slides.forEach(applySound);
            update();
        },
    });
    return root;
}
