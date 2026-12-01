package media

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

type recordWriter struct{ headers []rtp.Header }

func (w *recordWriter) WriteRTP(h *rtp.Header, _ []byte) (int, error) {
	w.headers = append(w.headers, *h)
	return 0, nil
}

func (w *recordWriter) Write(b []byte) (int, error) { return len(b), nil }

// LIVE-TIME-2: the capture time extension is sent only when the capture time
// is known; frames without one (such as screen frames) carry no extension.
func TestCaptureTimeExtensionOnlyWhenKnown(t *testing.T) {
	const absID = 5
	w := &recordWriter{}
	tr := newVP8Track("v", "s")
	tr.binds["b"] = &binding{w: w, clockRate: 90000, absID: absID,
		packetizer: rtp.NewPacketizer(1200, 96, 1, &codecs.VP8Payloader{}, rtp.NewRandomSequencer(), 90000)}
	frame := make([]byte, 3000)

	capture := time.Now().Add(-40 * time.Millisecond)
	if err := tr.WriteFrame(frame, time.Second/30, capture); err != nil {
		t.Fatal(err)
	}
	if len(w.headers) == 0 {
		t.Fatal("no packets")
	}
	for _, h := range w.headers {
		raw := h.GetExtension(absID)
		var ext rtp.AbsCaptureTimeExtension
		if raw == nil || ext.Unmarshal(raw) != nil {
			t.Fatal("known capture time not sent")
		}
		if d := ext.CaptureTime().Sub(capture); d > time.Millisecond || d < -time.Millisecond {
			t.Errorf("capture time off by %v", d)
		}
	}

	w.headers = nil
	if err := tr.WriteFrame(frame, time.Second/30, time.Time{}); err != nil {
		t.Fatal(err)
	}
	for _, h := range w.headers {
		if h.GetExtension(absID) != nil {
			t.Fatal("extension sent for a frame without a capture time")
		}
	}
}
