// Command playback is the throwaway R4 playback spike (ADVICE.md, "Order of
// risk"). It serves chunked WAV audio from an ambisonic recording and a bare
// page that schedules chunks on AudioBufferSourceNodes at exact AudioContext
// times to measure drift, gaps, and steering latency.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

//go:embed index.html
var indexHTML []byte

type spikeServer struct {
	filePath string
	reader   *ambi.Reader
	info     ambi.Info
	layout   ambi.Layout
	gainDB   float64
	durS     float64
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "spike/playback: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("playback", flag.ContinueOnError)
	fileFlag := fs.String("file", "fixtures/circles_pack2_797s_25s.wav", "path to ambisonic WAV recording")
	addrFlag := fs.String("addr", "127.0.0.1:0", "listen address (loopback only)")
	layoutFlag := fs.String("layout", "", "optional manual layout ID")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absPath, err := filepath.Abs(*fileFlag)
	if err != nil {
		return err
	}
	r, err := ambi.Open(absPath)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()

	info := r.Info()
	layout, err := resolveLayout(info, *layoutFlag)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	gainStart := time.Now()
	gainDB, err := ambi.EstimateAutoGain(ctx, r, layout, ambi.AutoGainParams{
		HighpassHz: 150,
		Percentile: 99.9,
		LimitDBFS:  -1,
	})
	if err != nil {
		return fmt.Errorf("estimate auto-gain: %w", err)
	}

	s := &spikeServer{
		filePath: absPath,
		reader:   r,
		info:     info,
		layout:   layout,
		gainDB:   gainDB,
		durS:     float64(info.Frames) / float64(info.SampleRate),
	}

	lc := net.ListenConfig{}
	ln, err := lc.Listen(ctx, "tcp", *addrFlag)
	if err != nil {
		return fmt.Errorf("listen %s: %w", *addrFlag, err)
	}
	fmt.Printf("URL: http://%s/\n", ln.Addr().String())
	fmt.Printf("file: %s (%.2f s, %d Hz, auto-gain %+.2f dB in %s)\n",
		absPath, s.durS, info.SampleRate, gainDB, time.Since(gainStart).Round(time.Millisecond))
	return serveHTTP(ctx, ln, s.routes())
}

func serveHTTP(ctx context.Context, ln net.Listener, handler http.Handler) error {
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return srv.Shutdown(shutCtx)
	case err := <-errCh:
		return err
	}
}

func resolveLayout(info ambi.Info, id string) (ambi.Layout, error) {
	if id != "" {
		return ambi.LayoutByID(id)
	}
	return info.Layout()
}

func (s *spikeServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /api/info", s.handleInfo)
	mux.HandleFunc("GET /api/audio", s.handleAudio)
	return mux
}

func (s *spikeServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(indexHTML)
}

func (s *spikeServer) handleInfo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"file":        filepath.Base(s.filePath),
		"sample_rate": s.info.SampleRate,
		"frames":      s.info.Frames,
		"duration_s":  s.durS,
		"gain_db":     s.gainDB,
		"layout":      s.layout.ID,
	})
}

func (s *spikeServer) parseAudioParams(r *http.Request) (ambi.RenderParams, error) {
	q := r.URL.Query()
	start, err := parseQueryFloat(q.Get("start"), 0)
	if err != nil || !isFinite(start) || start < 0 {
		return ambi.RenderParams{}, errors.New("start must be a non-negative number of seconds")
	}
	dur, err := parseQueryFloat(q.Get("dur"), 2.0)
	if err != nil || !isFinite(dur) || dur <= 0 || dur > 10 {
		return ambi.RenderParams{}, errors.New("dur must be in (0, 10] seconds")
	}
	modeStr := q.Get("mode")
	if modeStr == "" {
		modeStr = "omni"
	}
	mode, err := ambi.ParseRenderMode(modeStr)
	if err != nil {
		return ambi.RenderParams{}, err
	}
	hp, err := parseQueryFloat(q.Get("hp"), 150)
	if err != nil || !isFinite(hp) || hp < 0 {
		return ambi.RenderParams{}, errors.New("hp must be 0 or positive Hz")
	}
	gainDB, err := parseQueryFloat(q.Get("gain"), s.gainDB)
	if err != nil || !isFinite(gainDB) {
		return ambi.RenderParams{}, errors.New("gain must be a finite dB value")
	}
	az, err := parseQueryFloat(q.Get("az"), 0)
	if err != nil || !isFinite(az) {
		return ambi.RenderParams{}, errors.New("az must be a finite angle in degrees")
	}
	el, err := parseQueryFloat(q.Get("el"), 0)
	if err != nil || !isFinite(el) || el < -90 || el > 90 {
		return ambi.RenderParams{}, errors.New("el must be in [-90, 90] degrees")
	}
	pattern, err := parseQueryFloat(q.Get("pattern"), 0.5)
	if err != nil || !isFinite(pattern) || pattern < 0.25 || pattern > 1.0 {
		return ambi.RenderParams{}, errors.New("pattern must be in [0.25, 1.0]")
	}
	p := ambi.DefaultRenderParams()
	p.From = start
	p.To = min(start+dur, s.durS)
	p.Mode = mode
	p.Az = az
	p.El = el
	p.Pattern = pattern
	p.HighpassHz = hp
	p.AutoGain = false
	p.GainDB = gainDB
	return p, nil
}

func (s *spikeServer) handleAudio(w http.ResponseWriter, r *http.Request) {
	p, err := s.parseAudioParams(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	t0 := time.Now()
	rendered, err := ambi.Render(r.Context(), s.reader, s.layout, p)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	wav, err := rendered.WAV()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	renderMs := float64(time.Since(t0).Microseconds()) / 1000.0

	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
	w.Header().Set("X-Render-Ms", strconv.FormatFloat(renderMs, 'f', 2, 64))
	w.Header().Set("X-Chunk-Frames", strconv.Itoa(rendered.Frames))
	w.Header().Set("X-Chunk-Sample-Rate", strconv.Itoa(rendered.SampleRate))
	if _, err := w.Write(wav); err != nil { //nolint:gosec // G705: binary audio/wav response, not HTML
		log.Printf("write wav chunk start=%.3f: %v", p.From, err)
	}
}

func parseQueryFloat(raw string, def float64) (float64, error) {
	if raw == "" {
		return def, nil
	}
	return strconv.ParseFloat(raw, 64)
}

func isFinite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
