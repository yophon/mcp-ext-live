package media

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/pion/webrtc/v4/pkg/media/ivfreader"
	"github.com/pion/webrtc/v4/pkg/media/oggreader"
)

// Frame is one encoded video frame or audio packet.
type Frame struct {
	Data        []byte
	Duration    time.Duration
	CaptureTime time.Time
}

// VideoParams are the granted parameters for a video source.
type VideoParams struct {
	Width, Height, Fps, Bitrate int
}

// FFmpeg is the ffmpeg executable the sources run. Tests may replace it.
var FFmpeg = "ffmpeg"

// latestPattern holds the most recent test pattern frame per session, so a
// snapshot tool can return the same picture the live track shows.
var latestPattern sync.Map // session ID -> *image.RGBA

// LatestPattern returns a copy of the last test pattern frame rendered for a
// session, if any.
func LatestPattern(sessionID string) *image.RGBA {
	v, ok := latestPattern.Load(sessionID)
	if !ok {
		return nil
	}
	src := v.(*image.RGBA)
	cp := image.NewRGBA(src.Rect)
	copy(cp.Pix, src.Pix)
	return cp
}

// RunTestPattern renders test pattern frames in Go, encodes them to VP8 with
// ffmpeg, and calls emit for each encoded frame with the capture time of the
// frame it came from. It returns when ctx ends or the encoder fails.
func RunTestPattern(ctx context.Context, sessionID string, p VideoParams, emit func(Frame)) error {
	defer latestPattern.Delete(sessionID)
	args := []string{"-hide_banner", "-loglevel", "error",
		"-f", "rawvideo", "-pix_fmt", "rgba", "-s", fmt.Sprintf("%dx%d", p.Width, p.Height),
		"-r", strconv.Itoa(p.Fps), "-i", "pipe:0", "-an"}
	args = append(args, vp8Args(p)...)
	cmd := exec.CommandContext(ctx, FFmpeg, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	defer func() { _ = cmd.Wait() }()

	var mu sync.Mutex
	captures := map[uint64]time.Time{}

	go func() {
		defer stdin.Close()
		interval := time.Second / time.Duration(p.Fps)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		img := image.NewRGBA(image.Rect(0, 0, p.Width, p.Height))
		for n := uint64(0); ; n++ {
			now := time.Now()
			RenderPattern(img, n, now)
			snap := image.NewRGBA(img.Rect)
			copy(snap.Pix, img.Pix)
			latestPattern.Store(sessionID, snap)
			mu.Lock()
			captures[n] = now
			mu.Unlock()
			if _, err := stdin.Write(img.Pix); err != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	return readIVF(ctx, stdout, p.Fps, func(pts uint64) time.Time {
		mu.Lock()
		defer mu.Unlock()
		t, ok := captures[pts]
		delete(captures, pts)
		if !ok {
			return time.Now()
		}
		return t
	}, emit)
}

// RunScreen captures the screen with ffmpeg and encodes it to VP8. FFmpeg does
// not report when each frame was grabbed, so frames carry no capture time and
// no capture time header extension is sent for them.
func RunScreen(ctx context.Context, p VideoParams, emit func(Frame)) error {
	var in []string
	switch runtime.GOOS {
	case "windows":
		in = []string{"-f", "gdigrab", "-framerate", strconv.Itoa(p.Fps), "-draw_mouse", "1", "-i", "desktop"}
	case "darwin":
		in = []string{"-f", "avfoundation", "-framerate", strconv.Itoa(p.Fps), "-capture_cursor", "1", "-i", "1:none"}
	default:
		in = []string{"-f", "x11grab", "-framerate", strconv.Itoa(p.Fps), "-i", ":0.0"}
	}
	args := append([]string{"-hide_banner", "-loglevel", "error"}, in...)
	args = append(args, "-an", "-vf",
		fmt.Sprintf("scale=w=%d:h=%d:force_original_aspect_ratio=decrease,scale=trunc(iw/2)*2:trunc(ih/2)*2", p.Width, p.Height))
	args = append(args, vp8Args(p)...)
	cmd := exec.CommandContext(ctx, FFmpeg, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	defer func() { _ = cmd.Wait() }()
	return readIVF(ctx, stdout, p.Fps, func(uint64) time.Time { return time.Time{} }, emit)
}

func vp8Args(p VideoParams) []string {
	return []string{"-pix_fmt", "yuv420p", "-c:v", "libvpx", "-deadline", "realtime", "-cpu-used", "8",
		"-lag-in-frames", "0", "-auto-alt-ref", "0", "-error-resilient", "1",
		"-b:v", strconv.Itoa(p.Bitrate), "-g", strconv.Itoa(p.Fps * 2),
		"-f", "ivf", "pipe:1"}
}

func readIVF(ctx context.Context, r io.Reader, fps int, captureOf func(pts uint64) time.Time, emit func(Frame)) error {
	ivf, ivfHdr, err := ivfreader.NewWith(bufio.NewReaderSize(r, 1<<20))
	if err != nil {
		return fmt.Errorf("read ivf header: %w", err)
	}
	// ivfreader scales the stored pts by denominator/numerator; undo that to
	// get the frame's pts in the stream's time base, which is the frame number
	// for a constant frame rate input.
	den, num := uint64(ivfHdr.TimebaseDenominator), uint64(ivfHdr.TimebaseNumerator)
	if den == 0 || num == 0 {
		den, num = 1, 1
	}
	dur := time.Second / time.Duration(fps)
	for {
		frame, hdr, err := ivf.ParseNextFrame()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return ctx.Err()
			}
			return err
		}
		emit(Frame{Data: frame, Duration: dur, CaptureTime: captureOf(hdr.Timestamp * num / den)})
	}
}

// RunTone generates a 440 Hz tone with ffmpeg, encoded as 20 ms Opus packets.
func RunTone(ctx context.Context, emit func(Frame)) error {
	cmd := exec.CommandContext(ctx, FFmpeg, "-hide_banner", "-loglevel", "error", "-re",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-ac", "2",
		"-c:a", "libopus", "-b:a", "64k", "-frame_duration", "20", "-page_duration", "20000",
		"-f", "ogg", "pipe:1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	defer func() { _ = cmd.Wait() }()
	ogg, _, err := oggreader.NewWith(stdout)
	if err != nil {
		return fmt.Errorf("read ogg header: %w", err)
	}
	for {
		page, _, err := ogg.ParseNextPage()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return ctx.Err()
			}
			return err
		}
		// Skip the OpusTags header page.
		if len(page) >= 8 && string(page[:8]) == "OpusTags" {
			continue
		}
		emit(Frame{Data: page, Duration: 20 * time.Millisecond, CaptureTime: time.Now()})
	}
}

// RunLog emits synthetic build-log lines, one every 400 ms, with an error line
// now and then. It stands in for a terminal or log a real server would stream.
func RunLog(ctx context.Context, emit func(data any)) error {
	steps := []string{"resolve dependencies", "compile core", "compile media", "link", "run unit tests", "package"}
	t := time.NewTicker(400 * time.Millisecond)
	defer t.Stop()
	for i := 0; ; i++ {
		step := steps[i%len(steps)]
		level := "info"
		msg := fmt.Sprintf("[%s] ok", step)
		if i%17 == 16 {
			level = "error"
			msg = fmt.Sprintf("[%s] failed: exit status 1", step)
		}
		emit(map[string]any{"level": level, "line": msg})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}
