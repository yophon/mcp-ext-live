import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { connectLive, LiveConnectError, validateTarget, type LiveTarget } from '../src/index.js';

// A stand-in for the browser's RTCPeerConnection, enough to drive connectLive
// through its HTTP exchange without WebRTC.
class FakePeerConnection {
  static last: FakePeerConnection | undefined;
  config: RTCConfiguration;
  closed = false;
  localDescription: { type: string; sdp: string } | null = null;
  remoteDescription: { type: string; sdp: string } | null = null;
  iceGatheringState = 'complete';
  connectionState = 'new';
  onconnectionstatechange: (() => void) | null = null;
  ontrack: ((ev: unknown) => void) | null = null;
  constructor(config: RTCConfiguration) {
    this.config = config;
    FakePeerConnection.last = this;
  }
  addTransceiver() { return { mid: '0' }; }
  createDataChannel(label: string) { return { label }; }
  async createOffer() { return { type: 'offer', sdp: 'v=0\r\noffer' }; }
  async setLocalDescription(d: { type: string; sdp: string }) { this.localDescription = d; }
  async setRemoteDescription(d: { type: string; sdp: string }) { this.remoteDescription = d; }
  addEventListener() {}
  removeEventListener() {}
  close() { this.closed = true; }
}

function target(over: Partial<LiveTarget['transports'][number]> = {}): LiveTarget {
  return {
    sessionId: 's', expiresAt: new Date(Date.now() + 60_000).toISOString(),
    tracks: [{ id: 'log', kind: 'text', direction: 'receive', reliable: true }],
    transports: [{ type: 'whep', url: 'https://media.example.com/live/s/tok/whep', credentials: 'omit', ...over }],
  };
}

const calls: { url: string; init: RequestInit }[] = [];
let answer: () => Response;

beforeEach(() => {
  calls.length = 0;
  vi.stubGlobal('RTCPeerConnection', FakePeerConnection);
  vi.stubGlobal('fetch', vi.fn(async (url: string | URL, init: RequestInit) => {
    calls.push({ url: String(url), init });
    return init.method === 'DELETE' ? new Response('', { status: 200 }) : answer();
  }));
  answer = () => new Response('v=0\r\nanswer\r\na=candidate:1 1 udp 1 10.0.0.5 5000 typ host\r\n', {
    status: 201, headers: { Location: '/live/s/tok/conn' },
  });
});
afterEach(() => vi.unstubAllGlobals());

describe('connectLive requests', () => {
  it('posts the offer without ambient credentials and never follows redirects (LIVE-OFFER-4, files Redirects)', async () => {
    const conn = await connectLive(target());
    expect(calls[0].url).toBe('https://media.example.com/live/s/tok/whep');
    expect(calls[0].init).toMatchObject({ method: 'POST', credentials: 'omit', redirect: 'error' });
    expect((calls[0].init.headers as Record<string, string>)['Content-Type']).toBe('application/sdp');
    expect((calls[0].init.headers as Record<string, string>).Authorization).toBeUndefined();
    expect(conn.location).toBe('https://media.example.com/live/s/tok/conn');
    expect(conn.removedCandidates).toEqual(['10.0.0.5']);
    await conn.close();
    expect(calls[1].url).toBe('https://media.example.com/live/s/tok/conn');
    expect(calls[1].init).toMatchObject({ method: 'DELETE', credentials: 'omit', redirect: 'error' });
  });

  it('attaches the MCP Authorization header on include offers, to POST and DELETE', async () => {
    const conn = await connectLive(target({ credentials: 'include' }), {
      mcpAuthorization: 'Bearer t', policy: { mcpUrl: 'https://media.example.com/mcp' },
    });
    expect((calls[0].init.headers as Record<string, string>).Authorization).toBe('Bearer t');
    await conn.close();
    expect((calls[1].init.headers as Record<string, string>).Authorization).toBe('Bearer t');
    expect(calls.every((c) => c.init.credentials === 'omit')).toBe(true);
  });

  it('treats 401 as a failed connection, without retrying or starting authorization (files 401 rule)', async () => {
    answer = () => new Response('no', { status: 401 });
    await expect(connectLive(target())).rejects.toMatchObject({ status: 401 });
    expect(calls).toHaveLength(1);
    expect(FakePeerConnection.last?.closed).toBe(true);
  });

  it('rejects a session URL on another origin (LIVE-OFFER-5)', async () => {
    answer = () => new Response('v=0', { status: 201, headers: { Location: 'https://elsewhere.example.com/x' } });
    await expect(connectLive(target())).rejects.toBeInstanceOf(LiveConnectError);
    expect(FakePeerConnection.last?.closed).toBe(true);
  });

  it('uses host-chosen ICE servers and relay-only when asked (LIVE-SEC-5b, LIVE-SEC-5d)', async () => {
    await connectLive(target({ iceServers: [{ urls: ['turn:turn.example.com'] }] }), {
      iceServers: [{ urls: 'turn:my-turn.example.com', username: 'u', credential: 'p' }], relayOnly: true,
    });
    expect(FakePeerConnection.last?.config).toEqual({
      iceServers: [{ urls: 'turn:my-turn.example.com', username: 'u', credential: 'p' }], iceTransportPolicy: 'relay',
    });
  });

  it('refuses a server ICE server on a private address', async () => {
    await expect(connectLive(target({ iceServers: [{ urls: ['turn:10.1.1.1:3478'] }] }))).rejects.toThrow(/private/);
    expect(calls).toHaveLength(0);
  });
});

describe('target shape (files Targets rule 1)', () => {
  it('rejects unknown members of a target and of an offer', () => {
    const t = target() as LiveTarget & { extra?: number };
    t.extra = 1;
    (t.transports[0] as unknown as Record<string, unknown>).method = 'PUT';
    const errs = validateTarget(t).join('\n');
    expect(errs).toMatch(/unknown target member extra/);
    expect(errs).toMatch(/unknown member method/);
  });
});
