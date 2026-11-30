import { spawn, spawnSync, type ChildProcess } from 'node:child_process';
import { existsSync } from 'node:fs';
import type { Server as HttpServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { Client, StreamableHTTPClientTransport } from '@modelcontextprotocol/client';
import { EXTENSION_ID, liveCapabilities, liveRequestMeta, targetsFromResult, validateTarget } from '@yophon/mcp-ext-live-client';
import { chooseTransports, clientSettingsFrom, grant, NoCommonTransport, NoTracks, RemoteMediaBackend, serveDemo, type TrackCapability } from '../src/index.js';

const caps: TrackCapability[] = [
  { id: 'screen', kind: 'video', direction: 'receive', source: 's', max: { maxFps: 30, maxWidth: 1920 } },
  { id: 'mic', kind: 'audio', direction: 'send', source: 'm' },
  { id: 'log', kind: 'text', direction: 'receive', reliable: true, source: 'l' },
];

describe('negotiation (same rules as the Go server)', () => {
  it('grants the smaller of server and request ceilings (LIVE-REQ-1)', () => {
    const g = grant(caps, { transports: ['whep'], directions: ['receive', 'send'] }, { tracks: [{ kind: 'video', maxFps: 10, maxWidth: 4000 }] });
    expect(g).toHaveLength(1);
    expect(g[0].granted).toEqual({ maxFps: 10, maxWidth: 1920 });
  });
  it('respects the client kinds and directions (LIVE-CAP-5)', () => {
    expect(grant(caps, { transports: [], directions: ['receive'], kinds: ['text'] }).map((t) => t.id)).toEqual(['log']);
    expect(() => grant(caps, { transports: [], directions: ['receive'], kinds: ['data'] })).toThrow(NoTracks);
  });
  it('picks WHEP or WHIP by direction', () => {
    const c = { transports: ['whip', 'whep'] };
    expect(chooseTransports(['whep', 'whip'], c, undefined, false)).toEqual(['whep']);
    expect(chooseTransports(['whep', 'whip'], c, undefined, true)).toEqual(['whip']);
    expect(() => chooseTransports(['whep'], { transports: ['moq'] }, undefined, false)).toThrow(NoCommonTransport);
  });
  it('reads client settings from the per-request capabilities', () => {
    const meta = { 'io.modelcontextprotocol/clientCapabilities': { extensions: { [EXTENSION_ID]: { transports: ['whep'] } } } };
    expect(clientSettingsFrom(meta)).toEqual({ transports: ['whep'], directions: ['receive'], kinds: undefined });
    expect(clientSettingsFrom({})).toBeUndefined();
  });
});

// Interop: TypeScript MCP server (official SDK) + Go media endpoint, with the
// official TypeScript client and the Go client.
const root = fileURLToPath(new URL('../../../../', import.meta.url));
const exe = (name: string) => `${root}bin/${name}${process.platform === 'win32' ? '.exe' : ''}`;
const haveBinaries = existsSync(exe('live-demo')) && existsSync(exe('live-watch')) &&
  spawnSync('ffmpeg', ['-version'], { stdio: 'ignore', shell: process.platform === 'win32' }).status === 0;
const MEDIA_PORT = 18190;
const SECRET = 'interop-secret';

describe.skipIf(!haveBinaries)('interop: TS MCP server, Go media endpoint', () => {
  let media: ChildProcess;
  let http: HttpServer;
  let mcpUrl = '';

  beforeAll(async () => {
    media = spawn(exe('live-demo'), ['-mode', 'media', '-addr', `127.0.0.1:${MEDIA_PORT}`, '-internal-secret', SECRET, '-quiet'], { stdio: 'ignore' });
    for (let i = 0; i < 50; i++) {
      try { if ((await fetch(`http://127.0.0.1:${MEDIA_PORT}/device/api/state`)).ok) break; } catch { /* starting */ }
      await new Promise((r) => setTimeout(r, 100));
    }
    http = await serveDemo(new RemoteMediaBackend(`http://127.0.0.1:${MEDIA_PORT}`, SECRET), 0);
    mcpUrl = `http://127.0.0.1:${(http.address() as AddressInfo).port}/mcp`;
  });
  afterAll(async () => {
    media?.kill();
    await new Promise<void>((r) => (http ? http.close(() => r()) : r()));
  });

  async function connect(declare: boolean) {
    const c = new Client({ name: 'interop-test', version: '0' }, {
      capabilities: declare ? liveCapabilities() : {},
      versionNegotiation: { mode: { pin: '2026-07-28' } },
    });
    await c.connect(new StreamableHTTPClientTransport(new URL(mcpUrl)));
    return c;
  }

  it('advertises the extension and annotates live tools (LIVE-TOOL-1)', async () => {
    const c = await connect(true);
    expect((c.getServerCapabilities() as { extensions?: Record<string, unknown> }).extensions?.[EXTENSION_ID]).toBeTruthy();
    const tools = (await c.listTools()).tools;
    const t = tools.find((x) => x.name === 'open_test_pattern');
    expect((t?._meta as Record<string, unknown>)?.[EXTENSION_ID]).toMatchObject({ only: true, tracks: [{ kind: 'video', direction: 'receive' }, { kind: 'audio', direction: 'receive' }, { kind: 'text', direction: 'receive' }] });
    await c.close();
  });

  it('hides live-only tools and answers -32021 without the extension (LIVE-BC-1, LIVE-TGT-2)', async () => {
    const c = await connect(false);
    const names = (await c.listTools()).tools.map((t) => t.name);
    expect(names).toEqual(['ping']);
    await expect(c.callTool({ name: 'open_test_pattern', arguments: {} })).rejects.toMatchObject({ code: -32021 });
    await c.close();
  });

  it('opens a session on the Go media endpoint for the TS client', async () => {
    const c = await connect(true);
    const result = await c.callTool({ name: 'open_test_pattern', arguments: {},
      _meta: liveRequestMeta({ tracks: [{ kind: 'video', maxFps: 15, maxWidth: 641, maxHeight: 360 }, { kind: 'text' }], maxDurationMs: 30_000 }) });
    const [t] = targetsFromResult(result as never);
    expect(t).toBeTruthy();
    expect(t.tracks.map((x) => x.id)).toEqual(['pattern', 'log']);
    expect(t.tracks[0].granted).toMatchObject({ maxFps: 15, maxWidth: 640, maxHeight: 360 });
    expect(Date.parse(t.expiresAt) - Date.now()).toBeLessThanOrEqual(31_000);
    expect(t.transports[0].url?.startsWith(`http://127.0.0.1:${MEDIA_PORT}/live/`)).toBe(true);
    expect(validateTarget(t, { allowHttpLoopback: true, allowNetworks: ['loopback'] })).toEqual([]);
    expect(JSON.stringify(result.content)).not.toContain('/live/');
    await c.close();
  });

  it('carries media to the Go client through a session the TS server opened', async () => {
    // Async: the TS server runs in this process and must keep serving.
    const p = spawn(exe('live-watch'), ['-server', mcpUrl, '-seconds', '3', '-fps', '15', '-width', '640', '-height', '360', '-json']);
    let stdout = '';
    let stderr = '';
    p.stdout.on('data', (d) => (stdout += d));
    p.stderr.on('data', (d) => (stderr += d));
    const code = await new Promise<number | null>((r) => p.on('exit', r));
    expect(code, stderr).toBe(0);
    const out = JSON.parse(stdout);
    expect(out.tracks.pattern.framesPerSec).toBeGreaterThan(10);
    expect(out.tracks.log.recordsPerSec).toBeGreaterThan(1);
    expect(out.tracks.pattern.latencySamples).toBeGreaterThan(0);
  }, 90_000);
});
