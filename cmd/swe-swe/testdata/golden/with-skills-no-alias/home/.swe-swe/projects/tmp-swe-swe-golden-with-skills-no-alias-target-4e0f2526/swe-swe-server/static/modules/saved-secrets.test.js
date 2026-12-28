import { test } from 'node:test';
import assert from 'node:assert';
import {
    describeSecrets, dropOldSigningCopy, forgetAllSecrets, forgetSigningKey, pickSigningKey, signingKeyInUse,
} from './saved-secrets.js';

const OLD = 'swe-swe-signing:default';

function fakeStorage(entries) {
    const m = new Map(Object.entries(entries).map(([k, v]) => [k, typeof v === 'string' ? v : JSON.stringify(v)]));
    return {
        get length() { return m.size; },
        key: (i) => [...m.keys()][i] ?? null,
        getItem: (k) => m.get(k) ?? null,
        setItem: (k, v) => m.set(k, String(v)),
        removeItem: (k) => m.delete(k),
        keys: () => [...m.keys()],
    };
}
const saved = (pem, savedAt = 1) => ({ pem, label: 'l-' + pem, savedAt });

test('forget all removes every secret and consent, and nothing else', () => {
    const s = fakeStorage({
        'swe-swe-creds:github.com': { token: 't' },
        'swe-swe-creds:gitlab.com': { token: 't' },
        'swe-swe:signing-key:SHA256:a': saved('A'),
        [OLD]: { privateKey: 'B' },
        'swe-swe:signing-trust:https://x|1': { fingerprint: 'SHA256:a' },
        'swe-swe-env:https://x|1': 'A=1',
        'swe-swe-server-env:https://x': 'A=1',
        'swe-swe-server-tunnel:https://x': 'A=1',
        'swe-swe-username': 'Ann',
        'swe-swe-theme-mode': 'dark',
    });
    assert.deepStrictEqual(describeSecrets(s), [
        '2 git logins', '2 signing keys', 'Environment variables for 1 repo',
        'Environment variables for all new sessions', 'Tunnel secrets',
    ]);
    forgetAllSecrets(s);
    assert.deepStrictEqual(s.keys(), ['swe-swe-username', 'swe-swe-theme-mode']);
    assert.deepStrictEqual(describeSecrets(s), []);
});

test('the old copy goes when the key is saved the normal way', () => {
    const s = fakeStorage({ [OLD]: { privateKey: 'A\n' }, 'swe-swe:signing-key:SHA256:a': saved('A') });
    dropOldSigningCopy(s);
    assert.deepStrictEqual(s.keys(), ['swe-swe:signing-key:SHA256:a']);
});

test('the old copy stays when it is the only one', () => {
    const s = fakeStorage({ [OLD]: { privateKey: 'B', label: 'b' }, 'swe-swe:signing-key:SHA256:a': saved('A') });
    dropOldSigningCopy(s);
    assert.strictEqual(s.keys().length, 2);
    assert.deepStrictEqual(pickSigningKey(s), { fingerprint: '', pem: 'B', label: 'b' });
});

test('an old copy without a key goes', () => {
    for (const v of ['{}', 'not json', '{"privateKey":" "}']) {
        const s = fakeStorage({ [OLD]: v });
        dropOldSigningCopy(s);
        assert.deepStrictEqual(s.keys(), []);
    }
});

test('pick: the preferred key, else the one saved last', () => {
    const s = fakeStorage({
        'swe-swe:signing-key:SHA256:a': saved('A', 1),
        'swe-swe:signing-key:SHA256:b': saved('B', 9),
        'swe-swe:signing-key:SHA256:broken': 'not json',
    });
    assert.strictEqual(pickSigningKey(s, ['', 'SHA256:a']).pem, 'A');
    assert.strictEqual(pickSigningKey(s, ['SHA256:gone']).pem, 'B');
    assert.strictEqual(pickSigningKey(fakeStorage({})), null);
});

test('forgetting a key removes both copies of it, not another key', () => {
    const s = fakeStorage({
        [OLD]: { privateKey: 'A' }, 'swe-swe:signing-key:SHA256:a': saved('A'), 'swe-swe:signing-key:SHA256:b': saved('B'),
    });
    forgetSigningKey(s, pickSigningKey(s, ['SHA256:a']));
    assert.deepStrictEqual(s.keys(), ['swe-swe:signing-key:SHA256:b']);
});

test('in use: only when a repo is bound to that key', () => {
    const s = fakeStorage({ 'swe-swe:signing-trust:https://x|1': { fingerprint: 'SHA256:a' }, 'swe-swe:signing-trust:https://x|2': 'bad' });
    assert.strictEqual(signingKeyInUse(s, 'SHA256:a'), true);
    assert.strictEqual(signingKeyInUse(s, 'SHA256:b'), false);
    assert.strictEqual(signingKeyInUse(s, ''), false);
});
