package live

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

func TestParseAVFoundationDevicesAndPick(t *testing.T) {
	t.Parallel()
	sample := `[AVFoundation indev @ 0x8d1010140] AVFoundation video devices:
[AVFoundation indev @ 0x8d1010140] [0] FaceTime HD Camera
[AVFoundation indev @ 0x8d1010140] [1] Capture screen 0
[AVFoundation indev @ 0x8d1010140] AVFoundation audio devices:
[AVFoundation indev @ 0x8d1010140] [0] H3-VR
[AVFoundation indev @ 0x8d1010140] [1] MacBook Air Microphone
`
	devs := ParseAVFoundationAudioDevices(sample)
	if len(devs) != 2 {
		t.Fatalf("got %d devices, want 2: %+v", len(devs), devs)
	}
	if devs[0].Index != "0" || devs[0].Name != "H3-VR" {
		t.Fatalf("unexpected dev[0]: %+v", devs[0])
	}
	picked, err := PickDevice(devs, "")
	if err != nil || picked.Name != "H3-VR" {
		t.Fatalf("default pick = %+v, err=%v; want H3-VR", picked, err)
	}
	picked, err = PickDevice(devs, "1")
	if err != nil || picked.Name != "MacBook Air Microphone" {
		t.Fatalf("index pick = %+v, err=%v", picked, err)
	}
	if _, err := PickDevice(devs, "nonexistent"); err == nil {
		t.Fatalf("expected error for unknown device")
	}
}

func TestParseFFmpegStreamHeader(t *testing.T) {
	t.Parallel()
	sr, ch, _, ok := parseFFmpegStreamHeader("  Stream #0:0: Audio: pcm_f32le, 44100 Hz, 4.0, flt, 5644 kb/s")
	if !ok || sr != 44100 || ch != 4 {
		t.Fatalf("got (%d, %d, %v), want (44100, 4, true)", sr, ch, ok)
	}
	sr, ch, _, ok = parseFFmpegStreamHeader("  Stream #0:0: Audio: pcm_f32le, 48000 Hz, stereo, flt, 3072 kb/s")
	if !ok || sr != 48000 || ch != 2 {
		t.Fatalf("got (%d, %d, %v), want (48000, 2, true)", sr, ch, ok)
	}
}

func TestWAVRecorderRoundTripWithAmbiOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outPath := filepath.Join(dir, "live_capture.wav")
	rec, err := NewWAVRecorder(outPath, 44100)
	if err != nil {
		t.Fatalf("NewWAVRecorder: %v", err)
	}
	// Refuse overwrite when force=false.
	if _, err := NewWAVRecorder(outPath, 44100); err == nil {
		t.Fatalf("expected error when the file exists")
	}

	const nFrames = 1024
	pcm := make([]float32, nFrames*4)
	for i := range nFrames {
		pcm[i*4+0] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/44100))
		pcm[i*4+1] = -0.25
		pcm[i*4+2] = 0.75
		pcm[i*4+3] = 0.1
	}
	if err := rec.WriteFrames(pcm); err != nil {
		t.Fatalf("WriteFrames: %v", err)
	}
	gotPath, frames, totalBytes, err := rec.Close()
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	if gotPath != outPath || frames != nFrames || totalBytes != 44+nFrames*4*3 {
		t.Fatalf("Close stats = (%s, %d, %d)", gotPath, frames, totalBytes)
	}

	// Read back through ambi.Open to prove compatibility.
	r, err := ambi.Open(outPath)
	if err != nil {
		t.Fatalf("ambi.Open recorded WAV: %v", err)
	}
	defer func() { _ = r.Close() }()
	info := r.Info()
	if info.Channels != 4 || info.SampleRate != 44100 || info.BitsPerSample != 24 || info.Frames != nFrames {
		t.Fatalf("unexpected info: %+v", info)
	}
	readBack := make([]float32, nFrames*4)
	if err := r.ReadFrames(0, readBack); err != nil {
		t.Fatalf("ReadFrames: %v", err)
	}
	for i := range readBack {
		if math.Abs(float64(readBack[i]-pcm[i])) > 1e-5 {
			t.Fatalf("sample %d mismatch: got %v, want %v", i, readBack[i], pcm[i])
		}
	}
}

// ffmpeg ends its progress line with a carriage return. A reader that waits
// for a newline sees one endless line, gives up, and leaves the pipe to fill.
func TestStderrReaderSurvivesCarriageReturnsAndLongLines(t *testing.T) {
	t.Parallel()
	var in strings.Builder
	in.WriteString("Input #0, avfoundation\n")
	for range 3000 { // about 270 KiB of progress lines, none ending in a newline
		in.WriteString("size=  1024KiB time=00:00:05.46 bitrate=1536.0kbits/s speed=1x    \r")
	}
	in.WriteString(strings.Repeat("x", 100_000) + "\n")
	in.WriteString("[in#0] Error during demuxing: Input/output error\n")

	tail := &stderrTail{}
	n := 0
	readStderrLines(strings.NewReader(in.String()), func(line string) {
		n++
		tail.add(line)
	})
	if n != 3003 {
		t.Fatalf("read %d lines, want 3003", n)
	}
	if got := tail.String(); !strings.HasSuffix(got, "Error during demuxing: Input/output error") {
		t.Fatalf("the tail should end with ffmpeg's last words, got %q", got)
	}
}

func TestCaptureArgsSilenceProgressAndPickIgnoresConferencingDevice(t *testing.T) {
	t.Parallel()
	args := buildFFmpegCaptureArgs("darwin", Device{Index: "0", Name: "H3-VR"}, 0)
	if !slices.Contains(args, "-nostats") {
		t.Fatalf("capture args must pass -nostats, got %v", args)
	}
	devs := []Device{{Index: "0", Name: "MacBook Pro Microphone"}, {Index: "1", Name: "ZoomAudioDevice"}}
	if d, err := PickDevice(devs, ""); err == nil {
		t.Fatalf("auto-pick chose %q; a conferencing virtual device is not an ambisonic mic", d.Name)
	}
}

// A recording must be a valid WAV before Close, because the process may be
// killed, and a recorder must never replace a file that already exists.
func TestWAVRecorderIsValidBeforeCloseAndNeverOverwrites(t *testing.T) {
	t.Parallel()
	const sr = 8000
	path := filepath.Join(t.TempDir(), "rec.wav")
	rec, err := NewWAVRecorder(path, sr)
	if err != nil {
		t.Fatal(err)
	}
	block := make([]float32, 400*4)
	for i := range block {
		block[i] = 0.25
	}
	for range 50 { // 2.5 s: two header updates
		if err := rec.WriteFrames(block); err != nil {
			t.Fatal(err)
		}
	}
	r, err := ambi.Open(path) // not closed: this is the file a crash would leave
	if err != nil {
		t.Fatalf("opening the unfinished recording: %v", err)
	}
	info := r.Info()
	_ = r.Close()
	if info.Frames < 2*sr || len(info.Problems) != 0 {
		t.Fatalf("unfinished recording reads as %d frames with problems %v, want at least %d and none", info.Frames, info.Problems, 2*sr)
	}
	if _, err := NewWAVRecorder(path, sr); err == nil || !strings.Contains(err.Error(), "never overwrites") {
		t.Fatalf("a second recorder on the same path must be refused, got %v", err)
	}
	if _, _, _, err := rec.Close(); err != nil {
		t.Fatal(err)
	}
}
