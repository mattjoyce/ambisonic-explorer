# Ambisonic Explorer: spec folder

This folder is a hand-over. It specifies a standalone app for exploring a field recording made with a first-order ambisonic microphone (first target: Zoom H3-VR): see where each sound came from in 3D, scrub through time, and listen in any direction.

It was written on 6 December 2026 at the end of a working session on one real recording (a small FPV quad flown round the microphone in a park). Everything under "what worked" was run on that recording. The folder is meant to be copied out and become the root of a new project.

## Read in this order

| File | What it is |
|---|---|
| `SPEC.md` | What to build: scope, architecture, API, data formats, acceptance tests, milestones. |
| `NOTES.md` | What was learned from the real recording, with the numbers. The reason the features are what they are. |
| `GOTCHAS.md` | Things that are easy to get wrong, each one either hit today or checked today. Also a list of things NOT verified. |
| `ADVICE.md` | How to go about the build, for the agent doing it. |
| `examples/` | Working code. Go reference package with tests, the two Python scripts used today, and the three.js viewer that the product's UI grows from. |
| `fixtures/` | A 25 s cut of the real recording with known events, and the untouched header of the full file. |

## State of the examples

- `examples/go`: standard library only. `go vet` clean, `go test ./...` passes (Go 1.24). The fixture test finds the overhead pass in the real audio.
- `examples/python/track_tone.py`: run on the fixture, output matches the session's findings.
- `examples/python/ambi_doa_12k_raw.py`: the script that produced the viewer's data. It reads a raw 12 kHz float file made with ffmpeg, not a WAV. Kept as the record of what was run.
- `examples/web`: the viewer as published. Open `index.html` in a browser with `points.js` beside it. It loads three.js from a CDN; the product must not (see `GOTCHAS.md`).

## Not in this folder

The full recording (1.28 GB) stays where it is: `P:\fpv\flights\2026-12-06-bark-huts-reserve\evidence\audio\261206_001.WAV`. `NOTES.md` has a table of known events in it, for testing against the whole file.

`_to_delete/` holds one superseded fixture file that could not be removed from here. Delete it.
