/** The extension identifier. */
export const EXTENSION_ID = 'io.github.yophon/live';

export type Kind = 'video' | 'audio' | 'text' | 'data';
export type Direction = 'receive' | 'send';

/** Settings a client declares under the extension identifier. */
export interface ClientSettings {
  transports: string[];
  directions?: Direction[];
  kinds?: Kind[];
  revision?: string;
}

/** Settings a server advertises under the extension identifier. */
export interface ServerSettings {
  transports: string[];
  maxSessions?: number;
  revision?: string;
}

export interface TrackRequest {
  kind: Kind;
  direction?: Direction;
  maxFps?: number;
  maxWidth?: number;
  maxHeight?: number;
  maxBitrate?: number;
  sampleRate?: number;
  channels?: number;
}

/** The live request a client puts in a tools/call request's _meta. A ceiling. */
export interface LiveRequest {
  tracks?: TrackRequest[];
  transports?: string[];
  maxDurationMs?: number;
}

export interface Track {
  id: string;
  kind: Kind;
  direction: Direction;
  reliable: boolean;
  granted?: Record<string, number>;
  label?: string;
}

export interface IceServer {
  urls: string[];
  username?: string;
  credential?: string;
}

export interface TransportOffer {
  type: string;
  url?: string;
  path?: string;
  headers?: Record<string, string>;
  credentials: 'omit' | 'include';
  iceServers?: IceServer[];
}

/** A live target, returned in a tool result's _meta. */
export interface LiveTarget {
  sessionId: string;
  expiresAt: string;
  tracks: Track[];
  transports: TransportOffer[];
}

/** The annotation a server puts in a tool definition's _meta. */
export interface ToolMeta {
  tracks: { kind: Kind; direction: Direction }[];
  only?: boolean;
}

/** One text or data record, one data channel message. */
export interface LiveRecord<T = unknown> {
  ts: number;
  seq: number;
  data: T;
}
