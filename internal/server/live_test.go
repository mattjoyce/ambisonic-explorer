package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
	"github.com/mattjoyce/ambisonic-explorer/internal/live"
)

func TestLiveEndpointsEndToEnd(t *testing.T) {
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
