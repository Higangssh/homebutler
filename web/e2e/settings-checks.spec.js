import { expect, test } from './fixtures.js';

// Backup, Certificates, Image update checks and Proxmox TLS. The demo server
// validates for real, holds to the confirm rules and writes nothing; what it
// cannot produce (a folder of somebody else's archives, a file on disk that
// contradicts itself) is answered here instead.

const REVISION = '0'.repeat(64);
const FP = '8A:3F:91:0C:5B:E2:7D:44:A1:09:6F:3C:D8:22:B7:5E:10:C4:9B:E3:56:7A:2F:D1:88:0E:63:B9:4E:9A:C2:71';

const dock = page => page.getByRole('region', { name: 'Unsaved changes' });
const rows = page => page.getByRole('navigation', { name: 'Settings sections' });
const sheet = page => page.getByRole('alertdialog');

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

// Records every body sent to `path`, and passes it on to the demo server.
async function record(page, path) {
  const sent = [];
  await page.route(`**${path}`, async route => {
    sent.push(route.request().postDataJSON());
    await route.fallback();
  });
  return sent;
}

async function refuse(page, path, error) {
  await page.route(`**${path}`, route =>
    route.fulfill({ status: 400, contentType: 'application/json', body: JSON.stringify({ error }) })
  );
}

test('the list says where backups go, which hosts are read and how often registries are asked', async ({ page }) => {
  await page.goto('/#settings');
  await expect(rows(page).getByRole('link', { name: /Backup/ })).toContainText('~/.homebutler/backups · keeps 14 or 20GB');
  await expect(rows(page).getByRole('link', { name: /Certificates/ })).toContainText('1 host · the Proxmox endpoint too');
  await expect(rows(page).getByRole('link', { name: /Image update checks/ })).toContainText('On · asks again after 6 hours');
  await expect(rows(page).getByRole('link', { name: /^Proxmox/ })).not.toContainText('Certificate not checked');
});

test.describe('backup', () => {
  test('a new count sends only the count', async ({ page }) => {
    const sent = await record(page, '/api/config/backup');
    await page.goto('/#settings/backup');
    await page.getByLabel('Archives to keep').fill('7');
    await expect(dock(page)).toContainText('1 change, not saved');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent).toEqual([{ revision: REVISION, retention: { max_archives: 7 } }]);
  });

  test('keep everything sends 0, and no size cap removes the cap', async ({ page }) => {
    const sent = await record(page, '/api/config/backup');
    await page.goto('/#settings/backup');
    await page.getByRole('switch', { name: /Keep everything/ }).click();
    await page.getByRole('switch', { name: /No size cap/ }).click();
    await expect(page.getByText('Nothing is ever deleted')).toBeVisible();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent).toEqual([{ revision: REVISION, retention: { max_archives: 0, max_bytes: '' } }]);
  });

  test('moving the folder while retention is on asks for its name, and leads with what is deleted', async ({ page }) => {
    const sent = await record(page, '/api/config/backup');
    await page.goto('/#settings/backup');
    await page.getByLabel('Where backups go').fill('/mnt/usb/hb-archive');
    await dock(page).getByRole('button', { name: 'Save' }).click();

    const q = sheet(page);
    await expect(q.getByRole('heading', { name: 'Move backups to /mnt/usb/hb-archive?' })).toBeVisible();
    await expect(q).toContainText(
      'The next backup deletes the oldest archives in /mnt/usb/hb-archive beyond the newest 14 or 20GB, whichever is reached first.'
    );
    // The server's reason, as it sent it.
    await expect(q).toContainText('backup.dir: retention is on, so the next backup deletes the oldest archives in the new folder');
    const move = q.getByRole('button', { name: 'Move and save' });
    await expect(move).toBeDisabled();

    // Cancelling leaves the change staged.
    await q.getByRole('button', { name: 'Keep the current folder' }).click();
    await expect(sheet(page)).toHaveCount(0);
    await expect(dock(page)).toContainText('1 change, not saved');

    await dock(page).getByRole('button', { name: 'Save' }).click();
    await sheet(page).getByLabel(/Type hb-archive to confirm/).fill('hb-archive');
    await sheet(page).getByRole('button', { name: 'Move and save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent).toEqual([
      { revision: REVISION, dir: '/mnt/usb/hb-archive' },
      { revision: REVISION, dir: '/mnt/usb/hb-archive' },
      { revision: REVISION, dir: '/mnt/usb/hb-archive', confirm: true },
    ]);
  });

  test('a folder that is refused says so beside the field', async ({ page }) => {
    await refuse(
      page,
      '/api/config/backup',
      'backup.dir: /etc is a system directory; choose a folder of its own, such as /srv/backups or /home/you/.homebutler/backups'
    );
    await page.goto('/#settings/backup');
    await page.getByLabel('Where backups go').fill('/etc');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.locator('.setting', { hasText: 'Where backups go' }).getByRole('alert')).toContainText(
      '/etc is a system directory'
    );
    await expect(dock(page)).toContainText("Can't save yet");
    await expect(sheet(page)).toHaveCount(0);
  });

  test("turning retention on over somebody else's archives is refused, with the files named and nothing to confirm", async ({ page }) => {
    await configWith(page, body => {
      body.backup.retention = { max_archives: 0, max_bytes: '' };
    });
    await refuse(
      page,
      '/api/config/backup',
      "backup.dir: /home/you/Downloads holds 2 .tar.gz file(s) that are not homebutler backups (photos.tar.gz, site.tar.gz). Retention deletes the oldest .tar.gz files there, not only homebutler's; point backup.dir at a directory of its own"
    );
    await page.goto('/#settings/backup');
    await page.getByRole('switch', { name: /Keep everything/ }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByRole('alert').filter({ hasText: 'photos.tar.gz, site.tar.gz' })).toBeVisible();
    await expect(sheet(page)).toHaveCount(0);
  });

  test('a file changed on disk is a conflict, not a save', async ({ page }) => {
    await configWith(page, body => {
      body.revision = 'f'.repeat(64);
    });
    await page.goto('/#settings/backup');
    await page.getByLabel('Archives to keep').fill('7');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(dock(page)).toContainText('The config changed since you opened this');
    await expect(dock(page).getByRole('button', { name: 'Reload and keep my changes' })).toBeVisible();
  });

  test('the older backup_dir is said, and the Backup tab and this section link to each other', async ({ page }) => {
    await configWith(page, body => {
      body.backup = { ...body.backup, dir: '/mnt/nas/backups', path: '/mnt/nas/backups', legacy_dir: true };
    });
    await page.goto('/#settings/backup');
    await expect(page.getByRole('note')).toContainText('older backup_dir key');

    await page.getByRole('link', { name: 'See the archives in the Backup tab' }).click();
    await expect(page).toHaveURL(/#backup$/);
    await page.getByRole('link', { name: 'Change the folder or retention in Settings' }).click();
    await expect(page).toHaveURL(/#settings\/backup$/);
    await expect(page.getByLabel('Where backups go')).toHaveValue('/mnt/nas/backups');
  });
});

test.describe('certificates', () => {
  test('an added host is sent with the whole list', async ({ page }) => {
    const sent = await record(page, '/api/config/doctor');
    await page.goto('/#settings/certificates');
    await page.getByLabel('Host to add').fill('nas.lan:8443');
    await page.getByLabel('Host to add').press('Enter');
    await expect(dock(page)).toContainText('1 change, not saved');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent).toEqual([{ revision: REVISION, certificates: ['home.example.com:443', 'nas.lan:8443'] }]);
  });

  test('a refused entry is said beside that entry', async ({ page }) => {
    await page.goto('/#settings/certificates');
    await page.getByLabel('Host to add').fill('https://home.example.com');
    await page.getByRole('button', { name: 'Add', exact: true }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();

    const bad = page.locator('li', { hasText: 'https://home.example.com' });
    await expect(bad.getByRole('alert')).toContainText('certificates[1]');
    const fine = page.locator('li').filter({ has: page.locator('code', { hasText: /^home\.example\.com:443$/ }) });
    await expect(fine.getByRole('alert')).toHaveCount(0);
  });

  test('removing the last one sends an empty list', async ({ page }) => {
    const sent = await record(page, '/api/config/doctor');
    await page.goto('/#settings/certificates');
    await page.getByRole('button', { name: 'Remove home.example.com:443' }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent).toEqual([{ revision: REVISION, certificates: [] }]);
  });
});

test.describe('image update checks', () => {
  test('turning it off and changing how long an answer is kept sends both', async ({ page }) => {
    const sent = await record(page, '/api/config/doctor');
    await page.goto('/#settings/images');
    await page.getByRole('switch', { name: /Check running images/ }).click();
    await page.getByRole('group', { name: "Reuse a registry's answer for" }).getByRole('radio', { name: 'days' }).click();
    await expect(dock(page)).toContainText('2 changes, not saved');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent).toEqual([{ revision: REVISION, image_updates: { enabled: false, cache_ttl: '144h' } }]);
  });

  test('the box offers no unit past seven days', async ({ page }) => {
    await page.goto('/#settings/images');
    const units = page.getByRole('group', { name: "Reuse a registry's answer for" }).getByRole('radio');
    await expect(units).toHaveText(['min', 'hours', 'days']);
  });
});

test.describe('proxmox TLS', () => {
  test('a new pin shows the whole fingerprint and asks for its last 8 characters', async ({ page }) => {
    const sent = await record(page, '/api/config/proxmox');
    await page.goto('/#settings/proxmox');
    await page.getByLabel('Pinned certificate').fill(FP);
    await expect(page.locator('.tls').getByText('After saving:')).toBeVisible();
    await dock(page).getByRole('button', { name: 'Save' }).click();

    const q = sheet(page);
    await expect(q.getByRole('heading', { name: 'Trust a new certificate for pve?' })).toBeVisible();
    await expect(q.getByLabel('New certificate fingerprint')).toHaveText(/8A 3F 91 0C\s*5B E2 7D 44.*4E 9A C2 71/);
    await expect(q).toContainText('pve: the new fingerprint makes the API token go to whichever machine holds that certificate');
    await expect(q.getByRole('button', { name: "Don't trust it" })).toBeVisible();
    await q.getByLabel(/Type the last 8 characters 4E9AC271 to confirm/).fill('4E9AC271');
    await q.getByRole('button', { name: 'Trust and save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();

    // Only the key that changed, each time.
    expect(sent).toEqual([
      { revision: REVISION, endpoints: [{ name: 'pve', fingerprint: FP }] },
      { revision: REVISION, endpoints: [{ name: 'pve', fingerprint: FP }], confirm: true },
    ]);
  });

  test('skipping the check asks for the endpoint name', async ({ page }) => {
    const sent = await record(page, '/api/config/proxmox');
    await page.goto('/#settings/proxmox');
    await page.getByRole('switch', { name: /Accept any certificate/ }).click();
    await expect(page.locator('.tls .mode')).toContainText('After saving: Nothing is checked.');
    await dock(page).getByRole('button', { name: 'Save' }).click();

    const q = sheet(page);
    await expect(q.getByRole('heading', { name: "Stop checking pve's certificate?" })).toBeVisible();
    await expect(q).toContainText('The API token will go to whatever answers at 192.168.1.100:8006');
    await q.getByLabel(/Type pve to confirm/).fill('pve');
    await q.getByRole('button', { name: 'Stop checking and save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent.at(-1)).toEqual({ revision: REVISION, endpoints: [{ name: 'pve', insecure: true }], confirm: true });
  });

  test('a timeout alone needs no question', async ({ page }) => {
    const sent = await record(page, '/api/config/proxmox');
    await page.goto('/#settings/proxmox');
    await page.getByRole('group', { name: 'Give up after' }).getByRole('button', { name: 'More' }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    await expect(sheet(page)).toHaveCount(0);
    expect(sent).toEqual([{ revision: REVISION, endpoints: [{ name: 'pve', timeout: '11s' }] }]);
  });

  test('a refused fingerprint is said beside it', async ({ page }) => {
    await refuse(
      page,
      '/api/config/proxmox',
      "proxmox[pve].fingerprint: not a SHA-256 certificate fingerprint; copy it from the node's Certificates page"
    );
    await page.goto('/#settings/proxmox');
    await page.getByLabel('Pinned certificate').fill('abc');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.locator('.setting', { hasText: 'Pinned certificate' }).getByRole('alert')).toContainText(
      'not a SHA-256 certificate fingerprint'
    );
  });

  test('a file that sets a pin and skip says which one is used, and the row warns only where nothing is checked', async ({ page }) => {
    await configWith(page, body => {
      body.proxmox[0].fingerprint = FP;
      body.proxmox[0].insecure = true;
      body.proxmox.push({
        name: 'lab', host: '10.0.0.5', port: 8006, token_id: 'r@pam!hb', token_set: true,
        fingerprint: '', ca_file: '', insecure: true, timeout: '',
      });
    });
    await page.goto('/#settings/proxmox');
    const pve = page.locator('.tls[data-endpoint="pve"]');
    await expect(pve.locator('.mode')).toContainText('Now: Only the pinned certificate is accepted.');
    await expect(pve).toContainText('Set in the file: a pin, skip the check.');
    await expect(pve).toContainText('Set, but the pin is used instead while one is set.');
    await expect(page.locator('.tls[data-endpoint="lab"] .mode')).toContainText('Now: Nothing is checked.');
    await expect(rows(page).getByRole('link', { name: /^Proxmox/ })).toContainText('Certificate not checked');

    // Removing the pin while skip stays on is a question about skip. The
    // demo judges trust against an empty file, so the real server's answer
    // for this file is given here.
    const reason =
      'pve: with insecure: true still set, removing the pin leaves the certificate unchecked, so the API token goes to whatever answers at its address';
    await page.route('**/api/config/proxmox', route =>
      route.fulfill({
        status: 400,
        contentType: 'application/json',
        body: JSON.stringify({ error: `${reason}. Send confirm=true to say that is what you meant`, confirm_reasons: [reason] }),
      })
    );
    await pve.getByRole('button', { name: 'Remove' }).first().click();
    await expect(pve.locator('.mode')).toContainText('After saving: Nothing is checked.');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(sheet(page).getByRole('heading', { name: "Stop checking pve's certificate?" })).toBeVisible();
    await expect(sheet(page)).toContainText(reason);
    await expect(sheet(page).getByLabel(/Type pve to confirm/)).toBeVisible();
  });

  test('a token saved on the card leaves the TLS edits in place', async ({ page }) => {
    const sent = await record(page, '/api/config/proxmox');
    await page.goto('/#settings/proxmox');
    await page.getByRole('group', { name: 'Give up after' }).getByRole('button', { name: 'More' }).click();
    await page.locator('input[name="pve.token_id"]').fill('root@pam!other');
    await page.locator('.tile.endpoint').getByRole('button', { name: 'Save' }).click();
    await expect(page.locator('.tile.endpoint').getByText('Saved.')).toBeVisible();
    await expect(dock(page)).toContainText('1 change, not saved');
    expect(sent[0]).toEqual({ revision: REVISION, endpoints: [{ name: 'pve', token_id: 'root@pam!other' }] });
  });
});

test('read-only shows every value as text', async ({ page }) => {
  await configWith(page, body => {
    body.editable = false;
    delete body.revision;
    body.proxmox[0].fingerprint = FP;
  });
  for (const [id, text] of [
    ['backup', 'The newest 14 archives'],
    ['certificates', 'home.example.com:443'],
    ['images', 'the default, 6 hours'],
    ['proxmox', '8A:3F:91:0C … 4E:9A:C2:71'],
  ]) {
    await page.goto(`/#settings/${id}`);
    await expect(page.locator('.pane').getByText(text)).toBeVisible();
    await expect(page.locator('.pane-body form')).toHaveCount(0);
    await expect(page.locator('.pane-body input')).toHaveCount(0);
  }
});

// ---- Review fixes -------------------------------------------------------------

const FP2 = '11:22:33:44:55:66:77:88:99:00:AA:BB:CC:DD:EE:FF:11:22:33:44:55:66:77:88:99:00:AA:BB:CC:DD:12:34:56:78'
  .split(':')
  .slice(0, 32)
  .join(':');
const TAIL2 = FP2.replaceAll(':', '').slice(-8);

async function twoEndpoints(page) {
  await configWith(page, body => {
    body.proxmox.push({
      name: 'pve2', host: '192.168.1.101', port: 8006, token_id: 'root@pam!hb', token_set: true,
      fingerprint: '', ca_file: '', insecure: false, timeout: '',
    });
  });
}

const tls = (page, name) => page.locator(`.tls[data-endpoint="${name}"]`);

test.describe('one typed answer per endpoint', () => {
  test('new pins on two endpoints ask for each pin in turn, and confirm only after the last', async ({ page }) => {
    await twoEndpoints(page);
    const sent = await record(page, '/api/config/proxmox');
    await page.goto('/#settings/proxmox');
    await tls(page, 'pve').getByLabel('Pinned certificate').fill(FP);
    await tls(page, 'pve2').getByLabel('Pinned certificate').fill(FP2);
    await dock(page).getByRole('button', { name: 'Save' }).click();

    let q = sheet(page);
    await expect(q.getByRole('heading', { name: 'Trust a new certificate for pve? (1 of 2)' })).toBeVisible();
    await expect(q).not.toContainText('pve2:');
    await q.getByLabel(/Type the last 8 characters 4E9AC271 to confirm/).fill('4E9AC271');
    await q.getByRole('button', { name: 'Trust it, next endpoint' }).click();

    q = sheet(page);
    await expect(q.getByRole('heading', { name: 'Trust a new certificate for pve2? (2 of 2)' })).toBeVisible();
    await expect(q.getByLabel('New certificate fingerprint')).toContainText(FP2.split(':').slice(-4).join(' '));
    // Nothing went out with confirm while the second question was unanswered.
    expect(sent.filter(b => b.confirm)).toHaveLength(0);
    await q.getByLabel(new RegExp(`Type the last 8 characters ${TAIL2} to confirm`)).fill(TAIL2);
    await q.getByRole('button', { name: 'Trust and save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent.filter(b => b.confirm)).toHaveLength(1);
  });

  test('a pin on one endpoint and skip on another are two questions, and cancelling the second sends nothing', async ({ page }) => {
    await twoEndpoints(page);
    const sent = await record(page, '/api/config/proxmox');
    await page.goto('/#settings/proxmox');
    await tls(page, 'pve').getByLabel('Pinned certificate').fill(FP);
    await tls(page, 'pve2').getByRole('switch', { name: /Accept any certificate/ }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();

    await sheet(page).getByLabel(/Type the last 8 characters 4E9AC271/).fill('4E9AC271');
    await sheet(page).getByRole('button', { name: 'Trust it, next endpoint' }).click();
    const q = sheet(page);
    await expect(q.getByRole('heading', { name: "Stop checking pve2's certificate? (2 of 2)" })).toBeVisible();
    await expect(q).toContainText('pve2: insecure: true');
    await expect(q.getByRole('button', { name: 'Stop checking and save' })).toBeDisabled();
    await q.getByRole('button', { name: 'Keep it as it is' }).click();

    await expect(sheet(page)).toHaveCount(0);
    await expect(dock(page)).toContainText('2 changes, not saved');
    expect(sent.filter(b => b.confirm)).toHaveLength(0);
  });

  test('skip on both endpoints asks for each name', async ({ page }) => {
    await twoEndpoints(page);
    await page.goto('/#settings/proxmox');
    await tls(page, 'pve').getByRole('switch', { name: /Accept any certificate/ }).click();
    await tls(page, 'pve2').getByRole('switch', { name: /Accept any certificate/ }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    // Typing the other endpoint's name does not count.
    await sheet(page).getByLabel(/Type pve to confirm/).fill('pve2');
    await expect(sheet(page).getByRole('button', { name: 'Yes, next endpoint' })).toBeDisabled();
    await sheet(page).getByLabel(/Type pve to confirm/).fill('pve');
    await sheet(page).getByRole('button', { name: 'Yes, next endpoint' }).click();
    await expect(sheet(page).getByLabel(/Type pve2 to confirm/)).toBeVisible();
  });
});

test('a pin saved with a CA file says the CA file is saved too, and lists both reasons', async ({ page }) => {
  await page.goto('/#settings/proxmox');
  await page.getByLabel('Pinned certificate').fill(FP);
  await page.getByLabel('Certificate authority file').fill('/etc/ssl/certs/pve-root-ca.pem');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  const q = sheet(page);
  await expect(q).toContainText('The CA file /etc/ssl/certs/pve-root-ca.pem is saved with it.');
  await expect(q).toContainText('pve: the new fingerprint');
  await expect(q).toContainText('pve: the new ca_file');
});

test('removing a pin in front of a CA file asks, naming the CA file that starts deciding', async ({ page }) => {
  await configWith(page, body => {
    body.proxmox[0].fingerprint = FP;
    body.proxmox[0].ca_file = '/etc/ssl/certs/pve-root-ca.pem';
  });
  // The demo judges trust against an empty file; this is the real server's
  // answer for this one (TestProxmoxTrustGivesAReasonForEachChange).
  const reason =
    'pve: without the pin, the ca_file /etc/ssl/certs/pve-root-ca.pem decides, so the API token goes to any machine with a certificate that CA signed';
  await page.route('**/api/config/proxmox', route =>
    route.fulfill({
      status: 400,
      contentType: 'application/json',
      body: JSON.stringify({ error: `${reason}. Send confirm=true to say that is what you meant`, confirm_reasons: [reason] }),
    })
  );
  await page.goto('/#settings/proxmox');
  await page.locator('.tls').getByRole('button', { name: 'Remove' }).first().click();
  await expect(page.locator('.tls .mode')).toContainText('After saving: The certificate has to be signed by the CA in /etc/ssl/certs/pve-root-ca.pem');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  const q = sheet(page);
  await expect(q.getByRole('heading', { name: 'Trust a CA file for pve?' })).toBeVisible();
  await expect(q).toContainText(reason);
  await expect(q.getByLabel(/Type pve to confirm/)).toBeVisible();
});

test('a list with the same host twice still opens, and either one can be removed', async ({ page }) => {
  await configWith(page, body => {
    body.doctor.certificates = ['home.example.com:443', 'home.example.com:443'];
  });
  const sent = await record(page, '/api/config/doctor');
  await page.goto('/#settings/certificates');
  await expect(page.getByRole('button', { name: 'Remove home.example.com:443' })).toHaveCount(2);
  await page.getByRole('button', { name: 'Remove home.example.com:443' }).first().click();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(sent).toEqual([{ revision: REVISION, certificates: ['home.example.com:443'] }]);
});

test('a host typed and not added counts as unsaved when leaving', async ({ page }) => {
  await page.goto('/#settings/certificates');
  await page.getByLabel('Host to add').fill('nas.lan:8443');
  await rows(page).getByRole('link', { name: /^Backup/ }).click();
  await expect(page.getByRole('alertdialog', { name: 'Leave Certificates without saving?' })).toBeVisible();
});

test.describe('an endpoint renamed or removed on the card', () => {
  async function cardChanges(page, change) {
    let after = false;
    await configWith(page, body => {
      if (after) change(body);
    });
    await page.route('**/api/config/proxmox', async route => {
      const body = route.request().postDataJSON();
      if (body.endpoints?.some(e => e.rename || e.remove)) after = true;
      await route.fallback();
    });
  }

  test('takes its staged TLS edits to the new name', async ({ page }) => {
    await cardChanges(page, body => {
      body.proxmox[0].name = 'pve-main';
    });
    const sent = await record(page, '/api/config/proxmox');
    await page.goto('/#settings/proxmox');
    await page.getByRole('group', { name: 'Give up after' }).getByRole('button', { name: 'More' }).click();
    await page.locator('input[name="pve.rename"]').fill('pve-main');
    await page.locator('.tile.endpoint').getByRole('button', { name: 'Save' }).click();
    // The new name shows up as soon as the file is read again, and the dock
    // said "1 change" before the rename too; neither means the edit has moved.
    // It has once pve-main's own timeout is the staged one.
    await expect(tls(page, 'pve-main').getByRole('button', { name: /^Use the default/ })).toBeVisible();
    await expect(tls(page, 'pve')).toHaveCount(0);
    await expect(dock(page)).toContainText('1 change, not saved');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent.at(-1)).toEqual({ revision: REVISION, endpoints: [{ name: 'pve-main', timeout: '11s' }] });
  });

  test('drops them with the endpoint', async ({ page }) => {
    let removed = false;
    await configWith(page, body => {
      body.proxmox.push({
        name: 'pve2', host: '192.168.1.101', port: 8006, token_id: 'root@pam!hb', token_set: true,
        fingerprint: '', ca_file: '', insecure: false, timeout: '',
      });
      if (removed) body.proxmox = body.proxmox.filter(e => e.name !== 'pve');
    });
    await page.route('**/api/config/proxmox', async route => {
      if (route.request().postDataJSON().endpoints?.some(e => e.remove)) removed = true;
      await route.fallback();
    });
    const sent = await record(page, '/api/config/proxmox');
    await page.goto('/#settings/proxmox');
    await tls(page, 'pve').getByRole('group', { name: 'Give up after' }).getByRole('button', { name: 'More' }).click();
    await tls(page, 'pve2').getByRole('group', { name: 'Give up after' }).getByRole('button', { name: 'More' }).click();
    await expect(dock(page)).toContainText('2 changes, not saved');

    const card = page.locator('.tile.endpoint').filter({ has: page.locator('input[name="pve.rename"]') });
    await card.getByRole('button', { name: 'Remove' }).click();
    await card.getByRole('button', { name: 'Remove' }).last().click();
    await expect(tls(page, 'pve')).toHaveCount(0);
    // Only pve2's edit is left, and only pve2's is sent.
    await expect(dock(page)).toContainText('1 change, not saved');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent.at(-1)).toEqual({ revision: REVISION, endpoints: [{ name: 'pve2', timeout: '11s' }] });
  });
});

test.describe('numbers that are not there yet', () => {
  test('emptying the archive count keeps the box and the switch, and sends nothing', async ({ page }) => {
    const sent = await record(page, '/api/config/backup');
    await page.goto('/#settings/backup');
    await page.getByLabel('Where backups go').fill('/mnt/usb/hb-archive');
    await page.getByLabel('Archives to keep').fill('');
    await expect(page.getByRole('switch', { name: /Keep everything/ })).toHaveAttribute('aria-checked', 'false');
    await expect(page.getByLabel('Archives to keep')).toBeVisible();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(sheet(page)).toHaveCount(0);
    expect(sent).toEqual([]);

    await page.getByLabel('Archives to keep').fill('9');
    await expect(dock(page)).toContainText('2 changes, not saved');
  });

  test('emptying the size cap keeps the cap on', async ({ page }) => {
    await page.goto('/#settings/backup');
    await page.getByLabel('Size cap').fill('');
    await expect(page.getByRole('switch', { name: /No size cap/ })).toHaveAttribute('aria-checked', 'false');
    await expect(page.getByLabel('Size cap')).toBeVisible();
  });

  test('a folder typed with spaces around it is sent without them', async ({ page }) => {
    const sent = await record(page, '/api/config/backup');
    await page.goto('/#settings/backup');
    await page.getByLabel('Where backups go').fill('  /mnt/usb/hb-archive ');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(sheet(page).getByLabel(/Type hb-archive to confirm/)).toBeVisible();
    expect(sent[0]).toEqual({ revision: REVISION, dir: '/mnt/usb/hb-archive' });
  });

  test('a time past seven days is marked, not swapped for the old one', async ({ page }) => {
    const sent = await record(page, '/api/config/doctor');
    await page.goto('/#settings/images');
    const box = page.getByRole('group', { name: "Reuse a registry's answer for" });
    await box.getByRole('radio', { name: 'days' }).click();
    await box.getByRole('textbox').fill('8');
    await expect(box.getByRole('alert')).toHaveText('From 5 min to 7 days.');
    await page.getByRole('switch', { name: /Check running images/ }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await page.waitForTimeout(300);
    // The first unit change (6 hours to 6 days) is in range; 8 days is not sent.
    expect(sent).toEqual([]);
    await box.getByRole('textbox').blur();
    await expect(box.getByRole('textbox')).toHaveValue('8');
  });

  test('a Proxmox timeout past an hour is marked and blocks the save', async ({ page }) => {
    const sent = await record(page, '/api/config/proxmox');
    await page.goto('/#settings/proxmox');
    const box = page.getByRole('group', { name: 'Give up after' });
    await box.getByRole('button', { name: 'More' }).click();
    await box.getByRole('radio', { name: 'min' }).click();
    await box.getByRole('textbox').fill('61');
    await expect(box.getByRole('alert')).toHaveText('From 1 sec to 1 hour.');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await page.waitForTimeout(300);
    expect(sent).toEqual([]);
  });
});

test('an edit made while the first save is out is not carried by the confirmed one', async ({ page }) => {
  await configWith(page, body => {
    body.proxmox.push({
      name: 'pve2', host: '192.168.1.101', port: 8006, token_id: 'root@pam!hb', token_set: true,
      fingerprint: FP2, ca_file: '', insecure: true, timeout: '',
    });
  });
  const sent = [];
  let first = true;
  await page.route('**/api/config/proxmox', async route => {
    sent.push(route.request().postDataJSON());
    if (first) {
      first = false;
      await new Promise(resolve => setTimeout(resolve, 800));
    }
    await route.fallback();
  });
  await page.goto('/#settings/proxmox');
  await tls(page, 'pve').getByLabel('Pinned certificate').fill(FP);
  await dock(page).getByRole('button', { name: 'Save' }).click();
  // While the first request is out: remove pve2's pin, with skip on in the file.
  await tls(page, 'pve2').getByRole('button', { name: 'Remove' }).first().click();

  const q = sheet(page);
  await expect(q.getByRole('heading', { name: 'Trust a new certificate for pve?' })).toBeVisible();
  await q.getByLabel(/Type the last 8 characters 4E9AC271/).fill('4E9AC271');
  await q.getByRole('button', { name: 'Trust and save' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();

  expect(sent.at(-1)).toEqual({ revision: REVISION, endpoints: [{ name: 'pve', fingerprint: FP }], confirm: true });
  // pve2's removal is still staged, to be asked about on its own.
  await expect(dock(page)).toContainText('1 change, not saved');
});

test('a pin question says when skip is turned on with it', async ({ page }) => {
  await page.goto('/#settings/proxmox');
  await page.getByLabel('Pinned certificate').fill(FP);
  await page.getByRole('switch', { name: /Accept any certificate/ }).click();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(sheet(page)).toContainText('Skip the certificate check is turned on with it. It is not used while the pin is set.');
  await expect(sheet(page)).toContainText('pve: insecure: true');
});

test('a 0 typed into the archive count is not keep everything', async ({ page }) => {
  const sent = await record(page, '/api/config/backup');
  await page.goto('/#settings/backup');
  await page.getByLabel('Archives to keep').fill('10');
  await page.getByLabel('Archives to keep').fill('0');
  await expect(page.getByRole('switch', { name: /Keep everything/ })).toHaveAttribute('aria-checked', 'false');
  await expect(page.getByLabel('Archives to keep')).toHaveValue('0');
  await expect(page.getByText('At least 1. To keep every archive, turn on Keep everything.')).toBeVisible();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await page.waitForTimeout(300);
  expect(sent).toEqual([]);
});
