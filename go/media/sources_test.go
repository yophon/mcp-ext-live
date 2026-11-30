package media

import (
	"context"
	"os/exec"
	"sort"
	"testing"
	"time"
)

// Each encoded frame must carry the capture time of the frame it came from,
// not the time it left the encoder. A regression once made every frame after
// the first fall back to "now".
func TestPatternCaptureTimes(t *testing.T) {
	if _, err := exec.LookPath(FFmpeg); err != nil {
		t.Skip("ffmpeg not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var delays []time.Duration
	_ = RunTestPattern(ctx, "t", VideoParams{Width: 1280, Height: 720, Fps: 30, Bitrate: 1_500_000}, func(f Frame) {
		delays = append(delays, time.Since(f.CaptureTime))
	})
	if len(delays) < 20 {
		t.Fatalf("only %d frames", len(delays))
	}
	sort.Slice(delays, func(i, j int) bool { return delays[i] < delays[j] })
	if med := delays[len(delays)/2]; med < 500*time.Microsecond {
		t.Errorf("median capture-to-encoded delay %v is implausibly small; capture times are not mapped", med)
	}
}
