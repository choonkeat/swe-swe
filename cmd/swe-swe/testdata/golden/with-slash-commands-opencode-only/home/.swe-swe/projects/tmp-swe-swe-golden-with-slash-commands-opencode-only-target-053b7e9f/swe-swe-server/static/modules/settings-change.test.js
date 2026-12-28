/**
 * Unit tests for settings-change.js
 * Run with: node --test settings-change.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { applyInBrowser, changeIdFromHash, changeRows, touchesBrowser } from './settings-change.js';

const storage = (o = {}) => ({ getItem: (k) => (k in o ? o[k] : null) });

test('a browser with nothing saved shows the defaults', () => {
    const rows = changeRows([
        { setting: 'theme', label: 'Theme', value: 'dark' },
        { setting: 'server_color', label: 'Color', value: '#112233' },
        { setting: 'username', label: 'Name', value: 'Ann' },
        { setting: 'chatlog_screenshots', label: 'Shots', value: 'small' },
        { setting: 'machine_name', label: 'Machine', value: 'Box', current: '' },
    ], storage());
    assert.deepEqual(rows.map((r) => [r.from, r.to]), [
        ['System', 'Dark'], ['#7c3aed', '#112233'], ['Not set', 'Ann'], ['Placeholders', 'Small'], ['Not set', 'Box'],
    ]);
    assert.deepEqual(rows.map((r) => r.color), [false, true, false, false, false]);
});

test('a made-up name counts as not set, and an equal value as the same', () => {
    assert.equal(changeRows([{ setting: 'username', value: 'Ann' }], storage({ 'swe-swe-username': 'User12' }))[0].from, 'Not set');
    assert.equal(changeRows([{ setting: 'theme', value: 'dark' }], storage({ 'swe-swe-theme-mode': 'dark' }))[0].same, true);
});

test('a setting this page does not know gives no rows at all', () => {
    for (const setting of ['env', 'constructor', '__proto__']) {
        assert.equal(changeRows([{ setting: 'theme', value: 'dark' }, { setting, value: 'x' }], storage()), null);
    }
});

test('only the browser settings are applied here', () => {
    const done = [];
    const changes = [
        { setting: 'theme', value: 'dark' }, { setting: 'server_color', value: '#112233' },
        { setting: 'username', value: 'Ann' }, { setting: 'chatlog_screenshots', value: 'none' },
        { setting: 'machine_name', value: 'Box' },
    ];
    applyInBrowser(changes, {
        setTheme: (v) => done.push('theme=' + v),
        setColor: (v) => done.push('color=' + v),
        store: (k, v) => done.push(k + '=' + v),
    });
    assert.deepEqual(done, ['theme=dark', 'color=#112233', 'swe-swe-username=Ann', 'swe-swe-chatlog-assets=none']);
    assert.equal(touchesBrowser(changes), true);
    assert.equal(touchesBrowser(changes.slice(4)), false);
});

test('only a well-formed link opens the dialog', () => {
    const id = 'a1'.repeat(16);
    assert.equal(changeIdFromHash('#change/' + id), id);
    for (const h of ['', '#change/', '#change/../x', '#change/' + id + '/apply', '#settings/env']) assert.equal(changeIdFromHash(h), '');
});
