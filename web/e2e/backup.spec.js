import { expect, test } from './fixtures.js';

// The demo keeps its backup folder in memory for the life of the server, and
// the suite runs in parallel across three browsers, so nothing here counts
// archives: another test may have just added one.

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.getByRole('button', { name: 'Backup', exact: true }).click();
  await page.getByRole('heading', { name: 'Backup', exact: true }).waitFor();
  await expect(page.locator('table.archives tbody tr').first()).toBeVisible();
});

test('a backup that is created is in the list that follows', async ({ page }) => {
  const created = page.waitForResponse(r => r.url().endsWith('/api/backup') && r.request().method() === 'POST');
  await page.getByRole('button', { name: 'Create backup' }).click();
  const answer = await (await created).json();
  const name = answer.archive.split('/').pop();

  await expect(page.getByRole('status').filter({ hasText: `Created ${name}` })).toBeVisible();
  const row = page.locator('table.archives tbody tr').filter({ hasText: name });
  await expect(row).toBeVisible();
  await expect(row.getByText('New')).toBeVisible();
});

// The third tier: the archive's name, typed back. The button stays dead until
// it matches, and what is sent is that row's path, never something typed.
test('restoring needs the archive name typed back', async ({ page }) => {
  const first = page.locator('table.archives tbody tr').first();
  const name = await first.locator('.fname').getAttribute('title');
  await first.getByRole('button', { name: `Restore ${name}` }).click();

  const dialog = page.getByRole('alertdialog', { name: `Restore ${name}` });
  await expect(dialog).toContainText('replace the data the apps are running on now');
  const confirm = dialog.getByRole('button', { name: 'Replace data' });
  await expect(confirm).toBeDisabled();

  await dialog.getByRole('textbox').fill(name.slice(0, -1));
  await expect(confirm).toBeDisabled();
  await dialog.getByRole('textbox').fill(name);
  await expect(confirm).toBeEnabled();

  const sent = page.waitForRequest(r => r.url().endsWith('/api/backup/restore') && r.method() === 'POST');
  await confirm.click();
  const body = (await sent).postDataJSON();
  expect(body.archive.endsWith(`/${name}`)).toBe(true);
  expect(body.confirm_name).toBe(body.archive);

  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  const done = page.getByRole('status').filter({ hasText: 'Restored 7 volumes' });
  await expect(done).toBeVisible();
  await expect(done).toContainText(name);
});

test('backing out of a restore sends nothing', async ({ page }) => {
  let called = false;
  await page.route('**/api/backup/restore', async route => {
    called = true;
    await route.fulfill({ status: 200, json: {} });
  });
  await page.locator('table.archives tbody tr').first().getByRole('button', { name: /^Restore / }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Keep current data' }).click();
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  expect(called).toBe(false);
});

test('a drill says whether it passed and what it checked', async ({ page }) => {
  await page.getByRole('button', { name: 'Run drill' }).click();
  const result = page.getByRole('region', { name: 'Drill result' });
  await expect(result).toBeVisible();
  await expect(result.getByText('Passed')).toBeVisible();
  await expect(result).toContainText('3 of 3 apps came back');
  await expect(result).toContainText('vaultwarden');
  await expect(result).toContainText('booted in 4s · answered 200');

  // The tile says the same, in fewer words.
  const tile = page.locator('.stat').filter({ hasText: 'Last drill' });
  await expect(tile).toContainText('just now');
  await expect(tile.getByText('Passed')).toBeVisible();
});

test('a drill that cannot run says why and what to do', async ({ page }) => {
  await page.route('**/api/backup/drill', route =>
    route.fulfill({ status: 500, json: { error: 'failed to create drill network: docker is not running' } }),
  );
  await page.getByRole('button', { name: 'Run drill' }).click();
  const alert = page.getByRole('alert');
  await expect(alert).toContainText('docker is not running');
  await expect(alert).toContainText('run it again');
});

const sideways = page => page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);

// Checked after every action and not only on the idle list: the notice a
// create leaves once made the page 156px wider than a phone.
test('the tab fits a phone after every action, not only at rest', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('table.archives tbody tr').first().locator('.phone-meta')).toBeVisible();
  expect(await sideways(page)).toBeLessThanOrEqual(0);

  await page.getByRole('button', { name: 'Create backup' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Created' })).toBeVisible();
  expect(await sideways(page)).toBeLessThanOrEqual(0);

  await page.getByRole('button', { name: 'Run drill' }).click();
  await expect(page.getByRole('region', { name: 'Drill result' })).toBeVisible();
  expect(await sideways(page)).toBeLessThanOrEqual(0);

  const first = page.locator('table.archives tbody tr').first();
  const name = await first.locator('.fname').getAttribute('title');
  await first.getByRole('button', { name: `Restore ${name}` }).click();
  const dialog = page.getByRole('alertdialog');
  await dialog.getByRole('textbox').fill(name);
  await dialog.getByRole('button', { name: 'Replace data' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Restored' })).toBeVisible();
  expect(await sideways(page)).toBeLessThanOrEqual(0);

  await page.route('**/api/backup', route =>
    route.request().method() === 'POST'
      ? route.fulfill({ status: 500, json: { error: 'docker compose ls failed: exit status 1 '.repeat(4) } })
      : route.continue(),
  );
  await page.getByRole('button', { name: 'Create backup' }).click();
  await expect(page.getByRole('alert')).toBeVisible();
  expect(await sideways(page)).toBeLessThanOrEqual(0);
});

// The busy state used to be the card's, and a tab switch unmounts the card.
test('a backup still running after a tab switch keeps the actions held', async ({ page }) => {
  let posts = 0;
  let release;
  const held = new Promise(r => (release = r));
  await page.route('**/api/backup', async route => {
    if (route.request().method() !== 'POST') return route.continue();
    posts += 1;
    await held;
    await route.continue();
  });

  await page.getByRole('button', { name: 'Create backup' }).click();
  await expect(page.getByRole('button', { name: 'Creating…' })).toBeDisabled();
  await page.getByRole('button', { name: 'Apps', exact: true }).click();
  await page.getByRole('heading', { name: 'Apps' }).waitFor();
  await page.getByRole('button', { name: 'Backup', exact: true }).click();

  await expect(page.getByRole('button', { name: 'Creating…' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Run drill' })).toBeDisabled();
  await expect(page.locator('table.archives tbody tr').first().getByRole('button', { name: /^Restore / })).toBeDisabled();
  expect(posts).toBe(1);

  release();
  await expect(page.getByRole('button', { name: 'Create backup' })).toBeEnabled();
  await expect(page.getByRole('status').filter({ hasText: 'Created' })).toBeVisible();
  expect(posts).toBe(1);
});

// What an archive does not hold, and one that is not whole, are both said on
// the page: neither is in the demo, so the answers are written here.
test('what a backup left out and an archive that was cut short are said', async ({ page }) => {
  const at = (h) => new Date(Date.now() - h * 3600e3).toISOString();
  const entry = (name, h, more) => ({ name, path: `/b/${name}`, size: '1.0 GB', created_at: at(h), ...more });
  await page.route('**/api/backup', route => route.fulfill({
    json: route.request().method() === 'POST'
      ? { archive: '/b/new.tar.gz', services: ['portainer'], volumes: 1, size: '1.0 GB', left_out: [
          { project: 'p', service: 'portainer', type: 'bind', target: '/var/run/docker.sock', reason: 'a socket holds no data' }] }
      : [entry('cut.tar.gz', 1, { incomplete: true }), entry('whole.tar.gz', 72)],
  }));
  await page.getByRole('button', { name: 'Create backup' }).click();

  await expect(page.getByRole('status').filter({ hasText: 'Created new.tar.gz' })).toContainText('/var/run/docker.sock — a socket holds no data');
  const rows = page.locator('table.archives tbody tr');
  await expect(rows.filter({ hasText: 'cut.tar.gz' }).getByText('Incomplete')).toBeVisible();
  await expect(rows.filter({ hasText: 'whole.tar.gz' }).getByText('Incomplete')).toHaveCount(0);
  await expect(page.locator('.stat').filter({ hasText: 'Last archive' }).locator('.stat-value')).toHaveText(/3 ?d/);
});
