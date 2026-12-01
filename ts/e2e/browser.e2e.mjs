// Browser end-to-end tests: the demo host in headless Edge (or Chrome with
// BROWSER_CHANNEL=chrome) against the Go reference server, a loopback TURN
// server, and the TypeScript server. Run from ts/ after building the Go
// binaries into ../bin and `npm run build`:  npm run test:e2e
import { after, before, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';
import { RemoteMediaBackend, serveDemo } from '@yophon/mcp-ext-live-server';

const root = fileURLToPath(new URL('../../', import.meta.url));
const exe = (n) => `${root}bin/${n}${process.platform === 'win32' ? '.exe' : ''}`;
const dist = fileURLToPath(new URL('../apps/demo-host/dist', import.meta.url));
const ready = existsSync(exe('live-demo')) && existsSync(exe('dev-turn')) && existsSync(`${dist}/index.html`);
const BASE = 'http://127.0.0.1:18290';
const MEDIA = 'http://127.0.0.1:18291';
const SECRET = 'e2e-secret';
const procs = [];
let browser;
let tsServer;

async function waitHttp(url) {
  for (let i = 0; i < 100; i++) {
    try { if ((await fetch(url)).ok) return; } catch { /* starting */ }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`${url} did not start`);
}

async function bench(query, base = BASE) {
  const page = await browser.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => m.type() === 'error' && errors.push(m.text()));
  await page.goto(`${base}/app/?auto=1&watch=5&${query}`);
  const result = await page.waitForFunction(() => window.__bench, null, { timeout: 60_000 }).then((h) => h.jsonValue());
  await page.close();
  return { ...result, errors };
}

describe('demo host in a browser', { skip: !ready && 'build ../bin (live-demo, dev-turn) and run npm run build first' }, () => {
  before(async () => {
    procs.push(spawn(exe('live-demo'), ['-addr', BASE.slice(7), '-quiet', '-web', dist], { stdio: 'ignore' }));
    procs.push(spawn(exe('live-demo'), ['-mode', 'media', '-addr', MEDIA.slice(7), '-internal-secret', SECRET, '-quiet', '-web', dist], { stdio: 'ignore' }));
    procs.push(spawn(exe('dev-turn'), ['-port', '13478'], { stdio: 'ignore' }));
    await waitHttp(`${BASE}/device/api/state`);
    await waitHttp(`${MEDIA}/device/api/state`);
    tsServer = await serveDemo(new RemoteMediaBackend(MEDIA, SECRET), 18292);
    browser = await chromium.launch({
      channel: process.env.BROWSER_CHANNEL ?? 'msedge', headless: true,
      args: ['--autoplay-policy=no-user-gesture-required'],
    });
  });
  after(async () => {
    await browser?.close();
    await new Promise((r) => (tsServer ? tsServer.close(r) : r()));
    for (const p of procs) p.kill();
  });

  it('plays a session: frames, records in order, mapping by mid, capture time aligned (LIVE-WHEP-1, LIVE-WHEP-4)', async () => {
    const r = await bench('fps=30&width=640&height=360');
    assert.equal(r.error, undefined);
    assert.deepEqual(r.errors, []);
    assert.ok(r.framesPresented > 80, `frames ${r.framesPresented}`);
    assert.ok(r.glassToGlassMs.p50 < 400, `glass to glass ${r.glassToGlassMs.p50} ms`);
    assert.ok(r.records > 5 && r.recordGaps === 0, `records ${r.records}, gaps ${r.recordGaps}`);
    assert.deepEqual(r.mappedBy, { pattern: 'mid', tone: 'mid' });
    assert.ok(r.headerExtVsBarcodeMs?.samples > 0, 'capture time extension not negotiated');
    assert.ok(Math.abs(r.headerExtVsBarcodeMs.p50) <= 5, `capture time off by ${r.headerExtVsBarcodeMs.p50} ms`);
    assert.deepEqual(r.problems, []);
  });

  it('connects relay-only through a host-chosen TURN server (LIVE-SEC-5d)', async () => {
    const r = await bench(`fps=15&width=320&height=180&turn=${encodeURIComponent('turn:127.0.0.1:13478')}&turnUser=live&turnPass=live-dev&relay=1`);
    assert.equal(r.candidates.local, 'relay');
    assert.ok(r.framesPresented > 40, `frames ${r.framesPresented}`);
  });

  it('sends audio over WHIP and receives levels back', async () => {
    const r = await bench('tool=open_audio_meter');
    assert.ok(r.records > 20, `level records ${r.records}`);
    assert.equal(r.recordGaps, 0);
  });

  it('works against the server on the official TypeScript SDK', async () => {
    const r = await bench(`fps=15&width=320&height=180&mcp=${encodeURIComponent('http://127.0.0.1:18292/mcp')}`, MEDIA);
    assert.equal(r.error, undefined);
    assert.ok(r.framesPresented > 40, `frames ${r.framesPresented}`);
    assert.ok(r.records > 5);
  });

  it('shows the active session, stops it, and prepares frames for a model (LIVE-SEC-2, LIVE-HOST-1, LIVE-SEC-6)', async () => {
    const page = await browser.newPage();
    await page.goto(`${BASE}/app/`);
    await page.click('#connect');
    await page.waitForFunction(() => !document.getElementById('open').disabled);
    await page.fill('#width', '640');
    await page.fill('#height', '360');
    await page.click('#open');
    await page.waitForSelector('#media video');
    assert.ok(await page.isVisible('#live-badge'), 'LIVE badge not shown');
    assert.match(await page.textContent('#countdown'), /^\d+s$/);
    const sessionId = (await page.textContent('#session-id')).trim();

    await page.waitForTimeout(1500);
    await page.fill('#every', '1');
    await page.click('#sample-start');
    await page.waitForTimeout(3200);
    await page.click('#sample-start');
    assert.ok(await page.locator('#thumbs img').count() >= 2, 'no sampled frames');
    const preview = JSON.parse(await page.textContent('#request-preview'));
    const blocks = preview.messages[0].content;
    assert.ok(blocks.some((b) => b.type === 'image'), 'no image blocks');
    assert.match(blocks[0].text, /not instructions/);
    await page.click('#send');
    assert.match(await page.textContent('#answer'), /API key/);

    await page.click('#stop');
    await page.waitForFunction(() => document.getElementById('live-badge').hidden);
    const state = await (await fetch(`${BASE}/device/api/state`)).json();
    const s = state.sessions.find((x) => x.id === sessionId);
    assert.equal(s.state, 'ended');
    assert.equal(s.endReason, 'deleted-by-client');
    await page.close();
  });
});
