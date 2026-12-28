package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

func newTestSpikeServer(t *testing.T) *spikeServer {
	t.Helper()
	path := filepath.Join("..", "..", "fixtures", "circles_pack2_797s_25s.wav")
	r, err := ambi.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	info := r.Info()
	layout, err := info.Layout()
	if err != nil {
		t.Fatal(err)
	}
	gainDB, err := ambi.EstimateAutoGain(t.Context(), r, layout, ambi.AutoGainParams{
		HighpassHz: 150,
		Percentile: 99.9,
		LimitDBFS:  -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &spikeServer{
		filePath: path,
		reader:   r,
		info:     info,
		layout:   layout,
		gainDB:   gainDB,
		durS:     float64(info.Frames) / float64(info.SampleRate),
	}
}

func TestSpikeEndpointsAndAdjacentChunkJoin(t *testing.T) {
	t.Parallel()
	s := newTestSpikeServer(t)
	ts := httptest.NewServer(s.routes())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	var gotInfo map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&gotInfo); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || gotInfo["sample_rate"] != float64(48000) {
		t.Fatalf("info status=%d body=%v", resp.StatusCode, gotInfo)
	}

	getWAV := func(url string) []byte {
		t.Helper()
		res, err := http.Get(ts.URL + url)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", url, res.StatusCode)
		}
		var buf bytes.Buffer
		if _, err := buf.ReadFrom(res.Body); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	full := getWAV("/api/audio?start=0&dur=4&mode=omni")
	partA := getWAV("/api/audio?start=0&dur=2&mode=omni")
	partB := getWAV("/api/audio?start=2&dur=2&mode=omni")
	// Strip 44-byte RIFF headers and verify exact PCM payload concatenation.
	joined := append(append([]byte(nil), partA[44:]...), partB[44:]...)
	if !bytes.Equal(joined, full[44:]) {
		t.Fatalf("HTTP chunk PCM payload [0..2]+[2..4] (%d B) != [0..4] (%d B)", len(joined), len(full)-44)
	}

	// Beam chunks with non-block-aligned split join sample-exactly too (R4.2).
	beamFull := getWAV("/api/audio?start=7.5&dur=1.5&mode=beam&az=-60&el=3&pattern=0.5")
	beamA := getWAV("/api/audio?start=7.5&dur=0.5&mode=beam&az=-60&el=3&pattern=0.5")
	beamB := getWAV("/api/audio?start=8.0&dur=1.0&mode=beam&az=-60&el=3&pattern=0.5")
	beamJoined := append(append([]byte(nil), beamA[44:]...), beamB[44:]...)
	if !bytes.Equal(beamJoined, beamFull[44:]) {
		t.Fatalf("HTTP beam chunk PCM payload [7.5..8.0]+[8.0..9.0] != [7.5..9.0]")
	}

	badResp, err := http.Get(ts.URL + "/api/audio?start=0&dur=1&mode=beam&el=95")
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("el=95 status=%d, want 400", badResp.StatusCode)
	}
}
