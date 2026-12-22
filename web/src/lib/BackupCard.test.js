import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import BackupCard from './BackupCard.svelte';
import { resetBackupJob } from './backupJob.svelte.js';
import { createBackup, drillBackup, getBackups, getConfig, getLatestDrill, restoreBackup } from './api.js';

vi.mock('./api.js', () => ({
  getBackups: vi.fn(),
  getConfig: vi.fn(),
  getLatestDrill: vi.fn(),
  createBackup: vi.fn(),
  drillBackup: vi.fn(),
  restoreBackup: vi.fn(),
}));

// A refusal homebutler sent, as api.js marks one.
const answered = (message, status) => Object.assign(new Error(message), { answered: true, status });

const hoursAgo = h => new Date(Date.now() - h * 3600_000).toISOString();

const archive = (name, size, h) => ({
  name,
  path: `/home/you/backups/${name}`,
  size,
  created_at: hoursAgo(h),
});

const two = [
  archive('backup_2026-12-18_030000.000.tar.gz', '1.7 GB', 51),
  archive('backup_2026-12-20_030000.000.tar.gz', '1.8 GB', 3),
];

const settings = { backup: { dir: '', path: '/home/you/backups', retention: { max_archives: 14, max_bytes: '20GB' } } };

async function show(props = {}, list = two, cfg = settings, latest = null) {
  getLatestDrill.mockResolvedValue({ latest });
  getBackups.mockResolvedValue(list);
  getConfig.mockResolvedValue(cfg);
  render(BackupCard, props);
  await vi.waitFor(() => expect(getBackups).toHaveBeenCalled());
  await new Promise(r => setTimeout(r, 0));
}

beforeEach(() => {
  vi.clearAllMocks();
  resetBackupJob();
});
afterEach(cleanup);

describe('the backup card', () => {
  it('lists archives newest first, with the folder and retention', async () => {
    await show({ canAct: true });
    expect(screen.getByText(/2 archives/).textContent).toContain('/home/you/backups');

    const names = [...document.querySelectorAll('.fname')].map(n => n.getAttribute('title'));
    expect(names).toEqual(['backup_2026-12-20_030000.000.tar.gz', 'backup_2026-12-18_030000.000.tar.gz']);

    // 3.5 GB of 20 GB is nearer its limit than 2 of 14, so it is the figure.
    expect(screen.getByText('3.5 GB / 20 GB')).toBeTruthy();
    expect(screen.getByText('Keep 14 archives or 20 GB, whichever comes first')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Create backup' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Run drill' })).toBeTruthy();
  });

  it('says what a backup holds when there are none, and offers to make one', async () => {
    await show({ canAct: true }, []);
    expect(screen.getByText('No archives yet')).toBeTruthy();
    expect(screen.getByText(/volumes and bind mounts of every Docker compose project/)).toBeTruthy();
    // Nothing to drill yet, and one way to start rather than two.
    expect(screen.queryByRole('button', { name: 'Run drill' })).toBeNull();
    expect(screen.getAllByRole('button', { name: 'Create backup' })).toHaveLength(1);
  });

  it('shows no actions without a token, and says how to get them', async () => {
    await show({ canAct: false });
    expect(screen.queryByRole('button', { name: 'Create backup' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Run drill' })).toBeNull();
    expect(screen.queryByRole('button', { name: /^Restore / })).toBeNull();
    expect(screen.getByText(/Read-only: to create, drill or restore backups here/)).toBeTruthy();
  });

  it('says what went wrong when the folder cannot be read', async () => {
    getLatestDrill.mockResolvedValue({ latest: null });
    getBackups.mockRejectedValue(new Error('failed to read backup directory: permission denied'));
    getConfig.mockResolvedValue(settings);
    render(BackupCard, { canAct: true });
    await vi.waitFor(() => expect(screen.getByRole('alert').textContent).toContain('permission denied'));
    expect(screen.getByRole('alert').textContent).toContain('homebutler can read it');
    expect(screen.queryByRole('button', { name: 'Create backup' })).toBeNull();
  });

  it('keeps every archive when retention is off, and says so', async () => {
    await show({ canAct: true }, two, { backup: { path: '/b', retention: { max_archives: 0, max_bytes: '' } } });
    expect(screen.getByText('Keep all')).toBeTruthy();
  });

  it('a failed create says what happened and what to do, and the list stays', async () => {
    createBackup.mockRejectedValue(answered('docker compose ls failed: exit status 1', 500));
    await show({ canAct: true });
    await screen.getByRole('button', { name: 'Create backup' }).click();
    await vi.waitFor(() => expect(screen.getByRole('alert').textContent).toContain('docker compose ls failed'));
    expect(screen.getByRole('alert').textContent).toContain('Check that Docker is running');
    expect(document.querySelectorAll('.fname')).toHaveLength(2);
  });

  it('a drill that fails names the app and why', async () => {
    drillBackup.mockResolvedValue({
      total: 2,
      passed: 1,
      failed: 1,
      results: [
        { app: 'gitea', archive: two[1].path, integrity: true, file_count: 10, booted: true, boot_seconds: 3, health_status: 200, passed: true },
        { app: 'vaultwarden', archive: two[1].path, integrity: true, file_count: 4, booted: false, passed: false, error: 'container exited before it answered' },
      ],
    });
    await show({ canAct: true });
    await screen.getByRole('button', { name: 'Run drill' }).click();
    const result = await vi.waitFor(() => screen.getByRole('region', { name: 'Drill result' }));
    expect(within(result).getByText('Failed')).toBeTruthy();
    expect(result.textContent).toContain('1 of 2 apps came back');
    expect(result.textContent).toContain('container exited before it answered');
  });

  it('restore sends the archive path only after its name is typed', async () => {
    restoreBackup.mockResolvedValue({ archive: two[1].path, services: ['gitea'], volumes: 1 });
    await show({ canAct: true });
    await screen.getByRole('button', { name: `Restore ${two[1].name}` }).click();

    const dialog = within(screen.getByRole('alertdialog'));
    const confirm = dialog.getByRole('button', { name: 'Replace data' });
    expect(confirm.disabled).toBe(true);
    await fireEvent.input(dialog.getByRole('textbox'), { target: { value: two[1].name } });
    expect(confirm.disabled).toBe(false);
    await confirm.click();

    await vi.waitFor(() => expect(restoreBackup).toHaveBeenCalledWith(two[1].path));
    await vi.waitFor(() => expect(screen.getByText(/Restored 1 volume for gitea/)).toBeTruthy());
  });

  it('a backup of what a killed restore left says so', async () => {
    createBackup.mockResolvedValue({
      archive: two[1].path, services: ['gitea'], volumes: 1, size: '1.8 GB',
      warnings: ['a restore of a.tar.gz was cut off and left gitea-1 stopped'],
    });
    await show({ canAct: true });
    await screen.getByRole('button', { name: 'Create backup' }).click();
    const notice = await vi.waitFor(() => screen.getByText(/left gitea-1 stopped/).closest('[role=status]'));
    expect(notice.classList.contains('warn')).toBe(true);
  });

  it('a restore that was refused everything does not say it restored', async () => {
    restoreBackup.mockResolvedValue({
      archive: two[1].path, services: ['notes'], volumes: 0, status: 'none', restored: [],
      refused: [{ service: 'notes', type: 'bind', target: '/srv/notes', reason: 'not permitted' }],
    });
    await show({ canAct: true });
    await screen.getByRole('button', { name: `Restore ${two[1].name}` }).click();
    const dialog = within(screen.getByRole('alertdialog'));
    await fireEvent.input(dialog.getByRole('textbox'), { target: { value: two[1].name } });
    await dialog.getByRole('button', { name: 'Replace data' }).click();
    const notice = await vi.waitFor(() => screen.getByText(/Nothing was restored from/).closest('[role=status]'));
    expect(notice.textContent).toContain('/srv/notes');
    expect(notice.textContent).not.toContain('Restored 0');
  });

  it('a restore says what it stopped and where the replaced data is', async () => {
    restoreBackup.mockResolvedValue({
      archive: two[1].path, services: ['gitea'], volumes: 1, status: 'complete',
      restored: [{ service: 'gitea', type: 'volume', target: 'gitea_data' }],
      stopped: ['gitea-1'], started: ['gitea-1'],
      kept: [
        { target: 'gitea_data', volume: 'gitea_data.before-restore-2' },
        { target: 'gitea_data', volume: 'gitea_data.before-restore-1', earlier: true },
      ],
    });
    await show({ canAct: true });
    await screen.getByRole('button', { name: `Restore ${two[1].name}` }).click();
    const dialog = within(screen.getByRole('alertdialog'));
    await fireEvent.input(dialog.getByRole('textbox'), { target: { value: two[1].name } });
    await dialog.getByRole('button', { name: 'Replace data' }).click();
    const notice = await vi.waitFor(() => screen.getByText(/Restored 1 volume for gitea/).closest('[role=status]'));
    expect(notice.textContent).toContain('started again: gitea-1');
    expect(notice.textContent).toContain('gitea_data.before-restore-2');
    expect(notice.textContent).not.toContain('before-restore-1');
  });

  it('a drill says what it did not check and did not drill', async () => {
    drillBackup.mockResolvedValue({
      results: [{
        app: 'gitea', archive: '/home/you/backups/backup_2026-12-20_030000.000.tar.gz', integrity: true, booted: true,
        boot_seconds: 1, health_status: 200, passed: true, warnings: ['data/gitea.db was not checked: no network'],
      }],
      total: 1, passed: 1, failed: 0,
      not_drilled: [{ service: 'postgres', reason: 'there is no health check for it' }],
    });
    await show({ canAct: true });
    await screen.getByRole('button', { name: 'Run drill' }).click();
    const result = await screen.findByRole('region', { name: 'Drill result' });
    expect(result.textContent).toContain('data/gitea.db was not checked: no network.');
    expect(result.textContent).toContain('Not drilled: postgres (there is no health check for it).');
  });

  // The drill a person ran from the CLI or an agent counts: the tile reads the
  // record every drill leaves, not only one pressed on this page.
  it('shows the last drill on record, whatever ran it', async () => {
    const old = two[0];
    await show({ canAct: true }, two, settings, { app: 'gitea', archive: old.path, passed: false, at: hoursAgo(30) });
    const tile = screen.getByText('Last drill').parentElement;
    expect(tile.textContent).toContain('30h ago');
    expect(within(tile).getByText('Failed')).toBeTruthy();
    expect(tile.textContent).toContain('gitea from');
    // Drilled before the newest archive was taken, which doctor warns about.
    expect(tile.textContent).toContain('older than the newest archive');
  });

  it('says a drill has never run when there is no record', async () => {
    await show({ canAct: true });
    const tile = screen.getByText('Last drill').parentElement;
    expect(within(tile).getByText('Never')).toBeTruthy();
  });

  // The field used to hold the name as its placeholder, so it looked filled in.
  it('the restore field starts empty and does not show the answer', async () => {
    await show({ canAct: true });
    await screen.getByRole('button', { name: `Restore ${two[1].name}` }).click();
    const box = within(screen.getByRole('alertdialog')).getByRole('textbox');
    expect(box.value).toBe('');
    expect(box.getAttribute('placeholder')).toBeNull();
  });

  it('says which containers stood still for a backup, and for how long', async () => {
    createBackup.mockResolvedValue({
      archive: '/home/you/backups/new.tar.gz', services: ['gitea'], volumes: 1, size: '1 GB',
      paused: [{ container: 'gitea-db-1', seconds: 8.4 }, { container: 'gitea-web-1', seconds: 8.3 }],
    });
    await show({ canAct: true });
    await screen.getByRole('button', { name: 'Create backup' }).click();
    expect(await screen.findByText(/Paused for the copy: gitea-db-1 for 8.4s, gitea-web-1 for 8.3s\./)).toBeTruthy();
  });

  // The busy state used to live in the card, and a tab switch unmounts it:
  // coming back offered Create again while the first one was still running.
  it('a backup still running when the card comes back keeps every action held', async () => {
    let finish;
    createBackup.mockReturnValue(new Promise(r => (finish = r)));
    await show({ canAct: true });
    await screen.getByRole('button', { name: 'Create backup' }).click();
    expect(createBackup).toHaveBeenCalledTimes(1);

    cleanup();
    await show({ canAct: true });
    const again = screen.getByRole('button', { name: /Creating/ });
    expect(again.disabled).toBe(true);
    expect(screen.getByRole('button', { name: 'Run drill' }).disabled).toBe(true);
    for (const b of screen.getAllByRole('button', { name: /^Restore / })) expect(b.disabled).toBe(true);
    await again.click();
    expect(createBackup).toHaveBeenCalledTimes(1);

    finish({ archive: '/home/you/backups/new.tar.gz', services: ['gitea'], volumes: 1, size: '1 GB' });
    await vi.waitFor(() => expect(screen.getByRole('button', { name: 'Create backup' }).disabled).toBe(false));
    // The card that is mounted now reads the list again when it ends.
    await vi.waitFor(() => expect(getBackups).toHaveBeenCalledTimes(3));
  });

  // The row restored is the row whose button was pressed, not the newest.
  it('restores the archive of the row that was chosen', async () => {
    restoreBackup.mockResolvedValue({ archive: two[0].path, services: ['gitea'], volumes: 1 });
    await show({ canAct: true });
    // two[0] is the older one, so it is the second row.
    await screen.getByRole('button', { name: `Restore ${two[0].name}` }).click();
    const dialog = within(screen.getByRole('alertdialog'));
    await fireEvent.input(dialog.getByRole('textbox'), { target: { value: two[0].name } });
    await dialog.getByRole('button', { name: 'Replace data' }).click();
    await vi.waitFor(() => expect(restoreBackup).toHaveBeenCalledWith(two[0].path));
  });

  // A dropped connection says nothing about whether the backup ran.
  it('a create with no answer says the result is unknown, not that nothing was written', async () => {
    createBackup.mockRejectedValue(new TypeError('Failed to fetch'));
    await show({ canAct: true });
    await screen.getByRole('button', { name: 'Create backup' }).click();
    const alert = await vi.waitFor(() => screen.getByRole('alert'));
    expect(alert.textContent).toContain('No answer about the backup');
    expect(alert.textContent).toContain('may still be running');
    expect(alert.textContent).not.toContain('Nothing was written');
  });

  it('a proxy that gave up is not read as homebutler refusing', async () => {
    drillBackup.mockRejectedValue(Object.assign(new Error('504 Gateway Timeout'), { status: 504, answered: false }));
    await show({ canAct: true });
    await screen.getByRole('button', { name: 'Run drill' }).click();
    const alert = await vi.waitFor(() => screen.getByRole('alert'));
    expect(alert.textContent).toContain('504 Gateway Timeout');
    expect(alert.textContent).toContain('may still be running');
    expect(alert.textContent).not.toContain('Nothing was left running');
  });

  it('a restore refused because its archive is gone reads the list again', async () => {
    restoreBackup.mockRejectedValue(answered(`archive not found: ${two[1].path}`, 500));
    await show({ canAct: true });
    await screen.getByRole('button', { name: `Restore ${two[1].name}` }).click();
    const dialog = within(screen.getByRole('alertdialog'));
    await fireEvent.input(dialog.getByRole('textbox'), { target: { value: two[1].name } });
    await dialog.getByRole('button', { name: 'Replace data' }).click();
    await vi.waitFor(() => expect(dialog.getByRole('alert').textContent).toContain('archive not found'));
    await vi.waitFor(() => expect(getBackups).toHaveBeenCalledTimes(2));
  });

  it('a drill record with a mangled time does not say NaN', async () => {
    await show({ canAct: true }, two, settings, { app: 'x', archive: 'y', passed: true, at: 'zzz' });
    const tile = screen.getByText('Last drill').parentElement;
    expect(tile.textContent).not.toContain('NaN');
  });

  // The tile judges the way doctor does: each app's own latest record. The
  // newest alone would call a run where one app failed before another passed
  // a pass.
  it("says a drill failed when any app's latest record failed", async () => {
    getLatestDrill.mockResolvedValue({
      latest: { app: 'uptime-kuma', archive: two[1].path, passed: true, at: hoursAgo(1) },
      apps: [
        { app: 'uptime-kuma', archive: two[1].path, passed: true, at: hoursAgo(1) },
        { app: 'gitea', archive: two[1].path, passed: false, at: hoursAgo(1.01) },
        { app: 'vaultwarden', archive: two[1].path, passed: true, at: hoursAgo(1.02) },
      ],
    });
    getBackups.mockResolvedValue(two);
    getConfig.mockResolvedValue(settings);
    render(BackupCard, { canAct: true });
    const tile = await vi.waitFor(() => {
      const t = screen.getByText('Last drill').parentElement;
      expect(t.textContent).toContain('3 apps');
      return t;
    });
    expect(within(tile).getByText('Failed')).toBeTruthy();
    expect(tile.textContent).toContain('1 failed: gitea');
  });
});
