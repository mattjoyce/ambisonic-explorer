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

## R0.1 · Ashlar for configuration, an agreed dependency

- **Decided:** runtime configuration is composed with `github.com/mattjoyce/ashlar/yamlconfig`, from a tagged
  GitHub release (v0.4.0 today). It brings `go.yaml.in/yaml/v3`, `santhosh-tekuri/jsonschema/v6` and `golang.org/x/text`.
- **Why:** Matt asked for it (6 December 2026). It replaces hand-rolled flag and environment parsing and gives every
  effective value its provenance, which suits "a marker keeps the settings it was made with". SPEC.md section 4 asks
  for the standard library where it is enough; this is the agreed exception.
- **Revisit if:** Ashlar's pre-1.0 surface changes under us, or the dependencies fail govulncheck.
- **Deferred to R1 (6 December 2026, R0 close):** Ashlar is not imported until R1.2.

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

## R0.2 · FFT returns an error instead of panicking

- **Decided:** `FFT` returns an error for a length that is not a power of two.
- **Why:** go-quality forbids `panic` outside startup. The length comes from configuration (R1.2), which is outside
  input, so an error is right by Worldgen's rule as well.
- **Revisit if:** a planned FFT (twiddles computed once per size) arrives for speed in R2; its constructor takes the error then.
- **Kept (6 December 2026, R0 close).**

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
- **Deferred to R1.1:** `Reader` embeds `Info` as exported, mutable fields that `ReadFrames` trusts as its read plan
  (`r.Channels = 0` then a read panics). Make `Info` a returned value and keep the read plan private before R2.2
  shares a `*Reader` across workers.
- **Deferred to R1.1, a choice to make there:** fail the open on damaged metadata (the rule now) or return the audio
  with a list of problems as data. The two reviews pull opposite ways; decide it, don't split it.
- **Deferred to R2.1/R2.2:** `Analyse` takes no context and keeps nothing on a failed read. When chunks run in
  parallel, the collector is the supervisor: workers return errors and never panic, since Go has nothing above a
  goroutine to restart it.
- **Noted:** Matt's Opus agent rule is that Opus does not audit work Opus built, and R0 was built on Opus. Matt asked
  for it by name; it is the less independent of the two reviews.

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

## R1 · The R1 close review is by Astra

- **Decided (Matt, 8 December 2026):** "Fable or Astra". Astra (OpenAI-lineage, read-only audit mode) runs the
  Hickey × Armstrong After pass at R1.4, because R1 is built on Opus and a cross-vendor reader is the more independent
  one. Fable if Astra fails to run.
- **Revisit if:** Matt names a reviewer for a later rung.
