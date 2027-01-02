(function (root) {
  "use strict";

  var MAX_PTS = 16000;
  var SPEC_COLS = 600; // 30 seconds at 20 fps
  var GAP_COLOR = "#2a2233"; // waterfall columns for which no frame was drawn

  // Build 256-entry RGB lookup matching internal/ambi/spec.go's dark-navy -> teal -> amber -> cream palette.
  var PALETTE = (function () {
    var stops = [
      [0.00, 10, 15, 22],
      [0.25, 16, 48, 78],
      [0.50, 32, 118, 148],
      [0.75, 232, 142, 30],
      [0.92, 255, 212, 92],
      [1.00, 255, 248, 220]
    ];
    var lut = new Uint8ClampedArray(256 * 3);
    for (var i = 0; i < 256; i++) {
      var u = i / 255;
      var s0 = stops[0], s1 = stops[stops.length - 1];
      for (var j = 0; j < stops.length - 1; j++) {
        if (u >= stops[j][0] && u <= stops[j + 1][0]) {
          s0 = stops[j];
          s1 = stops[j + 1];
          break;
        }
      }
      var span = Math.max(1e-6, s1[0] - s0[0]);
      var t = (u - s0[0]) / span;
      lut[i * 3 + 0] = Math.round(s0[1] + (s1[1] - s0[1]) * t);
      lut[i * 3 + 1] = Math.round(s0[2] + (s1[2] - s0[2]) * t);
      lut[i * 3 + 2] = Math.round(s0[3] + (s1[3] - s0[3]) * t);
    }
    return lut;
  })();

  function decodeBase64Bytes(b64) {
    if (!b64) return null;
    var bin = atob(b64);
    var out = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }

  function LiveAudioMonitor(onState) {
    this.onState = onState || function () {};
    this.active = false;
    this.ctx = null;
    this.abortCtl = null;
    this.nextTime = 0;
    this.sources = [];
  }

  LiveAudioMonitor.prototype.start = function () {
    var self = this;
    if (self.active) return;
    var AudioCtx = window.AudioContext || window.webkitAudioContext;
    if (!AudioCtx) {
      self.onState("error", "Web Audio API unavailable in this browser.");
      return;
    }
    if (!self.ctx) self.ctx = new AudioCtx();
    if (self.ctx.state === "suspended") self.ctx.resume();

    self.active = true;
    self.abortCtl = new AbortController();
    self.nextTime = 0;
    self.onState("connecting", "Connecting live audio monitor…");

    fetch("/api/live/audio", { signal: self.abortCtl.signal, cache: "no-store" })
      .then(function (resp) {
        if (!resp.ok || !resp.body) {
          throw new Error("HTTP " + resp.status);
        }
        var sr = parseInt(resp.headers.get("X-Sample-Rate") || "48000", 10) || 48000;
        var ch = parseInt(resp.headers.get("X-Channels") || "2", 10) || 2;
        var frameBytes = ch * 2; // s16le
        var reader = resp.body.getReader();
        var leftover = new Uint8Array(0);
        self.onState("playing", "Monitoring live (" + (sr / 1000).toFixed(1) + " kHz — use headphones)");

        function pump() {
          if (!self.active) return;
          reader.read().then(function (res) {
            if (!self.active || res.done) {
              if (self.active) self.stop("The live audio stream ended. Press Monitor to reconnect.", true);
              return;
            }
            var chunk = res.value;
            var merged;
            if (leftover.length > 0) {
              merged = new Uint8Array(leftover.length + chunk.length);
              merged.set(leftover, 0);
              merged.set(chunk, leftover.length);
            } else {
              merged = chunk;
            }
            var usable = merged.length - (merged.length % frameBytes);
            leftover = merged.slice(usable);
            if (usable > 0 && self.ctx) {
              var nFrames = usable / frameBytes;
              var ab = self.ctx.createBuffer(ch, nFrames, sr);
              var dv = new DataView(merged.buffer, merged.byteOffset, usable);
              var c0 = ab.getChannelData(0);
              var c1 = ch > 1 ? ab.getChannelData(1) : null;
              for (var i = 0; i < nFrames; i++) {
                var off = i * frameBytes;
                c0[i] = dv.getInt16(off, true) / 32768;
                if (c1) c1[i] = dv.getInt16(off + 2, true) / 32768;
              }
              var now = self.ctx.currentTime;
              // Keep jitter buffer tight (~110 ms), reset if stalled or drifted far ahead.
              if (self.nextTime > now + 0.45) {
                // Far ahead: drop what is queued, or the re-anchored audio
                // would play over it.
                while (self.sources.length > 0) {
                  try { self.sources.pop().stop(); } catch (_) {}
                }
                self.nextTime = now + 0.11;
              } else if (self.nextTime < now + 0.02) {
                self.nextTime = now + 0.11;
              }
              var src = self.ctx.createBufferSource();
              src.buffer = ab;
              src.connect(self.ctx.destination);
              src.onended = function () {
                var idx = self.sources.indexOf(src);
                if (idx >= 0) self.sources.splice(idx, 1);
              };
              self.sources.push(src);
              src.start(self.nextTime);
              self.nextTime += ab.duration;
            }
            pump();
          }).catch(function (err) {
            if (self.active && err && err.name !== "AbortError") {
              self.stop("Monitor stopped: " + err.message + ". Press Monitor to reconnect.", true);
            }
          });
        }
        pump();
      })
      .catch(function (err) {
        if (self.active && err && err.name !== "AbortError") {
          self.stop("Monitor could not start: " + err.message + ". Check that ambix live is running.", true);
        }
      });
  };

  LiveAudioMonitor.prototype.stop = function (msg, failed) {
    this.active = false;
    if (this.abortCtl) {
      try { this.abortCtl.abort(); } catch (_) {}
      this.abortCtl = null;
    }
    while (this.sources.length > 0) {
      var s = this.sources.pop();
      try { s.stop(); } catch (_) {}
    }
    this.nextTime = 0;
    this.onState(failed ? "error" : "off", msg || "");
  };

  LiveAudioMonitor.prototype.bufferedMs = function () {
    if (!this.active || !this.ctx) return 0;
    var queuedS = Math.max(0, this.nextTime - this.ctx.currentTime);
    var outS = (typeof this.ctx.outputLatency === "number" && this.ctx.outputLatency > 0)
      ? this.ctx.outputLatency
      : ((typeof this.ctx.baseLatency === "number" && this.ctx.baseLatency > 0) ? this.ctx.baseLatency : 0);
    return (queuedS + outS) * 1000;
  };

  function createLiveController(hooks) {
    var $ = function (id) { return document.getElementById(id); };
    var R7 = window.AmbixR7;

    var status = null;
    var es = null;
    var frozen = false;
    var active = false;
    var liveTimeS = 0;
    // How far behind NOW the playhead sits, in seconds. 0 follows the newest
    // frame; dragging the playhead left looks back through the buffered history.
    var viewAgoS = 0;
    // Whether the picture is current: "live", "stalled" (connected, but no
    // frames), "disconnected" (no connection to ambix) or "ended" (ambix says
    // capture stopped). Anything but "live" is shown, never left looking live.
    var link = "live";
    var linkMsg = "";
    var lastFrameAt = 0;
    var lastEvT = -1;    // ev.t of the newest frame, to notice a restarted session
    var lastColT = null; // ev.t of the newest waterfall column, to draw gaps
    var statusFetch = false;
    var gapCols = 0;     // waterfall columns drawn as "no data" so far
    var framesReceived = 0;
    var writeIdx = 0;
    var filledPts = 0;

    // Latency telemetry (ms).
    var hopMs = 50;
    var dspDelayMs = 0;
    var captureExtraMs = 0;
    var procMs = 0;
    var ipcMs = 0;
    var latencyMs = 0;
    var monitorLatencyMs = 0;
    var lastLatencyPaint = 0;

    // Fixed GPU-backed ring buffers (zero allocation per frame).
    var P = new Float32Array(MAX_PTS * 3);
    var T = new Float32Array(MAX_PTS);
    var F = new Float32Array(MAX_PTS);
    var L = new Float32Array(MAX_PTS);
    var S = new Float32Array(MAX_PTS);
    var D = new Float32Array(MAX_PTS);
    for (var i = 0; i < MAX_PTS; i++) T[i] = -9999;

    // Rolling spectrogram offscreen canvas.
    var specBins = 128;
    var maxHz = 12000;
    var wfCanvas = document.createElement("canvas");
    wfCanvas.width = SPEC_COLS;
    wfCanvas.height = specBins;
    var wfCtx = wfCanvas.getContext("2d");
    wfCtx.fillStyle = "#0a0f14";
    wfCtx.fillRect(0, 0, SPEC_COLS, specBins);
    var colImg = wfCtx.createImageData(1, specBins);
    var poolCanvas = null;

    // Peak hold for dominant bearing HUD (~0.7s hold so claps are readable).
    var domHold = null;
    // The dominant bearing of each recent frame, newest last, so a dragged-back
    // playhead can show the bearing of its own moment rather than of NOW.
    var domHist = [];
    var domHoldUntil = 0;
    var latestRMS = [-120, -120, -120, -120];
    var latestPeak = [-120, -120, -120, -120];

    function updateLatencyUI(force) {
      var el = $("liveLatency");
      if (!el) return;
      var nowMs = performance.now();
      if (!force && nowMs - lastLatencyPaint < 250) return;
      lastLatencyPaint = nowMs;

      var visBase = latencyMs > 0 ? latencyMs : dspDelayMs;
      if (visBase <= 0) {
        el.textContent = "~— ms";
        el.classList.remove("warn");
        return;
      }
      var visMs = Math.round(visBase);
      var monMs = Math.round(monitor.bufferedMs());
      monitorLatencyMs = monMs;
      el.textContent = monMs > 0
        ? ("~" + visMs + " ms · mon +" + monMs)
        : ("~" + visMs + " ms");
      el.classList.toggle("warn", visMs >= 450);

      var lines = [
        "Estimated input-to-screen delay: ~" + visMs + " ms",
        "• DSP analysis window + smoothing: " + Math.round(dspDelayMs) + " ms",
        "• Capture pipe burst: " + Math.round(captureExtraMs) + " ms",
        "• Server + browser SSE: " + Math.round(procMs + ipcMs) + " ms",
        "• Plus ~20–50 ms USB / OS audio input buffer"
      ];
      if (monMs > 0) {
        lines.push("• Headphone monitor adds ~" + monMs + " ms WebAudio jitter buffer");
      }
      el.title = lines.join("\n");
    }

    var monitor = new LiveAudioMonitor(function (state, msg) {
      var btn = $("liveMonBtn");
      if (btn) {
        var on = state === "playing" || state === "connecting";
        btn.setAttribute("aria-pressed", on ? "true" : "false");
        btn.textContent = on ? "Monitoring (Mute)" : "Monitor (headphones)";
      }
      var el = $("audState");
      if (el) {
        if (!msg) {
          el.className = "";
          el.textContent = "";
        } else {
          el.className = state === "error" ? "err" : "info";
          el.textContent = msg;
        }
      }
      updateLatencyUI(true);
    });

    function clearBuffers() {
      writeIdx = 0;
      filledPts = 0;
      for (var k = 0; k < MAX_PTS; k++) T[k] = -9999;
      hooks.markPointsUpdated();
      wfCtx.fillStyle = "#0a0f14";
      wfCtx.fillRect(0, 0, SPEC_COLS, specBins);
      domHold = null;
      domHoldUntil = 0;
      domHist.length = 0;
      lastColT = null;
      updateDomHUD();
      drawWaterfall();
    }

    function pushPoint(pt, tSec) {
      var idx = writeIdx;
      P[idx * 3 + 0] = pt[0];
      P[idx * 3 + 1] = pt[1];
      P[idx * 3 + 2] = pt[2];
      T[idx] = tSec;
      F[idx] = pt[3];
      L[idx] = pt[4];
      S[idx] = pt[5];
      D[idx] = pt[6];
      writeIdx = (writeIdx + 1) % MAX_PTS;
      if (filledPts < MAX_PTS) filledPts++;
    }

    function appendSpecColumn(bytes) {
      if (!bytes || bytes.length === 0) return;
      if (bytes.length !== specBins) {
        specBins = bytes.length;
        wfCanvas.height = specBins;
        wfCtx.fillStyle = "#0a0f14";
        wfCtx.fillRect(0, 0, SPEC_COLS, specBins);
        colImg = wfCtx.createImageData(1, specBins);
      }
      // Shift left by 1 px and stamp newest column at right edge.
      wfCtx.drawImage(wfCanvas, 1, 0, SPEC_COLS - 1, specBins, 0, 0, SPEC_COLS - 1, specBins);
      var d = colImg.data;
      for (var y = 0; y < specBins; y++) {
        var v = bytes[y];
        d[y * 4 + 0] = PALETTE[v * 3 + 0];
        d[y * 4 + 1] = PALETTE[v * 3 + 1];
        d[y * 4 + 2] = PALETTE[v * 3 + 2];
        d[y * 4 + 3] = 255;
      }
      wfCtx.putImageData(colImg, SPEC_COLS - 1, 0);
    }

    // appendGap scrolls the waterfall by n columns of a flat "no data" colour,
    // so time on the strip stays true when frames were not drawn: while
    // frozen, while disconnected, or when the server dropped them.
    function appendGap(n) {
      n = Math.min(n, SPEC_COLS);
      gapCols += n;
      if (n < SPEC_COLS) {
        wfCtx.drawImage(wfCanvas, n, 0, SPEC_COLS - n, specBins, 0, 0, SPEC_COLS - n, specBins);
      }
      wfCtx.fillStyle = GAP_COLOR;
      wfCtx.fillRect(SPEC_COLS - n, 0, n, specBins);
    }

    function specWindowSec() {
      return Math.max(1, SPEC_COLS * (hopMs / 1000));
    }

    // stripGeometry gives the NOW edge and the playhead position in CSS pixels
    // for a strip cssW wide; drawWaterfall uses the same proportions.
    function stripGeometry(cssW) {
      var gutterW = Math.min(Math.round(cssW * 0.16), 74);
      var xNow = Math.max(40, cssW - gutterW);
      var win = specWindowSec();
      var xPlay = xNow * (1 - viewAgoS / win);
      var winS = hooks.getWin ? Math.max(0.1, hooks.getWin()) : 3.0;
      return { xNow: xNow, xPlay: xPlay, xTrail: Math.max(0, xPlay - xNow * Math.min(1, winS / win)) };
    }

    // setTrailX sets the trail length so that its tail sits at CSS pixel px:
    // the length is the time between that point and the playhead.
    function setTrailX(px, cssW) {
      var g = stripGeometry(cssW);
      var sec = (g.xPlay - px) / g.xNow * specWindowSec();
      hooks.setTrailSeconds(Math.max(1, Math.min(specWindowSec(), sec)));
      drawWaterfall();
    }

    // setPlayheadX moves the playhead to CSS pixel px. At or right of the NOW
    // edge it snaps back to following the newest frame.
    function setPlayheadX(px, cssW) {
      var g = stripGeometry(cssW);
      var win = specWindowSec();
      if (px >= g.xNow - 4) viewAgoS = 0;
      else viewAgoS = Math.max(0, Math.min(win, (1 - px / g.xNow) * win));
      hooks.setLiveNow(liveTimeS - viewAgoS);
      updateDomHUD();
      drawWaterfall();
    }

    // domAtPlayhead returns the strongest dominant bearing in the 0.7 s up to
    // the playhead's moment, matching how long the live readout holds a peak.
    function domAtPlayhead() {
      var tView = liveTimeS - viewAgoS;
      var best = null;
      for (var i = domHist.length - 1; i >= 0; i--) {
        var h = domHist[i];
        if (h.t > tView) continue;
        if (h.t < tView - 0.7) break;
        if (!best || h.dom.level_db > best.level_db) best = h.dom;
      }
      return best;
    }

    function drawWaterfall() {
      var c = $("specStrip");
      if (!c) return;
      var dpr = Math.min(2, window.devicePixelRatio || 1);
      var w = Math.max(10, Math.round(c.clientWidth * dpr));
      var h = Math.max(10, Math.round(c.clientHeight * dpr));
      if (c.width !== w || c.height !== h) {
        c.width = w;
        c.height = h;
      }
      var x = c.getContext("2d");
      // This function draws in device pixels. File mode's drawSpecStrip shares
      // this canvas and leaves a devicePixelRatio scale on its context, which on
      // a retina screen drew the waterfall at double size and pushed the NOW
      // gutter and trail pill off the right edge.
      x.setTransform(1, 0, 0, 1, 0, 0);
      x.imageSmoothingEnabled = false;
      x.fillStyle = "#0a0f14";
      x.fillRect(0, 0, w, h);

      // Reserve a clean right-hand gutter so the NOW playhead stands clearly inside the strip.
      var gutterW = Math.min(Math.round(w * 0.16), Math.round(74 * dpr));
      var xNow = Math.max(40 * dpr, w - gutterW);

      if (h < specBins) {
        // Fewer pixels than frequency rows: average rows down first, or
        // nearest-neighbour scaling skips some and a narrow tone can vanish.
        if (!poolCanvas) poolCanvas = document.createElement("canvas");
        if (poolCanvas.width !== SPEC_COLS || poolCanvas.height !== h) {
          poolCanvas.width = SPEC_COLS;
          poolCanvas.height = h;
        }
        var pc = poolCanvas.getContext("2d");
        pc.imageSmoothingEnabled = true;
        pc.imageSmoothingQuality = "high";
        pc.drawImage(wfCanvas, 0, 0, SPEC_COLS, specBins, 0, 0, SPEC_COLS, h);
        x.drawImage(poolCanvas, 0, 0, SPEC_COLS, h, 0, 0, xNow, h);
      } else {
        x.drawImage(wfCanvas, 0, 0, SPEC_COLS, specBins, 0, 0, xNow, h);
      }

      // Dark instrument gutter to the right of the playhead.
      x.fillStyle = "#0d161f";
      x.fillRect(xNow, 0, w - xNow, h);

      var specWindowS = specWindowSec();
      var winS = hooks.getWin ? Math.max(0.1, hooks.getWin()) : 3.0;
      var trailFrac = Math.max(0, Math.min(1, winS / specWindowS));
      // The playhead sits at NOW unless it has been dragged back.
      var xPlay = Math.round(xNow * (1 - viewAgoS / specWindowS));
      var xTrail = Math.max(0, xPlay - xNow * trailFrac);
      // Green while live, amber while frozen, grey when the picture is not current.
      var down = link !== "live";
      var rgb = down ? "132,151,166" : (frozen ? "255,207,92" : "92,224,158");
      var accent = "rgb(" + rgb + ")";
      var accentSoft = "rgba(" + rgb + ",0.07)";
      var accentLine = "rgba(" + rgb + ",0.50)";
      var accentBar = "rgba(" + rgb + ",0.55)";

      // Draw active pitch filter lines (same cyan guide as file mode) across waterfall [0..xNow].
      var flo = hooks.getFlo();
      var fhi = hooks.getFhi();
      var yHi = (1 - Math.max(0, Math.min(1, fhi / maxHz))) * h;
      var yLo = (1 - Math.max(0, Math.min(1, flo / maxHz))) * h;
      x.fillStyle = "rgba(8,14,20,0.52)";
      if (yHi > 0) x.fillRect(0, 0, xNow, yHi);
      if (yLo < h) x.fillRect(0, yLo, xNow, h - yLo);
      x.strokeStyle = "rgba(53,208,255,0.85)";
      x.lineWidth = Math.max(1.5, dpr);
      x.beginPath();
      x.moveTo(0, yHi); x.lineTo(xNow, yHi);
      x.moveTo(0, yLo); x.lineTo(xNow, yLo);
      x.stroke();

      // Highlight the active 3D trail window [xTrail .. xNow] with tint, top bar, and dashed tail line.
      x.fillStyle = accentSoft;
      x.fillRect(xTrail, 0, xPlay - xTrail, h);
      x.fillStyle = accentBar;
      x.fillRect(xTrail, 0, xPlay - xTrail, Math.max(2, Math.round(2 * dpr)));
      // Anything right of a dragged-back playhead is newer than the 3D view shows.
      if (xPlay < xNow) {
        x.fillStyle = "rgba(8,14,20,0.40)";
        x.fillRect(xPlay, 0, xNow - xPlay, h);
      }
      if (xTrail > 4 * dpr && xTrail < xPlay - 4 * dpr) {
        x.save();
        x.strokeStyle = accentLine;
        x.lineWidth = Math.max(1.5, Math.round(1.6 * dpr));
        x.setLineDash([4 * dpr, 3 * dpr]);
        x.beginPath();
        x.moveTo(xTrail, 0);
        x.lineTo(xTrail, h);
        x.stroke();
        x.restore();
      }

      // Bottom time-ago axis scrim and ticks (-30s ... -5s ... 0s) across [0..xNow].
      var axisH = Math.round(15 * dpr);
      x.fillStyle = "rgba(8,13,18,0.80)";
      x.fillRect(0, h - axisH, w, axisH);
      var monoFont = Math.round(9.5 * dpr) + "px ui-monospace, Menlo, Consolas, monospace";
      x.font = monoFont;
      x.textBaseline = "bottom";

      var stepS = xNow >= 580 * dpr ? 5 : 10;
      x.strokeStyle = "rgba(132,151,166,0.45)";
      x.lineWidth = Math.max(1, dpr);
      x.fillStyle = "rgba(195,210,220,0.80)";
      for (var ago = stepS; ago < specWindowS - 0.5; ago += stepS) {
        var tx = Math.round(xNow * (1 - ago / specWindowS)) + 0.5;
        x.beginPath();
        x.moveTo(tx, h - axisH);
        x.lineTo(tx, h - axisH + 3.5 * dpr);
        x.stroke();
        if (tx > 36 * dpr && tx < xNow - 24 * dpr) {
          x.textAlign = "center";
          x.fillText("-" + ago + "s", tx, h - 2 * dpr);
        }
      }
      x.textAlign = "left";
      x.fillText("-" + Math.round(specWindowS) + "s", 6 * dpr, h - 2 * dpr);

      // Always-visible 3D trail pill: inside [xTrail..xNow] when wide enough, else just left of xTrail.
      x.font = "600 " + Math.round(9.5 * dpr) + "px ui-monospace, Menlo, Consolas, monospace";
      var trailBandW = xPlay - xTrail;
      var trailBase = (winS < 10 ? winS.toFixed(1) : Math.round(winS)) + "s trail";
      var inside = trailBandW >= x.measureText(trailBase).width + 18 * dpr;
      var trailLbl = inside ? trailBase : (trailBase + " ▸");
      var pillPadX = 5 * dpr;
      var tBoxW = Math.round(x.measureText(trailLbl).width + pillPadX * 2);
      var tBoxH = Math.round(15 * dpr);
      var tBoxY = Math.round(6 * dpr);
      var tBoxX = inside
        ? Math.round(xTrail + (trailBandW - tBoxW) * 0.5)
        : Math.round(Math.max(48 * dpr, xTrail - tBoxW - 6 * dpr));
      if (tBoxX + tBoxW < xNow - 4 * dpr) {
        x.fillStyle = "rgba(10,18,24,0.70)";
        x.fillRect(tBoxX, tBoxY, tBoxW, tBoxH);
        x.strokeStyle = accentLine;
        x.lineWidth = Math.max(1, dpr);
        x.strokeRect(tBoxX + 0.5, tBoxY + 0.5, tBoxW - 1, tBoxH - 1);
        x.fillStyle = down ? "rgba(223,232,238,0.85)" : (frozen ? "rgba(255,243,209,0.85)" : "rgba(200,255,227,0.85)");
        x.textAlign = "left";
        x.textBaseline = "middle";
        x.fillText(trailLbl, tBoxX + pillPadX, tBoxY + tBoxH * 0.5 + 0.5 * dpr);
      }

      // Playhead: a thin line the spectrogram still shows through, with solid
      // carets top and bottom so it is easy to find and grab.
      x.fillStyle = "rgba(" + rgb + ",0.10)";
      x.fillRect(xPlay - 4 * dpr, 0, 8 * dpr, h);
      x.strokeStyle = accentBar;
      x.lineWidth = 2 * dpr;
      x.beginPath();
      x.moveTo(xPlay, 0);
      x.lineTo(xPlay, h);
      x.stroke();
      x.strokeStyle = "rgba(255,255,255,0.45)";
      x.lineWidth = Math.max(1, dpr);
      x.beginPath();
      x.moveTo(xPlay, 0);
      x.lineTo(xPlay, h);
      x.stroke();

      // Top and bottom playhead carets.
      x.fillStyle = accent;
      x.beginPath();
      x.moveTo(xPlay - 6 * dpr, 0);
      x.lineTo(xPlay + 6 * dpr, 0);
      x.lineTo(xPlay, 7 * dpr);
      x.closePath();
      x.fill();
      x.beginPath();
      x.moveTo(xPlay - 5 * dpr, h);
      x.lineTo(xPlay + 5 * dpr, h);
      x.lineTo(xPlay, h - 6 * dpr);
      x.closePath();
      x.fill();

      // The box being dragged to set the pitch filter (CSS pixels from the page).
      var box = hooks.getDragBox ? hooks.getDragBox() : null;
      if (box) {
        var bx = Math.min(box.x0, box.x1) * dpr;
        var by = Math.min(box.y0, box.y1) * dpr;
        var bw = Math.abs(box.x1 - box.x0) * dpr;
        var bh = Math.abs(box.y1 - box.y0) * dpr;
        x.fillStyle = "rgba(53,208,255,0.12)";
        x.fillRect(bx, by, bw, bh);
        x.strokeStyle = "rgba(53,208,255,0.9)";
        x.lineWidth = Math.max(1, dpr);
        x.strokeRect(bx + 0.5, by + 0.5, bw, bh);
      }

      // Right gutter readout: "◄ ● NOW" (or "FROZEN") + "← older" cue + "0s" axis anchor.
      var gMidX = xNow + (w - xNow) * 0.5;
      var gMidY = (h - axisH) * 0.44;
      x.fillStyle = accent;
      x.beginPath();
      x.arc(xNow + 11 * dpr, gMidY, 3.2 * dpr, 0, Math.PI * 2);
      x.fill();
      x.fillStyle = down ? "#dfe8ee" : (frozen ? "#fff3d1" : "#e8fff3");
      x.font = "700 " + Math.round(10.5 * dpr) + "px ui-monospace, Menlo, Consolas, monospace";
      x.textAlign = "left";
      x.textBaseline = "middle";
      var LINK_LABEL = { stalled: "STALLED", disconnected: "NO LINK", ended: "STOPPED" };
      var nowLbl = down ? LINK_LABEL[link] : (viewAgoS > 0 ? ("-" + viewAgoS.toFixed(1) + "s") : (frozen ? "PAUSED" : "NOW"));
      x.fillText(nowLbl, xNow + 18 * dpr, gMidY + 0.5 * dpr);

      x.font = Math.round(9 * dpr) + "px ui-monospace, Menlo, Consolas, monospace";
      x.fillStyle = "rgba(195,210,220,0.72)";
      x.textAlign = "center";
      x.textBaseline = "middle";
      // With the playhead back, the headphone monitor is still the present.
      x.fillText(viewAgoS > 0 && monitor.active ? "audio: live" : "← older", gMidX, gMidY + 15 * dpr);

      x.font = "600 " + Math.round(9.5 * dpr) + "px ui-monospace, Menlo, Consolas, monospace";
      x.fillStyle = accent;
      x.textAlign = "center";
      x.textBaseline = "bottom";
      x.fillText(frozen ? "PAUSED" : "0s", gMidX, h - 2 * dpr);

      // Left-edge frequency labels with subtle backing for legibility.
      x.font = monoFont;
      x.textAlign = "left";
      x.textBaseline = "top";
      var hiLbl = Math.round(maxHz / 1000) + " kHz";
      var midLbl = Math.round(maxHz / 2000) + " kHz";
      x.fillStyle = "rgba(10,15,20,0.72)";
      x.fillRect(4 * dpr, 3 * dpr, x.measureText(hiLbl).width + 6 * dpr, 13 * dpr);
      x.fillRect(4 * dpr, (h - axisH) * 0.5 - 6 * dpr, x.measureText(midLbl).width + 6 * dpr, 13 * dpr);
      x.fillStyle = "rgba(223,232,238,0.88)";
      x.fillText(hiLbl, 7 * dpr, 5 * dpr);
      x.fillText(midLbl, 7 * dpr, (h - axisH) * 0.5 - 4 * dpr);
    }

    function updateMetersUI(rms, peak) {
      latestRMS = rms || latestRMS;
      latestPeak = peak || latestPeak;
      var tracks = (status && status.tracks && status.tracks.length === 4)
        ? status.tracks
        : ["CH1", "CH2", "CH3", "CH4"];
      for (var ch = 0; ch < 4; ch++) {
        var lbl = $("liveChLbl" + ch);
        if (lbl) lbl.textContent = tracks[ch];
        var pDB = latestPeak[ch];
        var rDB = latestRMS[ch];
        var pct = Math.max(0, Math.min(100, ((rDB + 66) / 66) * 100));
        var bar = $("liveChBar" + ch);
        if (bar) {
          bar.style.width = pct.toFixed(1) + "%";
          if (pDB >= -1.0) bar.style.background = "#ff5566";
          else if (pDB >= -12.0) bar.style.background = "#ffb000";
          else bar.style.background = "#5ce09e";
        }
        var val = $("liveChVal" + ch);
        if (val) {
          val.textContent = (pDB <= -90 ? "-∞" : pDB.toFixed(0)) + " dB";
          val.style.color = pDB >= -1.0 ? "#ff6b7a" : "";
        }
      }
    }

    function updateDomHUD() {
      var el = $("liveDom");
      if (!el) return;
      // Dragged back, the readout describes the playhead's moment and says so.
      if (link !== "live") {
        el.textContent = "";
        var off = document.createElement("span");
        off.style.color = "var(--dim)";
        off.textContent = "No live signal";
        el.appendChild(off);
        return;
      }
      var back = viewAgoS > 0;
      var dom = back ? domAtPlayhead() : ((domHold && performance.now() <= domHoldUntil) ? domHold : null);
      var when = back ? (viewAgoS.toFixed(1) + " s ago · ") : "";
      if (!dom) {
        el.textContent = "";
        var idle = document.createElement("span");
        idle.style.color = "var(--dim)";
        idle.textContent = back ? (when + "nothing stood out") : "Listening… clap or speak near the mic";
        el.appendChild(idle);
        return;
      }
      var effAz = R7.applySwapAz(dom.az, hooks.isSwapped());
      var azTxt = (effAz >= 0 ? "+" : "") + effAz.toFixed(0) + "°";
      var side = Math.abs(effAz) < 15 ? "FRONT" : (Math.abs(effAz) > 165 ? "BACK" : (effAz > 0 ? "LEFT" : "RIGHT"));
      var elTxt = (dom.el >= 0 ? "+" : "") + dom.el.toFixed(0) + "°";
      var fTxt = dom.freq >= 1000 ? (dom.freq / 1000).toFixed(2) + " kHz" : Math.round(dom.freq) + " Hz";
      el.textContent = when + side + " · Az " + azTxt + " · El " + elTxt + " · " + fTxt + " · dir " + dom.direct.toFixed(2);
    }

    function formatMMSS(sec) {
      var s = Math.max(0, Math.floor(sec || 0));
      var m = Math.floor(s / 60);
      var r = s % 60;
      return (m < 10 ? "0" : "") + m + ":" + (r < 10 ? "0" : "") + r;
    }

    function updateStatusUI(st) {
      status = st;
      maxHz = st.max_hz || 12000;
      if (typeof st.hop_ms === "number" && st.hop_ms > 0) hopMs = st.hop_ms;
      if (typeof st.dsp_delay_ms === "number" && st.dsp_delay_ms > 0) dspDelayMs = st.dsp_delay_ms;
      $("fileMeta").textContent = "LIVE · " + (st.device || "USB Mic") + " · " +
        ((st.sample_rate || 44100) / 1000).toFixed(1) + " kHz · " + (st.layout_id || "h3vr-a-upright");
      var sel = $("liveLayout");
      if (sel && st.layout_id) sel.value = st.layout_id;
      var recBtn = $("liveRecBtn");
      var recMsg = $("liveRecMsg");
      if (recBtn) {
        var on = Boolean(st.recording && st.recording.active);
        recBtn.setAttribute("aria-pressed", on ? "true" : "false");
        recBtn.textContent = on ? ("Stop REC " + formatMMSS(st.recording.seconds)) : "Record WAV";
      }
      if (recMsg) {
        if (st.recording && st.recording.error) {
          recMsg.className = "miniMsg err";
          recMsg.textContent = "Record error: " + st.recording.error;
        } else if (st.recording && st.recording.active) {
          recMsg.className = "miniMsg info";
          recMsg.textContent = "Recording 4ch 24-bit WAV -> " + st.recording.path;
        } else if (st.recording && st.recording.last_path) {
          recMsg.className = "miniMsg ok";
          recMsg.textContent = "Saved " + st.recording.last_path + " (" +
            (st.recording.last_bytes / (1024 * 1024)).toFixed(2) + " MB)";
        } else {
          recMsg.className = "miniMsg";
          recMsg.textContent = "";
        }
      }
      if (st.ended) setLink("ended", st.error || "Live capture stopped. Run 'ambix live' again.");
      applyServerGates(st);
      renderAlert();
      updateLatencyUI(true);
      updateMetersUI(latestRMS, latestPeak);
    }

    // renderAlert shows the most serious thing the user should know: a broken
    // link first, then whatever the server is warning about.
    function renderAlert() {
      if (link !== "live") hooks.showStatus("error", linkMsg);
      else if (status && status.error) hooks.showStatus("error", status.error);
      else hooks.showStatus("ready", "");
    }

    // setLink changes whether the picture is current and makes the page say so.
    function setLink(next, msg) {
      if (link === "ended" && next !== "ended") return; // ended is final for this session
      if (link === next && linkMsg === (msg || "")) return;
      link = next;
      linkMsg = msg || "";
      var badge = $("liveBadgeTxt");
      var BADGE = { live: "LIVE INPUT", stalled: "STALLED", disconnected: "DISCONNECTED", ended: "STOPPED" };
      if (badge) badge.textContent = BADGE[next];
      if ($("liveBar")) $("liveBar").classList.toggle("down", next !== "live");
      if (next !== "live") {
        // Readouts that would otherwise keep their last value and look current.
        domHold = null;
        latestRMS = [-120, -120, -120, -120];
        latestPeak = [-120, -120, -120, -120];
        updateMetersUI(latestRMS, latestPeak);
      }
      renderAlert();
      updateDomHUD();
      drawWaterfall();
    }

    // applyServerGates stops the sliders promising more than the server sends:
    // live analysis discards points below these floors before the page sees them.
    function applyServerGates(st) {
      var gates = [["minSnr", st.snr_db], ["minDir", st.min_direct], ["flo", st.min_hz], ["fhi", st.min_hz]];
      var changed = false;
      for (var i = 0; i < gates.length; i++) {
        var el = $(gates[i][0]), floor = gates[i][1];
        if (!el || typeof floor !== "number" || !(floor > 0)) continue;
        if (+el.min !== floor) { el.min = String(floor); changed = true; }
        if (+el.value < floor) { el.value = String(floor); changed = true; }
      }
      if (changed && hooks.syncFilters) hooks.syncFilters();
    }

    function refreshStatus() {
      if (statusFetch) return;
      statusFetch = true;
      fetch("/api/live/status", { cache: "no-store" })
        .then(function (r) { return r.json(); })
        .then(function (st) { if (st && st.active) updateStatusUI(st); })
        .catch(function () {})
        .then(function () { statusFetch = false; });
    }

    function pushConfig(patch) {
      if (!active) return;
      fetch("/api/live/config", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(patch)
      })
        .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
        .then(function (res) {
          if (res.ok) updateStatusUI(res.body);
          else hooks.showStatus("error", "ambix refused a live setting: " + (res.body.error || "unknown error"));
        })
        .catch(function () {
          setLink("disconnected", "A setting could not be sent: ambix is not answering. Check that 'ambix live' is still running.");
        });
    }

    // nudgePlayhead moves the playhead by sec (negative looks further back).
    function nudgePlayhead(sec) {
      viewAgoS = Math.max(0, Math.min(specWindowSec(), viewAgoS - sec));
      hooks.setLiveNow(liveTimeS - viewAgoS);
      updateDomHUD();
      drawWaterfall();
    }

    function bindControls() {
      var layoutSel = $("liveLayout");
      if (layoutSel) {
        layoutSel.onchange = function () {
          clearBuffers();
          pushConfig({ layout_id: this.value });
        };
      }
      var monBtn = $("liveMonBtn");
      if (monBtn) {
        monBtn.onclick = function () {
          if (monitor.active) monitor.stop("");
          else monitor.start();
        };
      }
      var freezeBtn = $("liveFreezeBtn");
      if (freezeBtn) {
        freezeBtn.onclick = function () {
          frozen = !frozen;
          this.setAttribute("aria-pressed", frozen ? "true" : "false");
          this.textContent = frozen ? "Resume" : "Freeze";
          drawWaterfall();
        };
      }
      var clearBtn = $("liveClearBtn");
      if (clearBtn) {
        clearBtn.onclick = clearBuffers;
      }
      var recBtn = $("liveRecBtn");
      if (recBtn) {
        recBtn.onclick = function () {
          var isRec = Boolean(status && status.recording && status.recording.active);
          fetch("/api/live/record", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ action: isRec ? "stop" : "start" })
          })
            .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
            .then(function (res) {
              if (res.ok) updateStatusUI(res.body);
              else {
                var recMsg = $("liveRecMsg");
                if (recMsg) {
                  recMsg.className = "miniMsg err";
                  recMsg.textContent = res.body.error || "Record action failed.";
                }
              }
            })
            .catch(function () {
              var recMsg = $("liveRecMsg");
              if (recMsg) {
                recMsg.className = "miniMsg err";
                recMsg.textContent = "Record did not reach ambix. Check that 'ambix live' is still running.";
              }
            });
        };
      }
    }

    function start(initialStatus) {
      active = true;
      status = initialStatus;
      maxHz = initialStatus.max_hz || 12000;
      specBins = initialStatus.spec_bins || 128;
      if (typeof initialStatus.hop_ms === "number" && initialStatus.hop_ms > 0) hopMs = initialStatus.hop_ms;
      if (typeof initialStatus.dsp_delay_ms === "number" && initialStatus.dsp_delay_ms > 0) dspDelayMs = initialStatus.dsp_delay_ms;
      wfCanvas.height = specBins;
      colImg = wfCtx.createImageData(1, specBins);

      document.body.classList.add("live-mode");
      // File mode's "spectrogram off" preference must not hide the live waterfall.
      if ($("specWrap")) $("specWrap").classList.remove("hidden");
      // The band-pass option is a file-mode feature; live audio has no such filter.
      var matchRow = $("audMatchPitch") ? $("audMatchPitch").closest("label") : null;
      if (matchRow) matchRow.style.display = "none";
      if ($("liveBar")) $("liveBar").hidden = false;
      if ($("tools")) $("tools").style.display = "none";
      if ($("strip")) $("strip").style.display = "none";
      if ($("marks")) $("marks").style.display = "none";
      if ($("bar")) $("bar").style.display = "none";
      if ($("specHead")) $("specHead").style.display = "none";
      var details = document.querySelector("#side details");
      if (details) details.style.display = "none";

      // Tune default sliders for crisp indoor live responsiveness.
      if ($("flo")) $("flo").value = "300";
      if ($("fhi")) $("fhi").value = String(Math.min(6000, Math.round(maxHz)));
      if ($("minSnr")) $("minSnr").value = "4";
      if ($("minDir")) $("minDir").value = "0.45";

      hooks.bindLiveBuffers(MAX_PTS, P, T, F, L, S, D);
      hooks.setLiveTrailDefault(3.0);
      bindControls();
      updateStatusUI(initialStatus);
      updateDomHUD();
      drawWaterfall();

      if (es) es.close();
      es = new EventSource("/api/live/events");
      lastFrameAt = performance.now();
      es.onopen = function () {
        // A fresh connection, perhaps to a restarted ambix: make its listening
        // settings match what this page shows.
        if (hooks.pushListenConfig) hooks.pushListenConfig();
      };
      es.onerror = function () {
        if (es.readyState === 2) {
          setLink("disconnected", "The connection to ambix closed. Check that 'ambix live' is running, then reload this page.");
        } else {
          setLink("disconnected", "Lost the connection to ambix; trying again. If 'ambix live' was stopped, start it and reload this page.");
        }
      };
      setInterval(function () {
        if (link === "ended" || es.readyState !== 1) return;
        var quietS = (performance.now() - lastFrameAt) / 1000;
        if (quietS > 1.5) setLink("stalled", "No frames from ambix for " + quietS.toFixed(0) + " s. The picture below is not current.");
      }, 500);
      es.addEventListener("status", function (e) {
        try {
          updateStatusUI(JSON.parse(e.data));
        } catch (_) {}
      });
      es.addEventListener("frame", function (e) {
        var ev;
        try { ev = JSON.parse(e.data); } catch (_) { return; }
        framesReceived++;
        lastFrameAt = performance.now();
        setLink("live", "");
        if (lastEvT >= 0 && ev.t < lastEvT - 1) {
          // Time went backwards: ambix was restarted. The old session's dots
          // must not come back to life on the new session's clock.
          clearBuffers();
          viewAgoS = 0;
        }
        lastEvT = ev.t;
        if (status && status.recording && status.recording.active && !ev.rec_active) refreshStatus();
        if (hooks.setAppliedGain && typeof ev.applied_gain_db === "number") hooks.setAppliedGain(ev.applied_gain_db);
        if (typeof ev.dsp_delay_ms === "number" && ev.dsp_delay_ms > 0) dspDelayMs = ev.dsp_delay_ms;
        if (typeof ev.capture_extra_ms === "number" && ev.capture_extra_ms >= 0) captureExtraMs = ev.capture_extra_ms;
        if (typeof ev.proc_ms === "number" && ev.proc_ms >= 0) procMs = ev.proc_ms;
        if (typeof ev.emitted_ms === "number" && ev.emitted_ms > 0) {
          var rawIpc = Math.max(0, Math.min(2000, Date.now() - ev.emitted_ms));
          ipcMs = framesReceived <= 1 ? rawIpc : (ipcMs * 0.8 + rawIpc * 0.2);
        }
        latencyMs = dspDelayMs + captureExtraMs + procMs + ipcMs;
        updateLatencyUI(false);
        updateMetersUI(ev.rms_db, ev.peak_db);
        if (ev.rec_active && $("liveRecBtn")) {
          $("liveRecBtn").textContent = "Stop REC " + formatMMSS(ev.rec_seconds);
        }
        if ($("liveClock")) {
          $("liveClock").textContent = formatMMSS(ev.t);
        }
        if (typeof ev.applied_gain_db === "number" && $("audGainv")) {
          $("audGainv").textContent = "Gain: " + (ev.applied_gain_db >= 0 ? "+" : "") + ev.applied_gain_db.toFixed(1) + " dB";
        }
        if (frozen) return;

        liveTimeS = ev.t;
        if (ev.pts && ev.pts.length > 0) {
          for (var j = 0; j < ev.pts.length; j++) {
            pushPoint(ev.pts[j], ev.t);
          }
          hooks.markPointsUpdated();
        }
        if (ev.dom) {
          domHist.push({ t: ev.t, dom: ev.dom });
          if (domHist.length > SPEC_COLS) domHist.shift();
          var nowMs = performance.now();
          if (!domHold || nowMs > domHoldUntil || ev.dom.level_db >= domHold.level_db - 3) {
            domHold = ev.dom;
            domHoldUntil = nowMs + 700;
          }
        }
        updateDomHUD();
        hooks.setLiveNow(liveTimeS - viewAgoS);

        var col = decodeBase64Bytes(ev.spec);
        if (col) {
          if (lastColT !== null) {
            var missed = Math.round((ev.t - lastColT) / (hopMs / 1000)) - 1;
            if (missed > 0) appendGap(missed);
          }
          lastColT = ev.t;
          appendSpecColumn(col);
          drawWaterfall();
        }
      });
    }

    return {
      start: start,
      isActive: function () { return active; },
      pushConfig: pushConfig,
      drawWaterfall: drawWaterfall,
      stripGeometry: stripGeometry,
      setPlayheadX: setPlayheadX,
      setTrailX: setTrailX,
      nudgePlayhead: nudgePlayhead,
      updateDomHUD: updateDomHUD,
      state: function () {
        return {
          active: active,
          frozen: frozen,
          link: link,
          gapCols: gapCols,
          viewAgoS: viewAgoS,
          domText: $("liveDom") ? $("liveDom").textContent : "",
          framesReceived: framesReceived,
          pointsFilled: filledPts,
          liveTimeS: liveTimeS,
          latencyMs: Math.round(latencyMs),
          dspDelayMs: Math.round(dspDelayMs),
          captureExtraMs: Math.round(captureExtraMs),
          monitorLatencyMs: Math.round(monitorLatencyMs),
          monitoring: monitor.active,
          device: status ? status.device : null,
          layoutID: status ? status.layout_id : null,
          sampleRate: status ? status.sample_rate : null,
          recording: status ? Boolean(status.recording && status.recording.active) : false
        };
      }
    };
  }

  root.AmbixLive = { create: createLiveController };
})(typeof self !== "undefined" ? self : this);
