# Lab notes

What we tried, what we saw, what we decided, and why. Newest last. Commit hashes are where it landed. Corrections are
recorded as corrections; earlier entries are not rewritten.

---

## 6 December 2026, evening: the project starts

**Aim.** Build the app specified in `SPEC.md` from the hand-over folder written earlier today
(`/Volumes/Projects/ambisonic-explorer/ambisonic-explorer-spec`, copied here without `_to_delete/`).

**Checked before starting.** The reference package `examples/go` passes `go vet` and `go test ./...` on Go 1.27.3
(darwin/arm64, Apple M1, 8 cores). The spec said Go 1.24; nothing needed changing. Not yet run: the Python scripts,
the web viewer.

**Found.** The full recording is reachable from this Mac at
`/Volumes/Projects/fpv/flights/2026-12-06-bark-huts-reserve/evidence/audio/261206_001.WAV` (1,284,271,616 bytes), so
the full-file checks and the speed budget can be measured here, over the share.

**Decided.** Work follows a ladder of rungs with cards in `~/kanban/ambisonic-explorer/cards` (`AGENTS.md`). The
go-quality gate is the definition of done. Configuration goes through Ashlar. See `docs/decisions.md`.

## 6 December 2026, evening: R0.2, the reference package lifted

Moved `examples/go/ambi` to `internal/ambi` in module `github.com/mattjoyce/ambisonic-explorer` (`go 1.27.4`).
`examples/` stays as handed over.

**Measured.** Before the move, `examples/go`'s `cmd/doa` on the fixture: 1,790 points; every half-second bearing in
`fixtures/README.md` reproduces. All 1,790 points were dumped at full precision to a golden CSV. After the move the
lifted package gives the same 1,790 points bit for bit, on arm64 and on amd64 under Rosetta. The go-quality gate passed
on its first run (golangci-lint 2.15.0, 0 issues; govulncheck clean; tests 3 s with `-race`).

**Changed, without moving a number.** `Analyse` split into named phases (fill, smooth, medians, per-frame selection)
for funlen; the arithmetic is the same expression for expression. `Analyse` and `FFT` return errors (a failed read was
ignored before). The WAV reader's chunk walk split into per-chunk functions; it now refuses a block align of 0, a `fmt`
chunk under 16 bytes, and a metadata chunk over 64 MB, each with a sentence saying the file is damaged. Every gosec
exception carries its reason. Tests call `t.Parallel()` and share one analysis of the fixture (`sync.OnceValues`).

## 6 December 2026, night: R0 closed

**Built.** The reference package as `internal/ambi` (R0.2) and the `ambix` command skeleton (R0.3).

**Review.** Hickey × Armstrong, After pass, by Sol (GPT-6.1 Sol, read-only). The first attempt died on an API
safeguard error before producing anything; the second ran. No must-fix. Two should-fix, both "a failure vanishes at a
boundary", both fixed with tests:
- An unreadable `iXML` chunk was dropped silently, so a damaged file looked like one that declares no layout. Now an
  error, except a body cut short by the end of the file (truncated recording), which keeps the audio
  (`docs/decisions.md`, R0.4).
- `ambix -h` exited 0 when its output could not be written. Now exit 1 with the reason.
Sol could not run Go in its sandbox, so its check that the numbers are unchanged was by reading; the tests here ran
them.

**Measured at the close.** Gate: PASS (format, vet, golangci-lint 0 issues, govulncheck clean, `go test -race
-shuffle` 3 s). The fixture's 1,790 points equal the reference bit for bit on arm64 and amd64 (Rosetta); the 16
half-second bearings in `fixtures/README.md` reproduce within 0.5 degrees; the overhead pass is found; the header
fixture gives offset 32768, 2026-12-06 07:07:35, time reference 1231440000.

**Not checked.** The full recording (nothing in R0 reads it), Windows, a real RF64 file.

## 6 December 2026, night: R0 reopened for a second review, and closed again

**Correction to the entry above.** R0 was tagged closed after Sol's review; Matt then asked for an Opus review too,
which found more, so the `r0` tag moves to the commit below.

**Opus review.** It ran the gate, the tests, amd64 under Rosetta, and a 45 s fuzz of `Open` and `ReadFrames`
(about 490,000 inputs, no panic). No must-fix. It reproduced: a divide-by-zero panic from a `fmt` chunk with sample
rate 0; `Analyse` returning 3,573 wrong points from the fixture's bytes relabelled as 2-channel; `zTRK` names taken in
text order (a swapped FLU/FRD would rotate every bearing 180 degrees about X); a 44.1 kHz file failing with an FFT
error the user never caused; swallowed `ds64` and chunk-header read errors. All fixed with tests; three structural
findings deferred to R1.1, R1.3 and R2 (`docs/decisions.md`, R0.4).

**Measured.** Golden rows unchanged after the fixes (diffed); still exact on amd64. Gate PASS. Race tests take about
5.5 s at `r0` and after the fixes alike (one gate run read 15 s under load; re-timed).

## 8 December 2026: R1 closed (read the file)

**Decided by Matt at the start.** Damaged metadata opens the audio and comes back as problems, refused only where
the missing fact is needed (choice B). The R1 review by Astra, or Fable if Astra failed.

**Built.**
- R1.1, the reader: `Info` is a copy, the read plan is private, and one `Reader` serves many goroutines.
- R1.2, configuration through Ashlar v0.4.0: `defaults.yaml` → user file → `AMBIX_` → `--set`, with `ambix config`
  printing every value's source.
- R1.3, the layout as data: `bext` and iXML are read apart and must agree, and iXML is read by `INTERLEAVE_INDEX`.
  `Analyse` maps channels to capsules through the layout, and `ambix info` exists.

**Review.** Hickey × Armstrong, After pass, by Astra (read-only). Its sandbox could not run Go, so every finding was
by reading. One must-fix and four should-fix; all five reproduced here, then fixed with tests:
- `fmt` says 24-bit while block align gives 16: opened and decoded as 16-bit.
- A second, truncated `bext` left the first one's layout usable.
- An unnamed iXML track hid a duplicate index, giving the layout FLU "" BLD BRU.
- YAML `null` decoded silently to 0 or false (`snr_db: null` ran with SNR 0).
- `tracker.exclude_hz=NaN-1900` passed.

The "consider" item (a mutable layout table) was fixed too. Where the lenses pull apart, on metadata recovery, Astra
sided with B.

**Measured at the close.**
- The gate passes: lint 0 issues, govulncheck clean, race tests 3 s, the whole gate 5 to 7 s.
- Golden: the 1,790 fixture points are still bit-exact on arm64 and amd64.
- Acceptance tests 1 and 6 pass.
- `ambix info` on the full recording: 48000 Hz, 4 channels, 24-bit, 37 min 09.581 s (107,019,904 frames), layout
  h3vr-a-upright from `bext` and iXML, no problems. The 32 KB header gives the same layout, and reports its data
  size of 1,284,238,848 bytes against 0 present.
- Reading a window allocates 1,155,076 B for 2 s and 11,526,144 B for 20 s, the same from the 25 s fixture and the
  1.28 GB recording.
- A synthetic plane wave from az +60, el +10, written FRD FLU BLD BRU and declared that way, is recovered exactly.
  Declared FLU FRD BLD BRU, the same file gives az −19, el −58.

**Not checked.** A real RF64 file. AmbiX or FuMa files from the H3-VR. Windows. Reading a 20 s window cold off the
external volume took 1.4 to 1.9 s once; the same read warm takes 11 ms. That is the disk, not the reader, but R2's
15 s budget for the whole file should be measured cold.

## 10 December 2026: R2 opened

**Decided by Matt before starting**, all three as recommended ("take recommendation"). The options and reasons are in
`docs/decisions.md`:
- Start R2 with the cards as written.
- Fable reviews the R2 close, because it can run the code. At R0 and R1 the reviewers could only read.
- R2.1 takes each bin's median from a fixed-size histogram (0.05 dB steps) instead of a sorted column, so memory
  stays the same for any file length. The cost is a few points at the SNR threshold that can differ from the
  reference. They will be counted against an exact run and recorded on R2.1.

**Found while reading the card:** SPEC.md's "sample every 5th frame" does not deliver R2.1's own memory criterion.
That is why the median question went to Matt.

## 29 December 2026: R2 closed (direction of arrival at scale)

**Built.**
- R2.1: two-pass streaming `Stream` with fixed-size 0.05 dB power-histogram medians (so memory stays bounded regardless
  of file length), pass 1 sampling every 5th frame with a 2,000-frame floor (`min(stride, max(1, frames/2000))`), and
  Go 1.27.5 for GO-2026-7038.
- R2.2: parallel pass 1 and pass 2 via `fanOut` supervisor (recovers worker panics as errors, cancels on first error,
  emits pass-2 chunks in index order) and 50-frame block reads.
- R2.3: atomic `PointsWriter` / `ReadPoints` for the 12-byte `points.bin` (`AMBP` v1) format with fixed `-40 dB` level
  floor and clipped-point counters.
- R2.4: default upper band raised to 12 kHz, `Point.LowConfidence()` derived above 6 kHz, clamped sliding-window median
  mode (`analysis.median=window`, default 60 s), and 3-frame ring buffer in file mode.
- R2.5: `ambix analyse --out FILE` CLI subcommand and automated `SPEC.md` §10 acceptance tests 2–5.

**Review.** Hickey × Armstrong, After pass on `r1..89cebe1`, by Claude Fable 5.2 (in-process, ran the gate, local full
recording, and a 108-case window/chunk/worker stress matrix). Zero must-fix; five should-fix (H1, H2, A1, A2, A3) and
nine consider items (H3–H6, A4–A8). Every should-fix and every non-R5 consider item was fixed with regression tests:
- `ambi.Plan` / `ambi.PlanAnalysis` exposes the resolved `MedianMode` (`MedianFile`/`MedianWindow`), effective stride,
  and window frames so `ambix analyse` prints what actually ran and `run` no longer passes a nil `medianer` (H1–H3).
- `Point.LowConfidence()` rounds `Freq` to the nearest Hz, matching `points.bin` at every sample rate and FFT size (H4).
- `Params.check` validates `SNRdB`, `MinDirect`, and `TopPerFrame` (H6).
- `Reader.ReadFrames` now errors (`"file shrank"`) if `io.EOF` occurs inside `[0, frames)` instead of silently returning
  zeros, reconciling open-time truncation clamping with mid-run fault containment (A1).
- `main.go` catches `SIGTERM` alongside `SIGINT` and calls `context.AfterFunc(ctx, stop)` so a second Ctrl-C terminates
  even a blocked SMB `pread` (reproduced and verified on a FIFO) (A2, A4).
- Capped pass-2 chunks at 600 frames, sliding windows at 3,000 frames, and `analysis.median_window_s` at 300 s to
  eliminate the wide-window / high-fps cost cliffs (A3, A8).
- `--out` refuses to overwrite any existing non-empty file that does not begin with `AMBP` (A5).
- `histBucket` clamps NaN/±Inf before `int()` for arm64/amd64 determinism (A6); `points()` checks `ctx.Err()` before
  calling `emit` (A7).
- Deferred to R5: `meta.json` beside `points.bin` (H5), orphan `points.bin.tmp*` sweep after hard kill (A4), and
  shared-cache file permissions (A5).

**Measured at the close.**
- Gate (`~/go-quality/check.sh .`): PASS (gofmt, vet, golangci-lint 0 issues, govulncheck clean, `go test -race
  -shuffle` ok). Cross-compile `GOOS=windows GOARCH=amd64 go build ./...` PASS; `GOARCH=amd64 go test` (Rosetta) PASS.
- Acceptance tests 2–5 (`internal/ambi/acceptance_test.go`):
  - Test 2: 1,801 points on fixture at 12 kHz defaults (target 1,500–2,100; 11 above 6 kHz; 5.6 kHz exact ref 1,790).
  - Test 3: overhead pass 14.0–14.5 s (900–2200 Hz) at el +62.8°, az −61.3° (26 points; target >50°).
  - Test 4: 7.0–11.0 s monotonic unwrapped azimuth sweep +318.0° (target 250–360°).
  - Test 5: 8 synthetic plane waves across all octants and elevations (−45° to +75°) recovered within 1°.
- Determinism: `points.bin` byte-identical across worker counts (1, 2, 8 in suite including stride-5; 1, 3, 8 on full
  recording in both modes; 108 window/chunk/worker combinations verified by Fable).
- Full recording (`261206_001.WAV`, 1.28 GB, M1 8 GB, 8 workers, 600–12000 Hz):
  - Points: 176,791 in file mode (10,599 >6 kHz, 2,121,508 B), 166,277 in 60 s window mode (8,263 >6 kHz). At 5.6 kHz:
    165,566 vs reference 165,615 (−49, −0.03%).
  - Time: local SSD 2.2 s quiet / 5.58 s cold (`F_NOCACHE`, `mincore` 0% resident) / 7.64 s warm under load (file
    mode), 4.1 s quiet (window 60 s); SMB share 232.0 s cold / 233.8 s warm (share copy 182.9 s).
  - Peak live heap: 105.5 MB file mode (vs 75.7 MB on 25 s fixture; bounded), ~372 MB window 60 s across 8 workers.

**Not checked.** The 15 s budget on Matt's Windows PC (scheduled for R8.2), real SMB mid-read stall (A2 verified via
FIFO), real RF64 file.

## 29 December 2026: R3 closed (track and listen from the command line — Milestone M0)

**Built.**
- R3.1: `ambi.Track` harmonic tone tracker (`N=8192`, `hop=2400` at 48 kHz, whitened 3-harmonic sum `Wn[k]+Wn[2k]+Wn[3k]`,
  `f0` in every row, parallel via `fanOut`, bit-identical across 1/2/4/8 workers, exclude bands zeroing `Wn` to prevent
  subharmonic leakage).
- R3.2: `ambix track` CLI subcommand with interspersed flags, `--from`/`--to`, `--f-lo`/`--f-hi`, repeatable `--exclude`,
  and atomic `--csv FILE` export.
- R3.3: `ambi.Render`, `ambi.EstimateAutoGain`, and streaming `ambi.RenderToWAV` — omni (`W/2`), stereo-wide (±90°),
  stereo-narrow (±45°), and steered first-order beam (`pattern` 0.25..1.0), grid-aligned linear-phase overlap-save FIR
  (scaled with sample rate, 42.7 ms impulse length), stateless `tanh` soft limiter, and sample-exact joins across any
  split at any sample rate (including 44.1 kHz).
- R3.4: `ambix beam` CLI subcommand printing mode, effective range, filter, gain (auto or manual), peak dBFS, and
  limited sample count, writing 16-bit PCM WAV via streaming `RenderToWAV`.

**Review.** Hickey × Armstrong, After pass on `r2..7028137`, by Claude Fable 5.2. Zero must-fix; four should-fix
(H1 44.1 kHz join gap, H2/A3 fail-open overwrite guard, A1 amd64 huge-time panic, A2 whole-range memory use in `beam`)
and eight consider items (H3–H7, A4–A6). Every finding was fixed with regression tests:
- `RenderParams` takes `From`/`To` rounded independently and both `renderSampleRange` / `trackFrameRange` clamp float
  times before `int64` conversion (verified on `GOARCH=amd64` under Rosetta for `1e19`/`1e300` and at 44.1 kHz for
  millisecond splits).
- One fail-closed overwrite rule (`checkExportOutputPath`) across `beam` and `track --csv`: `--force` required to
  overwrite any existing file; source recording and directories always refused even with `--force`.
- Streaming `RenderToWAV` checks the 4 GB RIFF cap and creates a `0644` temp file upfront, keeping memory constant
  (~3 MB vs 1.46–2.76 GB) and reading 8 FIR blocks (~1 s) per call; `track --csv` likewise creates its `0644` temp
  file upfront.
- Consistent `exitBadUsage` (2) for bad CLI flags/ranges, FIR tap scaling at 96/192 kHz with `< 20 Hz` cutoff / `< 50 Hz`
  band refusal, precomputed beam steering vectors, `NonFinite` reporting + `1e30` auto-gain immunity, single-pass
  `parseInterspersed`, `config.Range = ambi.FreqRange`, and defaults parity tests.

**Measured at Milestone M0 close.**
- Acceptance tests 1–7 (`SPEC.md` §10): all 7 passing.
  - Test 1: `ambix info` reads layout (`h3vr-a-upright`), 48 kHz, 24-bit, duration on fixture & full recording; refuses
    unlabelled WAVs with `--layout` hint.
  - Test 2: 1,801 points on fixture at 12 kHz defaults (target 1,500–2,100; 5.6 kHz ref 1,790).
  - Test 3: overhead pass 14.0–14.5 s (900–2200 Hz) at el +62.8°, az −61.3° (target > 50°).
  - Test 4: 7.0–11.0 s monotonic unwrapped azimuth sweep +318.0° (target 250–360°).
  - Test 5: 8 synthetic plane waves across all octants and elevations (−45° to +75°) recovered within 1°.
  - Test 6: `ambi.Track` matches `examples/python/track_tone.py` across all 496 fixture frames to 6 decimals
    (`max |dF0| = 0`, `max |dAz| = 5e-7°`; 227 filtered rows at threshold 3.4, directness 0.35).
  - Test 7: 7.5–8.5 s (900–2200 Hz) front-to-back ratio: cardioid (`0.5`) = **12.49 dB** (ref 13.1 dB, target ≥ 8 dB);
    hypercardioid (`0.25`) = **5.02 dB** (ref 5.3 dB).
- Full recording (`261206_001.WAV`, 37.2 min, 1.28 GB):
  - Full-file analysis (`ambix analyse`, 8 workers, 600–12000 Hz): **176,791 points** in **2.2 s** quiet / **5.58 s**
    cold local SSD (**232 s** over SMB share).
  - Tracker findings:
    - `298–315 s` (Pack 1 circling): 213 rows, azimuth climbing monotonically through +804.5° (~2.23 anticlockwise laps).
    - `802–818 s` (Pack 2 circling + overhead pass): 192 rows, overhead pass at `811.00–811.25 s` reaching el `63.0°–86.1°`.
    - `1439–1513 s` (steady 1.88 kHz tone): 467 rows (99 in `1850–1910 Hz`; after mic set down ≥ 1455 s: 52 rows at
      median `f0 = 1863.3 Hz`, `az = -74.0°`, `el = -17.9°`); with `--exclude 1850-1910`: 376 rows, 0 in `1850–1910 Hz`
      and 1 in `925–955 Hz` (down from 4).
  - Auto-gain (99.9th percentile to −1 dBFS): **+24.27 dB** on fixture, **+22.92 dB** on full recording (0.33% limited).
- Gate (`~/go-quality/check.sh .`), Windows amd64 cross-compile, and Rosetta `GOARCH=amd64` tests: all PASS.

**Not checked.** Audio auditioning (R4/R6), Windows runtime timing (R8.2), real RF64 file.

## 29 December 2026: R4 closed (playback spike — the risk first)

**Built.** Throwaway playback spike under `spike/playback/` (`373b584`): a loopback HTTP server serving `/api/info`
and chunked `/api/audio` (via `ambi.Render` with once-per-file `EstimateAutoGain`) and an embedded HTML/Web Audio page
scheduling 2 s chunks on `AudioBufferSourceNode`s by absolute `AudioContext` time with a 4 s lookahead queue, beam
steering pad (150 ms cut-ahead, 0.5 s first steered chunk, 25 ms crossfade), and an inline `AudioWorklet` probe.

**Measured.**
- **R4.1 long-run playback (headless Chrome, full 1.28 GB SMB `261206_001.WAV`, `t = 600..1186.5 s`, 586.5 s / 296
  consecutive 2 s omni chunks, auto-gain `+22.92 dB`):**
  - `48000` Hz context: 0 underruns; `ctx.currentTime` vs `performance.now()` skewed **−177.97 ms** (~−300 ppm). File
    position derives from `ctx.currentTime`, so sound and position stay locked; wall-clock/rAF timers would drift ~1.1 s
    per hour.
  - `device` default on this M1 Mac was also 48 kHz (−173.63 ms skew), so it repeated the 48000 condition rather than
    testing a mismatched device rate.
  - `44100` Hz forced resample: 0 underruns, −141.35 ms skew, decoded 88,199 samples instead of 88,200 (never
    accumulated because scheduling used absolute file time). **Correction from Fable's R4.3 probe:** an independent
    `OfflineAudioContext` chunked-vs-whole-range test revealed **0.0567 FS** edge ringing + 1-sample hole at every 2 s
    boundary at 44.1 kHz and **0.0551 FS** edge ringing even at length-exact 96 kHz, versus **`0` (bit-exact)** at
    48 kHz. Our `AudioWorklet` probe missed this because it checked `>= 64` zeros and global interior max delta.
- **R4.2 beam steering (20 random opposite-bearing clicks, `pattern = 0.5`, 150 ms cut-ahead):**
  - Fetch + render + decode ready time: local fixture median **8.0 ms** / worst **13.6 ms**; full SMB recording
    (`800..822 s`, warm in OS page cache from the 4 s lookahead queue) median **7.9 ms** / worst **10.2 ms** — >135 ms
    headroom against the 150 ms cut-ahead budget (20/20 on time).
  - Independent SMB `pread` timings by Fable: cold 1 MB reads (~2 s audio) take **145–192 ms**, warm **0.2–0.4 ms** —
    meaning sequential playback and steers are warm, while cold seeks need a buffering state rather than a 150 ms budget.

**Review.** Hickey × Armstrong After pass on `r3..373b584`, by Claude Fable 5.2 (ran gate, `/tmp` server probes,
headless Chrome `OfflineAudioContext` probe, and read-only SMB `pread` timing). Verdict: **KEEP browser playback**
stands, conditioned on pinning `new AudioContext({ sampleRate: info.sample_rate })`. Three must-fix doc/card items
(44.1/96 kHz per-chunk resampling correction, device-default non-independence, and recording the human-listening waiver)
and ten concrete R6 production-player lessons (integer frame indices end to end, `ctx.currentTime` single clock, seek
!= steer, crossfade tail preservation, `bufOffset` on all late chunks, explicit player state machine, `Host` allowlist +
loopback enforcement, bounded concurrent renders, `OfflineAudioContext` + fault-injection tests, real headed/Windows/
Bluetooth re-measurement) are recorded in `docs/decisions.md` (R4.3). Because `spike/playback/` is throwaway code,
spike-only code bugs are documented as R6 requirements rather than patched in the spike.

**Decided.** Keep browser Web Audio playback (`SPEC.md` §4), always pinned to the file's sample rate. Do not switch to
`oto`. Carry the human listening check into R6 (Milestone M2); `go run ./spike/playback` remains available for Matt to
audition at any time.

**Not checked.** Human ear auditioning, mismatched default device sample rate (e.g. 44.1 kHz hardware), headed WebGL +
audio load, cold seek playback through the spike, Windows/Firefox/Safari, Bluetooth output.

## 29 December 2026: R5 closed (serve and see — Milestone M1)

**Built.**
- R5.1: `internal/cache` — beside-recording `<stem>.ambix/` cache folder with `--cache-fallback` / `cache.fallback_dir`
  support, `meta.json` staleness detection + Ashlar provenance, orphan `.tmp*` sweep, `markers.json` preservation and
  schema/corrupt-file protection; `ambix analyse` now defaults to the cache folder (optional `--out`, skips when up to
  date, rebuilds on `--force` or parameter change).
- R5.2–R5.3: `internal/server` + `ambix serve` / `ambix <file>` — loopback-only HTTP server with `Host` and same-port
  `Origin` guards, `GET /api/file`, `POST /api/open`, `GET/POST /api/analysis`, `GET /api/analysis/events` (SSE),
  `GET /api/points?from=&to=` (`AMBP` v1 binary, live mid-run and cached), and `GET/PUT /api/markers`.
- R5.4: `internal/web` — zero-CDN `go:embed` viewer with vendored three.js r128 + `OrbitControls`, live streaming cloud
  updates during analysis, colour-by-frequency, live GPU+CPU `Min level` / `Min SNR` / `Min directness` / pitch / time
  / trail sliders, `<= 6 kHz` default with `> 6 kHz` dimming and spatial-aliasing warning, file-problem banner, and
  re-analyse panel.

**Review.** Hickey × Armstrong, After pass on `r4..b08611f`, by Claude Fable 5.2 (ran gate, `/tmp` binary HTTP probes,
full 1.28 GB SMB recording mid-run, stalled-client and SSE SIGINT tests, and a `-race` test). Three must-fix (M1–M3),
nine should-fix (S1–S9), and seven consider items (C1–C7). Every must-fix and S1–S7, C1, and C7 were fixed with
regression tests; S8, S9, and C2–C6 are recorded in `docs/decisions.md`:
- M1 + S7: `StopStreams()` closes SSE clients before `Shutdown` (2 s timeout), `httpSrv.Close()` forces exit on timeout,
  and `/api/points` sets a 30 s write deadline (verified ~0.32 s shutdown with both an open SSE stream and a stalled
  client).
- M2: corrupt `markers.json` is backed up to `markers.json.corrupt-<timestamp>` before `SaveMarkers` writes, and
  `writeFileAtomic` fsyncs before rename (C7).
- M3: `fileResponse` reads `markersErr` under `s.mu.RLock()`, and `session.markersMu` serialises concurrent marker PUTs.
- S1: unchanged `POST /api/analysis` no-ops while an identical run is in flight.
- S2: `AnalysisStatus.Phase` (`pass1` / `pass2`) lets the banner show pass-1 progress instead of staying at 0% / 0/38.
- S3 + S4: `cache.ErrNewerMarkersVersion` prevents overwriting newer schema versions (open or PUT → 409) and
  `cache.ValidateMarkers` validates PUT payloads (`version`, `clock_start`, `heading_deg`, `layout_id`, `time_s`, IDs).
- S5: same-port loopback `Origin` check rejects requests from other local ports.
- S6: `run_id` (`X-Run-ID`) lets the viewer re-bootstrap on session switches and clear stale points on re-analysis.
- C1: `RemoveMeta()` runs before `PointsWriter.Close` renames `points.bin` into place.

**Measured at Milestone M1 close.**
- Offline browser open of full 37.2 min Bark Huts recording (`261206_001.WAV`, 1.28 GB over SMB, `--cache-fallback`,
  all non-loopback DNS blocked in headless Chrome):
  - **176,791 points**, **38 SSE chunks** streamed live (**22** incremental UI updates from `0 → 1,498 → 26,547 → … →
    176,791`), **0** external network requests, **0** console errors, **0** server requests during live slider moves.
  - Side-by-side 2880×1800 comparison screenshots against `examples/web` show the matching Pack 2 circling arc and
    overhead pass at `t = 811.3 s`, plus the honest pitch/directness/level controls.
  - `/Volumes/Projects/fpv/...` left untouched (no `.ambix` folder created beside the source recording).
- Cache rebuild behaviour verified end-to-end: second run skips (`up to date`), parameter change (`f_hi_hz=5600`)
  rebuilds `points.bin` + `meta.json` (1,791 points on fixture) while preserving `markers.json`.
- Gate (`~/go-quality/check.sh .`) and `GOOS=windows GOARCH=amd64 go build ./...`: PASS.

**Not checked.** Headed browser visual audition on Windows, multi-process simultaneous cache access (C2), non-drone
recordings.

## 29 December 2026: R6 closed (listen and steer — Milestone M2)

**Built.**
- R6.1: `GET /api/audio` (`internal/server/audio.go`) serving sample-accurate 16-bit PCM WAV chunks by integer
  `start_frame`+`frames` (or `start`+`dur`), `ambi.RenderParams.Validate` + `ambi.RenderFrames`, session-owned
  single-flight `EstimateAutoGain` (`auto_gain_db` cached per session), bounded 4-slot render concurrency, `409` on
  `session_id` mismatch, `503`/`504` on shutdown/timeout, and `Cross-Origin-Resource-Policy: same-origin`.
- R6.2–R6.4: `AmbixPlayer` (`internal/web/player.js`) + Listen panel and 3D beam aim reticle in `internal/web/app.js`:
  - `AudioContext` pinned to the recording's sample rate (`ctx.sampleRate === file.sampleRate`), single-clock
    `AudioContext.currentTime - outputLatency` playhead sync, `0.5×`/`1×`/`2×` sound + `4×`/`16×`/`60×` silent scrub.
  - Omni, stereo wide (±90°), stereo narrow (±45°), and click-the-sphere steered beam with live pattern slider
    (`0.25..1.0`), high-pass, match-pitch band-pass, and Auto/Manual gain + limiting indicator.
  - `CUT_AHEAD_S = 115 ms` with 25 ms crossfade preserving old sources through `fadeEnd`, single-flight latest-wins
    steer queue, explicit `idle|buffering|playing|stalled|ended|failed` state machine, and idle WebGL render gating.
- R6.6 verification suite committed: `scripts/test_player_logic.mjs` (pure Node virtual-clock tests for H1/H2/H5/A1/A3/
  A4/409/400) and `scripts/verify_r6_browser.mjs` (self-contained headless Chrome `OfflineAudioContext` bit-exact join +
  M1/M2/H3/steer/pause checks with guaranteed child-process cleanup).

**Review.** Hickey × Armstrong, After pass on `r5..bdd6632`, by Claude Fable 5.2 (ran gate, server HTTP/concurrency
probes, and headless Chrome UI/fault tests). Three must-fix (M1–M3), seven Hickey should-fix (H1–H7), and five Armstrong
should-fix (A1–A5). Every code finding (M1–M3, H1–H5, A1–A5) and actionable consider item was fixed with regression
tests; H6 (`CUT_AHEAD_S = 115 ms` rationale) and H7 (what the headless 10-min sync figure proves vs does not prove) are
recorded in `docs/decisions.md`.

**Measured at Milestone M2 close.**
- **10-minute Bark Huts sync & steer run (`261206_001.WAV`, 1.28 GB SMB, `t = 600..1202 s`, `176,791` points @ `60.0 fps`
  WebGL, headless Chrome `--disable-audio-output`, 48 kHz context):**
  - `602.21 s` wall / `602.229 s` audio (`36,135` rAF frames, `401` chunks), `0` underruns, `0` late chunks, `0` decode
    length mismatches, `0` stray sources on pause, `0` console errors, `0` external requests.
  - Shader `uNow` vs `AudioContext.currentTime`: worst **`16.000 ms`** (`p95: 16.0 ms`, `maxInterFrameHoldLag:
    21.333 ms`, app post-sync diff `5.333 ms`). (Earlier 8-min live CoreAudio speaker run held `maxSync = 32.0 ms`, `0`
    underruns.)
  - 32 live beam steers + mode switches: median **`14.3 ms`**, p95 **`66.7 ms`**, max **`77.2 ms`** (32/32 on time
    inside the `115 ms` cut-ahead budget).
- **Post-fix automated checks:** `scripts/test_player_logic.mjs` (7/7 PASS), `scripts/verify_r6_browser.mjs` (bit-exact
  `OfflineAudioContext` join `maxDiff = 0`, M1 `#t` slider tracking, M2 Space/Arrow shortcuts with `#t` focused, H3
  narrow-band bypass with 0 HTTP 400s, steer + teardown: all PASS, 0 leftover Chrome/ambix processes).
- Gate (`~/go-quality/check.sh .`) and `GOOS=windows GOARCH=amd64 go build ./...`: PASS.

**Not checked.** Human ear listening audition in a headed browser, hardware `outputLatency` vs physical speaker output,
Bluetooth / 44.1 kHz hardware devices, Firefox/Safari, and Windows runtime (R8.2).

## 30 December 2026: R7 closed (find and mark — Milestone M3)

**Built.**
- R7.1–R7.2: On-demand W-channel spectrogram PNG tiles (`internal/ambi/spec.go`, `internal/server/spec.go`, cached in
  `<cache>/spec/` with fingerprinted `range.json`, zoom 0/1/2 = 60 s / 15 s / 4 s) and interactive spectrogram strip in
  `internal/web/app.js` with wheel zoom, pan, click-to-seek, 2D drag box setting both time range and pitch filter, and
  visible error/retry handling.
- R7.3: Markers (`M` shortcut, click/edit notes, jump buttons, activity-strip ticks, `markers.json` persistence guarded
  by `session_id` + partial-PUT merge).
- R7.4: Harmonic tone tracker panel (`POST /api/track`) drawing the 3D bearing path on the sphere and synchronised
  azimuth + `f0` plots with exclude bands and click-to-seek.
- R7.5: Narrow-band tone presence detector (`internal/ambi/presence.go`, `POST /api/presence`) scanning 1-second windows
  for steady narrow-band peaks (such as Bark Huts's 1.88 kHz tone), reporting merged on-intervals, excess dB, and mean
  bearing while omitting bearings on `on: false` seconds.
- R7.6: Clock start time (explicitly warning that the recorder's `bext` clock is untrusted, with a two-marker sync
  calculator + confirmation guard), compass heading offset (mic-relative CCW -> CW compass degrees), and front/back
  180° Z-rotation swap (`internal/web/r7_logic.js`).
- R7.7: Safe atomic exports (`POST /api/export`: `markers_json`, `markers_md`, `track_csv`, `beam_wav`) refusing the
  source recording and `.ambix` cache folder (`403`), refusing overwrites without `force` via atomic `os.Link`
  (`409`), writing both `Mic Az` and `Eff Az`, and streaming `beam_wav` through `ambi.RenderToWAVTemp`.

**Review.** Hickey × Armstrong, After pass on `r6..e5466ce`, by Claude Fable 5.2 (ran gate, HTTP/race probes, and
browser inspection). One must-fix (M1: cross-recording marker clobber without `session_id`), eleven should-fix
(S1–S11), and eight consider items (C1–C8). M1, S1–S11, and C3/C5/C6/C8 were fixed with regression tests in
`internal/server/r7_test.go`, `internal/ambi/presence_test.go`, `scripts/test_r7_logic.mjs`, and
`scripts/verify_r7_browser.mjs`; C1/C2/C4/C7 are recorded in `docs/decisions.md`.

**Measured at Milestone M3 close.**
- Full gate (`~/go-quality/check.sh .`: goimports, go vet, golangci-lint 0 issues, govulncheck clean, all 7 packages
  `go test -race -shuffle`): **PASS**.
- `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...`: **PASS**.
- Pure JS logic suites: `scripts/test_player_logic.mjs` (**7/7 PASS**) and `scripts/test_r7_logic.mjs` (**5/5 PASS**,
  including two-marker Bark Huts clock-sync parity with `NOTES.md` §3 and `applySwapAz` / `compassBearing` geometry).
- End-to-end headless Chrome verification (`scripts/verify_r7_browser.mjs`): spectrogram tile render + 2D drag box,
  untrusted recorder clock hint, `M` markers + S1 note-focus preservation, two-marker sync (`06:24:34`) + S6 confirm
  reset + heading + swap, 3D tone tracker path, narrow-band 1880 Hz tone presence detection, all 4 export kinds +
  no-clobber + source refusal, and restart persistence — **ALL PASS** (0 console errors, 0 external requests, 0
  leftover Chrome/ambix processes).

**Not checked.** R7.8 real human-timed 10-minute walkthrough on `261206_001.WAV` (requires Matt or a human user who has
not seen the recording before); Windows runtime testing (R8.2).

## 1 January 2027: R8 closed (B-format, Windows readiness, user README — Milestone M4)

**Built.**
- R8.1 (B-format input): Added first-order `ambix` (SN3D, `W Y Z X` or `ACN0..3`) and `fuma` (`W X Y Z`, W −3 dB)
  support in `internal/ambi/convert.go` (`FromAmbiX`, `FromFuMa`) and `internal/ambi/layout.go` (`bFormatMap` with
  data-driven `wGain`/`xyzGain` and panicking zero-value `bKindInvalid`), wired through every DSP engine (`doa.go`,
  `median.go`, `track.go`, `render.go`, `spec.go`, `presence.go`) while preserving 100% bit-exact A-format output.
  Added `Info.LayoutConflict` warnings on CLI stderr and in server `Problems` when an explicit `--layout` overrides a
  file's own declaration.
- R8.2 (Windows readiness): Audited all `os.Rename` call sites (every temp file closes before rename), hardened
  `internal/server/export.go` (`pathInsideDir` now checks `os.SameFile` across target ancestors plus lexical fallback,
  catching UNC-vs-mapped-drive, symlinks, and case-insensitive FS variants) and `cmd/ambix/analyse.go` (`samePath`),
  added cross-platform export path suggestion (`R7.suggestExportPath`) and Windows Explorer `"Copy as path"` quote
  stripping (`R7.cleanPastedPath` / `cleanPathInput`), and guarded symlink-only test assertions so `go test` runs
  cleanly on stock Windows without Developer Mode.
- R8.3 (README & docs tidy): Moved `SPEC.md`, `NOTES.md`, `GOTCHAS.md`, and `ADVICE.md` into `docs/`, updated
  `AGENTS.md` links, removed the stale `(as each is built)` note from `ambix -h`, and replaced the hand-over
  `README.md` with a stranger-ready user README covering build/cross-compile, quickstart on the included 25 s fixture,
  supported layouts (with honest unverified-H3-VR-B-format caveats), browser controls, CLI reference, and per-OS config
  paths.

**Review.** Hickey × Armstrong, After pass on `r7..32ac9c6`, by Claude Fable 5.2 (verified A-format SHA-256 identity on
the fixture against `r7`, independent external A→AmbiX/FuMa conversion parity showing 0 byte differences in `points.bin`
and identical 226-line track CSVs plus a failing negative control when swapping formats, arm64 & Rosetta amd64 goldens,
`GOOS=windows go vet ./...`, and README CLI walkthrough). Verdict: ready to tag `r8` after M1. Resolved M1, S1, S2,
S4–S9, C7, and C8 with regression tests in `internal/ambi/bformat_test.go`, `internal/server/r8_test.go`,
`cmd/ambix/info_test.go`, `cmd/ambix/analyse_test.go`, and `scripts/test_r7_logic.mjs`; recorded S3 and C1–C6/C10 in
`docs/decisions.md`.

**Measured at Milestone M4 close.**
- Full gate (`GOMAXPROCS=4 nice -n 10 ~/go-quality/check.sh .`: goimports, go vet, golangci-lint 0 issues, govulncheck
  clean, all 7 packages `go test -race -shuffle`): **PASS**.
- Windows cross-build (`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...` and `go build -o ambix.exe ./cmd/ambix`):
  **PASS** (13 MB PE32+ x86-64 Windows console executable).
- Pure JS logic suites: `scripts/test_player_logic.mjs` (**7/7 PASS**) and `scripts/test_r7_logic.mjs` (**7/7 PASS**,
  including Windows drive/UNC/spaces export paths and Explorer quote stripping).
- End-to-end headless Chrome verification (`scripts/verify_r7_browser.mjs`): **ALL PASS** (0 errors, 0 external
  requests, 0 leftover Chrome/ambix processes).

**Not checked (human/physical checks open for Matt).**
- R8.1: Real Zoom H3-VR AmbiX/FuMa recording header auto-detection and the 10 s screen-side clap test (`docs/SPEC.md`
  §12.1).
- R8.2: Live Windows PC run of `ambix.exe` against `P:\` (forced full-file < 15 s benchmark, cross-machine SMB cache
  hit check, browser open/play/export).
- R8.3: Stranger end-to-end README run and final product name decision (`docs/SPEC.md` §12.3).
- R7.8: Human-timed 10-minute discovery walkthrough on `261206_001.WAV`.

## 1 January 2027: Post-R8 browser UX polish (`bed66f9`)

**Built (from Matt's hands-on spectrogram & transport feedback).**
- **Spectrogram band dragging & click safety (`internal/web/app.js`, `internal/web/r7_helpers.js`):** draggable upper/lower
  cyan pitch-filter lines (`specBandHitTest`, `dragFilterBand`, `ns-resize` cursor, clean role swap on crossover,
  playhead & span preserved), `8 px` click-vs-drag jitter guard, double-click full-range frequency reset, and a
  50-step deduplicated undo stack (`Ctrl+Z` / `⌘Z`).
- **Persistent time spans & span markers (`internal/cache/markers.go`, `internal/server/export.go`, `internal/web/app.js`):**
  spectrogram 2D box drag highlights a persistent time span on both the spectrogram and activity strip (`Span … ✕` pill,
  `Esc` clears). `M` drops a span marker (`end_time_s` optional on `Marker`, validated `end > time_s`, exported as
  `start–end` ranges in `markers.md`), and clicking a span marker restores its span.
- **Transport, loop, prefs & compact bar (`internal/web/index.html`, `internal/web/app.js`):** `-2s` / `+2s` nudge buttons
  synced with `←` / `→` keys (default ±2 s, configurable `0.1–60 s` in **Prefs** persisted to `localStorage` key
  `ambix.prefs.v1`), **Loop** (`L`) looping the active span or whole file across audio and silent scrub, and a compact
  `?` shortcuts & activity-strip legend popover replacing the inline dock note.

**Measured.**
- Full gate (`GOMAXPROCS=4 nice -n 10 ~/go-quality/check.sh .`, all 7 Go packages `-race -shuffle`): **PASS**.
- Windows cross-vet (`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...`): **PASS**.
- Pure JS logic suites: `scripts/test_player_logic.mjs` (**7/7 PASS**) and `scripts/test_r7_logic.mjs` (**11/11 PASS**).
- Headless Chrome verification (`scripts/verify_r7_browser.mjs`, extended for click safety, double-click reset, `Ctrl+Z`
  undo, crossover line drag, configurable nudge/Prefs reload persistence, Loop, `?` popover, and span marker
  create/export/restart persistence): **ALL PASS** (0 errors, 0 external requests).


## 2 January 2027: Live waterfall drawn at double size on retina screens

**Reported by Matt.** In `ambix live` with the H3-VR connected, the spectrogram showed no playhead and no trail
length.

**Cause.** File mode's `drawSpecStrip` and live mode's `drawWaterfall` share the `#specStrip` canvas.
`drawSpecStrip` leaves a `devicePixelRatio` scale on the context; `drawWaterfall` draws in device pixels and did not
reset it. At a ratio of 2 the waterfall was drawn at double size, so its right-hand end (the NOW gutter, the
playhead and the trail pill) fell off the canvas. At a ratio of 1 the picture is correct, which is why the existing
live check, run only at 1, passed.

**Fixed.** `drawWaterfall` resets the transform before drawing (`internal/web/live.js`).

**Measured.**
- Reproduced with the real H3-VR in headless Chrome at ratio 2 before the fix; after it the playhead, "NOW" label
  and "3.0s trail" pill are drawn.
- New check `scripts/verify_live_browser.mjs` runs live mode from the fixture at ratios 1 and 2 and reads the gutter
  and playhead pixels: **PASS** at both; **FAILS** at ratio 2 with the fix removed.
- Full gate: **PASS**. `go test -race ./...` on all 8 packages: **PASS**. `scripts/verify_r7_browser.mjs` and
  `scripts/test_r7_logic.mjs` (11/11): **PASS**.

**Not checked.** Matt's own screen and browser; ratios other than 1 and 2. Latency is shown as a badge in the Live
Input box, not in the spectrogram; whether it should also be in the NOW gutter is an open question for Matt.

**Housekeeping.** A stray `stiggle.db` (a Stiggle progress-board database, never committed to `master` or pushed)
was in the repo root. Matt said it does not belong here; moved to the Trash.

## 2 January 2027: Live waterfall — draggable playhead, box-drag filter, dimmer trail

**Asked for by Matt** after the retina fix: drag a box on the spectrogram to set the high/low filter (file mode had
it; live mode ignored the press), drag the playhead left and right, and make the playhead and trail less bright.

**Built (`internal/web/live.js`, `internal/web/app.js`).**
- **Playhead drag.** The live playhead can be dragged back through the 30 s waterfall. The 3D view then shows the
  trail ending at that moment. A press in the NOW gutter returns it to NOW; a click on the waterfall places it. The
  gutter label reads the offset ("-6.0s") and the part of the waterfall newer than the playhead is dimmed.
- **Box drag.** Dragging a box sets the pitch filter from the box's top and bottom (50 Hz steps, undoable). The box's
  width is ignored in live mode, because the waterfall scrolls under it.
- **Dimmer overlay.** Trail tint alpha 0.17 → 0.07, trail top bar 1.0 → 0.55, dashed tail line 0.92 → 0.50,
  playhead line from solid green with a solid white core to green 0.55 with white 0.45. The carets stay solid.

**Measured.** `scripts/verify_live_browser.mjs` now drives the mouse at ratios 1 and 2: playhead dragged to the
middle reads 15.0 s back and its caret is drawn there; a gutter press returns to 0; a click at 80% reads 6.0 s; a box
from 25% to 75% of the height sets 3000–9000 Hz of 12000. **PASS** at both ratios. Full gate **PASS**;
`verify_r7_browser.mjs`, `test_r7_logic.mjs` (11/11), `test_player_logic.mjs` (7/7) **PASS**.

**Not checked.** The real H3-VR and Matt's screen; whether the new brightness is what he wants (values above are a
first guess). The point ring holds 16,000 points, so at high point rates the 3D view may have less than 30 s to
look back through even though the waterfall shows 30 s.

## 2 January 2027: Hover help and "?" marks in the panel

**Asked for by Matt:** a description and explanation when hovering a label, and a small question mark for concepts.

**Built (`internal/web/help.js`, new; styles in `index.html`).** One table of 45 entries keyed by control id, each
with a one-line description and, for most, a short explanation. Hovering a label or button for 0.35 s shows a
styled tip beside the panel. The 14 concept entries (latency, mic format, beam, beam pattern, high-pass, gain,
trail length, lowest and highest pitch, min level, min SNR, min directness, "louder = closer", swap front and
back) also get a "?" mark; clicking it pins the tip, and Escape or a click elsewhere closes it. The tip replaces the
browser's own `title` on those controls, except the latency badge, whose title carries the live breakdown.

**Where the text comes from.** `docs/SPEC.md` and `docs/NOTES.md` (directness 0 to 1 and "0.7 keeps the clearest
tenth", SNR against the bin's median, pattern 0.25 to 1, tracker score 3.4 and 5 to 6 for the quad close by), and
the page's own labels (stereo ±90° and ±45°).

**Measured.** `scripts/verify_live_browser.mjs` at ratios 1 and 2: 14 question marks; hovering "Min directness"
shows its text; the tip hides when the pointer leaves; clicking the "Min SNR" mark pins it; Escape closes it.
**PASS**. Full gate **PASS**; `verify_r7_browser.mjs` and `test_r7_logic.mjs` **PASS**.

**Not checked.** The help text has not been read by Matt or reviewed for accuracy by anyone else. "Min level" says
the scale is uncalibrated dB; I did not trace its exact reference. The Tools drawer entries (tracker, tone
presence, sync) were not hovered in a browser, only the side panel. No touch-screen test.

## 2 January 2027: Drag the trail's tail marker to set the trail length

**Asked for by Matt.** The dashed tail line of the live trail on the waterfall can now be dragged; the trail length
becomes the time between that point and the playhead (1 s to 30 s). It drives the same "Trail length" slider, so it
moves in the slider's steps (about 3.5% each).

**Measured.** `scripts/verify_live_browser.mjs` at ratios 1 and 2: dragging the tail from 3 s to a third of the
way back reads 10 s (±0.6), the playhead stays at NOW, and dragging back restores 3 s. **PASS**. Full gate **PASS**;
`verify_r7_browser.mjs` **PASS**.

**Not checked.** Matt's screen and the real mic. With the trail at its 1 s minimum the tail is about 45 px from
the playhead, so the two grab zones do not overlap; not tested on a narrow window.

## 2 January 2027: R9 (live mode) reviewed and fixed

**Why.** Matt: "review it, let's make it good." Live mode (about 5,900 lines since `r8`, built by another agent and
extended by me on 2 January) had no cards, review or decisions. It is now rung R9, with seven cards.

**Review.** Two Fable reviewers, Hickey × Armstrong (Luminaries, After pass), on `r8..1078e84`: one on the Go side,
one on the browser side. Go verdict: **fail** ("when ffmpeg dies or stalls, or the process is killed mid-recording,
the user is told nothing"). Browser verdict: **concerns** ("the page has no notion of the stream or the recording
having stopped", plus a sign-convention mismatch).

**Go findings (12) and what was done** (`2191e26` and the commit after it).
1. Capture ending or stalling was silent. **Fixed:** explicit ended state with reason on status, events and stderr;
   3 s stall warning that clears; record start refused after the end.
2. The stderr reader died after about six minutes (ffmpeg's progress lines end in `\r`). **Fixed:** `-nostats`, and
   a reader that splits on `\r` and `\n`, cuts long lines and cannot stop.
3. A recording was not a valid WAV after a crash. **Fixed:** header rewritten each second; SIGHUP handled; a failed
   finish is reported.
4. Live record could truncate the source recording with `force`. **Fixed:** `force` removed; always exclusive
   create.
5. One goroutine read, wrote, rendered, analysed and published. **Fixed:** a reader goroutine and a 2 s queue with
   an overrun count.
6. One non-finite sample killed the stream on B-format layouts. **Fixed:** samples cleaned at the session boundary;
   an unencodable frame is reported.
7. The recorder could stop silently or report a false error. **Fixed:** status broadcast on failure; no error if the
   user stopped it first; the loser of a concurrent start removes its file; the 4 GB message says what to do.
8. `--device` could not work on Linux. **Fixed** (not run on Linux).
9. `cmd.Wait` ran while pipes were being read. **Fixed:** Wait follows the end of stderr.
10. Errors did not say what to do; auto-pick matched "zoom". **Fixed.**
11. Tests: no `t.Parallel()`, no stereo/swap sign test, no failure paths. **Fixed:** 9 new tests.
12. No decisions or lab notes; live defaults outside Ashlar. **Recorded** in `docs/decisions.md`; Ashlar deferred.

**Browser findings (15) and what was done.**
1. A stopped recording still showed as recording. **Fixed** (status refetched when a frame says it stopped).
2. Stream death or stall was invisible. **Fixed:** badge turns to STALLED / DISCONNECTED / STOPPED, the playhead
   goes grey, meters drop, the bearing line says "No live signal", the banner says what to do.
3. Beam with swap on listened the opposite way. **Fixed** on the server; sign tests added.
4. Listen panel and server disagreed after a reload. **Fixed:** the page pushes its listen settings on connect.
5. Restarting `ambix live` replayed the old session's dots. **Fixed:** buffers cleared when time goes backwards.
6. The waterfall counted frames, the sphere counted time. **Fixed:** missing frames are drawn as a gap.
7. The "spectrogram off" preference removed the live waterfall. **Fixed.**
8. The monitor could play re-anchored audio over queued audio. **Fixed**; monitor failures are shown as errors.
9. Sliders read "all" below the server's floors. **Fixed:** slider minimums come from the status.
10. File-mode keys acted in live mode. **Fixed:** arrows nudge the playhead; Space, L and M do nothing.
11. False labels in live mode. **Fixed:** band-pass option hidden, "last 2 s", "30 s" not "whole recording", manual
    gain starts from the applied gain.
12. A span marker recorded a bearing from outside its span (file mode). **Fixed:** mean over the span.
13. The browser check could test a stale binary and tested no direction. **Fixed:** it builds first, and checks
    the bearing, a freeze gap and a killed server.
14. Ten help entries were wrong or unsupported. **Fixed** as the reviewer specified. **Correction:** the earlier
    note said 45 entries; there are 44.
15. On a 1× display a third of the waterfall's rows were skipped. **Fixed:** rows averaged down first.
    Not verified by pixel.

**Measured (acceptance numbers).**
- Full gate: **PASS** (`go test -race -shuffle` 72 s).
- `scripts/verify_live_browser.mjs` (builds its own binary; ratios 1 and 2): **PASS**.
  Bearing line over 7.5–8.5 s of the fixture: 8 readings RIGHT, mean −73° (fixture: −60°, tolerance 25°).
  Playhead drag 15.0 s, click 6.0 s, box 3000–9000 Hz, trail 3 s ↔ 10 s, 1 s freeze → 20 gap columns,
  ambix killed → DISCONNECTED with a banner.
- `verify_r7_browser.mjs` (0 errors, 0 external requests), `test_r7_logic.mjs` 11/11, `test_player_logic.mjs` 7/7:
  **PASS**.
- Real H3-VR, new capture path: 53 frames in 3 s (17.7/s at 44.1 kHz), no error, no dropped blocks, clean stop on
  Ctrl-C with no ffmpeg left behind. A second `ambix live` (Matt's, old binary) was running on the same mic.

**Not checked.**
- The fixes were not re-reviewed.
- Unplugging the real mic mid-session; the tests use a scripted source that returns the error ffmpeg would.
- Whether ffmpeg really stalls when its stderr pipe fills (finding 2); the fix removes the cause either way.
- Linux and Windows live capture (read, not run). Safari and Firefox.
- The audible result of the monitor fix (8) and the 1× row fix (15).
- That the new sign tests fail on the old code (not run against it).
- The mean live bearing is 13° from the file-mode figure; within tolerance, cause not looked into.
- 34 help entries the reviewer did not reach, including the Tools drawer.
