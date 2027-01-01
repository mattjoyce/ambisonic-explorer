#!/usr/bin/env node
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const repoRoot = path.resolve(path.dirname(new URL(import.meta.url).pathname), "..");
const chromeBin = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const W = 1470, H = 800;

function wait(ms) { return new Promise(r => setTimeout(r, ms)); }

class CDP {
  constructor(ws) {
    this.ws = ws;
    this.id = 0;
    this.pending = new Map();
    this.errors = [];
    ws.addEventListener("message", ev => {
      const msg = JSON.parse(ev.data);
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject } = this.pending.get(msg.id);
        this.pending.delete(msg.id);
        if (msg.error) reject(new Error(msg.error.message));
        else resolve(msg.result);
      } else if (msg.method === "Runtime.exceptionThrown") {
        this.errors.push("exception: " + (msg.params?.exceptionDetails?.text || JSON.stringify(msg.params)));
      } else if (msg.method === "Console.messageAdded" && msg.params?.message?.level === "error") {
        this.errors.push("console.error: " + msg.params.message.text);
      }
    });
  }
  send(method, params = {}) {
    const id = ++this.id;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }
  async eval(expr) {
    const r = await this.send("Runtime.evaluate", { expression: expr, returnByValue: true, awaitPromise: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.text);
    return r.result?.value;
  }
}

async function main() {
  const ambix = spawn(
    path.join(repoRoot, "ambix"),
    ["live", "--from-file", path.join(repoRoot, "fixtures/circles_pack2_797s_25s.wav"), "--no-browser", "--port", "0"],
    { cwd: repoRoot, stdio: ["ignore", "pipe", "pipe"] }
  );
  let ambixLogs = "";
  let url = "";
  const ready = new Promise((resolve, reject) => {
    const onData = buf => {
      ambixLogs += buf.toString();
      const m = ambixLogs.match(/http:\/\/127\.0\.0\.1:\d+/);
      if (m && !url) { url = m[0]; resolve(url); }
    };
    ambix.stdout.on("data", onData);
    ambix.stderr.on("data", onData);
    ambix.on("exit", code => { if (!url) reject(new Error("ambix exited " + code + ": " + ambixLogs)); });
  });

  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), "ambix-live-chrome-"));
  const chrome = spawn(chromeBin, [
    "--headless=new",
    "--remote-debugging-port=0",
    "--disable-audio-output",
    "--window-size="+W+","+H,
    "--user-data-dir=" + userDataDir,
    "about:blank"
  ], { stdio: ["ignore", "pipe", "pipe"] });

  let wsUrl = "";
  let chromeLogs = "";
  const chromeReady = new Promise((resolve, reject) => {
    chrome.stderr.on("data", buf => {
      chromeLogs += buf.toString();
      const m = chromeLogs.match(/DevTools listening on (ws:\/\/[^\s]+)/);
      if (m && !wsUrl) { wsUrl = m[1]; resolve(wsUrl); }
    });
    chrome.on("exit", code => { if (!wsUrl) reject(new Error("chrome exited " + code)); });
  });

  try {
    await Promise.all([ready, chromeReady]);
    const listPort = new URL(wsUrl).port;
    const targets = await (await fetch(`http://127.0.0.1:${listPort}/json/list`)).json();
    const page = targets.find(t => t.type === "page");
    const ws = new WebSocket(page.webSocketDebuggerUrl);
    await new Promise(r => ws.addEventListener("open", r));
    const cdp = new CDP(ws);
    await cdp.send("Page.enable");
    await cdp.send("Runtime.enable");
    await cdp.send("Console.enable");
    // Once at a normal screen and once at retina scale: the waterfall shares
    // its canvas with file mode's strip, and a leftover retina scale once drew
    // it at double size, pushing the NOW gutter off the right edge.
    for (const dpr of [1, 2]) {
      await cdp.send("Emulation.setDeviceMetricsOverride", { width: W, height: H, deviceScaleFactor: dpr, mobile: false });
      await cdp.send("Page.navigate", { url });
      // Wait for frames, not for a fixed time: a busy machine is slower to start.
      for (let i = 0; i < 60; i++) {
        await wait(500);
        const n = await cdp.eval(`(window.__AMBIX_STATE && window.__AMBIX_STATE().live && window.__AMBIX_STATE().live.framesReceived) || 0`).catch(() => 0);
        if (n >= 60) break;
      }
      const info = await cdp.eval(`(() => {
        const st = window.__AMBIX_STATE();
        const c = document.getElementById("specStrip");
        const x = c.getContext("2d");
        const px = (fx, fy) => Array.from(x.getImageData(Math.round(fx), Math.round(fy), 1, 1).data.slice(0, 3));
        const d = Math.min(2, window.devicePixelRatio || 1);
        const gutterW = Math.min(Math.round(c.width * 0.16), Math.round(74 * d));
        const xNow = c.width - gutterW;
        const side = document.getElementById("side").getBoundingClientRect();
        const dock = document.getElementById("dock").getBoundingClientRect();
        return {
          live: st.live, latencyText: document.getElementById("liveLatency").textContent,
          width: c.width, cssWidth: c.clientWidth, dpr: d,
          gutter: px(c.width - 4 * d, 24 * d),   // right edge of the NOW gutter: its flat panel colour
          playhead: px(xNow, c.height * 0.3),    // the bright NOW line
          gapPx: Math.round(dock.top - side.bottom)
        };
      })()`);
      console.log("dpr " + dpr + ":", JSON.stringify(info));
      assert.equal(cdp.errors.length, 0, "console/runtime errors: " + cdp.errors.join("; "));
      assert.ok(info.live && info.live.active && info.live.framesReceived >= 40, "live frames should be arriving");
      assert.equal(info.dpr, dpr);
      assert.equal(info.width, Math.round(info.cssWidth * dpr), "canvas is sized in device pixels");
      assert.deepEqual(info.gutter, [13, 22, 31], "the NOW gutter (#0d161f) reaches the right edge at dpr " + dpr);
      assert.ok(Math.min(...info.playhead) > 150, "the NOW playhead line is drawn at the gutter's left edge at dpr " + dpr);
      assert.match(info.latencyText || "", /^~\d+ ms/, "latency badge");
      assert.ok(info.gapPx >= 0 && info.gapPx <= 16, "side panel reaches the dock, gap " + info.gapPx);
    }
    console.log("ALL LIVE BROWSER CHECKS PASSED (0 errors)");
    ws.close();
  } finally {
    ambix.kill("SIGINT");
    chrome.kill("SIGKILL");
    fs.rmSync(userDataDir, { recursive: true, force: true });
  }
}

main().catch(err => {
  console.error(err);
  process.exit(1);
});
