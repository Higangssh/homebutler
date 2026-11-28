import { expect, test } from './fixtures.js';

// The summary at the top of the Dashboard may say "Everything looks fine"
// only when every source it counts has answered and nothing in them is
// wrong. These start from a machine where that is true, then take one source
// away at a time.
const healthy = async page => {
  await page.route('**/api/overview', route =>
    route.fulfill({
      json: {
        servers: [
          { name: 'homelab-server', host: '192.168.1.10', local: true, status: 'current', system: { cpu: { usage_percent: 5 }, memory: { usage_percent: 30 }, uptime: '1d' } },
        ],
      },
    }),
  );
  await page.route(/\/api\/alerts(\?.*)?$/, route =>
    route.fulfill({
      json: {
        cpu: { status: 'ok', current: 5, threshold: 90 },
        memory: { status: 'ok', current: 30, threshold: 85 },
        disks: [{ mount: '/', status: 'ok', current: 40, threshold: 90 }],
      },
    }),
  );
};

const hero = page => page.locator('.hero');
const card = page => page.locator('.card.attention');

test('says everything looks fine, and where it looked, only once it all answered', async ({ page }) => {
  await healthy(page);
  await page.goto('/');
  await expect(hero(page).getByRole('heading')).toHaveText('Everything looks fine.');
  await expect(hero(page)).toContainText('Checked 1 server and the alert thresholds on homelab-server.');
  await expect(card(page)).toContainText('Nothing needs you right now');
});

// Each of these said "Everything looks fine" with its card showing an error.
for (const [path, what] of [
  [/\/api\/docker(\?.*)?$/, 'the containers'],
  [/\/api\/status(\?.*)?$/, 'the system status'],
  [/\/api\/ports(\?.*)?$/, 'the open ports'],
  [/\/api\/processes(\?.*)?$/, 'the processes'],
  ['**/api/proxmox/endpoints', 'Proxmox'],
]) {
  test(`a failing source is not counted as fine: ${what}`, async ({ page }) => {
    await healthy(page);
    await page.route(path, route => route.fulfill({ status: 500, json: { error: 'it broke' } }));
    await page.goto('/');
    await expect(card(page)).toContainText(`Could not check ${what}`);
    await expect(hero(page).getByRole('heading')).toContainText('1 thing needs you');
    await expect(hero(page)).not.toContainText('Everything looks fine.');
  });
}

// Proxmox configured and slow to answer showed the all-clear first and then
// changed its mind.
test('waits for a slow source instead of announcing an all-clear early', async ({ page }) => {
  await healthy(page);
  let release;
  const held = new Promise(r => (release = r));
  await page.route('**/api/proxmox/endpoints', route => route.fulfill({ json: [{ name: 'pve' }] }));
  await page.route('**/api/proxmox/status*', async route => {
    await held;
    await route.fulfill({ json: { status: 'current', updated_at: new Date().toISOString(), cluster: [], resources: { nodes: [], guests: [], storage: [] } } });
  });
  await page.goto('/');
  await expect(card(page)).toContainText('Checking…');
  await page.waitForTimeout(1500);
  await expect(hero(page).getByRole('heading')).toHaveText('Checking your servers…');
  release();
  await expect(hero(page).getByRole('heading')).toHaveText('Everything looks fine.');
});

// The card shows the first endpoint; the summary counts every one.
test('counts a Proxmox endpoint that is not the one on screen', async ({ page }) => {
  await healthy(page);
  await page.route('**/api/proxmox/endpoints', route => route.fulfill({ json: [{ name: 'pve' }, { name: 'backup' }] }));
  await page.route('**/api/proxmox/status*', route =>
    route.request().url().includes('backup')
      ? route.fulfill({ status: 502, json: { error: 'connection refused' } })
      : route.fulfill({ json: { status: 'current', updated_at: new Date().toISOString(), cluster: [], resources: { nodes: [], guests: [], storage: [] } } }),
  );
  await page.goto('/');
  await expect(card(page)).toContainText('Proxmox backup could not be read');
  await expect(hero(page)).not.toContainText('Everything looks fine.');
});

// The board outlived the tab: coming back showed the last visit's answer
// while this visit's requests were still out.
test('coming back to the Dashboard checks again rather than showing the last answer', async ({ page }) => {
  await healthy(page);
  await page.goto('/');
  await expect(hero(page).getByRole('heading')).toHaveText('Everything looks fine.');

  await page.getByRole('button', { name: 'Report' }).click();
  // This visit's server list never comes back; everything else does.
  await page.route('**/api/overview', () => new Promise(() => {}));
  const others = Promise.all(
    ['alerts', 'status', 'docker', 'ports', 'processes'].map(p => page.waitForResponse(new RegExp(`/api/${p}(\\?.*)?$`))),
  );
  await page.getByRole('button', { name: 'Dashboard' }).click();
  await others;
  await page.waitForTimeout(500);
  await expect(hero(page).getByRole('heading')).toHaveText('Checking your servers…');
});

// One server down was two items: the server, and its alerts failing with it.
test('a down server is listed once, not again for its cards that failed', async ({ page }) => {
  await page.route('**/api/overview', route =>
    route.fulfill({
      json: { servers: [{ name: 'homelab-server', host: '192.168.1.10', local: true, status: 'unavailable', failure_class: 'unreachable', message: 'The server did not answer.' }] },
    }),
  );
  await page.route(/\/api\/(alerts|status|docker|ports|processes)(\?.*)?$/, route => route.fulfill({ status: 502, json: { error: 'unreachable' } }));
  await page.goto('/');
  await expect(card(page).locator('.item')).toHaveCount(1);
  await expect(card(page)).toContainText('homelab-server is not answering');
});
