/**
 * Unit tests for portal-view.js
 * Run with: node --test portal-view.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { isLocalAddress, addressWarning, portalSummary, emptyListText, teamSessionUrl, teamSessionState } from './portal-view.js';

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
    assert.match(emptyListText({ role: 'host', hostname: 'h' }), /Nobody on h is sharing/);
    assert.match(emptyListText({ role: 'member', hostname: 'h', status: 'connected' }), /Nobody on h is sharing/);
    assert.match(emptyListText({ role: 'member', hostname: 'h', status: 'reconnecting' }), /Trying to reach h/);
});

test('team cards', () => {
    assert.equal(teamSessionUrl({ uuid: 'u', assistant: 'claude', mode: 'chat' }), '/session/u?assistant=claude&session=chat');
    assert.equal(teamSessionUrl({ uuid: 'u', assistant: 'a&b' }), '/session/u?assistant=a%26b');
    assert.equal(teamSessionState({ busy: true, offline: true }), 'Not connected right now');
    assert.equal(teamSessionState({ busy: false }), 'Waiting for a reply');
    assert.equal(teamSessionState({}), '');
});
