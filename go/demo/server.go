// Package demo builds the MCP server of the live-demo reference server: tools
// that open live sessions of the io.github.yophon/live extension, a tool that
// stops them, and a snapshot tool for clients without the extension.
package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yophon/mcp-ext-live/go/live"
	"github.com/yophon/mcp-ext-live/go/media"
)

// openTool describes one tool that opens a live session.
type openTool struct {
	name, description, summary string
	caps                       []live.TrackCapability
	sources                    map[string]string // track ID -> source
}

var openTools = []openTool{
	{
		name:        "open_test_pattern",
		description: "Open a live session with a synthetic test pattern (video with a visible clock), a test tone (audio), and a build log (text). Use it to try the live extension without a real device.",
		summary:     "test pattern video, tone audio, and build log text",
		caps: []live.TrackCapability{
			{ID: "pattern", Kind: live.KindVideo, Direction: live.Receive, Label: "Test pattern",
				Max: map[string]int{"maxFps": 30, "maxWidth": 1280, "maxHeight": 720, "maxBitrate": 1_500_000}},
			{ID: "tone", Kind: live.KindAudio, Direction: live.Receive, Label: "440 Hz tone",
				Max: map[string]int{"sampleRate": 48000, "channels": 2}},
			{ID: "log", Kind: live.KindText, Direction: live.Receive, Reliable: true, Label: "Build log"},
		},
		sources: map[string]string{"pattern": "pattern", "tone": "tone", "log": "log"},
	},
	{
		name:        "open_screen",
		description: "Open a live session that shows this computer's screen. The person at the computer may be asked to approve it.",
		summary:     "this computer's screen",
		caps: []live.TrackCapability{
			{ID: "screen", Kind: live.KindVideo, Direction: live.Receive, Label: "Screen",
				Max: map[string]int{"maxFps": 30, "maxWidth": 1920, "maxHeight": 1080, "maxBitrate": 3_000_000}},
		},
		sources: map[string]string{"screen": "screen"},
	},
	{
		name:        "open_audio_meter",
		description: "Open a live session in which the client sends audio, such as a microphone, and the server reports its level about ten times a second.",
		summary:     "audio level meter for audio you send",
		caps: []live.TrackCapability{
			{ID: "mic", Kind: live.KindAudio, Direction: live.Send, Label: "Audio to measure",
				Max: map[string]int{"sampleRate": 48000, "channels": 2}},
			{ID: "levels", Kind: live.KindText, Direction: live.Receive, Reliable: true, Label: "Audio levels"},
		},
		sources: map[string]string{"mic": "mic-in", "levels": "levels"},
	},
}

type openArgs struct {
	Seconds int `json:"seconds,omitempty"`
}

// NewServer returns the demo MCP server.
func NewServer(backend media.Backend, defaultTTL time.Duration, maxSessions int) *mcp.Server {
	caps := &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}
	live.Advertise(caps, live.ServerSettings{Transports: []string{live.TransportWHEP, live.TransportWHIP}, MaxSessions: maxSessions})
	srv := mcp.NewServer(&mcp.Implementation{Name: "live-demo", Version: "0.1.0"}, &mcp.ServerOptions{Capabilities: caps})

	openSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"seconds": map[string]any{"type": "integer", "minimum": 5, "maximum": 3600,
				"description": "How long the session may last. The server may shorten it."},
		},
	}
	for _, t := range openTools {
		t := t
		tool := &mcp.Tool{Name: t.name, Description: t.description, InputSchema: openSchema}
		live.Annotate(tool, t.caps, true)
		srv.AddTool(tool,
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return openSession(ctx, req, t, backend, defaultTTL)
			})
	}

	srv.AddTool(&mcp.Tool{
		Name:        "stop_session",
		Description: "End a live session.",
		InputSchema: map[string]any{"type": "object", "required": []string{"sessionId"},
			"properties": map[string]any{"sessionId": map[string]any{"type": "string"}}},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Params.Arguments, &args)
		if err := backend.End(ctx, args.SessionID, "stopped-by-tool"); err != nil {
			return live.ErrorResult("Could not stop session " + args.SessionID + ": " + err.Error()), nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "Session " + args.SessionID + " ended."}}}, nil
	})

	srv.AddTool(&mcp.Tool{
		Name:        "snapshot_test_pattern",
		Description: "Return one frame of the test pattern as a JPEG image. Works without the live extension.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"width":   map[string]any{"type": "integer", "minimum": 64, "maximum": 1920},
			"height":  map[string]any{"type": "integer", "minimum": 64, "maximum": 1080},
			"quality": map[string]any{"type": "integer", "minimum": 10, "maximum": 100},
		}},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := struct{ Width, Height, Quality int }{1280, 720, 80}
		_ = json.Unmarshal(req.Params.Arguments, &args)
		img := image.NewRGBA(image.Rect(0, 0, args.Width&^1, args.Height&^1))
		media.RenderPattern(img, 0, time.Now())
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: args.Quality}); err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: buf.Bytes(), MIMEType: "image/jpeg"}}}, nil
	})

	// Clients that did not declare the extension do not see tools that can only
	// open live sessions.
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if method != "tools/list" || err != nil {
				return res, err
			}
			lr, ok := req.(*mcp.ListToolsRequest)
			if !ok {
				return res, err
			}
			if c := lr.ClientCapabilities(); c != nil && c.Extensions != nil {
				if _, declared := c.Extensions[live.ExtensionID]; declared {
					return res, err
				}
			}
			out := res.(*mcp.ListToolsResult)
			kept := out.Tools[:0:0]
			for _, tool := range out.Tools {
				if tm, ok := live.ToolMetaFrom(tool); ok && tm.Only {
					continue
				}
				kept = append(kept, tool)
			}
			out.Tools = kept
			return out, nil
		}
	})
	return srv
}

func openSession(ctx context.Context, req *mcp.CallToolRequest, t openTool, backend media.Backend, defaultTTL time.Duration) (*mcp.CallToolResult, error) {
	settings, ok := live.ClientSettingsFrom(req)
	if !ok {
		return nil, live.MissingCapabilityError()
	}
	lreq, err := live.RequestFrom(req)
	if err != nil {
		return live.ErrorResult(err.Error()), nil
	}
	var args openArgs
	if len(req.Params.Arguments) > 0 {
		_ = json.Unmarshal(req.Params.Arguments, &args)
	}
	tracks, err := live.Grant(t.caps, settings, lreq)
	if err != nil {
		return live.ErrorResult("Cannot open a live session: " + err.Error()), nil
	}
	hasSend := false
	var bindings []media.Binding
	for i := range tracks {
		normalizeVideo(&tracks[i])
		hasSend = hasSend || tracks[i].Direction == live.Send
		bindings = append(bindings, media.Binding{Track: tracks[i], Source: t.sources[tracks[i].ID]})
	}
	transports, err := live.ChooseTransports([]string{live.TransportWHEP, live.TransportWHIP}, settings, lreq, hasSend)
	if err != nil {
		return live.ErrorResult("Cannot open a live session: " + err.Error()), nil
	}
	ttl := defaultTTL
	if args.Seconds > 0 {
		ttl = min(ttl, time.Duration(args.Seconds)*time.Second)
	}
	if lreq != nil && lreq.MaxDurationMs > 0 {
		ttl = min(ttl, time.Duration(lreq.MaxDurationMs)*time.Millisecond)
	}
	target, err := backend.Open(ctx, media.Spec{
		Bindings: bindings, Transports: transports, TTL: ttl,
		Description: "Live session: " + t.summary, Principal: "local",
	})
	switch {
	case errors.Is(err, media.ErrDenied):
		return live.ErrorResult("The person at the device declined the live session."), nil
	case errors.Is(err, media.ErrTooMany):
		return live.ErrorResult("Too many live sessions are open. End one with stop_session first."), nil
	case err != nil:
		return nil, err
	}
	var parts []string
	for _, tr := range target.Tracks {
		parts = append(parts, describeTrack(tr))
	}
	res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(
		"Live session %s opened with %s. It ends at %s unless stopped earlier with stop_session.",
		target.SessionID, strings.Join(parts, ", "), target.ExpiresAt)}}}
	live.Attach(res, target)
	return res, nil
}

// normalizeVideo rounds granted video sizes down to even numbers, which the
// encoder needs, so that the granted values are the values actually used.
func normalizeVideo(t *live.Track) {
	if t.Kind != live.KindVideo {
		return
	}
	for _, k := range []string{"maxWidth", "maxHeight"} {
		v := t.Granted[k] &^ 1
		t.Granted[k] = max(v, 64)
	}
	t.Granted["maxFps"] = max(t.Granted["maxFps"], 1)
	t.Granted["maxBitrate"] = max(t.Granted["maxBitrate"], 100_000)
}

func describeTrack(t live.Track) string {
	g := t.Granted
	switch t.Kind {
	case live.KindVideo:
		return fmt.Sprintf("%s video %q up to %dx%d at %d fps", t.Direction, t.ID, g["maxWidth"], g["maxHeight"], g["maxFps"])
	case live.KindAudio:
		return fmt.Sprintf("%s audio %q", t.Direction, t.ID)
	default:
		return fmt.Sprintf("%s %s track %q", t.Direction, t.Kind, t.ID)
	}
}

// CORS lets browser MCP clients on other origins call the server.
func CORS(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		if hdr := r.Header.Get("Access-Control-Request-Headers"); hdr != "" {
			w.Header().Set("Access-Control-Allow-Headers", hdr)
		}
		w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id, Mcp-Protocol-Version")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.ServeHTTP(w, r)
	})
}
