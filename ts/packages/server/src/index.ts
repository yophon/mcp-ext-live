/**
 * Server side of the io.github.yophon/live extension for the official
 * TypeScript MCP SDK (`@modelcontextprotocol/server` v2). Shaped like the SDK's
 * own extensions: a class with an `id` and an `attach(mcp)` that declares the
 * capability; tools that open live sessions are registered through it.
 *
 * Media is not handled here. A {@linkcode LiveBackend} opens sessions on a
 * media endpoint; {@linkcode RemoteMediaBackend} uses the Go reference media
 * endpoint's internal API.
 */
import { McpServer, MissingRequiredClientCapabilityError } from '@modelcontextprotocol/server';
import {
  EXTENSION_ID, type ClientSettings, type Direction, type Kind, type LiveRequest, type LiveTarget,
  type Track, type TrackRequest,
} from '@yophon/mcp-ext-live-client';

export { EXTENSION_ID };

/** What a server can provide for one track. `max` holds its ceilings, such as `maxFps`. */
export interface TrackCapability {
  id: string;
  kind: Kind;
  direction: Direction;
  reliable?: boolean;
  label?: string;
  max?: Record<string, number>;
  /** Which media source feeds the track; passed to the backend. */
  source: string;
}

/** A session to open on the media endpoint. */
export interface SessionSpec {
  bindings: { track: Track; source: string }[];
  transports: string[];
  ttlMs: number;
  description: string;
  principal: string;
}

export interface LiveBackend {
  open(spec: SessionSpec): Promise<LiveTarget>;
  end(sessionId: string, reason: string): Promise<void>;
}

export class SessionRefused extends Error {}
export class TooManySessions extends Error {}

export class NoCommonTransport extends Error {}
export class NoTracks extends Error {}

/**
 * Reads the client's settings for this extension from its per-request
 * capabilities. Pass the request's envelope (`ctx.mcpReq.envelope`, where the
 * SDK puts the reserved `_meta` keys) or a raw `_meta` object.
 */
export function clientSettingsFrom(meta: Record<string, unknown> | undefined): ClientSettings | undefined {
  const caps = meta?.['io.modelcontextprotocol/clientCapabilities'] as { extensions?: Record<string, unknown> } | undefined;
  const raw = caps?.extensions?.[EXTENSION_ID] as Partial<ClientSettings> | undefined;
  if (!raw || typeof raw !== 'object') return undefined;
  return {
    transports: Array.isArray(raw.transports) ? raw.transports : [],
    directions: Array.isArray(raw.directions) && raw.directions.length ? raw.directions : ['receive'],
    kinds: Array.isArray(raw.kinds) ? raw.kinds : undefined,
  };
}

/** Reads the live request from a tools/call request's `_meta`. */
export function liveRequestFrom(meta: Record<string, unknown> | undefined): LiveRequest | undefined {
  const v = meta?.[EXTENSION_ID] as { request?: LiveRequest } | undefined;
  return v?.request;
}

const PARAMS = ['maxFps', 'maxWidth', 'maxHeight', 'maxBitrate', 'sampleRate', 'channels'] as const;

/**
 * Decides which tracks to open: those whose kind and direction the client
 * declared and, if the request lists tracks, that it asks for. Each parameter
 * is the smaller of the server's ceiling and the request's.
 */
export function grant(caps: TrackCapability[], client: ClientSettings, req?: LiveRequest): Track[] {
  const reqs = req?.tracks ?? [];
  const used = reqs.map(() => false);
  const out: Track[] = [];
  for (const c of caps) {
    if (client.kinds && !client.kinds.includes(c.kind)) continue;
    if (!(client.directions ?? ['receive']).includes(c.direction)) continue;
    let r: TrackRequest | undefined;
    if (reqs.length) {
      const i = reqs.findIndex((x, j) => !used[j] && x.kind === c.kind && (x.direction ?? 'receive') === c.direction);
      if (i < 0) continue;
      used[i] = true;
      r = reqs[i];
    }
    const granted: Record<string, number> = {};
    for (const [k, max] of Object.entries(c.max ?? {})) {
      const want = r && PARAMS.includes(k as (typeof PARAMS)[number]) ? (r as unknown as Record<string, unknown>)[k] : undefined;
      granted[k] = typeof want === 'number' && want > 0 && want < max ? want : max;
    }
    out.push({ id: c.id, kind: c.kind, direction: c.direction, reliable: !!c.reliable, label: c.label,
      ...(Object.keys(granted).length ? { granted } : {}) });
  }
  if (!out.length) throw new NoTracks('no track the client can handle');
  return out;
}

/** WHEP for receive-only sessions, WHIP when any track is sent by the client. */
export function chooseTransports(server: string[], client: ClientSettings, req: LiveRequest | undefined, hasSend: boolean): string[] {
  const fits = (t: string) => server.includes(t) && client.transports.includes(t) && t === (hasSend ? 'whip' : 'whep');
  const order = req?.transports?.length ? req.transports : server;
  const out = [...new Set(order.filter(fits))];
  if (!out.length) throw new NoCommonTransport('no transport type in common with the client');
  return out;
}

export interface LiveToolConfig {
  title?: string;
  description: string;
  /** Plain words for the session, used in the result text and the consent prompt. */
  summary: string;
  tracks: TrackCapability[];
  /** The tool does nothing useful without the extension. Default true. */
  only?: boolean;
}

export interface LiveExtensionOptions {
  backend: LiveBackend;
  transports?: string[];
  maxSessions?: number;
  /** Session lifetime when the request does not ask for less. Default 10 minutes. */
  defaultTtlMs?: number;
  /** Who is calling, for maxSessions. Default: one principal for everyone. */
  principalOf?: (ctx: { http?: { authInfo?: { clientId?: string } } }) => string;
}

function errorResult(text: string) {
  return { isError: true, content: [{ type: 'text' as const, text }] };
}

/** The live sessions extension for one MCP server. */
export class LiveExtension {
  readonly id = EXTENSION_ID;
  readonly #opts: Required<Omit<LiveExtensionOptions, 'principalOf'>> & Pick<LiveExtensionOptions, 'principalOf'>;
  readonly #onlyTools = new Set<string>();

  constructor(opts: LiveExtensionOptions) {
    this.#opts = { transports: ['whep', 'whip'], maxSessions: 4, defaultTtlMs: 10 * 60_000, ...opts };
  }

  /** Declares the capability on `mcp`. Call before connecting. */
  attach(mcp: McpServer): void {
    mcp.server.registerCapabilities({
      extensions: { [EXTENSION_ID]: { transports: this.#opts.transports, maxSessions: this.#opts.maxSessions } },
    });
  }

  /**
   * Wraps a server builder for `createMcpHandler`, given the request's parsed
   * JSON-RPC body:
   *
   * - for a `tools/list` that did not declare the extension, builds the server
   *   with `hideLiveOnly: true`, so tools that only open live sessions are not
   *   listed (Backward Compatibility);
   * - for a `tools/call` of such a tool without the extension, answers with the
   *   `-32021` protocol error. McpServer turns errors thrown by a tool into
   *   `isError` results, so this check runs before the tool.
   *
   * The builder must register live-only tools through `registerLiveTool` only
   * when `hideLiveOnly` is false.
   */
  serverFor(body: unknown, build: (opts: { hideLiveOnly: boolean }) => McpServer): McpServer {
    const msg = (body ?? {}) as { method?: string; params?: { name?: string; _meta?: Record<string, unknown> } };
    const declared = !!clientSettingsFrom(msg.params?._meta);
    if (!declared && msg.method === 'tools/call' && msg.params?.name && this.#onlyTools.has(msg.params.name)) {
      const refuse = new McpServer({ name: 'live-extension', version: '0' });
      refuse.server.registerCapabilities({ tools: {} });
      refuse.server.setRequestHandler('tools/call', () => {
        throw new MissingRequiredClientCapabilityError(
          { requiredCapabilities: { extensions: { [EXTENSION_ID]: {} } } },
          `this tool requires the ${EXTENSION_ID} extension`);
      });
      return refuse;
    }
    return build({ hideLiveOnly: !declared && msg.method === 'tools/list' });
  }

  /** Registers a tool that opens a live session, annotated in its `_meta`. */
  registerLiveTool(mcp: McpServer, name: string, config: LiveToolConfig) {
    const only = config.only ?? true;
    if (only) this.#onlyTools.add(name);
    const annotation = { tracks: config.tracks.map((t) => ({ kind: t.kind, direction: t.direction })), only };
    return mcp.registerTool(name, {
      title: config.title,
      description: config.description,
      _meta: { [EXTENSION_ID]: annotation },
    }, async (ctx) => this.#open(config, ctx as never));
  }

  async #open(config: LiveToolConfig, ctx: { mcpReq: { _meta?: Record<string, unknown>; envelope?: Record<string, unknown> }; http?: { authInfo?: { clientId?: string } } }) {
    const meta = ctx.mcpReq._meta as Record<string, unknown> | undefined;
    const client = clientSettingsFrom(ctx.mcpReq.envelope) ?? clientSettingsFrom(meta);
    if (!client) {
      throw new MissingRequiredClientCapabilityError({ requiredCapabilities: { extensions: { [EXTENSION_ID]: {} } } },
        `this tool requires the ${EXTENSION_ID} extension`);
    }
    const req = liveRequestFrom(meta);
    let tracks: Track[];
    let transports: string[];
    try {
      tracks = grant(config.tracks, client, req).map(normalizeVideo);
      transports = chooseTransports(this.#opts.transports, client, req, tracks.some((t) => t.direction === 'send'));
    } catch (e) {
      return errorResult(`Cannot open a live session: ${(e as Error).message}`);
    }
    let ttlMs = this.#opts.defaultTtlMs;
    if (req?.maxDurationMs && req.maxDurationMs > 0) ttlMs = Math.min(ttlMs, req.maxDurationMs);
    const sources = new Map(config.tracks.map((t) => [t.id, t.source]));
    let target: LiveTarget;
    try {
      target = await this.#opts.backend.open({
        bindings: tracks.map((track) => ({ track, source: sources.get(track.id)! })),
        transports, ttlMs, description: `Live session: ${config.summary}`,
        principal: this.#opts.principalOf?.(ctx) ?? 'local',
      });
    } catch (e) {
      if (e instanceof SessionRefused) return errorResult('The person at the device declined the live session.');
      if (e instanceof TooManySessions) return errorResult('Too many live sessions are open. End one first.');
      throw e;
    }
    return {
      content: [{ type: 'text' as const, text: `Live session ${target.sessionId} opened with ${config.summary}. It ends at ${target.expiresAt} unless stopped earlier.` }],
      _meta: { [EXTENSION_ID]: { sessions: [target] } },
    };
  }
}

/** Rounds granted video sizes down to even numbers, as encoders need, so granted reports what is used. */
function normalizeVideo(t: Track): Track {
  if (t.kind !== 'video' || !t.granted) return t;
  const g = { ...t.granted };
  for (const k of ['maxWidth', 'maxHeight']) if (g[k] != null) g[k] = Math.max(64, g[k] & ~1);
  return { ...t, granted: g };
}

/**
 * Opens and ends sessions on the Go reference media endpoint
 * (`live-demo -mode=media -internal-secret ...`) through its internal API.
 */
export class RemoteMediaBackend implements LiveBackend {
  constructor(readonly baseUrl: string, readonly secret: string) {}

  async open(spec: SessionSpec): Promise<LiveTarget> {
    const resp = await fetch(`${this.baseUrl}/internal/sessions`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Internal-Secret': this.secret },
      // Go's time.Duration travels as nanoseconds.
      body: JSON.stringify({ bindings: spec.bindings, transports: spec.transports, ttl: spec.ttlMs * 1e6,
        description: spec.description, principal: spec.principal }),
    });
    const text = await resp.text();
    if (resp.status === 403) throw new SessionRefused(text.trim());
    if (resp.status === 429) throw new TooManySessions(text.trim());
    if (!resp.ok) throw new Error(`media endpoint: ${resp.status} ${text.trim()}`);
    return JSON.parse(text) as LiveTarget;
  }

  async end(sessionId: string, reason: string): Promise<void> {
    const resp = await fetch(`${this.baseUrl}/internal/sessions/${encodeURIComponent(sessionId)}?reason=${encodeURIComponent(reason)}`, {
      method: 'DELETE', headers: { 'X-Internal-Secret': this.secret },
    });
    if (!resp.ok) throw new Error(`media endpoint: ${resp.status}`);
  }
}
export * from './demo.js';
