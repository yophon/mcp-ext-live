package media

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/yophon/mcp-ext-live/go/live"
)

//go:embed device.html
var deviceHTML []byte

// Handler serves the media endpoint, the device console, and, if
// InternalSecret is set, the internal API used by RemoteBackend.
func (m *Manager) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /live/{id}/{token}/whep", func(w http.ResponseWriter, r *http.Request) {
		m.connect(w, r, live.TransportWHEP)
	})
	mux.HandleFunc("POST /live/{id}/{token}/whip", func(w http.ResponseWriter, r *http.Request) {
		m.connect(w, r, live.TransportWHIP)
	})
	mux.HandleFunc("DELETE /live/{id}/{token}/conn", func(w http.ResponseWriter, r *http.Request) {
		s, code := m.lookup(r.PathValue("id"), r.PathValue("token"))
		if s == nil {
			http.Error(w, "no such session", code)
			return
		}
		m.end(s, "deleted-by-client")
		w.WriteHeader(http.StatusOK)
	})

	// Device console: what a person sees on the device.
	mux.HandleFunc("GET /device", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(deviceHTML)
	})
	mux.HandleFunc("GET /device/api/state", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		pending := make([]*pendingConsent, 0, len(m.pending))
		for _, p := range m.pending {
			pending = append(pending, p)
		}
		m.mu.Unlock()
		writeJSON(w, map[string]any{"consent": m.Consent, "pending": pending, "sessions": m.Statuses()})
	})
	mux.HandleFunc("POST /device/api/consent/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Approve bool `json:"approve"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !m.Decide(r.PathValue("id"), body.Approve) {
			http.Error(w, "no such request", http.StatusNotFound)
		}
	})
	mux.HandleFunc("POST /device/api/sessions/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		if err := m.End(r.Context(), r.PathValue("id"), "stopped-on-device"); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
		}
	})

	if m.InternalSecret != "" {
		mux.HandleFunc("POST /internal/sessions", m.internal(func(w http.ResponseWriter, r *http.Request) {
			var spec Spec
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			t, err := m.Open(r.Context(), spec)
			switch {
			case errors.Is(err, ErrDenied):
				http.Error(w, err.Error(), http.StatusForbidden)
			case errors.Is(err, ErrTooMany):
				http.Error(w, err.Error(), http.StatusTooManyRequests)
			case err != nil:
				http.Error(w, err.Error(), http.StatusInternalServerError)
			default:
				writeJSON(w, t)
			}
		}))
		mux.HandleFunc("DELETE /internal/sessions/{id}", m.internal(func(w http.ResponseWriter, r *http.Request) {
			if err := m.End(r.Context(), r.PathValue("id"), r.URL.Query().Get("reason")); err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
			}
		}))
	}
	return cors(mux)
}

func (m *Manager) internal(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Internal-Secret") != m.InternalSecret {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

// cors lets browser clients on other origins use the media endpoint. WHEP and
// WHIP need the Location header exposed.
func cors(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Expose-Headers", "Location")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// RemoteBackend opens and ends sessions on a media endpoint in another
// process, through its internal API.
type RemoteBackend struct {
	BaseURL string
	Secret  string
	Client  *http.Client
}

func (b *RemoteBackend) client() *http.Client {
	if b.Client != nil {
		return b.Client
	}
	return &http.Client{Timeout: 2 * time.Minute}
}

// Open implements Backend.
func (b *RemoteBackend) Open(ctx context.Context, spec Spec) (live.Target, error) {
	body, _ := json.Marshal(spec)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, b.BaseURL+"/internal/sessions", bytes.NewReader(body))
	req.Header.Set("X-Internal-Secret", b.Secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client().Do(req)
	if err != nil {
		return live.Target{}, err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		var t live.Target
		return t, json.Unmarshal(msg, &t)
	case http.StatusForbidden:
		return live.Target{}, fmt.Errorf("%w: %s", ErrDenied, bytes.TrimSpace(msg))
	case http.StatusTooManyRequests:
		return live.Target{}, ErrTooMany
	default:
		return live.Target{}, fmt.Errorf("media endpoint: %s: %s", resp.Status, bytes.TrimSpace(msg))
	}
}

// End implements Backend.
func (b *RemoteBackend) End(ctx context.Context, id, reason string) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodDelete,
		fmt.Sprintf("%s/internal/sessions/%s?reason=%s", b.BaseURL, id, reason), nil)
	req.Header.Set("X-Internal-Secret", b.Secret)
	resp, err := b.client().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNoSession
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("media endpoint: %s", resp.Status)
	}
	return nil
}
