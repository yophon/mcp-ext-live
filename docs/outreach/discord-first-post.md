# Draft: first post in the File Uploads WG channel

> Status: **draft, not sent.** Needs the owner's approval. The repository has been public since 2026-12-09.
> Channel: `#file-uploads-wg` on the MCP Discord. Language: English. Account: yophon.

---

Hi all. A scope question before anything else: **is live, unbounded content (a screen, a camera, a
microphone, a log that keeps growing) something this group would want to cover, or should it be a
separate extension?**

Context: I have been prototyping a third-party extension, `io.github.yophon/live`, for exactly that.
A tool returns a *live target* in its result `_meta`: the tracks the server granted (video, audio,
text, data), an `expiresAt`, and a WHEP or WHIP URL. The client connects with WebRTC; nothing flows
through JSON-RPC. It deliberately reuses the files extension's target rules (URL, `credentials`,
Addresses, Redirects, Secret URLs, gateways) instead of inventing its own, and it points finite
recordings at your download targets.

Why not the files extension or `resources/stream`: both assume a known size and a whole-file
integrity check, which a live stream does not have, and both are request and response over TCP.
The Transports WG's incremental tool results track, which names streaming video as a use case, is
closer, but it still sends ordered chunks over JSON-RPC toward one terminal result. That fits media
being generated with an end; this is for media with no end, where late frames should be dropped.

What exists:
- Draft spec, 3 revisions: https://github.com/yophon/mcp-ext-live/blob/main/specification/draft/live.md
- Reference server on the Go SDK + pion, a TypeScript client and a browser demo host on the TS SDK,
  end-to-end tests mapped to every MUST/SHOULD: https://github.com/yophon/mcp-ext-live
- Measurements (one machine, simulated network, synthetic test pattern): at a 60 ms round trip a
  live session holds 30 fps at ~1.1 Mbit/s, while polling a screenshot tool gets ~12 fps at
  ~5.4 Mbit/s; per-frame latency is similar. FFmpeg's WHIP muxer can push into a session with nothing
  but the URL: https://github.com/yophon/mcp-ext-live/blob/main/bench/README.md

Questions I could use input on:
1. Scope, as above.
2. Your Redirects rule forbids following any redirect, while WHIP allows a 307 for load balancing.
   Would an exception for the WHIP/WHEP `POST` be acceptable, or should servers always return the
   final URL?
3. Your open question on download shape (`_meta` vs `resource_link`): I followed `_meta` for live
   targets too. If the group moves, I would follow.

Happy to give a 5-minute demo at a meeting if useful.
