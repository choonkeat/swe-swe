/**
 * Unit tests for portal-view.js
 * Run with: node --test portal-view.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { isLocalAddress, addressWarning, nameHint, suggestedMachineName, portalSummary, emptyListText, sharedOnText, sharedLabel, refusedLines, recordingLinks, stopSharingQuestion, timeAgo, teamCardButtons, teamSessionUrl, teamSessionState, teamSessionNotice, goneText } from './portal-view.js';

test('addresses only this machine can open get a warning', () => {
    for (const a of ['http://localhost:1977', 'localhost', 'http://127.0.0.1:1977', '127.1.2.3', 'http://[::1]:80', 'http://0.0.0.0:1', 'http://3000.localhost']) {
        assert.equal(isLocalAddress(a), true, a);
        assert.notEqual(addressWarning(a), '', a);
    }
});

test('other addresses do not', () => {
    for (const a of ['https://team.example.com', 'http://192.168.1.5:1977', 'mybox', 'http://my-localhost.example', '', 'http://', null]) {
        assert.equal(isLocalAddress(a), false, String(a));
        assert.equal(addressWarning(a), '');
    }
});

test('the login name makes the suggested name, a made-up one is not', () => {
    assert.equal(suggestedMachineName(' Ann '), "Ann's machine");
    for (const n of ['User7', 'User1234', '', null]) assert.equal(suggestedMachineName(n), '', String(n));
    for (const n of ['User', 'User12345', 'Username1']) assert.equal(suggestedMachineName(n), n + "'s machine");
});

test('the name field says what the team sees when that differs', () => {
    assert.match(nameHint('', { role: 'off', default_name: 'swe-swe 7179' }), /leave this empty, your team sees "swe-swe 7179"/);
    assert.equal(nameHint('Ben', { role: 'off', default_name: 'x' }), '');
    assert.equal(nameHint('Ann', { role: 'member', default_name: 'Ann' }), '');
    assert.match(nameHint('Ben', { role: 'member', default_name: 'Ann' }), /sees "Ann" now\. Press Save name/);
    assert.match(nameHint(' ', { role: 'host', default_name: 'Ann' }), /sees "Ann" now\. Type a new name/);
    const taken = { role: 'member', default_name: 'Ann', team_name: 'Ann (2)' };
    assert.match(nameHint('Ann', taken), /already called "Ann", so your team sees "Ann \(2\)"/);
    assert.match(nameHint('Ben', taken), /sees "Ann \(2\)" now\. Press Save name/);
    assert.equal(nameHint('', { role: 'off' }), '');
    assert.equal(nameHint('', null), '');
});

test('summary names the portal and says what is wrong', () => {
    assert.equal(portalSummary(null), '');
    assert.equal(portalSummary({ role: 'off' }), '');
    assert.match(portalSummary({ role: 'host', hostname: 'h', boxes: [] }), /Nobody has joined/);
    assert.match(portalSummary({ role: 'host', hostname: 'h', boxes: [{ name: 'Ann' }, { name: 'Ben' }] }), /Connected: Ann, Ben\./);
    assert.equal(portalSummary({ role: 'member', hostname: 'h', status: 'connected' }), 'Connected to h.');
    assert.match(portalSummary({ role: 'member', hostname: 'h', status: 'reconnecting', error: 'cannot reach the host' }), /Trying to reach h.*cannot reach/);
    assert.match(portalSummary({ role: 'member', hostname: 'h', status: 'wrong_key', error: 'refused' }), /Not connected to h: refused/);
    assert.match(portalSummary({ role: 'member', hostname: 'h', status: 'connecting' }), /Connecting to h/);
});

test('an empty list says why', () => {
    assert.match(emptyListText({ role: 'host', hostname: 'h' }), /Nobody else on h is sharing/);
    assert.match(emptyListText({ role: 'member', hostname: 'h', status: 'connected' }), /Nobody else on h is sharing/);
    assert.match(emptyListText({ role: 'member', hostname: 'h', status: 'reconnecting' }), /Trying to reach h/);
});

test('the heading and the label say the same', () => {
    const host = { role: 'host', hostname: 'h' };
    assert.equal(sharedOnText(host), 'Shared on h');
    assert.equal(sharedLabel(host), 'Shared on h');
    assert.equal(sharedLabel({ role: 'member', hostname: 'h', status: 'connected' }), 'Shared on h');
    assert.equal(sharedLabel({ role: 'member', hostname: 'h', status: 'reconnecting' }), 'Shared on h (offline)');
});

test('buttons on a teammate\'s card', () => {
    const none = { noRoom: false, preview: false, leave: false };
    assert.deepEqual(teamCardButtons({}, false), none);
    assert.deepEqual(teamCardButtons({ joined: true }, false), none);
    assert.deepEqual(teamCardButtons({ preview: true }, false), { ...none, preview: true });
    assert.deepEqual(teamCardButtons({ preview: true, joined: true, offline: true }, false), none);
    assert.deepEqual(teamCardButtons({ preview: true }, true), { noRoom: true, preview: true, leave: false });
    assert.deepEqual(teamCardButtons({ joined: true }, true), { ...none, leave: true });
});

test('team cards', () => {
    assert.equal(teamSessionUrl({ uuid: 'u', assistant: 'claude', mode: 'chat' }), '/session/u?assistant=claude&session=chat');
    assert.equal(teamSessionUrl({ uuid: 'u', assistant: 'a&b' }), '/session/u?assistant=a%26b');
    assert.equal(teamSessionState({ busy: true, offline: true }), 'Not connected right now');
    assert.equal(teamSessionState({ busy: false }), 'Waiting for a reply');
    assert.equal(teamSessionState({}), '');
});

test('a joined page explains what is wrong', () => {
    const s = { uuid: 'u', box: 'Ann', version: '2.0', protocol: 1 };
    const st = { role: 'member', hostname: 'h', status: 'connected', version: '2.0', protocol: 1, sessions: [s] };
    const notice = (over, sess) => teamSessionNotice({ ...st, ...over, ...(sess && { sessions: [{ ...s, ...sess }] }) }, 'u', 'Ann');
    assert.equal(notice({}), null);
    assert.equal(teamSessionNotice(null, 'u', 'Ann'), null);
    assert.match(notice({ status: 'reconnecting', error: 'cannot reach the host' }).text, /Trying to reach h.*cannot reach/);
    assert.equal(notice({ status: 'reconnecting' }).problem, true);
    assert.match(notice({ status: 'wrong_key', error: 'refused' }).text, /Not connected to h: refused/);
    assert.match(notice({}, { offline: true }).text, /^Ann is not connected to h right now/);
    assert.match(notice({ role: 'host', status: undefined }, { offline: true }).text, /^Ann is not connected/);
    assert.match(teamSessionNotice(st, 'u', 'Ann', { chatReadOnly: true }).text, /^You can only read the chat: Ann runs/);
    assert.match(notice({ role: 'off' }).text, /not in a team portal any more/);
    // Versions: a warning, not a problem, and an offline box comes first.
    const v = notice({ version: '2.1' });
    assert.equal(v.problem, false);
    assert.match(v.text, /Ann runs swe-swe 2\.0, this machine runs 2\.1/);
    assert.match(notice({ protocol: 2 }).text, /Ann runs/);
    assert.match(notice({ version: '2.1' }, { offline: true }).text, /not connected/);
    assert.equal(notice({}, { version: '', protocol: 0 }), null);
});

test('a session that is over says how', () => {
    assert.match(goneText('Ann', { canRejoin: true }), /still running on Ann/);
    assert.match(goneText('Ann', { reason: 'ended' }), /has ended/);
    assert.match(goneText('Ann', { reason: 'unshared' }), /still running on Ann.*not shared any more/);
    assert.match(goneText('Ann', {}), /ended or is not shared any more/);
});

test('settings mention a box that speaks another protocol', () => {
    const boxes = [{ name: 'Ann', protocol: 1, version: '2.0' }, { name: 'Ben', protocol: 2, version: '3.0' }];
    assert.match(portalSummary({ role: 'host', hostname: 'h', protocol: 1, version: '2.0', boxes }), /Ben runs swe-swe 3\.0, this machine runs 2\.0/);
    assert.doesNotMatch(portalSummary({ role: 'host', hostname: 'h', protocol: 1, version: '2.5', boxes: boxes.slice(0, 1) }), /runs swe-swe/);
    assert.match(portalSummary({ role: 'member', status: 'connected', hostname: 'h', protocol: 1, version: '2.0', boxes: boxes.slice(1) }), /Ben runs/);
});

test('a recording has a link for each thing it recorded', () => {
    assert.deepEqual(recordingLinks({ uuid: 'r', terminals: ['t1', 't2'], chat: true }), [
        { label: 'Terminal', href: '/recording/r-t1' },
        { label: 'Terminal', href: '/recording/r-t2' },
        { label: 'Chat', href: '/recording/r/chat' },
        { label: 'Agent', href: '/recording/r' },
    ]);
    assert.deepEqual(recordingLinks({ uuid: 'r' }), [{ label: 'Agent', href: '/recording/r' }]);
});

test('times read as on our own recordings', () => {
    const now = Date.parse('2026-12-28T12:00:00Z');
    for (const [mins, want] of [[-5, 'just now'], [0, 'just now'], [1, '1m ago'], [59, '59m ago'], [60, '1h ago'], [1439, '23h ago'], [1440, 'yesterday'], [2880, '2 days ago']]) {
        assert.equal(timeAgo(new Date(now - mins * 60000).toISOString(), now), want);
    }
    assert.equal(timeAgo('', now), 'just now');
});

test('the question before unsharing says who keeps the recording', () => {
    assert.match(stopSharingQuestion('Ann'), /for everyone .*not deleted: Ann keeps it/);
    assert.match(stopSharingQuestion(''), /not deleted: this machine keeps it/);
});

test('a machine the portal refuses is told so, everywhere it says "shared"', () => {
    const st = { role: 'member', hostname: 'h', status: 'refused', error: 'too old; update it' };
    assert.equal(portalSummary(st), 'Not connected to h: too old; update it.');
    assert.equal(emptyListText(st), portalSummary(st));
    assert.equal(sharedLabel(st), 'Not shared on h: update swe-swe');
    assert.deepEqual(teamSessionNotice(st, 'u', 'Ann'), { problem: true, text: portalSummary(st) });
});

test('the host is told who was refused and what to ask them', () => {
    const now = Date.parse('2026-12-29T12:00:00Z');
    const ann = { name: 'Ann', version: '2.49.0', last_try: '2026-12-29T11:55:00Z' };
    assert.deepEqual(refusedLines({ role: 'host', refused: [ann, { ...ann, name: 'Ben', version: '' }] }, now), [
        'Ann was refused: its swe-swe (2.49.0) is too old, so it would give everyone full control of its shared sessions. Ask them to update it. Last try: 5m ago.',
        'Ben was refused: its swe-swe is too old, so it would give everyone full control of its shared sessions. Ask them to update it. Last try: 5m ago.',
    ]);
    assert.match(refusedLines({ role: 'host', refused: [{ ...ann, version: '2.50.0', protocol: 2 }] }, now)[0],
        /\(2\.50\.0\) is too old, so it cannot prove which machine it is\. Ask/);
    assert.deepEqual(refusedLines({ role: 'member', status: 'connected' }), []);
    assert.deepEqual(refusedLines(null), []);
});
