// Command live-watch is a headless client for the io.github.yophon/live
// extension. It calls an MCP tool that opens a live session, connects to the
// session, watches it for a while, and prints what arrived: frame rate,
// bitrate, records, and capture-to-arrival latency.
//
// With -snapshot it instead polls a snapshot tool as fast as it can, as a
// baseline for comparing a live session with repeated tool calls.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	_ "image/jpeg"
	"log"
	"os"
	"sort"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yophon/mcp-ext-live/go/client"
	"github.com/yophon/mcp-ext-live/go/live"
	"github.com/yophon/mcp-ext-live/go/media"
)

func main() {
	var (
		server   = flag.String("server", "http://127.0.0.1:8090/mcp", "MCP endpoint")
		tool     = flag.String("tool", "open_test_pattern", "tool that opens the session")
		seconds  = flag.Int("seconds", 10, "how long to watch")
		fps      = flag.Int("fps", 30, "video maxFps to request")
		width    = flag.Int("width", 1280, "video maxWidth to request")
		height   = flag.Int("height", 720, "video maxHeight to request")
		snapshot = flag.Bool("snapshot", false, "poll snapshot_test_pattern instead of opening a live session")
		asJSON   = flag.Bool("json", false, "print results as JSON")
		onlyOpen = flag.Bool("open-only", false, "open the session, print the live target as JSON, and exit without connecting")
	)
	flag.Parse()
	caps := &mcp.ClientCapabilities{}
	caps.AddExtension(live.ExtensionID, map[string]any{"transports": []string{live.TransportWHEP, live.TransportWHIP}, "directions": []string{"receive", "send"}})
	c := mcp.NewClient(&mcp.Implementation{Name: "live-watch", Version: "0.1.0"}, &mcp.ClientOptions{Capabilities: caps})
	ctx := context.Background()
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: *server}, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer cs.Close()

	if *onlyOpen {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: *tool})
		if err != nil {
			log.Fatal(err)
		}
		targets, _ := live.TargetsFrom(res)
		if res.IsError || len(targets) == 0 {
			log.Fatalf("no live target: %v", res.Content)
		}
		_ = json.NewEncoder(os.Stdout).Encode(targets[0])
		return
	}
	var result map[string]any
	if *snapshot {
		result = pollSnapshots(ctx, cs, *seconds, *width, *height)
	} else {
		result = watch(ctx, cs, *tool, *seconds, *fps, *width, *height)
	}
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(result)
		return
	}
	b, _ := json.MarshalIndent(result, "", "  ")
	fmt.Println(string(b))
}

func watch(ctx context.Context, cs *mcp.ClientSession, tool string, seconds, fps, width, height int) map[string]any {
	req := live.LiveRequest{Tracks: []live.TrackRequest{
		{Kind: live.KindVideo, MaxFps: fps, MaxWidth: width, MaxHeight: height},
		{Kind: live.KindAudio}, {Kind: live.KindText},
	}}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool,
		Meta: mcp.Meta{live.ExtensionID: map[string]any{"request": req}}})
	if err != nil {
		log.Fatal(err)
	}
	if res.IsError {
		log.Fatalf("tool error: %v", res.Content)
	}
	targets, err := live.TargetsFrom(res)
	if err != nil || len(targets) == 0 {
		log.Fatalf("no live target: %v", err)
	}
	tg := targets[0]
	start := time.Now()
	sess, err := client.Connect(ctx, tg, client.Options{})
	if err != nil {
		log.Fatal(err)
	}
	select {
	case <-sess.Connected:
	case <-time.After(15 * time.Second):
		log.Fatal("never connected")
	}
	connected := time.Since(start)
	time.Sleep(time.Duration(seconds) * time.Second)
	out := map[string]any{"mode": "live", "sessionId": tg.SessionID, "connectMs": connected.Milliseconds(), "tracks": map[string]any{}}
	for _, t := range tg.Tracks {
		st := sess.Stats(t.ID)
		span := st.LastAt.Sub(st.FirstAt).Seconds()
		m := map[string]any{"kind": t.Kind, "granted": t.Granted}
		if span > 0 {
			m["framesPerSec"] = round(float64(st.Frames) / span)
			m["kbitPerSec"] = round(float64(st.Bytes) * 8 / 1000 / span)
			m["recordsPerSec"] = round(float64(st.Records) / span)
		}
		if st.LatencySamples() > 0 {
			m["latencyMs"] = map[string]float64{
				"p50": ms(st.LatencyPercentile(50)), "p95": ms(st.LatencyPercentile(95)), "p99": ms(st.LatencyPercentile(99)),
			}
			m["latencySamples"] = st.LatencySamples()
		}
		if st.SeqGaps > 0 {
			m["seqGaps"] = st.SeqGaps
		}
		out["tracks"].(map[string]any)[t.ID] = m
	}
	_ = sess.Delete(ctx)
	return out
}

// pollSnapshots calls snapshot_test_pattern back to back and measures, for
// each returned image, the time from capture (read from the barcode) to
// arrival, plus the bytes on the wire as base64 inside JSON-RPC.
func pollSnapshots(ctx context.Context, cs *mcp.ClientSession, seconds, width, height int) map[string]any {
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	var lat []time.Duration
	var calls, wireBytes int
	start := time.Now()
	for time.Now().Before(deadline) {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "snapshot_test_pattern",
			Arguments: map[string]any{"width": width, "height": height, "quality": 80}})
		arrived := time.Now()
		if err != nil {
			log.Fatal(err)
		}
		calls++
		b, _ := json.Marshal(res)
		wireBytes += len(b)
		for _, c := range res.Content {
			ic, ok := c.(*mcp.ImageContent)
			if !ok {
				continue
			}
			img, _, err := image.Decode(bytes.NewReader(ic.Data))
			if err != nil {
				continue
			}
			if capMs, ok := media.DecodeBarcode(img); ok {
				lat = append(lat, arrived.Sub(time.UnixMilli(capMs)))
			}
		}
	}
	span := time.Since(start).Seconds()
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	pct := func(p float64) float64 {
		if len(lat) == 0 {
			return 0
		}
		return ms(lat[int(p/100*float64(len(lat)-1))])
	}
	return map[string]any{
		"mode": "snapshot-polling", "calls": calls, "framesPerSec": round(float64(calls) / span),
		"kbitPerSec":     round(float64(wireBytes) * 8 / 1000 / span),
		"latencyMs":      map[string]float64{"p50": pct(50), "p95": pct(95), "p99": pct(99)},
		"latencySamples": len(lat),
	}
}

func ms(d time.Duration) float64 { return round(float64(d.Microseconds()) / 1000) }
func round(f float64) float64    { return float64(int(f*10+0.5)) / 10 }
