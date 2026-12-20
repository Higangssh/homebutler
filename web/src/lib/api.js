const BASE = '';
const TOKEN_KEY = 'homebutler.token';

// UnauthorizedError separates "this dashboard needs a token" from every other
// failure a card can have, so one screen can answer it instead of each card
// reporting a 401 it cannot explain.
// StaleConfigError means somebody edited the config file while this page had
// it open. Nothing about the request was wrong, so the page reloads rather
// than asking the person to try again.
export class StaleConfigError extends Error {
  constructor(message) {
    super(message);
    this.name = 'StaleConfigError';
    this.status = 409;
  }
}

// serverSentence is homebutler's own `{"error": ...}`, or null when the body
// is anything else.
function serverSentence(body) {
  try {
    const parsed = JSON.parse(body);
    if (parsed && parsed.error) return parsed.error;
  } catch {
    // not JSON
  }
  return null;
}

// errorText pulls the server's sentence out of its JSON. A body that is not
// that is shown only when it is a short line of text: a proxy's 502 or 504
// page is HTML, and printing it would put markup where a sentence goes.
function errorText(body, res) {
  const sentence = serverSentence(body);
  if (sentence) return sentence;
  const text = (body || '').trim();
  if (text && !text.startsWith('<') && text.length <= 200) return text;
  return `${res.status} ${res.statusText}`.trim();
}

// failure is a refusal homebutler itself sent. `answered` is what a screen
// reads to know the server got the request and said no, as against a
// connection that dropped or a proxy that gave up, after which whatever was
// asked may still be running.
function failure(ErrorType, body, res) {
  const err = ErrorType === Error ? new Error(errorText(body, res)) : new ErrorType(errorText(body, res));
  err.status = res.status;
  err.answered = serverSentence(body) !== null;
  // A settings save that needs confirm=true lists its reasons as well as
  // joining them into the sentence; the list is the one to show.
  try {
    const parsed = JSON.parse(body);
    if (Array.isArray(parsed?.confirm_reasons)) err.confirmReasons = parsed.confirm_reasons;
  } catch {
    // not JSON
  }
  return err;
}

export class UnauthorizedError extends Error {
  constructor() {
    super('unauthorized');
    this.name = 'UnauthorizedError';
    this.status = 401;
  }
}

// The token is held here and attached by this page to requests it makes itself.
// Not a cookie: the browser attaches those to requests the page did not make,
// which becomes CSRF surface the moment anything here writes. Not the URL
// either — that survives in shell history, server logs and Referer, and a
// dashboard address is exactly the kind of thing that gets pasted to someone.
let memoryToken = '';
let unauthorizedHandler = null;

export function getToken() {
  if (memoryToken) return memoryToken;
  try {
    return localStorage.getItem(TOKEN_KEY) || '';
  } catch {
    // Private windows and blocked site data both throw on access.
    return '';
  }
}

export function setToken(token) {
  memoryToken = token;
  try {
    localStorage.setItem(TOKEN_KEY, token);
  } catch {
    // The token still applies for as long as this page is open; it just will
    // not survive a reload. That is better than refusing to accept it.
  }
}

export function clearToken() {
  memoryToken = '';
  try {
    localStorage.removeItem(TOKEN_KEY);
  } catch {
    // Nothing to undo: the in-memory copy is already gone.
  }
}

// onUnauthorized is how a 401 arriving mid-session — the server restarted under
// a different token — gets back to the one screen that can ask for a new one.
export function onUnauthorized(handler) {
  unauthorizedHandler = handler;
}

async function fetchJSON(path, opts = {}) {
  const headers = { ...(opts.headers || {}) };
  const token = getToken();
  if (token) headers.Authorization = `Bearer ${token}`;

  const res = await fetch(`${BASE}${path}`, { ...opts, headers });
  if (res.status === 401) {
    if (unauthorizedHandler) unauthorizedHandler();
    throw new UnauthorizedError();
  }
  if (res.status === 409) {
    // The file moved on under us. Distinguished by type for the same reason
    // 401 is: the answer is to reload, not to change what was sent.
    const body = await res.text();
    throw failure(StaleConfigError, body, res);
  }
  if (!res.ok) {
    const body = await res.text();
    throw failure(Error, body, res);
  }
  return res.json();
}

function withServer(path, server) {
  if (server) return `${path}?server=${encodeURIComponent(server)}`;
  return path;
}

export function getStatus(server) {
  return fetchJSON(withServer('/api/status', server));
}

export function getDocker(server) {
  return fetchJSON(withServer('/api/docker', server));
}

export function getProcesses(server) {
  return fetchJSON(withServer('/api/processes', server));
}

export function getAlerts(server) {
  return fetchJSON(withServer('/api/alerts', server));
}

export function getPorts(server) {
  return fetchJSON(withServer('/api/ports', server));
}

export function getWake() {
  return fetchJSON('/api/wake');
}

export function postWake(name) {
  return fetchJSON(`/api/wake/${encodeURIComponent(name)}`, { method: 'POST' });
}

export function getServers() {
  return fetchJSON('/api/servers');
}

export function getProxmoxEndpoints() {
  return fetchJSON('/api/proxmox/endpoints');
}

export function getProxmoxStatus(endpoint) {
  const query = endpoint ? `?endpoint=${encodeURIComponent(endpoint)}` : '';
  return fetchJSON(`/api/proxmox/status${query}`);
}

export function getServerStatus(name) {
  return fetchJSON(`/api/servers/${encodeURIComponent(name)}/status`);
}

export function getVersion() {
  return fetchJSON('/api/version');
}

export function getConfig() {
  return fetchJSON('/api/config');
}

export function getWatch() {
  return fetchJSON('/api/watch');
}

export function getWatchIncidents(limit) {
  const query = limit ? `?limit=${encodeURIComponent(limit)}` : '';
  return fetchJSON(`/api/watch/incidents${query}`);
}

// Fetched one at a time: the list deliberately carries no logs, and an incident
// holds two hundred lines of them.
export function getWatchIncident(id) {
  return fetchJSON(`/api/watch/incidents/${encodeURIComponent(id)}`);
}

// One request for every server, rather than the list and then a round trip per
// server. Each reading carries its own freshness, so a machine that did not
// answer is labelled rather than missing.
export function getOverview() {
  return fetchJSON('/api/overview');
}

// Saves carry the revision the page was built from. The server refuses a save
// made against a file that has changed since, which is how an edit made in an
// editor while the dashboard was open survives.
export function saveAlerts(revision, thresholds) {
  return fetchJSON('/api/config/alerts', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ revision, ...thresholds }),
  });
}

// What watch does with an incident: { notify, flapping, retention }, each
// with only the keys that changed.
export function saveWatch(revision, settings) {
  return fetchJSON('/api/config/watch', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ revision, ...settings }),
  });
}

// One entry per rule that changed, addressed by the name it has in the file.
// There is no way to send exec here: the server refuses it, and the form
// never offers it.
export function saveAlertRules(revision, rules) {
  return fetchJSON('/api/config/alert-rules', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ revision, rules }),
  });
}

export function saveNotify(revision, channels) {
  return fetchJSON('/api/config/notify', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ revision, channels }),
  });
}

// Sends one real message through every configured channel. It is a write — it
// leaves the machine — so it needs the token like every other write here.
export function testNotify() {
  return fetchJSON('/api/notify/test', { method: 'POST' });
}

// Wake targets travel in both directions: a MAC address is on the network
// already, so unlike a notification token there is nothing here to withhold.
export function saveWake(revision, targets) {
  return fetchJSON('/api/config/wake', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ revision, targets }),
  });
}

// Servers and Proxmox endpoints. A password or a token is sent the way a
// notification credential is: not at all, a new value, or an explicit clear.
export function saveServers(revision, servers) {
  return fetchJSON('/api/config/servers', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ revision, servers }),
  });
}

// confirm is sent only when the person has said yes to the server's reasons:
// a change that has the token trust a certificate it did not trust before.
export function saveProxmox(revision, endpoints, confirm = false) {
  return fetchJSON('/api/config/proxmox', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(confirm ? { revision, endpoints, confirm: true } : { revision, endpoints }),
  });
}

// Where backups go and how many are kept. Moving the folder while retention
// is on needs confirm, because the next backup prunes the new folder.
export function saveBackupSettings(revision, body, confirm = false) {
  return fetchJSON('/api/config/backup', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(confirm ? { revision, ...body, confirm: true } : { revision, ...body }),
  });
}

// doctor's image update check and the certificates it reads.
export function saveDoctorSettings(revision, body) {
  return fetchJSON('/api/config/doctor', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ revision, ...body }),
  });
}

// The chat. max_risk is never in the body: the server refuses any request
// that carries it. confirm is sent only once the person has said yes to the
// reasons the server gave.
export function saveChat(revision, changes, confirm = false) {
  return fetchJSON('/api/config/chat', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ revision, ...changes, ...(confirm ? { confirm: true } : {}) }),
  });
}

// The comparison, without saving one: a dashboard that polls must not turn
// into a snapshot every fifteen seconds and prune the baseline somebody
// wanted.
export function getReport(server) {
  return fetchJSON(withServer('/api/report', server));
}

// Saving is its own request, and a write like any other.
export function saveSnapshot(server) {
  return fetchJSON(withServer('/api/report/snapshot', server), { method: 'POST' });
}

export function getDoctor(server) {
  return fetchJSON(withServer('/api/doctor', server));
}

// defaultServer is the one the dashboard opens on: the local machine when it
// can be read, and otherwise the first server that can. Inside a container the
// local server is listed but not visible, and opening on it would show the
// same refusal in every card. A server list from before visible existed has
// no such field, and is read as all visible.
export function defaultServer(servers) {
  const visible = servers.filter(s => s.visible !== false);
  const local = visible.find(s => s.local);
  if (local) return local.name;
  if (visible.length) return visible[0].name;
  return servers.length ? servers[0].name : '';
}

// Actions.
//
// Every one of these is a POST the server gates on a protection tier, and the
// tier is the reason the calls do not share one helper: an action that runs on
// the click that asked for it and an action that needs the target's name typed
// back are not the same interaction with a flag set.
//
// A dashboard with no token does not get a 401 from these — the routes are not
// registered at all, so the answer is 404. That is deliberate on the server
// side, and it means the screen has to know from /api/config whether it can
// act, rather than finding out by calling and reading a status code.

// Restart runs on the click. The container comes back, so a second question
// would be asking about something that undoes itself.
export function restartContainer(name, server) {
  return fetchJSON(withServer(`/api/docker/${encodeURIComponent(name)}/restart`, server), {
    method: 'POST',
  });
}

// Stop takes an explicit confirm, because nothing here starts it again: there
// is no start tool, and the service is down until somebody goes and does it.
export function stopContainer(name, server) {
  return fetchJSON(withServer(`/api/docker/${encodeURIComponent(name)}/stop`, server), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ confirm: true }),
  });
}

// The watch list. All three run on the click that asks for them: a target
// removed by mistake is a target added back, and a check that was not needed
// costs one poll.
export function addWatchTarget(target) {
  return fetchJSON('/api/watch/targets', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(target),
  });
}

export function removeWatchTarget(name) {
  return fetchJSON(`/api/watch/targets/${encodeURIComponent(name)}/remove`, { method: 'POST' });
}

// Polls every target once now, rather than waiting for the service's next
// round. It is a write because it can record an incident and send a message.
export function checkWatchTargets() {
  return fetchJSON('/api/watch/check', { method: 'POST' });
}

// The app catalogue. install_list is a static map compiled into the binary, so
// this is the same list install_app will accept.
export function getInstallable() {
  return fetchJSON('/api/install');
}

export function getInstallStatus(app) {
  return fetchJSON(`/api/install/${encodeURIComponent(app)}`);
}

// Installing answers 200 with status "failed" and a list of issues when the
// pre-flight refuses — a taken port is an answer, not an error, and the
// operator changes the port and asks again. Reading it as a failure would put
// that sentence in a toast instead of beside the field that fixes it.
export function installApp(app, port) {
  return fetchJSON(`/api/install/${encodeURIComponent(app)}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(port ? { port } : {}),
  });
}

// Stops the app and leaves its data. install_purge is the one that does not.
export function uninstallApp(app) {
  return fetchJSON(`/api/install/${encodeURIComponent(app)}/uninstall`, { method: 'POST' });
}

// The third tier: the app's own name, echoed back. A click cannot say which
// thing the operator meant to lose, and this one does not come back.
export function purgeApp(app) {
  return fetchJSON(`/api/install/${encodeURIComponent(app)}/purge`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ confirm_name: app }),
  });
}

// Proxmox guests.
//
// A guest is addressed explicitly and never guessed: the vmid is in the path
// and the node and type go in the body, because the same vmid can exist on
// two nodes in a cluster and the server refuses a request that leaves either
// out. All three values come off the guest row the caller clicked.
function guestAction(action, guest, endpoint, body = {}) {
  const query = endpoint ? `?endpoint=${encodeURIComponent(endpoint)}` : '';
  return fetchJSON(`/api/proxmox/guests/${encodeURIComponent(guest.vmid)}/${action}${query}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ node: guest.node, type: guest.type, ...body }),
  });
}

// Starting and rebooting run on the click: a started guest can be shut down
// and a rebooted one comes back.
export function startGuest(guest, endpoint) {
  return guestAction('start', guest, endpoint);
}

export function rebootGuest(guest, endpoint) {
  return guestAction('reboot', guest, endpoint);
}

// Shutdown takes an explicit confirm. Nothing on this screen starts a guest
// that is off except the operator, and the guest stays off until they do.
export function shutdownGuest(guest, endpoint) {
  return guestAction('shutdown', guest, endpoint, { confirm: true });
}

// Backups.
//
// The list is a read anyone can make. Creating and drilling run on the click:
// an archive that was not wanted is one more file, and a drill boots a copy of
// the app beside the live one and removes it either way.
export function getBackups() {
  return fetchJSON('/api/backup');
}

// The newest drill on record, whatever ran it: the CLI, an agent or this page
// all leave the same record. `latest` is null when nothing has been drilled.
export function getLatestDrill() {
  return fetchJSON('/api/backup/drills/latest');
}

export function createBackup() {
  return fetchJSON('/api/backup', { method: 'POST' });
}

// Without an app or an archive the server drills every app it has a health
// check for, from the newest archive.
export function drillBackup() {
  return fetchJSON('/api/backup/drill', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({}),
  });
}

// The third tier, like purge. The server names an archive by its path, so the
// path is what goes back as confirm_name: the person typed the archive's name
// to choose the row, and the path is that row's, not something to mistype.
export function restoreBackup(archive) {
  return fetchJSON('/api/backup/restore', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ archive, confirm_name: archive }),
  });
}
