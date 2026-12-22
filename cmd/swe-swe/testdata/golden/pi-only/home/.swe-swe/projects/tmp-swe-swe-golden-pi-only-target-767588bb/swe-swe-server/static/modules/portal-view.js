/**
 * Wording and small rules for the team portal's screens. Side-effect free;
 * shared by portal.js and its unit tests.
 * @module portal-view
 */

/** Whether an address only works on this machine. */
export function isLocalAddress(address) {
    const text = String(address || '').trim();
    let host;
    try {
        host = new URL(text.includes('://') ? text : 'https://' + text).hostname;
    } catch (e) {
        return false;
    }
    host = host.replace(/^\[|\]$/g, '').toLowerCase();
    return host === 'localhost' || host.endsWith('.localhost') || host === '::1' ||
        host === '0.0.0.0' || /^127\./.test(host);
}

/** Warning under the host address field, '' when it looks fine. */
export function addressWarning(address) {
    if (isLocalAddress(address)) {
        return 'Other machines cannot reach this address. Change it to one they can open, such as this machine\'s name or network address.';
    }
    return '';
}

/** One line on how the portal is doing, for Settings. */
export function portalSummary(st) {
    if (!st || st.role === 'off') return '';
    const boxes = st.boxes || [];
    if (st.role === 'host') {
        if (!boxes.length) return 'Hosting at ' + st.hostname + '. Nobody has joined yet.';
        return 'Hosting at ' + st.hostname + '. Connected: ' + boxes.map((b) => b.name).join(', ') + '.';
    }
    switch (st.status) {
        case 'connected':
            return 'Connected to ' + st.hostname + '.';
        case 'wrong_key':
            return 'Not connected to ' + st.hostname + ': ' + st.error + '.';
        case 'reconnecting':
            return 'Trying to reach ' + st.hostname + '...' + (st.error ? ' (' + st.error + ')' : '');
        default:
            return 'Connecting to ' + st.hostname + '...';
    }
}

/** Text for the team list when it has no cards. */
export function emptyListText(st) {
    if (st.role === 'member' && st.status !== 'connected') return portalSummary(st);
    return 'Nobody on ' + st.hostname + ' is sharing a session right now.';
}
