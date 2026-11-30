import type { LiveRecord } from './types.js';

/** Parses one data channel message as a record; returns null if it is not one. */
export function parseRecord(text: string): LiveRecord | null {
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch {
    return null;
  }
  if (!v || typeof v !== 'object') return null;
  const r = v as Record<string, unknown>;
  if (typeof r.ts !== 'number' || !Number.isFinite(r.ts)) return null;
  if (typeof r.seq !== 'number' || !Number.isInteger(r.seq) || r.seq < 0) return null;
  if (!('data' in r)) return null;
  return { ts: r.ts, seq: r.seq, data: r.data };
}

/** Tracks a record sequence and counts gaps and reordering. */
export class SequenceTracker {
  private expected = 0;
  gaps = 0;
  count = 0;
  /** Returns true if the record arrived in sequence. */
  next(seq: number): boolean {
    this.count++;
    const ok = seq === this.expected;
    if (!ok) this.gaps++;
    this.expected = seq + 1;
    return ok;
  }
}
