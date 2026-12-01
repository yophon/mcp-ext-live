# Patches to the official SDKs

Experiments, not proposed upstream. Each patch applies to the commit named in it.

## typescript-sdk

`typescript-sdk/0001-*.patch`, on `modelcontextprotocol/typescript-sdk` main at `5ee54ee`. The same
commit is on the branch
[`yophon/typescript-sdk@ext-live-experimental`](https://github.com/yophon/typescript-sdk/tree/ext-live-experimental),
where the repository's pre-push checks (build, typecheck and lint of every package) passed. No pull
request has been opened.

- `tools/call` returns a `MissingRequiredClientCapabilityError` thrown by a tool as the `-32021`
  protocol error, as the 2026-07-28 spec defines, instead of an `isError` result. The Go SDK already
  behaves this way. Other tool errors are still wrapped.
- `@modelcontextprotocol/server/ext/live`: the server side of this extension inside the SDK, shaped
  like `ext/skills`.
- Tests: `test/server/toolMissingCapability.test.ts` and `test/ext/live/live.test.ts`; the server
  package's full suite passes (59 files, 730 tests) after a build.

To try it:

```sh
git clone https://github.com/modelcontextprotocol/typescript-sdk && cd typescript-sdk
git checkout 5ee54ee && git am ../mcp-ext-live/sdk-patches/typescript-sdk/0001-*.patch
pnpm install && cd packages/server && pnpm run build && pnpm test
```
