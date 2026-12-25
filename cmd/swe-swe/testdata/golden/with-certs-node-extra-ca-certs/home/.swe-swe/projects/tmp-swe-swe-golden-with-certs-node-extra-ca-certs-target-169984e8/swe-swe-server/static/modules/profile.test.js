/**
 * Unit tests for profile.js
 * Run with: node --test profile.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { EMOJI, ICON_KEY, ID_KEY, firstEmoji, iconKind, isMadeUpName, middleSquare, readProfile } from './profile.js';

const store = (init = {}) => {
    const m = new Map(Object.entries(init));
    return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)) };
};

test('the id is made once and outlives a new name and icon', () => {
    const s = store();
    const a = readProfile(s, 'Ann');
    assert.match(a.id, /^[0-9a-f]{32}$/);
    assert.deepStrictEqual(a, { id: a.id, name: 'Ann', icon: '' });
    s.setItem(ICON_KEY, '#be185d');
    assert.deepStrictEqual(readProfile(s, 'Annie'), { id: a.id, name: 'Annie', icon: '#be185d' });
    assert.notStrictEqual(readProfile(store(), 'Ann').id, a.id);
    assert.strictEqual(readProfile(store({ [ID_KEY]: 'x' }), 'Ann').id, 'x');
});

test('iconKind', () => {
    assert.deepStrictEqual(['', '#0f766e', EMOJI[0], 'data:image/jpeg;base64,eA=='].map(iconKind), ['letter', 'letter', 'emoji', 'photo']);
});

test('only the given name counts as made up', () => {
    assert.deepStrictEqual(['User1', 'User4821', 'User48215', 'User', 'Ann', '', undefined].map(isMadeUpName),
        [true, true, false, false, false, false, false]);
});

test('firstEmoji keeps joined emoji and flags whole, and ignores text', () => {
    const family = '\u{1F469}\u200D\u{1F4BB}';
    assert.strictEqual(firstEmoji('hi ' + family + EMOJI[1]), family);
    assert.strictEqual(firstEmoji('\u{1F1F8}\u{1F1EC}'), '\u{1F1F8}\u{1F1EC}');
    assert.strictEqual(firstEmoji('\u{1F44D}\u{1F3FD}!'), '\u{1F44D}\u{1F3FD}');
    for (const e of EMOJI) assert.strictEqual(firstEmoji(e), e);
    assert.strictEqual(firstEmoji('abc 123 #'), '');
    assert.strictEqual(firstEmoji(''), '');
});

test('middleSquare takes the middle', () => {
    assert.deepStrictEqual(middleSquare(400, 200), { x: 100, y: 0, side: 200 });
    assert.deepStrictEqual(middleSquare(100, 300), { x: 0, y: 100, side: 100 });
});
