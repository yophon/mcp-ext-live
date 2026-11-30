// Drives the demo host in headless Edge or Chrome and prints what it measured.
// Usage: node ts/scripts/browser-bench.mjs [baseUrl] [watchSeconds]
// The live-demo server must be running with -web pointing at the built demo host.
import { chromium } from 'playwright-core';
import { mkdirSync, writeFileSync } from 'node:fs';

const base = process.argv[2] ?? 'http://127.0.0.1:8090';
const watch = process.argv[3] ?? '10';
const channel = process.env.BROWSER_CHANNEL ?? 'msedge';
mkdirSync(new URL('../../bench/out/', import.meta.url), { recursive: true });

const browser = await chromium.launch({
  channel, headless: true,
  args: ['--autoplay-policy=no-user-gesture-required', '--disable-features=WebRtcHideLocalIpsWithMdns'],
});
const results = {};
const runs = [
  ['pattern-720p30', `tool=open_test_pattern&fps=30&width=1280&height=720`],
  ['pattern-360p15', `tool=open_test_pattern&fps=15&width=640&height=360`],
  ['audio-meter', `tool=open_audio_meter`],
];
for (const [name, q] of runs) {
  const page = await browser.newPage({ viewport: { width: 1280, height: 1000 } });
  const logs = [];
  page.on('console', (m) => logs.push(`${m.type()}: ${m.text()}`));
  page.on('pageerror', (e) => logs.push(`pageerror: ${e.message}`));
  await page.goto(`${base}/app/?auto=1&watch=${watch}&${q}`);
  await page.waitForTimeout(Number(watch) * 1000 - 1500);
  await page.screenshot({ path: new URL(`../../bench/out/${name}.png`, import.meta.url).pathname.replace(/^\/(\w:)/, '$1') });
  const result = await page.waitForFunction(() => window.__bench, null, { timeout: 60000 }).then((h) => h.jsonValue());
  results[name] = { ...result, consoleErrors: logs.filter((l) => /error/i.test(l)) };
  await page.close();
}
await browser.close();
writeFileSync(new URL('../../bench/out/browser-results.json', import.meta.url), JSON.stringify(results, null, 2));
console.log(JSON.stringify(results, null, 2));
