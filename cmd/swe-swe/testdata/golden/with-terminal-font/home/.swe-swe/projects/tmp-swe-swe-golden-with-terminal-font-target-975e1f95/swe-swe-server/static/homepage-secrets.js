// Settings > Saved secrets: what this browser remembers, and forgetting it all.

import { describeSecrets, dropOldSigningCopy, forgetAllSecrets } from './modules/saved-secrets.js';

const list = document.getElementById('secrets-list');
const button = document.getElementById('secrets-forget');
const status = document.getElementById('secrets-status');

function draw() {
    let lines = [];
    try { lines = describeSecrets(localStorage); } catch (e) {}
    list.replaceChildren(...(lines.length ? lines : ['Nothing saved.']).map((text) => {
        const li = document.createElement('li');
        li.textContent = text;
        return li;
    }));
    button.disabled = !lines.length;
}

button.addEventListener('click', () => {
    if (!confirm('Forget all secrets saved in this browser? You will have to enter them again.')) return;
    try {
        forgetAllSecrets(localStorage);
    } catch (e) {
        status.textContent = 'Not forgotten: ' + e.message;
        return;
    }
    document.dispatchEvent(new CustomEvent('swe-swe-secrets-forgotten'));
    draw();
    status.textContent = 'Forgotten. Running sessions and the server keep what they already have until they end or restart.';
});
document.addEventListener('swe-swe-secrets-shown', () => {
    status.textContent = '';
    draw();
});

try { dropOldSigningCopy(localStorage); } catch (e) {}
draw();
