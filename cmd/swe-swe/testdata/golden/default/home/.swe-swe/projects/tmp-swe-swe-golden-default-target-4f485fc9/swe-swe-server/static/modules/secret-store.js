/**
 * localStorage, with the secrets in it encrypted. Same methods as Storage, so
 * callers use it in its place; entries that are not secrets pass straight
 * through. docs/adr/0048 has the why.
 *
 * Decrypting is asynchronous and Storage is not, so everything is decrypted
 * once, when the page loads (`ready`), and then answered from memory.
 *
 * A secret X is kept as "swe-swe-enc:X". A readable X is newer than that: it
 * comes from an older version, or was written while there was no key. It is
 * encrypted on the next page load and only then removed.
 * @module secret-store
 */

import { isSecretKey } from './saved-secrets.js';

const PREFIX = 'swe-swe-enc:';
const SALT_KEY = 'swe-swe-enc-salt';

const toBase64 = (bytes) => btoa(Array.from(bytes, (b) => String.fromCharCode(b)).join(''));
const fromBase64 = (text) => Uint8Array.from(atob(text), (c) => c.charCodeAt(0));

/** How secrets are kept in this browser, and why. */
export const PROTECTION = {
    ENCRYPTED: 'encrypted',
    /** Browsers encrypt on https and localhost only. */
    HTTP: 'http',
    /** The server has no login password, so nothing to make a key from. */
    NO_PASSWORD: 'no-password',
    /** The key could not be fetched. What is encrypted stays as it is. */
    UNAVAILABLE: 'unavailable',
};

/**
 * @param {object} env
 * @param {Storage} env.storage - localStorage
 * @param {Crypto|null} env.crypto - null where the browser does not encrypt
 * @param {(salt: string, earlierPassword?: string) => Promise<string>} env.fetchKey
 *     base64, or '' when the server has no password
 * @param {LockManager} [env.locks] - keeps tabs from writing at the same time
 */
export function createSecretStore({ storage, crypto, fetchKey, locks }) {
    const memory = new Map(); // decrypted
    const pending = new Map(); // set, not yet encrypted
    const locked = new Set(); // encrypted with a key we do not have
    const listeners = [];
    let key = null;
    let loaded = false;
    let queue = Promise.resolve();

    const alone = (fn) => (locks ? locks.request('swe-swe-secrets', fn) : fn());
    const enqueue = (fn) => (queue = queue.then(() => alone(fn)).catch((e) => console.warn('[secrets]', e)));
    const importKey = (b64) => crypto.subtle.importKey('raw', fromBase64(b64), 'AES-GCM', false, ['encrypt', 'decrypt']);
    // The name is part of what is encrypted, so entries cannot be swapped.
    const params = (iv, name) => ({ name: 'AES-GCM', iv, additionalData: new TextEncoder().encode(name) });

    async function seal(name, value) {
        const iv = crypto.getRandomValues(new Uint8Array(12));
        const data = await crypto.subtle.encrypt(params(iv, name), key, new TextEncoder().encode(value));
        return '1.' + toBase64(iv) + '.' + toBase64(new Uint8Array(data));
    }
    /** Null when it cannot be read with this key. */
    async function open(name, sealed, withKey = key) {
        try {
            const [version, iv, data] = sealed.split('.');
            if (version !== '1') return null;
            return new TextDecoder().decode(await crypto.subtle.decrypt(params(fromBase64(iv), name), withKey, fromBase64(data)));
        } catch (e) {
            return null;
        }
    }

    function rawKeys() {
        return Array.from({ length: storage.length }, (_, i) => storage.key(i));
    }
    function names() {
        const own = rawKeys().filter((k) => !k.startsWith(PREFIX) && k !== SALT_KEY);
        return [...new Set([...own, ...memory.keys(), ...pending.keys()])];
    }

    // Encrypt, read back, compare. `current` tells whether the value is still
    // the one to keep. False when it is not, or it did not work.
    async function writeSealed(name, value, current) {
        const sealed = await seal(name, value);
        if (!current()) return false;
        storage.setItem(PREFIX + name, sealed);
        const back = await open(name, storage.getItem(PREFIX + name) || '');
        return back === value && current();
    }

    async function writePending(name) {
        if (!pending.has(name)) return;
        const value = pending.get(name);
        const current = () => pending.get(name) === value;
        let ok = false;
        try {
            ok = !!key && (await writeSealed(name, value, current));
        } catch (e) { /* storage is full: try the readable way */ }
        if (!current()) return; // changed or removed meanwhile
        if (ok) {
            memory.set(name, value);
            storage.removeItem(name);
        } else {
            storage.setItem(name, value);
            storage.removeItem(PREFIX + name);
            memory.delete(name);
        }
        pending.delete(name);
    }

    async function encryptReadable() {
        for (const name of rawKeys().filter(isSecretKey)) {
            const value = storage.getItem(name);
            if (value === null || pending.has(name)) continue;
            const current = () => storage.getItem(name) === value;
            try {
                if (!(await writeSealed(name, value, current))) continue;
            } catch (e) {
                continue; // stays readable; next page load tries again
            }
            memory.set(name, value);
            locked.delete(name);
            storage.removeItem(name);
        }
    }

    async function load() {
        for (const raw of rawKeys().filter((k) => k.startsWith(PREFIX))) {
            const name = raw.slice(PREFIX.length);
            const value = key ? await open(name, storage.getItem(raw) || '') : null;
            if (value === null) locked.add(name);
            else memory.set(name, value);
        }
    }

    async function start() {
        if (!crypto || !crypto.subtle) {
            store.protection = PROTECTION.HTTP;
        } else {
            try {
                const b64 = await fetchKey(await alone(() => salt()));
                if (b64) key = await importKey(b64);
                store.protection = key ? PROTECTION.ENCRYPTED : PROTECTION.NO_PASSWORD;
            } catch (e) {
                console.warn('[secrets] no key:', e);
                store.protection = PROTECTION.UNAVAILABLE;
            }
        }
        await alone(async () => {
            await load();
            if (key) await encryptReadable();
        });
    }

    function salt() {
        let value = storage.getItem(SALT_KEY);
        if (!/^[0-9a-f]{32}$/.test(value || '')) {
            value = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
            storage.setItem(SALT_KEY, value);
        }
        return value;
    }

    const store = {
        /** One of PROTECTION, once ready. */
        protection: '',
        /** Resolves when saved secrets can be read. Never rejects. */
        ready: null,

        get length() { return names().length; },
        key: (i) => names()[i] ?? null,
        getItem(name) {
            if (pending.has(name)) return pending.get(name);
            return storage.getItem(name) ?? memory.get(name) ?? null;
        },
        setItem(name, value) {
            value = String(value);
            if (!isSecretKey(name)) return storage.setItem(name, value);
            if (loaded && !key) {
                storage.setItem(name, value);
                storage.removeItem(PREFIX + name);
            } else {
                pending.set(name, value);
                if (loaded) enqueue(() => writePending(name));
            }
            locked.delete(name);
        },
        removeItem(name) {
            storage.removeItem(name);
            if (!isSecretKey(name)) return;
            pending.delete(name);
            memory.delete(name);
            locked.delete(name);
            storage.removeItem(PREFIX + name);
        },

        /** Resolves when everything set so far is written. */
        flush: () => queue,
        /** Names of secrets saved with a key we do not have. */
        lockedNames: () => [...locked],
        /**
         * Read them with an earlier login password and save them again.
         * @returns {Promise<number>} how many that worked for
         */
        async unlock(earlierPassword) {
            const oldKey = await importKey(await fetchKey(salt(), earlierPassword));
            let n = 0;
            for (const name of [...locked]) {
                const value = await open(name, storage.getItem(PREFIX + name) || '', oldKey);
                if (value === null || !locked.has(name)) continue;
                store.setItem(name, value);
                n++;
            }
            await queue;
            return n;
        },

        /** Call fn(name) when another tab changed a secret. */
        onChange: (fn) => listeners.push(fn),
        /** For the page's storage event. */
        async storageChanged(e) {
            if (e.key === null) {
                memory.clear();
                locked.clear();
                return;
            }
            const sealed = e.key.startsWith(PREFIX);
            const name = sealed ? e.key.slice(PREFIX.length) : e.key;
            if (!isSecretKey(name)) return;
            if (sealed) {
                await store.ready;
                const now = storage.getItem(e.key);
                const value = now && key ? await open(name, now) : null;
                if (storage.getItem(e.key) !== now) return; // a later event has it
                memory.delete(name);
                locked.delete(name);
                if (value !== null) memory.set(name, value);
                else if (now) locked.add(name);
            } else if (e.newValue === null) {
                return; // removed, or encrypted: the other entry's event says
            }
            listeners.forEach((fn) => fn(name));
        },
        /** For the page's pagehide event: keep what there was no time to encrypt. */
        pageHidden() {
            for (const [name, value] of pending) {
                try { storage.setItem(name, value); } catch (e) { /* full, or blocked */ }
            }
        },
    };
    store.ready = start().catch((e) => {
        console.warn('[secrets]', e);
        store.protection = store.protection || PROTECTION.UNAVAILABLE;
    }).then(() => {
        loaded = true;
        for (const name of [...pending.keys()]) enqueue(() => writePending(name));
    });
    return store;
}
