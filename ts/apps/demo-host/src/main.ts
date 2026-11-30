import { Client, StreamableHTTPClientTransport } from '@modelcontextprotocol/client';
import {
  checkGrants, connectLive, decodeBarcode, EXTENSION_ID, liveCapabilities, liveRequestMeta, serverSettingsFrom, supportsLive,
  targetsFromResult, validateTarget, type LiveConnection, type LiveRequest, type LiveTarget, type TargetPolicy,
} from '@yophon/mcp-ext-live-client';
import { askClaude, buildContent, grabFrame, previewRequest, type Sample } from './model.js';

const $ = <T extends HTMLElement = HTMLElement>(id: string) => document.getElementById(id) as T;
const params = new URLSearchParams(location.search);

let client: Client | undefined;
let conn: LiveConnection | undefined;
let target: LiveTarget | undefined;
let countdownTimer: number | undefined;
const latencies: number[] = [];
const recordLatencies: number[] = [];
const captureToPresent: number[] = [];
/** Barcode capture time minus the capture time the RTP header extension reports, per frame. */
const extVsBarcode: number[] = [];
let framesSeen = 0;
let recordsSeen = 0;
let gapsSeen = 0;
const pendingRecords: Sample['records'] = [];
let samples: Sample[] = [];
let sampleTimer: number | undefined;

$<HTMLInputElement>('mcp-url').value = params.get('mcp') ?? (location.pathname.startsWith('/app/') ? `${location.origin}/mcp` : 'http://127.0.0.1:8090/mcp');

function policy(): TargetPolicy {
  const local = $<HTMLInputElement>('allow-local').checked;
  return {
    mcpUrl: $<HTMLInputElement>('mcp-url').value,
    allowHttpLoopback: local,
    allowNetworks: local ? ['loopback', 'private', 'link-local'] : [],
    // Send captured audio only to the MCP server's own origin.
    sendOrigins: [new URL($<HTMLInputElement>('mcp-url').value).origin],
  };
}

/** Redacts the secret part of transport URLs before showing a target. */
function redact(t: LiveTarget) {
  return {
    ...t,
    transports: t.transports.map((o) => ({ ...o, url: o.url?.replace(/(\/live\/[^/]+\/)[^/]+/, '$1…') })),
  };
}

async function connect() {
  const url = $<HTMLInputElement>('mcp-url').value;
  client = new Client({ name: 'live-demo-host', version: '0.1.0' }, {
    capabilities: liveCapabilities(),
    versionNegotiation: { mode: { pin: '2026-07-28' } },
  });
  await client.connect(new StreamableHTTPClientTransport(new URL(url)));
  const settings = serverSettingsFrom(client.getServerCapabilities() as never);
  const tools = (await client.listTools()).tools;
  $('server-info').textContent = `Connected. Server advertises the live extension: ${settings ? JSON.stringify(settings) : 'no'}\n` +
    tools.map((t) => `• ${t.name} — ${t.description ?? ''}`).join('\n');
  const sel = $<HTMLSelectElement>('tool');
  sel.innerHTML = '';
  // Tools that open live sessions say so in their _meta (Tool Annotation).
  const liveTools = tools.filter((t) => (t._meta as Record<string, unknown> | undefined)?.[EXTENSION_ID]);
  for (const t of liveTools) sel.add(new Option(t.name, t.name));
  sel.value = params.get('tool') ?? (tools.some((t) => t.name === 'open_test_pattern') ? 'open_test_pattern' : sel.value);
  // Do not use the extension with a server that did not advertise it.
  $<HTMLButtonElement>('open').disabled = sel.options.length === 0 || !supportsLive(client.getServerCapabilities() as never);
  updateSendSource();
}

function updateSendSource() {
  $('send-source-wrap').hidden = $<HTMLSelectElement>('tool').value !== 'open_audio_meter';
}

async function sendTrack(): Promise<MediaStreamTrack> {
  if ($<HTMLSelectElement>('send-source').value === 'mic') {
    const s = await navigator.mediaDevices.getUserMedia({ audio: true });
    return s.getAudioTracks()[0];
  }
  const ctx = new AudioContext();
  const osc = ctx.createOscillator();
  const gain = ctx.createGain();
  const dest = ctx.createMediaStreamDestination();
  osc.frequency.value = 330;
  gain.gain.value = 0.2;
  // Pulse the tone so the level meter moves.
  setInterval(() => (gain.gain.value = gain.gain.value > 0.1 ? 0.02 : 0.2), 700);
  osc.connect(gain).connect(dest);
  osc.start();
  return dest.stream.getAudioTracks()[0];
}

async function open() {
  if (!client) return;
  await stop();
  const tool = $<HTMLSelectElement>('tool').value;
  const req: LiveRequest = {
    tracks: [
      { kind: 'video', maxFps: +$<HTMLInputElement>('fps').value, maxWidth: +$<HTMLInputElement>('width').value, maxHeight: +$<HTMLInputElement>('height').value },
      { kind: 'audio' }, { kind: 'text' }, { kind: 'audio', direction: 'send' },
    ],
    maxDurationMs: +$<HTMLInputElement>('seconds').value * 1000,
  };
  const result = await client.callTool({ name: tool, arguments: {}, _meta: liveRequestMeta(req) });
  const text = (result.content as { type: string; text?: string }[]).filter((c) => c.type === 'text').map((c) => c.text).join(' ');
  $('tool-result').textContent = (result.isError ? 'Tool error: ' : '') + text;
  const problems = $('problems');
  problems.innerHTML = '';
  const t = targetsFromResult(result as never)[0];
  if (!t) return;
  target = t;
  $('target').textContent = JSON.stringify(redact(t), null, 2);
  for (const p of [...validateTarget(t, policy()), ...checkGrants(t, req)]) problems.append(Object.assign(document.createElement('li'), { textContent: p }));

  const sendTracks: Record<string, MediaStreamTrack> = {};
  for (const tr of t.tracks) if (tr.direction === 'send' && tr.kind === 'audio') sendTracks[tr.id] = await sendTrack();

  showSession(t);
  // ?turn=turn:host:port&turnUser=..&turnPass=..&relay=1 uses a TURN server the
  // host chose, ignoring the server's iceServers, and relayed candidates only.
  const turn = params.get('turn');
  conn = await connectLive(t, {
    policy: policy(), sendTracks,
    ...(turn ? { iceServers: [{ urls: [turn], username: params.get('turnUser') ?? '', credential: params.get('turnPass') ?? '' }] } : {}),
    relayOnly: params.get('relay') === '1',
    onRecord: (track, rec, inSeq) => {
      recordsSeen++;
      if (!inSeq) gapsSeen++;
      recordLatencies.push(Date.now() - rec.ts);
      pendingRecords.push({ track, ts: rec.ts, data: rec.data });
      appendRecord(track, rec.ts, rec.data);
    },
    onEnded: (reason) => endedUI(reason),
  });
  attachMedia(t, conn);
  if (params.get('auto')) (window as unknown as { __conn: LiveConnection }).__conn = conn;
}

function showSession(t: LiveTarget) {
  $('session').hidden = false;
  $('ended').hidden = true;
  $('session-id').textContent = t.sessionId;
  $('media').innerHTML = '';
  $('records').innerHTML = '';
  for (const tr of t.tracks) {
    if ((tr.kind === 'text' || tr.kind === 'data') && tr.direction === 'receive') {
      const box = document.createElement('div');
      box.innerHTML = `<strong>${tr.label ?? tr.id}</strong> <span class="muted small">${tr.kind}, ${tr.reliable ? 'reliable' : 'unreliable'}</span><div class="log" id="log-${tr.id}"></div>`;
      $('records').append(box);
    }
  }
  const badge = $('live-badge');
  badge.hidden = false;
  const exp = Date.parse(t.expiresAt);
  clearInterval(countdownTimer);
  const tick = () => ($('countdown').textContent = `${Math.max(0, Math.round((exp - Date.now()) / 1000))}s`);
  tick();
  countdownTimer = window.setInterval(tick, 1000);
  $<HTMLButtonElement>('sample-start').disabled = false;
}

function attachMedia(t: LiveTarget, c: LiveConnection) {
  for (const tr of t.tracks) {
    if (tr.direction !== 'receive') continue;
    const track = c.media.get(tr.id);
    if (!track) continue;
    const tile = document.createElement('div');
    tile.className = tr.kind === 'video' ? 'tile' : 'tile audio';
    if (tr.kind === 'video') {
      const video = Object.assign(document.createElement('video'), { autoplay: true, muted: true, playsInline: true });
      video.dataset.track = tr.id;
      video.srcObject = new MediaStream([track]);
      const stats = Object.assign(document.createElement('div'), { className: 'stats' });
      tile.append(video, stats);
      measure(video, stats, c.pc.getReceivers().find((r) => r.track === track));
    } else {
      const audio = Object.assign(document.createElement('audio'), { autoplay: true, muted: true, controls: true });
      audio.srcObject = new MediaStream([track]);
      tile.append(Object.assign(document.createElement('div'), { textContent: `${tr.label ?? tr.id} (muted; use the controls to listen)` }), audio);
    }
    $('media').append(tile);
  }
}

/**
 * Measures glass-to-glass latency per displayed frame: the capture time in the
 * test pattern's barcode against the time the frame is presented.
 */
function measure(video: HTMLVideoElement, stats: HTMLElement, receiver?: RTCRtpReceiver) {
  const canvas = document.createElement('canvas');
  const ctx = canvas.getContext('2d', { willReadFrequently: true })!;
  let last = performance.now();
  let frames = 0;
  let fps = 0;
  const onFrame: VideoFrameRequestCallback = (_now, meta) => {
    framesSeen++;
    frames++;
    const w = 640;
    const h = Math.max(1, Math.round((video.videoHeight / video.videoWidth) * w));
    if (canvas.width !== w) { canvas.width = w; canvas.height = h; }
    const band = Math.ceil((w / 80) * 3);
    ctx.drawImage(video, 0, 0, w, h);
    const ms = decodeBarcode({ width: w, height: band, data: ctx.getImageData(0, 0, w, band).data });
    if (ms != null) {
      latencies.push(Date.now() - ms);
      // The capture time header extension, as the browser exposes it: NTP ms.
      const src = receiver?.getSynchronizationSources()[0] as (RTCRtpSynchronizationSource & { captureTimestamp?: number }) | undefined;
      if (src?.captureTimestamp) extVsBarcode.push(Math.round(ms - (src.captureTimestamp - NTP_UNIX_OFFSET_MS)));
    }
    if (performance.now() - last > 1000) {
      fps = frames / ((performance.now() - last) / 1000);
      frames = 0;
      last = performance.now();
    }
    const lat = latencies.length ? percentile(latencies.slice(-60), 50) : null;
    let cap = '';
    if (meta.captureTime != null) {
      const d = Math.round(meta.expectedDisplayTime - meta.captureTime);
      captureToPresent.push(d);
      cap = ` · capture→present ${d} ms`;
    }
    stats.textContent = `${meta.width}x${meta.height} · ${fps.toFixed(0)} fps${lat != null ? ` · glass-to-glass p50 ${lat} ms` : ''}${cap}`;
    video.requestVideoFrameCallback(onFrame);
  };
  video.requestVideoFrameCallback(onFrame);
}

const NTP_UNIX_OFFSET_MS = 2208988800000;

function percentile(values: number[], p: number) {
  const s = [...values].sort((a, b) => a - b);
  return s[Math.min(s.length - 1, Math.floor((p / 100) * (s.length - 1)))];
}

function appendRecord(track: string, ts: number, data: unknown) {
  const log = document.getElementById(`log-${track}`);
  if (!log) return;
  const line = document.createElement('div');
  const d = data as { level?: string; line?: string };
  if (d?.level === 'error') line.className = 'error';
  line.textContent = `${new Date(ts).toISOString().slice(11, 23)} ${d?.line ?? JSON.stringify(data)}`;
  log.append(line);
  while (log.childElementCount > 200) log.firstElementChild!.remove();
  log.scrollTop = log.scrollHeight;
}

function endedUI(reason: string) {
  $('ended').hidden = false;
  $('ended').textContent = `Session ended: ${reason}.`;
  $('live-badge').hidden = true;
  clearInterval(countdownTimer);
  stopSampling();
}

async function stop() {
  stopSampling();
  if (conn) await conn.close().catch(() => {});
  conn = undefined;
}

// --- Feeding a model ---

async function takeSample() {
  const video = document.querySelector<HTMLVideoElement>('#media video');
  if (!video || !video.videoWidth) return;
  const frame = await grabFrame(video, +$<HTMLInputElement>('sample-width').value, +$<HTMLInputElement>('quality').value);
  const c = document.createElement('canvas');
  c.width = 640;
  c.height = Math.ceil((640 / 80) * 3);
  c.getContext('2d')!.drawImage(video, 0, 0, 640, Math.round((video.videoHeight / video.videoWidth) * 640));
  const at = decodeBarcode({ width: c.width, height: c.height, data: c.getContext('2d')!.getImageData(0, 0, c.width, c.height).data }) ?? Date.now();
  samples.push({ at, ...frame, records: pendingRecords.splice(0) });
  samples = samples.slice(-+$<HTMLInputElement>('keep').value);
  renderSamples();
}

function renderSamples() {
  $('thumbs').innerHTML = '';
  for (const s of samples) $('thumbs').append(Object.assign(document.createElement('img'), { src: `data:image/jpeg;base64,${s.jpegBase64}` }));
  const content = buildContent(samples, $<HTMLInputElement>('question').value);
  const bytes = samples.reduce((n, s) => n + s.jpegBase64.length, 0);
  $('request-size').textContent = `${samples.length} frames, ${(bytes / 1024).toFixed(0)} KB of base64 image data, ${samples.reduce((n, s) => n + s.records.length, 0)} records.`;
  $('request-preview').textContent = JSON.stringify(previewRequest($<HTMLInputElement>('model').value, $<HTMLSelectElement>('effort').value, content), null, 2);
  $<HTMLButtonElement>('send').disabled = samples.length === 0;
}

function stopSampling() {
  clearInterval(sampleTimer);
  sampleTimer = undefined;
  $('sample-start').textContent = 'Start sampling';
}

$('sample-start').onclick = () => {
  if (sampleTimer) return stopSampling();
  void takeSample();
  sampleTimer = window.setInterval(() => void takeSample(), +$<HTMLInputElement>('every').value * 1000);
  $('sample-start').textContent = 'Stop sampling';
};

$('send').onclick = async () => {
  const key = $<HTMLInputElement>('api-key').value.trim();
  if (!key) {
    $('answer').textContent = 'Enter an API key to send.';
    return;
  }
  $('answer').textContent = 'Sending…';
  const content = buildContent(samples, $<HTMLInputElement>('question').value);
  $('answer').textContent = await askClaude(key, $<HTMLInputElement>('model').value,
    $<HTMLSelectElement>('effort').value as 'low' | 'medium' | 'high', content);
};

$('connect').onclick = () => connect().catch((e) => ($('server-info').textContent = `Connect failed: ${e.message}`));
$('open').onclick = () => open().catch((e) => ($('tool-result').textContent = `Open failed: ${e.message}`));
$('stop').onclick = () => void stop();
$('tool').onchange = updateSendSource;

// Automated runs: ?auto=1&tool=...&seconds=N collects measurements for N
// seconds and leaves them in window.__bench.
if (params.get('auto')) {
  (async () => {
    const watchSeconds = +(params.get('watch') ?? 10);
    for (const k of ['fps', 'width', 'height']) if (params.get(k)) $<HTMLInputElement>(k).value = params.get(k)!;
    await connect();
    await open();
    await new Promise((r) => setTimeout(r, watchSeconds * 1000));
    // Which candidates the connection ended up using.
    let candidates: { local?: string; remote?: string } = {};
    if (conn) {
      const stats = await conn.pc.getStats();
      stats.forEach((r) => {
        if (r.type === 'candidate-pair' && r.nominated && r.state === 'succeeded') {
          candidates = { local: stats.get(r.localCandidateId)?.candidateType, remote: stats.get(r.remoteCandidateId)?.candidateType };
        }
      });
    }
    const result = {
      candidates,
      tool: $<HTMLSelectElement>('tool').value,
      grantedVideo: target?.tracks.find((t) => t.kind === 'video')?.granted,
      framesPresented: framesSeen,
      glassToGlassMs: latencies.length ? { p50: percentile(latencies, 50), p95: percentile(latencies, 95), p99: percentile(latencies, 99), samples: latencies.length } : null,
      browserCaptureToPresentMs: captureToPresent.length ? { p50: percentile(captureToPresent, 50), p95: percentile(captureToPresent, 95), samples: captureToPresent.length } : null,
      headerExtVsBarcodeMs: extVsBarcode.length ? { p50: percentile(extVsBarcode, 50), p5: percentile(extVsBarcode, 5), p95: percentile(extVsBarcode, 95), samples: extVsBarcode.length } : null,
      records: recordsSeen, recordGaps: gapsSeen,
      recordLatencyMs: recordLatencies.length ? { p50: percentile(recordLatencies, 50), p95: percentile(recordLatencies, 95) } : null,
      mediaTrackIds: conn ? [...conn.media.keys()] : [],
      mappedBy: conn ? Object.fromEntries(conn.mappedBy) : {},
      removedCandidates: conn?.removedCandidates ?? [],
      problems: [...$('problems').children].map((li) => li.textContent),
    };
    await stop();
    (window as unknown as { __bench: unknown }).__bench = result;
  })().catch((e) => ((window as unknown as { __bench: unknown }).__bench = { error: String(e) }));
}
