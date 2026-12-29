// Emoji reactions to posts and comments (Reactions): the counts of `_reactions`, which the feed publishes, with the
// post's actions and below each comment. A feed that takes one or two reactions (its `_submissions.policies.reactions`)
// shows each with its count; otherwise the total with the three most frequent reactions, which opens the list of all.
import { newHtml } from '@lib/postviewer/src/dom';
import type { ReactionCounts } from '@lib/postviewer/src/reactions';

/** How many reactions the summary shows next to the total. */
const TOP = 3;

const plural = (n: number) => n == 1 ? '1 reaction' : `${n} reactions`;

const chip = (emoji: string, count: number, tag = 'span') => newHtml(tag, {class: 'wp-reaction', title: `${emoji} ${plural(count)}`},
    [newHtml('span', {class: 'wp-reaction-emoji', 'aria-hidden': 'true'}, emoji), newHtml('span', {class: 'wp-reaction-count'}, String(count))]);

/** The reactions, most frequent first; equal ones in the feed's order. */
export const byCount = (counts: ReactionCounts) => counts.map((c, i) => ({c, i})).sort((a, b) => b.c[1] - a.c[1] || a.i - b.i).map(x => x.c);

/** Closes the open reaction lists, except the one `keep` is in. */
function closeOthers(keep?: EventTarget | null): void {
    document.querySelectorAll<HTMLDetailsElement>('details.wp-reactions[open]').forEach(d => {
        if (!(keep instanceof Node && d.contains(keep)))
            d.open = false;
    });
}

let listening = false;

/** A click elsewhere or Escape closes the open list. */
function listen(): void {
    if (listening)
        return;
    listening = true;
    document.addEventListener('click', e => closeOthers(e.target));
    document.addEventListener('keydown', e => {
        if (e.key != 'Escape')
            return;
        const open = document.querySelector<HTMLDetailsElement>('details.wp-reactions[open]');
        if (open) {
            open.open = false;
            open.querySelector('summary')?.focus();
        }
    });
}

/**
 * An item's reactions: `counts`, its `_reactions`, and `offered`, the reactions its feed takes. Undefined without any.
 * With at most two reactions possible (offered or given), each with its count, also 0; otherwise the total with the
 * three most frequent, which opens a list of every reaction given, by count.
 */
export function reactionsView(counts: ReactionCounts, offered: string[]): HTMLElement | undefined {
    if (!counts.length)
        return undefined;
    const given = new Map(counts);
    const possible = [...new Set([...offered, ...given.keys()])];
    const total = counts.reduce((sum, [, n]) => sum + n, 0);
    if (possible.length <= 2)
        return newHtml('div', {class: 'wp-reactions', role: 'group', 'aria-label': plural(total)}, possible.map(e => chip(e, given.get(e) ?? 0)));

    listen();
    const sorted = byCount(counts);
    const top = sorted.slice(0, TOP).map(([e]) => e);
    const summary = newHtml('summary', {class: 'wp-reactions-summary', 'aria-label': `${plural(total)}: ${top.join(' ')}`, title: 'Show all reactions'}, [
        newHtml('span', {class: 'wp-reactions-top', 'aria-hidden': 'true'}, top.join('')),
        newHtml('span', {class: 'wp-reaction-count', 'aria-hidden': 'true'}, String(total)),
    ]);
    const list = newHtml('ul', {class: 'wp-reactions-list', 'aria-label': 'Reactions'}, sorted.map(([e, n]) => chip(e, n, 'li')));
    return newHtml('details', {class: 'wp-reactions'}, [summary, list]);
}
