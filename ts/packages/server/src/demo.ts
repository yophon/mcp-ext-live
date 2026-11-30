/**
 * A demo MCP server on the official TypeScript SDK that opens live sessions
 * on the Go reference media endpoint. It shows the extension working in a
 * second official SDK, and lets Go and TypeScript peers interoperate.
 */
import { createServer, type Server as HttpServer } from 'node:http';
import { createMcpHandler, McpServer } from '@modelcontextprotocol/server';
import { LiveExtension, type LiveBackend } from './index.js';

export function createDemoMcpServer(live: LiveExtension, { hideLiveOnly = false } = {}): McpServer {
  const mcp = new McpServer({ name: 'live-demo-ts', version: '0.1.0' });
  mcp.registerTool('ping', { description: 'Works without the live extension.' }, async () => ({ content: [{ type: 'text', text: 'pong' }] }));
  if (!hideLiveOnly) registerLiveTools(live, mcp);
  live.attach(mcp);
  return mcp;
}

function registerLiveTools(live: LiveExtension, mcp: McpServer) {
  live.registerLiveTool(mcp, 'open_test_pattern', {
    description: 'Open a live session with a synthetic test pattern (video with a visible clock), a test tone (audio), and a build log (text).',
    summary: 'test pattern video, tone audio, and build log text',
    tracks: [
      { id: 'pattern', kind: 'video', direction: 'receive', label: 'Test pattern', source: 'pattern',
        max: { maxFps: 30, maxWidth: 1280, maxHeight: 720, maxBitrate: 1_500_000 } },
      { id: 'tone', kind: 'audio', direction: 'receive', label: '440 Hz tone', source: 'tone', max: { sampleRate: 48000, channels: 2 } },
      { id: 'log', kind: 'text', direction: 'receive', reliable: true, label: 'Build log', source: 'log' },
    ],
  });
  live.registerLiveTool(mcp, 'open_audio_meter', {
    description: 'Open a live session in which the client sends audio and the server reports its level.',
    summary: 'audio level meter for audio you send',
    tracks: [
      { id: 'mic', kind: 'audio', direction: 'send', label: 'Audio to measure', source: 'mic-in', max: { sampleRate: 48000, channels: 2 } },
      { id: 'levels', kind: 'text', direction: 'receive', reliable: true, label: 'Audio levels', source: 'levels' },
    ],
  });
}

/** Serves the demo MCP server at `/mcp` on a Node HTTP server, with CORS for browser hosts. */
export function serveDemo(backend: LiveBackend, port: number, host = '127.0.0.1'): Promise<HttpServer> {
  const live = new LiveExtension({ backend });
  // Register the live tools once so the extension knows which tools are live-only.
  registerLiveTools(live, new McpServer({ name: 'probe', version: '0' }));
  const bodies = new WeakMap<Request, unknown>();
  const handler = createMcpHandler((ctx) =>
    live.serverFor(ctx.requestInfo ? bodies.get(ctx.requestInfo) : undefined, (o) => createDemoMcpServer(live, o)));
  const server = createServer(async (req, res) => {
    res.setHeader('Access-Control-Allow-Origin', '*');
    res.setHeader('Access-Control-Allow-Methods', 'GET, POST, DELETE, OPTIONS');
    if (req.headers['access-control-request-headers']) res.setHeader('Access-Control-Allow-Headers', req.headers['access-control-request-headers']);
    res.setHeader('Access-Control-Expose-Headers', 'Mcp-Session-Id, Mcp-Protocol-Version');
    if (req.method === 'OPTIONS') return void res.writeHead(204).end();
    if (!req.url?.startsWith('/mcp')) return void res.writeHead(404).end();
    const chunks: Buffer[] = [];
    for await (const c of req) chunks.push(c as Buffer);
    const headers = new Headers();
    for (const [k, v] of Object.entries(req.headers)) if (typeof v === 'string') headers.set(k, v);
    const request = new Request(`http://${req.headers.host}${req.url}`, {
      method: req.method, headers, body: ['GET', 'HEAD'].includes(req.method ?? '') ? undefined : Buffer.concat(chunks),
    });
    let parsedBody: unknown;
    try {
      parsedBody = chunks.length ? JSON.parse(Buffer.concat(chunks).toString('utf8')) : undefined;
    } catch {
      parsedBody = undefined;
    }
    bodies.set(request, parsedBody);
    const response = await handler.fetch(request, parsedBody === undefined ? undefined : { parsedBody });
    res.writeHead(response.status, Object.fromEntries(response.headers));
    if (response.body) for await (const chunk of response.body) res.write(chunk);
    res.end();
  });
  return new Promise((resolve) => server.listen(port, host, () => resolve(server)));
}
