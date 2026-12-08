package ambi

import (
	"flag"
	"fmt"
	"os"
	"reflect"
	"testing"
)

// recording is the full recording for benchmarks that need a large file. It
// is only read. Absent, those benchmarks run on the fixture alone.
var recording = flag.String("recording",
	"/Volumes/Projects/fpv/flights/2026-12-06-bark-huts-reserve/evidence/audio/261206_001.WAV",
	"a long recording for the read benchmarks (only read)")

// BenchmarkReadWindow reads a window of frames from the middle of a file.
// The window ends inside the file. Bytes per op must follow the window (2 s or 20 s), and be the same for the
// 25 s fixture and the 1.28 GB recording: a read never touches the rest of
// the file (card R1.1, GOTCHAS.md 9).
//
//	go test ./internal/ambi -run '^$' -bench ReadWindow -benchmem
func BenchmarkReadWindow(b *testing.B) {
	files := map[string]string{"fixture": fixtureWAV}
	if _, err := os.Stat(*recording); err == nil {
		files["recording"] = *recording
	}
	for name, path := range files {
		r, err := Open(path)
		if err != nil {
			b.Fatal(err)
		}
		i := r.Info()
		for _, secs := range []int{2, 20} {
			b.Run(fmt.Sprintf("%s/%ds", name, secs), func(b *testing.B) {
				dst := make([]float32, secs*i.SampleRate*i.Channels)
				start := min(i.Frames/2, i.Frames-int64(secs*i.SampleRate))
				b.ReportAllocs()
				b.SetBytes(int64(secs * i.SampleRate * i.BlockAlign))
				for b.Loop() {
					if err := r.ReadFrames(start, dst); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
		if err := r.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

// The full recording opens with the header the 32 KB fixture was cut from,
// and its data size, true this time, gives 37 minutes. Skipped when the
// recording is not on this machine.
func TestFullRecordingMatchesItsHeader(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat(*recording); err != nil {
		t.Skipf("no recording at %s", *recording)
	}
	full := mustOpen(t, *recording).Info()
	head := mustOpen(t, fixtureHeader).Info()
	if len(full.Problems) > 0 {
		t.Errorf("problems %v", full.Problems)
	}
	if len(head.Problems) != 1 {
		t.Errorf("header problems %v, want only the data size", head.Problems)
	}
	full.Frames, head.Frames, head.Problems = 0, 0, nil
	if !reflect.DeepEqual(full, head) {
		t.Errorf("the recording and its header disagree:\n%+v\n%+v", full, head)
	}
	if secs := float64(mustOpen(t, *recording).Info().Frames) / 48000; secs < 36*60 || secs > 38*60 {
		t.Errorf("%.0f s, want about 37 minutes", secs)
	}
}
