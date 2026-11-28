import { describe, expect, it } from 'vitest';
import { attention, checkedScope } from './attention.js';
import { SOURCES } from './board.svelte.js';

const now = Date.parse('2026-11-28T12:00:00Z');
const current = (name) => ({ name, status: 'current' });
const ok = { status: 'ok', current: 10, threshold: 90 };
const quiet = { cpu: ok, memory: ok, disks: [{ mount: '/', ...ok }] };

// A board on which every source has answered, unless told otherwise.
function board({ sources = {}, ...rest } = {}) {
  const all = Object.fromEntries(Object.keys(SOURCES).map((k) => [k, { state: 'ok', error: '', server: '' }]));
  return {
    overview: { servers: [current('homelab')] },
    alerts: quiet,
    alertsServer: 'homelab',
    proxmox: { configured: false },
    ...rest,
    sources: { ...all, ...sources },
  };
}

describe('when the summary may say anything at all', () => {
  // An all-clear printed before the first answer is the one thing this list
  // must never say.
  it('is not ready while any source it counts is still out', () => {
    for (const source of Object.keys(SOURCES)) {
      const { ready } = attention(board({ sources: { [source]: { state: 'pending', error: '', server: '' } } }), now);
      expect(ready, source).toBe(false);
    }
    expect(attention(board(), now).ready).toBe(true);
  });

  it('lists nothing when every source answered and nothing is wrong', () => {
    const { items, ready } = attention(board({ overview: { servers: [current('a'), current('b')] } }), now);
    expect(ready).toBe(true);
    expect(items).toEqual([]);
  });

  // Each of these used to leave the summary at "Everything looks fine".
  it('lists a source that failed as not checked, one item per source', () => {
    for (const source of ['status', 'docker', 'ports', 'processes', 'alerts', 'proxmox', 'overview']) {
      const { items, ready } = attention(
        board({ sources: { [source]: { state: 'error', error: '500', server: source === 'proxmox' || source === 'overview' ? '' : 'homelab' } } }),
        now
      );
      expect(ready, source).toBe(true);
      expect(items.map((i) => i.title), source).toEqual([
        `Could not check ${SOURCES[source]}${source === 'proxmox' || source === 'overview' ? '' : ' on homelab'}`,
      ]);
    }
  });
});

describe('what it lists', () => {
  it('lists each server that is not current, in its own words, worst first', () => {
    const { items } = attention(
      board({
        overview: {
          servers: [
            current('fine'),
            { name: 'media', status: 'stale', updated_at: '2026-11-28T11:54:00Z', failure_class: 'unreachable', message: 'did not answer' },
            { name: 'nas', status: 'unavailable', failure_class: 'authentication', message: 'refused' },
            { name: 'vpn', status: 'unavailable', failure_class: 'host_key', message: 'key changed' },
          ],
        },
      }),
      now
    );
    expect(items.map((i) => i.title)).toEqual([
      'nas refused the credentials',
      "vpn's host key does not match",
      'media has not answered for 6m',
    ]);
    expect(items.map((i) => i.tone)).toEqual(['bad', 'bad', 'warn']);
    expect(items[0].detail).toBe('refused');
  });

  // The only next step the data carries, and the same one the server card
  // has always given. Nothing else gets a command made up for it.
  it('carries the trust command for a host key, and no command otherwise', () => {
    const { items } = attention(
      board({
        overview: {
          servers: [
            { name: 'vpn', status: 'unavailable', failure_class: 'host_key' },
            { name: 'nas', status: 'unavailable', failure_class: 'authentication' },
          ],
        },
      }),
      now
    );
    expect(items.find((i) => i.title.startsWith('vpn')).command).toBe('homebutler trust vpn');
    expect(items.find((i) => i.title.startsWith('nas')).command).toBeUndefined();
  });

  // The server not answering is why its cards failed. Saying both counts one
  // problem twice.
  it('does not list a down server a second time for the cards that failed with it', () => {
    const down = { name: 'nas', status: 'unavailable', failure_class: 'unreachable' };
    const err = { state: 'error', error: '502', server: 'nas' };
    const { items } = attention(
      board({
        overview: { servers: [down] },
        alerts: undefined,
        alertsServer: 'nas',
        sources: { alerts: err, status: err, docker: err, ports: err, processes: err },
      }),
      now
    );
    expect(items.map((i) => i.title)).toEqual(['nas is not answering']);
  });

  it('lists a threshold at warning or critical, rounded, and nothing at ok', () => {
    const { items } = attention(
      board({
        alerts: {
          cpu: { status: 'critical', current: 97.0312, threshold: 90 },
          memory: ok,
          disks: [{ mount: '/mnt/data', status: 'warning', current: 87.4567, threshold: 90 }, { mount: '/', ...ok }],
        },
      }),
      now
    );
    expect(items.map((i) => [i.tone, i.title])).toEqual([
      ['bad', 'CPU on homelab is at 97%'],
      ['warn', '/mnt/data on homelab is 87.5% full'],
    ]);
  });

  // A repeated key stops a keyed list from rendering, which left the card at
  // "Checking…" for good.
  it('gives two disks on the same mount different keys', () => {
    const hot = { mount: '/data', status: 'warning', current: 88, threshold: 90 };
    const { items } = attention(board({ alerts: { cpu: ok, memory: ok, disks: [hot, hot] } }), now);
    expect(items).toHaveLength(2);
    expect(new Set(items.map((i) => i.key)).size).toBe(2);
  });

  // The dashboard cannot tell a container stopped on purpose from one that
  // died; the Report tab judges that against a snapshot.
  it('does not list a stopped container', () => {
    const { items } = attention(board({ docker: { available: true, containers: [{ name: 'backup', state: 'exited' }] } }), now);
    expect(items).toEqual([]);
  });

  // The card shows one endpoint; the summary counts all of them.
  it('lists every Proxmox endpoint that is not current, not only the one on screen', () => {
    const { items } = attention(
      board({
        proxmox: {
          configured: true,
          endpoints: {
            pve: { data: { status: 'current', resources: { nodes: [{ name: 'pve1', status: 'online' }, { name: 'pve2', status: 'offline' }] } } },
            backup: { data: { status: 'stale' } },
            lab: { error: 'connection refused' },
          },
        },
      }),
      now
    );
    expect(items.map((i) => i.title)).toEqual([
      'Proxmox node pve2 is offline',
      'Proxmox lab could not be read',
      'Proxmox backup has not answered since its last reading',
    ]);
  });

  it('says nothing about Proxmox when it is not configured', () => {
    expect(attention(board({ proxmox: { configured: false } }), now).items).toEqual([]);
  });
});

describe('the scope an all-clear names', () => {
  it('says where the thresholds were read', () => {
    expect(checkedScope(board({ overview: { servers: [current('a'), current('b')] } }))).toBe(
      '2 servers and the alert thresholds on homelab'
    );
  });
});
