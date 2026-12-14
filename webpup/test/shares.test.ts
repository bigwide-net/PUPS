import type { Site } from '../src/data';
import { createConsent } from '../src/posts';
import { parseShares, sharesView } from '../src/shares';
import { renderPage } from '../src/view';

const O = 'https://tim.example';

describe('shares', () => {
    it('reads integers of at least 1 and capped counts, and nothing else', () => {
        expect([{count: 3}, {count: '100+'}, {count: 0}, {count: -1}, {count: 1.5}, {count: '12'}, {count: '+100'}, {count: '0+'}, 5, null]
            .map(parseShares)).toEqual(['3', '100+', undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined]);
    });

    it('shows the count as a chip', () => {
        const one = sharesView({count: 1})!;
        expect([one.className, one.textContent, one.getAttribute('aria-label')]).toEqual(['wp-reaction wp-shares', '1', '1 share']);
        expect(sharesView({count: '100+'})!.getAttribute('title')).toBe('100+ shares');
        expect(sharesView(undefined)).toBeUndefined();
    });

    it('are shown with the posts, after the reactions', () => {
        const json = {version: 'https://jsonfeed.org/version/1.1', title: 'Notes',
            items: [{id: 'p1', content_text: 'Hi', _reactions: {'👍': 4}, _shares: {count: 7}}, {id: 'p2', content_text: 'Ho', _shares: {count: 0}}]};
        const s: Site = {origin: O, host: 'tim.example', config: {embeds: 'on', themeSelector: false}, props: {}, feeds: [{url: `${O}/feed.json`, json}], pages: []};
        const app = document.createElement('div');
        renderPage(app, s, {page: 'feed'}, {site: s, consent: createConsent('on')}, () => {});
        const actions = app.querySelector('#p1 .wp-post-actions')!;
        expect([...actions.children].slice(0, 2).map(c => c.className)).toEqual(['wp-reactions', 'wp-reaction wp-shares']);
        expect(actions.querySelector('.wp-shares')!.textContent).toBe('7');
        expect(app.querySelector('#p2 .wp-shares')).toBeNull();
    });
});
