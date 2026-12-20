import { describe, expect, it } from 'vitest';
import {
  backupBody,
  backupSummary,
  certificatesSummary,
  fingerprintGroups,
  fingerprintTail,
  folderName,
  imageUpdatesSummary,
  insecureInUse,
  keepsWords,
  moveLead,
  retentionOn,
  shortFingerprint,
  splitSize,
  tlsBody,
  tlsMode,
  tlsOverridden,
  tlsValues,
  trustPrompt,
} from './checks.js';

const FP = '8A3F910C5BE27D44A1096F3CD822B75E10C49BE3567A2FD1880E63B94E9AC271';
const FP_COLONS = FP.match(/.{2}/g).join(':').toLowerCase();

describe('backup', () => {
  it('reads retention as on only when something would be deleted', () => {
    expect(retentionOn({ max_archives: 0, max_bytes: '' })).toBe(false);
    expect(retentionOn({ max_archives: 14, max_bytes: '' })).toBe(true);
    expect(retentionOn({ max_archives: 0, max_bytes: '20GB' })).toBe(true);
    expect(retentionOn(undefined)).toBe(false);
  });

  it('says what is kept in a few words', () => {
    expect(keepsWords({ max_archives: 14 })).toBe('keeps 14');
    expect(keepsWords({ max_archives: 14, max_bytes: '20GB' })).toBe('keeps 14 or 20GB');
    expect(keepsWords({ max_archives: 0, max_bytes: '20GB' })).toBe('keeps up to 20GB');
    expect(keepsWords({ max_archives: 0, max_bytes: '' })).toBe('keeps everything');
    expect(backupSummary({ path: '/mnt/nas/backups', retention: { max_archives: 14 } })).toBe('/mnt/nas/backups · keeps 14');
  });

  it('sends only the changed keys, retention nested', () => {
    expect(backupBody({ 'backup.dir': '/srv/b' })).toEqual({ dir: '/srv/b' });
    expect(backupBody({ 'backup.retention.max_archives': 0 })).toEqual({ retention: { max_archives: 0 } });
    expect(backupBody({ 'backup.retention.max_bytes': '', 'backup.dir': '' })).toEqual({ dir: '', retention: { max_bytes: '' } });
  });

  it('reads a size cap only in the units it offers', () => {
    expect(splitSize('20GB')).toEqual({ n: 20, unit: 'GB' });
    expect(splitSize('1.5tb')).toEqual({ n: 1.5, unit: 'TB' });
    expect(splitSize('500MiB')).toBeNull();
    expect(splitSize('')).toBeNull();
  });

  it('asks for the new folder by its last name, and leads with what is deleted', () => {
    expect(folderName('/mnt/usb/hb-archive/')).toBe('hb-archive');
    expect(folderName('')).toBe('default');
    expect(moveLead('/mnt/usb/hb-archive', { max_archives: 14 })).toBe(
      'The next backup deletes the oldest archives in /mnt/usb/hb-archive beyond the newest 14.'
    );
    expect(moveLead('', { max_archives: 0, max_bytes: '20GB' })).toBe(
      'The next backup deletes the oldest archives in the default folder beyond 20GB in all.'
    );
  });
});

describe('doctor', () => {
  it('counts listed hosts and says Proxmox endpoints are read too', () => {
    expect(certificatesSummary({ doctor: { certificates: ['a:443', 'b'] } })).toBe('2 hosts');
    expect(certificatesSummary({ doctor: { certificates: [] }, proxmox: [{ name: 'pve' }] })).toBe(
      'None listed · the Proxmox endpoint too'
    );
    expect(certificatesSummary({ doctor: { certificates: ['a'] }, proxmox: [{}, {}] })).toBe('1 host · 2 Proxmox endpoints too');
  });

  it('says the image check in plain words from what doctor uses', () => {
    expect(imageUpdatesSummary({ image_updates: { enabled: true, cache_ttl: '', cache_ttl_effective: '6h' } })).toBe(
      'On · asks again after 6 hours'
    );
    expect(imageUpdatesSummary({ image_updates: { enabled: true, cache_ttl: '48h', cache_ttl_effective: '48h' } })).toBe(
      'On · asks again after 2 days'
    );
    expect(imageUpdatesSummary({ image_updates: { enabled: false } })).toBe('Off');
  });
});

describe('proxmox TLS', () => {
  it('applies them in the order the client checks them', () => {
    expect(tlsMode({ fingerprint: FP, ca_file: '/ca.pem', insecure: true })).toBe('pin');
    expect(tlsMode({ ca_file: '/ca.pem', insecure: true })).toBe('ca');
    expect(tlsMode({ insecure: true })).toBe('skip');
    expect(tlsMode({})).toBe('system');
  });

  it('says which settings are set and not used', () => {
    expect(tlsOverridden({ fingerprint: FP, insecure: true })).toEqual({
      insecure: 'Set, but the pin is used instead while one is set.',
    });
    expect(tlsOverridden({ fingerprint: FP, ca_file: '/ca.pem' })).toEqual({ ca_file: 'Set, but not used while a pin is set.' });
    expect(tlsOverridden({ ca_file: '/ca.pem', insecure: true }).insecure).toMatch(/CA file is used instead/);
    expect(tlsOverridden({ insecure: true })).toEqual({});
  });

  it('warns on the row only where nothing is checked', () => {
    expect(insecureInUse({ insecure: true })).toBe(true);
    expect(insecureInUse({ insecure: true, fingerprint: FP })).toBe(false);
    expect(insecureInUse({ insecure: false })).toBe(false);
  });

  it('shows a fingerprint in groups and asks for its last 8', () => {
    expect(fingerprintGroups(FP_COLONS)).toEqual([
      '8A 3F 91 0C',
      '5B E2 7D 44',
      'A1 09 6F 3C',
      'D8 22 B7 5E',
      '10 C4 9B E3',
      '56 7A 2F D1',
      '88 0E 63 B9',
      '4E 9A C2 71',
    ]);
    expect(fingerprintTail(FP_COLONS)).toBe('4E9AC271');
    expect(shortFingerprint(FP)).toBe('8A:3F:91:0C … 4E:9A:C2:71');
  });

  it('sends only the keys that changed, per endpoint', () => {
    expect(
      tlsBody({
        'proxmox[pve].fingerprint': ` ${FP} `,
        'proxmox[pve].insecure': false,
        'proxmox[lab].timeout': '30s',
      })
    ).toEqual([
      { name: 'pve', fingerprint: FP, insecure: false },
      { name: 'lab', timeout: '30s' },
    ]);
  });

  it('types the pin tail for a new pin, and the endpoint name otherwise', () => {
    const base = tlsValues([{ name: 'pve', fingerprint: '', ca_file: '', insecure: false, timeout: '' }]);
    expect(trustPrompt({ 'proxmox[pve].fingerprint': FP_COLONS }, base)).toMatchObject({ kind: 'pin', type: '4E9AC271' });
    expect(trustPrompt({ 'proxmox[pve].insecure': true }, base)).toMatchObject({ kind: 'name', type: 'pve' });
    expect(trustPrompt({ 'proxmox[pve].ca_file': '/etc/ca.pem' }, base)).toMatchObject({ kind: 'name', type: 'pve' });
    expect(trustPrompt({ 'proxmox[pve].timeout': '30s' }, base)).toBeNull();

    // Clearing a pin while skip stays on is a name question about skip.
    const pinned = tlsValues([{ name: 'pve', fingerprint: FP, insecure: true }]);
    const p = trustPrompt({ 'proxmox[pve].fingerprint': '' }, pinned);
    expect(p).toMatchObject({ kind: 'name', type: 'pve' });
    expect(tlsMode(p.tls)).toBe('skip');
  });
});
