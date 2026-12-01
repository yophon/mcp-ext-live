# mcp-ext-live

A draft MCP extension for **live sessions**: timed video, audio, text and data tracks that flow out
of band over WebRTC, while MCP carries only the negotiation.

> [!IMPORTANT]
> Experimental. A third-party extension (`io.github.yophon/live`), not part of the MCP
> specification, not proposed as a SEP, not associated with a Working Group yet. Expect breaking
> changes.

## Why

Models are starting to watch and listen in real time, and people want to see what an agent is doing
on a device. MCP is a good place to agree on such a session and a poor place to carry it: tool
results are request and response, base64 inside JSON-RPC, over TCP. Polling a screenshot tool gets
one frame per round trip, so its frame rate falls as the network gets slower, while a live session
keeps its frame rate; on a synthetic test pattern a polled JPEG was also about twelve times the size of
a video frame. Latency per frame was similar either way ([measurements](bench/README.md)).

This extension lets a tool return a **live target**: the tracks the server granted, an expiry, and a
WHEP or WHIP URL. The client connects with WebRTC. Track content never enters JSON-RPC, and never
enters model context unless the host puts it there.

It is meant to sit next to the [File Uploads and Downloads extension](https://github.com/modelcontextprotocol/experimental-ext-file-uploads),
which moves finite files, and reuses its rules for targets, credentials, gateways and security.

```text
 Host ──tools/call (+ live request)──▶ MCP server ──────┐
  │   ◀── result + live target in _meta ──              │ opens session
  │                                                      ▼
  └──── WHEP / WHIP offer ─────────────────────▶ Media endpoint
        ◀──── video, audio (RTP), text records (data channels) ──
```

## Try it

[docs/media/demo.webm](docs/media/demo.webm) (19 s) shows the demo host: connecting, opening a
session, the test pattern with its latency overlay and build log, and frames sampled for a model.

Needs Node 20+, Go 1.27+ and FFmpeg on `PATH`.

```sh
cd ts
npm install
npm run demo
```

Then open <http://127.0.0.1:8090/app/>, press **Connect**, then **Open**. A test pattern with a
visible clock, a tone and a build log start playing; the overlay shows glass-to-glass latency.
<http://127.0.0.1:8090/device> is the device side: active sessions, consent prompts
(`npm run demo -- -consent=device`) and a Stop button.

Other tools in the demo server: `open_screen` (this computer's screen), `open_audio_meter` (the
browser sends audio, the server reports its level on a text track), `snapshot_test_pattern` (for
clients without the extension), `stop_session`.

### Same thing on the TypeScript SDK

The extension also runs on the official TypeScript SDK (`@modelcontextprotocol/server` 2.4.0), with
the Go endpoint carrying the media:

```sh
./bin/live-demo -mode media -internal-secret dev-secret -web ts/apps/demo-host/dist &
cd ts && npm run build && npm run ts-server -- 8091 http://127.0.0.1:8090 dev-secret
# open http://127.0.0.1:8090/app/?mcp=http://127.0.0.1:8091/mcp
```

### Feeding a realtime model

`live-bridge` opens a session and feeds it to a realtime model over the Gemini Live API's WebSocket
protocol: one JPEG per second, 16 kHz PCM audio, and the text records. Without an API key, try it
against `mock-realtime`, which reads the capture time back out of each frame:

```sh
./bin/mock-realtime &
./bin/live-bridge -url ws://127.0.0.1:9000/ws -model models/mock -seconds 10
```

With a key: `GEMINI_API_KEY=... ./bin/live-bridge -model models/<a live model>`. Not yet tried
against the real API.

### Relay-only

The draft's safe mode for hosts that will not let a server steer their ICE traffic: TURN servers the
host chose, relayed candidates only. `dev-turn` is a loopback TURN server for trying it:

```sh
./bin/dev-turn &
# open http://127.0.0.1:8090/app/?turn=turn:127.0.0.1:3478&turnUser=live&turnPass=live-dev&relay=1
```

## Contents

| Path | What |
| - | - |
| [specification/draft/live.md](specification/draft/live.md) | The draft specification (v0.3) |
| [go/](go) | Reference server, a headless client, and a realtime-model bridge, on the Go MCP SDK and pion |
| [ts/](ts) | Client library, server helpers and a demo server on the TypeScript MCP SDK, and a browser demo host |
| [conformance/requirements.yaml](conformance/requirements.yaml) | Every normative statement mapped to the tests that cover it |
| [bench/](bench) | Measurements: live sessions against snapshot polling, loss, alignment, interop |
| [docs/threat-model.md](docs/threat-model.md) | Threats and mitigations |
| [docs/sdk-feedback.md](docs/sdk-feedback.md) | What came up on the official SDKs |
| [sdk-patches/](sdk-patches) | The server side inside the TypeScript SDK, as a patch and as the branch [yophon/typescript-sdk@ext-live-experimental](https://github.com/yophon/typescript-sdk/tree/ext-live-experimental) (not proposed upstream) |
| [docs/notes.zh.md](docs/notes.zh.md), [docs/roadmap.zh.md](docs/roadmap.zh.md) | Background, decisions and roadmap (Chinese) |

## Tests

```sh
cd go && go test ./...      # end to end over MCP and WebRTC, and the model bridge; needs FFmpeg
cd ts && npm test           # client and server packages, demo host; interop tests need the Go binaries in bin/
cd ts && npm run test:e2e   # the demo host in headless Edge against the Go and TypeScript servers and a TURN server
```

## License

Apache 2.0. See [LICENSE](LICENSE).
