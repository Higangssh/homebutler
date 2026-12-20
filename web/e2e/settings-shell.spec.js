import { expect, test } from './fixtures.js';

// The Settings shell: the section list, the URL, the save dock and what it
// says when a save does not simply work. Thresholds is the section that saves
// through the dock, so it stands in for the sections the follow-ups add.

const cpu = page => page.locator('form.thresholds input[type="number"]').first();
const dock = page => page.getByRole('region', { name: 'Unsaved changes' });
const rows = page => page.getByRole('navigation', { name: 'Settings sections' });

// GET /api/config with some of it replaced, the rest as the demo answers.
async function configWith(page, change) {
  await page.route('**/api/config', async route => {
    if (route.request().method() !== 'GET') return route.fallback();
    try {
      const res = await route.fetch();
      const body = await res.json();
      change(body);
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
    } catch {
      // The page reloaded while this was in flight; the request it belonged
      // to is gone, and the next one is answered by the next call.
    }
  });
}

test('the old Config address opens Settings', async ({ page }) => {
  await page.goto('/#config');
  await expect(page.getByRole('heading', { name: 'Settings', exact: true })).toBeVisible();
  await expect(page).toHaveURL(/#settings$/);

  await page.goto('/#config/wake');
  await expect(page.getByRole('heading', { name: 'Wake targets' })).toBeVisible();
  await expect(page).toHaveURL(/#settings\/wake$/);
});

test('the open section is in the address, so reload lands on it', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('button', { name: 'Settings' }).click();
  await rows(page).getByRole('link', { name: /Wake targets/ }).click();
  await expect(page).toHaveURL(/#settings\/wake$/);

  await page.reload();
  await expect(page.getByRole('heading', { name: 'Wake targets' })).toBeVisible();
  await expect(rows(page).getByRole('link', { name: /Wake targets/ })).toHaveAttribute('aria-current', 'page');
});

// Only the sections that exist have a row. The follow-ups add theirs.
test('the list has a row for each section and says what each holds', async ({ page }) => {
  await page.goto('/#settings');
  const links = rows(page).getByRole('link');
  await expect(links).toHaveCount(11);
  await expect(rows(page).getByRole('link', { name: /Thresholds/ })).toContainText('Critical at 90% CPU, 85% memory, 90% disk');
  await expect(rows(page).getByRole('link', { name: /Servers/ })).toContainText('mac-mini, nas-box, raspberry-pi');
  await expect(rows(page).getByRole('link', { name: /Notifications/ })).toContainText('ntfy, Gotify');
  await expect(rows(page).getByRole('link', { name: /Backup/ })).toContainText('~/.homebutler/backups · keeps 14 or 20GB');
});

test('the dock appears only once something changed, and sends only that', async ({ page }) => {
  let sent = null;
  await page.route('**/api/config/alerts', async route => {
    sent = route.request().postDataJSON();
    await route.fallback();
  });

  await page.goto('/#settings/thresholds');
  await expect(dock(page)).toHaveCount(0);

  await cpu(page).fill('75');
  await expect(dock(page)).toContainText('1 change, not saved');
  await dock(page).getByRole('button', { name: 'Save' }).click();

  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(sent).toEqual({ revision: '0'.repeat(64), cpu: 75 });
  await expect(dock(page)).toHaveCount(0);
});

test('discard puts the file back', async ({ page }) => {
  await page.goto('/#settings/thresholds');
  await cpu(page).fill('75');
  await dock(page).getByRole('button', { name: 'Discard' }).click();
  await expect(cpu(page)).toHaveValue('90');
  await expect(dock(page)).toHaveCount(0);
});

test.describe('leaving with unsaved changes', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/#settings/thresholds');
    await cpu(page).fill('75');
  });

  test('another section asks first, and staying keeps the edit', async ({ page }) => {
    await rows(page).getByRole('link', { name: /Servers/ }).click();
    const sheet = page.getByRole('alertdialog', { name: 'Leave Thresholds without saving?' });
    await expect(sheet).toContainText('Your 1 change to Thresholds will be lost.');
    // Staying is the default.
    await expect(sheet.getByRole('button', { name: 'Keep editing' })).toBeFocused();

    await sheet.getByRole('button', { name: 'Keep editing' }).click();
    await expect(page).toHaveURL(/#settings\/thresholds$/);
    await expect(cpu(page)).toHaveValue('75');
  });

  test('another tab asks first, and leaving goes there', async ({ page }) => {
    await page.getByRole('button', { name: 'Report' }).click();
    const sheet = page.getByRole('alertdialog', { name: 'Leave Thresholds without saving?' });
    await sheet.getByRole('button', { name: 'Discard changes' }).click();
    await expect(page).toHaveURL(/#report$/);
  });

});

test("the browser's Back asks too", async ({ page }) => {
  await page.goto('/#settings/servers');
  await rows(page).getByRole('link', { name: /Thresholds/ }).click();
  await cpu(page).fill('75');

  await page.goBack();
  await expect(page.getByRole('alertdialog', { name: 'Leave Thresholds without saving?' })).toBeVisible();
  await page.getByRole('button', { name: 'Keep editing' }).click();
  await expect(page).toHaveURL(/#settings\/thresholds$/);
  await expect(cpu(page)).toHaveValue('75');

  await page.goBack();
  await page.getByRole('button', { name: 'Discard changes' }).click();
  await expect(page.getByRole('heading', { name: 'Servers' })).toBeVisible();
});

// The per-item cards do not count their edits, so the question does not.
test('a card section asks without a count', async ({ page }) => {
  await page.goto('/#settings/wake');
  await page.locator('input[name="gaming-pc.mac"]').fill('AA:BB:CC:DD:EE:00');
  await rows(page).getByRole('link', { name: /Servers/ }).click();
  await expect(page.getByRole('alertdialog')).toContainText('What you changed in Wake targets and did not save will be lost.');
});

// The request went out and nothing came back. It may have been saved, so
// the dock does not say it was not.
test('a save that got no answer keeps the edits and does not claim either way', async ({ page }) => {
  await page.route('**/api/config/alerts', route => route.abort('connectionreset'));
  await page.goto('/#settings/thresholds');
  await cpu(page).fill('75');
  await dock(page).getByRole('button', { name: 'Save' }).click();

  await expect(dock(page)).toContainText('No answer came back');
  await expect(dock(page)).toContainText('It may or may not have been saved.');
  await expect(dock(page)).toContainText('Your 1 change is still here');
  await expect(cpu(page)).toHaveValue('75');
  await expect(dock(page).getByRole('button', { name: 'Try again' })).toBeVisible();
});

test('a refusal that names a field is said beside it', async ({ page }) => {
  await page.route('**/api/config/alerts', route =>
    route.fulfill({ status: 400, contentType: 'application/json', body: JSON.stringify({ error: 'alerts.cpu: must be at most 100' }) })
  );
  await page.goto('/#settings/thresholds');
  await cpu(page).fill('75');
  await dock(page).getByRole('button', { name: 'Save' }).click();

  await expect(page.getByRole('alert').filter({ hasText: 'alerts.cpu: must be at most 100' })).toBeVisible();
  await expect(dock(page)).toContainText("Can't save yet");
});

// 409: the file moved on. Reloading keeps what was typed, and a field that
// also changed on disk is flagged before it is saved over.
test('reload and keep my changes', async ({ page }) => {
  await page.route('**/api/config/alerts', route =>
    route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: 'stale' }) })
  );
  await page.goto('/#settings/thresholds');
  await cpu(page).fill('75');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(dock(page)).toContainText('The file was changed on disk, or serve restarted. Nothing was saved.');

  await configWith(page, body => {
    body.alerts.cpu = 80;
    body.alerts.memory = 70;
  });
  await dock(page).getByRole('button', { name: 'Reload and keep my changes' }).click();

  await expect(cpu(page)).toHaveValue('75');
  await expect(page.locator('form.thresholds input[type="number"]').nth(1)).toHaveValue('70');
  await expect(page.getByText('Also changed on disk, to 80%. Yours (75%) is kept; check it before saving.')).toBeVisible();
  await expect(dock(page)).toContainText('1 change, not saved');
});

// The plain confirm tier: the server's reasons as a list, one press to send
// the same change again with confirm: true, and cancelling keeps it staged.
test('a save the server wants confirmed asks with its reasons', async ({ page }) => {
  const bodies = [];
  await page.route('**/api/config/alerts', async route => {
    const body = route.request().postDataJSON();
    bodies.push(body);
    if (body.confirm === true) {
      // Thresholds never need confirming, so the demo's real route does not
      // take the key; it is sent on without it for the real answer.
      const { confirm: _, ...rest } = body;
      return route.continue({ postData: JSON.stringify(rest) });
    }
    await route.fulfill({
      status: 400,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'it does one thing; and another. Send confirm=true to say that is what you meant' }),
    });
  });

  await page.goto('/#settings/thresholds');
  await cpu(page).fill('75');
  await dock(page).getByRole('button', { name: 'Save' }).click();

  const sheet = page.getByRole('alertdialog');
  await expect(sheet.getByRole('listitem')).toHaveText(['it does one thing', 'and another']);
  await expect(sheet.getByRole('button', { name: "Don't save" })).toBeFocused();

  await sheet.getByRole('button', { name: "Don't save" }).click();
  await expect(dock(page)).toContainText('1 change, not saved');

  await dock(page).getByRole('button', { name: 'Save' }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Save it' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(bodies.at(-1)).toMatchObject({ cpu: 75, confirm: true });
});

test.describe('not running yet', () => {
  // No watch service in the demo, and no answer from the server: the state is
  // this browser's, and "I restarted it" clears it.
  test('without the server knowing, this browser remembers until told', async ({ page }) => {
    await page.goto('/#settings/thresholds');
    await cpu(page).fill('75');
    await dock(page).getByRole('button', { name: 'Save' }).click();

    await expect(page.getByText('Not running yet', { exact: true })).toBeVisible();
    await expect(rows(page).getByRole('link', { name: /Thresholds/ })).toContainText('Saved · not running yet');
    await expect(page.getByText('No watch service is installed here.')).toBeVisible();

    // A reload keeps it: the file has the change and watch still does not.
    await page.reload();
    await expect(rows(page).getByRole('link', { name: /Thresholds/ })).toContainText('Saved · not running yet');

    await page.getByRole('button', { name: 'I restarted it' }).click();
    await expect(page.getByText('Saved · not running yet')).toHaveCount(0);
  });

  test('under systemd the server says, and the button is not offered', async ({ page }) => {
    let pending = true;
    await systemdWatch(page);
    await configWith(page, body => {
      body.restart_pending = pending;
    });

    await page.goto('/#settings/thresholds');
    await cpu(page).fill('75');
    await dock(page).getByRole('button', { name: 'Save' }).click();

    await expect(page.getByText('systemctl --user restart dev.homebutler.watch.service')).toBeVisible();
    await expect(page.getByText('This goes away by itself once watch has restarted.')).toBeVisible();
    await expect(page.getByRole('button', { name: 'I restarted it' })).toHaveCount(0);

    pending = false;
    await page.reload();
    await expect(page.getByText('Saved · not running yet')).toHaveCount(0);
  });

  // A file edited by hand after watch started: nothing was saved from this
  // browser, and the settings watch reads at start are still not running.
  test('a hand edit the server reports shows on the sections watch reads', async ({ page }) => {
    await systemdWatch(page);
    await configWith(page, body => {
      body.restart_pending = true;
    });
    await page.goto('/#settings/thresholds');
    await expect(rows(page).getByRole('link', { name: /Thresholds/ })).toContainText('Not running yet');
    await expect(rows(page).getByRole('link', { name: /Wake targets/ })).not.toContainText('Not running yet');
    await expect(page.getByText('systemctl --user restart dev.homebutler.watch.service')).toBeVisible();
  });
});

async function systemdWatch(page) {
  await page.route('**/api/watch', route =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        targets: [],
        retention: { kept: 0, max: 50 },
        service: { installed: true, unit: '/home/pi/.config/systemd/user/dev.homebutler.watch.service' },
      }),
    })
  );
}

test('read-only shows values as text and says how to edit', async ({ page }) => {
  await configWith(page, body => {
    body.editable = false;
    delete body.revision;
  });
  await page.goto('/#settings/thresholds');

  await expect(page.getByText(/Read-only: to edit settings here/)).toBeVisible();
  await expect(page.locator('.thresholds input')).toHaveCount(0);
  await expect(page.locator('form.thresholds')).toHaveCount(0);
  await expect(page.locator('.thresholds').getByText('90%').first()).toBeVisible();
  await expect(dock(page)).toHaveCount(0);
});

test('show config keys puts the key under each label and is remembered', async ({ page }) => {
  await page.goto('/#settings/thresholds');
  await expect(page.getByText('alerts.cpu', { exact: true })).toHaveCount(0);

  await page.getByRole('switch', { name: /Show config keys/ }).click();
  await expect(page.getByText('alerts.cpu', { exact: true })).toBeVisible();

  await page.reload();
  await expect(page.getByText('alerts.cpu', { exact: true })).toBeVisible();
});

test('a chat problem is at the top of the list and links to the fix', async ({ page }) => {
  await configWith(page, body => {
    body.chat.problems = [
      {
        severity: 'error',
        field: 'notify.telegram.bot_token',
        message: 'Chat is enabled but there is no notify.telegram.bot_token for it to answer through.',
        hint: 'The chat uses the bot notify.telegram already sends alerts with.',
      },
    ];
  });
  await page.goto('/#settings/thresholds');

  // One line while another section is open.
  await expect(page.getByText("Chat won't start")).toBeVisible();
  await page.getByRole('link', { name: 'Fix' }).click();
  await expect(page).toHaveURL(/#settings\/chat$/);
  // Hidden while its own section is open.
  await expect(page.getByText("Chat won't start")).toHaveCount(0);
});

// The Settings tab on a wide screen opens the first section, which is the
// one being edited: nothing is being left. And the edits keep the guard
// armed afterwards.
test('the Settings tab while its first section has edits is not leaving it', async ({ page }) => {
  await page.goto('/#settings/watch');
  const restarts = page.locator('form.watch-settings input[type="number"]').first();
  await restarts.fill('4');
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  await expect(restarts).toHaveValue('4');

  await page.getByRole('button', { name: 'Dashboard', exact: true }).click();
  await expect(page.getByRole('alertdialog', { name: 'Leave Watch without saving?' })).toBeVisible();
});

test('leaving a section keeps the guard armed until it is gone', async ({ page }) => {
  await page.goto('/#settings/servers');
  await rows(page).getByRole('link', { name: /Thresholds/ }).click();
  await cpu(page).fill('75');
  await rows(page).getByRole('link', { name: /Servers/ }).click();
  await page.getByRole('button', { name: 'Discard changes' }).click();
  await expect(page.getByRole('heading', { name: 'Servers' })).toBeVisible();
  // Nothing unsaved now, so nothing to ask.
  await page.getByRole('button', { name: 'Dashboard', exact: true }).click();
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  await expect(page).toHaveURL(/#dashboard$/);
});

// Narrowing the window at #settings used to swap the open first section for
// the list, and drop what was typed in it.
test('narrowing the window keeps the open section and its edits', async ({ page }) => {
  await page.goto('/#settings');
  const restarts = page.locator('form.watch-settings input[type="number"]').first();
  await restarts.fill('4');
  await page.setViewportSize({ width: 800, height: 900 });
  await expect(page).toHaveURL(/#settings\/watch$/);
  await expect(restarts).toHaveValue('4');
});

test('a section that does not exist is corrected to the list', async ({ page }) => {
  await page.goto('/#settings/nowhere');
  await expect(page).toHaveURL(/#settings$/);
});

// Saving one channel reloads the list. What was typed in another stays.
test('saving one channel keeps what is typed in another', async ({ page }) => {
  const channel = name => page.locator('.channel').filter({ has: page.locator('.channel-name', { hasText: new RegExp(`^${name}$`) }) });
  await page.goto('/#settings/notifications');
  await channel('discord').locator('input').first().fill('https://discord.com/api/webhooks/1/abc');
  await channel('ntfy').locator('input[name="ntfy.url"]').fill('https://ntfy.example.com');
  await channel('ntfy').getByRole('button', { name: 'Save' }).click();
  await expect(channel('ntfy').getByText(/^Saved/)).toBeVisible();
  await expect(channel('discord').locator('input').first()).toHaveValue('https://discord.com/api/webhooks/1/abc');
});

// The token stopped working mid-save. The page asks for it again, and the
// section is still there, as typed, once it is given.
test('a token that stops working does not throw the edits away', async ({ page }) => {
  await page.goto('/#settings/thresholds');
  await cpu(page).fill('75');
  await page.route('**/api/config/alerts', route =>
    route.fulfill({ status: 401, contentType: 'application/json', body: '{"error":"unauthorized"}' })
  );
  await dock(page).getByRole('button', { name: 'Save' }).click();
  const token = page.locator('input[type="password"]');
  await expect(token).toBeVisible();
  await page.unroute('**/api/config/alerts');
  await token.fill('e2e-token');
  await page.keyboard.press('Enter');
  await expect(cpu(page)).toHaveValue('75');
  await expect(dock(page)).toContainText('1 change, not saved');
  // Back where they were: on the Save they pressed.
  await expect(dock(page).getByRole('button', { name: 'Save' })).toBeFocused();
});

// The file is there and does not load (a typo mid-edit). There is nothing to
// save against, so the screen says why and shows the values read-only
// instead of offering a save that cannot be made.
test("a config file that doesn't load is shown read-only with the reason", async ({ page }) => {
  await configWith(page, body => {
    delete body.revision;
    body.load_error = 'line 2: a value is not the kind its key takes\nline 3: a value is not the kind its key takes';
  });
  await page.goto('/#settings/thresholds');
  await expect(page.getByRole('alert').filter({ hasText: "config.yaml doesn't load as it stands" })).toContainText(
    'line 2: a value is not the kind its key takes'
  );
  // Each line of the reason on its own line.
  const reason = page.locator('.load-error');
  expect(await reason.evaluate(el => getComputedStyle(el).whiteSpace)).toBe('pre-line');
  await expect(page.locator('.thresholds input')).toHaveCount(0);
  await expect(page.getByText(/Read-only: to edit settings here/)).toHaveCount(0);
});

test('the page behind a question cannot be reached', async ({ page }) => {
  await page.goto('/#settings/thresholds');
  await cpu(page).fill('75');
  await rows(page).getByRole('link', { name: /Servers/ }).click();
  await expect(page.getByRole('alertdialog')).toBeVisible();
  expect(await page.evaluate(() => document.querySelector('header').closest('[inert]') !== null)).toBe(true);
  await page.getByRole('button', { name: 'Keep editing' }).click();
  expect(await page.evaluate(() => document.querySelector('[inert]'))).toBeNull();
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('the back link puts focus on the row that was open', async ({ page }) => {
    await page.goto('/#settings');
    await rows(page).getByRole('link', { name: /Servers/ }).click();
    await page.getByRole('link', { name: 'Settings' }).click();
    await expect(rows(page).getByRole('link', { name: /Servers/ })).toBeFocused();
  });

  // Back to the list while a section has edits, and leaving anyway, lands
  // on the list without an extra entry for the section in between.
  test("leaving by the browser's Back adds no history entry", async ({ page }) => {
    await page.goto('/#dashboard');
    await page.getByRole('button', { name: 'Settings', exact: true }).click();
    await rows(page).getByRole('link', { name: /Thresholds/ }).click();
    await cpu(page).fill('75');
    const before = await page.evaluate(() => history.length);
    await page.goBack();
    await page.getByRole('button', { name: 'Discard changes' }).click();
    await expect(page).toHaveURL(/#settings$/);
    expect(await page.evaluate(() => history.length)).toBe(before);
    await page.goBack();
    await expect(page).toHaveURL(/#dashboard$/);
  });

  test('the list first, a section pushed over it, and back', async ({ page }) => {
    await page.goto('/#settings');
    await expect(rows(page)).toBeVisible();

    await rows(page).getByRole('link', { name: /Servers/ }).click();
    await expect(page.getByRole('heading', { name: 'Servers' })).toBeVisible();
    await expect(rows(page)).toHaveCount(0);

    await page.getByRole('link', { name: 'Settings' }).click();
    await expect(rows(page)).toBeVisible();
    await expect(page).toHaveURL(/#settings$/);
  });

  test('nothing scrolls sideways and every tab is on screen', async ({ page }) => {
    await page.goto('/#settings/thresholds');
    await cpu(page).fill('75');
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    for (const name of ['Dashboard', 'Settings']) {
      const box = await page.getByRole('button', { name }).boundingBox();
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(390);
    }
  });
});
