import { expect, test } from './fixtures.js';

// Settings → Alert rules. The demo has disk-full (notify), container-down
// (restart vaultwarden and uptime-kuma) and prune-on-full, which runs a
// command and comes back locked. serve --demo validates for real and writes
// nothing; its revision is 64 zeros.

const REVISION = '0'.repeat(64);
const dock = page => page.getByRole('region', { name: 'Unsaved changes' });
const rows = page => page.getByRole('navigation', { name: 'Settings sections' });
const nameBox = page => page.getByRole('textbox', { name: 'Name', exact: true });
const rule = (page, name) => page.locator('.rrow').filter({ hasText: name });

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

async function capture(page) {
  const bodies = [];
  await page.route('**/api/config/alert-rules', async route => {
    bodies.push(route.request().postDataJSON());
    await route.fallback();
  });
  return bodies;
}

const LEGACY = {
  source: 'legacy',
  path: '/home/pi/.homebutler/alerts.yaml',
  editable: false,
  rules: [
    { name: 'cpu-high', metric: 'cpu', threshold: 90, action: 'notify', locked: true, lock_reason: 'Read from /home/pi/.homebutler/alerts.yaml.' },
    { name: 'nginx-down', metric: 'container', watch: ['nginx'], action: 'restart', locked: true, lock_reason: 'Read from /home/pi/.homebutler/alerts.yaml.' },
  ],
};

test('each rule is a row in plain words', async ({ page }) => {
  await page.goto('/#settings/rules');
  await expect(rows(page).getByRole('link', { name: /Alert rules/ })).toContainText('3 rules · 1 locked');
  await expect(rule(page, 'disk-full')).toContainText('A disk 85% full or more');
  await expect(rule(page, 'disk-full')).toContainText('disk-full · Message me · repeats every check');
  await expect(rule(page, 'container-down')).toContainText('vaultwarden or uptime-kuma is down');
  await expect(rule(page, 'container-down')).toContainText('Restart them · no repeat within 5 min');
  await expect(rule(page, 'prune-on-full')).toContainText('Runs a command. Rules with action: exec are changed in the config file only.');
  // The path is said once, under the list.
  await expect(page.getByText('Locked rules are in')).toContainText('~/.config/homebutler/config.yaml');
});

test('a changed rule sends only what changed, under the name in the file', async ({ page }) => {
  const bodies = await capture(page);
  await page.goto('/#settings/rules');
  await rule(page, 'container-down').click();
  await nameBox(page).fill('web-down');
  await expect(page.getByText('Renamed from container-down.')).toBeVisible();
  await page.getByRole('button', { name: 'Remove uptime-kuma' }).click();
  await page.getByRole('button', { name: 'Add plex' }).click();

  await page.getByRole('button', { name: 'All rules' }).click();
  await expect(rule(page, 'web-down')).toContainText('Changed');
  await expect(dock(page)).toContainText('1 change, not saved');
  await dock(page).getByRole('button', { name: 'Save' }).click();

  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(bodies).toEqual([
    { revision: REVISION, rules: [{ name: 'container-down', rename: 'web-down', watch: ['vaultwarden', 'plex'] }] },
  ]);
  await expect(rows(page).getByRole('link', { name: /Alert rules/ })).toContainText('Saved · not running yet');
});

// A choice is named by its label alone; the line under it is its
// description, read after the name rather than as part of it.
test('each choice is named by its label, with the line under it as its description', async ({ page }) => {
  await page.goto('/#settings/rules');
  await page.getByRole('button', { name: 'Add a rule' }).click();
  const memory = page.getByRole('radio', { name: 'Memory', exact: true });
  await expect(memory).toHaveAccessibleName('Memory');
  await expect(memory).toHaveAccessibleDescription('Memory in use, in percent.');
  const restart = page.getByRole('radio', { name: 'Restart something', exact: true });
  await expect(restart).toHaveAccessibleName('Restart something');
  await expect(restart).toHaveAccessibleDescription(/^Restarts what you pick below/);
});

test('a new rule asks for a threshold once a metric needs one, and never offers a command', async ({ page }) => {
  const bodies = await capture(page);
  await page.goto('/#settings/rules');
  await page.getByRole('button', { name: 'Add a rule' }).click();
  await expect(page.getByLabel('At or above')).toHaveCount(0);
  await expect(page.getByRole('radio', { name: /exec|command/i })).toHaveCount(0);

  await nameBox(page).fill('memory-high');
  await page.getByRole('radio', { name: /Memory/ }).check();
  await page.getByLabel('At or above').fill('80');
  await page.getByRole('radio', { name: /Message me/ }).check();
  await expect(page.getByRole('group', { name: 'What to restart' })).toHaveCount(0);
  await page.getByRole('switch', { name: 'Wait before tripping again' }).click();
  await dock(page).getByRole('button', { name: 'Save' }).click();

  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(bodies).toEqual([
    { revision: REVISION, rules: [{ name: 'memory-high', metric: 'memory', threshold: 80, action: 'notify', cooldown: '5m' }] },
  ]);
  expect(JSON.stringify(bodies)).not.toMatch(/exec|timeout|max_risk/);
});

test('a container rule names what it checks, picked from the watch list', async ({ page }) => {
  const bodies = await capture(page);
  await page.goto('/#settings/rules');
  await page.getByRole('button', { name: 'Add a rule' }).click();
  await nameBox(page).fill('plex-down');
  await page.getByRole('radio', { name: /Something is down/ }).check();
  await page.getByRole('radio', { name: /Restart something/ }).check();
  await expect(page.getByLabel('At or above')).toHaveCount(0);
  await page.getByRole('button', { name: 'Add plex' }).click();
  await dock(page).getByRole('button', { name: 'Save' }).click();

  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(bodies[0].rules).toEqual([{ name: 'plex-down', metric: 'container', watch: ['plex'], action: 'restart' }]);
});

// The kind decides what the names are, so the watch list offers the targets
// of that kind.
test('the watch list offered follows the kind', async ({ page }) => {
  await page.goto('/#settings/rules');
  await rule(page, 'container-down').click();
  await expect(page.getByRole('button', { name: 'Add plex' })).toBeVisible();
  await page.getByText('systemd services').click();
  await expect(page.getByRole('button', { name: 'Add node-exporter' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Add plex' })).toHaveCount(0);
});

// Changing the kind keeps the names picked under the old one, and says so,
// rather than clearing them.
test('names picked under another kind are pointed out, not cleared', async ({ page }) => {
  await page.goto('/#settings/rules');
  await rule(page, 'container-down').click();
  await expect(page.getByRole('note')).toHaveCount(0);
  await page.getByText('systemd services').click();
  await expect(page.getByRole('note')).toContainText('vaultwarden, uptime-kuma were picked as something other than a systemd service');
  await expect(page.getByRole('button', { name: 'Remove vaultwarden' })).toBeVisible();
  await page.getByText('Docker containers').click();
  await expect(page.getByRole('note')).toHaveCount(0);

  // A new rule: plex is on the watch list as a Docker container.
  await page.getByRole('button', { name: 'All rules' }).click();
  await page.getByRole('button', { name: 'Add a rule' }).click();
  await page.getByRole('radio', { name: /Something is down/ }).check();
  await page.getByRole('button', { name: 'Add plex' }).click();
  await page.getByText('pm2 apps').click();
  await expect(page.getByRole('note')).toContainText('plex was picked as something other than a pm2 app');
  await page.getByRole('button', { name: 'Remove plex' }).click();
  await nameBox(page).fill('x');
  await page.getByRole('radio', { name: /Message me/ }).check();
  await page.getByRole('button', { name: 'All rules' }).click();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Name at least one pm2 app to check.')).toBeVisible();
});

test('a rule missing something is stopped in the browser and opened', async ({ page }) => {
  const bodies = await capture(page);
  await page.goto('/#settings/rules');
  await page.getByRole('button', { name: 'Add a rule' }).click();
  await nameBox(page).fill('down');
  await page.getByRole('radio', { name: /Something is down/ }).check();
  await page.getByRole('radio', { name: /Message me/ }).check();
  await page.getByRole('button', { name: 'All rules' }).click();

  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Name at least one Docker container to check.')).toBeVisible();
  expect(bodies).toEqual([]);
});

test('deleting waits in the dock, and can be taken back', async ({ page }) => {
  const bodies = await capture(page);
  await page.goto('/#settings/rules');
  await rule(page, 'disk-full').click();
  await page.getByRole('button', { name: 'Delete this rule' }).click();
  await expect(page.getByText('Deleted when you save.')).toBeVisible();
  await expect(dock(page)).toContainText('1 change, not saved');

  await page.getByRole('button', { name: 'Keep this rule' }).click();
  await expect(dock(page)).toHaveCount(0);

  await page.getByRole('button', { name: 'Delete this rule' }).click();
  await page.getByRole('button', { name: 'All rules' }).click();
  await expect(rule(page, 'disk-full')).toContainText('Deleted when you save');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(bodies).toEqual([{ revision: REVISION, rules: [{ name: 'disk-full', remove: true }] }]);
});

test('a rule that runs a command opens read-only, with its reason and no command', async ({ page }) => {
  await page.goto('/#settings/rules');
  await rule(page, 'prune-on-full').click();
  await expect(page.getByText('Read only here.')).toBeVisible();
  await expect(page.getByText('Runs a command. Rules with action: exec are changed in the config file only.')).toBeVisible();
  await expect(page.getByText("The command itself isn't shown: the dashboard is never sent it.")).toBeVisible();
  await expect(page.locator('.rule input')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Delete this rule' })).toHaveCount(0);
});

// The server refuses by name (the demo refuses anything aimed at
// prune-on-full); a refusal about one rule opens that rule.
test('a refusal about one rule is said on that rule', async ({ page }) => {
  await page.route('**/api/config/alert-rules', route =>
    route.fulfill({
      status: 400,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'alerts.rules[disk-full].threshold: 150 is not a percentage between 1 and 100' }),
    })
  );
  await page.goto('/#settings/rules');
  await rule(page, 'disk-full').click();
  await page.getByLabel('At or above').fill('70');
  await page.getByRole('button', { name: 'All rules' }).click();
  await dock(page).getByRole('button', { name: 'Save' }).click();

  await expect(page.getByRole('heading', { name: 'disk-full' })).toBeVisible();
  await expect(page.getByRole('alert').filter({ hasText: '150 is not a percentage between 1 and 100' })).toBeVisible();
  await expect(dock(page)).toContainText("Can't save yet");
});

test('the demo refuses a change to the locked rule in its own words', async ({ page }) => {
  // The form never sends one; this is the server's side of the same rule.
  const res = await page.request.put('/api/config/alert-rules', {
    headers: { Authorization: 'Bearer e2e-token' },
    data: { revision: REVISION, rules: [{ name: 'prune-on-full', threshold: 50 }] },
    failOnStatusCode: false,
  });
  expect(res.status()).toBe(400);
  expect((await res.json()).error).toMatch(/only changed in the config file/);
});

test('the legacy-file guard is said as the server says it', async ({ page }) => {
  const sentence =
    'this save would change which file watch reads its alert rules from: watch runs the rules in /home/pi/.homebutler/alerts.yaml while the config file has no rule and no notification channel, and this save adds one, so those rules would stop running. Move them into alerts.rules in the config file first';
  await page.route('**/api/config/alert-rules', route =>
    route.fulfill({ status: 400, contentType: 'application/json', body: JSON.stringify({ error: sentence }) })
  );
  await page.goto('/#settings/rules');
  await rule(page, 'disk-full').click();
  await page.getByLabel('At or above').fill('70');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(dock(page)).toContainText('Not saved');
  await expect(dock(page)).toContainText('so those rules would stop running');
});

test('a file changed on disk keeps the edits over the new one', async ({ page }) => {
  await page.route('**/api/config/alert-rules', route =>
    route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: 'stale' }) })
  );
  await page.goto('/#settings/rules');
  await rule(page, 'disk-full').click();
  await page.getByLabel('At or above').fill('70');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(dock(page)).toContainText('The config changed since you opened this');

  await configWith(page, body => {
    body.alert_rules.rules[1].cooldown = '30m';
  });
  await dock(page).getByRole('button', { name: 'Reload and keep my changes' }).click();
  await expect(page.getByLabel('At or above')).toHaveValue('70');
  await expect(dock(page)).toContainText('1 change, not saved');
  await page.getByRole('button', { name: 'All rules' }).click();
  await expect(rule(page, 'container-down')).toContainText('no repeat within 30 min');
});

test('rules in the old alerts.yaml are all read-only, with no Add', async ({ page }) => {
  await configWith(page, body => {
    body.alert_rules = LEGACY;
  });
  await page.goto('/#settings/rules');
  await expect(rows(page).getByRole('link', { name: /Alert rules/ })).toContainText('2 rules in alerts.yaml · read-only');
  await expect(page.getByRole('note')).toContainText('/home/pi/.homebutler/alerts.yaml');
  await expect(page.getByRole('note')).toContainText('Move the rules into alerts.rules in the config file');
  await expect(page.getByRole('button', { name: 'Add a rule' })).toHaveCount(0);
  // The path is in the note once, not repeated on every row.
  await expect(rule(page, 'cpu-high')).not.toContainText('alerts.yaml');

  await rule(page, 'nginx-down').click();
  await expect(page.locator('.rule input')).toHaveCount(0);
  await expect(page.getByText('nginx', { exact: true })).toBeVisible();
});

test('without a token, rules open read-only and there is no Add', async ({ page }) => {
  await configWith(page, body => {
    body.editable = false;
    delete body.revision;
  });
  await page.goto('/#settings/rules');
  await expect(page.getByRole('button', { name: 'Add a rule' })).toHaveCount(0);
  await rule(page, 'disk-full').click();
  await expect(page.getByText('85%', { exact: true })).toBeVisible();
  await expect(page.locator('.rule input')).toHaveCount(0);
});

// After a 409 a rule is put back field by field: what was edited here over
// the rule as the file now has it. A field changed only on disk stays as
// the file has it, and is not sent.
test('reloading keeps an on-disk change to a field nobody touched here', async ({ page }) => {
  const bodies = [];
  let stale = true;
  await page.route('**/api/config/alert-rules', async route => {
    bodies.push(route.request().postDataJSON());
    if (stale) return route.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"stale"}' });
    await route.fallback();
  });
  await page.goto('/#settings/rules');
  await rule(page, 'container-down').click();
  await page.getByRole('button', { name: 'Remove uptime-kuma' }).click();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(dock(page)).toContainText('The config changed since you opened this');

  await configWith(page, body => {
    body.alert_rules.rules[1].cooldown = '30m';
  });
  await dock(page).getByRole('button', { name: 'Reload and keep my changes' }).click();
  stale = false;
  await expect(dock(page)).toContainText('1 change, not saved');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(bodies[1]).toEqual({ revision: REVISION, rules: [{ name: 'container-down', watch: ['vaultwarden'] }] });
});

test('reloading flags a field edited here that also changed on disk', async ({ page }) => {
  await page.route('**/api/config/alert-rules', route =>
    route.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"stale"}' })
  );
  await page.goto('/#settings/rules');
  await rule(page, 'disk-full').click();
  await page.getByLabel('At or above').fill('70');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await configWith(page, body => {
    body.alert_rules.rules[0].threshold = 80;
  });
  await dock(page).getByRole('button', { name: 'Reload and keep my changes' }).click();
  await expect(page.getByLabel('At or above')).toHaveValue('70');
  await expect(page.getByText('Also changed on disk, to 80%. Yours is kept; check it before saving.')).toBeVisible();
});

// Deleted (or locked) in the file while edited here: the edit is dropped
// and said, never sent as a new rule.
test('reloading drops an edit to a rule the file no longer has, and says so', async ({ page }) => {
  const bodies = [];
  await page.route('**/api/config/alert-rules', route => {
    bodies.push(route.request().postDataJSON());
    return route.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"stale"}' });
  });
  await page.goto('/#settings/rules');
  await rule(page, 'disk-full').click();
  await page.getByLabel('At or above').fill('70');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await configWith(page, body => {
    body.alert_rules.rules = body.alert_rules.rules.filter(r => r.name !== 'disk-full');
  });
  await dock(page).getByRole('button', { name: 'Reload and keep my changes' }).click();
  await expect(page.getByRole('alert').filter({ hasText: 'could not be kept' })).toContainText(
    'disk-full is no longer in the file, so your changes to it were dropped.'
  );
  await expect(dock(page)).toHaveCount(0);
  await expect(rule(page, 'disk-full')).toHaveCount(0);
  expect(bodies.length).toBe(1);
});

// The server reads a save against the file as it was: a deleted rule's name
// is not free until the deletion is saved.
test('a name stays taken until its deletion is saved', async ({ page }) => {
  const bodies = await capture(page);
  await page.goto('/#settings/rules');
  await rule(page, 'disk-full').click();
  await page.getByRole('button', { name: 'Delete this rule' }).click();
  await page.getByRole('button', { name: 'All rules' }).click();
  await page.getByRole('button', { name: 'Add a rule' }).click();
  await nameBox(page).fill('disk-full');
  await page.getByRole('radio', { name: /CPU/ }).check();
  await page.getByRole('radio', { name: /Message me/ }).check();
  await page.getByRole('button', { name: 'All rules' }).click();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('disk-full is still in the file until you save its deletion.', { exact: false })).toBeVisible();
  expect(bodies).toEqual([]);
});

test('two rules cannot swap names in one save', async ({ page }) => {
  const bodies = await capture(page);
  await page.goto('/#settings/rules');
  await rule(page, 'A disk 85%').click();
  await nameBox(page).fill('container-down');
  await page.getByRole('button', { name: 'All rules' }).click();
  await rule(page, 'vaultwarden').click();
  await nameBox(page).fill('disk-full');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText(/is still that rule's name in the file until its rename is saved/)).toBeVisible();
  expect(bodies).toEqual([]);
});

// A hand-written name with a space in it stays as it is; only a new or
// changed name is held to the dashboard's characters.
test('a rule with a hand-written name can be changed without renaming it', async ({ page }) => {
  const bodies = [];
  await page.route('**/api/config/alert-rules', async route => {
    bodies.push(route.request().postDataJSON());
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ saved: true, revision: REVISION }) });
  });
  await configWith(page, body => {
    body.alert_rules.rules.push({ name: 'disk warn two', metric: 'disk', threshold: 70, action: 'notify' });
  });
  await page.goto('/#settings/rules');
  await rule(page, 'disk warn two').click();
  await page.getByLabel('At or above').fill('75');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(bodies).toEqual([{ revision: REVISION, rules: [{ name: 'disk warn two', threshold: 75 }] }]);
});

// Staged for deletion, the rule's fields are text: a half-typed value in
// a rule that is going does not stop the save.
test('a rule staged for deletion does not hold up the save', async ({ page }) => {
  const bodies = await capture(page);
  await page.goto('/#settings/rules');
  await rule(page, 'disk-full').click();
  await page.getByLabel('At or above').fill('');
  await page.getByRole('button', { name: 'Delete this rule' }).click();
  await expect(page.locator('.rule input')).toHaveCount(0);
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(bodies).toEqual([{ revision: REVISION, rules: [{ name: 'disk-full', remove: true }] }]);
});

test('Enter in the name box does not save every rule', async ({ page }) => {
  const bodies = await capture(page);
  await page.goto('/#settings/rules');
  await rule(page, 'disk-full').click();
  await nameBox(page).fill('disk-nearly-full');
  await nameBox(page).press('Enter');
  await expect(dock(page)).toContainText('1 change, not saved');
  expect(bodies).toEqual([]);
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('the list and a rule fit, and every row is big enough to tap', async ({ page }) => {
    await page.goto('/#settings/rules');
    await expect(rule(page, 'disk-full')).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    for (const box of await page.locator('.rrow').evaluateAll(els => els.map(el => el.getBoundingClientRect().height))) {
      expect(box).toBeGreaterThanOrEqual(44);
    }
    await rule(page, 'container-down').click();
    await expect(nameBox(page)).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    const small = await page.evaluate(() =>
      [...document.querySelectorAll('.rule button, .rule input, .rule label.kind, .rule label.choice')]
        .filter(el => el.type !== 'radio' || el.closest('label.kind') === null)
        .filter(el => !(el.type === 'radio' && el.closest('label.choice')))
        .map(el => (el.closest('label.kind') ?? el).getBoundingClientRect())
        .filter(r => r.width > 1 && r.height < 44).length
    );
    expect(small).toBe(0);
  });
});
