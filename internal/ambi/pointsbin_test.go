package ambi

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goldenPoints = "testdata/fixture_points.bin"

// writePoints writes pts in two calls, as chunks arrive, and returns the path.
func writePoints(t *testing.T, pts []Point) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "points.bin")
	w, err := CreatePoints(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][]Point{pts[:len(pts)/2], pts[len(pts)/2:]} {
		if err := w.Write(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if w.Clipped() != 0 || w.Count() != uint64(len(pts)) {
		t.Errorf("%d clipped, %d written of %d", w.Clipped(), w.Count(), len(pts))
	}
	return path
}

// The fixture's points.bin at default settings, pinned. After a deliberate
// change to the maths or the format, say why on the card and regenerate:
//
//	go test ./internal/ambi -run TestFixturePointsBin -update
func TestFixturePointsBin(t *testing.T) {
	t.Parallel()
	got, err := os.ReadFile(writePoints(t, mustFixturePoints(t)))
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(goldenPoints, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(goldenPoints)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("points.bin differs from %s (%d bytes against %d)", goldenPoints, len(got), len(want))
	}
}

// One record written out by hand from SPEC.md section 6, so the golden file
// cannot pin a wrong layout.
func TestPointsBinBytesAreTheSpecs(t *testing.T) {
	t.Parallel()
	got, err := os.ReadFile(writePoints(t, []Point{
		{T: 66.051, Freq: 1000.4, X: 1, Y: 0, Z: -1, LevelDB: PointLevelMinDB + 10, SNRdB: 12.5, Direct: 1}}))
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{'A', 'M', 'B', 'P', 1, 0, 12, 0, 1, 0, 0, 0, 0, 0, 0, 0,
		0x03, 0x02, 0x01, 0x00, 0xE8, 0x03, 127, 0, 0x81, 20, 50, 255}
	if !bytes.Equal(got, want) {
		t.Errorf("got  % x\nwant % x", got, want)
	}
}

// A round trip loses at most half a step in every field, and the direction
// turns by at most the angle half a step on all three axes makes: 0.39
// degrees.
func TestPointsBinRoundTrip(t *testing.T) {
	t.Parallel()
	pts := mustFixturePoints(t)
	back, err := ReadPoints(writePoints(t, pts), PointLevelMinDB)
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != len(pts) {
		t.Fatalf("%d points back of %d", len(back), len(pts))
	}
	const slack = 1e-5 // float32 rounding of the decoded value
	maxAngle := math.Asin(math.Sqrt(3)*0.5/127) * 180 / math.Pi
	var worst struct{ t, freq, level, snr, direct, angle float64 }
	for i, p := range pts {
		q := back[i]
		worst.t = max(worst.t, math.Abs(p.T-q.T))
		worst.freq = max(worst.freq, math.Abs(float64(p.Freq-q.Freq)))
		worst.level = max(worst.level, math.Abs(float64(p.LevelDB-q.LevelDB)))
		worst.snr = max(worst.snr, math.Abs(float64(p.SNRdB-q.SNRdB)))
		worst.direct = max(worst.direct, math.Abs(float64(p.Direct-q.Direct)))
		cx := float64(p.Y)*float64(q.Z) - float64(p.Z)*float64(q.Y)
		cy := float64(p.Z)*float64(q.X) - float64(p.X)*float64(q.Z)
		cz := float64(p.X)*float64(q.Y) - float64(p.Y)*float64(q.X)
		dot := float64(p.X)*float64(q.X) + float64(p.Y)*float64(q.Y) + float64(p.Z)*float64(q.Z)
		worst.angle = max(worst.angle, math.Atan2(math.Sqrt(cx*cx+cy*cy+cz*cz), dot)*180/math.Pi)
	}
	t.Logf("worst: %+v", worst)
	if worst.t > 0.0005+1e-9 || worst.freq > 0.5+slack || worst.level > levelStepDB/2+slack ||
		worst.snr > snrStepDB/2+slack || worst.direct > 0.5/255+slack || worst.angle > maxAngle+slack {
		t.Errorf("a field lost more than half a step: %+v", worst)
	}
}

// Levels and SNRs a byte cannot hold are written at the nearest end and
// counted, never wrapped round.
func TestPointsBinClips(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "points.bin")
	w, err := CreatePoints(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Write([]Point{{X: 1, LevelDB: -90, SNRdB: 100}, {X: 1, LevelDB: 200, SNRdB: 10}, {X: 1, SNRdB: 10}}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if w.Clipped() != 2 {
		t.Errorf("%d points clipped, want 2", w.Clipped())
	}
	pts, err := ReadPoints(path, PointLevelMinDB)
	if err != nil {
		t.Fatal(err)
	}
	if pts[0].LevelDB != -40 || pts[0].SNRdB != 63.75 || pts[1].LevelDB != 87.5 {
		t.Errorf("got %+v", pts)
	}
}

func TestPointsWriterRefuses(t *testing.T) {
	t.Parallel()
	nan := float32(math.NaN())
	for _, c := range []struct {
		name, mention string
		pts           []Point
	}{
		{"out of order", "time order", []Point{{T: 2}, {T: 1}}},
		{"not a number", "not a number", []Point{{X: nan}}},
		{"past 65535 Hz", "does not fit", []Point{{Freq: 70000}}},
		{"before the start", "does not fit", []Point{{T: -1}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "points.bin")
			if err := os.WriteFile(path, []byte("the last good run"), 0o600); err != nil {
				t.Fatal(err)
			}
			w, err := CreatePoints(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := w.Write(c.pts); err == nil || !strings.Contains(err.Error(), c.mention) {
				t.Errorf("want an error mentioning %q, got %v", c.mention, err)
			}
			w.Abort()
			left, err := os.ReadDir(filepath.Dir(path))
			if err != nil {
				t.Fatal(err)
			}
			if old, err := os.ReadFile(path); err != nil || string(old) != "the last good run" || len(left) != 1 {
				t.Errorf("after Abort: %q (%v), %d files; want the old file alone", old, err, len(left))
			}
		})
	}
}

func TestReadPointsRefusesDamage(t *testing.T) {
	t.Parallel()
	good, err := os.ReadFile(writePoints(t, []Point{{X: 1}, {X: 1, T: 1}}))
	if err != nil {
		t.Fatal(err)
	}
	edit := func(f func(b []byte) []byte) []byte { return f(bytes.Clone(good)) }
	for _, c := range []struct {
		name, mention string
		b             []byte
	}{
		{"empty", "too short", nil},
		{"another file", "not a points.bin", edit(func(b []byte) []byte { return append([]byte("RIFF"), b[4:]...) })},
		{"later version", "version 2", edit(func(b []byte) []byte { b[4] = 2; return b })},
		{"cut short", "counts 2 points", edit(func(b []byte) []byte { return b[:len(b)-1] })},
		{"a record missing", "counts 2 points", edit(func(b []byte) []byte { return b[:len(b)-pointsRecordSize] })},
		{"huge count", "but 24 bytes", edit(func(b []byte) []byte { binary.LittleEndian.PutUint64(b[8:], 1<<62); return b })},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "points.bin")
			if err := os.WriteFile(path, c.b, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadPoints(path, PointLevelMinDB); err == nil || !strings.Contains(err.Error(), c.mention) {
				t.Errorf("want an error mentioning %q, got %v", c.mention, err)
			}
		})
	}
}
