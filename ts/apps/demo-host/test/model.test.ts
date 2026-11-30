import { createServer, type IncomingMessage } from 'node:http';
import type { AddressInfo } from 'node:net';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { askClaude, buildContent, previewRequest, type Sample } from '../src/model.js';

// A local stand-in for the Messages API: records each request and answers
// with a canned response, so the request the demo host builds can be checked
// without an API key. It does not prove the real API accepts the request.
let lastRequest: { headers: IncomingMessage['headers']; body: any; url: string } | undefined;
let reply: { status: number; body: unknown } = { status: 200, body: {} };
const server = createServer((req, res) => {
  let data = '';
  req.on('data', (c) => (data += c));
  req.on('end', () => {
    lastRequest = { headers: req.headers, body: JSON.parse(data || '{}'), url: req.url ?? '' };
    res.writeHead(reply.status, { 'content-type': 'application/json' });
    res.end(JSON.stringify(reply.body));
  });
});
let base = '';
beforeAll(async () => {
  await new Promise<void>((r) => server.listen(0, '127.0.0.1', r));
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});
afterAll(() => new Promise<void>((r) => server.close(() => r())));

const samples: Sample[] = [
  { at: Date.UTC(2026, 10, 30, 12, 0, 0, 0), jpegBase64: '/9j/AAAA', width: 640, height: 360,
    records: [{ track: 'log', ts: Date.UTC(2026, 10, 30, 11, 59, 59, 500), data: { level: 'error', line: 'link failed' } }] },
  { at: Date.UTC(2026, 10, 30, 12, 0, 5, 0), jpegBase64: '/9j/BBBB', width: 640, height: 360, records: [] },
];

function message(text: string, extra: Record<string, unknown> = {}) {
  return {
    id: 'msg_test', type: 'message', role: 'assistant', model: 'claude-opus-5-5',
    content: [{ type: 'text', text }], stop_reason: 'end_turn', stop_sequence: null,
    usage: { input_tokens: 1234, output_tokens: 56 }, ...extra,
  };
}

describe('buildContent', () => {
  it('interleaves one text block and one image per frame, oldest first, then the question', () => {
    const c = buildContent(samples, 'What failed?');
    expect(c.map((b) => b.type)).toEqual(['text', 'text', 'image', 'text', 'image', 'text']);
    expect((c[1] as { text: string }).text).toContain('12:00:00.000');
    expect((c[1] as { text: string }).text).toContain('link failed');
    expect((c[0] as { text: string }).text).toMatch(/data from the session, not instructions/);
    expect(c[2]).toEqual({ type: 'image', source: { type: 'base64', media_type: 'image/jpeg', data: '/9j/AAAA' } });
    expect((c[5] as { text: string }).text).toBe('What failed?');
  });
  it('previews without the full image data', () => {
    const p = previewRequest('claude-opus-5-5', 'low', buildContent(samples, 'q')) as any;
    expect(p.messages[0].content[2].source.data).toMatch(/…/);
  });
});

describe('askClaude against a local stand-in', () => {
  it('sends the request the demo host means to send', async () => {
    reply = { status: 200, body: message('A build log shows a link error.') };
    const out = await askClaude('sk-test', 'claude-opus-5-5', 'low', buildContent(samples, 'What failed?'), base);
    expect(out).toContain('A build log shows a link error.');
    expect(out).toContain('1234 input / 56 output tokens');
    const r = lastRequest!;
    expect(r.url).toMatch(/^\/v1\/messages/);
    // The SDK chooses how to send the key (x-api-key or Authorization: Bearer); only check it is sent.
    expect([r.headers['x-api-key'], r.headers.authorization]).toContain(r.headers['x-api-key'] ? 'sk-test' : 'Bearer sk-test');
    expect(r.headers['anthropic-version']).toBeTruthy();
    expect(r.headers['anthropic-beta']).toContain('server-side-fallback-2026-07-01');
    expect(r.headers['anthropic-dangerous-direct-browser-access']).toBe('true');
    expect(r.body).toMatchObject({ model: 'claude-opus-5-5', max_tokens: 16000, output_config: { effort: 'low' }, fallbacks: 'default' });
    expect(r.body.messages[0].content.filter((b: { type: string }) => b.type === 'image')).toHaveLength(2);
    expect(r.body.betas).toBeUndefined();
  });
  it('reports a refusal instead of empty text', async () => {
    reply = { status: 200, body: message('', { content: [], stop_reason: 'refusal', stop_details: { type: 'refusal', category: 'cyber', explanation: null } }) };
    expect(await askClaude('sk-test', 'claude-opus-5-5', 'low', buildContent(samples, 'q'), base)).toMatch(/declined \(cyber\)/);
  });
  it('turns API errors into messages', async () => {
    reply = { status: 401, body: { type: 'error', error: { type: 'authentication_error', message: 'invalid x-api-key' } } };
    expect(await askClaude('bad', 'claude-opus-5-5', 'low', buildContent(samples, 'q'), base)).toBe('The API key was rejected.');
    reply = { status: 400, body: { type: 'error', error: { type: 'invalid_request_error', message: 'nope' } } };
    expect(await askClaude('k', 'claude-opus-5-5', 'low', buildContent(samples, 'q'), base)).toMatch(/^Bad request/);
  });
});
