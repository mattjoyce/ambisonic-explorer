package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

const (
	maxAudioChunkSeconds = 10.0
	minManualGainDB      = -48.0
	maxManualGainDB      = 60.0
	audioRenderTimeout   = 15 * time.Second
	audioWriteDeadline   = 30 * time.Second
)

type audioRequest struct {
	startFrame  int64
	frames      int
	params      ambi.RenderParams
	useAutoGain bool
}

func (s *Server) handleAudio(w http.ResponseWriter, r *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()

	if wantSess := strings.TrimSpace(r.URL.Query().Get("session_id")); wantSess != "" && wantSess != sess.id {
		writeJSONError(w, http.StatusConflict, "recording changed: reload audio for the current recording")
		return
	}

	req, err := parseAudioRequest(r, sess.info, sess.loaded.Config.Audio)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	rendered, wav, status, msg := s.renderAudioChunk(r.Context(), sess, req)
	if status != http.StatusOK {
		if status != 0 {
			writeJSONError(w, status, msg)
		}
		return
	}
	writeAudioWAV(w, sess.id, req, rendered, wav)
}

func (s *Server) renderAudioChunk(reqCtx context.Context, sess *session, req audioRequest) (ambi.RenderedAudio, []byte, int, string) {
	renderCtx, cancel := context.WithTimeout(reqCtx, audioRenderTimeout)
	stopAudio := context.AfterFunc(sess.audioCtx, cancel)
	defer stopAudio()
	defer cancel()

	// Run session-owned single-flight auto-gain estimation before acquiring a
	// render slot so a cold scan never starves other audio renders (A2).
	if req.useAutoGain {
		gainDB, gerr := sess.ensureAutoGain(renderCtx)
		if gerr != nil {
			st, msg := classifyAudioError(reqCtx, sess.audioCtx, renderCtx, gerr, "could not estimate auto-gain")
			return ambi.RenderedAudio{}, nil, st, msg
		}
		req.params.GainDB = gainDB
	}

	select {
	case s.renderSem <- struct{}{}:
		defer func() { <-s.renderSem }()
	case <-renderCtx.Done():
		if reqCtx.Err() != nil {
			return ambi.RenderedAudio{}, nil, 0, ""
		}
		if sess.audioCtx.Err() != nil {
			return ambi.RenderedAudio{}, nil, http.StatusServiceUnavailable, "recording closed or server shutting down"
		}
		if errors.Is(renderCtx.Err(), context.DeadlineExceeded) {
			return ambi.RenderedAudio{}, nil, http.StatusGatewayTimeout, "audio renderer timed out waiting for a worker slot: retry shortly"
		}
		return ambi.RenderedAudio{}, nil, http.StatusServiceUnavailable, "audio renderer is busy or shutting down: retry shortly"
	}

	rendered, err := ambi.RenderFrames(renderCtx, sess.reader, sess.layout, req.params, req.startFrame, req.frames)
	if err != nil {
		st, msg := classifyAudioError(reqCtx, sess.audioCtx, renderCtx, err, "could not render audio chunk")
		return ambi.RenderedAudio{}, nil, st, msg
	}
	wav, err := rendered.WAV()
	if err != nil {
		return ambi.RenderedAudio{}, nil, http.StatusInternalServerError, fmt.Sprintf("could not encode WAV chunk: %v", err)
	}
	return rendered, wav, http.StatusOK, ""
}

func classifyAudioError(reqCtx, audioCtx, renderCtx context.Context, err error, prefix string) (int, string) {
	if reqCtx.Err() != nil {
		return 0, ""
	}
	if audioCtx.Err() != nil {
		return http.StatusServiceUnavailable, "recording closed or server shutting down"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(renderCtx.Err(), context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, prefix + " (timed out): retry shortly"
	}
	if errors.Is(err, context.Canceled) {
		return http.StatusServiceUnavailable, "recording closed or server shutting down"
	}
	return http.StatusInternalServerError, fmt.Sprintf("%s: %v", prefix, err)
}

func writeAudioWAV(w http.ResponseWriter, sessionID string, req audioRequest, rendered ambi.RenderedAudio, wav []byte) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(audioWriteDeadline))

	peakStr := "-inf"
	if !math.IsInf(rendered.PeakDBFS, -1) && !math.IsNaN(rendered.PeakDBFS) {
		peakStr = strconv.FormatFloat(rendered.PeakDBFS, 'f', 2, 64)
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
	w.Header().Set("X-Session-ID", sessionID)
	w.Header().Set("X-Start-Frame", strconv.FormatInt(req.startFrame, 10))
	w.Header().Set("X-Frames", strconv.Itoa(rendered.Frames))
	w.Header().Set("X-Sample-Rate", strconv.Itoa(rendered.SampleRate))
	w.Header().Set("X-Channels", strconv.Itoa(rendered.Channels))
	w.Header().Set("X-Gain-DB", strconv.FormatFloat(rendered.GainDB, 'f', 2, 64))
	w.Header().Set("X-Auto-Gain", strconv.FormatBool(req.useAutoGain))
	w.Header().Set("X-Peak-DBFS", peakStr)
	w.Header().Set("X-Limited", strconv.Itoa(rendered.Limited))
	_, _ = w.Write(wav) //nolint:gosec // G705: binary audio/wav payload with nosniff, not HTML
}

var allowedAudioQueryKeys = map[string]struct{}{
	"start_frame": {},
	"frames":      {},
	"start":       {},
	"dur":         {},
	"mode":        {},
	"az":          {},
	"el":          {},
	"pattern":     {},
	"hp":          {},
	"bp_lo":       {},
	"bp_hi":       {},
	"gain":        {},
	"session_id":  {},
}

func parseAudioRequest(r *http.Request, info ambi.Info, audioCfg config.Audio) (audioRequest, error) {
	q := r.URL.Query()
	for k := range q {
		if _, ok := allowedAudioQueryKeys[k]; !ok {
			return audioRequest{}, fmt.Errorf("unknown query parameter %q", k)
		}
	}
	startFrame, frames, err := parseAudioRange(q, info)
	if err != nil {
		return audioRequest{}, err
	}
	params, useAutoGain, err := parseAudioParams(q, info, audioCfg)
	if err != nil {
		return audioRequest{}, err
	}
	return audioRequest{
		startFrame:  startFrame,
		frames:      frames,
		params:      params,
		useAutoGain: useAutoGain,
	}, nil
}

func parseAudioParams(q interface{ Get(string) string }, info ambi.Info, audioCfg config.Audio) (ambi.RenderParams, bool, error) {
	modeStr := strings.TrimSpace(q.Get("mode"))
	if modeStr == "" {
		modeStr = string(ambi.RenderOmni)
	}
	mode, err := ambi.ParseRenderMode(modeStr)
	if err != nil {
		return ambi.RenderParams{}, false, err
	}
	az, err := parseBoundedFloat(q.Get("az"), 0, -360, 360, "az")
	if err != nil {
		return ambi.RenderParams{}, false, err
	}
	el, err := parseBoundedFloat(q.Get("el"), 0, -90, 90, "el")
	if err != nil {
		return ambi.RenderParams{}, false, err
	}
	pattern, err := parseBoundedFloat(q.Get("pattern"), 0.5, 0.25, 1.0, "pattern")
	if err != nil {
		return ambi.RenderParams{}, false, err
	}
	hp, bpLo, bpHi, err := parseAudioFilters(q, info.SampleRate, audioCfg.HighpassHz)
	if err != nil {
		return ambi.RenderParams{}, false, err
	}
	useAutoGain, gainDB, err := parseAudioGain(q.Get("gain"))
	if err != nil {
		return ambi.RenderParams{}, false, err
	}
	params := ambi.RenderParams{
		Mode:       mode,
		Az:         az,
		El:         el,
		Pattern:    pattern,
		HighpassHz: hp,
		BandLoHz:   bpLo,
		BandHiHz:   bpHi,
		AutoGain:   false,
		GainDB:     gainDB,
		LimitDBFS:  audioCfg.LimitDBFS,
	}
	if err := params.Validate(info); err != nil {
		return ambi.RenderParams{}, false, err
	}
	return params, useAutoGain, nil
}

func parseAudioFilters(q interface{ Get(string) string }, sampleRate int, defaultHP float64) (float64, float64, float64, error) {
	nyq := float64(sampleRate) / 2
	hp, err := parseOptionalFloat(q.Get("hp"), defaultHP)
	if err != nil || !isFiniteFloat(hp) || hp < 0 || hp >= nyq {
		return 0, 0, 0, fmt.Errorf("hp must be 0 or below Nyquist (%.0f Hz)", nyq)
	}
	bpLo, err := parseOptionalFloat(q.Get("bp_lo"), 0)
	if err != nil || !isFiniteFloat(bpLo) || bpLo < 0 || bpLo >= nyq {
		return 0, 0, 0, fmt.Errorf("bp_lo must be 0 or below Nyquist (%.0f Hz)", nyq)
	}
	bpHi, err := parseOptionalFloat(q.Get("bp_hi"), 0)
	if err != nil || !isFiniteFloat(bpHi) || bpHi < 0 || bpHi >= nyq {
		return 0, 0, 0, fmt.Errorf("bp_hi must be 0 or below Nyquist (%.0f Hz)", nyq)
	}
	return hp, bpLo, bpHi, nil
}

func parseAudioGain(raw string) (bool, float64, error) {
	gainRaw := strings.TrimSpace(raw)
	if gainRaw == "" || strings.EqualFold(gainRaw, "auto") {
		return true, 0, nil
	}
	gainDB, err := parseBoundedFloat(gainRaw, 0, minManualGainDB, maxManualGainDB, "gain")
	if err != nil {
		return false, 0, err
	}
	return false, gainDB, nil
}

func parseAudioRange(q interface{ Get(string) string }, info ambi.Info) (int64, int, error) {
	if info.Frames <= 0 || info.SampleRate <= 0 {
		return 0, 0, errors.New("recording has no audio frames")
	}
	sfRaw := strings.TrimSpace(q.Get("start_frame"))
	frRaw := strings.TrimSpace(q.Get("frames"))
	stRaw := strings.TrimSpace(q.Get("start"))
	duRaw := strings.TrimSpace(q.Get("dur"))

	hasFrames := sfRaw != "" || frRaw != ""
	hasSecs := stRaw != "" || duRaw != ""
	if hasFrames && hasSecs {
		return 0, 0, errors.New("specify either start_frame+frames or start+dur, not both")
	}

	maxFrames := int64(math.Round(maxAudioChunkSeconds * float64(info.SampleRate)))
	if hasFrames {
		if sfRaw == "" || frRaw == "" {
			return 0, 0, errors.New("start_frame and frames must both be set together")
		}
		sf, err := strconv.ParseInt(sfRaw, 10, 64)
		if err != nil || sf < 0 || sf >= info.Frames {
			return 0, 0, fmt.Errorf("start_frame must be an integer in [0, %d)", info.Frames)
		}
		fr, err := strconv.ParseInt(frRaw, 10, 64)
		if err != nil || fr <= 0 || fr > maxFrames {
			return 0, 0, fmt.Errorf("frames must be an integer in [1, %d] (at most %.0f s)", maxFrames, maxAudioChunkSeconds)
		}
		return sf, int(fr), nil
	}

	startS, err := parseOptionalFloat(stRaw, 0)
	if err != nil || !isFiniteFloat(startS) || startS < 0 {
		return 0, 0, errors.New("start must be a finite non-negative number of seconds")
	}
	durS, err := parseOptionalFloat(duRaw, 2.0)
	if err != nil || !isFiniteFloat(durS) || durS <= 0 || durS > maxAudioChunkSeconds {
		return 0, 0, fmt.Errorf("dur must be a finite number in (0, %.0f] seconds", maxAudioChunkSeconds)
	}
	durTotal := float64(info.Frames) / float64(info.SampleRate)
	if startS >= durTotal {
		return 0, 0, fmt.Errorf("start %g s is at or past the end of the recording (%.3f s)", startS, durTotal)
	}
	startFrame := int64(math.Round(startS * float64(info.SampleRate)))
	if startFrame >= info.Frames {
		startFrame = info.Frames - 1
	}
	endS := min(startS+durS, durTotal)
	endFrame := int64(math.Round(endS * float64(info.SampleRate)))
	if endFrame > info.Frames {
		endFrame = info.Frames
	}
	if endFrame <= startFrame {
		endFrame = min(startFrame+1, info.Frames)
	}
	return startFrame, int(endFrame - startFrame), nil
}

func parseBoundedFloat(raw string, def, minVal, maxVal float64, name string) (float64, error) {
	v, err := parseOptionalFloat(raw, def)
	if err != nil || !isFiniteFloat(v) || v < minVal || v > maxVal {
		return 0, fmt.Errorf("%s must be a finite number in [%g, %g]", name, minVal, maxVal)
	}
	return v, nil
}

func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
