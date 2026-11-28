// The "Needs attention" list at the top of the dashboard, built only from what
// the cards below it have already read. Nothing here is a new judgment: a
// server is listed because /api/overview says it is not current, a threshold
// because /api/alerts says warning or critical, a Proxmox endpoint because its
// status says it is not current. Each item says what is wrong in one sentence
// and carries the next step only when the data already has one.
//
// A source that could not be read is an item too — "could not check" — and
// never counts as fine. A source that has not answered yet holds the whole
// list at not-ready, so the summary says it is checking instead of announcing
// an all-clear it does not have.
//
// Stopped containers are deliberately not listed. The dashboard has no way to
// tell a container somebody stopped on purpose from one that died, and the
// Report tab is where that is decided — against a snapshot, as "recreated and
// is exited, not running". Listing every exited container here would put an
// alarm on a state the dashboard cannot judge.
import { SOURCES } from './board.svelte.js';

// One decimal at most, the way the cards print a percentage.
export const pct = (v) => Math.round(Number(v) * 10) / 10;

function age(iso, now) {
  const seconds = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (seconds < 90) return `${seconds}s`;
  const minutes = Math.round(seconds / 60);
  if (minutes < 90) return `${minutes}m`;
  return `${Math.round(minutes / 60)}h`;
}

function serverItem(srv, now) {
  const base = { key: `server:${srv.name}`, detail: srv.message || '' };
  if (srv.status === 'stale') {
    const since = srv.updated_at ? ` for ${age(srv.updated_at, now)}` : '';
    return {
      ...base,
      tone: 'warn',
      label: 'Stale',
      title: `${srv.name} has not answered${since}`,
    };
  }
  switch (srv.failure_class) {
    case 'host_key':
      return {
        ...base,
        tone: 'bad',
        label: 'Host key',
        title: `${srv.name}'s host key does not match`,
        // The same next step the server card has always given. A button that
        // trusted whatever answered would defeat the check, so it is a command
        // to run after looking at the fingerprint.
        command: `homebutler trust ${srv.name}`,
        commandNote: "after checking the host key's fingerprint against the machine itself",
      };
    case 'authentication':
      return { ...base, tone: 'bad', label: 'Refused', title: `${srv.name} refused the credentials` };
    case 'unreachable':
      return { ...base, tone: 'bad', label: 'Unreachable', title: `${srv.name} is not answering` };
    case 'remote':
      return { ...base, tone: 'bad', label: 'Failing', title: `homebutler failed on ${srv.name}` };
    default:
      return { ...base, tone: 'bad', label: 'Unavailable', title: `${srv.name} could not be read` };
  }
}

function alertItems(alerts, server) {
  if (!alerts) return [];
  const where = server || 'this machine';
  const readings = [
    { id: 'cpu', what: `CPU on ${where} is at`, ...alerts.cpu },
    { id: 'memory', what: `Memory on ${where} is at`, ...alerts.memory },
    ...(alerts.disks ?? []).map((d) => ({ id: `disk:${d.mount}`, what: `${d.mount} on ${where} is`, full: true, ...d })),
  ];
  return readings
    // The index is part of the key: two disks can report the same mount, and
    // a repeated key stops the whole list from rendering.
    .map((r, i) => ({ ...r, i }))
    .filter((r) => r.status === 'warning' || r.status === 'critical')
    .map((r) => ({
      key: `alert:${where}:${r.id}:${r.i}`,
      tone: r.status === 'critical' ? 'bad' : 'warn',
      label: r.status === 'critical' ? 'Critical' : 'Warning',
      title: `${r.what} ${pct(r.current)}%${r.full ? ' full' : ''}`,
      detail: r.status === 'critical'
        ? `Over the ${pct(r.threshold)}% alert threshold.`
        : `Close to the ${pct(r.threshold)}% alert threshold.`,
    }));
}

const proxmoxStates = {
  stale: { tone: 'warn', label: 'Stale', says: 'has not answered since its last reading' },
  partially_readable: { tone: 'warn', label: 'Partial', says: 'answered only in part' },
  unavailable: { tone: 'bad', label: 'Unavailable', says: 'could not be read' },
};

function proxmoxItems(proxmox) {
  if (!proxmox?.configured) return [];
  const out = [];
  for (const [endpoint, answer] of Object.entries(proxmox.endpoints ?? {})) {
    if (answer.error) {
      out.push({ key: `proxmox:${endpoint}`, tone: 'bad', label: 'Unavailable', title: `Proxmox ${endpoint} could not be read`, detail: answer.error });
      continue;
    }
    const data = answer.data;
    if (!data) continue;
    const state = proxmoxStates[data.status];
    if (state) {
      out.push({
        key: `proxmox:${endpoint}`,
        tone: state.tone,
        label: state.label,
        title: `Proxmox ${endpoint} ${state.says}`,
        detail: data.message || '',
      });
    }
    (data.resources?.nodes ?? []).forEach((node, i) => {
      if (node.status === 'offline') {
        out.push({
          key: `proxmox:${endpoint}:${node.name}:${i}`,
          tone: 'bad',
          label: 'Offline',
          title: `Proxmox node ${node.name} is offline`,
          detail: '',
        });
      }
    });
  }
  return out;
}

// Everything that needs somebody, worst first, and whether every source the
// list depends on has answered.
export function attention(board, now = Date.now()) {
  const items = [];
  const sources = board.sources ?? {};

  const down = new Set();
  for (const srv of board.overview?.servers ?? []) {
    if (srv.status !== 'current') {
      items.push(serverItem(srv, now));
      down.add(srv.name);
    }
  }

  for (const [name, source] of Object.entries(sources)) {
    if (source.state !== 'error') continue;
    // A server already listed as not answering is the reason its cards
    // failed. Saying so a second time counts one problem twice.
    if (source.server && down.has(source.server)) continue;
    const what = SOURCES[name] ?? name;
    const where = source.server ? ` on ${source.server}` : '';
    items.push({
      key: `source:${name}`,
      tone: name === 'overview' ? 'bad' : 'warn',
      label: 'Not checked',
      title: `Could not check ${what}${where}`,
      detail: source.error,
    });
  }

  if (sources.alerts?.state !== 'error') items.push(...alertItems(board.alerts, board.alertsServer));
  items.push(...proxmoxItems(board.proxmox));

  const rank = { bad: 0, warn: 1 };
  items.sort((a, b) => rank[a.tone] - rank[b.tone]);

  const ready = Object.values(sources).length > 0 && Object.values(sources).every((s) => s.state !== 'pending');

  return { items, ready };
}

// What was actually looked at, so an all-clear names its own scope instead of
// sounding like a promise about everything.
export function checkedScope(board) {
  const parts = [];
  const n = board.overview?.servers?.length ?? 0;
  if (n) parts.push(`${n} ${n === 1 ? 'server' : 'servers'}`);
  if (board.alerts) parts.push(`the alert thresholds on ${board.alertsServer || 'this machine'}`);
  const endpoints = Object.keys(board.proxmox?.endpoints ?? {});
  if (board.proxmox?.configured && endpoints.length) parts.push(`Proxmox ${endpoints.join(', ')}`);
  if (parts.length < 2) return parts.join('');
  return `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`;
}
