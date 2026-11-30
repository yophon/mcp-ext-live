// Package live implements the protocol side of the io.github.yophon/live MCP
// extension: the types that travel in MCP messages, and helpers for servers
// that open live sessions. It does not depend on any media stack; see the
// media package for a WebRTC media endpoint.
package live

// ExtensionID is the extension identifier, used as the key in capability
// declarations and in request and result _meta.
const ExtensionID = "io.github.yophon/live"

// Kind is the kind of content a track carries.
type Kind string

const (
	KindVideo Kind = "video"
	KindAudio Kind = "audio"
	KindText  Kind = "text"
	KindData  Kind = "data"
)

// Direction is the direction a track flows, from the client's point of view.
type Direction string

const (
	// Receive tracks flow from the server to the client.
	Receive Direction = "receive"
	// Send tracks flow from the client to the server.
	Send Direction = "send"
)

// Transport types defined by this revision.
const (
	TransportWHEP = "whep"
	TransportWHIP = "whip"
)

// ClientSettings is the settings object a client declares under the extension
// identifier in its per-request client capabilities.
type ClientSettings struct {
	Transports []string    `json:"transports"`
	Directions []Direction `json:"directions,omitempty"`
	Kinds      []Kind      `json:"kinds,omitempty"`
	Revision   string      `json:"revision,omitempty"`
}

// ServerSettings is the settings object a server advertises under the
// extension identifier in its server/discover capabilities.
type ServerSettings struct {
	Transports  []string `json:"transports"`
	MaxSessions int      `json:"maxSessions,omitempty"`
	Revision    string   `json:"revision,omitempty"`
}

// TrackRequest is what a client asks for one track. Zero numeric fields mean
// "no ceiling from the client".
type TrackRequest struct {
	Kind       Kind      `json:"kind"`
	Direction  Direction `json:"direction,omitempty"`
	MaxFps     int       `json:"maxFps,omitempty"`
	MaxWidth   int       `json:"maxWidth,omitempty"`
	MaxHeight  int       `json:"maxHeight,omitempty"`
	MaxBitrate int       `json:"maxBitrate,omitempty"`
	SampleRate int       `json:"sampleRate,omitempty"`
	Channels   int       `json:"channels,omitempty"`
}

// LiveRequest is the optional live request a client puts in the _meta of a
// tools/call request, under the extension identifier, in the "request" field.
// It is a ceiling, not a demand.
type LiveRequest struct {
	Tracks        []TrackRequest `json:"tracks,omitempty"`
	Transports    []string       `json:"transports,omitempty"`
	MaxDurationMs int64          `json:"maxDurationMs,omitempty"`
}

// Track describes one track of an open session, as granted by the server.
type Track struct {
	ID        string         `json:"id"`
	Kind      Kind           `json:"kind"`
	Direction Direction      `json:"direction"`
	Reliable  bool           `json:"reliable"`
	Granted   map[string]int `json:"granted,omitempty"`
	Label     string         `json:"label,omitempty"`
}

// ICEServer is a STUN or TURN server a WebRTC client may use.
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// TransportOffer is one way to connect to a session. It is a target under the
// files extension's Targets rules.
type TransportOffer struct {
	Type        string            `json:"type"`
	URL         string            `json:"url,omitempty"`
	Path        string            `json:"path,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Credentials string            `json:"credentials"`
	ICEServers  []ICEServer       `json:"iceServers,omitempty"`
}

// Target is a live target: an open session and how to connect to it.
type Target struct {
	SessionID  string           `json:"sessionId"`
	ExpiresAt  string           `json:"expiresAt"`
	Tracks     []Track          `json:"tracks"`
	Transports []TransportOffer `json:"transports"`
}

// ToolMeta is the value a server puts in a tool definition's _meta under the
// extension identifier, to say that the tool opens live sessions and with
// which tracks. Only means the tool can do nothing useful without the
// extension.
type ToolMeta struct {
	Tracks []ToolTrack `json:"tracks"`
	Only   bool        `json:"only,omitempty"`
}

// ToolTrack is one track a tool may open.
type ToolTrack struct {
	Kind      Kind      `json:"kind"`
	Direction Direction `json:"direction"`
}

// ResultMeta is the value a server puts in a CallToolResult's _meta under the
// extension identifier.
type ResultMeta struct {
	Sessions []Target `json:"sessions"`
}

// Record is one text or data record, sent as one data channel message.
type Record struct {
	// TS is the capture time in milliseconds since the Unix epoch, on the
	// sender's clock.
	TS int64 `json:"ts"`
	// Seq increases by one per record on a track, starting at 0.
	Seq  uint64 `json:"seq"`
	Data any    `json:"data"`
}
