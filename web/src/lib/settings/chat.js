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

// ipv4 reads a dotted quad the way Go's net.ParseIP does: four decimal
// octets, none above 255 and none with a leading zero. What a browser also
// takes for an address (127.1, 0x7f.0.0.1, 2130706433) is not one to Go, so
// it is not one here either.
function ipv4(text) {
  const parts = text.split('.');
  if (parts.length !== 4) return null;
  const out = [];
  for (const p of parts) {
    if (!/^(0|[1-9][0-9]{0,2})$/.test(p)) return null;
    const n = Number(p);
    if (n > 255) return null;
    out.push(n);
  }
  return out;
}

// ipv6 reads an IPv6 address as 16 bytes, or null: hex groups of one to
// four digits, at most one "::", and an optional dotted quad at the end. No
// zone: Go's ParseIP refuses one.
function ipv6(text) {
  const halves = text.split('::');
  if (halves.length > 2) return null;
  const groups = (half) => (half === '' ? [] : half.split(':'));
  const read = (list, last) => {
    const out = [];
    for (const [i, g] of list.entries()) {
      if (last && i === list.length - 1 && g.includes('.')) {
        const v4 = ipv4(g);
        if (!v4) return null;
        out.push((v4[0] << 8) | v4[1], (v4[2] << 8) | v4[3]);
      } else if (/^[0-9a-f]{1,4}$/i.test(g)) {
        out.push(parseInt(g, 16));
      } else {
        return null;
      }
    }
    return out;
  };
  const head = read(groups(halves[0]), halves.length === 1);
  const tail = halves.length === 2 ? read(groups(halves[1]), true) : [];
  if (!head || !tail) return null;
  let words;
  if (halves.length === 1) {
    if (head.length !== 8) return null;
    words = head;
  } else {
    const fill = 8 - head.length - tail.length;
    if (fill < 1) return null;
    words = [...head, ...Array(fill).fill(0), ...tail];
  }
  return words.flatMap((w) => [w >> 8, w & 255]);
}

function localV4([a, b]) {
  return a === 127 || a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 169 && b === 254);
}

function localV6(bytes) {
  const zero = (from, to) => bytes.slice(from, to).every((x) => x === 0);
  // An IPv4-mapped address is judged as the IPv4 address it carries.
  if (zero(0, 10) && bytes[10] === 255 && bytes[11] === 255) return localV4(bytes.slice(12));
  if (zero(0, 15) && bytes[15] === 1) return true;
  // fc00::/7 is private, fe80::/10 link-local.
  return (bytes[0] & 0xfe) === 0xfc || (bytes[0] === 0xfe && (bytes[1] & 0xc0) === 0x80);
}

// A URL as written, split where Go's url.Parse splits it, with none of the
// normalising a browser's URL parser does: userinfo up to the last "@", the
// host, an optional port, and the rest.
const URL_SHAPE = /^(?:[a-z][a-z0-9+.-]*:)?\/\/(?:([^/?#]*)@)?(\[[^\]/?#]*\]|[^/?#:[\]]*)(?::[0-9]*)?([/?#].*)?$/is;

// What url.Parse refuses outright, so the address has no host to Go: an
// ASCII control character before the first "#" (Go cuts the fragment off
// first, so one after it is kept), userinfo with a character outside the
// few validUserinfo allows (a backslash, a space, a quote, anything not
// ASCII), and a "%" that is not followed by two hex digits in the userinfo,
// the path or the fragment. The query is kept as written and never checked.
const CONTROL = /[\x00-\x1f\x7f]/;
const USERINFO = /^(?:[a-z0-9\-._:~!$&'()*+,;=@]|%[0-9a-f]{2})*$/i;
const ESCAPED = /^(?:[^%]|%[0-9a-f]{2})*$/is;

function goRefuses(userinfo, rest) {
  if (userinfo !== undefined && !USERINFO.test(userinfo)) return true;
  const hash = rest.indexOf('#');
  const fragment = hash === -1 ? '' : rest.slice(hash + 1);
  const beforeHash = hash === -1 ? rest : rest.slice(0, hash);
  const path = beforeHash.split('?')[0];
  return !ESCAPED.test(path) || !ESCAPED.test(fragment);
}

// isLocalAddress is config.LocalAddress for an address typed into the form:
// localhost, or a loopback, private or link-local IP address written the one
// way Go reads it. Any other host is not local, because what it resolves to
// can change after this was decided. An address Go refuses to parse is not
// local either, however a browser would read it. Both are held to
// local-addresses.json; once saved, the section shows what the server
// decided.
export function isLocalAddress(raw) {
  const text = String(raw ?? '');
  if (CONTROL.test(text.split('#')[0])) return false;
  const m = text.match(URL_SHAPE);
  if (!m || !m[2]) return false;
  if (goRefuses(m[1], m[3] ?? '')) return false;
  const host = m[2];
  if (host.startsWith('[')) {
    const bytes = ipv6(host.slice(1, -1));
    return bytes ? localV6(bytes) : false;
  }
  if (host.toLowerCase() === 'localhost') return true;
  const v4 = ipv4(host);
  return v4 ? localV4(v4) : false;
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

// destinationMoved says the draft sends the model to a provider or address
// the file does not have, while a key is saved there. The server refuses to
// carry that key along by itself (config.checkChatDestination), so the form
// asks for it, or for its removal, before anything is sent.
export function destinationMoved(keySet, base, draft) {
  if (!keySet || draft['chat.model.remove']) return false;
  return draft['chat.model.provider'] !== base['chat.model.provider'] || draft['chat.model.base_url'] !== base['chat.model.base_url'];
}

// keyRequired is whether the key box has to be filled before a save: the
// destination moved and the key is neither typed again nor being removed.
export function keyRequired(keySet, base, draft) {
  const key = draft['chat.model.api_key'];
  return destinationMoved(keySet, base, draft) && !key?.value && !key?.clear;
}

// shownLocal is whether the model counts as local, as the section says it.
// Untouched, it is the server's own answer (model.is_local). Edited, it is
// worked out here, and only an address written the way Go reads one can make
// it local; the server says what it decided once the change is saved.
export function shownLocal(model, base, draft) {
  const keys = ['chat.model.provider', 'chat.model.base_url', 'chat.model.local'];
  if (model && keys.every((k) => draft[k] === base[k])) return Boolean(model.is_local);
  return isLocalModel({
    provider: draft['chat.model.provider'],
    base_url: draft['chat.model.base_url'],
    local: draft['chat.model.local'],
  });
}

// sameIDs compares what was typed with the IDs asked about: the same IDs,
// in any order, with any spaces.
export function sameIDs(typed, name) {
  const ids = (text) =>
    String(text ?? '')
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean)
      .sort();
  const a = ids(typed);
  const b = ids(name);
  return a.length > 0 && a.length === b.length && a.every((x, i) => x === b[i]);
}

const USER_REASON = /^chat\.allowed_users: Telegram user (\d+) can then use the chat, up to max_risk (\S+)/;

// typedConfirm is the ConfirmByName props for a save the server says lets
// someone new in while max_risk is above read, or null for the plain sheet.
// It goes by the server's reasons, not by comparing lists here: the server
// judges against the file on disk, and its IDs are as written, never
// rounded to what a JavaScript number can hold.
export function typedConfirm(reasons, fallbackRisk) {
  const users = (reasons ?? []).map((r) => r.match(USER_REASON)).filter(Boolean);
  if (!users.length) return null;
  const maxRisk = users[0][2] || fallbackRisk;
  if (!maxRisk || maxRisk === 'read') return null;
  const added = users.map((m) => m[1]);
  const name = added.join(',');
  const one = added.length === 1;
  const title = one ? `Let ${added[0]} change things on this machine?` : `Let ${added.length} people change things on this machine?`;
  return {
    name,
    title,
    label: title,
    what: `This chat's max_risk is ${maxRisk}. ${ID_ADVICE}`,
    final: riskWords(maxRisk, one ? added[0] : 'Each of them'),
    reasons,
    same: sameIDs,
    keepLabel: "Don't add",
    confirmLabel: 'Add and save',
    busyLabel: 'Saving…',
  };
}

// unsafeIDs are IDs in the file a JavaScript number cannot hold exactly.
// GET /api/config sends them as JSON numbers, so they arrive rounded, and a
// list saved from here would write the rounded ID back.
export function unsafeIDs(list) {
  return (list ?? []).filter((id) => !Number.isSafeInteger(id));
}

// usersText is the list as the file has it, for reading: allowed_users_text,
// which the server sends as strings so no ID arrives rounded.
export function usersText(chat) {
  return (chat?.allowed_users_text ?? chat?.allowed_users ?? []).join(', ');
}
