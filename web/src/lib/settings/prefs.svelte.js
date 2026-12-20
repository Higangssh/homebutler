// Per-browser conveniences for the settings screen. Nothing here has to
// survive: a private window that throws on localStorage gets the defaults.

const KEYS_KEY = 'homebutler.settings.keys';

function read(key) {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function write(key, value) {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    // Kept for as long as the page is open.
  }
}

// Whether field labels also show the config key they write, small and in
// monospace. Off by default: the labels are plain words, and the key is for
// someone who is about to open config.yaml.
export const prefs = $state({ showKeys: read(KEYS_KEY) === '1' });

export function setShowKeys(on) {
  prefs.showKeys = on;
  write(KEYS_KEY, on ? '1' : null);
}
