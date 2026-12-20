import { describe, expect, it } from 'vitest';
import { parseHash } from '../route.js';
import { format, split, toSeconds, words } from './duration.js';
import { confirmReasons, errorKey, fieldFor } from './form.svelte.js';
import { fromConfig, isPending, restartHow, serverRestartPending } from './restart.svelte.js';
import { attentionItems } from './attention.js';
import { GROUPS, SECTIONS, names, sectionFor } from './registry.js';

describe('the hash', () => {
  it('opens a settings section', () => {
    expect(parseHash('#settings/servers')).toEqual({ tab: 'settings', section: 'servers', redirect: '' });
  });

  // The tab used to be Config. A bookmark to it opens Settings, and the
  // address bar is corrected so the next copy of it is the new name.
  it('sends the old Config links to Settings', () => {
    expect(parseHash('#config')).toEqual({ tab: 'settings', section: '', redirect: '#settings' });
    expect(parseHash('#config/wake')).toEqual({ tab: 'settings', section: 'wake', redirect: '#settings/wake' });
  });

  it('opens the dashboard for no hash or one it does not know', () => {
    expect(parseHash('')).toEqual({ tab: 'dashboard', section: '', redirect: '' });
    expect(parseHash('#nowhere').tab).toBe('dashboard');
  });

  it('keeps a section only for Settings', () => {
    expect(parseHash('#report/servers')).toEqual({ tab: 'report', section: '', redirect: '' });
  });
});

describe('durations', () => {
  it('reads Go durations', () => {
    expect(toSeconds('5m')).toBe(300);
    expect(toSeconds('1h30m')).toBe(5400);
    expect(toSeconds('90s')).toBe(90);
    expect(toSeconds('')).toBeNull();
    expect(toSeconds('5 minutes')).toBeNull();
    expect(toSeconds('5d')).toBeNull();
  });

  it('shows a value in the largest offered unit it fits', () => {
    expect(split(86400, ['m', 'h', 'd'])).toEqual({ n: 1, unit: 'd' });
    expect(split(5400, ['m', 'h', 'd'])).toEqual({ n: 90, unit: 'm' });
    expect(split(300, ['s', 'm', 'h'])).toEqual({ n: 5, unit: 'm' });
  });

  // Go has no day unit; a day goes back to the file in hours.
  it('writes days as hours', () => {
    expect(format(2, 'd')).toBe('48h');
    expect(format(15, 'm')).toBe('15m');
  });

  it('says a duration in words', () => {
    expect(words('5m')).toBe('5 min');
    expect(words('24h')).toBe('1 day');
    expect(words('2h')).toBe('2 hours');
  });
});

describe('what a refused save says', () => {
  it('reads the reasons out of a confirm refusal', () => {
    const msg =
      'adds Telegram user 5550123, who can then use the chat; changes the model provider. Send confirm=true to say that is what you meant';
    expect(confirmReasons(msg)).toEqual([
      'adds Telegram user 5550123, who can then use the chat',
      'changes the model provider',
    ]);
    expect(confirmReasons('watch.notify.cooldown: not a duration')).toBeNull();
  });

  // The server lists the reasons too, and a reason can quote a path with
  // "; " in it; the list is used whenever it is there.
  it('prefers the listed reasons to splitting the sentence', () => {
    const reasons = ['backup.dir moves to /mnt/a; b', 'retention is on'];
    const msg = `${reasons.join('; ')}. Send confirm=true to say that is what you meant`;
    expect(confirmReasons(msg, reasons)).toEqual(reasons);
  });

  it('reads the whole key a refusal names', () => {
    expect(errorKey('alerts.rules[disk-full].threshold: too high')).toBe('alerts.rules[disk-full].threshold');
    expect(errorKey('refusing to save: chat.allowed_users[1]: not a user')).toBe('chat.allowed_users[1]');
    expect(errorKey('the config file could not be read')).toBe('');
  });

  // The message names the config key it is about, so the form can put it
  // beside that field. The longest key wins, and a key is only matched whole.
  it('finds the field an error is about', () => {
    const keys = ['alerts.cpu', 'alerts.rules', 'chat.allowed_users'];
    expect(fieldFor('alerts.cpu: must be between 1 and 100', keys)).toBe('alerts.cpu');
    expect(fieldFor('refusing to save: alerts.cpu: too high', keys)).toBe('alerts.cpu');
    expect(fieldFor('alerts.rules[disk-full].threshold: too high', keys)).toBe('alerts.rules');
    expect(fieldFor('chat.allowed_users[1]: not a user', keys)).toBe('chat.allowed_users');
    expect(fieldFor('alerts.cpux: no', keys)).toBeNull();
    expect(fieldFor('the config file could not be read', keys)).toBeNull();
  });
});

describe('the pending restart', () => {
  it('reads the server answer from one place, and nothing else counts as one', () => {
    expect(serverRestartPending({ restart_pending: true })).toBe(true);
    expect(serverRestartPending({ restart_pending: false })).toBe(false);
    expect(serverRestartPending({ restart_pending: null })).toBeNull();
    expect(serverRestartPending({ restart_pending: 'yes' })).toBeNull();
    expect(serverRestartPending({ alerts: {} })).toBeNull();
    expect(serverRestartPending(null)).toBeNull();
  });

  // A file edited by hand after watch started has no record in this
  // browser, and is still not running.
  it('takes the server at its word with no record of a save here', () => {
    fromConfig({ restart_pending: true });
    expect(isPending({ id: 'thresholds', restarts: ['watch'] })).toBe(true);
    expect(isPending({ id: 'wake', restarts: [] })).toBe(false);
    fromConfig({ restart_pending: false });
    expect(isPending({ id: 'thresholds', restarts: ['watch'] })).toBe(false);
    fromConfig({});
    expect(isPending({ id: 'thresholds', restarts: ['watch'] })).toBe(false);
  });

  it('names the restart command for the installed unit only', () => {
    expect(restartHow({ installed: true, unit: '/home/pi/.config/systemd/user/dev.homebutler.watch.service' })).toEqual({
      kind: 'systemd',
      command: 'systemctl --user restart dev.homebutler.watch.service',
    });
    expect(restartHow({ installed: true, unit: '/Users/me/Library/LaunchAgents/dev.homebutler.watch.plist' })).toEqual({
      kind: 'launchd',
      command: 'launchctl kickstart -k gui/$(id -u)/dev.homebutler.watch',
    });
    expect(restartHow({ installed: false })).toEqual({ kind: 'none', command: '' });
  });
});

describe('the section list', () => {
  // The follow-ups add their own rows. Until a section exists, its row does
  // not: a row that opens onto nothing is a promise the screen cannot keep.
  it('lists only the sections that exist, and no empty group', () => {
    expect(SECTIONS.map((s) => s.id)).toEqual(['watch', 'rules', 'thresholds', 'notifications', 'chat', 'servers', 'wake', 'proxmox', 'backup', 'certificates', 'images']);
    for (const s of SECTIONS) {
      expect(GROUPS.map((g) => g.id)).toContain(s.group);
      expect(typeof s.summary).toBe('function');
      expect(s.component).toBeTruthy();
    }
  });

  it('summarises each section from the config in plain words', () => {
    const config = {
      alerts: { cpu: 90, memory: 85, disk: 90 },
      notify: [
        { channel: 'ntfy', configured: true },
        { channel: 'telegram', configured: false },
      ],
      servers: [{ name: 'a' }, { name: 'b' }, { name: 'c' }, { name: 'd' }],
      wake: [],
      proxmox: [],
    };
    const by = Object.fromEntries(SECTIONS.map((s) => [s.id, s.summary(config)]));
    expect(by.thresholds).toBe('Critical at 90% CPU, 85% memory, 90% disk');
    expect(by.notifications).toBe('ntfy');
    expect(by.servers).toBe('a, b and 2 more');
    expect(by.wake).toBe('None');
    expect(by.proxmox).toBe('Not set up');
    expect(names([], 'None')).toBe('None');
  });

  it('finds the section that owns a config key', () => {
    expect(sectionFor('notify.telegram.bot_token')).toBe('notifications');
    expect(sectionFor('alerts.cpu')).toBe('thresholds');
    expect(sectionFor('alerts.sustain')).toBe('thresholds');
    expect(sectionFor('alerts.rules[disk-full].threshold')).toBe('rules');
    expect(sectionFor('watch.notify.cooldown')).toBe('watch');
    expect(sectionFor('servers[1].host')).toBe('servers');
    expect(sectionFor('chat.allowed_users')).toBe('chat');
  });
});

describe('the attention card', () => {
  // A missing bot token is a Notifications key, but it is fixed from Chat,
  // which sends the person to Notifications and brings them back.
  it('says each chat problem, linked to Chat', () => {
    const items = attentionItems(
      {
        chat: {
          enabled: true,
          problems: [
            { severity: 'error', field: 'notify.telegram.bot_token', message: 'No bot token.', hint: 'Set one.' },
            { severity: 'error', field: 'chat.allowed_users', message: 'Nobody may use it.' },
          ],
        },
        transport_warning: 'Plain HTTP.',
      },
      (key) => sectionFor(key)
    );
    expect(items.map((i) => [i.title, i.message, i.section])).toEqual([
      ["Chat won't start", 'No bot token.', 'chat'],
      ["Chat won't start", 'Nobody may use it.', 'chat'],
      ['The token crosses the network in the clear', 'Plain HTTP.', null],
    ]);
  });

  it('is empty when nothing is wrong', () => {
    expect(attentionItems({ chat: { problems: [] }, transport_warning: '' }, () => null)).toEqual([]);
  });
});
