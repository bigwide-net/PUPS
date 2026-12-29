// Share counts (Sharing and Linking): `_shares.count`, how often other posts shared, quoted or linked a post, shown
// with its actions like the reactions (reactions.ts): a chip with a share icon and the count. A capped count, such as
// "100+" (Feed Submissions, Capped counts), is shown as it is.
import { newHtml, newSvg } from '@lib/postviewer/src/dom';

/** The count of `_shares` as text: an integer of at least 1, or a capped count like "100+". Undefined otherwise. */
export function parseShares(v: unknown): string | undefined {
    const count = v && typeof v == 'object' ? (v as {count?: unknown}).count : undefined;
    if (Number.isInteger(count) && (count as number) >= 1)
        return String(count);
    if (typeof count == 'string' && /^[1-9]\d*\+$/.test(count))
        return count;
    return undefined;
}

// An arrow out of a box, on the 24×24 grid of the socialspec icons.
function shareIcon(): SVGElement {
    const svg = newSvg('svg', {width: 15, height: 15, viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor',
        'stroke-width': 2.2, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true'});
    for (const d of ['M12 15V4', 'M7.5 8.5L12 4l4.5 4.5', 'M5 12v7h14v-7'])
        svg.appendChild(newSvg('path', {d}));
    return svg;
}

/** A post's share count as a chip, or undefined without shares. */
export function sharesView(shares: unknown): HTMLElement | undefined {
    const count = parseShares(shares);
    if (!count)
        return undefined;
    const label = count == '1' ? '1 share' : `${count} shares`;
    return newHtml('span', {class: 'wp-reaction wp-shares', title: label, 'aria-label': label},
        [shareIcon(), newHtml('span', {class: 'wp-reaction-count', 'aria-hidden': 'true'}, count)]);
}
