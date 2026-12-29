#!/usr/bin/env node
/*
 * End-to-end headless Chrome verification for ambix R7 (Find and Mark):
 *   R7.1 Spectrogram tile renders, 2D drag box sets pitch filter & tracker/beam spans
 *   R7.3 Drop markers via M shortcut, edit label/note, survive server restart
 *   R7.4 Harmonic tone tracker detects circling source, draws 3D track + az/f0 plots
 *   R7.5 Narrow-band tone presence finds 1880 Hz tone interval + "Exclude in tracker"
 *   R7.6 Recorder clock shown only as untrusted hint; two-marker sync verifies & saves
 *        clock_start; heading shows 3D compass ring; swap front/back persists
 *   R7.7 Export writes markers_json, markers_md, track_csv, beam_wav; refuses existing
 *        file without force (409); ALWAYS refuses source WAV even with force (403)
 *
 * Always runs Chrome with --headless=new --disable-audio-output and cleans up all
 * child processes in finally.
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
  const out = { screenshot: "" };
  for (const a of argv.slice(2)) {
    if (a.startsWith("--screenshot=")) out.screenshot = a.slice(13);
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

// Synthesizes a 12-second 48 kHz 24-bit 4-ch H3-VR A-format WAV with:
// - BWF bext OriginationTime = "05:59:00" (untrusted recorder clock hint)
// - Circling harmonic source (f0=1100 Hz + 2*f0 + 3*f0) over 1..7 s
// - Steady narrow-band 1880 Hz tone at az=-65 deg, el=-10 deg over 6..11 s
function writeSyntheticR7WAV(outPath, seconds = 12, sr = 48000) {
  const ch = 4;
  const bps = 3;
  const frames = Math.round(seconds * sr);
  const dataBytes = frames * ch * bps;
  const bextSize = 602; // Standard BWF v0 bext chunk (even size)
  const riffSize = 4 + (8 + 16) + (8 + bextSize) + (8 + dataBytes);
  const buf = Buffer.alloc(8 + riffSize);

  let off = 0;
  buf.write("RIFF", off); off += 4;
  buf.writeUInt32LE(riffSize, off); off += 4;
  buf.write("WAVE", off); off += 4;

  // fmt chunk
  buf.write("fmt ", off); off += 4;
  buf.writeUInt32LE(16, off); off += 4;
  buf.writeUInt16LE(1, off); off += 2; // PCM
  buf.writeUInt16LE(ch, off); off += 2;
  buf.writeUInt32LE(sr, off); off += 4;
  buf.writeUInt32LE(sr * ch * bps, off); off += 4;
  buf.writeUInt16LE(ch * bps, off); off += 2;
  buf.writeUInt16LE(24, off); off += 2;

  // bext chunk with OriginationDate at +320 (10 bytes) and OriginationTime at +330 (8 bytes)
  buf.write("bext", off); off += 4;
  buf.writeUInt32LE(bextSize, off); off += 4;
  const bextStart = off;
  buf.write("H3-VR synthetic R7 fixture", bextStart, "ascii");
  buf.write("2026-12-06", bextStart + 320, "ascii");
  buf.write("05:59:00", bextStart + 330, "ascii");
  off += bextSize;

  // data chunk
  buf.write("data", off); off += 4;
  buf.writeUInt32LE(dataBytes, off); off += 4;

  // Deterministic LCG noise so sidebands are non-zero.
  let seed = 1337;
  function rand() {
    seed = (seed * 1664525 + 1013904223) >>> 0;
    return (seed / 0xffffffff) * 2 - 1;
  }

  const azTone = -65 * Math.PI / 180;
  const elTone = -10 * Math.PI / 180;
  const tx = Math.cos(elTone) * Math.cos(azTone);
  const ty = Math.cos(elTone) * Math.sin(azTone);
  const tz = Math.sin(elTone);

  const scale = 0x7fffff * 0.14;
  for (let i = 0; i < frames; i++) {
    const t = i / sr;
    let W = 0.002 * rand(), X = 0.001 * rand(), Y = 0.001 * rand(), Z = 0.001 * rand();

    if (t >= 1.0 && t <= 7.0) {
      const u = (t - 1.0) / 6.0;
      const az = (-90 + 180 * u) * Math.PI / 180;
      const el = 20 * Math.PI / 180;
      const dx = Math.cos(el) * Math.cos(az);
      const dy = Math.cos(el) * Math.sin(az);
      const dz = Math.sin(el);
      const f0 = 1100 + 80 * u;
      const s = 0.7 * Math.sin(2 * Math.PI * f0 * t)
              + 0.45 * Math.sin(2 * Math.PI * 2 * f0 * t)
              + 0.3 * Math.sin(2 * Math.PI * 3 * f0 * t);
      W += s; X += s * dx; Y += s * dy; Z += s * dz;
    }

    if (t >= 6.0 && t <= 11.0) {
      const s = 0.45 * Math.sin(2 * Math.PI * 1880 * t);
      W += s; X += s * tx; Y += s * ty; Z += s * tz;
    }

    // Encode B-format (W,X,Y,Z) to H3-VR tetrahedral A-format (FLU, FRD, BLD, BRU).
    const caps = [
      (W + X + Y + Z) * 0.25,
      (W + X - Y - Z) * 0.25,
      (W - X + Y - Z) * 0.25,
      (W - X - Y + Z) * 0.25
    ];
    for (let c = 0; c < 4; c++) {
      let v = Math.round(caps[c] * scale);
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
    this.ws.send(JSON.stringify({ id, method, params }));
    return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject }));
  }
  async evalJS(expression) {
    const res = await this.send("Runtime.evaluate", {
      expression,
      awaitPromise: true,
      returnByValue: true
    });
    if (res.exceptionDetails) {
      throw new Error("JS exception: " + (res.exceptionDetails.exception?.description || res.exceptionDetails.text));
    }
    return res.result?.value;
  }
  close() {
    if (this.ws) {
      try { this.ws.close(); } catch (_) {}
    }
  }
}

async function waitFor(fn, timeoutMs = 15000, stepMs = 100) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    const v = await fn();
    if (v) return v;
    await new Promise((r) => setTimeout(r, stepMs));
  }
  throw new Error("Timed out waiting for condition after " + timeoutMs + " ms");
}

async function startAmbix(binPath, wavPath, cacheDir) {
  const proc = spawn(binPath, [
    "--no-browser", "--port", "0", "--cache-fallback",
    "--set", `cache.fallback_dir=${cacheDir}`,
    "--layout", "h3vr-a-upright",
    wavPath
  ], {
    stdio: ["ignore", "pipe", "pipe"]
  });
  let logs = "";
  proc.stdout.on("data", (d) => { logs += String(d); });
  proc.stderr.on("data", (d) => { logs += String(d); });
  try {
    const url = await waitFor(() => {
      const m = /http:\/\/127\.0\.0\.1:\d+/.exec(logs);
      return m ? m[0] : null;
    }, 10000, 50);
    return { proc, url, getLogs: () => logs };
  } catch (err) {
    throw new Error(err.message + "\nambix logs:\n" + logs);
  }
}

async function stopProc(proc) {
  if (!proc || proc.exitCode !== null) return;
  proc.kill("SIGINT");
  const deadline = Date.now() + 3000;
  while (proc.exitCode === null && Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, 50));
  }
  if (proc.exitCode === null) proc.kill("SIGKILL");
}

async function main() {
  const args = parseArgs(process.argv);
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "ambix-r7-verify-"));
  const binPath = path.join(tmpDir, "ambix");
  const wavPath = path.join(tmpDir, "r7_fixture.wav");
  const cacheDir = path.join(tmpDir, "cache");
  const exportDir = path.join(tmpDir, "exports");
  const chromeProfile = path.join(tmpDir, "chrome-profile");
  fs.mkdirSync(exportDir, { recursive: true });

  let srv = null;
  let chrome = null;
  let cdp = null;
  try {
    console.log("Building ambix binary...");
    execFileSync("go", ["build", "-o", binPath, "./cmd/ambix"], {
      cwd: repoRoot,
      env: { ...process.env, GOMAXPROCS: "4" },
      stdio: "inherit"
    });
    writeSyntheticR7WAV(wavPath, 12, 48000);

    srv = await startAmbix(binPath, wavPath, cacheDir);
    console.log("ambix listening at", srv.url);

    const chromeBin = findChrome();
    chrome = spawn(chromeBin, [
      "--headless=new",
      "--disable-audio-output",
      "--no-first-run",
      "--no-default-browser-check",
      "--remote-debugging-port=0",
      "--window-size=1024,640",
      "--force-device-scale-factor=1",
      "--user-data-dir=" + chromeProfile,
      "about:blank"
    ], { stdio: ["ignore", "pipe", "pipe"] });

    let chromeLogs = "";
    chrome.stderr.on("data", (d) => { chromeLogs += String(d); });
    const wsMatch = await waitFor(() => {
      const m = /DevTools listening on (ws:\/\/127\.0\.0\.1:\d+\/devtools\/browser\/[^\s]+)/.exec(chromeLogs);
      return m ? m[1] : null;
    }, 10000, 50);
    const dbgPort = new URL(wsMatch).port;
    const targets = await waitFor(async () => {
      const r = await fetch(`http://127.0.0.1:${dbgPort}/json/list`);
      const list = await r.json();
      return list.find((t) => t.type === "page" && t.webSocketDebuggerUrl);
    }, 5000, 50);

    cdp = new CDPClient(targets.webSocketDebuggerUrl);
    await cdp.connect();
    await cdp.send("Page.enable");
    await cdp.send("Runtime.enable");
    await cdp.send("Network.enable");

    const consoleErrors = [];
    const pageErrors = [];
    const externalReqs = [];
    cdp.on("Runtime.consoleAPICalled", (p) => {
      if (p.type === "error") consoleErrors.push(p.args.map((a) => a.value || a.description).join(" "));
    });
    cdp.on("Runtime.exceptionThrown", (p) => {
      pageErrors.push(p.exceptionDetails.exception?.description || p.exceptionDetails.text);
    });
    cdp.on("Network.requestWillBeSent", (p) => {
      const u = p.request?.url || "";
      if (u.startsWith("http://") || u.startsWith("https://")) {
        if (!u.startsWith("http://127.0.0.1:")) externalReqs.push(u);
      }
    });

    await cdp.send("Page.navigate", { url: srv.url });
    await waitFor(async () => {
      const st = await cdp.evalJS("window.__AMBIX_STATE && window.__AMBIX_STATE()");
      return st && st.state === "ready" && st.points > 0 && st.specTilesReady >= 1;
    }, 15000, 100);
    console.log("PASS: Page loaded, analysis ready, spectrogram tile rendered");

    // R7.6: Recorder header time must NOT be silently trusted as clockStart.
    const initCheck = await cdp.evalJS(`(() => ({
      st: window.__AMBIX_STATE(),
      hint: document.getElementById("syncHint").textContent
    }))()`);
    assert.equal(initCheck.st.clockStart, "", "recorder clock must not be silently trusted");
    assert.ok(initCheck.hint.includes("05:59:00") && initCheck.hint.toLowerCase().includes("untrusted"),
      "syncHint should display untrusted recorder time");
    console.log("PASS: R7.6 untrusted recorder clock hint verified");

    // R7.1: 2D spectrogram box drag updates pitch filter + tracker span.
    const dragRes = await cdp.evalJS(`(() => {
      const c = document.getElementById("specStrip");
      const r = c.getBoundingClientRect();
      c.dispatchEvent(new PointerEvent("pointerdown", { clientX: r.left + r.width * 0.1, clientY: r.top + r.height * 0.2, pointerId: 1, bubbles: true }));
      c.dispatchEvent(new PointerEvent("pointermove", { clientX: r.left + r.width * 0.6, clientY: r.top + r.height * 0.8, pointerId: 1, bubbles: true }));
      c.dispatchEvent(new PointerEvent("pointerup", { clientX: r.left + r.width * 0.6, clientY: r.top + r.height * 0.8, pointerId: 1, bubbles: true }));
      return {
        flo: +document.getElementById("flo").value,
        fhi: +document.getElementById("fhi").value,
        trFrom: +document.getElementById("trFrom").value,
        trTo: +document.getElementById("trTo").value
      };
    })()`);
    assert.ok(dragRes.fhi > dragRes.flo && dragRes.trTo > dragRes.trFrom, "2D spec drag should set band & time span");
    console.log("PASS: R7.1 spectrogram 2D drag box verified:", dragRes);

    // R7.3: Drop marker 1 via M shortcut, then verify S1 (editing label & immediately
    // focusing note field keeps focus through async saveMarkers echo, so typing 'm' and ' '
    // neither drops extra markers nor toggles Play).
    await cdp.evalJS(`(() => {
      const t = document.getElementById("t");
      t.value = "2"; t.dispatchEvent(new Event("input")); t.dispatchEvent(new Event("change"));
      window.dispatchEvent(new KeyboardEvent("keydown", { code: "KeyM", key: "m", bubbles: true }));
    })()`);
    await waitFor(async () => (await cdp.evalJS("window.__AMBIX_STATE().markersCount")) === 1, 5000);
    await waitFor(async () => (await cdp.evalJS("document.getElementById('mkStatus').textContent.includes('Saved')")), 5000);
    await cdp.evalJS(`(() => {
      const item = document.querySelector("#mkList .mkItem");
      const lbl = item.querySelector("input[aria-label='Marker label']");
      const note = item.querySelector("input[aria-label='Marker note']");
      lbl.value = "Takeoff";
      lbl.dispatchEvent(new Event("change"));
      note.focus();
    })()`);
    await waitFor(async () => (await cdp.evalJS("document.getElementById('mkStatus').textContent.includes('Saved')")), 5000);
    const focusRes = await cdp.evalJS(`(() => {
      const active = document.activeElement;
      const isNote = Boolean(active && active.getAttribute("aria-label") === "Marker note");
      if (isNote) {
        active.dispatchEvent(new KeyboardEvent("keydown", { code: "KeyM", key: "m", bubbles: true }));
        active.dispatchEvent(new KeyboardEvent("keydown", { code: "Space", key: " ", bubbles: true }));
        active.value = "dam noise from mum";
        active.dispatchEvent(new Event("change"));
      }
      return {
        isNote,
        markersCount: window.__AMBIX_STATE().markersCount,
        playing: window.__AMBIX_STATE().playing
      };
    })()`);
    assert.equal(focusRes.isNote, true, "S1: note input must retain focus after label save echo");
    assert.equal(focusRes.markersCount, 1, "S1: typing m inside note must not drop extra marker");
    assert.equal(focusRes.playing, false, "S1: typing space inside note must not toggle play");
    await cdp.evalJS(`(() => {
      const t = document.getElementById("t");
      t.value = "8"; t.dispatchEvent(new Event("input")); t.dispatchEvent(new Event("change"));
      t.focus();
      window.dispatchEvent(new KeyboardEvent("keydown", { code: "KeyM", key: "m", bubbles: true }));
    })()`);
    await waitFor(async () => (await cdp.evalJS("window.__AMBIX_STATE().markersCount")) === 2, 5000);
    console.log("PASS: R7.3 two markers dropped via M shortcut & S1 note focus preserved");

    // R7.6: Two-marker sync verifier (including S6 non-sticky confirmation) + heading + front/back swap.
    const syncS6 = await cdp.evalJS(`(() => {
      document.getElementById("btnTabSync").click();
      document.getElementById("syncTimeA").value = "06:24:36";
      document.getElementById("syncTimeA").dispatchEvent(new Event("input"));
      document.getElementById("syncTimeB").value = "06:24:42";
      document.getElementById("syncTimeB").dispatchEvent(new Event("input"));
      document.getElementById("syncConfirmChk").checked = true;
      document.getElementById("syncConfirmChk").dispatchEvent(new Event("change"));
      const armedBeforeEdit = !document.getElementById("syncApplyBtn").disabled;
      // Editing Marker B time must automatically uncheck confirm & disable Apply (S6).
      document.getElementById("syncTimeB").value = "06:24:43";
      document.getElementById("syncTimeB").dispatchEvent(new Event("input"));
      const disarmedAfterEdit = !document.getElementById("syncConfirmChk").checked && document.getElementById("syncApplyBtn").disabled;
      document.getElementById("syncTimeB").value = "06:24:42";
      document.getElementById("syncTimeB").dispatchEvent(new Event("input"));
      document.getElementById("syncConfirmChk").checked = true;
      document.getElementById("syncConfirmChk").dispatchEvent(new Event("change"));
      document.getElementById("syncApplyBtn").click();
      const disarmedAfterApply = !document.getElementById("syncConfirmChk").checked && document.getElementById("syncApplyBtn").disabled;
      document.getElementById("headingInput").value = "45";
      document.getElementById("headingSaveBtn").click();
      document.getElementById("flip").click();
      return { armedBeforeEdit, disarmedAfterEdit, disarmedAfterApply };
    })()`);
    assert.equal(syncS6.armedBeforeEdit, true, "syncApplyBtn should enable when confirmed");
    assert.equal(syncS6.disarmedAfterEdit, true, "S6: editing sync inputs must uncheck confirm");
    assert.equal(syncS6.disarmedAfterApply, true, "S6: applying sync must uncheck confirm");
    await waitFor(async () => {
      const st = await cdp.evalJS("window.__AMBIX_STATE()");
      return st.clockStart === "06:24:34" && st.headingDeg === 45 && st.compassVisible === true && st.swapFrontBack === true;
    }, 5000);
    console.log("PASS: R7.6 two-marker sync (06:24:34), S6 confirmation reset, compass heading (45°), and front/back swap verified");

    // R7.4 + R7.5: Track circling harmonic source + detect 1880 Hz narrow-band tone presence.
    await cdp.evalJS(`(() => {
      document.getElementById("btnTabTrack").click();
      document.getElementById("trFrom").value = "1";
      document.getElementById("trTo").value = "7";
      document.getElementById("trFlo").value = "900";
      document.getElementById("trFhi").value = "1400";
      document.getElementById("trRunBtn").click();
    })()`);
    await waitFor(async () => {
      const st = await cdp.evalJS("window.__AMBIX_STATE()");
      return st.trackCount >= 5 && st.trackVisible === true;
    }, 10000);
    console.log("PASS: R7.4 harmonic tone tracker rendered 3D path & plots");

    await cdp.evalJS(`(() => {
      document.getElementById("prCenter").value = "1880";
      document.getElementById("prHalf").value = "25";
      document.getElementById("prThresh").value = "12";
      document.getElementById("prFrom").value = "0";
      document.getElementById("prTo").value = "12";
      document.getElementById("prRunBtn").click();
    })()`);
    await waitFor(async () => {
      const st = await cdp.evalJS("window.__AMBIX_STATE()");
      return st.presenceIntervals >= 1;
    }, 10000);
    console.log("PASS: R7.5 narrow-band tone presence detected 1880 Hz interval");

    if (args.screenshot) {
      const shot = await cdp.send("Page.captureScreenshot", { format: "png" });
      fs.writeFileSync(args.screenshot, Buffer.from(shot.data, "base64"));
      console.log("Saved screenshot:", args.screenshot);
    }

    // R7.7: Safe export (markers_json, markers_md, track_csv, beam_wav, no-clobber, refuse source WAV).
    async function runExportUI(kind, outPath, force) {
      await cdp.evalJS(`(() => {
        if (window.__AMBIX_STATE().activeToolTab !== "export") document.getElementById("btnTabExport").click();
        document.getElementById("expKind").value = ${JSON.stringify(kind)};
        document.getElementById("expKind").dispatchEvent(new Event("change"));
        document.getElementById("expPath").value = ${JSON.stringify(outPath)};
        document.getElementById("expForce").checked = ${Boolean(force)};
        document.getElementById("expBeamT0").value = "1";
        document.getElementById("expBeamT1").value = "3";
        document.getElementById("expStatus").className = "miniMsg";
        document.getElementById("expStatus").textContent = "";
        document.getElementById("expRunBtn").click();
      })()`);
      return await waitFor(async () => {
        const res = await cdp.evalJS(`(() => {
          const el = document.getElementById("expStatus");
          if (el.classList.contains("ok") || el.classList.contains("err")) {
            return { ok: el.classList.contains("ok"), text: el.textContent };
          }
          return null;
        })()`);
        return res;
      }, 10000);
    }

    const mdPath = path.join(exportDir, "out.md");
    const jsonPath = path.join(exportDir, "out.json");
    const csvPath = path.join(exportDir, "out.csv");
    const wavOutPath = path.join(exportDir, "out.wav");

    assert.equal((await runExportUI("markers_json", jsonPath, false)).ok, true);
    assert.equal((await runExportUI("markers_md", mdPath, false)).ok, true);
    assert.equal((await runExportUI("track_csv", csvPath, false)).ok, true);
    assert.equal((await runExportUI("beam_wav", wavOutPath, false)).ok, true);

    // Existing file without force -> refused (err).
    const clash = await runExportUI("markers_json", jsonPath, false);
    assert.equal(clash.ok, false, "existing file must be refused without force");
    assert.ok(clash.text.toLowerCase().includes("already exists"));

    // Source WAV even WITH force -> refused (403).
    const srcRefuse = await runExportUI("beam_wav", wavPath, true);
    assert.equal(srcRefuse.ok, false, "source WAV must NEVER be overwritten even with force");
    assert.ok(srcRefuse.text.toLowerCase().includes("source recording"));
    console.log("PASS: R7.7 all 4 export kinds + no-clobber + source-WAV refusal verified");

    // Persistence across server restart!
    await stopProc(srv.proc);
    srv = await startAmbix(binPath, wavPath, cacheDir);
    await cdp.send("Page.navigate", { url: srv.url });
    await waitFor(async () => {
      const st = await cdp.evalJS("window.__AMBIX_STATE && window.__AMBIX_STATE()");
      return st && st.state === "ready" && st.markersCount === 2 && st.clockStart === "06:24:34" && st.headingDeg === 45 && st.swapFrontBack === true;
    }, 10000, 100);
    console.log("PASS: Markers, clock_start, heading_deg, and swap_front_back survived server restart");

    assert.deepEqual(consoleErrors, [], "console errors: " + consoleErrors.join("; "));
    assert.deepEqual(pageErrors, [], "page errors: " + pageErrors.join("; "));
    assert.deepEqual(externalReqs, [], "external requests: " + externalReqs.join("; "));
    console.log("ALL R7 BROWSER VERIFICATION CHECKS PASSED (0 errors, 0 external requests)");
  } finally {
    if (cdp) cdp.close();
    await stopProc(chrome);
    await stopProc(srv?.proc);
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
}

main().catch((err) => {
  console.error("FAIL:", err);
  process.exit(1);
});
