// Bake the images homebutler.dev shows: four captures of the dashboard, the
// butler, and the icons made from his mark. The files written here are the
// originals, and the site copies them. assets/README.md says how to run it.
import { createRequire } from 'node:module';
import { readFileSync, writeFileSync } from 'node:fs';
// Playwright belongs to web/, and an import in this file would be resolved
// against assets/ instead. Run this from web/.
const { chromium } = createRequire(process.cwd() + '/')('playwright');

const BASE = process.env.HOMEBUTLER_BASE ?? 'http://127.0.0.1:8791';
const DENSITY = 2;
const asset = (name) => new URL(name, import.meta.url);
const get = (path) => fetch(BASE + path).then((r) => r.json());

const browser = await chromium.launch();

// Chromium writes webp and Playwright's own screenshot does not, so this asks
// the browser. Quality is ignored for a png.
async function save(page, name, { width, height, density = 1, quality }) {
  const cdp = await page.context().newCDPSession(page);
  await cdp.send('Emulation.setDefaultBackgroundColorOverride', { color: { r: 0, g: 0, b: 0, a: 0 } });
  const { data } = await cdp.send('Page.captureScreenshot', {
    format: name.endsWith('.webp') ? 'webp' : 'png',
    quality,
    captureBeyondViewport: true,
    clip: { x: 0, y: 0, width, height, scale: density },
  });
  const bytes = Buffer.from(data, 'base64');
  writeFileSync(asset(name), bytes);
  console.log(`${name}  ${width * density} x ${height * density}  ${Math.round(bytes.length / 1024)} KB`);
  await page.close();
}

// ---- The dashboard, cut in the gap below the last whole card -------------

// A demo left running from an older build answers on the same port and looks
// right, so the version is checked first.
const { version } = await get('/api/version');
if (!/^v\d+\.\d+\.\d+$/.test(version)) {
  throw new Error(`the demo says it is ${version ?? 'a build with no version'}. Build it with a release tag, and check that no older demo holds the port.`);
}
console.log(`dashboard ${version}`);

// A layout breaks visibly and a number does not, so what the page says is held
// against what the API answered before anything is written.
const { disks } = await get('/api/status');
const SHOTS = [
  { size: 'wide', width: 1200, last: 'System status', shows: disks.map((d) => `${d.used_gb} of ${d.total_gb} GB`) },
  { size: 'narrow', width: 390, last: 'Needs attention', shows: disks.filter((d) => d.usage_percent > 80).map((d) => `${d.usage_percent}% full`) },
];

for (const { size, width, last, shows } of SHOTS) {
  for (const colorScheme of ['light', 'dark']) {
    const page = await browser.newPage({ viewport: { width, height: 1000 }, deviceScaleFactor: DENSITY, colorScheme });
    await page.goto(BASE + '/', { waitUntil: 'networkidle' });
    const card = page.locator('.card', { has: page.locator('h2', { hasText: last }) }).first();
    const box = await card.boundingBox();

    const text = await page.locator('body').innerText();
    const missing = shows.filter((s) => !text.includes(s));
    if (missing.length) throw new Error(`the ${size} dashboard does not say: ${missing.join(', ')}`);

    await save(page, `dashboard-${size}-${colorScheme}.webp`, {
      width, height: Math.floor(box.y + box.height) + 12, density: DENSITY, quality: 80,
    });
  }
}

// ---- The butler and the icons, from the art as it was drawn --------------

async function picture(name, source, width, height, { background = 'transparent', inset = 0 } = {}) {
  const page = await browser.newPage({ viewport: { width, height } });
  const src = `data:image/png;base64,${readFileSync(asset(source)).toString('base64')}`;
  await page.setContent(`<body style="margin:0;background:${background}">
    <img src="${src}" style="display:block;box-sizing:border-box;width:${width}px;height:${height}px;padding:${inset}px">`);
  await page.locator('img').evaluate((img) => img.decode());
  await save(page, name, { width, height, quality: 88 });
}

await picture('butler.webp', 'mascot-full.png', 716, 948);
await picture('butler-mark.webp', 'icon-512.png', 128, 128);
await picture('favicon.png', 'icon-512.png', 64, 64);
// iOS paints a transparent icon black, so this one has a background.
await picture('apple-touch-icon.png', 'icon-512.png', 180, 180, { background: '#d9eef1', inset: 6 });

await browser.close();
