# Decisions to circle back to

Decisions made on the way, each with its reason and what would make us change it. Every rung close reads this list
and checks each decision made or touched in that rung: does it still hold, given what the rung taught us? Mark the
outcome under the decision (kept, changed, or deferred to a later rung) with the date.

## R0.1 · The project lives in `~/Projects/ambisonic-explorer`, with the spec at its root

- **Decided:** the spec folder's contents are the repo root, as `README.md` intended. The `/Volumes/Projects` copy is
  left untouched as the hand-over record.
- **Why:** the spec says the folder becomes the root of the project. Other Go projects live in `~/Projects`.
- **Revisit at:** R8.3, when `README.md` becomes the user's README and the spec files move under `docs/`.

## R0.1 · Ashlar for configuration, an agreed dependency

- **Decided:** runtime configuration is composed with `github.com/mattjoyce/ashlar/yamlconfig`, from a tagged
  GitHub release (v0.4.0 today). It brings `go.yaml.in/yaml/v3`, `santhosh-tekuri/jsonschema/v6` and `golang.org/x/text`.
- **Why:** Matt asked for it (6 December 2026). It replaces hand-rolled flag and environment parsing and gives every
  effective value its provenance, which suits "a marker keeps the settings it was made with". SPEC.md section 4 asks
  for the standard library where it is enough; this is the agreed exception.
- **Revisit if:** Ashlar's pre-1.0 surface changes under us, or the dependencies fail govulncheck.

## R0.1 · The 14 MB fixture recording is committed

- **Decided:** `fixtures/circles_pack2_797s_25s.wav` is in git.
- **Why:** acceptance tests 2 to 7 need it, and a clone must be able to run the gate.
- **Revisit if:** more fixtures arrive and the repo grows past what a clone should carry (then Git LFS or a fetch step).

## R0.1 · Card slug `ambisonic-explorer`

- **Decided:** cards live in `~/kanban/ambisonic-explorer/cards`.
- **Why:** the repo has no remote yet, so the kanban skill's slug is the directory name.
- **Revisit if:** a GitHub remote is added: the skill would then derive `mattjoyce-ambisonic-explorer`. Keep the folder
  as it is and say so in `AGENTS.md`, or move the cards then.
