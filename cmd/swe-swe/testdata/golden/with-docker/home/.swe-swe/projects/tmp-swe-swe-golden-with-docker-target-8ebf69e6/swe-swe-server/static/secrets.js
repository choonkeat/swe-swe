// This page's store of saved secrets: use it in place of localStorage for them.
// Also window.sweSecrets, for the scripts that are not modules; those must wait
// for DOMContentLoaded, and everyone for `ready`.

import { createSecretStore } from './modules/secret-store.js';

async function fetchKey(salt, password) {
    let last;
    for (const wait of [0, 500, 1500]) {
        if (wait) await new Promise((r) => setTimeout(r, wait));
        let res;
        try {
            res = await fetch('/api/secret-key', {
                method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ salt, password }), signal: AbortSignal.timeout?.(4000),
            });
        } catch (e) {
            last = e; // offline, or the server is restarting
            continue;
        }
        if (res.redirected) throw new Error('logged out');
        if (res.ok) return (await res.json()).key;
        last = new Error('HTTP ' + res.status);
        if (res.status < 500) break;
    }
    throw last;
}

function storage() {
    try {
        localStorage.getItem('');
        return localStorage;
    } catch (e) { // blocked by the browser: nothing is remembered
        const m = new Map();
        return {
            get length() { return m.size; },
            key: (i) => [...m.keys()][i] ?? null,
            getItem: (k) => m.get(k) ?? null,
            setItem: (k, v) => m.set(k, String(v)),
            removeItem: (k) => m.delete(k),
        };
    }
}

export const secrets = createSecretStore({
    storage: storage(),
    crypto: window.crypto?.subtle ? window.crypto : null,
    locks: navigator.locks,
    fetchKey,
});
window.sweSecrets = secrets;
window.addEventListener('storage', (e) => secrets.storageChanged(e));
window.addEventListener('pagehide', () => secrets.pageHidden());
