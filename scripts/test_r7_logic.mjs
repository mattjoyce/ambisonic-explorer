#!/usr/bin/env node
/*
 * Fast unit tests for R7 pure helpers in internal/web/r7_helpers.js:
 * - Two-marker clock sync (Bark Huts ground truth: 06:24:34 start,
 *   Pack 1 at 107.5 s -> 06:26:21/22, Pack 2 at 782.3 s -> 06:37:36).
 * - Front/back swap as 180 deg Z rotation (preserves left/right handedness
 *   and anticlockwise circling direction, GOTCHAS.md #13).
 * - Compass bearing conversion & 16-point cardinal labels.
 * - Spectrogram windowing (off/15s/60s/5m/all) & 2D drag box mapping.
 * - Exclude-band parser for the tone tracker.
 */
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const R7 = require("../internal/web/r7_helpers.js");

let passed = 0;
function test(name, fn) {
  fn();
  passed++;
  console.log("PASS:", name);
}

test("applySwapAz is a 180 deg Z rotation preserving anticlockwise handedness", () => {
  assert.equal(R7.applySwapAz(0, false), 0);
  assert.equal(R7.applySwapAz(0, true), 180);
  assert.equal(R7.applySwapAz(180, true), 0);
  assert.equal(R7.applySwapAz(90, true), -90);
  assert.equal(R7.applySwapAz(-60, true), 120);

  // An anticlockwise sequence (+10 -> +20 -> +30 deg) must STILL increase
  // anticlockwise after swapping front and back (-170 -> -160 -> -150 deg).
  const raw = [10, 20, 30, 40];
  const swapped = raw.map((a) => R7.applySwapAz(a, true));
  for (let i = 1; i < swapped.length; i++) {
    const dRaw = R7.wrapAz180(raw[i] - raw[i - 1]);
    const dSwap = R7.wrapAz180(swapped[i] - swapped[i - 1]);
    assert.equal(dSwap, dRaw, "handedness must be preserved under 180 deg Z rotation");
  }
});

test("compassBearing converts mic-relative CCW azimuth to CW compass degrees", () => {
  // Mic front points North (0 deg): front = 0 N, left (+90) = 270 W, right (-90) = 90 E, back (180) = 180 S.
  assert.equal(R7.compassBearing(0, 0), 0);
  assert.equal(R7.cardinal16(0), "N");
  assert.equal(R7.compassBearing(0, 90), 270);
  assert.equal(R7.cardinal16(270), "W");
  assert.equal(R7.compassBearing(0, -90), 90);
  assert.equal(R7.cardinal16(90), "E");
  assert.equal(R7.compassBearing(0, 180), 180);
  assert.equal(R7.cardinal16(180), "S");

  // Mic front points East (90 deg): 30 deg left of mic = 60 deg (ENE).
  assert.equal(R7.compassBearing(90, 30), 60);
  assert.equal(R7.cardinal16(60), "ENE");
  assert.equal(R7.compassBearing(null, 30), null);
});

test("two-marker sync reproduces Bark Huts ground truth (NOTES.md §3)", () => {
  // Pack 1 at rec 107.5 s = 06:26:21 -> start = 06:24:34 (rounded from 06:24:33.5).
  // Pack 2 at rec 782.3 s -> predicts 06:37:36, matching 06:37:36 within <= 0.5 s.
  const res = R7.computeTwoMarkerSync(107.5, "06:26:21", 782.3, "06:37:36");
  assert.equal(res.ok, true);
  assert.equal(res.clockStart, "06:24:34");
  assert.equal(res.markerBPredicted, "06:37:36");
  assert.ok(Math.abs(res.markerBDiffS) <= 0.5, `expected <=0.5s diff, got ${res.markerBDiffS}`);

  // Midnight rollover check: marker at 100 s = 00:01:00 -> start = 23:59:20.
  const wrap = R7.computeTwoMarkerSync(100, "00:01:00", 200, "00:02:40");
  assert.equal(wrap.ok, true);
  assert.equal(wrap.clockStart, "23:59:20");
  assert.equal(wrap.markerBPredicted, "00:02:40");
  assert.equal(wrap.markerBDiffS, 0);

  // Invalid format fails cleanly.
  const bad = R7.computeTwoMarkerSync(10, "25:00:00", 20, "");
  assert.equal(bad.ok, false);
});

test("specWindowForZoom and specCoordsToTimeFreq map canvas pixels accurately", () => {
  const w60 = R7.specWindowForZoom("60s", 1450, 2232, 0);
  assert.equal(w60.tileZoom, 0);
  assert.equal(w60.t0, 1420);
  assert.equal(w60.t1, 1480);

  const w15 = R7.specWindowForZoom("15s", 5, 2232, 0);
  assert.equal(w15.tileZoom, 1);
  assert.equal(w15.t0, 0);
  assert.equal(w15.t1, 15);

  const wAll = R7.specWindowForZoom("all", 500, 2232, 100);
  assert.equal(wAll.t0, 0);
  assert.equal(wAll.t1, 2232);

  // Top-left pixel -> (t0, maxHz); bottom-right pixel -> (t1, 0 Hz).
  const tl = R7.specCoordsToTimeFreq(0, 0, 500, 100, 1420, 1480, 12000);
  assert.equal(tl.timeS, 1420);
  assert.equal(tl.freqHz, 12000);
  const br = R7.specCoordsToTimeFreq(500, 100, 500, 100, 1420, 1480, 12000);
  assert.equal(br.timeS, 1480);
  assert.equal(br.freqHz, 0);
  const mid = R7.specCoordsToTimeFreq(250, 50, 500, 100, 1420, 1480, 12000);
  assert.equal(mid.timeS, 1450);
  assert.equal(mid.freqHz, 6000);
});

test("parseExcludeBands handles valid lists and rejects malformed input", () => {
  const ok = R7.parseExcludeBands("1855-1905, 3700:3800");
  assert.equal(ok.ok, true);
  assert.deepEqual(ok.bands, [{ lo: 1855, hi: 1905 }, { lo: 3700, hi: 3800 }]);

  assert.deepEqual(R7.parseExcludeBands("   "), { ok: true, bands: [] });
  assert.equal(R7.parseExcludeBands("1900-1800").ok, false);
  assert.equal(R7.parseExcludeBands("abc").ok, false);
});

test("suggestExportPath handles Windows drives, spaces, UNC, mixed slashes, and POSIX paths", () => {
  assert.equal(
    R7.suggestExportPath("/Volumes/Projects/fpv/261206_001.WAV", "markers_json"),
    "/Volumes/Projects/fpv/261206_001.markers.json"
  );
  assert.equal(
    R7.suggestExportPath("P:\\fpv\\flights\\2026-12-06 bark huts\\261206_001.WAV", "markers_json"),
    "P:\\fpv\\flights\\2026-12-06 bark huts\\261206_001.markers.json"
  );
  assert.equal(
    R7.suggestExportPath("P:\\261206_001.WAV", "beam_wav"),
    "P:\\261206_001.beam.wav"
  );
  assert.equal(
    R7.suggestExportPath("P:/fpv\\261206_001.WAV", "track_csv"),
    "P:/fpv\\261206_001.track.csv"
  );
  assert.equal(
    R7.suggestExportPath("\\\\nas\\Projects\\bark huts\\rec.wav", "markers_md"),
    "\\\\nas\\Projects\\bark huts\\rec.markers.md"
  );
  assert.equal(
    R7.suggestExportPath("/rec.wav", "markers_json"),
    "/rec.markers.json"
  );
  assert.equal(
    R7.suggestExportPath("rec.wav", "markers_json"),
    "./rec.markers.json"
  );
});

test("cleanPastedPath strips Windows Explorer Copy-as-path double quotes", () => {
  assert.equal(
    R7.cleanPastedPath('"P:\\fpv\\flights\\2026-12-06 bark huts\\261206_001.WAV"'),
    "P:\\fpv\\flights\\2026-12-06 bark huts\\261206_001.WAV"
  );
  assert.equal(
    R7.cleanPastedPath('  "\\\\nas\\Projects\\clip 1.wav"  '),
    "\\\\nas\\Projects\\clip 1.wav"
  );
  assert.equal(R7.cleanPastedPath("  /tmp/a b.wav  "), "/tmp/a b.wav");
  assert.equal(R7.cleanPastedPath('""'), "");
});

test("normalizePrefs validates ranges and applies defaults", () => {
  assert.deepEqual(R7.normalizePrefs(null), {
    nudgeS: 2,
    specDoubleClickClearsSpan: false,
    defaultSpecMode: "60s"
  });
  assert.deepEqual(R7.normalizePrefs({ nudgeS: 5, specDoubleClickClearsSpan: true, defaultSpecMode: "15s" }), {
    nudgeS: 5,
    specDoubleClickClearsSpan: true,
    defaultSpecMode: "15s"
  });
  assert.equal(R7.normalizePrefs({ nudgeS: -3 }).nudgeS, 2);
  assert.equal(R7.normalizePrefs({ nudgeS: 999 }).nudgeS, 2);
  assert.equal(R7.normalizePrefs({ nudgeS: 0.5 }).nudgeS, 0.5);
  assert.equal(R7.normalizePrefs({ defaultSpecMode: "bogus" }).defaultSpecMode, "60s");
  assert.equal(R7.formatStepSeconds(2), "2s");
  assert.equal(R7.formatStepSeconds(0.5), "0.5s");
});

test("specBandHitTest detects upper and lower filter lines and tie-breaks cleanly", () => {
  // height=100, maxHz=12000 -> 6000 Hz at y=50, 1200 Hz at y=90.
  assert.equal(R7.specBandHitTest(50, 100, 1200, 6000, 12000, 7), "hi");
  assert.equal(R7.specBandHitTest(55, 100, 1200, 6000, 12000, 7), "hi");
  assert.equal(R7.specBandHitTest(88, 100, 1200, 6000, 12000, 7), "lo");
  assert.equal(R7.specBandHitTest(20, 100, 1200, 6000, 12000, 7), null);
  assert.equal(R7.specBandHitTest(70, 100, 1200, 6000, 12000, 7), null);
});

test("dragFilterBand drags bands and swaps roles cleanly on crossover", () => {
  // Start with fLo=2000 (anchor), dragging "hi" down through 2000 -> swaps to "lo"
  const downBefore = R7.dragFilterBand("hi", (1 - 4000 / 12000) * 100, 100, 2000, 100, 12000, 50);
  assert.deepEqual(downBefore, { fLo: 2000, fHi: 4000, handle: "hi" });

  // Cross below anchor 2000 -> 1000 Hz: role swaps to "lo", fHi becomes anchor 2000
  const crossed = R7.dragFilterBand("hi", (1 - 1000 / 12000) * 100, 100, 2000, 100, 12000, 50);
  assert.deepEqual(crossed, { fLo: 1000, fHi: 2000, handle: "lo" });

  // Continue dragging back up above anchor 2000 -> 3500 Hz: role swaps back to "hi"
  const crossedBack = R7.dragFilterBand(crossed.handle, (1 - 3500 / 12000) * 100, 100, 2000, 100, 12000, 50);
  assert.deepEqual(crossedBack, { fLo: 2000, fHi: 3500, handle: "hi" });

  // Landing exactly on anchor keeps minimum 50 Hz separation without invalid fLo >= fHi
  const onAnchor = R7.dragFilterBand("hi", (1 - 2000 / 12000) * 100, 100, 2000, 100, 12000, 50);
  assert.equal(onAnchor.fLo < onAnchor.fHi, true);
  assert.equal(onAnchor.fHi - onAnchor.fLo, 50);
});

test("createHistoryStack deduplicates, pops LIFO, and enforces cap", () => {
  const h = R7.createHistoryStack(3);
  assert.equal(h.size(), 0);
  assert.equal(h.push({ flo: 600, fhi: 6000, span: null }), true);
  assert.equal(h.push({ flo: 600, fhi: 6000, span: null }), false); // dedup
  assert.equal(h.push({ flo: 900, fhi: 2200, span: { t0: 10, t1: 20 } }), true);
  assert.equal(h.push({ flo: 100, fhi: 12000, span: { t0: 10, t1: 20 } }), true);
  assert.equal(h.push({ flo: 100, fhi: 12000, span: null }), true); // evicts oldest
  assert.equal(h.size(), 3);
  assert.deepEqual(h.pop(), { flo: 100, fhi: 12000, span: null });
  assert.deepEqual(h.pop(), { flo: 100, fhi: 12000, span: { t0: 10, t1: 20 } });
  assert.deepEqual(h.pop(), { flo: 900, fhi: 2200, span: { t0: 10, t1: 20 } });
  assert.equal(h.pop(), null);
});

console.log(`ALL ${passed} R7 LOGIC TESTS PASSED`);
