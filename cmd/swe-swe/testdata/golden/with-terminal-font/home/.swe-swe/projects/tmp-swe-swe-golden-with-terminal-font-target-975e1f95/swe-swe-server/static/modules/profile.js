/**
 * Who you are in a shared chat: username, icon, and an id that stays the same
 * when either changes. Kept in this browser; the chat iframe asks for it.
 *
 * An icon is one string: '' or '#rrggbb' (the name's first letter on that
 * colour), an emoji, or a small photo as a data: URL. agent-chat checks it
 * again (profile.go there), with the same limits.
 * @module profile
 */

export const NAME_KEY = 'swe-swe-username';
export const ID_KEY = 'swe-swe-profile-id';
export const ICON_KEY = 'swe-swe-profile-icon';

export const LETTER_COLORS = ['#0f766e', '#2f6f3e', '#b45309', '#be185d', '#7c3aed', '#475569'];
export const EMOJI = ['\u{1F98A}', '\u{1F419}', '\u{1F335}', '\u{1F680}', '\u{1F369}', '\u{1F3B8}', '\u{1F427}', '\u{1F31E}'];

export const PHOTO_PIXELS = 96;
export const PHOTO_MAX_CHARS = 24 * 1024;

/** 'letter', 'emoji' or 'photo'. */
export function iconKind(icon) {
    if (!icon || icon[0] === '#') return 'letter';
    return icon.startsWith('data:') ? 'photo' : 'emoji';
}

/** True for the "User1234" a browser is given until somebody types a name. */
export function isMadeUpName(name) {
    return /^User\d{1,4}$/.test(name || '');
}

/** The first emoji of what was typed, or '' when there is none. */
export function firstEmoji(text) {
    const m = (text || '').match(/(?:\p{Regional_Indicator}{2}|\p{Extended_Pictographic}(?:\uFE0F|\p{Emoji_Modifier})?(?:\u200D\p{Extended_Pictographic}(?:\uFE0F|\p{Emoji_Modifier})?)*)/u);
    return m ? m[0] : '';
}

function randomId() {
    // Not crypto.randomUUID: it is missing on plain-http addresses.
    const b = crypto.getRandomValues(new Uint8Array(16));
    return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
}

/** The profile to hand to the chat. Makes the id on first use. */
export function readProfile(storage, name) {
    let id = storage.getItem(ID_KEY);
    if (!id) {
        id = randomId();
        storage.setItem(ID_KEY, id);
    }
    return { id, name, icon: storage.getItem(ICON_KEY) || '' };
}

/** What part of a w x h picture fills a square: its middle. */
export function middleSquare(w, h) {
    const side = Math.min(w, h);
    return { x: (w - side) / 2, y: (h - side) / 2, side };
}

/** Shrink a chosen picture to a small square data: URL. Browser only. */
export async function shrinkPhoto(file) {
    const url = URL.createObjectURL(file);
    try {
        const img = new Image();
        img.src = url;
        await img.decode();
        const { x, y, side } = middleSquare(img.naturalWidth, img.naturalHeight);
        const canvas = document.createElement('canvas');
        canvas.width = canvas.height = PHOTO_PIXELS;
        const ctx = canvas.getContext('2d');
        ctx.fillStyle = '#fff'; // JPEG has no see-through
        ctx.fillRect(0, 0, PHOTO_PIXELS, PHOTO_PIXELS);
        ctx.imageSmoothingQuality = 'high';
        ctx.drawImage(img, x, y, side, side, 0, 0, PHOTO_PIXELS, PHOTO_PIXELS);
        for (const quality of [0.85, 0.6, 0.4]) {
            const data = canvas.toDataURL('image/jpeg', quality);
            if (data.length <= PHOTO_MAX_CHARS) return data;
        }
        throw new Error('the picture stays too large');
    } finally {
        URL.revokeObjectURL(url);
    }
}
