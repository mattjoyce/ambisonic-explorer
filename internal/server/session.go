package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/cache"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

const autoGainTimeout = 60 * time.Second

type autoGainCall struct {
	done   chan struct{}
	gainDB float64
	err    error
}

// ChunkInfo describes one completed pass-2 analysis chunk.
type ChunkInfo struct {
	Index int     `json:"index"`
	FromS float64 `json:"from_s"`
	ToS   float64 `json:"to_s"`
	Count int     `json:"count"`
}

// AnalysisStatus is the JSON payload returned by GET/POST /api/analysis and
// streamed by GET /api/analysis/events.
type AnalysisStatus struct {
	SessionID          string      `json:"session_id"`
	RunID              uint64      `json:"run_id"`
	State              string      `json:"state"` // running | ready | failed | canceled
	Phase              string      `json:"phase"` // idle | pass1 | pass2 | ready | failed | canceled
	Progress           float64     `json:"progress"`
	CacheHit           bool        `json:"cache_hit"`
	CacheReason        string      `json:"cache_reason,omitempty"`
	Error              string      `json:"error,omitempty"`
	Params             ambi.Params `json:"params"`
	Plan               ambi.Plan   `json:"plan"`
	LevelMinDB         float64     `json:"level_min_db"`
	PointCount         uint64      `json:"point_count"`
	LowConfidenceCount uint64      `json:"low_confidence_count"`
	ClippedCount       int         `json:"clipped_count"`
	TotalChunks        int         `json:"total_chunks"`
	Chunks             []ChunkInfo `json:"chunks"`
}

// AnalysisEvent is one SSE event broadcast to connected clients.
type AnalysisEvent struct {
	Kind   string         `json:"kind"` // status | chunk
	Status AnalysisStatus `json:"status"`
	Chunk  *ChunkInfo     `json:"chunk,omitempty"`
}

// FileResponse is the JSON payload returned by GET /api/file and POST /api/open.
type FileResponse struct {
	SessionID     string            `json:"session_id"`
	Path          string            `json:"path"`
	Name          string            `json:"name"`
	Format        FileFormatInfo    `json:"format"`
	RecorderClock RecorderClockInfo `json:"recorder_clock"`
	Layout        LayoutInfo        `json:"layout"`
	Problems      []string          `json:"problems"`
	Cache         CacheInfo         `json:"cache"`
	Markers       cache.MarkersData `json:"markers"`
	Audio         AudioInfo         `json:"audio"`
	Spec          ambi.SpecLayout   `json:"spec"`
}

// AudioInfo reports the active audio defaults and cached per-file auto-gain
// (once computed) for the open recording.
type AudioInfo struct {
	HighpassHz         float64  `json:"highpass_hz"`
	AutoGainPercentile float64  `json:"auto_gain_percentile"`
	LimitDBFS          float64  `json:"limit_dbfs"`
	AutoGainDB         *float64 `json:"auto_gain_db,omitempty"`
}

// FileFormatInfo summarises the recording's audio format.
type FileFormatInfo struct {
	SampleRate    int     `json:"sample_rate"`
	Channels      int     `json:"channels"`
	BitsPerSample int     `json:"bits_per_sample"`
	Float         bool    `json:"float"`
	Frames        int64   `json:"frames"`
	DurationS     float64 `json:"duration_s"`
	DataOffset    int64   `json:"data_offset"`
	RecMode       string  `json:"rec_mode,omitempty"`
	MicPosition   string  `json:"mic_position,omitempty"`
}

// RecorderClockInfo is the recorder's own bext clock (untrusted hint; GOTCHAS.md 7).
type RecorderClockInfo struct {
	Date          string `json:"date,omitempty"`
	Time          string `json:"time,omitempty"`
	TimeReference uint64 `json:"time_reference,omitempty"`
}

// LayoutInfo is the active capsule layout.
type LayoutInfo struct {
	ID     string   `json:"id"`
	Format string   `json:"format"`
	Tracks []string `json:"tracks"`
	Mic    string   `json:"mic"`
	From   string   `json:"from"`
}

// CacheInfo describes the recording's cache folder and state.
type CacheInfo struct {
	Dir      string `json:"dir"`
	Fallback bool   `json:"fallback"`
	Hit      bool   `json:"hit"`
	Reason   string `json:"reason,omitempty"`
	State    string `json:"state"`
}

type specRangeCall struct {
	done chan struct{}
	rng  ambi.SpecRange
	err  error
}

type specTileCall struct {
	done chan struct{}
	png  []byte
	err  error
}

type session struct {
	id         string
	path       string
	reader     *ambi.Reader
	info       ambi.Info
	layout     ambi.Layout
	folder     cache.Folder
	fp         cache.SourceFingerprint
	loaded     config.Loaded
	appVersion string
	markersErr error
	specLayout ambi.SpecLayout

	// audioCtx is canceled when the session stops or closes so any blocked
	// /api/audio, /api/spec, /api/track, /api/presence or /api/export call
	// unblocks promptly.
	audioCtx    context.Context
	audioCancel context.CancelFunc

	// autoGainMu serialises starting/joining the session-owned single-flight
	// EstimateAutoGain call so chunked audio computes auto-gain at most once
	// per recording and request aborts never waste or block the scan (A2).
	autoGainMu    sync.Mutex
	autoGainCall  *autoGainCall
	autoGainReady bool
	autoGainDB    float64

	// specRangeMu and specTileMu deduplicate spectrogram calibration and
	// concurrent requests for the same tile.
	specRangeMu    sync.Mutex
	specRangeCall  *specRangeCall
	specRangeReady bool
	specRange      ambi.SpecRange

	specTileMu    sync.Mutex
	specTileCalls map[string]*specTileCall

	// Ref-counting ensures reader is closed only after all in-flight HTTP
	// handlers and background analysis goroutines finish.
	refMu  sync.Mutex
	refs   int
	closed bool
	wg     sync.WaitGroup

	// startMu serializes startAnalysis and close()'s cancellation so two
	// concurrent POST /api/analysis calls or a racing close() can never
	// launch overlapping workers on the same cache folder.
	startMu sync.Mutex

	// markersMu serializes PUT /api/markers disk writes with memory updates
	// so concurrent PUTs cannot leave disk and memory holding different data (M3).
	markersMu sync.Mutex

	// Analysis state protected by mu.
	mu            sync.RWMutex
	markers       cache.MarkersData
	runID         uint64
	state         string
	progress      float64
	cacheHit      bool
	cacheReason   string
	errMsg        string
	params        ambi.Params
	plan          ambi.Plan
	pointsCount   uint64
	pointsLowConf uint64
	pointsClipped int
	totalChunks   int
	chunks        []ChunkInfo
	liveRaw       []byte
	cancelRun     context.CancelFunc
	runDone       chan struct{}
	subs          map[chan AnalysisEvent]struct{}
	subsClosed    bool
}

func newSession(id, path string, r *ambi.Reader, info ambi.Info, layout ambi.Layout,
	folder cache.Folder, fp cache.SourceFingerprint, loaded config.Loaded, appVersion string,
	markers cache.MarkersData, markersErr error,
) *session {
	audioCtx, audioCancel := context.WithCancel(context.Background())
	s := &session{
		id:            id,
		path:          path,
		reader:        r,
		info:          info,
		layout:        layout,
		folder:        folder,
		fp:            fp,
		loaded:        loaded,
		appVersion:    appVersion,
		markers:       markers,
		markersErr:    markersErr,
		specLayout:    ambi.PlanSpec(info),
		audioCtx:      audioCtx,
		audioCancel:   audioCancel,
		specTileCalls: make(map[string]*specTileCall),
		refs:          1, // held by Server until close()
		state:         "idle",
		subs:          make(map[chan AnalysisEvent]struct{}),
	}
	s.wg.Add(1)
	return s
}

func (s *session) acquire() bool {
	s.refMu.Lock()
	defer s.refMu.Unlock()
	if s.closed {
		return false
	}
	s.refs++
	s.wg.Add(1)
	return true
}

func (s *session) release() {
	s.refMu.Lock()
	s.refs--
	done := s.refs == 0
	s.refMu.Unlock()
	s.wg.Done()
	if done {
		_ = s.reader.Close()
	}
}

func (s *session) stopStreams() {
	s.audioCancel()
	s.mu.Lock()
	cancel := s.cancelRun
	s.subsClosed = true
	for ch := range s.subs {
		delete(s.subs, ch)
		close(ch)
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *session) close() {
	s.refMu.Lock()
	if s.closed {
		s.refMu.Unlock()
		return
	}
	s.closed = true
	s.refs--
	done := s.refs == 0
	s.refMu.Unlock()

	s.audioCancel()

	s.startMu.Lock()
	s.cancelCurrentRun()
	s.startMu.Unlock()

	// Close all SSE subscriber channels BEFORE waiting on wg so connected
	// /api/analysis/events handlers exit promptly and release their session ref.
	s.mu.Lock()
	s.subsClosed = true
	for ch := range s.subs {
		delete(s.subs, ch)
		close(ch)
	}
	s.mu.Unlock()

	s.wg.Done()
	if done {
		_ = s.reader.Close()
	} else {
		s.wg.Wait()
	}
}

func (s *session) ensureAutoGain(waitCtx context.Context) (float64, error) {
	s.mu.RLock()
	if s.autoGainReady {
		g := s.autoGainDB
		s.mu.RUnlock()
		return g, nil
	}
	s.mu.RUnlock()

	s.autoGainMu.Lock()
	s.mu.RLock()
	if s.autoGainReady {
		g := s.autoGainDB
		s.mu.RUnlock()
		s.autoGainMu.Unlock()
		return g, nil
	}
	s.mu.RUnlock()

	call := s.autoGainCall
	if call == nil {
		if !s.acquire() {
			s.autoGainMu.Unlock()
			return 0, context.Canceled
		}
		call = &autoGainCall{done: make(chan struct{})}
		s.autoGainCall = call
		go s.runAutoGainWorker(call)
	}
	s.autoGainMu.Unlock()

	select {
	case <-call.done:
		return call.gainDB, call.err
	case <-waitCtx.Done():
		return 0, waitCtx.Err()
	}
}

func (s *session) runAutoGainWorker(call *autoGainCall) {
	defer s.release()

	estCtx, cancel := context.WithTimeout(s.audioCtx, autoGainTimeout)
	defer cancel()

	audioCfg := s.loaded.Config.Audio
	g, err := ambi.EstimateAutoGain(estCtx, s.reader, s.layout, ambi.AutoGainParams{
		HighpassHz: audioCfg.HighpassHz,
		Percentile: audioCfg.AutoGainPercentile,
		LimitDBFS:  audioCfg.LimitDBFS,
	})

	s.autoGainMu.Lock()
	if err != nil {
		call.err = err
		if s.autoGainCall == call {
			s.autoGainCall = nil
		}
	} else {
		call.gainDB = g
		s.mu.Lock()
		s.autoGainDB = g
		s.autoGainReady = true
		s.mu.Unlock()
	}
	s.autoGainMu.Unlock()
	close(call.done)
}

func (s *session) cancelCurrentRun() {
	s.mu.Lock()
	cancel := s.cancelRun
	done := s.runDone
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (s *session) startAnalysis(params ambi.Params, plan ambi.Plan, expected cache.Meta, force bool) {
	s.startMu.Lock()
	defer s.startMu.Unlock()

	// If an identical analysis is already running and force is false, do not
	// cancel and discard progress (Fable R5.5 S1).
	if !force {
		s.mu.RLock()
		sameRunning := s.state == "running" && s.params == params && s.plan == plan
		s.mu.RUnlock()
		if sameRunning {
			return
		}
	}

	s.cancelCurrentRun()

	totalChunks := 1
	if plan.ChunkFrames > 0 && plan.Frames > 0 {
		totalChunks = (plan.Frames + plan.ChunkFrames - 1) / plan.ChunkFrames
	}
	reason := "forced re-analysis"
	if !force {
		valid, existing, checkReason := s.folder.Check(expected)
		if valid {
			s.applyCacheHit(params, plan, existing, totalChunks)
			return
		}
		reason = checkReason
	}
	if !s.acquire() {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.resetForRun(params, plan, reason, totalChunks, cancel, done)
	go s.runAnalysisWorker(ctx, done, params, plan, expected, totalChunks)
}

func (s *session) applyCacheHit(params ambi.Params, plan ambi.Plan, existing cache.Meta, totalChunks int) {
	s.mu.Lock()
	s.runID++
	s.state = "ready"
	s.progress = 1
	s.cacheHit = true
	s.cacheReason = "up to date"
	s.errMsg = ""
	s.params = params
	s.plan = plan
	s.pointsCount = existing.PointsCount
	s.pointsLowConf = existing.PointsLowConfidence
	s.pointsClipped = existing.PointsClipped
	s.totalChunks = totalChunks
	s.chunks = []ChunkInfo{{
		Index: 0,
		FromS: 0,
		ToS:   float64(s.info.Frames) / float64(s.info.SampleRate),
		Count: int(existing.PointsCount), //nolint:gosec // G115: UI summary count for valid points.bin
	}}
	s.liveRaw = nil
	st := s.statusLocked()
	s.broadcastLocked(AnalysisEvent{Kind: "status", Status: st})
	s.mu.Unlock()
}

func (s *session) resetForRun(params ambi.Params, plan ambi.Plan, reason string, totalChunks int,
	cancel context.CancelFunc, done chan struct{},
) {
	s.mu.Lock()
	s.runID++
	s.state = "running"
	s.progress = 0
	s.cacheHit = false
	s.cacheReason = reason
	s.errMsg = ""
	s.params = params
	s.plan = plan
	s.pointsCount = 0
	s.pointsLowConf = 0
	s.pointsClipped = 0
	s.totalChunks = totalChunks
	s.chunks = nil
	s.liveRaw = nil
	s.cancelRun = cancel
	s.runDone = done
	st := s.statusLocked()
	s.broadcastLocked(AnalysisEvent{Kind: "status", Status: st})
	s.mu.Unlock()
}

func (s *session) runAnalysisWorker(ctx context.Context, done chan struct{},
	params ambi.Params, plan ambi.Plan, expected cache.Meta, totalChunks int,
) {
	defer close(done)
	defer s.release()

	w, err := ambi.CreatePoints(s.folder.PointsPath())
	if err != nil {
		s.finishError(err, false)
		return
	}
	chunkIdx := 0
	streamErr := ambi.Stream(ctx, s.reader, s.layout, params, 0, func(chunk []ambi.Point) error {
		err := s.recordChunk(w, chunk, chunkIdx, params, plan, totalChunks)
		chunkIdx++
		return err
	})
	if streamErr != nil {
		w.Abort()
		s.finishError(streamErr, errors.Is(ctx.Err(), context.Canceled))
		return
	}
	// Remove any older meta.json before renaming the new points.bin into place
	// so a crash between rename and WriteMeta cannot leave mismatched metadata (C1).
	if err := s.folder.RemoveMeta(); err != nil {
		w.Abort()
		s.finishError(err, false)
		return
	}
	if err := w.Close(); err != nil {
		s.finishError(err, false)
		return
	}
	s.finalizeRun(expected, w.Clipped())
}

func (s *session) recordChunk(w *ambi.PointsWriter, chunk []ambi.Point, chunkIdx int,
	params ambi.Params, plan ambi.Plan, totalChunks int,
) error {
	if err := w.Write(chunk); err != nil {
		return err
	}
	raw, _, err := ambi.EncodePointsRecords(chunk)
	if err != nil {
		return err
	}
	var lowConf uint64
	for _, p := range chunk {
		if p.LowConfidence() {
			lowConf++
		}
	}
	sr := float64(s.info.SampleRate)
	durS := float64(s.info.Frames) / sr
	fromS := float64(chunkIdx*plan.ChunkFrames*params.Hop) / sr
	toS := min(durS, float64((chunkIdx+1)*plan.ChunkFrames*params.Hop+params.N)/sr)
	if len(chunk) > 0 {
		fromS = min(fromS, chunk[0].T)
		toS = max(toS, chunk[len(chunk)-1].T)
	}
	ci := ChunkInfo{Index: chunkIdx, FromS: fromS, ToS: toS, Count: len(chunk)}
	prog := min(0.99, float64(chunkIdx+1)/float64(max(1, totalChunks)))

	s.mu.Lock()
	s.liveRaw = append(s.liveRaw, raw...)
	s.pointsCount += uint64(len(chunk))
	s.pointsLowConf += lowConf
	s.pointsClipped = w.Clipped()
	s.progress = prog
	s.chunks = append(s.chunks, ci)
	st := s.statusLocked()
	ciCopy := ci
	s.broadcastLocked(AnalysisEvent{Kind: "chunk", Status: st, Chunk: &ciCopy})
	s.mu.Unlock()
	return nil
}

func (s *session) finalizeRun(expected cache.Meta, clipped int) {
	count, size, err := ambi.ValidatePointsFile(s.folder.PointsPath())
	if err != nil {
		s.finishError(err, false)
		return
	}
	expected.PointsCount = count
	expected.PointsLowConfidence = s.getLowConf()
	expected.PointsClipped = clipped
	expected.PointsFileSize = size
	if err := s.folder.WriteMeta(expected); err != nil {
		s.finishError(err, false)
		return
	}

	s.mu.Lock()
	s.state = "ready"
	s.progress = 1
	s.pointsCount = count
	s.pointsClipped = clipped
	s.liveRaw = nil
	st := s.statusLocked()
	s.broadcastLocked(AnalysisEvent{Kind: "status", Status: st})
	s.mu.Unlock()
}

func (s *session) getLowConf() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.pointsLowConf
}

func (s *session) finishError(err error, canceled bool) {
	s.mu.Lock()
	if canceled {
		s.state = "canceled"
		s.errMsg = "analysis canceled"
	} else {
		s.state = "failed"
		s.errMsg = err.Error()
	}
	s.liveRaw = nil
	st := s.statusLocked()
	s.broadcastLocked(AnalysisEvent{Kind: "status", Status: st})
	s.mu.Unlock()
}

func (s *session) status() AnalysisStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.statusLocked()
}

func (s *session) statusLocked() AnalysisStatus {
	chunksCopy := make([]ChunkInfo, len(s.chunks))
	copy(chunksCopy, s.chunks)
	phase := s.state
	if s.state == "running" {
		if len(s.chunks) == 0 {
			phase = "pass1"
		} else {
			phase = "pass2"
		}
	}
	return AnalysisStatus{
		SessionID:          s.id,
		RunID:              s.runID,
		State:              s.state,
		Phase:              phase,
		Progress:           s.progress,
		CacheHit:           s.cacheHit,
		CacheReason:        s.cacheReason,
		Error:              s.errMsg,
		Params:             s.params,
		Plan:               s.plan,
		LevelMinDB:         ambi.PointLevelMinDB,
		PointCount:         s.pointsCount,
		LowConfidenceCount: s.pointsLowConf,
		ClippedCount:       s.pointsClipped,
		TotalChunks:        s.totalChunks,
		Chunks:             chunksCopy,
	}
}

func (s *session) fileResponse() FileResponse {
	s.mu.RLock()
	cacheHit, cacheReason, state := s.cacheHit, s.cacheReason, s.state
	markers, markersErr := s.markers, s.markersErr
	autoGainReady, autoGainDB := s.autoGainReady, s.autoGainDB
	s.mu.RUnlock()

	probs := make([]string, 0, len(s.info.Problems)+1)
	for _, p := range s.info.Problems {
		probs = append(probs, p.String())
	}
	if markersErr != nil {
		probs = append(probs, fmt.Sprintf("markers.json: %v", markersErr))
	}

	return FileResponse{
		SessionID: s.id,
		Path:      s.path,
		Name:      filepath.Base(s.path),
		Format: FileFormatInfo{
			SampleRate:    s.info.SampleRate,
			Channels:      s.info.Channels,
			BitsPerSample: s.info.BitsPerSample,
			Float:         s.info.Float,
			Frames:        s.info.Frames,
			DurationS:     float64(s.info.Frames) / float64(s.info.SampleRate),
			DataOffset:    s.info.DataOffset,
			RecMode:       s.info.RecMode,
			MicPosition:   s.info.MicPosition,
		},
		RecorderClock: RecorderClockInfo{
			Date:          s.info.Date,
			Time:          s.info.Time,
			TimeReference: s.info.TimeReference,
		},
		Layout: LayoutInfo{
			ID:     s.layout.ID,
			Format: s.layout.Format,
			Tracks: append([]string(nil), s.layout.Tracks...),
			Mic:    s.layout.Mic,
			From:   s.layout.From,
		},
		Problems: probs,
		Cache: CacheInfo{
			Dir:      s.folder.Dir,
			Fallback: s.folder.Fallback,
			Hit:      cacheHit,
			Reason:   cacheReason,
			State:    state,
		},
		Markers: markers,
		Audio:   s.audioInfoSummary(autoGainReady, autoGainDB),
		Spec:    s.specLayout,
	}
}

func (s *session) audioInfoSummary(autoGainReady bool, autoGainDB float64) AudioInfo {
	audioCfg := s.loaded.Config.Audio
	info := AudioInfo{
		HighpassHz:         audioCfg.HighpassHz,
		AutoGainPercentile: audioCfg.AutoGainPercentile,
		LimitDBFS:          audioCfg.LimitDBFS,
	}
	if autoGainReady {
		g := autoGainDB
		info.AutoGainDB = &g
	}
	return info
}

func (s *session) subscribe() (chan AnalysisEvent, AnalysisStatus) {
	ch := make(chan AnalysisEvent, 16)
	s.mu.Lock()
	st := s.statusLocked()
	if s.subsClosed {
		close(ch)
	} else {
		s.subs[ch] = struct{}{}
	}
	s.mu.Unlock()
	return ch, st
}

func (s *session) unsubscribe(ch chan AnalysisEvent) {
	s.mu.Lock()
	if _, ok := s.subs[ch]; ok {
		delete(s.subs, ch)
		close(ch)
	}
	s.mu.Unlock()
}

func (s *session) broadcastLocked(ev AnalysisEvent) {
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
			// Drop oldest queued event so slow browsers always see the latest progress.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

func (s *session) pointsRange(fromS, toS float64) ([]byte, uint64, uint64, error) {
	s.mu.RLock()
	state := s.state
	runID := s.runID
	var liveCopy []byte
	if state == "running" {
		liveCopy = append([]byte(nil), s.liveRaw...)
	}
	errMsg := s.errMsg
	s.mu.RUnlock()

	switch state {
	case "ready":
		raw, count, err := ambi.ReadPointsRangeBin(s.folder.PointsPath(), fromS, toS)
		return raw, count, runID, err
	case "running":
		raw, count, err := ambi.SlicePointsRecords(liveCopy, fromS, toS)
		return raw, count, runID, err
	case "failed":
		return nil, 0, runID, fmt.Errorf("analysis failed: %s", errMsg)
	default:
		raw, count, err := ambi.SlicePointsRecords(nil, fromS, toS)
		return raw, count, runID, err
	}
}
