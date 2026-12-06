# Advice to the agent building this

## Start here

1. Run what exists before writing anything:
   ```
   cd examples/go
   go test ./...
   go run ./cmd/wavinfo ../../fixtures/circles_pack2_797s_25s.wav
   go run ./cmd/doa     ../../fixtures/circles_pack2_797s_25s.wav
   go run ./cmd/beam    ../../fixtures/circles_pack2_797s_25s.wav out.wav -60 3 0.5
   ```
   Then open `examples/web/index.html` in a browser. You now know what the product is.
2. Read `SPEC.md` sections 5 and 10, then `GOTCHAS.md` in full. It is short and every line cost something.
3. Build milestone M0 and stop. Show the test output.

## How to work

- **Lift the reference package, then reshape it.** `examples/go/ambi` is correct and tested but simple: it holds everything in memory and runs single-threaded. Keep its maths and its tests. Change its structure for streaming and parallel chunks. If your numbers on the fixture move by more than rounding, you have broken something; the acceptance tests in `SPEC.md` section 10 carry reference values.
- **Keep the sign-convention test forever.** Every refactor of the conversion or the intensity code risks flipping left and right, and the picture will still look plausible.
- **Test with numbers, not by looking.** The 3D view makes wrong data look fine. The CLI subcommands exist so the analysis can be checked as text.
- **Matt uses a Go quality gate** (his `go-quality` repo). If it is available to you, apply it from the first commit. Otherwise: `gofmt`, `go vet`, tests beside the code, errors that say what to do, no global state.
- **Ask before adding a dependency.** State what it replaces and why the standard library is not enough.
- **Keep a lab notebook** in the repo (`lab-notes.md`): dated entries, what was tried, what the numbers were, what was wrong. Matt works this way and reads it. Record corrections as corrections; do not rewrite history.

## How to report to Matt

- Say what you verified and how. "Tests pass" and "I looked at one render" are different claims; say which.
- Say what you did not check.
- Do not ask him things the project already holds. The gear, the paths and the findings are in this folder.
- He writes his own prose. Do not draft text for him to publish; give him facts, numbers and critique.

## Design judgment

- **Direction is the product. Do not let features blur that.** Every screen should make it easy to answer "where did that come from, and when".
- **Be honest in the UI.** No distance. Bearings relative to the mic until a heading is set. A beam "listens toward"; it does not isolate. Low-confidence points look different from confident ones.
- **Show the evidence beside any detection.** A track shows its pitch and its score. A marker keeps the bearing and the settings it was made with.
- **Two independent features before calling a sync.** That rule came from being wrong once today.
- **The viewer's look is a starting point that Matt has seen and liked.** Change it for a reason.

## Order of risk

Do the risky parts early, in this order:

1. Gapless chunked playback locked to the slider (M2). If this is not solid, the architecture choice in `SPEC.md` section 4 needs revisiting, and it is better to know in week one. A throwaway spike before M1 is reasonable: one endpoint that serves omni chunks, one page that plays them and prints drift.
2. Steering latency: how fast the sound follows a click.
3. Analysis memory and speed on the full file.

The 3D view and the timeline are low risk; they exist.

## Things that would be over-building

- A plugin system for microphones. Make the capsule layout a small table and stop.
- A project file format. The cache folder and `markers.json` are enough.
- User accounts, sharing, a database, a web framework, a build pipeline for the front end. The page is one HTML file with vendored three.js.
- Real-time anything.

## If you get stuck

- Bearings look mirrored: gotchas 10 and 13.
- The cloud is fuzz: gotchas 16 and 17.
- Nothing passes the threshold on a short file: gotcha 18.
- The detector finds "flights" that are not: gotcha 20, and `NOTES.md` under "What failed".
- Audio drifts from the picture: gotchas 27 and 28.
