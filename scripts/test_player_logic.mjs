#!/usr/bin/env node
/*
 * Fast virtual-clock unit & fault-injection test suite for internal/web/player.js.
 * Runs in pure Node.js (zero browser overhead) and verifies R4.3 + R6.6 invariants:
 *   H1 (stalled clock tracks draining lookahead), H2 (exact gain=auto across chunks),
 *   H5 (immediate rate & decode-length mismatch warnings), A1 (60 Hz steer drag
 *   never starves audio), A3 (suspended AudioContext -> stalled & resume),
 *   A4 (slow server queue drain -> stalled & clean re-anchor), plus 409/400/503.
 */
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const playerSrc = fs.readFileSync(path.join(__dirname, "..", "internal", "web", "player.js"), "utf8");

function makeHarness({ ctxSampleRate = 48000, initialCtxState = "running", decodeLenOverride = null, fetchHandler }) {
  let fakeNowMs = 0;
  let nextTimerId = 1;
  const timers = new Map();

  function setTimeoutFake(fn, ms) {
    const id = nextTimerId++;
    timers.set(id, { id, fn, at: fakeNowMs + Math.max(0, ms || 0), interval: null });
    return id;
  }
  function clearTimeoutFake(id) { timers.delete(id); }
  function setIntervalFake(fn, ms) {
    const id = nextTimerId++;
    const iv = Math.max(1, ms || 1);
    timers.set(id, { id, fn, at: fakeNowMs + iv, interval: iv });
    return id;
  }
  function clearIntervalFake(id) { timers.delete(id); }

  const createdContexts = [];

  class FakeAudioParam {
    constructor(v = 1) { this.value = v; this.events = []; }
    setValueAtTime(v, t) { this.value = v; this.events.push(["set", v, t]); }
    linearRampToValueAtTime(v, t) { this.value = v; this.events.push(["ramp", v, t]); }
    cancelScheduledValues(t) { this.events.push(["cancel", t]); }
  }

  class FakeGainNode {
    constructor() { this.gain = new FakeAudioParam(1); this.connected = true; }
    connect() {}
    disconnect() { this.connected = false; }
  }

  class FakeBufferSource {
    constructor(ctx) {
      this.ctx = ctx;
      this.buffer = null;
      this.playbackRate = { value: 1 };
      this.onended = null;
      this.startedAt = null;
      this.offset = 0;
      this.stoppedAt = null;
      this.ended = false;
    }
    connect() {}
    disconnect() {}
    start(when = 0, offset = 0) {
      this.startedAt = when;
      this.offset = offset;
      const dur = Math.max(0, (this.buffer.duration - offset) / this.playbackRate.value);
      this.naturalEnd = when + dur;
      this.ctx.sources.push(this);
    }
    stop(when) {
      if (when === undefined) {
        this.stoppedAt = this.ctx.currentTime;
        this.ended = true;
      } else {
        this.stoppedAt = when;
      }
    }
  }

  class FakeAudioContext {
    constructor(opts = {}) {
      this.sampleRate = ctxSampleRate || opts.sampleRate || 48000;
      this.state = initialCtxState;
      this.currentTime = 0;
      this.outputLatency = 0;
      this.destination = {};
      this.onstatechange = null;
      this.sources = [];
      createdContexts.push(this);
    }
    createGain() { return new FakeGainNode(); }
    createBufferSource() { return new FakeBufferSource(this); }
    resume() { return Promise.resolve(); }
    close() { this.state = "closed"; return Promise.resolve(); }
    decodeAudioData(buf) {
      const frames = decodeLenOverride !== null ? decodeLenOverride : buf.frames;
      return Promise.resolve({
        length: frames,
        sampleRate: this.sampleRate,
        duration: frames / this.sampleRate
      });
    }
    setState(st) {
      this.state = st;
      if (typeof this.onstatechange === "function") this.onstatechange();
    }
    fireEndedSources() {
      for (const s of this.sources) {
        if (s.ended) continue;
        const endAt = s.stoppedAt !== null ? Math.min(s.stoppedAt, s.naturalEnd) : s.naturalEnd;
        if (this.currentTime >= endAt - 1e-9) {
          s.ended = true;
          if (typeof s.onended === "function") s.onended();
        }
      }
    }
  }

  const sandbox = {
    AudioContext: FakeAudioContext,
    AbortController,
    URLSearchParams,
    Set,
    Math,
    Number,
    Object,
    String,
    Error,
    isFinite,
    parseInt,
    parseFloat,
    performance: { now: () => fakeNowMs },
    Date: { now: () => fakeNowMs },
    setTimeout: setTimeoutFake,
    clearTimeout: clearTimeoutFake,
    setInterval: setIntervalFake,
    clearInterval: clearIntervalFake,
    fetch: (url, init) => fetchHandler(url, init, { setTimeoutFake, fakeNowMs })
  };
  sandbox.window = sandbox;
  vm.runInNewContext(playerSrc, sandbox);

  async function flushMicrotasks(rounds = 8) {
    for (let i = 0; i < rounds; i++) {
      await Promise.resolve();
    }
  }

  async function advanceMs(deltaMs) {
    const target = fakeNowMs + deltaMs;
    const step = 10;
    while (fakeNowMs < target) {
      const dt = Math.min(step, target - fakeNowMs);
      fakeNowMs += dt;
      for (const ctx of createdContexts) {
        if (ctx.state === "running") {
          ctx.currentTime += dt / 1000;
          ctx.fireEndedSources();
        }
      }
      // Run any due timers.
      let fired = true;
      while (fired) {
        fired = false;
        const due = [...timers.values()].filter((t) => t.at <= fakeNowMs).sort((a, b) => a.at - b.at);
        for (const t of due) {
          if (!timers.has(t.id)) continue;
          if (t.interval !== null) {
            t.at += t.interval;
          } else {
            timers.delete(t.id);
          }
          t.fn();
          fired = true;
        }
      }
      await flushMicrotasks();
    }
  }

  return {
    AmbixPlayer: sandbox.AmbixPlayer,
    createdContexts,
    advanceMs,
    flushMicrotasks,
    getNowMs: () => fakeNowMs
  };
}

function makeOkResponse(url, gainDB = 24.27531) {
  const qs = new URLSearchParams(url.split("?")[1] || "");
  const frames = parseInt(qs.get("frames") || "96000", 10);
  const headers = new Map([
    ["X-Frames", String(frames)],
    ["X-Gain-DB", gainDB.toFixed(2)],
    ["X-Auto-Gain", qs.get("gain") === "auto" ? "true" : "false"],
    ["X-Limited", "0"]
  ]);
  return {
    ok: true,
    status: 200,
    headers: { get: (k) => headers.get(k) ?? null },
    arrayBuffer: () => Promise.resolve({ frames })
  };
}

function makeErrResponse(status, msg) {
  return {
    ok: false,
    status,
    headers: { get: () => null },
    text: () => Promise.resolve(JSON.stringify({ error: msg }))
  };
}

async function testH2ExactAutoGainURL() {
  const urls = [];
  const h = makeHarness({
    fetchHandler: (url) => {
      urls.push(url);
      return Promise.resolve(makeOkResponse(url, 24.27531));
    }
  });
  const p = new h.AmbixPlayer({});
  p.setFile({ sessionID: "s1-abc", sampleRate: 48000, totalFrames: 48000 * 60, autoGainDB: 24.27531 });
  p.play(0, 1);
  await h.advanceMs(300);
  assert.ok(urls.length >= 2, `expected >= 2 chunks fetched, got ${urls.length}`);
  for (const u of urls) {
    const qs = new URLSearchParams(u.split("?")[1]);
    assert.equal(qs.get("gain"), "auto", `H2 violation: chunk URL sent gain=${qs.get("gain")} instead of auto`);
  }
  p.stop();
}

async function testH1StalledTracksDrainingAudioAndFailureFreezesAtStop() {
  let fetchCount = 0;
  const states = [];
  const h = makeHarness({
    fetchHandler: (url) => {
      fetchCount++;
      if (fetchCount <= 2) return Promise.resolve(makeOkResponse(url));
      return Promise.resolve(makeErrResponse(503, "server busy"));
    }
  });
  const p = new h.AmbixPlayer({
    onState: (st, msg, warn) => states.push({ st, msg, warn })
  });
  p.setFile({ sessionID: "s1-abc", sampleRate: 48000, totalFrames: 48000 * 60 });
  p.play(10, 1);
  await h.advanceMs(250);
  assert.equal(p.state, "stalled", "expected stalled after 3rd chunk 503 while 4 s of audio remain queued");
  const t0 = p.currentTimeS();
  await h.advanceMs(1000);
  const t1 = p.currentTimeS();
  assert.ok(t1 - t0 > 0.85 && t1 - t0 < 1.15, `H1 violation: playhead did not advance during stalled drain (t0=${t0}, t1=${t1})`);

  // Wait for retries to exhaust -> terminal failed; playhead should freeze near drained audio, NOT jump back to 10.0.
  await h.advanceMs(6000);
  assert.equal(p.state, "failed", "expected failed after MAX_RETRIES");
  const tFail = p.currentTimeS();
  assert.ok(tFail > 12.5 && tFail <= 14.05, `H1 violation: failed playhead jumped to ${tFail} instead of staying near drained audio`);
}

async function testH5ImmediateRateAndLengthMismatchWarnings() {
  const events = [];
  const h = makeHarness({
    ctxSampleRate: 44100,
    decodeLenOverride: 88199,
    fetchHandler: (url) => Promise.resolve(makeOkResponse(url))
  });
  const p = new h.AmbixPlayer({
    onState: (st, msg, warn) => events.push({ st, msg, warn })
  });
  p.setFile({ sessionID: "s1-abc", sampleRate: 48000, totalFrames: 48000 * 20 });
  p.play(0, 1);
  assert.ok(events.some((e) => e.warn.includes("44100 Hz")), "H5 violation: rateMismatchWarning not surfaced immediately");
  await h.advanceMs(100);
  assert.ok(p.stats.lengthMismatches >= 1, "expected length mismatch recorded");
  assert.ok(events.some((e) => e.warn.includes("88199")), "H5 violation: lengthMismatchWarning not surfaced immediately");
  p.stop();
}

async function testA1RapidSteerDragNeverStarves() {
  let completed = 0;
  let aborted = 0;
  const h = makeHarness({
    fetchHandler: (url, init, { setTimeoutFake }) => new Promise((resolve, reject) => {
      const delayMs = 35;
      const tid = setTimeoutFake(() => {
        completed++;
        resolve(makeOkResponse(url));
      }, delayMs);
      init.signal.addEventListener("abort", () => {
        aborted++;
        const e = new Error("aborted");
        e.name = "AbortError";
        reject(e);
      });
      void tid;
    })
  });
  const p = new h.AmbixPlayer({});
  p.setFile({ sessionID: "s1-abc", sampleRate: 48000, totalFrames: 48000 * 120 });
  p.play(0, 1);
  await h.advanceMs(250);
  assert.equal(p.state, "playing");

  // Simulate 60 Hz continuous slider drag for 3 seconds (180 rapid param changes).
  for (let i = 0; i < 180; i++) {
    p.setParams({ mode: "beam", az: -180 + i * 2 }, true);
    await h.advanceMs(16);
  }
  await h.advanceMs(200);
  assert.equal(p.state, "playing", "A1 violation: player did not stay playing under 60 Hz slider drag");
  assert.ok(p.stats.steersCompleted >= 40, `A1 violation: expected >=40 steers completed under 3 s drag, got ${p.stats.steersCompleted}`);
  assert.equal(p.stats.underruns, 0, `A1 violation: underruns=${p.stats.underruns} during 60 Hz drag`);
  assert.ok(p.activeSourceCount() >= 1, "A1 violation: audio sources starved to 0 during drag");
  p.stop();
}

async function testA3SuspendedContextHandled() {
  const events = [];
  const h = makeHarness({
    initialCtxState: "running",
    fetchHandler: (url) => Promise.resolve(makeOkResponse(url))
  });
  const p = new h.AmbixPlayer({
    onState: (st, msg) => events.push({ st, msg })
  });
  p.setFile({ sessionID: "s1-abc", sampleRate: 48000, totalFrames: 48000 * 30 });
  p.play(0, 1);
  await h.advanceMs(100);
  assert.equal(p.state, "playing");

  // Browser suspends AudioContext (e.g. OS sleep / tab background policy).
  h.createdContexts[0].setState("suspended");
  assert.equal(p.state, "stalled", "A3 violation: player stayed 'playing' while AudioContext suspended");
  assert.ok(p.errorMsg.toLowerCase().includes("paused by browser"), `unexpected A3 message: ${p.errorMsg}`);

  // Browser resumes AudioContext -> back to playing.
  h.createdContexts[0].setState("running");
  assert.equal(p.state, "playing", "A3 violation: player did not return to 'playing' when AudioContext resumed");
  p.stop();
}

async function testA4SlowServerDrainsStallsAndReanchorsCleanly() {
  let reqNum = 0;
  const h = makeHarness({
    fetchHandler: (url, init, { setTimeoutFake }) => new Promise((resolve, reject) => {
      reqNum++;
      // Chunk 1 fast (2 s of audio), chunk 2 very slow (3.5 s -> drains queue completely!).
      const delayMs = reqNum === 1 ? 10 : 3500;
      setTimeoutFake(() => {
        if (!init.signal.aborted) resolve(makeOkResponse(url));
      }, delayMs);
      init.signal.addEventListener("abort", () => {
        const e = new Error("aborted");
        e.name = "AbortError";
        reject(e);
      });
    })
  });
  const p = new h.AmbixPlayer({});
  p.setFile({ sessionID: "s1-abc", sampleRate: 48000, totalFrames: 48000 * 30 });
  p.play(0, 1);
  await h.advanceMs(100);
  assert.equal(p.state, "playing");

  // Advance 2.6 s -> first 2 s chunk finishes while chunk 2 is still in flight.
  await h.advanceMs(2600);
  assert.equal(p.state, "stalled", `A4 violation: expected stalled on slow-server drain, got ${p.state}`);
  assert.ok(p.errorMsg.includes("slow disk/network"), `unexpected A4 stall msg: ${p.errorMsg}`);
  const stalledPos = p.currentTimeS();
  await h.advanceMs(400);
  assert.equal(p.currentTimeS(), stalledPos, "A4 violation: playhead kept drifting through silence while drained");

  // Advance past 3.5 s -> slow chunk 2 arrives, re-anchors cleanly, and resumes playing without dropping chunk!
  await h.advanceMs(800);
  assert.equal(p.state, "playing", `A4 violation: did not recover to playing after slow chunk arrived (${p.state})`);
  assert.equal(p.stats.droppedLateChunks, 0, "A4 violation: slow chunk was dropped as late instead of re-anchored");
  assert.ok(p.activeSourceCount() >= 1, "A4 violation: no active source after re-anchor");
  p.stop();
}

async function testSessionConflictAnd400NoRetry() {
  let conflicts = 0;
  let calls = 0;
  const h = makeHarness({
    fetchHandler: () => {
      calls++;
      return Promise.resolve(makeErrResponse(409, "recording changed"));
    }
  });
  const p = new h.AmbixPlayer({ onSessionConflict: () => { conflicts++; } });
  p.setFile({ sessionID: "s1-old", sampleRate: 48000, totalFrames: 48000 * 10 });
  p.play(0, 1);
  await h.advanceMs(50);
  assert.equal(conflicts, 1, "expected 409 to trigger onSessionConflict");
  assert.equal(p.state, "idle");

  // 400 fails immediately without retries.
  calls = 0;
  const h2 = makeHarness({
    fetchHandler: () => {
      calls++;
      return Promise.resolve(makeErrResponse(400, "invalid filter"));
    }
  });
  const p2 = new h2.AmbixPlayer({});
  p2.setFile({ sessionID: "s2-abc", sampleRate: 48000, totalFrames: 48000 * 10 });
  p2.play(0, 1);
  await h2.advanceMs(500);
  assert.equal(p2.state, "failed");
  assert.equal(calls, 1, "expected 400 not to retry");
}

const tests = [
  ["H2 exact gain=auto URL", testH2ExactAutoGainURL],
  ["H1 stalled clock drain & failure freeze", testH1StalledTracksDrainingAudioAndFailureFreezesAtStop],
  ["H5 immediate rate & decode-length mismatch warnings", testH5ImmediateRateAndLengthMismatchWarnings],
  ["A1 60 Hz steer drag never starves audio", testA1RapidSteerDragNeverStarves],
  ["A3 suspended AudioContext -> stalled & resume", testA3SuspendedContextHandled],
  ["A4 slow-server drain -> stalled & clean re-anchor", testA4SlowServerDrainsStallsAndReanchorsCleanly],
  ["409 session conflict & 400 terminal failure", testSessionConflictAnd400NoRetry]
];

let passed = 0;
for (const [name, fn] of tests) {
  await fn();
  passed++;
  console.log(`PASS  ${name}`);
}
console.log(`\nAll ${passed}/${tests.length} AmbixPlayer logic tests passed.`);
