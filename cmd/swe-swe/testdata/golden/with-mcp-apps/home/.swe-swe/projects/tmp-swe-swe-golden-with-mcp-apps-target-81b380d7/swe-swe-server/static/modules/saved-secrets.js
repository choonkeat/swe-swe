/**
 * The secrets this browser keeps: which entries they are, and forgetting them.
 * A new kind of secret must be added to KINDS, or it is not encrypted and
 * "Forget all" leaves it behind. `storage` is the store from secrets.js.
 * @module saved-secrets
 */

const SIGNING_KEY = 'swe-swe:signing-key:'; // + fingerprint
const SIGNING_TRUST = 'swe-swe:signing-trust:'; // + origin|init_sha
/** A second copy of the last signing key, written until December 2026. */
const OLD_SIGNING_KEY = 'swe-swe-signing:default';

const count = (one) => (n) => `${n} ${one}${n === 1 ? '' : 's'}`;
const signingKeyCount = count('signing key');

const KINDS = [
    { prefix: 'swe-swe-creds:', text: count('git login') },
    { prefix: SIGNING_KEY, text: signingKeyCount },
    { prefix: OLD_SIGNING_KEY, text: signingKeyCount },
    { prefix: 'swe-swe-env:', text: (n) => 'Environment variables for ' + count('repo')(n) },
    { prefix: 'swe-swe-server-env:', text: () => 'Environment variables for all new sessions' },
    { prefix: 'swe-swe-server-tunnel:', text: () => 'Tunnel secrets' },
];

/** Whether an entry is a secret, and so is kept encrypted (secret-store.js). */
export function isSecretKey(key) {
    return KINDS.some((k) => key.startsWith(k.prefix));
}

function keysOf(storage) {
    return Array.from({ length: storage.length }, (_, i) => storage.key(i));
}

function readJSON(storage, key) {
    try {
        return JSON.parse(storage.getItem(key));
    } catch (e) {
        return null;
    }
}

/** What is saved, for people: ['2 git logins', '1 signing key']. */
export function describeSecrets(storage) {
    const keys = keysOf(storage);
    const counts = new Map(); // in the order of KINDS; the browser's own order is arbitrary
    for (const { prefix, text } of KINDS) {
        const n = keys.filter((k) => k.startsWith(prefix)).length + (counts.get(text) || 0);
        if (n) counts.set(text, n);
    }
    return [...counts].map(([text, n]) => text(n));
}

/** Remove every secret, and the consents to send them by themselves. */
export function forgetAllSecrets(storage) {
    for (const key of keysOf(storage)) {
        if (key.startsWith(SIGNING_TRUST) || isSecretKey(key)) storage.removeItem(key);
    }
}

function signingKeys(storage) {
    return keysOf(storage)
        .filter((k) => k.startsWith(SIGNING_KEY))
        .map((k) => ({ fingerprint: k.slice(SIGNING_KEY.length), bag: readJSON(storage, k) }))
        .filter(({ bag }) => bag && bag.pem)
        .map(({ fingerprint, bag }) => ({ fingerprint, pem: bag.pem, label: bag.label || '', savedAt: bag.savedAt || 0 }));
}

/**
 * Remove the old second copy when its key is also saved the normal way. When it
 * is not, it is the only copy: it stays until it is saved again or forgotten.
 */
export function dropOldSigningCopy(storage) {
    if (storage.getItem(OLD_SIGNING_KEY) === null) return; // none, or it cannot be read now
    const old = readJSON(storage, OLD_SIGNING_KEY);
    const pem = ((old && old.privateKey) || '').trim();
    if (!pem || signingKeys(storage).some((k) => k.pem.trim() === pem)) storage.removeItem(OLD_SIGNING_KEY);
}

/**
 * The signing key to show in a session's Settings: the one bound to this repo,
 * else the one the server has, else the one saved last. Null when none is.
 * @param {Storage} storage
 * @param {string[]} fingerprints - preferred ones, best first
 * @returns {{fingerprint: string, pem: string, label: string}|null}
 *     fingerprint is '' for the old copy
 */
export function pickSigningKey(storage, fingerprints = []) {
    const keys = signingKeys(storage);
    for (const fp of fingerprints) {
        const key = fp && keys.find((k) => k.fingerprint === fp);
        if (key) return key;
    }
    const old = readJSON(storage, OLD_SIGNING_KEY);
    if (old && old.privateKey) return { fingerprint: '', pem: old.privateKey, label: old.label || '' };
    return keys.sort((a, b) => b.savedAt - a.savedAt)[0] || null;
}

/** Whether a repo on this browser is set to send this key by itself. */
export function signingKeyInUse(storage, fingerprint) {
    return !!fingerprint && keysOf(storage).some((k) => {
        if (!k.startsWith(SIGNING_TRUST)) return false;
        const trust = readJSON(storage, k);
        return !!trust && trust.fingerprint === fingerprint;
    });
}

/** Remove one signing key, and the old copy if it holds the same one. */
export function forgetSigningKey(storage, key) {
    storage.removeItem(key.fingerprint ? SIGNING_KEY + key.fingerprint : OLD_SIGNING_KEY);
    const old = readJSON(storage, OLD_SIGNING_KEY);
    if (old && (old.privateKey || '').trim() === key.pem.trim()) storage.removeItem(OLD_SIGNING_KEY);
}
