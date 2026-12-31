package server_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/cache"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
	"github.com/mattjoyce/ambisonic-explorer/internal/server"
)

const fixtureWAV = "../../fixtures/circles_pack2_797s_25s.wav"

func copyFixture(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, name)
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dst
}

func newTestServer(t *testing.T) (*server.Server, *httptest.Server) {
	t.Helper()
	loaded, err := config.Load(t.Context(), config.Options{CacheDir: filepath.Join(t.TempDir(), "cache")})
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(server.Options{Loaded: loaded, FallbackDir: filepath.Join(t.TempDir(), "fb")})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})
	return srv, ts
}

func waitReady(t *testing.T, url string) server.AnalysisStatus {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url + "/api/analysis") // loopback httptest server
		if err != nil {
			t.Fatal(err)
		}
		var st server.AnalysisStatus
		err = json.NewDecoder(resp.Body).Decode(&st)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if st.State == "ready" || st.State == "failed" {
			return st
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for analysis to finish")
	return server.AnalysisStatus{}
}

func TestListenLoopbackRefusesNonLoopback(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"0.0.0.0:0", ":0", "192.168.1.5:8080", "example.com:8080", "not-an-addr"} {
		ln, err := server.ListenLoopback(t.Context(), bad)
		if err == nil {
			_ = ln.Close()
			t.Errorf("ListenLoopback(%q) succeeded, want refusal", bad)
		}
	}
	for _, okAddr := range []string{"127.0.0.1:0", "localhost:0"} {
		ln, err := server.ListenLoopback(t.Context(), okAddr)
		if err != nil {
			t.Fatalf("ListenLoopback(%q): %v", okAddr, err)
		}
		got := ln.Addr().String()
		_ = ln.Close()
		if !strings.HasPrefix(got, "127.0.0.1:") {
			t.Errorf("ListenLoopback(%q) bound %q, want 127.0.0.1:*", okAddr, got)
		}
	}
}

func TestHostAndOriginGuard(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)

	// Spoofed Host header (DNS rebinding) must be rejected with 403 JSON.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/api/file", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example.com:8080"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), `"error"`) {
		t.Fatalf("evil Host: status=%d body=%s", resp.StatusCode, body)
	}

	// Cross-origin POST must be rejected with 403 JSON.
	req, err = http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/api/open", strings.NewReader(`{"path":"/tmp/x.wav"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://evil.example.com")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin POST: status=%d, want 403", resp.StatusCode)
	}
}

func TestOpenBadPathReturnsPlainErrorSentence(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)

	resp, err := http.Post(ts.URL+"/api/open", "application/json", strings.NewReader(`{"path":"/nonexistent/ambix-missing.wav"}`)) // loopback httptest server
	if err != nil {
		t.Fatal(err)
	}
	var errBody map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&errBody); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", resp.StatusCode)
	}
	if !strings.Contains(errBody["error"], "Check that the path exists") {
		t.Fatalf("error = %q, want helpful sentence", errBody["error"])
	}
}

func TestAnalysisSSEPointsRangeAndRebuildPreservesMarkers(t *testing.T) {
	t.Parallel()
	srv, ts := newTestServer(t)
	dir := t.TempDir()
	rec := copyFixture(t, dir, "pack2.wav")

	fileResp, err := srv.Open(rec, "")
	if err != nil {
		t.Fatal(err)
	}
	if fileResp.Format.SampleRate != 48000 || fileResp.Layout.ID != "h3vr-a-upright" {
		t.Fatalf("unexpected file response: %+v", fileResp)
	}

	// Subscribe to SSE /api/analysis/events and read until state == ready.
	sseResp, err := http.Get(ts.URL + "/api/analysis/events") // loopback httptest server
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE content-type = %q", sseResp.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(sseResp.Body)
	var sawReady bool
	var sawChunkOrReady bool
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev server.AnalysisEvent
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Kind == "chunk" {
			sawChunkOrReady = true
		}
		if ev.Status.State == "ready" {
			sawReady = true
			sawChunkOrReady = true
			if ev.Status.PointCount != 1801 {
				t.Fatalf("ready point count = %d, want 1801", ev.Status.PointCount)
			}
			break
		}
	}
	if !sawReady || !sawChunkOrReady {
		t.Fatalf("SSE did not reach ready state")
	}

	// GET /api/points without range returns all 1,801 points matching golden.
	ptsResp, err := http.Get(ts.URL + "/api/points") // loopback httptest server
	if err != nil {
		t.Fatal(err)
	}
	fullBin, err := io.ReadAll(ptsResp.Body)
	_ = ptsResp.Body.Close()
	if err != nil || ptsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/points status=%d err=%v", ptsResp.StatusCode, err)
	}
	allPts, err := ambi.DecodePointsBin(fullBin, ambi.PointLevelMinDB)
	if err != nil || len(allPts) != 1801 {
		t.Fatalf("decoded %d points (err=%v), want 1801", len(allPts), err)
	}

	// Acceptance criterion R5.3: GET /api/points?from=7.0&to=11.0 returns exact records in range.
	rangeResp, err := http.Get(ts.URL + "/api/points?from=7.0&to=11.0") // loopback httptest server
	if err != nil {
		t.Fatal(err)
	}
	rangeBin, err := io.ReadAll(rangeResp.Body)
	_ = rangeResp.Body.Close()
	if err != nil || rangeResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/points range status=%d err=%v", rangeResp.StatusCode, err)
	}
	rangePts, err := ambi.DecodePointsBin(rangeBin, ambi.PointLevelMinDB)
	if err != nil {
		t.Fatal(err)
	}
	var wantRange []ambi.Point
	for _, p := range allPts {
		ms := math.Round(p.T * 1000)
		if ms >= 7000 && ms <= 11000 {
			wantRange = append(wantRange, p)
		}
	}
	if len(rangePts) != len(wantRange) {
		t.Fatalf("range [7,11] got %d points, want %d", len(rangePts), len(wantRange))
	}
	for i := range wantRange {
		if rangePts[i] != wantRange[i] {
			t.Fatalf("range point %d: got %+v, want %+v", i, rangePts[i], wantRange[i])
		}
	}

	// Backwards range returns 400 JSON error.
	badResp, err := http.Get(ts.URL + "/api/points?from=11&to=7") // loopback httptest server
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("backwards range status=%d, want 400", badResp.StatusCode)
	}

	// Save markers via PUT /api/markers, then re-analyse with f_hi_hz=5600 and confirm markers survive.
	markersBody := fmt.Sprintf(`{"session_id":%q,"version":1,"settings":{"clock_start":"06:24:34"},"markers":[{"id":"m1","time_s":14.2,"label":"Pass"}]}`, fileResp.SessionID)
	putReq, err := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/markers", strings.NewReader(markersBody))
	if err != nil {
		t.Fatal(err)
	}
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/markers status=%d", putResp.StatusCode)
	}

	// Bad POST /api/analysis returns 400 and does not cancel existing ready state.
	badAnalysis, err := http.Post(ts.URL+"/api/analysis", "application/json", strings.NewReader(`{"snr_db":-5}`)) // loopback httptest server
	if err != nil {
		t.Fatal(err)
	}
	_ = badAnalysis.Body.Close()
	if badAnalysis.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad analysis status=%d, want 400", badAnalysis.StatusCode)
	}

	// Valid POST /api/analysis rebuilds with 5600 Hz (1,791 points).
	reResp, err := http.Post(ts.URL+"/api/analysis", "application/json", strings.NewReader(`{"f_hi_hz":5600}`)) // loopback httptest server
	if err != nil {
		t.Fatal(err)
	}
	_ = reResp.Body.Close()
	if reResp.StatusCode != http.StatusAccepted && reResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/analysis status=%d", reResp.StatusCode)
	}
	st := waitReady(t, ts.URL)
	if st.State != "ready" || st.PointCount != 1791 {
		t.Fatalf("after re-analysis: state=%s points=%d, want ready/1791", st.State, st.PointCount)
	}

	// Markers survived the rebuild.
	mResp, err := http.Get(ts.URL + "/api/markers")
	if err != nil {
		t.Fatal(err)
	}
	var gotMarkers cache.MarkersData
	err = json.NewDecoder(mResp.Body).Decode(&gotMarkers)
	_ = mResp.Body.Close()
	if err != nil || gotMarkers.Settings.ClockStart != "06:24:34" || len(gotMarkers.Markers) != 1 {
		t.Fatalf("markers after rebuild: %+v (err=%v)", gotMarkers, err)
	}

	// Opening a second recording via POST /api/open swaps sessions cleanly.
	rec2 := copyFixture(t, dir, "pack2_copy.wav")
	openPayload, _ := json.Marshal(map[string]string{"path": rec2})
	openResp, err := http.Post(ts.URL+"/api/open", "application/json", bytes.NewReader(openPayload))
	if err != nil {
		t.Fatal(err)
	}
	var f2 server.FileResponse
	err = json.NewDecoder(openResp.Body).Decode(&f2)
	_ = openResp.Body.Close()
	if err != nil || openResp.StatusCode != http.StatusOK || f2.SessionID == fileResp.SessionID {
		t.Fatalf("second open: status=%d err=%v sess=%s vs %s", openResp.StatusCode, err, f2.SessionID, fileResp.SessionID)
	}
	st2 := waitReady(t, ts.URL)
	if st2.State != "ready" || st2.PointCount != 1801 {
		t.Fatalf("second recording analysis: %+v", st2)
	}
}

func TestConcurrentReanalysisAndOpen(t *testing.T) {
	dir := t.TempDir()
	rec1 := copyFixture(t, dir, "conc1.wav")
	rec2 := copyFixture(t, dir, "conc2.wav")

	srv, ts := newTestServer(t)
	if _, err := srv.Open(rec1, ""); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := []byte(`{"f_hi_hz":5600,"force":true}`)
			if idx%2 == 1 {
				payload = []byte(`{"f_hi_hz":12000,"force":true}`)
			}
			resp, err := http.Post(ts.URL+"/api/analysis", "application/json", bytes.NewReader(payload))
			if err == nil {
				_ = resp.Body.Close()
			}
		}(i)
	}
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			target := rec1
			if idx == 1 {
				target = rec2
			}
			b, _ := json.Marshal(map[string]string{"path": target})
			resp, err := http.Post(ts.URL+"/api/open", "application/json", bytes.NewReader(b))
			if err == nil {
				_ = resp.Body.Close()
			}
		}(i)
	}
	wg.Wait()

	st := waitReady(t, ts.URL)
	if st.State != "ready" || st.PointCount == 0 {
		t.Fatalf("after concurrent mutations: state=%s points=%d", st.State, st.PointCount)
	}
}

func TestMarkersRaceValidationAndProtection(t *testing.T) {
	dir := t.TempDir()
	rec := copyFixture(t, dir, "mrec.wav")
	beside := rec + ".ambix"
	if err := os.MkdirAll(beside, 0o755); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte(`{"version":1,"settings":{"clock_start":"06:24:34",}}`)
	if err := os.WriteFile(filepath.Join(beside, "markers.json"), corrupt, 0o644); err != nil {
		t.Fatal(err)
	}

	srv, ts := newTestServer(t)
	opened, err := srv.Open(rec, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = waitReady(t, ts.URL)

	// S4: reject null, empty object, and invalid domain values.
	badBodies := []string{
		`null`,
		`{}`,
		fmt.Sprintf(`{"session_id":%q,"version":99,"markers":[]}`, opened.SessionID),
		fmt.Sprintf(`{"session_id":%q,"version":1,"settings":{"clock_start":"banana"},"markers":[]}`, opened.SessionID),
		fmt.Sprintf(`{"session_id":%q,"version":1,"settings":{"heading_deg":99999},"markers":[]}`, opened.SessionID),
		fmt.Sprintf(`{"session_id":%q,"version":1,"markers":[{"id":"a","time_s":1e300,"label":"x"}]}`, opened.SessionID),
		fmt.Sprintf(`{"session_id":%q,"version":1,"markers":[{"id":"a","time_s":1,"label":"x"},{"id":"a","time_s":2,"label":"y"}]}`, opened.SessionID),
	}
	for _, body := range badBodies {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/markers", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("PUT %s: status=%d, want 400", body, resp.StatusCode)
		}
	}

	// M3: concurrent GET /api/file and PUT /api/markers must be race-free,
	// and M2: the initial corrupt markers.json must be backed up.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			resp, err := http.Get(ts.URL + "/api/file")
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
		go func() {
			defer wg.Done()
			body := fmt.Sprintf(`{"session_id":%q,"version":1,"settings":{"clock_start":"06:24:34"},"markers":[{"id":"m1","time_s":5.0,"label":"ok"}]}`, opened.SessionID)
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/markers", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
	}
	wg.Wait()

	backups, err := filepath.Glob(filepath.Join(beside, "markers.json.corrupt-*"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected 1 corrupt backup beside markers.json, got %v (err=%v)", backups, err)
	}
}

func TestNewerMarkersVersionProtectedOnOpenAndPut(t *testing.T) {
	dir := t.TempDir()
	rec := copyFixture(t, dir, "v7.wav")
	beside := rec + ".ambix"
	if err := os.MkdirAll(beside, 0o755); err != nil {
		t.Fatal(err)
	}
	v7 := []byte(`{"version":7,"settings":{"clock_start":"06:24:34","future_setting":true},"markers":[{"id":"m1","time_s":10,"label":"x","colour":"red"}]}`)
	if err := os.WriteFile(filepath.Join(beside, "markers.json"), v7, 0o644); err != nil {
		t.Fatal(err)
	}

	srv, ts := newTestServer(t)
	// S3: opening with explicit layout must NOT rewrite a version 7 markers.json.
	opened, err := srv.Open(rec, "h3vr-a-upright")
	if err != nil {
		t.Fatal(err)
	}
	_ = waitReady(t, ts.URL)

	afterOpen, err := os.ReadFile(filepath.Join(beside, "markers.json"))
	if err != nil || !bytes.Equal(afterOpen, v7) {
		t.Fatalf("version 7 markers.json was modified on Open: %q", afterOpen)
	}

	// PUT /api/markers must return 409 Conflict instead of overwriting.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/markers",
		strings.NewReader(fmt.Sprintf(`{"session_id":%q,"version":1,"markers":[]}`, opened.SessionID)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("PUT over version 7 markers.json: status=%d, want 409", resp.StatusCode)
	}
}

func TestOriginMustMatchServerPort(t *testing.T) {
	dir := t.TempDir()
	rec := copyFixture(t, dir, "orig.wav")
	srv, ts := newTestServer(t)
	opened, err := srv.Open(rec, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = waitReady(t, ts.URL)

	body := fmt.Sprintf(`{"session_id":%q,"version":1,"markers":[]}`, opened.SessionID)
	// Different loopback port must be rejected (S5).
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/markers", strings.NewReader(body))
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("different loopback port Origin: status=%d, want 403", resp.StatusCode)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing X-Content-Type-Options: nosniff header")
	}

	// Exact same Origin as server URL must succeed.
	req2, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/markers", strings.NewReader(body))
	req2.Header.Set("Origin", ts.URL)
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("same-port Origin: status=%d, want 200", resp2.StatusCode)
	}
}

func TestUnchangedPostAnalysisDoesNotRestartRun(t *testing.T) {
	dir := t.TempDir()
	rec := copyFixture(t, dir, "noop.wav")
	srv, ts := newTestServer(t)
	if _, err := srv.Open(rec, ""); err != nil {
		t.Fatal(err)
	}
	// Immediately send an empty POST /api/analysis while run 1 is running (or ready).
	resp, err := http.Post(ts.URL+"/api/analysis", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var st server.AnalysisStatus
	err = json.NewDecoder(resp.Body).Decode(&st)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if st.RunID != 1 {
		t.Fatalf("unchanged POST /api/analysis restarted run: run_id=%d, want 1", st.RunID)
	}
	_ = waitReady(t, ts.URL)
}
