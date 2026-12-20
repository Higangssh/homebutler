// SectionForm is the editing state of one settings section that saves through
// the dock: what the file holds, what has been typed over it, and what the
// last save said.
//
// Values are flat and keyed by their config key ("alerts.cpu"), because the
// server names a refused value by that key too ("alerts.cpu: ..."), and a
// form puts the sentence beside the field by matching the prefix.
//
// A section supplies two functions:
//
//   values(config)            -> { 'alerts.cpu': 90, ... } as the file holds them
//   send(changes, { revision, confirm }) -> the PUT, with only `changes` in it
//
// and, optionally, typed(changes, reasons) -> props for ConfirmByName when a
// change needs the person to type something rather than press a button.
import { StaleConfigError } from '../api.js';

const CONFIRM_TAIL = /\.?\s*Send confirm=true to say that is what you meant\.?$/;
const REFUSING = /^refusing to save:\s*/;

function same(a, b) {
  return JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
}

// confirmReasons reads the reasons out of the 400 a save that needs
// `confirm: true` answers with. Null when the message is not that.
export function confirmReasons(message) {
  const text = String(message || '');
  if (!CONFIRM_TAIL.test(text)) return null;
  return text
    .replace(CONFIRM_TAIL, '')
    .split('; ')
    .map((r) => r.trim())
    .filter(Boolean);
}

// fieldFor is the key a server message is about: the longest of `keys` the
// message starts with, followed by ':', '.', '[' or a space. Null when none.
export function fieldFor(message, keys) {
  const text = String(message || '').replace(REFUSING, '');
  let best = null;
  for (const key of keys) {
    if (!text.startsWith(key)) continue;
    const next = text.charAt(key.length);
    if (next && !':.[ '.includes(next)) continue;
    if (!best || key.length > best.length) best = key;
  }
  return best;
}

export class SectionForm {
  base = $state({});
  draft = $state({});
  // idle | saving | network | conflict | error
  status = $state('idle');
  error = $state('');
  fieldErrors = $state({});
  // key -> the value the file now holds, for an edited field that also
  // changed on disk under "Reload and keep my changes".
  onDisk = $state({});
  // The last successful save's answer, for the result banner.
  result = $state(null);
  // { reasons, typed } while a save waits on the person to confirm it.
  confirming = $state(null);

  #values;
  #send;
  #typed;
  #ctx;
  #id;

  constructor({ id, ctx, values, send, typed }) {
    this.#id = id;
    this.#ctx = ctx;
    this.#values = values;
    this.#send = send;
    this.#typed = typed;
    const v = values(ctx.config);
    this.base = { ...v };
    this.draft = { ...v };
  }

  get keys() {
    return Object.keys(this.base);
  }

  get changed() {
    return this.keys.filter((k) => !same(this.draft[k], this.base[k]));
  }

  get count() {
    return this.changed.length;
  }

  get dirty() {
    return this.count > 0;
  }

  get editable() {
    return Boolean(this.#ctx.config?.editable);
  }

  isChanged(key) {
    return !same(this.draft[key], this.base[key]);
  }

  set(key, value) {
    this.draft[key] = value;
    if (this.fieldErrors[key]) {
      const next = { ...this.fieldErrors };
      delete next[key];
      this.fieldErrors = next;
    }
    if (this.status === 'network' || this.status === 'error') this.status = 'idle';
  }

  discard() {
    this.draft = { ...this.base };
    this.fieldErrors = {};
    this.onDisk = {};
    this.error = '';
    this.status = 'idle';
  }

  changes() {
    const out = {};
    for (const k of this.changed) out[k] = this.draft[k];
    return out;
  }

  async save(confirm = false) {
    if (this.status === 'saving' || !this.dirty) return;
    const changes = this.changes();
    this.status = 'saving';
    this.error = '';
    this.fieldErrors = {};
    this.confirming = null;
    try {
      const result = await this.#send(changes, { revision: this.#ctx.config?.revision ?? '', confirm });
      this.base = { ...this.base, ...changes };
      this.draft = { ...this.base };
      this.onDisk = {};
      this.result = { notices: result?.notices ?? [], restartNeeded: result?.restart_needed ?? [] };
      this.status = 'idle';
      await this.#ctx.saved(this.#id, result);
    } catch (err) {
      this.#failed(err, changes);
    }
  }

  #failed(err, changes) {
    if (err instanceof StaleConfigError) {
      this.status = 'conflict';
      this.error = err.message;
      return;
    }
    if (err?.status === undefined) {
      // The request never got an answer: nothing was saved, and what was
      // typed is still here to send again.
      this.status = 'network';
      this.error = err?.message || '';
      return;
    }
    const reasons = err.status === 400 ? confirmReasons(err.message) : null;
    if (reasons) {
      this.status = 'idle';
      this.confirming = { reasons, typed: this.#typed?.(changes, reasons) ?? null };
      return;
    }
    this.status = 'error';
    const key = fieldFor(err.message, this.keys);
    if (key) {
      this.fieldErrors = { [key]: err.message.replace(REFUSING, '') };
      this.error = '';
    } else {
      this.error = err.message;
    }
  }

  cancelConfirm() {
    // The change stays staged in the dock; only the question goes away.
    this.confirming = null;
  }

  // reloadKeep is the answer to a 409: read the file again, keep every edit
  // over it, and flag an edited field whose value also changed on disk so the
  // person looks at it before saving.
  async reloadKeep() {
    const edits = this.changes();
    const before = { ...this.base };
    if ((await this.#ctx.reload()) === false) {
      this.error = 'The config could not be read again. Your changes are still here.';
      return;
    }
    const fresh = this.#values(this.#ctx.config);
    const onDisk = {};
    for (const k of Object.keys(edits)) {
      if (!same(fresh[k], before[k])) onDisk[k] = fresh[k];
    }
    this.base = { ...fresh };
    this.draft = { ...fresh, ...edits };
    this.onDisk = onDisk;
    this.status = 'idle';
    this.error = '';
  }

  dismissResult() {
    this.result = null;
  }
}
