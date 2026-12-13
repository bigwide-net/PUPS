import { postComments } from '../src/comments';
import type { Site } from '../src/data';
import { createConsent } from '../src/posts';
import { byCount, reactionsView } from '../src/reactions';
import { renderPage } from '../src/view';

const O = 'https://tim.example';
const chips = (el: Element | null | undefined) => [...el?.querySelectorAll('.wp-reaction') ?? []].map(c => c.textContent);

describe('reactions', () => {
    it('show each possible reaction with its count when the feed takes one or two', () => {
        const like = reactionsView([['👍', 3]], ['👍'])!;
        expect([like.tagName, chips(like), like.getAttribute('aria-label')]).toEqual(['DIV', ['👍3'], '3 reactions']);
        expect(chips(reactionsView([['👎', 1]], ['👍', '👎']))).toEqual(['👍0', '👎1']);
        // Without a policy, or with one the counts outgrew, what was given counts as possible.
        expect(chips(reactionsView([['🎉', 2]], []))).toEqual(['🎉2']);
        expect(reactionsView([['👍', 1], ['😂', 1]], ['👍', '❤️'])!.tagName).toBe('DETAILS');
        expect(reactionsView([], ['👍'])).toBeUndefined();
    });

    it('show the total with the top three otherwise, which open every reaction given, by count', () => {
        const view = reactionsView([['👍', 2], ['❤️', 1], ['😂', 5], ['😮', 1]], ['👍', '❤️', '😂', '😮', '😢'])!;
        const summary = view.querySelector('summary')!;
        expect([summary.textContent, summary.getAttribute('aria-label')]).toEqual(['😂👍❤️9', '9 reactions: 😂 👍 ❤️']);
        expect(chips(view.querySelector('.wp-reactions-list'))).toEqual(['😂5', '👍2', '❤️1', '😮1']);
        expect(byCount([['a', 1], ['b', 2], ['c', 1]])).toEqual([['b', 2], ['a', 1], ['c', 1]]);
    });

    it('close the open list on a click elsewhere or Escape', () => {
        const views = [0, 1].map(() => reactionsView([['👍', 1], ['❤️', 1], ['😂', 1]], [])! as HTMLDetailsElement);
        document.body.append(...views);
        views[0].open = true;
        views[0].querySelector('summary')!.click();
        document.body.click();
        expect(views[0].open).toBe(false);
        views[1].open = true;
        document.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape'}));
        expect(views[1].open).toBe(false);
        views.forEach(v => v.remove());
    });

    it('are shown with the posts, by the feed\'s policy, and with the comments', async () => {
        const json = {version: 'https://jsonfeed.org/version/1.1', title: 'Notes', _submissions: {policies: {reactions: '👍'}},
            items: [{id: 'p1', content_text: 'Hi', _reactions: {'👍': 4, 'x y': 2}}, {id: 'p2', content_text: 'Ho'}]};
        const s: Site = {origin: O, host: 'tim.example', config: {embeds: 'on', themeSelector: false}, props: {}, feeds: [{url: `${O}/feed.json`, json}], pages: []};
        const app = document.createElement('div');
        renderPage(app, s, {page: 'feed'}, {site: s, consent: createConsent('on')}, () => {});
        expect(chips(app.querySelector('#p1 .wp-post-actions > .wp-reactions'))).toEqual(['👍4']);
        expect(app.querySelector('#p2 .wp-reactions')).toBeNull();

        globalThis.fetch = jest.fn(async () => ({ok: true, status: 200, text: async () => JSON.stringify({version: 'https://jsonfeed.org/version/1.1',
            items: [{id: 'c', content_text: 'Agreed', _reactions: {'👍': 1}}]})})) as unknown as typeof fetch;
        const {section} = postComments(`${O}/c.json`, 1, true, ['👍', '👎']);
        await new Promise(r => setTimeout(r));
        expect(chips(section.querySelector('.comment > .wp-reactions'))).toEqual(['👍1', '👎0']);
    });
});
