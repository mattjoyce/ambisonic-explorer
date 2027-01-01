(function (root, factory) {
  if (typeof module === "object" && module.exports) {
    module.exports = factory();
  } else {
    root.AmbixR7 = factory();
  }
})(typeof self !== "undefined" ? self : this, function () {
  "use strict";

  function wrapAz180(deg) {
    var a = deg % 360;
    if (a > 180) a -= 360;
    if (a <= -180) a += 360;
    return a;
  }

  // applySwapAz rotates azimuth by 180 deg around Z when front/back is swapped.
  // Because both X and Y are negated, handedness is preserved: anticlockwise
  // motion stays anticlockwise (GOTCHAS.md 13).
  function applySwapAz(rawAzDeg, swapped) {
    return swapped ? wrapAz180(rawAzDeg + 180) : wrapAz180(rawAzDeg);
  }

  // compassBearing converts mic-relative azimuth (positive anticlockwise / left)
  // and mic heading (degrees clockwise from North) into compass bearing [0, 360).
  function compassBearing(headingDeg, effAzDeg) {
    if (headingDeg === null || headingDeg === undefined || !isFinite(headingDeg)) return null;
    var c = (headingDeg - effAzDeg) % 360;
    if (c < 0) c += 360;
    return c;
  }

  function cardinal16(deg) {
    if (deg === null || deg === undefined || !isFinite(deg)) return "";
    var dirs = ["N", "NNE", "NE", "ENE", "E", "ESE", "SE", "SSE", "S", "SSW", "SW", "WSW", "W", "WNW", "NW", "NNW"];
    var idx = Math.round(((deg % 360) + 360) % 360 / 22.5) % 16;
    return dirs[idx];
  }

  function parseHMS(str) {
    if (!str || typeof str !== "string") return null;
    var trimmed = str.trim();
    var parts = trimmed.split(":");
    if (parts.length !== 3) return null;
    if (!/^\d{1,2}$/.test(parts[0]) || !/^\d{2}$/.test(parts[1]) || !/^\d{2}(\.\d+)?$/.test(parts[2])) {
      return null;
    }
    var h = parseInt(parts[0], 10);
    var m = parseInt(parts[1], 10);
    var s = parseFloat(parts[2]);
    if (h < 0 || h > 23 || m < 0 || m > 59 || isNaN(s) || s < 0 || s >= 60) return null;
    return h * 3600 + m * 60 + s;
  }

  function formatHMS(secOfDay, includeTenths) {
    if (secOfDay === null || secOfDay === undefined || !isFinite(secOfDay)) return "";
    var c = secOfDay % 86400;
    if (c < 0) c += 86400;
    var total = includeTenths ? Math.round(c * 10) / 10 : Math.floor(c + 0.5);
    total = total % 86400;
    var h = Math.floor(total / 3600);
    var m = Math.floor((total % 3600) / 60);
    var s = total - h * 3600 - m * 60;
    var hh = (h < 10 ? "0" : "") + h;
    var mm = (m < 10 ? "0" : "") + m;
    var ss = includeTenths
      ? (s < 10 ? "0" : "") + s.toFixed(1)
      : (Math.floor(s) < 10 ? "0" : "") + Math.floor(s);
    return hh + ":" + mm + ":" + ss;
  }

  // computeTwoMarkerSync derives recording start clock time from Marker A's
  // recording time and known real-world clock time, then predicts Marker B's
  // clock time and optional discrepancy against Marker B's known real time.
  // Matches NOTES.md section 3:
  //   start = 06:24:34 -> rec 107.5 s = 06:26:21.5 (~06:26:21/22), rec 782.3 s = 06:37:36.3 (~06:37:36).
  function computeTwoMarkerSync(markerATimeS, markerAClockStr, markerBTimeS, markerBClockStr) {
    var aClkS = parseHMS(markerAClockStr);
    if (aClkS === null || !isFinite(markerATimeS) || markerATimeS < 0) {
      return { ok: false, error: "Enter Marker A's real-world time as HH:MM:SS." };
    }
    var startS = aClkS - markerATimeS;
    startS = ((startS % 86400) + 86400) % 86400;
    var startRounded = Math.round(startS) % 86400;
    var res = {
      ok: true,
      clockStartS: startRounded,
      clockStart: formatHMS(startRounded, false),
      markerAPredicted: formatHMS(startRounded + markerATimeS, false),
      markerBPredicted: null,
      markerBDiffS: null
    };
    if (markerBTimeS !== null && markerBTimeS !== undefined && isFinite(markerBTimeS)) {
      res.markerBPredicted = formatHMS(startRounded + markerBTimeS, false);
      if (markerBClockStr && markerBClockStr.trim()) {
        var bClkS = parseHMS(markerBClockStr);
        if (bClkS === null) {
          return { ok: false, error: "Marker B real-world time must be HH:MM:SS." };
        }
        var diff = (startRounded + markerBTimeS) - bClkS;
        while (diff > 43200) diff -= 86400;
        while (diff < -43200) diff += 86400;
        res.markerBDiffS = Math.round(diff * 10) / 10;
      }
    }
    return res;
  }

  // specWindowForZoom returns [tStart, tEnd] and the tile zoom level (0 or 1)
  // for the spectrogram strip given the user's selected span mode and playhead.
  function specWindowForZoom(mode, nowS, durS, panOffsetS) {
    var dur = Math.max(0.1, durS || 1);
    var pan = panOffsetS || 0;
    if (mode === "all") {
      return { t0: 0, t1: dur, tileZoom: 0 };
    }
    var span = mode === "15s" ? 15 : (mode === "5m" ? 300 : 60);
    var tileZoom = mode === "15s" ? 1 : 0;
    if (span >= dur) {
      return { t0: 0, t1: dur, tileZoom: tileZoom };
    }
    var center = Math.max(0, Math.min(dur, (nowS || 0) + pan));
    var t0 = center - span / 2;
    if (t0 < 0) t0 = 0;
    if (t0 + span > dur) t0 = Math.max(0, dur - span);
    return { t0: t0, t1: Math.min(dur, t0 + span), tileZoom: tileZoom };
  }

  // specCoordsToTimeFreq maps canvas pixel coordinates (px, py) to (timeS, freqHz).
  function specCoordsToTimeFreq(px, py, width, height, t0, t1, maxHz) {
    var u = width > 0 ? Math.max(0, Math.min(1, px / width)) : 0;
    var v = height > 0 ? Math.max(0, Math.min(1, py / height)) : 0;
    var timeS = t0 + u * Math.max(0.01, t1 - t0);
    var freqHz = (1 - v) * (maxHz || 12000);
    return { timeS: timeS, freqHz: freqHz };
  }

  function parseExcludeBands(text) {
    if (!text || !text.trim()) return { ok: true, bands: [] };
    var parts = text.split(/[,\s]+/).filter(Boolean);
    var bands = [];
    for (var i = 0; i < parts.length; i++) {
      var m = /^(\d+(?:\.\d+)?)\s*[-–:]\s*(\d+(?:\.\d+)?)$/.exec(parts[i]);
      if (!m) {
        return { ok: false, error: "Exclude band \"" + parts[i] + "\" must be lo-hi Hz (e.g. 1855-1905)." };
      }
      var lo = parseFloat(m[1]), hi = parseFloat(m[2]);
      if (!(hi > lo) || lo < 0) {
        return { ok: false, error: "Exclude band \"" + parts[i] + "\" must have 0 <= lo < hi." };
      }
      bands.push({ lo: lo, hi: hi });
    }
    return { ok: true, bands: bands };
  }

  // Cross-platform default export path suggestion (POSIX, Windows drive & UNC
  // paths, drive roots like P:\rec.wav, spaces, and mixed separators).
  function suggestExportPath(filePath, kind) {
    if (!filePath) return "";
    var lastFwd = filePath.lastIndexOf("/");
    var lastBack = filePath.lastIndexOf("\\");
    var idx = Math.max(lastFwd, lastBack);
    var sep = idx < 0 ? "/" : (lastBack > lastFwd ? "\\" : "/");
    var dir = idx >= 0 ? filePath.slice(0, idx) : ".";
    var base = idx >= 0 ? filePath.slice(idx + 1) : filePath;
    var dot = base.lastIndexOf(".");
    var stem = dot > 0 ? base.slice(0, dot) : base;
    var suffix = ".ambix-export.json";
    if (kind === "markers_json") suffix = ".markers.json";
    else if (kind === "markers_md") suffix = ".markers.md";
    else if (kind === "track_csv") suffix = ".track.csv";
    else if (kind === "beam_wav") suffix = ".beam.wav";
    if (idx === 0 && sep === "/") return "/" + stem + suffix;
    return dir + sep + stem + suffix;
  }

  // Strip surrounding whitespace and one matching pair of double quotes (as
  // produced by Windows Explorer's "Copy as path").
  function cleanPastedPath(raw) {
    var s = String(raw == null ? "" : raw).trim();
    if (s.length >= 2 && s[0] === '"' && s[s.length - 1] === '"') {
      s = s.slice(1, -1).trim();
    }
    return s;
  }

  var DEFAULT_PREFS = {
    nudgeS: 2,
    specDoubleClickClearsSpan: false,
    defaultSpecMode: "60s"
  };

  function normalizePrefs(raw) {
    var src = (raw && typeof raw === "object") ? raw : {};
    var n = Number(src.nudgeS);
    if (!isFinite(n) || n < 0.1 || n > 60) n = DEFAULT_PREFS.nudgeS;
    n = Math.round(n * 10) / 10;
    var mode = src.defaultSpecMode;
    if (mode !== "off" && mode !== "15s" && mode !== "60s" && mode !== "5m" && mode !== "all") {
      mode = DEFAULT_PREFS.defaultSpecMode;
    }
    return {
      nudgeS: n,
      specDoubleClickClearsSpan: Boolean(src.specDoubleClickClearsSpan),
      defaultSpecMode: mode
    };
  }

  function formatStepSeconds(sec) {
    var n = Number(sec);
    if (!isFinite(n) || n <= 0) return "2s";
    var r = Math.round(n * 10) / 10;
    return (Math.abs(r - Math.round(r)) < 1e-6 ? String(Math.round(r)) : r.toFixed(1)) + "s";
  }

  // specBandHitTest returns "hi", "lo", or null if canvas y (py) is within
  // tolPx pixels of the upper (fHi) or lower (fLo) spectrogram filter line.
  function specBandHitTest(py, height, fLo, fHi, maxHz, tolPx) {
    if (!(height > 0) || !(maxHz > 0)) return null;
    var tol = tolPx > 0 ? tolPx : 7;
    var lo = Math.min(fLo, fHi);
    var hi = Math.max(fLo, fHi);
    var yHi = (1 - Math.max(0, Math.min(1, hi / maxHz))) * height;
    var yLo = (1 - Math.max(0, Math.min(1, lo / maxHz))) * height;
    var dHi = Math.abs(py - yHi);
    var dLo = Math.abs(py - yLo);
    if (dHi > tol && dLo > tol) return null;
    if (dHi <= tol && dLo <= tol) {
      if (Math.abs(dHi - dLo) < 0.5) return py <= (yHi + yLo) / 2 ? "hi" : "lo";
      return dHi < dLo ? "hi" : "lo";
    }
    return dHi <= tol ? "hi" : "lo";
  }

  // dragFilterBand computes updated [fLo, fHi] and active handle role ("hi" or "lo")
  // when dragging one filter line against the fixed anchorHz of the other line.
  // Crossing past anchorHz swaps the dragged line's role cleanly while preserving
  // a minimum separation of stepHz and clamping inside [minHz, maxHz].
  function dragFilterBand(activeHandle, py, height, anchorHz, minHz, maxHz, stepHz) {
    var step = stepHz > 0 ? stepHz : 50;
    var loBound = isFinite(minHz) ? minHz : 100;
    var hiBound = isFinite(maxHz) && maxHz > loBound + step ? maxHz : loBound + step;
    var anchor = Math.max(loBound, Math.min(hiBound, Math.round(anchorHz / step) * step));
    var v = height > 0 ? Math.max(0, Math.min(1, py / height)) : 0;
    var rawHz = (1 - v) * hiBound;
    var snapped = Math.max(loBound, Math.min(hiBound, Math.round(rawHz / step) * step));

    var handle = activeHandle === "lo" ? "lo" : "hi";
    var fLo, fHi;
    if (handle === "hi") {
      if (snapped < anchor) {
        handle = "lo";
        fHi = Math.max(loBound + step, anchor);
        fLo = Math.min(snapped, fHi - step);
      } else {
        fLo = Math.min(hiBound - step, anchor);
        fHi = Math.max(snapped, fLo + step);
      }
    } else {
      if (snapped > anchor) {
        handle = "hi";
        fLo = Math.min(hiBound - step, anchor);
        fHi = Math.max(snapped, fLo + step);
      } else {
        fHi = Math.max(loBound + step, anchor);
        fLo = Math.min(snapped, fHi - step);
      }
    }
    fLo = Math.max(loBound, Math.min(hiBound - step, fLo));
    fHi = Math.max(fLo + step, Math.min(hiBound, fHi));
    return { fLo: fLo, fHi: fHi, handle: handle };
  }

  function cloneSnapshot(snap) {
    if (!snap) return null;
    return {
      flo: snap.flo,
      fhi: snap.fhi,
      span: snap.span ? { t0: snap.span.t0, t1: snap.span.t1 } : null
    };
  }

  function snapshotsEqual(a, b) {
    if (!a || !b) return false;
    if (a.flo !== b.flo || a.fhi !== b.fhi) return false;
    if (!a.span && !b.span) return true;
    if (!a.span || !b.span) return false;
    return Math.abs(a.span.t0 - b.span.t0) < 1e-4 && Math.abs(a.span.t1 - b.span.t1) < 1e-4;
  }

  function createHistoryStack(maxLen) {
    var limit = maxLen > 0 ? maxLen : 50;
    var items = [];
    return {
      push: function (snap) {
        var copy = cloneSnapshot(snap);
        if (!copy) return false;
        if (items.length > 0 && snapshotsEqual(items[items.length - 1], copy)) {
          return false;
        }
        items.push(copy);
        if (items.length > limit) items.shift();
        return true;
      },
      pop: function () {
        return items.length > 0 ? items.pop() : null;
      },
      clear: function () {
        items.length = 0;
      },
      size: function () {
        return items.length;
      }
    };
  }

  return {
    wrapAz180: wrapAz180,
    applySwapAz: applySwapAz,
    compassBearing: compassBearing,
    cardinal16: cardinal16,
    parseHMS: parseHMS,
    formatHMS: formatHMS,
    computeTwoMarkerSync: computeTwoMarkerSync,
    specWindowForZoom: specWindowForZoom,
    specCoordsToTimeFreq: specCoordsToTimeFreq,
    parseExcludeBands: parseExcludeBands,
    suggestExportPath: suggestExportPath,
    cleanPastedPath: cleanPastedPath,
    DEFAULT_PREFS: DEFAULT_PREFS,
    normalizePrefs: normalizePrefs,
    formatStepSeconds: formatStepSeconds,
    specBandHitTest: specBandHitTest,
    dragFilterBand: dragFilterBand,
    createHistoryStack: createHistoryStack
  };
});
