package media

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	mrand "math/rand/v2"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
	"github.com/yophon/mcp-ext-live/go/live"
)

// Binding ties a granted track to the source that feeds it.
type Binding struct {
	Track  live.Track `json:"track"`
	Source string     `json:"source"`
}

// Spec describes a session to open.
type Spec struct {
	Bindings    []Binding     `json:"bindings"`
	Transports  []string      `json:"transports"`
	TTL         time.Duration `json:"ttl"`
	Description string        `json:"description"`
	Principal   string        `json:"principal"`
}

// Backend opens and ends sessions. The Manager implements it in-process;
// RemoteBackend implements it over HTTP, so that MCP servers and the media
// endpoint can run as separate processes.
type Backend interface {
	Open(ctx context.Context, spec Spec) (live.Target, error)
	End(ctx context.Context, sessionID, reason string) error
}

var (
	ErrDenied     = errors.New("the user declined the session on the device")
	ErrTooMany    = errors.New("too many open sessions")
	ErrNoSession  = errors.New("no such session")
	ErrSessionEnd = errors.New("session has ended")
)

// ConsentMode decides how sessions are approved on the device.
type ConsentMode string

const (
	// ConsentAuto approves every session. The device console still shows it.
	ConsentAuto ConsentMode = "auto"
	// ConsentDevice waits for a person to approve each session in the device
	// console.
	ConsentDevice ConsentMode = "device"
)

// State is a session's lifecycle state.
type State string

const (
	StateReady     State = "ready"
	StateConnected State = "connected"
	StateEnded     State = "ended"
)

// Session is one live session.
type Session struct {
	ID        string
	token     string
	Spec      Spec
	CreatedAt time.Time
	ExpiresAt time.Time

	mu        sync.Mutex
	state     State
	endReason string
	endedAt   time.Time
	pc        *webrtc.PeerConnection
	ctx       context.Context
	cancel    context.CancelFunc
	started   bool
	text      map[string]chan live.Record
	timer     *time.Timer
	stats     map[string]*trackStats
}

type trackStats struct {
	Frames  atomic.Int64 `json:"-"`
	Records atomic.Int64 `json:"-"`
	Dropped atomic.Int64 `json:"-"`
}

// Status is a snapshot of a session for the device console and tests.
type Status struct {
	ID          string           `json:"id"`
	Description string           `json:"description"`
	State       State            `json:"state"`
	EndReason   string           `json:"endReason,omitempty"`
	CreatedAt   time.Time        `json:"createdAt"`
	ExpiresAt   time.Time        `json:"expiresAt"`
	EndedAt     *time.Time       `json:"endedAt,omitempty"`
	Tracks      []live.Track     `json:"tracks"`
	Counters    map[string]int64 `json:"counters"`
}

func (s *Session) status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{ID: s.ID, Description: s.Spec.Description, State: s.state, EndReason: s.endReason,
		CreatedAt: s.CreatedAt, ExpiresAt: s.ExpiresAt, Counters: map[string]int64{}}
	if !s.endedAt.IsZero() {
		t := s.endedAt
		st.EndedAt = &t
	}
	for _, b := range s.Spec.Bindings {
		st.Tracks = append(st.Tracks, b.Track)
		if ts := s.stats[b.Track.ID]; ts != nil {
			st.Counters[b.Track.ID+".frames"] = ts.Frames.Load()
			st.Counters[b.Track.ID+".records"] = ts.Records.Load()
			st.Counters[b.Track.ID+".dropped"] = ts.Dropped.Load()
		}
	}
	return st
}

type pendingConsent struct {
	ID          string    `json:"id"`
	Description string    `json:"description"`
	Tracks      []string  `json:"tracks"`
	CreatedAt   time.Time `json:"createdAt"`
	decide      chan bool
}

// Manager holds sessions and serves the media endpoint.
type Manager struct {
	// BaseURL is the origin and path prefix clients use to reach this
	// endpoint, such as "http://127.0.0.1:8090".
	BaseURL        string
	Consent        ConsentMode
	ConsentTimeout time.Duration
	// MaxSessions limits sessions that have not ended, per principal.
	MaxSessions int
	ICEServers  []webrtc.ICEServer
	// LossRate drops this fraction of outgoing media packets, to observe
	// behavior under loss. Zero in normal use.
	LossRate float64
	// ConnectDeadline ends a session that nobody connects to within this time.
	ConnectDeadline time.Duration
	// OneWayDelay holds outgoing media back by this long, to simulate a
	// network path. Zero in normal use.
	OneWayDelay time.Duration
	Logger      *slog.Logger
	// InternalSecret, if set, enables the /internal API for RemoteBackend.
	InternalSecret string

	mu       sync.Mutex
	sessions map[string]*Session
	pending  map[string]*pendingConsent
}

// NewManager returns a Manager with defaults.
func NewManager(baseURL string) *Manager {
	return &Manager{
		BaseURL: baseURL, Consent: ConsentAuto, ConsentTimeout: 60 * time.Second, MaxSessions: 4,
		ConnectDeadline: 30 * time.Second,
		Logger:          slog.Default(), sessions: map[string]*Session{}, pending: map[string]*pendingConsent{},
	}
}

func randomID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Open asks for consent, then creates a session that waits for a connection.
func (m *Manager) Open(ctx context.Context, spec Spec) (live.Target, error) {
	if spec.TTL <= 0 {
		spec.TTL = 10 * time.Minute
	}
	m.mu.Lock()
	open := 0
	for _, s := range m.sessions {
		if s.Spec.Principal == spec.Principal && s.State() != StateEnded {
			open++
		}
	}
	m.mu.Unlock()
	if m.MaxSessions > 0 && open >= m.MaxSessions {
		return live.Target{}, ErrTooMany
	}
	if err := m.askConsent(ctx, spec); err != nil {
		return live.Target{}, err
	}
	now := time.Now()
	sctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		ID: randomID(8), token: randomID(16), Spec: spec, CreatedAt: now, ExpiresAt: now.Add(spec.TTL),
		state: StateReady, ctx: sctx, cancel: cancel, text: map[string]chan live.Record{},
		stats: map[string]*trackStats{},
	}
	for _, b := range spec.Bindings {
		s.stats[b.Track.ID] = &trackStats{}
		if b.Track.Kind == live.KindText || b.Track.Kind == live.KindData {
			s.text[b.Track.ID] = make(chan live.Record, 1024)
		}
	}
	s.timer = time.AfterFunc(spec.TTL, func() { m.end(s, "expired") })
	if m.ConnectDeadline > 0 && m.ConnectDeadline < spec.TTL {
		time.AfterFunc(m.ConnectDeadline, func() {
			if s.State() == StateReady {
				m.end(s, "never-connected")
			}
		})
	}
	m.mu.Lock()
	m.sessions[s.ID] = s
	m.mu.Unlock()
	m.Logger.Info("session opened", "id", s.ID, "ttl", spec.TTL, "description", spec.Description)
	return m.Target(s), nil
}

func (m *Manager) askConsent(ctx context.Context, spec Spec) error {
	if m.Consent != ConsentDevice {
		return nil
	}
	p := &pendingConsent{ID: randomID(6), Description: spec.Description, CreatedAt: time.Now(), decide: make(chan bool, 1)}
	for _, b := range spec.Bindings {
		p.Tracks = append(p.Tracks, fmt.Sprintf("%s (%s, %s)", b.Track.ID, b.Track.Kind, b.Track.Direction))
	}
	m.mu.Lock()
	m.pending[p.ID] = p
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.pending, p.ID)
		m.mu.Unlock()
	}()
	select {
	case ok := <-p.decide:
		if !ok {
			return ErrDenied
		}
		return nil
	case <-time.After(m.ConsentTimeout):
		return fmt.Errorf("%w (no answer within %s)", ErrDenied, m.ConsentTimeout)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Decide answers a pending consent request.
func (m *Manager) Decide(id string, approve bool) bool {
	m.mu.Lock()
	p, ok := m.pending[id]
	m.mu.Unlock()
	if ok {
		p.decide <- approve
	}
	return ok
}

// Target builds the live target for a session.
func (m *Manager) Target(s *Session) live.Target {
	t := live.Target{SessionID: s.ID, ExpiresAt: s.ExpiresAt.UTC().Format(time.RFC3339)}
	for _, b := range s.Spec.Bindings {
		t.Tracks = append(t.Tracks, b.Track)
	}
	var ice []live.ICEServer
	for _, is := range m.ICEServers {
		cred, _ := is.Credential.(string)
		ice = append(ice, live.ICEServer{URLs: is.URLs, Username: is.Username, Credential: cred})
	}
	for _, tr := range s.Spec.Transports {
		t.Transports = append(t.Transports, live.TransportOffer{
			Type: tr, URL: fmt.Sprintf("%s/live/%s/%s/%s", m.BaseURL, s.ID, s.token, tr),
			Credentials: "omit", ICEServers: ice,
		})
	}
	return t
}

// End ends a session. It implements Backend.
func (m *Manager) End(_ context.Context, id, reason string) error {
	m.mu.Lock()
	s, ok := m.sessions[id]
	m.mu.Unlock()
	if !ok {
		return ErrNoSession
	}
	m.end(s, reason)
	return nil
}

func (m *Manager) end(s *Session, reason string) {
	s.mu.Lock()
	if s.state == StateEnded {
		s.mu.Unlock()
		return
	}
	s.state = StateEnded
	s.endReason = reason
	s.endedAt = time.Now()
	pc := s.pc
	s.mu.Unlock()
	s.timer.Stop()
	s.cancel()
	if pc != nil {
		_ = pc.Close()
	}
	m.Logger.Info("session ended", "id", s.ID, "reason", reason)
}

// State returns the session's state.
func (s *Session) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Statuses lists sessions, newest first.
func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	out := make([]Status, 0, len(list))
	for _, s := range list {
		out = append(out, s.status())
	}
	slices.SortFunc(out, func(a, b Status) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out
}

// Session returns a session by ID.
func (m *Manager) Session(id string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

func (m *Manager) lookup(id, token string) (*Session, int) {
	m.mu.Lock()
	s, ok := m.sessions[id]
	m.mu.Unlock()
	if !ok || subtle.ConstantTimeCompare([]byte(s.token), []byte(token)) != 1 {
		return nil, http.StatusNotFound
	}
	return s, 0
}

// connect answers a WHEP or WHIP offer for a session.
func (m *Manager) connect(w http.ResponseWriter, r *http.Request, transport string) {
	s, code := m.lookup(r.PathValue("id"), r.PathValue("token"))
	if s == nil {
		http.Error(w, "no such session", code)
		return
	}
	if !slices.Contains(s.Spec.Transports, transport) {
		http.Error(w, "transport not offered for this session", http.StatusBadRequest)
		return
	}
	offer, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read offer", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	switch s.state {
	case StateEnded:
		s.mu.Unlock()
		http.Error(w, "session has ended", http.StatusGone)
		return
	case StateConnected:
		s.mu.Unlock()
		http.Error(w, "session already has a connection", http.StatusConflict)
		return
	}
	s.state = StateConnected
	s.mu.Unlock()

	answer, err := m.answer(s, string(offer))
	if err != nil {
		// A bad offer does not end the session; the client may try again.
		m.Logger.Warn("answer failed", "id", s.ID, "err", err)
		s.mu.Lock()
		pc := s.pc
		s.pc = nil
		if s.state == StateConnected {
			s.state = StateReady
		}
		s.mu.Unlock()
		if pc != nil {
			_ = pc.Close()
		}
		http.Error(w, "negotiation failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/sdp")
	w.Header().Set("Location", fmt.Sprintf("/live/%s/%s/conn", s.ID, s.token))
	w.WriteHeader(http.StatusCreated)
	_, _ = io.WriteString(w, answer)
}

func (m *Manager) newAPI() (*webrtc.API, error) {
	me := &webrtc.MediaEngine{}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000,
			RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}}},
		PayloadType: 96,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2,
			SDPFmtpLine: "minptime=10;useinbandfec=1"},
		PayloadType: 111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		if err := me.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: AbsCaptureTimeURI}, kind); err != nil {
			return nil, err
		}
	}
	if err := me.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: sdp.AudioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(me, ir); err != nil {
		return nil, err
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	return webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)), nil
}

func (m *Manager) answer(s *Session, offer string) (string, error) {
	api, err := m.newAPI()
	if err != nil {
		return "", err
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: m.ICEServers})
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.pc = pc
	s.mu.Unlock()

	media := map[string]*sampleTrack{}
	for _, b := range s.Spec.Bindings {
		t := b.Track
		if t.Kind != live.KindVideo && t.Kind != live.KindAudio {
			continue
		}
		if t.Direction == live.Send {
			kind := webrtc.RTPCodecTypeAudio
			if t.Kind == live.KindVideo {
				kind = webrtc.RTPCodecTypeVideo
			}
			if _, err := pc.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
				return "", err
			}
			continue
		}
		var tr *sampleTrack
		if t.Kind == live.KindVideo {
			tr = newVP8Track(t.ID, "live-"+s.ID)
		} else {
			tr = newOpusTrack(t.ID, "live-"+s.ID)
		}
		sender, err := pc.AddTrack(tr)
		if err != nil {
			return "", err
		}
		go func() {
			buf := make([]byte, 1500)
			for {
				if _, _, err := sender.Read(buf); err != nil {
					return
				}
			}
		}()
		media[t.ID] = tr
	}

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		b, ok := s.binding(dc.Label())
		if !ok || (b.Track.Kind != live.KindText && b.Track.Kind != live.KindData) {
			m.Logger.Warn("unexpected data channel", "id", s.ID, "label", dc.Label())
			_ = dc.Close()
			return
		}
		if b.Track.Direction == live.Send {
			dc.OnMessage(func(msg webrtc.DataChannelMessage) { s.stats[b.Track.ID].Records.Add(1) })
			return
		}
		dc.OnOpen(func() { go s.pumpRecords(dc, b.Track.ID) })
	})

	pc.OnTrack(func(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
		for _, b := range s.Spec.Bindings {
			if b.Track.Direction == live.Send && string(b.Track.Kind) == remote.Kind().String() && b.Source == "mic-in" {
				go s.meterAudio(remote, recv)
				return
			}
		}
	})

	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		m.Logger.Info("peer connection", "id", s.ID, "state", st.String())
		switch st {
		case webrtc.PeerConnectionStateConnected:
			m.startSources(s, media)
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			s.mu.Lock()
			current := s.pc == pc
			s.mu.Unlock()
			if current {
				m.end(s, "transport-closed")
			}
		}
	})

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return "", err
	}
	ans, err := pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(ans); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
	}
	return pc.LocalDescription().SDP, nil
}

func (s *Session) binding(trackID string) (Binding, bool) {
	for _, b := range s.Spec.Bindings {
		if b.Track.ID == trackID {
			return b, true
		}
	}
	return Binding{}, false
}

// emit queues a record on a receive text or data track. The capture time is
// taken now; the sequence number is assigned when the record is sent.
func (s *Session) emit(trackID string, data any) {
	ch, ok := s.text[trackID]
	if !ok {
		return
	}
	select {
	case ch <- live.Record{TS: time.Now().UnixMilli(), Data: data}:
	default:
		s.stats[trackID].Dropped.Add(1)
	}
}

func (s *Session) pumpRecords(dc *webrtc.DataChannel, trackID string) {
	ch := s.text[trackID]
	var seq uint64
	for {
		select {
		case <-s.ctx.Done():
			return
		case rec := <-ch:
			rec.Seq = seq
			seq++
			b, _ := json.Marshal(rec)
			if err := dc.SendText(string(b)); err != nil {
				return
			}
			s.stats[trackID].Records.Add(1)
		}
	}
}

func (m *Manager) startSources(s *Session, media map[string]*sampleTrack) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()
	for _, b := range s.Spec.Bindings {
		b := b
		stats := s.stats[b.Track.ID]
		write := func(f Frame) {
			tr := media[b.Track.ID]
			if tr == nil {
				return
			}
			tr.lossRate = m.LossRate
			if err := tr.WriteFrameDelayed(f.Data, f.Duration, f.CaptureTime, m.OneWayDelay); err == nil {
				stats.Frames.Add(1)
			}
		}
		var run func() error
		g := b.Track.Granted
		vp := VideoParams{Width: g["maxWidth"], Height: g["maxHeight"], Fps: g["maxFps"], Bitrate: g["maxBitrate"]}
		switch b.Source {
		case "pattern":
			run = func() error { return RunTestPattern(s.ctx, s.ID, vp, write) }
		case "screen":
			run = func() error { return RunScreen(s.ctx, vp, write) }
		case "tone":
			run = func() error { return RunTone(s.ctx, write) }
		case "log":
			run = func() error { return RunLog(s.ctx, func(d any) { s.emit(b.Track.ID, d) }) }
		default:
			continue
		}
		go func() {
			if err := run(); err != nil && s.ctx.Err() == nil {
				m.Logger.Warn("source failed", "id", s.ID, "track", b.Track.ID, "err", err)
				m.end(s, "source-failed")
			}
		}()
	}
}

// meterAudio reads a send audio track and reports its level on the "levels"
// text track every 100 ms. It reads the RFC 6464 audio level header extension
// when the sender includes it, so it never decodes audio.
func (s *Session) meterAudio(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
	var levelID uint8
	for _, ext := range recv.GetParameters().HeaderExtensions {
		if ext.URI == sdp.AudioLevelURI {
			levelID = uint8(ext.ID)
		}
	}
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := recv.Read(buf); err != nil {
				return
			}
		}
	}()
	stats := s.stats
	var packets, bytes int
	loudest := 127 // -dBov; 127 is silence
	voice := false
	last := time.Now()
	for {
		pkt, _, err := remote.ReadRTP()
		if err != nil {
			return
		}
		packets++
		bytes += len(pkt.Payload)
		for _, b := range s.Spec.Bindings {
			if b.Source == "mic-in" {
				stats[b.Track.ID].Frames.Add(1)
			}
		}
		if levelID != 0 {
			if raw := pkt.GetExtension(levelID); raw != nil {
				var al rtp.AudioLevelExtension
				if al.Unmarshal(raw) == nil {
					if int(al.Level) < loudest {
						loudest = int(al.Level)
					}
					voice = voice || al.Voice
				}
			}
		}
		if time.Since(last) >= 100*time.Millisecond {
			data := map[string]any{"packets": packets, "bytes": bytes}
			if levelID != 0 {
				data["levelDbov"] = -loudest
				data["voice"] = voice
			}
			s.emit("levels", data)
			packets, bytes, loudest, voice, last = 0, 0, 127, false, time.Now()
		}
	}
}

// dropPacket reports whether to drop a packet under the configured loss rate.
func dropPacket(rate float64) bool {
	return rate > 0 && mrand.Float64() < rate
}
