# Ambisonic Explorer: specification

Version 0.1, 6 December 2026. Owner: Matt. Status: ready to build, milestone M0 first.

## 1. What it is

A local app that opens a first-order ambisonic field recording and lets one person explore it:

1. **See** where each sound came from, as a 3D cloud of points around the microphone, with a time slider.
2. **Hear** the recording in sync with the picture, and point a virtual microphone in any direction by clicking the sphere.
3. **Find and mark** events (a take-off, a pass overhead, a source that switches on) and export them with times and bearings.

The test of the product: on the Bark Huts recording, a person who has never seen it should be able to find the two circling runs, the pass overhead, and the steady 1.88 kHz tone, and say which direction each came from, inside ten minutes. Today that took an afternoon of one-off scripts (`NOTES.md`).

## 2. Who it is for

One user on their own computer, working on their own recordings. Technical, not an audio engineer. Files are long (tens of minutes, over 1 GB). No accounts, no cloud, no sharing features.

## 3. Scope

### In, for version 1

- Open a 4-channel WAV: Zoom H3-VR **A-format** (capsule order FLU, FRD, BLD, BRU). Also B-format **AmbiX** and **FuMa** if the file declares it (the H3-VR can record those directly).
- Direction analysis of the whole file, cached beside the file.
- 3D point cloud with time slider, trail length, pitch filter, play and scrub.
- Audio playback locked to the slider: omni, stereo, or a steered beam.
- Click the sphere to steer the beam.
- Spectrogram strip and activity strip under the timeline.
- Tone tracker: follow one harmonic source, show its bearing track, export CSV.
- Markers: add, name, jump to, export as JSON and Markdown.
- Clock offset: the user states the real start time; the UI then shows clock time.
- Mic orientation: a heading offset in degrees and a front/back swap.

### Out, on purpose

- **Distance.** A single ambisonic mic gives direction only. No feature may display a range as if measured. A "louder = closer" display is allowed only as a labelled guess.
- Higher-order ambisonics. Other microphone makes (design so a capsule layout is data, but ship one).
- Live capture. Editing or exporting edited audio (rendering a beam to a WAV file is in; a DAW is out).
- Binaural rendering with head-related filters. Version 2.
- Automatic classification of what a sound is.

## 4. Architecture

**One Go binary. It runs a local HTTP server on 127.0.0.1 and opens the browser. The UI is a web page embedded in the binary. Go does all file reading and signal processing, and renders the audio. The browser draws and plays.**

```
 ambix.exe  recording.wav
   |
   |-- reader     WAV / BWF / iXML, random access, any size
   |-- analysis   A->B, STFT, intensity DOA, spectrogram, tone tracker
   |-- cache      <recording>.ambix/  (points, spectrogram tiles, meta)
   |-- audio      renders omni / stereo / beam for any time range
   `-- http       127.0.0.1:<port>   JSON + binary + WAV chunks
          |
        browser   three.js cloud, timeline, Web Audio playback
```

Why this shape:

- Matt asked for Go, and for sound. Go gives one binary, fast analysis, and no size limit on the file. A browser-only page cannot hold a 1.3 GB file comfortably and cannot be given a file path.
- The 3D view already exists in three.js and works (`examples/web`). Rewriting it in a native Go toolkit buys nothing.
- Audio is played by the browser, not by a Go audio library, so that one clock (the browser's audio clock) drives both sound and picture. Two processes each with their own clock drift apart.

Rejected: native audio output from Go (for example `oto`) with the browser only drawing. It is simpler to steer with no latency, but sync between sound and picture then crosses a process boundary. Reconsider only if chunked playback proves unworkable.

### Rules

- Bind to 127.0.0.1 only. Pick a free port. Print the URL. Open the browser unless `--no-browser`.
- Everything the page needs is embedded with `go:embed`: no CDN, no fonts from the network. It must work offline.
- Standard library where it is enough. A dependency needs a reason written in the commit. A faster FFT is a fair reason; a web framework is not.
- No cgo, so it cross-compiles for Windows from anywhere. Matt's machine is Windows; files live on a mapped drive (`P:\`).
- The source recording is never written to. All output goes to the cache folder or to a path the user chose.

## 5. Signal processing

All of this is implemented and tested in `examples/go/ambi`. Lift it; do not re-derive it.

### 5.1 Conventions (fixed; tests pin them)

- X = mic front, Y = left, Z = up. Azimuth = atan2(Y, X), positive to the left. Elevation positive up. Degrees in the API and UI.
- Direction vectors point **toward** the source.
- Time is seconds from the first sample of the file, as float64. Clock time is that plus a user-set start.

### 5.2 A to B

Plain sum-and-difference matrix (`convert.go`). X, Y, Z scaled by sqrt 3 internally so a single plane wave gives |XYZ| = |W|. Write files as AmbiX (ACN order W, Y, Z, X; SN3D).

B-format input skips this step: map the file's channels to W, X, Y, Z (AmbiX is W, Y, Z, X; FuMa is W, X, Y, Z with W 3 dB down) and scale so the same plane-wave property holds.

### 5.3 Direction of arrival (the point cloud)

Per `doa.go`:

- STFT, Hann window, N = 4096 at 48 kHz, 10 frames a second.
- Per bin: active intensity I = Re(conj(W) · [X, Y, Z]), energy E = ½(|W|² + |X|² + |Y|² + |Z|²). Smooth both over 3 frames.
- Directness = |I| / E, from 0 (diffuse) to 1 (one plane wave).
- Keep a bin when it is at least `snr_db` above that bin's median level over the file **and** directness is at least `min_direct`. Keep at most `top` bins per frame.
- Defaults that worked: band 600 to 5600 Hz, `snr_db` 10, `min_direct` 0.7, `top` 12. All four are user settings; changing one re-runs the analysis.

Product changes from the reference:

- **Do not hold the whole file's bins in memory.** Two passes: pass 1 finds each bin's median level (sampling every 5th frame is enough); pass 2 produces points in chunks of about 60 s and writes them out as it goes. The UI shows points as chunks arrive.
- Analyse up to 12 kHz, not 5.6 kHz, but mark points above 6 kHz as lower confidence (`GOTCHAS.md`, spatial aliasing). Default the display to under 6 kHz.
- Run chunks in parallel across cores.

Budget: the full 37-minute file analysed in under 15 s on Matt's PC. The Python reference did it in 3.5 s on a decimated copy.

### 5.4 Tone tracker

Follows one harmonic source. Method in `examples/python/track_tone.py`, with the reasoning in its header: whiten the log spectrum across frequency, score each candidate fundamental by the whitened level at f0, 2·f0 and 3·f0, take the best, and take the bearing from the bins at f0 and 2·f0. 20 frames a second.

Version 1: the user sets the fundamental's range (default 700 to 2600 Hz) and a time range. Output is a track: time, f0, azimuth, elevation, score, directness. Draw it on the sphere as a line and on the timeline as two small plots (azimuth, f0). Export CSV.

It will lock onto any steady harmonic source, not just the one the user wants (`NOTES.md`, the 1.88 kHz tone). So: let the user exclude a frequency range, and show f0 so a constant-pitch source is obvious.

### 5.5 Spectrogram

W channel, 0 to 12 kHz, log magnitude, rendered by Go into PNG tiles (for example 60 s wide, 512 px tall, two zoom levels). Cached. The browser lays tiles under the timeline. Do not send raw spectra to the browser.

### 5.6 Audio rendering

For any (start, duration):

| Mode | What |
|---|---|
| `omni` | W, mono. |
| `stereo` | Two virtual cardioids at azimuth +90 and -90 (wide) or +45 and -45. Simple, good enough to listen by. |
| `beam` | One virtual first-order mic at (az, el) with a pattern from 0.25 (hypercardioid) to 1 (omni). `Beam()` in `convert.go`. |

Options: a high-pass (default 150 Hz, handling noise and wind are huge down there), an optional band-pass matching the pitch filter, and gain. Field recordings are quiet: default to auto-gain per file from a percentile of the level, **show the gain applied**, and limit so a handling thump does not hurt ears.

A first-order beam is not sharp: at best about 6 dB of directivity. The UI calls it "listening toward" a direction, never "isolating".

## 6. Cache

Folder `<recording name>.ambix/` beside the recording, or under the user cache dir if that location is read-only.

| File | Content |
|---|---|
| `meta.json` | Source file size, modified time, a hash of the first and last 1 MB, format info, analysis parameters, app version. Any mismatch means rebuild. |
| `points.bin` | The point cloud, format below. |
| `spec/` | Spectrogram tiles. |
| `markers.json` | The user's markers and settings (clock start, heading offset, swap). This is user data: never delete it on a rebuild. |

### points.bin

Little-endian. 16-byte header: magic `AMBP`, version u16, record size u16, count u64. Then records sorted by time:

| Field | Type | Meaning |
|---|---|---|
| `t_ms` | u32 | Milliseconds from start of file |
| `freq_hz` | u16 | Bin centre |
| `x, y, z` | i8 × 3 | Unit vector × 127 |
| `level` | u8 | 0.5 dB steps above `meta.level_min_db` |
| `snr` | u8 | 0.25 dB steps |
| `direct` | u8 | Directness × 255 |

12 bytes a record. The Bark Huts file gave 165,615 points at the defaults: 2 MB. The browser loads it straight into typed arrays (see how `examples/web/index.html` decodes its older 8-byte format).

## 7. HTTP API

All under `/api`. JSON unless stated. Errors are `{"error": "plain sentence saying what went wrong and what to do"}` with a 4xx or 5xx status.

| Method and path | Purpose |
|---|---|
| `GET /api/file` | Format, duration, declared layout, mic position, recorder clock, cache state. |
| `POST /api/open` `{path}` | Open another recording. |
| `GET /api/analysis` | Progress 0..1, parameters, point count, chunk list. Server-sent events at `/api/analysis/events`. |
| `POST /api/analysis` `{params}` | Re-run with new parameters. |
| `GET /api/points?from=&to=` | Binary, `points.bin` records for a time range. |
| `GET /api/spec/{zoom}/{index}.png` | Spectrogram tile. |
| `GET /api/audio?start=&dur=&mode=&az=&el=&pattern=&hp=&gain=` | 16-bit WAV, 48 kHz, mono or stereo, at most 10 s per request. |
| `POST /api/track` `{t0,t1,f_lo,f_hi,exclude}` | Run the tone tracker; returns the track. |
| `GET/PUT /api/markers` | Markers and per-file settings. |
| `POST /api/export` `{kind, path, ...}` | Write a CSV, a markers file, or a rendered beam WAV to a path. |

## 8. User interface

Start from `examples/web/index.html`: its layout, shader and controls are the agreed starting point. One screen: the 3D view fills it, settings float at the left, time controls dock at the bottom.

Keep: the sphere with horizon ring and axis labels; points coloured by pitch, fading with age; trail length; pitch range; "on a sphere" versus "louder = closer (a guess)"; front/back swap; activity strip; jump buttons; clock time beside recording time; the readout of mean bearing over the last 3 s.

Add:

- **Play with sound.** Space bar. The audio clock drives the slider.
- **Click the sphere to steer.** A marker shows where the beam points. A mode switch: omni, stereo, beam. Pattern slider.
- **Spectrogram** under the timeline, zoomable. Dragging on it sets the pitch filter as well as the time.
- **Markers**: press M to drop one at the current time and bearing; name it; they appear on the strip and as jump buttons.
- **Tracker panel**: set range, run, see the track, export.
- **Settings**: recording start clock time; mic heading offset; analysis parameters with a "re-analyse" button.
- **Honest labels.** Somewhere always visible: "Direction is measured. Distance is not." Bearings are relative to the mic's front until a heading is set.

Playback speeds: sound at 0.5×, 1× and 2× (pitch shifts with speed; say so). Faster scrubbing (4× to 60×) is silent.

### Playback mechanics

- Request audio in chunks of about 2 s. Decode with `decodeAudioData`, schedule each on an `AudioBufferSourceNode` at an exact `AudioContext` time so chunks join without gaps. Keep about 4 s queued.
- The slider position is computed from `AudioContext.currentTime`, never from a frame timer.
- On steering or mode change: stop sources scheduled more than 150 ms ahead, request new chunks from that point. A short crossfade hides the join.
- The browser will not start audio without a click. Create or resume the `AudioContext` inside the Play handler.

## 9. Command line

```
ambix <recording.wav>            analyse if needed, serve, open the browser
ambix info <recording.wav>       print what the file says about itself
ambix analyse <recording.wav>    build the cache and exit
ambix track <recording.wav> --from 797 --to 822 [--csv out.csv]
ambix beam <recording.wav> out.wav --az -70 --el -15 [--from --to --pattern]
```

The subcommands are not extras: they are how the analysis gets tested without a browser, and they are milestone M0.

## 10. Acceptance tests

On `fixtures/circles_pack2_797s_25s.wav` (see `fixtures/README.md` for what is in it). Automated, in `go test`:

1. `info` reports 48000 Hz, 4 channels, 24 bit, tracks FLU FRD BLD BRU, mode "Ambisonics A", mic "Upright", A-format true.
2. Analysis at default parameters yields between 1,500 and 2,100 points (the reference gives 1,790).
3. In the 900 to 2200 Hz band, the half-second mean bearing at 14.0 s has elevation above 50 degrees (the pass overhead).
4. Between 7.0 s and 11.0 s the mean bearing's azimuth increases monotonically when unwrapped, by between 250 and 360 degrees (most of one lap, anticlockwise; the reference gives 318). Reference values at half-second steps: -111, -83, -60, -41, -27, +34, +100, +157, -153.
5. A synthetic plane wave from each of a set of directions is recovered within 1 degree (already in `ambi_test.go`).
6. Header fixture: data offset 32768, date 2026-12-06, time 07:07:35, time reference 1231440000, and the reader does not fail on a data size larger than the file.
7. Over 7.5 to 8.5 s, in the 900 to 2200 Hz band, a cardioid beam (pattern 0.5) aimed at the source (azimuth -60, elevation +3) is at least 8 dB louder than the same beam aimed the opposite way (azimuth 120, elevation -3). The reference gives 13.1 dB. With pattern 0.25 the reference gives 5.3 dB, because a hypercardioid has a rear lobe.

By hand, on the full recording, with `NOTES.md` open: every event in its table can be found and its bearing agrees.

## 11. Milestones

| | Deliverable | Done when |
|---|---|---|
| M0 | Reader, analysis, tracker, beam as a Go package with the CLI subcommands. No server. | Acceptance tests 1 to 7 pass. Full file analysed in under 15 s. |
| M1 | Server, cache, embedded viewer showing the point cloud for any file given on the command line. | The Bark Huts file opens and looks like `examples/web`, with no network access. |
| M2 | Sound: play, scrub, omni, stereo, beam, click to steer. | Sound and picture stay within 50 ms of each other over 10 minutes of play. |
| M3 | Spectrogram, markers, tracker panel, exports, clock and heading settings. | The ten-minute test in section 1. |
| M4 | B-format input, settings polish, a README a stranger can follow. | A file recorded in AmbiX mode opens with correct bearings. |

Stop and show Matt at the end of each milestone. M0 and M1 are worth having on their own.

## 12. Open questions for Matt

1. Which way does the H3-VR's front face relative to its screen? Bearings today assumed the front pointed away from him. A ten-second test settles it: record while clapping at the screen side, see where it lands.
2. Should the app read the radio's logs and the flight controller's logs to overlay throttle and arm times? Today that correlation was done by hand and was the key to the sync. It is specific to his flying, so it is left out of version 1; say if it should be in.
3. Name. `ambix` is a placeholder and collides with the name of the AmbiX format.
