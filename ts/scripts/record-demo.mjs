// Records a short video of the demo host: connect, open a live session, watch
// it with latency shown, sample frames for a model, and stop. The server must
// be running (npm run demo). Output: docs/media/demo.webm
import { chromium } from 'playwright-core';
import { renameSync, mkdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const out = fileURLToPath(new URL('../../docs/media/', import.meta.url));
mkdirSync(out, { recursive: true });
const b = await chromium.launch({ channel: process.env.BROWSER_CHANNEL ?? 'msedge', headless: true, args: ['--autoplay-policy=no-user-gesture-required'] });
const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, recordVideo: { dir: out, size: { width: 1280, height: 900 } } });
const p = await ctx.newPage();
const pause = (ms) => p.waitForTimeout(ms);
await p.goto(process.argv[2] ?? 'http://127.0.0.1:8090/app/');
await pause(800);
await p.click('#connect');
await p.waitForFunction(() => !document.getElementById('open').disabled);
await pause(1200);
await p.fill('#width', '960'); await p.fill('#height', '540');
await p.click('#open');
await p.waitForSelector('#media video');
await pause(5000);
await p.evaluate(() => document.getElementById('sample-start').scrollIntoView({ behavior: 'smooth', block: 'start' }));
await p.fill('#every', '1');
await p.click('#sample-start');
await pause(4500);
await p.click('#sample-start');
await p.evaluate(() => { document.getElementById('request-preview').closest('details').open = true; document.getElementById('thumbs').scrollIntoView({ behavior: 'smooth', block: 'start' }); });
await pause(2000);
await p.evaluate(() => window.scrollTo({ top: 0, behavior: 'smooth' }));
await pause(800);
await p.click('#stop');
await pause(1500);
const video = p.video();
await ctx.close();
await b.close();
renameSync(await video.path(), out + 'demo.webm');
console.log('wrote docs/media/demo.webm');
