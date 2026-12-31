# Ambisonic Explorer: working agreements

A local app for exploring a first-order ambisonic field recording: where each sound came from, when, and what it
sounds like listening toward it. Read `README.md`, then `docs/SPEC.md`, `docs/NOTES.md`, `docs/GOTCHAS.md` and `docs/ADVICE.md`. What
happened and why is in `lab-notes.md`; decisions to circle back to are in `docs/decisions.md`.

## Done means the gate passes

Go work is done when the go-quality gate exits 0:

```bash
~/go-quality/check.sh .
```

It runs gofmt/goimports, go vet, golangci-lint with go-quality's `.golangci.yml`, govulncheck, and
`go test -race -count=1 -shuffle=on`. A non-zero exit means not done.

Use `~/go-quality` (github.com/mattjoyce/go-quality, kept at `origin/master`). The copy at `~/Projects/go-quality` is
an older checkout.

## The ladder: rungs and cards

Work follows a ladder of rungs. Each rung ends at a stable stop: a point where the app works, the gate passes, and we
can stop and assess. The cards are in the shared kanban repo, `~/kanban/ambisonic-explorer/cards`, named
`R<rung>.<n>` (R1.1 is a card) and tagged `ladder-explorer` and `r<rung>`. Take cards in order; a card's
`blocked_by` lists what must be done first.

**Closing a rung** is its own card, the last in the rung, and needs all of:

1. The gate passes.
2. A **Hickey × Armstrong review** (the Luminaries skill, the "After" pass) of the rung's diff.
3. **Every finding resolved:** fixed, or recorded on the close card as a decision with its reason.
4. The rung's acceptance numbers re-run and written on the close card (SPEC.md section 10 where they apply).
5. Circle back on `docs/decisions.md`: check each decision made or touched in the rung, and mark it kept, changed or
   deferred.
6. A `lab-notes.md` entry: what was built, what was measured, what was decided.
7. Tag the commit `r<rung>` and **stop and show Matt**. The next rung starts when he says so.

A card's narrative records corrections as corrections. Do not rewrite history.

## Configuration: Ashlar

Runtime configuration is composed with Ashlar (github.com/mattjoyce/ashlar, `yamlconfig`), from the tagged release
on GitHub, not the local checkout. Layers, lowest first: built-in defaults, the user config file, `AMBIX_*`
environment variables, command-line flags. Every effective value keeps its provenance, and `ambix config` prints it.
The app owns the policy (structs, defaults, which keys exist, domain checks); Ashlar owns the mechanism.

Settings that belong to a recording (clock start, heading offset, front/back swap, markers) are user data in the
cache's `markers.json`, not configuration.

## Design principles

- **Direction is the product.** Every screen should make it easy to answer "where did that come from, and when".
- **Honest output.** No distance. Bearings are relative to the mic's front until a heading is set. A beam "listens
  toward"; it does not isolate. Low-confidence points look different.
- **Show the evidence beside any detection.** Pitch, bearing and score beside every track or marker.
- **Test with numbers, not by looking.** The CLI subcommands are how the analysis is checked. The 3D view makes
  wrong data look fine.
- **Keep the sign-convention tests forever** (`GOTCHAS.md` 10 and 13).
- **Results do not depend on scheduling.** Parallel chunks are collected by index; the output is byte-identical
  for any worker count.
- **The source recording is never written to.**

## Go standards (from go-quality)

Mechanical rules live in the gate. These stay as instructions, because no tool can check them:

- Don't log and return the same error.
- Mutexes or channels per datum, not both.
- Prefer real components over mocks; define interfaces where they are used.
- Tests call `t.Parallel()` unless they change process state (the default logger, the environment, the working
  directory); say why on one that doesn't.
- Build immutable fixtures once per process (`sync.OnceValues`) and share them, as long as nothing modifies them.
  Decoding the fixture WAV is not free; don't redo it in every test.
- Functions stay within funlen (60 lines, 50 statements).
- Errors say what went wrong and what to do.
- Ask Matt before adding a dependency. Say what it replaces and why the standard library is not enough. Ashlar is
  already agreed.
- Mind the toolchain traps in go-quality's README: a Go newer than the lint tools breaks them, and `go.mod` names a
  full release (`go 1.27.5`).

## Habits

- A decision made on the way (a default, a trade-off, a choice between options) goes in `docs/decisions.md`, with
  its reason and what would make us change it.
- Commit often, with messages that say what changed and why.
- Report to Matt with what was verified and how, and what was not checked. Give him facts, numbers and critique, not
  prose to publish.
- The full recording is at `/Volumes/Projects/fpv/flights/2026-12-06-bark-huts-reserve/evidence/audio/261206_001.WAV`
  on this Mac (`P:\fpv\...` on Matt's PC). Read it, never write it. `docs/NOTES.md` has its known events.
