// Go durations as the config file holds them ("90s", "5m", "24h", "1h30m"),
// turned into a number and a unit a person can step through, and back.
//
// Go has no day unit, so days are written as hours: 2 days is "48h". A value
// that does not divide evenly into any offered unit is shown in the largest
// unit it does divide into, which is always seconds at worst.

export const UNITS = {
  s: { seconds: 1, label: 'sec' },
  m: { seconds: 60, label: 'min' },
  h: { seconds: 3600, label: 'hours' },
  d: { seconds: 86400, label: 'days' },
};

const PART = /(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g;
const SCALE = { ns: 1e-9, us: 1e-6, µs: 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600 };

// toSeconds reads a Go duration. It answers null for anything that is not
// one, including "" (which the callers treat as "use the default").
export function toSeconds(text) {
  const s = String(text ?? '').trim();
  if (!s) return null;
  if (s === '0') return 0;
  let total = 0;
  let consumed = 0;
  for (const m of s.matchAll(PART)) {
    if (m.index !== consumed) return null;
    total += Number(m[1]) * SCALE[m[2]];
    consumed += m[0].length;
  }
  if (consumed !== s.length || consumed === 0) return null;
  return total;
}

// split picks the unit to show a number of seconds in: the largest of the
// offered units it divides into evenly.
export function split(seconds, units = ['s', 'm', 'h', 'd']) {
  if (seconds == null) return null;
  const offered = [...units].sort((a, b) => UNITS[b].seconds - UNITS[a].seconds);
  for (const u of offered) {
    const n = seconds / UNITS[u].seconds;
    if (Number.isInteger(n) && n !== 0) return { n, unit: u };
  }
  const smallest = offered[offered.length - 1];
  return { n: Math.round((seconds / UNITS[smallest].seconds) * 100) / 100, unit: smallest };
}

// format writes a number and a unit back as a Go duration.
export function format(n, unit) {
  const value = Number(n);
  if (!Number.isFinite(value)) return '';
  if (unit === 'd') return `${value * 24}h`;
  return `${value}${unit}`;
}

// words says a duration the way a summary row does: "5 min", "1 day".
export function words(text, units = ['s', 'm', 'h', 'd']) {
  const parts = split(toSeconds(text), units);
  if (!parts) return '';
  const label = { s: 'sec', m: 'min', h: parts.n === 1 ? 'hour' : 'hours', d: parts.n === 1 ? 'day' : 'days' }[parts.unit];
  return `${parts.n} ${label}`;
}
