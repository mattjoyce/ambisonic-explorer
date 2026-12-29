package server

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

const scanTimeout = 120 * time.Second

type freqRangeRequest struct {
	Lo float64 `json:"lo"`
	Hi float64 `json:"hi"`
}

type trackRequest struct {
	SessionID string             `json:"session_id,omitempty"`
	T0        float64            `json:"t0"`
	T1        float64            `json:"t1"`
	FLo       *float64           `json:"f_lo,omitempty"`
	FHi       *float64           `json:"f_hi,omitempty"`
	Exclude   []freqRangeRequest `json:"exclude,omitempty"`
	Threshold *float64           `json:"threshold,omitempty"`
	MinDirect *float64           `json:"min_direct,omitempty"`
}

type trackRowJSON struct {
	T      float64 `json:"t"`
	F0     float64 `json:"f0"`
	Az     float64 `json:"az"`
	El     float64 `json:"el"`
	Score  float64 `json:"score"`
	Direct float64 `json:"direct"`
}

type trackResponse struct {
	SessionID string           `json:"session_id"`
	Params    ambi.TrackParams `json:"params"`
	Count     int              `json:"count"`
	Rows      []trackRowJSON   `json:"rows"`
}

type presenceRequest struct {
	SessionID    string   `json:"session_id,omitempty"`
	CenterHz     float64  `json:"center_hz"`
	HalfBandHz   *float64 `json:"half_band_hz,omitempty"`
	GuardHz      *float64 `json:"guard_hz,omitempty"`
	SideBandHz   *float64 `json:"side_band_hz,omitempty"`
	ThresholdDB  *float64 `json:"threshold_db,omitempty"`
	FromS        float64  `json:"from_s,omitempty"`
	ToS          float64  `json:"to_s,omitempty"`
	MergeGapS    *int     `json:"merge_gap_s,omitempty"`
	MinDurationS *int     `json:"min_duration_s,omitempty"`
}

type presenceResponse struct {
	SessionID string                  `json:"session_id"`
	Params    ambi.PresenceParams     `json:"params"`
	Rows      []ambi.PresenceRow      `json:"rows"`
	Intervals []ambi.PresenceInterval `json:"intervals"`
}

func (s *Server) handleTrack(w http.ResponseWriter, r *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()

	var req trackRequest
	if err := decodeStrictJSONAllowEmpty(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if want := strings.TrimSpace(req.SessionID); want != "" && want != sess.id {
		writeJSONError(w, http.StatusConflict, "recording changed: retry tracking on the current recording")
		return
	}

	params, err := buildTrackParams(sess.info, req)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	rows, status, msg := s.runTrackScan(r.Context(), sess, params)
	if status != http.StatusOK {
		if status != 0 {
			writeJSONError(w, status, msg)
		}
		return
	}
	out := make([]trackRowJSON, len(rows))
	for i, row := range rows {
		out[i] = trackRowJSON{
			T:      row.T,
			F0:     row.F0,
			Az:     row.Az,
			El:     row.El,
			Score:  row.Score,
			Direct: row.Direct,
		}
	}
	writeJSON(w, http.StatusOK, trackResponse{
		SessionID: sess.id,
		Params:    params,
		Count:     len(out),
		Rows:      out,
	})
}

func buildTrackParams(info ambi.Info, req trackRequest) (ambi.TrackParams, error) {
	p := ambi.DefaultTrackParams(info.SampleRate)
	p.From = req.T0
	p.To = req.T1
	if req.FLo != nil {
		p.F0Lo = *req.FLo
	}
	if req.FHi != nil {
		p.F0Hi = *req.FHi
	}
	if req.Threshold != nil {
		p.Threshold = *req.Threshold
	}
	if req.MinDirect != nil {
		p.MinDirect = *req.MinDirect
	}
	if len(req.Exclude) > 0 {
		p.Exclude = make([]ambi.FreqRange, len(req.Exclude))
		for i, ex := range req.Exclude {
			p.Exclude[i] = ambi.FreqRange{Lo: ex.Lo, Hi: ex.Hi}
		}
	}
	if math.IsNaN(p.From) || math.IsInf(p.From, 0) || math.IsNaN(p.To) || math.IsInf(p.To, 0) {
		return ambi.TrackParams{}, errors.New("t0 and t1 must be finite numbers")
	}
	if err := p.Validate(info); err != nil {
		return ambi.TrackParams{}, err
	}
	return p, nil
}

func (s *Server) runTrackScan(reqCtx context.Context, sess *session, params ambi.TrackParams) ([]ambi.TrackRow, int, string) {
	scanCtx, cancel := context.WithTimeout(reqCtx, scanTimeout)
	stopAudio := context.AfterFunc(sess.audioCtx, cancel)
	defer stopAudio()
	defer cancel()

	select {
	case s.scanSem <- struct{}{}:
		defer func() { <-s.scanSem }()
	case <-scanCtx.Done():
		st, msg := classifyAudioError(reqCtx, sess.audioCtx, scanCtx, scanCtx.Err(), "tracker timed out waiting for a worker slot")
		return nil, st, msg
	}

	rows, err := ambi.Track(scanCtx, sess.reader, sess.layout, params)
	if err != nil {
		st, msg := classifyAudioError(reqCtx, sess.audioCtx, scanCtx, err, "could not run tone tracker")
		return nil, st, msg
	}
	return rows, http.StatusOK, ""
}

func buildPresenceParams(info ambi.Info, req presenceRequest) (ambi.PresenceParams, error) {
	p := ambi.DefaultPresenceParams(req.CenterHz)
	p.FromS = req.FromS
	p.ToS = req.ToS
	if req.HalfBandHz != nil {
		p.HalfBandHz = *req.HalfBandHz
	}
	if req.GuardHz != nil {
		p.GuardHz = *req.GuardHz
	}
	if req.SideBandHz != nil {
		p.SideBandHz = *req.SideBandHz
	}
	if req.ThresholdDB != nil {
		p.ThresholdDB = *req.ThresholdDB
	}
	if req.MergeGapS != nil {
		p.MergeGapS = *req.MergeGapS
	}
	if req.MinDurationS != nil {
		if *req.MinDurationS < 1 {
			return ambi.PresenceParams{}, errors.New("min_duration_s must be at least 1")
		}
		p.MinDurationS = *req.MinDurationS
	}
	if err := p.Validate(info); err != nil {
		return ambi.PresenceParams{}, err
	}
	return p, nil
}

func (s *Server) handlePresence(w http.ResponseWriter, r *http.Request) {
	sess := s.currentSession()
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "no recording is open yet: POST /api/open with a WAV path")
		return
	}
	defer sess.release()

	var req presenceRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if want := strings.TrimSpace(req.SessionID); want != "" && want != sess.id {
		writeJSONError(w, http.StatusConflict, "recording changed: retry tone presence scan on the current recording")
		return
	}

	params, err := buildPresenceParams(sess.info, req)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	res, status, msg := s.runPresenceScan(r.Context(), sess, params)
	if status != http.StatusOK {
		if status != 0 {
			writeJSONError(w, status, msg)
		}
		return
	}
	writeJSON(w, http.StatusOK, presenceResponse{
		SessionID: sess.id,
		Params:    res.Params,
		Rows:      res.Rows,
		Intervals: res.Intervals,
	})
}

func (s *Server) runPresenceScan(reqCtx context.Context, sess *session, params ambi.PresenceParams) (ambi.PresenceResult, int, string) {
	scanCtx, cancel := context.WithTimeout(reqCtx, scanTimeout)
	stopAudio := context.AfterFunc(sess.audioCtx, cancel)
	defer stopAudio()
	defer cancel()

	select {
	case s.scanSem <- struct{}{}:
		defer func() { <-s.scanSem }()
	case <-scanCtx.Done():
		st, msg := classifyAudioError(reqCtx, sess.audioCtx, scanCtx, scanCtx.Err(), "tone presence scan timed out waiting for a worker slot")
		return ambi.PresenceResult{}, st, msg
	}

	res, err := ambi.Presence(scanCtx, sess.reader, sess.layout, params, 0)
	if err != nil {
		st, msg := classifyAudioError(reqCtx, sess.audioCtx, scanCtx, err, "could not run tone presence scan")
		return ambi.PresenceResult{}, st, msg
	}
	return res, http.StatusOK, ""
}
