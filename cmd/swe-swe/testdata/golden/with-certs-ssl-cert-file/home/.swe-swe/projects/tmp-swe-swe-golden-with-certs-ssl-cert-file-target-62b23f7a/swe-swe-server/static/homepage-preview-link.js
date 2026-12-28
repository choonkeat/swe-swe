// Homepage: show the Preview button of each session card, and of the Assistant,
// while its app is running. Driven by the live-sessions poll in homepage-main.js.
import { makeProbe } from './modules/proxy-base.js';
import { makePreviewLinkUpdater, resolvePreviewLink } from './modules/preview-link.js';

const probe = makeProbe();
const urls = new Map(); // uuid -> address of its running app

function show(link, uuid) {
    const url = urls.get(uuid);
    if (url) link.href = url;
    link.hidden = !url;
}

// All of them each time: a session can become the Assistant, or a card, while
// its app keeps running.
function paint() {
    for (const card of document.querySelectorAll('.session-card[data-session-uuid]')) {
        const link = card.querySelector('.btn-preview');
        if (link) show(link, card.dataset.sessionUuid);
    }
    show(document.getElementById('assistant-preview'), document.getElementById('btn-assistant').dataset.uuid);
}

const update = makePreviewLinkUpdater({
    resolve: (session, publicHostname) => resolvePreviewLink(window.location, session, publicHostname, probe),
    render: (uuid, url) => {
        if (url) urls.set(uuid, url);
        else urls.delete(uuid);
        paint();
    },
});

document.addEventListener('swe-swe:live-sessions', (e) => { update(e.detail); paint(); });
document.addEventListener('swe-swe:assistant-changed', () => { paint(); window.pollLiveSessions(); });

// Do not make a running app wait out the first poll interval.
if (document.querySelector('.session-card[data-session-uuid], #btn-assistant[data-uuid]')) window.pollLiveSessions();
