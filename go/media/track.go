// Package media is a WebRTC media endpoint for the io.github.yophon/live
// extension, built on pion. It holds sessions, answers WHEP and WHIP
// requests, and feeds tracks from sources.
package media

import (
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

// AbsCaptureTimeURI is the RTP header extension that carries a frame's capture
// time, so a receiver can align tracks.
const AbsCaptureTimeURI = "http://www.webrtc.org/experiments/rtp-hdrext/abs-capture-time"

// sampleTrack is a local track that packetizes encoded frames itself, so it
// can stamp each packet with the frame's capture time.
type sampleTrack struct {
	id, streamID string
	kind         webrtc.RTPCodecType
	mime         string
	newPayloader func() rtp.Payloader
	lossRate     float64
	delayed      chan delayedFrame

	mu    sync.Mutex
	binds map[string]*binding
}

type binding struct {
	w          webrtc.TrackLocalWriter
	packetizer rtp.Packetizer
	clockRate  uint32
	absID      uint8
}

func newVP8Track(id, streamID string) *sampleTrack {
	return &sampleTrack{
		id: id, streamID: streamID, kind: webrtc.RTPCodecTypeVideo, mime: webrtc.MimeTypeVP8,
		newPayloader: func() rtp.Payloader { return &codecs.VP8Payloader{EnablePictureID: true} },
		binds:        map[string]*binding{},
	}
}

func newOpusTrack(id, streamID string) *sampleTrack {
	return &sampleTrack{
		id: id, streamID: streamID, kind: webrtc.RTPCodecTypeAudio, mime: webrtc.MimeTypeOpus,
		newPayloader: func() rtp.Payloader { return &codecs.OpusPayloader{} },
		binds:        map[string]*binding{},
	}
}

func (t *sampleTrack) ID() string                { return t.id }
func (t *sampleTrack) RID() string               { return "" }
func (t *sampleTrack) StreamID() string          { return t.streamID }
func (t *sampleTrack) Kind() webrtc.RTPCodecType { return t.kind }

func (t *sampleTrack) Bind(ctx webrtc.TrackLocalContext) (webrtc.RTPCodecParameters, error) {
	for _, c := range ctx.CodecParameters() {
		if !strings.EqualFold(c.MimeType, t.mime) {
			continue
		}
		var absID uint8
		for _, ext := range ctx.HeaderExtensions() {
			if ext.URI == AbsCaptureTimeURI {
				absID = uint8(ext.ID)
			}
		}
		b := &binding{
			w:         ctx.WriteStream(),
			clockRate: c.ClockRate,
			absID:     absID,
			packetizer: rtp.NewPacketizer(1200, uint8(c.PayloadType), uint32(ctx.SSRC()),
				t.newPayloader(), rtp.NewRandomSequencer(), c.ClockRate),
		}
		t.mu.Lock()
		t.binds[ctx.ID()] = b
		t.mu.Unlock()
		return c, nil
	}
	return webrtc.RTPCodecParameters{}, webrtc.ErrUnsupportedCodec
}

func (t *sampleTrack) Unbind(ctx webrtc.TrackLocalContext) error {
	t.mu.Lock()
	delete(t.binds, ctx.ID())
	t.mu.Unlock()
	return nil
}

// HasAbsCaptureTime reports whether any binding negotiated the capture time
// extension.
func (t *sampleTrack) HasAbsCaptureTime() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range t.binds {
		if b.absID != 0 {
			return true
		}
	}
	return false
}

type delayedFrame struct {
	due         time.Time
	data        []byte
	duration    time.Duration
	captureTime time.Time
}

// WriteFrameDelayed sends a frame after a one-way delay, preserving order, to
// simulate network latency. A zero delay sends at once.
func (t *sampleTrack) WriteFrameDelayed(data []byte, duration time.Duration, captureTime time.Time, delay time.Duration) error {
	if delay <= 0 {
		return t.WriteFrame(data, duration, captureTime)
	}
	t.mu.Lock()
	if t.delayed == nil {
		t.delayed = make(chan delayedFrame, 4096)
		go func(ch chan delayedFrame) {
			for f := range ch {
				time.Sleep(time.Until(f.due))
				_ = t.WriteFrame(f.data, f.duration, f.captureTime)
			}
		}(t.delayed)
	}
	ch := t.delayed
	t.mu.Unlock()
	select {
	case ch <- delayedFrame{time.Now().Add(delay), data, duration, captureTime}:
	default:
	}
	return nil
}

// WriteFrame packetizes one encoded frame and sends it on every binding.
func (t *sampleTrack) WriteFrame(data []byte, duration time.Duration, captureTime time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var abs []byte
	for _, b := range t.binds {
		samples := uint32(duration.Seconds() * float64(b.clockRate))
		pkts := b.packetizer.Packetize(data, samples)
		if b.absID != 0 && abs == nil && !captureTime.IsZero() {
			abs, _ = rtp.NewAbsCaptureTimeExtension(captureTime).Marshal()
		}
		for _, p := range pkts {
			if dropPacket(t.lossRate) {
				continue
			}
			if abs != nil {
				if err := p.Header.SetExtension(b.absID, abs); err != nil {
					return err
				}
			}
			if _, err := b.w.WriteRTP(&p.Header, p.Payload); err != nil {
				return err
			}
		}
	}
	return nil
}
