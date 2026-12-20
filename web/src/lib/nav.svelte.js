// Navigation through the URL hash, with one rule on top: a settings section
// that holds unsaved changes is not left without asking. That covers the
// section's back link, another section in the list, another tab, and the
// browser's own Back button.
import { parseHash } from './route.js';

export const nav = $state({
  hash: typeof location === 'undefined' ? '' : location.hash,
  // The hash someone tried to go to while there were unsaved changes.
  asking: null,
});

// What the open section has not saved. count is the number of changes, or -1
// for a section that knows it has some but does not count them.
export const unsaved = $state({ section: '', title: '', count: 0 });

export function reportUnsaved(section, title, count) {
  if (count) {
    unsaved.section = section;
    unsaved.title = title;
    unsaved.count = count;
  } else if (unsaved.section === section) {
    unsaved.section = '';
    unsaved.title = '';
    unsaved.count = 0;
  }
}

function leaves(hash) {
  if (!unsaved.count || !unsaved.section) return false;
  const next = parseHash(hash);
  return !(next.tab === 'settings' && next.section === unsaved.section);
}

function setHash(hash) {
  if (location.hash === hash) return;
  location.hash = hash;
}

export function go(hash) {
  if (hash === nav.hash) return;
  if (leaves(hash)) {
    nav.asking = hash;
    return;
  }
  setHash(hash);
}

export function stay() {
  nav.asking = null;
}

export function leaveAnyway() {
  const target = nav.asking;
  nav.asking = null;
  unsaved.section = '';
  unsaved.title = '';
  unsaved.count = 0;
  if (target !== null) setHash(target);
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
    if (leaves(next)) {
      // The browser has already moved. Put the section back on screen and
      // ask; leaving anyway sets the hash it was going to.
      history.pushState(null, '', nav.hash || '#');
      nav.asking = next;
      return;
    }
    nav.hash = next;
  };

  // A reload or a closed tab cannot be asked about in the page's own words;
  // the browser's generic prompt is the only one there is.
  const onUnload = (event) => {
    if (!unsaved.count) return;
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
