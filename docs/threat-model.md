# Threat model

What can go wrong when an MCP server opens live sessions, and what the draft and the reference
implementation do about it. Status: draft, written with the reference implementation; not reviewed
by anyone outside the project.

## What is at stake

A live session can carry a screen, a camera, a microphone, system audio, logs and terminal output,
continuously, and can carry a person's input back to a device. That is the capability set of
remote access and surveillance software. The extension must not make that easier to abuse than the
tools a person already approves.

## Parties

- **Person at the device**: whose screen, camera or microphone is captured.
- **User of the host**: who asked a model to look; often the same person.
- **Host and client**: the application that talks MCP and connects to sessions.
- **Server**: opens sessions and runs the media endpoint, possibly in separate processes.
- **Model**: receives what the host passes on; may be steered by what it sees.
- **Gateway**: an intermediary between client and server.
- **Network attacker**: can observe or alter traffic.

## Threats

| # | Threat | Who | Draft | Reference implementation |
| - | - | - | - | - |
| T1 | Capturing without the person at the device knowing | Server, or a model driving the host | Servers SHOULD obtain consent on the device and show that a session is active; hosts SHOULD show active sessions and offer a stop control | Device console with consent prompt, active indicator, countdown and Stop; `-consent=device` |
| T2 | A session that outlives its purpose | Any | `expiresAt` is required and enforced; `DELETE` ends the session; ending does not depend on the MCP connection | Enforced by a timer; four end paths tested |
| T3 | Someone else connects to a session | Anyone who learns the URL | Session URLs are secrets (files extension Secret URLs); one connection per session (`409`); unconnected sessions end early | 128-bit random token in the path, constant-time comparison; second offer refused; 30 s connect deadline |
| T3b | Ambient credentials sent to a server-chosen URL | Malicious server | `include` means the MCP Authorization header only; cookies never sent; session URL must stay on the offer's origin | Browser client uses `credentials: "omit"` always (a v0.2 bug sent cookies; found in review and fixed) |
| T4 | Session URLs leak through logs | Operators, log pipelines | Clients and servers MUST redact URLs, headers, ICE credentials and SDP | Server logs only session IDs (tested); the demo host shows targets with the secret redacted |
| T5 | Server makes the client send traffic inside its network or to a target of its choice | Malicious server | Addresses rule on the offer URL, the session URL and ICE server hosts (or host-chosen ICE servers); remote candidates filtered; relay-only through host-chosen TURN for hosts that cannot accept the residual risk, since browsers cannot filter peer-reflexive candidates or the STUN checks ICE sends | TypeScript client checks all three URLs, removes forbidden candidates, supports host ICE servers and relay-only; the demo host's local-network allowlist is an explicit checkbox |
| T6 | Server makes the client push captured media to an attacker | Malicious server | Hosts MUST get approval before sending a track that captures the device; SHOULD allowlist send targets | Microphone goes through the browser's permission prompt; the TypeScript client rejects send tracks to origins outside an allowlist, which the demo host sets to the MCP server's origin |
| T7 | Instructions hidden in a screen or in speech | Anyone who can put text on the screen or speak nearby | Hosts MUST treat live content as untrusted | Guidance only; the demo host labels frames as data in the prompt it builds |
| T8 | Credential leaking through a gateway | Gateway | Gateways never forward the caller's credential and never pass `include` offers through | No gateway implemented |
| T9 | Resource exhaustion: many sessions or long ones | Client | `maxSessions` per principal; `expiresAt` | Enforced and tested |
| T10 | Media tampered with or observed in transit | Network attacker | WebRTC media is encrypted (DTLS-SRTP); offers are `https` except loopback by allowlist | pion and browser defaults |
| T11 | Session state lost when MCP is stateless | Infrastructure | Session state lives at the media endpoint | MCP servers and media endpoint run as separate processes in a test |
| T12 | A model asks for more than it needs | Model | Live request ceilings; server grants the smaller of its policy and the request | Implemented and tested |

## Not covered yet

- Recording: the draft points recordings at the files extension; no recording is implemented, so its
  retention and consent are not addressed here.
- Human takeover of input over a live session: out of scope for this draft.
- Gateways (T8) and media relays.
- Authentication of the internal API between MCP servers and the media endpoint beyond a shared
  secret.
