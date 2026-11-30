package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yophon/mcp-ext-live/go/live"
	"github.com/yophon/mcp-ext-live/go/media"
)

// mockModel stands in for a realtime model API: it checks the setup message,
// acknowledges it, records realtimeInput messages, and answers with text.
type mockModel struct {
	mu        sync.Mutex
	setup     map[string]any
	frames    [][]byte
	arrived   []time.Time
	audio     int
	audioMime string
	texts     []string
	bad       []string
}

func (m *mockModel) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		c.SetReadLimit(16 << 20)
		ctx := r.Context()
		for {
			_, msg, err := c.Read(ctx)
			if err != nil {
				return
			}
			var in map[string]json.RawMessage
			if json.Unmarshal(msg, &in) != nil {
				m.mu.Lock()
				m.bad = append(m.bad, "not JSON")
				m.mu.Unlock()
				continue
			}
			switch {
			case in["setup"] != nil:
				var s map[string]any
				_ = json.Unmarshal(in["setup"], &s)
				m.mu.Lock()
				m.setup = s
				m.mu.Unlock()
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"setupComplete":{}}`))
			case in["realtimeInput"] != nil:
				var ri struct {
					Video *blob   `json:"video"`
					Audio *blob   `json:"audio"`
					Text  *string `json:"text"`
				}
				_ = json.Unmarshal(in["realtimeInput"], &ri)
				m.mu.Lock()
				switch {
				case ri.Video != nil:
					b, _ := base64.StdEncoding.DecodeString(ri.Video.Data)
					if ri.Video.MimeType != "image/jpeg" {
						m.bad = append(m.bad, "video mime "+ri.Video.MimeType)
					}
					m.frames = append(m.frames, b)
					m.arrived = append(m.arrived, time.Now())
					if len(m.frames)%2 == 0 {
						reply := `{"serverContent":{"modelTurn":{"parts":[{"text":"I see the test pattern."}]},"turnComplete":true}}`
						_ = c.Write(ctx, websocket.MessageText, []byte(reply))
					}
				case ri.Audio != nil:
					b, _ := base64.StdEncoding.DecodeString(ri.Audio.Data)
					m.audio += len(b)
					m.audioMime = ri.Audio.MimeType
				case ri.Text != nil:
					m.texts = append(m.texts, *ri.Text)
				default:
					m.bad = append(m.bad, "empty realtimeInput")
				}
				m.mu.Unlock()
			default:
				m.mu.Lock()
				m.bad = append(m.bad, "unexpected message "+string(msg[:min(len(msg), 60)]))
				m.mu.Unlock()
			}
		}
	}
}

func TestBridgeToRealtimeModel(t *testing.T) {
	if _, err := exec.LookPath(FFmpeg); err != nil {
		t.Skip("ffmpeg not found")
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	m := media.NewManager(srv.URL)
	m.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	mux.Handle("/", m.Handler())

	model := &mockModel{}
	modelSrv := httptest.NewServer(model.handler(t))
	defer modelSrv.Close()

	target, err := m.Open(context.Background(), media.Spec{
		Bindings: []media.Binding{
			{Track: live.Track{ID: "pattern", Kind: live.KindVideo, Direction: live.Receive,
				Granted: map[string]int{"maxFps": 15, "maxWidth": 640, "maxHeight": 360, "maxBitrate": 800_000}}, Source: "pattern"},
			{Track: live.Track{ID: "tone", Kind: live.KindAudio, Direction: live.Receive}, Source: "tone"},
			{Track: live.Track{ID: "log", Kind: live.KindText, Direction: live.Receive, Reliable: true}, Source: "log"},
		},
		Transports: []string{live.TransportWHEP}, TTL: time.Minute, Description: "bridge test", Principal: "t",
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var modelSaid []string
	var mu sync.Mutex
	stats, err := Run(ctx, Config{
		Target: target, URL: "ws" + strings.TrimPrefix(modelSrv.URL, "http"),
		Model: "models/test-live-model", Instruction: "Describe what you see.",
		FramesPerSecond: 2, FrameWidth: 768,
		OnModelText: func(s string) { mu.Lock(); modelSaid = append(modelSaid, s); mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("bridge stats: %+v", stats)

	model.mu.Lock()
	defer model.mu.Unlock()
	if model.setup["model"] != "models/test-live-model" {
		t.Errorf("setup model: %v", model.setup["model"])
	}
	gc, _ := model.setup["generationConfig"].(map[string]any)
	if mods, _ := gc["responseModalities"].([]any); len(mods) != 1 || mods[0] != "TEXT" {
		t.Errorf("responseModalities: %v", gc)
	}
	if len(model.bad) > 0 {
		t.Errorf("malformed messages: %v", model.bad)
	}
	// About 2 frames per second for the ~5 seconds after connecting.
	if len(model.frames) < 6 {
		t.Fatalf("only %d frames reached the model", len(model.frames))
	}
	var ages []time.Duration
	defer func() { t.Logf("capture to model, per frame: %v", ages) }()
	// Every frame is a real JPEG of the live picture, and fresh: its barcode
	// says when it was captured.
	for i, f := range model.frames {
		img, err := jpeg.Decode(bytes.NewReader(f))
		if err != nil {
			t.Fatalf("frame %d is not a JPEG: %v", i, err)
		}
		if w := img.Bounds().Dx(); w != 768 {
			t.Errorf("frame %d width %d", i, w)
		}
		if ms, ok := media.DecodeBarcode(img); !ok {
			t.Errorf("frame %d: no barcode", i)
		} else if age := model.arrived[i].Sub(time.UnixMilli(ms)); age < 0 || age > 2*time.Second {
			t.Errorf("frame %d reached the model %v after capture", i, age)
		} else {
			ages = append(ages, age)
		}
	}
	// 16 kHz, 16-bit mono: 32 KB per second.
	if model.audioMime != "audio/pcm;rate=16000" || model.audio < 3*32000 {
		t.Errorf("audio: %d bytes, mime %q", model.audio, model.audioMime)
	}
	if len(model.texts) < 3 || !strings.Contains(strings.Join(model.texts, "\n"), "log:") {
		t.Errorf("text records: %v", model.texts)
	}
	mu.Lock()
	if len(modelSaid) == 0 || modelSaid[0] != "I see the test pattern." {
		t.Errorf("model text not delivered: %v", modelSaid)
	}
	mu.Unlock()
	waitEnded := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitEnded) {
		if s, _ := m.Session(target.SessionID); s.State() == media.StateEnded {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("bridge did not end the live session")
}

func TestReadJPEGs(t *testing.T) {
	a := []byte{0xFF, 0xD8, 1, 2, 0xFF, 0x00, 3, 0xFF, 0xD9}
	b := []byte{0xFF, 0xD8, 9, 0xFF, 0xD9}
	var got [][]byte
	readJPEGs(io.MultiReader(bytes.NewReader(a[:4]), bytes.NewReader(append(a[4:], b...))), func(f []byte) { got = append(got, f) })
	if len(got) != 2 || !bytes.Equal(got[0], a) || !bytes.Equal(got[1], b) {
		t.Fatalf("got %x", got)
	}
}
