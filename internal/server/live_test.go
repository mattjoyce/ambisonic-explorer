package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
	"github.com/mattjoyce/ambisonic-explorer/internal/live"
)

func TestLiveEndpointsEndToEnd(t *testing.T) {
	t.Parallel()
	loaded, err := config.Load(t.Context(), config.Options{CacheDir: filepath.Join(t.TempDir(), "cache")})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	srv := New(Options{Loaded: loaded})
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Before StartLive, /api/live/status reports active: false.
	resp, err := http.Get(ts.URL + "/api/live/status")
	if err != nil {
		t.Fatalf("GET /api/live/status: %v", err)
	}
	var st LiveStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	_ = resp.Body.Close()
	if st.Active {
		t.Fatalf("expected active=false before StartLive")
	}

	// Start live capture fed by the 25s Bark Huts fixture looping at real-time pace.
	fixture := filepath.Join("..", "..", "fixtures", "circles_pack2_797s_25s.wav")
	src, err := live.OpenWAVLoopSource(fixture, true)
	if err != nil {
		t.Fatalf("OpenWAVLoopSource: %v", err)
	}
	st, err = srv.StartLive(src, "h3vr-a-upright", ambi.DefaultLiveParams(src.SampleRate()))
	if err != nil {
		t.Fatalf("StartLive: %v", err)
	}
	if !st.Active || st.LayoutID != "h3vr-a-upright" || st.SampleRate != 48000 {
		t.Fatalf("unexpected start status: %+v", st)
	}
	if st.HopMS < 40 || st.HopMS > 60 || st.DSPDelayMS < 85 || st.DSPDelayMS > 115 {
		t.Fatalf("unexpected latency metadata: hop_ms=%v dsp_delay_ms=%v", st.HopMS, st.DSPDelayMS)
	}

	// Update config (beam steering + layout switch + back).
	cfgBody := `{"mode":"beam","az":-60,"el":15,"pattern":0.5,"swap_front_back":true,"snr_db":5,"min_direct":0.5}`
	cfgResp, err := http.Post(ts.URL+"/api/live/config", "application/json", strings.NewReader(cfgBody))
	if err != nil {
		t.Fatalf("POST /api/live/config: %v", err)
	}
	if cfgResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/live/config status = %d", cfgResp.StatusCode)
	}
	var updated LiveStatusResponse
	_ = json.NewDecoder(cfgResp.Body).Decode(&updated)
	_ = cfgResp.Body.Close()
	if updated.Beam.Az != -60 || updated.Beam.El != 15 || !updated.SwapFrontBack {
		t.Fatalf("config did not apply: %+v", updated)
	}

	// Subscribe to SSE /api/live/events and confirm we receive status + live frames.
	evCtx, evCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer evCancel()
	evReq, _ := http.NewRequestWithContext(evCtx, http.MethodGet, ts.URL+"/api/live/events", nil)
	evResp, err := http.DefaultClient.Do(evReq)
	if err != nil {
		t.Fatalf("GET /api/live/events: %v", err)
	}
	sc := bufio.NewScanner(evResp.Body)
	gotStatus := false
	gotFrame := false
	var lastEvent string
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "event: ") {
			lastEvent = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			if lastEvent == "status" {
				gotStatus = true
			} else if lastEvent == "frame" {
				var fe liveFrameEvent
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &fe); err != nil {
					t.Fatalf("invalid frame JSON: %v", err)
				}
				if fe.Seq > 0 && len(fe.Spec) > 0 {
					if fe.EmittedMS <= 0 || fe.DSPDelayMS <= 0 {
						t.Fatalf("frame missing latency telemetry: %+v", fe)
					}
					gotFrame = true
					break
				}
			}
		}
	}
	evCancel()
	_ = evResp.Body.Close()
	if !gotStatus || !gotFrame {
		t.Fatalf("SSE missing events: gotStatus=%v gotFrame=%v", gotStatus, gotFrame)
	}

	// Subscribe to /api/live/audio and confirm stereo 16-bit PCM bytes flow.
	audCtx, audCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer audCancel()
	audReq, _ := http.NewRequestWithContext(audCtx, http.MethodGet, ts.URL+"/api/live/audio", nil)
	audResp, err := http.DefaultClient.Do(audReq)
	if err != nil {
		t.Fatalf("GET /api/live/audio: %v", err)
	}
	if audResp.Header.Get("X-Sample-Rate") != "48000" || audResp.Header.Get("X-Channels") != "2" {
		t.Fatalf("unexpected audio headers: sr=%q ch=%q", audResp.Header.Get("X-Sample-Rate"), audResp.Header.Get("X-Channels"))
	}
	buf := make([]byte, 4096)
	nRead, err := audResp.Body.Read(buf)
	audCancel()
	_ = audResp.Body.Close()
	if err != nil || nRead == 0 {
		t.Fatalf("expected live PCM bytes, got n=%d err=%v", nRead, err)
	}

	// Record a brief clip via /api/live/record and verify ambi.Open reads it back.
	recPath := filepath.Join(t.TempDir(), "captured.wav")
	startBody, _ := json.Marshal(liveRecordRequest{Action: "start", Path: recPath})
	rStart, err := http.Post(ts.URL+"/api/live/record", "application/json", bytes.NewReader(startBody))
	if err != nil || rStart.StatusCode != http.StatusOK {
		t.Fatalf("record start failed: err=%v status=%v", err, rStart)
	}
	_ = rStart.Body.Close()

	time.Sleep(250 * time.Millisecond)

	stopBody := `{"action":"stop"}`
	rStop, err := http.Post(ts.URL+"/api/live/record", "application/json", strings.NewReader(stopBody))
	if err != nil || rStop.StatusCode != http.StatusOK {
		t.Fatalf("record stop failed: err=%v status=%v", err, rStop)
	}
	var recDone LiveStatusResponse
	_ = json.NewDecoder(rStop.Body).Decode(&recDone)
	_ = rStop.Body.Close()
	if recDone.Recording.Active || recDone.Recording.LastPath != recPath || recDone.Recording.LastBytes <= 44 {
		t.Fatalf("unexpected record stop status: %+v", recDone.Recording)
	}

	wavReader, err := ambi.Open(recPath)
	if err != nil {
		t.Fatalf("ambi.Open recorded live WAV: %v", err)
	}
	info := wavReader.Info()
	_ = wavReader.Close()
	if info.Channels != 4 || info.SampleRate != 48000 || info.Frames == 0 {
		t.Fatalf("unexpected recorded WAV info: %+v", info)
	}

	// StopStreams + Close must return promptly even with live capture running.
	srv.StopStreams()
	srv.Close()
}

// scriptedSource is a live.Source a test drives: it yields a quiet tone at
// about real-time pace, and on each read asks next what to do instead.
type scriptedSource struct {
	sr     int
	n      atomic.Int64 // blocks read so far
	next   func(block int64, dst []float32) error
	closed chan struct{}
	once   sync.Once
}

func newScriptedSource(next func(block int64, dst []float32) error) *scriptedSource {
	return &scriptedSource{sr: 48000, next: next, closed: make(chan struct{})}
}

func (s *scriptedSource) SampleRate() int    { return s.sr }
func (s *scriptedSource) DeviceName() string { return "scripted test mic" }
func (s *scriptedSource) Close() error       { s.once.Do(func() { close(s.closed) }); return nil }

func (s *scriptedSource) ReadFrames(dst []float32) (int, error) {
	select {
	case <-s.closed:
		return 0, io.EOF
	case <-time.After(2 * time.Millisecond):
	}
	for i := range dst {
		dst[i] = 0.05 * float32(math.Sin(float64(i)*0.13))
	}
	if err := s.next(s.n.Add(1), dst); err != nil {
		return 0, err
	}
	return len(dst) / 4, nil
}

func startScriptedLive(t *testing.T, layoutID string, stderr io.Writer, src *scriptedSource) (*Server, string) {
	t.Helper()
	loaded, err := config.Load(t.Context(), config.Options{CacheDir: filepath.Join(t.TempDir(), "cache")})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	srv := New(Options{Loaded: loaded, Stderr: stderr})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { srv.StopStreams(); srv.Close(); ts.Close() })
	if _, err := srv.StartLive(src, layoutID, ambi.DefaultLiveParams(src.SampleRate())); err != nil {
		t.Fatalf("StartLive: %v", err)
	}
	return srv, ts.URL
}

func liveStatusOf(t *testing.T, url string) LiveStatusResponse {
	t.Helper()
	resp, err := http.Get(url + "/api/live/status")
	if err != nil {
		t.Fatalf("GET /api/live/status: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var st LiveStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decoding status: %v", err)
	}
	return st
}

func waitLiveStatus(t *testing.T, url, what string, ok func(LiveStatusResponse) bool) LiveStatusResponse {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		st := liveStatusOf(t, url)
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; last status: %+v", what, st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// syncBuffer is a bytes.Buffer safe to write from the session's goroutine
// while the test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// When the mic is unplugged ffmpeg exits and the source returns an error. The
// session must say so, on the page and the terminal, finish the recording as
// a valid WAV, and refuse to start another.
func TestLiveCaptureEndIsReportedAndRecordingIsFinished(t *testing.T) {
	t.Parallel()
	var stderr syncBuffer
	src := newScriptedSource(func(block int64, _ []float32) error {
		if block > 60 {
			return errors.New("ffmpeg stopped capturing from \"H3-VR\" (exit status 1; ffmpeg said: Input/output error): check the mic and its cable, then run 'ambix live' again")
		}
		return nil
	})
	_, url := startScriptedLive(t, "h3vr-a-upright", &stderr, src)

	recPath := filepath.Join(t.TempDir(), "cut-short.wav")
	body, _ := json.Marshal(liveRecordRequest{Action: "start", Path: recPath})
	resp, err := http.Post(url+"/api/live/record", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	st := waitLiveStatus(t, url, "capture to end", func(st LiveStatusResponse) bool { return st.Ended })
	if !strings.Contains(st.Error, "Live capture stopped") || !strings.Contains(st.Error, "check the mic") {
		t.Fatalf("status error should say capture stopped and what to do, got %q", st.Error)
	}
	if st.Recording.Active {
		t.Fatalf("recording still reported active after capture ended: %+v", st.Recording)
	}
	if !strings.Contains(stderr.String(), "ambix live: Live capture stopped") {
		t.Fatalf("the terminal was not told; stderr: %q", stderr.String())
	}
	if resp.StatusCode == http.StatusOK { // the recording started before the source failed
		r, err := ambi.Open(recPath)
		if err != nil {
			t.Fatalf("the recording cut short by capture ending is not a readable WAV: %v", err)
		}
		_ = r.Close()
	}

	body, _ = json.Marshal(liveRecordRequest{Action: "start", Path: filepath.Join(t.TempDir(), "after.wav")})
	resp, err = http.Post(url+"/api/live/record", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("record start after capture ended: status %d, want 409", resp.StatusCode)
	}
}

// A source that goes quiet without ending (a stalled USB link) must raise a
// warning, and the warning must clear when audio returns.
func TestLiveStallIsReportedAndClears(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	src := newScriptedSource(func(block int64, _ []float32) error {
		if block == 30 {
			<-release
		}
		return nil
	})
	_, url := startScriptedLive(t, "h3vr-a-upright", nil, src)
	st := waitLiveStatus(t, url, "the stall warning", func(st LiveStatusResponse) bool { return st.Error != "" })
	if st.Ended || !strings.Contains(st.Error, "No audio has arrived") {
		t.Fatalf("a stall should warn without ending the session, got ended=%v error=%q", st.Ended, st.Error)
	}
	close(release)
	waitLiveStatus(t, url, "the warning to clear", func(st LiveStatusResponse) bool { return st.Error == "" })
}

// One non-finite sample on a direction channel of a B-format input once
// poisoned the monitor's filters for the rest of the session and stopped
// every frame from being sent.
func TestLiveSurvivesNonFiniteSamples(t *testing.T) {
	t.Parallel()
	src := newScriptedSource(func(block int64, dst []float32) error {
		if block == 20 {
			dst[1] = float32(math.NaN())
			dst[6] = float32(math.Inf(1))
		}
		return nil
	})
	_, url := startScriptedLive(t, "ambix", nil, src)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	audReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/live/audio", nil)
	audResp, err := http.DefaultClient.Do(audReq) // a monitor listener, so the beam renderer runs
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = audResp.Body.Close() }()

	at := waitLiveStatus(t, url, "frames past the bad block", func(st LiveStatusResponse) bool { return src.n.Load() > 60 })
	later := waitLiveStatus(t, url, "frames to keep coming", func(st LiveStatusResponse) bool { return st.Frames > at.Frames+10 })
	if later.Error != "" || later.Ended {
		t.Fatalf("a bad sample should be silenced, not end or fault the session: %+v", later)
	}
	if g := later.Beam.AppliedGainDB; math.IsNaN(g) || math.IsInf(g, 0) {
		t.Fatalf("monitor gain is %v after a non-finite sample", g)
	}
}

// The source recording is never written to: a live recording refuses any
// path that already exists, whatever the request asks for.
func TestLiveRecordNeverOverwrites(t *testing.T) {
	t.Parallel()
	src := newScriptedSource(func(int64, []float32) error { return nil })
	_, url := startScriptedLive(t, "h3vr-a-upright", nil, src)
	precious := filepath.Join(t.TempDir(), "field-recording.wav")
	if err := os.WriteFile(precious, []byte("irreplaceable"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"action":"start","path":` + strconv.Quote(precious) + `}`,
		`{"action":"start","path":` + strconv.Quote(precious) + `,"force":true}`,
	} {
		resp, err := http.Post(url+"/api/live/record", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", body, resp.StatusCode)
		}
	}
	got, err := os.ReadFile(precious)
	if err != nil || string(got) != "irreplaceable" {
		t.Fatalf("the existing file was changed: %q, %v", got, err)
	}
	if st := liveStatusOf(t, url); st.Recording.Active {
		t.Fatalf("a refused start left a recording active: %+v", st.Recording)
	}
}
