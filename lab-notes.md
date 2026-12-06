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
