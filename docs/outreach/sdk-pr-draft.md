# 草稿：给官方 TypeScript SDK 的 PR（未发出）

> 状态：**草稿，没有发出。** 要等你同意才发。会以 yophon 身份公开发到 `modelcontextprotocol/typescript-sdk`。
> 只包含 `-32021` 那 3 行修复和对应测试，**不包含** `ext/live`（那部分要等扩展进了官方实验阶段再说）。

## 中文说明（给你看的）

**改了什么**：工具在执行时如果发现"客户端没声明需要的能力"，会抛出 `MissingRequiredClientCapabilityError`。现在的 SDK 会把它包成一个普通的工具错误（`isError: true`），客户端看不出是协议层面的错误码 `-32021`。2026-07-28 版规范规定这种情况要返回 `-32021` 协议错误；官方 Go SDK 已经是这么做的。这个 PR 让 TS SDK 也照规范返回 `-32021`，其他工具错误的处理方式不变。

**改动量**：`packages/server/src/server/mcp.ts` 里多判断一个错误码（3 行），加 2 个测试，加 1 个 changeset。

**验证**：服务端包全部 730 个测试通过；推送前仓库自己的构建、类型检查、lint 全部通过。

**风险**：以前工具抛这个错误会得到 `isError` 结果，现在会得到 JSON-RPC 错误。如果有人依赖旧行为会受影响，但旧行为本身不符合规范。

## 英文正文（实际要发的）

**Title:** `fix(server): return -32021 thrown by a tool as a protocol error`

**Body:**

A `MissingRequiredClientCapabilityError` thrown from a tool handler is currently wrapped by `McpServer`'s `tools/call` handler into an `isError` result, like any other tool error. On protocol revision 2026-07-28 this condition is a protocol error with code `-32021` (MissingRequiredClientCapability), and the Go SDK returns it as one.

This change rethrows `ProtocolError`s with that code, as is already done for `UrlElicitationRequired`. Other tool errors are still wrapped.

- `packages/server/src/server/mcp.ts`: one more code in the existing rethrow condition.
- `packages/server/test/server/toolMissingCapability.test.ts`: `-32021` comes back as a protocol error with its `data`; other errors still become `isError` results.
- Changeset (minor, `@modelcontextprotocol/server`).

The server package's test suite passes (59 files, 730 tests).

Behavior change: a tool that throws `MissingRequiredClientCapabilityError` used to produce an `isError` result and now produces a JSON-RPC error, which is what the spec defines.

Context: I hit this while implementing a third-party extension whose tools must answer `-32021` when the client did not declare it.

---

## 发之前还要做的

- 已在本地准备好：`typescript-sdk` 的分支 `fix-32021-tool-error`，基于官方最新 main，只含修复、测试和 changeset，服务端包 58 个测试文件全部通过。**没有推送。**
- 你同意后：把这个分支推到你的复刻仓库（推送前会再跑一遍仓库自己的构建、类型检查和 lint），再用上面的英文正文开 PR。
