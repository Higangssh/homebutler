import { describe, expect, it } from 'vitest';
import {
  blankRule,
  checkRule,
  ruleKey,
  ruleLine,
  ruleOf,
  rulePatch,
  rulePatches,
  ruleTitle,
  ruleValues,
  rulesSummary,
  takenNames,
} from './rules.js';
import { watchBody, watchSummary } from './watchSettings.js';

const DISK = { name: 'disk-full', metric: 'disk', threshold: 85, action: 'notify' };
const DOWN = { name: 'container-down', metric: 'container', watch: ['vaultwarden', 'uptime-kuma'], action: 'restart', cooldown: '5m' };
const EXEC = { name: 'prune-on-full', metric: 'disk', threshold: 95, action: 'exec', locked: true, lock_reason: 'Runs a command.' };

const rules = (list, extra = {}) => ({ alert_rules: { source: 'config', path: '/c.yaml', editable: true, rules: list, ...extra } });

describe('what the form edits', () => {
  it('holds every rule the dashboard may change, and no locked one', () => {
    const values = ruleValues(rules([DISK, DOWN, EXEC]).alert_rules);
    expect(Object.keys(values)).toEqual(['alerts.rules[disk-full]', 'alerts.rules[container-down]']);
    expect(values[ruleKey('container-down')]).toEqual({
      name: 'container-down',
      metric: 'container',
      threshold: null,
      watch: ['vaultwarden', 'uptime-kuma'],
      kind: '',
      action: 'restart',
      cooldown: '5m',
    });
  });

  // The old alerts.yaml, or a rules list written with an alias: shown, and
  // nothing in it is ever sent.
  it('holds nothing from a file it cannot write', () => {
    expect(ruleValues(rules([DISK], { source: 'legacy' }).alert_rules)).toEqual({});
    expect(ruleValues(rules([DISK], { editable: false }).alert_rules)).toEqual({});
  });
});

describe('what a save sends', () => {
  it('sends only the fields that changed, under the name in the file', () => {
    const base = ruleOf(DOWN);
    expect(rulePatch({ ...base, cooldown: '10m' }, base)).toEqual({ name: 'container-down', cooldown: '10m' });
    expect(rulePatch({ ...base, name: 'web-down', watch: ['nginx'] }, base)).toEqual({
      name: 'container-down',
      rename: 'web-down',
      watch: ['nginx'],
    });
    expect(rulePatch({ ...base }, base)).toBeNull();
  });

  // "" takes an optional key out of the file.
  it('removes a cooldown or a kind by sending it empty', () => {
    const base = ruleOf({ ...DOWN, kind: 'systemd' });
    expect(rulePatch({ ...base, cooldown: '', kind: '' }, base)).toEqual({ name: 'container-down', kind: '', cooldown: '' });
  });

  it('sends a new rule whole, with only what its metric and action use', () => {
    const cpu = { ...blankRule(), name: 'cpu-high', metric: 'cpu', threshold: 90, action: 'notify', watch: ['left-over'] };
    expect(rulePatch(cpu, undefined)).toEqual({ name: 'cpu-high', metric: 'cpu', threshold: 90, action: 'notify' });

    const down = { ...blankRule(), name: 'web-down', metric: 'container', threshold: 90, watch: ['nginx'], kind: 'docker', action: 'restart', cooldown: '5m' };
    expect(rulePatch(down, undefined)).toEqual({
      name: 'web-down',
      metric: 'container',
      watch: ['nginx'],
      kind: 'docker',
      action: 'restart',
      cooldown: '5m',
    });
  });

  // Never exec, never timeout: there is no field for either, and a patch is
  // built only from the keys the form has.
  it('has no way to send a command', () => {
    const base = ruleOf(DISK);
    const p = rulePatch({ ...base, action: 'restart', exec: 'rm -rf /', timeout: '1s' }, base);
    expect(p).toEqual({ name: 'disk-full', action: 'restart' });
  });

  it('sends a deletion as remove', () => {
    const base = { [ruleKey('disk-full')]: ruleOf(DISK), [ruleKey('container-down')]: ruleOf(DOWN) };
    const changes = {
      [ruleKey('disk-full')]: { ...ruleOf(DISK), remove: true },
      'new-rule-1': { ...blankRule(), name: 'mem', metric: 'memory', threshold: 80, action: 'notify' },
    };
    expect(rulePatches(changes, base)).toEqual([
      { name: 'disk-full', remove: true },
      { name: 'mem', metric: 'memory', threshold: 80, action: 'notify' },
    ]);
  });

  // After a 409, a rule the file no longer has is not in base. Its draft is
  // not a new rule, and sending it whole would add it back.
  it('never turns an edit to a rule the file has lost into an addition', () => {
    const changes = {
      [ruleKey('mem-high')]: { ...ruleOf(DISK), name: 'mem-high', threshold: 50 },
      [ruleKey('gone')]: { ...ruleOf(DISK), name: 'gone', remove: true },
    };
    expect(rulePatches(changes, {})).toEqual([]);
  });

  // A rule added and then removed before saving was never in the file.
  it('sends nothing for a new rule marked removed', () => {
    expect(rulePatch({ ...blankRule(), name: 'x', remove: true }, undefined)).toBeNull();
  });
});

describe('a rule in words', () => {
  it('says what it checks', () => {
    expect(ruleTitle(DISK)).toBe('A disk 85% full or more');
    expect(ruleTitle({ metric: 'cpu', threshold: 90 })).toBe('CPU at 90% or more');
    expect(ruleTitle(DOWN)).toBe('vaultwarden or uptime-kuma is down');
    expect(ruleTitle({ metric: 'container', watch: ['nginx'] })).toBe('nginx is down');
    expect(ruleTitle({ metric: 'container', watch: ['a', 'b', 'c', 'd'] })).toBe('a, b or 2 more is down');
  });

  it('says what it does and how often', () => {
    expect(ruleLine(DISK)).toBe('disk-full · Message me · repeats every check');
    expect(ruleLine(DOWN)).toBe('container-down · Restart them · no repeat within 5 min');
    expect(ruleLine({ name: 'hot', metric: 'cpu', action: 'restart', watch: ['plex'], cooldown: '1h' })).toBe(
      'hot · Restart plex · no repeat within 1 hour'
    );
    expect(ruleLine(EXEC)).toBe('prune-on-full · Runs a command');
  });

  it('sums up the list for the row', () => {
    expect(rulesSummary(rules([DISK, DOWN, EXEC]))).toBe('3 rules · 1 locked');
    expect(rulesSummary(rules([DISK]))).toBe('1 rule');
    expect(rulesSummary(rules([]))).toBe('None');
    expect(rulesSummary(rules([DISK, DOWN], { source: 'legacy' }))).toBe('2 rules in alerts.yaml · read-only');
  });
});

describe('a rule the browser stops before sending', () => {
  it('needs a name it can use, what to check, and what to do', () => {
    expect(checkRule(blankRule())).toEqual({
      name: 'Give it a name.',
      metric: 'Pick what to check.',
      action: 'Pick what to do.',
    });
    expect(checkRule({ ...ruleOf(DISK), name: '-x' }, [], 'disk-full').name).toMatch(/not starting with -/);
  });

  // A name written by hand is the rule's name; it is only held to the
  // dashboard's characters once someone changes it.
  it('lets a hand-written name stand until it is changed', () => {
    const spaced = { ...ruleOf(DISK), name: 'disk warn two' };
    expect(checkRule(spaced, [], 'disk warn two')).toEqual({});
    expect(checkRule({ ...spaced, name: 'disk warn 3' }, [], 'disk warn two').name).toMatch(/Use letters/);
  });

  it('needs a percentage for cpu, memory and disk', () => {
    expect(checkRule({ ...ruleOf(DISK), threshold: 0 }, [], 'disk-full').threshold).toBeTruthy();
    expect(checkRule({ ...ruleOf(DISK), threshold: 101 }, [], 'disk-full').threshold).toBeTruthy();
    expect(checkRule({ ...ruleOf(DISK), threshold: null }, [], 'disk-full').threshold).toBeTruthy();
    expect(checkRule(ruleOf(DISK), [], 'disk-full')).toEqual({});
  });

  it('needs something to check or restart', () => {
    expect(checkRule({ ...ruleOf(DOWN), watch: [] }, [], 'container-down').watch).toBe('Name at least one Docker container to check.');
    expect(checkRule({ ...ruleOf(DOWN), kind: 'systemd', watch: [] }, [], 'container-down').watch).toBe(
      'Name at least one systemd service to check.'
    );
    expect(checkRule({ ...ruleOf(DISK), action: 'restart', kind: 'pm2' }, [], 'disk-full').watch).toBe('Pick at least one pm2 app to restart.');
  });
});

// The server reads a request against the file as it was: a name is taken
// until the save that frees it has gone through.
describe('names that are taken', () => {
  const row = (key, rule, base = rule) => ({ key, rule, base });
  const disk = row(ruleKey('disk-full'), ruleOf(DISK));
  const down = row(ruleKey('container-down'), ruleOf(DOWN));
  const fresh = row('new-rule-1', { ...blankRule(), name: 'disk-full', metric: 'cpu', threshold: 90, action: 'notify' }, null);

  it('by another rule in the file', () => {
    const problems = checkRule(fresh.rule, takenNames([disk, down, fresh], fresh), '');
    expect(problems.name).toBe('There is already a rule called disk-full.');
  });

  it('by a rule staged for deletion, until the deletion is saved', () => {
    const gone = { ...disk, rule: { ...disk.rule, remove: true } };
    expect(checkRule(fresh.rule, takenNames([gone, down, fresh], fresh), '').name).toBe(
      'disk-full is still in the file until you save its deletion. Save that first, then use the name.'
    );
    const renamed = { ...down, rule: { ...down.rule, name: 'disk-full' } };
    expect(checkRule(renamed.rule, takenNames([gone, renamed], renamed), 'container-down').name).toMatch(/until you save its deletion/);
  });

  it('by a rule being renamed away, so two names cannot be swapped in one save', () => {
    const a = { ...disk, rule: { ...disk.rule, name: 'container-down' } };
    const b = { ...down, rule: { ...down.rule, name: 'disk-full' } };
    expect(checkRule(a.rule, takenNames([a, b], a), 'disk-full').name).toMatch(/until its rename is saved/);
  });

  it('by a name another rule is being given', () => {
    const a = { ...disk, rule: { ...disk.rule, name: 'web' } };
    const fresh2 = row('new-rule-2', { ...fresh.rule, name: 'web' }, null);
    expect(checkRule(fresh2.rule, takenNames([a, fresh2], fresh2), '').name).toBe('Another rule is being given the name web.');
  });

  it('not by its own name', () => {
    expect(checkRule(disk.rule, takenNames([disk, down], disk), 'disk-full')).toEqual({});
  });
});

describe('the watch section', () => {
  it('nests the changed keys the way the request takes them', () => {
    expect(
      watchBody({ 'watch.notify.cooldown': '15m', 'watch.flapping.short_threshold': 4, 'watch.retention.max_incidents': -1 })
    ).toEqual({ notify: { cooldown: '15m' }, flapping: { short_threshold: 4 }, retention: { max_incidents: -1 } });
  });

  it('says what it sends in the row', () => {
    const watch = (notify) => ({ watch: { notify } });
    expect(watchSummary(watch({ enabled: true, notify_on: 'flapping', cooldown: '' }))).toBe(
      'Only restart loops · no repeat within 5 min'
    );
    expect(watchSummary(watch({ enabled: true, notify_on: 'all', cooldown: '1h' }))).toBe(
      'Every restart, loops included · no repeat within 1 hour'
    );
    expect(watchSummary(watch({ enabled: false, notify_on: 'all' }))).toBe('Messages off');
    expect(watchSummary(watch({ enabled: true, notify_on: 'off' }))).toBe('Nothing is sent');
  });
});
