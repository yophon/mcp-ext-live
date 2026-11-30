# Measurements

What a live session costs and delivers, compared with the obvious alternative: a tool that returns a
screenshot, called again and again. All numbers come from the reference implementation in this
repository, on one machine, and are meant to show orders of magnitude, not to rank WebRTC stacks.

Measured on 2026-11-30, Windows 11, one laptop, server and clients on the same machine. Go 1.27.4,
pion/webrtc 4.2.29, FFmpeg 9.0.2 (libvpx VP8, libopus), Microsoft Edge 157 headless.

## What is measured

The test pattern source draws a barcode of its capture time (Unix ms) into every frame, then
encodes the frame. Every frame also carries that capture time in the `abs-capture-time` RTP header
extension. That gives three latency measurements:

- **Capture to arrival** (Go client, [`cmd/live-watch`](../go/cmd/live-watch)): arrival of the last
  packet of a frame minus the capture time in its header extension. It includes rendering, encoding,
  packetizing and the network, not decoding.
- **Glass to glass** (browser, [`demo-host`](../ts/apps/demo-host) in automatic mode): the time a
  decoded frame is handed to the page minus the capture time read back from the barcode in its
  pixels. It includes everything, including the browser's jitter buffer.
- **Snapshot polling** (Go client, `live-watch -snapshot`): the reference server's
  `snapshot_test_pattern` tool renders a frame on request and returns it as a base64 JPEG (quality
  80) in an MCP `ImageContent`. The client calls it back to back and measures arrival minus the
  capture time in the decoded image's barcode. Bandwidth is the size of the JSON-RPC results.

Network conditions are simulated inside the reference server (`live-demo -simulate-rtt`, `-loss`):
MCP responses are delayed by half the round trip before and half after handling, media packets by
half the round trip, and dropped media packets are dropped at random before sending. TCP loss on the
polling path is not simulated.

## Results

### Live session against snapshot polling, 1280x720

| Round trip | Live: frames/s | Live: kbit/s | Live: capture to arrival, p50 / p95 | Polling: frames/s | Polling: kbit/s | Polling: capture to arrival, p50 / p95 |
| - | - | - | - | - | - | - |
| 0 ms (loopback) | 30.2 | 1,072 | 5.8 / 8.5 ms | 49.7 | 21,756 | 13.6 / 16.1 ms |
| 20 ms | 30.3 | 1,103 | 16.1 / 18.8 ms | 24.6 | 10,844 | 23.5 / 27.1 ms |
| 60 ms | 30.3 | 1,113 | 36.3 / 38.5 ms | 12.3 | 5,408 | 44.2 / 46.3 ms |
| 150 ms | 30.3 | 1,132 | 81.0 / 85.0 ms | 5.9 | 2,581 | 88.2 / 90.6 ms |

The live session asked for 30 frames per second and got them at every round trip. Polling with one
caller gets one frame per round trip plus processing, so its frame rate falls as the path gets
longer. A frame costs about 4.6 KB in the live session and about 55 KB as a polled JPEG, because a
video codec sends only what changed. On loopback, polling can exceed the live frame rate, at twenty
times the bandwidth; that is the one case where polling looks good.

Polling more often in parallel would raise its frame rate and multiply both the bandwidth and the
server's work. Latency per frame differs little: about 7 ms in favor of the live session at every
round trip, mostly the cost of encoding a JPEG and base64 per poll. The size difference depends on
the content: the test pattern is easy for a video codec, and a q80 JPEG of each frame is not.

### Lower resolution, loopback

| | Frames/s | kbit/s | Latency p50 / p95 |
| - | - | - | - |
| Live, 640x360 at 15 fps | 15.2 | 345 | 2.0 / 3.0 ms (capture to arrival) |
| Polling, 640x360 | 153.7 | 32,001 | 4.4 / 5.8 ms |

### Packet loss, live session, 1280x720 at 30 fps, loopback

| Loss | Frames/s with their last packet received | kbit/s | Capture to arrival, p50 / p95 |
| - | - | - | - |
| 0% | 30.2 | 1,072 | 5.8 / 8.5 ms |
| 2% | 29.8 | 1,074 | 5.4 / 8.0 ms |
| 10% | 27.0 | 977 | 5.6 / 8.6 ms |

Loss was injected in the sender, on loopback (0 ms round trip), so retransmissions arrive at once.
"Frames with their last packet received" is not the same as frames the receiver could decode; this
shows that latency does not build up under loss, not how a real lossy path looks.

### In a browser, glass to glass

| Session | Frames presented in 10 s | Glass to glass, p50 / p95 | Records: count, gaps, latency p50 |
| - | - | - | - |
| 1280x720 at 30 fps | 231–280 | 95–109 / 124–161 ms | 26, 0, 1 ms |
| 640x360 at 15 fps | 148 | 74–95 / 115–146 ms | 25, 0, 1 ms |

Ranges cover the runs made that day. Most of the glass-to-glass time is the browser's jitter buffer
and rendering, not the network: capture to arrival on the same machine is under 10 ms.

### Track alignment

The draft asks servers to send the capture time of every frame in the `abs-capture-time` RTP header
extension, so that a consumer can align video, audio and text records.

- **Browsers do not offer the extension by default.** In WHEP the client makes the offer, so a server
  cannot add it. Chromium-based browsers can offer it through header extension control
  (`RTCRtpTransceiver.setHeaderExtensionsToNegotiate`); the TypeScript client turns it on.
- **The capture time the browser reports matches the frame.** With the extension negotiated, the
  browser exposes it through `RTCRtpReceiver.getSynchronizationSources()[].captureTimestamp`
  (NTP time). Compared with the barcode of the frame being presented, the difference had a median
  of 1 ms. At the 5th percentile it was one frame (34 ms at 30 fps), because the synchronization
  source reflects the most recent frame received, not the one being drawn. Server and browser shared
  one machine and one clock, so this says nothing about clock skew between machines.
- `requestVideoFrameCallback` metadata did not include `captureTime` in Edge 157.
- Text records carry their own capture time (`ts`), and arrived 1 ms after capture at the median.

### Feeding a realtime model

`live-bridge` decodes a session with FFmpeg and sends it in the Gemini Live API's message shapes:
JPEG frames, 16 kHz 16-bit mono PCM, and text records batched once a second. Against a local
stand-in that decodes each JPEG and reads the test pattern's barcode:

| Frames per second sent | Capture to arrival at the model, per frame | Audio sent |
| - | - | - |
| 2 (test) | 470–540 ms | ~32 KB/s |
| 1 (command line) | ~0.95–1.0 s | ~32 KB/s |

Most of that time is FFmpeg's frame-rate filter, which holds a frame until its interval ends; the
first version, without low-delay input flags, took about 1.5 s. Not measured against the real API.

### Relay-only connections

With the browser told to use a host-chosen TURN server and relayed candidates only (`dev-turn` on
loopback), the selected candidate pair was `relay` on the browser side, the TURN server logged the
allocations, and 73 frames were presented in 5 s at 15 fps requested, against 74 without the relay.
Without relay-only, the browser's selected local candidate was peer-reflexive, the kind a page
cannot filter, which is why the draft offers relay-only as the safe mode.

### Interoperability

- **Generic WHIP client.** FFmpeg's built-in WHIP muxer, which knows nothing about MCP, pushed Opus
  audio into an `open_audio_meter` session using only the URL from the live target: 384 packets in
  8 seconds reached the server. Its connection carries no data channel, so it does not receive the
  `levels` records.
- **Two server SDKs.** The same tools on the TypeScript SDK (`@modelcontextprotocol/server`) open
  sessions on the Go media endpoint; the Go client and the browser host received media through them.
- **Two client implementations.** The Go client (pion) and the TypeScript browser client connect to
  the same server. The Go client maps media to tracks by the `msid` track identifier the server sets.
  The browser does not expose that identifier as the remote track's `id`; the TypeScript client maps
  by the `mid` of the transceiver it created for each track, which is what the draft now specifies.

## Reproducing

```sh
# Build
cd go && go build -o ../bin/live-demo ./cmd/live-demo && go build -o ../bin/live-watch ./cmd/live-watch && cd ..
cd ts && npm install && npm run build && cd ..

# Live session and polling, with a simulated round trip
./bin/live-demo -addr 127.0.0.1:8106 -quiet -simulate-rtt 60ms &
./bin/live-watch -server http://127.0.0.1:8106/mcp -seconds 10
./bin/live-watch -server http://127.0.0.1:8106/mcp -seconds 10 -snapshot

# Loss
./bin/live-demo -addr 127.0.0.1:8091 -quiet -loss 0.02 &
./bin/live-watch -server http://127.0.0.1:8091/mcp -seconds 10

# Browser (needs Edge, or set BROWSER_CHANNEL=chrome)
./bin/live-demo -addr 127.0.0.1:8090 -quiet -web ts/apps/demo-host/dist &
cd ts && npm run bench:browser -- http://127.0.0.1:8090 10
```

## Limits

- One machine, so no real network: round trips and loss are simulated, and only on the paths
  described above.
- The test pattern is easy to encode. A busy screen needs more bits, and a static one fewer.
- The snapshot tool renders on request, which favors polling: a real screenshot tool also has to
  capture the screen.
- The browser numbers depend on the browser's playout policy; no attempt was made to tune it.
- The screen source (`open_screen`) takes a frame's capture time as the moment the encoded frame
  leaves FFmpeg, so its latency numbers leave out capture and encoding. Only the test pattern has a
  true capture time.
