/**
 * Homepage assistant: what the Assistant button and box show, and when.
 *
 * The box, while open:
 *   none      nothing loaded yet
 *   opening   loading the text box or the chat
 *   starter   agent-chat's text box, with no agent behind it
 *   starting  Send was pressed: the message stays visible, locked, in that box
 *   running   the assistant session's own chat
 *   down      could not be loaded; Retry
 *
 * Writing in the text box starts a session quietly ("prepared"), so that the
 * agent is ready by the time of Send. The draft itself stays in the text box.
 * Nothing here touches the session list, which works whatever this does.
 *
 * All effects are injected; see ../homepage-assistant.js for the real ones.
 */

import { buildFilesPathUrl, buildFilesUrl } from './url-builder.js';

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
        // Its presence is what makes agent-chat draw file names as links.
        u.searchParams.set('files_url', buildFilesUrl(u.origin, info.uuid) + '/');
    } else {
        u.searchParams.set('starter', '1');
        u.searchParams.set('complete', '1'); // we answer its '/' and '@' (see onMessage)
    }
    return u.href;
}

/**
 * The address of a file named in the chat, or '' for a path that is not inside
 * the session's files (the text of a link is the agent's, so it can hold "..").
 */
export function fileLinkUrl(uuid, path, pageUrl) {
    if (typeof path !== 'string' || !path) return '';
    const base = buildFilesUrl(new URL(pageUrl).origin, uuid);
    const { href } = new URL(buildFilesPathUrl(base, path));
    return href.startsWith(base + '/') ? href : '';
}

/** Only links into this swe-swe's own sessions may replace the homepage. */
export function isSessionLink(href, pageUrl) {
    let u;
    try { u = new URL(href, pageUrl); } catch (e) { return false; }
    return u.origin === new URL(pageUrl).origin && /^\/(session|api\/fork)\//.test(u.pathname);
}

/** After a failed quiet start, how long before writing tries again. */
export const PREPARE_RETRY_MS = 30000;

/**
 * The button's icon: '+' creates, down expands, up collapses.
 * @param {{open: boolean, exists: boolean}} v
 * @returns {'plus'|'down'|'up'}
 */
export function buttonIcon({ open, exists }) {
    if (open) return 'up';
    return exists ? 'down' : 'plus';
}

/**
 * @typedef {{repo: string, agent: string}} Pair
 * @param {object} deps
 * @param {object} deps.api - get(), starter(), prepare(pair),
 *   send({text, files, pair}), input({uuid, action, text}),
 *   complete({pair, trigger, query}) -> Promise<results>
 * @param {object} deps.view -
 *   render({state, info, open, exists, available, offer}),
 *   loadFrame(info) -> Promise, post(message), setHeight(px, list),
 *   showPair(pair), pair() -> Promise<Pair>, sessionsChanged(),
 *   confirmEnd(uuid) -> Promise<boolean>: ask, and end it; false = not ended
 * @param {(url: string) => void} deps.navigate
 * @param {(url: string) => void} deps.openTab
 * @param {string} deps.pageUrl
 * @param {() => number} [deps.now]
 * @param {(fn: () => void, ms: number) => void} [deps.later]
 */
export function createHomepageAssistant({ api, view, navigate, openTab, pageUrl, now = Date.now, later = (fn, ms) => setTimeout(fn, ms) }) {
    let state = 'none';
    let open = false;
    let available = false;
    let running = null; // the assistant session
    let loaded = null; // uuid of the chat in the frame
    let offer = null; // an assistant started elsewhere while the text box is up
    let prepared = false; // a session waits for the first message
    let pair = null; // what `prepared` or `running` was started with
    let preparing = false;
    let retryAt = 0;
    let busy = false;
    let ready = null; // resolves when the text box says it is ready
    let era = 0; // a poll's answer from before a change is dropped

    function render() {
        view.render({ state, info: running, open, exists: !!(running || prepared || offer), available, offer });
    }

    function set(next) {
        state = next;
        render();
    }

    function usePair(p) {
        pair = { repo: p.repo, agent: p.agent };
        view.showPair(pair);
    }

    function setRunning(found) {
        running = found;
        offer = null;
        prepared = false;
        era++;
        usePair(found);
    }

    // Load what belongs in the open box.
    async function showBox() {
        if (busy || state === 'starting') return;
        if (running ? state === 'running' && loaded === running.uuid : state === 'starter') return;
        busy = true;
        try {
            set('opening');
            if (!running) {
                const found = await api.starter();
                if (found.uuid) {
                    setRunning(found);
                } else {
                    // An agent-chat without starter mode would load as a full
                    // chat whose messages nobody reads. It never says ready.
                    const said = new Promise((resolve, reject) => {
                        ready = resolve;
                        later(() => reject(new Error('the text box did not start')), 90000);
                    });
                    said.catch(() => {}); // loadFrame may fail first
                    loaded = null;
                    await view.loadFrame(found);
                    await said;
                }
            }
            if (running) {
                const uuid = running.uuid;
                await view.loadFrame(running);
                loaded = uuid;
            }
            set(running ? 'running' : 'starter');
        } catch (e) {
            loaded = null;
            set('down');
        } finally {
            busy = false;
            ready = null;
        }
    }

    /**
     * Page load.
     * @param {boolean|null} wantOpen - how the box was left, null if never used
     */
    async function start(wantOpen) {
        let found;
        try { found = await api.get(); } catch (e) { return; }
        available = !!found.available;
        if (found.uuid) {
            setRunning(found);
        } else if (found.prepared) {
            prepared = true;
            usePair(found);
        }
        open = available && !!(running || prepared) && wantOpen !== false;
        render();
        if (open) await showBox();
    }

    /** The Assistant button. */
    async function toggle() {
        open = !open;
        render();
        if (open) await showBox();
    }

    async function prepare() {
        if (preparing) return;
        preparing = true;
        prepared = true;
        era++;
        render();
        try {
            // The choice can change while the session starts; follow it.
            for (;;) {
                const want = await view.pair();
                await api.prepare(want);
                const latest = await view.pair();
                if (latest.repo === want.repo && latest.agent === want.agent) break;
            }
        } catch (e) {
            // Not worth a message: Send tries again and says what is wrong.
            prepared = false;
            retryAt = now() + PREPARE_RETRY_MS;
        } finally {
            preparing = false;
            era++;
            render();
        }
    }

    /** The user began to write: a letter, a file, or the mic. */
    function onDraft() {
        if (state !== 'starter' || prepared || offer || now() < retryAt) return undefined;
        return prepare();
    }

    // The assistant was ended here or elsewhere: back to the empty text box.
    async function ended() {
        running = null;
        loaded = null;
        pair = null;
        era++;
        set('none');
        view.sessionsChanged();
        if (open) await showBox();
    }

    /** The box's End button. */
    async function end() {
        if (running && await view.confirmEnd(running.uuid)) await ended();
    }

    // '/' or '@' in the text box: commands or files of the pair in the menu.
    async function complete({ id, trigger, query }) {
        const answer = { type: 'agent-chat-starter-completions', id };
        try {
            answer.results = await api.complete({ pair: await view.pair(), trigger, query: query || '' });
        } catch (e) {
            answer.error = (e && e.message) || 'could not load the list';
        }
        view.post(answer);
    }

    /** Another repo / model was picked. */
    async function changePair(next) {
        if (state === 'starter') view.post({ type: 'agent-chat-starter-completions-changed' });
        if (running) {
            const old = pair;
            if (next.repo === old.repo && next.agent === old.agent) return;
            if (await view.confirmEnd(running.uuid)) await ended();
            else if (running) view.showPair(old);
        } else if (prepared && !preparing) {
            await prepare();
        }
    }

    async function send(msg) {
        set('starting');
        let found;
        try {
            found = await api.send({ text: msg.text || '', files: msg.files || [], pair: await view.pair() });
        } catch (e) {
            set('starter');
            view.post({ type: 'agent-chat-starter-failed', error: (e && e.message) || 'Could not start the assistant.' });
            return;
        }
        view.post({ type: 'agent-chat-starter-sent' });
        setRunning(found);
        state = 'none';
        view.sessionsChanged();
        await showBox();
    }

    /** A message from the frame. The caller has checked who sent it. */
    function onMessage(d) {
        if (!d || typeof d.type !== 'string') return undefined;
        if (state === 'running') {
            const toInput = INPUT_ACTIONS[d.type];
            if (toInput) {
                api.input({ uuid: running.uuid, ...toInput(d) }).catch(() => {
                    // Only agent-chats that ask for the answer understand it.
                    if (d.report_failure) view.post({ type: 'agent-chat-interrupt-failed' });
                    else set('down');
                });
            } else if (d.type === 'agent-chat-open-link' && isSessionLink(d.url, pageUrl)) {
                navigate(d.url);
            } else if (d.type === 'agent-chat-open-terminal') {
                navigate(running.url + '&pane=agent-terminal');
            } else if (d.type === 'agent-chat-open-preview' && /^https?:/i.test(d.url || '')) {
                openTab(d.url);
            } else if (d.type === 'agent-chat-open-files') {
                // No Files tab here, and the user keeps their place.
                const url = fileLinkUrl(running.uuid, d.path, pageUrl);
                if (url) openTab(url);
            }
            return undefined;
        }
        if (d.type === 'agent-chat-starter-ready') {
            if (ready) ready();
        } else if (d.type === 'agent-chat-starter-height') {
            view.setHeight(d.height, d.list || 0);
        } else if (d.type === 'agent-chat-starter-complete' && state === 'starter') {
            return complete(d);
        } else if (d.type === 'agent-chat-starter-send' && state === 'starter') {
            return send(d);
        }
        return undefined;
    }

    /** Notice what changed elsewhere: another tab, the agent, the clock. */
    async function poll() {
        if (busy || preparing || state === 'starting') return;
        const asked = era;
        let found;
        try { found = await api.get(); } catch (e) { return; }
        if (busy || preparing || state === 'starting' || asked !== era) return;
        available = !!found.available;
        if (running && !found.uuid) {
            prepared = !!found.prepared;
            await ended();
        } else if (found.uuid && state === 'starter' && open) {
            // Never swap the box away: it may hold a half-typed request.
            offer = found;
        } else if (found.uuid && (!running || running.uuid !== found.uuid)) {
            setRunning(found);
            if (state !== 'down') state = 'none';
            if (open) await showBox();
        } else if (!found.uuid) {
            offer = null;
            prepared = !!found.prepared;
        }
        render();
    }

    /** Take up the offer: show the assistant that was started elsewhere. */
    async function showOffer() {
        if (!offer) return;
        setRunning(offer);
        await showBox();
    }

    return { start, toggle, onDraft, changePair, end, poll, onMessage, showOffer, retry: showBox, state: () => state };
}
