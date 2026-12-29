/*
 * AmbixPlayer: sample-accurate chunked Web Audio player for ambix (R6.1-R6.6).
 *
 * Design invariants (from R4.3 and R6.6 Hickey x Armstrong reviews):
 * 1. AudioContext is created/resumed only inside a user gesture and pinned to
 *    the recording's sampleRate (never per-chunk resampling).
 * 2. Integer frame indices (start_frame, frames) end-to-end; anchor times are
 *    snapped to the sample grid (frame / sr). Auto-gain always sends gain=auto
 *    so the server applies its exact cached float64 across every chunk (H2).
 * 3. AudioContext.currentTime (minus outputLatency when finite) is the single
 *    clock driving the playhead and 3D cloud during playback and while queued
 *    lookahead audio drains in stalled state (H1).
 * 4. Seek != steer: cold seeks enter explicit "buffering" and anchor only once
 *    chunk 0 is decoded; warm steers/mode switches use a single-flight
 *    latest-wins queue (never starving under 60 Hz slider drags, A1) and cut
 *    ahead with a 25 ms crossfade while keeping old sources alive through fadeEnd.
 * 5. Late chunks start at ctx.currentTime with bufOffset, or re-anchor cleanly
 *    after a slow-server queue drain (A4) so playback never enters silent drift.
 * 6. Explicit state machine: idle | buffering | playing | stalled | ended | failed,
 *    including AudioContext.onstatechange tracking for browser-suspended audio (A3)
 *    and immediate surfacing of sample-rate / decode-length warnings (H5).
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
    this.lengthMismatchWarning = "";

    this.state = "idle"; // idle | buffering | playing | stalled | ended | failed
    this.errorMsg = "";
    this.generation = 0;
    this.steerGen = 0;
    this.fetchSeq = 0;
    this.inFlightFetchID = 0;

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
    this.steerInFlight = false;
    this.steerQueued = false;
    this.needsReanchor = false;
    this.suspendedByBrowser = false;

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

  AmbixPlayer.prototype._warningText = function () {
    if (this.rateMismatchWarning && this.lengthMismatchWarning) {
      return this.rateMismatchWarning + " \u00b7 " + this.lengthMismatchWarning;
    }
    return this.rateMismatchWarning || this.lengthMismatchWarning || "";
  };

  AmbixPlayer.prototype._notifyState = function () {
    this.onState(this.state, this.errorMsg, this._warningText());
  };

  AmbixPlayer.prototype._setState = function (st, msg) {
    this.state = st;
    this.errorMsg = msg || "";
    this._notifyState();
  };

  AmbixPlayer.prototype._abortAllFetches = function () {
    this.controllers.forEach(function (c) {
      try { c.abort(); } catch (_) {}
    });
    this.controllers.clear();
    this.inFlightFetchID = 0;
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

  AmbixPlayer.prototype._queuedEndFrame = function () {
    var maxEnd = this.holdFrame;
    this.activeSources.forEach(function (entry) {
      var ef = entry.startFrame + entry.frames;
      if (ef > maxEnd) maxEnd = ef;
    });
    return this.file ? clamp(maxEnd, 0, this.file.totalFrames) : maxEnd;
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
    this.lengthMismatchWarning = "";
    if (this.ctx && prevSR && prevSR !== fileInfo.sampleRate) {
      var oldCtx = this.ctx;
      this.ctx = null;
      this.masterGain = null;
      try { oldCtx.onstatechange = null; } catch (_) {}
      try { oldCtx.close(); } catch (_) {}
    }
  };

  AmbixPlayer.prototype.setMuted = function (muted) {
    this.muted = !!muted;
    if (this.masterGain) {
      this.masterGain.gain.value = this.muted ? 0.0 : 1.0;
    }
  };

  AmbixPlayer.prototype._handleContextStateChange = function () {
    if (!this.ctx || !this.file) return;
    if (this.ctx.state === "suspended") {
      if (this.state === "playing") {
        this.holdFrame = clamp(Math.round(this.currentTimeS() * this.file.sampleRate), 0, this.file.totalFrames);
        this.suspendedByBrowser = true;
        this._setState("stalled", "Audio paused by browser \u2014 click Play to resume");
      }
    } else if (this.ctx.state === "running") {
      if (this.suspendedByBrowser && this.state === "stalled") {
        this.suspendedByBrowser = false;
        if (this.activeSources.size > 0) {
          this._setState("playing", "");
        } else if (this.nextFetchFrame < this.file.totalFrames) {
          this.needsReanchor = true;
          this._pumpRefill(this.generation);
        }
      }
    }
  };

  AmbixPlayer.prototype.ensureContext = function () {
    if (!this.file) return null;
    var self = this;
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
      this.ctx.onstatechange = function () {
        self._handleContextStateChange();
      };
      this.masterGain = this.ctx.createGain();
      this.masterGain.gain.value = this.muted ? 0.0 : 1.0;
      this.masterGain.connect(this.ctx.destination);
      if (this.ctx.sampleRate !== this.file.sampleRate) {
        this.rateMismatchWarning = "AudioContext is running at " + this.ctx.sampleRate +
          " Hz instead of " + this.file.sampleRate + " Hz; chunk joins may have resampling artefacts.";
        this._notifyState();
      } else {
        this.rateMismatchWarning = "";
      }
    }
    if (this.ctx.state === "suspended" && typeof this.ctx.resume === "function") {
      var p = this.ctx.resume();
      if (p && typeof p.catch === "function") p.catch(function () {});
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
    if (shouldSteer && (this.state === "playing" || this.state === "stalled")) {
      this.steer();
    } else if (shouldSteer && this.state === "buffering" && this.file) {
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
    if (this.state === "ended") {
      return this.file.durationS;
    }
    if (this.ctx && !this.suspendedByBrowser &&
        (this.state === "playing" || (this.state === "stalled" && this.activeSources.size > 0))) {
      var sr = this.file.sampleRate;
      var effectiveCtx = Math.max(this.anchorCtxTime, this.ctx.currentTime - this._outputLatency());
      var pos = this.anchorFileFrame / sr + (effectiveCtx - this.anchorCtxTime) * this.rate;
      if (this.state === "stalled") {
        var maxS = this._queuedEndFrame() / sr;
        var minS = this.holdFrame / sr;
        pos = clamp(pos, Math.min(minS, maxS), maxS);
        this.holdFrame = clamp(Math.round(pos * sr), 0, this.file.totalFrames);
      }
      return clamp(pos, 0, this.file.durationS);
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
    this.steerInFlight = false;
    this.steerQueued = false;
    this.needsReanchor = false;
    this.suspendedByBrowser = false;
    this._clearTimers();
    this._abortAllFetches();
    this._stopAllSourcesNow();
  };

  AmbixPlayer.prototype.stop = function (keepFrameS) {
    if (typeof keepFrameS === "number" && this.file) {
      this.holdFrame = clamp(Math.round(keepFrameS * this.file.sampleRate), 0, this.file.totalFrames);
    } else if (this.file && (this.state === "playing" || this.state === "stalled")) {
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
      self.needsReanchor = false;
      self._scheduleBuffer(res.audioBuf, startFrame, res.frames, myGen, mySteerGen, false, anchorCtx);
      if (self.ctx.state === "suspended") {
        self.suspendedByBrowser = true;
        self._setState("stalled", "Audio paused by browser \u2014 click Play to resume");
      } else {
        self.suspendedByBrowser = false;
        self._setState("playing", "");
      }
      self._startRefillLoop(myGen);
      self._pumpRefill(myGen);
    }, function (err, status) {
      self._handleFetchError(err, status, myGen, true, false);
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
    // Single-flight latest-wins steer queue (A1): never abort an in-flight
    // steer under rapid slider drags; queue one follow-up with the latest params.
    if (this.steerInFlight) {
      this.steerQueued = true;
      return;
    }
    this._launchSteer(this.generation);
  };

  AmbixPlayer.prototype._launchSteer = function (myGen) {
    if (myGen !== this.generation || !this.file || !this.ctx) return;
    if (this.state !== "playing" && this.state !== "stalled") return;

    var sr = this.file.sampleRate;
    this.steerInFlight = true;
    this.steerQueued = false;
    this.steerGen++;
    var mySteerGen = this.steerGen;

    // Abort any pending lookahead refill fetch; keep current sources playing
    // seamlessly until the new steered chunk crossfades in.
    this._abortAllFetches();

    var cutFrame;
    if (this.needsReanchor || (this.activeSources.size === 0 && this.state === "stalled")) {
      cutFrame = clamp(this.holdFrame, 0, Math.max(0, this.file.totalFrames - 1));
    } else {
      var cutCtx = snapToGrid(this.ctx.currentTime + CUT_AHEAD_S, sr);
      cutFrame = Math.round(this.anchorFileFrame + (cutCtx - this.anchorCtxTime) * this.rate * sr);
      cutFrame = clamp(cutFrame, 0, Math.max(0, this.file.totalFrames - 1));
    }
    if (cutFrame >= this.file.totalFrames) {
      this.steerInFlight = false;
      return;
    }

    var headFrames = Math.min(Math.round(STEER_HEAD_S * sr), this.file.totalFrames - cutFrame);
    var startedAtPerf = global.performance ? global.performance.now() : Date.now();
    var self = this;

    this._fetchAndDecode(cutFrame, headFrames, myGen, mySteerGen, function (res) {
      if (myGen !== self.generation || mySteerGen !== self.steerGen) return;
      if (!self.ctx) {
        self.steerInFlight = false;
        return;
      }

      var nowPerf = global.performance ? global.performance.now() : Date.now();
      var readyMs = nowPerf - startedAtPerf;
      self.stats.steersCompleted++;
      self.stats.lastSteerReadyMs = readyMs;
      self.stats.steerReadyMs.push(readyMs);
      if (self.stats.steerReadyMs.length > 200) self.stats.steerReadyMs.shift();

      var schedCtx = self.anchorCtxTime + ((cutFrame - self.anchorFileFrame) / sr) / self.rate;
      if (self.needsReanchor || (self.activeSources.size === 0 && schedCtx < self.ctx.currentTime - 0.02)) {
        var newAnchor = snapToGrid(self.ctx.currentTime + 0.03, sr);
        self.anchorFileFrame = cutFrame;
        self.anchorCtxTime = newAnchor;
        self.needsReanchor = false;
        schedCtx = newAnchor;
      }

      var fadeStart = Math.max(self.ctx.currentTime, schedCtx);
      var fadeEnd = fadeStart + FADE_S;

      // Crossfade out old sources (keeping them alive through fadeEnd!).
      var hadOld = false;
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
            hadOld = true;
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

      self._scheduleBuffer(res.audioBuf, cutFrame, res.frames, myGen, mySteerGen, hadOld, schedCtx);
      self.steerInFlight = false;
      self.nextFetchFrame = cutFrame + res.frames;
      self.retryCount = 0;
      if (self.state === "stalled" && !self.suspendedByBrowser && self.ctx.state !== "suspended") {
        self._setState("playing", "");
      }
      if (self.steerQueued) {
        self.steerQueued = false;
        self._launchSteer(myGen);
      } else {
        self._pumpRefill(myGen);
      }
    }, function (err, status) {
      if (myGen !== self.generation || mySteerGen !== self.steerGen) return;
      self.steerInFlight = false;
      self._handleFetchError(err, status, myGen, false, true);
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

    // Detect queue drain under slow disk/network (A4): transition cleanly to
    // stalled and re-anchor when the next chunk lands instead of running the
    // playhead ahead through silence.
    var nextSchedCtx = this.anchorCtxTime + ((this.nextFetchFrame - this.anchorFileFrame) / sr) / this.rate;
    if (this.activeSources.size === 0 && !this.suspendedByBrowser &&
        this.ctx.state !== "suspended" && nextSchedCtx < this.ctx.currentTime - 0.02) {
      if (this.state === "playing") {
        this.stats.underruns++;
        this.holdFrame = clamp(this.nextFetchFrame, 0, this.file.totalFrames);
        this.needsReanchor = true;
        this._setState("stalled", "Buffering audio (slow disk/network)\u2026");
      }
    }

    if (this.steerInFlight || this.inFlightFetchID !== 0 || this.retryTimer !== null) return;

    var queuedAheadCtx = this.needsReanchor ? -1 : (nextSchedCtx - this.ctx.currentTime);
    if (queuedAheadCtx >= LOOKAHEAD_CTX_S) return;

    var startFrame = this.nextFetchFrame;
    var frames = Math.min(Math.round(CHUNK_S * sr), this.file.totalFrames - startFrame);
    var mySteerGen = this.steerGen;
    var self = this;

    this._fetchAndDecode(startFrame, frames, myGen, mySteerGen, function (res) {
      if (myGen !== self.generation || mySteerGen !== self.steerGen) return;
      if (!self.ctx) return;
      var schedCtx = self.anchorCtxTime + ((startFrame - self.anchorFileFrame) / sr) / self.rate;
      if (self.needsReanchor || (self.activeSources.size === 0 && schedCtx < self.ctx.currentTime - 0.02)) {
        var newAnchor = snapToGrid(self.ctx.currentTime + 0.03, sr);
        self.anchorFileFrame = startFrame;
        self.anchorCtxTime = newAnchor;
        self.needsReanchor = false;
        schedCtx = newAnchor;
      }
      self._scheduleBuffer(res.audioBuf, startFrame, res.frames, myGen, mySteerGen, false, schedCtx);
      self.nextFetchFrame = startFrame + res.frames;
      self.retryCount = 0;
      if (self.state === "stalled" && !self.suspendedByBrowser && self.ctx.state !== "suspended") {
        self._setState("playing", "");
      }
      self._pumpRefill(myGen);
    }, function (err, status) {
      if (mySteerGen !== self.steerGen) return;
      self._handleFetchError(err, status, myGen, false, false);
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
      if (self.state === "stalled" && self.activeSources.size === 0 && !self.suspendedByBrowser && self.file) {
        self.holdFrame = clamp(Math.max(self.holdFrame, entry.startFrame + entry.frames), 0, self.file.totalFrames);
        self.needsReanchor = true;
      }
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
    // Always send gain=auto when auto-gain is enabled so the server applies its
    // exact cached float64 across every chunk without 2-decimal rounding drift (H2).
    if (p.autoGain) {
      qs.set("gain", "auto");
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
    var myFetchID = ++this.fetchSeq;
    this.inFlightFetchID = myFetchID;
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
            self.lengthMismatchWarning = "Browser decoded " + audioBuf.length + " frames instead of " +
              raw.frames + " (sample-rate conversion active); chunk joins may have artefacts.";
            self._notifyState();
          }
          return { audioBuf: audioBuf, frames: raw.frames };
        });
      })
      .then(function (decoded) {
        self.controllers.delete(ctrl);
        if (self.inFlightFetchID === myFetchID) self.inFlightFetchID = 0;
        if (!decoded) return;
        onOK(decoded);
      })
      .catch(function (err) {
        self.controllers.delete(ctrl);
        if (self.inFlightFetchID === myFetchID) self.inFlightFetchID = 0;
        if (err && err.name === "AbortError") return;
        if (myGen !== self.generation) return;
        onErr(err, err && err.httpStatus ? err.httpStatus : 0);
      });
  };

  AmbixPlayer.prototype._handleFetchError = function (err, status, myGen, isColdStart, wasSteer) {
    if (myGen !== this.generation) return;
    if (status === 409) {
      this.stop();
      this.onSessionConflict();
      return;
    }
    var msg = (err && err.message) ? err.message : "Audio fetch failed";
    // Capture current audible playhead before halting on a terminal error (H1).
    if (this.file && (this.state === "playing" || this.state === "stalled")) {
      this.holdFrame = clamp(Math.round(this.currentTimeS() * this.file.sampleRate), 0, this.file.totalFrames);
    }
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
    this._setState("stalled", "Audio stalled (" + msg + "); retrying\u2026");
    var self = this;
    this.retryTimer = setTimeout(function () {
      self.retryTimer = null;
      if (myGen !== self.generation) return;
      if (isColdStart) {
        self._startColdFetch(self.holdFrame, myGen, self.steerGen);
      } else if (wasSteer || self.steerQueued) {
        self.steer();
      } else {
        self._pumpRefill(myGen);
      }
    }, delayMs);
  };

  global.AmbixPlayer = AmbixPlayer;
})(typeof window !== "undefined" ? window : globalThis);
