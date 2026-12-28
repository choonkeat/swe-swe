/**
 * The settings the Assistant may prepare a change to, as the page that applies
 * it sees them. The ids are also in settings_proposal.go, which has already
 * checked the values.
 * @module settings-change
 */

import { NAME_KEY, isMadeUpName } from './profile.js';

const THEME_KEY = 'swe-swe-theme-mode'; // theme-mode.js
const COLOR_KEY = 'swe-swe-primary-color'; // color-utils.js
const CHATLOG_KEY = 'swe-swe-chatlog-assets'; // new-session-dialog.js

const CHATLOG_NAMES = { none: 'Placeholders', small: 'Small', original: 'Original' };
const THEME_NAMES = { light: 'Light', dark: 'Dark', system: 'System' };

/** Kept in this browser. `read` gives '' for "not set". */
const BROWSER = {
    theme: { read: (s) => s.getItem(THEME_KEY) || 'system', name: (v) => THEME_NAMES[v] },
    server_color: { read: (s) => s.getItem(COLOR_KEY) || '#7c3aed', color: true },
    username: { read: (s) => { const n = s.getItem(NAME_KEY) || ''; return isMadeUpName(n) ? '' : n; } },
    chatlog_screenshots: { read: (s) => s.getItem(CHATLOG_KEY) || 'none', name: (v) => CHATLOG_NAMES[v] },
};
/** Kept on the server, which sends the current value and makes the change. */
const SERVER = { machine_name: {} };

/**
 * What the dialog shows. Null when a setting is one this page does not know: it
 * is older than the server, and must not claim to have applied it.
 * @param {Array<{setting: string, label: string, value: string, current?: string}>} changes
 * @param {{getItem: (key: string) => string|null}} storage
 */
export function changeRows(changes, storage) {
    const rows = [];
    for (const c of changes) {
        const kept = Object.hasOwn(BROWSER, c.setting) ? BROWSER[c.setting] : null;
        const def = kept || (Object.hasOwn(SERVER, c.setting) ? SERVER[c.setting] : null);
        if (!def) return null;
        const now = kept ? kept.read(storage) : c.current || '';
        const name = (v) => (def.name && def.name(v)) || v || 'Not set';
        rows.push({ setting: c.setting, label: c.label, from: name(now), to: name(c.value), color: !!def.color, same: now === c.value });
    }
    return rows;
}

/** True when some of it is for this browser only. */
export function touchesBrowser(changes) {
    return changes.some((c) => Object.hasOwn(BROWSER, c.setting));
}

/**
 * Make the browser's part of the change.
 * @param {Array<{setting: string, value: string}>} changes
 * @param {{setTheme: Function, setColor: Function, store: (key: string, value: string) => void}} page
 */
export function applyInBrowser(changes, page) {
    for (const { setting, value } of changes) {
        if (setting === 'theme') page.setTheme(value);
        else if (setting === 'server_color') page.setColor(value);
        else if (setting === 'username') page.store(NAME_KEY, value);
        else if (setting === 'chatlog_screenshots') page.store(CHATLOG_KEY, value);
    }
}

/** The id in a "#change/<id>" link, or ''. */
export function changeIdFromHash(hash) {
    const m = /^#change\/([0-9a-f]{32})$/.exec(hash || '');
    return m ? m[1] : '';
}
