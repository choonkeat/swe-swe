/**
 * Unit tests for preview-link.js
 * Run with: node --test preview-link.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { makePreviewLinkUpdater, resolvePreviewLink } from './preview-link.js';

const LOCAL = { protocol: 'http:', hostname: 'box', port: '1977' };
const TUNNEL = { protocol: 'https:', hostname: 'me.example.com', port: '' };
const S = { uuid: 'u1', previewReady: true, previewProxyPort: 23000 };
const reach = (...bases) => async (b) => bases.includes(b);
const tick = () => new Promise((r) => setImmediate(r));

test('link uses the port form when reachable', async () => {
    assert.strictEqual(await resolvePreviewLink(LOCAL, S, '', reach('http://box:23000')), 'http://box:23000/');
});

test('link falls back to the same-origin path', async () => {
    assert.strictEqual(await resolvePreviewLink(LOCAL, S, '', reach()), 'http://box:1977/proxy/u1/preview/');
});

test('link uses the subdomain when the page came through the tunnel', async () => {
    const probe = reach('https://23000.me.example.com');
    assert.strictEqual(await resolvePreviewLink(TUNNEL, S, 'me.example.com', probe), 'https://23000.me.example.com/');
});

test('single-port mode (no proxy port) never probes', async () => {
    const probe = () => { throw new Error('probed'); };
    assert.strictEqual(await resolvePreviewLink(LOCAL, { uuid: 'u1' }, '', probe), 'http://box:1977/proxy/u1/preview/');
});

test('shows on app start, resolves once, hides on stop, resolves again on restart', async () => {
    const calls = [];
    let resolves = 0;
    const update = makePreviewLinkUpdater({
        resolve: async () => 'url' + (++resolves),
        render: (uuid, url) => calls.push([uuid, url]),
    });
    const down = { sessions: [{ uuid: 'u1', previewReady: false }] };
    update(down);
    update({ sessions: [S] });
    await tick();
    update({ sessions: [S] });
    await tick();
    update(down);
    update({ sessions: [S] });
    await tick();
    assert.deepStrictEqual(calls, [['u1', 'url1'], ['u1', null], ['u1', 'url2']]);
});

test('an app that stops while the address is being resolved stays hidden', async () => {
    const calls = [];
    const update = makePreviewLinkUpdater({ resolve: async () => 'url', render: (u, url) => calls.push(url) });
    update({ sessions: [S] });
    update({ sessions: [] });
    await tick();
    assert.deepStrictEqual(calls, [null]);
});
