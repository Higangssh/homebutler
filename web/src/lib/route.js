// Where the dashboard is, read from the URL hash: `#report`, `#settings`,
// `#settings/thresholds`. Keeping it in the hash is what makes reload and the
// browser's Back button land on the same tab and the same settings section.
//
// The settings tab used to be called Config. Links to `#config` and
// `#config/<section>` were never written by this page, but somebody may have
// bookmarked one by hand; they open Settings rather than the dashboard.

export const TABS = ['dashboard', 'report', 'watch', 'apps', 'backup', 'settings'];

// parseHash turns a hash into { tab, section, redirect }. redirect is the hash
// the address bar should be corrected to, or '' when it is already right.
export function parseHash(hash) {
  const raw = String(hash || '').replace(/^#\/?/, '');
  let [tab = '', section = ''] = raw.split('/');
  let redirect = '';
  if (tab === 'config') {
    tab = 'settings';
    redirect = section ? `#settings/${section}` : '#settings';
  }
  if (!TABS.includes(tab)) return { tab: 'dashboard', section: '', redirect: raw ? '#dashboard' : '' };
  if (tab !== 'settings') section = '';
  return { tab, section, redirect };
}

export function hashFor(tab, section = '') {
  return section ? `#${tab}/${section}` : `#${tab}`;
}
