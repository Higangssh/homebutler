// "Saved · not running yet": a save whose answer carries restart_needed is on
// disk, and watch (and the chat inside it) still runs with what it read when
// it started.
//
// Two ways of knowing when that stops being true:
//
// - The server says so. Under systemd or launchd, GET /api/config reports
//   whether the running watch started before the config file last changed in
//   a way it has to restart for. That answer is the same on every device and
//   also catches a file edited by hand, so when it is there it wins, and the
//   pill goes away by itself.
// - The server cannot tell (no watch service installed or running, a watch
//   started by hand, a container, Windows, a config file other than
//   ~/.config/homebutler/config.yaml, or a server from before the field
//   existed). Then the state is this browser's
//   own record of what it saved, kept in localStorage and cleared by the
//   person pressing "I restarted it". Another device does not see it.
import { getWatch } from '../api.js';

// Where GET /api/config carries the server's answer: true, false, or null
// for "cannot tell". One place to change if the backend names it differently.
export const RESTART_PENDING_PATH = ['restart_pending'];

const STORE_KEY = 'homebutler.settings.restart';

export function serverRestartPending(config) {
  let v = config;
  for (const key of RESTART_PENDING_PATH) v = v?.[key];
  return typeof v === 'boolean' ? v : null;
}

function load() {
  try {
    const parsed = JSON.parse(localStorage.getItem(STORE_KEY) || '{}');
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch {
    return {};
  }
}

function persist(pending) {
  try {
    if (Object.keys(pending).length) localStorage.setItem(STORE_KEY, JSON.stringify(pending));
    else localStorage.removeItem(STORE_KEY);
  } catch {
    // Kept for as long as the page is open.
  }
}

export const restart = $state({
  // sectionId -> { at, needed }
  pending: load(),
  // true / false / null, as above.
  server: null,
  // GET /api/watch's service block, for the restart instruction.
  service: null,
});

// fromConfig takes the server's answer out of a GET /api/config the shell
// has just read. A false clears what this browser remembered: watch has
// read the file as it is now.
export function fromConfig(config) {
  restart.server = serverRestartPending(config);
  if (restart.server === false && Object.keys(restart.pending).length) clearRestart();
}

export function markSaved(sectionId, needed) {
  if (!needed?.length) return;
  restart.pending = { ...restart.pending, [sectionId]: { at: new Date().toISOString(), needed: [...needed] } };
  persist(restart.pending);
}

// Restarting watch picks up every saved change at once, so "I restarted it"
// clears every section, not just the one it was pressed in.
export function clearRestart() {
  restart.pending = {};
  persist(restart.pending);
}

// isPending says whether a section's settings may not be the ones watch is
// running. Saved here and not restarted since; or, when the server says the
// file changed after watch started (including by hand), any section watch
// reads at start, saved here or not.
export function isPending(section) {
  if (restart.server === false) return false;
  if (restart.pending[section.id]) return true;
  return restart.server === true && Boolean(section.restarts?.length);
}

export function savedHere(sectionId) {
  return Boolean(restart.pending[sectionId]);
}

export function anyPending() {
  return restart.server === true || (restart.server !== false && Object.keys(restart.pending).length > 0);
}

// refreshWatch reads which watch unit is installed, for the restart command.
export async function refreshWatch() {
  try {
    const watch = await getWatch();
    restart.service = watch?.service ?? null;
  } catch {
    // No command is shown; the per-browser instruction still is.
    restart.service = null;
  }
}

// restartHow is the instruction for this install, built from the unit
// GET /api/watch names. It never guesses a unit that is not installed.
export function restartHow(service) {
  const unit = service?.installed ? service.unit || '' : '';
  const base = unit.split('/').pop() || '';
  if (base.endsWith('.service')) {
    return { kind: 'systemd', command: `systemctl --user restart ${base}` };
  }
  if (base.endsWith('.plist')) {
    return { kind: 'launchd', command: `launchctl kickstart -k gui/$(id -u)/${base.replace(/\.plist$/, '')}` };
  }
  return { kind: 'none', command: '' };
}
