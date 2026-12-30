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

/**
 * "Ann's machine", from the name typed on the login page; '' if none. A session page opened without
 * one makes up "User1234" (generateRandomUsername in terminal-ui.js) and keeps
 * it in the same place; that names nobody.
 */
export function suggestedMachineName(stored) {
    const name = String(stored || '').trim();
    return /^User\d{1,4}$/.test(name) || !name ? '' : name + "'s machine";
}

/** Under the name field: what the team sees when that is not what it says. */
export function nameHint(typed, st) {
    if (!st || !st.default_name) return '';
    const name = String(typed || '').trim();
    if (st.role === 'off') return name ? '' : 'If you leave this empty, your team sees "' + st.default_name + '".';
    if (name === st.default_name) {
        return st.team_name ? 'Another machine is already called "' + name + '", so your team sees "' + st.team_name + '". Type another name to change it.' : '';
    }
    return 'Your team sees "' + (st.team_name || st.default_name) + '" now. ' + (name ? 'Press Save name to change it.' : 'Type a new name to change it.');
}

/** One line on how the portal is doing, for Settings. */
export function portalSummary(st) {
    if (!st || st.role === 'off') return '';
    // A newer protocol may break the lists themselves, so it is said here. A
    // difference in version alone is only said on a teammate's session.
    const odd = (st.boxes || []).filter((b) => b.protocol !== undefined && st.protocol !== undefined && b.protocol !== st.protocol);
    return [connectionText(st), ...odd.map((b) => versionWarning(st, b, b.name))].join(' ');
}

function connectionText(st) {
    const boxes = st.boxes || [];
    if (st.role === 'host') {
        if (!boxes.length) return 'Hosting at ' + st.hostname + '. Nobody has joined yet.';
        return 'Hosting at ' + st.hostname + '. Connected: ' + boxes.map((b) => b.name).join(', ') + '.';
    }
    switch (st.status) {
        case 'connected':
            return 'Connected to ' + st.hostname + '.';
        case 'wrong_key':
        case 'refused':
            return 'Not connected to ' + st.hostname + ': ' + st.error + '.';
        case 'reconnecting':
            return 'Trying to reach ' + st.hostname + '...' + (st.error ? ' (' + st.error + ')' : '');
        default:
            return 'Connecting to ' + st.hostname + '...';
    }
}

/** For the host: the machines the portal turned away, one line each. */
export function refusedLines(st, now = Date.now()) {
    return ((st && st.refused) || []).map((b) => b.name + ' was refused: its swe-swe' + (b.version ? ' (' + b.version + ')' : '')
        + ' is too old, so ' + (b.protocol >= 2 ? 'it cannot prove which machine it is' : 'it would give everyone full control of its shared sessions')
        + '. Ask them to update it. Last try: '
        + timeAgo(b.last_try, now) + '.');
}

/** The page of a teammate's session. */
export function teamSessionUrl(s) {
    const q = new URLSearchParams({ assistant: s.assistant || '' });
    if (s.mode) q.set('session', s.mode);
    return '/session/' + encodeURIComponent(s.uuid) + '?' + q;
}

/** The one wording for sharing: checkbox, list heading and card label. */
export function sharedOnText(st) {
    return 'Shared on ' + st.hostname;
}

/** The label on a card of our own that is shared. */
export function sharedLabel(st) {
    if (st.role === 'member' && st.status === 'refused') return 'Not shared on ' + st.hostname + ': update swe-swe';
    return sharedOnText(st) + (st.role === 'member' && st.status !== 'connected' ? ' (offline)' : '');
}

/**
 * Which buttons a teammate's card has. Opening one takes a slot here, so
 * without a free one only sessions already open can be joined, and leaving
 * those is offered because it makes room.
 */
export function teamCardButtons(s, full) {
    const noRoom = !!full && !s.joined;
    return {
        noRoom,
        preview: !!s.preview && !s.offline,
        leave: !!full && !!s.joined,
    };
}

/** What a team card says about its session, beyond name and machine. */
export function teamSessionState(s) {
    if (s.offline) return 'Not connected right now';
    if (typeof s.busy === 'boolean') return s.busy ? 'Agent is working' : 'Waiting for a reply';
    return '';
}

/** Where a teammate's recording plays: the URLs our own recordings have. */
export function recordingLinks(r) {
    const base = '/recording/' + encodeURIComponent(r.uuid);
    const links = (r.terminals || []).map((id) => ({ label: 'Terminal', href: base + '-' + encodeURIComponent(id) }));
    if (r.chat) links.push({ label: 'Chat', href: base + '/chat' });
    links.push({ label: 'Agent', href: base });
    return links;
}

/** Asked before a recording is unshared. box: whose it is, '' for our own. */
export function stopSharingQuestion(box) {
    return 'Stop sharing this recording? It disappears for everyone on the team portal and cannot be shared again. '
        + (box ? 'It is not deleted: ' + box + ' keeps it.' : 'It is not deleted: this machine keeps it.');
}

/** How long ago, in the words of formatTimeAgo in main.go. */
export function timeAgo(when, now = Date.now()) {
    const mins = Math.floor((now - new Date(when).getTime()) / 60000);
    if (!(mins >= 1)) return 'just now';
    if (mins < 60) return mins + 'm ago';
    const hours = Math.floor(mins / 60);
    if (hours < 24) return hours + 'h ago';
    if (hours < 48) return 'yesterday';
    return Math.floor(hours / 24) + ' days ago';
}

/** Text for the team list when it has no cards. */
export function emptyListText(st) {
    if (st.role === 'member' && st.status !== 'connected') return portalSummary(st);
    return 'Nobody else on ' + st.hostname + ' is sharing a session right now.';
}

/** Warning when another box runs a different swe-swe, '' when it does not. */
export function versionWarning(mine, theirs, name) {
    if (!theirs || !theirs.version || !mine.version) return '';
    if (theirs.version === mine.version && theirs.protocol === mine.protocol) return '';
    return name + ' runs swe-swe ' + theirs.version + ', this machine runs ' + mine.version +
        '. If something does not work, update the older one.';
}

/**
 * What to say above a teammate's session, null for nothing.
 * problem: true while it cannot work, false for a warning that can be closed.
 */
export function teamSessionNotice(st, uuid, box, { chatReadOnly } = {}) {
    if (!st || !st.role) return null;
    if (st.role === 'off') return { problem: true, text: 'This machine is not in a team portal any more.' };
    if (st.role === 'member' && st.status !== 'connected') return { problem: true, text: portalSummary(st) };
    const s = (st.sessions || []).find((x) => x.uuid === uuid);
    if (!s) return null;
    if (s.offline) {
        return { problem: true, text: box + ' is not connected to ' + st.hostname + ' right now. This session comes back when it does.' };
    }
    if (chatReadOnly) {
        return { problem: true, text: 'You can only read the chat: ' + box + ' runs an agent-chat from before guests. Ask for a new session there.' };
    }
    const text = versionWarning(st, s, box);
    return text ? { problem: false, text } : null;
}

/** Why a teammate's session is not here any more. */
export function goneText(box, { canRejoin, reason } = {}) {
    if (canRejoin) return 'It is still running on ' + box + '.';
    if (reason === 'ended') return 'It has ended on ' + box + '.';
    if (reason === 'unshared') return 'It is still running on ' + box + ', but it is not shared any more.';
    return 'It has ended or is not shared any more.';
}
