package live

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

func TestParseAVFoundationDevicesAndPick(t *testing.T) {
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
	dir := t.TempDir()
	outPath := filepath.Join(dir, "live_capture.wav")
	rec, err := NewWAVRecorder(outPath, 44100, false)
	if err != nil {
		t.Fatalf("NewWAVRecorder: %v", err)
	}
	// Refuse overwrite when force=false.
	if _, err := NewWAVRecorder(outPath, 44100, false); err == nil {
		t.Fatalf("expected error when file exists and force=false")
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
