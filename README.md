# mcp-ext-live

A draft MCP extension for live sessions: unbounded, timed tracks of video, audio, text and data that
flow out of band, while MCP carries only the negotiation.

> [!IMPORTANT]
> Experimental and unimplemented. This is a third-party extension (`io.github.yophon/live`). It is
> not part of the MCP specification, has not been proposed as a SEP, and is not associated with a
> Working Group yet. Expect breaking changes.

## Why

Models are starting to watch and listen in real time, and people want to watch what an agent does on
a device. MCP is a good place to negotiate such a session and a poor place to carry it. This extension
lets a tool return a live target, and the client connects to it with WebRTC through WHEP or WHIP.

It is meant to sit next to the [File Uploads and Downloads extension](https://github.com/modelcontextprotocol/experimental-ext-file-uploads),
which moves finite files, and reuses its rules for targets, credentials, gateways and security.

## Contents

| Path | What |
| - | - |
| [specification/draft/live.md](specification/draft/live.md) | The draft specification |
| [docs/notes.zh.md](docs/notes.zh.md) | Background, decisions and plan (Chinese) |
| [docs/roadmap.zh.md](docs/roadmap.zh.md) | Roadmap up to a community-ready prototype (Chinese) |

## License

Apache 2.0. See [LICENSE](LICENSE).
