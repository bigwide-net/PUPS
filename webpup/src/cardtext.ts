// The text of a card (RFC-14 "A card"): the item's body reduced to what a caption needs, Comment HTML (RFC-5) with
// p, br, strong, em, s, a, code, pre, q and blockquote. Other elements are reduced to their text; images, media, embeds
// and tables are left out. postviewer sanitizes the result as usual. Works like Downread's card-text.ts.
import { newHtml } from '@lib/postviewer/src/dom';

/** Elements that stay, without attributes (`a` keeps its `href`). */
const KEPT = new Set(['p', 'br', 'strong', 'em', 's', 'a', 'code', 'pre', 'q', 'blockquote']);
const ALIASES: Record<string, string> = {b: 'strong', i: 'em', del: 's', strike: 's', kbd: 'code', samp: 'code', tt: 'code'};
/** Left out with their content. */
const DROPPED = new Set(['img', 'picture', 'video', 'audio', 'source', 'track', 'iframe', 'embed', 'object', 'table', 'svg', 'math',
    'canvas', 'map', 'script', 'style', 'template', 'noscript', 'form', 'input', 'button', 'select', 'textarea', 'hr']);
/** Blocks whose words become a paragraph. */
const PARAGRAPHS = new Set(['h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'li', 'dt', 'dd', 'figcaption', 'summary', 'address']);

/** RFC-5's rules for links: absolute http(s), at most 512 characters, link text at most 120. */
function linkHref(a: Element): string | undefined {
    const href = a.getAttribute('href')?.trim() ?? '';
    return href.length <= 512 && /^https?:\/\/[^/\s]/i.test(href) && a.textContent!.length <= 120 ? href : undefined;
}

function reduce(parent: ParentNode & Node, inLink = false, keep?: (e: Element) => boolean): void {
    for (const child of [...parent.childNodes]) {
        if (child.nodeType == Node.COMMENT_NODE)
            child.remove();
        if (!(child instanceof Element) || keep?.(child))
            continue;
        const name = child.localName.toLowerCase();
        const tag = ALIASES[name] ?? name;
        if (DROPPED.has(tag)) {
            child.remove();
            continue;
        }
        const href = tag == 'a' && !inLink ? linkHref(child) : undefined;
        reduce(child, inLink || tag == 'a');
        const reduced = tag == 'a' ? href && 'a'
            : KEPT.has(tag) ? tag
            : PARAGRAPHS.has(tag) && !child.querySelector('p, pre, blockquote') ? 'p' : undefined;
        child.replaceWith(...reduced ? [newHtml(reduced, {href}, [...child.childNodes])] : child.childNodes);
    }
}

/** The card text of `html`. `hasMedia`: the card shows the item's media, so their fallback HTML (RFC-8) goes; the
 *  fallbacks of other extensions stay as they are. */
export function cardText(html: string, hasMedia: boolean): string {
    const template = document.createElement('template');
    template.innerHTML = html;
    const root = template.content;
    if (hasMedia)
        root.querySelectorAll('.without-extension-multimedia').forEach(e => e.remove());
    reduce(root, false, e => e.parentNode == root && [...e.classList].some(c => c.startsWith('without-extension-')));
    // Paragraphs that held only an image are empty now.
    root.querySelectorAll('p').forEach(p => !p.textContent!.trim() && !p.closest('[class]') && p.remove());
    return template.innerHTML.trim();
}

/** Puts the title of a card in bold in front of its text, instead of a heading above the media. */
export function titleIntoBody(parts: HTMLElement[]): void {
    const i = parts.findIndex(p => p.matches('.postTitle'));
    const body = parts.find(p => p.matches('.postBody'));
    if (i < 0 || !body)
        return;
    const title = newHtml('strong', {class: 'wp-card-title'}, [...parts.splice(i, 1)[0].childNodes]);
    const first = [...body.childNodes].find(n => n.nodeType != Node.TEXT_NODE || n.textContent!.trim());
    if (first instanceof HTMLElement && first.matches('p'))
        first.prepend(title, ' ');
    else if (first?.nodeType == Node.TEXT_NODE)
        first.before(title, ' ');
    else
        body.prepend(newHtml('p', {}, title));
}
