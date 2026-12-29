package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

const (
	specRangeTimeout  = 45 * time.Second
	specRenderTimeout = 60 * time.Second
	specWriteDeadline = 15 * time.Second
	specCacheVersion  = 1
)

type cachedSpecRange struct {
	Fingerprint string         `json:"fingerprint"`
	Range       ambi.SpecRange `json:"range"`
}

func (s *Server) handleSpecTile(w http.ResponseWriter, r *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()

	for k := range r.URL.Query() {
		if k != "session_id" {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unknown query parameter %q", k))
			return
		}
	}
	if wantSess := strings.TrimSpace(r.URL.Query().Get("session_id")); wantSess != "" && wantSess != sess.id {
		writeJSONError(w, http.StatusConflict, "recording changed: reload spectrogram for the current recording")
		return
	}

	zoom, idx, err := parseSpecTileParams(r.PathValue("zoom"), r.PathValue("tile"), sess.specLayout)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	pngBytes, status, msg := s.getOrRenderSpecTile(r.Context(), sess, zoom, idx)
	if status != http.StatusOK {
		if status != 0 {
			writeJSONError(w, status, msg)
		}
		return
	}
	writeSpecPNG(w, sess.id, pngBytes)
}

func parseSpecTileParams(zoomStr, tileStr string, sp ambi.SpecLayout) (int, int, error) {
	zoom, err := strconv.Atoi(zoomStr)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid spectrogram zoom %q: use 0 or 1", zoomStr)
	}
	zi, err := sp.ZoomInfo(zoom)
	if err != nil {
		return 0, 0, err
	}
	if !strings.HasSuffix(tileStr, ".png") {
		return 0, 0, fmt.Errorf("spectrogram tile %q must end with .png", tileStr)
	}
	idxStr := strings.TrimSuffix(tileStr, ".png")
	idx, err := strconv.Atoi(idxStr)
	if err != nil || idx < 0 || idx >= zi.TileCount {
		return 0, 0, fmt.Errorf("spectrogram tile index %q out of range [0, %d)", idxStr, zi.TileCount)
	}
	return zoom, idx, nil
}

func (s *Server) getOrRenderSpecTile(reqCtx context.Context, sess *session, zoom, idx int) ([]byte, int, string) {
	waitCtx, cancel := context.WithTimeout(reqCtx, specRenderTimeout)
	stopAudio := context.AfterFunc(sess.audioCtx, cancel)
	defer stopAudio()
	defer cancel()

	// Ensure per-recording dB display range (and source fingerprint) is verified
	// before reading or writing any cached tile so stale tiles from a replaced
	// recording are purged and adjacent tiles share identical contrast.
	rng, err := sess.ensureSpecRange(waitCtx)
	if err != nil {
		st, msg := classifyAudioError(reqCtx, sess.audioCtx, waitCtx, err, "could not calibrate spectrogram range")
		return nil, st, msg
	}

	tilePath := filepath.Join(sess.folder.SpecDir(), ambi.SpecTileFilename(zoom, idx))
	if data, rerr := os.ReadFile(tilePath); rerr == nil && len(data) > 0 { //nolint:gosec // G304: path built from validated integers under resolved cache dir
		return data, http.StatusOK, ""
	}

	key := ambi.SpecTileFilename(zoom, idx)
	sess.specTileMu.Lock()
	call := sess.specTileCalls[key]
	if call == nil {
		if !sess.acquire() {
			sess.specTileMu.Unlock()
			return nil, http.StatusServiceUnavailable, "recording closed or server shutting down"
		}
		call = &specTileCall{done: make(chan struct{})}
		sess.specTileCalls[key] = call
		go s.runSpecTileWorker(sess, call, key, tilePath, zoom, idx, rng)
	}
	sess.specTileMu.Unlock()

	select {
	case <-call.done:
		if call.err != nil {
			st, msg := classifyAudioError(reqCtx, sess.audioCtx, waitCtx, call.err, "could not render spectrogram tile")
			return nil, st, msg
		}
		return call.png, http.StatusOK, ""
	case <-waitCtx.Done():
		st, msg := classifyAudioError(reqCtx, sess.audioCtx, waitCtx, waitCtx.Err(), "could not render spectrogram tile")
		return nil, st, msg
	}
}

func (s *Server) runSpecTileWorker(sess *session, call *specTileCall, key, tilePath string, zoom, idx int, rng ambi.SpecRange) {
	defer sess.release()
	defer func() {
		sess.specTileMu.Lock()
		if sess.specTileCalls[key] == call {
			delete(sess.specTileCalls, key)
		}
		sess.specTileMu.Unlock()
		close(call.done)
	}()

	renderCtx, cancel := context.WithTimeout(sess.audioCtx, specRenderTimeout)
	defer cancel()

	select {
	case s.specSem <- struct{}{}:
		defer func() { <-s.specSem }()
	case <-renderCtx.Done():
		call.err = renderCtx.Err()
		return
	}

	pngBytes, err := ambi.RenderSpecTile(renderCtx, sess.reader, sess.layout, zoom, idx, rng)
	if err != nil {
		call.err = err
		return
	}
	// Best-effort atomic cache write; tile still serves even if cache dir is read-only.
	_ = writeSpecCacheFile(tilePath, pngBytes)
	call.png = pngBytes
}

func (s *session) ensureSpecRange(waitCtx context.Context) (ambi.SpecRange, error) {
	s.mu.RLock()
	if s.specRangeReady {
		r := s.specRange
		s.mu.RUnlock()
		return r, nil
	}
	s.mu.RUnlock()

	s.specRangeMu.Lock()
	s.mu.RLock()
	if s.specRangeReady {
		r := s.specRange
		s.mu.RUnlock()
		s.specRangeMu.Unlock()
		return r, nil
	}
	s.mu.RUnlock()

	call := s.specRangeCall
	if call == nil {
		if !s.acquire() {
			s.specRangeMu.Unlock()
			return ambi.SpecRange{}, context.Canceled
		}
		call = &specRangeCall{done: make(chan struct{})}
		s.specRangeCall = call
		go s.runSpecRangeWorker(call)
	}
	s.specRangeMu.Unlock()

	select {
	case <-call.done:
		return call.rng, call.err
	case <-waitCtx.Done():
		return ambi.SpecRange{}, waitCtx.Err()
	}
}

func (s *session) specCacheFingerprint() string {
	return fmt.Sprintf("v%d:%s:%s:%s:%dx%d:%.0f:%d:%.0f:%.0f:%d:%s:%s",
		specCacheVersion,
		s.layout.ID,
		s.layout.Format,
		strings.Join(s.layout.Tracks, ","),
		s.specLayout.WidthPx,
		s.specLayout.HeightPx,
		s.specLayout.MaxHz,
		s.specLayout.FFTSize,
		ambi.SpecZoom0Seconds,
		ambi.SpecZoom1Seconds,
		s.fp.Size,
		s.fp.HeadSHA256,
		s.fp.TailSHA256,
	)
}

func (s *session) runSpecRangeWorker(call *specRangeCall) {
	defer s.release()

	specDir := s.folder.SpecDir()
	rangePath := filepath.Join(specDir, "range.json")
	fpKey := s.specCacheFingerprint()
	if b, err := os.ReadFile(rangePath); err == nil { //nolint:gosec // G304: cache-internal file
		var saved cachedSpecRange
		if json.Unmarshal(b, &saved) == nil && saved.Fingerprint == fpKey && saved.Range.MaxDB > saved.Range.MinDB {
			s.finishSpecRange(call, saved.Range, nil)
			return
		}
	}

	// Purge any stale cached tiles from a previous recording at this cache dir.
	if entries, err := os.ReadDir(specDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "z") && strings.HasSuffix(e.Name(), ".png") {
				_ = os.Remove(filepath.Join(specDir, e.Name()))
			}
		}
	}

	estCtx, cancel := context.WithTimeout(s.audioCtx, specRangeTimeout)
	defer cancel()
	rng, err := ambi.EstimateSpecRange(estCtx, s.reader, s.layout)
	if err == nil {
		if b, merr := json.Marshal(cachedSpecRange{Fingerprint: fpKey, Range: rng}); merr == nil {
			_ = writeSpecCacheFile(rangePath, b)
		}
	}
	s.finishSpecRange(call, rng, err)
}

func (s *session) finishSpecRange(call *specRangeCall, rng ambi.SpecRange, err error) {
	s.specRangeMu.Lock()
	if err != nil {
		call.err = err
		if s.specRangeCall == call {
			s.specRangeCall = nil
		}
	} else {
		call.rng = rng
		s.mu.Lock()
		s.specRange = rng
		s.specRangeReady = true
		s.mu.Unlock()
	}
	s.specRangeMu.Unlock()
	close(call.done)
}

func writeSpecCacheFile(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec // G703: cache dir owned by server session
		return err
	}
	tmp, err := os.CreateTemp(dir, ".spec-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath) //nolint:gosec // G703: temp file created by os.CreateTemp in cache dir
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil { //nolint:gosec // G703: dst is cache dir + fixed zoom/index filename
		return err
	}
	ok = true
	return nil
}

func writeSpecPNG(w http.ResponseWriter, sessionID string, pngBytes []byte) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(specWriteDeadline))

	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Length", strconv.Itoa(len(pngBytes)))
	w.Header().Set("X-Session-ID", sessionID)
	_, _ = w.Write(pngBytes)
}
