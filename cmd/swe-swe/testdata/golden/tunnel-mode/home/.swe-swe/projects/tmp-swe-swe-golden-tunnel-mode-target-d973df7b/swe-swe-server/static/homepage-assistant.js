// Homepage assistant chat: the real page, server and frame behind
// modules/homepage-assistant.js, which decides what to show.
import { buttonIcon, chatFrameUrl, createHomepageAssistant } from '/modules/homepage-assistant.js';
import { probeUntilReady } from '/modules/reconnect.js';
import { pairOptions, pairValue, recordUsage } from '/modules/repo-list.js';

const API = '/api/homepage/assistant';
const COLLAPSED_KEY = 'swe-swe-homepage-assistant-collapsed';
const POLL_MS = 5000;
const STATUS = { opening: 'Loading...', starting: 'Starting...', down: 'The assistant is not responding.' };
const BUTTON_LABEL = { down: 'Expand Assistant', up: 'Collapse Assistant' };

const root = document.getElementById('homepage-assistant');
if (root) init(root);

async function call(method, path, body) {
    const opts = { method, credentials: 'same-origin' };
    if (body) {
        opts.headers = { 'Content-Type': 'application/json' };
        opts.body = JSON.stringify(body);
    }
    const res = await fetch(API + path, opts);
    if (!res.ok) throw new Error((await res.text().catch(() => '')).trim() || 'HTTP ' + res.status);
    return res.status === 204 ? null : res.json();
}

// A retired assistant's new card, without a page reload that would drop the chat.
// Best effort: a stale list is still a working one.
async function refreshSessionList() {
    try {
        const res = await fetch(location.href, { credentials: 'same-origin' });
        if (!res.ok) return;
        const page = new DOMParser().parseFromString(await res.text(), 'text/html');
        const fresh = page.querySelector('.sessions-list');
        const old = document.querySelector('.sessions-list');
        if (!fresh || !old) return;
        const list = document.importNode(fresh, true);
        // Keep the cards already here: their Preview button and End state were
        // set by the live-sessions poll, which only reports changes.
        for (const card of list.querySelectorAll('.session-card[data-session-uuid]')) {
            const shown = old.querySelector('.session-card[data-session-uuid="' + card.dataset.sessionUuid + '"]');
            if (shown) card.replaceWith(shown);
        }
        old.replaceWith(list);
    } catch (e) { /* the next page load shows it */ }
}

// The text box's page is ours (same origin), so the homepage sees the user begin
// to write. Not on focus: tapping into the box is not a decision yet.
function watchDraft(frame, onDraft) {
    const doc = frame.contentDocument;
    if (!doc) return;
    const has = (data) => !!(data && data.files && data.files.length);
    doc.addEventListener('input', (e) => { if (e.target.value) onDraft(); }, true);
    doc.addEventListener('paste', (e) => { if (has(e.clipboardData)) onDraft(); }, true);
    doc.addEventListener('drop', (e) => { if (has(e.dataTransfer)) onDraft(); }, true);
    doc.addEventListener('change', (e) => { if (has(e.target)) onDraft(); }, true);
    doc.addEventListener('click', (e) => { if (e.target.closest('#btn-voice')) onDraft(); }, true);
}

function init(root) {
    const el = (name) => root.querySelector('[data-assistant="' + name + '"]');
    const body = el('body');
    const button = document.getElementById('btn-assistant');
    const combo = el('pair');
    let frame = null;

    let rows = []; // the working pairs
    let current = null; // the pair in the menu
    let pairsLoaded = null; // Send waits for it, so it uses the pair shown

    function showRows() {
        // An assistant started by hand can run in a pair that is not offered.
        const known = !current || rows.some((o) => o.value === pairValue(current));
        const extra = known ? [] : pairOptions([{ ...current, dirName: current.repo.split('/').filter((d) => d !== 'workspace').pop() || 'workspace', agentName: current.agent }]);
        combo.setOptions(rows.concat(extra));
        if (!current && rows.length) current = { repo: rows[0].repo, agent: rows[0].agent };
        if (current) combo.value = pairValue(current);
    }

    // Read again each time the box opens: replies elsewhere add pairs.
    async function loadPairs() {
        try {
            rows = pairOptions((await call('GET', '/pairs')).pairs);
        } catch (e) { /* the rows from last time, or the server's own default */ }
        showRows();
    }

    function newFrame(url) {
        const f = document.createElement('iframe');
        f.className = 'assistant-chat__frame';
        f.title = 'Assistant chat';
        f.setAttribute('sandbox', 'allow-same-origin allow-scripts allow-forms allow-popups allow-modals allow-downloads');
        f.setAttribute('allow', 'microphone; autoplay; speech-synthesis; clipboard-write; screen-wake-lock');
        f.src = url;
        return f;
    }

    // How far down the page the chat starts, for the CSS that keeps its text
    // box on the screen.
    function measure() {
        if (!root.hidden) root.style.setProperty('--chat-top', Math.round(body.getBoundingClientRect().top + window.scrollY) + 'px');
    }

    // Opening the box puts the cursor in its text box, once that takes keys.
    // `focusing` is set from the click until then: where the focus was, the
    // stand-in field, and the watch on a text box that is still disabled.
    let focusing = null;

    function stopFocusing() {
        if (!focusing) return;
        if (focusing.watch) focusing.watch.disconnect();
        if (focusing.keyboard) focusing.keyboard.remove();
        focusing = null;
    }

    function wantFocus() {
        stopFocusing();
        focusing = { from: document.activeElement, keyboard: null, watch: null };
    }

    // Safari on a touch screen opens the keyboard only for a focus made during
    // the tap itself, and the text box can still be loading then. A stand-in
    // field takes the focus in the meantime, and what is typed into it.
    function holdKeyboard() {
        if (!focusing || !matchMedia('(pointer: coarse)').matches) return;
        const field = document.createElement('textarea');
        field.className = 'assistant-chat__keyboard';
        field.setAttribute('aria-label', 'Message');
        body.appendChild(field);
        focusing.keyboard = field;
        field.focus({ preventScroll: true });
    }

    function focusTextBox(state) {
        if (!focusing) return;
        if (root.hidden || state === 'down') return stopFocusing();
        if (state !== 'starter' && state !== 'running') return;
        const { from, keyboard } = focusing;
        // The user has gone to another field since: leave them there.
        if (![document.body, null, from, keyboard, frame].includes(document.activeElement)) return stopFocusing();
        const input = frame && frame.contentDocument && frame.contentDocument.getElementById('chat-input');
        if (!input) return stopFocusing();
        if (input.disabled) { // until agent-chat has connected
            if (focusing.watch) return;
            focusing.watch = new MutationObserver(() => focusTextBox(root.dataset.state));
            focusing.watch.observe(input, { attributes: true, attributeFilter: ['disabled'] });
            return;
        }
        input.focus();
        if (keyboard && keyboard.value) {
            input.value += keyboard.value;
            input.dispatchEvent(new Event('input', { bubbles: true }));
        }
        stopFocusing();
    }

    // Which session is the Assistant, for its Preview button (homepage-preview-link.js).
    function showUuid(uuid) {
        if (uuid === (button.dataset.uuid || '')) return;
        if (uuid) button.dataset.uuid = uuid;
        else delete button.dataset.uuid;
        document.dispatchEvent(new CustomEvent('swe-swe:assistant-changed'));
    }

    let shownOpen = false;
    const view = {
        render({ state, info, open, available, offer }) {
            const icon = buttonIcon({ open });
            button.hidden = !available && !open;
            const shown = info || offer; // an offer is running too
            showUuid(shown && !button.hidden ? shown.uuid : '');
            button.dataset.icon = icon;
            button.title = BUTTON_LABEL[icon];
            button.setAttribute('aria-label', BUTTON_LABEL[icon]);
            button.setAttribute('aria-expanded', String(open));
            root.hidden = !open;
            root.dataset.state = state;
            el('status').textContent = STATUS[state] || '';
            el('retry').hidden = state !== 'down';
            el('offer').hidden = !offer;
            combo.toggleAttribute('disabled', state === 'starting' || state === 'opening');
            el('open').hidden = el('end').hidden = !info;
            if (info) el('open').href = info.url;
            if (open && !shownOpen) pairsLoaded = loadPairs();
            shownOpen = open;
            if (!frame && !info) body.classList.add('assistant-chat__body--starter');
            measure();
            focusTextBox(state);
        },
        // The old frame stays until the new one has loaded, so the message
        // just sent is visible the whole time.
        async loadFrame(info) {
            const url = chatFrameUrl(info, location.href);
            await probeUntilReady(info.chatPath, { method: 'GET', maxAttempts: 8, baseDelay: 1000, maxDelay: 8000 });
            const next = newFrame(url);
            next.classList.add('assistant-chat__frame--loading');
            const old = frame;
            if (!info.uuid) frame = next; // its first messages come before load
            const loaded = new Promise((resolve) => next.addEventListener('load', resolve, { once: true }));
            body.appendChild(next);
            await loaded;
            next.classList.remove('assistant-chat__frame--loading');
            frame = next;
            body.classList.toggle('assistant-chat__body--starter', !info.uuid);
            if (!info.uuid) watchDraft(next, () => assistant.onDraft());
            // Sent from the text box: the cursor moves on to the chat's own.
            if (old && document.activeElement === old) wantFocus();
            if (old) old.remove();
        },
        post(msg) {
            if (frame && frame.contentWindow) frame.contentWindow.postMessage(msg, location.origin);
        },
        setHeight(px, list) {
            if (px > 0) body.style.setProperty('--starter-height', Math.min(px, 320) + 'px');
            body.style.setProperty('--starter-list', Math.min(list, 320) + 'px');
            root.toggleAttribute('data-list-open', list > 0);
        },
        showPair(pair) {
            current = pair;
            showRows();
        },
        async pair() {
            await pairsLoaded;
            return current || { repo: '', agent: '' };
        },
        sessionsChanged: () => refreshSessionList(),
        confirmEnd: (uuid) => new Promise((resolve) => window.endSession(uuid, el('end'), resolve)),
    };

    const assistant = createHomepageAssistant({
        pageUrl: location.href,
        api: {
            get: () => call('GET', ''),
            starter: () => call('POST', '/starter', {}),
            prepare: ({ repo, agent }) => call('POST', '/prepare', { repo, assistant: agent }),
            send: async ({ text, files, pair }) => {
                const info = await call('POST', '', { text, files, repo: pair.repo, assistant: pair.agent });
                recordUsage(pair.repo);
                return info;
            },
            input: (msg) => call('POST', '/input', msg),
            complete: async ({ pair, trigger, query }) =>
                (await call('POST', '/complete', { repo: pair.repo, assistant: pair.agent, trigger, query })).results,
        },
        view,
        navigate: (url) => location.assign(url),
        openTab: (url) => window.open(url, '_blank', 'noopener'),
    });

    window.addEventListener('message', (e) => {
        if (!frame || e.source !== frame.contentWindow || e.origin !== location.origin) return;
        assistant.onMessage(e.data);
    });
    window.addEventListener('resize', measure);

    combo.addEventListener('change', (e) => {
        const picked = e.detail && rows.find((o) => o.value === e.detail.value);
        if (!picked) return;
        current = { repo: picked.repo, agent: picked.agent };
        assistant.changePair(current);
    });
    button.addEventListener('click', () => {
        const opening = button.getAttribute('aria-expanded') !== 'true';
        try { localStorage.setItem(COLLAPSED_KEY, opening ? '0' : '1'); } catch (e) { /* storage off */ }
        if (opening) wantFocus();
        assistant.toggle();
        holdKeyboard(); // only if the text box could not take the focus yet
    });
    el('end').addEventListener('click', () => assistant.end());
    el('offer').addEventListener('click', () => { wantFocus(); assistant.showOffer(); });
    el('retry').addEventListener('click', () => { wantFocus(); assistant.retry(); });

    let left = null;
    try { left = localStorage.getItem(COLLAPSED_KEY); } catch (e) { /* storage off */ }
    assistant.start(left === null ? null : left !== '1');
    setInterval(() => { if (!document.hidden) assistant.poll(); }, POLL_MS);
}
