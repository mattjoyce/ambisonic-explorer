# Notes from the first real recording

What was done on 6 December 2026, what it showed, and what that means for the app. Times marked "rec" are seconds into the recording. Clock times are on the radio transmitter's clock.

## The recording

- `261206_001.WAV`, Zoom H3-VR, 37 min 10 s, 4 channels, 24 bit, 48 kHz, 1.28 GB.
- Header: Rec Mode "Ambisonics A", Mic Position "Upright", Correction Filter "Off", tracks FLU, FRD, BLD, BRU.
- Site: Bark Huts Reserve, Sydney, early morning, very still. Loud birds. An insect chorus across about 7 to 13 kHz that pulses several times a second.
- Subject: a 75 mm ducted quad (BETAFPV Air75 II), flown in four battery packs. The pilot stood about 5 m behind the mic for the first part, then carried the mic into an empty playground.

## What worked

### 1. The point cloud

A to B by plain matrix, STFT, intensity vector per bin, keep bins that are loud against their own median and "direct". 165,615 points for the whole file. Script: `examples/python/ambi_doa_12k_raw.py`; Go version: `examples/go/ambi/doa.go`.

What it was good for: seeing the whole soundscape at once. Birds sit in stable clusters. The moment the mic was picked up showed as every cluster swinging to a new bearing at the same instant (rec 1415 to 1452). Nobody was looking for that; it was just visible.

What it was not good for: finding the quad. Birds are louder than a small quad at any distance, and they share its band.

### 2. The tone tracker

This is what found the quad. `examples/python/track_tone.py`. A quad's sound is a stack of harmonics of the blade-pass frequency (here about 1.0 to 1.4 kHz in flight, higher on the take-off punch). Scoring f0 + 2·f0 + 3·f0 on a whitened spectrum picks that out of birdsong, which is mostly single whistles.

Its bearing output, printed second by second, showed the azimuth going steadily round the compass. That was the circling. No plot was needed to see it; the numbers were enough. In the app, this track drawn on the sphere is the single most useful picture.

### 3. Short broadband-ish bursts for sync

Each take-off is a 1 to 2 s rising motor tone, 15 to 25 dB above the background in the 0.7 to 3 kHz band. Two of them, at rec 107.5 and rec 782.3, are 674.8 s apart. The radio's logs for packs 1 and 2 start 676 s apart (logged to the second). That fixed the recording's start at 06:24:34.

So: **two sharp events with a known real-world gap sync the whole file.** The app's marker feature should make this a thirty-second job: mark two events, type the real time of one, check the other lands right.

### 4. Narrow-band presence

For the steady tone: per second, the peak in 1855 to 1905 Hz against the median of the bands either side (1750 to 1830 and 1930 to 2010 Hz), "on" above 12 dB. This gave clean on and off times. A generic version, "is there a line at this frequency, and when", belongs in the app next to the tracker.

## What failed

- **Matching overall loudness to the radio's throttle log.** Four attempts, four different answers, all wrong by about nine minutes. Loudness in a wide band is dominated by birds and insects. Lesson for the app: never offer "level" as a way to find a quiet source. Offer tonal structure and direction.
- **A harmonic score averaged over 30 s.** It lit up on the steady 1.88 kHz tone and looked like flights. It took a look at f0 and bearing over time (constant pitch, fixed direction) to see it was not the quad. Lesson: always show f0 and bearing beside any detection, so a constant source cannot pass for a moving one.
- **A first sync from those false "flights"** (06:18:57 to 06:19:25). Wrong by five minutes, and it looked convincing: three blocks with the right spacing. What exposed it was a second, independent kind of evidence. Lesson: a sync is not done until two different features agree.

## Known events in the full recording

For testing the app against the whole file. Recording start = 06:24:34.

| Rec time | Clock | Event | How it shows |
|---|---|---|---|
| 107.0 to 107.9 s | 06:26:21 | Pack 1 take-off | Rising tone to about 1.8 kHz, level peak at 107.5 s |
| 298 to 315 s | 06:29:32 | Circling, about 3 laps, about 6 s a lap | Azimuth increases steadily; elevation 10 to 25 degrees; f0 1.0 to 1.4 kHz |
| 344.1 s | 06:30:18 | End of pack 1, a loud short event | Level jumps to 42 dB in one frame, peak above 2 kHz, decays over about 1 s |
| 781.3 to 783.0 s | 06:37:36 | Pack 2 take-off | Rising tone 1.8 to 2.3 kHz, peak at 782.3 s |
| 802 to 818 s | 06:37:56 | Circling, about 3 laps, about 4.5 s a lap | As above |
| 811.1 to 811.2 s | 06:38:05 | Pass almost straight over the mic | Elevation 62 to 86 degrees |
| to about 930 s | 06:40:04 | End of pack 2 | Tone stops |
| 1415 to 1452 s | 06:48:09 | Mic picked up and carried to the playground | Low-frequency handling noise 17 to 22 dB over median, clipping; all bird clusters change bearing |
| 1439 to 1513 s, 1546 to 1679 s, 1826 to 1996 s | 06:48:33 on | Steady tone near 1.88 kHz | Fixed bearing, azimuth about -70, elevation about -15; constant pitch (1.86 to 1.89 kHz) |

The steady tone is unexplained. It follows the armed periods of the last two flights to within about 15 s and is absent before the mic was moved. Best reading: something the pilot carried or wore (goggles fan, a USB power pack), heard only once he stood near the mic. Not confirmed.

## Numbers worth keeping

- Analysis settings that worked: N 4096 at 48 kHz (or 1024 at 12 kHz), 10 frames a second, 3-frame smoothing, 10 dB over the bin's median, directness at least 0.7, 12 bins a frame.
- Directness over all bins of the file: median 0.46, 90th percentile 0.74. So 0.7 keeps roughly the clearest tenth.
- Tracker: N 8192 at 48 kHz (2048 at 12 kHz), 20 frames a second, whitening median about ±100 Hz wide. A fixed score threshold of 3.4 worked across the file with a directness floor of 0.35. Scores for the quad close by ran 5 to 6.
- Handling noise: energy below 150 Hz, per second, more than 15 dB over the file's median for 3 s or more.
- The recorder's own clock was 43 minutes fast.
- Speed: Python with numpy on a 12 kHz copy, whole file, 3.5 s. ffmpeg decode and resample of the 1.28 GB file, 14 s.

## Not done

- **Doppler.** The pitch moves within each lap. Separating Doppler from throttle needs the throttle log lined up with the sound, which the sync now allows. A quad on a circle round the mic has almost no radial speed, so the laps are a poor Doppler test; the overhead pass at rec 811 is the better one.
- Cutting the audio into packs.
- Any check of absolute bearing against a known source.
