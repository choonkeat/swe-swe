// Homepage: show each session card's Preview button while its app is running.
// Driven by the live-sessions poll in homepage-main.js.
import { makeProbe } from './modules/proxy-base.js';
import { makePreviewLinkUpdater, resolvePreviewLink } from './modules/preview-link.js';

const probe = makeProbe();

const update = makePreviewLinkUpdater({
    resolve: (session, publicHostname) => resolvePreviewLink(window.location, session, publicHostname, probe),
    render: (uuid, url) => {
        const link = document.querySelector('.session-card[data-session-uuid="' + uuid + '"] .btn-preview');
        if (!link) return;
        if (url) link.href = url;
        link.hidden = !url;
    },
});

document.addEventListener('swe-swe:live-sessions', (e) => update(e.detail));

// Do not make a running app wait out the first poll interval.
if (document.querySelector('.session-card[data-session-uuid]')) window.pollLiveSessions();
