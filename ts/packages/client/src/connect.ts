import { classifyHost, filterCandidates, validateTarget, type TargetPolicy } from './validate.js';
import { parseRecord, SequenceTracker } from './records.js';
import type { IceServer, LiveRecord, LiveTarget, Track, TransportOffer } from './types.js';

export interface ConnectOptions {
  policy?: TargetPolicy;
  /**
   * The `Authorization` header value the client sends on MCP requests to the
   * MCP address. Attached to requests for offers with `credentials: "include"`,
   * and only those, as the files extension's Credentials rule says. Cookies are
   * never sent.
   */
  mcpAuthorization?: string;
  /**
   * ICE servers chosen by the host. When set, the offer's `iceServers` are
   * ignored, so the server cannot choose where the client sends STUN or TURN
   * traffic.
   */
  iceServers?: RTCIceServer[];
  /** Use only relayed candidates (`iceTransportPolicy: "relay"`), with host-chosen TURN servers. */
  relayOnly?: boolean;
  /** Media to send on `send` tracks, by track ID. */
  sendTracks?: Record<string, MediaStreamTrack>;
  /** Called for every record on a receive text or data track. */
  onRecord?: (trackId: string, record: LiveRecord, inSequence: boolean) => void;
  /** Called once the connection fails or closes, from either side. */
  onEnded?: (reason: string) => void;
  /** Gives up waiting for ICE gathering after this many ms. Default 3000. */
  gatherTimeoutMs?: number;
}

export interface LiveConnection {
  pc: RTCPeerConnection;
  /** The session URL from the answer's Location header. */
  location: string;
  /** Receive media tracks by track ID. */
  media: Map<string, MediaStreamTrack>;
  /** How each receive media track was matched to its Track: by the track's ID (msid) or by mid. */
  mappedBy: Map<string, 'msid' | 'mid'>;
  /** Data channels by track ID. */
  channels: Map<string, RTCDataChannel>;
  /** Candidates removed from the answer by the policy. */
  removedCandidates: string[];
  /** Ends the session with DELETE on the session URL and closes the connection. */
  close(): Promise<void>;
}

export class LiveConnectError extends Error {
  constructor(message: string, readonly status?: number) {
    super(message);
  }
}

/** Picks the first offer this client implements. */
export function pickOffer(t: LiveTarget): TransportOffer | undefined {
  return t.transports.find((o) => o.type === 'whep' || o.type === 'whip');
}

/**
 * Checks ICE servers named by a server. STUN and TURN URLs must name a host the
 * policy allows, just like the target URL, or the server could make the client
 * send traffic inside its network.
 */
export function validateIceServers(servers: IceServer[] | undefined, policy: TargetPolicy = {}): string[] {
  const errs: string[] = [];
  for (const s of servers ?? []) {
    for (const u of s.urls ?? []) {
      const m = u.match(/^(stuns?|turns?):(\[[^\]]+\]|[^?:/]+)/i);
      if (!m) {
        errs.push(`ice server ${u}: not a stun, stuns, turn or turns URL`);
        continue;
      }
      const net = classifyHost(m[2]);
      if (net !== 'global' && (net === 'reserved' || !(policy.allowNetworks ?? []).includes(net)))
        errs.push(`ice server ${u}: ${net} address not allowed by policy`);
    }
  }
  return errs;
}

/**
 * Headers for requests to an offer: the offer's own headers, plus the MCP
 * Authorization header only when the offer says `credentials: "include"`
 * (files extension, Credentials). Ambient credentials such as cookies are
 * never sent; callers use `fetch(..., { credentials: 'omit' })`.
 */
export function offerHeaders(offer: TransportOffer, mcpAuthorization?: string): Record<string, string> {
  const h: Record<string, string> = { ...(offer.headers ?? {}) };
  if (offer.credentials === 'include' && mcpAuthorization) h.Authorization = mcpAuthorization;
  return h;
}

/** Resolves the session URL from a Location header and checks that it stays on the offer's origin. */
export function sessionUrl(location: string | null, offerUrl: string): URL {
  const u = new URL(location ?? offerUrl, offerUrl);
  if (u.origin !== new URL(offerUrl).origin) throw new LiveConnectError(`session URL ${u.origin} is not on the offer's origin`);
  return u;
}

/**
 * Connects to a live target over WHEP or WHIP in a browser. Validates the
 * target first and throws if it breaks the rules or the policy.
 */
export async function connectLive(target: LiveTarget, opts: ConnectOptions = {}): Promise<LiveConnection> {
  const problems = validateTarget(target, opts.policy);
  const offer = pickOffer(target);
  if (offer && !opts.iceServers) problems.push(...validateIceServers(offer.iceServers, opts.policy));
  if (problems.length) throw new LiveConnectError('invalid live target: ' + problems.join('; '));
  if (!offer) throw new LiveConnectError('no supported transport offer');
  const url = offer.url ?? new URL(offer.path!, opts.policy?.mcpUrl).toString();
  const headers = offerHeaders(offer, opts.mcpAuthorization);

  const iceServers = opts.iceServers ??
    (offer.iceServers ?? []).map((s) => ({ urls: s.urls, username: s.username, credential: s.credential }));
  const pc = new RTCPeerConnection({ iceServers, iceTransportPolicy: opts.relayOnly ? 'relay' : 'all' });
  const media = new Map<string, MediaStreamTrack>();
  const mappedBy = new Map<string, 'msid' | 'mid'>();
  const channels = new Map<string, RTCDataChannel>();
  const byMid = new Map<string, Track>();
  const pending: { track: Track; tr: RTCRtpTransceiver }[] = [];

  for (const t of target.tracks) {
    if (t.kind === 'video' || t.kind === 'audio') {
      if (t.direction === 'receive') {
        const tr = pc.addTransceiver(t.kind, { direction: 'recvonly' });
        enableCaptureTime(tr);
        pending.push({ track: t, tr });
      } else {
        const local = opts.sendTracks?.[t.id];
        if (!local) throw new LiveConnectError(`no local media for send track ${t.id}`);
        pc.addTransceiver(local, { direction: 'sendonly' });
      }
    } else {
      const dc = pc.createDataChannel(t.id, t.reliable ? { ordered: true } : { ordered: false, maxRetransmits: 0 });
      channels.set(t.id, dc);
      if (t.direction === 'receive') {
        const seq = new SequenceTracker();
        dc.onmessage = (ev) => {
          const rec = typeof ev.data === 'string' ? parseRecord(ev.data) : null;
          if (rec) opts.onRecord?.(t.id, rec, seq.next(rec.seq));
        };
      }
    }
  }

  pc.ontrack = (ev) => {
    // Prefer the track's ID if the browser exposes the server's msid; else the
    // transceiver the client created for that track, by mid.
    const byId = target.tracks.find((t) => t.id === ev.track.id && t.direction === 'receive');
    const track = byId ?? byMid.get(ev.transceiver.mid ?? '');
    if (!track) return;
    media.set(track.id, ev.track);
    mappedBy.set(track.id, byId ? 'msid' : 'mid');
  };

  let ended = false;
  const end = (reason: string) => {
    if (ended) return;
    ended = true;
    opts.onEnded?.(reason);
  };
  pc.onconnectionstatechange = () => {
    if (pc.connectionState === 'failed' || pc.connectionState === 'closed') end(pc.connectionState);
  };

  await pc.setLocalDescription(await pc.createOffer());
  await waitForGathering(pc, opts.gatherTimeoutMs ?? 3000);
  for (const p of pending) if (p.tr.mid) byMid.set(p.tr.mid, p.track);

  let resp: Response;
  try {
    resp = await fetch(url, {
      method: 'POST',
      headers: { ...headers, 'Content-Type': 'application/sdp' },
      body: pc.localDescription!.sdp,
      // Never cookies or other ambient credentials, whatever the offer says.
      credentials: 'omit',
      // The files extension's Redirects rule: never follow a redirect.
      redirect: 'error',
    });
  } catch (e) {
    pc.close();
    throw new LiveConnectError('offer request failed: ' + (e as Error).message);
  }
  const body = await resp.text();
  if (resp.status !== 201) {
    pc.close();
    throw new LiveConnectError(`offer rejected: ${resp.status} ${body.trim()}`, resp.status);
  }
  // The session URL must stay on the offer's origin; otherwise a server could
  // point the client's DELETE, with the offer's headers, anywhere.
  let location: URL;
  try {
    location = sessionUrl(resp.headers.get('Location'), url);
  } catch (e) {
    pc.close();
    throw e;
  }
  const { sdp, removed } = filterCandidates(body, opts.policy?.allowNetworks ?? []);
  await pc.setRemoteDescription({ type: 'answer', sdp });

  return {
    pc, location: location.toString(), media, mappedBy, channels, removedCandidates: removed,
    async close() {
      try {
        await fetch(location, { method: 'DELETE', headers, credentials: 'omit', redirect: 'error' });
      } finally {
        pc.close();
        end('closed by client');
      }
    },
  };
}

/**
 * Browsers do not offer the capture time header extension by default, and in
 * WHEP the client makes the offer, so turn it on where the browser supports
 * header extension control. Without it, receivers align tracks by RTCP sender
 * reports only.
 */
function enableCaptureTime(tr: RTCRtpTransceiver) {
  const t = tr as RTCRtpTransceiver & {
    getHeaderExtensionsToNegotiate?: () => { uri: string; direction: string }[];
    setHeaderExtensionsToNegotiate?: (exts: { uri: string; direction: string }[]) => void;
  };
  if (!t.getHeaderExtensionsToNegotiate || !t.setHeaderExtensionsToNegotiate) return;
  const exts = t.getHeaderExtensionsToNegotiate();
  for (const e of exts) if (e.uri === ABS_CAPTURE_TIME && e.direction === 'stopped') e.direction = 'recvonly';
  try {
    t.setHeaderExtensionsToNegotiate(exts);
  } catch {
    // Not supported for this extension; carry on without it.
  }
}

const ABS_CAPTURE_TIME = 'http://www.webrtc.org/experiments/rtp-hdrext/abs-capture-time';

function waitForGathering(pc: RTCPeerConnection, timeoutMs: number): Promise<void> {
  if (pc.iceGatheringState === 'complete') return Promise.resolve();
  return new Promise((resolve) => {
    const done = () => {
      pc.removeEventListener('icegatheringstatechange', check);
      clearTimeout(timer);
      resolve();
    };
    const check = () => pc.iceGatheringState === 'complete' && done();
    const timer = setTimeout(done, timeoutMs);
    pc.addEventListener('icegatheringstatechange', check);
  });
}
