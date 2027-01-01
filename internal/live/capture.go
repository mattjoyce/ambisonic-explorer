// Package live provides 4-channel real-time audio capture sources (via ffmpeg
// or a looping WAV fixture for testing/demos) and a 4-channel WAV recorder.
// It uses zero cgo so ambix keeps cross-compiling cleanly.
package live

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

// Source streams interleaved 4-channel float32 PCM frames.
type Source interface {
	// ReadFrames fills dst (length must be a multiple of 4) with up to
	// len(dst)/4 interleaved 4-channel frames. It returns the number of
	// 4-channel frames read.
	ReadFrames(dst []float32) (int, error)
	SampleRate() int
	DeviceName() string
	Close() error
}

// Device describes an OS audio input device discovered by ffmpeg.
type Device struct {
	Index string `json:"index"`
	Name  string `json:"name"`
}

var (
	avfDeviceRe  = regexp.MustCompile(`\[(\d+)\]\s+(.+)$`)
	dshowDevRe   = regexp.MustCompile(`"([^"]+)"\s+\(audio\)`)
	streamInfoRe = regexp.MustCompile(`Stream #0:0.*Audio:[^,]+,\s*(\d+)\s*Hz,\s*([^,]+)`)
)

// ParseAVFoundationAudioDevices extracts audio input devices from ffmpeg's
// `-f avfoundation -list_devices true -i ""` stderr output.
func ParseAVFoundationAudioDevices(stderr string) []Device {
	var out []Device
	inAudio := false
	for _, line := range strings.Split(stderr, "\n") {
		if strings.Contains(line, "AVFoundation audio devices:") {
			inAudio = true
			continue
		}
		if strings.Contains(line, "AVFoundation video devices:") {
			inAudio = false
			continue
		}
		if !inAudio {
			continue
		}
		// Strip the leading "[AVFoundation indev @ 0x...] " prefix before matching [idx] name.
		if idx := strings.Index(line, "] "); idx >= 0 {
			rest := strings.TrimSpace(line[idx+2:])
			if m := avfDeviceRe.FindStringSubmatch(rest); m != nil {
				out = append(out, Device{Index: m[1], Name: strings.TrimSpace(m[2])})
			}
		}
	}
	return out
}

// ParseDShowAudioDevices extracts audio input devices from ffmpeg's
// `-f dshow -list_devices true -i dummy` stderr output on Windows.
func ParseDShowAudioDevices(stderr string) []Device {
	var out []Device
	for _, line := range strings.Split(stderr, "\n") {
		if m := dshowDevRe.FindStringSubmatch(line); m != nil {
			name := strings.TrimSpace(m[1])
			out = append(out, Device{Index: name, Name: name})
		}
	}
	return out
}

// ListAudioDevices queries ffmpeg for local audio capture devices.
func ListAudioDevices(ctx context.Context) ([]Device, error) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, errors.New("ffmpeg is not installed or not on PATH: install ffmpeg (e.g. 'brew install ffmpeg') to capture live 4-channel audio")
	}
	listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(listCtx, ffmpegPath, "-hide_banner", "-f", "avfoundation", "-list_devices", "true", "-i", "") //nolint:gosec // G204: fixed ffmpeg binary and flags
	case "windows":
		cmd = exec.CommandContext(listCtx, ffmpegPath, "-hide_banner", "-f", "dshow", "-list_devices", "true", "-i", "dummy") //nolint:gosec // G204: fixed ffmpeg binary and flags
	default:
		return nil, fmt.Errorf("automatic device listing is not implemented on %s; pass --device with an ALSA/Pulse device name", runtime.GOOS)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_ = cmd.Run() // ffmpeg exits non-zero for -list_devices -i ""

	if runtime.GOOS == "windows" {
		return ParseDShowAudioDevices(stderr.String()), nil
	}
	return ParseAVFoundationAudioDevices(stderr.String()), nil
}

// PickDevice selects a device by exact index, exact name, or case-insensitive
// substring. When selector is empty, it looks for a Zoom H3-VR (or Zoom/Ambisonic)
// device automatically.
func PickDevice(devices []Device, selector string) (Device, error) {
	if len(devices) == 0 {
		return Device{}, errors.New("no audio input devices found")
	}
	sel := strings.TrimSpace(selector)
	if sel == "" {
		for _, needle := range []string{"h3-vr", "h3vr", "zoom", "ambisonic"} {
			for _, d := range devices {
				if strings.Contains(strings.ToLower(d.Name), needle) {
					return d, nil
				}
			}
		}
		return Device{}, fmt.Errorf("no H3-VR / ambisonic USB mic found (available: %s). Connect the H3-VR in USB Audio I/F 4ch Ambisonics mode, or pass --device", formatDeviceList(devices))
	}
	for _, d := range devices {
		if d.Index == sel || strings.EqualFold(d.Name, sel) {
			return d, nil
		}
	}
	low := strings.ToLower(sel)
	var matches []Device
	for _, d := range devices {
		if strings.Contains(strings.ToLower(d.Name), low) {
			matches = append(matches, d)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return Device{}, fmt.Errorf("device %q matches multiple inputs (%s): use the exact index or name", selector, formatDeviceList(matches))
	}
	return Device{}, fmt.Errorf("audio device %q not found (available: %s)", selector, formatDeviceList(devices))
}

func formatDeviceList(devices []Device) string {
	parts := make([]string, len(devices))
	for i, d := range devices {
		parts[i] = fmt.Sprintf("[%s] %s", d.Index, d.Name)
	}
	return strings.Join(parts, ", ")
}

type ffmpegSource struct {
	cmd        *exec.Cmd
	stdout     io.ReadCloser
	cancel     context.CancelFunc
	sampleRate int
	deviceName string
	rawBuf     []byte

	closeOnce sync.Once
	waitDone  chan struct{}
}

type ffmpegProbeResult struct {
	sr       int
	channels int
	chDesc   string
	errText  string
}

func startFFmpegStderrProbe(stderr io.Reader) <-chan ffmpegProbeResult {
	probeCh := make(chan ffmpegProbeResult, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 16*1024), 64*1024)
		var res ffmpegProbeResult
		var tail []string
		sent := false
		for sc.Scan() {
			line := sc.Text()
			if len(tail) < 12 {
				tail = append(tail, line)
			} else {
				copy(tail, tail[1:])
				tail[len(tail)-1] = line
			}
			if !sent {
				if sr, ch, desc, ok := parseFFmpegStreamHeader(line); ok {
					res.sr, res.channels, res.chDesc = sr, ch, desc
					probeCh <- res
					sent = true
				}
			}
		}
		if !sent {
			res.errText = strings.Join(tail, " | ")
			probeCh <- res
		}
	}()
	return probeCh
}

func waitFFmpegProbe(ctx context.Context, probeCh <-chan ffmpegProbeResult, devName string, requestedRate int) (int, error) {
	var probed ffmpegProbeResult
	select {
	case probed = <-probeCh:
	case <-time.After(6 * time.Second):
		return 0, fmt.Errorf("timed out waiting for ffmpeg to open audio device %q", devName)
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	if probed.sr <= 0 {
		return 0, fmt.Errorf("ffmpeg failed to open %q: %s", devName, probed.errText)
	}
	if probed.channels != 4 {
		return 0, fmt.Errorf("device %q opened with %d channel(s) (%s), need 4 channels — on Zoom H3-VR select MENU -> USB -> Audio I/F -> 4ch Ambisonics",
			devName, probed.channels, probed.chDesc)
	}
	if requestedRate > 0 {
		return requestedRate, nil
	}
	return probed.sr, nil
}

// OpenFFmpegCapture starts a live 4-channel float32 capture from dev using ffmpeg.
// If requestedRate > 0, ffmpeg resamples/configures to that rate; if 0, the
// device's native sample rate is preserved and parsed from ffmpeg's stream header.
func OpenFFmpegCapture(ctx context.Context, dev Device, requestedRate int) (Source, error) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, errors.New("ffmpeg is not installed or not on PATH: install ffmpeg (e.g. 'brew install ffmpeg') to capture live 4-channel audio")
	}
	capCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(capCtx, ffmpegPath, buildFFmpegCaptureArgs(runtime.GOOS, dev, requestedRate)...) //nolint:gosec // G204: fixed ffmpeg binary and validated capture args

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("ffmpeg stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("ffmpeg stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("starting ffmpeg: %w", err)
	}

	probeCh := startFFmpegStderrProbe(stderr)
	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()

	sr, err := waitFFmpegProbe(ctx, probeCh, dev.Name, requestedRate)
	if err != nil {
		cancel()
		<-waitDone
		return nil, err
	}
	return &ffmpegSource{
		cmd:        cmd,
		stdout:     stdout,
		cancel:     cancel,
		sampleRate: sr,
		deviceName: dev.Name,
		waitDone:   waitDone,
	}, nil
}

func buildFFmpegCaptureArgs(goos string, dev Device, requestedRate int) []string {
	args := []string{
		"-hide_banner", "-loglevel", "info", "-nostdin",
		"-fflags", "nobuffer", "-flags", "low_delay",
	}
	switch goos {
	case "darwin":
		args = append(args, "-f", "avfoundation", "-i", ":"+dev.Index)
	case "windows":
		args = append(args, "-f", "dshow", "-i", "audio="+dev.Name)
	default:
		args = append(args, "-f", "alsa", "-i", dev.Name)
	}
	if requestedRate > 0 {
		args = append(args, "-ar", strconv.Itoa(requestedRate))
	}
	args = append(args, "-flush_packets", "1", "-f", "f32le", "-acodec", "pcm_f32le", "pipe:1")
	return args
}

// parseFFmpegStreamHeader parses an ffmpeg "Input #0 ... Stream #0:0: Audio: ..."
// line and returns (sampleRate, channelCount, channelDescription, ok).
func parseFFmpegStreamHeader(line string) (int, int, string, bool) {
	m := streamInfoRe.FindStringSubmatch(line)
	if m == nil {
		return 0, 0, "", false
	}
	sr, err := strconv.Atoi(m[1])
	if err != nil || sr <= 0 {
		return 0, 0, "", false
	}
	desc := strings.TrimSpace(m[2])
	return sr, parseChannelCount(desc), desc, true
}

func parseChannelCount(desc string) int {
	low := strings.ToLower(strings.TrimSpace(desc))
	switch {
	case low == "mono" || strings.HasPrefix(low, "1 channels") || low == "1.0":
		return 1
	case low == "stereo" || strings.HasPrefix(low, "2 channels") || low == "2.0":
		return 2
	case low == "4.0" || low == "quad" || strings.HasPrefix(low, "quad(") || strings.HasPrefix(low, "4 channels"):
		return 4
	}
	if idx := strings.Index(low, " channels"); idx > 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(low[:idx])); err == nil {
			return n
		}
	}
	if idx := strings.Index(low, "."); idx > 0 {
		if n, err := strconv.Atoi(low[:idx]); err == nil {
			return n
		}
	}
	return 0
}

// SampleRate returns the capture stream sample rate in Hz.
func (s *ffmpegSource) SampleRate() int { return s.sampleRate }

// DeviceName returns the audio input device display name.
func (s *ffmpegSource) DeviceName() string { return s.deviceName }

// ReadFrames reads interleaved 4-channel float32 frames from ffmpeg stdout.
func (s *ffmpegSource) ReadFrames(dst []float32) (int, error) {
	if len(dst)%4 != 0 {
		return 0, fmt.Errorf("destination length %d is not a multiple of 4", len(dst))
	}
	if len(dst) == 0 {
		return 0, nil
	}
	needBytes := len(dst) * 4
	if cap(s.rawBuf) < needBytes {
		s.rawBuf = make([]byte, needBytes)
	}
	buf := s.rawBuf[:needBytes]
	n, err := io.ReadFull(s.stdout, buf)
	frames := n / 16 // 4 channels * 4 bytes/float32
	for i := range frames * 4 {
		dst[i] = math.Float32frombits(binary.LittleEndian.Uint32(buf[i*4 : i*4+4]))
	}
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) && frames > 0 {
			return frames, nil
		}
		return frames, err
	}
	return frames, nil
}

// Close terminates the ffmpeg subprocess and waits for it to exit cleanly.
func (s *ffmpegSource) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.stdout.Close()
		select {
		case <-s.waitDone:
		case <-time.After(2 * time.Second):
			if s.cmd.Process != nil {
				_ = s.cmd.Process.Kill()
			}
			<-s.waitDone
		}
	})
	return nil
}

// WAVLoopSource streams a 4-channel WAV file in a continuous loop, optionally
// paced at 1x real time. Used for --from-file demos and automated tests.
type WAVLoopSource struct {
	reader     *ambi.Reader
	sampleRate int
	total      int64
	pos        int64
	name       string
	realtime   bool
	startedAt  time.Time
	emitted    int64
	closed     chan struct{}
	closeOnce  sync.Once
}

// OpenWAVLoopSource opens a 4-channel WAV file as a live Source.
func OpenWAVLoopSource(path string, realtime bool) (*WAVLoopSource, error) {
	r, err := ambi.Open(path)
	if err != nil {
		return nil, err
	}
	info := r.Info()
	if info.Channels != 4 {
		_ = r.Close()
		return nil, fmt.Errorf("%s has %d channels, live source requires 4", path, info.Channels)
	}
	if info.Frames <= 0 || info.SampleRate <= 0 {
		_ = r.Close()
		return nil, fmt.Errorf("%s has invalid duration or sample rate", path)
	}
	return &WAVLoopSource{
		reader:     r,
		sampleRate: info.SampleRate,
		total:      info.Frames,
		name:       "File loop: " + path,
		realtime:   realtime,
		closed:     make(chan struct{}),
	}, nil
}

// SampleRate returns the WAV source sample rate in Hz.
func (w *WAVLoopSource) SampleRate() int { return w.sampleRate }

// DeviceName returns a display label naming the looped WAV file.
func (w *WAVLoopSource) DeviceName() string { return w.name }

// ReadFrames reads interleaved 4-channel float32 frames, looping at EOF.
func (w *WAVLoopSource) ReadFrames(dst []float32) (int, error) {
	if len(dst)%4 != 0 {
		return 0, fmt.Errorf("destination length %d is not a multiple of 4", len(dst))
	}
	want := len(dst) / 4
	if want == 0 {
		return 0, nil
	}
	select {
	case <-w.closed:
		return 0, io.EOF
	default:
	}

	if w.realtime {
		if w.startedAt.IsZero() {
			w.startedAt = time.Now()
		}
		targetTime := w.startedAt.Add(time.Duration(float64(w.emitted+int64(want)) / float64(w.sampleRate) * float64(time.Second)))
		if wait := time.Until(targetTime); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-w.closed:
				timer.Stop()
				return 0, io.EOF
			case <-timer.C:
			}
		}
	}

	filled := 0
	for filled < want {
		rem := want - filled
		avail := int(min(int64(rem), w.total-w.pos))
		if avail <= 0 {
			w.pos = 0
			continue
		}
		if err := w.reader.ReadFrames(w.pos, dst[filled*4:(filled+avail)*4]); err != nil {
			return filled, err
		}
		w.pos += int64(avail)
		if w.pos >= w.total {
			w.pos = 0
		}
		filled += avail
	}
	w.emitted += int64(filled)
	return filled, nil
}

// Close stops playback and closes the underlying WAV reader.
func (w *WAVLoopSource) Close() error {
	var err error
	w.closeOnce.Do(func() {
		close(w.closed)
		err = w.reader.Close()
	})
	return err
}
