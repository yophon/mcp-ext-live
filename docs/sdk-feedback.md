# Notes for SDK maintainers

What came up while implementing a third-party extension on the official SDKs (TypeScript SDK
`@modelcontextprotocol/server` and `client` 2.4.0, Go SDK v1.8.0), on protocol revision 2026-07-28.
These are observations from one implementer, not bug reports yet.

## TypeScript SDK

1. **A tool cannot return a protocol error.** `McpServer`'s `tools/call` handler turns every error a
   tool throws into an `isError` result, except `UrlElicitationRequired`. An extension that has to
   answer `-32021` (MissingRequiredClientCapability) for a tool the client is not equipped to use
   cannot do it from the tool. The workaround here: in the `createMcpHandler` factory, inspect the
   parsed request and return a minimal server whose low-level `tools/call` handler throws
   `MissingRequiredClientCapabilityError`. Letting `ProtocolError`s with `-32021` (or any
   `ProtocolError`) pass through, as the Go SDK does, would remove the need. **Already being fixed
   upstream:** [PR #3202](https://github.com/modelcontextprotocol/typescript-sdk/pull/3202), open
   since 2026-11-18, passes `-32021` through on 2026-07-28 requests only, with HTTP 400, docs and e2e
   tests. Once it is merged, the workaround here can go. The broader question, whether any tool
   error can become a protocol-level server error, is
   [issue #2656](https://github.com/modelcontextprotocol/typescript-sdk/issues/2656) (open, needs
   design).
2. **No per-request hook for `tools/list`.** Extensions that hide tools from clients that did not
   declare them (as the files extension and this one recommend) need to see the request's client
   capabilities when listing. The workaround: build the server per request and register those tools
   only when the request declares the extension. The factory receives the HTTP `Request` but not the
   parsed body, so the adapter parses the body and passes it along.
3. **Reserved `_meta` keys move to `ctx.mcpReq.envelope`.** Client capabilities are not in
   `ctx.mcpReq._meta` on 2026-07-28 requests but in `envelope`. That is reasonable, but it is easy to
   miss; an accessor such as `ctx.mcpReq.clientCapabilities` would help extension authors.
4. **An extension pattern exists** (`SkillsExtension` with `id` and `attach(mcp)`), marked
   experimental. This extension follows it.

## Go SDK

1. **Works as needed.** `ServerCapabilities.AddExtension`, `ServerRequest.ClientCapabilities()`
   reading the per-request envelope, `MissingRequiredClientCapabilityData`, and returning a
   `*jsonrpc.Error` from a raw tool handler all behave as the 2026-07-28 spec describes.
2. **Receiving middleware** (`AddReceivingMiddleware`) is enough to filter `tools/list` per request.

## Browsers (not an SDK, but relevant to extensions that use WebRTC)

- Remote `MediaStreamTrack.id` does not reflect the sender's `msid`; map tracks by `mid`.
- The `abs-capture-time` header extension is not offered unless the page enables it with
  `RTCRtpTransceiver.setHeaderExtensionsToNegotiate()` (Chromium).
- `requestVideoFrameCallback` metadata had no `captureTime` in Edge 157; the capture time is
  available from `RTCRtpReceiver.getSynchronizationSources()[].captureTimestamp`.
