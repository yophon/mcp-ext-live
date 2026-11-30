import { filterCandidates, validateTarget, type TargetPolicy } from './validate.js';
import { parseRecord, SequenceTracker } from './records.js';
import type { LiveRecord, LiveTarget, Track, TransportOffer } from './types.js';

export interface ConnectOptions {
  policy?: TargetPolicy;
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
 * Connects to a live target over WHEP or WHIP in a browser. Validates the
 * target first and throws if it breaks the rules or the policy.
 */
export async function connectLive(target: LiveTarget, opts: ConnectOptions = {}): Promise<LiveConnection> {
  const problems = validateTarget(target, opts.policy);
  if (problems.length) throw new LiveConnectError('invalid live target: ' + problems.join('; '));
  const offer = pickOffer(target);
  if (!offer) throw new LiveConnectError('no supported transport offer');
  const url = offer.url ?? new URL(offer.path!, opts.policy?.mcpUrl).toString();

  const pc = new RTCPeerConnection({
    iceServers: (offer.iceServers ?? []).map((s) => ({ urls: s.urls, username: s.username, credential: s.credential })),
  });
  const media = new Map<string, MediaStreamTrack>();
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
    // Servers set the media track ID to the Track.id (msid). Fall back to the
    // transceiver order if the browser does not expose it.
    const known = target.tracks.find((t) => t.id === ev.track.id);
    const id = known?.id ?? byMid.get(ev.transceiver.mid ?? '')?.id;
    if (id) media.set(id, ev.track);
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

  const headers: Record<string, string> = { ...(offer.headers ?? {}), 'Content-Type': 'application/sdp' };
  let resp: Response;
  try {
    resp = await fetch(url, {
      method: 'POST', headers, body: pc.localDescription!.sdp,
      credentials: offer.credentials === 'include' ? 'include' : 'omit',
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
  const location = new URL(resp.headers.get('Location') ?? url, url).toString();
  const { sdp, removed } = filterCandidates(body, opts.policy?.allowNetworks ?? []);
  await pc.setRemoteDescription({ type: 'answer', sdp });

  return {
    pc, location, media, channels, removedCandidates: removed,
    async close() {
      try {
        await fetch(location, { method: 'DELETE', credentials: offer.credentials === 'include' ? 'include' : 'omit', redirect: 'error' });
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
