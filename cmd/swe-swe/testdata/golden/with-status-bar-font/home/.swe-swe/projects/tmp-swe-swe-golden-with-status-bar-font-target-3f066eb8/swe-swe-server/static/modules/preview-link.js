/**
 * Homepage "Preview" button: shown on a session card only while that session's
 * app is listening on its PORT, linking to the app itself.
 *
 * @module preview-link
 */

import { accessedViaTunnel, buildPreviewUrl, buildPortBasedPreviewUrl, buildSubdomainPreviewUrl, getBaseUrl } from './url-builder.js';
import { proxyCandidates, resolveProxyBase } from './proxy-base.js';

/**
 * Resolve the app's address, picking whichever proxy form this browser can
 * reach -- the same choice the Preview pane makes inside the session.
 * @param {object} location - Location-like object
 * @param {{uuid: string, previewProxyPort?: number}} session - live-sessions entry
 * @param {string} publicHostname - Tunnel hostname, or ""
 * @param {(base: string) => Promise<boolean>} probe
 * @returns {Promise<string>}
 */
export async function resolvePreviewLink(location, session, publicHostname, probe) {
    const port = session.previewProxyPort || null;
    const chosen = await resolveProxyBase(proxyCandidates({
        subdomainBase: accessedViaTunnel(location, publicHostname)
            ? buildSubdomainPreviewUrl(location, port, publicHostname)
            : null,
        portBase: buildPortBasedPreviewUrl(location, port),
        pathBase: buildPreviewUrl(getBaseUrl(location), session.uuid),
    }), probe);
    return chosen.base + '/';
}

/**
 * Whether this browser reaches only the address the page itself is on. It takes
 * a live session's port to find out.
 * @param {object} location - Location-like object
 * @param {{sessions: Array, publicHostname?: string}} body - /api/sessions/live
 * @param {(base: string) => Promise<boolean>} probe
 * @returns {Promise<boolean|null>} null = no session to try
 */
export async function reachesOneAddress(location, body, probe) {
    const session = (body.sessions || []).find((s) => s.previewProxyPort && !s.ending);
    if (!session) return null;
    const url = await resolvePreviewLink(location, session, body.publicHostname || '', probe);
    return url.startsWith(getBaseUrl(location) + '/proxy/');
}

/**
 * Track which sessions have a running app across polls. The address is
 * resolved once each time an app comes up, not on every poll, and the button
 * is shown only once it is known so a click never lands on a wrong form.
 * @param {object} opts
 * @param {(session: object, publicHostname: string) => Promise<string>} opts.resolve
 * @param {(uuid: string, url: string|null) => void} opts.render - null hides
 * @returns {(body: {sessions: Array, publicHostname?: string}) => void}
 */
export function makePreviewLinkUpdater({ resolve, render }) {
    let up = new Map(); // uuid -> token for the current "app is up" stretch
    return function update(body) {
        const next = new Map();
        for (const s of body.sessions) {
            if (!s.previewReady) continue;
            if (up.has(s.uuid)) {
                next.set(s.uuid, up.get(s.uuid));
                continue;
            }
            const token = {};
            next.set(s.uuid, token);
            resolve(s, body.publicHostname || '').then((url) => {
                // The app may have stopped (or restarted) while we probed.
                if (up.get(s.uuid) === token) render(s.uuid, url);
            });
        }
        for (const uuid of up.keys()) {
            if (!next.has(uuid)) render(uuid, null);
        }
        up = next;
    };
}
