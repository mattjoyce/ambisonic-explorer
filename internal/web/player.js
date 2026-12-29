/*
 * AmbixPlayer: sample-accurate chunked Web Audio player for ambix (R6.1-R6.5).
 *
 * Design invariants (from R4.3 Hickey x Armstrong review):
 * 1. AudioContext is created/resumed only inside a user gesture and pinned to
 *    the recording's sampleRate (never per-chunk resampling).
 * 2. Integer frame indices (start_frame, frames) end-to-end; anchor times are
 *    snapped to the sample grid (frame / sr).
 * 3. AudioContext.currentTime (minus outputLatency when finite) is the single
 *    clock driving the playhead and 3D cloud during sound playback.
 * 4. Seek != steer: cold seeks enter explicit "buffering" and anchor only once
 *    chunk 0 is decoded; warm steers/mode switches cut ahead with a 25 ms
 *    crossfade while keeping old sources alive through fadeEnd.
 * 5. Late chunks always start at ctx.currentTime with bufOffset (never shifted
 *    forward to overlap the next chunk).
 * 6. Explicit state machine: idle | buffering | playing | stalled | ended | failed.
 */
(function (global) {
  "use strict";

  var CHUNK_S = 2.0;
  var STEER_HEAD_S = 0.5;
  var LOOKAHEAD_CTX_S = 4.0;
  var CUT_AHEAD_S = 0.115;
  var FADE_S = 0.025;
  var REFILL_MS = 100;
  var MAX_RETRIES = 4;

  function clamp(v, lo, hi) {
    return v < lo ? lo : (v > hi ? hi : v);
  }

  function snapToGrid(t, sr) {
    return Math.round(t * sr) / sr;
  }

  function AmbixPlayer(opts) {
    opts = opts || {};
    this.onState = opts.onState || function () {};
    this.onGain = opts.onGain || function () {};
    this.onSessionConflict = opts.onSessionConflict || function () {};
    this.fetchFn = opts.fetchFn || function (url, init) { return global.fetch(url, init); };

    this.file = null; // { sessionID, sampleRate, totalFrames, durationS }
    this.ctx = null;
    this.masterGain = null;
    this.muted = false;
    this.rateMismatchWarning = "";

    this.state = "idle"; // idle | buffering | playing | stalled | ended | failed
    this.errorMsg = "";
    this.generation = 0;
    this.steerGen = 0;

    this.rate = 1.0; // 0.5 | 1 | 2
    this.params = {
      mode: "omni",
      az: 0,
      el: 0,
      pattern: 0.5,
      hp: 150,
      bpLo: 0,
      bpHi: 0,
      autoGain: true,
      gainDB: 0
    };
    this.resolvedAutoGainDB = null;
    this.appliedGainDB = null;
    this.lastLimited = 0;

    this.anchorFileFrame = 0;
    this.anchorCtxTime = 0;
    this.holdFrame = 0;
    this.nextFetchFrame = 0;
    this.fetchingFrame = -1;
    this.pendingSteer = null; // { steerGen, cutFrame, cutCtx, startedAtPerf }

    this.activeSources = new Set();
    this.controllers = new Set();
    this.refillTimer = null;
    this.retryTimer = null;
    this.retryCount = 0;

    // Telemetry for R6.3 / R6.5 measurements and automated tests.
    this.stats = {
      chunksScheduled: 0,
      lateChunks: 0,
      droppedLateChunks: 0,
      lengthMismatches: 0,
      underruns: 0,
      steersCompleted: 0,
      steerReadyMs: [],
      lastSteerReadyMs: null
    };
  }

  AmbixPlayer.prototype._setState = function (st, msg) {
    this.state = st;
    this.errorMsg = msg || "";
    this.onState(this.state, this.errorMsg, this.rateMismatchWarning);
  };

  AmbixPlayer.prototype._abortAllFetches = function () {
    this.controllers.forEach(function (c) {
      try { c.abort(); } catch (_) {}
    });
    this.controllers.clear();
    this.fetchingFrame = -1;
  };

  AmbixPlayer.prototype._stopAllSourcesNow = function () {
    this.activeSources.forEach(function (entry) {
      try { entry.src.onended = null; } catch (_) {}
      try { entry.src.stop(); } catch (_) {}
      try { entry.src.disconnect(); } catch (_) {}
      try { entry.gainNode.disconnect(); } catch (_) {}
    });
    this.activeSources.clear();
  };

  AmbixPlayer.prototype._clearTimers = function () {
    if (this.refillTimer !== null) {
      clearInterval(this.refillTimer);
      this.refillTimer = null;
    }
    if (this.retryTimer !== null) {
      clearTimeout(this.retryTimer);
      this.retryTimer = null;
    }
  };

  AmbixPlayer.prototype.setFile = function (fileInfo) {
    this.stop();
    var prevSR = this.file ? this.file.sampleRate : 0;
    this.file = {
      sessionID: fileInfo.sessionID,
      sampleRate: fileInfo.sampleRate,
      totalFrames: fileInfo.totalFrames,
      durationS: fileInfo.totalFrames / fileInfo.sampleRate
    };
    this.resolvedAutoGainDB = typeof fileInfo.autoGainDB === "number" ? fileInfo.autoGainDB : null;
    this.appliedGainDB = this.resolvedAutoGainDB;
    this.lastLimited = 0;
    this.holdFrame = 0;
    this.anchorFileFrame = 0;
    this.rateMismatchWarning = "";
    if (this.ctx && prevSR && prevSR !== fileInfo.sampleRate) {
      var oldCtx = this.ctx;
      this.ctx = null;
      this.masterGain = null;
      try { oldCtx.close(); } catch (_) {}
    }
  };

  AmbixPlayer.prototype.setMuted = function (muted) {
    this.muted = !!muted;
    if (this.masterGain) {
      this.masterGain.gain.value = this.muted ? 0.0 : 1.0;
    }
  };

  AmbixPlayer.prototype.ensureContext = function () {
    if (!this.file) return null;
    if (!this.ctx || this.ctx.state === "closed") {
      var Ctor = global.AudioContext || global.webkitAudioContext;
      if (!Ctor) {
        this._setState("failed", "This browser does not support Web Audio.");
        return null;
      }
      try {
        this.ctx = new Ctor({ sampleRate: this.file.sampleRate });
      } catch (_) {
        this.ctx = new Ctor();
      }
      this.masterGain = this.ctx.createGain();
      this.masterGain.gain.value = this.muted ? 0.0 : 1.0;
      this.masterGain.connect(this.ctx.destination);
      if (this.ctx.sampleRate !== this.file.sampleRate) {
        this.rateMismatchWarning = "AudioContext is running at " + this.ctx.sampleRate +
          " Hz instead of " + this.file.sampleRate + " Hz; chunk joins may have resampling artefacts.";
      } else {
        this.rateMismatchWarning = "";
      }
    }
    if (this.ctx.state === "suspended") {
      this.ctx.resume().catch(function () {});
    }
    return this.ctx;
  };

  AmbixPlayer.prototype.setParams = function (patch, shouldSteer) {
    var changed = false;
    var keys = ["mode", "az", "el", "pattern", "hp", "bpLo", "bpHi", "autoGain", "gainDB"];
    for (var i = 0; i < keys.length; i++) {
      var k = keys[i];
      if (Object.prototype.hasOwnProperty.call(patch, k) && this.params[k] !== patch[k]) {
        this.params[k] = patch[k];
        changed = true;
      }
    }
    if (!changed) return;
    if (!this.params.autoGain) {
      this.appliedGainDB = this.params.gainDB;
      this.onGain(this.appliedGainDB, false, this.lastLimited);
    } else if (this.resolvedAutoGainDB !== null) {
      this.appliedGainDB = this.resolvedAutoGainDB;
      this.onGain(this.appliedGainDB, true, this.lastLimited);
    }
    if (shouldSteer && this.state === "playing") {
      this.steer();
    } else if (shouldSteer && this.state === "buffering") {
      // Restart cold buffer with updated params.
      this.play(this.holdFrame / this.file.sampleRate, this.rate);
    }
  };

  AmbixPlayer.prototype._outputLatency = function () {
    if (!this.ctx) return 0;
    var lat = this.ctx.outputLatency;
    if (typeof lat === "number" && isFinite(lat) && lat >= 0 && lat < 1.0) {
      return lat;
    }
    return 0;
  };

  AmbixPlayer.prototype.currentTimeS = function () {
    if (!this.file) return 0;
    if (this.state === "playing" && this.ctx) {
      var effectiveCtx = Math.max(this.anchorCtxTime, this.ctx.currentTime - this._outputLatency());
      var pos = this.anchorFileFrame / this.file.sampleRate + (effectiveCtx - this.anchorCtxTime) * this.rate;
      return clamp(pos, 0, this.file.durationS);
    }
    if (this.state === "ended") {
      return this.file.durationS;
    }
    return clamp(this.holdFrame / this.file.sampleRate, 0, this.file.durationS);
  };

  AmbixPlayer.prototype.isAudioActive = function () {
    return this.state === "buffering" || this.state === "playing" || this.state === "stalled";
  };

  AmbixPlayer.prototype.activeSourceCount = function () {
    return this.activeSources.size;
  };

  AmbixPlayer.prototype._halt = function () {
    this.generation++;
    this.steerGen++;
    this.pendingSteer = null;
    this._clearTimers();
    this._abortAllFetches();
    this._stopAllSourcesNow();
  };

  AmbixPlayer.prototype.stop = function (keepFrameS) {
    if (typeof keepFrameS === "number" && this.file) {
      this.holdFrame = clamp(Math.round(keepFrameS * this.file.sampleRate), 0, this.file.totalFrames);
    } else if (this.file && this.state === "playing") {
      this.holdFrame = clamp(Math.round(this.currentTimeS() * this.file.sampleRate), 0, this.file.totalFrames);
    }
    this.retryCount = 0;
    this._halt();
    this._setState("idle", "");
  };

  AmbixPlayer.prototype.play = function (fromS, rate) {
    if (!this.file || this.file.totalFrames <= 0) return;
    if (typeof rate === "number" && (rate === 0.5 || rate === 1 || rate === 2)) {
      this.rate = rate;
    }
    var ctx = this.ensureContext();
    if (!ctx) return;

    var sr = this.file.sampleRate;
    var startFrame = clamp(Math.round((fromS || 0) * sr), 0, Math.max(0, this.file.totalFrames - 1));

    // Single-start / seek teardown: no stray sources or stale fetches.
    this.retryCount = 0;
    this._halt();
    this.holdFrame = startFrame;
    this.anchorFileFrame = startFrame;
    this.nextFetchFrame = startFrame;
    this._setState("buffering", "");
    this._startColdFetch(startFrame, this.generation, this.steerGen);
  };

  AmbixPlayer.prototype._startColdFetch = function (startFrame, myGen, mySteerGen) {
    var sr = this.file.sampleRate;
    var chunkFrames = Math.min(Math.round(CHUNK_S * sr), this.file.totalFrames - startFrame);
    var self = this;

    this._fetchAndDecode(startFrame, chunkFrames, myGen, mySteerGen, function (res) {
      if (myGen !== self.generation) return;
      if (!self.ctx) return;
      var startLead = 0.04;
      var anchorCtx = snapToGrid(self.ctx.currentTime + startLead, sr);
      self.anchorFileFrame = startFrame;
      self.anchorCtxTime = anchorCtx;
      self.nextFetchFrame = startFrame + res.frames;
      self.retryCount = 0;
      self._scheduleBuffer(res.audioBuf, startFrame, res.frames, myGen, mySteerGen, false, anchorCtx);
      self._setState("playing", "");
      self._startRefillLoop(myGen);
      self._pumpRefill(myGen);
    }, function (err, status) {
      self._handleFetchError(err, status, myGen, true);
    });
  };

  AmbixPlayer.prototype.seek = function (toS) {
    if (!this.file) return;
    if (this.isAudioActive()) {
      this.play(toS, this.rate);
    } else {
      this.holdFrame = clamp(Math.round(toS * this.file.sampleRate), 0, this.file.totalFrames);
    }
  };

  AmbixPlayer.prototype.setRate = function (newRate) {
    if (newRate !== 0.5 && newRate !== 1 && newRate !== 2) return;
    if (this.rate === newRate) return;
    var curS = this.currentTimeS();
    this.rate = newRate;
    if (this.isAudioActive()) {
      this.play(curS, this.rate);
    }
  };

  AmbixPlayer.prototype.steer = function () {
    if (!this.file || !this.ctx || (this.state !== "playing" && this.state !== "stalled")) return;
    var sr = this.file.sampleRate;
    var myGen = this.generation;
    this.steerGen++;
    var mySteerGen = this.steerGen;

    // Abort any pending lookahead or superseded steer fetches; keep current
    // sources playing seamlessly until the new steered chunk crossfades in.
    this._abortAllFetches();

    var cutCtx = snapToGrid(this.ctx.currentTime + CUT_AHEAD_S, sr);
    var cutFrame = Math.round(this.anchorFileFrame + (cutCtx - this.anchorCtxTime) * this.rate * sr);
    cutFrame = clamp(cutFrame, 0, Math.max(0, this.file.totalFrames - 1));
    if (cutFrame >= this.file.totalFrames) return;

    var headFrames = Math.min(Math.round(STEER_HEAD_S * sr), this.file.totalFrames - cutFrame);
    var startedAtPerf = global.performance ? global.performance.now() : Date.now();
    this.pendingSteer = {
      steerGen: mySteerGen,
      cutFrame: cutFrame,
      cutCtx: cutCtx,
      startedAtPerf: startedAtPerf
    };

    var self = this;
    this._fetchAndDecode(cutFrame, headFrames, myGen, mySteerGen, function (res) {
      if (myGen !== self.generation || mySteerGen !== self.steerGen) return;
      if (!self.ctx) return;

      var nowPerf = global.performance ? global.performance.now() : Date.now();
      var readyMs = nowPerf - startedAtPerf;
      self.stats.steersCompleted++;
      self.stats.lastSteerReadyMs = readyMs;
      self.stats.steerReadyMs.push(readyMs);
      if (self.stats.steerReadyMs.length > 200) self.stats.steerReadyMs.shift();

      var schedCtx = self.anchorCtxTime + ((cutFrame - self.anchorFileFrame) / sr) / self.rate;
      var fadeStart = Math.max(self.ctx.currentTime, schedCtx);
      var fadeEnd = fadeStart + FADE_S;

      // Crossfade out old sources (keeping them alive through fadeEnd!).
      self.activeSources.forEach(function (entry) {
        if (entry.steerGen === mySteerGen || entry.fadingOut) return;
        try {
          if (entry.startCtx >= fadeStart) {
            entry.src.onended = null;
            entry.src.stop();
            entry.src.disconnect();
            entry.gainNode.disconnect();
            self.activeSources.delete(entry);
          } else if (entry.endCtx > fadeStart) {
            entry.fadingOut = true;
            var g = entry.gainNode.gain;
            g.cancelScheduledValues(fadeStart);
            g.setValueAtTime(1.0, fadeStart);
            g.linearRampToValueAtTime(0.0, fadeEnd);
            entry.src.stop(fadeEnd + 0.015);
            entry.endCtx = fadeEnd + 0.015;
          }
        } catch (_) {}
      });

      self._scheduleBuffer(res.audioBuf, cutFrame, res.frames, myGen, mySteerGen, true, schedCtx);
      self.pendingSteer = null;
      self.nextFetchFrame = cutFrame + res.frames;
      self.retryCount = 0;
      if (self.state === "stalled") self._setState("playing", "");
      self._pumpRefill(myGen);
    }, function (err, status) {
      if (mySteerGen !== self.steerGen) return;
      self._handleFetchError(err, status, myGen, false);
    });
  };

  AmbixPlayer.prototype._startRefillLoop = function (myGen) {
    this._clearTimers();
    var self = this;
    this.refillTimer = setInterval(function () {
      if (myGen !== self.generation) {
        self._clearTimers();
        return;
      }
      self._pumpRefill(myGen);
    }, REFILL_MS);
  };

  AmbixPlayer.prototype._pumpRefill = function (myGen) {
    if (myGen !== this.generation || !this.file || !this.ctx) return;
    if (this.state !== "playing" && this.state !== "stalled") return;
    if (this.pendingSteer) return;

    var sr = this.file.sampleRate;
    var curS = this.currentTimeS();

    // Check end of recording.
    if (this.nextFetchFrame >= this.file.totalFrames) {
      if (this.activeSources.size === 0 || curS >= this.file.durationS - 0.005) {
        this.holdFrame = this.file.totalFrames;
        this._clearTimers();
        this._setState("ended", "");
      }
      return;
    }

    // Detect underrun if active audio drained while more frames remain.
    var nextSchedCtx = this.anchorCtxTime + ((this.nextFetchFrame - this.anchorFileFrame) / sr) / this.rate;
    if (nextSchedCtx < this.ctx.currentTime - 0.01 && this.activeSources.size === 0 && this.state === "playing") {
      this.stats.underruns++;
    }

    if (this.fetchingFrame >= 0 || this.retryTimer !== null) return;

    var queuedAheadCtx = nextSchedCtx - this.ctx.currentTime;
    if (queuedAheadCtx >= LOOKAHEAD_CTX_S) return;

    var startFrame = this.nextFetchFrame;
    var frames = Math.min(Math.round(CHUNK_S * sr), this.file.totalFrames - startFrame);
    var mySteerGen = this.steerGen;
    var self = this;

    this._fetchAndDecode(startFrame, frames, myGen, mySteerGen, function (res) {
      if (myGen !== self.generation || mySteerGen !== self.steerGen) return;
      if (!self.ctx) return;
      var schedCtx = self.anchorCtxTime + ((startFrame - self.anchorFileFrame) / sr) / self.rate;
      self._scheduleBuffer(res.audioBuf, startFrame, res.frames, myGen, mySteerGen, false, schedCtx);
      self.nextFetchFrame = startFrame + res.frames;
      self.retryCount = 0;
      if (self.state === "stalled") self._setState("playing", "");
      self._pumpRefill(myGen);
    }, function (err, status) {
      if (mySteerGen !== self.steerGen) return;
      self._handleFetchError(err, status, myGen, false);
    });
  };

  AmbixPlayer.prototype._scheduleBuffer = function (audioBuf, startFrame, frames, myGen, mySteerGen, fadeIn, schedCtx) {
    if (!this.ctx || !this.file) return;
    var sr = this.file.sampleRate;
    var durCtx = (frames / sr) / this.rate;
    var nowCtx = this.ctx.currentTime;

    var startAt = schedCtx;
    var bufOffset = 0;
    if (schedCtx < nowCtx) {
      this.stats.lateChunks++;
      var lateCtx = nowCtx - schedCtx;
      bufOffset = lateCtx * this.rate;
      if (bufOffset >= audioBuf.duration - 0.002) {
        this.stats.droppedLateChunks++;
        return;
      }
      startAt = nowCtx;
    }

    var src = this.ctx.createBufferSource();
    src.buffer = audioBuf;
    src.playbackRate.value = this.rate;

    var gainNode = this.ctx.createGain();
    if (fadeIn) {
      gainNode.gain.setValueAtTime(0.0, startAt);
      gainNode.gain.linearRampToValueAtTime(1.0, startAt + FADE_S);
    } else {
      gainNode.gain.value = 1.0;
    }

    src.connect(gainNode);
    gainNode.connect(this.masterGain || this.ctx.destination);

    var endCtx = startAt + Math.max(0, durCtx - (bufOffset / this.rate));
    var entry = {
      src: src,
      gainNode: gainNode,
      startCtx: startAt,
      endCtx: endCtx,
      startFrame: startFrame,
      frames: frames,
      gen: myGen,
      steerGen: mySteerGen
    };
    this.activeSources.add(entry);
    var self = this;
    src.onended = function () {
      self.activeSources.delete(entry);
      try { src.disconnect(); } catch (_) {}
      try { gainNode.disconnect(); } catch (_) {}
    };

    src.start(startAt, bufOffset);
    this.stats.chunksScheduled++;
  };

  AmbixPlayer.prototype._buildURL = function (startFrame, frames) {
    var p = this.params;
    var qs = new URLSearchParams();
    qs.set("start_frame", String(startFrame));
    qs.set("frames", String(frames));
    qs.set("mode", p.mode);
    qs.set("hp", String(p.hp));
    if (p.mode === "beam") {
      qs.set("az", Number(p.az).toFixed(2));
      qs.set("el", Number(p.el).toFixed(2));
      qs.set("pattern", Number(p.pattern).toFixed(3));
    }
    if (p.bpHi > 0 && p.bpHi > p.bpLo) {
      qs.set("bp_lo", String(p.bpLo));
      qs.set("bp_hi", String(p.bpHi));
    }
    if (p.autoGain) {
      if (this.resolvedAutoGainDB !== null) {
        qs.set("gain", this.resolvedAutoGainDB.toFixed(2));
      } else {
        qs.set("gain", "auto");
      }
    } else {
      qs.set("gain", Number(p.gainDB).toFixed(2));
    }
    if (this.file && this.file.sessionID) {
      qs.set("session_id", this.file.sessionID);
    }
    return "/api/audio?" + qs.toString();
  };

  AmbixPlayer.prototype._fetchAndDecode = function (startFrame, frames, myGen, mySteerGen, onOK, onErr) {
    var url = this._buildURL(startFrame, frames);
    var ctrl = new AbortController();
    this.controllers.add(ctrl);
    this.fetchingFrame = startFrame;
    var self = this;

    this.fetchFn(url, { cache: "no-store", signal: ctrl.signal })
      .then(function (resp) {
        if (!resp.ok) {
          return resp.text().then(function (txt) {
            var msg = "HTTP " + resp.status;
            try {
              var j = JSON.parse(txt);
              if (j && j.error) msg = j.error;
            } catch (_) {}
            var e = new Error(msg);
            e.httpStatus = resp.status;
            throw e;
          });
        }
        var gotFrames = parseInt(resp.headers.get("X-Frames") || String(frames), 10) || frames;
        var gotGain = parseFloat(resp.headers.get("X-Gain-DB"));
        var wasAuto = resp.headers.get("X-Auto-Gain") === "true";
        var gotLimited = parseInt(resp.headers.get("X-Limited") || "0", 10) || 0;
        return resp.arrayBuffer().then(function (buf) {
          return { buf: buf, frames: gotFrames, gainDB: gotGain, wasAuto: wasAuto, limited: gotLimited };
        });
      })
      .then(function (raw) {
        if (myGen !== self.generation || mySteerGen !== self.steerGen) return null;
        if (!self.ctx) return null;
        if (isFinite(raw.gainDB)) {
          if (raw.wasAuto) self.resolvedAutoGainDB = raw.gainDB;
          self.appliedGainDB = raw.gainDB;
          self.lastLimited = raw.limited;
          self.onGain(raw.gainDB, self.params.autoGain, raw.limited);
        }
        return self.ctx.decodeAudioData(raw.buf).then(function (audioBuf) {
          if (audioBuf.length !== raw.frames) {
            self.stats.lengthMismatches++;
          }
          return { audioBuf: audioBuf, frames: raw.frames };
        });
      })
      .then(function (decoded) {
        self.controllers.delete(ctrl);
        if (self.fetchingFrame === startFrame) self.fetchingFrame = -1;
        if (!decoded) return;
        onOK(decoded);
      })
      .catch(function (err) {
        self.controllers.delete(ctrl);
        if (self.fetchingFrame === startFrame) self.fetchingFrame = -1;
        if (err && err.name === "AbortError") return;
        if (myGen !== self.generation) return;
        onErr(err, err && err.httpStatus ? err.httpStatus : 0);
      });
  };

  AmbixPlayer.prototype._handleFetchError = function (err, status, myGen, isColdStart) {
    if (myGen !== this.generation) return;
    if (status === 409) {
      this.stop();
      this.onSessionConflict();
      return;
    }
    var msg = (err && err.message) ? err.message : "Audio fetch failed";
    // 4xx (other than 409) are non-retryable parameter errors.
    if (status >= 400 && status < 500) {
      this._halt();
      this._setState("failed", msg);
      return;
    }
    this.retryCount++;
    if (this.retryCount > MAX_RETRIES) {
      this._halt();
      this._setState("failed", "Audio playback stopped: " + msg);
      return;
    }
    var delayMs = Math.min(2000, 250 * Math.pow(2, this.retryCount - 1));
    this._setState("stalled", "Audio stalled (" + msg + "); retrying…");
    var self = this;
    this.retryTimer = setTimeout(function () {
      self.retryTimer = null;
      if (myGen !== self.generation) return;
      if (isColdStart) {
        self._startColdFetch(self.holdFrame, myGen, self.steerGen);
      } else if (self.pendingSteer) {
        self.steer();
      } else {
        self._pumpRefill(myGen);
      }
    }, delayMs);
  };

  global.AmbixPlayer = AmbixPlayer;
})(window);
