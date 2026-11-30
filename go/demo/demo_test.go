package demo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yophon/mcp-ext-live/go/client"
	"github.com/yophon/mcp-ext-live/go/live"
	"github.com/yophon/mcp-ext-live/go/media"
)

// env is one running reference server: a media endpoint and an MCP server.
type env struct {
	srv *httptest.Server
	mgr *media.Manager
}

func requireFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath(media.FFmpeg); err != nil {
		t.Skip("ffmpeg not found")
	}
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newEnv(t *testing.T, configure func(*media.Manager)) *env {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	m := media.NewManager(srv.URL)
	m.Logger = quietLogger()
	if configure != nil {
		configure(m)
	}
	mux.Handle("/", m.Handler())
	mux.Handle("/mcp", mcpHandler(NewServer(m, time.Minute, m.MaxSessions)))
	return &env{srv: srv, mgr: m}
}

func mcpHandler(s *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

func connectMCP(t *testing.T, url string, declare bool, transports ...string) *mcp.ClientSession {
	t.Helper()
	caps := &mcp.ClientCapabilities{}
	if declare {
		if len(transports) == 0 {
			transports = []string{live.TransportWHEP, live.TransportWHIP}
		}
		caps.AddExtension(live.ExtensionID, map[string]any{
			"transports": transports, "directions": []string{"receive", "send"},
		})
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, &mcp.ClientOptions{Capabilities: caps})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url}, nil)
	if err != nil {
		t.Fatalf("connect MCP: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func callOpen(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any, req *live.LiveRequest) (*mcp.CallToolResult, error) {
	t.Helper()
	p := &mcp.CallToolParams{Name: tool, Arguments: args}
	if req != nil {
		p.Meta = mcp.Meta{live.ExtensionID: map[string]any{"request": req}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return cs.CallTool(ctx, p)
}

func mustTarget(t *testing.T, res *mcp.CallToolResult) live.Target {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool error: %v", textOf(res))
	}
	ts, err := live.TargetsFrom(res)
	if err != nil || len(ts) != 1 {
		t.Fatalf("want one live target, got %d (%v)", len(ts), err)
	}
	return ts[0]
}

func textOf(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func status(t *testing.T, m *media.Manager, id string) media.Status {
	t.Helper()
	for _, s := range m.Statuses() {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no session %s", id)
	return media.Status{}
}

// LIVE-CAP: a client that did not declare the extension does not see
// live-only tools and gets -32021 if it calls one.
func TestUndeclaredClient(t *testing.T) {
	e := newEnv(t, nil)
	cs := connectMCP(t, e.srv.URL+"/mcp", false)
	tools, err := cs.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if strings.HasPrefix(tool.Name, "open_") {
			t.Errorf("tool %s listed to a client without the extension", tool.Name)
		}
	}
	_, err = callOpen(t, cs, "open_test_pattern", nil, nil)
	var we *jsonrpc.Error
	if !errors.As(err, &we) || we.Code != mcp.CodeMissingRequiredClientCapabilities {
		t.Fatalf("want -32021, got %v", err)
	}
	if !strings.Contains(string(we.Data), live.ExtensionID) {
		t.Errorf("error data does not name the extension: %s", we.Data)
	}
}

// LIVE-CAP: the server advertises the extension in server/discover.
func TestServerAdvertises(t *testing.T) {
	e := newEnv(t, nil)
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	caps := cs.InitializeResult().Capabilities
	raw, ok := caps.Extensions[live.ExtensionID]
	if !ok {
		t.Fatal("extension not advertised")
	}
	b, _ := json.Marshal(raw)
	var s live.ServerSettings
	_ = json.Unmarshal(b, &s)
	if len(s.Transports) == 0 {
		t.Errorf("no transports advertised: %s", b)
	}
}

// LIVE-REQ: granted parameters never exceed the request, nor the server's own
// ceiling; LIVE-TARGET: the target is well formed and stays out of content.
func TestCeilingsAndTarget(t *testing.T) {
	e := newEnv(t, nil)
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	res, err := callOpen(t, cs, "open_test_pattern", nil, &live.LiveRequest{Tracks: []live.TrackRequest{
		{Kind: live.KindVideo, MaxFps: 120, MaxWidth: 640, MaxHeight: 361},
		{Kind: live.KindText},
	}})
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	if len(tg.Tracks) != 2 {
		t.Fatalf("asked for video and text only, got %d tracks", len(tg.Tracks))
	}
	v := tg.Tracks[0]
	if v.Granted["maxFps"] != 30 || v.Granted["maxWidth"] != 640 || v.Granted["maxHeight"] > 361 {
		t.Errorf("bad grant: %v", v.Granted)
	}
	if _, err := time.Parse(time.RFC3339, tg.ExpiresAt); err != nil {
		t.Errorf("expiresAt %q: %v", tg.ExpiresAt, err)
	}
	if strings.Contains(textOf(res), "/live/") {
		t.Errorf("target URL leaked into content: %s", textOf(res))
	}
	if len(tg.Transports) == 0 || tg.Transports[0].Type != live.TransportWHEP || tg.Transports[0].Credentials != "omit" {
		t.Errorf("bad transports: %+v", tg.Transports)
	}
}

// LIVE-TRANSPORT: no transport in common gives isError.
func TestNoCommonTransport(t *testing.T) {
	e := newEnv(t, nil)
	cs := connectMCP(t, e.srv.URL+"/mcp", true, "moq")
	res, err := callOpen(t, cs, "open_test_pattern", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("want isError")
	}
}

// End to end: tracks arrive with the right IDs, records are in sequence, and
// the capture time extension is present. DELETE ends the session, and the
// session then refuses new connections.
func TestWatchAndDelete(t *testing.T) {
	requireFFmpeg(t)
	e := newEnv(t, nil)
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	res, err := callOpen(t, cs, "open_test_pattern", nil, &live.LiveRequest{Tracks: []live.TrackRequest{
		{Kind: live.KindVideo, MaxFps: 15, MaxWidth: 640, MaxHeight: 360},
		{Kind: live.KindAudio}, {Kind: live.KindText},
	}})
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, tg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-sess.Connected:
	case <-ctx.Done():
		t.Fatal("never connected")
	}
	waitFor(t, 15*time.Second, "video, audio and log", func() bool {
		return sess.Stats("pattern").Frames >= 20 && sess.Stats("tone").Packets >= 50 && sess.Stats("log").Records >= 3
	})
	if s := sess.Stats("log"); s.SeqGaps != 0 {
		t.Errorf("log records out of sequence: %d gaps", s.SeqGaps)
	}
	if v := sess.Stats("pattern"); v.LatencySamples() == 0 {
		t.Error("no capture time extension on video")
	} else {
		t.Logf("video capture-to-arrival p50=%v p95=%v over %d frames", v.LatencyPercentile(50), v.LatencyPercentile(95), v.LatencySamples())
	}
	if err := sess.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "session to end", func() bool { return status(t, e.mgr, tg.SessionID).State == media.StateEnded })
	if r := status(t, e.mgr, tg.SessionID).EndReason; r != "deleted-by-client" {
		t.Errorf("end reason %q", r)
	}
	_, err = client.Connect(ctx, tg, client.Options{})
	var he *client.HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusGone {
		t.Errorf("want 410 for an ended session, got %v", err)
	}
}

// LIVE-LIFECYCLE: a session ends at expiresAt even while connected.
func TestExpiry(t *testing.T) {
	requireFFmpeg(t)
	e := newEnv(t, nil)
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	res, err := callOpen(t, cs, "open_test_pattern", nil, &live.LiveRequest{
		MaxDurationMs: 2000,
		Tracks:        []live.TrackRequest{{Kind: live.KindText}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	exp, _ := time.Parse(time.RFC3339, tg.ExpiresAt)
	if time.Until(exp) > 3*time.Second {
		t.Errorf("expiresAt %v ignores maxDurationMs", exp)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, tg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-sess.Closed:
	case <-ctx.Done():
		t.Fatal("connection not closed at expiry")
	}
	if r := status(t, e.mgr, tg.SessionID).EndReason; r != "expired" {
		t.Errorf("end reason %q", r)
	}
}

// Consent on the device: a denied session is an isError result; an approved
// one opens; stopping on the device ends it.
func TestDeviceConsentAndStop(t *testing.T) {
	e := newEnv(t, func(m *media.Manager) { m.Consent = media.ConsentDevice; m.ConsentTimeout = 10 * time.Second })
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	answer := func(approve bool) {
		go func() {
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				resp, err := http.Get(e.srv.URL + "/device/api/state")
				if err == nil {
					var st struct {
						Pending []struct{ ID string } `json:"pending"`
					}
					_ = json.NewDecoder(resp.Body).Decode(&st)
					resp.Body.Close()
					if len(st.Pending) > 0 {
						body := `{"approve":false}`
						if approve {
							body = `{"approve":true}`
						}
						r, _ := http.Post(e.srv.URL+"/device/api/consent/"+st.Pending[0].ID, "application/json", strings.NewReader(body))
						if r != nil {
							r.Body.Close()
						}
						return
					}
				}
				time.Sleep(50 * time.Millisecond)
			}
		}()
	}
	answer(false)
	res, err := callOpen(t, cs, "open_test_pattern", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(textOf(res), "declined") {
		t.Fatalf("want a declined isError result, got %v", textOf(res))
	}
	answer(true)
	res, err = callOpen(t, cs, "open_test_pattern", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	r, _ := http.Post(e.srv.URL+"/device/api/sessions/"+tg.SessionID+"/stop", "application/json", nil)
	r.Body.Close()
	if st := status(t, e.mgr, tg.SessionID); st.State != media.StateEnded || st.EndReason != "stopped-on-device" {
		t.Errorf("got %s %s", st.State, st.EndReason)
	}
}

// LIVE-SESSIONS: maxSessions is enforced.
func TestMaxSessions(t *testing.T) {
	e := newEnv(t, func(m *media.Manager) { m.MaxSessions = 1 })
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	if res, _ := callOpen(t, cs, "open_test_pattern", nil, nil); res == nil || res.IsError {
		t.Fatal("first session should open")
	}
	res, err := callOpen(t, cs, "open_test_pattern", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("second session should be refused")
	}
}

// Stateless MCP: the MCP servers and the media endpoint run separately. A
// session opened through one MCP server is stopped through another.
func TestSplitProcesses(t *testing.T) {
	const secret = "s3cret"
	mediaMux := http.NewServeMux()
	mediaSrv := httptest.NewServer(mediaMux)
	defer mediaSrv.Close()
	m := media.NewManager(mediaSrv.URL)
	m.Logger = quietLogger()
	m.InternalSecret = secret
	mediaMux.Handle("/", m.Handler())

	remote := &media.RemoteBackend{BaseURL: mediaSrv.URL, Secret: secret}
	a := httptest.NewServer(mcpHandler(NewServer(remote, time.Minute, 4)))
	defer a.Close()
	b := httptest.NewServer(mcpHandler(NewServer(remote, time.Minute, 4)))
	defer b.Close()

	res, err := callOpen(t, connectMCP(t, a.URL, true), "open_test_pattern", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	if !strings.HasPrefix(tg.Transports[0].URL, mediaSrv.URL) {
		t.Errorf("offer should point at the media endpoint: %s", tg.Transports[0].URL)
	}
	ctx := context.Background()
	stop, err := connectMCP(t, b.URL, true).CallTool(ctx, &mcp.CallToolParams{Name: "stop_session", Arguments: map[string]any{"sessionId": tg.SessionID}})
	if err != nil || stop.IsError {
		t.Fatalf("stop through the other MCP server: %v %v", err, stop)
	}
	if st := status(t, m, tg.SessionID); st.EndReason != "stopped-by-tool" {
		t.Errorf("end reason %q", st.EndReason)
	}
	// Bad secret is refused.
	bad := &media.RemoteBackend{BaseURL: mediaSrv.URL, Secret: "wrong"}
	if _, err := bad.Open(ctx, media.Spec{}); err == nil {
		t.Error("internal API accepted a wrong secret")
	}
}

// LIVE-WHIP: a session with a send track uses WHIP; the server receives the
// client's audio and reports on a receive text track in the same connection.
func TestSendAudio(t *testing.T) {
	requireFFmpeg(t)
	e := newEnv(t, nil)
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	res, err := callOpen(t, cs, "open_audio_meter", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	if tg.Transports[0].Type != live.TransportWHIP {
		t.Fatalf("want whip, got %s", tg.Transports[0].Type)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, tg, client.Options{SendAudio: func(ctx context.Context, write func([]byte, time.Duration) error) error {
		return media.RunTone(ctx, func(f media.Frame) { _ = write(f.Data, f.Duration) })
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	waitFor(t, 15*time.Second, "level records", func() bool { return sess.Stats("levels").Records >= 5 })
	var last struct{ Packets int }
	_ = json.Unmarshal(sess.Stats("levels").LastData, &last)
	if last.Packets == 0 {
		t.Errorf("server reported no packets: %s", sess.Stats("levels").LastData)
	}
}
