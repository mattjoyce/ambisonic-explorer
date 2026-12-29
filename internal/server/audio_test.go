package server_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/server"
)

func TestAudioEndpointModesAndExactJoin(t *testing.T) {
	t.Parallel()
	wav := copyFixture(t, t.TempDir(), "rec.wav")
	srv, ts := newTestServer(t)
	fileResp, err := srv.Open(wav, "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Before first auto-gain request, /api/file omits auto_gain_db.
	if fileResp.Audio.AutoGainDB != nil {
		t.Fatalf("expected auto_gain_db nil before first audio call, got %v", *fileResp.Audio.AutoGainDB)
	}

	// 1. First request with gain=auto computes and caches auto-gain.
	res1 := mustGetAudio(t, ts.URL+"/api/audio?start_frame=0&frames=48000&mode=omni&gain=auto&session_id="+fileResp.SessionID)
	gainStr := res1.Header.Get("X-Gain-DB")
	gainDB, err := strconv.ParseFloat(gainStr, 64)
	if err != nil || gainDB < 10 || gainDB > 36 {
		t.Fatalf("unexpected X-Gain-DB=%q", gainStr)
	}
	if res1.Header.Get("X-Auto-Gain") != "true" || res1.Header.Get("X-Frames") != "48000" || res1.Header.Get("X-Channels") != "1" {
		t.Fatalf("unexpected headers: auto=%q frames=%q ch=%q",
			res1.Header.Get("X-Auto-Gain"), res1.Header.Get("X-Frames"), res1.Header.Get("X-Channels"))
	}
	if len(res1.Body) != 44+48000*2 {
		t.Fatalf("WAV length = %d, want %d", len(res1.Body), 44+48000*2)
	}

	// /api/file now reports the cached auto_gain_db.
	fresp, err := http.Get(ts.URL + "/api/file")
	if err != nil {
		t.Fatal(err)
	}
	var gotFile server.FileResponse
	err = json.NewDecoder(fresp.Body).Decode(&gotFile)
	_ = fresp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if gotFile.Audio.AutoGainDB == nil {
		t.Fatal("expected /api/file audio.auto_gain_db to be populated after auto-gain call")
	}

	// 2. Integer-frame bit-exact join in beam mode with gain=auto (H2: exact cached float64).
	whole := mustGetAudio(t, ts.URL+"/api/audio?start_frame=10000&frames=96000&mode=beam&az=-60&el=3&pattern=0.5&hp=150&gain=auto&session_id="+fileResp.SessionID)
	partA := mustGetAudio(t, ts.URL+"/api/audio?start_frame=10000&frames=37000&mode=beam&az=-60&el=3&pattern=0.5&hp=150&gain=auto&session_id="+fileResp.SessionID)
	partB := mustGetAudio(t, ts.URL+"/api/audio?start_frame=47000&frames=59000&mode=beam&az=-60&el=3&pattern=0.5&hp=150&gain=auto&session_id="+fileResp.SessionID)
	joinedPCM := append(append([]byte(nil), partA.Body[44:]...), partB.Body[44:]...)
	if !bytes.Equal(joinedPCM, whole.Body[44:]) {
		t.Fatal("adjacent integer-frame /api/audio beam chunks with gain=auto did not join bit-for-bit")
	}
	if whole.Header.Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Fatalf("expected CORP same-origin header, got %q", whole.Header.Get("Cross-Origin-Resource-Policy"))
	}

	// 3. Stereo modes return 2-channel WAV and seconds mode works too.
	for _, mode := range []string{"stereo", "stereo-wide", "stereo-narrow"} {
		st := mustGetAudio(t, ts.URL+"/api/audio?start=1.0&dur=0.5&mode="+mode+"&gain=12")
		if st.Header.Get("X-Channels") != "2" {
			t.Fatalf("mode %s channels = %q, want 2", mode, st.Header.Get("X-Channels"))
		}
		if binary.LittleEndian.Uint16(st.Body[22:24]) != 2 {
			t.Fatalf("mode %s WAV header channels != 2", mode)
		}
	}

	// 4. Band-pass matching pitch filter works.
	bp := mustGetAudio(t, ts.URL+"/api/audio?start_frame=0&frames=24000&mode=beam&az=-60&el=3&pattern=0.5&hp=150&bp_lo=900&bp_hi=2200&gain=12")
	if bp.Header.Get("X-Frames") != "24000" {
		t.Fatalf("bp frames = %q, want 24000", bp.Header.Get("X-Frames"))
	}
}

func TestAudioValidationAndSessionConflict(t *testing.T) {
	t.Parallel()
	wav := copyFixture(t, t.TempDir(), "rec.wav")
	srv, ts := newTestServer(t)
	fileResp, err := srv.Open(wav, "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Session mismatch -> 409 Conflict.
	resp, err := http.Get(ts.URL + "/api/audio?start_frame=0&frames=4800&session_id=wrong-session")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("session_id mismatch status = %d, want 409", resp.StatusCode)
	}

	badQueries := []string{
		"start_frame=0&frames=4800&start=0",
		"start_frame=0",
		"frames=4800",
		"start_frame=-1&frames=4800",
		"start_frame=999999999&frames=4800",
		"start_frame=0&frames=0",
		"start_frame=0&frames=5000000",
		"start=-1&dur=1",
		"start=0&dur=0",
		"start=0&dur=11",
		"start=999&dur=1",
		"start=1e308&dur=1",
		"start_frame=0&frames=4800&mode=quad",
		"start_frame=0&frames=4800&mode=beam&az=1e9",
		"start_frame=0&frames=4800&mode=beam&az=NaN",
		"start_frame=0&frames=4800&mode=beam&el=95",
		"start_frame=0&frames=4800&mode=beam&pattern=0.1",
		"start_frame=0&frames=4800&gain=999",
		"start_frame=0&frames=4800&gain=NaN",
		"start_frame=0&frames=4800&hp=5",
		"start_frame=0&frames=4800&bp_lo=2000&bp_hi=1000",
		"start_frame=0&frames=4800&bogus=1",
	}
	for _, q := range badQueries {
		r, err := http.Get(ts.URL + "/api/audio?" + q)
		if err != nil {
			t.Fatalf("GET %s: %v", q, err)
		}
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("query %q: status = %d, want 400 (body=%s)", q, r.StatusCode, body)
		}
		if len(body) > 256 {
			t.Fatalf("query %q: error body unexpectedly long (%d bytes): %s", q, len(body), body)
		}
		var errObj map[string]string
		if json.Unmarshal(body, &errObj) != nil || errObj["error"] == "" {
			t.Fatalf("query %q: expected JSON error body, got %s", q, body)
		}
	}

	// Concurrent requests remain race-free under bounded semaphore.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sf := strconv.Itoa(idx * 4800)
			res := mustGetAudio(t, ts.URL+"/api/audio?start_frame="+sf+"&frames=4800&mode=beam&az=30&el=10&gain=auto&session_id="+fileResp.SessionID)
			if len(res.Body) != 44+4800*2 {
				t.Errorf("concurrent chunk %d len = %d", idx, len(res.Body))
			}
		}(i)
	}
	wg.Wait()
}

func TestSessionIDUniqueAcrossServersAndStopStreams503(t *testing.T) {
	t.Parallel()
	wav1 := copyFixture(t, t.TempDir(), "rec.wav")
	wav2 := copyFixture(t, t.TempDir(), "rec.wav")
	srv1, ts1 := newTestServer(t)
	srv2, _ := newTestServer(t)

	f1, err := srv1.Open(wav1, "")
	if err != nil {
		t.Fatalf("srv1.Open: %v", err)
	}
	f2, err := srv2.Open(wav2, "")
	if err != nil {
		t.Fatalf("srv2.Open: %v", err)
	}
	if f1.SessionID == f2.SessionID {
		t.Fatalf("expected unique session_id across server instances, both got %q", f1.SessionID)
	}

	// After StopStreams cancels the session's audioCtx, /api/audio returns 503 (not 500) (A5).
	srv1.StopStreams()
	resp, err := http.Get(ts1.URL + "/api/audio?start_frame=0&frames=4800&gain=auto&session_id=" + f1.SessionID)
	if err != nil {
		t.Fatalf("GET after StopStreams: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status after StopStreams = %d, want 503 (body=%s)", resp.StatusCode, body)
	}
}

type audioResp struct {
	Header http.Header
	Body   []byte
}

func mustGetAudio(t *testing.T, url string) audioResp {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", url, resp.StatusCode, body)
	}
	if len(body) < 44 || string(body[:4]) != "RIFF" || string(body[8:12]) != "WAVE" {
		t.Fatalf("GET %s: not a valid WAV payload (%d bytes)", url, len(body))
	}
	return audioResp{Header: resp.Header, Body: body}
}
