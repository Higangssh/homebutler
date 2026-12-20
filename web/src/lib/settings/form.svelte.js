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
//
// A key the draft has and the file does not (a write-only api_key, a list
// item being added) is a change like any other. Such a key never goes into
// `base`: after a save, base is read back from the config, so a value the
// server does not return is not kept here as if it were on disk.
import { StaleConfigError, UnauthorizedError } from '../api.js';

const CONFIRM_TAIL = /\.?\s*Send confirm=true to say that is what you meant\.?$/;
const REFUSING = /^refusing to save:\s*/;

const isItem = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);

function same(a, b) {
  return JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
}

// confirmReasons reads the reasons out of a 400 that needs `confirm: true`:
// the list the server sends beside the sentence, or, from a server older than
// that list, the sentence split where the server joins it. Null when the
// error is not that.
export function confirmReasons(message, list) {
  const text = String(message || '');
  if (!CONFIRM_TAIL.test(text)) return null;
  if (Array.isArray(list) && list.length) return list;
  return text
    .replace(CONFIRM_TAIL, '')
    .split('; ')
    .map((r) => r.trim())
    .filter(Boolean);
}

// errorKey is the config key a server message starts with, whole:
// "alerts.rules[disk-full].threshold" from "alerts.rules[disk-full].threshold: ...".
export function errorKey(message) {
  const text = String(message || '').replace(REFUSING, '');
  const m = text.match(/^([a-z_][\w.-]*(?:\[[^\]]*\][\w.-]*)*):\s/i);
  return m ? m[1] : '';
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
  // idle | saving | network | noanswer | conflict | error
  status = $state('idle');
  error = $state('');
  fieldErrors = $state({});
  // The whole config key the last refusal named, for a section whose fields
  // are items in a list ("alerts.rules[disk-full].threshold").
  errorKey = $state('');
  // key -> the value the file now holds, for an edited field that also
  // changed on disk under "Reload and keep my changes".
  onDisk = $state({});
  // Edits "Reload and keep my changes" could not keep, because the item
  // they were to is no longer in the file (or can no longer be changed
  // here): [{ key, value }]. The section says which, and why.
  dropped = $state([]);
  // The last successful save's answer, for the result banner.
  result = $state(null);
  // { reasons, changes, typed } while a save waits on the person to confirm
  // it. changes is what was sent and is what a confirm resends.
  confirming = $state(null);
  // The revision base was read with. Saved with this, never with whatever
  // the shell's config says now, so a base that is out of date cannot ride a
  // newer revision past the server's staleness check.
  revision = $state('');

  #values;
  #send;
  #typed;
  #ctx;
  #id;
  #perField;

  // perField: the values are items (an alert rule), each an object of
  // fields. Reloading after a 409 then keeps only the fields that were
  // edited, over the item as the file now has it, rather than putting the
  // whole item back as it was read before.
  constructor({ id, ctx, values, send, typed, perField = false }) {
    this.#id = id;
    this.#perField = perField;
    this.#ctx = ctx;
    this.#values = values;
    this.#send = send;
    this.#typed = typed;
    const v = values(ctx.config);
    this.base = { ...v };
    this.draft = { ...v };
    this.revision = ctx.config?.revision ?? '';
  }

  get keys() {
    return [...new Set([...Object.keys(this.base), ...Object.keys(this.draft)])];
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

  // errorFor is the refusal about `prefix` or anything under it, for a
  // section that places errors on list items itself.
  errorFor(prefix) {
    if (!this.errorKey || !this.error) return '';
    const k = this.errorKey;
    return k === prefix || k.startsWith(`${prefix}.`) || k.startsWith(`${prefix}[`) ? this.error : '';
  }

  set(key, value) {
    this.draft[key] = value;
    if (this.fieldErrors[key]) {
      const next = { ...this.fieldErrors };
      delete next[key];
      this.fieldErrors = next;
    }
    if (['network', 'noanswer', 'error'].includes(this.status)) this.status = 'idle';
  }

  discard() {
    this.draft = { ...this.base };
    this.dropped = [];
    this.fieldErrors = {};
    this.errorKey = '';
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
    // A confirmed resend sends exactly what the question was about. Anything
    // typed since the first request went out is not part of what was
    // confirmed; it stays staged, like anything else typed during a save.
    const changes = confirm && this.confirming?.changes ? this.confirming.changes : this.changes();
    this.status = 'saving';
    this.error = '';
    this.errorKey = '';
    this.fieldErrors = {};
    this.confirming = null;
    let result;
    try {
      result = await this.#send(changes, { revision: this.revision, confirm });
    } catch (err) {
      this.#failed(err, changes);
      return;
    }

    // Saved. The shell reads the config again; base is what it now says, and
    // anything typed while the request was out, or while the config was
    // being read again, stays typed.
    this.result = { notices: result?.notices ?? [], restartNeeded: result?.restart_needed ?? [] };
    this.status = 'idle';
    this.onDisk = {};
    this.dropped = [];
    const sentBase = { ...this.base };
    const reread = await this.#ctx.saved(this.#id, result);
    const typedMeanwhile = {};
    for (const k of this.keys) {
      const sent = k in changes ? changes[k] : sentBase[k];
      if (!same(this.draft[k], sent)) typedMeanwhile[k] = this.draft[k];
    }
    if (reread !== false && this.#ctx.config) {
      this.base = { ...this.#values(this.#ctx.config) };
      this.revision = this.#ctx.config.revision ?? result?.revision ?? '';
    } else {
      const next = { ...this.base };
      for (const [k, v] of Object.entries(changes)) if (k in this.base) next[k] = v;
      this.base = next;
      this.revision = result?.revision ?? this.revision;
    }
    this.draft = { ...this.base, ...typedMeanwhile };
  }

  #failed(err, changes) {
    if (err instanceof UnauthorizedError) {
      // The token stopped working. The page asks for it again and keeps this
      // section, edits and all, behind the question.
      this.status = 'idle';
      return;
    }
    if (err instanceof StaleConfigError) {
      this.status = 'conflict';
      this.error = '';
      return;
    }
    if (err?.status === undefined) {
      // The request went out and no answer came back. It may have been
      // saved; what was typed is still here to send again.
      this.status = 'network';
      this.error = '';
      return;
    }
    if (!err.answered) {
      // Something between here and homebutler answered instead (a proxy's
      // 502). Whether the save reached homebutler is not known.
      this.status = 'noanswer';
      this.error = `${err.status}`;
      return;
    }
    const reasons = err.status === 400 ? confirmReasons(err.message, err.confirmReasons) : null;
    if (reasons) {
      this.status = 'idle';
      this.confirming = { reasons, changes, typed: this.#typed?.(changes, reasons) ?? null };
      return;
    }
    this.status = 'error';
    const message = err.message.replace(REFUSING, '');
    this.errorKey = errorKey(err.message);
    const key = fieldFor(err.message, this.keys);
    if (key) {
      this.fieldErrors = { [key]: message };
      this.error = message;
    } else {
      this.error = message;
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
    if ((await this.#ctx.reload()) === false || !this.#ctx.config?.revision) {
      this.error = 'The config could not be read again, so nothing was reloaded. Your changes are still here.';
      return;
    }
    const fresh = this.#values(this.#ctx.config);
    const kept = {};
    const onDisk = {};
    const dropped = [];
    for (const [k, edit] of Object.entries(edits)) {
      if (this.#perField && k in before && !(k in fresh)) {
        // The item this edit was to has gone from the file, or can no
        // longer be changed here. Kept, it would be sent as something new.
        dropped.push({ key: k, value: edit });
        continue;
      }
      if (this.#perField && isItem(edit) && isItem(before[k]) && isItem(fresh[k])) {
        const merged = { ...fresh[k] };
        const moved = {};
        for (const f of new Set([...Object.keys(edit), ...Object.keys(before[k])])) {
          if (same(edit[f], before[k][f])) continue;
          if (f in edit) merged[f] = edit[f];
          else delete merged[f];
          if (!same(fresh[k][f], before[k][f])) moved[f] = fresh[k][f];
        }
        kept[k] = merged;
        if (Object.keys(moved).length) onDisk[k] = moved;
        continue;
      }
      kept[k] = edit;
      if (!same(fresh[k], before[k])) onDisk[k] = fresh[k];
    }
    this.base = { ...fresh };
    this.revision = this.#ctx.config.revision;
    this.draft = { ...fresh, ...kept };
    this.onDisk = onDisk;
    this.dropped = dropped;
    this.status = 'idle';
    this.error = '';
  }

  dismissResult() {
    this.result = null;
  }
}
