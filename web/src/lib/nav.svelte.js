// Navigation through the URL hash, with one rule on top: a settings section
// that holds unsaved changes is not left without asking. That covers the
// section's back link, another section in the list, another tab, and the
// browser's own Back button.
import { parseHash } from './route.js';

export const nav = $state({
  hash: typeof location === 'undefined' ? '' : location.hash,
  // The hash someone tried to go to while there were unsaved changes.
  asking: null,
  // The section a bare #settings opens, which on a wide screen is the first
  // one rather than the list. Settings keeps it current, so going from
  // #settings/thresholds to #settings is not mistaken for leaving it.
  defaultSection: '',
  // Section ids that exist. A hash naming any other opens the default.
  sections: [],
});

// Unsaved changes, by whoever holds them: a form, a card. Each reports its own
// count (or -1 for "some, not counted") under its own id, and the question
// adds them up, so one source clearing never hides another's edits.
const sources = $state({});

export const unsaved = {
  get count() {
    const all = Object.values(sources);
    if (all.some((s) => s.count < 0)) return -1;
    return all.reduce((n, s) => n + s.count, 0);
  },
  get any() {
    return Object.keys(sources).length > 0;
  },
  get section() {
    return Object.values(sources)[0]?.section ?? '';
  },
  get title() {
    return Object.values(sources)[0]?.title ?? '';
  },
  sections() {
    return new Set(Object.values(sources).map((s) => s.section));
  },
};

export function reportUnsaved(id, section, title, count) {
  if (count) sources[id] = { section, title, count };
  else delete sources[id];
}

// Where a hash would actually put somebody: the settings section it opens,
// or null for another tab.
function landsOn(hash) {
  const next = parseHash(hash);
  if (next.tab !== 'settings') return null;
  if (next.section && nav.sections.includes(next.section)) return next.section;
  return nav.defaultSection || '';
}

function leaves(hash) {
  if (!unsaved.any) return false;
  const target = landsOn(hash);
  for (const section of unsaved.sections()) {
    if (section !== target) return true;
  }
  return false;
}

function setHash(hash) {
  if (location.hash === hash) return;
  location.hash = hash;
}

// replaceHash corrects the address without a history entry and without
// asking: it is the same screen under a more exact name.
export function replaceHash(hash) {
  if (location.hash === hash) return;
  history.replaceState(null, '', hash);
  nav.hash = hash;
}

let fromBack = false;
let allowed = null;

export function go(hash) {
  if (hash === nav.hash) return;
  if (leaves(hash)) {
    fromBack = false;
    nav.asking = hash;
    return;
  }
  setHash(hash);
}

export function stay() {
  nav.asking = null;
  fromBack = false;
}

// Leaving does not clear the unsaved changes itself: the section that held
// them unmounts and says so. Clearing them here first left a section on
// screen, still edited, with nothing guarding it.
export function leaveAnyway() {
  const target = nav.asking;
  nav.asking = null;
  if (target === null) return;
  allowed = target;
  if (fromBack) {
    // Back was pressed and the section was put back with a new entry. Going
    // back over that entry lands where Back was going, without a third.
    fromBack = false;
    history.back();
    return;
  }
  setHash(target);
}

// startRouting follows the address bar. It returns the function that stops.
export function startRouting() {
  const fix = () => {
    const { redirect } = parseHash(location.hash);
    if (redirect) history.replaceState(null, '', redirect);
  };
  fix();
  nav.hash = location.hash;

  const onHash = () => {
    fix();
    const next = location.hash;
    if (next === nav.hash) return;
    if (allowed !== null && next === allowed) {
      allowed = null;
      nav.hash = next;
      return;
    }
    if (leaves(next)) {
      // The browser has already moved. Put the section back on screen and
      // ask; leaving anyway goes back over the entry put here.
      history.pushState(null, '', nav.hash || '#');
      fromBack = true;
      nav.asking = next;
      return;
    }
    nav.hash = next;
  };

  // A reload or a closed tab cannot be asked about in the page's own words;
  // the browser's generic prompt is the only one there is.
  const onUnload = (event) => {
    if (!unsaved.any) return;
    event.preventDefault();
    event.returnValue = '';
  };

  window.addEventListener('hashchange', onHash);
  window.addEventListener('beforeunload', onUnload);
  return () => {
    window.removeEventListener('hashchange', onHash);
    window.removeEventListener('beforeunload', onUnload);
  };
}
