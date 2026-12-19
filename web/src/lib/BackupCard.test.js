import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import BackupCard, { forgetLastDrill } from './BackupCard.svelte';
import { createBackup, drillBackup, getBackups, getConfig, getLatestDrill, restoreBackup } from './api.js';

vi.mock('./api.js', () => ({
  getBackups: vi.fn(),
  getConfig: vi.fn(),
  getLatestDrill: vi.fn(),
  createBackup: vi.fn(),
  drillBackup: vi.fn(),
  restoreBackup: vi.fn(),
}));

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
  forgetLastDrill();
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
    expect(screen.getByText(/volumes and bind mounts of every running Docker compose project/)).toBeTruthy();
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
    createBackup.mockRejectedValue(new Error('docker compose ls failed: exit status 1'));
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
});
