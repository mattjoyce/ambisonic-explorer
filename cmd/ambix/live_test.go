package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveCmdFromFileLifecycle(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	urlCh := make(chan string, 1)
	var stdout, stderr bytes.Buffer
	fixture := filepath.Join("..", "..", "fixtures", "circles_pack2_797s_25s.wav")

	done := make(chan int, 1)
	go func() {
		done <- run([]string{"live", "--from-file", fixture, "--no-browser", "--port", "0"}, env{
			ctx:       ctx,
			stdout:    &stdout,
			stderr:    &stderr,
			configDir: func() (string, error) { return t.TempDir(), nil },
			cacheDir:  func() (string, error) { return t.TempDir(), nil },
			onListen:  func(u string) { urlCh <- u },
		})
	}()

	var baseURL string
	select {
	case baseURL = <-urlCh:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for ambix live server (stderr=%s)", stderr.String())
	}

	resp, err := http.Get(baseURL + "api/live/status")
	if err != nil {
		cancel()
		t.Fatalf("GET /api/live/status: %v", err)
	}
	var st struct {
		Active     bool   `json:"active"`
		SampleRate int    `json:"sample_rate"`
		LayoutID   string `json:"layout_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	_ = resp.Body.Close()
	if !st.Active || st.SampleRate != 48000 || st.LayoutID != "h3vr-a-upright" {
		t.Fatalf("unexpected live status: %+v", st)
	}

	cancel()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("liveCmd exit code = %d, stderr = %s", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("ambix live did not shut down cleanly after cancel")
	}
}

// Live capture needs ffmpeg. Without it the command must say so and how to
// get it, for the device list and for capture alike. Not parallel: it changes
// PATH for the whole process.
func TestLiveWithoutFFmpegSaysHowToGetIt(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{
		{"live", "--list-devices"},
		{"live", "--no-browser", "--port", "0"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(args, env{
			ctx:       t.Context(),
			stdout:    &stdout,
			stderr:    &stderr,
			configDir: func() (string, error) { return t.TempDir(), nil },
			cacheDir:  func() (string, error) { return t.TempDir(), nil },
		})
		if code != exitFailed {
			t.Fatalf("%v: exit %d, want %d (stderr=%s)", args, code, exitFailed, stderr.String())
		}
		if msg := stderr.String(); !strings.Contains(msg, "ffmpeg is not installed") || !strings.Contains(msg, "install ffmpeg") {
			t.Fatalf("%v: stderr should name ffmpeg and how to install it, got %q", args, msg)
		}
	}
}
