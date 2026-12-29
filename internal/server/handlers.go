package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/cache"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

const maxJSONBodyBytes = 1 << 20 // 1 MB cap on JSON request bodies

func (s *Server) handleFile(w http.ResponseWriter, _ *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()
	writeJSON(w, http.StatusOK, sess.fileResponse())
}

type openRequest struct {
	Path   string `json:"path"`
	Layout string `json:"layout,omitempty"`
}

func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req openRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	resp, err := s.Open(req.Path, req.Layout)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAnalysisGet(w http.ResponseWriter, _ *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()
	writeJSON(w, http.StatusOK, sess.status())
}

type analysisRequest struct {
	FLoHz         *float64 `json:"f_lo_hz,omitempty"`
	FHiHz         *float64 `json:"f_hi_hz,omitempty"`
	SNRdB         *float64 `json:"snr_db,omitempty"`
	MinDirect     *float64 `json:"min_direct,omitempty"`
	Top           *int     `json:"top,omitempty"`
	FrameRateHz   *float64 `json:"frame_rate_hz,omitempty"`
	FFTSizeAt48k  *int     `json:"fft_size_at_48k,omitempty"`
	Median        *string  `json:"median,omitempty"`
	MedianStride  *int     `json:"median_stride,omitempty"`
	MedianWindowS *float64 `json:"median_window_s,omitempty"`
	Force         bool     `json:"force,omitempty"`
}

func (s *Server) handleAnalysisPost(w http.ResponseWriter, r *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()

	var req analysisRequest
	if r.Body != nil {
		if err := decodeStrictJSONAllowEmpty(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	cfg := sess.loaded.Config
	applyAnalysisOverrides(&cfg.Analysis, &req)
	if err := cfg.Check(); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	params := cfg.Analysis.Params(sess.info.SampleRate)
	plan, err := ambi.PlanAnalysis(sess.reader, sess.layout, params)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	prov := apiProvenance(sess.loaded, &req)
	expected := cache.BuildExpectedMeta(sess.fp, sess.info, sess.layout, params, plan, prov, sess.appVersion)
	sess.startAnalysis(params, plan, expected, req.Force)
	st := sess.status()
	statusCode := http.StatusAccepted
	if st.State == "ready" {
		statusCode = http.StatusOK
	}
	writeJSON(w, statusCode, st)
}

func applyAnalysisOverrides(a *config.Analysis, req *analysisRequest) {
	if req.FLoHz != nil {
		a.FLoHz = *req.FLoHz
	}
	if req.FHiHz != nil {
		a.FHiHz = *req.FHiHz
	}
	if req.SNRdB != nil {
		a.SNRdB = *req.SNRdB
	}
	if req.MinDirect != nil {
		a.MinDirect = *req.MinDirect
	}
	if req.Top != nil {
		a.Top = *req.Top
	}
	if req.FrameRateHz != nil {
		a.FrameRateHz = *req.FrameRateHz
	}
	if req.FFTSizeAt48k != nil {
		a.FFTSizeAt48k = *req.FFTSizeAt48k
	}
	if req.Median != nil {
		a.Median = *req.Median
	}
	if req.MedianStride != nil {
		a.MedianStride = *req.MedianStride
	}
	if req.MedianWindowS != nil {
		a.MedianWindowS = *req.MedianWindowS
	}
}

func apiProvenance(loaded config.Loaded, req *analysisRequest) []cache.ParamProvenance {
	prov := cache.AnalysisProvenance(loaded)
	set := func(key, val string) {
		for i := range prov {
			if prov[i].Key == key {
				prov[i].Value = val
				prov[i].From = "POST /api/analysis"
				return
			}
		}
		prov = append(prov, cache.ParamProvenance{Key: key, Value: val, From: "POST /api/analysis"})
	}
	if req.FLoHz != nil {
		set("analysis.f_lo_hz", strconv.FormatFloat(*req.FLoHz, 'g', -1, 64))
	}
	if req.FHiHz != nil {
		set("analysis.f_hi_hz", strconv.FormatFloat(*req.FHiHz, 'g', -1, 64))
	}
	if req.SNRdB != nil {
		set("analysis.snr_db", strconv.FormatFloat(*req.SNRdB, 'g', -1, 64))
	}
	if req.MinDirect != nil {
		set("analysis.min_direct", strconv.FormatFloat(*req.MinDirect, 'g', -1, 64))
	}
	if req.Top != nil {
		set("analysis.top", strconv.Itoa(*req.Top))
	}
	if req.FrameRateHz != nil {
		set("analysis.frame_rate_hz", strconv.FormatFloat(*req.FrameRateHz, 'g', -1, 64))
	}
	if req.FFTSizeAt48k != nil {
		set("analysis.fft_size_at_48k", strconv.Itoa(*req.FFTSizeAt48k))
	}
	if req.Median != nil {
		set("analysis.median", *req.Median)
	}
	if req.MedianStride != nil {
		set("analysis.median_stride", strconv.Itoa(*req.MedianStride))
	}
	if req.MedianWindowS != nil {
		set("analysis.median_window_s", strconv.FormatFloat(*req.MedianWindowS, 'g', -1, 64))
	}
	return prov
}

func (s *Server) handleAnalysisEvents(w http.ResponseWriter, r *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming events are not supported by this HTTP connection")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, initial := sess.subscribe()
	defer sess.unsubscribe(ch)

	if err := writeSSEEvent(w, "status", AnalysisEvent{Kind: "status", Status: initial}); err != nil {
		return
	}
	flusher.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			if err := writeSSEEvent(w, ev.Kind, ev); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeSSEEvent(w io.Writer, name string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
	return err
}

func (s *Server) handlePoints(w http.ResponseWriter, r *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()

	q := r.URL.Query()
	fromS, err := parseOptionalFloat(q.Get("from"), 0)
	if err != nil || math.IsNaN(fromS) || math.IsInf(fromS, 0) {
		writeJSONError(w, http.StatusBadRequest, "from must be a finite number of seconds")
		return
	}
	toS, err := parseOptionalFloat(q.Get("to"), math.Inf(1))
	if err != nil || math.IsNaN(toS) || math.IsInf(toS, -1) {
		writeJSONError(w, http.StatusBadRequest, "to must be a number of seconds")
		return
	}
	if toS < fromS {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("time range %.3f to %.3f s is backwards: set to >= from", fromS, toS))
		return
	}

	raw, count, runID, err := sess.pointsRange(fromS, toS)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("could not read points: %v", err))
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.Header().Set("X-Points-Count", strconv.FormatUint(count, 10))
	w.Header().Set("X-Level-Min-DB", strconv.FormatFloat(ambi.PointLevelMinDB, 'f', 1, 64))
	w.Header().Set("X-Session-ID", sess.id)
	w.Header().Set("X-Run-ID", strconv.FormatUint(runID, 10))
	_, _ = w.Write(raw) //nolint:gosec // G705: binary AMBP points.bin payload, not HTML
}

func (s *Server) handleMarkersGet(w http.ResponseWriter, _ *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()
	sess.mu.RLock()
	m := sess.markers
	sess.mu.RUnlock()
	writeJSON(w, http.StatusOK, m)
}

type markersPutRequest struct {
	SessionID string              `json:"session_id"`
	Version   *int                `json:"version"`
	Settings  *cache.FileSettings `json:"settings"`
	Markers   *[]cache.Marker     `json:"markers"`
}

func (s *Server) handleMarkersPut(w http.ResponseWriter, r *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()

	var req *markersPutRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req == nil {
		writeJSONError(w, http.StatusBadRequest, "markers request body must be a JSON object, not null")
		return
	}
	wantSession := strings.TrimSpace(req.SessionID)
	if wantSession == "" {
		writeJSONError(w, http.StatusBadRequest, "markers request must include session_id")
		return
	}
	if wantSession != sess.id {
		writeJSONError(w, http.StatusConflict, "recording changed: reload before saving markers")
		return
	}
	if req.Version == nil && req.Settings == nil && req.Markers == nil {
		writeJSONError(w, http.StatusBadRequest, "markers request body is empty: include settings or markers to save")
		return
	}

	sess.markersMu.Lock()
	defer sess.markersMu.Unlock()

	sess.mu.RLock()
	cur := sess.markers
	sess.mu.RUnlock()

	m := mergeMarkersPut(cur, req)
	if err := cache.ValidateMarkers(m); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := sess.folder.SaveMarkers(m); err != nil {
		if errors.Is(err, cache.ErrNewerMarkersVersion) {
			writeJSONError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("could not save markers.json: %v", err))
		return
	}
	sess.mu.Lock()
	sess.markers = m
	sess.markersErr = nil
	sess.mu.Unlock()
	writeJSON(w, http.StatusOK, m)
}

func mergeMarkersPut(cur cache.MarkersData, req *markersPutRequest) cache.MarkersData {
	m := cache.MarkersData{
		Version:  cur.Version,
		Settings: cur.Settings,
		Markers:  cur.Markers,
	}
	if m.Version == 0 {
		m.Version = cache.MarkersVersion
	}
	if m.Markers == nil {
		m.Markers = []cache.Marker{}
	}
	if req.Version != nil {
		m.Version = *req.Version
		if m.Version == 0 {
			m.Version = cache.MarkersVersion
		}
	}
	if req.Settings != nil {
		m.Settings = *req.Settings
	}
	if req.Markers != nil {
		if *req.Markers == nil {
			m.Markers = []cache.Marker{}
		} else {
			m.Markers = *req.Markers
		}
	}
	return m
}

func parseOptionalFloat(raw string, def float64) (float64, error) {
	if strings.TrimSpace(raw) == "" {
		return def, nil
	}
	return strconv.ParseFloat(raw, 64)
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON request body: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("invalid JSON request body: unexpected trailing data")
	}
	return nil
}

func decodeStrictJSONAllowEmpty(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("invalid JSON request body: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("invalid JSON request body: unexpected trailing data")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
