<?php
// Auto-moderation of comments (moderation.php): the owner's settings, and comments that a model rates.

namespace Pups\Test;

use function Pups\processQueue;

/**
 * Replaces the model's API: answers with `answer` as the rating, or a string as the message (`raw`: as the body), or
 * throws it. Returns the calls.
 */
function moderator(T $t, mixed $answer, int $status = 200, bool $raw = false): \ArrayObject
{
    $calls = new \ArrayObject();
    $t->ctx->llm = function (string $url, array $headers, string $body) use ($calls, $answer, $status, $raw) {
        $calls[] = ['url' => $url, 'headers' => $headers, 'body' => json_decode($body, true)];
        if ($answer instanceof \Throwable)
            throw $answer;
        return ['status' => $status, 'headers' => [], 'body' => $raw ? $answer
            : json_encode(['choices' => [['message' => ['role' => 'assistant', 'content' => is_string($answer) ? $answer : json_encode($answer)]]]])];
    };
    return $calls;
}

function saveModeration(T $t, array $fields): Res
{
    return $t->post('/pups/comment-settings', ['password' => PASSWORD, 'save_moderation' => '1'] + $fields);
}

test('auto-moderation: off by default; the owner enables it with an API key, which the page never shows', function () {
    $t = new T();
    ok(!str_contains($t->get('/pups/apps')->text, '/pups/comment-settings'), 'no comments page without comments');
    eq($t->get('/pups/comment-settings')->status, 404);

    [$t] = commentSetup();
    contains($t->get('/pups/apps')->text, '<li><a href="/pups/comment-settings">Comments</a></li>');
    $apps = $t->post('/pups/apps', ['password' => PASSWORD])->text;
    ok(!str_contains($apps, 'Auto-moderation') && !str_contains($apps, 'comments waiting'), 'not on the apps page');
    eq($t->post('/pups/comment-settings', ['password' => 'nope'])->status, 401);
    $page = $t->post('/pups/comment-settings', ['password' => PASSWORD]);
    contains($page->text, '<li><a href="/pups/comment-settings" aria-current="page">Comments</a></li>');
    contains($page->text, '0 comments waiting for you');
    contains($page->text, '<h2 id="moderation-heading">Auto-moderation</h2>');
    ok(!str_contains($page->text, 'name="moderation_enabled" value="1" checked'), 'off');
    contains($page->text, 'value="https://openrouter.ai/api/v1"');
    contains($page->text, 'value="openai/gpt-5.4-nano"');
    contains($page->text, 'Create a new key for this domain only, with a low spending limit');
    contains($page->text, 'name="moderation_threshold" min="50" max="100" step="1" value="90"');

    contains(saveModeration($t, ['moderation_enabled' => '1'])->text, 'Auto-moderation needs an API key.');
    contains(saveModeration($t, ['moderation_key' => 'k', 'moderation_threshold' => '30'])->text, 'The threshold must be a whole number from 50 to 100.');
    contains(saveModeration($t, ['moderation_key' => 'k', 'moderation_endpoint' => 'ftp://x.example'])->text, 'The API endpoint must be an https URL');
    contains(saveModeration($t, ['moderation_key' => 'k', 'moderation_criteria' => str_repeat('x', 2001)])->text, 'at most 2000 characters');
    ok(!is_file($t->dataDir . '/moderation.json'), 'nothing saved');

    contains($page->text, 'name="moderation_notify" value="1" checked');
    $res = saveModeration($t, ['moderation_enabled' => '1', 'moderation_notify' => '1', 'moderation_key' => 'sk-or-v1-secret1234', 'moderation_threshold' => '85', 'moderation_criteria' => 'No cats.']);
    contains($res->text, 'Auto-moderation is on: comments rated at least 85 % likely acceptable are published at once, and shown in your inbox.');
    ok(!str_contains($res->text, 'secret1234') && str_contains($res->text, 'ending in …1234'), 'only the end of the key');
    contains($res->text, '>No cats.</textarea>');
    eq(fileperms($t->dataDir . '/moderation.json') & 0777, 0600);
    eq(json_decode(file_get_contents($t->dataDir . '/moderation.json'), true)['apiKey'], 'sk-or-v1-secret1234');

    // Saved again without a key: the stored one stays; forgotten, it is gone, and moderation can't be on.
    $res = saveModeration($t, ['moderation_enabled' => '1', 'moderation_threshold' => '90']);
    contains($res->text, 'are published at once.</p>');
    ok(!str_contains($res->text, 'name="moderation_notify" value="1" checked'), 'an unchecked box turns the notifications off');
    eq([\Pups\moderationSettings($t->ctx)['apiKey'], \Pups\moderationSettings($t->ctx)['notify']], ['sk-or-v1-secret1234', false]);
    contains(saveModeration($t, ['moderation_forget_key' => '1'])->text, 'Auto-moderation is off.');
    eq(\Pups\moderationSettings($t->ctx)['apiKey'], null);
    ok(!str_contains(file_get_contents($t->dataDir . '/moderation.json'), 'secret'), 'gone from the file');

    // Without the owner's confirmation, nothing changes.
    $t->post('/pups/comment-settings', ['save_moderation' => '1', 'moderation_enabled' => '1', 'moderation_key' => 'stolen']);
    eq(\Pups\moderationSettings($t->ctx)['apiKey'], null);
});

test('auto-moderation: comments rated likely acceptable are published at once, others wait with the rating', function () {
    [$t, $tok] = commentSetup();
    postTo($t, $tok, ['id' => 'p-12', 'title' => 'Is RSS the better social network?', 'content_text' => 'I think so.']);
    saveModeration($t, ['moderation_enabled' => '1', 'moderation_key' => 'sk-test', 'moderation_criteria' => 'Only comments in English.']);

    $calls = moderator($t, ['safe' => 0.97, 'categories' => [], 'reason' => 'A genuine remark.']);
    $status = $t->get(comment($t))->json();
    eq([inbox($t)['items'] ?? [], $status['status']], [[], 'success'], 'published without review');
    eq($status['pubUrl'], ORIGIN . '/feed/comments/0.json#' . $status['guid']);
    eq(itemIds(stored($t, '/feed/comments/0.json')), [$status['guid']]);
    eq([count($calls), $calls[0]['url'], $calls[0]['headers']['Authorization']], [1, 'https://openrouter.ai/api/v1/chat/completions', 'Bearer sk-test']);
    $req = $calls[0]['body'];
    eq([$req['model'], $req['reasoning'], $req['max_tokens'], isset($req['temperature']), array_column($req['messages'], 'role')],
        ['openai/gpt-5.4-nano', ['effort' => 'minimal'], 1000, false, ['system', 'user']]);
    contains($req['messages'][0]['content'], 'spam');
    contains($req['messages'][0]['content'], "<owner-criteria>\nOnly comments in English.\n</owner-criteria>");
    $data = json_decode($req['messages'][1]['content'], true);
    eq([$data['post']['title'], $data['comment']['text'], $data['comment']['account'], $data['comment']['author']],
        ['Is RSS the better social network?', 'Agreed, but discovery is hard.', '@bob.example', 'Bob']);

    // Rated lower than the threshold: into the inbox, with the rating.
    moderator($t, ['safe' => 0.4, 'categories' => ['spam'], 'reason' => 'Promotes a shop.']);
    $status = $t->get(comment($t, 'c-18', '<p>Buy cheap <a href="https://shop.example/">shoes</a>!</p>'))->json();
    eq($status['status'], 'pending');
    $item = inbox($t)['items'][0];
    eq($item['_actions']['actions'][1], ['type' => 'display', 'text' => 'Auto-moderation: 40 % likely acceptable. Promotes a shop.', 'group' => 'origin']);
    eq(array_column($item['_actions']['actions'], 'template'), ['approve', 'dismiss']);
    eq($item['_pups']['moderation'], ['safe' => 0.4, 'categories' => ['spam'], 'reason' => 'Promotes a shop.']);
    contains($item['content_html'], '<small>Auto-moderation: 40 % likely acceptable. Promotes a shop.</small>');
    inboxAction($t, $item['id'], 'approve');
    $published = stored($t, '/feed/comments/0.json')['items'][0];
    ok(!str_contains(json_encode($published), 'Auto-moderation'), 'the note isn\'t published');

    // The threshold is the owner's, and so is the API: OpenAI's own gets no OpenRouter fields.
    saveModeration($t, ['moderation_enabled' => '1', 'moderation_threshold' => '80', 'moderation_endpoint' => 'https://api.openai.com/v1', 'moderation_model' => 'gpt-5.4-nano']);
    $calls = moderator($t, ['safe' => 0.85, 'reason' => 'Fine.']);
    eq($t->get(comment($t, 'c-19', '<p>Nice one.</p>'))->json()['status'], 'success');
    eq([$calls[0]['url'], $calls[0]['body']['model'], isset($calls[0]['body']['reasoning'])], ['https://api.openai.com/v1/chat/completions', 'gpt-5.4-nano', false]);
});

test('auto-moderation: the comments it publishes are in the inbox, where the owner can reject or dismiss them', function () {
    [$t, $tok] = commentSetup();
    postTo($t, $tok, ['id' => 'p-12', 'title' => 'Is RSS the better social network?', 'content_text' => 'I think so.']);
    saveModeration($t, ['moderation_enabled' => '1', 'moderation_notify' => '1', 'moderation_key' => 'sk-test']);
    moderator($t, ['safe' => 0.97, 'reason' => 'A genuine remark.']);
    $comments = fn() => itemIds(stored($t, '/feed/comments/0.json'));

    // Published, and in the inbox as a reply: nothing to decide, but it can be rejected.
    $s = $t->get(comment($t))->json();
    eq([$s['status'], $comments()], ['success', [$s['guid']]]);
    $feed = inbox($t);
    eq($feed['_inbox']['categories'], ['mentions', 'moderation']);
    eq([$feed['_actions']['templates']['reject']['label'], $feed['_actions']['templates']['reject']['confirm']],
        ['Reject Comment', 'Remove this comment from your site? Its author is told that you rejected it.']);
    contains($feed['_actions']['templates']['reject']['action'], '/pups/inbox/action?do=reject&id={id}&key=');
    $item = $feed['items'][0];
    eq([$item['id'], $item['_inbox']['type'], $item['_inbox']['target'], $item['_pups']], [$s['guid'], 'reply', ORIGIN . '/feed.json#p-12', [
        'published' => $s['pubUrl'], 'moderation' => ['safe' => 0.97, 'categories' => [], 'reason' => 'A genuine remark.']]]);
    eq($item['_actions']['actions'], [
        ['type' => 'display', 'text' => 'Comment from @bob.example.', 'url' => 'https://bob.example/comments.json#c-17', 'group' => 'origin'],
        ['type' => 'display', 'text' => 'Published by auto-moderation: 97 % likely acceptable. A genuine remark.', 'url' => $s['pubUrl'], 'group' => 'origin'],
        ['template' => 'reject', 'group' => 'decide'], ['template' => 'dismiss', 'group' => 'decide'],
    ]);
    ok(str_starts_with($item['content_html'], '<p>Agreed, but discovery is <strong>hard</strong>.</p><p class="without-extension-actions">'), 'the comment, then the fallback');
    ok(!str_contains($item['content_html'], 'Publish Comment'), 'nothing to publish');
    contains($item['content_html'], '>Reject Comment</a>');

    // Dismiss only removes it from the inbox.
    inboxAction($t, $item['id'], 'dismiss');
    eq([inbox($t)['items'], $comments(), $t->get("/pups/comments/status/{$s['guid']}")->json()['status']], [[], [$s['guid']], 'success']);
    eq(inboxAction($t, $item['id'], 'reject')->status, 404);

    // Reject removes it from the site, where a stub keeps the reply to it, from the inbox too, and tells the author.
    $s2 = $t->get(comment($t, 'c-18', '<p>Me too.</p>'))->json();
    replyTo($t, 'carol.example', $s2['pubUrl']);
    eq(array_map(fn($i) => $i['_inbox']['type'], inbox($t)['items']), ['reply', 'reply']);
    $res = inboxAction($t, $s2['guid'], 'reject');
    eq([$res->status, $res->json()], [200, ['message' => 'Rejected', 'actions' => [['type' => 'display', 'text' => 'Comment rejected and removed.']]]]);
    eq($comments(), [$s2['guid'], $s['guid']]);
    eq(stored($t, '/feed/comments/0.json')['items'][0]['_pups']['deleted'], true);
    eq(array_intersect_key($t->get("/pups/comments/status/{$s2['guid']}")->json(), ['status' => 0, 'code' => 0]), ['status' => 'failure', 'code' => 'moderation-rejected']);
    inboxAction($t, inbox($t)['items'][0]['id'], 'reject');
    eq([$comments(), inbox($t)['items']], [[$s['guid']], []], 'the stub goes with the last reply');

    // On the fallback page, after a confirmation.
    $s3 = $t->get(comment($t, 'c-19', '<p>Nice one.</p>'))->json();
    preg_match('/href="([^"]+)">Reject Comment</', inbox($t)['items'][0]['content_html'], $m);
    $page = $t->get(substr(html_entity_decode($m[1]), strlen(ORIGIN)));
    contains($page->text, 'Reject this comment?');
    contains($page->text, 'It was published without your review.');
    eq($comments(), [$s3['guid'], $s['guid']], 'the link alone rejects nothing');
    contains($t->post('/pups/inbox/reject', ['id' => hidden($page->text, 'id'), 'key' => hidden($page->text, 'key')])->text, 'The comment was removed from your site.');
    eq($comments(), [$s['guid']]);

    // Comments waiting for approval can't be rejected, published ones can't be approved.
    moderator($t, ['safe' => 0.4]);
    $s4 = $t->get(comment($t, 'c-20', '<p>Hmm.</p>'))->json();
    eq([inboxAction($t, $s4['guid'], 'reject')->status, $s4['status']], [409, 'pending']);
    moderator($t, ['safe' => 0.99]);
    $s5 = $t->get(comment($t, 'c-21', '<p>Great.</p>'))->json();
    eq(inboxAction($t, $s5['guid'], 'approve')->status, 409);

    // Turned off: published, not in the inbox.
    saveModeration($t, ['moderation_enabled' => '1']);
    $s6 = $t->get(comment($t, 'c-22', '<p>Fine.</p>'))->json();
    $ids = array_column(inbox($t)['items'], 'id');
    sort($ids);
    $expected = [$s4['guid'], $s5['guid']];
    sort($expected);
    eq([$s6['status'], $ids], ['success', $expected]);
});

test('auto-moderation: when the model fails, the comment waits in the inbox; nothing is asked when nothing is published', function () {
    [$t, $tok] = commentSetup();
    postTo($t, $tok, ['id' => 'p-12', 'content_text' => 'A post']);
    saveModeration($t, ['moderation_enabled' => '1', 'moderation_key' => 'sk-test']);
    $n = 17;
    foreach ([
        [json_encode(['error' => ['message' => 'Invalid API key']]), 401],
        ['not json', 200],
        [['verdict' => 'fine'], 200],
        [['safe' => 7.5e3], 200],
        [new \RuntimeException('Connection to openrouter.ai failed'), 200],
    ] as [$answer, $code]) {
        moderator($t, $answer, $code, is_string($answer));
        $status = $t->get(comment($t, 'c-' . $n++))->json();
        eq($status['status'], 'pending', json_encode($answer));
    }
    eq(count(inbox($t)['items']), 5);
    ok(!isset(inbox($t)['items'][0]['_pups']['moderation']), 'no rating');

    // The answer may wrap the JSON in text, and give a percentage.
    moderator($t, "Here you are:\n```json\n" . '{"safe": 95, "reason": "ok"}' . "\n```");
    eq($t->get(comment($t, 'c-30'))->json()['status'], 'success');

    // Off, or in a feed that doesn't publish comments: the model isn't asked.
    $calls = moderator($t, ['safe' => 1]);
    saveModeration($t, ['moderation_key' => '']);
    eq($t->get(comment($t, 'c-31'))->json()['status'], 'pending');
    [$u, $tok] = commentSetup([], 'no');
    postTo($u, $tok, ['id' => 'p-12', 'content_text' => 'A post']);
    saveModeration($u, ['moderation_enabled' => '1', 'moderation_key' => 'sk-test']);
    $calls = moderator($u, ['safe' => 1]);
    comment($u);
    eq([count($calls), count(inbox($u)['items'])], [0, 1]);
});

test('auto-moderation: at most the tokens per day that the owner allows', function () {
    [$t, $tok] = commentSetup();
    postTo($t, $tok, ['id' => 'p-12', 'content_text' => 'A post']);
    contains($t->post('/pups/comment-settings', ['password' => PASSWORD])->text, 'name="moderation_daily_tokens" min="1" max="10000" step="1" value="500"');
    contains(saveModeration($t, ['moderation_key' => 'k', 'moderation_daily_tokens' => '10001'])->text, 'from 1 to 10000.');
    contains(saveModeration($t, ['moderation_key' => 'k', 'moderation_daily_tokens' => '0'])->text, 'from 1 to 10000.');
    saveModeration($t, ['moderation_enabled' => '1', 'moderation_key' => 'sk-test', 'moderation_daily_tokens' => '2']);

    // The API counts 1500 tokens per call: the second call reaches 2000, the third isn't made.
    $calls = new \ArrayObject();
    $t->ctx->llm = function (string $url, array $headers, string $body) use ($calls) {
        $calls[] = $body;
        return ['status' => 200, 'body' => json_encode(['choices' => [['message' => ['content' => '{"safe": 0.99}']]], 'usage' => ['total_tokens' => 1500]])];
    };
    eq($t->get(comment($t, 'c-1'))->json()['status'], 'success');
    eq($t->get(comment($t, 'c-2'))->json()['status'], 'success');
    eq([$t->get(comment($t, 'c-3'))->json()['status'], count($calls)], ['pending', 2], 'used up: into the inbox');
    contains($t->post('/pups/comment-settings', ['password' => PASSWORD])->text, 'Used today (UTC): 3,000 tokens.');

    // A new day, new tokens.
    $t->offset += 24 * 3600_000;
    eq([$t->get(comment($t, 'c-4'))->json()['status'], count($calls)], ['success', 3]);
    eq(\Pups\moderationTokensToday($t->ctx), 1500);

    // Without a count in the answer, the server estimates.
    $t->ctx->llm = fn() => ['status' => 200, 'body' => json_encode(['choices' => [['message' => ['content' => '{"safe": 0.99}']]]])];
    comment($t, 'c-5');
    ok(\Pups\moderationTokensToday($t->ctx) > 1500 + 300, 'estimated');
});

test('inbox actions: an item id must be an id the server made, never a path', function () {
    [$t, $tok] = commentSetup();
    postTo($t, $tok, ['id' => 'p-12', 'title' => 'Is RSS the better social network?', 'content_text' => 'I think so.']);
    saveModeration($t, ['moderation_enabled' => '1', 'moderation_key' => 'sk-test']);
    moderator($t, ['safe' => 0.4, 'reason' => 'Unsure.']);
    eq($t->get(comment($t))->json()['status'], 'pending');
    // An app that may write the inbox plants an approvable item whose id leads out of the status folder.
    $state = file_get_contents($t->dataDir . '/state.json');
    $feed = inbox($t);
    $feed['items'][0]['id'] = '../../state';
    $t->ctx->files->write('/pups/private/inbox.json', json_encode($feed));
    foreach (['dismiss', 'reject', 'approve'] as $do)
        eq(inboxAction($t, '../../state', $do)->status, 400, $do);
    eq(file_get_contents($t->dataDir . '/state.json'), $state, 'state.json untouched');
    throws(fn() => \Pups\statusFile($t->ctx, '../x'), 'Invalid status id');
});
