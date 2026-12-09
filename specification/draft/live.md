# Live Sessions Extension

- **Identifier**: `io.github.yophon/live`
- **Status**: Draft v0.3, third-party, not proposed as a SEP, not associated with a Working Group yet
- **Revision**: none (initial)

> [!IMPORTANT]
> Experimental. A reference implementation exists in this repository (see
> [Reference Implementation](#reference-implementation)); every part of the draft may still change.

## Abstract

This extension lets an MCP tool open a live session: a set of timed, unbounded tracks of video,
audio, text, or data that flow between the client and a media endpoint out of band, while MCP
carries only the negotiation.

A tool returns a live target in its result. The target lists the tracks the server granted and one
or more transports, such as WebRTC through WHEP or WHIP, that the client can use to connect. Track
content never travels in JSON-RPC messages and never enters model context unless the host puts it
there.

This extension complements the File Uploads and Downloads extension (`io.modelcontextprotocol/files`).
That extension moves finite files with a known size. This one moves content with no known end, where
late data is often worth less than new data. Where the two describe the same thing, such as a
target's URL, headers, credentials and expiry, this extension reuses the files extension's rules
instead of defining its own.

## Motivation

- **Models are becoming able to watch and listen in real time.** Realtime APIs already accept audio
  and video over WebRTC or WebSocket, and models that process many frames per second are expected.
  Hosts need a standard way to get such content from an MCP server: a screen, a camera, a
  microphone, a robot's sensors, a call, a live log.
- **People need to watch what an agent is doing**, and sometimes take over. The same session can
  serve a person in a browser and a model at the same time, at different frame rates.
- **MCP is a poor carrier for this content.** Its messages are request and response, it runs over
  TCP for remote servers, and base64 inside JSON-RPC adds size and latency. Realtime media wants UDP,
  congestion control, and the ability to drop late frames.
- **Every server would otherwise invent its own side channel**, so no host could support them all.

## Alternatives Considered

| Alternative | What it lacks for live content |
| - | - |
| A tool that returns a WHEP URL in `structuredContent` or a `resource_link` | Nothing tells a host that the URL is a live session, which tracks it has, how long it lasts, or that it should show a consent and stop control. Each server would describe it differently, and the URL would sit in model-visible content, which the files extension forbids for targets. Ceilings, expiry and the security rules below would be per-server conventions. |
| Polling a snapshot tool | One frame per round trip, each a full image; nothing for audio, and no way to know when something changed without asking again. See the measurements in the reference implementation. |
| The files extension's download targets, or SEP-2532 `resources/stream` | Built for finite content: a known `size`, a whole-file digest, and a client that aborts past `size`. A live stream has none of these, and an HTTP response over TCP stalls on loss instead of dropping late data. This extension uses download targets for finite clips and recordings. |
| Incremental tool results, a track on the Transports Working Group's [roadmap](https://github.com/modelcontextprotocol/transports-wg/blob/205d03deb1ca819d4b18c96e7cc2e11c041442ae/roadmaps/2027-March.md#5-incremental-tool-results) that names streaming video as a use case | Ordered chunks of one tool call's result, carried in JSON-RPC and ending in a terminal response. That fits content that is being produced and has an end, such as a video being generated or the rows of a query. Live content has no terminal result, should drop late frames instead of delivering every chunk in order, and at video rates would put media back into JSON-RPC over TCP. The two are complementary: generated media with an end fits incremental results, live media fits this extension. |
| MCP Apps with a player in an iframe | Solves display, not negotiation: the app still needs a session, its tracks and a URL from somewhere, and models and non-UI hosts get nothing. An app can play a live target. |
| Events (`io.modelcontextprotocol/events`) | Right for low-rate events that must not be lost, wrong for 30 frames per second of video. Recommended alongside this extension. |
| A new MCP transport that carries media | Mixes control and data, and every SDK would need a media stack. This extension leaves media to WebRTC, WHIP and WHEP, which already have implementations. |

## Terms

- **Client, Host, Gateway**: As in the files extension.
- **Session**: One live session, opened by one tool call, identified by `sessionId`.
- **Track**: A timed sequence of video frames, audio samples, text records, or data messages within a
  session, flowing in one direction.
- **Live target**: The `LiveTarget` object a tool returns, describing the session, its tracks and
  how to connect.
- **Media endpoint**: The endpoint a transport offer names, which carries the tracks.

## Specification

### Capabilities

Clients **MUST** declare the extension in the `io.modelcontextprotocol/clientCapabilities` metadata
of every request that may need it, including `tools/list`, as the files extension requires for its
own:

```json
{
  "extensions": {
    "io.github.yophon/live": {
      "transports": ["whep", "whip"],
      "directions": ["receive", "send"],
      "kinds": ["video", "audio", "text", "data"]
    }
  }
}
```

Servers advertise the extension in the `server/discover` response:

```json
{
  "capabilities": {
    "tools": {},
    "extensions": {
      "io.github.yophon/live": {
        "transports": ["whep", "whip"],
        "maxSessions": 4
      }
    }
  }
}
```

The settings object has the following fields:

- `transports` _(required)_: The transport types the sender supports. This revision defines `whep`
  and `whip`.
- `directions` _(optional, clients only)_: `receive` if the client accepts server-to-client tracks,
  `send` if it can send client-to-server tracks. Absent means `["receive"]`.
- `kinds` _(optional, clients only)_: The track kinds the client can handle. Absent means all kinds.
- `maxSessions` _(optional, servers only)_: The number of sessions the server allows one principal
  to hold at once. The principal is the identity the server authenticated on the MCP request, or, for
  a server without authentication, whatever the server uses to tell callers apart.
- `revision` _(optional)_: As in the files extension. A peer that receives a `revision` it does not
  know **SHOULD NOT** enable the extension.

Receivers **MUST** ignore fields they do not recognize in these settings.

The client's settings bind the server: servers **MUST NOT** grant a track whose kind is not in the
client's `kinds` (when present) or whose direction is not in its `directions`, and **MUST NOT** offer
a transport type that is not in the client's `transports`.

Clients **MUST NOT** use this extension with a server that did not advertise it.

### Tool Annotation

A server marks each tool that can open live sessions in the tool definition's `_meta`, so that hosts
and models know before calling it which tracks it may open:

```json
{
  "name": "watch_screen",
  "description": "Show this computer's screen.",
  "inputSchema": { "type": "object" },
  "_meta": {
    "io.github.yophon/live": {
      "tracks": [{ "kind": "video", "direction": "receive" }],
      "only": true
    }
  }
}
```

`tracks` lists the kinds and directions the tool may open; `only` is `true` when the tool does nothing
useful without the extension. Servers **SHOULD** annotate every tool that can return a live target.
Hosts **MAY** use the annotation to ask for consent before the call, or to hide tools from models.

### Flow

```mermaid
sequenceDiagram
    participant M as Model
    participant H as Host and client
    participant S as MCP server
    participant E as Media endpoint

    M->>H: Call watch_screen
    H->>S: tools/call, with a live request in _meta
    Note over S: Apply server policy, get consent on the device if needed
    S-->>H: CallToolResult with a live target in _meta
    H->>E: WHEP POST (SDP offer)
    E-->>H: 201 Created (SDP answer, session URL)
    E-)H: Tracks over WebRTC
    Note over H: Show the session as active, offer a stop control
    H->>E: DELETE session URL
    H-->>M: What the host chooses to pass, such as sampled frames
```

### Live Request

A client **MAY** describe what it wants in the `_meta` of a `tools/call` request, under the extension
identifier:

```json
{
  "_meta": {
    "io.github.yophon/live": {
      "request": {
        "tracks": [
          { "kind": "video", "maxFps": 30, "maxWidth": 1920, "maxHeight": 1080 },
          { "kind": "audio", "sampleRate": 48000, "channels": 2 },
          { "kind": "text" }
        ],
        "transports": ["whep"],
        "maxDurationMs": 600000
      }
    }
  }
}
```

```typescript
interface LiveRequest {
  /** Desired tracks. A tool's own arguments decide what each track contains. */
  tracks?: TrackRequest[];
  /** Transport types in the client's order of preference. */
  transports?: string[];
  /** The longest session the client wants. */
  maxDurationMs?: number;
}

interface TrackRequest {
  kind: "video" | "audio" | "text" | "data";
  /** Default "receive". */
  direction?: "receive" | "send";
  maxFps?: number;
  maxWidth?: number;
  maxHeight?: number;
  maxBitrate?: number;
  sampleRate?: number;
  channels?: number;
}
```

A live request is a ceiling, not a demand. Servers:

- **MUST NOT** grant a track parameter above what the request asked for, where the request set it.
- **MAY** grant less than requested, including fewer tracks, to follow their own policy.
- **MUST** report what they granted in the live target.
- **MUST NOT** set `expiresAt` later than `maxDurationMs` after the request, when the request sets it.

The request's `transports` orders the client's preference among the types in its settings; types not
in the settings are ignored.

### Live Target

A tool opens a session by returning a live target in the `_meta` of its `CallToolResult`. The server
**MUST** also describe the result in `content`:

```json
{
  "jsonrpc": "2.0",
  "id": 7,
  "result": {
    "resultType": "complete",
    "content": [{ "type": "text", "text": "Live session opened: screen and system audio." }],
    "_meta": {
      "io.github.yophon/live": {
        "sessions": [
          {
            "sessionId": "01JD4K2Z8V",
            "expiresAt": "2026-12-01T10:30:00Z",
            "tracks": [
              { "id": "screen", "kind": "video", "direction": "receive", "reliable": false,
                "granted": { "maxFps": 30, "maxWidth": 1920, "maxHeight": 1080 } },
              { "id": "system-audio", "kind": "audio", "direction": "receive", "reliable": false,
                "granted": { "sampleRate": 48000, "channels": 2 } }
            ],
            "transports": [
              { "type": "whep", "url": "https://media.example.com/whep/01JD4K2Z8V",
                "credentials": "omit", "headers": { "X-Session-Token": "..." } }
            ]
          }
        ]
      }
    }
  }
}
```

```typescript
interface ResultLiveMeta {
  sessions: LiveTarget[];
}

interface LiveTarget {
  /** Opaque, unguessable, unique per server. */
  sessionId: string;
  /** Required. The session ends at this time if it has not ended before. */
  expiresAt: string;
  tracks: Track[];
  /** In the server's order of preference. At least one. */
  transports: TransportOffer[];
  _meta?: { [key: string]: unknown };
}

interface Track {
  /** Unique within the session. Used by transports to label media and messages. */
  id: string;
  kind: "video" | "audio" | "text" | "data";
  direction: "receive" | "send";
  /** true: ordered, nothing dropped. false: late data may be dropped. */
  reliable: boolean;
  /** What the server granted. Same fields as TrackRequest. */
  granted?: { [name: string]: number };
  /** Human-readable, untrusted. */
  label?: string;
}

interface TransportOffer {
  type: string;
  /** Exactly one of url and path, with the meaning they have in the files extension. */
  url?: string;
  path?: string;
  headers?: { [name: string]: string };
  credentials: "omit" | "include";
  /** WebRTC only. STUN and TURN servers the client may use. */
  iceServers?: { urls: string[]; username?: string; credential?: string }[];
}
```

Servers:

- **MUST** add a live target only to the result of a call whose request declared the extension.
- **MUST** set `expiresAt`, and **MUST** end the session at that time. Unlike a files extension
  target, where `expiresAt` is the last time a transfer may start, here it ends the session.
- **SHOULD** report in `granted` the values the session actually uses, which can be lower than
  the ceilings, for example a width rounded down for the encoder.
- **MUST NOT** list a target before its media endpoint accepts connections.
- **MUST NOT** include a target in `content` or `structuredContent`.

### Transport Offers

Every transport offer is a target under the files extension's
[Targets](https://github.com/modelcontextprotocol/experimental-ext-file-uploads/blob/main/specification/draft/file-uploads.md#targets)
rules, including Credentials, Addresses, Redirects, Resolving `path`, and stdio, with one change:
the members a target may have are those of `TransportOffer`.

A client picks one offer whose `type` it supports, normally the first. Clients **MUST** ignore offers
whose `type` they do not recognize.

Servers **SHOULD** authorize a connection by an unguessable, session-scoped URL with
`credentials: "omit"`, rather than by `headers`. Generic WHIP and WHEP clients can use such a URL as
it is, and the files extension does not allow an `Authorization` header in a target. The files
extension's Secret URLs rule applies to these URLs.

Credentials are as in the files extension: with `include`, the client attaches the `Authorization`
credential it sends on MCP requests to that MCP address, and nothing else; with `omit`, none. In both
cases clients **MUST NOT** send cookies or other ambient credentials. `headers` and credentials apply
to every request the client makes for the session: the offer `POST`, and `PATCH` and `DELETE` on the
session URL.

The session URL from the answer's `Location` header is part of the target: clients **MUST** resolve
it against the offer URL and **MUST** reject it if its origin differs from the offer URL's.

#### `whep`

For sessions whose tracks all have `direction: "receive"`. The client follows
[WHEP, draft-ietf-wish-whep-05](https://datatracker.ietf.org/doc/draft-ietf-wish-whep/05/): it sends an
SDP offer by `POST` to the target, applies the SDP answer, and ends the session with `DELETE` on the
session URL the `Location` header returns.

- Media tracks are carried as WebRTC media. The client adds one transceiver per receive media track,
  in the order the tracks appear in the target, and maps each incoming track to its `Track` by the
  `mid` of the transceiver it created for it. Servers **MUST** also set the SDP `msid` track
  identifier to the `Track.id`, for clients that map by it; browsers do not expose it as the remote
  track's `id`, so browser clients map by `mid`.
- A malformed or unacceptable offer gets `400 Bad Request` and does not end the session; the client
  may try again.
- Text and data tracks are carried on WebRTC data channels whose label is the `Track.id`. The client
  creates them before making its offer, one per text or data track: ordered and reliable when
  `reliable` is `true`, unordered with no retransmissions otherwise. Servers **MUST** close a data
  channel whose label names no text or data track of the session.
- A session has one connection at a time. Servers **MUST** answer a second offer for a session that
  already has a connection with `409 Conflict`, and an offer for a session that has ended with
  `410 Gone`.
- Clients that want to align tracks **SHOULD** offer the `abs-capture-time` header extension (see
  [Timing](#timing)); browsers do not offer it unless asked to.

#### `whip`

For sessions with at least one `direction: "send"` track. The client follows the signaling of
[WHIP (RFC 9725)](https://www.rfc-editor.org/rfc/rfc9725) toward the target. Unlike RFC 9725, which
describes ingest only, receive tracks of the same session (media, and text or data on data channels)
flow back on the same peer connection, so a WHIP endpoint that implements only the RFC may reject
such offers. A session whose only tracks are `send` media is plain WHIP; FFmpeg's WHIP muxer can push
to one.

### Timing

Items carry the time they were captured, when the server knows it, so that a consumer can align
tracks, for example to find which frame was on screen when a line of terminal output appeared.

- For video and audio, servers **MUST** send RTCP sender reports, and **SHOULD** send the
  absolute capture time RTP header extension
  (`http://www.webrtc.org/experiments/rtp-hdrext/abs-capture-time`) when the offer includes it and
  they know the capture time. Servers **MUST NOT** put another time, such as the time a frame left
  the encoder, in that extension.
  The header extension carries the time the frame was captured, which a sender report cannot: a
  sender report maps RTP time to the time of sending.
- Because the client makes the offer, the extension is only available if the client offers it.
  Browsers based on Chromium offer it after `RTCRtpTransceiver.setHeaderExtensionsToNegotiate()`
  and expose it through `RTCRtpReceiver.getSynchronizationSources()` as `captureTimestamp`.
- Text and data records are JSON objects, one per data channel message:

```typescript
interface Record {
  /** Capture time, milliseconds since the Unix epoch, on the sender's clock. */
  ts: number;
  /** Increases by one per record on this track, starting at 0. */
  seq: number;
  data: unknown;
}
```

Receivers **MUST** treat `ts` as the sender's clock, which can differ from their own.

### Lifecycle

A session ends when any of the following happens:

- the client sends `DELETE` to the session URL;
- `expiresAt` passes;
- the server ends it, for example because the user stopped it on the device;
- the transport fails and is not restored;
- nobody connects within a time the server chooses (servers **SHOULD** end such sessions well before
  `expiresAt`, so that an abandoned session does not keep capturing or hold a `maxSessions` slot).

Servers **MUST** release the session's resources when it ends, and **MUST** refuse new connections
for an ended session with `410 Gone`. `DELETE` on the session URL ends the whole session, not only
the connection. Because a later MCP request can reach any server instance, ending a session
**MUST NOT** depend on the MCP connection that opened it.

A tool that also lets a model end a session, for example `stop_watching`, is a tool-level design and
is outside this extension.

### Content for Models

How a host passes live content to a model is outside this extension. Hosts whose models cannot take
a live stream **MAY** sample frames or audio segments and pass them as image or audio content. Hosts
**SHOULD** let the user see which tracks a model receives.

### Related Extensions

- **Files** (`io.modelcontextprotocol/files`): Finite recordings, clips, and exports from a session,
  such as the last 30 seconds of a screen, are files. Servers **SHOULD** return them as download
  targets under that extension rather than as live sessions.
- **Events** (`io.modelcontextprotocol/events`): Low-rate events that must not be lost, such as "the
  screen changed" or "speech started", fit that extension. High-rate content belongs in tracks.

### Gateways

A gateway **MAY** pass a live target through unchanged if every offer has `credentials: "omit"`. It
**MUST NOT** pass an offer with `credentials: "include"` to its caller; it **MUST** relay it, or
remove it and remove the target if no offer is left. A gateway that relays media is a client of the
original media endpoint and a media endpoint to its caller. It **MAY** set an earlier `expiresAt`
and **MUST NOT** set a later one. Gateways **MUST NOT** forward their caller's credential upstream.
The files extension's gateway rules for `path` targets apply: a gateway that presents several servers
at one MCP address **MUST** replace every `path` offer.

### Errors

| Condition | Response |
| - | - |
| The tool can only open a live session and the request did not declare the extension | `-32021` with `data.requiredCapabilities` listing it |
| No transport type in common, or no track the client can handle | `isError: true` |
| The server's or the device's policy refuses the session | `isError: true`, with a message the model can relay to the user |
| The principal already holds `maxSessions` sessions | `isError: true` |

## Security Implications

Everything in the files extension's Security Implications applies to transport offers. In addition:

### Capture and Consent

A live session can expose a screen, a camera, or a microphone continuously. Servers that capture from
a person's device **SHOULD** obtain consent on that device and show that a session is active for as
long as it runs. Hosts **SHOULD** show every active session and offer a control that ends it.

### Sending Tracks

A `send` track carries content from the client, such as microphone audio, to a destination the server
chose. Hosts **MUST** obtain the user's approval before sending a track that captures the user's
device, and **SHOULD** restrict `omit` targets for `send` tracks to an allowlist of origins.

### Network Reach

A transport offer lets the server influence where the client sends traffic in four ways: the offer
URL, the session URL, the ICE servers, and the candidates in the answer. ICE connectivity checks
also send STUN requests to every remote candidate, so a server can make a client send small UDP
packets to an address of its choice.

- Clients **MUST** apply the files extension's Addresses rule to the offer URL and the session URL.
- Clients **MUST** either apply the same rule to the hosts in `iceServers` URLs, or ignore
  `iceServers` and use ICE servers the host chose.
- Clients **SHOULD** remove remote candidates whose address the rule forbids before applying the
  answer. Browsers cannot filter peer-reflexive candidates or the checks ICE sends to them, so this
  reduces the risk without removing it.
- Hosts that cannot accept that residual risk **SHOULD** connect with relayed candidates only
  (`iceTransportPolicy: "relay"`) through TURN servers the host chose, so that all media goes
  through a server the host trusts.

An operator allowlist may permit loopback and local-network addresses, which a device on the same
network needs.

### Content Aimed at the Model

Text on a screen and speech in a room can contain instructions aimed at the model. Hosts **MUST**
treat live content as untrusted input, as they treat tool results.

### Logs

Clients and servers **MUST** redact transport URLs, headers, ICE credentials, and SDP in logs, traces,
and error reports.

## Backward Compatibility

The extension is optional. Servers **SHOULD** omit tools annotated with `only: true`, or list a variant
that returns a snapshot instead, for requests that did not declare the extension.

## Reference Implementation

In this repository:

- **Server** ([`go/`](../../go)), on the Go MCP SDK and pion: protocol helpers, a media endpoint
  with WHEP and WHIP, sessions with expiry and device consent, and a demo server with test pattern,
  screen and audio meter tools.
- **Server on the TypeScript SDK**: server helpers shaped like the SDK's own extensions
  (`LiveExtension` with `attach(mcp)`) and a demo server on `@modelcontextprotocol/server`, using the
  Go media endpoint. Tested with the TypeScript client and the Go client.
- **Clients**: a TypeScript library and browser demo host ([`ts/`](../../ts)) on the TypeScript MCP
  SDK, and a headless Go client used by the tests and measurements.
- **A bridge to realtime models** (`go/bridge`, `cmd/live-bridge`) that feeds a session to the Gemini
  Live API's WebSocket protocol, tested against a local stand-in.
- **Tests** that exercise the normative statements, listed in
  [`conformance/requirements.yaml`](../../conformance/requirements.yaml).
- **Measurements** in [`bench/`](../../bench).

These are packages next to the SDKs. A branch of the TypeScript SDK,
[`yophon/typescript-sdk@ext-live-experimental`](https://github.com/yophon/typescript-sdk/tree/ext-live-experimental)
(also as a patch in [`sdk-patches/`](../../sdk-patches)), puts the server side inside the SDK as
`ext/live`, next to `ext/skills`; it is not proposed upstream. Implementing on both SDKs surfaced
limitations recorded in [`docs/sdk-feedback.md`](../../docs/sdk-feedback.md).

## Open Questions

1. **Result `_meta` or a method.** This draft follows the files extension and returns targets in tool
   results. A dedicated method, or a resource that opens a session, may suit some servers better.
2. **MoQ.** Media over QUIC would carry live and recent content under one protocol. A `moq` transport
   type can be added when the protocol and browser support settle.
3. **WebSocket.** A transport for clients that cannot run WebRTC, carrying records and encoded media
   over one WebSocket, at the cost of head-of-line blocking.
4. **Clock alignment.** On one machine, with one clock, the capture time a browser reports matched the
   frame's true capture time with a median difference of 1 ms, and one frame at the 5th percentile
   (see [`bench/`](../../bench)). That says nothing about clock skew between machines. Open: whether
   to require the extension, given that browsers do not offer it by default.
5. **Tasks.** Should a session be a Task, so that its lifecycle and cancellation follow the Tasks
   extension?
6. **Quality changes mid-session.** A model may want more frames while something moves and fewer
   otherwise. WebRTC adapts to the network, but not to the consumer's interest.
7. **Lossless frames.** Models reading small text on screens suffer from lossy coding. A way to ask
   for a lossless frame during a session may be needed.
8. **Redirects.** WHIP allows a `307` redirect so that a service can balance load, but the files
   extension's Redirects rule, which this draft applies, forbids following any redirect. Either the
   rule needs an exception for the WHEP or WHIP `POST`, or servers must return the final URL.
9. **Local networks.** A device server is often reached on a local network, which the Addresses rule
   blocks unless an operator allows it. Local use may need a simpler, safe default. Real machines
   also expose addresses from virtual adapters, such as a proxy's address in `198.18.0.0/15`, which
   the rule correctly removes.
10. **Several connections.** A person and a model may want to watch the same session. This draft
    allows one connection per session; a host can fan media out locally. Allowing several would
    change what `DELETE` means.
11. **Consent takes time.** A server that asks a person on the device before opening a session keeps
    the tool call waiting, for up to a minute in the reference server. The Tasks extension may fit
    this better than a long `tools/call`.
12. **Reconnecting.** A session ends when its transport fails. An ICE restart over `PATCH`, or a new
    offer within a grace period, would let a client recover from a network change.
13. **Records.** Records are JSON text, so `text` and `data` tracks differ only by name, and binary data
    needs encoding. A binary record format, or a defined meaning for `data` tracks, may be needed.
14. **Trickle ICE.** The reference implementation gathers all candidates before sending the offer and
    the answer, which adds about 150 ms to connecting. WHIP and WHEP allow trickling candidates with
    `PATCH`.

## Changes in v0.3

After a review of v0.2 written from a working group member's point of view:

- Alternatives considered.
- Tool annotation in `_meta`, used for backward compatibility instead of tool names.
- Network reach rewritten for WebRTC: ICE servers, the session URL, peer-reflexive candidates, and
  relay-only connections with host-chosen TURN.
- Credentials as in the files extension: `include` means the MCP `Authorization` header, never
  cookies; headers and credentials cover `PATCH` and `DELETE`; the session URL stays on the offer's
  origin.
- Track mapping by `mid`; `msid` kept for clients that use it.
- WHIP sessions with receive tracks described as going beyond RFC 9725; WHEP draft version pinned.
- A malformed offer does not end a session; abandoned sessions end early.
- Client settings bind the server; `maxDurationMs` bounds `expiresAt`; principal defined; `expiresAt`
  difference from the files extension stated; capture time only when known.

## Changes in v0.2

- Data channels: the client creates them, one per text or data track.
- One connection per session; `409` for a second offer and `410` for an ended session; `DELETE` ends
  the session.
- Capture time: servers send it when the client offers it; how browsers can offer it.
- `granted` reports the values actually used.
- Servers authorize connections by session URLs rather than headers.
- Open questions updated with what the reference implementation found.

## Prior Art

- [File Uploads and Downloads extension](https://github.com/modelcontextprotocol/experimental-ext-file-uploads)
- [SEP-2433: Transfer Descriptors](https://github.com/modelcontextprotocol/modelcontextprotocol/pull/2433)
- [SEP-2532: Resource Streaming](https://github.com/modelcontextprotocol/modelcontextprotocol/pull/2532)
- [Transports Working Group roadmap, track 5: Incremental Tool Results](https://github.com/modelcontextprotocol/transports-wg/blob/205d03deb1ca819d4b18c96e7cc2e11c041442ae/roadmaps/2027-March.md#5-incremental-tool-results)
- [Events extension](https://modelcontextprotocol.io/extensions/events/overview)
- [WHIP (RFC 9725)](https://www.rfc-editor.org/rfc/rfc9725), [WHEP](https://datatracker.ietf.org/doc/draft-ietf-wish-whep/)
