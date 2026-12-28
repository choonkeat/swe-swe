// Homepage theme initialization
import { applyTheme, getEffectivePrimaryColor, COLOR_STORAGE_KEYS, saveColorPreference } from './color-utils.js';
import { initThemeMode, setThemeMode, getStoredMode, THEME_MODES } from './theme-mode.js';

// Apply theme mode (light/dark/system) first
initThemeMode();

const DEFAULT_COLOR = '#7c3aed';
const PRESET_COLORS = [
    '#7c3aed', // Purple (default)
    '#2563eb', // Blue
    '#0891b2', // Cyan
    '#059669', // Emerald
    '#16a34a', // Green
    '#ca8a04', // Yellow
    '#ea580c', // Orange
    '#dc2626', // Red
    '#db2777', // Pink
    '#9333ea', // Violet
];

// Apply theme on page load
const primaryColor = getEffectivePrimaryColor({ fallback: DEFAULT_COLOR });
applyTheme(primaryColor);

// Settings > Appearance
const colorInput = document.getElementById('color-input');
const colorHex = document.getElementById('color-hex');
const colorReset = document.getElementById('color-reset');
const colorPresets = document.getElementById('color-presets');

// Populate preset colors
PRESET_COLORS.forEach(color => {
    const btn = document.createElement('button');
    btn.className = 'color-picker__preset';
    btn.style.backgroundColor = color;
    btn.dataset.color = color;
    btn.title = color;
    if (color === primaryColor) {
        btn.classList.add('selected');
    }
    btn.onclick = () => selectColor(color);
    colorPresets.appendChild(btn);
});

export function selectColor(color) {
    // Update UI
    colorInput.value = color;
    colorHex.value = color;

    // Update preset selection
    colorPresets.querySelectorAll('.color-picker__preset').forEach(btn => {
        btn.classList.toggle('selected', btn.dataset.color === color);
    });

    // Apply and save
    applyTheme(color);
    saveColorPreference(COLOR_STORAGE_KEYS.SERVER_DEFAULT, color);
}

const themeToggle = document.getElementById('settings-theme-toggle');

function showThemeMode() {
    const mode = getStoredMode();
    themeToggle.querySelectorAll('.settings-panel__theme-btn').forEach(btn => {
        btn.classList.toggle('selected', btn.dataset.mode === mode);
        btn.setAttribute('aria-pressed', String(btn.dataset.mode === mode));
    });
}
showThemeMode();

themeToggle.addEventListener('click', (e) => {
    const btn = e.target.closest('.settings-panel__theme-btn');
    if (!btn) return;
    setThemeMode(btn.dataset.mode);
    showThemeMode();
});

// Changed in another tab. (theme-mode.js follows the theme by itself.)
window.addEventListener('storage', (e) => {
    if (e.key === COLOR_STORAGE_KEYS.SERVER_DEFAULT) applyTheme(getEffectivePrimaryColor({ fallback: DEFAULT_COLOR }));
});

// Called when Settings opens: another tab may have changed either.
export function refreshAppearance() {
    const currentColor = getEffectivePrimaryColor({ fallback: DEFAULT_COLOR });
    colorInput.value = currentColor;
    colorHex.value = currentColor;
    colorPresets.querySelectorAll('.color-picker__preset').forEach(btn => {
        btn.classList.toggle('selected', btn.dataset.color === currentColor);
    });
    showThemeMode();
}

colorInput.oninput = () => selectColor(colorInput.value);
colorHex.onchange = () => {
    let val = colorHex.value.trim();
    if (!val.startsWith('#')) val = '#' + val;
    if (/^#[0-9a-fA-F]{6}$/.test(val)) {
        selectColor(val);
    }
};

colorReset.onclick = () => {
    localStorage.removeItem(COLOR_STORAGE_KEYS.SERVER_DEFAULT);
    selectColor(DEFAULT_COLOR);
};

// Expose for other scripts
window.sweSweTheme = {
    applyTheme,
    getEffectivePrimaryColor,
    COLOR_STORAGE_KEYS,
    saveColorPreference,
    getCurrentColor: () => getEffectivePrimaryColor({ fallback: DEFAULT_COLOR }),
    DEFAULT_COLOR,
    PRESET_COLORS,
    initThemeMode,
    setThemeMode,
    getStoredMode,
    THEME_MODES
};
