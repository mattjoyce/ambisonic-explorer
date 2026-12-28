package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

func writeFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func mustLoad(t *testing.T, o Options) Loaded {
	t.Helper()
	l, err := Load(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func wantLoadError(t *testing.T, o Options, mentions ...string) {
	t.Helper()
	_, err := Load(context.Background(), o)
	if err == nil {
		t.Fatalf("want an error mentioning %q, got none", mentions)
	}
	for _, m := range mentions {
		if !strings.Contains(err.Error(), m) {
			t.Errorf("error %q does not mention %q", err, m)
		}
	}
}

// The defaults are the numbers in SPEC.md 5.3, 5.4 and 5.6 and NOTES.md
// "Numbers worth keeping", and give the analysis the golden points were
// made with.
func TestDefaultsAreTheSpecsNumbers(t *testing.T) {
	t.Parallel()
	c := mustLoad(t, Options{CacheDir: "/cache"}).Config
	want := Config{
		Analysis: Analysis{FLoHz: 600, FHiHz: 12000, SNRdB: 10, MinDirect: 0.7, Top: 12, FrameRateHz: 10,
			FFTSizeAt48k: 4096, Median: "file", MedianStride: 5, MedianWindowS: 60},
		Tracker: Tracker{F0LoHz: 700, F0HiHz: 2600, Threshold: 3.4, MinDirect: 0.35},
		Audio:   Audio{HighpassHz: 150, AutoGainPercentile: 99.9, LimitDBFS: -1},
		Server:  Server{Port: 0, OpenBrowser: true},
		Cache:   Cache{FallbackDir: "/cache"},
	}
	if c != want {
		t.Errorf("defaults\n%+v\nwant\n%+v", c, want)
	}
	for _, rate := range []int{48000, 44100, 96000, 32000} {
		if got, ref := c.Analysis.Params(rate), ambi.DefaultParams(rate); got != ref {
			t.Errorf("%d Hz: analysis params %+v, the reference's %+v", rate, got, ref)
		}
		gotT, err := c.Tracker.Params(rate)
		if err != nil {
			t.Fatalf("%d Hz: tracker params: %v", rate, err)
		}
		refT := ambi.DefaultTrackParams(rate)
		if gotT.N != refT.N || gotT.Hop != refT.Hop || gotT.F0Lo != refT.F0Lo ||
			gotT.F0Hi != refT.F0Hi || gotT.Threshold != refT.Threshold ||
			gotT.MinDirect != refT.MinDirect || len(gotT.Exclude) != 0 {
			t.Errorf("%d Hz: tracker params %+v, the reference's %+v", rate, gotT, refT)
		}
	}
	if got, ref := c.Audio.RenderParams(), ambi.DefaultRenderParams(); got != ref {
		t.Errorf("render params %+v, the reference's %+v", got, ref)
	}
	win := c.Analysis
	win.Median, win.MedianWindowS = "window", 30
	if got := win.Params(48000).MedianWindowS; got != 30 {
		t.Errorf("window mode: MedianWindowS %v, want 30", got)
	}
}

// Each layer sets one value, and the report names the layer it came from.
// The same key set in every layer takes the top one.
func TestEachLayerIsNamed(t *testing.T) {
	t.Parallel()
	file := writeFile(t, "analysis:\n  snr_db: 12\n  top: 20\n")
	l := mustLoad(t, Options{
		File:    file,
		Environ: []string{"AMBIX_SERVER_OPEN_BROWSER=false", "AMBIX_ANALYSIS_TOP=30", "HOME=/x"},
		Sets:    []string{"analysis.top=40", "tracker.exclude_hz=1850-1910"},
	})
	from := map[string]string{}
	for _, s := range l.Settings() {
		from[s.Key] = s.Value + " " + s.From
	}
	want := map[string]string{
		"analysis.min_direct": "0.7 default",
		"analysis.snr_db":     "12 file " + file + ":2",
		"server.open_browser": "false env AMBIX_SERVER_OPEN_BROWSER",
		"analysis.top":        "40 --set analysis.top=40",
		"tracker.exclude_hz":  `"1850-1910" --set tracker.exclude_hz=1850-1910`,
	}
	for k, w := range want {
		if from[k] != w {
			t.Errorf("%s: %q, want %q", k, from[k], w)
		}
	}
	if c := l.Config; c.Analysis.Top != 40 || c.Analysis.SNRdB != 12 || c.Server.OpenBrowser {
		t.Errorf("config %+v", c)
	}
	if r := l.Report(); !strings.Contains(r, "config file: "+file) || !strings.Contains(r, "env AMBIX_SERVER_OPEN_BROWSER") {
		t.Errorf("report:\n%s", r)
	}
}

func TestMistakesSayWhereAndWhat(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		o        Options
		mentions []string
	}{
		{"typo'd key in the file", Options{File: writeFile(t, "analysis:\n  snr_db: 12\n  topp: 3\n")},
			[]string{"config.yaml", ":3", "topp", "ambix config"}},
		{"wrong type in the file", Options{File: writeFile(t, "analysis:\n  snr_db: loud\n")},
			[]string{"config.yaml", ":2", "snr_db"}},
		{"named file missing", Options{File: "/nonexistent/ambix.yaml", FileRequired: true},
			[]string{"/nonexistent/ambix.yaml"}},
		{"unknown AMBIX_ variable", Options{Environ: []string{"AMBIX_ANALYSIS_SNR=3", "AMBIX_PORT=1"}},
			[]string{"AMBIX_ANALYSIS_SNR, AMBIX_PORT", "names no setting"}},
		{"bad env value", Options{Environ: []string{"AMBIX_ANALYSIS_TOP=many"}},
			[]string{"AMBIX_ANALYSIS_TOP"}},
		{"unknown --set key", Options{Sets: []string{"analysis.snr=3"}}, []string{"analysis.snr", "analysis.snr_db"}},
		{"--set without =", Options{Sets: []string{"analysis.top"}}, []string{"section.key=value"}},
		{"--set bad bool", Options{Sets: []string{"server.open_browser=yes"}}, []string{"true or false"}},
		{"out of range", Options{Sets: []string{"analysis.min_direct=1.5", "server.port=70000"}},
			[]string{"analysis.min_direct is 1.5", "server.port is 70000"}},
		{"FFT size", Options{Sets: []string{"analysis.fft_size_at_48k=3000"}}, []string{"power of two"}},
		{"median stride", Options{Sets: []string{"analysis.median_stride=0"}}, []string{"analysis.median_stride is 0"}},
		{"median mode", Options{Sets: []string{"analysis.median=mean"}}, []string{`"file" or "window"`}},
		{"median window", Options{Sets: []string{"analysis.median_window_s=0"}}, []string{"analysis.median_window_s is 0"}},
		{"median window too wide", Options{Sets: []string{"analysis.median_window_s=600"}}, []string{"analysis.median_window_s is 600", "300"}},
		{"exclude range", Options{Sets: []string{"tracker.exclude_hz=1900-1850"}}, []string{"lo-hi"}},
		{"empty band", Options{Sets: []string{"analysis.f_lo_hz=12000"}}, []string{"f_lo_hz < f_hi_hz"}},
		// Astra's R1 review: null decoded to 0 or false, NaN and Inf passed.
		{"null number", Options{File: writeFile(t, "analysis:\n  snr_db: null\n")},
			[]string{"analysis.snr_db is null", "config.yaml:2"}},
		{"null bool", Options{File: writeFile(t, "server:\n  open_browser: null\n")}, []string{"server.open_browser is null"}},
		{"section replaced by a number", Options{File: writeFile(t, "analysis: 3\n")}, []string{"config.yaml:1", "(/analysis)", "ambix config"}},
		{"NaN range", Options{Sets: []string{"tracker.exclude_hz=NaN-1900"}}, []string{"lo-hi"}},
		{"infinite range", Options{Environ: []string{"AMBIX_TRACKER_EXCLUDE_HZ=1850-+Inf"}}, []string{"lo-hi"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			wantLoadError(t, c.o, c.mentions...)
		})
	}
}

// The default config file may be absent; defaults apply and the report says
// no file was read.
func TestMissingDefaultFileIsFine(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	l := mustLoad(t, Options{File: path})
	if l.File != "" || !strings.HasPrefix(l.Report(), "config file: none at "+path) {
		t.Errorf("file %q, report:\n%s", l.File, l.Report())
	}
}

func TestExcludesParse(t *testing.T) {
	t.Parallel()
	got, err := Tracker{ExcludeHz: " 1850-1910, 3700 - 3800 ,"}.Excludes()
	if err != nil || len(got) != 2 || got[0] != (Range{Lo: 1850, Hi: 1910}) || got[1] != (Range{Lo: 3700, Hi: 3800}) {
		t.Errorf("got %v, %v", got, err)
	}
}
