/**
 * The form for your username and icon. The homepage's Settings shows it; a
 * session shows it only to somebody who came by a share link, because they
 * cannot open the homepage. Everything is kept in this browser (profile.js).
 * @module profile-editor
 */

import { EMOJI, ICON_KEY, LETTER_COLORS, NAME_KEY, firstEmoji, iconKind, isMadeUpName, shrinkPhoto } from './profile.js';
import { validateUsername } from './validation.js';

const UNSAVED = 'Unsaved changes are discarded on close';

function read(key) {
    try { return localStorage.getItem(key) || ''; } catch (e) { return ''; }
}

/** The name somebody typed, or '' when the browser only has a made-up one. */
export function chosenName() {
    const name = read(NAME_KEY);
    return isMadeUpName(name) ? '' : name;
}

/** Fill a round `.settings-panel__avatar`; the saved icon unless one is given. */
export function drawAvatar(el, name, icon = read(ICON_KEY)) {
    const kind = iconKind(icon);
    el.replaceChildren();
    el.style.background = kind === 'letter' ? (icon || LETTER_COLORS[0]) : '';
    el.classList.toggle('settings-panel__avatar--emoji', kind === 'emoji');
    if (kind === 'photo') {
        const img = document.createElement('img');
        img.alt = '';
        img.src = icon;
        el.append(img);
    } else {
        el.textContent = kind === 'emoji' ? icon : (name[0] || '?').toUpperCase();
    }
}

const FORM = `
    <div class="settings-panel__field-row">
        <label class="settings-panel__label" for="settings-username">Username</label>
        <input type="text" id="settings-username" class="settings-panel__input" placeholder="Enter your name" maxlength="16" autocomplete="off">
    </div>
    <div class="settings-panel__field-row">
        <span class="settings-panel__label" id="settings-icon-label">Icon</span>
        <div role="group" aria-labelledby="settings-icon-label">
            <div class="settings-panel__icon-row">
                <span class="settings-panel__avatar" id="settings-icon-preview" aria-hidden="true"></span>
                <div class="settings-panel__theme-toggle" id="settings-icon-kind">
                    <button class="settings-panel__theme-btn" data-kind="letter" type="button">Letter</button>
                    <button class="settings-panel__theme-btn" data-kind="emoji" type="button">Emoji</button>
                    <button class="settings-panel__theme-btn" data-kind="photo" type="button">Photo</button>
                </div>
            </div>
            <div class="settings-panel__icon-row" id="settings-icon-choices"></div>
            <input type="file" id="settings-icon-file" accept="image/*" hidden>
        </div>
    </div>
    <div class="settings-panel__pane-footer">
        <span class="settings-panel__pane-status" id="settings-profile-status" role="status"></span>
        <button class="settings-panel__btn settings-panel__btn--secondary" id="settings-profile-revert" type="button">Revert</button>
        <button class="settings-panel__btn settings-panel__btn--primary" id="settings-profile-save" type="button">Save</button>
    </div>`;

/**
 * Put the form in root. onSaved(name) runs after both values are stored.
 * Returns { reset }, which goes back to what is stored.
 */
export function mountProfileEditor(root, onSaved) {
    root.innerHTML = FORM;
    const $ = (id) => root.querySelector('#settings-' + id);
    const name = $('username');
    const file = $('icon-file');
    const choices = $('icon-choices');
    const kinds = root.querySelectorAll('#settings-icon-kind button');
    let icon = ''; // what the form shows; stored on Save
    let tab = 'letter';

    function say(text, state = '') {
        $('profile-status').textContent = text;
        $('profile-status').setAttribute('data-state', state);
    }

    function preview() {
        drawAvatar($('icon-preview'), name.value.trim(), icon);
    }

    function pick(value) {
        icon = value;
        draw();
        say(UNSAVED);
    }

    function draw() {
        preview();
        kinds.forEach((btn) => {
            btn.classList.toggle('selected', btn.dataset.kind === tab);
            btn.setAttribute('aria-pressed', String(btn.dataset.kind === tab));
        });
        choices.replaceChildren();
        if (tab === 'photo') {
            const btn = document.createElement('button');
            btn.type = 'button';
            btn.className = 'settings-panel__btn settings-panel__btn--secondary';
            btn.textContent = iconKind(icon) === 'photo' ? 'Change photo' : 'Choose a photo';
            btn.addEventListener('click', () => file.click());
            choices.append(btn);
            return;
        }
        const emoji = tab === 'emoji';
        for (const value of emoji ? EMOJI : LETTER_COLORS) {
            const btn = document.createElement('button');
            btn.type = 'button';
            btn.className = 'settings-panel__icon-choice';
            btn.setAttribute('aria-pressed', String(value === (icon || LETTER_COLORS[0])));
            if (emoji) {
                btn.textContent = value;
            } else {
                btn.style.background = value;
                btn.setAttribute('aria-label', 'Color ' + value);
            }
            btn.addEventListener('click', () => pick(value));
            choices.append(btn);
        }
        if (!emoji) return;
        const own = document.createElement('input');
        own.type = 'text';
        own.className = 'settings-panel__input settings-panel__icon-own';
        own.placeholder = 'Any emoji';
        own.setAttribute('aria-label', 'Any emoji');
        own.value = EMOJI.includes(icon) ? '' : icon;
        own.addEventListener('input', () => {
            const e = firstEmoji(own.value);
            if (!e) return;
            icon = e;
            choices.querySelectorAll('button').forEach((b) => b.setAttribute('aria-pressed', String(b.textContent === e)));
            preview();
            say(UNSAVED);
        });
        choices.append(own);
    }

    function reset() {
        name.value = chosenName();
        icon = read(ICON_KEY);
        tab = iconKind(icon);
        draw();
        say('');
    }

    function save() {
        const valid = validateUsername(name.value);
        if (!valid.valid) {
            say(valid.error, 'err');
            name.focus();
            return;
        }
        try {
            localStorage.setItem(ICON_KEY, icon);
            localStorage.setItem(NAME_KEY, valid.name);
        } catch (e) {
            say('This browser would not keep it: ' + e.message, 'err');
            return;
        }
        name.value = valid.name;
        say('Saved.', 'ok');
        onSaved(valid.name);
    }

    name.addEventListener('input', () => { preview(); say(UNSAVED); });
    name.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && !e.isComposing) save();
    });
    kinds.forEach((btn) => btn.addEventListener('click', () => {
        tab = btn.dataset.kind;
        const stored = read(ICON_KEY);
        // Back to what was saved, if it is of this kind.
        if (iconKind(stored) === tab) icon = stored;
        else if (tab === 'emoji') icon = EMOJI[0];
        else if (tab === 'letter') icon = LETTER_COLORS[0];
        draw();
        say(UNSAVED);
    }));
    file.addEventListener('change', async () => {
        const picked = file.files[0];
        file.value = ''; // so the same file can be picked again
        if (!picked) return;
        try {
            pick(await shrinkPhoto(picked));
        } catch (err) {
            say('Cannot use that picture. Try a JPEG or PNG.', 'err');
        }
    });
    $('profile-save').addEventListener('click', save);
    $('profile-revert').addEventListener('click', reset);
    reset();
    return { reset };
}
