# Examples

| Path | What | Checked |
|---|---|---|
| `go/ambi/wav.go` | WAV reader: chunk walk, PCM and EXTENSIBLE, 16/24/32-bit, `bext`, `iXML`, Zoom's layout hints, random access by frame. | Tests against both fixtures. |
| `go/ambi/convert.go` | Axis conventions, A to B, AmbiX scaling, unit vectors, virtual mic. | Synthetic plane-wave test for every sign. |
| `go/ambi/fft.go` | Radix-2 FFT and Hann window. | Tone test. |
| `go/ambi/doa.go` | Direction of arrival per time-frequency bin; level-weighted mean bearing. | Fixture test: finds the overhead pass. Output matches the Python run. |
| `go/cmd/wavinfo`, `doa`, `beam` | Small command-line tools over the package. | Run on the fixtures. |
| `python/track_tone.py` | The harmonic tone tracker. Reads the fixture WAV directly. Needs numpy. | Run on the fixture. |
| `python/ambi_doa_12k_raw.py` | The script that made the viewer's data. Input is a raw float32 12 kHz 4-channel file: `ffmpeg -i in.wav -ar 12000 -f f32le out.f32`. Arguments: input, output .npz, snr dB, min directness, top bins. It was run as `... 10 0.7 12`. | Run on the full recording. |
| `web/index.html`, `web/points.js` | The three.js viewer as published, with the full recording's 165,615 points. | One render checked; the later version with clock time and jump buttons was syntax-checked only. |

## The viewer's data format (`points.js`)

`window.AMBI_META` is a small object: `n`, `dur`, `lmin`, `lstep`, `tstep`, `l99_low`. `window.AMBI_B64` is base64 of `n` records of 8 bytes, little-endian, sorted by time:

| Bytes | Field |
|---|---|
| 0-1 | time, u16, in units of `tstep` (0.1 s) |
| 2-3 | frequency, u16, Hz |
| 4, 5, 6 | x, y, z, i8, unit vector times 127 |
| 7 | level, u8, in steps of `lstep` (0.5 dB) above `lmin` |

`SPEC.md` section 6 defines the product's format, which replaces this one (millisecond time, plus SNR and directness).

## What to take from the viewer

- The vertex shader does the time window, the pitch filter, the fade with age and the colour, so moving the slider costs nothing: only uniforms change.
- Points are sorted by time, so the visible window is one `setDrawRange` found by binary search.
- The activity strip is two histograms (craft band up, higher pitches down) drawn once to a canvas.
- Camera `up` is set to Z before the orbit controls are made.
