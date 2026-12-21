import { describe, expect, it } from 'vitest';
import {
  chatBadge,
  chatBody,
  chatSummary,
  chatValues,
  destinationMoved,
  isLocalAddress,
  isLocalModel,
  keyRequired,
  modelLabel,
  newUsers,
  parseUserID,
  riskWords,
  sameIDs,
  shownLocal,
  typedConfirm,
  unsafeIDs,
  usersText,
} from './chat.js';
import table from './local-addresses.json';

// These follow config.LocalAddress and ChatModelConfig.IsLocal: the UI says
// "counts as local" only where the server would.
describe('local or hosted', () => {
  // The same table internal/config/chat_local_table_test.go holds
  // LocalAddress to. Whatever a browser reads as an address and Go does not
  // (127.1, 0x7f.0.0.1, 2130706433, full-width digits) is hosted in both.
  it('reads an address the way config.LocalAddress does', () => {
    expect(table.length).toBeGreaterThan(40);
    for (const row of table) expect(isLocalAddress(row.url), row.url).toBe(row.local);
    for (const url of ['http://127.1/', 'http://127.0.0.1./', 'http://0177.0.0.1/', 'http://0x7f.0.0.1/', 'http://2130706433/', 'http://192.168.1/', 'http://0x0a000001/', 'http://１２７.０.０.１/']) {
      expect(table.find((r) => r.url === url), url).toEqual({ url, local: false });
    }
    expect(table.find((r) => r.url === 'http://localhost:99999/')).toEqual({ url: 'http://localhost:99999/', local: true });
  });

  // Untouched, the section says what the server decided; only an edit is
  // worked out here.
  it("shows the server's answer until the model is edited", () => {
    const base = { 'chat.model.provider': 'openai-compatible', 'chat.model.base_url': 'http://ollama.lan/v1', 'chat.model.local': null };
    expect(shownLocal({ is_local: true }, base, { ...base })).toBe(true);
    expect(shownLocal({ is_local: false }, base, { ...base, 'chat.model.base_url': 'http://127.0.0.1/' })).toBe(true);
    expect(shownLocal({ is_local: true }, base, { ...base, 'chat.model.base_url': 'http://127.1/' })).toBe(false);
    expect(shownLocal(null, base, { ...base, 'chat.model.local': true })).toBe(true);
  });

  it('counts only an openai-compatible server at a local address, unless local says otherwise', () => {
    expect(isLocalModel({ provider: 'openai-compatible', base_url: 'http://127.0.0.1:11434/v1', local: null })).toBe(true);
    expect(isLocalModel({ provider: 'openai-compatible', base_url: 'https://llm.example.com/v1', local: null })).toBe(false);
    // A proxy in front of a hosted provider is hosted, wherever it is.
    expect(isLocalModel({ provider: 'openai', base_url: 'http://127.0.0.1:8080/v1', local: null })).toBe(false);
    expect(isLocalModel({ provider: 'anthropic', base_url: '', local: true })).toBe(true);
    expect(isLocalModel({ provider: 'openai-compatible', base_url: 'http://127.0.0.1/', local: false })).toBe(false);
  });
});

describe('the Chat row', () => {
  it('says on or off, how many people, and the model in plain words', () => {
    expect(
      chatSummary({ enabled: true, allowed_users: [1, 2], model: { provider: 'anthropic', model: 'claude-haiku-4-5' } })
    ).toBe('On · 2 people · Claude Haiku');
    expect(chatSummary({ enabled: true, allowed_users: [1], model: null })).toBe('On · 1 person · Commands only');
    expect(chatSummary({ enabled: true, allowed_users: [], model: { provider: 'openai-compatible', model: 'llama3.1:8b' } })).toBe(
      'On · nobody · llama3.1:8b'
    );
    expect(chatSummary({ enabled: false, allowed_users: [1] })).toBe('Off');
    expect(chatSummary(undefined)).toBe('Off');
  });

  it("is marked when it won't start", () => {
    const problems = [{ field: 'notify.telegram.bot_token', message: 'x' }];
    expect(chatBadge({ enabled: true, problems })).toEqual({ tone: 'warn', text: "Won't start" });
    expect(chatBadge({ enabled: false, problems })).toEqual({ tone: 'warn', text: 'Needs a fix' });
    expect(chatBadge({ enabled: true, problems: [] })).toBeNull();
  });

  it('names Claude families and leaves other IDs as written', () => {
    expect(modelLabel('claude-3-5-sonnet-latest')).toBe('Claude Sonnet');
    expect(modelLabel('claude-opus-4-1')).toBe('Claude Opus');
    expect(modelLabel('claude-next')).toBe('claude-next');
    expect(modelLabel('gpt-4o-mini')).toBe('gpt-4o-mini');
  });
});

describe('what is sent', () => {
  const config = {
    chat: {
      enabled: true,
      allowed_users: [41720034],
      max_risk: 'write',
      audit_log: '',
      model: { provider: 'anthropic', model: 'claude-haiku-4-5', api_key_set: true, base_url: '', local: null },
      digest: { at: '08:00' },
    },
  };

  it('reads the values keyed by config key', () => {
    expect(chatValues(config)).toEqual({
      'chat.enabled': true,
      'chat.allowed_users': [41720034],
      'chat.audit_log': '',
      'chat.model.provider': 'anthropic',
      'chat.model.model': 'claude-haiku-4-5',
      'chat.model.base_url': '',
      'chat.model.local': null,
      'chat.digest.at': '08:00',
    });
    expect(chatValues({ chat: { enabled: false, allowed_users: [], model: null, digest: null } })['chat.digest.at']).toBeNull();
  });

  it('sends only the changes, and never max_risk', () => {
    expect(chatBody({ 'chat.enabled': false })).toEqual({ enabled: false });
    expect(chatBody({ 'chat.allowed_users': [1, 2] })).toEqual({ allowed_users: [1, 2] });
    expect(chatBody({ 'chat.audit_log': '' })).toEqual({ audit_log: '' });
    expect(chatBody({ 'chat.model.provider': 'openai', 'chat.model.api_key': { value: 'sk-1' } })).toEqual({
      model: { provider: 'openai', api_key: { value: 'sk-1' } },
    });
    expect(chatBody({ 'chat.model.local': null })).toEqual({ model: { local: null } });
    expect(chatBody({ 'chat.model.api_key': { clear: true } })).toEqual({ model: { api_key: { clear: true } } });
    expect(chatBody({ 'chat.digest.at': null })).toEqual({ digest: { remove: true } });
    expect(chatBody({ 'chat.digest.at': '07:30' })).toEqual({ digest: { at: '07:30' } });
    const all = chatBody({ 'chat.enabled': true, 'chat.model.model': 'x', 'chat.digest.at': '09:00' });
    expect(all).not.toHaveProperty('max_risk');
  });

  it('sends a removed model as a removal and nothing else about it', () => {
    expect(chatBody({ 'chat.model.remove': true, 'chat.model.model': 'x' })).toEqual({ model: { remove: true } });
  });

  // The server refuses to carry a saved key to a new provider or address;
  // the form asks for the key before sending rather than after a 400. The
  // box stays while the destination is moved, typed in or not: it went away
  // after one character, and the file got that one character as its key.
  it('asks for the saved key again when the provider or address moves, and keeps asking while it is typed', () => {
    const base = chatValues(config);
    const moved = { ...base, 'chat.model.provider': 'openai' };
    expect(destinationMoved(true, base, { ...base })).toBe(false);
    expect(destinationMoved(true, base, moved)).toBe(true);
    expect(destinationMoved(true, base, { ...base, 'chat.model.base_url': 'https://proxy.example.com' })).toBe(true);
    expect(destinationMoved(true, base, { ...moved, 'chat.model.api_key': { value: 's' } })).toBe(true);
    expect(destinationMoved(false, base, moved)).toBe(false);
    expect(destinationMoved(true, base, { ...base, 'chat.model.model': 'claude-opus-4-1' })).toBe(false);
    expect(destinationMoved(true, base, { ...moved, 'chat.model.remove': true })).toBe(false);

    expect(keyRequired(true, base, moved)).toBe(true);
    expect(keyRequired(true, base, { ...moved, 'chat.model.api_key': { value: 's' } })).toBe(false);
    expect(keyRequired(true, base, { ...moved, 'chat.model.api_key': { clear: true } })).toBe(false);
    expect(keyRequired(true, base, { ...base })).toBe(false);
  });
});

describe('adding people', () => {
  it('takes a positive whole number that is not already listed', () => {
    expect(parseUserID(' 5550123 ', [])).toEqual({ id: 5550123 });
    expect(parseUserID('5550123', [5550123]).error).toMatch(/already on the list/);
    expect(parseUserID('-100123', []).error).toMatch(/group's chat ID/);
    expect(parseUserID('0', []).error).toMatch(/positive whole number/);
    expect(parseUserID('12ab', []).error).toMatch(/positive whole number/);
    expect(parseUserID('', []).error).toMatch(/Type/);
    expect(parseUserID('99999999999999999999', []).error).toMatch(/longer/);
  });

  it('finds who is new', () => {
    expect(newUsers([1, 2], [2, 3, 4])).toEqual([3, 4]);
    expect(newUsers([1, 2], [1])).toEqual([]);
  });

  it('says what a person could do at each max_risk', () => {
    expect(riskWords('read', 'They')).toMatch(/ask about this machine\. Anything classed above read is refused/);
    expect(riskWords('write', '5550123')).toMatch(/^5550123 could ask for changes classed write.*pressing Approve\. Anything classed above write is refused\.$/);
    expect(riskWords('destructive', 'They')).toMatch(/asks a second time/);
  });

  // Above read, someone new could change the machine, so the ID is typed
  // back; at read, the plain sheet asks. Decided from the server's reasons:
  // they are judged against the file, and their IDs are never rounded.
  it('asks for the ID to be typed only when the server says someone new gets more than read', () => {
    const write = ['chat.allowed_users: Telegram user 5550123 can then use the chat, up to max_risk write'];
    const typed = typedConfirm(write, 'read');
    expect(typed).toMatchObject({
      name: '5550123',
      title: 'Let 5550123 change things on this machine?',
      keepLabel: "Don't add",
      confirmLabel: 'Add and save',
      reasons: write,
    });
    expect(typed.final).toMatch(/restarting a container/);
    expect(typed.what).toMatch(/can't check who a Telegram ID belongs to/);
    expect(typed.what).toMatch(/@userinfobot/);

    const read = ['chat.allowed_users: Telegram user 5550123 can then use the chat, up to max_risk read'];
    expect(typedConfirm(read, 'write')).toBeNull();
    expect(typedConfirm(['chat.model.provider: conversations would go to openai'], 'write')).toBeNull();

    // An ID past what a JavaScript number holds is typed as the server
    // wrote it.
    const big = ['chat.allowed_users: Telegram user 9007199254740993 can then use the chat, up to max_risk destructive'];
    expect(typedConfirm(big, 'read').name).toBe('9007199254740993');

    const two = [
      'chat.allowed_users: Telegram user 7 can then use the chat, up to max_risk write',
      'chat.allowed_users: Telegram user 8 can then use the chat, up to max_risk write',
      'chat.model.provider: conversations would go to openai',
    ];
    expect(typedConfirm(two, 'write')).toMatchObject({ name: '7,8', title: 'Let 2 people change things on this machine?' });
  });

  it('takes the IDs typed back in any order and with spaces', () => {
    expect(sameIDs('7,8', '7,8')).toBe(true);
    expect(sameIDs(' 8 , 7 ', '7,8')).toBe(true);
    expect(sameIDs('7', '7,8')).toBe(false);
    expect(sameIDs('7,8,9', '7,8')).toBe(false);
    expect(sameIDs('', '')).toBe(false);
  });

  it('finds IDs a JavaScript number cannot hold exactly', () => {
    expect(unsafeIDs([1, 2 ** 53 + 2, 5])).toEqual([2 ** 53 + 2]);
    expect(unsafeIDs([41720034])).toEqual([]);
  });

  it('shows the IDs as the server wrote them, not as rounded numbers', () => {
    const chat = JSON.parse('{"allowed_users":[1,9007199254740993],"allowed_users_text":["1","9007199254740993"]}');
    expect(chat.allowed_users[1]).toBe(9007199254740992);
    expect(usersText(chat)).toBe('1, 9007199254740993');
    expect(usersText({ allowed_users: [], allowed_users_text: [] })).toBe('');
  });
});
