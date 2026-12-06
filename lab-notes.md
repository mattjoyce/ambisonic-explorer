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
