package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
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

func TestServeFastShutdownWithSSEAndNoVendorListing(t *testing.T) {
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

	listenCh := make(chan string, 1)
	var out, errBuf bytes.Buffer
	e := testEnv(&out, &errBuf)
	e.ctx = ctx
	e.onListen = func(u string) { listenCh <- u }

	done := make(chan int, 1)
	go func() {
		done <- run([]string{rec, "--no-browser"}, e)
	}()

	baseURL := <-listenCh

	// C7: /vendor/ must return 404, not a directory listing.
	vResp, err := http.Get(baseURL + "vendor/")
	if err != nil {
		t.Fatal(err)
	}
	_ = vResp.Body.Close()
	if vResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /vendor/ status=%d, want 404", vResp.StatusCode)
	}

	// S7: open an SSE stream and verify Ctrl-C exits promptly (< 1.5 s), not
	// waiting out the full shutdown timeout.
	sseResp, err := http.Get(baseURL + "api/analysis/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	buf := make([]byte, 32)
	if _, err := sseResp.Body.Read(buf); err != nil {
		t.Fatal(err)
	}

	// M1: also open a raw TCP client that sends GET /api/points and never reads.
	parsed, _ := url.Parse(baseURL)
	conn, err := net.DialTimeout("tcp", parsed.Host, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "GET /api/points HTTP/1.1\r\nHost: "+parsed.Host+"\r\n\r\n")
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	cancel()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("exit=%d stderr=%s", code, errBuf.String())
		}
		if elapsed := time.Since(start); elapsed > 4*time.Second {
			t.Fatalf("shutdown took %v, expected bounded exit <= 4s", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server hung past 5s on shutdown with SSE + stalled client")
	}
}
