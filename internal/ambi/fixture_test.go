package ambi

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	fixtureWAV    = "../../fixtures/circles_pack2_797s_25s.wav"
	fixtureHeader = "../../fixtures/original_header_32k.bin"
	referenceCSV  = "testdata/fixture_points_reference.csv"
)

// update rewrites the golden CSV from the current package:
//
//	go test ./internal/ambi -run TestFixtureMatchesReference -update
//
// Only after a deliberate change to the maths, with the reason on the card.
var update = flag.Bool("update", false, "rewrite testdata/fixture_points_reference.csv from the current package")

// fixturePoints is the fixture analysed at default parameters, built once per
// test process and shared. Nothing may modify the slice.
var fixturePoints = sync.OnceValues(func() ([]Point, error) {
	r, err := Open(fixtureWAV)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	i := r.Info()
	l, err := i.Layout()
	if err != nil {
		return nil, err
	}
	return Analyse(context.Background(), r, l, DefaultParams(i.SampleRate))
})

func mustFixturePoints(t *testing.T) []Point {
	t.Helper()
	pts, err := fixturePoints()
	if err != nil {
		t.Fatal(err)
	}
	return pts
}

// With exact medians at the reference's 600 to 5600 Hz band, the streaming
// passes must give the reference package's points exactly, whatever the chunk
// size: chunk joins drop and double nothing (card R2.1). The CSV was written
// by examples/go's Analyse (card R0.2). If this fails after a deliberate
// change to the maths, say why in the card and regenerate it.
func TestFixtureMatchesReference(t *testing.T) {
	t.Parallel()
	ref := readReference(t)
	for _, chunk := range []int{0, 1, 2, 7, 100} { // 0: the default, 600 frames, one chunk for the fixture
		t.Run(fmt.Sprintf("chunk %d", chunk), func(t *testing.T) {
			t.Parallel()
			pts := exactPoints(t, chunk)
			if *update && chunk == 0 {
				writeReference(t, pts)
			}
			if len(pts) != len(ref) {
				t.Fatalf("%d points, reference has %d", len(pts), len(ref))
			}
			for i := range pts {
				if pts[i] != ref[i] {
					t.Fatalf("point %d differs:\n got %+v\nwant %+v", i, pts[i], ref[i])
				}
			}
		})
	}
}

func writeReference(t *testing.T, pts []Point) {
	t.Helper()
	f32 := func(v float32) string { return strconv.FormatFloat(float64(v), 'g', -1, 32) }
	var b strings.Builder
	b.WriteString("# Points: ambi.Analyse at DefaultParams on fixtures/circles_pack2_797s_25s.wav.\n")
	b.WriteString("# Regenerate: go test ./internal/ambi -run TestFixtureMatchesReference -update\n")
	b.WriteString("# t,freq,x,y,z,level_db,snr_db,direct\n")
	for _, p := range pts {
		fmt.Fprintf(&b, "%s,%s,%s,%s,%s,%s,%s,%s\n", strconv.FormatFloat(p.T, 'g', -1, 64),
			f32(p.Freq), f32(p.X), f32(p.Y), f32(p.Z), f32(p.LevelDB), f32(p.SNRdB), f32(p.Direct))
	}
	if err := os.WriteFile(referenceCSV, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readReference(t *testing.T) []Point {
	t.Helper()
	f, err := os.Open(referenceCSV)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var ref []Point
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "#") {
			continue
		}
		v := strings.Split(sc.Text(), ",")
		if len(v) != 8 {
			t.Fatalf("bad reference line %q", sc.Text())
		}
		tm, err := strconv.ParseFloat(v[0], 64)
		if err != nil {
			t.Fatal(err)
		}
		var g [7]float32
		for k := range g {
			x, err := strconv.ParseFloat(v[k+1], 32)
			if err != nil {
				t.Fatal(err)
			}
			g[k] = float32(x)
		}
		ref = append(ref, Point{T: tm, Freq: g[0], X: g[1], Y: g[2], Z: g[3], LevelDB: g[4], SNRdB: g[5], Direct: g[6]})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return ref
}

// The half-second bearings in fixtures/README.md, 900 to 2200 Hz, which
// were printed by examples/go's cmd/doa and rounded to the degree.
func TestFixtureBearingsMatchTheReadme(t *testing.T) {
	t.Parallel()
	pts := mustFixturePoints(t)
	want := []struct{ t, az, el float64 }{
		{7.0, -111, 17}, {7.5, -83, 5}, {8.0, -60, 3}, {8.5, -41, -3}, {9.0, -27, 4}, {9.5, 34, 6},
		{10.0, 100, 7}, {10.5, 157, 4}, {11.0, -153, 10}, {12.0, -102, 3}, {13.0, -84, 10},
		{13.5, -69, 28}, {14.0, -61, 63}, {14.5, -83, 34}, {19.0, -156, 12}, {20.0, -88, 15},
	}
	for _, w := range want {
		az, el, _, n := MeanBearing(pts, w.t, w.t+0.5, 900, 2200)
		if n == 0 || math.Abs(angDiff(az, w.az)) > 0.5 || math.Abs(el-w.el) > 0.5 {
			t.Errorf("t %.1f: az %+.1f el %+.1f (n %d), README says az %+.0f el %+.0f", w.t, az, el, n, w.az, w.el)
		}
	}
}

// In the fixture the quad passes almost straight overhead at about 14.1 to
// 14.3 s.
func TestFixtureOverheadPass(t *testing.T) {
	t.Parallel()
	var high int
	for _, p := range mustFixturePoints(t) {
		if p.T > 13.8 && p.T < 14.6 && p.Freq > 700 && p.Freq < 2600 {
			if _, el := AzEl(float64(p.X), float64(p.Y), float64(p.Z)); el > 50 {
				high++
			}
		}
	}
	if high == 0 {
		t.Errorf("expected points above 50 degrees elevation near 14.2 s (the overhead pass)")
	}
}

func TestFixtureFormat(t *testing.T) {
	t.Parallel()
	r, err := Open(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	i := r.Info()
	if i.SampleRate != 48000 || i.Channels != 4 || i.BitsPerSample != 24 || !i.IsAFormat() || len(i.Problems) > 0 {
		t.Fatalf("unexpected format %+v", i)
	}
}

// The untouched first 32 KB of the full recording. Its sizes still describe
// the 1.28 GB file, so this also tests the "data size runs past the end of
// the file" clamp. Note the PAD chunk between fmt and data.
func TestHeaderOfOriginal(t *testing.T) {
	t.Parallel()
	r, err := Open(fixtureHeader)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	i := r.Info()
	l, err := i.Layout()
	if err != nil || l.ID != "h3vr-a-upright" || l.From != "bext and iXML" || !i.IsAFormat() ||
		i.MicPosition != "Upright" || i.RecMode != "Ambisonics A" {
		t.Errorf("layout %+v (%v), mode %q, mic %q", l, err, i.RecMode, i.MicPosition)
	}
	if i.DataOffset != 32768 {
		t.Errorf("data offset %d, want 32768", i.DataOffset)
	}
	if i.Date != "2026-12-06" || i.Time != "07:07:35" || i.TimeReference != 1231440000 {
		t.Errorf("bext clock %q %q %d", i.Date, i.Time, i.TimeReference)
	}
	// The 1.28 GB data size is read as the nothing actually there, and said.
	if len(i.Problems) != 1 || i.Problems[0].Chunk != "data" || !strings.Contains(i.Problems[0].What, "1284238848") {
		t.Errorf("problems %v, want the one about the data size", i.Problems)
	}
	if i.Frames != 0 {
		t.Errorf("frames %d, want 0: the header fixture holds no samples", i.Frames)
	}
}
