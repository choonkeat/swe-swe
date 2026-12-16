/**
 * Ask aside launch page logic.
 *
 * agent-chat's "Ask aside" Send is a plain link, opened in a new tab:
 *   <origin>/api/session/<parent>/aside#text=<first message>[&name=<name>]
 * GET on that path serves a page with no side effects; this module, run by
 * that page, POSTs the fragment's text to the same path (same origin, so the
 * auth cookie rides along and no CORS is involved) and then replaces itself
 * with the new session. The fragment never reaches the server, so the
 * question stays out of access logs.
 */

/**
 * @param {string|undefined} hash - location.hash, e.g. "#text=...&name=..."
 * @returns {{text: string, name: string}}
 */
export function parseAsideFragment(hash) {
    const params = new URLSearchParams((hash || '').replace(/^#/, ''));
    return { text: params.get('text') || '', name: params.get('name') || '' };
}

/**
 * Run the launch. All effects are injected so it is testable without a page.
 * @returns {Promise<'missing'|'redirected'|'undelivered'|'failed'>}
 */
export async function launchAside({ hash, postUrl, fetch, replace, show, clearFragment }) {
    const { text, name } = parseAsideFragment(hash);
    if (!text.trim()) {
        show({ kind: 'missing' });
        return 'missing';
    }
    // Drop the fragment first: a reload of this page must not start a second
    // session. (replace() below also keeps this page out of history.)
    clearFragment();
    show({ kind: 'starting', text });
    const body = new URLSearchParams({ text });
    if (name) body.set('name', name);
    let res;
    try {
        res = await fetch(postUrl, { method: 'POST', body, credentials: 'same-origin' });
    } catch (err) {
        show({ kind: 'failed', text, error: err && err.message ? err.message : String(err) });
        return 'failed';
    }
    if (!res.ok) {
        const detail = (await res.text().catch(() => '')).trim();
        show({ kind: 'failed', text, error: 'HTTP ' + res.status + (detail ? ': ' + detail : '') });
        return 'failed';
    }
    const data = await res.json();
    if (!data.delivered) {
        // The session exists but its chat never took the message. Landing the
        // user in an empty chat would lose their question, so keep it here.
        show({ kind: 'undelivered', url: data.url, text, error: data.error || '' });
        return 'undelivered';
    }
    replace(data.url);
    return 'redirected';
}
