// Package server implements ambix's loopback-only HTTP server and JSON/SSE/
// binary API (SPEC.md section 7, cards R5.2 and R5.3).
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/cache"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

// Options configures a Server.
type Options struct {
	Loaded        config.Loaded
	FallbackDir   string
	ForceFallback bool
	AppVersion    string
	WebFS         fs.FS
	// Stderr receives the one-line notice when live capture stops on its
	// own. Nil discards it.
	Stderr io.Writer
}

// Server serves the embedded viewer and /api endpoints for one active recording
// session at a time. Switching recordings via POST /api/open cancels any
// running analysis on the previous session cleanly.
type Server struct {
	opts      Options
	nonce     string
	renderSem chan struct{}
	specSem   chan struct{}
	scanSem   chan struct{}

	openMu   sync.Mutex
	mu       sync.RWMutex
	active   *session
	liveSess *liveSession
	nextSeq  uint64
}

func makeServerNonce() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%x", time.Now().UnixNano()&0xffffffff)
}

// New creates a Server with no recording opened yet. Call Open before serving
// or open one later via POST /api/open.
func New(opts Options) *Server {
	if opts.AppVersion == "" {
		opts.AppVersion = cache.AppVersion
	}
	if opts.FallbackDir == "" {
		opts.FallbackDir = opts.Loaded.Config.Cache.FallbackDir
	}
	slots := max(2, min(4, runtime.NumCPU()))
	return &Server{
		opts:      opts,
		nonce:     makeServerNonce(),
		renderSem: make(chan struct{}, slots),
		specSem:   make(chan struct{}, 2),
		scanSem:   make(chan struct{}, 2),
	}
}

// ListenLoopback binds a TCP listener on a loopback address only. Any host
// other than 127.0.0.1, localhost, or ::1 is refused (SPEC.md section 4,
// card R5.2).
func ListenLoopback(ctx context.Context, addr string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("listen address %q must be host:port (such as 127.0.0.1:0): %w", addr, err)
	}
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "127.0.0.1", "localhost":
		host = "127.0.0.1"
	case "::1":
		host = "::1"
	default:
		return nil, fmt.Errorf("refusing to bind %q: ambix binds loopback (127.0.0.1) only", addr)
	}
	lc := net.ListenConfig{}
	ln, err := lc.Listen(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, fmt.Errorf("listening on %s: %w", net.JoinHostPort(host, port), err)
	}
	return ln, nil
}

// Open opens recordingPath, resolves its cache folder and layout, checks
// meta.json, and begins background analysis if the cache is missing or stale.
// If anything fails, any previously active recording stays open and untouched.
func (s *Server) Open(recordingPath, layoutID string) (FileResponse, error) {
	s.openMu.Lock()
	defer s.openMu.Unlock()

	sess, params, plan, expected, err := s.prepareSession(recordingPath, layoutID)
	if err != nil {
		return FileResponse{}, err
	}

	s.mu.Lock()
	s.nextSeq++
	sess.id = fmt.Sprintf("s%d-%s", s.nextSeq, s.nonce)
	prev := s.active
	s.active = sess
	s.mu.Unlock()

	if prev != nil {
		prev.close()
	}

	sess.startAnalysis(params, plan, expected, false)
	return sess.fileResponse(), nil
}

func cleanPathInput(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func (s *Server) prepareSession(recordingPath, layoutID string) (*session, ambi.Params, ambi.Plan, cache.Meta, error) {
	trimmed := cleanPathInput(recordingPath)
	if trimmed == "" {
		return nil, ambi.Params{}, ambi.Plan{}, cache.Meta{}, errors.New("give the path to a WAV recording to open")
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, ambi.Params{}, ambi.Plan{}, cache.Meta{}, fmt.Errorf("resolving path %q: %w", recordingPath, err)
	}
	r, err := ambi.Open(absPath)
	if err != nil {
		return nil, ambi.Params{}, ambi.Plan{}, cache.Meta{}, fmt.Errorf("could not open recording %s: %w. Check that the path exists and is a WAV file", absPath, err)
	}
	info := r.Info()

	folder, err := cache.Resolve(absPath, cache.Options{
		FallbackDir:   s.opts.FallbackDir,
		ForceFallback: s.opts.ForceFallback,
	})
	if err != nil {
		_ = r.Close()
		return nil, ambi.Params{}, ambi.Plan{}, cache.Meta{}, fmt.Errorf("could not prepare cache folder: %w", err)
	}
	markers, markersErr := folder.LoadMarkers()
	if markersErr != nil && !errors.Is(markersErr, cache.ErrNewerMarkersVersion) {
		markers = cache.MarkersData{Version: cache.MarkersVersion, Markers: []cache.Marker{}}
	}

	layout, err := resolveSessionLayout(&info, layoutID, markers.Settings.LayoutID)
	if err != nil {
		_ = r.Close()
		return nil, ambi.Params{}, ambi.Plan{}, cache.Meta{}, fmt.Errorf("no usable layout for %s: %w", filepath.Base(absPath), err)
	}
	if layoutID != "" && markersErr == nil && markers.Settings.LayoutID != layout.ID {
		markers.Settings.LayoutID = layout.ID
		_ = folder.SaveMarkers(markers)
	}

	fp, err := cache.Fingerprint(absPath)
	if err != nil {
		_ = r.Close()
		return nil, ambi.Params{}, ambi.Plan{}, cache.Meta{}, fmt.Errorf("fingerprinting %s: %w", absPath, err)
	}
	params := s.opts.Loaded.Config.Analysis.Params(info.SampleRate)
	plan, err := ambi.PlanAnalysis(r, layout, params)
	if err != nil {
		_ = r.Close()
		return nil, ambi.Params{}, ambi.Plan{}, cache.Meta{}, fmt.Errorf("cannot analyse %s: %w", filepath.Base(absPath), err)
	}
	expected := cache.BuildExpectedMeta(fp, info, layout, params, plan, cache.AnalysisProvenance(s.opts.Loaded), s.opts.AppVersion)
	sess := newSession("", absPath, r, info, layout, folder, fp, s.opts.Loaded, s.opts.AppVersion, markers, markersErr)
	return sess, params, plan, expected, nil
}

// StopStreams immediately cancels any active analysis or live capture and
// closes all connected SSE/audio subscriber channels without waiting for HTTP
// handlers to return. Call it before http.Server.Shutdown so Ctrl-C exits
// immediately even with browser tabs attached (Fable R5.5 M1/S7).
func (s *Server) StopStreams() {
	s.mu.RLock()
	active := s.active
	ls := s.liveSess
	s.mu.RUnlock()
	if active != nil {
		active.stopStreams()
	}
	if ls != nil {
		ls.stopStreams()
	}
}

// Close cancels any running analysis or live capture and closes active readers.
func (s *Server) Close() {
	s.openMu.Lock()
	defer s.openMu.Unlock()

	s.mu.Lock()
	prev := s.active
	s.active = nil
	prevLive := s.liveSess
	s.liveSess = nil
	s.mu.Unlock()
	if prev != nil {
		prev.close()
	}
	if prevLive != nil {
		prevLive.close()
	}
}

func (s *Server) currentSession() *session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.active == nil {
		return nil
	}
	if !s.active.acquire() {
		return nil
	}
	return s.active
}

func resolveSessionLayout(info *ambi.Info, explicitID, savedID string) (ambi.Layout, error) {
	if explicitID != "" {
		l, err := ambi.LayoutByID(explicitID)
		if err != nil {
			return ambi.Layout{}, err
		}
		if warn := info.LayoutConflict(l); warn != "" {
			info.Problems = append(info.Problems, ambi.Problem{Chunk: "layout", What: warn})
		}
		return l, nil
	}
	l, err := info.Layout()
	if err == nil {
		return l, nil
	}
	if savedID != "" {
		if saved, serr := ambi.LayoutByID(savedID); serr == nil {
			saved.From = "saved in markers.json"
			return saved, nil
		}
	}
	return ambi.Layout{}, err
}

// Handler returns the HTTP handler with loopback Host/Origin protection and
// all API + embedded static web routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/file", s.handleFile)
	mux.HandleFunc("POST /api/open", s.handleOpen)
	mux.HandleFunc("GET /api/analysis", s.handleAnalysisGet)
	mux.HandleFunc("POST /api/analysis", s.handleAnalysisPost)
	mux.HandleFunc("GET /api/analysis/events", s.handleAnalysisEvents)
	mux.HandleFunc("GET /api/points", s.handlePoints)
	mux.HandleFunc("GET /api/audio", s.handleAudio)
	mux.HandleFunc("GET /api/spec/{zoom}/{tile}", s.handleSpecTile)
	mux.HandleFunc("POST /api/track", s.handleTrack)
	mux.HandleFunc("POST /api/presence", s.handlePresence)
	mux.HandleFunc("POST /api/export", s.handleExport)
	mux.HandleFunc("GET /api/markers", s.handleMarkersGet)
	mux.HandleFunc("PUT /api/markers", s.handleMarkersPut)
	mux.HandleFunc("GET /api/live/status", s.handleLiveStatus)
	mux.HandleFunc("POST /api/live/config", s.handleLiveConfig)
	mux.HandleFunc("GET /api/live/events", s.handleLiveEvents)
	mux.HandleFunc("GET /api/live/audio", s.handleLiveAudio)
	mux.HandleFunc("POST /api/live/record", s.handleLiveRecord)

	if s.opts.WebFS != nil {
		fileServer := http.FileServer(http.FS(s.opts.WebFS))
		mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSONError(w, http.StatusNotFound, fmt.Sprintf("unknown endpoint %s", r.URL.Path))
				return
			}
			if r.URL.Path != "/" {
				clean := strings.TrimPrefix(r.URL.Path, "/")
				if st, err := fs.Stat(s.opts.WebFS, strings.TrimSuffix(clean, "/")); err == nil && st.IsDir() {
					writeJSONError(w, http.StatusNotFound, fmt.Sprintf("not found: %s", r.URL.Path))
					return
				}
			}
			if r.URL.Path == "/" || strings.HasSuffix(r.URL.Path, ".html") || strings.HasSuffix(r.URL.Path, ".js") {
				w.Header().Set("Cache-Control", "no-store")
			}
			fileServer.ServeHTTP(w, r)
		}))
	} else {
		mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" {
				writeJSONError(w, http.StatusNotFound, fmt.Sprintf("not found: %s", r.URL.Path))
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("ambix server running\n"))
		})
	}
	return hostGuard(mux)
}

// hostGuard blocks DNS rebinding and cross-origin browser writes by requiring
// loopback Host headers on every request and same-port loopback Origin headers
// (when present) on mutating requests (Fable R4.3 lesson #8, R5.5 S5).
func hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		if !isLoopbackHost(r.Host) {
			writeJSONError(w, http.StatusForbidden, "request Host header is not loopback: open ambix directly via its local URL")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" {
				if !isSameOriginLoopback(origin, r.Host) {
					writeJSONError(w, http.StatusForbidden, "cross-origin requests are not allowed: open ambix from its own local URL")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isSameOriginLoopback(origin, reqHost string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	origHost, origPort, ok1 := splitLoopbackHostPort(u.Host)
	wantHost, wantPort, ok2 := splitLoopbackHostPort(reqHost)
	if !ok1 || !ok2 {
		return false
	}
	if origPort == "" {
		if u.Scheme == "https" {
			origPort = "443"
		} else {
			origPort = "80"
		}
	}
	if wantPort == "" {
		wantPort = "80"
	}
	return origHost != "" && wantHost != "" && origPort == wantPort
}

func isLoopbackHost(hostport string) bool {
	_, _, ok := splitLoopbackHostPort(hostport)
	return ok
}

func splitLoopbackHostPort(hostport string) (string, string, bool) {
	h := strings.TrimSpace(hostport)
	if h == "" {
		return "", "", false
	}
	var host, port string
	switch {
	case strings.HasPrefix(h, "["):
		if splitH, splitP, err := net.SplitHostPort(h); err == nil {
			host, port = splitH, splitP
		} else {
			host = strings.Trim(h, "[]")
		}
	case strings.Count(h, ":") == 1:
		if splitH, splitP, err := net.SplitHostPort(h); err == nil {
			host, port = splitH, splitP
		} else {
			return "", "", false
		}
	default:
		host = h
	}
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1":
		return strings.ToLower(host), port, true
	default:
		return "", "", false
	}
}
