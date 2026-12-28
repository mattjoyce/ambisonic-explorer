package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestServeOpensRecordingServesViewerAndRespectsNoBrowser(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, err := os.ReadFile(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(dir, "clip.wav")
	if err := os.WriteFile(rec, src, 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	urlCh := make(chan string, 1)
	var browserMu sync.Mutex
	var browserCalls []string

	var out, errBuf bytes.Buffer
	e := testEnv(&out, &errBuf)
	e.ctx = ctx
	e.onListen = func(u string) { urlCh <- u }
	e.openBrowser = func(u string) error {
		browserMu.Lock()
		browserCalls = append(browserCalls, u)
		browserMu.Unlock()
		return nil
	}

	done := make(chan int, 1)
	go func() {
		done <- run([]string{rec, "--no-browser"}, e)
	}()

	var baseURL string
	select {
	case baseURL = <-urlCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for server to listen; stderr=%s", errBuf.String())
	}
	if !strings.HasPrefix(baseURL, "http://127.0.0.1:") {
		t.Fatalf("URL %q is not loopback", baseURL)
	}

	// Verify embedded HTML and vendored Three.js are served from loopback.
	for _, p := range []string{"", "app.js", "vendor/three.min.js", "vendor/OrbitControls.js", "api/file", "api/analysis"} {
		resp, err := http.Get(baseURL + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("GET %s: status=%d len=%d", p, resp.StatusCode, len(body))
		}
	}

	cancel()
	code := <-done
	if code != exitOK {
		t.Fatalf("serve exit=%d, stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "URL: http://127.0.0.1:") {
		t.Errorf("stdout missing URL: %s", out.String())
	}
	browserMu.Lock()
	if len(browserCalls) != 0 {
		t.Errorf("--no-browser should not open browser, got %v", browserCalls)
	}
	browserMu.Unlock()
}

func TestServeOpensBrowserByDefault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, err := os.ReadFile(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(dir, "clip.wav")
	if err := os.WriteFile(rec, src, 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	opened := make(chan string, 1)
	var out, errBuf bytes.Buffer
	e := testEnv(&out, &errBuf)
	e.ctx = ctx
	e.openBrowser = func(u string) error {
		opened <- u
		return nil
	}

	done := make(chan int, 1)
	go func() {
		done <- run([]string{rec}, e)
	}()

	select {
	case u := <-opened:
		if !strings.HasPrefix(u, "http://127.0.0.1:") {
			t.Errorf("browser opened non-loopback URL %q", u)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for browser open; stderr=%s", errBuf.String())
	}
	cancel()
	if code := <-done; code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, errBuf.String())
	}
}
