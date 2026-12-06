# Fixtures

## `circles_pack2_797s_25s.wav`

25 seconds of the real recording, from 797 s to 822 s (06:37:51 to 06:38:16 on the radio's clock). 48 kHz, 24 bit, 4 channels, A-format, capsule order FLU FRD BLD BRU, mic upright. 14.4 MB.

It was cut by copying the original file's first 32768 bytes (all its chunks, untouched) and the matching slice of samples, then patching the RIFF size and data size. So its `bext` and `iXML` still declare the layout, and still carry the recorder's wrong clock for the START of the full recording (07:07:35), not for this cut.

What is in it, in fixture time:

| Time | What |
|---|---|
| 0 to 5 s | Quad in the distance; birds. |
| 5 to 21 s | The quad circles the mic about three times, anticlockwise seen from above, about 4.5 s a lap. Fundamental about 0.9 to 1.4 kHz. |
| 14.0 to 14.3 s | It passes almost straight over the mic: elevation above 60 degrees. |
| 21 s on | It moves off. |

Reference bearings in the 900 to 2200 Hz band, from `go run ./cmd/doa` (half-second means):

| t | az | el | | t | az | el |
|---|---|---|---|---|---|---|
| 7.0 | -111 | +17 | | 11.0 | -153 | +10 |
| 7.5 | -83 | +5 | | 12.0 | -102 | +3 |
| 8.0 | -60 | +3 | | 13.0 | -84 | +10 |
| 8.5 | -41 | -3 | | 13.5 | -69 | +28 |
| 9.0 | -27 | +4 | | 14.0 | -61 | +63 |
| 9.5 | +34 | +6 | | 14.5 | -83 | +34 |
| 10.0 | +100 | +7 | | 19.0 | -156 | +12 |
| 10.5 | +157 | +4 | | 20.0 | -88 | +15 |

Analysis at default parameters gives 1,790 points. Note the background median here is taken over 25 s that are mostly quad, not over a long quiet file, so thresholds behave differently from the full recording.

## `original_header_32k.bin`

The first 32768 bytes of the full 1.28 GB file, byte for byte. Chunk layout: `RIFF` 12, `bext` at 12 (858 bytes), `iXML` at 878 (5226), `fmt ` at 6112 (16), `PAD ` at 6136 (26616), `data` header at 32760. There are no samples in it, and its sizes still describe the full file, so it tests chunk walking, metadata parsing and the "size runs past the end" case.

## `original_ffprobe.txt`

What ffprobe printed for the full file.
