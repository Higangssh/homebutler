import { expect, test } from './fixtures.js';

const row = (page, name) =>
  page.locator('.container-row').filter({ has: page.locator('.name', { hasText: new RegExp(`^${name}$`) }) });

// A running container's actions sit behind the row's "⋯" button. The buttons
// inside keep the names they had on the row, so what follows the click that
// opens it reads as it always did.
const actions = async (page, name) => {
  await row(page, name).getByRole('button', { name: `Actions for ${name}` }).click();
  return row(page, name);
};

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.locator('.card').filter({ hasText: 'Docker Containers' }).waitFor();
});

// The first tier: the container comes back, so asking again would be asking
// about something that undoes itself.
test('restart runs on the click that asks for it', async ({ page }) => {
  const sent = page.waitForRequest(
    r => r.url().includes('/api/docker/nginx/restart') && r.method() === 'POST',
  );
  await (await actions(page, 'nginx')).getByRole('button', { name: 'Restart' }).click();
  await sent;

  // No dialog appeared on the way.
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
});

// The second tier. What matters is not that something was asked, but that it
// said what would be lost — "are you sure?" is the dialog people learn to
// click through, and the tier that types a name back depends on them not
// having learned that here.
test('stop says what will be down before it does it', async ({ page }) => {
  await (await actions(page, 'nginx')).getByRole('button', { name: 'Stop' }).click();

  const dialog = page.getByRole('alertdialog', { name: 'Stop nginx' });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText('will stop and stay stopped');
  await expect(dialog).toContainText('no way to start it again');

  const sent = page.waitForRequest(
    r => r.url().includes('/api/docker/nginx/stop') && r.method() === 'POST',
  );
  await dialog.getByRole('button', { name: 'Stop it' }).click();
  const request = await sent;

  // The confirmation the server requires is the one the dialog collected.
  expect(request.postDataJSON()).toEqual({ confirm: true });
});

test('backing out of the confirmation sends nothing', async ({ page }) => {
  let called = false;
  await page.route('**/api/docker/*/stop', async route => {
    called = true;
    await route.fulfill({ status: 200, contentType: 'application/json', body: '{}' });
  });

  await (await actions(page, 'redis')).getByRole('button', { name: 'Stop' }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Keep it running' }).click();

  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  expect(called).toBe(false);
});

// A container that is already down has nothing to restart or stop, and a
// button that fails on click is worse than no button.
test('a stopped container offers neither action', async ({ page }) => {
  const backup = row(page, 'backup');
  await expect(backup).toBeVisible();
  await expect(backup.getByRole('button')).toHaveCount(0);
});

// The menu is a button somebody reaches with Tab, and everything in it is
// reachable without a pointer: Enter opens it on the first action, the arrow
// keys move, Escape closes it and puts focus back where it was.
test('the actions menu works from the keyboard', async ({ page }) => {
  const trigger = row(page, 'nginx').getByRole('button', { name: 'Actions for nginx' });
  await trigger.focus();
  await page.keyboard.press('Enter');

  await expect(trigger).toHaveAttribute('aria-expanded', 'true');
  await expect(page.getByRole('button', { name: 'Restart nginx' })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('button', { name: 'Stop nginx' })).toBeFocused();

  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Stop nginx' })).toHaveCount(0);
  await expect(trigger).toBeFocused();

  // Escape in the confirmation backs out of it the same way.
  await page.keyboard.press('Enter');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('alertdialog', { name: 'Stop nginx' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
});
