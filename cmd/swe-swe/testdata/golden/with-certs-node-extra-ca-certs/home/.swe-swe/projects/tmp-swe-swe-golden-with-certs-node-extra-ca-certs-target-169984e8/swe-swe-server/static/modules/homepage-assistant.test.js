/**
 * Unit tests for homepage-assistant.js
 * Run with: node --test homepage-assistant.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { PREPARE_RETRY_MS, buttonIcon, chatFrameUrl, createHomepageAssistant, isSessionLink } from './homepage-assistant.js';

const PAGE = 'https://box.test/';
const STARTER = { chatPath: '/proxy/starter/agentchat/' };
const A = { repo: '/workspace', agent: 'claude' };
const B = { repo: '/repos/b/workspace', agent: 'codex' };
const RUNNING = { uuid: 'a1', url: '/session/a1?assistant=claude&session=chat', chatPath: '/proxy/a1/agentchat/', ...A, available: true };
const NONE = { available: true };
const PREPARED = { available: true, prepared: true, ...A };
const READY = { type: 'agent-chat-starter-ready' };
const SEND = { type: 'agent-chat-starter-send', text: 'fix login', files: [{ path: '/tmp/a', type: 'text/plain' }] };

// A fake world: `found` is what the server answers, calls records what happened.
function world(found = NONE) {
    const calls = { loaded: [], posts: [], sends: [], commands: [], inputs: [], went: [], prepares: [], asked: [], shown: [], tabs: [], starters: 0, listed: 0 };
    const w = { calls, found, sendResult: RUNNING, picked: A, confirm: true, time: 0, last: null, starterSpeaks: true, timers: [] };
    w.a = createHomepageAssistant({
        pageUrl: PAGE,
        api: {
            get: async () => { const f = w.found; await w.slowGet; return f; },
            starter: async () => { calls.starters++; return STARTER; },
            prepare: async (p) => { calls.prepares.push(p); await w.slowPrepare; if (w.prepareFails) throw new Error('x'); },
            send: async (m) => { calls.sends.push(m); if (w.sendResult instanceof Error) throw w.sendResult; return w.sendResult; },
            input: async (m) => { calls.inputs.push(m); if (w.inputFails) throw new Error('gone'); },
            complete: async (m) => { calls.commands.push(m); if (w.commandsFail) throw new Error('gone'); return [{ v: m.pair.agent }]; },
        },
        view: {
            render: (v) => { w.last = v; },
            loadFrame: async (i) => {
                calls.loaded.push(i.chatPath);
                if (w.loadFails) throw new Error('unreachable');
                if (!i.uuid && w.starterSpeaks) w.a.onMessage(READY);
            },
            post: (m) => calls.posts.push(m),
            setHeight: () => {},
            showPair: (p) => { w.picked = p; calls.shown.push(p); },
            pair: async () => w.picked,
            sessionsChanged: () => { calls.listed++; },
            confirmEnd: async (uuid) => { calls.asked.push(uuid); if (w.confirm) w.found = NONE; return w.confirm; },
        },
        navigate: (u) => calls.went.push(u),
        openTab: (u) => calls.tabs.push(u),
        now: () => w.time,
        later: (fn) => w.timers.push(fn),
    });
    w.icon = () => buttonIcon(w.last);
    w.pick = (p) => { w.picked = p; return w.a.changePair(p); };
    return w;
}

async function started(found, wantOpen = null) {
    const w = world(found);
    await w.a.start(wantOpen);
    return w;
}
async function opened(found = NONE) {
    const w = await started(found);
    if (!w.last.open) await w.a.toggle();
    return w;
}

test('page load with no assistant: +, nothing started or loaded', async () => {
    const w = await started(NONE, true);
    assert.equal(w.icon(), 'plus');
    assert.equal(w.last.open, false);
    assert.equal(w.last.available, true);
    assert.deepStrictEqual([w.calls.starters, w.calls.loaded.length, w.calls.prepares.length], [0, 0, 0]);
});

test('page load with an assistant: its chat, unless the box was left closed', async () => {
    let w = await started(RUNNING);
    assert.equal(w.a.state(), 'running');
    assert.equal(w.icon(), 'up');
    w = await started(RUNNING, false);
    assert.equal(w.icon(), 'down');
    assert.deepStrictEqual(w.calls.loaded, []);
    await w.a.toggle();
    assert.deepStrictEqual(w.calls.loaded, [RUNNING.chatPath]);
});

test('without a working pair the box stays away, even with an assistant', async () => {
    const w = await started({ ...RUNNING, available: false });
    assert.equal(w.last.available, false);
    assert.equal(w.last.open, false);
});

test('open and closed again before writing: back to +', async () => {
    const w = await opened();
    assert.equal(w.a.state(), 'starter');
    assert.equal(w.icon(), 'up');
    assert.deepStrictEqual(w.calls.prepares, [], 'opening the box starts no session');
    await w.a.toggle();
    assert.equal(w.icon(), 'plus');
    await w.a.toggle();
    assert.equal(w.calls.loaded.length, 1, 'the text box is kept');
});

test('the first letter starts one session quietly; closed, the box is a down chevron', async () => {
    const w = await opened();
    await Promise.all([w.a.onDraft(), w.a.onDraft()]);
    await w.a.onDraft();
    assert.deepStrictEqual(w.calls.prepares, [A]);
    assert.equal(w.a.state(), 'starter', 'the draft stays');
    await w.a.toggle();
    assert.equal(w.icon(), 'down');
});

test('after the unused session is closed, the next letter starts another', async () => {
    const w = await opened();
    await w.a.onDraft();
    w.found = NONE;
    await w.a.poll();
    assert.equal(w.a.state(), 'starter');
    await w.a.onDraft();
    assert.equal(w.calls.prepares.length, 2);
});

test('a poll answered from before the first letter changes nothing', async () => {
    const w = await opened();
    let answer;
    w.slowGet = new Promise((r) => { answer = r; });
    const polling = w.a.poll();
    await w.a.onDraft();
    answer();
    await polling;
    assert.equal(w.last.exists, true);
});

test('a quiet start that fails says nothing and is not retried on every letter', async () => {
    const w = await opened();
    w.prepareFails = true;
    await w.a.onDraft();
    await w.a.onDraft();
    assert.equal(w.calls.prepares.length, 1);
    assert.deepStrictEqual(w.calls.posts, []);
    assert.equal(w.last.exists, false);
    w.time = PREPARE_RETRY_MS;
    await w.a.onDraft();
    assert.equal(w.calls.prepares.length, 2);
});

test('another pair before anything is sent: switched without asking', async () => {
    const w = await opened();
    await w.pick(B);
    assert.deepStrictEqual(w.calls.prepares, [], 'nothing written, nothing to switch');
    await w.a.onDraft();
    await w.pick(A);
    assert.deepStrictEqual(w.calls.prepares, [B, A]);
    // Also when it is picked while the first is still starting.
    const v = await opened();
    let go;
    v.slowPrepare = new Promise((r) => { go = r; });
    const drafting = v.a.onDraft();
    await v.pick(B);
    go();
    await drafting;
    assert.deepStrictEqual(v.calls.prepares, [A, B]);
    assert.deepStrictEqual([...w.calls.asked, ...v.calls.asked], []);
});

test('another pair while running asks; Cancel puts the old one back', async () => {
    const w = await opened(RUNNING);
    w.confirm = false;
    await w.pick(B);
    assert.deepStrictEqual(w.calls.asked, ['a1']);
    assert.deepStrictEqual(w.picked, A);
    assert.equal(w.a.state(), 'running');
    w.confirm = true;
    await w.pick(B);
    assert.equal(w.a.state(), 'starter');
    assert.deepStrictEqual(w.picked, B, 'the new choice is kept');
    assert.equal(w.calls.listed, 1, 'the retired one shows up in the list');
    await w.a.toggle();
    assert.equal(w.icon(), 'plus', 'a retired assistant does not count');
});

test('End in the box asks, then offers a fresh box', async () => {
    const w = await opened(RUNNING);
    w.confirm = false;
    await w.a.end();
    assert.equal(w.a.state(), 'running');
    w.confirm = true;
    await w.a.end();
    assert.equal(w.a.state(), 'starter');
});

test('Send passes text, files and the pair on, then shows the real chat', async () => {
    const w = await opened();
    const sending = w.a.onMessage(SEND);
    assert.equal(w.a.state(), 'starting');
    w.a.onMessage(SEND); // a second one while starting is ignored
    await sending;
    assert.equal(w.a.state(), 'running');
    assert.deepStrictEqual(w.calls.sends, [{ text: 'fix login', files: SEND.files, pair: A }]);
    assert.deepStrictEqual(w.calls.posts, [{ type: 'agent-chat-starter-sent' }]);
});

test('a failed start gives the message back with the reason, and Send works again', async () => {
    const w = await opened();
    w.sendResult = new Error('pick another');
    await w.a.onMessage(SEND);
    assert.equal(w.a.state(), 'starter');
    assert.deepStrictEqual(w.calls.posts, [{ type: 'agent-chat-starter-failed', error: 'pick another' }]);
    w.sendResult = RUNNING;
    await w.a.onMessage(SEND);
    assert.equal(w.a.state(), 'running');
});

test('an assistant started elsewhere is offered, never swapped over a draft', async () => {
    const w = await opened();
    w.found = RUNNING;
    await w.a.poll();
    assert.equal(w.a.state(), 'starter');
    assert.equal(w.last.offer.uuid, 'a1');
    await w.a.showOffer();
    assert.equal(w.a.state(), 'running');
    assert.equal(w.last.offer, null);
});

test('one started elsewhere turns a closed box into a down chevron', async () => {
    const w = await started(NONE);
    w.found = RUNNING;
    await w.a.poll();
    assert.equal(w.icon(), 'down');
    assert.deepStrictEqual(w.calls.loaded, []);
    w.found = PREPARED;
    await w.a.poll();
    assert.equal(w.icon(), 'down');
    w.found = NONE;
    await w.a.poll();
    assert.equal(w.icon(), 'plus');
});

test('when the assistant ends by itself, the box comes back', async () => {
    const w = await opened(RUNNING);
    w.found = NONE;
    await w.a.poll();
    assert.equal(w.a.state(), 'starter');
    assert.equal(w.last.open, true);
});

test('an unreachable chat says so, and Retry recovers', async () => {
    const w = world(RUNNING);
    w.loadFails = true;
    await w.a.start(null);
    assert.equal(w.a.state(), 'down');
    w.loadFails = false;
    await w.a.retry();
    assert.equal(w.a.state(), 'running');
});

test('an agent-chat without starter mode is reported, not shown', async () => {
    const w = await started(NONE);
    w.starterSpeaks = false;
    const opening = w.a.toggle();
    await new Promise((r) => setImmediate(r));
    assert.equal(w.a.state(), 'opening');
    w.timers.forEach((fn) => fn());
    await opening;
    assert.equal(w.a.state(), 'down');
});

test('the homepage has the server type what a session page would type', async () => {
    const w = await opened(RUNNING);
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

test('a failed interrupt is reported to a chat that asks, and the chat stays', async () => {
    const w = await opened(RUNNING);
    w.inputFails = true;
    w.a.onMessage({ type: 'agent-chat-interrupt', text: 'x', report_failure: true });
    await new Promise((r) => setImmediate(r));
    assert.deepStrictEqual(w.calls.posts, [{ type: 'agent-chat-interrupt-failed' }]);
    assert.equal(w.a.state(), 'running');
    // An older agent-chat would drop the answer: say it outside the chat.
    w.a.onMessage({ type: 'agent-chat-interrupt', text: 'x' });
    await new Promise((r) => setImmediate(r));
    assert.equal(w.a.state(), 'down');
});

test('Look opens the session page on its terminal', async () => {
    const w = await opened(RUNNING);
    w.a.onMessage({ type: 'agent-chat-open-terminal' });
    assert.deepStrictEqual(w.calls.went, [RUNNING.url + '&pane=agent-terminal']);
});

test('only session links replace the homepage', async () => {
    const w = await opened(RUNNING);
    for (const url of [PAGE + 'session/x?assistant=claude', PAGE + 'api/fork/y', 'https://evil.test/session/x', PAGE + 'api/server/reboot', 'javascript:alert(1)']) {
        w.a.onMessage({ type: 'agent-chat-open-link', url });
    }
    assert.deepStrictEqual(w.calls.went, [PAGE + 'session/x?assistant=claude', PAGE + 'api/fork/y']);
    assert.equal(isSessionLink('/session/x', PAGE), true);
});

test('a file link opens that file of the running session in a new tab', async () => {
    const w = await opened(RUNNING);
    for (const path of ['docs/a b.md', 'src/', '_md-serve-resolve?name=plan']) {
        w.a.onMessage({ type: 'agent-chat-open-files', path });
    }
    assert.deepStrictEqual(w.calls.tabs, [
        PAGE + 'proxy/a1/files/docs/a%20b.md?pretty=1',
        PAGE + 'proxy/a1/files/src/?pretty=1&listing=1',
        PAGE + 'proxy/a1/files/_md-serve-resolve?name=plan&pretty=1',
    ]);
    assert.deepStrictEqual(w.calls.went, [], 'the homepage stays');
});

test('a file link cannot lead out of the session\'s files', async () => {
    const w = await opened(RUNNING);
    for (const path of ['../../../api/fork/x', '%2e%2e/agentchat/', '', undefined, 7]) {
        w.a.onMessage({ type: 'agent-chat-open-files', path });
    }
    assert.deepStrictEqual(w.calls.tabs, []);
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
    // Without it agent-chat leaves file names as plain text.
    assert.equal(r.searchParams.get('files_url'), PAGE + 'proxy/a1/files/');
    assert.equal(s.searchParams.get('files_url'), null, 'no session, no files');
});

test("'/' in the text box lists the commands of the pair in the menu", async () => {
    const w = await started(NONE);
    await w.a.toggle();
    const ask = (id) => w.a.onMessage({ type: 'agent-chat-starter-complete', id, trigger: '/', query: 'se' });
    await ask(1);
    await w.pick(B);
    assert.deepEqual(w.calls.posts.at(-1), { type: 'agent-chat-starter-completions-changed' });
    await ask(2);
    assert.deepEqual(w.calls.commands, [{ pair: A, trigger: '/', query: 'se' }, { pair: B, trigger: '/', query: 'se' }]);
    assert.deepEqual(w.calls.posts.at(-1), { type: 'agent-chat-starter-completions', id: 2, results: [{ v: 'codex' }] });
    w.commandsFail = true;
    await ask(3);
    assert.deepEqual(w.calls.posts.at(-1), { type: 'agent-chat-starter-completions', id: 3, error: 'gone' });
    assert.deepEqual(w.calls.prepares, [], 'listing commands starts nothing');
});
