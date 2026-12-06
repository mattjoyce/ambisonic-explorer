# Gotchas

Each one was either hit on 6 December 2026 or checked that day. The last section lists things that were **not** verified; treat those as open.

## The file

1. **There is a `PAD ` chunk between `fmt ` and `data`.** In the H3-VR's file the chunks run `bext` (858 bytes), `iXML` (5226), `fmt ` (16), `PAD ` (26616), `data`. Samples start at byte 32768. A reader that assumes a 44-byte header reads garbage. Walk the chunks.
2. **Chunks are word-aligned.** An odd-sized chunk is followed by a pad byte.
3. **Two format tags for the same audio.** The recorder writes plain PCM (tag 1). ffmpeg rewrites 4-channel or 24-bit audio as `WAVE_FORMAT_EXTENSIBLE` (tag 0xFFFE) with the real tag inside a GUID. Accept both.
4. **24-bit samples are 3 bytes, little-endian, signed.** Sign-extend from the top byte. There is no 24-bit integer type to cast to.
5. **The capsule order and mic position are in the file. Read them; do not assume.** `bext` description holds `zTRK1=FLU` and so on; `iXML` has the same as `<NAME>` elements; `bext` coding history holds `Rec Mode=Ambisonics A;Mic Position=Upright;Correction Filter=Off`. If the file does not declare a layout, ask the user. Never guess silently.
6. **Cutting a file with ffmpeg loses that metadata.** It keeps part of `bext` and drops `iXML` and the track names. The fixture here was cut by copying the original header and patching the two size fields, so it still declares its layout. If the app ever writes a cut, it must carry the chunks over.
7. **The recorder's clock is wrong.** `bext` says the recording began at 07:07:35. It began at 06:24:34. Show the file's clock as a hint and let the user set the real start. Never present it as the time.
8. **A data size can lie.** A file truncated by a dead battery, or a header-only test file, has a data size running past the end. Clamp to the real file length.
9. **Size.** 37 minutes is 1.28 GB. Never read the file whole. `ReadAt` on the window you need. A browser cannot hold it either, which is one reason the processing is in Go.

## Geometry and signs

10. **Fix one convention and test it.** X front, Y left, Z up; azimuth positive to the left; vectors point toward the source. The intensity vector points toward or away from the source depending on sign conventions upstream. `TestAToBDirection` pins it with a synthetic source. Keep that test.
11. **Never average angles as numbers.** -179 and +179 are 2 degrees apart. Average unit vectors, then take the angle. Same for "did the bearing move": unwrap first.
12. **Three.js is Y-up by default.** The viewer sets `camera.up` to Z before creating the orbit controls. Do it in that order or the controls tumble.
13. **Front/back swap is a rotation, not a mirror.** Negate X and Y together. Negating one of them flips the handedness and turns anticlockwise into clockwise.
14. **Bearings are relative to the mic.** Nothing in the file says which way the mic faced. Until the user sets a heading, say "left of the mic's front", not "west".
15. **Elevation is the weakest axis** for a source near the horizon; small errors in capsule matching show up there first. The steady tone read 15 degrees below level, which may be real or may be this.

## Signal processing

16. **One frame of intensity is noise.** Average I and E over about 3 frames before taking a direction. Without it the cloud is a ball of fuzz.
17. **Normalise directness properly.** With W = sum of capsules and X, Y, Z scaled by sqrt 3, a plane wave gives |I| / E = 1. Get the scaling wrong and a fixed threshold means nothing.
18. **The background is per bin, not global.** A threshold against overall level keeps only the loudest band. Compare each bin with its own median over time. On a short file the median is not a background at all (the fixture is 25 s of quad): allow the user to choose "against the whole file" or "against a window".
19. **Loudness does not find quiet sources.** Four attempts to locate the quad by level failed. Birds and insects own the wide-band level. Use harmonic structure and direction.
20. **A harmonic detector will find every steady harmonic source.** It locked onto a constant 1.88 kHz tone and that looked like flights. Always show pitch and bearing over time beside a detection.
21. **Spatial aliasing.** The plain matrix assumes the capsules are at one point. They are a centimetre or two apart, so direction degrades as wavelength approaches that. Trust it up to a few kHz. Above about 6 kHz mark points as low confidence. The exact limit for the H3-VR was not measured.
22. **Handling noise and wind are enormous and low.** Below 150 Hz the mic clipped when carried. High-pass before listening, and keep those bins out of auto-gain.
23. **A first-order beam is blunt.** About 6 dB of directivity at best, and the tightest pattern (hypercardioid) has a rear lobe: on the fixture a cardioid gave 13 dB front-to-back on the quad, a hypercardioid only 5 dB. It helps the ear; it does not remove a loud bird from the side. Do not promise more in the UI.
24. **Field recordings are quiet.** The beam on the fixture peaked at 0.18 of full scale and needed 12 dB. Apply gain for listening, show how much, and limit.

## Browser and audio

25. **No CDN.** The example viewer loads three.js from the network because it was published as a web page. The app must embed it and run offline.
26. **Audio will not start without a click.** Create or resume the `AudioContext` in the Play button's handler.
27. **The audio clock is the only clock.** Drive the slider from `AudioContext.currentTime`. A frame timer drifts and stalls when the tab is hidden.
28. **`decodeAudioData` resamples** to the context's rate if they differ. Create the context at 48000 or accept the resample; do not assume sample-exact chunk lengths. Schedule by time, not by sample count.
29. **A page cannot learn a dropped file's path.** Drag and drop gives bytes, not a location. Open by command-line argument or a typed path; a "recent files" list helps.
30. **"Louder = closer" needs compressing.** Mapping level straight to radius threw most points off the screen, because most are far quieter than the loudest. The viewer uses half the dB difference and clamps the radius to 0.3 to 4. With the whole file shown (165,000 additive points) expect bright areas to saturate; that was not tuned.
31. **Windows.** Paths with spaces and mapped drives (`P:\`). A cache folder beside the recording may not be writable; fall back to the user cache directory. Deleting files may be refused; design the cache so a rebuild overwrites.

## Not verified

- Which side of the H3-VR is its "front" relative to the screen.
- How the H3-VR writes files past 2 GB or 4 GB (split files, or RF64). The reader handles `RF64`/`ds64` in principle; it has not seen one.
- What the other Mic Position settings do to the channels in A-format mode (Upside Down, Endfire). The matrix here is for Upright only.
- What Zoom's "Correction Filter" does, and whether Zoom's own A-to-B conversion applies capsule equalisation that this matrix lacks.
- The FuMa and AmbiX gain conventions in files the H3-VR itself writes. The spec states the standard ones; check against a real file.
- Absolute bearing accuracy. Nothing was checked against a source at a known position.
- The claim "anticlockwise" for the circling rests on the file's track labels being true and the mic being upright as declared.
