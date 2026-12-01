// Package client is a Go client for live sessions of the io.github.yophon/live
// extension. It connects to a live target over WHEP or WHIP with pion, counts
// what arrives, and measures capture-to-arrival latency from the capture time
// header extension. Tests, benchmarks and the live-watch command use it.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/yophon/mcp-ext-live/go/live"
)

const absCaptureTimeURI = "http://www.webrtc.org/experiments/rtp-hdrext/abs-capture-time"

// TrackStats is what a client observed on one track.
type TrackStats struct {
	Packets int64
	Frames  int64
	Bytes   int64
	Records int64
	SeqGaps int64
	// SenderReports counts RTCP sender reports received for this track.
	SenderReports int64
	FirstAt       time.Time
	LastAt        time.Time
	latencies     []time.Duration
	LastData      json.RawMessage
}

// LatencyPercentile returns the p-th percentile (0..100) of capture-to-arrival
// latency, from the capture time header extension, or 0 if none was seen.
func (s *TrackStats) LatencyPercentile(p float64) time.Duration {
	if len(s.latencies) == 0 {
		return 0
	}
	l := append([]time.Duration(nil), s.latencies...)
	sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
	idx := int(p / 100 * float64(len(l)-1))
	return l[idx]
}

// LatencySamples returns how many latency samples were taken.
func (s *TrackStats) LatencySamples() int { return len(s.latencies) }

// Session is a connected live session.
type Session struct {
	pc       *webrtc.PeerConnection
	location string
	http     *http.Client

	mu    sync.Mutex
	stats map[string]*TrackStats
	state webrtc.PeerConnectionState
	// Connected is closed when the peer connection connects.
	Connected chan struct{}
	// Closed is closed when the peer connection fails or closes.
	Closed chan struct{}
	once   sync.Once
	once2  sync.Once

	closedChannels []string
}

// ClosedChannels lists extra data channels the server closed.
func (s *Session) ClosedChannels() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.closedChannels...)
}

// Options configure Connect.
type Options struct {
	HTTPClient *http.Client
	// SendAudio, if set, is called to feed send audio tracks with Opus frames.
	SendAudio func(ctx context.Context, write func(data []byte, d time.Duration) error) error
	// ExtraDataChannels are opened in addition to the ones for the target's
	// tracks, to test how a server treats channels it does not expect.
	ExtraDataChannels []string
	// OnRTP, if set, receives every RTP packet of every receive media track.
	OnRTP func(trackID string, kind webrtc.RTPCodecType, pkt *rtp.Packet)
	// OnRecord, if set, receives every record of every receive text or data track.
	OnRecord func(trackID string, ts int64, data json.RawMessage)
	// ICEServers, if set, replaces the offer's iceServers with servers the
	// host chose (Network Reach).
	ICEServers []webrtc.ICEServer
	// RelayOnly uses relayed candidates only.
	RelayOnly bool
}

// Connect connects to the first transport offer of a target whose type this
// client supports.
func Connect(ctx context.Context, t live.Target, opts Options) (*Session, error) {
	var offer *live.TransportOffer
	for i := range t.Transports {
		if tt := t.Transports[i].Type; tt == live.TransportWHEP || tt == live.TransportWHIP {
			offer = &t.Transports[i]
			break
		}
	}
	if offer == nil {
		return nil, errors.New("no supported transport offer")
	}
	if offer.URL == "" {
		return nil, errors.New("path targets are not supported by this client")
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}

	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		return nil, err
	}
	for _, k := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		if err := me.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: absCaptureTimeURI}, k); err != nil {
			return nil, err
		}
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(me, ir); err != nil {
		return nil, err
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
	var ice []webrtc.ICEServer
	for _, s := range offer.ICEServers {
		ice = append(ice, webrtc.ICEServer{URLs: s.URLs, Username: s.Username, Credential: s.Credential})
	}
	if opts.ICEServers != nil {
		ice = opts.ICEServers
	}
	cfg := webrtc.Configuration{ICEServers: ice}
	if opts.RelayOnly {
		cfg.ICETransportPolicy = webrtc.ICETransportPolicyRelay
	}
	pc, err := api.NewPeerConnection(cfg)
	if err != nil {
		return nil, err
	}
	s := &Session{pc: pc, http: hc, stats: map[string]*TrackStats{}, Connected: make(chan struct{}), Closed: make(chan struct{})}
	for _, tr := range t.Tracks {
		s.stats[tr.ID] = &TrackStats{}
	}

	var sendTracks []*webrtc.TrackLocalStaticSample
	for _, tr := range t.Tracks {
		switch tr.Kind {
		case live.KindVideo, live.KindAudio:
			kind := webrtc.RTPCodecTypeVideo
			if tr.Kind == live.KindAudio {
				kind = webrtc.RTPCodecTypeAudio
			}
			if tr.Direction == live.Receive {
				if _, err := pc.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
					return nil, err
				}
			} else if tr.Kind == live.KindAudio {
				lt, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus}, tr.ID, "client")
				if err != nil {
					return nil, err
				}
				if _, err := pc.AddTrack(lt); err != nil {
					return nil, err
				}
				sendTracks = append(sendTracks, lt)
			}
		case live.KindText, live.KindData:
			ordered := tr.Reliable
			init := &webrtc.DataChannelInit{Ordered: &ordered}
			if !tr.Reliable {
				zero := uint16(0)
				init.MaxRetransmits = &zero
			}
			dc, err := pc.CreateDataChannel(tr.ID, init)
			if err != nil {
				return nil, err
			}
			id := tr.ID
			var expect uint64
			dc.OnMessage(func(msg webrtc.DataChannelMessage) {
				var rec struct {
					TS   int64           `json:"ts"`
					Seq  uint64          `json:"seq"`
					Data json.RawMessage `json:"data"`
				}
				if json.Unmarshal(msg.Data, &rec) != nil {
					return
				}
				s.mu.Lock()
				st := s.stats[id]
				st.Records++
				if rec.Seq != expect {
					st.SeqGaps++
				}
				expect = rec.Seq + 1
				now := time.Now()
				if st.FirstAt.IsZero() {
					st.FirstAt = now
				}
				st.LastAt = now
				st.latencies = append(st.latencies, now.Sub(time.UnixMilli(rec.TS)))
				st.LastData = rec.Data
				s.mu.Unlock()
				if opts.OnRecord != nil {
					opts.OnRecord(id, rec.TS, rec.Data)
				}
			})
		}
	}

	for _, label := range opts.ExtraDataChannels {
		dc, err := pc.CreateDataChannel(label, nil)
		if err != nil {
			return nil, err
		}
		l := label
		dc.OnClose(func() {
			s.mu.Lock()
			s.closedChannels = append(s.closedChannels, l)
			s.mu.Unlock()
		})
	}

	pc.OnTrack(func(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
		id := remote.ID()
		go func() {
			for {
				pkts, _, err := recv.ReadRTCP()
				if err != nil {
					return
				}
				for _, p := range pkts {
					if _, ok := p.(*rtcp.SenderReport); ok {
						s.mu.Lock()
						if st := s.stats[id]; st != nil {
							st.SenderReports++
						}
						s.mu.Unlock()
					}
				}
			}
		}()
		var absID uint8
		for _, ext := range recv.GetParameters().HeaderExtensions {
			if ext.URI == absCaptureTimeURI {
				absID = uint8(ext.ID)
			}
		}
		go func() {
			for {
				pkt, _, err := remote.ReadRTP()
				if err != nil {
					return
				}
				now := time.Now()
				if opts.OnRTP != nil {
					opts.OnRTP(id, remote.Kind(), pkt)
				}
				s.mu.Lock()
				st := s.stats[id]
				if st == nil {
					st = &TrackStats{}
					s.stats[id] = st
				}
				st.Packets++
				st.Bytes += int64(len(pkt.Payload))
				if pkt.Marker || remote.Kind() == webrtc.RTPCodecTypeAudio {
					st.Frames++
				}
				if st.FirstAt.IsZero() {
					st.FirstAt = now
				}
				st.LastAt = now
				if absID != 0 && pkt.Marker {
					if raw := pkt.GetExtension(absID); raw != nil {
						var ext rtp.AbsCaptureTimeExtension
						if ext.Unmarshal(raw) == nil {
							st.latencies = append(st.latencies, now.Sub(ext.CaptureTime()))
						}
					}
				}
				s.mu.Unlock()
			}
		}()
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		s.mu.Lock()
		s.state = st
		s.mu.Unlock()
		switch st {
		case webrtc.PeerConnectionStateConnected:
			s.once.Do(func() { close(s.Connected) })
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateDisconnected:
			s.once2.Do(func() { close(s.Closed) })
		}
	})

	sdpOffer, err := pc.CreateOffer(nil)
	if err != nil {
		return nil, err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(sdpOffer); err != nil {
		return nil, err
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, offer.URL, bytes.NewReader([]byte(pc.LocalDescription().SDP)))
	req.Header.Set("Content-Type", "application/sdp")
	for k, v := range offer.Headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		_ = pc.Close()
		return nil, &HTTPError{Status: resp.StatusCode, Body: string(body)}
	}
	loc := resp.Header.Get("Location")
	base, _ := url.Parse(offer.URL)
	ref, err := url.Parse(loc)
	if err != nil || base == nil {
		_ = pc.Close()
		return nil, fmt.Errorf("bad session URL %q", loc)
	}
	abs := base.ResolveReference(ref)
	if abs.Scheme != base.Scheme || abs.Host != base.Host {
		_ = pc.Close()
		return nil, fmt.Errorf("session URL %s is not on the offer's origin", abs.Host)
	}
	loc = abs.String()
	s.location = loc
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(body)}); err != nil {
		_ = pc.Close()
		return nil, err
	}
	if opts.SendAudio != nil {
		for _, lt := range sendTracks {
			lt := lt
			go func() {
				<-s.Connected
				_ = opts.SendAudio(ctx, func(data []byte, d time.Duration) error {
					return lt.WriteSample(media.Sample{Data: data, Duration: d})
				})
			}()
		}
	}
	return s, nil
}

// HTTPError is a non-201 answer to an offer.
type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("offer rejected: %d %s", e.Status, e.Body) }

// Location is the session URL from the WHEP or WHIP answer.
func (s *Session) Location() string { return s.location }

// Stats returns a copy of the stats for a track.
func (s *Session) Stats(trackID string) TrackStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.stats[trackID]; st != nil {
		cp := *st
		cp.latencies = append([]time.Duration(nil), st.latencies...)
		return cp
	}
	return TrackStats{}
}

// State returns the peer connection state.
func (s *Session) State() webrtc.PeerConnectionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Delete ends the session with an HTTP DELETE on its session URL, then closes
// the peer connection.
func (s *Session) Delete(ctx context.Context) error {
	defer s.pc.Close()
	req, _ := http.NewRequestWithContext(ctx, http.MethodDelete, s.location, nil)
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("DELETE: %s", resp.Status)
	}
	return nil
}

// SelectedCandidateTypes returns the local and remote candidate types of the
// nominated, succeeded candidate pair, such as "relay" and "host".
func (s *Session) SelectedCandidateTypes() (local, remote string) {
	stats := s.pc.GetStats()
	for _, st := range stats {
		pair, ok := st.(webrtc.ICECandidatePairStats)
		if !ok || !pair.Nominated || pair.State != webrtc.StatsICECandidatePairStateSucceeded {
			continue
		}
		if l, ok := stats[pair.LocalCandidateID].(webrtc.ICECandidateStats); ok {
			local = l.CandidateType.String()
		}
		if r, ok := stats[pair.RemoteCandidateID].(webrtc.ICECandidateStats); ok {
			remote = r.CandidateType.String()
		}
	}
	return local, remote
}

// Close closes the peer connection without telling the server.
func (s *Session) Close() error { return s.pc.Close() }
