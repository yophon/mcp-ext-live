import type { LiveRequest, LiveTarget, Track, TrackRequest } from './types.js';

export type Network = 'loopback' | 'private' | 'link-local';

/** What a client accepts when it validates a live target. */
export interface TargetPolicy {
  /** The MCP address the target came from; used for `credentials: "include"` and `path` targets. */
  mcpUrl?: string;
  /** Allow `http` URLs on loopback, as an operator allowlist may (files extension, Targets). */
  allowHttpLoopback?: boolean;
  /** Networks that are not globally reachable but allowed anyway, for URLs and ICE candidates. */
  allowNetworks?: Network[];
  /**
   * Origins allowed to receive `send` tracks over `credentials: "omit"` offers
   * (Sending Tracks). If set, a target with a send track whose offer URL is on
   * another origin is rejected.
   */
  sendOrigins?: string[];
  /** Current time in ms, for tests. */
  now?: number;
}

const FORBIDDEN_HEADERS = new Set([
  'accept-charset', 'accept-encoding', 'access-control-request-headers', 'access-control-request-method',
  'connection', 'content-length', 'cookie', 'cookie2', 'date', 'dnt', 'expect', 'host', 'keep-alive',
  'origin', 'referer', 'set-cookie', 'te', 'trailer', 'transfer-encoding', 'upgrade', 'via', 'authorization',
]);
const PROXY_HEADERS = new Set(['forwarded', 'x-original-url', 'x-rewrite-url', 'x-http-method-override', 'x-http-method', 'x-method-override']);
const TOKEN = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
const TARGET_MEMBERS = new Set(['sessionId', 'expiresAt', 'tracks', 'transports', '_meta']);
const OFFER_MEMBERS = new Set(['type', 'url', 'path', 'headers', 'credentials', 'iceServers', '_meta']);
const PATH = /^(\/[A-Za-z0-9\-_~.]+)+$/;

/**
 * Checks a live target against the extension's rules, including the files
 * extension's Targets rules that apply to every transport offer. Returns a
 * list of problems; an empty list means the target is acceptable.
 */
export function validateTarget(t: LiveTarget, policy: TargetPolicy = {}): string[] {
  const errs: string[] = [];
  const now = policy.now ?? Date.now();
  if (!t || typeof t !== 'object') return ['target is not an object'];
  if (typeof t.sessionId !== 'string' || t.sessionId === '') errs.push('sessionId is missing');
  const exp = Date.parse(t.expiresAt);
  if (!t.expiresAt || Number.isNaN(exp)) errs.push('expiresAt is missing or not a date');
  else if (exp <= now) errs.push('expiresAt is in the past');
  if (!Array.isArray(t.tracks) || t.tracks.length === 0) errs.push('no tracks');
  const ids = new Set<string>();
  for (const tr of t.tracks ?? []) {
    if (!tr.id) errs.push('a track has no id');
    if (ids.has(tr.id)) errs.push(`duplicate track id ${tr.id}`);
    ids.add(tr.id);
    if (!['video', 'audio', 'text', 'data'].includes(tr.kind)) errs.push(`track ${tr.id}: unknown kind ${tr.kind}`);
    if (!['receive', 'send'].includes(tr.direction)) errs.push(`track ${tr.id}: unknown direction ${tr.direction}`);
    if (typeof tr.reliable !== 'boolean') errs.push(`track ${tr.id}: reliable must be a boolean`);
  }
  if (!Array.isArray(t.transports) || t.transports.length === 0) errs.push('no transport offers');
  for (const k of Object.keys(t)) if (!TARGET_MEMBERS.has(k)) errs.push(`unknown target member ${k}`);
  t.transports?.forEach((o, i) => {
    const where = `transport ${i} (${o.type})`;
    for (const k of Object.keys(o)) if (!OFFER_MEMBERS.has(k)) errs.push(`${where}: unknown member ${k}`);
    if ((o.url == null) === (o.path == null)) errs.push(`${where}: needs exactly one of url and path`);
    if (o.credentials !== 'omit' && o.credentials !== 'include') errs.push(`${where}: credentials must be omit or include`);
    for (const [name, value] of Object.entries(o.headers ?? {})) {
      const n = name.toLowerCase();
      if (!TOKEN.test(name) || /[\r\n\0]/.test(value)) errs.push(`${where}: invalid header ${name}`);
      else if (FORBIDDEN_HEADERS.has(n) || n.startsWith('proxy-') || n.startsWith('sec-')) errs.push(`${where}: forbidden header ${name}`);
      else if ((o.path != null || o.credentials === 'include') && (PROXY_HEADERS.has(n) || n.startsWith('x-forwarded-')))
        errs.push(`${where}: header ${name} not allowed on this target`);
    }
    if (o.path != null && !PATH.test(o.path)) errs.push(`${where}: invalid path`);
    if (o.path != null) {
      // A path target inherits the MCP address's scheme; over http only on loopback by allowlist.
      if (!policy.mcpUrl) errs.push(`${where}: path target without an MCP address`);
      else {
        const m = new URL(policy.mcpUrl);
        if (m.protocol === 'http:' && !(policy.allowHttpLoopback && classifyHost(m.hostname) === 'loopback'))
          errs.push(`${where}: path target over http`);
      }
    }
    if (o.url != null) {
      let u: URL;
      try {
        u = new URL(o.url);
      } catch {
        errs.push(`${where}: url is not absolute`);
        return;
      }
      if (u.username || u.password) errs.push(`${where}: url contains userinfo`);
      const net = classifyHost(u.hostname);
      if (u.protocol === 'http:') {
        if (!(policy.allowHttpLoopback && net === 'loopback')) errs.push(`${where}: url must be https`);
      } else if (u.protocol !== 'https:') errs.push(`${where}: url must be https`);
      if (net && net !== 'global' && !(policy.allowNetworks ?? []).includes(net as Network))
        errs.push(`${where}: ${net} address not allowed by policy`);
      if (o.credentials === 'include') {
        if (!policy.mcpUrl || new URL(policy.mcpUrl).origin !== u.origin)
          errs.push(`${where}: credentials "include" needs the same origin as the MCP server`);
      }
      const sends = (t.tracks ?? []).some((tr) => tr.direction === 'send');
      if (sends && o.credentials === 'omit' && policy.sendOrigins && !policy.sendOrigins.includes(u.origin))
        errs.push(`${where}: sending to ${u.origin} is not in the allowed origins`);
    }
  });
  return errs;
}

/**
 * Checks that every granted parameter is at or below what the request asked
 * for, matching tracks to requests by kind and direction in order.
 */
export function checkGrants(t: LiveTarget, req: LiveRequest | undefined): string[] {
  const reqs = req?.tracks ?? [];
  if (reqs.length === 0) return [];
  const used = reqs.map(() => false);
  const errs: string[] = [];
  for (const tr of t.tracks) {
    const i = reqs.findIndex((r, j) => !used[j] && r.kind === tr.kind && (r.direction ?? 'receive') === tr.direction);
    if (i < 0) {
      errs.push(`track ${tr.id} was not requested`);
      continue;
    }
    used[i] = true;
    for (const [k, v] of Object.entries(tr.granted ?? {})) {
      const want = (reqs[i] as unknown as Record<string, number | undefined>)[k];
      if (typeof want === 'number' && want > 0 && v > want) errs.push(`track ${tr.id}: granted ${k}=${v} above requested ${want}`);
    }
  }
  return errs;
}

/** The track a request entry was matched to, for display. */
export function trackFor(t: LiveTarget, r: TrackRequest): Track | undefined {
  return t.tracks.find((tr) => tr.kind === r.kind && tr.direction === (r.direction ?? 'receive'));
}

/**
 * Classifies a host. IP literals are classified by the IANA special-purpose
 * registries; "localhost" is loopback; other names are "global", because a
 * browser cannot resolve them and its own fetch limits apply.
 */
export function classifyHost(host: string): Network | 'global' | 'reserved' {
  const h = host.replace(/^\[|\]$/g, '').toLowerCase();
  if (h === 'localhost' || h.endsWith('.localhost')) return 'loopback';
  if (h.endsWith('.local')) return 'private';
  const v4 = parseIPv4(h);
  if (v4) return classifyIPv4(v4);
  if (h.includes(':')) return classifyIPv6(h);
  return 'global';
}

function parseIPv4(h: string): number[] | null {
  const m = h.split('.');
  if (m.length !== 4) return null;
  const n = m.map((x) => (/^\d{1,3}$/.test(x) ? Number(x) : NaN));
  return n.every((x) => x >= 0 && x <= 255) ? n : null;
}

function classifyIPv4([a, b, c]: number[]): Network | 'global' | 'reserved' {
  if (a === 127) return 'loopback';
  if (a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 100 && b >= 64 && b <= 127)) return 'private';
  if (a === 169 && b === 254) return 'link-local';
  if (a === 0 || a >= 224 || (a === 192 && b === 0 && (c === 0 || c === 2)) || (a === 198 && (b === 18 || b === 19)) ||
    (a === 198 && b === 51 && c === 100) || (a === 203 && b === 0 && c === 113)) return 'reserved';
  return 'global';
}

function classifyIPv6(h: string): Network | 'global' | 'reserved' {
  if (h === '::1') return 'loopback';
  if (h === '::') return 'reserved';
  const mapped = h.match(/^::ffff:(\d+\.\d+\.\d+\.\d+)$/);
  if (mapped) return classifyIPv4(parseIPv4(mapped[1])!);
  const first = parseInt(h.split(':')[0] || '0', 16);
  if ((first & 0xfe00) === 0xfc00) return 'private';
  if ((first & 0xffc0) === 0xfe80) return 'link-local';
  if ((first & 0xff00) === 0xff00 || h.startsWith('2001:db8')) return 'reserved';
  return 'global';
}

/**
 * Removes ICE candidates whose address the policy does not allow from an SDP
 * answer, as the Network Reach rule requires. Returns the filtered SDP and the
 * removed addresses.
 */
export function filterCandidates(sdp: string, allow: Network[] = []): { sdp: string; removed: string[] } {
  const removed: string[] = [];
  const lines = sdp.split(/\r?\n/).filter((line) => {
    const m = line.match(/^a=candidate:\S+ \d+ \S+ \d+ (\S+) \d+ typ/);
    if (!m) return true;
    const net = classifyHost(m[1]);
    if (net === 'global' || (net !== 'reserved' && allow.includes(net))) return true;
    removed.push(m[1]);
    return false;
  });
  return { sdp: lines.join('\r\n'), removed };
}
