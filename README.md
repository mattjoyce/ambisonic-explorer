# Ambisonic Explorer (`ambix`)

Explore a first-order ambisonic field recording in 3D: see where each sound came from, scrub through time on a spectrogram, follow harmonic tones, mark events, and listen toward any direction with a virtual microphone.

Everything runs locally as a single Go binary serving an embedded browser UI on `127.0.0.1` — no cloud services, no CDN fetches, no cgo, and your source recording is **never** modified.

![3D Direction-of-Arrival sphere, steered beam reticle, and interactive spectrogram](docs/images/01_overview_sphere_spectrogram.png)

> **Honest limits of first-order ambisonics**
> - **Direction is measured; distance is not.** Every point sits on a unit sphere around the microphone (radius reflects loudness or confidence, not metres).
> - **Spatial aliasing above ~6 kHz.** Points above 6 kHz are analysed up to 12 kHz for completeness, marked lower confidence, and filtered out by default.
> - **A first-order beam listens *toward* a direction (~6 dB directivity); it does not isolate it.**
> - **Bearings are relative to the microphone's front** until you set a compass heading offset; recorder clocks are treated as untrusted until you set a known clock start.

---

## Visual Feature Tour

All screenshots below are rendered directly from the included 25-second Zoom H3-VR sample (`fixtures/circles_pack2_797s_25s.wav` — a small FPV quad circling overhead alongside a steady 1.88 kHz tone).

### 3D DOA Sphere, Beam Steering & Spectrogram Selection
Shown above: directional energy dots colour-coded by pitch (amber = low → pink = mid → cyan = high), a click-to-steer cyan virtual microphone reticle on the unit sphere, and a 2D drag box on the W-channel spectrogram setting both the active frequency filter and a loopable time span.

### Harmonic Tone Tracker — 3D Trajectory + Azimuth & Pitch (`f0`) Graphs
Follows a harmonic source (`f0 + 2·f0 + 3·f0`) across time with frequency exclusion bands (here excluding `1855–1905 Hz`), plotting its 3D path on the sphere alongside clickable **Azimuth (°)** and **Fundamental `f0` (Hz)** graphs:

![Harmonic tone tracker 3D trajectory with Azimuth and fundamental frequency graphs](docs/images/02_tracker_and_graphs.png)

### Narrow-Band Tone Presence Graph & 3D Compass Ring
Scans a target frequency against its sidebands, graphing **Excess above sidebands (dB)** over time with detected on/off intervals, DOA bearings, and one-click *Exclude in tracker* — shown alongside a calibrated 3D compass ring (`N / E / S / W`):

![Narrow-band tone presence excess dB graph and 3D compass ring](docs/images/03_presence_and_compass.png)

### Live 4-Channel USB Microphone Mode (`ambix live`)
Streams live 4-channel audio from a connected USB ambisonic mic (such as a Zoom H3-VR) into the 3D sphere at 20 fps with a peak-held dominant bearing HUD, 4-capsule input meters (`FLU / FRD / BLD / BRU`), live steerable headphone monitoring, 4-channel 24-bit WAV recording, and a 30-second scrolling waterfall spectrogram:

![Live 4-channel USB ambisonic mode with 3D sphere, capsule meters, and scrolling waterfall spectrogram](docs/images/04_live_mode.png)

---

## 1. Build & Install

Requires **Go 1.27.5+** (matching `go.mod`; pure Go, no C compiler or external audio libraries needed).

### macOS / Linux

```bash
git clone https://github.com/mattjoyce/ambisonic-explorer.git
cd ambisonic-explorer
go build -o ambix ./cmd/ambix
```

### Windows (PowerShell or cross-compile)

On Windows:

```powershell
go build -o ambix.exe .\cmd\ambix
```

Cross-compiling `ambix.exe` from macOS or Linux:

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o ambix.exe ./cmd/ambix
```

---

## 2. Quickstart (25-second sample included)

Try it immediately on the included 25-second Zoom H3-VR field recording (`fixtures/circles_pack2_797s_25s.wav` — a small FPV quad flying circles overhead):

```bash
./ambix fixtures/circles_pack2_797s_25s.wav
```

On Windows:

```powershell
.\ambix.exe fixtures\circles_pack2_797s_25s.wav
```

What happens:
1. `ambix` inspects the WAV header (`bext` / `iXML`) to confirm the channel layout.
2. It analyses the recording across CPU cores, writing a compact cache in `<recording>.ambix/` beside the WAV (or under your OS user cache directory if the recording's folder is read-only).
3. It binds a local HTTP server on `127.0.0.1` and opens your browser to the 3D viewer. Press `Ctrl-C` in the terminal to stop.

To serve without auto-opening a browser (or on a fixed port):

```bash
./ambix --no-browser --port 8765 path/to/recording.wav
```

---

## 3. Supported Formats & Layouts

`ambix` reads 4-channel WAV and RF64 files (16/24/32-bit PCM or 32-bit IEEE float). It **never guesses** a channel layout when metadata is missing or contradictory — if the header does not declare a known layout, state it explicitly with `--layout`:

| `--layout` ID | Format | Channel order | Notes |
|---|---|---|---|
| `h3vr-a-upright` | A-format | `FLU FRD BLD BRU` | Zoom H3-VR upright — verified on real recordings (auto-detected from `bext`/`iXML`) |
| `ambix` | B-format (AmbiX / SN3D) | `W Y Z X` (or `ACN0..3`) | Standard SN3D; auto-detects declared headers (real H3-VR B-format header not yet field-verified) |
| `fuma` | B-format (FuMa) | `W X Y Z` (`W` at −3 dB) | Standard FuMa; auto-detects declared headers (real H3-VR B-format header not yet field-verified) |

Example for a headerless or ffmpeg-trimmed AmbiX cut (if a recording declares a different layout than `--layout`, `ambix` warns you):

```bash
./ambix --layout ambix "field recordings/park clip.wav"
```

---

## 4. Exploring a Recording in the Browser

- **3D Sphere**: Drag to orbit, scroll to zoom, click any point or direction to aim the virtual microphone beam. Switch presets (3D, Top-Down, Front, Side), filter by frequency band / SNR / directness / trail window, or colour by pitch or time.
- **Timeline & Spectrogram**:
  - Click the W-channel spectrogram (two tile zoom levels, 0–12 kHz) to seek, drag the upper/lower cyan pitch-filter lines to resize the active frequency band (dragging one line past the other swaps roles cleanly without moving the playhead), or drag a 2D box to set both a pitch filter and a persistent **time span** (`Esc` or the `Span … ✕` pill clears it).
  - Double-click the spectrogram to reset the pitch filter to full range (preserving the active time span by default; configurable in **Prefs**). Press `Ctrl+Z` / `⌘Z` to undo spectrogram filter or span changes.
  - Press `Space` to play/pause, use the `-2s` / `+2s` buttons or `Left` / `Right` arrow keys to nudge (default ±2 s, configurable `0.1–60 s` in **Prefs**), press `L` (or click **Loop**) to loop the active time span or whole recording, and click **`?`** for the shortcuts & activity-strip legend.
- **Audio Playback & Beam Steering**: Switch between `Omni`, `Stereo` (wide ±90° / narrow ±45°), and `Beam` (hypercardioid `0.25` through cardioid `0.5` to omni `1.0`), with auto-gain (shown in dB + peak limiting), optional high-pass, and optional pitch band-pass.
- **Markers & Sync**: Press `M` to drop a marker with label, note, and current beam direction — if a time span is active, `M` creates a **span marker** (`start–end`) and clicking it later restores that span. Set a calibrated **Clock start**, **Heading offset** (compass degrees), or **Front/back swap** (180° horizontal flip). All markers and sync settings are stored in `<cache>/markers.json` and preserved across cache rebuilds.
- **Tone Tracker & Narrow-band Presence**: Follow a harmonic source's fundamental frequency and bearing over a time window (with frequency exclusion bands), or scan for a steady narrow-band tone with per-second on/off intervals and bearings.
- **Safe Exports**: Export markers (JSON / Markdown, including span ranges), tone tracks (CSV), or rendered beam audio (WAV) to any existing folder. `ambix` refuses to overwrite the source recording or its cache folder, and refuses to overwrite existing files unless you explicitly confirm.
- **Live Microphone Mode (`ambix live`)**: Stream live 4-channel audio from a connected USB ambisonic microphone (such as a Zoom H3-VR in 4ch Ambisonics A/B USB mode via `ffmpeg`) directly into the 3D sphere, dominant bearing readout, 4-capsule input meters, and 30-second scrolling waterfall spectrogram — with live click-to-steer beam monitoring (headphones), Freeze/Clear, format switching, and 4-channel 24-bit WAV recording.

---

## 5. CLI Reference

All analysis, tracking, and rendering is also scriptable from the command line (use `.\ambix.exe` on Windows, or plain `ambix` if installed on your `PATH`):

```bash
# Live 3D direction finder + spectrogram + steerable beam from a 4-channel USB mic (e.g. Zoom H3-VR)
./ambix live [--device NAME_OR_INDEX] [--layout h3vr-a-upright|ambix|fuma] [--rate HZ] [--port N]
./ambix live --list-devices
./ambix live --from-file fixtures/circles_pack2_797s_25s.wav   # loop a WAV in real time

# Inspect WAV format, duration, metadata, recorder clock, and layout
./ambix info [--layout ID] <recording.wav>

# Pre-build the .ambix cache (or write points.bin directly with --out)
./ambix analyse [--force] [--out FILE] [--layout ID] <recording.wav>

# Follow a harmonic source over a time window and optionally write CSV
./ambix track <recording.wav> --from 0 --to 25 --f-lo 700 --f-hi 2600 [--exclude 1840-1920] [--csv track.csv]

# Render a virtual microphone beam, omni, or stereo WAV clip
./ambix beam <recording.wav> clip.wav --az -70 --el 15 --pattern 0.5 --from 5 --to 15

# Show effective configuration and where each value came from
./ambix config [--config FILE] [--set section.key=value]...
```

Run `./ambix <command> -h` for every command's full flag list.

---

## 6. Configuration

Settings merge in order (lowest to highest priority):
1. Built-in defaults
2. User config file (or `--config FILE`):
   - **macOS**: `~/Library/Application Support/ambix/config.yaml`
   - **Windows**: `%AppData%\ambix\config.yaml`
   - **Linux**: `~/.config/ambix/config.yaml`
3. `AMBIX_*` environment variables (for example `AMBIX_ANALYSIS_SNR_DB=12`)
4. `--set section.key=value` command-line flags

Run `./ambix config` to print every setting alongside its active source and exact config file path on your machine. Recording-specific user data (markers, clock start, heading offset, front/back swap) lives in `<cache>/markers.json`, and browser UI preferences (**Prefs** — nudge step, spectrogram double-click behaviour, default spectrogram zoom) are stored in the browser's `localStorage`.

---

## 7. Project Documentation

Design documents, field-recording measurements, and engineering logs live under `docs/` and the repo root:

- [`docs/SPEC.md`](docs/SPEC.md) — architecture, DSP math, HTTP API, binary formats, and open questions (including final naming in §12.3; `ambix` is the current CLI name)
- [`docs/NOTES.md`](docs/NOTES.md) — real-recording findings and known ground-truth events
- [`docs/GOTCHAS.md`](docs/GOTCHAS.md) — verified coordinate, metadata, and acoustic pitfalls
- [`docs/ADVICE.md`](docs/ADVICE.md) — build guidance and principles
- [`docs/decisions.md`](docs/decisions.md) — recorded architectural and UX decisions
- [`lab-notes.md`](lab-notes.md) — chronological rung-by-rung build and measurement log
