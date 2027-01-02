package server

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/live"
)

// LiveBeamStatus describes the live listening beam settings.
type LiveBeamStatus struct {
	Mode          string  `json:"mode"`
	Az            float64 `json:"az"`
	El            float64 `json:"el"`
	Pattern       float64 `json:"pattern"`
	HighpassHz    float64 `json:"hp"`
	AutoGain      bool    `json:"auto_gain"`
	GainDB        float64 `json:"gain_db"`
	AppliedGainDB float64 `json:"applied_gain_db"`
}

// LiveRecordingStatus describes optional 4-channel WAV recording state.
type LiveRecordingStatus struct {
	Active    bool    `json:"active"`
	Path      string  `json:"path,omitempty"`
	Frames    int64   `json:"frames,omitempty"`
	Seconds   float64 `json:"seconds,omitempty"`
	LastPath  string  `json:"last_path,omitempty"`
	LastBytes int64   `json:"last_bytes,omitempty"`
	Error     string  `json:"error,omitempty"`
}

// LiveStatusResponse is returned by GET /api/live/status and POST /api/live/config.
type LiveStatusResponse struct {
	Active        bool                `json:"active"`
	Device        string              `json:"device,omitempty"`
	SampleRate    int                 `json:"sample_rate,omitempty"`
	LayoutID      string              `json:"layout_id,omitempty"`
	LayoutName    string              `json:"layout_name,omitempty"`
	Tracks        []string            `json:"tracks,omitempty"`
	MaxHz         float64             `json:"max_hz,omitempty"`
	MinHz         float64             `json:"min_hz,omitempty"` // lowest frequency live analysis looks at
	SpecBins      int                 `json:"spec_bins,omitempty"`
	HopMS         float64             `json:"hop_ms,omitempty"`
	DSPDelayMS    float64             `json:"dsp_delay_ms,omitempty"`
	ElapsedS      float64             `json:"elapsed_s,omitempty"`
	Frames        uint64              `json:"frames,omitempty"`
	SwapFrontBack bool                `json:"swap_front_back"`
	HeadingDeg    *float64            `json:"heading_deg,omitempty"`
	SNRdB         float64             `json:"snr_db,omitempty"`
	MinDirect     float64             `json:"min_direct,omitempty"`
	Beam          LiveBeamStatus      `json:"beam"`
	Recording     LiveRecordingStatus `json:"recording"`
	// Ended is true once capture has stopped for good (the mic was unplugged,
	// ffmpeg died). Error then says why and what to do. While Ended is false,
	// a non-empty Error is a warning about a stall that may clear.
	Ended bool   `json:"ended,omitempty"`
	Error string `json:"error,omitempty"`
	// DroppedBlocks counts capture blocks thrown away because analysis or
	// disk fell more than two seconds behind. Each is a gap in a recording.
	DroppedBlocks uint64 `json:"dropped_blocks,omitempty"`
}

// liveBlock is one hop of captured audio handed from the reader to the
// analysis loop, or the error that ended capture.
type liveBlock struct {
	pcm     []float32
	burstMS float64
	err     error
}

const (
	// liveQueueBlocks is how many hops the reader may run ahead of analysis:
	// about two seconds at 20 hops a second.
	liveQueueBlocks = 40
	// liveStallAfter is how long without a block before the page is told.
	liveStallAfter = 3 * time.Second
)

type livePointWire [7]float64 // [x, y, z, freq, level_db, snr_db, direct]

type liveDomWire struct {
	Az     float64 `json:"az"`
	El     float64 `json:"el"`
	Freq   float64 `json:"freq"`
	Level  float64 `json:"level_db"`
	SNR    float64 `json:"snr_db"`
	Direct float64 `json:"direct"`
}

type liveFrameEvent struct {
	Seq            uint64          `json:"seq"`
	TimeS          float64         `json:"t"`
	EmittedMS      int64           `json:"emitted_ms"`
	DSPDelayMS     float64         `json:"dsp_delay_ms"`
	CaptureExtraMS float64         `json:"capture_extra_ms"`
	ProcMS         float64         `json:"proc_ms"`
	Points         []livePointWire `json:"pts"`
	Dominant       *liveDomWire    `json:"dom,omitempty"`
	Spec           string          `json:"spec"`
	RMSDB          [4]float64      `json:"rms_db"`
	PeakDB         [4]float64      `json:"peak_db"`
	AppliedGainDB  float64         `json:"applied_gain_db"`
	RecActive      bool            `json:"rec_active"`
	RecSeconds     float64         `json:"rec_seconds,omitempty"`
}

type liveSession struct {
	src        live.Source
	sampleRate int
	maxHz      float64
	minHz      float64
	specBins   int
	hop        int
	hopMS      float64
	dspDelayMS float64

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu            sync.Mutex
	layout        ambi.Layout
	layoutDirty   bool
	snrDB         float64
	minDirect     float64
	threshDirty   bool
	beamCfg       ambi.LiveBeamConfig
	beamDirty     bool
	headingDeg    *float64
	appliedGainDB float64
	elapsedS      float64
	frameCount    uint64
	captureErr    string
	ended         bool
	stalled       bool
	dropped       uint64
	notify        io.Writer

	recorder     *live.WAVRecorder
	recLastPath  string
	recLastBytes int64
	recErr       string

	subMu       sync.Mutex
	eventSubs   map[chan []byte]struct{}
	audioSubs   map[chan []byte]struct{}
	streamsDead bool
}

// StartLive starts a live 4-channel capture session on srv. If another live
// session was running, it is stopped first.
func (s *Server) StartLive(src live.Source, layoutID string, params ambi.LiveParams) (LiveStatusResponse, error) {
	if src == nil {
		return LiveStatusResponse{}, errors.New("live source is nil")
	}
	if layoutID == "" {
		layoutID = "h3vr-a-upright"
	}
	layout, err := ambi.LayoutByID(layoutID)
	if err != nil {
		return LiveStatusResponse{}, err
	}
	if params.SampleRate <= 0 {
		params = ambi.DefaultLiveParams(src.SampleRate())
	}
	proc, err := ambi.NewLiveProcessor(layout, params)
	if err != nil {
		return LiveStatusResponse{}, err
	}
	beamCfg := ambi.DefaultLiveBeamConfig()
	beam, err := ambi.NewLiveBeamRenderer(src.SampleRate(), layout, beamCfg)
	if err != nil {
		return LiveStatusResponse{}, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	ls := &liveSession{
		src:        src,
		sampleRate: src.SampleRate(),
		maxHz:      proc.MaxHz(),
		minHz:      params.FLo,
		specBins:   params.SpecBins,
		hop:        params.Hop,
		hopMS:      float64(params.Hop) * 1000.0 / float64(src.SampleRate()),
		dspDelayMS: proc.NominalDelayMS(),
		ctx:        ctx,
		cancel:     cancel,
		done:       make(chan struct{}),
		layout:     layout,
		snrDB:      params.SNRdB,
		minDirect:  params.MinDirect,
		beamCfg:    beamCfg,
		eventSubs:  make(map[chan []byte]struct{}),
		audioSubs:  make(map[chan []byte]struct{}),
		notify:     s.opts.Stderr,
	}

	s.openMu.Lock()
	s.mu.Lock()
	prevLive := s.liveSess
	s.liveSess = ls
	s.mu.Unlock()
	if prevLive != nil {
		prevLive.close()
	}
	s.openMu.Unlock()

	go ls.run(proc, beam)
	return ls.status(), nil
}

func (s *Server) currentLive() *liveSession {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.liveSess
}

func (ls *liveSession) finalizeRecorder() {
	ls.mu.Lock()
	rec := ls.recorder
	ls.recorder = nil
	ls.mu.Unlock()
	if rec != nil {
		p, _, b, err := rec.Close()
		ls.mu.Lock()
		ls.recLastPath = p
		ls.recLastBytes = b
		if err != nil {
			ls.recErr = "finishing the recording failed, so its last second may be missing: " + err.Error()
		}
		ls.mu.Unlock()
	}
}

func (ls *liveSession) applyPendingConfig(proc *ambi.LiveProcessor, beam *ambi.LiveBeamRenderer) *live.WAVRecorder {
	ls.mu.Lock()
	var applyLayout *ambi.Layout
	if ls.layoutDirty {
		l := ls.layout
		applyLayout = &l
		ls.layoutDirty = false
	}
	applyThresh := ls.threshDirty
	snrDB, minDir := ls.snrDB, ls.minDirect
	ls.threshDirty = false

	var applyBeam *ambi.LiveBeamConfig
	if ls.beamDirty {
		bc := ls.beamCfg
		applyBeam = &bc
		ls.beamDirty = false
	}
	rec := ls.recorder
	ls.mu.Unlock()

	if applyLayout != nil {
		_ = proc.SetLayout(*applyLayout)
		_ = beam.SetLayout(*applyLayout)
	}
	if applyThresh {
		_ = proc.SetThresholds(snrDB, minDir)
	}
	if applyBeam != nil {
		_ = beam.SetConfig(*applyBeam)
	}
	return rec
}

func (ls *liveSession) processBlock(block []float32, proc *ambi.LiveProcessor, beam *ambi.LiveBeamRenderer, captureExtraMS float64) {
	tProc := time.Now()
	// One bad sample must not poison the filters and gain for the rest of the
	// session, whichever channel it is on, so it is silenced here, once.
	for i, v := range block {
		if v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 {
			block[i] = 0
		}
	}
	rec := ls.applyPendingConfig(proc, beam)
	if rec != nil {
		if werr := rec.WriteFrames(block); werr != nil {
			ls.recorderFailed(rec, werr)
		}
	}
	if ls.hasAudioSubs() {
		pcm16 := beam.RenderBlock(block)
		pkt := make([]byte, len(pcm16)*2)
		for i, sample := range pcm16 {
			binary.LittleEndian.PutUint16(pkt[i*2:i*2+2], uint16(sample)) //nolint:gosec // G115: lossless int16 PCM bit pattern
		}
		ls.broadcastAudio(pkt)
	}
	frames, perr := proc.Push(block)
	if perr != nil || len(frames) == 0 {
		return
	}
	procMS := float64(time.Since(tProc).Microseconds()) / 1000.0
	appliedGain := beam.AppliedGainDB()
	for _, fr := range frames {
		ls.mu.Lock()
		ls.elapsedS = fr.TimeS
		ls.frameCount = fr.Seq
		ls.appliedGainDB = appliedGain
		recActive := ls.recorder != nil
		var recSec float64
		if ls.recorder != nil {
			_, _, recSec = ls.recorder.Stats()
		}
		ls.mu.Unlock()
		ls.broadcastFrame(fr, appliedGain, recActive, recSec, captureExtraMS, procMS)
	}
}

// recorderFailed closes a recorder that could not be written to and tells the
// page. A recorder the user stopped in the same instant is not a failure.
func (ls *liveSession) recorderFailed(rec *live.WAVRecorder, werr error) {
	ls.mu.Lock()
	if ls.recorder != rec {
		ls.mu.Unlock()
		return
	}
	ls.recorder = nil
	ls.mu.Unlock()
	p, _, b, _ := rec.Close()
	ls.mu.Lock()
	ls.recLastPath = p
	ls.recLastBytes = b
	ls.recErr = werr.Error()
	ls.mu.Unlock()
	ls.broadcastStatus()
}

// readLoop does nothing but read the source, so that slow analysis or a slow
// disk cannot hold up the capture pipe. When the queue is full it drops the
// block and counts it rather than block.
func (ls *liveSession) readLoop(blocks chan<- liveBlock) {
	defer close(blocks)
	const burstDecay = 0.94
	var readCount uint64
	var burstMS float64
	for ls.ctx.Err() == nil {
		buf := make([]float32, ls.hop*4)
		tRead := time.Now()
		nFrames, err := ls.src.ReadFrames(buf)
		waitMS := float64(time.Since(tRead).Microseconds()) / 1000.0
		if nFrames > 0 {
			readCount++
			if readCount > 1 {
				excess := min(max(waitMS-float64(nFrames)*1000.0/float64(ls.sampleRate), 0), 2500)
				if excess > burstMS {
					burstMS = excess
				} else if burstMS *= burstDecay; burstMS < 1 {
					burstMS = 0
				}
			}
			select {
			case blocks <- liveBlock{pcm: buf[:nFrames*4], burstMS: burstMS}:
			default:
				ls.mu.Lock()
				ls.dropped++
				ls.mu.Unlock()
			}
		}
		if err != nil {
			select {
			case blocks <- liveBlock{err: err}:
			case <-ls.ctx.Done():
			}
			return
		}
	}
}

func (ls *liveSession) run(proc *ambi.LiveProcessor, beam *ambi.LiveBeamRenderer) {
	defer close(ls.done)
	defer ls.finalizeRecorder()

	blocks := make(chan liveBlock, liveQueueBlocks)
	go ls.readLoop(blocks)
	stall := time.NewTimer(liveStallAfter)
	defer stall.Stop()
	for {
		select {
		case <-ls.ctx.Done():
			return
		case <-stall.C:
			ls.setStalled(true)
		case b, ok := <-blocks:
			if !ok {
				return
			}
			if b.err != nil {
				if ls.ctx.Err() == nil {
					ls.endCapture(b.err)
				}
				return
			}
			ls.setStalled(false)
			stall.Reset(liveStallAfter)
			ls.processBlock(b.pcm, proc, beam, b.burstMS)
		}
	}
}

// setStalled records that audio has stopped arriving, or has started again,
// and tells the page when that changes.
func (ls *liveSession) setStalled(stalled bool) {
	ls.mu.Lock()
	if ls.stalled == stalled {
		ls.mu.Unlock()
		return
	}
	ls.stalled = stalled
	ls.captureErr = ""
	if stalled {
		ls.captureErr = fmt.Sprintf("No audio has arrived from %s for %d s. Check the mic and its cable; the picture will resume if audio returns.",
			ls.src.DeviceName(), int(liveStallAfter.Seconds()))
	}
	ls.mu.Unlock()
	ls.broadcastStatus()
}

// endCapture marks the session ended: the source failed and will not come
// back. The server keeps running so the page can say why; nothing more is
// captured until ambix live is started again.
func (ls *liveSession) endCapture(err error) {
	reason := err.Error()
	if errors.Is(err, io.EOF) {
		reason = "the audio source ended: run 'ambix live' again"
	}
	ls.finalizeRecorder()
	ls.mu.Lock()
	ls.ended = true
	ls.captureErr = "Live capture stopped: " + reason
	msg := ls.captureErr
	ls.mu.Unlock()
	if ls.notify != nil {
		_, _ = fmt.Fprintf(ls.notify, "ambix live: %s\n", msg)
	}
	ls.broadcastStatus()
}

func (ls *liveSession) broadcastFrame(fr ambi.LiveFrame, appliedGain float64, recActive bool, recSec, captureExtraMS, procMS float64) {
	ls.subMu.Lock()
	hasSubs := len(ls.eventSubs) > 0
	ls.subMu.Unlock()
	if !hasSubs {
		return
	}

	pts := make([]livePointWire, len(fr.Points))
	for i, p := range fr.Points {
		pts[i] = livePointWire{
			round4(float64(p.X)),
			round4(float64(p.Y)),
			round4(float64(p.Z)),
			math.Round(float64(p.Freq)),
			round1(float64(p.LevelDB)),
			round1(float64(p.SNRdB)),
			round3(float64(p.Direct)),
		}
	}
	var dom *liveDomWire
	if fr.Dominant != nil {
		az, el := ambi.AzEl(float64(fr.Dominant.X), float64(fr.Dominant.Y), float64(fr.Dominant.Z))
		dom = &liveDomWire{
			Az:     round1(az),
			El:     round1(el),
			Freq:   math.Round(float64(fr.Dominant.Freq)),
			Level:  round1(float64(fr.Dominant.LevelDB)),
			SNR:    round1(float64(fr.Dominant.SNRdB)),
			Direct: round3(float64(fr.Dominant.Direct)),
		}
	}
	ev := liveFrameEvent{
		Seq:            fr.Seq,
		TimeS:          round3(fr.TimeS),
		EmittedMS:      time.Now().UnixMilli(),
		DSPDelayMS:     round1(ls.dspDelayMS),
		CaptureExtraMS: round1(captureExtraMS),
		ProcMS:         round1(procMS),
		Points:         pts,
		Dominant:       dom,
		Spec:           base64.StdEncoding.EncodeToString(fr.Spec),
		RMSDB:          [4]float64{round1(float64(fr.RMSDB[0])), round1(float64(fr.RMSDB[1])), round1(float64(fr.RMSDB[2])), round1(float64(fr.RMSDB[3]))},
		PeakDB:         [4]float64{round1(float64(fr.PeakDB[0])), round1(float64(fr.PeakDB[1])), round1(float64(fr.PeakDB[2])), round1(float64(fr.PeakDB[3]))},
		AppliedGainDB:  round1(appliedGain),
		RecActive:      recActive,
		RecSeconds:     round1(recSec),
	}
	data, err := json.Marshal(ev)
	if err != nil {
		ls.frameEncodeFailed(err)
		return
	}
	msg := append([]byte("event: frame\ndata: "), data...)
	msg = append(msg, '\n', '\n')
	ls.sendEventBytes(msg)
}

// frameEncodeFailed reports, once, a frame that could not be encoded. Without
// it the frame would vanish and leave a still picture that looks live.
func (ls *liveSession) frameEncodeFailed(err error) {
	ls.mu.Lock()
	first := ls.captureErr == ""
	if first {
		ls.captureErr = "A live frame could not be sent (" + err.Error() + "). This is a bug in ambix: restart 'ambix live' and report it."
	}
	ls.mu.Unlock()
	if first {
		ls.broadcastStatus()
	}
}

func (ls *liveSession) broadcastStatus() {
	data, err := json.Marshal(ls.status())
	if err != nil {
		return
	}
	msg := append([]byte("event: status\ndata: "), data...)
	msg = append(msg, '\n', '\n')
	ls.sendEventBytes(msg)
}

func (ls *liveSession) sendEventBytes(msg []byte) {
	ls.subMu.Lock()
	defer ls.subMu.Unlock()
	if ls.streamsDead {
		return
	}
	for ch := range ls.eventSubs {
		select {
		case ch <- msg:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- msg:
			default:
			}
		}
	}
}

func (ls *liveSession) subscribeEvents() (chan []byte, bool) {
	ls.subMu.Lock()
	defer ls.subMu.Unlock()
	if ls.streamsDead {
		return nil, false
	}
	ch := make(chan []byte, 32)
	ls.eventSubs[ch] = struct{}{}
	return ch, true
}

func (ls *liveSession) unsubscribeEvents(ch chan []byte) {
	ls.subMu.Lock()
	defer ls.subMu.Unlock()
	if _, ok := ls.eventSubs[ch]; ok {
		delete(ls.eventSubs, ch)
		close(ch)
	}
}

func (ls *liveSession) hasAudioSubs() bool {
	ls.subMu.Lock()
	defer ls.subMu.Unlock()
	return len(ls.audioSubs) > 0
}

func (ls *liveSession) subscribeAudio() (chan []byte, bool) {
	ls.subMu.Lock()
	defer ls.subMu.Unlock()
	if ls.streamsDead {
		return nil, false
	}
	ch := make(chan []byte, 16)
	ls.audioSubs[ch] = struct{}{}
	return ch, true
}

func (ls *liveSession) unsubscribeAudio(ch chan []byte) {
	ls.subMu.Lock()
	defer ls.subMu.Unlock()
	if _, ok := ls.audioSubs[ch]; ok {
		delete(ls.audioSubs, ch)
		close(ch)
	}
}

func (ls *liveSession) broadcastAudio(pkt []byte) {
	ls.subMu.Lock()
	defer ls.subMu.Unlock()
	if ls.streamsDead {
		return
	}
	for ch := range ls.audioSubs {
		select {
		case ch <- pkt:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- pkt:
			default:
			}
		}
	}
}

func (ls *liveSession) stopStreams() {
	ls.cancel()
	ls.subMu.Lock()
	if !ls.streamsDead {
		ls.streamsDead = true
		for ch := range ls.eventSubs {
			delete(ls.eventSubs, ch)
			close(ch)
		}
		for ch := range ls.audioSubs {
			delete(ls.audioSubs, ch)
			close(ch)
		}
	}
	ls.subMu.Unlock()
}

func (ls *liveSession) close() {
	ls.stopStreams()
	_ = ls.src.Close()
	<-ls.done
}

func (ls *liveSession) status() LiveStatusResponse {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	tracks := append([]string(nil), ls.layout.Tracks...)
	var headingCopy *float64
	if ls.headingDeg != nil {
		v := *ls.headingDeg
		headingCopy = &v
	}
	recSt := LiveRecordingStatus{
		LastPath:  ls.recLastPath,
		LastBytes: ls.recLastBytes,
		Error:     ls.recErr,
	}
	if ls.recorder != nil {
		p, f, sec := ls.recorder.Stats()
		recSt.Active = true
		recSt.Path = p
		recSt.Frames = f
		recSt.Seconds = round1(sec)
	}
	return LiveStatusResponse{
		Active:        true,
		Device:        ls.src.DeviceName(),
		SampleRate:    ls.sampleRate,
		LayoutID:      ls.layout.ID,
		LayoutName:    ls.layout.Format,
		Tracks:        tracks,
		MaxHz:         ls.maxHz,
		MinHz:         ls.minHz,
		SpecBins:      ls.specBins,
		HopMS:         round1(ls.hopMS),
		DSPDelayMS:    round1(ls.dspDelayMS),
		ElapsedS:      round3(ls.elapsedS),
		Frames:        ls.frameCount,
		SwapFrontBack: ls.beamCfg.SwapFrontBack,
		HeadingDeg:    headingCopy,
		SNRdB:         ls.snrDB,
		MinDirect:     ls.minDirect,
		Beam: LiveBeamStatus{
			Mode:          string(ls.beamCfg.Mode),
			Az:            round1(ls.beamCfg.Az),
			El:            round1(ls.beamCfg.El),
			Pattern:       round3(ls.beamCfg.Pattern),
			HighpassHz:    round1(ls.beamCfg.HighpassHz),
			AutoGain:      ls.beamCfg.AutoGain,
			GainDB:        round1(ls.beamCfg.GainDB),
			AppliedGainDB: round1(ls.appliedGainDB),
		},
		Recording:     recSt,
		Ended:         ls.ended,
		Error:         ls.captureErr,
		DroppedBlocks: ls.dropped,
	}
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

func (s *Server) handleLiveStatus(w http.ResponseWriter, _ *http.Request) {
	ls := s.currentLive()
	if ls == nil {
		writeJSON(w, http.StatusOK, LiveStatusResponse{Active: false})
		return
	}
	writeJSON(w, http.StatusOK, ls.status())
}

type liveConfigRequest struct {
	LayoutID      *string  `json:"layout_id,omitempty"`
	Mode          *string  `json:"mode,omitempty"`
	Az            *float64 `json:"az,omitempty"`
	El            *float64 `json:"el,omitempty"`
	Pattern       *float64 `json:"pattern,omitempty"`
	HighpassHz    *float64 `json:"hp,omitempty"`
	AutoGain      *bool    `json:"auto_gain,omitempty"`
	GainDB        *float64 `json:"gain_db,omitempty"`
	SwapFrontBack *bool    `json:"swap_front_back,omitempty"`
	HeadingDeg    *float64 `json:"heading_deg,omitempty"`
	ClearHeading  bool     `json:"clear_heading,omitempty"`
	SNRdB         *float64 `json:"snr_db,omitempty"`
	MinDirect     *float64 `json:"min_direct,omitempty"`
}

func applyLiveBeamPatch(cur ambi.LiveBeamConfig, req *liveConfigRequest, sr int) (ambi.LiveBeamConfig, bool, error) {
	next := cur
	changed := false
	if req.Mode != nil {
		m, err := ambi.ParseRenderMode(*req.Mode)
		if err != nil {
			return cur, false, err
		}
		next.Mode = m
		changed = true
	}
	if req.Az != nil {
		next.Az, changed = *req.Az, true
	}
	if req.El != nil {
		next.El, changed = *req.El, true
	}
	if req.Pattern != nil {
		next.Pattern, changed = *req.Pattern, true
	}
	if req.HighpassHz != nil {
		next.HighpassHz, changed = *req.HighpassHz, true
	}
	if req.AutoGain != nil {
		next.AutoGain, changed = *req.AutoGain, true
	}
	if req.GainDB != nil {
		next.GainDB, changed = *req.GainDB, true
	}
	if req.SwapFrontBack != nil {
		next.SwapFrontBack, changed = *req.SwapFrontBack, true
	}
	if err := next.Validate(sr); err != nil {
		return cur, false, err
	}
	return next, changed, nil
}

func (ls *liveSession) applyConfigRequest(req *liveConfigRequest) error {
	ls.mu.Lock()
	defer ls.mu.Unlock()

	nextLayout := ls.layout
	layoutChanged := false
	if req.LayoutID != nil {
		l, err := ambi.LayoutByID(*req.LayoutID)
		if err != nil {
			return err
		}
		nextLayout, layoutChanged = l, true
	}
	nextBeam, beamChanged, err := applyLiveBeamPatch(ls.beamCfg, req, ls.sampleRate)
	if err != nil {
		return err
	}
	nextSNR, nextDir, threshChanged, err := validateLiveThresholds(ls.snrDB, ls.minDirect, req)
	if err != nil {
		return err
	}
	if req.HeadingDeg != nil {
		if math.IsNaN(*req.HeadingDeg) || math.IsInf(*req.HeadingDeg, 0) || *req.HeadingDeg < -360 || *req.HeadingDeg > 360 {
			return errors.New("heading_deg must be in [-360, 360]")
		}
		v := *req.HeadingDeg
		ls.headingDeg = &v
	} else if req.ClearHeading {
		ls.headingDeg = nil
	}
	if layoutChanged {
		ls.layout, ls.layoutDirty = nextLayout, true
	}
	if beamChanged {
		ls.beamCfg, ls.beamDirty = nextBeam, true
	}
	if threshChanged {
		ls.snrDB, ls.minDirect, ls.threshDirty = nextSNR, nextDir, true
	}
	return nil
}

func validateLiveThresholds(curSNR, curDir float64, req *liveConfigRequest) (snr, dir float64, changed bool, err error) {
	snr, dir = curSNR, curDir
	if req.SNRdB != nil {
		if math.IsNaN(*req.SNRdB) || math.IsInf(*req.SNRdB, 0) || *req.SNRdB < 0 || *req.SNRdB > 60 {
			return curSNR, curDir, false, errors.New("snr_db must be in [0, 60]")
		}
		snr, changed = *req.SNRdB, true
	}
	if req.MinDirect != nil {
		if math.IsNaN(*req.MinDirect) || math.IsInf(*req.MinDirect, 0) || *req.MinDirect <= 0 || *req.MinDirect > 1 {
			return curSNR, curDir, false, errors.New("min_direct must be in (0, 1]")
		}
		dir, changed = *req.MinDirect, true
	}
	return snr, dir, changed, nil
}

func (s *Server) handleLiveConfig(w http.ResponseWriter, r *http.Request) {
	ls := s.currentLive()
	if ls == nil {
		writeJSONError(w, http.StatusNotFound, "live mode is not active")
		return
	}
	var req liveConfigRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := ls.applyConfigRequest(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ls.broadcastStatus()
	writeJSON(w, http.StatusOK, ls.status())
}

func (s *Server) handleLiveEvents(w http.ResponseWriter, r *http.Request) {
	ls := s.currentLive()
	if ls == nil {
		writeJSONError(w, http.StatusNotFound, "live mode is not active")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}
	ch, ok := ls.subscribeEvents()
	if !ok {
		writeJSONError(w, http.StatusServiceUnavailable, "live session is closing")
		return
	}
	defer ls.unsubscribeEvents(ch)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if stBytes, err := json.Marshal(ls.status()); err == nil {
		_, _ = fmt.Fprintf(w, "event: status\ndata: %s\n\n", stBytes)
		flusher.Flush()
	}

	rc := http.NewResponseController(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := w.Write(msg); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleLiveAudio(w http.ResponseWriter, r *http.Request) {
	ls := s.currentLive()
	if ls == nil {
		writeJSONError(w, http.StatusNotFound, "live mode is not active")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}
	ch, ok := ls.subscribeAudio()
	if !ok {
		writeJSONError(w, http.StatusServiceUnavailable, "live session is closing")
		return
	}
	defer ls.unsubscribeAudio(ch)

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Sample-Rate", strconv.Itoa(ls.sampleRate))
	w.Header().Set("X-Channels", "2")
	w.Header().Set("X-Sample-Format", "s16le")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	rc := http.NewResponseController(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case pkt, open := <-ch:
			if !open {
				return
			}
			_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := w.Write(pkt); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

type liveRecordRequest struct {
	Action string `json:"action"` // "start" or "stop"
	Path   string `json:"path,omitempty"`
}

// startRecording begins a new WAV. It never overwrites a file: a live
// recording has no way to know a path is not somebody's source recording.
func (ls *liveSession) startRecording(reqPath string) (int, error) {
	ls.mu.Lock()
	already, ended := ls.recorder != nil, ls.ended
	ls.mu.Unlock()
	if ended {
		return http.StatusConflict, errors.New("live capture has stopped, so there is nothing to record: run 'ambix live' again")
	}
	if already {
		return http.StatusConflict, errors.New("recording is already active: stop it before starting another")
	}
	outPath := cleanPathInput(reqPath)
	if outPath == "" {
		outPath = fmt.Sprintf("ambix-live-%s.wav", time.Now().Format("20060102-150405"))
	}
	if filepath.Ext(outPath) == "" {
		outPath += ".wav"
	}
	rec, err := live.NewWAVRecorder(outPath, ls.sampleRate)
	if err != nil {
		return http.StatusBadRequest, err
	}
	ls.mu.Lock()
	if ls.recorder != nil || ls.ended {
		ls.mu.Unlock()
		rec.Discard()
		return http.StatusConflict, errors.New("recording is already active: stop it before starting another")
	}
	ls.recorder = rec
	ls.recErr = ""
	ls.mu.Unlock()
	ls.broadcastStatus()
	return http.StatusOK, nil
}

func (ls *liveSession) stopRecording() error {
	ls.mu.Lock()
	rec := ls.recorder
	ls.recorder = nil
	ls.mu.Unlock()
	if rec == nil {
		return nil
	}
	p, _, b, err := rec.Close()
	ls.mu.Lock()
	ls.recLastPath = p
	ls.recLastBytes = b
	if err != nil {
		ls.recErr = err.Error()
	}
	ls.mu.Unlock()
	ls.broadcastStatus()
	return err
}

func (s *Server) handleLiveRecord(w http.ResponseWriter, r *http.Request) {
	ls := s.currentLive()
	if ls == nil {
		writeJSONError(w, http.StatusNotFound, "live mode is not active")
		return
	}
	var req liveRecordRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch req.Action {
	case "start":
		if code, err := ls.startRecording(req.Path); err != nil {
			writeJSONError(w, code, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ls.status())
	case "stop":
		if err := ls.stopRecording(); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("finalizing recording: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, ls.status())
	default:
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unknown record action %q: use start or stop", req.Action))
	}
}
