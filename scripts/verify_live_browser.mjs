#!/usr/bin/env node
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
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

// checkDrags drives the mouse over the live waterfall: drag the playhead back,
// snap it to NOW from the gutter, click to place it, and drag a box to set
// the pitch filter.
async function checkDrags(cdp, dpr) {
  const g = await cdp.eval(`(() => {
    const c = document.getElementById("specStrip");
    const r = c.getBoundingClientRect();
    const gutterW = Math.min(Math.round(r.width * 0.16), 74);
    return { left: r.left, top: r.top, w: r.width, h: r.height, xNow: Math.max(40, r.width - gutterW),
             maxHz: +document.getElementById("fhi").max };
  })()`);
  const mouse = (type, x, y) => cdp.send("Input.dispatchMouseEvent", {
    type, x: g.left + x, y: g.top + y, button: "left", buttons: type === "mouseReleased" ? 0 : 1, clickCount: 1,
  });
  const drag = async (x0, y0, x1, y1) => {
    await mouse("mousePressed", x0, y0);
    for (let i = 1; i <= 5; i++) await mouse("mouseMoved", x0 + (x1 - x0) * i / 5, y0 + (y1 - y0) * i / 5);
    await mouse("mouseReleased", x1, y1);
  };
  const ago = () => cdp.eval(`window.__AMBIX_STATE().live.viewAgoS`);
  const band = () => cdp.eval(`[+document.getElementById("flo").value, +document.getElementById("fhi").value]`);
  const yMid = g.h * 0.12; // clear of both filter lines

  await drag(g.xNow, yMid, g.xNow * 0.5, yMid);
  const back = await ago();
  assert.ok(Math.abs(back - 15) < 1, "dragging the playhead to the middle looks back about 15 s, got " + back + " at dpr " + dpr);
  const domBack = await cdp.eval(`window.__AMBIX_STATE().live.domText`);
  assert.match(domBack, /^1[45]\.\d s ago · /, "the bearing readout describes the playhead's moment and says how far back, got: " + domBack);
  const caret = await cdp.eval(`(() => {
    const c = document.getElementById("specStrip");
    const d = Math.min(2, window.devicePixelRatio || 1);
    return Array.from(c.getContext("2d").getImageData(Math.round(${g.xNow * 0.5} * d), 2 * d, 1, 1).data.slice(0, 3));
  })()`);
  assert.deepEqual(caret, [92, 224, 158], "the playhead caret is drawn where it was dragged at dpr " + dpr);

  await drag(g.xNow + 20, yMid, g.xNow + 20, yMid);
  assert.equal(await ago(), 0, "a press in the NOW gutter returns the playhead to NOW");
  await wait(200);
  assert.doesNotMatch(await cdp.eval(`window.__AMBIX_STATE().live.domText`), /s ago/, "back at NOW the readout is live again");

  await drag(g.xNow * 0.8, yMid, g.xNow * 0.8, yMid);
  const clicked = await ago();
  assert.ok(Math.abs(clicked - 6) < 1, "a click places the playhead, about 6 s back, got " + clicked);
  await drag(g.xNow + 20, yMid, g.xNow + 20, yMid);

  // Drag the dashed tail of the trail from 3 s to a third of the way back (10 s).
  const winv = () => cdp.eval(`document.getElementById("winv").textContent`);
  assert.equal(await winv(), "3 s", "live trail starts at 3 s");
  await drag(g.xNow * 0.9, yMid, g.xNow * (2 / 3), yMid);
  const trail = parseFloat(await winv());
  assert.ok(Math.abs(trail - 10) <= 0.6, "dragging the trail's tail to a third back sets about 10 s, got " + trail);
  assert.equal(await ago(), 0, "the trail drag leaves the playhead at NOW");
  await drag(g.xNow * (2 / 3), yMid, g.xNow * 0.9, yMid);
  assert.equal(await winv(), "3 s", "dragging it back restores 3 s");

  const before = await band();
  await drag(100, g.h * 0.25, 300, g.h * 0.75);
  const [lo, hi] = await band();
  assert.ok(Math.abs(lo - 0.25 * g.maxHz) <= 150 && Math.abs(hi - 0.75 * g.maxHz) <= 150,
    "a dragged box sets the pitch filter to its bottom and top, got " + lo + "-" + hi + " of " + g.maxHz + " (was " + before + ")");
  assert.equal(await ago(), 0, "the box drag leaves the playhead at NOW");
  console.log("  drags ok: playhead back " + back.toFixed(1) + " s, click " + clicked.toFixed(1) + " s, box filter " + lo + "-" + hi + " Hz");
}

// checkHelp hovers a label and uses a "?" mark: the tip must appear with the
// description and explanation, pin on click and close on Escape.
async function checkHelp(cdp, dpr) {
  const at = sel => cdp.eval(`(() => { const el = document.querySelector(${JSON.stringify(sel)}); el.scrollIntoView({ block: "center" });
    const r = el.getBoundingClientRect();
    return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; })()`);
  const tip = () => cdp.eval(`(() => { const t = document.getElementById("tip"); return { hidden: t.hidden, text: t.textContent, pinned: t.classList.contains("pinned") }; })()`);
  const marks = await cdp.eval(`document.querySelectorAll(".qMark").length`);
  assert.ok(marks >= 12, "concept labels carry a question mark, found " + marks);

  const lbl = await at('label[for="minDir"] .lblTxt');
  await cdp.send("Input.dispatchMouseEvent", { type: "mouseMoved", x: lbl.x, y: lbl.y });
  await wait(600);
  let t = await tip();
  assert.ok(!t.hidden && /one clear direction/.test(t.text) && /diffuse/.test(t.text), "hovering Min directness explains it, got: " + t.text);
  await cdp.send("Input.dispatchMouseEvent", { type: "mouseMoved", x: 700, y: 300 });
  await wait(100);
  assert.ok((await tip()).hidden, "the tip goes away when the pointer leaves");

  const q = await at('label[for="minSnr"] .qMark');
  for (const type of ["mousePressed", "mouseReleased"]) {
    await cdp.send("Input.dispatchMouseEvent", { type, x: q.x, y: q.y, button: "left", buttons: type === "mousePressed" ? 1 : 0, clickCount: 1 });
  }
  await cdp.send("Input.dispatchMouseEvent", { type: "mouseMoved", x: 700, y: 300 });
  await wait(100);
  t = await tip();
  assert.ok(!t.hidden && t.pinned && /median/.test(t.text), "clicking a question mark pins its explanation, got: " + JSON.stringify(t));
  await cdp.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
  assert.ok((await tip()).hidden, "Escape closes a pinned tip");
  if (process.env.LIVE_CHECK_SHOT) {
    // Pin a tip for the picture: taking a screenshot ends a plain hover.
    await cdp.eval(`document.querySelector('label[for="minDir"] .qMark').click()`);
    const shot = await cdp.send("Page.captureScreenshot", { format: "png" });
    fs.writeFileSync(process.env.LIVE_CHECK_SHOT + "@" + dpr + ".png", Buffer.from(shot.data, "base64"));
    await cdp.eval(`document.querySelector('label[for="minDir"] .qMark').click()`);
  }
  console.log("  help ok: " + marks + " question marks, hover and pinned tips shown");
}

// checkBearing reads the dominant-bearing line as the looped fixture passes
// 7.5 to 8.5 s, where the quadcopter is on the mic's right at about -60
// degrees (SPEC.md 10, item 7). Direction is the product: test it with numbers.
async function checkBearing(cdp) {
  const seen = [];
  for (let i = 0; i < 300; i++) {
    const st = await cdp.eval(`(() => { const l = window.__AMBIX_STATE().live; return { t: l.liveTimeS, dom: l.domText }; })()`);
    if (st.t >= 7.5 && st.t <= 8.6) seen.push(st.dom);
    if (st.t > 8.6) break;
    await wait(80);
  }
  const az = seen.map(d => /^RIGHT · Az (-\d+)°/.exec(d)).filter(Boolean).map(m => +m[1]);
  assert.ok(az.length >= 3, "the bearing line should read RIGHT while the quad is on the right (7.5-8.5 s), saw: " + JSON.stringify(seen));
  const mean = az.reduce((a, b) => a + b, 0) / az.length;
  assert.ok(Math.abs(mean - -60) <= 25, "mean live bearing over 7.5-8.5 s is " + mean.toFixed(0) + " degrees, want -60 within 25");
  console.log("  bearing ok: " + az.length + " readings on the right, mean " + mean.toFixed(0) + " degrees (fixture: -60)");
}

// checkFreezeGap freezes for a second and resumes: the waterfall must show
// the missing second as a gap, not close it up as if no time had passed.
async function checkFreezeGap(cdp) {
  const gaps = () => cdp.eval(`window.__AMBIX_STATE().live.gapCols`);
  const before = await gaps();
  await cdp.eval(`document.getElementById("liveFreezeBtn").click()`);
  await wait(1000);
  await cdp.eval(`document.getElementById("liveFreezeBtn").click()`);
  await wait(400);
  const added = (await gaps()) - before;
  assert.ok(added >= 14 && added <= 30, "a 1 s freeze should leave about 20 gap columns on the waterfall, got " + added);
  console.log("  freeze ok: " + added + " gap columns for a 1 s freeze");
}

// checkServerGone kills ambix: the page must say it has lost the link and
// stop showing the last picture as live.
async function checkServerGone(cdp, ambix) {
  ambix.kill("SIGTERM");
  let st = null;
  for (let i = 0; i < 40; i++) {
    await wait(250);
    st = await cdp.eval(`(() => ({ link: window.__AMBIX_STATE().live.link, badge: document.getElementById("liveBadgeTxt").textContent,
      banner: document.getElementById("statusText").textContent, dom: document.getElementById("liveDom").textContent }))()`);
    if (st.link === "disconnected") break;
  }
  assert.equal(st.link, "disconnected", "after ambix stops the page should report the lost link, got " + JSON.stringify(st));
  assert.equal(st.badge, "DISCONNECTED");
  assert.match(st.banner, /ambix/i, "the banner should say what to do");
  assert.equal(st.dom, "No live signal", "the bearing line must not keep its last value");
  console.log("  lost link ok: badge " + st.badge + ", banner: " + st.banner);
}

async function main() {
  // Build the binary under test from the working tree: the page's scripts
  // are embedded in it, so a stale ./ambix would test stale code.
  const binDir = fs.mkdtempSync(path.join(os.tmpdir(), "ambix-live-bin-"));
  const ambixBin = path.join(binDir, "ambix");
  execFileSync("go", ["build", "-o", ambixBin, "./cmd/ambix"], { cwd: repoRoot, stdio: "inherit" });
  const ambix = spawn(
    ambixBin,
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
          playhead: px(xNow, 2 * d),             // the solid caret at the top of the NOW playhead
          gapPx: Math.round(dock.top - side.bottom)
        };
      })()`);
      console.log("dpr " + dpr + ":", JSON.stringify(info));
      assert.equal(cdp.errors.length, 0, "console/runtime errors: " + cdp.errors.join("; "));
      assert.ok(info.live && info.live.active && info.live.framesReceived >= 40, "live frames should be arriving");
      assert.equal(info.dpr, dpr);
      assert.equal(info.width, Math.round(info.cssWidth * dpr), "canvas is sized in device pixels");
      assert.deepEqual(info.gutter, [13, 22, 31], "the NOW gutter (#0d161f) reaches the right edge at dpr " + dpr);
      assert.deepEqual(info.playhead, [92, 224, 158], "the NOW playhead caret (#5ce09e) is at the gutter's left edge at dpr " + dpr);
      if (dpr === 1) await checkBearing(cdp);
      await checkDrags(cdp, dpr);
      await checkFreezeGap(cdp);
      await checkHelp(cdp, dpr);
      assert.match(info.latencyText || "", /^~\d+ ms/, "latency badge");
      assert.ok(info.gapPx >= 0 && info.gapPx <= 16, "side panel reaches the dock, gap " + info.gapPx);
    }
    cdp.errors.length = 0; // the lost connection below logs a network error by design
    await checkServerGone(cdp, ambix);
    console.log("ALL LIVE BROWSER CHECKS PASSED (0 errors)");
    ws.close();
  } finally {
    ambix.kill("SIGINT");
    chrome.kill("SIGKILL");
    fs.rmSync(userDataDir, { recursive: true, force: true });
    fs.rmSync(binDir, { recursive: true, force: true });
  }
}

main().catch(err => {
  console.error(err);
  process.exit(1);
});
