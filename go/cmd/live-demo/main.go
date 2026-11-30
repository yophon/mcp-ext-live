// Command live-demo is a reference server for the io.github.yophon/live
// extension. It serves MCP tools that open live sessions, a WebRTC media
// endpoint, and a device console where a person approves and stops sessions.
//
// By default everything runs in one process. With -mode=mcp and -mode=media
// the MCP server and the media endpoint run as separate processes, to show
// that a session does not depend on the MCP connection that opened it.
package main

import (
	"flag"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yophon/mcp-ext-live/go/demo"
	"github.com/yophon/mcp-ext-live/go/media"
)

func main() {
	var (
		addr        = flag.String("addr", "127.0.0.1:8090", "listen address")
		mode        = flag.String("mode", "all", "all, mcp, or media")
		publicURL   = flag.String("public-url", "", "base URL clients use for the media endpoint (default http://<addr>)")
		mediaURL    = flag.String("media-url", "", "media endpoint base URL, for -mode=mcp")
		secret      = flag.String("internal-secret", "", "shared secret between -mode=mcp and -mode=media")
		consent     = flag.String("consent", "auto", "auto, or device to approve each session in the device console")
		ttl         = flag.Duration("ttl", 10*time.Minute, "default session lifetime")
		maxSessions = flag.Int("max-sessions", 4, "open sessions allowed at once")
		loss        = flag.Float64("loss", 0, "fraction of outgoing media packets to drop, to observe loss")
		rtt         = flag.Duration("simulate-rtt", 0, "simulate a network round trip: delay MCP responses by it and outgoing media by half of it")
		web         = flag.String("web", "", "directory of the built demo host to serve at /app/")
		quiet       = flag.Bool("quiet", false, "log warnings only")
	)
	flag.Parse()
	level := slog.LevelInfo
	if *quiet {
		level = slog.LevelWarn
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	if *publicURL == "" {
		*publicURL = "http://" + *addr
	}

	mux := http.NewServeMux()
	var backend media.Backend
	if *mode == "all" || *mode == "media" {
		m := media.NewManager(*publicURL)
		m.Consent = media.ConsentMode(*consent)
		m.MaxSessions = *maxSessions
		m.LossRate = *loss
		m.OneWayDelay = *rtt / 2
		m.Logger = logger
		m.InternalSecret = *secret
		mux.Handle("/", m.Handler())
		backend = m
	}
	if *mode == "mcp" {
		if *mediaURL == "" || *secret == "" {
			log.Fatal("-mode=mcp needs -media-url and -internal-secret")
		}
		backend = &media.RemoteBackend{BaseURL: strings.TrimRight(*mediaURL, "/"), Secret: *secret}
	}
	if *mode == "all" || *mode == "mcp" {
		srv := demo.NewServer(backend, *ttl, *maxSessions)
		h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
			&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, Logger: logger})
		var handler http.Handler = h
		if *rtt > 0 {
			// Half the round trip before the request reaches the server, half
			// before the response reaches the client.
			handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(*rtt / 2)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, r)
				time.Sleep(*rtt / 2)
				for k, v := range rec.Header() {
					w.Header()[k] = v
				}
				w.WriteHeader(rec.Code)
				_, _ = w.Write(rec.Body.Bytes())
			})
		}
		mux.Handle("/mcp", demo.CORS(handler))
	}
	if *web != "" {
		mux.Handle("/app/", http.StripPrefix("/app/", http.FileServer(http.Dir(*web))))
	}
	logger.Info("listening", "addr", *addr, "mode", *mode, "mcp", "http://"+*addr+"/mcp", "device", *publicURL+"/device")
	log.Fatal(http.ListenAndServe(*addr, mux))
}
