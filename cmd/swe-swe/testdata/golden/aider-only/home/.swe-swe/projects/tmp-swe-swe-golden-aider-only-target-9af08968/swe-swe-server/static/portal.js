// Team portal on the homepage: the Settings section (host, join, leave) and
// the "Shared on {hostname}" list and labels. With no portal set up this asks the server
// once and does nothing more. The New Session checkbox lives in
// new-session-dialog.js, the one in a session's settings in terminal-ui.js.

import { addressWarning, nameHint, suggestedMachineName, portalSummary, emptyListText, sharedOnText, sharedLabel, teamCardButtons, teamSessionUrl, teamSessionState } from './modules/portal-view.js';
import { chosenName, drawAvatar } from './modules/profile-editor.js';
import { NAME_KEY } from './modules/profile.js';
import { makeProbe } from './modules/proxy-base.js';
import { resolvePreviewLink } from './modules/preview-link.js';
import { validateUsername } from './modules/validation.js';

const POLL_MS = 3000;
const $ = (id) => document.getElementById(id);

let status = null;
let timer = null;
let full = !!$('btn-new-session')?.disabled; // no free slot; see showRoom()
const probe = makeProbe();
// The arrow on our own cards' Preview button, in selection.html.
const PREVIEW_ICON = '<svg viewBox="0 0 24 24" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true"><path d="M7 17L17 7M9 7H17V15" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>';

function show(el, on) {
    if (el) el.hidden = !on;
}

function el(tag, className, text) {
    const e = document.createElement(tag);
    if (className) e.className = className;
    if (text) e.textContent = text;
    return e;
}

// Who you are in shared chats. Without a name yet, Host and Join ask for one.
function renderYou() {
    const name = chosenName();
    const ask = !name && status.role === 'off';
    show($('portal-ask-name'), ask);
    show($('portal-you'), !ask);
    drawAvatar($('portal-you-icon'), name);
    $('portal-you-name').textContent = name ? 'Your team sees you as ' + name : 'Your team does not know your name yet';
    $('portal-you-change').textContent = name ? 'Change' : 'Set your name';
}

// Store the name typed here. False = there is none yet, and it says so.
function haveName() {
    if (chosenName()) return true;
    const input = $('portal-your-name');
    const valid = validateUsername(input.value);
    if (valid.valid) {
        try {
            localStorage.setItem(NAME_KEY, valid.name);
        } catch (e) {
            return true; // no storage: nothing to ask for again
        }
        renderYou();
        return true;
    }
    say(input.value.trim() ? valid.error + '.' : 'Type your name first.', true);
    input.focus();
    return false;
}

function suggestedName() {
    return suggestedMachineName(chosenName() || $('portal-your-name').value);
}

// What the user is typing must survive the poll.
let nameEdited = false;
function renderName() {
    const name = $('portal-name');
    if (!nameEdited) name.value = status.name || suggestedName();
    const hint = nameHint(name.value, status);
    $('portal-name-hint').textContent = hint;
    show($('portal-name-hint'), !!hint);
    show($('portal-rename'), status.role !== 'off');
    $('portal-rename').disabled = !name.value.trim() || name.value.trim() === status.name;
}

function renderSettings() {
    const pane = $('portal-pane');
    if (!pane) return;
    const role = status.role;
    renderYou();
    renderName();
    show($('portal-off'), role === 'off');
    show($('portal-on'), role !== 'off');
    show($('portal-host-tools'), role === 'host');
    $('portal-summary').textContent = portalSummary(status);
    if (role === 'host' && $('portal-link').value !== status.join_link) $('portal-link').value = status.join_link;
    $('portal-leave').textContent = role === 'host' ? 'Stop hosting' : 'Leave portal';
}

function renderTeam() {
    const section = $('team-sessions');
    if (!section) return;
    show(section, status.role !== 'off');
    if (status.role === 'off') return;
    $('team-sessions-title').textContent = sharedOnText(status);
    const list = $('team-sessions-list');
    list.textContent = '';
    const sessions = status.sessions || [];
    if (!sessions.length) {
        list.appendChild(el('p', 'team-sessions__empty', emptyListText(status)));
        return;
    }
    if (status.role === 'member' && status.status !== 'connected') {
        list.appendChild(el('p', 'team-sessions__empty', portalSummary(status)));
    }
    for (const s of sessions) {
        const card = el('div', 'session-card team-session');
        card.dataset.teamSessionUuid = s.uuid;
        const top = el('div', 'session-card__top');
        const info = el('div', 'session-card__info');
        const title = s.name || 'session-' + s.uuid.slice(0, 5);
        info.appendChild(el('span', 'session-card__repo-text', title));
        top.appendChild(info);
        if (s.assistant) top.appendChild(el('span', 'agent-badge agent-badge--' + s.assistant.replace(/[^\w-]/g, ''), s.assistant));
        card.appendChild(top);
        const meta = el('div', 'session-card__meta');
        meta.appendChild(el('span', 'session-card__meta-item', 'On ' + s.box));
        if (s.repo && s.repo !== title) meta.appendChild(el('span', 'session-card__meta-item', s.repo));
        if (teamSessionState(s)) meta.appendChild(el('span', 'session-card__meta-item', teamSessionState(s)));
        card.appendChild(meta);
        const actions = el('div', 'session-card__actions');
        const can = teamCardButtons(s, full);
        const join = el(can.noRoom ? 'button' : 'a', 'btn-join', 'Join Session');
        if (can.noRoom) join.disabled = true;
        else join.href = teamSessionUrl(s);
        actions.appendChild(join);
        if (can.preview) {
            const preview = el('button', 'btn-preview', 'Preview');
            preview.type = 'button';
            preview.title = "Open this session's running app in a new tab";
            preview.disabled = can.noRoom;
            preview.insertAdjacentHTML('beforeend', PREVIEW_ICON);
            preview.addEventListener('click', () => openPreview(preview, s));
            actions.appendChild(preview);
        }
        if (can.leave) {
            const leave = el('button', 'btn-end', 'Leave');
            leave.type = 'button';
            leave.title = 'Close it on this machine only. It keeps running on ' + s.box + '.';
            leave.addEventListener('click', () => leaveSession(leave, s));
            actions.appendChild(leave);
        }
        card.appendChild(actions);
        if (can.noRoom) card.appendChild(el('p', 'team-session__why', 'No room for another session.'));
        list.appendChild(card);
    }
}

// Preview needs the session open here, which takes a slot, so it is opened
// first. The tab opens at once: after a wait the browser would block it.
function openPreview(button, s) {
    const tab = window.open('about:blank', '_blank');
    if (tab) tab.opener = null;
    button.disabled = true;
    fetch('/api/session/' + encodeURIComponent(s.uuid) + '/join', { method: 'POST' })
        .then((r) => r.json().catch(() => ({})).then((data) => {
            if (!r.ok) throw new Error(data.error || 'the server answered ' + r.status);
            return resolvePreviewLink(window.location, data, data.publicHostname, probe);
        }))
        .then((url) => {
            if (tab) tab.location.replace(url);
            else window.location.href = url;
        })
        .catch((err) => {
            if (tab) tab.close();
            alert('Could not open the preview: ' + err.message);
        })
        .then(() => { button.disabled = false; return refresh(); });
}

// The label on our own shared cards. Run on every poll: cards come and go
// without this file knowing.
function labelOwnCards() {
    const shared = new Set(status.role === 'off' ? [] : status.shared || []);
    for (const card of document.querySelectorAll('.session-card[data-session-uuid]')) {
        const id = card.dataset.sessionUuid;
        let label = card.querySelector('.shared-label');
        if (!shared.has(id)) {
            label?.remove();
            card.querySelector('.shared-panel')?.remove();
            continue;
        }
        if (!label) {
            const panel = sharedPanel(id);
            label = el('button', 'shared-label');
            label.type = 'button';
            label.setAttribute('aria-expanded', 'false');
            label.setAttribute('aria-controls', panel.id);
            label.addEventListener('click', () => {
                panel.hidden = !panel.hidden;
                label.setAttribute('aria-expanded', String(!panel.hidden));
            });
            card.querySelector('.session-card__top').after(label, panel);
        }
        const text = sharedLabel(status);
        if (label.textContent !== text) label.textContent = text;
    }
}

function sharedPanel(id) {
    const panel = el('div', 'shared-panel');
    panel.id = 'shared-panel-' + id;
    panel.hidden = true;
    panel.appendChild(el('p', '', 'Everyone on the portal can open it and use its terminal.'));
    const stop = el('button', 'settings-env__btn', 'Stop sharing');
    stop.type = 'button';
    stop.addEventListener('click', () => {
        stop.disabled = true;
        fetch('/api/portal/share?session=' + encodeURIComponent(id), {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ shared: false }),
        })
            .then((r) => { if (!r.ok) throw new Error('the server answered ' + r.status); })
            .then(() => { generation++; return refresh(); })
            .catch((err) => { stop.disabled = false; alert('Could not stop sharing: ' + err.message); });
    });
    panel.appendChild(stop);
    return panel;
}

function leaveSession(button, s) {
    button.disabled = true;
    fetch('/api/session/' + encodeURIComponent(s.uuid) + '/leave', { method: 'POST' })
        // 404 = already gone, which the refresh shows.
        .then((r) => { if (!r.ok && r.status !== 404) throw new Error('the server answered ' + r.status); })
        .then(() => Promise.all([refresh(), window.pollLiveSessions()]))
        .catch((err) => { button.disabled = false; alert('Could not leave: ' + err.message); });
}

let lastDrawn = '';
function apply(st) {
    status = st;
    const drawn = JSON.stringify(st);
    if (drawn !== lastDrawn) {
        lastDrawn = drawn;
        renderSettings();
        renderTeam();
    }
    labelOwnCards();
    if (st.role === 'off') {
        clearInterval(timer);
        timer = null;
    } else if (!timer) {
        timer = setInterval(() => { if (!document.hidden) refresh(); }, POLL_MS);
    }
}

// A slow answer from before a change must not undo what the change drew.
let generation = 0;
function refresh() {
    const mine = generation;
    return fetch('/api/portal', { headers: { Accept: 'application/json' }, cache: 'no-store' })
        .then((r) => (r.ok ? r.json() : null))
        .then((st) => { if (st && st.role && mine === generation) apply(st); })
        .catch(() => {});
}

function say(text, isError) {
    const out = $('portal-status');
    out.textContent = text || '';
    out.classList.toggle('settings-env__status--error', !!isError);
}

function act(button, action, body, done) {
    button.disabled = true;
    say('');
    generation++;
    return fetch('/api/portal/' + action, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body || {}),
    })
        .then((r) => r.json().catch(() => ({})).then((data) => {
            if (!r.ok) throw new Error(data.error || 'the server answered ' + r.status);
            generation++;
            if (body && 'name' in body) nameEdited = false; // it is saved now
            apply(data);
            say(done);
        }))
        .catch((err) => say('Not done: ' + err.message + '.', true))
        .then(() => {
            button.disabled = false;
            if (status) renderName();
        });
}

function wireSettings() {
    if (!$('portal-pane')) return;
    const address = $('portal-address');
    address.value = window.location.origin;
    const warn = () => {
        const text = addressWarning(address.value);
        $('portal-address-warning').textContent = text;
        show($('portal-address-warning'), !!text);
    };
    address.addEventListener('input', warn);
    warn();

    // The name was changed under Profile, or in another tab.
    const again = () => {
        if (!status) return;
        renderYou();
        renderName();
    };
    document.addEventListener('swe-swe-profile-saved', again);
    window.addEventListener('storage', again);
    $('portal-your-name').addEventListener('input', () => { if (status) renderName(); });

    const name = $('portal-name');
    const rename = $('portal-rename');
    name.addEventListener('input', () => {
        nameEdited = true;
        if (status) renderName();
    });
    name.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && !e.isComposing && !rename.hidden && !rename.disabled) {
            e.preventDefault();
            rename.click();
        }
    });
    rename.addEventListener('click', () => {
        act(rename, 'name', { name: name.value }, 'Name saved.');
    });

    $('portal-host').addEventListener('click', (e) => {
        if (!haveName()) return;
        act(e.currentTarget, 'host', { address: address.value, name: $('portal-name').value }, 'Hosting. Send the link to your team.');
    });
    $('portal-join').addEventListener('click', (e) => {
        if (!haveName()) return;
        const link = $('portal-join-link');
        act(e.currentTarget, 'join', { link: link.value, name: $('portal-name').value }, '').then(() => {
            if (status && status.role === 'member') link.value = ''; // it contains the key
        });
    });
    $('portal-leave').addEventListener('click', (e) => {
        const hosting = status.role === 'host';
        const question = hosting
            ? 'Stop hosting? Everyone is disconnected. The link stays the same if you host again.'
            : 'Leave the portal? Your team stops seeing sessions from this machine.';
        if (confirm(question)) act(e.currentTarget, 'leave', null, '');
    });
    $('portal-regenerate').addEventListener('click', (e) => {
        if (confirm('Make a new link? The old one stops working now, and everyone has to join again.')) {
            act(e.currentTarget, 'regenerate', null, 'New link ready. Send it to your team.');
        }
    });
    $('portal-copy').addEventListener('click', (e) => {
        const button = e.currentTarget;
        const link = $('portal-link');
        link.select();
        const flash = (word) => {
            button.textContent = word;
            setTimeout(() => { button.textContent = 'Copy link'; }, 1500);
        };
        // The clipboard API is missing on plain http; the selection is not.
        if (window.isSecureContext && navigator.clipboard) {
            navigator.clipboard.writeText(link.value).then(() => flash('Copied'), () => flash('Press Ctrl+C'));
        } else {
            let ok = false;
            try { ok = document.execCommand('copy'); } catch (err) { ok = false; }
            flash(ok ? 'Copied' : 'Press Ctrl+C');
        }
    });
}

document.addEventListener('swe-swe:live-sessions', (e) => {
    if (full === !!e.detail.full) return;
    full = !!e.detail.full;
    if (status) renderTeam();
});
wireSettings();
refresh();
document.addEventListener('visibilitychange', () => { if (!document.hidden && timer) refresh(); });
