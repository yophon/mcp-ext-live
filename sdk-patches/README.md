# Patches to the official SDKs

Experiments, not proposed upstream. Each patch applies to the commit named in it.

## typescript-sdk

`typescript-sdk/0001-*.patch`, on `modelcontextprotocol/typescript-sdk` main at `5ee54ee`. The same
commit is on the branch
[`yophon/typescript-sdk@ext-live-experimental`](https://github.com/yophon/typescript-sdk/tree/ext-live-experimental),
where the repository's pre-push checks (build, typecheck and lint of every package) passed. No pull
request has been opened.

- `@modelcontextprotocol/server/ext/live`: the server side of this extension inside the SDK, shaped
  like `ext/skills`. Tests: `test/ext/live/live.test.ts`.
- `tools/call` returns a `MissingRequiredClientCapabilityError` thrown by a tool as the `-32021`
  protocol error. **Superseded:** the SDK's own
  [PR #3202](https://github.com/modelcontextprotocol/typescript-sdk/pull/3202) (open since
  2026-11-18, by an organization member) fixes this properly. This patch's version is weaker: it
  does not check the protocol revision, so it also changes the behavior on 2025-11-25, which has no
  `-32021`, and it does not cover the HTTP 400 status or the docs. Use #3202 once it is merged.

The server package's full suite passed with the patch (59 files, 730 tests).

To try it:

```sh
git clone https://github.com/modelcontextprotocol/typescript-sdk && cd typescript-sdk
git checkout 5ee54ee && git am ../mcp-ext-live/sdk-patches/typescript-sdk/0001-*.patch
pnpm install && cd packages/server && pnpm run build && pnpm test
```
