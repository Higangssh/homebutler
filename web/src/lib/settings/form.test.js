import { describe, expect, it, vi } from 'vitest';
import { StaleConfigError } from '../api.js';
import { SectionForm } from './form.svelte.js';

function setup({ send, config = { revision: 'r1', editable: true, alerts: { cpu: 90, memory: 85 } }, reloadTo } = {}) {
  const ctx = {
    config,
    reload: vi.fn(async () => {
      if (reloadTo) ctx.config = reloadTo;
      return true;
    }),
    saved: vi.fn(async () => {}),
  };
  const form = new SectionForm({
    id: 'thresholds',
    ctx,
    values: (c) => ({ 'alerts.cpu': c.alerts.cpu, 'alerts.memory': c.alerts.memory }),
    send: send ?? vi.fn(async () => ({ saved: true, revision: 'r2' })),
  });
  return { form, ctx };
}

describe('SectionForm', () => {
  it('counts changes and sends only those, with the revision', async () => {
    const send = vi.fn(async () => ({ saved: true, revision: 'r2', restart_needed: ['watch'], notices: ['n'] }));
    const { form, ctx } = setup({ send });
    expect(form.dirty).toBe(false);
    form.set('alerts.cpu', 75);
    form.set('alerts.memory', 85);
    expect(form.count).toBe(1);

    await form.save();
    expect(send).toHaveBeenCalledWith({ 'alerts.cpu': 75 }, { revision: 'r1', confirm: false });
    expect(form.dirty).toBe(false);
    expect(form.result).toEqual({ notices: ['n'], restartNeeded: ['watch'] });
    expect(ctx.saved).toHaveBeenCalledWith('thresholds', expect.objectContaining({ revision: 'r2' }));
  });

  it('keeps the edits when the request never got an answer', async () => {
    const { form } = setup({ send: vi.fn(async () => Promise.reject(new TypeError('Failed to fetch'))) });
    form.set('alerts.cpu', 75);
    await form.save();
    expect(form.status).toBe('network');
    expect(form.draft['alerts.cpu']).toBe(75);
  });

  it('puts a refusal beside the field it names', async () => {
    const err = Object.assign(new Error('alerts.cpu: must be at most 100'), { status: 400 });
    const { form } = setup({ send: vi.fn(async () => Promise.reject(err)) });
    form.set('alerts.cpu', 75);
    await form.save();
    expect(form.status).toBe('error');
    expect(form.fieldErrors).toEqual({ 'alerts.cpu': 'alerts.cpu: must be at most 100' });
    expect(form.error).toBe('');
  });

  it('asks, then resends the same change with confirm', async () => {
    const err = Object.assign(new Error('it does a thing; and another. Send confirm=true to say that is what you meant'), {
      status: 400,
    });
    const send = vi.fn().mockRejectedValueOnce(err).mockResolvedValueOnce({ saved: true, revision: 'r2' });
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
    expect(form.dirty).toBe(false);
  });

  // 409: reload, keep every edit over the new file, and flag an edited field
  // that also changed on disk.
  it('reloads and keeps the edits after a conflict', async () => {
    const { form } = setup({
      send: vi.fn(async () => Promise.reject(new StaleConfigError('stale'))),
      reloadTo: { revision: 'r9', editable: true, alerts: { cpu: 80, memory: 70 } },
    });
    form.set('alerts.cpu', 75);
    await form.save();
    expect(form.status).toBe('conflict');

    await form.reloadKeep();
    expect(form.status).toBe('idle');
    expect(form.draft).toEqual({ 'alerts.cpu': 75, 'alerts.memory': 70 });
    expect(form.base).toEqual({ 'alerts.cpu': 80, 'alerts.memory': 70 });
    expect(form.onDisk).toEqual({ 'alerts.cpu': 80 });
  });

  it('discards back to the file', () => {
    const { form } = setup();
    form.set('alerts.cpu', 75);
    form.discard();
    expect(form.dirty).toBe(false);
  });
});
