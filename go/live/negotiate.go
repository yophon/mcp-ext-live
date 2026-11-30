package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Advertise adds the extension to a server's capabilities.
func Advertise(caps *mcp.ServerCapabilities, s ServerSettings) {
	m := map[string]any{"transports": s.Transports}
	if s.MaxSessions > 0 {
		m["maxSessions"] = s.MaxSessions
	}
	if s.Revision != "" {
		m["revision"] = s.Revision
	}
	caps.AddExtension(ExtensionID, m)
}

// ClientSettingsFrom returns the extension settings the client declared on
// this request, and whether it declared the extension at all.
func ClientSettingsFrom(req *mcp.CallToolRequest) (*ClientSettings, bool) {
	caps := req.ClientCapabilities()
	if caps == nil || caps.Extensions == nil {
		return nil, false
	}
	raw, ok := caps.Extensions[ExtensionID]
	if !ok {
		return nil, false
	}
	var s ClientSettings
	if err := remarshal(raw, &s); err != nil {
		// Declared, but unreadable: treat as declared with no transports.
		return &ClientSettings{}, true
	}
	if len(s.Directions) == 0 {
		s.Directions = []Direction{Receive}
	}
	return &s, true
}

// RequestFrom returns the live request in the request's _meta, or nil if
// there is none.
func RequestFrom(req *mcp.CallToolRequest) (*LiveRequest, error) {
	if req.Params == nil || req.Params.Meta == nil {
		return nil, nil
	}
	raw, ok := req.Params.Meta[ExtensionID]
	if !ok {
		return nil, nil
	}
	var wrapper struct {
		Request *LiveRequest `json:"request"`
	}
	if err := remarshal(raw, &wrapper); err != nil {
		return nil, fmt.Errorf("invalid live request: %w", err)
	}
	return wrapper.Request, nil
}

// MissingCapabilityError is the JSON-RPC error a server returns when a tool
// can only open a live session and the request did not declare the extension.
func MissingCapabilityError() error {
	data := mcp.MissingRequiredClientCapabilityData{
		RequiredCapabilities: &mcp.ClientCapabilities{
			Extensions: map[string]any{ExtensionID: map[string]any{}},
		},
	}
	b, _ := json.Marshal(data)
	return &jsonrpc.Error{
		Code:    mcp.CodeMissingRequiredClientCapabilities,
		Message: "this tool requires the " + ExtensionID + " extension",
		Data:    b,
	}
}

// ErrNoCommonTransport is returned by ChooseTransports when the client and
// server share no transport type.
var ErrNoCommonTransport = errors.New("no transport type in common with the client")

// ChooseTransports returns the transport types to offer, in order: the
// client's preference from its live request if it gave one, otherwise the
// server's order, restricted to types both sides support and that fit the
// session's directions.
func ChooseTransports(server []string, client *ClientSettings, req *LiveRequest, hasSend bool) ([]string, error) {
	supported := func(t string) bool {
		if !slices.Contains(server, t) || !slices.Contains(client.Transports, t) {
			return false
		}
		// WHEP is receive-only; WHIP carries sessions with send tracks.
		if hasSend {
			return t == TransportWHIP
		}
		return t == TransportWHEP
	}
	order := server
	if req != nil && len(req.Transports) > 0 {
		order = req.Transports
	}
	var out []string
	for _, t := range order {
		if supported(t) && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil, ErrNoCommonTransport
	}
	return out, nil
}

// TrackCapability is what a server can provide for one track. Max holds the
// server's own ceiling for each numeric parameter, such as "maxFps".
type TrackCapability struct {
	ID        string
	Kind      Kind
	Direction Direction
	Reliable  bool
	Label     string
	Max       map[string]int
}

// ErrNoTracks is returned by Grant when no track fits the client.
var ErrNoTracks = errors.New("no track the client can handle")

// Grant decides which tracks to open and with what parameters. A track is
// granted if the client can handle its kind and direction and, when the
// client sent a live request with tracks, if the request asks for a track of
// that kind and direction. Each granted parameter is the smaller of the
// server's ceiling and the client's ceiling.
func Grant(caps []TrackCapability, client *ClientSettings, req *LiveRequest) ([]Track, error) {
	used := make([]bool, 0)
	if req != nil {
		used = make([]bool, len(req.Tracks))
	}
	var out []Track
	for _, c := range caps {
		if len(client.Kinds) > 0 && !slices.Contains(client.Kinds, c.Kind) {
			continue
		}
		if !slices.Contains(client.Directions, c.Direction) {
			continue
		}
		var tr *TrackRequest
		if req != nil && len(req.Tracks) > 0 {
			for i := range req.Tracks {
				r := &req.Tracks[i]
				dir := r.Direction
				if dir == "" {
					dir = Receive
				}
				if !used[i] && r.Kind == c.Kind && dir == c.Direction {
					used[i] = true
					tr = r
					break
				}
			}
			if tr == nil {
				continue
			}
		}
		granted := map[string]int{}
		for k, max := range c.Max {
			v := max
			if tr != nil {
				if want := tr.param(k); want > 0 && want < v {
					v = want
				}
			}
			granted[k] = v
		}
		out = append(out, Track{
			ID: c.ID, Kind: c.Kind, Direction: c.Direction,
			Reliable: c.Reliable, Label: c.Label, Granted: granted,
		})
	}
	if len(out) == 0 {
		return nil, ErrNoTracks
	}
	return out, nil
}

func (r *TrackRequest) param(name string) int {
	switch name {
	case "maxFps":
		return r.MaxFps
	case "maxWidth":
		return r.MaxWidth
	case "maxHeight":
		return r.MaxHeight
	case "maxBitrate":
		return r.MaxBitrate
	case "sampleRate":
		return r.SampleRate
	case "channels":
		return r.Channels
	}
	return 0
}

// Annotate marks a tool as opening live sessions with the given tracks.
func Annotate(t *mcp.Tool, caps []TrackCapability, only bool) {
	if t.Meta == nil {
		t.Meta = mcp.Meta{}
	}
	tm := ToolMeta{Only: only}
	for _, c := range caps {
		tm.Tracks = append(tm.Tracks, ToolTrack{Kind: c.Kind, Direction: c.Direction})
	}
	t.Meta[ExtensionID] = tm
}

// ToolMetaFrom reads a tool's live annotation, if any.
func ToolMetaFrom(t *mcp.Tool) (*ToolMeta, bool) {
	if t == nil || t.Meta == nil {
		return nil, false
	}
	raw, ok := t.Meta[ExtensionID]
	if !ok {
		return nil, false
	}
	var tm ToolMeta
	if remarshal(raw, &tm) != nil {
		return nil, false
	}
	return &tm, true
}

// Attach adds a live target to a tool result's _meta.
func Attach(res *mcp.CallToolResult, t Target) {
	if res.Meta == nil {
		res.Meta = mcp.Meta{}
	}
	var rm ResultMeta
	if existing, ok := res.Meta[ExtensionID]; ok {
		_ = remarshal(existing, &rm)
	}
	rm.Sessions = append(rm.Sessions, t)
	res.Meta[ExtensionID] = rm
}

// TargetsFrom reads the live targets from a tool result, for clients.
func TargetsFrom(res *mcp.CallToolResult) ([]Target, error) {
	if res == nil || res.Meta == nil {
		return nil, nil
	}
	raw, ok := res.Meta[ExtensionID]
	if !ok {
		return nil, nil
	}
	var rm ResultMeta
	if err := remarshal(raw, &rm); err != nil {
		return nil, err
	}
	return rm.Sessions, nil
}

// ErrorResult is a tool result with isError set, for refusals the model can
// relay to the user.
func ErrorResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: msg}},
	}
}

func remarshal(from, to any) error {
	b, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to)
}
