import { describe, expect, it, vi } from 'vitest';
import { StaleConfigError, UnauthorizedError } from '../api.js';
import { SectionForm } from './form.svelte.js';

const START = { revision: 'r1', editable: true, alerts: { cpu: 90, memory: 85 } };

// ctx as the shell gives it. `after` is what the config reads as once a save
// or a reload has gone through.
function setup({ send, config = START, after, values, typed } = {}) {
  const ctx = {
    config,
    reload: vi.fn(async () => {
      if (after) ctx.config = after;
      return true;
    }),
    saved: vi.fn(async () => {
      if (after) ctx.config = after;
      return true;
    }),
  };
  const form = new SectionForm({
    id: 'thresholds',
    ctx,
    values: values ?? ((c) => ({ 'alerts.cpu': c.alerts.cpu, 'alerts.memory': c.alerts.memory })),
    send: send ?? vi.fn(async () => ({ saved: true, revision: 'r2' })),
    typed,
  });
  return { form, ctx };
}

const err = (message, status, extra = {}) => Object.assign(new Error(message), { status, answered: true, ...extra });

describe('SectionForm', () => {
  it('counts changes and sends only those, with the revision it read', async () => {
    const send = vi.fn(async () => ({ saved: true, revision: 'r2', restart_needed: ['watch'], notices: ['n'] }));
    const { form, ctx } = setup({ send, after: { ...START, revision: 'r2', alerts: { cpu: 75, memory: 85 } } });
    expect(form.dirty).toBe(false);
    form.set('alerts.cpu', 75);
    form.set('alerts.memory', 85);
    expect(form.count).toBe(1);

    await form.save();
    expect(send).toHaveBeenCalledWith({ 'alerts.cpu': 75 }, { revision: 'r1', confirm: false });
    expect(form.dirty).toBe(false);
    expect(form.result).toEqual({ notices: ['n'], restartNeeded: ['watch'] });
    expect(form.revision).toBe('r2');
    expect(ctx.saved).toHaveBeenCalledWith('thresholds', expect.objectContaining({ revision: 'r2' }));
  });

  // After a save, base is what the config now says, not what was sent: the
  // server may normalise a value, and a write-only key is never returned.
  it('reads base back from the config after a save', async () => {
    const { form } = setup({
      values: (c) => ({ 'chat.model.model': c.model }),
      config: { revision: 'r1', editable: true, model: 'haiku' },
      after: { revision: 'r2', editable: true, model: 'claude-haiku-4-5' },
    });
    form.set('chat.model.model', 'haiku ');
    form.set('chat.model.api_key', { value: 'sk-1' });
    expect(form.count).toBe(2);

    await form.save();
    expect(form.base).toEqual({ 'chat.model.model': 'claude-haiku-4-5' });
    expect('chat.model.api_key' in form.base).toBe(false);
    expect(form.dirty).toBe(false);
  });

  // The save holds the revision of the values it was built from. A newer
  // revision on the shell's config, read by something else, is not used: it
  // would carry an old base past the staleness check.
  it('never saves with a revision it did not read its values with', async () => {
    const send = vi.fn(async () => ({ saved: true, revision: 'r3' }));
    const { form, ctx } = setup({ send });
    ctx.config = { ...START, revision: 'r-sibling' };
    form.set('alerts.cpu', 70);
    await form.save();
    expect(send).toHaveBeenCalledWith({ 'alerts.cpu': 70 }, { revision: 'r1', confirm: false });
  });

  it('keeps what was typed while the save was out', async () => {
    let finish;
    const send = vi.fn(() => new Promise((resolve) => (finish = resolve)));
    const { form } = setup({ send, after: { ...START, revision: 'r2', alerts: { cpu: 70, memory: 85 } } });
    form.set('alerts.cpu', 70);
    const saving = form.save();
    form.set('alerts.memory', 60);
    finish({ saved: true, revision: 'r2' });
    await saving;
    expect(form.draft).toEqual({ 'alerts.cpu': 70, 'alerts.memory': 60 });
    expect(form.changed).toEqual(['alerts.memory']);
  });

  // "Saved" shows as soon as the PUT answers, while the config is still
  // being read again; a switch flipped in that moment was lost.
  it('keeps what was typed while the config was read again after the save', async () => {
    const { form, ctx } = setup({ after: { ...START, revision: 'r2', alerts: { cpu: 70, memory: 85 } } });
    let reread;
    ctx.saved = vi.fn(
      () =>
        new Promise((resolve) => {
          reread = () => {
            ctx.config = { ...START, revision: 'r2', alerts: { cpu: 70, memory: 85 } };
            resolve(true);
          };
        })
    );
    form.set('alerts.cpu', 70);
    const saving = form.save();
    await vi.waitFor(() => expect(reread).toBeTypeOf('function'));
    form.set('alerts.memory', 60);
    reread();
    await saving;
    expect(form.draft).toEqual({ 'alerts.cpu': 70, 'alerts.memory': 60 });
    expect(form.changed).toEqual(['alerts.memory']);
  });

  it('says no answer came back, and keeps the edits, when the request got none', async () => {
    const { form } = setup({ send: vi.fn(async () => Promise.reject(new TypeError('Failed to fetch'))) });
    form.set('alerts.cpu', 75);
    await form.save();
    expect(form.status).toBe('network');
    expect(form.draft['alerts.cpu']).toBe(75);
  });

  it('tells a proxy answering apart from homebutler refusing', async () => {
    const { form } = setup({ send: vi.fn(async () => Promise.reject(err('502 Bad Gateway', 502, { answered: false }))) });
    form.set('alerts.cpu', 75);
    await form.save();
    expect(form.status).toBe('noanswer');
    expect(form.error).toBe('502');
  });

  it('keeps the edits when the token stops working mid-save', async () => {
    const { form } = setup({ send: vi.fn(async () => Promise.reject(new UnauthorizedError())) });
    form.set('alerts.cpu', 75);
    await form.save();
    expect(form.status).toBe('idle');
    expect(form.count).toBe(1);
  });

  it('puts a refusal beside the field it names, and keeps the whole key', async () => {
    const { form } = setup({ send: vi.fn(async () => Promise.reject(err('alerts.cpu: must be at most 100', 400))) });
    form.set('alerts.cpu', 75);
    await form.save();
    expect(form.status).toBe('error');
    expect(form.fieldErrors).toEqual({ 'alerts.cpu': 'alerts.cpu: must be at most 100' });
    expect(form.errorKey).toBe('alerts.cpu');
    expect(form.errorFor('alerts')).toBe('alerts.cpu: must be at most 100');
    expect(form.errorFor('chat')).toBe('');
  });

  it('asks, then resends the same change with confirm', async () => {
    const e = err('it does a thing; and another. Send confirm=true to say that is what you meant', 400, {
      confirmReasons: ['it does a thing', 'and another'],
    });
    const send = vi.fn().mockRejectedValueOnce(e).mockResolvedValueOnce({ saved: true, revision: 'r2' });
    const { form } = setup({ send });
    form.set('alerts.cpu', 75);
    await form.save();
    expect(form.confirming.reasons).toEqual(['it does a thing', 'and another']);

    // Cancelling leaves the change staged.
    form.cancelConfirm();
    expect(form.confirming).toBeNull();
    expect(form.count).toBe(1);

    await form.save(true);
    expect(send).toHaveBeenLastCalledWith({ 'alerts.cpu': 75 }, { revision: 'r1', confirm: true });
  });

  // What was typed while the first request was out was never asked about,
  // so the confirmed resend does not carry it; it stays staged.
  it('a confirm resends what was asked about, not what was typed since', async () => {
    const e = err('it does a thing. Send confirm=true to say that is what you meant', 400, {
      confirmReasons: ['it does a thing'],
    });
    let answer;
    const send = vi
      .fn()
      .mockImplementationOnce(() => new Promise((_, reject) => (answer = () => reject(e))))
      .mockResolvedValueOnce({ saved: true, revision: 'r2' });
    const { form } = setup({ send });
    form.set('alerts.cpu', 75);
    const first = form.save();
    form.set('alerts.memory', 70);
    answer();
    await first;
    expect(form.confirming.changes).toEqual({ 'alerts.cpu': 75 });

    await form.save(true);
    expect(send).toHaveBeenLastCalledWith({ 'alerts.cpu': 75 }, { revision: 'r1', confirm: true });
    expect(form.draft['alerts.memory']).toBe(70);
    expect(form.isChanged('alerts.memory')).toBe(true);
  });

  // 409: reload, keep every edit over the new file, and flag an edited field
  // that also changed on disk.
  it('reloads and keeps the edits after a conflict', async () => {
    const { form } = setup({
      send: vi.fn(async () => Promise.reject(new StaleConfigError('stale'))),
      after: { revision: 'r9', editable: true, alerts: { cpu: 80, memory: 70 } },
    });
    form.set('alerts.cpu', 75);
    await form.save();
    expect(form.status).toBe('conflict');

    await form.reloadKeep();
    expect(form.status).toBe('idle');
    expect(form.draft).toEqual({ 'alerts.cpu': 75, 'alerts.memory': 70 });
    expect(form.base).toEqual({ 'alerts.cpu': 80, 'alerts.memory': 70 });
    expect(form.onDisk).toEqual({ 'alerts.cpu': 80 });
    expect(form.revision).toBe('r9');
  });

  it('says so when the re-read after a conflict fails', async () => {
    const { form, ctx } = setup({ send: vi.fn(async () => Promise.reject(new StaleConfigError('stale'))) });
    ctx.reload = vi.fn(async () => false);
    form.set('alerts.cpu', 75);
    await form.save();
    await form.reloadKeep();
    expect(form.status).toBe('conflict');
    expect(form.error).toMatch(/could not be read again/);
  });

  it('discards back to the file', () => {
    const { form } = setup();
    form.set('alerts.cpu', 75);
    form.set('alerts.extra', 1);
    form.discard();
    expect(form.dirty).toBe(false);
  });

  // A form whose values are items (an alert rule): after a 409, only the
  // fields that were edited are put back, over the item as the file now has
  // it. Putting the whole item back would undo a change made on disk to a
  // field nobody touched here.
  describe('items, field by field', () => {
    const rule = (extra = {}) => ({ name: 'down', metric: 'container', cooldown: '', action: 'restart', ...extra });
    function items(before, after) {
      const ctx = {
        config: { revision: 'r1', editable: true, rules: before },
        reload: vi.fn(async () => {
          ctx.config = { revision: 'r2', editable: true, rules: after };
          return true;
        }),
        saved: vi.fn(async () => true),
      };
      const form = new SectionForm({
        id: 'rules',
        ctx,
        values: (c) => Object.fromEntries(Object.entries(c.rules)),
        send: vi.fn(),
        perField: true,
      });
      return form;
    }

    it('keeps the edited field and takes the rest from the file', async () => {
      const form = items({ a: rule() }, { a: rule({ cooldown: '30m' }) });
      form.set('a', rule({ action: 'notify' }));
      await form.reloadKeep();
      expect(form.draft.a).toEqual(rule({ action: 'notify', cooldown: '30m' }));
      expect(form.onDisk).toEqual({});
      expect(form.changes()).toEqual({ a: rule({ action: 'notify', cooldown: '30m' }) });
    });

    it('says which field moved under an edit', async () => {
      const form = items({ a: rule() }, { a: rule({ cooldown: '30m' }) });
      form.set('a', rule({ cooldown: '10m' }));
      await form.reloadKeep();
      expect(form.draft.a.cooldown).toBe('10m');
      expect(form.onDisk).toEqual({ a: { cooldown: '30m' } });
    });

    // Gone from the file, or locked there: kept, the edit would be sent as
    // a new rule. It is dropped, and the form says so.
    it('drops an edit to an item the file no longer has, and keeps new ones', async () => {
      const form = items({ a: rule(), b: rule({ name: 'b' }) }, { b: rule({ name: 'b' }) });
      form.set('a', { ...rule(), remove: true });
      form.set('new-1', rule({ name: 'n' }));
      await form.reloadKeep();
      expect(form.dropped).toEqual([{ key: 'a', value: { ...rule(), remove: true } }]);
      expect('a' in form.draft).toBe(false);
      expect(form.changes()).toEqual({ 'new-1': rule({ name: 'n' }) });
    });
  });
});
