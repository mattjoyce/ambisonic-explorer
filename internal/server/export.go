package server

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/cache"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

const exportTimeout = 180 * time.Second

type beamExportRequest struct {
	FromS      float64  `json:"t0"`
	ToS        float64  `json:"t1"`
	Mode       string   `json:"mode,omitempty"`
	Az         float64  `json:"az"`
	El         float64  `json:"el"`
	Pattern    *float64 `json:"pattern,omitempty"`
	HighpassHz *float64 `json:"hp,omitempty"`
	BandLoHz   float64  `json:"bp_lo,omitempty"`
	BandHiHz   float64  `json:"bp_hi,omitempty"`
	GainDB     *float64 `json:"gain_db,omitempty"` // nil = auto-gain
}

type exportRequest struct {
	SessionID string             `json:"session_id,omitempty"`
	Kind      string             `json:"kind"` // markers_json | markers_md | track_csv | beam_wav
	Path      string             `json:"path"`
	Force     bool               `json:"force,omitempty"`
	Track     *trackRequest      `json:"track,omitempty"`
	TrackRows []trackRowJSON     `json:"track_rows,omitempty"`
	Beam      *beamExportRequest `json:"beam,omitempty"`
}

type exportResponse struct {
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Bytes     int64  `json:"bytes"`
	Rows      int    `json:"rows,omitempty"`
	Frames    int    `json:"frames,omitempty"`
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()

	var req exportRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if want := strings.TrimSpace(req.SessionID); want != "" && want != sess.id {
		writeJSONError(w, http.StatusConflict, "recording changed: retry export on the current recording")
		return
	}

	dstPath, status, errMsg := validateExportPath(sess.path, sess.folder.Dir, req.Path, req.Force)
	if status != http.StatusOK {
		writeJSONError(w, status, errMsg)
		return
	}

	switch req.Kind {
	case "markers_json":
		s.exportMarkersJSON(w, sess, dstPath, req.Force)
	case "markers_md":
		s.exportMarkersMD(w, sess, dstPath, req.Force)
	case "track_csv":
		s.exportTrackCSV(w, r, sess, dstPath, req)
	case "beam_wav":
		s.exportBeamWAV(w, r, sess, dstPath, req)
	default:
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unknown export kind %q: use markers_json, markers_md, track_csv, or beam_wav", req.Kind))
	}
}

// validateExportPath resolves dst, enforces parent existence, refuses
// directories, ALWAYS refuses the source recording and the session's cache
// directory (even with force=true, including symlinks and hardlinks), and
// fails closed on existing files unless force is true (card R7.7).
func validateExportPath(srcPath, cacheDir, rawDst string, force bool) (string, int, string) {
	trimmed := cleanPathInput(rawDst)
	if trimmed == "" {
		return "", http.StatusBadRequest, "export path must not be empty"
	}
	dstPath, err := filepath.Abs(trimmed)
	if err != nil {
		return "", http.StatusBadRequest, fmt.Sprintf("invalid export path %q: %v", rawDst, err)
	}
	parent := filepath.Dir(dstPath)
	pInfo, err := os.Stat(parent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", http.StatusBadRequest, fmt.Sprintf("export folder %s does not exist", parent)
		}
		return "", http.StatusBadRequest, fmt.Sprintf("cannot access export folder %s: %v", parent, err)
	}
	if !pInfo.IsDir() {
		return "", http.StatusBadRequest, fmt.Sprintf("export parent %s is not a directory", parent)
	}

	if sameAsSourceRecording(srcPath, dstPath) {
		return "", http.StatusForbidden, "refusing to overwrite the source recording: choose a different export path"
	}
	if cacheDir != "" && pathInsideDir(cacheDir, dstPath) {
		return "", http.StatusForbidden, "refusing to export into the ambix cache directory: choose a different export path"
	}

	fi, statErr := os.Lstat(dstPath)
	if statErr == nil {
		if fi.IsDir() {
			return "", http.StatusBadRequest, fmt.Sprintf("export path %s is a directory: include a filename", dstPath)
		}
		// Reject symlinks whose target is a directory.
		if targetInfo, err := os.Stat(dstPath); err == nil && targetInfo.IsDir() {
			return "", http.StatusBadRequest, fmt.Sprintf("export path %s points to a directory: include a filename", dstPath)
		}
		if !force {
			return "", http.StatusConflict, fmt.Sprintf("file already exists at %s: choose another path or enable overwrite", dstPath)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", http.StatusBadRequest, fmt.Sprintf("cannot inspect export path %s: %v", dstPath, statErr)
	}
	return dstPath, http.StatusOK, ""
}

func pathsEqual(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func pathInsideDir(dir, target string) bool {
	dirAbs, err1 := filepath.Abs(dir)
	tgtAbs, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	// Compare file identity on target and every ancestor against dir so UNC vs
	// mapped drives, symlinks, and case-insensitive FS variants are caught (S6).
	if dirInfo, err := os.Stat(dirAbs); err == nil && pathHasSameFileAncestor(tgtAbs, dirInfo) {
		return true
	}
	if dirReal, err := filepath.EvalSymlinks(dirAbs); err == nil {
		dirAbs = dirReal
	}
	if tgtReal, err := filepath.EvalSymlinks(tgtAbs); err == nil {
		tgtAbs = tgtReal
	} else if parentReal, err := filepath.EvalSymlinks(filepath.Dir(tgtAbs)); err == nil {
		tgtAbs = filepath.Join(parentReal, filepath.Base(tgtAbs))
	}
	if runtime.GOOS == "windows" {
		dirAbs = strings.ToLower(dirAbs)
		tgtAbs = strings.ToLower(tgtAbs)
	}
	rel, err := filepath.Rel(dirAbs, tgtAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func pathHasSameFileAncestor(target string, dirInfo os.FileInfo) bool {
	cur := filepath.Clean(target)
	for {
		if fi, err := os.Stat(cur); err == nil && os.SameFile(fi, dirInfo) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func sameAsSourceRecording(srcPath, dstPath string) bool {
	if pathsEqual(srcPath, dstPath) {
		return true
	}
	srcReal, srcErr := filepath.EvalSymlinks(srcPath)
	if dstReal, dstErr := filepath.EvalSymlinks(dstPath); srcErr == nil && dstErr == nil && pathsEqual(srcReal, dstReal) {
		return true
	}
	// Resolve parent symlink + basename so a symlinked directory pointing at
	// the source folder is caught even before dstPath exists.
	if parentReal, err := filepath.EvalSymlinks(filepath.Dir(dstPath)); err == nil {
		candidate := filepath.Join(parentReal, filepath.Base(dstPath))
		if srcErr == nil && pathsEqual(candidate, srcReal) {
			return true
		}
		if pathsEqual(candidate, srcPath) {
			return true
		}
	}
	srcInfo, err1 := os.Stat(srcPath)
	dstInfo, err2 := os.Stat(dstPath)
	if err1 == nil && err2 == nil && os.SameFile(srcInfo, dstInfo) {
		return true
	}
	return false
}

func (s *Server) exportMarkersJSON(w http.ResponseWriter, sess *session, dstPath string, force bool) {
	sess.mu.RLock()
	mk := sess.markers
	sess.mu.RUnlock()

	doc := struct {
		SourceFile string             `json:"source_file"`
		ExportedAt string             `json:"exported_at"`
		Version    int                `json:"version"`
		Settings   cache.FileSettings `json:"settings"`
		Markers    []cache.Marker     `json:"markers"`
	}{
		SourceFile: sess.path,
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Version:    mk.Version,
		Settings:   mk.Settings,
		Markers:    mk.Markers,
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("encoding markers JSON: %v", err))
		return
	}
	b = append(b, '\n')
	if err := writeExportFileAtomic(sess.path, sess.folder.Dir, dstPath, b, force); err != nil {
		writeExportWriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, exportResponse{
		SessionID: sess.id,
		Kind:      "markers_json",
		Path:      dstPath,
		Bytes:     int64(len(b)),
		Rows:      len(mk.Markers),
	})
}

func formatMarkerTimeAndClock(m cache.Marker, clockStart string) (string, string) {
	timeStr := fmt.Sprintf("%.2f", m.TimeS)
	clk := formatClockAt(clockStart, m.TimeS)
	if m.EndTimeS != nil && *m.EndTimeS > m.TimeS {
		timeStr = fmt.Sprintf("%.2f–%.2f", m.TimeS, *m.EndTimeS)
		if clockStart != "" {
			if clkEnd := formatClockAt(clockStart, *m.EndTimeS); clk != "—" && clkEnd != "—" {
				clk += "–" + clkEnd
			}
		}
	}
	return timeStr, clk
}

func (s *Server) exportMarkersMD(w http.ResponseWriter, sess *session, dstPath string, force bool) {
	sess.mu.RLock()
	mk := sess.markers
	sess.mu.RUnlock()

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# Markers — %s\n\n", filepath.Base(sess.path))
	fmt.Fprintf(&buf, "- Source: `%s`\n", sess.path)
	if mk.Settings.ClockStart != "" {
		fmt.Fprintf(&buf, "- Clock start (user-set): `%s`\n", mk.Settings.ClockStart)
	}
	if mk.Settings.HeadingDeg != nil {
		fmt.Fprintf(&buf, "- Mic heading: `%.1f°` clockwise from North\n", *mk.Settings.HeadingDeg)
	}
	if mk.Settings.SwapFrontBack {
		buf.WriteString("- Orientation: front/back swapped (180° Z rotation; `Eff Az` reflects the swap, `Mic Az` is raw mic frame)\n")
	} else {
		buf.WriteString("- Orientation: normal (`Eff Az` equals `Mic Az`, raw mic frame)\n")
	}
	buf.WriteString("\n| Time (s) | Clock | Label | Mic Az (°) | Eff Az (°) | El (°) | Compass (°) | Band (Hz) | Note |\n")
	buf.WriteString("|---:|---|---|---:|---:|---:|---:|---|---|\n")
	for _, m := range mk.Markers {
		timeStr, clk := formatMarkerTimeAndClock(m, mk.Settings.ClockStart)
		micAzStr, effAzStr, compStr := "—", "—", "—"
		if m.AzDeg != nil {
			micAz := applySwapAz(*m.AzDeg, false)
			effAz := applySwapAz(*m.AzDeg, mk.Settings.SwapFrontBack)
			micAzStr = fmt.Sprintf("%+.1f", micAz)
			effAzStr = fmt.Sprintf("%+.1f", effAz)
			if mk.Settings.HeadingDeg != nil {
				compStr = fmt.Sprintf("%.1f", compassDeg(*mk.Settings.HeadingDeg, effAz))
			}
		}
		elStr := "—"
		if m.ElDeg != nil {
			elStr = fmt.Sprintf("%+.1f", *m.ElDeg)
		}
		bandStr := "—"
		if m.FLoHz != nil && m.FHiHz != nil {
			bandStr = fmt.Sprintf("%.0f–%.0f", *m.FLoHz, *m.FHiHz)
		}
		fmt.Fprintf(&buf, "| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
			timeStr, clk, escapeMDCell(m.Label), micAzStr, effAzStr, elStr, compStr, bandStr, escapeMDCell(m.Note))
	}

	b := buf.Bytes()
	if err := writeExportFileAtomic(sess.path, sess.folder.Dir, dstPath, b, force); err != nil {
		writeExportWriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, exportResponse{
		SessionID: sess.id,
		Kind:      "markers_md",
		Path:      dstPath,
		Bytes:     int64(len(b)),
		Rows:      len(mk.Markers),
	})
}

func (s *Server) exportTrackCSV(w http.ResponseWriter, r *http.Request, sess *session, dstPath string, req exportRequest) {
	rows, status, msg := s.resolveExportTrackRows(r.Context(), sess, req)
	if status != http.StatusOK {
		if status != 0 {
			writeJSONError(w, status, msg)
		}
		return
	}

	sess.mu.RLock()
	settings := sess.markers.Settings
	sess.mu.RUnlock()

	b, err := encodeTrackCSV(rows, settings)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("encoding CSV: %v", err))
		return
	}
	if err := writeExportFileAtomic(sess.path, sess.folder.Dir, dstPath, b, req.Force); err != nil {
		writeExportWriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, exportResponse{
		SessionID: sess.id,
		Kind:      "track_csv",
		Path:      dstPath,
		Bytes:     int64(len(b)),
		Rows:      len(rows),
	})
}

func (s *Server) resolveExportTrackRows(ctx context.Context, sess *session, req exportRequest) ([]ambi.TrackRow, int, string) {
	if len(req.TrackRows) > 0 {
		rows := make([]ambi.TrackRow, len(req.TrackRows))
		for i, tr := range req.TrackRows {
			if !isFiniteFloat(tr.T) || !isFiniteFloat(tr.F0) || !isFiniteFloat(tr.Az) ||
				!isFiniteFloat(tr.El) || !isFiniteFloat(tr.Score) || !isFiniteFloat(tr.Direct) {
				return nil, http.StatusBadRequest, fmt.Sprintf("track_rows[%d] contains non-finite numbers", i)
			}
			rows[i] = ambi.TrackRow{
				T: tr.T, F0: tr.F0, Az: tr.Az, El: tr.El, Score: tr.Score, Direct: tr.Direct,
			}
		}
		return rows, http.StatusOK, ""
	}
	tr := trackRequest{}
	if req.Track != nil {
		tr = *req.Track
	}
	params, err := buildTrackParams(sess.info, tr)
	if err != nil {
		return nil, http.StatusBadRequest, err.Error()
	}
	return s.runTrackScan(ctx, sess, params)
}

func encodeTrackCSV(rows []ambi.TrackRow, settings cache.FileSettings) ([]byte, error) {
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{"t_s", "f0_hz", "az_mic_deg", "az_eff_deg", "el_deg", "score", "direct", "clock", "compass_deg"})
	for _, row := range rows {
		micAz := applySwapAz(row.Az, false)
		effAz := applySwapAz(row.Az, settings.SwapFrontBack)
		compStr := ""
		if settings.HeadingDeg != nil {
			compStr = fmt.Sprintf("%.2f", compassDeg(*settings.HeadingDeg, effAz))
		}
		_ = cw.Write([]string{
			fmt.Sprintf("%.3f", row.T),
			fmt.Sprintf("%.2f", row.F0),
			fmt.Sprintf("%.2f", micAz),
			fmt.Sprintf("%.2f", effAz),
			fmt.Sprintf("%.2f", row.El),
			fmt.Sprintf("%.3f", row.Score),
			fmt.Sprintf("%.3f", row.Direct),
			formatClockAt(settings.ClockStart, row.T),
			compStr,
		})
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Server) exportBeamWAV(w http.ResponseWriter, r *http.Request, sess *session, dstPath string, req exportRequest) {
	br := beamExportRequest{}
	if req.Beam != nil {
		br = *req.Beam
	}
	params, useAutoGain, err := buildBeamExportParams(sess.info, sess.loaded.Config.Audio, br)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	stats, nBytes, status, msg := s.runBeamWAVExport(r.Context(), sess, params, useAutoGain, dstPath, req.Force)
	if status != http.StatusOK {
		if status != 0 {
			writeJSONError(w, status, msg)
		}
		return
	}
	writeJSON(w, http.StatusOK, exportResponse{
		SessionID: sess.id,
		Kind:      "beam_wav",
		Path:      dstPath,
		Bytes:     nBytes,
		Frames:    stats.Frames,
	})
}

func (s *Server) runBeamWAVExport(
	reqCtx context.Context,
	sess *session,
	params ambi.RenderParams,
	useAutoGain bool,
	dstPath string,
	force bool,
) (ambi.RenderStats, int64, int, string) {
	expCtx, cancel := context.WithTimeout(reqCtx, exportTimeout)
	stopAudio := context.AfterFunc(sess.audioCtx, cancel)
	defer stopAudio()
	defer cancel()

	if useAutoGain {
		g, gerr := sess.ensureAutoGain(expCtx)
		if gerr != nil {
			st, msg := classifyAudioError(reqCtx, sess.audioCtx, expCtx, gerr, "could not estimate auto-gain")
			return ambi.RenderStats{}, 0, st, msg
		}
		params.AutoGain = false
		params.GainDB = g
	}

	select {
	case s.scanSem <- struct{}{}:
		defer func() { <-s.scanSem }()
	case <-expCtx.Done():
		st, msg := classifyAudioError(reqCtx, sess.audioCtx, expCtx, expCtx.Err(), "audio export timed out waiting for a worker slot")
		return ambi.RenderStats{}, 0, st, msg
	}

	if _, status, errMsg := validateExportPath(sess.path, sess.folder.Dir, dstPath, force); status != http.StatusOK {
		return ambi.RenderStats{}, 0, status, errMsg
	}
	tmpPath, stats, err := ambi.RenderToWAVTemp(expCtx, sess.reader, sess.layout, params, filepath.Dir(dstPath), ".ambix-export-*.tmp")
	if err != nil {
		st, msg := classifyAudioError(reqCtx, sess.audioCtx, expCtx, err, "could not export audio WAV")
		return ambi.RenderStats{}, 0, st, msg
	}
	if err := placeExportTempFile(tmpPath, dstPath, force); err != nil {
		_ = os.Remove(tmpPath)
		var se exportStatusError
		if errors.As(err, &se) {
			return ambi.RenderStats{}, 0, se.code, se.msg
		}
		return ambi.RenderStats{}, 0, http.StatusInternalServerError, err.Error()
	}
	var nBytes int64
	if fi, serr := os.Stat(dstPath); serr == nil {
		nBytes = fi.Size()
	}
	return stats, nBytes, http.StatusOK, ""
}

func buildBeamExportParams(info ambi.Info, audioCfg config.Audio, br beamExportRequest) (ambi.RenderParams, bool, error) {
	modeStr := strings.TrimSpace(br.Mode)
	if modeStr == "" {
		modeStr = string(ambi.RenderBeam)
	}
	mode, err := ambi.ParseRenderMode(modeStr)
	if err != nil {
		return ambi.RenderParams{}, false, err
	}
	if !isFiniteFloat(br.FromS) || !isFiniteFloat(br.ToS) || br.FromS < 0 || br.ToS < 0 {
		return ambi.RenderParams{}, false, errors.New("beam t0 and t1 must be finite non-negative numbers")
	}
	if !isFiniteFloat(br.Az) || br.Az < -360 || br.Az > 360 {
		return ambi.RenderParams{}, false, errors.New("beam az must be between -360 and 360 degrees")
	}
	if !isFiniteFloat(br.El) || br.El < -90 || br.El > 90 {
		return ambi.RenderParams{}, false, errors.New("beam el must be between -90 and 90 degrees")
	}
	pat := 0.5
	if br.Pattern != nil {
		pat = *br.Pattern
	}
	hp := audioCfg.HighpassHz
	if br.HighpassHz != nil {
		hp = *br.HighpassHz
	}
	p := ambi.RenderParams{
		From:               br.FromS,
		To:                 br.ToS,
		Mode:               mode,
		Az:                 br.Az,
		El:                 br.El,
		Pattern:            pat,
		HighpassHz:         hp,
		BandLoHz:           br.BandLoHz,
		BandHiHz:           br.BandHiHz,
		AutoGainPercentile: audioCfg.AutoGainPercentile,
		LimitDBFS:          audioCfg.LimitDBFS,
	}
	useAutoGain := true
	if br.GainDB != nil {
		if !isFiniteFloat(*br.GainDB) || *br.GainDB < minManualGainDB || *br.GainDB > maxManualGainDB {
			return ambi.RenderParams{}, false, fmt.Errorf("gain_db must be between %.0f and %.0f dB", minManualGainDB, maxManualGainDB)
		}
		p.GainDB = *br.GainDB
		useAutoGain = false
	}
	if err := p.Validate(info); err != nil {
		return ambi.RenderParams{}, false, err
	}
	return p, useAutoGain, nil
}

type exportStatusError struct {
	code int
	msg  string
}

func (e exportStatusError) Error() string { return e.msg }

func writeExportFileAtomic(srcPath, cacheDir, dstPath string, data []byte, force bool) error {
	if _, status, msg := validateExportPath(srcPath, cacheDir, dstPath, force); status != http.StatusOK {
		return exportStatusError{code: status, msg: msg}
	}
	dir := filepath.Dir(dstPath)
	tmp, err := os.CreateTemp(dir, ".ambix-export-*.tmp")
	if err != nil {
		return fmt.Errorf("creating export temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing export file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("setting export file mode: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("syncing export file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing export file: %w", err)
	}
	if err := placeExportTempFile(tmpPath, dstPath, force); err != nil {
		return err
	}
	ok = true
	return nil
}

// placeExportTempFile moves a completed temp file into dstPath. When force is
// false it uses atomic os.Link so a racing file creation cannot be silently
// clobbered; on filesystems without hardlink support it falls back to lstat +
// rename.
func placeExportTempFile(tmpPath, dstPath string, force bool) error {
	if !force {
		if err := os.Link(tmpPath, dstPath); err != nil {
			if errors.Is(err, os.ErrExist) {
				return exportStatusError{
					code: http.StatusConflict,
					msg:  fmt.Sprintf("file already exists at %s: choose another path or enable overwrite", dstPath),
				}
			}
			// Fallback to rename only if hardlinks aren't supported on the filesystem.
			if _, statErr := os.Lstat(dstPath); statErr == nil {
				return exportStatusError{
					code: http.StatusConflict,
					msg:  fmt.Sprintf("file already exists at %s: choose another path or enable overwrite", dstPath),
				}
			}
			if rerr := os.Rename(tmpPath, dstPath); rerr != nil {
				return fmt.Errorf("placing export file: %w", rerr)
			}
			return nil
		}
		_ = os.Remove(tmpPath)
		return nil
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return fmt.Errorf("placing export file: %w", err)
	}
	return nil
}

func writeExportWriteError(w http.ResponseWriter, err error) {
	var se exportStatusError
	if errors.As(err, &se) {
		writeJSONError(w, se.code, se.msg)
		return
	}
	writeJSONError(w, http.StatusInternalServerError, err.Error())
}

// applySwapAz wraps az (and rotates by 180° when swapped) into (-180, 180],
// matching JS R7.applySwapAz / wrapAz180 identically at the ±180° boundary.
func applySwapAz(az float64, swapped bool) float64 {
	v := az
	if swapped {
		v += 180.0
	}
	v = math.Mod(v, 360.0)
	if v <= -180.0 {
		v += 360.0
	}
	if v > 180.0 {
		v -= 360.0
	}
	if v == -180.0 || v == 0.0 {
		if v == -180.0 {
			return 180.0
		}
		return 0.0 // avoid -0
	}
	return v
}

// compassDeg converts mic-relative azimuth (positive anticlockwise / left) and
// mic heading (degrees clockwise from North) into compass bearing [0, 360).
func compassDeg(headingDeg, effAzDeg float64) float64 {
	c := math.Mod(headingDeg-effAzDeg, 360.0)
	if c < 0 {
		c += 360.0
	}
	return c
}

func formatClockAt(clockStart string, offsetS float64) string {
	if clockStart == "" {
		return ""
	}
	parts := strings.Split(clockStart, ":")
	if len(parts) != 3 {
		return ""
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	sec, err3 := strconv.ParseFloat(parts[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return ""
	}
	total := float64(h*3600+m*60) + sec + offsetS
	total = math.Mod(total, 86400.0)
	if total < 0 {
		total += 86400.0
	}
	whole := int(math.Floor(total + 0.5))
	whole %= 86400
	hh := whole / 3600
	mm := (whole % 3600) / 60
	ss := whole % 60
	return fmt.Sprintf("%02d:%02d:%02d", hh, mm, ss)
}

func escapeMDCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}
