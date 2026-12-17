/**
 * Unit tests for aside-launch.js
 * Run with: node --test aside-launch.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { parseAsideFragment, launchAside } from './aside-launch.js';

test('parseAsideFragment reads text and name from the #fragment', () => {
    const text = 'Side question.\nQuote:\n> a & b = c\nQuestion: why?';
    const hash = '#text=' + encodeURIComponent(text) + '&name=' + encodeURIComponent('aside: why');
    assert.deepStrictEqual(parseAsideFragment(hash), { text, name: 'aside: why' });
});

test('parseAsideFragment tolerates an empty or missing fragment', () => {
    assert.deepStrictEqual(parseAsideFragment(''), { text: '', name: '' });
    assert.deepStrictEqual(parseAsideFragment('#'), { text: '', name: '' });
    assert.deepStrictEqual(parseAsideFragment(undefined), { text: '', name: '' });
});

// A fake world: records what the page did instead of doing it.
function world(response) {
    const calls = { fetch: [], replace: [], shown: [], cleared: 0 };
    return {
        calls,
        deps: {
            fetch: async (url, opts) => {
                calls.fetch.push({ url, opts });
                if (response instanceof Error) throw response;
                return response;
            },
            replace: (url) => calls.replace.push(url),
            show: (state) => calls.shown.push(state),
            clearFragment: () => { calls.cleared++; },
        },
    };
}

function jsonResponse(status, body) {
    return {
        ok: status >= 200 && status < 300,
        status,
        json: async () => body,
        text: async () => (typeof body === 'string' ? body : JSON.stringify(body)),
    };
}

test('launchAside posts the text, clears the fragment, then replaces itself with the new session', async () => {
    const { calls, deps } = world(jsonResponse(200, { uuid: 'c1', url: '/session/c1?assistant=claude&session=chat', delivered: true }));
    const result = await launchAside({ hash: '#text=hello%20there', postUrl: '/api/session/p1/aside', ...deps });
    assert.strictEqual(result, 'redirected');
    assert.strictEqual(calls.fetch.length, 1);
    assert.strictEqual(calls.fetch[0].url, '/api/session/p1/aside');
    assert.strictEqual(calls.fetch[0].opts.method, 'POST');
    assert.strictEqual(calls.fetch[0].opts.credentials, 'same-origin');
    assert.strictEqual(new URLSearchParams(calls.fetch[0].opts.body.toString()).get('text'), 'hello there');
    // Cleared BEFORE posting is what stops a reload from starting a second session.
    assert.strictEqual(calls.cleared, 1);
    assert.deepStrictEqual(calls.replace, ['/session/c1?assistant=claude&session=chat']);
});

test('launchAside passes name through when given', async () => {
    const { calls, deps } = world(jsonResponse(200, { uuid: 'c1', url: '/session/c1', delivered: true }));
    await launchAside({ hash: '#text=q&name=aside%3A%20q', postUrl: '/x', ...deps });
    assert.strictEqual(new URLSearchParams(calls.fetch[0].opts.body.toString()).get('name'), 'aside: q');
});

test('launchAside without text does nothing but say so', async () => {
    const { calls, deps } = world(jsonResponse(200, {}));
    const result = await launchAside({ hash: '', postUrl: '/x', ...deps });
    assert.strictEqual(result, 'missing');
    assert.strictEqual(calls.fetch.length, 0);
    assert.strictEqual(calls.replace.length, 0);
    assert.strictEqual(calls.shown[0].kind, 'missing');
});

// Fallback: the session exists but its chat never took the message. Do not
// redirect (the user would land in an empty chat and lose their question);
// show the text to copy and a link to the session.
test('launchAside keeps the message on screen when it was not delivered', async () => {
    const { calls, deps } = world(jsonResponse(200, { uuid: 'c2', url: '/session/c2', delivered: false, error: 'agent chat not ready' }));
    const result = await launchAside({ hash: '#text=my%20question', postUrl: '/x', ...deps });
    assert.strictEqual(result, 'undelivered');
    assert.strictEqual(calls.replace.length, 0);
    assert.deepStrictEqual(calls.shown.at(-1), { kind: 'undelivered', url: '/session/c2', text: 'my question', error: 'agent chat not ready' });
});

test('launchAside shows the server error and keeps the text', async () => {
    const { calls, deps } = world(jsonResponse(403, 'forbidden'));
    const result = await launchAside({ hash: '#text=q', postUrl: '/x', ...deps });
    assert.strictEqual(result, 'failed');
    assert.strictEqual(calls.replace.length, 0);
    assert.deepStrictEqual(calls.shown.at(-1), { kind: 'failed', text: 'q', error: 'HTTP 403: forbidden' });
});

test('launchAside shows a network failure and keeps the text', async () => {
    const { calls, deps } = world(new Error('offline'));
    const result = await launchAside({ hash: '#text=q', postUrl: '/x', ...deps });
    assert.strictEqual(result, 'failed');
    assert.deepStrictEqual(calls.shown.at(-1), { kind: 'failed', text: 'q', error: 'offline' });
});
