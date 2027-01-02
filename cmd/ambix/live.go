package main

import (
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/live"
	"github.com/mattjoyce/ambisonic-explorer/internal/server"
	"github.com/mattjoyce/ambisonic-explorer/internal/web"
)

type liveOptions struct {
	device      string
	layoutID    string
	rate        int
	port        int
	portSet     bool
	noBrowser   bool
	listDevices bool
	fromFile    string
	cf          configFlags
}

func newLiveFlags(opts *liveOptions, stderr io.Writer) *flag.FlagSet {
	fs := newFlags("ambix live",
		"ambix live [--device NAME_OR_INDEX] [--layout ID] [--rate HZ] [--port PORT] [--no-browser] [--list-devices] [--from-file WAV]",
		stderr)
	fs.StringVar(&opts.device, "device", "", "audio input device index or name (default: auto-detect H3-VR)")
	fs.StringVar(&opts.layoutID, "layout", "h3vr-a-upright", "channel layout ID ("+
		strings.TrimPrefix(ambi.StateByHand(), "state the layout by hand with --layout ")+")")
	fs.IntVar(&opts.rate, "rate", 0, "capture sample rate in Hz (0 keeps device native rate)")
	fs.BoolVar(&opts.noBrowser, "no-browser", false, "do not open the browser automatically")
	fs.BoolVar(&opts.listDevices, "list-devices", false, "list available audio input devices and exit")
	fs.StringVar(&opts.fromFile, "from-file", "", "stream a 4-channel WAV file in real-time loop instead of a microphone")
	fs.Func("port", "TCP `PORT` on 127.0.0.1 (0 picks a free port)", func(s string) error {
		p, err := strconv.Atoi(s)
		if err != nil || p < 0 || p > 65535 {
			return fmt.Errorf("port %q must be between 0 and 65535", s)
		}
		opts.port = p
		opts.portSet = true
		return nil
	})
	opts.cf.register(fs)
	return fs
}

func listLiveDevices(e env) int {
	devs, err := live.ListAudioDevices(e.context())
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix live: %v\n", err)
		return exitFailed
	}
	if len(devs) == 0 {
		_, _ = fmt.Fprintln(e.stdout, "No audio input devices found.")
		return exitOK
	}
	for _, d := range devs {
		_, _ = fmt.Fprintf(e.stdout, "  [%s] %s\n", d.Index, d.Name)
	}
	return exitOK
}

func openLiveSource(e env, opts liveOptions) (live.Source, error) {
	if opts.fromFile != "" {
		return live.OpenWAVLoopSource(opts.fromFile, true)
	}
	if opts.device != "" && !live.ListingSupported() {
		// No device listing on this system (Linux): take the name as given.
		return live.OpenFFmpegCapture(e.context(), live.Device{Index: opts.device, Name: opts.device}, opts.rate)
	}
	devs, err := live.ListAudioDevices(e.context())
	if err != nil {
		return nil, err
	}
	dev, err := live.PickDevice(devs, opts.device)
	if err != nil {
		return nil, err
	}
	return live.OpenFFmpegCapture(e.context(), dev, opts.rate)
}

func liveCmd(args []string, e env) int {
	var opts liveOptions
	fs := newLiveFlags(&opts, e.stderr)
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return exitCode(err)
	}
	if len(pos) != 0 {
		_, _ = fmt.Fprintf(e.stderr, "ambix live: unexpected argument %q. Run 'ambix live -h'.\n", pos[0])
		return exitBadUsage
	}
	if opts.listDevices {
		return listLiveDevices(e)
	}
	if _, err := ambi.LayoutByID(opts.layoutID); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix live: %v\n", err)
		return exitBadUsage
	}
	return serveLiveSession(opts, e)
}

func serveLiveSession(opts liveOptions, e env) int {
	loaded, err := opts.cf.load(e)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix live: %v\n", err)
		return exitFailed
	}
	port := loaded.Config.Server.Port
	if opts.portSet {
		port = opts.port
	}
	src, err := openLiveSource(e, opts)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix live: %v\n", err)
		return exitFailed
	}

	srv := server.New(server.Options{
		Loaded:      loaded,
		FallbackDir: loaded.Config.Cache.FallbackDir,
		WebFS:       web.FS(),
		Stderr:      e.stderr,
	})
	defer srv.Close()

	st, err := srv.StartLive(src, opts.layoutID, ambi.DefaultLiveParams(src.SampleRate()))
	if err != nil {
		_ = src.Close()
		_, _ = fmt.Fprintf(e.stderr, "ambix live: %v\n", err)
		return exitFailed
	}
	ln, err := server.ListenLoopback(e.context(), fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix live: %v\n", err)
		return exitFailed
	}
	url := "http://" + ln.Addr().String() + "/"
	if _, err := fmt.Fprintf(e.stdout, "ambix live: %s (%d Hz, %s)\nURL: %s\nPress Ctrl-C to stop.\n",
		st.Device, st.SampleRate, st.LayoutID, url); err != nil {
		_ = ln.Close()
		_, _ = fmt.Fprintf(e.stderr, "ambix live: could not write startup message: %v\n", err)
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
