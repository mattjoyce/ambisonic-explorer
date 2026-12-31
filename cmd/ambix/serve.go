package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/server"
	"github.com/mattjoyce/ambisonic-explorer/internal/web"
)

type serveOptions struct {
	noBrowser     bool
	port          int
	portSet       bool
	layoutID      string
	forceFallback bool
	cf            configFlags
}

func newServeFlags(opts *serveOptions, stderr io.Writer) *flag.FlagSet {
	fs := newFlags("ambix",
		"ambix [--no-browser] [--port PORT] [--layout ID] [--config FILE] [--set section.key=value]... <recording.wav>",
		stderr)
	fs.BoolVar(&opts.noBrowser, "no-browser", false, "do not open the browser automatically")
	fs.Func("port", "TCP `PORT` on 127.0.0.1 (0 picks a free port)", func(s string) error {
		p, err := strconv.Atoi(s)
		if err != nil || p < 0 || p > 65535 {
			return fmt.Errorf("port %q must be between 0 and 65535", s)
		}
		opts.port = p
		opts.portSet = true
		return nil
	})
	fs.StringVar(&opts.layoutID, "layout", "", "state the layout by `ID` instead of reading it from the file ("+
		strings.TrimPrefix(ambi.StateByHand(), "state the layout by hand with --layout ")+")")
	fs.BoolVar(&opts.forceFallback, "cache-fallback", false, "store cache in the fallback cache dir instead of beside the recording")
	opts.cf.register(fs)
	return fs
}

func parseServeArgs(args []string, stderr io.Writer) (string, serveOptions, int) {
	var opts serveOptions
	fs := newServeFlags(&opts, stderr)
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return "", opts, exitCode(err)
	}
	if len(pos) != 1 {
		if len(pos) > 1 {
			_, _ = fmt.Fprintf(stderr, "ambix: unknown command %q. Run 'ambix -h' to see the commands, "+
				"or give one recording to open it.\n", pos[0])
		} else {
			_, _ = fmt.Fprintln(stderr, "ambix: give one recording to open. Run 'ambix -h'.")
		}
		return "", opts, exitBadUsage
	}
	return pos[0], opts, exitOK
}

func serveCmd(args []string, e env) int {
	recPath, opts, code := parseServeArgs(args, e.stderr)
	if code != exitOK {
		return code
	}
	loaded, err := opts.cf.load(e)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix: %v\n", err)
		return exitFailed
	}

	port := loaded.Config.Server.Port
	if opts.portSet {
		port = opts.port
	}

	srv := server.New(server.Options{
		Loaded:        loaded,
		FallbackDir:   loaded.Config.Cache.FallbackDir,
		ForceFallback: opts.forceFallback,
		WebFS:         web.FS(),
	})
	defer srv.Close()

	fileResp, err := srv.Open(recPath, opts.layoutID)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix: %v\n", err)
		return exitFailed
	}
	for _, p := range fileResp.Problems {
		if strings.HasPrefix(p, "layout:") {
			_, _ = fmt.Fprintf(e.stderr, "ambix: warning: %s\n", p)
		}
	}

	ln, err := server.ListenLoopback(e.context(), fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix: %v\n", err)
		return exitFailed
	}

	url := "http://" + ln.Addr().String() + "/"
	if _, err := fmt.Fprintf(e.stdout, "ambix serving %s\nURL: %s\ncache: %s\nPress Ctrl-C to stop.\n",
		fileResp.Name, url, fileResp.Cache.Dir); err != nil {
		_ = ln.Close()
		_, _ = fmt.Fprintf(e.stderr, "ambix: could not write startup message: %v\n", err)
		return exitFailed
	}
	if e.onListen != nil {
		e.onListen(url)
	}
	if loaded.Config.Server.OpenBrowser && !opts.noBrowser {
		maybeOpenBrowser(url, e)
	}
	return runHTTPServer(e.context(), ln, srv.Handler(), srv.StopStreams, e.stderr)
}

func maybeOpenBrowser(url string, e env) {
	opener := e.openBrowser
	if opener == nil {
		opener = defaultOpenBrowser
	}
	if err := opener(url); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix: could not open browser automatically (%v); open %s manually\n", err, url)
	}
}

func runHTTPServer(ctx context.Context, ln net.Listener, handler http.Handler, stopStreams func(), stderr io.Writer) int {
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		// End SSE streams first so open browser tabs do not stall graceful
		// shutdown (S7); force-close remaining connections if Shutdown times
		// out on a stalled client (M1).
		if stopStreams != nil {
			stopStreams()
		}
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutCtx); err != nil {
			_ = httpSrv.Close()
		}
		return exitOK
	case err := <-errCh:
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "ambix: server stopped: %v\n", err)
			return exitFailed
		}
		return exitOK
	}
}

func defaultOpenBrowser(targetURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", targetURL) //nolint:gosec // G204: targetURL is strictly http://127.0.0.1:<port>/
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL) //nolint:gosec // G204: targetURL is strictly http://127.0.0.1:<port>/
	default:
		cmd = exec.Command("xdg-open", targetURL) //nolint:gosec // G204: targetURL is strictly http://127.0.0.1:<port>/
	}
	return cmd.Start()
}
