// The "Needs attention" list at the top of the dashboard, built only from what
// the cards below it have already read. Nothing here is a new judgment: a
// server is listed because /api/overview says it is not current, a threshold
// because /api/alerts says warning or critical, a Proxmox endpoint because its
// status says it is not current. Each item says what is wrong in one sentence
// and carries the next step only when the data already has one.
//
// Stopped containers are deliberately not listed. The dashboard has no way to
// tell a container somebody stopped on purpose from one that died, and the
// Report tab is where that is decided — against a snapshot, as "recreated and
// is exited, not running". Listing every exited container here would put an
// alarm on a state the dashboard cannot judge.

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
    .filter((r) => r.status === 'warning' || r.status === 'critical')
    .map((r) => ({
      key: `alert:${where}:${r.id}`,
      tone: r.status === 'critical' ? 'bad' : 'warn',
      label: r.status === 'critical' ? 'Critical' : 'Warning',
      title: `${r.what} ${r.current}%${r.full ? ' full' : ''}`,
      detail: r.status === 'critical'
        ? `Over the ${r.threshold}% alert threshold.`
        : `Close to the ${r.threshold}% alert threshold.`,
    }));
}

const proxmoxStates = {
  stale: { tone: 'warn', label: 'Stale', says: 'has not answered since its last reading' },
  partially_readable: { tone: 'warn', label: 'Partial', says: 'answered only in part' },
  unavailable: { tone: 'bad', label: 'Unavailable', says: 'could not be read' },
};

function proxmoxItems(proxmox) {
  if (!proxmox?.configured) return [];
  const { endpoint, data, error } = proxmox;
  if (error) {
    return [{ key: `proxmox:${endpoint}`, tone: 'bad', label: 'Unavailable', title: `Proxmox ${endpoint} could not be read`, detail: error }];
  }
  if (!data) return [];
  const out = [];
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
  for (const node of data.resources?.nodes ?? []) {
    if (node.status === 'offline') {
      out.push({
        key: `proxmox:${endpoint}:${node.name}`,
        tone: 'bad',
        label: 'Offline',
        title: `Proxmox node ${node.name} is offline`,
        detail: '',
      });
    }
  }
  return out;
}

// Everything that needs somebody, worst first. `ready` is false until the
// sources the list depends on have answered, so the summary can say it is
// still checking rather than announce that everything is fine.
export function attention(board, now = Date.now()) {
  const items = [];

  if (board.overviewError) {
    items.push({ key: 'overview', tone: 'bad', label: 'Error', title: 'The server list could not be read', detail: board.overviewError });
  } else {
    for (const srv of board.overview?.servers ?? []) {
      if (srv.status !== 'current') items.push(serverItem(srv, now));
    }
  }

  if (board.alertsError) {
    items.push({ key: 'alerts', tone: 'warn', label: 'Error', title: 'The alert thresholds could not be checked', detail: board.alertsError });
  } else {
    items.push(...alertItems(board.alerts, board.alertsServer));
  }

  items.push(...proxmoxItems(board.proxmox));

  const rank = { bad: 0, warn: 1 };
  items.sort((a, b) => rank[a.tone] - rank[b.tone]);

  const ready =
    (board.overview !== undefined || !!board.overviewError) &&
    (board.alerts !== undefined || !!board.alertsError);

  return { items, ready };
}
