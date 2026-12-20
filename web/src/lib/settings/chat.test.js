import { describe, expect, it } from 'vitest';
import {
  chatBadge,
  chatBody,
  chatSummary,
  chatValues,
  isLocalAddress,
  isLocalModel,
  keyMustResend,
  modelLabel,
  newUsers,
  parseUserID,
  riskWords,
  typedConfirm,
} from './chat.js';

// These follow config.LocalAddress and ChatModelConfig.IsLocal: the UI says
// "counts as local" only where the server would.
describe('local or hosted', () => {
  it('reads an address the way config.LocalAddress does', () => {
    for (const url of [
      'http://localhost:11434/v1',
      'http://127.0.0.1:11434/v1',
      'http://127.8.9.1/',
      'http://10.0.0.5/v1',
      'http://172.16.0.1/',
      'http://172.31.255.1/',
      'http://192.168.0.30:11434/v1',
      'http://169.254.1.1/',
      'http://[::1]:8080/',
      'http://[fd00::1]/',
      'http://[fe80::1]/',
      'http://[::ffff:192.168.1.2]/',
    ]) {
      expect(isLocalAddress(url), url).toBe(true);
    }
    for (const url of [
      'https://api.openai.com/v1',
      'http://172.32.0.1/',
      'http://8.8.8.8/',
      'http://ollama.lan:11434/v1',
      'http://[2001:db8::1]/',
      'http://[::ffff:8.8.8.8]/',
      'not a url',
      '',
    ]) {
      expect(isLocalAddress(url), url).toBe(false);
    }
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
  // the form asks for the key before sending rather than after a 400.
  it('asks for the saved key again when the provider or address moves', () => {
    const base = chatValues(config);
    expect(keyMustResend(true, base, { ...base })).toBe(false);
    expect(keyMustResend(true, base, { ...base, 'chat.model.provider': 'openai' })).toBe(true);
    expect(keyMustResend(true, base, { ...base, 'chat.model.base_url': 'https://proxy.example.com' })).toBe(true);
    expect(keyMustResend(true, base, { ...base, 'chat.model.provider': 'openai', 'chat.model.api_key': { value: 'k' } })).toBe(false);
    expect(keyMustResend(true, base, { ...base, 'chat.model.provider': 'openai', 'chat.model.api_key': { clear: true } })).toBe(false);
    expect(keyMustResend(false, base, { ...base, 'chat.model.provider': 'openai' })).toBe(false);
    expect(keyMustResend(true, base, { ...base, 'chat.model.model': 'claude-opus-4-1' })).toBe(false);
    expect(keyMustResend(true, base, { ...base, 'chat.model.remove': true, 'chat.model.provider': 'openai' })).toBe(false);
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
  // back; at read, the plain sheet asks.
  it('asks for the ID to be typed only when max_risk is above read', () => {
    const base = { 'chat.allowed_users': [1] };
    const reasons = ['chat.allowed_users: Telegram user 5550123 can then use the chat, up to max_risk write'];
    const typed = typedConfirm({ 'chat.allowed_users': [1, 5550123] }, reasons, base, 'write');
    expect(typed).toMatchObject({
      name: '5550123',
      title: 'Let 5550123 change things on this machine?',
      keepLabel: "Don't add",
      confirmLabel: 'Add and save',
      reasons,
    });
    expect(typed.final).toMatch(/restarting a container/);
    expect(typed.what).toMatch(/can't check who a Telegram ID belongs to/);
    expect(typed.what).toMatch(/@userinfobot/);

    expect(typedConfirm({ 'chat.allowed_users': [1, 5550123] }, reasons, base, 'read')).toBeNull();
    expect(typedConfirm({ 'chat.allowed_users': [] }, reasons, base, 'write')).toBeNull();
    expect(typedConfirm({ 'chat.model.provider': 'openai' }, reasons, base, 'write')).toBeNull();
    expect(typedConfirm({ 'chat.allowed_users': [1, 7, 8] }, reasons, base, 'destructive').name).toBe('7,8');
  });
});
