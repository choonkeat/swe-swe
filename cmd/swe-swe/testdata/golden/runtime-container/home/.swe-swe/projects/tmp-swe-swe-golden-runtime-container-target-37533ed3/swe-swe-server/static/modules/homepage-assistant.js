/**
 * Homepage assistant chat: what to show, and when.
 *
 *   starter   no assistant runs: agent-chat's text box, with no agent behind it
 *   starting  Send was pressed: the message stays visible, locked, in that box
 *   running   the assistant session's own chat
 *   down      the chat could not be reached; Retry
 *   hidden    nothing to show (also: an agent-chat without starter mode)
 *
 * No session starts before Send. Nothing here touches the session list, so the
 * homepage works the same whatever state this is in.
 *
 * All effects are injected; see ../homepage-assistant.js for the real ones.
 */

/** Actions the server types into the assistant's terminal, by chat message. */
const INPUT_ACTIONS = {
    'agent-chat-first-user-message': (d) => ({ action: 'nudge' }),
    'agent-chat-interrupt': (d) => ({ action: 'interrupt', text: d.text || '' }),
    'agent-chat-clear': () => ({ action: 'clear' }),
    'agent-chat-permission-response': (d) => ({ action: 'permission', text: d.keystroke || '' }),
};

/**
 * The frame address for a chat.
 * @param {{chatPath: string, uuid?: string}} info - from /api/homepage/assistant
 * @param {string} pageUrl - the homepage's own address
 */
export function chatFrameUrl(info, pageUrl) {
    const u = new URL(info.chatPath, pageUrl);
    u.searchParams.set('parent_url', pageUrl);
    if (info.uuid) {
        u.searchParams.set('fork_session', info.uuid);
        u.searchParams.set('features', 'aside');
        u.searchParams.set('terminal_link', '1');
        u.searchParams.set('links', 'parent');
    } else {
        u.searchParams.set('starter', '1');
    }
    return u.href;
}

/**
 * The agent to preselect: the last one picked here if it is still installed,
 * else claude, else the first. Same default as pickHomepageAssistant.
 * @param {string[]} installed
 * @param {string|null} last
 */
export function defaultAgent(installed, last) {
    if (last && installed.includes(last)) return last;
    return installed.includes('claude') ? 'claude' : installed[0] || '';
}

/** Only links into this swe-swe's own sessions may replace the homepage. */
export function isSessionLink(href, pageUrl) {
    let u;
    try { u = new URL(href, pageUrl); } catch (e) { return false; }
    return u.origin === new URL(pageUrl).origin && /^\/(session|api\/fork)\//.test(u.pathname);
}

/**
 * @param {object} deps
 * @param {object} deps.api - get(), starter(), send({text, files}), input({uuid, action, text})
 * @param {object} deps.view - setState(state, info), loadFrame(info) -> Promise,
 *   post(message), setHeight(px), offer(info|null)
 * @param {(url: string) => void} deps.navigate
 * @param {(url: string) => void} deps.openTab
 * @param {string} deps.pageUrl
 */
export function createHomepageAssistant({ api, view, navigate, openTab, pageUrl }) {
    let state = 'hidden';
    let info = null;
    let busy = false;

    function set(next, nextInfo) {
        state = next;
        info = nextInfo || null;
        view.setState(state, info);
    }

    async function showRunning(found) {
        view.offer(null);
        try {
            await view.loadFrame(found);
            set('running', found);
        } catch (e) {
            set('down', found);
        }
    }

    async function start() {
        if (busy) return;
        busy = true;
        try {
            let found = await api.get();
            if (!found.uuid) found = await api.starter();
            if (found.uuid) {
                await showRunning(found);
            } else {
                // Shown by 'agent-chat-starter-ready', not by the frame
                // loading: an older agent-chat would load as a full chat whose
                // messages nobody reads.
                info = found;
                await view.loadFrame(found);
            }
        } catch (e) {
            set('hidden');
        } finally {
            busy = false;
        }
    }

    async function send(msg) {
        set('starting', info);
        let found;
        try {
            found = await api.send({ text: msg.text || '', files: msg.files || [] });
        } catch (e) {
            set('starter', info);
            view.post({ type: 'agent-chat-starter-failed', error: (e && e.message) || 'Could not start the assistant.' });
            return;
        }
        view.post({ type: 'agent-chat-starter-sent' });
        await showRunning(found);
    }

    /** A message from the frame. The caller has checked who sent it. */
    function onMessage(d) {
        if (!d || typeof d.type !== 'string') return;
        if (state === 'running') {
            const toInput = INPUT_ACTIONS[d.type];
            if (toInput) {
                api.input({ uuid: info.uuid, ...toInput(d) }).catch(() => set('down', info));
            } else if (d.type === 'agent-chat-open-link' && isSessionLink(d.url, pageUrl)) {
                navigate(d.url);
            } else if (d.type === 'agent-chat-open-terminal') {
                navigate(info.url);
            } else if (d.type === 'agent-chat-open-preview' && /^https?:/i.test(d.url || '')) {
                openTab(d.url);
            }
            return;
        }
        if (d.type === 'agent-chat-starter-ready') {
            if (state === 'hidden') set('starter', info);
        } else if (d.type === 'agent-chat-starter-height') {
            view.setHeight(d.height);
        } else if (d.type === 'agent-chat-starter-send' && state === 'starter') {
            return send(d);
        }
    }

    /** Notice an assistant that ended, or one started somewhere else. */
    async function poll() {
        if (busy || state === 'starting' || state === 'hidden') return;
        let found;
        try { found = await api.get(); } catch (e) { return; }
        if (busy || state === 'starting') return;
        if (state === 'starter') {
            // Never swap the box away: it may hold a half-typed request.
            view.offer(found.uuid ? found : null);
        } else if (!found.uuid) {
            set('hidden');
            await start();
        } else if (found.uuid !== info.uuid) {
            await showRunning(found);
        }
    }

    return {
        start,
        poll,
        onMessage,
        show: showRunning,
        retry: start,
        state: () => state,
    };
}
