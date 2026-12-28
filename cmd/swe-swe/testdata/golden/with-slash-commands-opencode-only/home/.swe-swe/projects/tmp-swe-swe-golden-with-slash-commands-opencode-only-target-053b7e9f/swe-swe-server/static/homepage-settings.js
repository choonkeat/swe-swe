// The homepage's Settings window: opening, closing, and which section shows.
// It looks like a session's Settings and shares its styles
// (styles/settings-panel.css). What is inside a section belongs to that
// section's own script: homepage-theme.js, portal.js, homepage-main.js.
//
// A link to /#settings/<section> opens it there; sessions use that to send you
// to your profile.

import { mountProfileEditor } from './modules/profile-editor.js';
import { refreshAppearance } from './homepage-theme.js';

const panel = document.getElementById('settings-dialog-overlay');
const gear = document.getElementById('settings-btn');
const profile = mountProfileEditor(document.getElementById('profile-editor'), () => {
    document.dispatchEvent(new CustomEvent('swe-swe-profile-saved'));
});

function show(section) {
    panel.querySelectorAll('.settings-panel__nav-item').forEach((btn) => {
        const active = btn.dataset.tab === section;
        btn.classList.toggle('settings-panel__nav-item--active', active);
        btn.setAttribute('aria-selected', String(active));
        if (active) btn.scrollIntoView({ block: 'nearest', inline: 'nearest' }); // a scrolling row on phones
    });
    if (section === 'secrets') document.dispatchEvent(new CustomEvent('swe-swe-secrets-shown'));
    panel.querySelectorAll('.settings-panel__pane').forEach((pane) => {
        const active = pane.dataset.pane === section;
        pane.classList.toggle('settings-panel__pane--active', active);
        pane.hidden = !active;
    });
}

// On phones the part of the page you can see shrinks when the keyboard opens;
// a fixed box does not, and its bottom would be behind the keyboard.
function fitVisible() {
    const vv = window.visualViewport;
    if (panel.hidden || !vv || !vv.height) return;
    panel.style.top = Math.round(vv.offsetTop) + 'px';
    panel.style.height = Math.round(vv.height) + 'px';
}

function open(section = 'profile') {
    profile.reset();
    refreshAppearance();
    panel.hidden = false;
    show(section);
    fitVisible();
}

function close() {
    panel.hidden = true;
    gear.querySelector('button')?.focus();
}

function openFromHash() {
    const m = window.location.hash.match(/^#settings\/([a-z]+)$/);
    if (!m || !panel.querySelector(`[data-pane="${m[1]}"]`)) return;
    history.replaceState(null, '', window.location.pathname + window.location.search);
    open(m[1]);
    if (m[1] === 'profile') document.getElementById('settings-username').focus();
}

gear.addEventListener('click', () => open());
panel.addEventListener('click', (e) => {
    if (e.target.closest('.settings-panel__backdrop, .settings-panel__close, .settings-panel__footer-close')) return close();
    const to = e.target.closest('[data-tab]'); // the list of sections, and links between them
    if (to) show(to.dataset.tab);
});
document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !panel.hidden) close();
});
if (window.visualViewport) {
    window.visualViewport.addEventListener('resize', fitVisible);
    window.visualViewport.addEventListener('scroll', fitVisible);
}
window.addEventListener('hashchange', openFromHash);
openFromHash();
