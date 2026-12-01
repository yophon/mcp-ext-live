package demo

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pion/turn/v4"
	"github.com/pion/webrtc/v4"
	"github.com/yophon/mcp-ext-live/go/client"
	"github.com/yophon/mcp-ext-live/go/live"
	"github.com/yophon/mcp-ext-live/go/media"
)

// These tests cover normative statements not covered by demo_test.go. The
// requirement IDs refer to conformance/requirements.yaml.

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// LIVE-CAP-3: receivers ignore settings fields they do not recognize.
func TestUnknownSettingsFieldsIgnored(t *testing.T) {
	e := newEnv(t, nil)
	caps := &mcp.ClientCapabilities{}
	caps.AddExtension(live.ExtensionID, map[string]any{"transports": []string{"whep"}, "futureField": map[string]any{"x": 1}})
	c := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, &mcp.ClientOptions{Capabilities: caps})
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: e.srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := callOpen(t, cs, "open_test_pattern", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustTarget(t, res)
}

// LIVE-REQ-3, LIVE-TGT-3, LIVE-TGT-1: granted reports the values actually used
// (sizes rounded down to even numbers for the encoder), and the result
// describes the session in content.
func TestGrantedReportsActual(t *testing.T) {
	e := newEnv(t, nil)
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	res, err := callOpen(t, cs, "open_test_pattern", nil, &live.LiveRequest{Tracks: []live.TrackRequest{
		{Kind: live.KindVideo, MaxWidth: 641, MaxHeight: 361},
	}})
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	if g := tg.Tracks[0].Granted; g["maxWidth"] != 640 || g["maxHeight"] != 360 {
		t.Errorf("granted %v, want the even sizes actually used", g)
	}
	if strings.TrimSpace(textOf(res)) == "" {
		t.Error("result content does not describe the session")
	}
	if o := tg.Transports[0]; len(o.Headers) != 0 || o.Credentials != "omit" {
		t.Errorf("LIVE-OFFER-2: want a session URL with credentials omit and no headers, got %+v", o)
	}
}

// LIVE-WHEP-2, LIVE-WHEP-3, LIVE-TIME-1, LIVE-LIFE-1, LIVE-SEC-5: a second
// offer gets 409; an unexpected data channel is closed; sender reports
// arrive; sources stop when the session ends; logs never contain the
// session URL's secret.
func TestConnectionRules(t *testing.T) {
	requireFFmpeg(t)
	logs := &syncBuffer{}
	e := newEnv(t, func(m *media.Manager) {
		m.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	res, err := callOpen(t, cs, "open_test_pattern", nil, &live.LiveRequest{Tracks: []live.TrackRequest{
		{Kind: live.KindVideo, MaxFps: 15, MaxWidth: 320, MaxHeight: 180}, {Kind: live.KindText},
	}})
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, tg, client.Options{ExtraDataChannels: []string{"not-a-track"}})
	if err != nil {
		t.Fatal(err)
	}
	<-sess.Connected

	_, err = client.Connect(ctx, tg, client.Options{})
	var he *client.HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusConflict {
		t.Errorf("second offer: want 409, got %v", err)
	}

	waitFor(t, 10*time.Second, "sender reports and closed channel", func() bool {
		return sess.Stats("pattern").SenderReports > 0 && len(sess.ClosedChannels()) > 0
	})
	if got := sess.ClosedChannels(); got[0] != "not-a-track" {
		t.Errorf("closed channels %v", got)
	}

	if err := sess.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	before := status(t, e.mgr, tg.SessionID).Counters["pattern.frames"]
	time.Sleep(700 * time.Millisecond)
	if after := status(t, e.mgr, tg.SessionID).Counters["pattern.frames"]; after != before {
		t.Errorf("source kept running after the session ended: %d -> %d frames", before, after)
	}

	secret := strings.Split(strings.TrimPrefix(tg.Transports[0].URL, e.srv.URL+"/live/"), "/")[1]
	if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), "/live/") {
		t.Error("logs contain the session URL or its secret")
	}
	if !strings.Contains(logs.String(), tg.SessionID) {
		t.Error("logs should still identify the session by its ID")
	}
}

// LIVE-TOOL-1: tools that open live sessions say so, with their tracks.
func TestToolAnnotation(t *testing.T) {
	e := newEnv(t, nil)
	cs := connectMCP(t, e.srv.URL+"/mcp", true)
	tools, err := cs.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]*live.ToolMeta{}
	for _, tool := range tools.Tools {
		if tm, ok := live.ToolMetaFrom(tool); ok {
			found[tool.Name] = tm
		}
	}
	tm := found["open_audio_meter"]
	if tm == nil || !tm.Only || len(tm.Tracks) != 2 || tm.Tracks[0].Direction != live.Send {
		t.Fatalf("open_audio_meter annotation: %+v", tm)
	}
	if _, ok := found["snapshot_test_pattern"]; ok {
		t.Error("snapshot tool should not be annotated")
	}
}

// LIVE-LIFE-3: a session nobody connects to ends at the connect deadline.
func TestNeverConnected(t *testing.T) {
	e := newEnv(t, func(m *media.Manager) { m.ConnectDeadline = 300 * time.Millisecond })
	res, err := callOpen(t, connectMCP(t, e.srv.URL+"/mcp", true), "open_test_pattern", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	waitFor(t, 3*time.Second, "session to end", func() bool { return status(t, e.mgr, tg.SessionID).State == media.StateEnded })
	if r := status(t, e.mgr, tg.SessionID).EndReason; r != "never-connected" {
		t.Errorf("end reason %q", r)
	}
}

// LIVE-WHEP-5: a malformed offer gets 400 and does not end the session.
func TestBadOfferKeepsSession(t *testing.T) {
	requireFFmpeg(t)
	e := newEnv(t, nil)
	res, err := callOpen(t, connectMCP(t, e.srv.URL+"/mcp", true), "open_test_pattern", nil,
		&live.LiveRequest{Tracks: []live.TrackRequest{{Kind: live.KindText}}})
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	resp, err := http.Post(tg.Transports[0].URL, "application/sdp", strings.NewReader("not sdp"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", resp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, tg, client.Options{})
	if err != nil {
		t.Fatalf("retry after a bad offer: %v", err)
	}
	defer sess.Close()
	waitFor(t, 10*time.Second, "records after retry", func() bool { return sess.Stats("log").Records > 0 })
}

// LIVE-SEC-5b, LIVE-SEC-5d: a host-chosen TURN server replaces the offer's ICE
// servers, and with relay-only the media flows through the relay.
func TestRelayOnly(t *testing.T) {
	requireFFmpeg(t)
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	const realm, user, pass = "test", "live", "secret"
	var allocations atomic.Int64
	turnSrv, err := turn.NewServer(turn.ServerConfig{
		Realm: realm,
		AuthHandler: func(u, _ string, _ net.Addr) ([]byte, bool) {
			allocations.Add(1)
			return turn.GenerateAuthKey(user, realm, pass), u == user
		},
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn:            conn,
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP("127.0.0.1"), Address: "127.0.0.1"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer turnSrv.Close()

	e := newEnv(t, nil)
	res, err := callOpen(t, connectMCP(t, e.srv.URL+"/mcp", true), "open_test_pattern", nil, &live.LiveRequest{Tracks: []live.TrackRequest{
		{Kind: live.KindVideo, MaxFps: 15, MaxWidth: 320, MaxHeight: 180}, {Kind: live.KindText},
	}})
	if err != nil {
		t.Fatal(err)
	}
	tg := mustTarget(t, res)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, tg, client.Options{
		ICEServers: []webrtc.ICEServer{{URLs: []string{"turn:" + conn.LocalAddr().String()}, Username: user, Credential: pass}},
		RelayOnly:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	waitFor(t, 15*time.Second, "frames through the relay", func() bool { return sess.Stats("pattern").Frames >= 10 })
	if local, _ := sess.SelectedCandidateTypes(); local != "relay" {
		t.Errorf("selected local candidate %q, want relay", local)
	}
	if allocations.Load() == 0 {
		t.Error("the TURN server saw no requests")
	}
}
