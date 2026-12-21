import { expect, test } from './fixtures.js';

// Settings → Watch, and the two keys Thresholds gained (ignore, sustain).
// serve --demo validates for real and writes nothing; its revision is 64
// zeros.

const REVISION = '0'.repeat(64);
const dock = page => page.getByRole('region', { name: 'Unsaved changes' });
const rows = page => page.getByRole('navigation', { name: 'Settings sections' });
const form = page => page.locator('form.watch-settings');

async function configWith(page, change) {
  await page.route('**/api/config', async route => {
    if (route.request().method() !== 'GET') return route.fallback();
    try {
      const res = await route.fetch();
      const body = await res.json();
      change(body);
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
    } catch {
      // The page moved on while this was in flight.
    }
  });
}

test('the row says what watch sends, in the words the section uses', async ({ page }) => {
  await page.goto('/#settings/watch');
  await expect(rows(page).getByRole('link', { name: /Watch/ })).toContainText('Every restart, loops included · no repeat within 5 min');
  await expect(page.getByRole('radio', { name: /Every restart, loops included/ })).toBeChecked();
});

test('each choice is named by its label, with the line under it as its description', async ({ page }) => {
  await page.goto('/#settings/watch');
  const all = page.getByRole('radio', { name: 'Every restart, loops included', exact: true });
  await expect(all).toHaveAccessibleName('Every restart, loops included');
  await expect(all).toHaveAccessibleDescription(
    'A single restart is sent, and each restart in a loop is sent as a "keeps restarting" message.',
  );
  // The default says so after the name, not inside it.
  const loops = page.getByRole('radio', { name: 'Only restart loops', exact: true });
  await expect(loops).toHaveAccessibleName('Only restart loops');
  await expect(loops).toHaveAccessibleDescription(/^Default Each restart in a loop/);
});

test('a save sends only what changed, nested the way the API takes it', async ({ page }) => {
  let sent = null;
  await page.route('**/api/config/watch', async route => {
    sent = route.request().postDataJSON();
    await route.fallback();
  });
  await page.goto('/#settings/watch');
  await expect(dock(page)).toHaveCount(0);

  await page.getByRole('radio', { name: /Only restart loops/ }).check();
  await page.getByRole('switch', { name: /Keep everything/ }).click();
  await expect(page.getByLabel('Keep the last')).toHaveCount(0);
  await expect(dock(page)).toContainText('2 changes, not saved');
  await dock(page).getByRole('button', { name: 'Save' }).click();

  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(sent).toEqual({ revision: REVISION, notify: { notify_on: 'flapping' }, retention: { max_incidents: -1 } });
  // restart_needed is ["watch"]: the section and its row say it is not
  // running yet.
  await expect(page.getByRole('status').filter({ hasText: 'Watch picks this up when it next starts.' })).toBeVisible();
  await expect(rows(page).getByRole('link', { name: /Watch/ })).toContainText('Saved · not running yet');
});

test('a flapping window is sent as a Go duration', async ({ page }) => {
  let sent = null;
  await page.route('**/api/config/watch', async route => {
    sent = route.request().postDataJSON();
    await route.fallback();
  });
  await page.goto('/#settings/watch');
  const longWindow = page.getByRole('group', { name: 'Long window' });
  await longWindow.getByRole('button', { name: 'More' }).click();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  // 2 days, which Go has no unit for.
  expect(sent).toEqual({ revision: REVISION, flapping: { long_window: '48h' } });
});

test('what changed in the file is said under the save', async ({ page }) => {
  await page.route('**/api/config/watch', route =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        saved: true,
        revision: REVISION,
        restart_needed: ['watch'],
        notices: ['Replaced watch.notify.on_incident with a watch.notify block that sets notify_on, which is what they meant.'],
      }),
    })
  );
  await page.goto('/#settings/watch');
  await page.getByRole('radio', { name: /Nothing/ }).check();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('What changed in the file')).toBeVisible();
  await expect(page.getByText(/Replaced watch\.notify\.on_incident/)).toBeVisible();
});

test('a refused value is said beside its field', async ({ page }) => {
  await page.route('**/api/config/watch', route =>
    route.fulfill({
      status: 400,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'watch.flapping.short_threshold: 0 is not a number of restarts; use 1 or more' }),
    })
  );
  await page.goto('/#settings/watch');
  await form(page).locator('input[type="number"]').first().fill('4');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('alert').filter({ hasText: 'is not a number of restarts' })).toBeVisible();
  await expect(dock(page)).toContainText("Can't save yet");
});

test('a file changed on disk keeps the edits over the new one', async ({ page }) => {
  await page.route('**/api/config/watch', route =>
    route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: 'stale' }) })
  );
  await page.goto('/#settings/watch');
  await page.getByRole('radio', { name: /Single restarts, not loops/ }).check();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(dock(page)).toContainText('The config changed since you opened this');

  await configWith(page, body => {
    body.watch.notify.notify_on = 'off';
  });
  await dock(page).getByRole('button', { name: 'Reload and keep my changes' }).click();
  await expect(page.getByRole('radio', { name: /Single restarts, not loops/ })).toBeChecked();
  await expect(page.getByText('Also changed on disk, to Nothing.')).toBeVisible();
  await expect(dock(page)).toContainText('1 change, not saved');
});

// Both windows are checked on their own, so this is not refused; it is
// almost always the two the wrong way round, and the form says so.
test('a short window longer than the long one is pointed out', async ({ page }) => {
  await page.goto('/#settings/watch');
  await expect(page.getByRole('note')).toHaveCount(0);
  const shortWindow = page.getByRole('group', { name: 'Short window' });
  await shortWindow.getByRole('radio', { name: 'days' }).click();
  await shortWindow.getByRole('button', { name: 'More' }).click();
  await expect(page.getByRole('note')).toContainText('The first window is longer than the second');
});

test('without a token, the values are text', async ({ page }) => {
  await configWith(page, body => {
    body.editable = false;
    delete body.revision;
  });
  await page.goto('/#settings/watch');
  await expect(page.getByText('Every restart, loops included', { exact: true })).toBeVisible();
  await expect(page.getByText('3 restarts within 10 min, or 5 restarts within 1 day')).toBeVisible();
  await expect(page.getByText(/Keep the last 200/)).toBeVisible();
  await expect(page.locator('.watch-settings input')).toHaveCount(0);
  await expect(page.getByText(/Read-only: to edit settings here/)).toBeVisible();
});

test.describe('thresholds', () => {
  test('ignore and sustain are sent with the thresholds', async ({ page }) => {
    let sent = null;
    await page.route('**/api/config/alerts', async route => {
      sent = route.request().postDataJSON();
      await route.fallback();
    });
    await page.goto('/#settings/thresholds');
    await page.getByRole('button', { name: 'Remove nightly-backup' }).click();
    const box = page.getByRole('textbox', { name: 'Add to Containers not to report' });
    await box.fill('watchtower');
    await box.press('Enter');
    await page.getByRole('switch', { name: /Report every change at once/ }).click();
    await expect(dock(page)).toContainText('2 changes, not saved');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent).toEqual({ revision: REVISION, ignore: ['watchtower'], sustain: '0s' });
  });

  test('an ignored name is held to what watch add accepts', async ({ page }) => {
    await page.goto('/#settings/thresholds');
    const box = page.getByRole('textbox', { name: 'Add to Containers not to report' });
    await box.fill('-rm');
    await box.press('Enter');
    await expect(page.getByText('Use letters, digits, - _ and ., not starting with -.')).toBeVisible();
    await expect(dock(page)).toHaveCount(0);
  });

  test('an emptied ignore list is sent empty, which removes it', async ({ page }) => {
    let sent = null;
    await page.route('**/api/config/alerts', async route => {
      sent = route.request().postDataJSON();
      await route.fallback();
    });
    await page.goto('/#settings/thresholds');
    await page.getByRole('button', { name: 'Remove nightly-backup' }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent).toEqual({ revision: REVISION, ignore: [] });
  });
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('nothing scrolls sideways, and the controls are big enough to tap', async ({ page }) => {
    await page.goto('/#settings/watch');
    await expect(page.getByText('What should it message you about?').first()).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    const small = await page.evaluate(() =>
      [...document.querySelectorAll('.watch-settings button, .watch-settings input, .watch-settings label.choice')]
        .filter(el => el.type !== 'radio')
        .map(el => el.getBoundingClientRect())
        .filter(r => r.width > 0 && r.height < 44).length
    );
    expect(small).toBe(0);
  });
});
