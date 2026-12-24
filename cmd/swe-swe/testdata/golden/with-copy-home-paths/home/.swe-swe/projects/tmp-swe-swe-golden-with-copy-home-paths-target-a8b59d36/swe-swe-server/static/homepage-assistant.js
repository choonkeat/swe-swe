// Homepage assistant chat: the real page, server and frame behind
// modules/homepage-assistant.js, which decides what to show.
import { chatFrameUrl, createHomepageAssistant, defaultAgent } from '/modules/homepage-assistant.js';
import { probeUntilReady } from '/modules/reconnect.js';
import { defaultRepo, loadRecency, recordUsage, repoOptions } from '/modules/repo-list.js';

const API = '/api/homepage/assistant';
const COLLAPSED_KEY = 'swe-swe-homepage-assistant-collapsed';
const AGENT_KEY = 'swe-swe-homepage-assistant-agent';
const REPO_KEY = 'swe-swe-homepage-assistant-repo';
const POLL_MS = 5000;
const STATUS = { starting: 'Starting...', down: 'The assistant is not responding.' };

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

// The assistant's own card, without a page reload that would drop the chat.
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

function init(root) {
    const el = (name) => root.querySelector('[data-assistant="' + name + '"]');
    const body = el('body');
    let frame = null;

    const agents = el('agent-select');
    const installed = Array.from(agents.options, (o) => o.value);
    let last = null;
    try { last = localStorage.getItem(AGENT_KEY); } catch (e) { /* storage off */ }
    agents.value = defaultAgent(installed, last);
    agents.addEventListener('change', () => {
        try { localStorage.setItem(AGENT_KEY, agents.value); } catch (e) { /* storage off */ }
    });

    const repos = el('repo-select');
    let lastRepo = null; // kept even while that repo is missing from the list
    try { lastRepo = localStorage.getItem(REPO_KEY); } catch (e) { /* storage off */ }
    repos.addEventListener('change', () => {
        lastRepo = repos.value;
        repos.title = repos.selectedOptions[0].textContent;
        try { localStorage.setItem(REPO_KEY, lastRepo); } catch (e) { /* storage off */ }
    });
    let reposLoaded = null; // Send waits for it, so it uses the repo shown

    // Read again each time the box appears: repos and branches change.
    async function loadRepos() {
        let data = {};
        let failed = false;
        try {
            const res = await fetch('/api/repos', { credentials: 'same-origin' });
            if (!res.ok) throw new Error('HTTP ' + res.status);
            data = await res.json();
        } catch (e) {
            failed = true; // the menu then says it will be the default workspace
        }
        const options = repoOptions(data, loadRecency());
        repos.replaceChildren(...options.map((o) => new Option(o.label, o.value)));
        repos.value = defaultRepo(options, lastRepo);
        repos.title = repos.selectedOptions[0].textContent;
        repos.dataset.choice = options.length > 1 || failed ? '1' : '';
        showRepos();
    }

    function showRepos() {
        const state = root.dataset.state;
        el('repo').hidden = !repos.dataset.choice || (state !== 'starter' && state !== 'starting');
        repos.disabled = state === 'starting';
    }

    function newFrame(url) {
        const f = document.createElement('iframe');
        f.className = 'assistant-chat__frame';
        f.title = 'Assistant chat';
        f.setAttribute('sandbox', 'allow-same-origin allow-scripts allow-forms allow-popups allow-modals allow-downloads');
        f.setAttribute('allow', 'microphone; autoplay; speech-synthesis; clipboard-write');
        f.src = url;
        return f;
    }

    const view = {
        setState(state, info) {
            root.hidden = state === 'hidden';
            root.dataset.state = state;
            el('status').textContent = STATUS[state] || '';
            el('retry').hidden = state !== 'down';
            el('agent').hidden = installed.length < 2 || (state !== 'starter' && state !== 'starting');
            agents.disabled = state === 'starting';
            if (state === 'starter') reposLoaded = loadRepos();
            showRepos();
            const open = el('open');
            open.hidden = !(info && info.url);
            if (info && info.url) open.href = info.url;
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
            if (info.uuid) body.style.height = ''; // the starter sets its own
            if (old) old.remove();
        },
        post(msg) {
            if (frame && frame.contentWindow) frame.contentWindow.postMessage(msg, location.origin);
        },
        setHeight(px) {
            if (px > 0) body.style.height = Math.min(px, 320) + 'px';
        },
        offer(info) {
            const btn = el('offer');
            btn.hidden = !info;
            btn.onclick = info ? () => assistant.show(info) : null;
        },
    };

    const assistant = createHomepageAssistant({
        pageUrl: location.href,
        api: {
            get: () => call('GET', ''),
            starter: () => call('POST', '/starter', {}),
            send: async (msg) => {
                await reposLoaded;
                const repo = repos.value;
                const info = await call('POST', '', { ...msg, assistant: agents.value, repo });
                recordUsage(repo);
                refreshSessionList();
                return info;
            },
            input: (msg) => call('POST', '/input', msg),
        },
        view,
        navigate: (url) => location.assign(url),
        openTab: (url) => window.open(url, '_blank', 'noopener'),
    });

    window.addEventListener('message', (e) => {
        if (!frame || e.source !== frame.contentWindow || e.origin !== location.origin) return;
        assistant.onMessage(e.data);
    });

    const toggle = el('collapse');
    function setCollapsed(on) {
        root.classList.toggle('assistant-chat--collapsed', on);
        toggle.setAttribute('aria-expanded', String(!on));
        toggle.title = on ? 'Expand' : 'Collapse';
        toggle.setAttribute('aria-label', toggle.title);
    }
    let collapsed = false;
    try { collapsed = localStorage.getItem(COLLAPSED_KEY) === '1'; } catch (e) { /* storage off */ }
    setCollapsed(collapsed);
    toggle.addEventListener('click', () => {
        collapsed = !collapsed;
        setCollapsed(collapsed);
        try { localStorage.setItem(COLLAPSED_KEY, collapsed ? '1' : '0'); } catch (e) { /* storage off */ }
    });
    el('retry').addEventListener('click', () => assistant.retry());

    assistant.start();
    setInterval(() => { if (!document.hidden) assistant.poll(); }, POLL_MS);
}
