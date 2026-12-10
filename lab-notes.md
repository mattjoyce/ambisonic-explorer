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
