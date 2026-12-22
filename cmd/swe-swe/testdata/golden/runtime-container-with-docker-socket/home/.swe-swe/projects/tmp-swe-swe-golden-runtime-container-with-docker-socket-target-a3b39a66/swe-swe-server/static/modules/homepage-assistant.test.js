/**
 * Unit tests for homepage-assistant.js
 * Run with: node --test homepage-assistant.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { chatFrameUrl, createHomepageAssistant, defaultAgent, isSessionLink } from './homepage-assistant.js';

const PAGE = 'https://box.test/';
const STARTER = { chatPath: '/proxy/starter/agentchat/' };
const RUNNING = { uuid: 'a1', url: '/session/a1?assistant=claude&session=chat', chatPath: '/proxy/a1/agentchat/' };

// A fake world: `now` is what the server answers, calls records what happened.
function world(now = {}) {
    const calls = { states: [], loaded: [], posts: [], sends: [], inputs: [], went: [], tabs: [], offers: [], starters: 0, heights: [] };
    const w = {
        calls,
        found: now.found || {},
        sendResult: now.sendResult || RUNNING,
        loadFails: false,
    };
    w.a = createHomepageAssistant({
        pageUrl: PAGE,
        api: {
            get: async () => w.found,
            starter: async () => { calls.starters++; if (w.starterFails) throw new Error('x'); return STARTER; },
            send: async (m) => { calls.sends.push(m); if (w.sendResult instanceof Error) throw w.sendResult; return w.sendResult; },
            input: async (m) => { calls.inputs.push(m); },
        },
        view: {
            setState: (s) => calls.states.push(s),
            loadFrame: async (i) => { calls.loaded.push(i.chatPath); if (w.loadFails) throw new Error('unreachable'); },
            post: (m) => calls.posts.push(m),
            setHeight: (h) => calls.heights.push(h),
            offer: (i) => calls.offers.push(i && i.uuid),
        },
        navigate: (u) => calls.went.push(u),
        openTab: (u) => calls.tabs.push(u),
    });
    return w;
}
const READY = { type: 'agent-chat-starter-ready' };
const SEND = { type: 'agent-chat-starter-send', text: 'fix login', files: [{ path: '/tmp/a', type: 'text/plain' }] };

test('page load with no assistant shows the box and starts no session', async () => {
    const w = world();
    await w.a.start();
    assert.equal(w.a.state(), 'hidden', 'not shown until the box says it is ready');
    w.a.onMessage(READY);
    assert.equal(w.a.state(), 'starter');
    assert.deepStrictEqual(w.calls.sends, []);
});

test('an agent-chat without starter mode never becomes visible', async () => {
    const w = world();
    await w.a.start();
    w.a.onMessage({ type: 'agent-chat-turn-state', busy: false });
    assert.equal(w.a.state(), 'hidden');
});

test('page load with an assistant shows its chat, not the box', async () => {
    const w = world({ found: RUNNING });
    await w.a.start();
    assert.equal(w.a.state(), 'running');
    assert.deepStrictEqual(w.calls.loaded, [RUNNING.chatPath]);
    assert.equal(w.calls.starters, 0);
});

test('a starter that cannot run leaves the homepage as it was', async () => {
    const w = world();
    w.starterFails = true;
    await w.a.start();
    assert.equal(w.a.state(), 'hidden');
});

test('Send passes text and files on, then shows the real chat', async () => {
    const w = world();
    await w.a.start();
    w.a.onMessage(READY);
    const sending = w.a.onMessage(SEND);
    assert.equal(w.a.state(), 'starting');
    w.a.onMessage(SEND); // a second one while starting is ignored
    await sending;
    assert.equal(w.a.state(), 'running');
    assert.deepStrictEqual(w.calls.sends, [{ text: 'fix login', files: SEND.files }]);
    assert.deepStrictEqual(w.calls.posts, [{ type: 'agent-chat-starter-sent' }]);
});

test('a failed start gives the message back with the reason, and Send works again', async () => {
    const w = world({ sendResult: new Error('no agent is installed') });
    await w.a.start();
    w.a.onMessage(READY);
    await w.a.onMessage(SEND);
    assert.equal(w.a.state(), 'starter');
    assert.deepStrictEqual(w.calls.posts, [{ type: 'agent-chat-starter-failed', error: 'no agent is installed' }]);
    w.sendResult = RUNNING;
    await w.a.onMessage(SEND);
    assert.equal(w.a.state(), 'running');
});

test('an assistant started elsewhere is offered, never swapped over a draft', async () => {
    const w = world();
    await w.a.start();
    w.a.onMessage(READY);
    w.found = RUNNING;
    await w.a.poll();
    assert.equal(w.a.state(), 'starter');
    assert.deepStrictEqual(w.calls.offers, ['a1']);
});

test('when the assistant ends, the box comes back', async () => {
    const w = world({ found: RUNNING });
    await w.a.start();
    w.found = {};
    await w.a.poll();
    w.a.onMessage(READY);
    assert.equal(w.a.state(), 'starter');
});

test('an unreachable chat says so, and Retry recovers', async () => {
    const w = world({ found: RUNNING });
    w.loadFails = true;
    await w.a.start();
    assert.equal(w.a.state(), 'down');
    w.loadFails = false;
    await w.a.retry();
    assert.equal(w.a.state(), 'running');
});

test('the homepage has the server type what a session page would type', async () => {
    const w = world({ found: RUNNING });
    await w.a.start();
    w.a.onMessage({ type: 'agent-chat-first-user-message', text: 'check_messages' });
    w.a.onMessage({ type: 'agent-chat-interrupt', text: '/clear' });
    w.a.onMessage({ type: 'agent-chat-clear' });
    w.a.onMessage({ type: 'agent-chat-permission-response', keystroke: '1' });
    assert.deepStrictEqual(w.calls.inputs, [
        { uuid: 'a1', action: 'nudge' },
        { uuid: 'a1', action: 'interrupt', text: '/clear' },
        { uuid: 'a1', action: 'clear' },
        { uuid: 'a1', action: 'permission', text: '1' },
    ]);
});

test('only session links replace the homepage', async () => {
    const w = world({ found: RUNNING });
    await w.a.start();
    for (const url of [PAGE + 'session/x?assistant=claude', PAGE + 'api/fork/y', 'https://evil.test/session/x', PAGE + 'api/server/reboot', 'javascript:alert(1)']) {
        w.a.onMessage({ type: 'agent-chat-open-link', url });
    }
    assert.deepStrictEqual(w.calls.went, [PAGE + 'session/x?assistant=claude', PAGE + 'api/fork/y']);
    assert.equal(isSessionLink('/session/x', PAGE), true);
});

test('the last picked agent is preselected while it is installed', () => {
    assert.equal(defaultAgent(['codex', 'claude'], 'codex'), 'codex');
    assert.equal(defaultAgent(['codex', 'claude'], 'gemini'), 'claude');
    assert.equal(defaultAgent(['codex', 'claude'], null), 'claude');
    assert.equal(defaultAgent(['codex', 'opencode'], null), 'codex');
    assert.equal(defaultAgent([], null), '');
});

test('frame addresses', () => {
    const s = new URL(chatFrameUrl(STARTER, PAGE));
    assert.equal(s.pathname, STARTER.chatPath);
    assert.equal(s.searchParams.get('starter'), '1');
    assert.equal(s.searchParams.get('parent_url'), PAGE);
    const r = new URL(chatFrameUrl(RUNNING, PAGE));
    assert.equal(r.searchParams.get('starter'), null);
    assert.equal(r.searchParams.get('links'), 'parent');
    assert.equal(r.searchParams.get('fork_session'), 'a1');
});
