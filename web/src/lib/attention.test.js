import { describe, expect, it } from 'vitest';
import { attention } from './attention.js';

const now = Date.parse('2026-11-28T12:00:00Z');
const current = (name) => ({ name, status: 'current' });
const ok = { status: 'ok', current: 10, threshold: 90 };
const quiet = { cpu: ok, memory: ok, disks: [{ mount: '/', ...ok }] };

describe('what the summary at the top of the dashboard counts', () => {
  // An all-clear printed before the first answer is the one thing this list
  // must never say.
  it('is not ready until the servers and the thresholds have answered', () => {
    expect(attention({ overview: undefined, alerts: undefined }, now).ready).toBe(false);
    expect(attention({ overview: { servers: [] }, alerts: undefined }, now).ready).toBe(false);
    expect(attention({ overview: { servers: [] }, alerts: quiet }, now).ready).toBe(true);
  });

  it('lists nothing when nothing is wrong, rather than inventing something', () => {
    const { items, ready } = attention({ overview: { servers: [current('a'), current('b')] }, alerts: quiet }, now);
    expect(ready).toBe(true);
    expect(items).toEqual([]);
  });

  it('lists each server that is not current, in its own words, worst first', () => {
    const { items } = attention(
      {
        overview: {
          servers: [
            current('fine'),
            { name: 'media', status: 'stale', updated_at: '2026-11-28T11:54:00Z', failure_class: 'unreachable', message: 'did not answer' },
            { name: 'nas', status: 'unavailable', failure_class: 'authentication', message: 'refused' },
            { name: 'vpn', status: 'unavailable', failure_class: 'host_key', message: 'key changed' },
          ],
        },
        alerts: quiet,
      },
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
      {
        overview: {
          servers: [
            { name: 'vpn', status: 'unavailable', failure_class: 'host_key' },
            { name: 'nas', status: 'unavailable', failure_class: 'authentication' },
          ],
        },
        alerts: quiet,
      },
      now
    );
    expect(items.find((i) => i.title.startsWith('vpn')).command).toBe('homebutler trust vpn');
    expect(items.find((i) => i.title.startsWith('nas')).command).toBeUndefined();
  });

  it('lists a threshold at warning or critical and nothing at ok', () => {
    const { items } = attention(
      {
        overview: { servers: [] },
        alerts: {
          cpu: { status: 'critical', current: 97, threshold: 90 },
          memory: ok,
          disks: [{ mount: '/mnt/data', status: 'warning', current: 87, threshold: 90 }, { mount: '/', ...ok }],
        },
        alertsServer: 'homelab',
      },
      now
    );
    expect(items.map((i) => [i.tone, i.title])).toEqual([
      ['bad', 'CPU on homelab is at 97%'],
      ['warn', '/mnt/data on homelab is 87% full'],
    ]);
  });

  // The dashboard cannot tell a container stopped on purpose from one that
  // died; the Report tab judges that against a snapshot.
  it('does not list a stopped container', () => {
    const { items } = attention(
      {
        overview: { servers: [] },
        alerts: quiet,
        docker: { available: true, containers: [{ name: 'backup', state: 'exited' }] },
      },
      now
    );
    expect(items).toEqual([]);
  });

  it('says when a source could not be read instead of counting it as fine', () => {
    const { items, ready } = attention({ overviewError: 'boom', alertsError: 'nope' }, now);
    expect(ready).toBe(true);
    expect(items.map((i) => i.title)).toEqual([
      'The server list could not be read',
      'The alert thresholds could not be checked',
    ]);
  });

  it('lists a Proxmox endpoint that is not current and a node that is offline', () => {
    const { items } = attention(
      {
        overview: { servers: [] },
        alerts: quiet,
        proxmox: {
          configured: true,
          endpoint: 'pve',
          data: { status: 'stale', resources: { nodes: [{ name: 'pve1', status: 'online' }, { name: 'pve2', status: 'offline' }] } },
        },
      },
      now
    );
    expect(items.map((i) => i.title)).toEqual([
      'Proxmox node pve2 is offline',
      'Proxmox pve has not answered since its last reading',
    ]);
  });

  it('says nothing about Proxmox when it is not configured', () => {
    const { items } = attention({ overview: { servers: [] }, alerts: quiet, proxmox: { configured: false } }, now);
    expect(items).toEqual([]);
  });
});
