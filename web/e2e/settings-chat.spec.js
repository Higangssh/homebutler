import { expect, test } from './fixtures.js';

// The Chat section against `serve --demo`: the demo chat is on, with one
// person, max_risk read, and a local Ollama model with no key. A test that
// needs another starting point replaces part of GET /api/config; the PUT is
// the demo's own, which validates for real, applies the confirm rule to the
// demo data and writes nothing.

const REVISION = '0'.repeat(64);
const dock = page => page.getByRole('region', { name: 'Unsaved changes' });
const rows = page => page.getByRole('navigation', { name: 'Settings sections' });
const chatRow = page => rows(page).getByRole('link', { name: /Chat/ });
const people = page => page.getByRole('list', { name: 'Telegram user IDs' });

async function configWith(page, change) {
  await page.route('**/api/config', async route => {
    if (route.request().method() !== 'GET') return route.fallback();
    try {
      const res = await route.fetch();
      const body = await res.json();
      change(body);
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
    } catch {
      // The page reloaded while this was in flight.
    }
  });
}

// Every PUT the page sends to /api/config/chat, as JSON.
function recordSaves(page) {
  const sent = [];
  page.route('**/api/config/chat', async route => {
    sent.push(route.request().postDataJSON());
    await route.fallback();
  });
  return sent;
}

const KEYED_MODEL = {
  provider: 'anthropic',
  model: 'claude-haiku-4-5',
  api_key_set: true,
  base_url: '',
  local: null,
  is_local: false,
};

async function addPerson(page, id) {
  await page.getByPlaceholder('Telegram user ID').fill(String(id));
  await page.getByRole('button', { name: 'Add a person' }).click();
}

test('the row says what the chat is in plain words', async ({ page }) => {
  await page.goto('/#settings/chat');
  await expect(chatRow(page)).toContainText('On · 1 person · llama3.1:8b');
  await expect(page.getByRole('heading', { name: 'Chat', exact: true })).toBeVisible();
  // max_risk is shown, and there is nothing to change it with.
  await expect(page.getByText('Up to read.')).toBeVisible();
  await expect(page.getByText(/Changed only in the config file/)).toBeVisible();
});

test.describe('adding someone at max_risk read', () => {
  test('asks with a plain sheet, and cancelling keeps the change', async ({ page }) => {
    const sent = recordSaves(page);
    await page.goto('/#settings/chat');
    await addPerson(page, 5550123);
    await expect(people(page)).toContainText('5550123');
    await expect(people(page)).toContainText('New');
    await expect(dock(page)).toContainText('1 change, not saved');

    await dock(page).getByRole('button', { name: 'Save' }).click();
    const sheet = page.getByRole('alertdialog', { name: 'Let someone new use the chat?' });
    await expect(sheet).toContainText('chat.allowed_users: Telegram user 5550123 can then use the chat, up to max_risk read');
    await expect(sheet).toContainText("homebutler can't check who a Telegram ID belongs to");
    await expect(sheet).toContainText('@userinfobot');
    await expect(sheet).toContainText('Anything classed above read is refused');
    await expect(sheet.getByRole('button', { name: "Don't add" })).toBeFocused();

    await sheet.getByRole('button', { name: "Don't add" }).click();
    await expect(sheet).toHaveCount(0);
    await expect(dock(page)).toContainText('1 change, not saved');

    await dock(page).getByRole('button', { name: 'Save' }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Add and save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    await expect(page.getByText('What changed in the file')).toBeVisible();

    expect(sent.at(-1)).toEqual({ revision: REVISION, allowed_users: [123456789, 5550123], confirm: true });
    for (const body of sent) expect(body).not.toHaveProperty('max_risk');
  });

  test('refuses an ID that is not a person before anything is sent', async ({ page }) => {
    await page.goto('/#settings/chat');
    await addPerson(page, -100123);
    await expect(page.getByText(/That's a group's chat ID/)).toBeVisible();
    await expect(dock(page)).toHaveCount(0);
  });

  test('removing someone needs no question, and Undo puts them back', async ({ page }) => {
    const sent = recordSaves(page);
    await page.goto('/#settings/chat');
    await people(page).getByRole('button', { name: 'Remove 123456789' }).click();
    await expect(dock(page)).toContainText('1 change, not saved');
    await people(page).getByRole('button', { name: 'Keep 123456789' }).click();
    await expect(dock(page)).toHaveCount(0);

    await people(page).getByRole('button', { name: 'Remove 123456789' }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    expect(sent).toEqual([{ revision: REVISION, allowed_users: [] }]);
  });
});

// Above read, the person could change the machine: the ID is typed back. The
// demo is at read, so the refusal is answered here as the server would at
// write; the confirmed save goes to the demo.
test('adding someone at max_risk write asks for the ID to be typed', async ({ page }) => {
  await configWith(page, body => {
    body.chat.max_risk = 'write';
  });
  const reason = 'chat.allowed_users: Telegram user 5550123 can then use the chat, up to max_risk write';
  const sent = [];
  await page.route('**/api/config/chat', async route => {
    const body = route.request().postDataJSON();
    sent.push(body);
    if (!body.confirm) {
      return route.fulfill({
        status: 400,
        contentType: 'application/json',
        body: JSON.stringify({ error: `${reason}. Send confirm=true to say that is what you meant`, confirm_reasons: [reason] }),
      });
    }
    await route.fallback();
  });

  await page.goto('/#settings/chat');
  await expect(page.getByText('Up to write.')).toBeVisible();
  await addPerson(page, 5550123);
  await dock(page).getByRole('button', { name: 'Save' }).click();

  const sheet = page.getByRole('alertdialog', { name: 'Let 5550123 change things on this machine?' });
  await expect(sheet).toContainText('restarting a container');
  await expect(sheet).toContainText('pressing Approve');
  await expect(sheet).toContainText(reason);
  await expect(sheet).toContainText("can't check who a Telegram ID belongs to");
  const confirm = sheet.getByRole('button', { name: 'Add and save' });
  await expect(confirm).toBeDisabled();
  await sheet.getByLabel(/Type 5550123 to confirm/).fill('555012');
  await expect(confirm).toBeDisabled();

  // Not adding leaves it staged.
  await sheet.getByRole('button', { name: "Don't add" }).click();
  await expect(dock(page)).toContainText('1 change, not saved');

  await dock(page).getByRole('button', { name: 'Save' }).click();
  await page.getByLabel(/Type 5550123 to confirm/).fill(' 5550123 ');
  await page.getByRole('button', { name: 'Add and save' }).click();
  await expect(page.getByText('Saved', { exact: true })).toBeVisible();
  expect(sent.at(-1)).toEqual({ revision: REVISION, allowed_users: [123456789, 5550123], confirm: true });
});

test.describe('a saved API key', () => {
  test.beforeEach(async ({ page }) => {
    await configWith(page, body => {
      body.chat.model = { ...KEYED_MODEL };
    });
  });

  test('is never shown, and Replace sends the new one', async ({ page }) => {
    const sent = recordSaves(page);
    await page.goto('/#settings/chat');
    await expect(chatRow(page)).toContainText('On · 1 person · Claude Haiku');
    const key = page.locator('.settings-block').filter({ hasText: 'API key' });
    await expect(key.getByText('Saved', { exact: true })).toBeVisible();
    await expect(dock(page)).toHaveCount(0);

    await key.getByRole('button', { name: 'Replace' }).click();
    await expect(dock(page)).toHaveCount(0);
    await page.getByPlaceholder('The new key').fill('sk-ant-new');
    await expect(dock(page)).toContainText('1 change, not saved');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    // Sending a key to the demo's Ollama is not a new destination.
    await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible();
    expect(sent).toEqual([{ revision: REVISION, model: { api_key: { value: 'sk-ant-new' } } }]);
  });

  test('Remove is staged in the dock and sent as a clear', async ({ page }) => {
    const sent = recordSaves(page);
    await page.goto('/#settings/chat');
    await page.getByRole('button', { name: 'Remove', exact: true }).click();
    await expect(page.getByText('Removed when you save')).toBeVisible();
    await expect(dock(page)).toContainText('1 change, not saved');

    await page.getByRole('button', { name: 'Keep the key' }).click();
    await expect(dock(page)).toHaveCount(0);

    await page.getByRole('button', { name: 'Remove', exact: true }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible();
    expect(sent).toEqual([{ revision: REVISION, model: { api_key: { clear: true } } }]);
  });

  // The server refuses to carry a saved key to a new provider by itself.
  // The form asks for it first, and sends nothing until it has it. The key
  // is typed a key at a time: the box used to go away after the first one,
  // and the file got that one character as its key.
  test('changing the provider asks for the key before anything is sent, and takes all of it', async ({ page }) => {
    const sent = recordSaves(page);
    await page.goto('/#settings/chat');
    await page.getByRole('radio', { name: 'OpenAI', exact: true }).click();
    await expect(page.getByText('Must be sent again')).toBeVisible();
    // The model name was Anthropic's; it is asked for again.
    const name = page.getByLabel('Model name');
    await expect(name).toHaveValue('');
    await expect(page.getByText(/claude-haiku-4-5 was a name Anthropic knows/)).toBeVisible();
    await name.fill('gpt-4o-mini');

    const key = page.getByPlaceholder('The new key');
    await expect(key).toHaveAttribute('required', '');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(key).toBeFocused();
    expect(await key.evaluate(el => el.validity.valueMissing)).toBe(true);
    expect(sent).toEqual([]);

    await key.pressSequentially('sk-openai');
    await expect(key).toHaveValue('sk-openai');
    await expect(key).toBeFocused();
    await expect(page.getByText('Must be sent again')).toBeVisible();

    await dock(page).getByRole('button', { name: 'Save' }).click();
    // The demo's model is a local Ollama, so this is a new destination and
    // no longer local: the plain sheet, with the server's reasons.
    const sheet = page.getByRole('alertdialog', { name: 'Change where conversations go?' });
    await expect(sheet).toContainText('chat.model.provider: conversations would go to openai');
    await sheet.getByRole('button', { name: 'Save the change' }).click();
    await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible();
    expect(sent.at(-1)).toEqual({
      revision: REVISION,
      model: { provider: 'openai', model: 'gpt-4o-mini', api_key: { value: 'sk-openai' } },
      confirm: true,
    });
  });

  test('changing the provider can remove the key instead', async ({ page }) => {
    const sent = recordSaves(page);
    await page.goto('/#settings/chat');
    await page.getByRole('radio', { name: 'OpenAI', exact: true }).click();
    await page.getByLabel('Model name').fill('gpt-4o-mini');
    await page.getByRole('button', { name: 'Remove it' }).click();
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Save the change' }).click();
    await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible();
    expect(sent.at(-1)).toEqual({
      revision: REVISION,
      model: { provider: 'openai', model: 'gpt-4o-mini', api_key: { clear: true } },
      confirm: true,
    });
  });

  test('going back to the provider in the file puts its model name back', async ({ page }) => {
    await page.goto('/#settings/chat');
    await page.getByRole('radio', { name: 'OpenAI', exact: true }).click();
    await page.getByRole('radio', { name: 'Anthropic', exact: true }).click();
    await expect(page.getByLabel('Model name')).toHaveValue('claude-haiku-4-5');
    await expect(dock(page)).toHaveCount(0);
  });

  // A key typed for one destination is not sent to another that the file
  // moved to while the page was open.
  test('a 409 whose reload moved the model drops the typed key and says so', async ({ page }) => {
    await page.unroute('**/api/config');
    let moved = false;
    await configWith(page, body => {
      body.chat.model = { ...KEYED_MODEL };
      if (moved) body.chat.model.base_url = 'https://proxy.example.com/v1';
    });
    await page.route('**/api/config/chat', route => {
      moved = true;
      return route.fulfill({
        status: 409,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'the config file changed on disk since this page loaded it; reload before saving' }),
      });
    });
    await page.goto('/#settings/chat');
    await page.getByRole('button', { name: 'Replace' }).click();
    await page.getByPlaceholder('The new key').pressSequentially('sk-ant-new');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await dock(page).getByRole('button', { name: 'Reload and keep my changes' }).click();
    await expect(page.getByText('so the key you typed was not kept')).toBeVisible();
    await expect(dock(page)).toHaveCount(0);
  });
});

test('local, the model and the digest send only what changed', async ({ page }) => {
  const sent = recordSaves(page);
  await page.goto('/#settings/chat');
  // Automatic already counts this address as local.
  await expect(page.getByText(/Counts as local/)).toBeVisible();
  await page.getByRole('radio', { name: 'No', exact: true }).click();
  await expect(page.getByText(/Counts as hosted/)).toBeVisible();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  const sheet = page.getByRole('alertdialog', { name: 'Change where conversations go?' });
  await expect(sheet).toContainText('it stops being sent container logs');
  await sheet.getByRole('button', { name: 'Save the change' }).click();
  await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible();
  expect(sent.at(-1)).toEqual({ revision: REVISION, model: { local: false }, confirm: true });

  await page.getByRole('switch', { name: /Daily summary/ }).click();
  await page.getByRole('button', { name: 'Remove the model' }).click();
  await expect(page.getByText(/removed when you save/)).toBeVisible();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(dock(page)).toHaveCount(0);
  expect(sent.at(-1)).toEqual({ revision: REVISION, model: { remove: true }, digest: { remove: true } });
});

test('a refused audit log path is said beside the field', async ({ page }) => {
  await page.goto('/#settings/chat');
  await page.getByLabel('Audit log').fill('/var/log/hb-chat.jsonl');
  await dock(page).getByRole('button', { name: 'Save' }).click();
  const field = page.locator('.setting').filter({ hasText: 'Audit log' });
  await expect(field.getByRole('alert')).toContainText('has to be a .jsonl file inside ~/.homebutler');
  await expect(dock(page)).toContainText("Can't save yet");
});

test('a 409 keeps the edits over the reloaded file', async ({ page }) => {
  await page.route('**/api/config/chat', route =>
    route.fulfill({
      status: 409,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'the config file changed on disk since this page loaded it; reload before saving' }),
    })
  );
  await page.goto('/#settings/chat');
  await page.getByRole('switch', { name: /^Chat/ }).click();
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(dock(page)).toContainText('The config changed since you opened this');
  await dock(page).getByRole('button', { name: 'Reload and keep my changes' }).click();
  await expect(dock(page)).toContainText('1 change, not saved');
  await expect(page.getByRole('switch', { name: /^Chat/ })).toHaveAttribute('aria-checked', 'false');
});

test('read-only, the values are text and the problems still show', async ({ page }) => {
  await configWith(page, body => {
    body.editable = false;
    delete body.revision;
    body.chat.problems = [
      { severity: 'error', field: 'chat.model.base_url', message: 'openai-compatible needs a base_url.', hint: '' },
    ];
  });
  await page.goto('/#settings/chat');
  await expect(page.getByText('openai-compatible needs a base_url.')).toBeVisible();
  const pane = page.locator('.chat');
  await expect(pane.locator('input')).toHaveCount(0);
  await expect(pane.getByRole('switch')).toHaveCount(0);
  await expect(pane.getByText('123456789')).toBeVisible();
  await expect(pane.getByText('llama3.1:8b')).toBeVisible();
  await expect(pane.getByText('At 08:00, this machine\'s time')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Add a bot token' })).toHaveCount(0);
  await expect(dock(page)).toHaveCount(0);
});

test.describe('a chat that will not start', () => {
  test.beforeEach(async ({ page }) => {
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
  });

  test('is marked on its row, and the attention card links to Chat', async ({ page }) => {
    await page.goto('/#settings/thresholds');
    await expect(chatRow(page)).toContainText("Won't start");
    await page.getByRole('link', { name: 'Fix' }).click();
    await expect(page).toHaveURL(/#settings\/chat$/);
    // Said in the section, in the server's words, and not twice.
    await expect(page.getByText('there is no notify.telegram.bot_token for it to answer through')).toHaveCount(1);
    await expect(page.getByText('The chat uses the bot notify.telegram already sends alerts with.')).toBeVisible();
  });

  test('Turn chat off is a change to save like any other', async ({ page }) => {
    const sent = recordSaves(page);
    await page.goto('/#settings/chat');
    await page.getByRole('button', { name: 'Turn chat off' }).click();
    await expect(page.getByText('Chat is off in your changes.')).toBeVisible();
    await expect(dock(page)).toContainText('1 change, not saved');
    await dock(page).getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible();
    expect(sent).toEqual([{ revision: REVISION, enabled: false }]);
  });

  test('Add a bot token goes to Telegram in Notifications and comes back once it is saved', async ({ page }) => {
    await page.goto('/#settings/chat');
    await page.getByRole('button', { name: 'Add a bot token' }).click();
    await expect(page).toHaveURL(/#settings\/notifications$/);
    await expect(page.getByRole('status').filter({ hasText: "you'll be back in Chat" })).toBeVisible();
    const tg = page.locator('input[name="telegram.bot_token"]');
    await expect(tg).toBeFocused();

    await tg.fill('123456:ABCDEF');
    await page.locator('input[name="telegram.chat_id"]').fill('41720034');
    await page.locator('.channel').filter({ has: tg }).getByRole('button', { name: 'Save' }).click();
    await expect(page).toHaveURL(/#settings\/chat$/);
    await expect(page.getByRole('heading', { name: 'Chat', exact: true })).toBeVisible();
    await expect(page.getByRole('alertdialog')).toHaveCount(0);
  });

  test('leaving Notifications another way ends the trip', async ({ page }) => {
    await page.goto('/#settings/chat');
    await page.getByRole('button', { name: 'Add a bot token' }).click();
    await expect(page.getByRole('status').filter({ hasText: "you'll be back in Chat" })).toBeVisible();
    await rows(page).getByRole('link', { name: /Servers/ }).click();
    await expect(page.getByRole('heading', { name: 'Servers' })).toBeVisible();
    await rows(page).getByRole('link', { name: /Notifications/ }).click();
    await expect(page.locator('input[name="telegram.bot_token"]')).toBeVisible();
    await expect(page.getByRole('status').filter({ hasText: "you'll be back in Chat" })).toHaveCount(0);
  });

  // Going asks first when the section has unsaved changes. Staying used to
  // leave the trip armed, and the next visit to Notifications, made for
  // anything, sent the person back to Chat after a save.
  test('staying put when asked calls the trip off', async ({ page }) => {
    await page.goto('/#settings/chat');
    await page.getByRole('button', { name: 'Turn chat off' }).click();
    await page.getByRole('button', { name: 'Add a bot token' }).click();
    await page.getByRole('alertdialog', { name: 'Leave Chat without saving?' }).getByRole('button', { name: 'Keep editing' }).click();
    await expect(page).toHaveURL(/#settings\/chat$/);
    await dock(page).getByRole('button', { name: 'Discard' }).click();
    await rows(page).getByRole('link', { name: /Notifications/ }).click();
    await expect(page.locator('input[name="telegram.bot_token"]')).toBeVisible();
    await expect(page.getByRole('status').filter({ hasText: "you'll be back in Chat" })).toHaveCount(0);
  });

  test('leaving when asked still makes the trip', async ({ page }) => {
    await page.goto('/#settings/chat');
    await page.getByRole('button', { name: 'Turn chat off' }).click();
    await page.getByRole('button', { name: 'Add a bot token' }).click();
    await page.getByRole('alertdialog', { name: 'Leave Chat without saving?' }).getByRole('button', { name: 'Discard changes' }).click();
    await expect(page).toHaveURL(/#settings\/notifications$/);
    await expect(page.getByRole('status').filter({ hasText: "you'll be back in Chat" })).toBeVisible();
  });
});

// The server judges a new user against the file, at the file's max_risk.
// The page's own copy may be older; the server's reasons decide the tier.
test("the typed tier follows the server's max_risk, not the page's", async ({ page }) => {
  const reason = 'chat.allowed_users: Telegram user 5550123 can then use the chat, up to max_risk write';
  await page.route('**/api/config/chat', async route => {
    if (route.request().postDataJSON().confirm) return route.fallback();
    return route.fulfill({
      status: 400,
      contentType: 'application/json',
      body: JSON.stringify({ error: `${reason}. Send confirm=true to say that is what you meant`, confirm_reasons: [reason] }),
    });
  });
  await page.goto('/#settings/chat');
  await expect(page.getByText('Up to read.')).toBeVisible();
  await addPerson(page, 5550123);
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('alertdialog', { name: 'Let 5550123 change things on this machine?' })).toBeVisible();
});

// The demo's list with an ID above 2^53 added, written into the response by
// hand: JSON.stringify would round it before the page saw it.
async function withLongID(page, { editable = true } = {}) {
  await page.route('**/api/config', async route => {
    if (route.request().method() !== 'GET') return route.fallback();
    const res = await route.fetch();
    let text = (await res.text())
      .replace('"allowed_users":[123456789]', '"allowed_users":[123456789,9007199254740993]')
      .replace('"allowed_users_text":["123456789"]', '"allowed_users_text":["123456789","9007199254740993"]');
    // Every "editable", the page's own and the ones inside sections.
    if (!editable) text = text.replaceAll('"editable":true', '"editable":false');
    await route.fulfill({ status: 200, contentType: 'application/json', body: text });
  });
}

test.describe('an ID too long for the page', () => {
  test('keeps the list read-only, and shows the ID exactly', async ({ page }) => {
    await withLongID(page);
    await page.goto('/#settings/chat');
    await expect(page.getByText(/longer than this page can hold exactly/)).toBeVisible();
    await expect(page.getByPlaceholder('Telegram user ID')).toHaveCount(0);
    await expect(page.getByRole('list', { name: 'Telegram user IDs' })).toHaveCount(0);
    await expect(page.locator('.chat').getByText('123456789, 9007199254740993')).toBeVisible();
  });

  test('is shown exactly on a read-only page', async ({ page }) => {
    await withLongID(page, { editable: false });
    await page.goto('/#settings/chat');
    const pane = page.locator('.chat');
    await expect(pane.getByText('123456789, 9007199254740993')).toBeVisible();
    await expect(pane.locator('input')).toHaveCount(0);
    await expect(pane.getByText(/longer than this page can hold exactly/)).toHaveCount(0);
    await expect(pane.getByText(/9007199254740992/)).toHaveCount(0);
  });
});

// Untouched, the section says what the server decided. Edited, an address
// a browser reads as an IP and Go does not counts as hosted, as Go has it.
test("whether the model is local is the server's answer, and an edit is judged the way Go reads it", async ({ page }) => {
  await configWith(page, body => {
    body.chat.model = { ...body.chat.model, base_url: 'http://ollama.lan:11434/v1', is_local: true };
  });
  await page.goto('/#settings/chat');
  await expect(page.getByText(/^Counts as local/)).toBeVisible();
  await page.getByLabel('Address').fill('http://127.1:11434/v1');
  await expect(page.getByText(/^Counts as hosted/)).toBeVisible();
  await page.getByLabel('Address').fill('http://127.0.0.1:11434/v1');
  await expect(page.getByText(/^Counts as local/)).toBeVisible();
  // Go refuses a backslash before the "@", so to the server this has no
  // host at all, and it is hosted here too.
  await page.getByLabel('Address').fill('http://evil.com\\@127.0.0.1:11434/v1');
  await expect(page.getByText(/^Counts as hosted/)).toBeVisible();
});

test('declining a confirm puts focus back on Save', async ({ page }) => {
  await page.goto('/#settings/chat');
  await addPerson(page, 5550123);
  await dock(page).getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('alertdialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  await expect(dock(page).getByRole('button', { name: 'Save' })).toBeFocused();
});

test('a provider is named by its label, with the line under it as its description', async ({ page }) => {
  await page.goto('/#settings/chat');
  const openai = page.getByRole('radio', { name: 'OpenAI', exact: true });
  await expect(openai).toHaveAccessibleName('OpenAI');
  await expect(openai).toHaveAccessibleDescription('Hosted by OpenAI.');
  // The one in the file says so once another is picked.
  await openai.click();
  const was = page.getByRole('radio', { name: 'Another OpenAI-style server', exact: true });
  await expect(was).toHaveAccessibleDescription(/^Was Such as Ollama/);
});

test('the arrow keys move between the options of a group', async ({ page }) => {
  await page.goto('/#settings/chat');
  await page.getByRole('radio', { name: 'Another OpenAI-style server', exact: true }).focus();
  await page.keyboard.press('ArrowUp');
  await expect(page.getByRole('radio', { name: 'OpenAI', exact: true })).toBeFocused();
  await expect(page.getByRole('radio', { name: 'OpenAI', exact: true })).toHaveAttribute('aria-checked', 'true');

  await page.getByRole('radio', { name: 'Automatic' }).focus();
  await page.keyboard.press('ArrowRight');
  await expect(page.getByRole('radio', { name: 'Yes', exact: true })).toBeFocused();
  await expect(page.getByRole('radio', { name: 'Yes', exact: true })).toHaveAttribute('aria-checked', 'true');
});

test('every control in the section is a 44px target on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await configWith(page, body => {
    body.chat.model = { ...KEYED_MODEL };
  });
  await page.goto('/#settings/chat');
  await expect(page.getByRole('heading', { name: 'Chat', exact: true })).toBeVisible();
  const small = await page
    .locator('form.chat button, form.chat input')
    .evaluateAll(els => els.filter(e => e.offsetParent && e.getBoundingClientRect().height < 44).map(e => e.innerText || e.placeholder || e.type));
  expect(small).toEqual([]);
});
