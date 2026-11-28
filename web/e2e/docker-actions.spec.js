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
  await page.route('**/api/docker/*/stop*', async route => {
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

// WebKit does not focus a button it clicks, so pressing an item blurred the
// menu to nothing first; the menu took that for focus leaving and closed,
// and the click never arrived. Every item, by pointer, in every engine.
test('a pointer press on a menu item runs it', async ({ page }) => {
  const sent = page.waitForRequest(r => r.url().includes('/api/docker/postgres/restart') && r.method() === 'POST');
  await (await actions(page, 'postgres')).getByRole('button', { name: 'Restart postgres' }).click();
  await sent;

  await (await actions(page, 'postgres')).getByRole('button', { name: 'Stop postgres' }).click();
  await expect(page.getByRole('alertdialog', { name: 'Stop postgres' })).toBeVisible();
});

// Tab past the last item closes the menu, even though nothing in it was
// clicked.
test('tabbing out of the menu closes it', async ({ page }) => {
  await actions(page, 'nginx');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await expect(page.getByRole('button', { name: 'Stop nginx' })).toHaveCount(0);
});

// A refused stop used to be written into the card behind the dialog, under
// the scrim, while the dialog sat there unchanged.
test('a stop the server refuses is said in the dialog', async ({ page }) => {
  await page.route('**/api/docker/nginx/stop*', route =>
    route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"permission denied"}' }),
  );
  await (await actions(page, 'nginx')).getByRole('button', { name: 'Stop' }).click();
  const dialog = page.getByRole('alertdialog', { name: 'Stop nginx' });
  await dialog.getByRole('button', { name: 'Stop it' }).click();

  await expect(dialog.getByRole('alert')).toContainText('permission denied');
  // And it can still be answered: the buttons work, focus is in the dialog.
  await expect(dialog.getByRole('button', { name: 'Keep it running' })).toBeEnabled();
  await expect(dialog.locator(':focus')).toHaveCount(1);
});

// The list refreshes every five seconds. Unkeyed, a container added above an
// open menu took the menu over: "Restart nginx" became "Restart brand-new",
// and a click restarted the wrong one.
test('an open menu stays with its container when the list changes under it', async ({ page }) => {
  const nginx = { id: 'a1', name: 'nginx', image: 'nginx', status: 'Up 4 days', state: 'running' };
  const added = { id: 'z9', name: 'brand-new', image: 'busybox', status: 'Up 1 second', state: 'running' };
  let list = [nginx];
  await page.route(/\/api\/docker(\?.*)?$/, route =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify({ available: true, containers: list }) }),
  );
  await page.reload();
  await actions(page, 'nginx');
  await expect(page.getByRole('button', { name: 'Restart nginx' })).toBeVisible();

  list = [added, nginx];
  await expect(row(page, 'brand-new')).toBeVisible({ timeout: 10_000 });

  await expect(page.getByRole('button', { name: 'Restart brand-new' })).toHaveCount(0);
  const sent = page.waitForRequest(r => r.method() === 'POST' && r.url().includes('/api/docker/'));
  await page.getByRole('button', { name: 'Restart nginx' }).click();
  expect((await sent).url()).toContain('/api/docker/nginx/restart');
});

// The "Restarting…" label used to be inside the menu that had just closed,
// and the ⋯ button was disabled under the keyboard's focus, which dropped it.
test('a restart says so on its row and keeps focus on the row', async ({ page }) => {
  let release;
  const held = new Promise(r => (release = r));
  await page.route('**/api/docker/nginx/restart*', async route => {
    await held;
    await route.fulfill({ status: 200, contentType: 'application/json', body: '{}' });
  });
  const trigger = row(page, 'nginx').getByRole('button', { name: 'Actions for nginx' });
  await trigger.focus();
  await page.keyboard.press('Enter');
  await page.keyboard.press('Enter');

  await expect(row(page, 'nginx').getByRole('status')).toHaveText('Restarting…');
  await expect(trigger).toBeFocused();
  release();
  await expect(row(page, 'nginx').getByRole('status')).toHaveCount(0);
  await expect(trigger).toBeFocused();
});

// After a confirmed stop the container has no ⋯ any more, and focus went with
// it to the top of the page.
test('focus lands on the card after a confirmed stop', async ({ page }) => {
  let stopped = false;
  await page.route(/\/api\/docker(\?.*)?$/, async route => {
    const res = await route.fetch();
    const body = await res.json();
    if (stopped) body.containers = body.containers.map(c => (c.name === 'nginx' ? { ...c, state: 'exited', status: 'Exited' } : c));
    await route.fulfill({ response: res, json: body });
  });
  await page.route('**/api/docker/nginx/stop*', async route => {
    stopped = true;
    await route.fulfill({ status: 200, contentType: 'application/json', body: '{}' });
  });
  const trigger = row(page, 'nginx').getByRole('button', { name: 'Actions for nginx' });
  await trigger.focus();
  await page.keyboard.press('Enter');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await page.getByRole('alertdialog').getByRole('button', { name: 'Stop it' }).click();

  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  await expect(row(page, 'nginx').getByRole('button')).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Docker containers' })).toBeFocused();
});

// On a phone the page scrolled under the open sheet.
test('the page behind an open dialog does not scroll', async ({ page }) => {
  await (await actions(page, 'nginx')).getByRole('button', { name: 'Stop' }).click();
  await expect(page.getByRole('alertdialog')).toBeVisible();
  expect(await page.evaluate(() => getComputedStyle(document.body).overflow)).toBe('hidden');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  expect(await page.evaluate(() => getComputedStyle(document.body).overflow)).not.toBe('hidden');
});

// aria-controls named an element that did not exist while the menu was shut.
test('the menu button only points at a menu that is there', async ({ page }) => {
  const trigger = row(page, 'nginx').getByRole('button', { name: 'Actions for nginx' });
  await expect(trigger).not.toHaveAttribute('aria-controls', /.+/);
  await trigger.click();
  const id = await trigger.getAttribute('aria-controls');
  await expect(page.locator(`#${id}`)).toBeVisible();
});
