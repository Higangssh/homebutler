// Alert rules as the Settings screen edits them, and the words a row and an
// edit screen use for one. What a rule does is internal/alerts/watcher.go's
// evaluateRules and playbook.go's ExecuteAction:
//
// - cpu, memory and disk trip at or above the threshold, on the first check
//   that reads it; disk is the fullest disk.
// - container trips when a named target is not running or is not found,
//   asked of docker, systemd or pm2 as the rule's kind says (#468).
// - notify sends a message; restart restarts the rule's watch names as its
//   kind says (docker, systemd, pm2) and also sends one. Every message goes
//   to every channel set up in Notifications: a rule's own notify key is
//   not read.
// - cooldown keeps a rule from tripping again for that long. Without one, it
//   trips on every check while the condition holds.
//
// duration and max_retries are accepted in the file and not read by watch,
// so the form does not offer them.
import { words } from './duration.js';

export const METRICS = [
  { value: 'cpu', label: 'CPU', description: 'How busy the processor is, in percent.' },
  { value: 'memory', label: 'Memory', description: 'Memory in use, in percent.' },
  { value: 'disk', label: 'Disk', description: 'The fullest disk, in percent full.' },
  {
    value: 'container',
    label: 'Something is down',
    description: 'A container, service or app you name is not running, or not there at all.',
  },
];

export const ACTIONS = [
  { value: 'notify', label: 'Message me', description: 'Through every channel set up in Notifications.' },
  {
    value: 'restart',
    label: 'Restart something',
    description: 'Restarts what you pick below and messages you how it went. One already restarting in a loop is left alone.',
  },
];

export const KINDS = [
  { value: 'docker', label: 'Docker containers', one: 'Docker container' },
  { value: 'systemd', label: 'systemd services', one: 'systemd service' },
  { value: 'pm2', label: 'pm2 apps', one: 'pm2 app' },
];

export const kindOf = (rule) => KINDS.find((k) => k.value === (rule?.kind || 'docker')) ?? KINDS[0];

const PERCENT = new Set(['cpu', 'memory', 'disk']);

// The names watch add accepts, which the server holds a rule's watch names
// to; a rule's own name is held to the same here, so it reads back in an
// error key ("alerts.rules[name].threshold") without brackets in it.
export const NAME = /^[A-Za-z0-9_.][A-Za-z0-9_.-]{0,127}$/;

export const ruleKey = (name) => `alerts.rules[${name}]`;

// A rule being added is held under a key of its own until it is saved; every
// other key is a rule the file has.
export const NEW_RULE = 'new-rule-';
export const isNewKey = (key) => key.startsWith(NEW_RULE);
export const isPercent = (metric) => PERCENT.has(metric);

// needsTargets says whether a rule names what it watches or restarts.
export function needsTargets(rule) {
  return rule?.metric === 'container' || rule?.action === 'restart';
}

// ruleOf is a rule as the form holds it. The key order is fixed, since two
// rules are compared as JSON.
export function ruleOf(r) {
  return {
    name: r.name ?? '',
    metric: r.metric ?? '',
    threshold: r.threshold ?? null,
    watch: [...(r.watch ?? [])],
    kind: r.kind ?? '',
    action: r.action ?? '',
    cooldown: r.cooldown ?? '',
  };
}

export function blankRule() {
  return ruleOf({});
}

// ruleValues is what the form edits: every rule the dashboard may change,
// keyed by the name it has in the file. Locked rules and rules from the old
// alerts.yaml are shown and never sent.
export function ruleValues(alertRules) {
  const out = {};
  if (!alertRules?.editable || alertRules.source !== 'config') return out;
  for (const r of alertRules.rules ?? []) {
    if (r.locked) continue;
    out[ruleKey(r.name)] = ruleOf(r);
  }
  return out;
}

const same = (a, b) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);

// rulePatch is one entry of PUT /api/config/alert-rules: the fields of
// `draft` that differ from `base` (all of them for a new rule), or a
// removal. Null when nothing differs.
export function rulePatch(draft, base) {
  if (!draft) return null;
  if (draft.remove) return base ? { name: base.name, remove: true } : null;

  if (!base) {
    const p = { name: draft.name, metric: draft.metric };
    if (isPercent(draft.metric)) p.threshold = draft.threshold;
    if (needsTargets(draft)) {
      p.watch = draft.watch;
      if (draft.kind) p.kind = draft.kind;
    }
    p.action = draft.action;
    if (draft.cooldown) p.cooldown = draft.cooldown;
    return p;
  }

  const p = { name: base.name };
  if (draft.name !== base.name) p.rename = draft.name;
  for (const key of ['metric', 'threshold', 'watch', 'kind', 'action', 'cooldown']) {
    if (!same(draft[key], base[key])) p[key] = draft[key];
  }
  // A threshold left over from a percent metric means nothing to a
  // container rule; it is not sent, and not counted.
  if (!isPercent(draft.metric)) delete p.threshold;
  return Object.keys(p).length > 1 ? p : null;
}

// rulePatches turns the form's changes into the request's list. Only a
// new-rule key can become an addition: a key for a rule the file no longer
// has (deleted or locked on disk) is never sent as one.
//
// The server reads the request against the file as it was, so a deletion
// does not free its name within the same save; checkRule stops a rename or
// an addition onto a name that is still in the file.
export function rulePatches(changes, base) {
  const out = [];
  for (const [key, draft] of Object.entries(changes)) {
    if (!base[key] && !isNewKey(key)) continue;
    const p = rulePatch(draft, base[key]);
    if (p) out.push(p);
  }
  return out;
}

function targets(list, joiner) {
  if (!list?.length) return 'nothing yet';
  if (list.length <= 3) {
    return list.length === 1 ? list[0] : `${list.slice(0, -1).join(', ')} ${joiner} ${list[list.length - 1]}`;
  }
  return `${list.slice(0, 2).join(', ')} ${joiner} ${list.length - 2} more`;
}

// ruleTitle is what a rule checks, in words: the first line of its row.
export function ruleTitle(rule) {
  const t = rule.threshold ?? '?';
  switch (rule.metric) {
    case 'cpu':
      return `CPU at ${t}% or more`;
    case 'memory':
      return `Memory at ${t}% or more`;
    case 'disk':
      return `A disk ${t}% full or more`;
    case 'container':
      return rule.watch?.length === 1 ? `${rule.watch[0]} is down` : `${targets(rule.watch, 'or')} is down`;
    default:
      return rule.metric ? `Checks ${rule.metric}` : 'Checks nothing yet';
  }
}

// actionWords is what a rule does when it trips.
export function actionWords(rule) {
  switch (rule.action) {
    case 'notify':
      return 'Message me';
    case 'restart': {
      if (rule.metric === 'container' && rule.watch?.length) return rule.watch.length === 1 ? 'Restart it' : 'Restart them';
      return `Restart ${targets(rule.watch, 'and')}`;
    }
    case 'exec':
      return 'Runs a command';
    default:
      return 'Does nothing yet';
  }
}

export function cooldownWords(rule) {
  return rule.cooldown ? `no repeat within ${words(rule.cooldown, ['s', 'm', 'h'])}` : 'repeats every check';
}

// ruleLine is a row's second line: the rule's name, what it does, and how
// often. A locked rule says why instead of how often.
export function ruleLine(rule) {
  const parts = [rule.name, actionWords(rule)];
  if (rule.action !== 'exec') parts.push(cooldownWords(rule));
  return parts.join(' · ');
}

// rulesSummary is the Alert rules row in the section list.
export function rulesSummary(config) {
  const ar = config?.alert_rules;
  const rules = ar?.rules ?? [];
  if (!rules.length) return 'None';
  const count = `${rules.length} ${rules.length === 1 ? 'rule' : 'rules'}`;
  if (ar.source === 'legacy') return `${count} in alerts.yaml · read-only`;
  const locked = rules.filter((r) => r.locked).length;
  return locked ? `${count} · ${locked} locked` : count;
}

// checkRule is what the browser says about a rule before anything is sent,
// by field: {} when it can go. The server checks the same and more; this is
// so a half-filled rule is caught beside the field rather than in the dock.
//
// taken is every name this rule cannot have, as [{ name, why }] from
// takenNames. fileName is the name the rule has in the file ('' for a new
// one); a name written by hand is held to NAME only once it is changed.
export function checkRule(rule, taken = [], fileName = '') {
  const out = {};
  const changed = rule.name !== fileName;
  if (!rule.name) out.name = 'Give it a name.';
  else if (changed && !NAME.test(rule.name)) out.name = 'Use letters, digits, - _ and ., not starting with -.';
  else if (changed) {
    const hit = taken.find((t) => t.name === rule.name);
    if (hit) out.name = hit.why;
  }
  if (!rule.metric) out.metric = 'Pick what to check.';
  if (isPercent(rule.metric)) {
    const t = rule.threshold;
    if (typeof t !== 'number' || !(t > 0 && t <= 100)) out.threshold = 'A percentage from 1 to 100.';
  }
  if (!rule.action) out.action = 'Pick what to do.';
  if (needsTargets(rule) && !rule.watch.length) {
    const one = kindOf(rule).one;
    out.watch = rule.metric === 'container' ? `Name at least one ${one} to check.` : `Pick at least one ${one} to restart.`;
  }
  return out;
}

// takenNames is what checkRule needs for one row: every name the file has
// now, and every name another rule is being given. The server checks a
// request against the file as it was before it, so a name stays taken until
// the save that frees it has gone through: a rule staged for deletion, or
// one being renamed away, still holds its name in this save. That also
// rules out swapping two rules' names in one save.
export function takenNames(rows, self) {
  const out = [];
  for (const r of rows) {
    if (r.key === self.key) continue;
    const fileName = r.base?.name ?? r.file?.name ?? '';
    if (fileName) {
      let why = `There is already a rule called ${fileName}.`;
      if (r.rule.remove) why = `${fileName} is still in the file until you save its deletion. Save that first, then use the name.`;
      else if (r.rule.name !== fileName) why = `${fileName} is still that rule's name in the file until its rename is saved. Save that first, then use the name.`;
      out.push({ name: fileName, why });
    }
    if (!r.rule.remove && r.rule.name && r.rule.name !== fileName) {
      out.push({ name: r.rule.name, why: `Another rule is being given the name ${r.rule.name}.` });
    }
  }
  return out;
}
