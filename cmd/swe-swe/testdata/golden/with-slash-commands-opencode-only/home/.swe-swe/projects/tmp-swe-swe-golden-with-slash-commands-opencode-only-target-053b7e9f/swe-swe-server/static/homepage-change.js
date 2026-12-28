// The dialog behind a /#change/<id> link: a settings change the Assistant
// prepared, which the user applies here or not. Opening the link changes
// nothing.

import { refreshAppearance, selectColor } from './homepage-theme.js';
import { applyInBrowser, changeIdFromHash, changeRows, touchesBrowser } from './modules/settings-change.js';
import { setThemeMode } from './theme-mode.js';

const API = '/api/settings/proposal/';
const $ = (id) => document.getElementById('change-' + id);
const overlay = $('dialog-overlay');
let current = null; // { id, changes }

function say(text, isError) {
    $('status').textContent = text;
    $('status').classList.toggle('dialog__error', !!isError);
}

function el(tag, className, text) {
    const e = document.createElement(tag);
    e.className = className;
    e.textContent = text;
    return e;
}

function valueEl(text, color) {
    const e = el('span', 'change-dialog__value', text);
    if (color) {
        const dot = el('span', 'change-dialog__color', '');
        dot.style.background = text;
        e.prepend(dot);
    }
    return e;
}

function draw(rows) {
    $('rows').replaceChildren(...rows.map((r) => {
        const row = el('div', 'change-dialog__row', '');
        const values = el('div', 'change-dialog__values', '');
        if (r.same) values.append(valueEl(r.to, r.color), ' (already set)');
        else values.append(valueEl(r.from, r.color), el('span', 'change-dialog__arrow', 'to'), valueEl(r.to, r.color));
        row.append(el('div', 'change-dialog__label', r.label), values);
        return row;
    }));
}

function close() {
    overlay.style.display = 'none';
    current = null;
}

// Nothing to apply, or no longer: only Close is left.
function finish(text, isError) {
    say(text, isError);
    $('apply').hidden = true;
    $('cancel').textContent = 'Close';
    $('cancel').focus();
}

async function answer(res) {
    if (res.redirected) throw new Error('You are logged out. Reload this page.');
    if (!res.ok) throw new Error((await res.text()).trim() || 'HTTP ' + res.status);
    return res;
}

async function open(id) {
    current = null;
    $('rows').replaceChildren();
    $('apply').hidden = false;
    $('apply').disabled = true;
    $('cancel').textContent = 'Cancel';
    say('Loading...');
    overlay.style.display = 'flex';
    try {
        const p = await (await answer(await fetch(API + id, { credentials: 'same-origin' }))).json();
        const rows = changeRows(p.changes, localStorage);
        if (!rows) return finish('This page is older than the server. Reload it, then open the link again.', true);
        draw(rows);
        if (p.applied) return finish('This change was applied already.');
        current = { id, changes: p.changes };
        say(touchesBrowser(p.changes) ? 'Prepared by the Assistant. Applies to this browser.' : 'Prepared by the Assistant.');
        $('apply').disabled = false;
        $('apply').focus();
    } catch (e) {
        finish(e.message, true);
    }
}

async function apply() {
    const { id, changes } = current;
    $('apply').disabled = true;
    try {
        // The server counts the change as made after this, so first see
        // whether this browser keeps anything at all.
        localStorage.setItem('swe-swe-storage-test', '1');
        localStorage.removeItem('swe-swe-storage-test');
        await answer(await fetch(API + id + '/apply', {
            method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: '{}',
        }));
        applyInBrowser(changes, { setTheme: setThemeMode, setColor: selectColor, store: (k, v) => localStorage.setItem(k, v) });
        refreshAppearance();
        for (const c of changes) {
            if (c.setting === 'username') document.dispatchEvent(new CustomEvent('swe-swe-profile-saved'));
            if (c.setting !== 'chatlog_screenshots') continue;
            const radio = document.querySelector('input[name="chatlog-assets"][value="' + c.value + '"]');
            if (radio) radio.checked = true;
        }
        finish('Done.');
    } catch (e) {
        say('Not applied: ' + e.message, true);
        $('apply').disabled = false;
    }
}

function openFromHash() {
    const id = changeIdFromHash(window.location.hash);
    if (!id) return;
    history.replaceState(null, '', window.location.pathname + window.location.search);
    open(id);
}

$('apply').addEventListener('click', apply);
$('cancel').addEventListener('click', close);
$('close').addEventListener('click', close);
document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && overlay.style.display === 'flex') close();
});
window.addEventListener('hashchange', openFromHash);
openFromHash();
