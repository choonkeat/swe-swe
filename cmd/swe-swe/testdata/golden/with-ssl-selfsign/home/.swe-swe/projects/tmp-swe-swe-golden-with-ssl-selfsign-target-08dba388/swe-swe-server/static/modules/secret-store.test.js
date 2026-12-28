import { test } from 'node:test';
import assert from 'node:assert';
import { webcrypto } from 'node:crypto';
import { PROTECTION, createSecretStore } from './secret-store.js';

const CREDS = 'swe-swe-creds:github.com';
const ENV = 'swe-swe-env:https://x|1';

function fakeStorage(entries = {}) {
    const m = new Map(Object.entries(entries));
    return {
        get length() { return m.size; },
        key: (i) => [...m.keys()][i] ?? null,
        getItem: (k) => m.get(k) ?? null,
        setItem: (k, v) => { m.set(k, String(v)); },
        removeItem: (k) => { m.delete(k); },
        dump: () => JSON.stringify([...m]),
        has: (k) => m.has(k),
    };
}
// Stands in for the server: a key per password and salt.
const server = (password) => async (salt, earlier) => {
    const p = earlier || password;
    if (!p) return '';
    const hash = await webcrypto.subtle.digest('SHA-256', new TextEncoder().encode(p + salt));
    return Buffer.from(hash).toString('base64');
};
function fakeLocks() {
    let last = Promise.resolve();
    return { request: (_, fn) => (last = last.then(fn, fn)) };
}
async function openStore(storage, { password = 'one', crypto = webcrypto, fetchKey = server(password), locks = fakeLocks() } = {}) {
    const s = createSecretStore({ storage, crypto, fetchKey, locks });
    await s.ready;
    return s;
}

test('existing readable secrets are encrypted by themselves, the rest is left alone', async () => {
    const disk = fakeStorage({ [CREDS]: '{"token":"TOPSECRET"}', [ENV]: 'A=TOPSECRET', 'swe-swe-username': 'Ann' });
    const s = await openStore(disk);
    assert.strictEqual(s.protection, PROTECTION.ENCRYPTED);
    assert.ok(!disk.dump().includes('TOPSECRET'));
    assert.strictEqual(disk.has(CREDS), false);
    assert.strictEqual(disk.getItem('swe-swe-username'), 'Ann');
    assert.strictEqual(s.getItem(CREDS), '{"token":"TOPSECRET"}');
    const again = await openStore(disk);
    assert.strictEqual(again.getItem(ENV), 'A=TOPSECRET');
    assert.deepStrictEqual(Array.from({ length: again.length }, (_, i) => again.key(i)).sort(), [CREDS, ENV, 'swe-swe-username'].sort());
});

test('set, change, remove; large and non-English values', async () => {
    const disk = fakeStorage();
    const s = await openStore(disk);
    const big = 'K=\u00e9\u{1F511}'.repeat(100000);
    s.setItem(ENV, 'old');
    s.setItem(ENV, big);
    assert.strictEqual(s.getItem(ENV), big);
    s.setItem(CREDS, 'x');
    s.removeItem(CREDS);
    await s.flush();
    const again = await openStore(disk);
    assert.strictEqual(again.getItem(ENV), big);
    assert.strictEqual(again.getItem(CREDS), null);
    assert.ok(!disk.dump().includes('github'));
});

test('a readable entry is newer than an encrypted one', async () => {
    const disk = fakeStorage({ [CREDS]: 'old' });
    await openStore(disk);
    disk.setItem(CREDS, 'new'); // an older version of the page wrote it
    assert.strictEqual((await openStore(disk)).getItem(CREDS), 'new');
    assert.strictEqual(disk.has(CREDS), false);
});

test('set before ready is kept', async () => {
    const disk = fakeStorage({ [CREDS]: 'old' });
    const s = createSecretStore({ storage: disk, crypto: webcrypto, fetchKey: server('one'), locks: fakeLocks() });
    s.setItem(CREDS, 'new');
    assert.strictEqual(s.getItem(CREDS), 'new');
    await s.ready;
    await s.flush();
    assert.strictEqual((await openStore(disk)).getItem(CREDS), 'new');
    assert.strictEqual(disk.has(CREDS), false);
});

test('a page that closes before the encrypting is done loses nothing', async () => {
    const disk = fakeStorage();
    const s = await openStore(disk);
    s.setItem(CREDS, 'x');
    s.pageHidden();
    assert.strictEqual(disk.getItem(CREDS), 'x');
    await s.flush(); // the page came back
    assert.strictEqual(disk.has(CREDS), false);
    assert.strictEqual(s.getItem(CREDS), 'x');
});

test('password changed: kept but locked, back with the earlier password', async () => {
    const disk = fakeStorage({ [CREDS]: 'a', [ENV]: 'b' });
    await openStore(disk, { password: 'one' });
    const s = await openStore(disk, { password: 'two' });
    assert.deepStrictEqual(s.lockedNames().sort(), [CREDS, ENV].sort());
    assert.strictEqual(s.getItem(CREDS), null);
    assert.strictEqual(await s.unlock('wrong'), 0);
    assert.strictEqual(s.lockedNames().length, 2);
    assert.strictEqual(await s.unlock('one'), 2);
    assert.deepStrictEqual(s.lockedNames(), []);
    const again = await openStore(disk, { password: 'two' });
    assert.strictEqual(again.getItem(CREDS), 'a');
    assert.strictEqual(again.getItem(ENV), 'b');
});

test('a locked secret can be entered again, or forgotten', async () => {
    const disk = fakeStorage({ [CREDS]: 'a', [ENV]: 'b' });
    await openStore(disk, { password: 'one' });
    const s = await openStore(disk, { password: 'two' });
    s.setItem(CREDS, 'new');
    s.removeItem(ENV);
    await s.flush();
    assert.deepStrictEqual(s.lockedNames(), []);
    const again = await openStore(disk, { password: 'two' });
    assert.strictEqual(again.getItem(CREDS), 'new');
    assert.strictEqual(again.getItem(ENV), null);
});

test('without encryption secrets stay readable and usable', async () => {
    for (const [opts, protection] of [
        [{ crypto: null }, PROTECTION.HTTP],
        [{ password: '' }, PROTECTION.NO_PASSWORD],
        [{ fetchKey: async () => { throw new Error('offline'); } }, PROTECTION.UNAVAILABLE],
    ]) {
        const disk = fakeStorage({ [CREDS]: 'a' });
        const s = await openStore(disk, opts);
        assert.strictEqual(s.protection, protection);
        assert.strictEqual(s.getItem(CREDS), 'a');
        s.setItem(ENV, 'b');
        assert.strictEqual(disk.getItem(ENV), 'b');
        assert.strictEqual((await openStore(disk)).getItem(ENV), 'b'); // and is encrypted later
    }
});

test('no key this time: encrypted secrets are left untouched', async () => {
    const disk = fakeStorage({ [CREDS]: 'a' });
    await openStore(disk);
    const before = disk.dump();
    const s = await openStore(disk, { fetchKey: async () => { throw new Error('offline'); } });
    assert.strictEqual(disk.dump(), before);
    assert.deepStrictEqual(s.lockedNames(), [CREDS]);
    assert.strictEqual((await openStore(disk)).getItem(CREDS), 'a');
});

test('storage full: the readable copy is not removed', async () => {
    const disk = fakeStorage({ [CREDS]: 'a' });
    const set = disk.setItem;
    disk.setItem = (k, v) => { if (k.startsWith('swe-swe-enc:')) throw new Error('quota'); set(k, v); };
    const s = await openStore(disk);
    assert.strictEqual(disk.getItem(CREDS), 'a');
    s.setItem(ENV, 'b');
    await s.flush();
    assert.strictEqual(disk.getItem(ENV), 'b');
    assert.strictEqual(s.getItem(ENV), 'b');
});

test('entries cannot be swapped or altered', async () => {
    const disk = fakeStorage({ [CREDS]: 'a', [ENV]: 'b' });
    await openStore(disk);
    const a = disk.getItem('swe-swe-enc:' + CREDS);
    disk.setItem('swe-swe-enc:' + ENV, a);
    disk.setItem('swe-swe-enc:' + CREDS, 'junk');
    const s = await openStore(disk);
    assert.strictEqual(s.getItem(ENV), null);
    assert.strictEqual(s.getItem(CREDS), null);
});

test('another tab: changes, removals and the move reach this one', async () => {
    const disk = fakeStorage({ [CREDS]: 'a' });
    const locks = fakeLocks();
    const [one, two] = await Promise.all([openStore(disk, { locks }), openStore(disk, { locks })]);
    assert.strictEqual(one.getItem(CREDS), 'a');
    assert.strictEqual(two.getItem(CREDS), 'a');
    const heard = [];
    two.onChange((name) => heard.push(name));
    const event = () => two.storageChanged({ key: 'swe-swe-enc:' + CREDS, newValue: disk.getItem('swe-swe-enc:' + CREDS) });
    one.setItem(CREDS, 'b');
    await one.flush();
    await event();
    assert.strictEqual(two.getItem(CREDS), 'b');
    one.removeItem(CREDS);
    await event();
    assert.strictEqual(two.getItem(CREDS), null);
    assert.deepStrictEqual(heard, [CREDS, CREDS]);
});
