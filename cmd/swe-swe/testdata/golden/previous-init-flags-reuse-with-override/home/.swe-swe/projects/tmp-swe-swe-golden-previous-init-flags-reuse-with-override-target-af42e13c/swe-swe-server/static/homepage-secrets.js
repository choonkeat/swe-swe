// Settings > Saved secrets: what this browser remembers, how it is protected,
// getting it back after the login password changed, and forgetting it all.

import { secrets } from './secrets.js';
import { describeSecrets, dropOldSigningCopy, forgetAllSecrets } from './modules/saved-secrets.js';
import { PROTECTION } from './modules/secret-store.js';

const $ = (id) => document.getElementById('secrets-' + id);

const HOW = {
    [PROTECTION.ENCRYPTED]: 'Encrypted. This server gives out the key only after you log in.',
    [PROTECTION.HTTP]: 'Not encrypted: browsers allow that only on https or localhost, and this page is on http. Anyone who can copy this browser\'s data can read them.',
    [PROTECTION.NO_PASSWORD]: 'Not encrypted: this server has no login password. Anyone who can copy this browser\'s data can read them.',
    [PROTECTION.UNAVAILABLE]: 'The server did not give the key. Reload the page.',
};

function draw() {
    const lines = describeSecrets(secrets);
    const locked = secrets.lockedNames();
    $('list').replaceChildren(...(lines.length || locked.length ? lines : ['Nothing saved.']).map((text) => {
        const li = document.createElement('li');
        li.textContent = text;
        return li;
    }));
    $('protection').textContent = HOW[secrets.protection] || '';
    $('forget').disabled = !lines.length && !locked.length;
    $('locked').hidden = !locked.length || secrets.protection === PROTECTION.UNAVAILABLE;
    const [what, them] = locked.length === 1 ? ['secret was', 'it'] : ['secrets were', 'them'];
    $('locked-text').textContent = `${locked.length} ${what} saved with an earlier login password. `
        + `Enter that password to get ${them} back, or forget everything and enter ${them} again.`;
}

$('unlock').addEventListener('submit', async (e) => {
    e.preventDefault();
    const button = $('unlock').querySelector('button');
    button.disabled = true;
    try {
        const n = await secrets.unlock($('password').value);
        $('status').textContent = n ? `Got ${n} back.` : 'That password does not fit.';
        if (n) {
            $('password').value = '';
            document.dispatchEvent(new CustomEvent('swe-swe-secrets-unlocked'));
        }
    } catch (err) {
        $('status').textContent = 'Did not work: ' + err.message;
    }
    button.disabled = false;
    draw();
});

$('forget').addEventListener('click', () => {
    if (!confirm('Forget all secrets saved in this browser? You will have to enter them again.')) return;
    try {
        forgetAllSecrets(secrets);
        secrets.lockedNames().forEach((name) => secrets.removeItem(name));
    } catch (e) {
        $('status').textContent = 'Not forgotten: ' + e.message;
        return;
    }
    document.dispatchEvent(new CustomEvent('swe-swe-secrets-forgotten'));
    draw();
    $('status').textContent = 'Forgotten. Running sessions and the server keep what they already have until they end or restart.';
});
document.addEventListener('swe-swe-secrets-shown', () => {
    $('status').textContent = '';
    draw();
});
secrets.onChange(draw);

secrets.ready.then(() => {
    try { dropOldSigningCopy(secrets); } catch (e) {}
    draw();
});
