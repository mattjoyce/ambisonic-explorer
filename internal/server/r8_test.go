package server_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

// writeBFormatWAV writes a 4-channel 16-bit PCM WAV with a synthetic plane wave
// at (azDeg, elDeg) in AmbiX (W, Y, Z, X; SN3D) or FuMa (W, X, Y, Z; W/sqrt(2)).
// When withBext is true, it embeds a bext description matching a Zoom H3-VR
// B-format recording; when false, the file has no layout metadata (requires
// --layout).
func writeBFormatWAV(t *testing.T, dir, name, format string, withBext bool, azDeg, elDeg float64, secs int) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const sr = 48000
	nFrames := sr * secs
	ux, uy, uz := ambi.Unit(azDeg, elDeg)

	pcm := make([]byte, nFrames*4*2)
	for i := range nFrames {
		ts := float64(i) / float64(sr)
		sig := 0.22*math.Sin(2*math.Pi*1200*ts) + 0.12*math.Sin(2*math.Pi*1880*ts)
		noise := 0.0003 * math.Sin(2*math.Pi*float64(i)*0.1731+float64(i%11)*0.5)
		var ch [4]float32
		if format == ambi.FormatAmbiX {
			ch = [4]float32{
				float32(sig + noise),
				float32(sig*uy - noise*0.4),
				float32(sig*uz + noise*0.3),
				float32(sig*ux - noise*0.6),
			}
		} else {
			ch = [4]float32{
				float32((sig + noise) / math.Sqrt2),
				float32(sig*ux - noise*0.6),
				float32(sig*uy - noise*0.4),
				float32(sig*uz + noise*0.3),
			}
		}
		for c := range 4 {
			v := max(-32767, min(32767, int(math.Round(float64(ch[c])*32767))))
			binary.LittleEndian.PutUint16(pcm[(i*4+c)*2:], uint16(int16(v)))
		}
	}

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	buf.WriteString("WAVE")

	if withBext {
		desc := "zSPEED=48000\r\nzTRK1=W\r\nzTRK2=Y\r\nzTRK3=Z\r\nzTRK4=X\r\n"
		history := "A=PCM,F=48000,W=16,M=multi,T=ZOOM H3-VR;Rec Mode=Ambisonics B (AmbiX);Mic Position=Upright;\r\n"
		if format == ambi.FormatFuMa {
			desc = "zSPEED=48000\r\nzTRK1=W\r\nzTRK2=X\r\nzTRK3=Y\r\nzTRK4=Z\r\n"
			history = "A=PCM,F=48000,W=16,M=multi,T=ZOOM H3-VR;Rec Mode=Ambisonics B (FuMa);Mic Position=Upright;\r\n"
		}
		bext := make([]byte, 602+len(history))
		copy(bext[:256], desc)
		copy(bext[256:288], "ZOOM H3-VR")
		copy(bext[602:], history)
		buf.WriteString("bext")
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(bext)))
		buf.Write(bext)
		if len(bext)%2 != 0 {
			buf.WriteByte(0)
		}
	}

	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(4))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr*4*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(4*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))

	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pcm)))
	buf.Write(pcm)

	raw := buf.Bytes()
	binary.LittleEndian.PutUint32(raw[4:8], uint32(len(raw)-8))
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestBFormatAndSpacesEndToEnd exercises AmbiX (declared and --layout) and FuMa
// (--layout) through the HTTP API, including paths with spaces in directory and
// file names.
func TestBFormatAndSpacesEndToEnd(t *testing.T) {
	t.Parallel()
	const wantAz, wantEl = 50.0, 20.0
	baseDir := filepath.Join(t.TempDir(), "field recordings 2026", "park session")

	cases := []struct {
		name     string
		file     string
		format   string
		withBext bool
		layoutID string
		wantID   string
	}{
		{"ambix-declared", "clip ambix declared.wav", ambi.FormatAmbiX, true, "", "ambix"},
		{"ambix-by-hand", "clip ambix plain.wav", ambi.FormatAmbiX, false, "ambix", "ambix"},
		{"fuma-by-hand", "clip fuma plain.wav", ambi.FormatFuMa, false, "fuma", "fuma"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wavPath := writeBFormatWAV(t, baseDir, tc.file, tc.format, tc.withBext, wantAz, wantEl, 3)
			_, ts := newTestServer(t)

			resp, body := postJSON(t, ts.URL+"/api/open", map[string]any{
				"path":   wavPath,
				"layout": tc.layoutID,
			})
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("POST /api/open status=%d body=%s", resp.StatusCode, string(body))
			}
			var opened struct {
				SessionID string `json:"session_id"`
				Layout    struct {
					ID     string `json:"id"`
					Format string `json:"format"`
				} `json:"layout"`
			}
			if err := json.Unmarshal(body, &opened); err != nil {
				t.Fatal(err)
			}
			if opened.Layout.ID != tc.wantID || opened.Layout.Format != tc.format {
				t.Fatalf("opened layout = %+v, want id=%q format=%q", opened.Layout, tc.wantID, tc.format)
			}

			// /api/audio should stream a valid mono WAV.
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
				ts.URL+"/api/audio?session_id="+opened.SessionID+"&start=0&dur=1&mode=beam&az=50&el=20&pattern=0.5", nil)
			audioResp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			audioBody, _ := io.ReadAll(audioResp.Body)
			_ = audioResp.Body.Close()
			if audioResp.StatusCode != http.StatusOK || !bytes.HasPrefix(audioBody, []byte("RIFF")) {
				t.Fatalf("GET /api/audio status=%d len=%d", audioResp.StatusCode, len(audioBody))
			}

			// /api/spec/0/0.png should render a valid PNG.
			req, _ = http.NewRequestWithContext(t.Context(), http.MethodGet,
				ts.URL+"/api/spec/0/0.png?session_id="+opened.SessionID, nil)
			specResp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			specBody, _ := io.ReadAll(specResp.Body)
			_ = specResp.Body.Close()
			if specResp.StatusCode != http.StatusOK {
				t.Fatalf("GET /api/spec status=%d body=%s", specResp.StatusCode, string(specBody))
			}
			if _, err := png.Decode(bytes.NewReader(specBody)); err != nil {
				t.Fatalf("invalid spec PNG: %v", err)
			}

			// /api/presence should detect the 1880 Hz tone at the right bearing.
			presResp, presBody := postJSON(t, ts.URL+"/api/presence", map[string]any{
				"session_id":     opened.SessionID,
				"center_hz":      1880,
				"guard_hz":       20,
				"threshold_db":   10,
				"min_duration_s": 1,
				"from_s":         0,
				"to_s":           3,
			})
			if presResp.StatusCode != http.StatusOK {
				t.Fatalf("POST /api/presence status=%d body=%s", presResp.StatusCode, string(presBody))
			}
			var pres struct {
				Rows []struct {
					On    bool     `json:"on"`
					AzDeg *float64 `json:"az_deg"`
					ElDeg *float64 `json:"el_deg"`
				} `json:"rows"`
			}
			if err := json.Unmarshal(presBody, &pres); err != nil {
				t.Fatal(err)
			}
			onCount := 0
			for _, r := range pres.Rows {
				if !r.On {
					continue
				}
				onCount++
				if r.AzDeg == nil || r.ElDeg == nil {
					t.Fatalf("on row missing bearing: %+v", r)
				}
				if math.Abs(*r.AzDeg-wantAz) > 2 || math.Abs(*r.ElDeg-wantEl) > 2 {
					t.Errorf("presence bearing = (%.2f, %.2f), want (%.1f, %.1f)", *r.AzDeg, *r.ElDeg, wantAz, wantEl)
				}
			}
			if onCount == 0 {
				t.Fatalf("expected >=1 presence on row, got 0")
			}

			// Safe beam export to a path with spaces (existing parent dir).
			expDir := filepath.Join(baseDir, "exports out")
			if err := os.MkdirAll(expDir, 0o755); err != nil {
				t.Fatal(err)
			}
			outPath := filepath.Join(expDir, tc.name+" beam clip.wav")
			expResp, expBody := postJSON(t, ts.URL+"/api/export", map[string]any{
				"session_id": opened.SessionID,
				"kind":       "beam_wav",
				"path":       outPath,
				"beam": map[string]any{
					"t0":      0,
					"t1":      1,
					"mode":    "beam",
					"az":      wantAz,
					"el":      wantEl,
					"pattern": 0.5,
				},
			})
			if expResp.StatusCode != http.StatusOK {
				t.Fatalf("POST /api/export status=%d body=%s", expResp.StatusCode, string(expBody))
			}
			if fi, err := os.Stat(outPath); err != nil || fi.Size() < 1000 {
				t.Fatalf("expected exported WAV at %q: stat err=%v", outPath, err)
			}
			if !strings.Contains(string(expBody), filepath.Base(outPath)) {
				t.Errorf("export response did not echo filename: %s", string(expBody))
			}
		})
	}
}
