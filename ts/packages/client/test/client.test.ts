import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import {
  checkGrants, classifyHost, decodeBarcode, filterCandidates, liveRequestMeta, parseRecord,
  SequenceTracker, targetsFromResult, validateTarget, EXTENSION_ID, pickOffer, supportsLive, type LiveTarget,
  offerHeaders, sessionUrl, validateIceServers,
} from '../src/index.js';

const NOW = Date.parse('2026-12-01T10:00:00Z');

function target(over: Partial<LiveTarget> = {}): LiveTarget {
  return {
    sessionId: 'abc',
    expiresAt: '2026-12-01T10:10:00Z',
    tracks: [
      { id: 'screen', kind: 'video', direction: 'receive', reliable: false, granted: { maxFps: 15, maxWidth: 640 } },
      { id: 'log', kind: 'text', direction: 'receive', reliable: true },
    ],
    transports: [{ type: 'whep', url: 'https://media.example.com/live/abc/tok/whep', credentials: 'omit' }],
    ...over,
  };
}

describe('validateTarget', () => {
  it('accepts a well-formed target', () => {
    expect(validateTarget(target(), { now: NOW })).toEqual([]);
  });
  it('requires expiresAt in the future', () => {
    expect(validateTarget(target({ expiresAt: '2026-12-01T09:00:00Z' }), { now: NOW })).toContain('expiresAt is in the past');
    expect(validateTarget(target({ expiresAt: '' }), { now: NOW })[0]).toMatch(/expiresAt/);
  });
  it('rejects duplicate track ids and unknown kinds', () => {
    const t = target();
    t.tracks.push({ ...t.tracks[0] });
    t.tracks.push({ id: 'x', kind: 'smell' as never, direction: 'receive', reliable: false });
    const errs = validateTarget(t, { now: NOW });
    expect(errs.some((e) => e.includes('duplicate'))).toBe(true);
    expect(errs.some((e) => e.includes('unknown kind'))).toBe(true);
  });
  it('requires https unless http on loopback is allowed', () => {
    const t = target({ transports: [{ type: 'whep', url: 'http://127.0.0.1:8090/live/a/b/whep', credentials: 'omit' }] });
    expect(validateTarget(t, { now: NOW }).join()).toMatch(/https/);
    expect(validateTarget(t, { now: NOW, allowHttpLoopback: true, allowNetworks: ['loopback'] })).toEqual([]);
  });
  it('rejects private addresses unless the policy allows them', () => {
    const t = target({ transports: [{ type: 'whep', url: 'https://192.168.1.20/live/a/b/whep', credentials: 'omit' }] });
    expect(validateTarget(t, { now: NOW }).join()).toMatch(/private/);
    expect(validateTarget(t, { now: NOW, allowNetworks: ['private'] })).toEqual([]);
  });
  it('rejects userinfo, forbidden headers and both url and path', () => {
    const errs = validateTarget(target({
      transports: [{ type: 'whep', url: 'https://u:p@media.example.com/x', path: '/x', credentials: 'omit',
        headers: { Authorization: 'Bearer x', Cookie: 'a=b', 'X-Session': 'ok' } }],
    }), { now: NOW }).join('\n');
    expect(errs).toMatch(/userinfo/);
    expect(errs).toMatch(/exactly one of url and path/);
    expect(errs).toMatch(/forbidden header Authorization/);
    expect(errs).toMatch(/forbidden header Cookie/);
    expect(errs).not.toMatch(/X-Session/);
  });
  it('allows credentials include only on the MCP server origin', () => {
    const t = target({ transports: [{ type: 'whep', url: 'https://media.example.com/x', credentials: 'include' }] });
    expect(validateTarget(t, { now: NOW, mcpUrl: 'https://mcp.example.com/mcp' }).join()).toMatch(/same origin/);
    expect(validateTarget(t, { now: NOW, mcpUrl: 'https://media.example.com/mcp' })).toEqual([]);
  });
  it('rejects proxy headers on include targets', () => {
    const t = target({ transports: [{ type: 'whep', url: 'https://m.example.com/x', credentials: 'include', headers: { 'X-Forwarded-For': '1.2.3.4' } }] });
    expect(validateTarget(t, { now: NOW, mcpUrl: 'https://m.example.com/mcp' }).join()).toMatch(/not allowed/);
  });
});

describe('send targets (LIVE-SEC-4)', () => {
  const sending = (url: string) => target({
    tracks: [{ id: 'mic', kind: 'audio', direction: 'send', reliable: false }],
    transports: [{ type: 'whip', url, credentials: 'omit' }],
  });
  it('rejects send tracks to an origin outside the allowlist', () => {
    expect(validateTarget(sending('https://elsewhere.example.com/whip'), { now: NOW, sendOrigins: ['https://media.example.com'] }).join())
      .toMatch(/not in the allowed origins/);
  });
  it('accepts send tracks to an allowed origin, and receive-only targets anywhere', () => {
    expect(validateTarget(sending('https://media.example.com/whip'), { now: NOW, sendOrigins: ['https://media.example.com'] })).toEqual([]);
    expect(validateTarget(target(), { now: NOW, sendOrigins: [] })).toEqual([]);
  });
});

describe('checkGrants', () => {
  it('flags a grant above the request', () => {
    const req = { tracks: [{ kind: 'video' as const, maxFps: 10 }, { kind: 'text' as const }] };
    expect(checkGrants(target(), req)).toEqual(['track screen: granted maxFps=15 above requested 10']);
  });
  it('accepts grants at or below the request', () => {
    expect(checkGrants(target(), { tracks: [{ kind: 'video', maxFps: 30, maxWidth: 640 }, { kind: 'text' }] })).toEqual([]);
  });
  it('flags tracks that were not requested', () => {
    expect(checkGrants(target(), { tracks: [{ kind: 'video' }] })).toEqual(['track log was not requested']);
  });
});

describe('addresses and candidates', () => {
  it('classifies hosts', () => {
    expect(classifyHost('127.0.0.1')).toBe('loopback');
    expect(classifyHost('localhost')).toBe('loopback');
    expect(classifyHost('[::1]')).toBe('loopback');
    expect(classifyHost('10.1.2.3')).toBe('private');
    expect(classifyHost('172.20.0.1')).toBe('private');
    expect(classifyHost('172.32.0.1')).toBe('global');
    expect(classifyHost('fd00::1')).toBe('private');
    expect(classifyHost('169.254.1.1')).toBe('link-local');
    expect(classifyHost('fe80::1')).toBe('link-local');
    expect(classifyHost('8.8.8.8')).toBe('global');
    expect(classifyHost('0.0.0.0')).toBe('reserved');
    expect(classifyHost('abcd-1234.local')).toBe('private');
  });
  it('filters answer candidates by policy', () => {
    const sdp = [
      'v=0',
      'a=candidate:1 1 udp 2130706431 192.168.1.5 5000 typ host',
      'a=candidate:2 1 udp 2130706431 127.0.0.1 5001 typ host',
      'a=candidate:3 1 udp 1694498815 203.0.114.9 5002 typ srflx raddr 0.0.0.0 rport 5000',
      'a=candidate:4 1 udp 2130706431 0.0.0.0 5003 typ host',
    ].join('\r\n');
    const none = filterCandidates(sdp, []);
    expect(none.removed).toEqual(['192.168.1.5', '127.0.0.1', '0.0.0.0']);
    expect(none.sdp).toContain('203.0.114.9');
    const lan = filterCandidates(sdp, ['loopback', 'private']);
    expect(lan.removed).toEqual(['0.0.0.0']);
  });
});

describe('records', () => {
  it('parses records and rejects malformed ones', () => {
    expect(parseRecord('{"ts":1,"seq":0,"data":{"line":"x"}}')).toEqual({ ts: 1, seq: 0, data: { line: 'x' } });
    expect(parseRecord('{"ts":1,"seq":-1,"data":1}')).toBeNull();
    expect(parseRecord('{"ts":"1","seq":0,"data":1}')).toBeNull();
    expect(parseRecord('{"ts":1,"seq":0}')).toBeNull();
    expect(parseRecord('nope')).toBeNull();
  });
  it('counts sequence gaps', () => {
    const s = new SequenceTracker();
    expect([0, 1, 3, 4].map((n) => s.next(n))).toEqual([true, true, false, true]);
    expect(s.gaps).toBe(1);
  });
});

describe('meta helpers', () => {
  it('round-trips the live request and targets', () => {
    expect(liveRequestMeta({ maxDurationMs: 5 })).toEqual({ [EXTENSION_ID]: { request: { maxDurationMs: 5 } } });
    const t = target();
    expect(targetsFromResult({ _meta: { [EXTENSION_ID]: { sessions: [t] } } })).toEqual([t]);
    expect(targetsFromResult({})).toEqual([]);
  });
});

describe('barcode', () => {
  it('decodes a frame rendered by the Go reference server', () => {
    const data = new Uint8Array(readFileSync(new URL('./fixtures/pattern-320x180-1764500000123.rgba', import.meta.url)));
    expect(decodeBarcode({ width: 320, height: 180, data })).toBe(1764500000123);
  });
  it('rejects a frame without a barcode', () => {
    expect(decodeBarcode({ width: 320, height: 180, data: new Uint8Array(320 * 180 * 4) })).toBeNull();
  });
});

describe('capability and offer selection', () => {
  it('uses the extension only if the server advertises a known revision (LIVE-CAP-1, LIVE-CAP-2)', () => {
    expect(supportsLive(undefined)).toBe(false);
    expect(supportsLive({ extensions: {} })).toBe(false);
    expect(supportsLive({ extensions: { [EXTENSION_ID]: { transports: ['whep'] } } })).toBe(true);
    expect(supportsLive({ extensions: { [EXTENSION_ID]: { transports: ['whep'], revision: 'r9' } } })).toBe(false);
  });
  it('ignores offers of unknown types (LIVE-OFFER-1)', () => {
    const t = target({ transports: [
      { type: 'moq', url: 'https://m.example.com/moq', credentials: 'omit' },
      { type: 'whep', url: 'https://m.example.com/whep', credentials: 'omit' },
    ] });
    expect(pickOffer(t)?.type).toBe('whep');
    expect(pickOffer(target({ transports: [{ type: 'moq', url: 'https://m.example.com/moq', credentials: 'omit' }] }))).toBeUndefined();
  });
});

describe('credentials, session URL and ICE servers', () => {
  it('attaches the MCP Authorization header only for include offers (files Credentials rule)', () => {
    const omit = { type: 'whep', url: 'https://m.example.com/w', credentials: 'omit' as const, headers: { 'X-A': '1' } };
    expect(offerHeaders(omit, 'Bearer t')).toEqual({ 'X-A': '1' });
    expect(offerHeaders({ ...omit, credentials: 'include' }, 'Bearer t')).toEqual({ 'X-A': '1', Authorization: 'Bearer t' });
    expect(offerHeaders({ ...omit, credentials: 'include' })).toEqual({ 'X-A': '1' });
  });
  it('keeps the session URL on the offer origin', () => {
    expect(sessionUrl('/live/a/b/conn', 'https://m.example.com/live/a/b/whep').toString()).toBe('https://m.example.com/live/a/b/conn');
    expect(() => sessionUrl('https://evil.example.com/x', 'https://m.example.com/live/a/b/whep')).toThrow(/origin/);
  });
  it('checks STUN and TURN hosts against the policy (LIVE-SEC-5)', () => {
    expect(validateIceServers([{ urls: ['stun:stun.example.com:3478', 'turns:turn.example.com:443?transport=tcp'] }])).toEqual([]);
    expect(validateIceServers([{ urls: ['turn:10.0.0.5:3478'] }]).join()).toMatch(/private/);
    expect(validateIceServers([{ urls: ['turn:10.0.0.5:3478'] }], { allowNetworks: ['private'] })).toEqual([]);
    expect(validateIceServers([{ urls: ['stun:[::1]:3478'] }]).join()).toMatch(/loopback/);
    expect(validateIceServers([{ urls: ['http://x.example.com'] }]).join()).toMatch(/not a stun/);
  });
});

describe('path targets (files Resolving path)', () => {
  const t = () => target({ transports: [{ type: 'whep', path: '/live/a/b/whep', credentials: 'omit' }] });
  it('accepts a path target under an https MCP address', () => {
    expect(validateTarget(t(), { now: NOW, mcpUrl: 'https://m.example.com/mcp' })).toEqual([]);
  });
  it('rejects a path target over http unless on loopback by allowlist', () => {
    expect(validateTarget(t(), { now: NOW, mcpUrl: 'http://m.example.com/mcp' }).join()).toMatch(/over http/);
    expect(validateTarget(t(), { now: NOW, mcpUrl: 'http://127.0.0.1:8090/mcp', allowHttpLoopback: true })).toEqual([]);
    expect(validateTarget(t(), { now: NOW }).join()).toMatch(/without an MCP address/);
  });
});
