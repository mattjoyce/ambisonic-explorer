package server_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/cache"
)

func postJSON(t *testing.T, url string, body any) (*http.Response, []byte) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, out
}

func TestSpecTileEndpointCachesAndDeduplicates(t *testing.T) {
	t.Parallel()
	wav := copyFixture(t, t.TempDir(), "rec.wav")
	srv, ts := newTestServer(t)
	fileResp, err := srv.Open(wav, "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if fileResp.Spec.WidthPx != ambi.SpecTileWidth || fileResp.Spec.HeightPx != ambi.SpecTileHeight || len(fileResp.Spec.Zooms) != 2 {
		t.Fatalf("unexpected spec metadata in /api/file: %+v", fileResp.Spec)
	}

	// Concurrent requests for the same tile deduplicate cleanly and return valid PNG.
	tileURL := ts.URL + "/api/spec/0/0.png?session_id=" + fileResp.SessionID
	var wg sync.WaitGroup
	results := make([][]byte, 4)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tileURL, nil)
			if err != nil {
				t.Errorf("new req: %v", err)
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Errorf("GET spec: %v", err)
				return
			}
			defer func() { _ = resp.Body.Close() }()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				t.Errorf("status = %d body=%s", resp.StatusCode, string(body))
				return
			}
			if resp.Header.Get("Content-Type") != "image/png" {
				t.Errorf("Content-Type = %q", resp.Header.Get("Content-Type"))
			}
			results[idx] = body
		}(i)
	}
	wg.Wait()

	for i, body := range results {
		if len(body) == 0 {
			t.Fatalf("worker %d got empty PNG", i)
		}
		img, err := png.Decode(bytes.NewReader(body))
		if err != nil {
			t.Fatalf("worker %d invalid PNG: %v", i, err)
		}
		if img.Bounds().Dx() != ambi.SpecTileWidth || img.Bounds().Dy() != ambi.SpecTileHeight {
			t.Fatalf("worker %d unexpected PNG size %v", i, img.Bounds())
		}
	}

	// Disk cache files should exist under <cache>/spec/.
	specDir := filepath.Join(fileResp.Cache.Dir, "spec")
	if _, err := os.Stat(filepath.Join(specDir, "z0_0.png")); err != nil {
		t.Fatalf("expected cached z0_0.png: %v", err)
	}
	if _, err := os.Stat(filepath.Join(specDir, "range.json")); err != nil {
		t.Fatalf("expected cached range.json: %v", err)
	}

	// Validation & session checks.
	for _, tc := range []struct {
		url  string
		want int
	}{
		{ts.URL + "/api/spec/0/0.png?session_id=wrong", http.StatusConflict},
		{ts.URL + "/api/spec/0/0.png?bogus=1", http.StatusBadRequest},
		{ts.URL + "/api/spec/2/0.png", http.StatusBadRequest},
		{ts.URL + "/api/spec/0/99.png", http.StatusBadRequest},
		{ts.URL + "/api/spec/0/0.jpg", http.StatusBadRequest},
	} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.url, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("GET %s status = %d, want %d", tc.url, resp.StatusCode, tc.want)
		}
	}
}

func TestTrackAndPresenceEndpoints(t *testing.T) {
	t.Parallel()
	wav := copyFixture(t, t.TempDir(), "rec.wav")
	srv, ts := newTestServer(t)
	fileResp, err := srv.Open(wav, "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// POST /api/track on fixture.
	resp, body := postJSON(t, ts.URL+"/api/track", map[string]any{
		"session_id": fileResp.SessionID,
		"t0":         0,
		"t1":         10,
		"f_lo":       700,
		"f_hi":       2600,
		"exclude":    []map[string]float64{{"lo": 1850, "hi": 1910}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/track status=%d body=%s", resp.StatusCode, string(body))
	}
	var tr struct {
		SessionID string `json:"session_id"`
		Count     int    `json:"count"`
		Rows      []struct {
			T  float64 `json:"t"`
			F0 float64 `json:"f0"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(body, &tr); err != nil {
		t.Fatalf("unmarshal track: %v", err)
	}
	if tr.SessionID != fileResp.SessionID || tr.Count != len(tr.Rows) {
		t.Fatalf("unexpected track payload: %+v", tr)
	}

	// Session mismatch returns 409.
	resp, _ = postJSON(t, ts.URL+"/api/track", map[string]any{"session_id": "stale", "t0": 0, "t1": 5})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale track session status = %d, want 409", resp.StatusCode)
	}

	// POST /api/presence on fixture.
	resp, body = postJSON(t, ts.URL+"/api/presence", map[string]any{
		"session_id":   fileResp.SessionID,
		"center_hz":    1880,
		"threshold_db": 12,
		"from_s":       0,
		"to_s":         6,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/presence status=%d body=%s", resp.StatusCode, string(body))
	}
	var pr struct {
		Rows      []ambi.PresenceRow      `json:"rows"`
		Intervals []ambi.PresenceInterval `json:"intervals"`
	}
	if err := json.Unmarshal(body, &pr); err != nil {
		t.Fatalf("unmarshal presence: %v", err)
	}
	if len(pr.Rows) != 6 {
		t.Fatalf("presence rows = %d, want 6", len(pr.Rows))
	}

	// Invalid center_hz returns 400.
	resp, _ = postJSON(t, ts.URL+"/api/presence", map[string]any{"center_hz": 5})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad presence status = %d, want 400", resp.StatusCode)
	}
}

func TestExportEndpointAllKindsAndSafety(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	wav := copyFixture(t, dir, "rec.wav")
	srv, ts := newTestServer(t)
	fileResp, err := srv.Open(wav, "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Save markers + orientation + clock settings first so exports carry them.
	heading := 100.0
	az := -20.0
	el := 15.0
	fLo := 600.0
	fHi := 2400.0
	putBody, _ := json.Marshal(struct {
		SessionID string `json:"session_id"`
		cache.MarkersData
	}{
		SessionID: fileResp.SessionID,
		MarkersData: cache.MarkersData{
			Version: cache.MarkersVersion,
			Settings: cache.FileSettings{
				ClockStart:    "06:24:34",
				HeadingDeg:    &heading,
				SwapFrontBack: true,
			},
			Markers: []cache.Marker{{
				ID:    "m1",
				TimeS: 107.5,
				Label: "Takeoff",
				Note:  "First pass",
				AzDeg: &az,
				ElDeg: &el,
				FLoHz: &fLo,
				FHiHz: &fHi,
			}, {
				ID:       "m2",
				TimeS:    800.0,
				EndTimeS: func() *float64 { v := 820.0; return &v }(),
				Label:    "Circling run 2",
				Note:     "Span marker",
			}},
		},
	})
	putReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/markers", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/markers status=%d", putResp.StatusCode)
	}

	outDir := t.TempDir()

	// 1. Source recording & cache dir refusal (even with force=true) — direct path & symlink.
	resp, _ := postJSON(t, ts.URL+"/api/export", map[string]any{
		"kind":  "markers_json",
		"path":  wav,
		"force": true,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("overwrite source status = %d, want 403", resp.StatusCode)
	}
	resp, _ = postJSON(t, ts.URL+"/api/export", map[string]any{
		"kind":  "markers_json",
		"path":  filepath.Join(fileResp.Cache.Dir, "markers.json"),
		"force": true,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("export into cache dir status = %d, want 403", resp.StatusCode)
	}
	linkPath := filepath.Join(outDir, "link_to_source.wav")
	if err := os.Symlink(wav, linkPath); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		t.Logf("skipping symlink source check on Windows (needs Developer Mode/elevation): %v", err)
	} else {
		resp, _ = postJSON(t, ts.URL+"/api/export", map[string]any{
			"kind":  "beam_wav",
			"path":  linkPath,
			"force": true,
			"beam":  map[string]any{"t0": 0, "t1": 1},
		})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("overwrite source symlink status = %d, want 403", resp.StatusCode)
		}
	}

	// 2. Refuses directory path.
	resp, _ = postJSON(t, ts.URL+"/api/export", map[string]any{
		"kind": "markers_json",
		"path": outDir,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("export to dir status = %d, want 400", resp.StatusCode)
	}

	// 3. markers_json + fail-closed overwrite + force overwrite.
	mkJSON := filepath.Join(outDir, "markers.json")
	resp, body := postJSON(t, ts.URL+"/api/export", map[string]any{
		"session_id": fileResp.SessionID,
		"kind":       "markers_json",
		"path":       mkJSON,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export markers_json status=%d body=%s", resp.StatusCode, string(body))
	}
	resp, _ = postJSON(t, ts.URL+"/api/export", map[string]any{
		"kind": "markers_json",
		"path": mkJSON,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("existing file without force status=%d, want 409", resp.StatusCode)
	}
	resp, _ = postJSON(t, ts.URL+"/api/export", map[string]any{
		"kind":  "markers_json",
		"path":  mkJSON,
		"force": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("existing file with force status=%d, want 200", resp.StatusCode)
	}

	// 4. markers_md checks clock (06:24:34 + 107.5s = 06:26:22) and explicit Mic Az / Eff Az + compass.
	mkMD := filepath.Join(outDir, "markers.md")
	resp, body = postJSON(t, ts.URL+"/api/export", map[string]any{
		"kind": "markers_md",
		"path": mkMD,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export markers_md status=%d body=%s", resp.StatusCode, string(body))
	}
	mdBytes, err := os.ReadFile(mkMD)
	if err != nil {
		t.Fatal(err)
	}
	md := string(mdBytes)
	// Raw az = -20° swapped (+180°) => +160°. Compass = (100 - 160) mod 360 = 300.0°.
	if !strings.Contains(md, "Mic Az (°)") || !strings.Contains(md, "Eff Az (°)") ||
		!strings.Contains(md, "-20.0") || !strings.Contains(md, "+160.0") || !strings.Contains(md, "300.0") ||
		!strings.Contains(md, "800.00–820.00") || !strings.Contains(md, "06:37:54–06:38:14") {
		t.Fatalf("unexpected markers.md content:\n%s", md)
	}

	// 5. track_csv writes explicit az_mic_deg, az_eff_deg and honours track_rows (S4, S5, C3).
	trCSV := filepath.Join(outDir, "track.csv")
	resp, body = postJSON(t, ts.URL+"/api/export", map[string]any{
		"kind": "track_csv",
		"path": trCSV,
		"track_rows": []map[string]any{
			{"t": 1.25, "f0": 820, "az": 0, "el": 5, "score": 0.9, "direct": 0.85},
			{"t": 1.50, "f0": 840, "az": -180, "el": 6, "score": 0.8, "direct": 0.8},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export track_csv status=%d body=%s", resp.StatusCode, string(body))
	}
	csvFile, err := os.Open(trCSV)
	if err != nil {
		t.Fatal(err)
	}
	recs, err := csv.NewReader(csvFile).ReadAll()
	_ = csvFile.Close()
	if err != nil || len(recs) != 3 || recs[0][2] != "az_mic_deg" || recs[0][3] != "az_eff_deg" {
		t.Fatalf("unexpected CSV records: %v err=%v", recs, err)
	}
	// SwapFrontBack is true: raw 0 -> eff +180.00 (matches JS wrapAz180), raw -180 -> mic 180.00, eff 0.00.
	if recs[1][2] != "0.00" || recs[1][3] != "180.00" || recs[2][2] != "180.00" || recs[2][3] != "0.00" {
		t.Fatalf("unexpected wrap/swap azimuths in CSV: %v", recs[1:])
	}

	// 6. beam_wav writes valid playable WAV, and past-EOF start returns 400 (C8).
	beamWAV := filepath.Join(outDir, "beam.wav")
	resp, body = postJSON(t, ts.URL+"/api/export", map[string]any{
		"kind": "beam_wav",
		"path": beamWAV,
		"beam": map[string]any{"t0": 0, "t1": 1.5, "mode": "beam", "az": 30, "el": 10},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export beam_wav status=%d body=%s", resp.StatusCode, string(body))
	}
	rOut, err := ambi.Open(beamWAV)
	if err != nil {
		t.Fatalf("open exported WAV: %v", err)
	}
	infoOut := rOut.Info()
	_ = rOut.Close()
	if infoOut.Channels != 1 || infoOut.Frames != 72000 {
		t.Fatalf("exported WAV info = %+v, want 1 ch 72000 frames", infoOut)
	}
	resp, _ = postJSON(t, ts.URL+"/api/export", map[string]any{
		"kind": "beam_wav",
		"path": filepath.Join(outDir, "past_eof.wav"),
		"beam": map[string]any{"t0": 9999, "t1": 10005, "mode": "beam", "az": 0, "el": 0},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("past-EOF beam_wav status = %d, want 400", resp.StatusCode)
	}
}

func TestMarkersSessionGuardAndPartialPut(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	recA := copyFixture(t, dir, "a.wav")
	recB := copyFixture(t, dir, "b.wav")

	srv, ts := newTestServer(t)
	sessA, err := srv.Open(recA, "")
	if err != nil {
		t.Fatal(err)
	}

	// Missing session_id must fail with 400 (M1).
	reqNoSess, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/markers",
		strings.NewReader(`{"version":1,"markers":[{"id":"m1","time_s":1,"label":"A"}]}`))
	reqNoSess.Header.Set("Content-Type", "application/json")
	respNoSess, err := http.DefaultClient.Do(reqNoSess)
	if err != nil {
		t.Fatal(err)
	}
	_ = respNoSess.Body.Close()
	if respNoSess.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT without session_id status = %d, want 400", respNoSess.StatusCode)
	}

	// Save marker on A with A's session_id.
	putA := func(body string) *http.Response {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/markers", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	r1 := putA(`{"session_id":"` + sessA.SessionID + `","version":1,"markers":[{"id":"m1","time_s":2,"label":"A1"}]}`)
	_ = r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("PUT A status = %d, want 200", r1.StatusCode)
	}

	// Settings-only partial PUT preserves existing markers (M1).
	r2 := putA(`{"session_id":"` + sessA.SessionID + `","version":1,"settings":{"clock_start":"06:24:34"}}`)
	body2, _ := io.ReadAll(r2.Body)
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("partial PUT status = %d body=%s", r2.StatusCode, string(body2))
	}
	var saved cache.MarkersData
	if err := json.Unmarshal(body2, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Markers) != 1 || saved.Markers[0].Label != "A1" || saved.Settings.ClockStart != "06:24:34" {
		t.Fatalf("partial PUT did not preserve markers: %+v", saved)
	}

	// Switch to recording B; stale PUT with sessA.SessionID must return 409 and NOT touch B.
	sessB, err := srv.Open(recB, "")
	if err != nil {
		t.Fatal(err)
	}
	rStale := putA(`{"session_id":"` + sessA.SessionID + `","version":1,"markers":[{"id":"m9","time_s":3,"label":"WRONG"}]}`)
	_ = rStale.Body.Close()
	if rStale.StatusCode != http.StatusConflict {
		t.Fatalf("cross-session PUT status = %d, want 409", rStale.StatusCode)
	}
	bMarkers, err := (cache.Folder{Dir: sessB.Cache.Dir}).LoadMarkers()
	if err != nil {
		t.Fatal(err)
	}
	if len(bMarkers.Markers) != 0 {
		t.Fatalf("stale PUT polluted recording B markers: %+v", bMarkers.Markers)
	}
}

func TestPresenceZeroParamsAndOffRowsOmitBearing(t *testing.T) {
	t.Parallel()
	wav := copyFixture(t, t.TempDir(), "rec.wav")
	srv, ts := newTestServer(t)
	fileResp, err := srv.Open(wav, "")
	if err != nil {
		t.Fatal(err)
	}

	// Explicit 0 for guard_hz and merge_gap_s must be preserved (S11).
	resp, body := postJSON(t, ts.URL+"/api/presence", map[string]any{
		"session_id":     fileResp.SessionID,
		"center_hz":      1880,
		"guard_hz":       0,
		"merge_gap_s":    0,
		"min_duration_s": 1,
		"threshold_db":   55,
		"from_s":         0,
		"to_s":           4,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/presence status=%d body=%s", resp.StatusCode, string(body))
	}
	var raw struct {
		Params ambi.PresenceParams `json:"params"`
		Rows   []map[string]any    `json:"rows"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if raw.Params.GuardHz != 0 || raw.Params.MergeGapS != 0 || raw.Params.MinDurationS != 1 {
		t.Fatalf("explicit 0/1 presence params overwritten: %+v", raw.Params)
	}
	for i, row := range raw.Rows {
		if on, _ := row["on"].(bool); !on {
			if _, ok := row["az_deg"]; ok {
				t.Fatalf("off row %d should omit az_deg, got %v", i, row)
			}
			if _, ok := row["el_deg"]; ok {
				t.Fatalf("off row %d should omit el_deg, got %v", i, row)
			}
			if _, ok := row["direct"]; ok {
				t.Fatalf("off row %d should omit direct, got %v", i, row)
			}
		}
	}

	// Invalid min_duration_s=0 and merge_gap_s=-1 return 400 (S10, S11).
	resp, _ = postJSON(t, ts.URL+"/api/presence", map[string]any{"center_hz": 1880, "min_duration_s": 0})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("min_duration_s=0 status=%d, want 400", resp.StatusCode)
	}
	resp, _ = postJSON(t, ts.URL+"/api/presence", map[string]any{"center_hz": 1880, "merge_gap_s": -1})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("merge_gap_s=-1 status=%d, want 400", resp.StatusCode)
	}
}

func TestSpecCacheInvalidatesOnStaleFingerprint(t *testing.T) {
	t.Parallel()
	wav := copyFixture(t, t.TempDir(), "rec.wav")
	specDir := filepath.Join(wav+".ambix", "spec")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed a stale v0 range.json (without layout/geometry key) and bogus PNG.
	if err := os.WriteFile(filepath.Join(specDir, "range.json"), []byte(`{"fingerprint":"old-key","range":{"min_db":-90,"max_db":-30}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(specDir, "z0_0.png"), []byte("not-a-png"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, ts := newTestServer(t)
	fileResp, err := srv.Open(wav, "")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/api/spec/0/0.png?session_id="+fileResp.SessionID, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/spec/0/0.png status=%d body=%s", resp.StatusCode, string(body))
	}
	if _, err := png.Decode(bytes.NewReader(body)); err != nil {
		t.Fatalf("expected regenerated valid PNG after stale cache invalidation, got err=%v", err)
	}
}
