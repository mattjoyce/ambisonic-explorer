# Decisions to circle back to

Decisions made on the way, each with its reason and what would make us change it. Every rung close reads this list
and checks each decision made or touched in that rung: does it still hold, given what the rung taught us? Mark the
outcome under the decision (kept, changed, or deferred to a later rung) with the date.

## R0.1 · The project lives in `~/Projects/ambisonic-explorer`, with the spec at its root

- **Decided:** the spec folder's contents are the repo root, as `README.md` intended. The `/Volumes/Projects` copy is
  left untouched as the hand-over record.
- **Why:** the spec says the folder becomes the root of the project. Other Go projects live in `~/Projects`.
- **Revisit at:** R8.3, when `README.md` becomes the user's README and the spec files move under `docs/`.
- **Kept (6 December 2026, R0 close):** nothing in R0 argued against it.
- **Kept (8 December 2026, R1 close):** nothing in R1 argued against it.
- **Changed (1 January 2027, R8.3 close):** `SPEC.md`, `NOTES.md`, `GOTCHAS.md`, and `ADVICE.md` moved into `docs/` and `README.md` replaced with the user-facing README as planned.

## R0.1 · Ashlar for configuration, an agreed dependency

- **Decided:** runtime configuration is composed with `github.com/mattjoyce/ashlar/yamlconfig`, from a tagged
  GitHub release (v0.4.0 today). It brings `go.yaml.in/yaml/v3`, `santhosh-tekuri/jsonschema/v6` and `golang.org/x/text`.
- **Why:** Matt asked for it (6 December 2026). It replaces hand-rolled flag and environment parsing and gives every
  effective value its provenance, which suits "a marker keeps the settings it was made with". SPEC.md section 4 asks
  for the standard library where it is enough; this is the agreed exception.
- **Revisit if:** Ashlar's pre-1.0 surface changes under us, or the dependencies fail govulncheck.
- **Deferred to R1 (6 December 2026, R0 close):** Ashlar is not imported until R1.2.
- **Kept (8 December 2026, R1.2):** imported at v0.4.0 from the GitHub tag. It brought only `go.yaml.in/yaml/v3`
  (the schema package is not used); govulncheck is clean.

## R0.1 · The 14 MB fixture recording is committed

- **Decided:** `fixtures/circles_pack2_797s_25s.wav` is in git.
- **Why:** acceptance tests 2 to 7 need it, and a clone must be able to run the gate.
- **Revisit if:** more fixtures arrive and the repo grows past what a clone should carry (then Git LFS or a fetch step).
- **Kept (6 December 2026, R0 close):** the R0 tests depend on it.

## R0.1 · Card slug `ambisonic-explorer`

- **Decided:** cards live in `~/kanban/ambisonic-explorer/cards`.
- **Why:** the repo has no remote yet, so the kanban skill's slug is the directory name.
- **Revisit if:** a GitHub remote is added: the skill would then derive `mattjoyce-ambisonic-explorer`. Keep the folder
  as it is and say so in `AGENTS.md`, or move the cards then.
- **Kept (6 December 2026, R0 close):** still no remote.
- **Kept (8 December 2026, R1 close):** the repo still has no remote.

## R0.2 · The fixture's points are pinned bit for bit

- **Decided:** `internal/ambi/testdata/fixture_points_reference.csv` holds the reference package's 1,790 points at
  full precision, and `TestFixtureMatchesReference` requires exact equality.
- **Why:** "numbers must not move by more than rounding" (ADVICE.md) is only checkable if rounding is defined. Exact
  equality makes any change to the maths visible. It holds on arm64 and on amd64 (Rosetta) today, so Go is not fusing
  multiply-adds differently across the two here.
- **Revisit if:** a deliberate change to the maths (R2.1's streaming passes, R2.4's band) moves points; then explain
  each difference on the card and regenerate, or switch to a tolerance with a stated reason. Also if amd64 and arm64
  ever disagree: that is the fused multiply-add question (Worldgen R0.5), and the fix is explicit `float64()` casts.
- **Kept (6 December 2026, R0 close):** still exact on arm64 and amd64 after the review fixes.
- **Kept (8 December 2026, R1 close):** still exact on arm64 and amd64 after `Analyse` began taking a `Layout`; the arithmetic did not change.
- **Kept (29 December 2026, R2 close):** exact-median streaming at 5.6 kHz still matches the 1,790-row CSV bit for bit on arm64 and amd64; `testdata/fixture_points.bin` pins the 12 kHz histogram default (1,801 points).

## R0.2 · FFT returns an error instead of panicking

- **Decided:** `FFT` returns an error for a length that is not a power of two.
- **Why:** go-quality forbids `panic` outside startup. The length comes from configuration (R1.2), which is outside
  input, so an error is right by Worldgen's rule as well.
- **Revisit if:** a planned FFT (twiddles computed once per size) arrives for speed in R2; its constructor takes the error then.
- **Kept (6 December 2026, R0 close).**
- **Kept (8 December 2026, R1 close):** untouched in R1.

## R0.4 · Damaged metadata fails the open; truncated metadata does not

- **Decided:** an `iXML` chunk that cannot be read is an error from `Open`, except when its body is cut short by the
  end of the file, which keeps the audio and drops the partial `iXML`. (`bext` already failed the open on any read
  error, as in the reference.)
- **Why:** Sol's R0 review: silently dropping a damaged `iXML` turns "the file declares its layout" into "the file
  declares nothing". A cut-off chunk at the end is the dead-battery case (GOTCHAS.md 8), where the audio is worth
  keeping; R1.3 then refuses the missing layout with a sentence, so nothing is guessed.
- **Revisit at:** R1.1/R1.3. The review noted the alternative: keep the audio and return a diagnostic beside it.
  That fits better once `ambix info` can show warnings; `bext` should get the same truncation rule then.

- **Changed (8 December 2026, R1.1):** Matt chose B. Damaged and truncated metadata both open the audio and come
  back as `Info.Problems`; see "R1.1 · Damaged metadata opens with its problems as data".

## R0.4 · Second review (Opus): what was fixed, and what waits for its card

Opus re-reviewed R0 after the close at Matt's request (it could run Go; Sol could not). No must-fix. Fixed, with tests:
sample rate or channels of 0 refused at `fmt` (was a divide-by-zero panic in `Analyse`); `Analyse` refuses a file
that is not 4 channels, settings that cannot work (N not a power of two, hop 0, an empty band or one past Nyquist, a
band under one bin) and a file too short to analyse, each with a sentence (was `nil, nil` or wrong points);
`DefaultParams` rounds N to the nearest power of two (44.1 kHz gave 3763 and failed; 48 kHz still gives 4096, golden
unchanged); `zTRKn=` names go to channel n-1 and duplicate or missing numbers fail the open (they were taken in text
order, so a swapped pair would rotate every bearing 180 degrees about X); a failed chunk-header read and a damaged
`ds64` are errors (they were swallowed, against the decision above); an empty file says it is not a recording;
`ambix rec.wav --no-browser` reaches the open path; the golden CSV can be regenerated with `-update`.

- **Deferred to R1.3:** when `bext` and `iXML` both name tracks and disagree, `bext` wins silently. The declared
  layout should keep both sources and refuse a conflict. Also: the capsule order is hard-coded in `fillFrame`; R1.3's
  layout value should be passed in.
  **Done (8 December 2026, R1.3):** both lists are kept (`BextTracks`, `IXMLTracks`); `Info.Layout()` refuses a
  conflict; `Analyse` takes the `Layout` and maps channels to capsules through it.
- **Deferred to R1.1:** `Reader` embeds `Info` as exported, mutable fields that `ReadFrames` trusts as its read plan
  (`r.Channels = 0` then a read panics). Make `Info` a returned value and keep the read plan private before R2.2
  shares a `*Reader` across workers.
  **Done (8 December 2026, R1.1):** `Info()` returns a copy; the read plan is private and fixed at `Open`.
- **Deferred to R1.1, a choice to make there:** fail the open on damaged metadata (the rule now) or return the audio
  with a list of problems as data. The two reviews pull opposite ways; decide it, don't split it.
  **Decided (8 December 2026, R1.1):** B, Matt's choice; see "R1.1 · Damaged metadata opens with its problems as data".
- **Deferred to R2.1/R2.2:** `Analyse` takes no context and keeps nothing on a failed read. When chunks run in
  parallel, the collector is the supervisor: workers return errors and never panic, since Go has nothing above a
  goroutine to restart it.
  **Done (29 December 2026, R2 close):** `Analyse` and `Stream` take `context.Context`; `fanOut` supervises workers and
  converts panics to errors; `PointsWriter` drops unfinished temp files on failure or signal; `points()` stops emitting
  promptly on cancellation (Fable A7).
- **Noted:** Matt's Opus agent rule is that Opus does not audit work Opus built, and R0 was built on Opus. Matt asked
  for it by name; it is the less independent of the two reviews.
- **Circled back (8 December 2026, R1 close):** the R1.1 and R1.3 items are done (marked above). The R2.1/R2.2 item (context, workers that return errors) is still deferred: nothing in R1 runs in parallel.
- **Circled back (29 December 2026, R2 close):** every deferred R0.4 item is now done.

## R1.1 · Damaged metadata opens with its problems as data (Matt's choice B)

- **Decided (Matt, 8 December 2026):** `Open` refuses only what stops the audio being read: no RIFF/RF64 header, a
  damaged `fmt `, `ds64` or chunk header, no `data`. Damaged or unreadable metadata (`bext`, `iXML`, a track list
  that numbers its tracks oddly, an `iXML` cut short by the end of the file) leaves that field empty and is returned
  as a `Problem` in `Info.Problems`. Whatever needs the missing fact refuses at the point of use: no layout, no
  analysis; no recorder clock, no wall-clock time.
- **Why:** both sides of the pair hold. Nothing is guessed and nothing vanishes (Armstrong: the refusal still
  happens, at the step that needs the fact; Hickey: the problem is a value the caller can see and print). It is the
  only rule under which R1.3's "state the layout by hand" can rescue a file with a damaged `iXML`.
- **The split is by what the chunk carries, not a compromise:** audio chunks refuse, metadata chunks report. The R0.4
  note said "decide it, don't split it"; this decides it, with the line drawn at "can the samples be read".
- **Supersedes:** R0.4 "Damaged metadata fails the open; truncated metadata does not" (both are now problems).
- **Revisit if:** a caller ignores `Problems` and shows a result built on a field it reported missing.
- **Kept (8 December 2026, R1 close):** Astra's review took the same side ("keep the R1.1 decision"), and found where it leaked: a second, damaged `bext` left the first one's fields looking sound. Fixed: a repeated metadata chunk is a problem and neither is used.

## R1 · The R1 close review is by Astra

- **Decided (Matt, 8 December 2026):** "Fable or Astra". Astra (OpenAI-lineage, read-only audit mode) runs the
  Hickey × Armstrong After pass at R1.4, because R1 is built on Opus and a cross-vendor reader is the more independent
  one. Fable if Astra fails to run.
- **Revisit if:** Matt names a reviewer for a later rung.
- **Kept, with a caveat (8 December 2026, R1 close):** Astra's sandbox could not run Go, so all six findings were by reading. All five it could be tested on reproduced here before fixing. A reviewer that can run the code would be better; Sol had the same limit at R0.

## R1.2 · Settings are one embedded `defaults.yaml`; checks are Go, not a JSON schema

- **Decided:** every key and its default is in `internal/config/defaults.yaml`, embedded in the binary. It is the
  list of keys (anything not in it is refused, from the file, `AMBIX_` or `--set`) and their documentation. Domain
  checks are `Config.Check` in Go, each naming the key, its value and what to set. Ashlar's `schema` package is not
  used, so Ashlar v0.4.0 brings one module, `go.yaml.in/yaml/v3`, not the three R0.1 expected.
- **Why:** one place to read the settings; a schema would repeat the keys and the Go checks would still be needed for
  rules across fields (a band's two ends).
- **Revisit if:** the settings grow lists or maps, where a schema's structure checks would start to earn their keep.
- **Kept (8 December 2026, R1 close):** Astra's null finding was a gap in the Go checks, not an argument for a schema; the fix checks each value's kind against its default.

## R1.2 · An unknown `AMBIX_` variable or key fails the command

- **Decided:** a misspelt key in the config file, an `AMBIX_` variable that names no setting, and an unknown `--set`
  key all stop the command with the name and what to do. Not problems-as-data, unlike a recording's metadata.
- **Why:** the user wrote it to change something; carrying on with the default would ignore what they asked for, and
  nothing is lost by stopping (the fix is theirs, and immediate). A recording's damaged metadata is different: the
  audio is still worth having.
- **Revisit if:** Matt runs ambix in an environment he does not control where stray `AMBIX_` variables appear.
- **Kept (8 December 2026, R1 close).**

## R1.2 · Defaults not measured on the recording

- **Decided:** `analysis.median_window_s` 60, `audio.auto_gain_percentile` 99.9 and `audio.limit_dbfs` -1 are
  placeholders: SPEC.md asks for the settings but gives no numbers. `defaults.yaml` says "not measured" beside each.
- **Revisit at:** R2.3 (windowed median) and R6 (audio), where each is used and can be measured.
- **Deferred (8 December 2026, R1 close):** to R2.3 and R6, as written.
- **Kept `median_window_s: 60` (27 December 2026, R2.4):** measured at 10, 30, 60 and 120 s on the full recording;
  60 s keeps Pack 2 circling (1,141 points against 1,087 in file mode) while suppressing the 170 s steady 1.88 kHz
  tone by 89% (1,129 -> 120). The two audio defaults still wait for R6.
- **Kept `auto_gain_percentile: 99.9` and `limit_dbfs: -1` (29 December 2026, R6 close):** measured on Bark Huts
  (`+22.92 dB` auto-gain, 0.33% samples limited) and the 25 s fixture (`+24.27 dB`), applied with exact float64
  consistency across chunks (`gain=auto`, Fable H2); human listening audition remains open for Matt in a headed browser.

## R1.2 · The analysis band default stays 600 to 5600 Hz for now

- **Decided:** the config default is the reference's band, so `Analysis.Params(48000)` equals `ambi.DefaultParams` and
  the golden points stand (pinned by `TestDefaultsAreTheSpecsNumbers`). SPEC.md 5.3's product change (analyse to
  12 kHz, mark above 6 kHz as low confidence) is R2.4's, with the golden regenerated there on purpose.
- **Revisit at:** R2.4.
- **Deferred (8 December 2026, R1 close):** to R2.4.
- **Changed (27 December 2026, R2.4):** default is now 600 to 12000 Hz, with `testdata/fixture_points.bin` regenerated
  (1,801 points, 11 above 6 kHz) and `testdata/fixture_points_reference.csv` still pinned at `examples/go`'s 5600 Hz
  band. See "R2.4 · Default band is 600 to 12000 Hz".

## R1.2 · The FFT size is given at 48 kHz and scaled

- **Decided:** `analysis.fft_size_at_48k` (4096), scaled to the file's rate and rounded to a power of two by the same
  `ambi.NearestPow2` the reference uses, so the window stays near 85 ms at 44.1 or 96 kHz. A size that is not a power
  of two is refused, not rounded.
- **Why:** a bare `fft_size` would mean a different window length at each rate, and `0 = auto` hides the value.
- **Kept (8 December 2026, R1 close).**

## R1.2 · `tracker.exclude_hz` is a string of ranges

- **Decided:** `"1850-1910, 3700-3800"`, parsed and checked by the app, not a YAML list.
- **Why:** one form works in the file, in `AMBIX_TRACKER_EXCLUDE_HZ` and in `--set`. Ashlar binds environment
  variables to scalars only.
- **Kept (8 December 2026, R1 close):** NaN and Inf ends are now refused (Astra's review).

## R1.3 · A layout is stated by hand with `--layout`, for now

- **Decided:** a file with no usable declared layout is refused at the point of use with "state the layout by hand
  with --layout h3vr-a-upright". The flag names an entry in `ambi.Layouts`; `ambix info` then shows both the stated
  layout and what the file declares.
- **Why:** a layout belongs to the recording, not to configuration (AGENTS.md), so it is not an Ashlar key. There is no
  cache yet to keep it in.
- **Revisit at:** R5, when `markers.json` exists: a stated layout is saved there with the recording's other settings.
- **Deferred (8 December 2026, R1 close):** to R5 (`markers.json`).
- **Done / Kept (29 December 2026, R5 close):** an explicit `--layout` / `POST /api/open` layout is saved in `markers.json` (`layout_id`) when the cache folder is writable and the schema version is supported (never rewriting a newer schema version, Fable S3), and restored automatically on reopen.

## R1.3 · The two track lists must agree, and iXML is read by index

- **Decided:** `bext` and `iXML` are both read; if both name tracks and they differ, no layout is used (refused,
  with `--layout` as the way out). iXML names go to their `INTERLEAVE_INDEX`, as `zTRKn` names go to n. A layout
  that is a reordering of FLU FRD BLD BRU is analysed through the reordering (tested with a synthetic plane wave
  from az +60, el +10: right when declared, az -19 el -58 when the same file declares the usual order).
- **Why:** the R0 review found `bext` won silently, and text order could rotate every bearing. The bearing a wrong
  order gives looks plausible, so only the declaration can catch it.
- **Revisit if:** a real recorder writes the two lists differently on purpose.
- **Kept (8 December 2026, R1 close):** tightened after Astra's review: an unnamed track no longer hides a duplicate index.

## R1.3 · A data size past the end of the file is a problem, not silent

- **Decided:** the clamp stays (GOTCHAS.md 8) and is now reported as a `data` problem with both numbers. The header
  fixture shows it ("the header says 1284238848 bytes of audio, the file holds 0").
- **Why:** problems are data (R1.1); a truncated recording is worth knowing about.
- **Kept (8 December 2026, R1 close).**

## R1.3 · AmbiX and FuMa are recognised by the recording mode, unverified

- **Decided:** a `Rec Mode` containing "AmbiX" or "FuMa" (any case) declares that B-format; `Analyse` refuses it as
  card R8's. How the H3-VR actually writes these modes has not been seen (GOTCHAS.md, "Not verified").
- **Revisit at:** R8, with a real file recorded in each mode.
- **Deferred (8 December 2026, R1 close):** to R8.
- **Changed (1 January 2027, R8 close):** AmbiX (SN3D, `W Y Z X` / `ACN0..3`) and FuMa (`W X Y Z`, W −3 dB) are now supported across all DSP engines (`doa`, `median`, `track`, `render`, `spec`, `presence`) with exact synthetic and externally-converted parity against A-format; real H3-VR B-format header auto-detection and the screen-side clap test remain open for Matt.

## R1.3 · `ambix info` exits 1 when there is no usable layout, after printing everything

- **Decided:** everything the file says is printed first; then the layout's error goes to stderr and the exit is 1.
  With `--layout`, or a declared layout, the exit is 0. A B-format file has a usable declared layout and exits 0.
- **Why:** the card asks for a refusal; a script can see it, and a person still sees what the file is.
- **Kept (8 December 2026, R1 close).**

## R2 · Start R2 as the cards stand

- **Asked (10 December 2026, after the R1 close):** A, start R2 with cards R2.1 to R2.6 as written; or B, change the
  scope first. Recommended A: nothing R1 found argues for a different rung.
- **Decided (Matt, 10 December 2026):** "take recommendation": A.
- **Revisit if:** R2.1's streaming shows the rung's order is wrong (for example, `points.bin` needed before parallel
  chunks).
- **Kept (29 December 2026, R2 close):** the card order worked cleanly.

## R2 · The R2 close review is by Fable

- **Asked (10 December 2026):** who runs the Hickey × Armstrong After pass at R2.6. The options were:
  - Fable: in-process, can run Go and the gate, Anthropic-lineage, the costliest.
  - Astra: cross-vendor, but at R1 its sandbox could not run Go.
  - Sol: cross-vendor, the R0 reviewer, likely the same sandbox limit.
  - Opus: ruled out, since R2 is built on Opus and Opus does not audit work Opus built.
- **Recommended:** Fable. R2's risks are concurrency and byte-identical output for any worker count, and those bugs
  show up when the code runs, not when it is read. Both earlier reviews could only read.
- **Decided (Matt, 10 December 2026):** "take recommendation": Fable. This changes the R1 choice (Astra) for this
  rung only; the R1 entry stands as history.
- **Revisit if:** Fable cannot run the gate in its session, or Matt wants a cross-vendor eye again (Astra is the
  fallback).
- **Kept (29 December 2026, R2 close):** Claude Fable 5.2 ran the gate, local full-recording checks, and throwaway
  concurrency/fault stress tests; all 5 should-fix findings were empirically reproduced and fixed.

## R2.1 · Each bin's median level comes from a histogram, not a sorted column

- **The problem (found 10 December 2026, reading R2.1 against SPEC.md 5.3):** the reference takes the exact median
  of every frame's power per bin, which needs every frame of the file in memory. SPEC.md says not to hold the whole
  file and suggests sampling every 5th frame. The R2.1 card says peak memory must not grow with file length. An
  exact median, even of every 5th frame, still grows with the file, so the spec's suggestion and the card's
  criterion conflict.
- **Options put to Matt.** Sizes for the 37-minute recording were worked out by hand, not measured:
  - A: exact median of every 5th frame, as the spec words it. About 7.6 MB at 600 to 5600 Hz and 17 MB at 12 kHz,
    growing about 0.5 MB a minute. Points move against the golden set.
  - B: a histogram per bin over every frame, in 0.05 dB steps. About 8 MB, whatever the file length. Each median is
    within 0.05 dB of exact, so only points at the SNR threshold can change.
  - C: an exact median of every frame, as now. About 38 MB, or 87 MB at 12 kHz, growing with the file. It keeps the
    golden set bit-exact.
- **Recommended:** B, the only option whose memory is fixed. It should come with a test that runs the exact path beside
  it and counts every point that differs, so the change is measured.
- **Decided (Matt, 10 December 2026):** "take recommendation": B.
- **What this changes:** R2.1's criterion "equals the reference's 1,790 points, or every difference is explained" is
  met by the explanation branch. The differences are counted and listed on the card, and the golden set is not
  silently regenerated.
- **Revisit if:** the counted differences are more than a handful of threshold cases, or a 0.05 dB step proves too
  coarse or too costly when measured.
- **Kept (29 December 2026, R2 close):** only 3 threshold-boundary fixture points differed, the same histogram also
  powers R2.4's sliding window, and `histBucket` now clamps NaN/Inf explicitly for arm64/amd64 determinism (Fable A6).

## R2.5 · The full recording is also timed from a cold cache

- **Decided (10 December 2026, no input needed):** R2.5 times the full recording cold as well as warm. At R1, a 20 s
  read off the external volume took 1.4 to 1.9 s cold and 11 ms warm. The 15 s budget is still checked on Matt's PC
  in R8.2.
- **Measured (28 December 2026, R2.5, M1 8 GB, `ambix analyse`, 8 workers, default 600–12000 Hz, file median stride 5):**
  - SMB share (`/Volumes/Projects/.../261206_001.WAV`, 1.28 GB): **232.0 s** cold, **233.8 s** warm (`user` 25.3–25.8 s;
    macOS SMB did not keep the 1.28 GB file cached across opens; copying the file over the share took 182.9 s).
  - Local SSD copy (written with `F_NOCACHE`; `mincore` confirmed 0/78,386 pages resident before cold, 47,178/78,386
    = 60.2% before warm): **5.58 s** cold (`user` 26.5 s), **7.64 s** warm (`user` 26.9 s; CPU-bound under 8 GB M1
    load/thermals, vs 2.2 s on a quiet machine in R2.4).
  - Points: **176,791** at 12 kHz default (10,599 above 6 kHz, 2,121,508 bytes, byte-identical across all four runs);
    **165,566** at 5.6 kHz (`--set analysis.f_hi_hz=5600`) against the reference's **165,615** (-49, -0.03%, from
    R2.1's 0.05 dB histogram and stride-5 pass 1).
- **Kept (29 December 2026, R2 close):** cold and warm timings recorded; 15 s PC budget deferred to R8.2 as planned.

## R2.1 · Measured: the histogram costs 3 fixture points, and two passes double the reading over the share

- **Measured (10 December 2026, R2.1):**
  - With exact medians, the streaming passes give the 1,790 golden points bit for bit, with chunks of 1, 2, 7, 100 and
    600 frames (`TestFixtureMatchesReference`).
  - With the histogram they give 1,791. One point is only in the exact set: 24.743 s, 2918.0 Hz, SNR 10.021 dB. Two
    are only in the histogram set: 15.743 s, 3738.3 Hz, SNR 10.004 dB, and 3.943 s, 3949.2 Hz, SNR 10.004 dB. All
    three sit within 0.03 dB of the 10 dB threshold, and no SNR moved by more than 0.0250 dB.
  - On the full recording: 165,608 points against the reference's 165,615. Peak live heap is 22.0 MB, against
    21.1 MB on the 25 s fixture.
  - The histogram is 8.9 MB at 600 to 5600 Hz. Its size goes with the band: about 20 MB at 12 kHz (R2.4). The
    earlier estimate of "about 8 MB" held only for today's band.
  - Time, single-threaded, both passes: 15.4 s from a local copy, and 350 s over the SMB share
    (`/Volumes/Projects`). The share moves about 8 MB/s; `cp` of the file alone took 162 s. Each pass reads 85% of
    the file (a 4096-sample window every 4800), so two passes read it twice. CPU was 19 s.
- **Not decided, for Matt:** pass 1 could read every 5th frame, as SPEC.md 5.3 suggests. The histogram keeps memory
  fixed either way, and pass 1's reading over the share would drop to a fifth (about 350 s to about 210 s,
  estimated). The cost is a median from a fifth of the frames. This was not part of the choice made before R2.
- **Revisit at:** R2.2 (parallel chunks) and R2.5 (timings), where the share time and the 15 s budget are faced.
- **Decided (Matt, 11 December 2026):** "proceed as your recommend": every 5th frame, measured first. See "R2.1 ·
  Pass 1 reads every 5th frame". The share estimate above (about 210 s) proved wrong.
- **Kept (29 December 2026, R2 close):** R2.2's 50-frame reads + 8 workers brought SMB time down to ~copy speed (~232 s).

## R2.1 · Pass 1 reads every 5th frame, but never fewer than 2,000 frames

- **Decided (Matt, 11 December 2026):** pass 1 samples every 5th frame (`analysis.median_stride: 5`, the most it
  steps; 1 reads every frame). He chose it ("proceed as your recommend") after the R2.1 share timing, on the
  condition that its effect was measured first.
- **Measured before keeping it**, against every frame, both with the histogram:
  - On the full recording, pass 1 sees about 4,500 frames. 1,127 points drop and 1,085 appear: 1.34% of 165,608. On
    the points both runs keep, SNR moves by a median of 0.05 dB (95th percentile 0.20 dB, at most 0.35 dB). The
    total goes from 165,608 to 165,566.
  - On the 25 s fixture, pass 1 sees only 50 frames. 219 of 1,791 points change (12%), and SNR moves by a median of
    0.55 dB, at most 3.55 dB. `TestFixtureBearingsMatchTheReadme` failed.
- **Changed on the way (my call, recorded here for Matt):** the stride shrinks so that pass 1 samples at least
  2,000 frames. That number is the step `min(MedianStride, max(1, frames/2000))`.
  - A file shorter than about 6.7 minutes is read in full (that is under 4,000 frames at 10 a second).
  - The fixture is read in full, so its points are unchanged.
  - The full recording still steps by 5.
  - 2,000 was picked, not measured. The median error falls roughly as one over the square root of the number of
    frames: 0.55 dB at 50 frames and 0.05 dB at 4,500 fit that. By the same rule, 2,000 frames should give about
    0.08 dB.
- **Time, measured:**
  - Local copy: 15.3 s at every frame, 9.6 to 10.1 s at every 5th.
  - Over the SMB share: 384.8 s at every 5th, against 350 s at every frame. No faster. My "about 210 s" assumed the
    share was limited by its bandwidth. It is not:
    - Pass 2 alone reads 85% of the file, which at the 7.9 MB/s that `cp` gets would take about 140 s.
    - The run makes about 27,000 separate reads of 49 KB each, which works out to about 14 ms per read. That fits a
      share limited by the round trip of each read.
    - This is one run each, and the share's load was not controlled.
- **Revisit at:** R2.2. Reading in larger blocks (several frames per call), or reading in parallel, should be the
  fix for the share, not the stride. Also revisit if a short file's medians prove noisy, or the 2,000 floor proves
  too costly.
- **Kept (29 December 2026, R2 close):** effective stride is now exposed in `ambi.Plan` so `ambix analyse` prints the
  actual stride used (e.g. `stride 1; requested 5, capped for short file`, Fable H1), and stride-5 determinism across
  1/2/8 workers is covered by `TestStride5DeterministicAcrossWorkers`.

## R2.1 · Go 1.27.5, for an encoding/json vulnerability

- **Decided (11 December 2026):** `go.mod` now says `go 1.27.5`. govulncheck failed the gate on GO-2026-7038
  (excessive memory from unused JSON errors in `encoding/json`, fixed in 1.27.5). It is reached through
  `yamlconfig.DecodeStrict`. With `GOTOOLCHAIN=auto` the toolchain downloaded on its own. The lint tools still pass,
  and the golden points are still bit-exact on arm64 and amd64.
- **Revisit if:** the next patch release, or the lint tools breaking on a newer Go (go-quality's README, "Toolchain
  traps").
- **Kept (29 December 2026, R2 close):** govulncheck clean, lint clean.

## R2.2 · Workers, a supervisor, and reads of 50 frames

- **Decided (25 December 2026, R2.2):**
  - Both passes run on one worker per CPU by default. `Stream` takes the worker count as an argument; it is not in
    `Params`, because it does not change the result.
  - Pass 2's chunks are emitted by index. Pass 1's frames go into the median under a lock; a histogram's counts do
    not depend on the order frames arrive.
  - `fanOut` is the supervisor. The first error cancels the other jobs and is returned. A panic in a job comes back
    as an error that says it is a bug. It returns only once every worker has stopped.
  - Frames that are read in a row are read 50 at a time (about 5 s of audio in one call).
- **Why:** the deferred R0 finding (workers return errors and never panic), and SPEC.md's rule that output must not
  depend on scheduling. The 50-frame reads are for the share: one round trip per 5 s, not per 85 ms.
- **Measured:**
  - Output is byte-identical for 1, 2 and 8 workers. The test covers the histogram and exact medians, with chunks of
    1 and 7 frames.
  - Full recording, 165,566 points every time:

    | Workers | Local copy | Over the share | Peak heap |
    |---|---|---|---|
    | 1 | 11.1 s | 337.4 s | 37 MB |
    | 2 | 6.2 s (×1.80) | 271.0 s (×1.25) | 70 MB |
    | 4 | 3.7 s (×2.99) | 242.2 s (×1.39) | 139 MB |
    | 8 | 2.7 s (×4.07) | 232.7 s (×1.45) | 277 to 288 MB |

  - Copying the file from the share took 223 s that day, against 162 s on 11 December. With 8 workers the analysis
    over the share now takes about as long as copying the file. The share is the limit, not the analysis.
  - Peak heap is about 35 MB per worker and still does not grow with the file. It does grow with the number of
    workers: two chunk grids, a 3.8 MB block and GC slack each.
- **Revisit if:**
  - Memory matters on Matt's PC (R8.2): smaller chunks, or fewer workers by default.
  - The share needs to be faster than copying the file: the only gain left is reading it once, by caching it locally
    or by a different design for pass 1.
- **Kept (29 December 2026, R2 close):** determinism held across Fable's stress tests (1/3/8 workers on full recording,
  108 window/chunk/worker combinations); `points()` now stops calling `emit` promptly on cancellation (Fable A7).

## R2.3 · points.bin has a fixed level floor

- **Decided (27 December 2026, R2.3):** `level_min_db` is always -40 dB, so a level byte covers -40 to +87.5 dB.
  `meta.json` (R5) records it, and `ReadPoints` takes it as an argument.
- **Why:** SPEC.md does not say how to choose it. The quietest point is known only at the end, and chunks are written
  as they are made. Values outside the byte are written at the nearest end and counted (`Clipped`), never wrapped.
- **Measured:** levels on the full recording run from 1.2 to 41.7 dB in today's band and from -18.2 to 41.7 dB up to
  12 kHz. SNR reaches 46.8 dB; its byte holds 63.75. Nothing in the recording clips.
- **Revisit if:** a real recording reports clipped points.
- **Kept (29 December 2026, R2 close):** still deferred to R5 (`meta.json`) and non-drone recordings for revisiting `-40 dB`.
- **Kept / Done (29 December 2026, R5 close):** `meta.json` now records `level_min_db` (`-40.0`) alongside the file fingerprint and analysis params; `-40 dB` remains to be revisited on non-drone recordings.

## R2.3 · points.bin appears only when it is complete

- **Decided (27 December 2026, R2.3):** the writer works in a temporary file beside the target and renames it once the
  count is in the header. A failed run leaves the earlier file as it was. The reader refuses a file whose size does
  not match its count.
- **Not done:** no fsync. After a power cut the file could be damaged; it can be rebuilt from the recording.
- **Revisit at:** R5, where the UI shows points as chunks arrive: those come from `Stream`, not from this file.
- **Kept, strengthened (29 December 2026, R2 close):** `ReadFrames` now fails if the source shrinks after `Open`
  (Fable A1), so a truncated mid-run read aborts rather than renaming a partial `points.bin`; SIGTERM also aborts
  cleanly (Fable A4). Sweeping orphan `points.bin.tmp*` after a hard kill (`SIGKILL`/power cut) waits for R5.1's cache
  folder.
- **Kept, strengthened (29 December 2026, R5 close):** live chunks stream to the browser from `session.liveRaw` (not from `points.bin`), `cache.Resolve` sweeps orphan `.tmp*` files on open, and `runAnalysisWorker` removes `meta.json` right before `PointsWriter.Close` renames the new `points.bin` into place (closing Fable C1's crash window).

## R2.4 · Default band is 600 to 12000 Hz; low confidence is derived from `freq_hz`

- **Decided (27 December 2026, R2.4):**
  - `ambi.DefaultParams` and `internal/config/defaults.yaml` now analyse up to 12 kHz (`SPEC.md` 5.3).
  - Lower confidence above spatial aliasing (`SpatialAliasingHz = 6000`, `GOTCHAS.md` 21) is derived from `Point.Freq`
    via `Point.LowConfidence()` (`p.Freq > 6000`), not stored as a separate flag byte in `points.bin`.
  - `testdata/fixture_points_reference.csv` stays pinned to `examples/go`'s 600 to 5600 Hz band (1,790 points bit for
    bit), while `testdata/fixture_points.bin` is regenerated at the 12 kHz default (1,801 points, 11 above 6 kHz).
- **Why:** `points.bin` is fixed at 12 bytes by `SPEC.md` section 6 and already carries `freq_hz`. Deriving the flag
  keeps one source of truth and makes it impossible for the flag and frequency to disagree. At 48 kHz / N=4096 bin 512
  is 6000.0 Hz exact and bin 513 is 6011.7 Hz, so 1 Hz rounding in `points.bin` preserves `LowConfidence()` for every
  point.
- **Measured:** on the fixture, 1,801 points (11 above 6 kHz, 0.6%); 1 point below 5.6 kHz was displaced by the
  `TopPerFrame` cap at 13.843 s, and all 16 README half-second bearings still match. On the full recording, 176,791
  points (10,599 above 6 kHz, 6.0%).
- **Revisit if:** the H3-VR's real spatial-aliasing limit is measured and differs materially from 6 kHz, or another
  cause of low confidence (not a function of frequency) is added.
- **Changed slightly (29 December 2026, R2 close):** `Point.LowConfidence()` now rounds `Freq` to the nearest Hz
  (`math.Round(float64(p.Freq)) > SpatialAliasingHz`) to match `points.bin`'s `uint16` encoding at every sample rate
  and FFT size (Fable H4 caught 44.1 kHz / N=65536 bin 8917 = 6000.362 Hz).

## R2.4 · Sliding-window median uses a clamped window and the same power histogram

- **Decided (27 December 2026, R2.4):**
  - `ambi.Params.MedianWindowS` selects the mode: `0` is whole-file (pass 1), `> 0` is a sliding window of that width
    in seconds (refused if narrower than 3 frames). `internal/config` maps `analysis.median: "window"` +
    `median_window_s` to `MedianWindowS`, and `"file"` to `0`.
  - Each frame `f` takes the per-bin median over `[lo, hi)` of constant width `min(winFrames, nfr)` centred on `f` and
    clamped to `[0, nfr)`, so start and end frames keep a full background sample rather than shrinking to half-width.
    When `winFrames >= nfr`, analysis runs pass 1 at stride 1; otherwise each pass-2 chunk computes its window medians
    independently with a per-bin sliding cursor over the same 0.05 dB power histogram (no pass 1).
  - `analysis.median_window_s` stays `60` s, now measured on the recording (resolving the R1.2 "not measured" note).
- **Why:** one histogram model makes window mode byte-identical to file mode (stride 1) when the window covers the
  file, and independent chunks keep output byte-identical across chunk sizes and worker counts.
- **Measured:**
  - Fixture (25 s, circling 5 to 21 s, moving off 21 to 25 s):
    - File (25 s): 1,801 total (`0..5 s`: 167, `5..21 s`: 1,559, `21..25 s`: 75; >6 kHz: 11).
    - Window 10 s: 1,632 total (`0..5 s`: 125, `5..21 s`: 1,399, `21..25 s`: 108; >6 kHz: 28).
    - Window 5 s: 1,588 total (`0..5 s`: 181, `5..21 s`: 1,292, `21..25 s`: 115; >6 kHz: 18).
    - Short windows track the continuous circling (fewer points in 5 to 21 s and overall) and exclude it in the quiet
      tail (more points in 21 to 25 s).
  - Full recording (37.2 min, local copy, 8 workers):

    | Mode | Total | >6 kHz | Pack 2 circle (802..818 s) | 1.88 kHz tone (1826..1996 s) | Time | Peak heap |
    |---|---|---|---|---|---|---|
    | file | 176,791 | 10,599 (6.0%) | 1,087 | 1,129 | 2.2 s | 104 MB |
    | window 10 s | 158,696 | 8,500 (5.4%) | 980 | 115 | 2.5 s | 363 MB |
    | window 30 s | 164,263 | 8,405 (5.1%) | 1,110 | 112 | 3.3 s | 360 MB |
    | window 60 s | 166,277 | 8,263 (5.0%) | 1,141 | 120 | 4.1 s | 372 MB |
    | window 120 s | 167,662 | 8,521 (5.1%) | 1,130 | 128 | 5.4 s | 391 MB |

  - 60 s preserves and slightly lifts the 17 s circling (`1,087 -> 1,141`), suppresses the 170 s steady 1.88 kHz tone
    by 89% (`1,129 -> 120`), and runs locally in 4.1 s.
- **Revisit if:** window mode is used over a slow network share with a very wide window (each chunk reads its own halo),
  or if a user wants to follow a long steady tone in window mode (a wider window or `median: file` keeps it).
- **Changed (29 December 2026, R2 close):** Fable A3 measured the local cost cliff for wide windows (`600 s`: 60.5 s /
  560 MB RSS; `2000 s`: 212 s / 974 MB RSS) and A8 found chunk memory scaling with `frame_rate_hz` (`1000 fps`: 692 MB
  on 1 worker). Pass-2 chunks are now capped at 600 frames, sliding windows at 3,000 frames (5 min at 10 fps), and
  `config.Check` caps `analysis.median_window_s` at 300 s (directing longer backgrounds to `analysis.median=file`).
  Resolved mode/stride/window live in `ambi.Plan` (Fable H1/H2).

## R2.4 · File mode streams pass 2 through a 3-frame ring buffer

- **Decided (27 December 2026, R2.4):** pass 2's file mode keeps only 3 raw frames and 1 smoothed frame per worker
  instead of two full 600-frame grids; window mode keeps the raw chunk (to reuse power without re-FFTing) and 1
  smoothed frame.
- **Why:** doubling the band to 12 kHz (427 -> 973 bins) pushed 8-worker peak live heap on the full recording to
  477 MB, failing `TestPeakMemoryDoesNotGrowWithTheFile` against the 1-chunk fixture (81 MB). The 3-frame ring drops
  8-worker file-mode peak heap to 105.5 MB (75.7 MB on the fixture; pass) with no change to any number or runtime.
- **Revisit if:** window mode's ~370 MB heap across 8 workers matters on Matt's PC (R8.2).
- **Kept (29 December 2026, R2 close).**

## R5.4 · General explorer controls: live intensity and directness sliders, and revisiting Bark Huts defaults

- **Decided (Matt, 28 December 2026, before R2.5):** ambix is a general first-order ambisonic explorer, not a drone
  app; Bark Huts is only the ground-truth test recording. The R5.4 viewer adds live sliders for intensity
  (`level` / `snr`) and `direct` alongside pitch range, time and trail length — `points.bin` already carries all
  three bytes per point, so no format change is needed.
- **Revisit when a non-drone recording is tested (R5/R7/R8):** whether analysis defaults tuned on Bark Huts
  (`f_lo_hz: 600`, `snr_db: 10`, `min_direct: 0.7`, `PointLevelMinDB: -40`, tracker `700–2600 Hz` / `3.4`) should
  be looser out of the box so quieter or lower-pitched sources are not dropped before reaching `points.bin`.
- **Kept / Shipped (29 December 2026, R5 close):** live `Min level`, `Min SNR`, and `Min directness` sliders are
  shipped in the embedded viewer (`internal/web/`), filtering on the GPU/CPU with zero server requests; revisiting
  analysis defaults waits for non-drone recordings in R7/R8.

## R2.5 · `ambix analyse` requires `--out FILE` until R5.1's cache folder

- **Decided (28 December 2026, R2.5):** before the cache folder exists, `ambix analyse` requires `--out FILE`,
  refuses a path that points to the recording itself (including via symlink) or a directory, and writes through
  `ambi.PointsWriter` so a failed or interrupted run leaves any earlier file untouched.
- **Why:** SPEC.md section 4 forbids writing to the recording or guessing an output path outside the cache folder.
- **Revisit at:** R5.1, when `--out` becomes optional and omitting it writes `<recording>.ambix/points.bin` (or the
  fallback cache dir).
- **Kept, tightened (29 December 2026, R2 close):** `--out` now also refuses to overwrite any existing non-empty file
  that does not start with `AMBP` (Fable A5).
- **Changed / Done (29 December 2026, R5 close):** `--out` is now optional; omitting it resolves the cache folder
  (`<recording>.ambix/` or `--cache-fallback`), writes `points.bin` + `meta.json`, skips rebuilds when up to date, and
  rebuilds on `--force` or parameter change while preserving `markers.json`.

## R2.6 · Fable's R2 review: what was fixed, and what stays deferred

Claude Fable 5.2 ran the Hickey × Armstrong After pass on `r1..89cebe1` (gate, full recording, 108-case window/chunk/worker
stress matrix, cancellation/signal/truncation experiments). Zero must-fix; five should-fix and nine consider items:

- **Fixed with tests:**
  - **H1 + H2 + H3:** `ambi.Plan` and `ambi.MedianMode` (`MedianFile`/`MedianWindow`) returned by `ambi.PlanAnalysis`;
    no nil `medianer` passed to `run`; `ambix analyse` prints the effective mode and stride (e.g. short-file stride cap
    and window-covering-file fallback).
  - **H4:** `Point.LowConfidence()` rounds `Freq` to the nearest Hz, matching `points.bin` at every sample rate and FFT size.
  - **H6:** `Params.check` now validates `SNRdB`, `MinDirect`, and `TopPerFrame`.
  - **A1:** `Reader.ReadFrames` now fails with `"file shrank"` on `io.EOF` inside `[0, p.frames)` (reconciling R1.1's
    open-time clamp with mid-run fault containment).
  - **A2 + A4:** `main.go` listens for `os.Interrupt` + `syscall.SIGTERM` and restores default signal handling via
    `context.AfterFunc(ctx, stop)` so a second Ctrl-C kills even a blocked SMB read (verified on a FIFO).
  - **A3 + A8:** pass-2 chunks capped at 600 frames, sliding windows at 3,000 frames, and `analysis.median_window_s`
    at 300 s.
  - **A5:** `--out` refuses to overwrite any existing non-empty file that does not start with `AMBP`.
  - **A6:** `histBucket` clamps NaN/Inf explicitly before `int()` for arm64/amd64 determinism.
  - **A7:** `points()` checks `ctx.Err()` before calling `emit` and guards `errc != nil` on late emit errors.
- **Deferred to R5 (by design):** `meta.json` beside `points.bin` (H5), sweeping orphan `points.bin.tmp*` after a hard
  kill (A4), and file permissions in a shared cache folder (A5). Non-finite float sample diagnostics (A6) wait until
  real 32-bit float field recordings are seen.

## R3.1 · Tone tracker exclude ranges also zero excluded whitened bins

- **Decided (29 December 2026, R3.1):** in `ambi.Track`, `TrackParams.Exclude` skips candidate fundamentals inside an
  excluded range **and** zeroes the whitened spectrum `Wn[k]` for bins inside those ranges before scoring
  `Wn[k] + Wn[2k] + Wn[3k]`.
- **Why:** measured on `261206_001.WAV` over 1439–1513 s (steady 1.88 kHz tone, excluding `1850–1910 Hz`). Skipping
  only candidate `f0` dropped `[1850, 1910]` rows from 99 to 0, but subharmonic `[925, 955]` rows jumped from 4 to 10
  because `2 * 940 Hz = 1880 Hz` still collected the excluded tone's peak. Zeroing `Wn[k]` in excluded bands drops
  `[925, 955]` to 1 row while leaving runs without excludes identical to `examples/python/track_tone.py`.
- **Measured on fixture (`circles_pack2_797s_25s.wav`):** all 496 frames match `examples/python/track_tone.py` to
  the 6th decimal place (`max |dF0| = 0`, `max |dAz| = 5e-7°`, `max |dEl| = 5e-7°`, `max |dScore| = 5e-7`,
  `max |dDirect| = 5e-7`; 227 filtered rows at threshold 3.4, directness 0.35; bit-identical across 1, 2, 4, 8 workers).
- **Revisit if:** excluding a band ever needs to preserve a real source whose 2nd or 3rd harmonic crosses that band.
- **Kept (29 December 2026, R3 close):** Fable's review reproduced the 496-frame Python match and full-file exclude
  numbers; `TrackParams.check` now rejects `Threshold <= 0` (matching `config.Check`), `trackFrameRange` clamps float
  times before `int64` conversion (A1), and `ambix track` prints a `note` when a narrow `--exclude` falls between FFT
  bins (H5).

## R3.3 · Audio renderer uses grid-aligned linear-phase FIR and stateless soft limiting for sample-exact joins

- **Decided (29 December 2026, R3.3):**
  - High-pass (default 150 Hz) and optional band-pass use a Blackman-windowed sinc FIR (2,049 taps / 42.7 ms at 48 kHz,
    scaled with sample rate via `half = clamp(NearestPow2(1024*sr/48000), 256, 4096)`) implemented via overlap-save FFT
    with blocks anchored to absolute file sample multiples (`b * step`).
  - The limiter is a stateless $C^1$-continuous soft-knee `tanh` saturator (linear 1:1 up to `0.75 * ceil`, smoothly
    asymptoting strictly below `limit_dbfs`).
  - `EstimateAutoGain` samples up to 24 evenly spaced 1 s windows across the file, filters omni `W/2` with at least a
    150 Hz high-pass (keeping wind and handling noise out, `GOTCHAS.md` 22), and finds the `auto_gain_percentile`-th
    amplitude percentile via a fixed 22 KB 0.05 dB histogram (clamped to `[-12, +36] dB`). Callers that stream chunks
    (R4/R6's `/api/audio`) compute this gain once per file and pass it explicitly (`AutoGain: false, GainDB: gain`).
- **Why:** R3.3 requires adjacent renders (`0–2 s` + `2–4 s`) to join sample-exactly with `0–4 s`. A cold-started IIR
  filter, per-chunk auto-gain, or stateful compressor would all break sample equality across chunk boundaries. Grid-
  aligned overlap-save FIR + stateless soft limiter makes any split bit-for-bit identical.
- **Measured on fixture (`circles_pack2_797s_25s.wav`):**
  - Acceptance test 7 (`7.5–8.5 s`, `900–2200 Hz`, `(-60°, +3°)` vs `(120°, -3°)`): cardioid (`0.5`) = **12.49 dB**
    (ref 13.1 dB; requirement ≥ 8 dB); hypercardioid (`0.25`) = **5.02 dB** (ref 5.3 dB).
  - Adjacent renders join bit-for-bit identically across all 4 modes (`omni`, `stereo-wide`, `stereo-narrow`, `beam`),
    band-pass, non-block-aligned splits (`1.37 s`), and 44.1 kHz millisecond splits (`a=0.001, b=0.036, c=0.100`).
  - `EstimateAutoGain` (99.9th sample percentile to `-1 dBFS`): **+24.27 dB** on the fixture and **+22.92 dB** on the
    full recording (0.33% samples limited), resolving `defaults.yaml`'s "not measured" note.
- **Revisit if:** listening tests in R4/R6 find the 99.9th sample percentile too aggressive (e.g. too many peaks hitting
  the soft knee) or want a faster transition below 150 Hz.
- **Kept, strengthened (29 December 2026, R3 close):** Fable's review caught 44.1 kHz millisecond join drops (H1),
  whole-file memory footprint in `beam` (A2), fixed FIR tap count weakening at 96/192 kHz (H4), and NaN/`1e30` float
  handling (A6). `RenderParams` now takes `From`/`To` endpoints rounded independently, `RenderToWAV` streams in
  constant memory (~3 MB) with 8-block reads while `Render` remains for in-memory chunks, FIR taps scale with sample
  rate with `< 20 Hz` cutoffs and `< 50 Hz` bands refused, steering vectors are precomputed once per render, and
  non-finite source samples are counted in `RenderStats.NonFinite`.
- **Kept (29 December 2026, R4 close):** Fable's `OfflineAudioContext` probe confirmed bit-exact chunked vs whole-range
  audio output (max error `0`) when the `AudioContext` runs at the file's 48 kHz sample rate.

## R3.5 · Overwrite policy is fail-closed with `--force`, and Fable's R3 review findings

Claude Fable 5.2 ran the Hickey × Armstrong After pass on `r2..7028137` (gate, acceptance tests 1–7, Python reference
parity, full-recording tracker and renderer runs, Rosetta amd64 tests, and ~75 CLI/fault probes). Zero must-fix; four
should-fix (H1, H2/A3, A1, A2) and eight consider items (H3–H7, A4–A6). Every finding was resolved:

- **H1 🟠 (44.1 kHz join gap) + A1 🟠 (amd64 huge-time panic):** `RenderParams` now carries `From`/`To` endpoints
  rounded independently to sample indices, and both `renderSampleRange` and `trackFrameRange` clamp float seconds to
  file duration before `int64` conversion. Verified under Rosetta (`GOARCH=amd64`) with `From`/`To = 1e19, 1e300` and
  at 44.1 kHz with millisecond splits (`0.001 / 0.036 / 0.100`).
- **H2 🟠 + A3 🟠 (shared fail-closed overwrite rule):** replaced content-sniffing guards in `ambix beam` and
  `ambix track --csv` with one rule (`checkExportOutputPath`): always refuse the source recording (even via symlink,
  hard link, or `--force`) and directories; refuse any existing file unless `--force` is passed.
- **A2 🟠 + A4 🟡 + A5 🟡 (streaming `beam`, upfront writability, `0644` permissions):** added `ambi.RenderToWAV`
  which validates params and the 4 GB RIFF cap upfront, creates a `0644` temp file before rendering, streams PCM16 in
  constant memory (~3 MB vs 1.46–2.76 GB), and reads 8 FIR blocks (~1 s) per call. `ambix track --csv` likewise creates
  its `0644` temp file before running the tracker.
- **H3 🟡 (consistent exit codes):** invalid CLI flag/parameter values (`--from -1`, `--to -1`, `--pattern 2`,
  `--el 91`, `--az NaN`, `--from 30`, `--exclude bad`, unused beam flags in omni/stereo modes) now consistently exit
  `2` (`exitBadUsage`); file/IO/runtime errors and Ctrl-C exit `1`.
- **H4 🟡 (FIR cutoffs & sample-rate scaling):** FIR tap count scales with sample rate (42.7 ms at 48/96/192 kHz,
  verified > 40 dB rejection at 80 Hz on a 96 kHz 150 Hz HPF); non-zero cutoffs `< 20 Hz` and band-pass widths
  `< 50 Hz` are refused in both `ambi` and `config.Check`.
- **H5 🟡 (honest CLI output):** `ambix track` formats thresholds with `%g` (not `%.2g`), names `--exclude` on bad
  flag syntax, and emits a `note` if a narrow exclude falls between FFT bins; `ambix beam` refuses `--az`/`--el`/
  `--pattern` when `--mode` is `omni`/`stereo*`, separates azimuth/elevation errors, and prints `context.Cause(ctx)` on
  Ctrl-C (`interrupt signal received`).
- **H6 🟡 (deduplication & parity):** aliased `config.Range = ambi.FreqRange`, aligned `TrackParams.check` (`Threshold
  <= 0`), shared `checkGainParams`, enforced the 4 GB cap inside `RenderedAudio.WAV()`, precomputed beam steering
  vectors once per render, updated `defaults.yaml`'s stale "not measured" comments, and added a defaults parity test
  for tracker and renderer in `internal/config/config_test.go`.
- **H7 🟡 (`parseInterspersed`):** replaced the lookback check with a clean single-pass partitioner that handles
  `--csv --from -- -a -b` and covered `--` edge cases with unit tests.
- **A6 🟡 (non-finite / extreme float samples):** non-finite source samples are zeroed before FIR and reported in
  `RenderStats.NonFinite` (printed as a `problem` line by `ambix beam`) rather than lumped into `Limited`;
  `EstimateAutoGain` ignores extreme `> 10` float glitches before FIR.
- **Deferred / not verified at R3 close:** listening quality audition (R4/R6), Windows/Linux runtime testing (compiled
  and vetted only; timed on Windows in R8.2), and hard-kill orphan `.tmp*` sweep (R5.1 cache folder).

## R4.3 · Keep browser playback (`SPEC.md` §4), pinned to the file's sample rate

- **Decided (29 December 2026, R4 close):** **KEEP browser Web Audio playback** (`AudioBufferSourceNode` scheduled by
  absolute `AudioContext` time, serving chunked WAV from Go over loopback HTTP). Do NOT switch to native Go audio
  (`oto`). One mandatory condition discovered by Fable's R4.3 review: **always construct `new AudioContext({ sampleRate:
  info.sample_rate })`** and never rely on `decodeAudioData` to resample chunks across rates.
- **Why (measured in R4.1, R4.2, and Fable's independent R4.3 `OfflineAudioContext` probe):**
  - **Chunk boundary fidelity (Fable `OfflineAudioContext` chunked vs whole-range probe, 48 kHz fixture):**
    - `AudioContext({ sampleRate: 48000 })`: decoded chunk = 96,000 samples, max boundary error = **`0`**, max interior
      error = **`0`** (bit-exact join).
    - `AudioContext({ sampleRate: 44100 })`: decoded chunk = 88,199 samples (1 sample short of 88,200), max boundary
      error = **`0.0567 FS`** (resampler edge ringing + 1-sample hole every 2 s; signal RMS 0.172).
    - `AudioContext({ sampleRate: 96000 })`: decoded chunk = 192,000 samples (exact length), max boundary error =
      **`0.0551 FS`** (per-chunk resampler edge ringing even without a short buffer).
    - Correction to R4.1: our `AudioWorklet` probe required `>= 64` consecutive zeros and compared boundary deltas
      against the global interior max, so it could not see the 1-sample hole or 0.055–0.057 FS resampler edge ringing.
      Also, the "device default" run on this M1 Mac was 48 kHz and therefore repeated the 48000 run; a 44.1 kHz default
      device was not tested independently, and R6 avoids per-chunk resampling by pinning the context rate.
  - **Long-run clock stability (R4.1, 586.5 s = 296 consecutive 2 s omni chunks on full 1.28 GB SMB `261206_001.WAV`,
    `t = 600..1186.5 s`, auto-gain `+22.92 dB`, headless Chrome):**
    - `48000` Hz: 0 underruns; `ctx.currentTime` vs `performance.now()` skewed **`-177.97 ms`** (~`-300 ppm`, ~1.1 s/h).
      That skew is clock-rate difference, not an audio/position sync error because file position derives directly from
      `ctx.currentTime` — proving why R6 must never animate the playhead from wall or `rAF` time (`GOTCHAS.md` 27).
    - Note: the three parallel browser runs read the same region, so two rode the OS SMB page cache. Independent SMB
      `pread` timings by Fable showed cold 1 MB reads (~2 s audio) take **145–192 ms** vs **0.2–0.4 ms** warm — safe
      for sequential playback behind a 4 s lookahead queue, and warm by construction for steers, but cold seeks need a
      buffering state rather than a 150 ms deadline.
  - **Steering headroom (R4.2, 20 random opposite-bearing beam clicks, `pattern=0.5`, 150 ms cut-ahead, 0.5 s first
    steered chunk):**
    - Fetch + render + decode ready time: local SSD median **8.0 ms** / worst **13.6 ms**; full SMB recording (`800..822
      s`, warm in lookahead page cache) median **7.9 ms** / worst **10.2 ms** — over **135 ms headroom** against the
      150 ms budget (20/20 on time). Note: the reported `150.0 ms` click-to-sound figure was the scheduled `CUT_AHEAD_S`
      constant and excluded hardware output latency and the 25 ms fade; the meaningful measurement is the 13.6 ms ready
      ceiling.
- **Listening waiver (recorded per R4.3):** R4.2's "listened, and said so" and R4.1's "audible gaps" criteria cannot be
  satisfied by an AI agent without ears. Bit-exact sample continuity at 48 kHz is verified mathematically via Fable's
  `OfflineAudioContext` test (max error `0`), and `go run ./spike/playback` stays in the repo for Matt to audition;
  human listening in a headed browser with real audio output is carried into R6 (Milestone M2).
- **Mandatory R6 production-player requirements (from Fable's R4.3 Hickey × Armstrong review):**
  1. Pin `new AudioContext({ sampleRate: info.sample_rate })`, assert `buffer.length === expectedFrames` per chunk, and
     warn/refuse if the browser refuses the requested rate.
  2. Use **integer frame indices** (`start_frame`, `frames`) end to end across the HTTP API and scheduler, snapping the
     anchor to the sample grid (`frame / sr`) so Chrome never interpolates off-grid starts.
  3. Drive the slider and 3D cursor strictly from `ctx.currentTime` (or `getOutputTimestamp()` minus `outputLatency`).
  4. Separate **steer** (warm cut-ahead + crossfade; 50–80 ms worth trying given 13.6 ms ceiling) from **seek** (may hit
     cold SMB reads of 150–190 ms; explicit `buffering` state).
  5. Keep old sources playing through `fadeEnd` (do not truncate mid-fade) and clear `pendingSteer` only once a steered
     chunk actually starts.
  6. Start any late chunk at `now` with `bufOffset`, never shifted forward to overlap the next chunk.
  7. Explicit client state machine (`idle`, `buffering`, `playing`, `stalled`, `ended`, `failed`), single-start guard,
     and error backoff; return HTTP `5xx` for server/I/O errors (not `400`).
  8. Server hardening (applies from R5.2 onward): `Host` header allowlist against DNS rebinding, enforced loopback bind,
     bounded concurrent renders with latest-wins, per-request deadline, bounds validation rejecting extreme `gain`/`az`,
     and file identity + explicit `gain` in chunk URLs.
  9. Automated `OfflineAudioContext` chunked-vs-whole-range test + fault-injection `delay` test in R6.
  10. Re-measure in R6 under real conditions: headed browser with three.js active, backgrounded tab, Matt's Windows PC,
      and Bluetooth output.
- **Revisit if:** a target browser (Chrome/Edge on Windows or Safari/Firefox on macOS) refuses `AudioContext({
  sampleRate: 48000 })` or exhibits hardware-callback underruns under WebGL load in R6.

## R5.1 · Cache folder naming, fallback mode, and single-process assumption (S8, C2)

- **Decided (29 December 2026, R5.1 / R5.5):**
  - Default cache folder lives beside the recording at `<stem>.ambix/` (`points.bin`, `meta.json`, `markers.json`),
    falling back to `<cache.fallback_dir>/<stem>-<sha256(absPath)[:12]>.ambix/` when the recording's directory is not
    writable or `--cache-fallback` is passed.
  - `markers.json` lives in the active cache folder (beside the recording vs fallback dir), so `ambix rec.wav` and
    `ambix --cache-fallback rec.wav` do not share a `markers.json`, and fallback folders are keyed by absolute path
    (not content fingerprint).
  - `cache.Resolve` sweeps orphan `*.tmp*` files on open, assuming a single `ambix` process operates on a given cache
    folder at a time (C2).
- **Why:** beside-the-recording `.ambix/` keeps markers and cache portable with the WAV (`SPEC.md` §6), while
  path-hashed fallback keeps read-only volumes untouched without scanning gigabytes of WAV bytes on open.
- **Revisit if (S8, C2):** Matt opens the same recording from both macOS (`/Volumes/...`) and Windows (`P:\...`) in
  fallback mode and wants markers to follow the recording across paths (key fallback by header+size fingerprint, or
  keep markers in a dedicated path), or if concurrent `ambix` processes against one cache folder become a workflow (add
  a lockfile or sweep only temp files older than an age threshold).

## R5.2–R5.5 · Server security, analysis API contracts, and Fable's R5.5 review findings

Claude Fable 5.2 ran the Hickey × Armstrong After pass on `r4..b08611f` (gate, `/tmp` binary probes, real 1.28 GB SMB
recording mid-run, stalled-client and SSE SIGINT tests, and a `-race` test). Three must-fix (M1–M3), nine should-fix
(S1–S9), and seven consider items (C1–C7).

- **Fixed with regression tests (R5.5):**
  - **M1 + S7 (unbounded Ctrl-C with stalled client; 3.2 s shutdown with open SSE tab):** `Server.StopStreams()` closes
    active SSE streams before `httpSrv.Shutdown` (2 s timeout), `runHTTPServer` calls `httpSrv.Close()` if `Shutdown`
    times out, and `/api/points` sets a 30 s per-response write deadline (`TestServeFastShutdownWithSSEAndNoVendorListing`
    shuts down in ~0.3 s with both an open SSE tab and a stalled TCP reader).
  - **M2 (corrupt `markers.json` overwritten on PUT):** `SaveMarkers` backs up any unreadable `markers.json` to
    `markers.json.corrupt-<timestamp>` before writing, and `writeFileAtomic` calls `tmp.Sync()` (C7).
  - **M3 (data race on `session.markersErr` & concurrent PUT skew):** `fileResponse` reads `s.markersErr` inside
    `s.mu.RLock()`, and `session.markersMu` serialises disk write + in-memory assignment in `handleMarkersPut`.
  - **S1 (unchanged `POST /api/analysis` cancels running job):** `startAnalysis` no-ops when `!force` and the running
    analysis already matches the requested params and plan.
  - **S2 (pass 1 invisible at 0% / chunk 0/38):** added `phase` (`idle|pass1|pass2|ready|failed|canceled`) to
    `AnalysisStatus`; viewer displays `"Pass 1: scanning background noise floor…"` during pass 1.
  - **S3 + S4 (`markers.json` schema policy & PUT validation):** added `cache.ErrNewerMarkersVersion` and
    `cache.ValidateMarkers`; opening with an explicit layout never rewrites a newer-version `markers.json`, `PUT
    /api/markers` returns `409 Conflict` for newer versions, rejects `null`/`{}` and invalid domain values (`version`,
    `clock_start`, `heading_deg`, `layout_id`, `time_s`, empty/duplicate IDs), and never emits `"markers": null`.
  - **S5 (Origin port pinning):** `isSameOriginLoopback` requires the `Origin` host and port to match the request
    `Host` (rejecting cross-port local pages).
  - **S6 (multi-tab session/run coherence):** added `run_id` to `AnalysisStatus` and `X-Run-ID` on `/api/points`; the
    viewer re-bootstraps on `session_id` change and clears stale points on `run_id` change.
  - **C1 (commit order):** `runAnalysisWorker` removes `meta.json` right before `PointsWriter.Close` renames the new
    `points.bin` into place, eliminating the old-meta-with-new-points crash window.
  - **C7 (cleanup):** clean error when `--cache-fallback` is used with empty `cache.fallback_dir`, `X-Content-Type-Options:
    nosniff`, 404 on `/vendor/` directory listing, and `!= null` in `app.js` so `0` SNR displays as `0`.
- **Recorded as conscious R5 decisions (deferred / kept for now):**
  - **S8 (markers location & path keying)** and **C2 (single-process cache folder):** recorded under R5.1 above.
  - **S9 (R5.1–R5.3 design choices):** same-port loopback Origin policy (S5); drop-oldest 16-event SSE channel (each
    event carries full status so a slow reader self-heals on the next event or terminal status); in-memory `liveRaw`
    backing mid-run `/api/points`; `POST /api/analysis` overrides apply relative to startup Ashlar config and are not
    persisted across restarts (revisit in R7 if saved per-recording analysis presets are wanted).
  - **C3 (`[from, to]` inclusive range):** kept for R5 compatibility; revisit half-open `[from, to)` if R7 slicing needs
    strict partition composition.
  - **C4 (whole-cloud refetch per chunk):** the viewer refetches `/api/points` on chunk updates (<2 MB at 176k points,
    acceptable for R5); incremental chunk appends or slice-header sharing without copy can be optimised if larger files
    make it noticeable.
  - **C5 (`AnalysisStatus.Params` / `meta.json` Go field names):** kept stable so existing caches are not invalidated;
    R7's settings drawer can map cleanly without breaking `meta.json` equality.
  - **C6 (`refs`/`closed` + `wg` in `session`):** kept as-is; small internal cleanup if `session` is refactored in R6/R7.

## R6.1–R6.6 · Production chunked player, `CUT_AHEAD_S`, sync measurement scope, and Fable's R6.6 review

Circled back on **R3.3** (grid-aligned FIR + auto-gain) and **R4.3** (browser playback kept, pinned to file sample rate;
requirements 1–9 satisfied in production code + automated tests; requirement 10's headed/Windows/Bluetooth/human-ear
auditioning remains explicitly open for Matt and R8.2).

- **Decided (29 December 2026, R6.5–R6.6):**
  - **`CUT_AHEAD_S = 115 ms` (Fable H6):** instead of lowering cut-ahead to R4.3's exploratory 50–80 ms suggestion,
    `AmbixPlayer` uses `115 ms` (`115 ms` cut-ahead + `25 ms` crossfade = `140 ms` scheduled transition, under the
    `150 ms` feel budget). **Why:** during the 10-minute Bark Huts run with live 60 fps WebGL (`176,791` points) and
    concurrent SMB I/O, 32 beam steers had median ready time **14.3 ms**, p95 **66.7 ms**, and max **77.2 ms** — much
    higher tail latency than R4.2's isolated spike (13.6 ms max without WebGL). A 50–80 ms cut-ahead would have turned
    the 66.7–77.2 ms tail into late chunks or clicks; 115 ms gave 32/32 on-time steers with ~38 ms headroom.
  - **What the R6.5 10-minute `16.0 ms` sync figure proves vs does not prove (Fable H7):** the 10-minute run
    (`t = 600..1202 s`, `602.21 s` wall / `602.229 s` audio, `36,135` rAF frames, `401` chunks, `176,791` points @
    `60.0 fps`, `0` underruns) ran headless Chrome with `--disable-audio-output` (silent 48 kHz software audio clock,
    `outputLatency = 0`). It proves zero long-term clock drift, sample-exact 48 kHz chunk scheduling (`0` underruns, `0`
    late chunks, `0` length mismatches), and single-frame rAF quantization (`max |uNow - ctx.currentTime| = 16.000 ms`,
    p95 `16.0 ms`, `maxInterFrameHoldLag = 21.333 ms`, app post-sync diff `5.333 ms`). An earlier 8-minute live CoreAudio
    speaker run also held `maxSync = 32.0 ms` with `0` underruns. Neither headless run verifies browser-reported
    `outputLatency` accuracy against physical speaker acoustics, human ear auditioning, Bluetooth/44.1 kHz hardware, or
    Windows runtime (carried to Matt's headed listening check and R8.2).
  - **Render concurrency policy:** server uses a bounded 4-slot FIFO semaphore (`renderSem`) paired with client-side
    `AbortController` cancellation on seek/teardown and single-flight latest-wins steering (`A1`), plus session-owned
    single-flight `EstimateAutoGain` running *before* acquiring `renderSem` (`A2`).
- **Fable R6.6 Hickey × Armstrong After pass (`r5..bdd6632`) — dispositions:**
  - **Fixed with automated tests (`go test -race`, `scripts/test_player_logic.mjs`, `scripts/verify_r6_browser.mjs`):**
    - **M1 (`#t` slider stuck after click-seek):** `syncPlayhead` now guards on `!sliderDragging` instead of
      `document.activeElement !== $("t")`, and `#t` blurs on `change`.
    - **M2 (keyboard shortcuts broken when `#t` focused):** `keydown` explicitly handles `Space` (play/pause) and
      `ArrowLeft`/`ArrowRight` (±5 s with `preventDefault()`) even when `$("t")` has focus.
    - **M3 (missing R4.3 item 9 test scripts):** committed `scripts/test_player_logic.mjs` (pure Node virtual-clock
      suite covering H1/H2/H5/A1/A3/A4/409/400) and `scripts/verify_r6_browser.mjs` (self-contained headless Chrome
      `OfflineAudioContext` bit-exact join + M1/M2/H3/steer/teardown verification with strict child-process cleanup).
    - **H1 (picture/sound diverge in `stalled`/`failed`):** `currentTimeS()` and `frame()` continue advancing from
      `AudioContext.currentTime` clamped to `_queuedEndFrame()` while lookahead audio drains in `stalled`, and freeze
      `holdFrame` at actual audio stop on drain or terminal failure.
    - **H2 (2-decimal auto-gain rounding drift between chunk 0 and chunk 1):** `AmbixPlayer` now always sends
      `gain=auto` when auto-gain is enabled so the server applies its exact cached `float64` across every chunk
      (verified bit-exact in `TestAudioEndpointModesAndExactJoin` and `OfflineAudioContext`).
    - **H3 (invalid match-pitch + high-pass / narrow band / Nyquist -> HTTP 400):** `effectiveAudioFilters()` folds
      high-pass into `bp_lo` (`hp=0, bp_lo=max(20, lo, hp), bp_hi=min(nyq-10, hi)`), bypasses band-pass cleanly with an
      explicit non-error info banner when `< 50 Hz`, and clamps `#flo`/`#fhi`/`#audHp` maxima to Nyquist on file load.
    - **H4 (`session_id` collision across server restarts):** `Server` generates a random 8-hex per-process nonce so
      `session_id` is `s<seq>-<nonce>` (tested across distinct `Server` instances).
    - **H5 (unreported `lengthMismatches` / delayed `rateMismatchWarning`):** both warnings notify UI immediately via
      `_notifyState()`.
    - **A1 (steer starvation under 60 Hz slider drag):** single-flight latest-wins steer queue (`steerInFlight` /
      `steerQueued`) lets the active steer finish and fires one follow-up with the latest params instead of aborting
      every 16 ms.
    - **A2 (`ensureAutoGain` tied to caller context & holding `renderSem`):** moved to a session-owned single-flight
      goroutine tied to `session.audioCtx` (60 s timeout, ref-counted) called before acquiring `renderSem`.
    - **A3 (suspended `AudioContext` claimed `playing`):** `ctx.onstatechange` transitions to `stalled` (`"Audio paused
      by browser — click Play to resume"`) and auto-resumes when the context returns to `"running"`.
    - **A4 (slow server drains queue into silent `"playing"`):** `_pumpRefill` detects drain (`activeSources === 0` with
      frames remaining), transitions to `stalled` (`"Buffering audio (slow disk/network)…"`), and re-anchors cleanly
      when the delayed chunk arrives instead of dropping it as late.
    - **A5 (shutdown/timeout mapped to HTTP 500):** `classifyAudioError` returns `503 Service Unavailable` on session
      stop/close and `504 Gateway Timeout` on render/auto-gain timeout.
    - **Consider cleanups:** `Cross-Origin-Resource-Policy: same-origin` header, monotonic `inFlightFetchID` in
      `player.js`, rejected unknown query params + `%g` formatting in `audio.go`, removed duplicate branch in `seekTo`.
  - **Deferred / Not Verified at R6 close:** human ear auditioning in a headed browser, hardware `outputLatency`
    measurement against acoustic output, Bluetooth / 44.1 kHz hardware devices, Firefox/Safari, and Windows runtime
    testing (R8.2).

## R7.1–R7.9 · Find and Mark architecture, bearing/clock conventions, and Fable's R7.9 review

- **Decided (29–30 December 2026, R7.1–R7.9):**
  - **Spectrogram tile geometry & cache invalidation (`internal/ambi/spec.go`, `internal/server/spec.go`):** W-channel
    0–12 kHz log-magnitude PNG tiles (512×256 px, zoom 0 = 60 s, zoom 1 = 15 s, zoom 2 = 4 s) rendered on demand by Go
    and cached in `<cache>/spec/` alongside `range.json`. `range.json` carries a fingerprint of spec version, layout
    ID/format/tracks, tile geometry, and recording fingerprint; any mismatch clears stale `z*.png` tiles before
    recomputing the dB range (Fable S9). `specRenderTimeout` is 60 s (> 45 s `specRangeTimeout`, Fable S7).
  - **Honest mic-relative vs compass bearings and front/back swap (`internal/web/r7_logic.js`, `internal/server/export.go`):**
    Stored bearings (markers, tracker rows, presence rows) are always mic-relative (`az_mic_deg`). Front/back swap is a
    pure 180° Z rotation (`applySwapAz`, wrapped into `(-180, 180]` identically in Go and JS, Fable C3) that preserves
    anticlockwise handedness (`+90°` left -> `-90°` right). Compass heading converts mic-relative CCW azimuth to CW
    compass degrees (`(heading - effAz) mod 360`) only when a heading is set. Markdown and CSV exports print both
    `Mic Az (°)` / `az_mic_deg` and `Eff Az (°)` / `az_eff_deg` explicitly (Fable S4).
  - **Clock sync and untrusted recorder header (`GOTCHAS.md` 7):** `clock_start` is never silently seeded from the
    recording's `bext` `time` header; instead the UI shows the header time as an explicit "untrusted — click Use header
    or sync from two markers" hint, and two-marker sync requires checking an explicit confirmation box (which resets on
    any edit, apply, or file switch, Fable S6). `fmtClock` uses `R7.formatHMS` with day-rollover support (`+1d` after
    24:00:00, Fable S3).
  - **Safe exports (`internal/server/export.go`):** `POST /api/export` supports `markers_json`, `markers_md`,
    `track_csv`, and `beam_wav`. It always refuses the source recording (including symlinks/hard links) and the active
    `.ambix` cache folder (`403`, even with `force: true`, Fable C5). When `force` is false, both text/JSON exports and
    streaming `beam_wav` exports (`ambi.RenderToWAVTemp`) place the completed temp file via atomic `os.Link` (falling
    back to `Lstat` + `Rename` only when hard links are unsupported, Fable S2).
  - **Narrow-band tone presence (`internal/ambi/presence.go`, `internal/server/track.go`):** 1-second Hann-windowed W
    FFT (~1 Hz bin spacing) compares target-band peak power against sideband median power; rows with `on: false` omit
    `az_deg`/`el_deg`/`direct` (pointer fields with `omitempty`, Fable S11), and explicit `0` values for `guard_hz` and
    `merge_gap_s` are preserved via pointer request fields.
- **Fable R7.9 Hickey × Armstrong After pass (`r6..e5466ce`) — dispositions:**
  - **Fixed with automated tests (`go test -race`, `scripts/test_r7_logic.mjs`, `scripts/verify_r7_browser.mjs`):**
    - **M1 (cross-recording marker clobber):** `PUT /api/markers` now requires `session_id` (`400` if missing, `409` on
      mismatch) and preserves existing `settings`/`markers` on partial PUTs; `app.js` sends `session_id` on every save.
    - **S1 (`KeyM` repeat & note-input focus loss):** `KeyM` ignores `e.repeat`; `saveMarkers` no longer rebuilds
      `#mkList` (preserving focus/caret while typing notes), and marker action buttons resolve by ID.
    - **S2 (`beam_wav` no-clobber TOCTOU):** added `ambi.RenderToWAVTemp` + shared `placeExportTempFile` using atomic
      `os.Link` when `!force`.
    - **S3 (`fmtClock` past 24:00:00):** `fmtClock` now delegates to `R7.formatHMS` (verified across midnight).
    - **S4 (ambiguous `Az` column under swap):** `markers_md` now writes `Mic Az (°)` + `Eff Az (°)` and `track_csv`
      writes `az_mic_deg,az_eff_deg`.
    - **S5 (`track_csv` re-ran tracker / `beam_wav` filter mismatch):** `exportRequest.TrackRows` exports exact
      on-screen rows without re-running `ambi.Track`, and `beam_wav` uses `effectiveAudioFilters()`.
    - **S6 (sticky two-marker sync confirmation):** `#syncConfirmChk` resets on any input edit, after apply, and on
      file switch (verified in browser test).
    - **S7 (`specRenderTimeout` < `specRangeTimeout` + stuck error tiles):** raised `specRenderTimeout` to 60 s;
      `app.js` renders visible `"tile err"` indicators, auto-retries up to 3× without unknown query params, and retries
      errored tiles on zoom/pan/Center.
    - **S8 (fixed 64-tile cache thrash on ultrawide monitors):** `specTileCache` cap is now
      `Math.max(64, visibleTiles + 32)`.
    - **S9 (stale spectrogram cache on layout/geometry change):** `range.json` stores `specCacheFingerprint()` and
      purges stale `z*.png` tiles on mismatch.
    - **S10 (track/presence validation & 5xx classification):** `TrackParams.Validate` and `PresenceParams.Validate` run
      before acquiring `scanSem`; runtime errors return `500`/`503`/`504` via `classifyAudioError`.
    - **S11 (presence `0` params & fabricated `(0,0,0)` bearings on `on: false`):** pointer fields in `presenceRequest`
      preserve `0`, and pointer fields in `PresenceRow` omit bearings when `on: false` while still serializing `0°` when
      `on: true`.
    - **Actionable consider items fixed:** C3 (identical `(-180, 180]` swap wrapping in Go & JS), C5 (cache-dir export
      refusal + `#expForce` uncheck after export/open), C6 (`SweepTempFiles()` sweeps orphan `.spec-*.tmp`), C8
      (`RenderParams.Validate` checks past-EOF -> `400`, `specDragBox` captures pointer + handles `pointercancel`,
      `#prPlot` scales bars to canvas width, `merge_gap_s` allows `0`).
  - **Consciously kept / deferred (C1, C2, C4, C7):**
    - **C1 (in-memory `specRange` single-flight per session):** kept as one `specRangeMu` + disk `range.json` per
      session; spectrogram range is tiny and deterministic, and concurrent tile requests coalesce cleanly.
    - **C2 (single-file `app.js` size):** kept as `app.js` + extracted pure modules `player.js` and `r7_logic.js` so
      zero-build `go:embed` remains simple; revisit splitting further only if a second UI screen is ever added.
    - **C4 (`presence` single-pass scan without persistent cache):** presence scans take < 1 s on local files and
      target user-chosen frequency bands; caching per-band results adds invalidation surface without practical gain.
    - **C7 (`ambix` binary remains single-process per cache dir):** unchanged from R5.1 C2.
  - **Not verified at R7 close:** R7.8 human-timed 10-minute discovery test (automated Bark Huts verification covers
    every R7 feature and ground-truth number, while the real human-timed walkthrough on `261206_001.WAV` remains open
    for Matt).

## R8 · B-format input, Windows readiness, user README, and R8 close (`r8`, Milestone M4)

- **Decided (R8.1 — B-format internal convention & zero-value safety):** `bFormatMap` stores per-layout channel indices
  and gain scalars (`wGain = 2` for AmbiX SN3D, `2*sqrt(2)` for FuMa; `xyzGain = 2`) so AmbiX and FuMa map directly to
  `AToB`'s exact internal convention (`W = 2p`, `[X, Y, Z] = 2p*u`, `wSpec = W/2 = p`) while keeping A-format
  arithmetic 100% bit-exact (golden SHA-256 unchanged on both arm64 and amd64). Zero-value `bFormatMap` (`bKindInvalid`)
  panics loudly rather than silently emitting zeros.
- **Decided (R8.1 — explicit `--layout` conflicts warn loudly):** when `--layout` contradicts a usable layout the file
  itself declares, CLI subcommands print a stderr warning and the server attaches a `layout:` problem visible in
  `/api/file` and the UI rather than silently returning plausible wrong bearings.
- **Decided (R8.2 — Windows safety without cgo):** all atomic writes close their temp file before `os.Rename`; pasted
  Windows Explorer `"Copy as path"` quotes are stripped in both UI (`R7.cleanPastedPath`) and server (`cleanPathInput`);
  `pathInsideDir` walks target ancestors with `os.SameFile` so UNC-vs-mapped-drive, symlinks, and case-insensitive FS
  variants cannot bypass the `.ambix` cache-dir export guard; symlink-only test assertions skip cleanly on Windows when
  Developer Mode / elevation is absent.
- **Decided (R8.3 — docs tidy & CLI name):** moved `SPEC.md`, `NOTES.md`, `GOTCHAS.md`, and `ADVICE.md` into `docs/`
  and replaced `README.md` with a user-facing guide. The CLI/binary name stays `ambix` for now; `docs/SPEC.md` §12.3
  remains open for Matt to pick a final name that does not collide with `--layout ambix`.
- **Fable R8.4 Hickey × Armstrong After pass (`r7..32ac9c6`) — dispositions:**
  - **Fixed with automated tests (`go test -race`, `scripts/test_r7_logic.mjs`, `scripts/verify_r7_browser.mjs`):**
    - **M1 (README wrong step shortcut):** replaced nonexistent `[` / `]` with `Left` / `Right` arrow keys (±5 s).
    - **S1 (silent conflicting `--layout`):** added `Info.LayoutConflict` warning on CLI stderr (`analyse`, `track`,
      `beam`, `serve`) and in `FileResponse.Problems`.
    - **S2 (honest B-format verification caveat):** restored explicit note in `knownLayouts` (`layout.go`) and
      `README.md` that real H3-VR B-format headers are not yet field-verified.
    - **S4 (symlink tests fail on stock Windows):** guarded the 3 `os.Symlink` checks (`r7_test.go`, `analyse_test.go`,
      `beam_test.go`) to skip only the symlink sub-check on Windows without symlink privileges.
    - **S5 (pasted Explorer quotes):** added `cleanPastedPath` (JS) and `cleanPathInput` (Go) for open and export paths.
    - **S6 (`pathInsideDir` identity guard):** added `pathHasSameFileAncestor` using `os.SameFile` on target and every
      ancestor.
    - **S7 & S8 (`bFormatMap` zero-value safety & unified gains):** made `bKindInvalid = 0` panic in `default:`,
      unified AmbiX/FuMa into data-driven `bKindBFormat` sharing gain constants with `FromAmbiX`/`FromFuMa`, and tested
      `bFormatMap` directly.
    - **S9 (README polish):** listed concrete macOS/Windows/Linux config paths and consistent `./ambix` commands.
    - **C7 & C8:** updated `AGENTS.md` example Go version to `1.27.5` and doc links; added `ambix` → `fuma` layout
      switch cache-invalidation test in `internal/server/r8_test.go`.
  - **Checked / consciously kept or deferred (S3, C1–C6, C9–C10):**
    - **S3 (clone URL):** verified `origin` is configured (`git@github.com:mattjoyce/ambisonic-explorer.git`).
    - **C1 & C2 (SMB mtime & Windows 15 s benchmark):** live Windows PC checks against `P:\` (`ambix.exe analyse --force`
      and cross-machine SMB cache hit) are explicitly recorded for Matt on card R8.2/R8.4.
    - **C3 (fallback cache keyed by path spelling):** extends existing R5.1 revisit note; keep simple unless mixed-case
      Windows paths hit fallback cache in practice.
    - **C4 (Windows rename retry):** no in-app handle is held across a rename; external file locks fail cleanly and
      clean up temp files.
    - **C5 (`sameTrackSet` / `ACN 0` space):** keep current track-name normalization until a real H3-VR B-format file
      shows its exact `bext`/`iXML` track spelling.
    - **C6 (UI `--layout` picker):** deferred past v1; CLI `--layout` persists to `markers.json` for subsequent opens.
    - **C10 (product name):** kept `ambix` pending Matt's §12.3 naming choice.
  - **Not verified at R8 close (physical/human checks open for Matt):** real H3-VR AmbiX/FuMa WAV + screen-side clap
    test (R8.1), live Windows PC run against `P:\` including < 15 s `analyse --force` benchmark and SMB cache hit check
    (R8.2), stranger README run + final name decision (R8.3), and R7.8 human-timed 10-minute test.

## Post-R8 UX · Spectrogram band drag, undo, span markers, loop & browser prefs (`bed66f9`)

- **Decided (span markers keep `MarkersVersion = 1`):** added optional `EndTimeS *float64` (`json:"end_time_s,omitempty"`)
  to `cache.Marker` with strict validation (`end_time_s` finite, `[0, 1e8]`, and strictly greater than `time_s`).
  Existing point-only `markers.json` files stay valid without a schema bump; `markers.md` exports span markers as
  `start–end` seconds and clock ranges (`formatMarkerTimeAndClock`).
- **Decided (browser `localStorage` for UI-only preferences):** nudge step (`nudgeS`, default `2 s`, range `0.1–60 s`),
  spectrogram double-click behaviour (`specDoubleClickClearsSpan`, default `false` — preserves active time span), and
  default spectrogram zoom (`defaultSpecMode`, default `"60s"`) live in browser `localStorage` under `ambix.prefs.v1`
  rather than `config.yaml` or `markers.json`. Keeps per-browser UI ergonomics out of both the CLI config surface and
  recording-specific data.
- **Decided (spectrogram click safety, line drag, undo & compact dock):**
  - Clicks move less than `SPEC_DRAG_PX = 8` px and only seek (never collapsing the frequency filter on a jittery click);
    dragging one of the cyan filter lines (`specBandHitTest`, 7 px tolerance) snaps to 50 Hz, swaps roles cleanly on
    crossover (`dragFilterBand`), and leaves playhead and active time span untouched.
  - Filter and span edits push onto a 50-step deduplicated history stack (`createHistoryStack`, `Ctrl+Z` / `⌘Z`).
  - Persistent active time spans (`Esc` / `Span … ✕` pill) feed both **Loop** (`L`, working in audio playback and silent
    scrub) and `M` span-marker creation; clicking a span marker restores its span and seeks to its start.
  - Replaced the inline dock legend line with a compact `?` shortcuts & activity-strip legend popover to keep the 3D
    canvas viewport uncluttered.


## Live playhead drag is a fixed delay behind NOW (2 January 2027)

**Decision.** Dragging the live playhead sets how many seconds behind NOW the 3D view looks. While capture runs,
the playhead stays at that screen position and the sound scrolls under it. With Freeze on, the history stops and
the playhead sits on one moment.

**Options.** (a) Fixed delay, as built. (b) Pin the playhead to a moment so it slides left with the waterfall and
falls off the end after 30 s. (c) Dragging freezes capture automatically.

**Why.** (a) needs no new state and never loses the playhead. (c) would silently drop incoming frames, which Freeze
already does on purpose.

**Change it if** Matt finds himself chasing a sound with the playhead; then dragging should freeze, or pin.

**The headphone monitor is not delayed**: it always plays NOW, whatever the playhead shows.

## R9 (live mode) decisions, from the Fable Hickey × Armstrong review (2 January 2027)

Live mode was built without cards or a review. These are the decisions the review of `r8..1078e84` forced into the
open. "Go n" and "Web n" are the reviewers' finding numbers; the full list is in `lab-notes.md`.

**When capture ends, keep serving and say why (Go 1).** If the mic is unplugged or ffmpeg dies, the session is
marked ended, the reason goes to the page, the event stream and stderr, and the server stays up. *Options:* exit
non-zero at once (crash-only, the simplest honest option the reviewer named); or supervise and restart ffmpeg when
the mic returns. *Why:* the page is where Matt is looking, and a recording's "Saved …" line is still wanted on
screen; restarting hides a fault that usually needs a hand on a cable. *Change it if* unattended long captures
matter: then restart-with-backoff, built on the explicit ended state.

**ffmpeg is a runtime requirement of live mode only (Go 12).** It replaces writing three platform audio-capture
backends (CoreAudio, WASAPI, ALSA), which the standard library cannot do and which would need cgo or a dependency.
File mode does not need it. `ambix live` without ffmpeg says so and how to install it (tested). *Change it if* a
pure-Go capture library becomes worth asking Matt to add.

**Live analysis defaults are outside Ashlar, for now (Go 12). Deferred.** SNR 4 dB, directness 0.40, band from
250 Hz, a 6 s background median and the 150 Hz high-pass are constants in `ambi.DefaultLiveParams`; `ambix config`
does not show them and `analysis.*` is ignored live. *Why deferred:* the right keys are not obvious (a `live.*`
section, or reuse `analysis.*`), and the values were tuned by ear indoors, once. The page now shows these floors on
its sliders so they are no longer hidden. *Decide with Matt* before live mode is used in the field.

**A live recording never overwrites (Go 4).** The `force` option is gone. A live recording cannot know that a path
is not a source recording, and "the source recording is never written to" outranks convenience.

**A recording is valid on disk about once a second (Go 3).** The header is rewritten each second of audio, so a
crash or closed terminal loses at most the last second. Costs one small write a second.

**The beam's azimuth is always mic-relative; swap only turns the stereo image (Web 3).** This matches file mode and
the stored-bearing rule above. The server used to add 180° when swapped, which aimed the null at the source.

**Capture never waits for analysis (Go 5).** A reader goroutine fills a two-second queue; when it is full, blocks
are dropped and counted (`dropped_blocks` in the status). *Known gap:* a dropped block is a silent gap in a
recording and is not drawn on the waterfall; the count is in the status but not yet on the page.

**The waterfall keeps true time (Web 6).** Frames not drawn (Freeze, a lost link, server-side drops of events)
leave a flat "no data" band rather than closing up. Freeze still discards what arrives while frozen; that is now
visible, not hidden. Buffering during Freeze is deferred.

**The page's sliders cannot go below what live analysis keeps (Web 9).** Their minimums are set from the status.
*Option not taken:* let the sliders drive the server thresholds; that changes what is analysed, not just what is
drawn, and belongs with the Ashlar question above.

**Deferred, with reasons.**
- *One canvas for two modes* (Web, taste): it caused the retina bug and the "spectrogram off" bug, both now fixed
  and tested. A separate live canvas is the clean fix; deferred because it moves a lot of working code.
- *`pushConfig` sends one request per slider tick, uncoalesced* (Web, taste): harmless on loopback.
- *Session lifecycle is still spread over `ctx`, `done`, `streamsDead` and `ended`* (Go, taste): `ended` made the
  missing state explicit; folding the four into one value is a refactor for when supervision is added.
- *`live.Source` is defined by its producer*, *duplicate subscribe code for events and audio*, *`--rate` and
  `--device` silently ignored with `--from-file`*, *the `--layout` help text is built by trimming another
  message* (Go, taste): small, recorded, not done.
- *`/api/live/audio` is readable by any local process* (Go): same trust boundary as every other endpoint; the
  server binds 127.0.0.1 only.
- *A live recording carries no layout, clock or heading metadata* (Go, Web 14): the help text now says to pass
  `--layout` when opening it. Writing `bext`/`iXML` is deferred.
- *The browser check needs Chrome on macOS* (Web 13): unchanged.
- *The drag targets have no visible handles* and *Freeze does not buffer* (known before the review): open.

**Circle back.** "Live playhead drag is a fixed delay behind NOW" (2 January): **kept**; the bearing line and the
arrow keys now follow it.
