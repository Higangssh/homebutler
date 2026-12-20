// What the Backup, Certificates, Image update checks and Proxmox TLS
// sections say and send, kept apart from the components so it can be tested
// without a browser.
import { words } from './duration.js';

// ---- Backup ---------------------------------------------------------------

// retentionOn is whether backup deletes anything: a count, a size cap, or
// both. max_archives 0 keeps every archive.
export function retentionOn(retention) {
  const r = retention ?? {};
  return Number(r.max_archives) > 0 || String(r.max_bytes ?? '').trim() !== '';
}

const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

// keepsWords is the retention in a few words: "keeps 14", "keeps 14 or 20GB".
export function keepsWords(retention) {
  const r = retention ?? {};
  const n = Number(r.max_archives) || 0;
  const cap = String(r.max_bytes ?? '').trim();
  if (n > 0 && cap) return `keeps ${n} or ${cap}`;
  if (n > 0) return `keeps ${n}`;
  if (cap) return `keeps up to ${cap}`;
  return 'keeps everything';
}

export function backupSummary(backup) {
  if (!backup) return 'Not reported';
  return `${backup.path || backup.dir || 'Default folder'} · ${keepsWords(backup.retention)}`;
}

// The units a size cap is chosen in. backup reads KB, MiB and plain bytes
// too; a cap written in one of those is shown as typed, in a text box.
export const SIZE_UNITS = ['MB', 'GB', 'TB'];

// splitSize reads "20GB" as { n: 20, unit: 'GB' }, or null when the value is
// not a number and one of SIZE_UNITS.
export function splitSize(text) {
  const m = String(text ?? '').trim().match(/^(\d+(?:\.\d+)?)\s*(MB|GB|TB)$/i);
  if (!m) return null;
  return { n: Number(m[1]), unit: m[2].toUpperCase() };
}

// backupBody turns the form's changes into the PUT body.
export function backupBody(changes) {
  const body = {};
  for (const [key, value] of Object.entries(changes)) {
    if (key === 'backup.dir') body.dir = String(value ?? '').trim();
    else if (key.startsWith('backup.retention.')) {
      const field = key.slice('backup.retention.'.length);
      // A count is a number or nothing: an empty box is never sent as "".
      if (field === 'max_archives' && (value === '' || value == null)) continue;
      body.retention ??= {};
      body.retention[field] = value;
    }
  }
  return body;
}

// folderName is what a person types to move backups to `dir`: its last path
// element, or "default" when the folder goes back to the default.
export function folderName(dir) {
  const parts = String(dir ?? '').split('/').filter(Boolean);
  return parts.length ? parts[parts.length - 1] : 'default';
}

// moveLead is the first thing the move question says: what the next backup
// deletes in the new folder, with the retention as it will be after the save.
export function moveLead(dir, retention) {
  const where = dir ? dir : 'the default folder';
  const n = Number(retention?.max_archives) || 0;
  const cap = String(retention?.max_bytes ?? '').trim();
  let beyond;
  if (n > 0 && cap) beyond = `beyond the newest ${n} or ${cap}, whichever is reached first`;
  else if (n > 0) beyond = `beyond the newest ${n}`;
  else beyond = `beyond ${cap} in all`;
  return `The next backup deletes the oldest archives in ${where} ${beyond}.`;
}

// ---- Doctor ---------------------------------------------------------------

// Proxmox endpoints are read by doctor's certificate check without being
// listed, so a config with none listed is not one with nothing checked.
export function certificatesSummary(config) {
  const list = config?.doctor?.certificates ?? [];
  const proxmox = (config?.proxmox ?? []).length;
  const listed = list.length ? plural(list.length, 'host') : 'None listed';
  if (!proxmox) return listed;
  return `${listed} · ${proxmox === 1 ? 'the Proxmox endpoint' : `${proxmox} Proxmox endpoints`} too`;
}

export function imageUpdatesSummary(doctor) {
  const img = doctor?.image_updates;
  if (!img) return 'Not reported';
  if (!img.enabled) return 'Off';
  const after = words(img.cache_ttl_effective || img.cache_ttl || '6h', ['m', 'h', 'd']);
  return after ? `On · asks again after ${after}` : 'On';
}

// cleanCertificate is an entry as it is saved: trimmed, nothing else. The
// server decides what a host:port is.
export function cleanCertificate(text) {
  return String(text ?? '').trim();
}

// ---- Proxmox TLS -----------------------------------------------------------

export const TLS_FIELDS = ['fingerprint', 'ca_file', 'insecure', 'timeout'];

export function tlsKey(name, field) {
  return `proxmox[${name}].${field}`;
}

const TLS_KEY = /^proxmox\[(.*)\]\.(fingerprint|ca_file|insecure|timeout)$/;

export function parseTlsKey(key) {
  const m = String(key).match(TLS_KEY);
  return m ? { name: m[1], field: m[2] } : null;
}

export function tlsValues(endpoints) {
  const out = {};
  for (const e of endpoints ?? []) {
    out[tlsKey(e.name, 'fingerprint')] = e.fingerprint ?? '';
    out[tlsKey(e.name, 'ca_file')] = e.ca_file ?? '';
    out[tlsKey(e.name, 'insecure')] = Boolean(e.insecure);
    out[tlsKey(e.name, 'timeout')] = e.timeout ?? '';
  }
  return out;
}

// tlsBody groups the changed keys by endpoint, so only what changed is sent:
// [{ name: 'pve', fingerprint: '…' }].
export function tlsBody(changes) {
  const byName = new Map();
  for (const [key, value] of Object.entries(changes)) {
    const k = parseTlsKey(key);
    if (!k) continue;
    if (!byName.has(k.name)) byName.set(k.name, { name: k.name });
    byName.get(k.name)[k.field] = k.field === 'insecure' ? Boolean(value) : String(value ?? '').trim();
  }
  return [...byName.values()];
}

export function tlsOf(values, name) {
  return {
    fingerprint: String(values[tlsKey(name, 'fingerprint')] ?? '').trim(),
    ca_file: String(values[tlsKey(name, 'ca_file')] ?? '').trim(),
    insecure: Boolean(values[tlsKey(name, 'insecure')]),
  };
}

// tlsMode is what the Proxmox client does with these settings, in the order
// internal/proxmox/client.go checks them: a pin first, then a CA file, then
// insecure, and with none of them the system's trusted CAs.
export function tlsMode(tls) {
  if (tls?.fingerprint) return 'pin';
  if (tls?.ca_file) return 'ca';
  if (tls?.insecure) return 'skip';
  return 'system';
}

export function tlsSentence(tls) {
  switch (tlsMode(tls)) {
    case 'pin':
      return 'Only the pinned certificate is accepted. Its issuer and the name on it are not checked.';
    case 'ca':
      return `The certificate has to be signed by the CA in ${tls.ca_file}, and name this host. The system's CAs are not used.`;
    case 'skip':
      return 'Nothing is checked. The API token goes to whatever answers at that address.';
    default:
      return "The system's trusted CAs check the certificate and the name on it.";
  }
}

// tlsOverridden lists the settings that are set but not used, because one
// earlier in the order wins. Each is said beside its own control.
export function tlsOverridden(tls) {
  const out = {};
  if (tls?.fingerprint && tls?.ca_file) out.ca_file = 'Set, but not used while a pin is set.';
  if (tls?.insecure && (tls?.fingerprint || tls?.ca_file)) {
    out.insecure = `Set, but the ${tls.fingerprint ? 'pin' : 'CA file'} is used instead while one is set.`;
  }
  return out;
}

// insecureInUse is whether an endpoint's certificate goes unchecked, for the
// warning on the list row. insecure beside a pin or a CA file is overridden
// and does not count.
export function insecureInUse(endpoint) {
  return tlsMode(endpoint) === 'skip';
}

export function fingerprintHex(text) {
  return String(text ?? '').replace(/[\s:]/g, '').toUpperCase();
}

export function isFingerprint(text) {
  return /^[0-9A-F]{64}$/.test(fingerprintHex(text));
}

// fingerprintGroups is the fingerprint in groups of four bytes, for reading
// against the one Proxmox shows: ["8A 3F 91 0C", "5B E2 7D 44", …].
export function fingerprintGroups(text) {
  const hex = fingerprintHex(text);
  const bytes = hex.match(/.{1,2}/g) ?? [];
  const groups = [];
  for (let i = 0; i < bytes.length; i += 4) groups.push(bytes.slice(i, i + 4).join(' '));
  return groups;
}

export function fingerprintTail(text) {
  return fingerprintHex(text).slice(-8);
}

export function shortFingerprint(text) {
  const bytes = fingerprintHex(text).match(/.{2}/g) ?? [];
  if (bytes.length <= 8) return bytes.join(':');
  return `${bytes.slice(0, 4).join(':')} … ${bytes.slice(-4).join(':')}`;
}

// trustSteps is the questions a trust change asks, one per endpoint, in the
// order the server's reasons name them: each endpoint's own reasons, and
// what the person types back for it, the last eight characters of a new pin
// or else the endpoint's name. One typed answer never stands for another
// endpoint's change. An endpoint the reasons do not name (a server whose
// reasons do not start with "name: ") is asked about if its trust settings
// changed here.
export function trustSteps(changes, base, reasons = []) {
  const after = { ...base, ...changes };
  const changed = [
    ...new Set(
      Object.keys(changes)
        .map((k) => parseTlsKey(k))
        .filter((k) => k && k.field !== 'timeout')
        .map((k) => k.name)
    ),
  ];
  const named = [];
  for (const r of reasons) {
    const name = changed
      .filter((n) => String(r).startsWith(`${n}: `))
      .sort((a, b) => b.length - a.length)[0];
    if (name && !named.includes(name)) named.push(name);
  }
  const names = named.length ? named : changed;
  return names.map((name) => {
    const own = reasons.filter((r) => String(r).startsWith(`${name}: `));
    const tls = tlsOf(after, name);
    const fpKey = tlsKey(name, 'fingerprint');
    const caKey = tlsKey(name, 'ca_file');
    const newPin = fpKey in changes && tls.fingerprint && isFingerprint(tls.fingerprint);
    const newCA = caKey in changes && tls.ca_file ? tls.ca_file : '';
    const newSkip = tlsKey(name, 'insecure') in changes && tls.insecure;
    if (newPin) {
      return { kind: 'pin', endpoint: name, fingerprint: tls.fingerprint, type: fingerprintTail(tls.fingerprint), newCA, newSkip, reasons: own, tls };
    }
    return { kind: 'name', endpoint: name, type: name, newCA, newSkip, reasons: own, tls };
  });
}
