// The Watch section's words and body, kept out of the component so the row
// summary and the edit screen say the same thing and both can be tested.
import { words } from './duration.js';

// notify_on, as internal/watch/notify.go acts on it. "incident" sends a
// restart that is not part of a loop and nothing once it is one; "flapping"
// sends every restart that is part of a loop, as a flapping message, and
// "all" both. Each is held back only by the cooldown, per target and kind of
// message. A stopped Proxmox guest is sent under every mode but off.
export const NOTIFY_ON = [
  {
    value: 'all',
    label: 'Every restart, loops included',
    description: 'A single restart is sent, and each restart in a loop is sent as a "keeps restarting" message.',
  },
  {
    value: 'incident',
    label: 'Single restarts, not loops',
    description: 'A single restart is sent. Once something keeps restarting, nothing more is sent about it.',
  },
  {
    value: 'flapping',
    label: 'Only restart loops',
    description: 'Each restart in a loop, as set below, is sent as a "keeps restarting" message. A single restart is recorded, not sent.',
    default: true,
  },
  {
    value: 'off',
    label: 'Nothing',
    description: 'Restarts are still recorded on this machine.',
  },
];

export const DEFAULTS = {
  cooldown: '5m',
  short_window: '10m',
  short_threshold: 3,
  long_window: '24h',
  long_threshold: 5,
  max_incidents: 200,
};

export function notifyOnLabel(value) {
  return NOTIFY_ON.find((c) => c.value === value)?.label ?? NOTIFY_ON.find((c) => c.default).label;
}

// watchSummary is the Watch row's second line.
export function watchSummary(config) {
  const w = config?.watch;
  if (!w) return 'Not set up';
  const n = w.notify ?? {};
  if (!n.enabled) return 'Messages off';
  if (n.notify_on === 'off') return 'Nothing is sent';
  return `${notifyOnLabel(n.notify_on)} · no repeat within ${words(n.cooldown || DEFAULTS.cooldown, ['s', 'm', 'h'])}`;
}

// watchBody turns the form's changes ("watch.notify.cooldown": "15m") into
// the request's nested shape ({ notify: { cooldown: "15m" } }).
export function watchBody(changes) {
  const body = {};
  for (const [key, value] of Object.entries(changes)) {
    const [, group, field] = key.split('.');
    if (!group || !field) continue;
    (body[group] ??= {})[field] = value;
  }
  return body;
}

// keepLine says the retention value in words.
export function keepLine(max) {
  if (max === -1 || max < 0) return 'Keep everything';
  return `Keep the last ${max}`;
}
