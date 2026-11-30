import { EXTENSION_ID, type ClientSettings, type LiveRequest, type LiveTarget } from './types.js';

/** A JSON value, as capability settings must be. */
export type Json = string | number | boolean | null | Json[] | { [key: string]: Json };

/** The capabilities fragment a client declares: `{ extensions: { [EXTENSION_ID]: settings } }`. */
export function liveCapabilities(settings: ClientSettings = { transports: ['whep', 'whip'], directions: ['receive', 'send'] }) {
  return { extensions: { [EXTENSION_ID]: settings as unknown as { [key: string]: Json } } };
}

/** The `_meta` to put on a tools/call request to send a live request. */
export function liveRequestMeta(request: LiveRequest): Record<string, unknown> {
  return { [EXTENSION_ID]: { request } };
}

/** Reads the server's advertised settings from its capabilities, if any. */
export function serverSettingsFrom(capabilities: { extensions?: Record<string, unknown> } | undefined) {
  return capabilities?.extensions?.[EXTENSION_ID] as { transports?: string[]; maxSessions?: number } | undefined;
}

/** Reads the live targets from a tool result's `_meta`. */
export function targetsFromResult(result: { _meta?: Record<string, unknown> } | undefined): LiveTarget[] {
  const meta = result?._meta?.[EXTENSION_ID] as { sessions?: LiveTarget[] } | undefined;
  return Array.isArray(meta?.sessions) ? meta.sessions : [];
}

/** Revisions of the extension this client implements. Absent means the initial revision. */
export const KNOWN_REVISIONS: (string | undefined)[] = [undefined];

/**
 * Whether a server's capabilities let this client use the extension: the
 * server must advertise it (LIVE-CAP-2), with a revision this client knows
 * (LIVE-CAP-1).
 */
export function supportsLive(capabilities: { extensions?: Record<string, unknown> } | undefined): boolean {
  const s = capabilities?.extensions?.[EXTENSION_ID] as { revision?: string } | undefined;
  if (!s || typeof s !== 'object') return false;
  return KNOWN_REVISIONS.includes(s.revision);
}
