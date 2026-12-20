// What the Chat section says and sends, kept apart from the markup so each
// rule can be tested on its own. Every sentence here about what a model is
// sent or what max_risk allows follows internal/chat and internal/config:
//
// - whether a model counts as local is config.ChatModelConfig.IsLocal, and a
//   hosted one is never offered the tools that return container logs, with
//   logs withheld from any other result (internal/chat/converse.go);
// - anything classed above max_risk is refused, and anything above read is a
//   proposal the person who asked runs by pressing Approve, with a second
//   Confirm for a destructive one (internal/chat/bot.go, approvals.go).

export const PROVIDERS = [
  { id: 'anthropic', label: 'Anthropic', what: 'Hosted by Anthropic.' },
  { id: 'openai', label: 'OpenAI', what: 'Hosted by OpenAI.' },
  {
    id: 'openai-compatible',
    label: 'Another OpenAI-style server',
    what: 'Such as Ollama, llama.cpp or vLLM. Needs an address.',
  },
];

export const LOCAL_CHOICES = [
  { id: 'auto', value: null, label: 'Automatic' },
  { id: 'yes', value: true, label: 'Yes' },
  { id: 'no', value: false, label: 'No' },
];

// ipv4 reads a dotted quad, or null.
function ipv4(host) {
  const m = host.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/);
  if (!m) return null;
  const parts = m.slice(1).map(Number);
  return parts.every((n) => n <= 255) ? parts : null;
}

// isLocalAddress is config.LocalAddress: localhost, or a loopback, private
// or link-local IP address. Any other host name is not local, because what
// it resolves to can change after this was decided.
export function isLocalAddress(raw) {
  let url;
  try {
    url = new URL(String(raw || ''));
  } catch {
    return false;
  }
  let host = url.hostname.toLowerCase();
  if (!host) return false;
  if (host === 'localhost') return true;
  const v4 = ipv4(host);
  if (v4) {
    const [a, b] = v4;
    return a === 127 || a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 169 && b === 254);
  }
  if (host.startsWith('[') && host.endsWith(']')) host = host.slice(1, -1);
  if (!host.includes(':')) return false;
  if (host === '::1') return true;
  // An IPv4-mapped address is judged as the IPv4 address it carries.
  const mapped = host.match(/^::ffff:(.+)$/);
  if (mapped) {
    const inner = mapped[1].includes('.') ? mapped[1] : hexPair(mapped[1]);
    return inner ? isLocalAddress(`http://${inner}/`) : false;
  }
  const first = parseInt(host.split(':')[0] || '0', 16);
  // fc00::/7 is private, fe80::/10 link-local.
  return (first & 0xfe00) === 0xfc00 || (first & 0xffc0) === 0xfe80;
}

// hexPair turns the "7f00:1" a URL parser writes for ::ffff:127.0.0.1 back
// into a dotted quad.
function hexPair(text) {
  const parts = text.split(':');
  if (parts.length !== 2) return null;
  const [hi, lo] = parts.map((p) => parseInt(p, 16));
  if (Number.isNaN(hi) || Number.isNaN(lo)) return null;
  return `${hi >> 8}.${hi & 255}.${lo >> 8}.${lo & 255}`;
}

// isLocalModel is ChatModelConfig.IsLocal: local when it is set, otherwise
// only an openai-compatible server at a local address.
export function isLocalModel({ provider, base_url: baseURL, local }) {
  if (local === true || local === false) return local;
  if (provider !== 'openai-compatible') return false;
  return isLocalAddress(baseURL);
}

// localWords says what the model being local or hosted means, in the code's
// terms and no further.
export function localWords(local) {
  return local
    ? 'Counts as local: the tools that return container logs are offered to it.'
    : "Counts as hosted: the tools that return container logs aren't offered to it, and logs in what other tools return are left out.";
}

const FAMILIES = ['haiku', 'sonnet', 'opus'];

// modelLabel is a model ID as the row says it: a Claude family by name,
// anything else as written.
export function modelLabel(id) {
  const text = String(id || '').trim();
  if (!text) return '';
  if (/^claude-/i.test(text)) {
    const family = text
      .toLowerCase()
      .split(/[-_.:]/)
      .find((p) => FAMILIES.includes(p));
    if (family) return `Claude ${family.charAt(0).toUpperCase()}${family.slice(1)}`;
  }
  return text;
}

export function people(n) {
  if (n === 0) return 'nobody';
  return n === 1 ? '1 person' : `${n} people`;
}

// chatSummary is the Chat row's second line.
export function chatSummary(chat) {
  if (!chat) return 'Off';
  if (!chat.enabled) return 'Off';
  const parts = ['On', people((chat.allowed_users ?? []).length)];
  parts.push(chat.model ? modelLabel(chat.model.model) || chat.model.provider : 'Commands only');
  return parts.join(' · ');
}

// chatBadge marks a chat that will not start. chat.problems is the list the
// chat refuses to start on, so an enabled chat with any of them is off in
// practice; a disabled one with a problem is only a file to fix.
export function chatBadge(chat) {
  if (!chat?.problems?.length) return null;
  return chat.enabled ? { tone: 'warn', text: "Won't start" } : { tone: 'warn', text: 'Needs a fix' };
}

// riskWords is what a person on the list could do, at this max_risk.
export function riskWords(maxRisk, who = 'They') {
  switch (maxRisk) {
    case 'write':
      return `${who} could ask for changes classed write, such as restarting a container, and run each one by pressing Approve. Anything classed above write is refused.`;
    case 'destructive':
      return `${who} could ask for changes up to destructive ones, such as stopping a container, and run each one by pressing Approve; a destructive one asks a second time.`;
    case 'read':
    case '':
    case undefined:
    case null:
      return `${who} could ask about this machine. Anything classed above read is refused.`;
    default:
      return `max_risk is "${maxRisk}", which is not a class, so the chat won't start until it is fixed in the file.`;
  }
}

export const ID_ADVICE =
  "homebutler can't check who a Telegram ID belongs to, so make sure it is yours or someone you trust. To find your own, message @userinfobot on Telegram.";

// parseUserID reads a typed Telegram user ID: a positive whole number.
// Returns { id } or { error }.
export function parseUserID(text, list = []) {
  const raw = String(text ?? '').trim();
  if (!raw) return { error: 'Type a Telegram user ID.' };
  if (!/^\d+$/.test(raw) || /^0+$/.test(raw)) {
    return /^-\d+$/.test(raw)
      ? { error: "That's a group's chat ID. List the people in it instead; a user ID is a positive number." }
      : { error: 'A Telegram user ID is a positive whole number, such as 123456789.' };
  }
  const id = Number(raw);
  if (!Number.isSafeInteger(id)) return { error: 'That is longer than a Telegram user ID.' };
  if (list.includes(id)) return { error: `${id} is already on the list.` };
  return { id };
}

// newUsers are the IDs in draft the file does not have.
export function newUsers(base = [], draft = []) {
  return (draft ?? []).filter((id) => !(base ?? []).includes(id));
}

// The section's values, keyed by config key.
export function chatValues(config) {
  const c = config?.chat ?? {};
  const m = c.model;
  return {
    'chat.enabled': Boolean(c.enabled),
    'chat.allowed_users': [...(c.allowed_users ?? [])],
    'chat.audit_log': c.audit_log ?? '',
    'chat.model.provider': m?.provider ?? '',
    'chat.model.model': m?.model ?? '',
    'chat.model.base_url': m?.base_url ?? '',
    'chat.model.local': m ? (m.local ?? null) : null,
    'chat.digest.at': c.digest ? (c.digest.at ?? '') : null,
  };
}

const MODEL_FIELDS = {
  'chat.model.provider': 'provider',
  'chat.model.model': 'model',
  'chat.model.base_url': 'base_url',
  'chat.model.local': 'local',
  'chat.model.api_key': 'api_key',
};

// chatBody is the PUT for the changed keys only. A staged removal of the
// model sends nothing else about it.
export function chatBody(changes) {
  const body = {};
  if ('chat.enabled' in changes) body.enabled = changes['chat.enabled'];
  if ('chat.allowed_users' in changes) body.allowed_users = changes['chat.allowed_users'];
  if ('chat.audit_log' in changes) body.audit_log = changes['chat.audit_log'];

  if (changes['chat.model.remove']) {
    body.model = { remove: true };
  } else {
    const model = {};
    for (const [key, field] of Object.entries(MODEL_FIELDS)) {
      if (key in changes && changes[key] !== undefined) model[field] = changes[key];
    }
    if (Object.keys(model).length) body.model = model;
  }

  if ('chat.digest.at' in changes) {
    const at = changes['chat.digest.at'];
    body.digest = at === null ? { remove: true } : { at };
  }
  return body;
}

// keyMustResend says the saved api_key has to be typed again before this can
// be sent: the server refuses to carry a saved key to a new provider or
// address by itself (config.checkChatDestination).
export function keyMustResend(keySet, base, draft) {
  if (!keySet || draft['chat.model.remove']) return false;
  if (draft['chat.model.api_key']) return false;
  return draft['chat.model.provider'] !== base['chat.model.provider'] || draft['chat.model.base_url'] !== base['chat.model.base_url'];
}

// typedConfirm is the ConfirmByName props for a save that lets someone new in
// while max_risk is above read, or null for the plain sheet.
export function typedConfirm(changes, reasons, base, maxRisk) {
  if (!('chat.allowed_users' in changes)) return null;
  const added = newUsers(base['chat.allowed_users'], changes['chat.allowed_users']);
  if (!added.length) return null;
  if (!maxRisk || maxRisk === 'read') return null;
  const name = added.join(',');
  const who = added.length === 1 ? String(added[0]) : 'each of them';
  const title =
    added.length === 1 ? `Let ${added[0]} change things on this machine?` : `Let ${added.length} people change things on this machine?`;
  return {
    name,
    title,
    label: title,
    what: `This chat's max_risk is ${maxRisk}. ${ID_ADVICE}`,
    final: riskWords(maxRisk, who.charAt(0).toUpperCase() + who.slice(1)),
    reasons,
    keepLabel: "Don't add",
    confirmLabel: 'Add and save',
    busyLabel: 'Saving…',
  };
}
