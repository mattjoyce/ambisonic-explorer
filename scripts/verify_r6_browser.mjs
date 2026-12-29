#!/usr/bin/env node
/*
 * End-to-end headless Chrome verification for ambix R6 playback (R4.3 item 9, R6.6 M3).
 *
 * Verifies in real Chromium Web Audio + WebGL with zero external npm dependencies:
 *   1. OfflineAudioContext bit-exact chunk join (adjacent gain=auto chunks vs whole = 0.0).
 *   2. Live AudioContext sampleRate matches recording; zero decode-length mismatches.
 *   3. M1: #t slider thumb follows audio clock after click-seek (no focus-lock freeze).
 *   4. M2: Space toggles Play/Pause and ArrowRight steps +5 s even with #t focused.
 *   5. H3: Match-pitch with narrow/conflicting band (flo=100, fhi=500, hp=500) stays valid
 *      (zero HTTP 400s) and shows an explicit non-error info banner.
 *   6. 3D sphere click-to-steer + mode switch + pause teardown (0 active sources).
 *   7. Zero console errors, zero uncaught page errors, zero external network requests.
 *
 * Usage:
 *   node scripts/verify_r6_browser.mjs [--wav=/path/to/file.wav] [--duration=3] [--start=0]
 *
 * Without --wav, generates a 20 s synthetic 4-ch 48 kHz 24-bit WAV in a temporary directory.
 * Always launches Chrome with --disable-audio-output and cleans up all child processes on exit.
 */
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, "..");

function parseArgs(argv) {
  const out = { wav: "", duration: 3, start: 0 };
  for (const a of argv.slice(2)) {
    if (a.startsWith("--wav=")) out.wav = a.slice(6);
    else if (a.startsWith("--duration=")) out.duration = Math.max(1, parseFloat(a.slice(11)) || 3);
    else if (a.startsWith("--start=")) out.start = Math.max(0, parseFloat(a.slice(8)) || 0);
  }
  return out;
}

function findChrome() {
  const candidates = [
    process.env.CHROME_BIN,
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "/Applications/Chromium.app/Contents/MacOS/Chromium",
    "google-chrome",
    "chromium"
  ].filter(Boolean);
  for (const c of candidates) {
    if (c.startsWith("/") && fs.existsSync(c)) return c;
  }
  throw new Error("Could not find Chrome/Chromium binary (set CHROME_BIN)");
}

// Generate a 4-channel 48 kHz 24-bit PCM WAV with two directional tones for self-contained runs.
function writeSyntheticWAV(outPath, seconds = 20, sr = 48000) {
  const ch = 4;
  const bps = 3;
  const frames = Math.round(seconds * sr);
  const dataBytes = frames * ch * bps;
  const buf = Buffer.alloc(44 + dataBytes);
  buf.write("RIFF", 0);
  buf.writeUInt32LE(36 + dataBytes, 4);
  buf.write("WAVE", 8);
  buf.write("fmt ", 12);
  buf.writeUInt32LE(16, 16);
  buf.writeUInt16LE(1, 20); // PCM
  buf.writeUInt16LE(ch, 22);
  buf.writeUInt32LE(sr, 24);
  buf.writeUInt32LE(sr * ch * bps, 28);
  buf.writeUInt16LE(ch * bps, 32);
  buf.writeUInt16LE(24, 34);
  buf.write("data", 36);
  buf.writeUInt32LE(dataBytes, 40);

  let off = 44;
  const scale = 0x7fffff * 0.12;
  for (let i = 0; i < frames; i++) {
    const t = i / sr;
    const s1 = Math.sin(2 * Math.PI * 1200 * t);
    const s2 = 0.5 * Math.sin(2 * Math.PI * 2400 * t);
    const vals = [s1 + s2, s1 - 0.5 * s2, 0.7 * s1 + s2, -0.6 * s1 + 0.8 * s2];
    for (let c = 0; c < ch; c++) {
      let v = Math.round(vals[c] * scale);
      if (v < -0x800000) v = -0x800000;
      if (v > 0x7fffff) v = 0x7fffff;
      if (v < 0) v += 0x1000000;
      buf[off++] = v & 0xff;
      buf[off++] = (v >> 8) & 0xff;
      buf[off++] = (v >> 16) & 0xff;
    }
  }
  fs.writeFileSync(outPath, buf);
}

class CDPClient {
  constructor(wsURL) {
    this.wsURL = wsURL;
    this.nextId = 1;
    this.pending = new Map();
    this.listeners = new Map();
  }
  async connect() {
    this.ws = new WebSocket(this.wsURL);
    await new Promise((resolve, reject) => {
      this.ws.addEventListener("open", resolve, { once: true });
      this.ws.addEventListener("error", reject, { once: true });
    });
    this.ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data));
      if (msg.id) {
        const p = this.pending.get(msg.id);
        if (p) {
          this.pending.delete(msg.id);
          if (msg.error) p.reject(new Error(msg.error.message));
          else p.resolve(msg.result);
        }
      } else if (msg.method) {
        const list = this.listeners.get(msg.method);
        if (list) list.forEach((fn) => fn(msg.params));
      }
    });
  }
  on(method, fn) {
    if (!this.listeners.has(method)) this.listeners.set(method, []);
    this.listeners.get(method).push(fn);
  }
  send(method, params = {}) {
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }
  async evalJS(expression) {
    const res = await this.send("Runtime.evaluate", {
      expression,
      awaitPromise: true,
      returnByValue: true
    });
    if (res.exceptionDetails) {
      throw new Error(`Page eval error: ${res.exceptionDetails.text || JSON.stringify(res.exceptionDetails)}`);
    }
    return res.result ? res.result.value : undefined;
  }
  close() {
    try { this.ws.close(); } catch (_) {}
  }
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function killProc(proc) {
  if (!proc || proc.killed || proc.exitCode !== null) return;
  try { proc.kill("SIGTERM"); } catch (_) {}
  setTimeout(() => {
    if (proc.exitCode === null) {
      try { proc.kill("SIGKILL"); } catch (_) {}
    }
  }, 400).unref();
}

async function main() {
  const args = parseArgs(process.argv);
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "ambix-r6-verify-"));
  const binPath = path.join(tmpDir, "ambix");
  const cacheDir = path.join(tmpDir, "cache");
  const chromeProfile = path.join(tmpDir, "chrome-profile");
  fs.mkdirSync(cacheDir, { recursive: true });
  fs.mkdirSync(chromeProfile, { recursive: true });

  let wavPath = args.wav;
  if (!wavPath) {
    wavPath = path.join(tmpDir, "synth.wav");
    writeSyntheticWAV(wavPath, Math.max(20, args.duration + 12), 48000);
  }

  let srv = null;
  let chrome = null;
  let cdp = null;

  const cleanup = () => {
    if (cdp) { cdp.close(); cdp = null; }
    killProc(chrome);
    killProc(srv);
    try { fs.rmSync(tmpDir, { recursive: true, force: true }); } catch (_) {}
  };
  process.on("SIGINT", () => { cleanup(); process.exit(130); });
  process.on("SIGTERM", () => { cleanup(); process.exit(143); });

  try {
    // 1. Build ambix binary with bounded GOMAXPROCS.
    execFileSync("go", ["build", "-o", binPath, "./cmd/ambix"], {
      cwd: repoRoot,
      env: { ...process.env, GOMAXPROCS: "4" },
      stdio: "inherit"
    });

    // 2. Start ambix server on ephemeral loopback port.
    const srvArgs = [
      "--no-browser", "--port", "0", "--cache-fallback",
      "--set", `cache.fallback_dir=${cacheDir}`
    ];
    if (!args.wav) srvArgs.push("--layout", "h3vr-a-upright");
    srvArgs.push(wavPath);
    srv = spawn(binPath, srvArgs, { stdio: ["ignore", "pipe", "pipe"] });

    const serverURL = await new Promise((resolve, reject) => {
      let buf = "";
      const timer = setTimeout(() => reject(new Error("ambix server did not print URL within 15s")), 15000);
      const onData = (d) => {
        buf += d.toString();
        const m = buf.match(/http:\/\/127\.0\.0\.1:\d+/);
        if (m) {
          clearTimeout(timer);
          resolve(m[0]);
        }
      };
      srv.stdout.on("data", onData);
      srv.stderr.on("data", onData);
      srv.once("exit", (code) => {
        clearTimeout(timer);
        reject(new Error(`ambix exited early (${code}): ${buf}`));
      });
    });

    // 3. Launch headless Chrome (non-detached, --disable-audio-output, small viewport).
    const chromeBin = findChrome();
    chrome = spawn(chromeBin, [
      "--headless=new",
      "--disable-audio-output",
      "--window-size=800,500",
      "--force-device-scale-factor=1",
      "--no-first-run",
      "--no-default-browser-check",
      "--autoplay-policy=no-user-gesture-required",
      "--remote-debugging-port=0",
      `--user-data-dir=${chromeProfile}`,
      "about:blank"
    ], { stdio: ["ignore", "pipe", "pipe"] });

    const browserWs = await new Promise((resolve, reject) => {
      let errBuf = "";
      const timer = setTimeout(() => reject(new Error("Chrome did not expose DevTools WS within 15s")), 15000);
      chrome.stderr.on("data", (d) => {
        errBuf += d.toString();
        const m = errBuf.match(/DevTools listening on (ws:\/\/[^\s]+)/);
        if (m) {
          clearTimeout(timer);
          resolve(m[1]);
        }
      });
      chrome.once("exit", (code) => {
        clearTimeout(timer);
        reject(new Error(`Chrome exited early (${code}): ${errBuf}`));
      });
    });

    const dbgPort = new URL(browserWs).port;
    const targets = await (await fetch(`http://127.0.0.1:${dbgPort}/json/list`)).json();
    const pageTarget = targets.find((t) => t.type === "page" && t.webSocketDebuggerUrl);
    assert.ok(pageTarget, "no page target in headless Chrome");

    cdp = new CDPClient(pageTarget.webSocketDebuggerUrl);
    await cdp.connect();
    await cdp.send("Page.enable");
    await cdp.send("Runtime.enable");
    await cdp.send("Network.enable");

    const consoleErrors = [];
    const pageErrors = [];
    const externalReqs = [];
    const http400s = [];

    cdp.on("Runtime.consoleAPICalled", (p) => {
      if (p.type === "error") consoleErrors.push(p.args.map((a) => a.value ?? a.description).join(" "));
    });
    cdp.on("Runtime.exceptionThrown", (p) => {
      pageErrors.push(p.exceptionDetails?.text || "exception");
    });
    cdp.on("Network.requestWillBeSent", (p) => {
      const u = p.request?.url || "";
      if (u.startsWith("http") && !u.startsWith(serverURL)) externalReqs.push(u);
    });
    cdp.on("Network.responseReceived", (p) => {
      if (p.response?.status === 400 && (p.response.url || "").includes("/api/audio")) {
        http400s.push(p.response.url);
      }
    });

    await cdp.send("Page.navigate", { url: `${serverURL}/?t=${args.start}` });
    for (let i = 0; i < 60; i++) {
      const ready = await cdp.evalJS("Boolean(window.__AMBIX_STATE && window.__AMBIX_STATE().dur > 0.5)");
      if (ready) break;
      await sleep(100);
    }

    // 4. OfflineAudioContext bit-exact join with gain=auto (H2 + R4.3 item 9).
    const joinRes = await cdp.evalJS(`(async () => {
      const st = window.__AMBIX_STATE();
      const sr = st.sampleRate;
      const sid = encodeURIComponent(st.sessionID);
      const q = (sf, fr) => fetch('/api/audio?start_frame=' + sf + '&frames=' + fr + '&mode=beam&az=-45&el=10&pattern=0.5&hp=150&gain=auto&session_id=' + sid).then(r => r.arrayBuffer());
      const [wholeBuf, partABuf, partBBuf] = await Promise.all([q(0, sr * 2), q(0, sr), q(sr, sr)]);
      const renderWhole = async (bufs) => {
        const off = new OfflineAudioContext(1, sr * 2, sr);
        let cursor = 0;
        for (const ab of bufs) {
          const dec = await off.decodeAudioData(ab.slice(0));
          const s = off.createBufferSource();
          s.buffer = dec;
          s.connect(off.destination);
          s.start(cursor / sr);
          cursor += dec.length;
        }
        return (await off.startRendering()).getChannelData(0);
      };
      const w = await renderWhole([wholeBuf]);
      const j = await renderWhole([partABuf, partBBuf]);
      let maxDiff = 0;
      for (let i = 0; i < w.length; i++) {
        const d = Math.abs(w[i] - j[i]);
        if (d > maxDiff) maxDiff = d;
      }
      return { sr, len: w.length, maxDiff };
    })()`);
    assert.equal(joinRes.maxDiff, 0, `OfflineAudioContext join maxDiff=${joinRes.maxDiff}, expected 0`);
    console.log(`PASS  OfflineAudioContext bit-exact join (${joinRes.len} frames @ ${joinRes.sr} Hz, maxDiff=0)`);

    // 5. Start live playback and verify AudioContext sampleRate + M1 (#t slider tracking after click-seek).
    await cdp.evalJS(`document.getElementById('play').click()`);
    for (let i = 0; i < 40; i++) {
      const st = await cdp.evalJS("window.__AMBIX_STATE()");
      if (st.playerState === "playing") break;
      await sleep(100);
    }
    const stPlay = await cdp.evalJS("window.__AMBIX_STATE()");
    assert.equal(stPlay.playerState, "playing", `expected playing, got ${stPlay.playerState}`);
    assert.equal(stPlay.ctxSampleRate, stPlay.sampleRate, "AudioContext sampleRate mismatch");

    // Simulate click-seek on #t slider (focuses #t, fires input + change) and verify #t keeps moving (M1).
    await cdp.evalJS(`(() => {
      const t = document.getElementById('t');
      t.focus();
      t.value = '2.0';
      t.dispatchEvent(new Event('input', { bubbles: true }));
      t.dispatchEvent(new Event('change', { bubbles: true }));
    })()`);
    await sleep(900);
    const m1 = await cdp.evalJS(`({
      activeId: document.activeElement ? document.activeElement.id : '',
      sliderVal: parseFloat(document.getElementById('t').value),
      now: window.__AMBIX_STATE().now,
      state: window.__AMBIX_STATE().playerState
    })`);
    assert.equal(m1.state, "playing");
    assert.ok(m1.sliderVal > 2.4 && Math.abs(m1.sliderVal - m1.now) < 0.2,
      `M1 violation: #t slider stuck at ${m1.sliderVal} while now=${m1.now}`);
    console.log(`PASS  M1 #t slider follows audio after seek (slider=${m1.sliderVal.toFixed(2)}s, now=${m1.now.toFixed(2)}s)`);

    // 6. M2: even if #t is focused, ArrowRight steps +5 s and Space pauses/resumes.
    const m2 = await cdp.evalJS(`(async () => {
      const t = document.getElementById('t');
      t.focus();
      const beforeArrow = window.__AMBIX_STATE().now;
      t.dispatchEvent(new KeyboardEvent('keydown', { code: 'ArrowRight', key: 'ArrowRight', bubbles: true, cancelable: true }));
      const afterArrow = window.__AMBIX_STATE().now;
      t.focus();
      t.dispatchEvent(new KeyboardEvent('keydown', { code: 'Space', key: ' ', bubbles: true, cancelable: true }));
      const afterSpace1 = window.__AMBIX_STATE().playing;
      t.focus();
      t.dispatchEvent(new KeyboardEvent('keydown', { code: 'Space', key: ' ', bubbles: true, cancelable: true }));
      const afterSpace2 = window.__AMBIX_STATE().playing;
      return { beforeArrow, afterArrow, afterSpace1, afterSpace2 };
    })()`);
    assert.ok(m2.afterArrow >= m2.beforeArrow + 4.5, `M2 violation: ArrowRight on #t moved ${m2.beforeArrow} -> ${m2.afterArrow}`);
    assert.equal(m2.afterSpace1, false, "M2 violation: Space on #t did not pause");
    assert.equal(m2.afterSpace2, true, "M2 violation: Space on #t did not resume");
    console.log(`PASS  M2 keyboard shortcuts work with #t focused (ArrowRight +${(m2.afterArrow - m2.beforeArrow).toFixed(1)}s, Space toggle)`);

    for (let i = 0; i < 40; i++) {
      const st = await cdp.evalJS("window.__AMBIX_STATE()");
      if (st.playerState === "playing") break;
      await sleep(100);
    }

    // 7. H3: Match-pitch with flo=100, fhi=500, hp=500 must NOT cause HTTP 400 or fail playback.
    await cdp.evalJS(`(() => {
      const flo = document.getElementById('flo');
      const fhi = document.getElementById('fhi');
      const hp = document.getElementById('audHp');
      const mp = document.getElementById('audMatchPitch');
      flo.value = '100';
      fhi.value = '500';
      hp.value = '500';
      hp.dispatchEvent(new Event('input', { bubbles: true }));
      mp.checked = true;
      mp.dispatchEvent(new Event('change', { bubbles: true }));
    })()`);
    await sleep(400);
    const h3 = await cdp.evalJS(`({
      state: window.__AMBIX_STATE().playerState,
      bannerClass: document.getElementById('audState').className,
      bannerText: document.getElementById('audState').textContent
    })`);
    assert.equal(h3.state, "playing", `H3 violation: player left playing (${h3.state})`);
    assert.ok(h3.bannerText.includes("<50 Hz"), `H3 violation: narrow-band bypass notice missing (${h3.bannerText})`);
    assert.equal(http400s.length, 0, `H3 violation: received HTTP 400 on /api/audio: ${http400s.join(", ")}`);
    console.log(`PASS  H3 match-pitch + high-pass filter guard (0 HTTP 400s, notice: "${h3.bannerText}")`);

    // 8. 3D sphere click-to-steer + mode switch + soak for args.duration seconds.
    await cdp.evalJS(`window.__AMBIX_AIM(60, 15)`);
    await sleep(300);
    await cdp.evalJS(`document.getElementById('audStereoW').click()`);
    await sleep(Math.max(300, Math.round(args.duration * 1000)));
    const stSoak = await cdp.evalJS("window.__AMBIX_STATE()");
    assert.equal(stSoak.playerState, "playing");
    assert.ok(stSoak.stats.steersCompleted >= 2, `expected >=2 steers, got ${stSoak.stats.steersCompleted}`);
    assert.equal(stSoak.stats.lengthMismatches, 0, "unexpected decode length mismatches");

    // 9. Pause teardown: 0 active sources.
    await cdp.evalJS(`document.getElementById('play').click()`);
    await sleep(150);
    const stPaused = await cdp.evalJS("window.__AMBIX_STATE()");
    assert.equal(stPaused.playing, false);
    assert.equal(stPaused.activeSources, 0, `stray sources after pause: ${stPaused.activeSources}`);
    assert.equal(consoleErrors.length, 0, `console errors: ${consoleErrors.join("; ")}`);
    assert.equal(pageErrors.length, 0, `page errors: ${pageErrors.join("; ")}`);
    assert.equal(externalReqs.length, 0, `external requests: ${externalReqs.join("; ")}`);

    console.log(`PASS  Steer + soak (${args.duration}s, steers=${stSoak.stats.steersCompleted}, maxSync=${stSoak.maxSyncDiffMs.toFixed(1)}ms, 0 stray sources, 0 errors)`);
    console.log("\nAll R6 browser verification checks passed.");
  } finally {
    cleanup();
  }
}

main().catch((err) => {
  console.error("FAIL:", err);
  process.exit(1);
});
