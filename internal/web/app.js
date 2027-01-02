(function () {
  "use strict";

  var $ = function (id) { return document.getElementById(id); };
  if (!window.THREE) {
    $("fail").style.display = "flex";
    return;
  }

  /* ---- WebGL scene, Z up: X = mic front, Y = mic left (GOTCHAS.md 12) ---- */
  var host = $("view");
  var renderer;
  try {
    renderer = new THREE.WebGLRenderer({ antialias: true, preserveDrawingBuffer: true });
  } catch (e) {
    $("fail").style.display = "flex";
    return;
  }
  renderer.setPixelRatio(Math.min(2, window.devicePixelRatio || 1));
  renderer.setClearColor(0x0b1016, 1);
  host.appendChild(renderer.domElement);

  var scene = new THREE.Scene();
  var cam = new THREE.PerspectiveCamera(50, 1, 0.05, 200);
  cam.up.set(0, 0, 1);
  cam.position.set(-2.6, -1.9, 1.5);
  var ctl = new THREE.OrbitControls(cam, renderer.domElement);
  ctl.enableDamping = true;
  ctl.dampingFactor = 0.08;
  ctl.target.set(0, 0, 0);
  ctl.autoRotateSpeed = 0.6;
  var needsRender = true;
  function markDirty() { needsRender = true; }
  ctl.addEventListener("change", markDirty);

  function ring(pts, color, op) {
    var g = new THREE.BufferGeometry().setFromPoints(pts);
    return new THREE.Line(g, new THREE.LineBasicMaterial({ color: color, transparent: true, opacity: op }));
  }

  var guide = new THREE.Group();
  scene.add(guide);
  [-60, -30, 0, 30, 60].forEach(function (el) {
    var r = Math.cos(el * Math.PI / 180), z = Math.sin(el * Math.PI / 180), a = [];
    for (var k = 0; k <= 96; k++) {
      var th = k / 96 * 2 * Math.PI;
      a.push(new THREE.Vector3(r * Math.cos(th), r * Math.sin(th), z));
    }
    guide.add(ring(a, el === 0 ? 0x6f8799 : 0x2a3a48, el === 0 ? 0.9 : 0.6));
  });
  for (var az = 0; az < 180; az += 30) {
    var m = [];
    for (var k = 0; k <= 96; k++) {
      var ph = k / 96 * 2 * Math.PI;
      m.push(new THREE.Vector3(
        Math.cos(ph) * Math.cos(az * Math.PI / 180),
        Math.cos(ph) * Math.sin(az * Math.PI / 180),
        Math.sin(ph)
      ));
    }
    guide.add(ring(m, 0x2a3a48, 0.45));
  }
  function axis(v, color) { guide.add(ring([new THREE.Vector3(0, 0, 0), v], color, 0.9)); }
  axis(new THREE.Vector3(1.25, 0, 0), 0xdfe8ee);
  axis(new THREE.Vector3(0, 1.15, 0), 0x5d7385);
  axis(new THREE.Vector3(0, 0, 1.15), 0x5d7385);

  function label(text, pos, color) {
    var c = document.createElement("canvas"), x = c.getContext("2d");
    c.width = 512; c.height = 64;
    x.font = "500 30px ui-monospace, Menlo, Consolas, monospace";
    x.fillStyle = color || "#dfe8ee";
    x.textAlign = "center";
    x.textBaseline = "middle";
    x.fillText(text, 256, 32);
    var s = new THREE.Sprite(new THREE.SpriteMaterial({
      map: new THREE.CanvasTexture(c), transparent: true, depthTest: false
    }));
    s.scale.set(1.28, 0.16, 1);
    s.position.copy(pos);
    guide.add(s);
  }
  label("MIC FRONT", new THREE.Vector3(1.42, 0, 0));
  label("LEFT", new THREE.Vector3(0, 1.3, 0), "#8497a6");
  label("UP", new THREE.Vector3(0, 0, 1.26), "#8497a6");
  label("BACK", new THREE.Vector3(-1.3, 0, 0), "#8497a6");

  var mic = new THREE.Mesh(
    new THREE.SphereGeometry(0.03, 16, 12),
    new THREE.MeshBasicMaterial({ color: 0xdfe8ee })
  );
  scene.add(mic);

  /* ---- point cloud geometry & shader ---- */
  var N = 0;
  var P = new Float32Array(0);
  var T = new Float32Array(0);
  var F = new Float32Array(0);
  var L = new Float32Array(0);
  var S = new Float32Array(0);
  var D = new Float32Array(0);

  var geo = new THREE.BufferGeometry();
  geo.setAttribute("position", new THREE.BufferAttribute(P, 3));
  geo.setAttribute("aT", new THREE.BufferAttribute(T, 1));
  geo.setAttribute("aF", new THREE.BufferAttribute(F, 1));
  geo.setAttribute("aL", new THREE.BufferAttribute(L, 1));
  geo.setAttribute("aSnr", new THREE.BufferAttribute(S, 1));
  geo.setAttribute("aDir", new THREE.BufferAttribute(D, 1));
  geo.boundingSphere = new THREE.Sphere(new THREE.Vector3(), 20);

  function setPointBuffers(count, pos, tArr, fArr, lArr, sArr, dArr) {
    N = count; P = pos; T = tArr; F = fArr; L = lArr; S = sArr; D = dArr;
    geo.setAttribute("position", new THREE.BufferAttribute(P, 3));
    geo.setAttribute("aT", new THREE.BufferAttribute(T, 1));
    geo.setAttribute("aF", new THREE.BufferAttribute(F, 1));
    geo.setAttribute("aL", new THREE.BufferAttribute(L, 1));
    geo.setAttribute("aSnr", new THREE.BufferAttribute(S, 1));
    geo.setAttribute("aDir", new THREE.BufferAttribute(D, 1));
    geo.boundingSphere = new THREE.Sphere(new THREE.Vector3(), 20);
    U.uLref.value = estimateL99(L);
    rebuildActivityBins();
    sync();
  }

  var U = {
    uNow: { value: 0 },
    uWin: { value: 10 },
    uFlo: { value: 600 },
    uFhi: { value: 6000 },
    uMinL: { value: -40 },
    uMinSnr: { value: 0 },
    uMinDir: { value: 0 },
    uAliasHz: { value: 6000 },
    uRange: { value: 0 },
    uLref: { value: 30 },
    uFlip: { value: 1 },
    uPix: { value: 1 }
  };

  var mat = new THREE.ShaderMaterial({
    uniforms: U,
    transparent: true,
    depthWrite: false,
    depthTest: false,
    blending: THREE.AdditiveBlending,
    vertexShader: [
      "attribute float aT; attribute float aF; attribute float aL; attribute float aSnr; attribute float aDir;",
      "uniform float uNow, uWin, uFlo, uFhi, uMinL, uMinSnr, uMinDir, uAliasHz, uRange, uLref, uFlip, uPix;",
      "varying vec4 vC;",
      "void main() {",
      "  float age = uNow - aT;",
      "  float on = step(0.0, age) * step(age, uWin)",
      "           * step(uFlo, aF) * step(aF, uFhi)",
      "           * step(uMinL, aL) * step(uMinSnr, aSnr) * step(uMinDir, aDir);",
      "  float fresh = 1.0 - clamp(age / max(0.001, uWin), 0.0, 1.0);",
      "  float r = mix(1.0, clamp(pow(10.0, (uLref - aL) / 40.0), 0.3, 4.0), uRange);",
      "  vec3 p = position * r;",
      "  p.xy *= uFlip;",
      "  vec4 mv = modelViewMatrix * vec4(p, 1.0);",
      "  gl_Position = projectionMatrix * mv;",
      "  float k = clamp(log(max(aF, 100.0) / 600.0) / log(5600.0 / 600.0), 0.0, 1.0);",
      "  vec3 lo = vec3(1.0, 0.69, 0.0), mi = vec3(1.0, 0.31, 0.545), hi = vec3(0.208, 0.816, 1.0);",
      "  vec3 c = k < 0.45 ? mix(lo, mi, k / 0.45) : mix(mi, hi, (k - 0.45) / 0.55);",
      "  float conf = aF > uAliasHz ? 0.45 : 1.0;",
      "  vC = vec4(c, on * conf * (0.12 + 0.88 * pow(fresh, 1.6)));",
      "  gl_PointSize = on * uPix * (3.0 + 6.0 * fresh) * (2.6 / max(0.4, -mv.z));",
      "}"
    ].join("\n"),
    fragmentShader: [
      "varying vec4 vC;",
      "void main() {",
      "  float d = length(gl_PointCoord - 0.5);",
      "  if (d > 0.5) discard;",
      "  gl_FragColor = vec4(vC.rgb, vC.a * smoothstep(0.5, 0.15, d));",
      "}"
    ].join("\n")
  });

  var cloud = new THREE.Points(geo, mat);
  cloud.frustumCulled = false;
  scene.add(cloud);

  var bearing = new THREE.Line(
    new THREE.BufferGeometry().setFromPoints([new THREE.Vector3(), new THREE.Vector3(1, 0, 0)]),
    new THREE.LineBasicMaterial({ color: 0xffffff })
  );
  bearing.visible = false;
  scene.add(bearing);

  /* ---- 3D beam aim marker (R6.3) ---- */
  var beamGroup = new THREE.Group();
  var beamLine = new THREE.Line(
    new THREE.BufferGeometry().setFromPoints([new THREE.Vector3(0, 0, 0), new THREE.Vector3(0, 0, 1)]),
    new THREE.LineBasicMaterial({ color: 0x35d0ff, transparent: true, opacity: 0.9 })
  );
  var beamRingPts = [];
  for (var bk = 0; bk <= 48; bk++) {
    var bth = (bk / 48) * 2 * Math.PI;
    beamRingPts.push(new THREE.Vector3(Math.cos(bth), Math.sin(bth), 0));
  }
  var beamReticle = new THREE.Line(
    new THREE.BufferGeometry().setFromPoints(beamRingPts),
    new THREE.LineBasicMaterial({ color: 0x35d0ff, transparent: true, opacity: 0.95 })
  );
  var beamDot = new THREE.Mesh(
    new THREE.SphereGeometry(0.028, 12, 10),
    new THREE.MeshBasicMaterial({ color: 0xffcf5c })
  );
  beamGroup.add(beamLine);
  beamGroup.add(beamReticle);
  beamGroup.add(beamDot);
  beamGroup.visible = false;
  scene.add(beamGroup);

  var R7 = window.AmbixR7;

  /* ---- 3D tone track polyline & playhead dot (R7.4) ---- */
  var trackGroup = new THREE.Group();
  var trackGeo = new THREE.BufferGeometry();
  var trackLine = new THREE.Line(
    trackGeo,
    new THREE.LineBasicMaterial({ color: 0x5ce09e, transparent: true, opacity: 0.92 })
  );
  var trackDot = new THREE.Mesh(
    new THREE.SphereGeometry(0.032, 12, 10),
    new THREE.MeshBasicMaterial({ color: 0xffcf5c })
  );
  trackDot.visible = false;
  trackGroup.add(trackLine);
  trackGroup.add(trackDot);
  trackGroup.visible = false;
  scene.add(trackGroup);

  /* ---- 3D compass horizon labels (R7.6, shown only when heading_deg is set) ---- */
  var compassGroup = new THREE.Group();
  function makeSpriteLabel(text, color) {
    var c = document.createElement("canvas"), x = c.getContext("2d");
    c.width = 256; c.height = 64;
    x.font = "600 32px ui-monospace, Menlo, Consolas, monospace";
    x.fillStyle = color || "#ffcf5c";
    x.textAlign = "center";
    x.textBaseline = "middle";
    x.fillText(text, 128, 32);
    var s = new THREE.Sprite(new THREE.SpriteMaterial({
      map: new THREE.CanvasTexture(c), transparent: true, depthTest: false
    }));
    s.scale.set(0.64, 0.16, 1);
    return s;
  }
  var compassSprites = [
    { deg: 0, sprite: makeSpriteLabel("N", "#ffcf5c") },
    { deg: 90, sprite: makeSpriteLabel("E", "#8497a6") },
    { deg: 180, sprite: makeSpriteLabel("S", "#8497a6") },
    { deg: 270, sprite: makeSpriteLabel("W", "#8497a6") }
  ];
  compassSprites.forEach(function (cs) { compassGroup.add(cs.sprite); });
  compassGroup.visible = false;
  scene.add(compassGroup);

  /* ---- state ---- */
  var DUR = 1;
  var filePath = "";
  var fileSampleRate = 48000;
  var fileTotalFrames = 48000;
  var now = 0;
  var playing = false;
  var flip = 1;
  var levelMinDB = -40.0;
  var sessionID = "";
  var clockStartS = null;
  var clockStartStr = "";
  var recorderClockStr = "";
  var headingDeg = null;
  var markersDoc = { version: 1, settings: {}, markers: [] };
  var markersList = [];
  var lastMeanBearing = null; // { az, el } in raw mic frame
  var analysisState = "idle";
  var chunksSeen = 0;
  var sse = null;
  var fetchInFlight = false;
  var fetchQueued = false;

  /* ---- R7 state (spectrogram, track, presence, tools) ---- */
  var PREFS_KEY = "ambix.prefs.v1";
  function loadPrefs() {
    try {
      var raw = window.localStorage && window.localStorage.getItem(PREFS_KEY);
      if (raw) return R7.normalizePrefs(JSON.parse(raw));
    } catch (_) {}
    return R7.normalizePrefs(null);
  }
  function savePrefs() {
    try {
      if (window.localStorage) window.localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
    } catch (_) {}
  }

  var prefs = loadPrefs();
  var specLayout = { tile_width_px: 512, height_px: 256, max_hz: 12000, zooms: [{ zoom: 0, tile_seconds: 60, tile_count: 1 }, { zoom: 1, tile_seconds: 15, tile_count: 1 }] };
  var specMode = prefs.defaultSpecMode; // off | 15s | 60s | 5m | all
  var specPanS = 0;
  var specTileCache = new Map();
  var specDragBox = null;
  var specBandDrag = null;
  var specHoverHandle = null;
  var selectedSpan = null; // { t0, t1 } or null
  var loopEnabled = false;
  var specHistory = R7.createHistoryStack(50);
  var pitchSliderUndoArmed = false;
  var trackRows = [];
  var presenceResult = null;
  var activeToolTab = null;
  var markersSaveInFlight = false;
  var markersSaveQueued = false;

  /* ---- listening state (R6.1-R6.4) ---- */
  var audioMode = "omni"; // omni | stereo-wide | stereo-narrow | beam
  var beamAz = 0;         // mic-frame azimuth deg (positive left)
  var beamEl = 0;         // elevation deg (positive up)
  var beamPattern = 0.5;
  var audioHp = 150;
  var audioMatchPitch = false;
  var audioAutoGain = true;
  var audioManualGainDB = 0;
  var audioAppliedGainDB = null;
  var audioLimited = 0;
  var audioSpeed = 1;
  var sliderDragging = false;
  var lastSyncDiffMs = 0;
  var maxSyncDiffMs = 0;

  /* ---- binary AMBP v1 decoder (16-byte header + 12-byte records) ---- */
  function decodeAMBP(arrayBuf, lMin) {
    if (arrayBuf.byteLength < 16) {
      return { n: 0, P: new Float32Array(0), T: new Float32Array(0), F: new Float32Array(0), L: new Float32Array(0), S: new Float32Array(0), D: new Float32Array(0) };
    }
    var dv = new DataView(arrayBuf);
    if (dv.getUint8(0) !== 65 || dv.getUint8(1) !== 77 || dv.getUint8(2) !== 66 || dv.getUint8(3) !== 80) {
      throw new Error("Response is not a valid AMBP points.bin");
    }
    var recSize = dv.getUint16(6, true);
    if (recSize !== 12) {
      throw new Error("Unsupported points.bin record size: " + recSize);
    }
    var n = Number(dv.getBigUint64(8, true));
    var maxN = Math.floor((arrayBuf.byteLength - 16) / 12);
    if (n > maxN) n = maxN;

    var pos = new Float32Array(n * 3);
    var tArr = new Float32Array(n);
    var fArr = new Float32Array(n);
    var lArr = new Float32Array(n);
    var sArr = new Float32Array(n);
    var dArr = new Float32Array(n);
    for (var i = 0; i < n; i++) {
      var o = 16 + i * 12;
      tArr[i] = dv.getUint32(o, true) / 1000.0;
      fArr[i] = dv.getUint16(o + 4, true);
      var x = dv.getInt8(o + 6) / 127.0;
      var y = dv.getInt8(o + 7) / 127.0;
      var z = dv.getInt8(o + 8) / 127.0;
      var len = Math.hypot(x, y, z) || 1.0;
      pos[i * 3] = x / len;
      pos[i * 3 + 1] = y / len;
      pos[i * 3 + 2] = z / len;
      lArr[i] = lMin + dv.getUint8(o + 9) * 0.5;
      sArr[i] = dv.getUint8(o + 10) * 0.25;
      dArr[i] = dv.getUint8(o + 11) / 255.0;
    }
    return { n: n, P: pos, T: tArr, F: fArr, L: lArr, S: sArr, D: dArr };
  }

  function estimateL99(lArr) {
    if (!lArr || lArr.length === 0) return 30;
    // Histogram in 0.5 dB bins over -40..87.5 dB (256 buckets, O(N), zero sort).
    var hist = new Uint32Array(256);
    for (var i = 0; i < lArr.length; i++) {
      var idx = Math.max(0, Math.min(255, Math.round((lArr[i] - levelMinDB) * 2)));
      hist[idx]++;
    }
    var target = Math.floor(lArr.length * 0.99);
    var acc = 0;
    for (var b = 0; b < 256; b++) {
      acc += hist[b];
      if (acc >= target) return levelMinDB + b * 0.5;
    }
    return 30;
  }

  function lower(t) {
    var a = 0, b = N;
    while (a < b) {
      var m = (a + b) >> 1;
      if (T[m] < t) a = m + 1; else b = m;
    }
    return a;
  }

  /* ---- formatting helpers ---- */
  function parseHMS(s) {
    if (!s) return null;
    var parts = s.split(":");
    if (parts.length !== 3) return null;
    var h = parseInt(parts[0], 10), m = parseInt(parts[1], 10), sec = parseFloat(parts[2]);
    if (isNaN(h) || isNaN(m) || isNaN(sec)) return null;
    return h * 3600 + m * 60 + sec;
  }
  function fmtClock(secFromStart) {
    if (clockStartS === null) return "";
    return R7.formatHMS(clockStartS + secFromStart, false);
  }
  function mmss(s) {
    var m = Math.floor(s / 60), r = s - m * 60;
    return (m < 10 ? "0" : "") + m + ":" + (r < 10 ? "0" : "") + r.toFixed(1);
  }
  function fmtHz(f) { return f >= 1000 ? (f / 1000).toFixed(2) + " kHz" : f + " Hz"; }
  function winSeconds(v) {
    if (v >= 100) return DUR;
    var maxW = Math.min(600, Math.max(10, DUR));
    return Math.round(Math.pow(10, (v / 100) * Math.log10(maxW)) * 10) / 10;
  }

  /* ---- activity strip ---- */
  var strip = $("strip");
  var BK = 2, NB = 1, cLow = new Float32Array(1), cHigh = new Float32Array(1), mxL = 1, mxH = 1;

  function rebuildActivityBins() {
    BK = DUR > 600 ? 2 : (DUR > 120 ? 1 : 0.25);
    NB = Math.max(1, Math.ceil(DUR / BK));
    cLow = new Float32Array(NB);
    cHigh = new Float32Array(NB);
    var lo = +$("flo").value, hi = +$("fhi").value;
    if (lo > hi) { var tmp = lo; lo = hi; hi = tmp; }
    var minL = +$("minLvl").value, minS = +$("minSnr").value, minD = +$("minDir").value;
    for (var i = 0; i < N; i++) {
      if (L[i] < minL || S[i] < minS || D[i] < minD) continue;
      var b = Math.min(NB - 1, Math.max(0, Math.floor(T[i] / BK)));
      if (F[i] >= lo && F[i] <= hi) cLow[b]++;
      else if (F[i] > hi) cHigh[b]++;
    }
    mxL = 1; mxH = 1;
    for (var j = 0; j < NB; j++) {
      if (cLow[j] > mxL) mxL = cLow[j];
      if (cHigh[j] > mxH) mxH = cHigh[j];
    }
  }

  function drawStrip() {
    var dpr = Math.min(2, window.devicePixelRatio || 1);
    var w = strip.clientWidth, h = strip.clientHeight;
    if (w <= 0 || h <= 0) return;
    if (strip.width !== Math.round(w * dpr) || strip.height !== Math.round(h * dpr)) {
      strip.width = Math.round(w * dpr);
      strip.height = Math.round(h * dpr);
    }
    var x = strip.getContext("2d");
    x.setTransform(dpr, 0, 0, dpr, 0, 0);
    x.clearRect(0, 0, w, h);
    var mid = h * 0.55;
    for (var i = 0; i < NB; i++) {
      var px = (i / NB) * w, bw = Math.max(1, w / NB);
      x.fillStyle = "#ffb000";
      var a = (cLow[i] / mxL) * (mid - 2);
      x.fillRect(px, mid - a, bw, a);
      x.fillStyle = "#1f7fa0";
      var c = (cHigh[i] / mxH) * (h - mid - 2);
      x.fillRect(px, mid, bw, c);
    }
    x.fillStyle = "#8497a6";
    x.font = "10px ui-monospace, Menlo, Consolas, monospace";
    var stepS = DUR > 600 ? 300 : (DUR > 120 ? 60 : 5);
    for (var t = 0; t <= DUR; t += stepS) {
      var tx = (t / DUR) * w;
      x.fillRect(tx, 0, 1, 5);
      var lbl = stepS >= 60 ? Math.round(t / 60) + " min" : t + " s";
      x.fillText(lbl, tx + 3, 10);
    }
    x.fillStyle = "rgba(92,224,158,.32)";
    if (presenceResult && presenceResult.intervals) {
      presenceResult.intervals.forEach(function (iv) {
        var px0 = (iv.from_s / DUR) * w;
        var px1 = (iv.to_s / DUR) * w;
        x.fillRect(px0, 0, Math.max(2, px1 - px0), h);
      });
    }
    if (selectedSpan) {
      var sx0 = (selectedSpan.t0 / DUR) * w;
      var sx1 = (selectedSpan.t1 / DUR) * w;
      var sw = Math.max(2, sx1 - sx0);
      x.fillStyle = "rgba(255,176,0,.22)";
      x.fillRect(sx0, 0, sw, h);
      x.fillStyle = "#ffb000";
      x.fillRect(sx0, 0, sw, 2);
      x.fillRect(sx0, h - 2, sw, 2);
    }
    markersList.forEach(function (mk) {
      var mx0 = (mk.time_s / DUR) * w;
      if (typeof mk.end_time_s === "number" && mk.end_time_s > mk.time_s) {
        var mx1 = (mk.end_time_s / DUR) * w;
        var mw = Math.max(3, mx1 - mx0);
        x.fillStyle = "rgba(255,79,139,.24)";
        x.fillRect(mx0, h - 10, mw, 10);
        x.fillStyle = "#ff4f8b";
        x.fillRect(mx0, h - 3, mw, 3);
        x.fillRect(mx0, h - 10, 1.5, 10);
        x.fillRect(mx0 + mw - 1.5, h - 10, 1.5, 10);
      } else {
        x.fillStyle = "#ff4f8b";
        x.fillRect(mx0 - 1, h - 9, 2, 9);
      }
    });
    var wsec = U.uWin.value;
    var x0 = Math.max(0, ((now - wsec) / DUR) * w);
    var x1 = (now / DUR) * w;
    x.fillStyle = "rgba(223,232,238,.16)";
    x.fillRect(x0, 0, Math.max(1, x1 - x0), h);
    x.fillStyle = "#fff";
    x.fillRect(x1 - 1, 0, 2, h);
  }

  /* ---- UI sync ---- */
  var lastSlowSyncTs = 0;
  var lastClockStr = "";

  function fmtCompassSuffix(effAzDeg) {
    if (headingDeg === null) return "";
    var c = R7.compassBearing(headingDeg, effAzDeg);
    if (c === null) return "";
    return " · " + c.toFixed(0) + "° " + R7.cardinal16(c);
  }

  var liveCtl = null;

  function updateReadout() {
    var w = U.uWin.value;
    var lo = U.uFlo.value, hi = U.uFhi.value;
    var minL = U.uMinL.value, minS = U.uMinSnr.value, minD = U.uMinDir.value;
    var sx = 0, sy = 0, sz = 0, n = 0, shown = 0, lowConfShown = 0;
    var meanS = Math.min(3, w); // seconds the mean bearing is taken over
    if (liveCtl && liveCtl.isActive()) {
      var recentW = Math.min(2, w);
      meanS = recentW;
      for (var li = 0; li < N; li++) {
        var age = now - T[li];
        if (age < 0 || age > w) continue;
        if (F[li] >= lo && F[li] <= hi && L[li] >= minL && S[li] >= minS && D[li] >= minD) {
          shown++;
          if (F[li] > 6000) lowConfShown++;
          if (age <= recentW) {
            var lwgt = Math.pow(10, L[li] / 20);
            sx += P[li * 3] * lwgt; sy += P[li * 3 + 1] * lwgt; sz += P[li * 3 + 2] * lwgt;
            n++;
          }
        }
      }
    } else {
      var a = lower(now - w), b = lower(now + 0.05);
      var a2 = lower(now - Math.min(3, w));
      for (var i = a; i < b; i++) {
        if (F[i] >= lo && F[i] <= hi && L[i] >= minL && S[i] >= minS && D[i] >= minD) {
          shown++;
          if (F[i] > 6000) lowConfShown++;
          if (i >= a2) {
            var wgt = Math.pow(10, L[i] / 20);
            sx += P[i * 3] * wgt; sy += P[i * 3 + 1] * wgt; sz += P[i * 3 + 2] * wgt;
            n++;
          }
        }
      }
    }
    var txt = "<span>dots shown</span> " + shown.toLocaleString() + (liveCtl && liveCtl.isActive() ? " <span>(live)</span>" : (" <span>of " + N.toLocaleString() + "</span>"));
    if (lowConfShown > 0) {
      txt += " <span>(" + lowConfShown.toLocaleString() + " &gt;6 kHz)</span>";
    }
    if (n >= 8) {
      var len = Math.hypot(sx, sy, sz) || 1;
      var rawX = sx / len, rawY = sy / len, rawZ = sz / len;
      lastMeanBearing = {
        az: Math.atan2(rawY, rawX) * 180 / Math.PI,
        el: Math.asin(Math.max(-1, Math.min(1, rawZ))) * 180 / Math.PI
      };
      sx = rawX * flip; sy = rawY * flip; sz = rawZ;
      var pos = bearing.geometry.attributes.position;
      pos.setXYZ(1, sx * 1.1, sy * 1.1, sz * 1.1);
      pos.needsUpdate = true;
      bearing.visible = true;
      var azd = Math.atan2(sy, sx) * 180 / Math.PI;
      var eld = Math.asin(Math.max(-1, Math.min(1, sz))) * 180 / Math.PI;
      txt += "<br><span>last " + meanS + " s, mean bearing</span> " + (azd >= 0 ? "left " : "right ") + Math.abs(azd).toFixed(0) + "°" + fmtCompassSuffix(azd)
          + "<br><span>elevation</span> " + eld.toFixed(0) + "° <span>(" + n + " dots)</span>";
    } else {
      lastMeanBearing = null;
      bearing.visible = false;
      txt += "<br><span>last " + meanS + " s: too few dots for a bearing</span>";
    }
    $("read").innerHTML = txt;
  }

  function syncPlayhead(ts, forceSlow) {
    markDirty();
    U.uNow.value = now;
    var clkTxt = fmtClock(now);
    var clkStr = clkTxt ? mmss(now) + " · " + clkTxt : mmss(now);
    if (clkStr !== lastClockStr) {
      lastClockStr = clkStr;
      $("clock").textContent = clkStr;
    }
    if (!sliderDragging) $("t").value = now;

    var w = U.uWin.value;
    if (liveCtl && liveCtl.isActive()) {
      geo.setDrawRange(0, N);
    } else {
      var a = lower(now - w), b = lower(now + 0.05);
      geo.setDrawRange(a, Math.max(0, b - a));
    }
    updateTrackDot();

    if (forceSlow || !ts || (ts - lastSlowSyncTs) >= 100) {
      lastSlowSyncTs = ts || performance.now();
      updateReadout();
      drawStrip();
      drawSpecStrip();
    }
  }

  function sync() {
    var w = winSeconds(+$("win").value);
    U.uWin.value = w;
    var isLiveNow = Boolean(liveCtl && liveCtl.isActive());
    $("winv").textContent = (w >= DUR && !isLiveNow) ? "whole recording" : (w < 60 ? w + " s" : (w / 60).toFixed(1) + " min");

    var lo = +$("flo").value, hi = +$("fhi").value;
    if (lo > hi) { var tmp = lo; lo = hi; hi = tmp; }
    U.uFlo.value = lo; U.uFhi.value = hi;
    $("flov").textContent = fmtHz(lo);
    $("fhiv").textContent = fmtHz(hi);
    $("aliasNote").style.display = hi > 6000 ? "block" : "none";

    var minL = +$("minLvl").value;
    var minS = +$("minSnr").value;
    var minD = +$("minDir").value;
    U.uMinL.value = minL; U.uMinSnr.value = minS; U.uMinDir.value = minD;
    $("minLvlv").textContent = minL <= -40 ? "all" : (minL >= 0 ? "+" : "") + minL.toFixed(1) + " dB";
    $("minSnrv").textContent = minS <= 0 ? "all" : "≥ " + minS.toFixed(1) + " dB";
    $("minDirv").textContent = minD <= 0 ? "all" : "≥ " + minD.toFixed(2);

    syncPlayhead(0, true);
  }

  /* ---- listening & 3D beam reticle (R6.1-R6.4) ---- */
  function isSoundSpeed(sp) {
    return sp === 0.5 || sp === 1 || sp === 2;
  }

  function formatAzEl(azDeg, elDeg) {
    var a = R7.wrapAz180(azDeg);
    var side = a >= 0 ? "left " : "right ";
    var elSign = elDeg >= 0 ? "+" : "";
    return side + Math.abs(a).toFixed(0) + "° · el " + elSign + elDeg.toFixed(0) + "°" + fmtCompassSuffix(a);
  }

  function patternLabel(p) {
    if (p <= 0.27) return p.toFixed(2) + " (hypercardioid)";
    if (Math.abs(p - 0.5) < 0.03) return p.toFixed(2) + " (cardioid)";
    if (p >= 0.98) return p.toFixed(2) + " (omni)";
    if (p < 0.5) return p.toFixed(2) + " (supercardioid)";
    return p.toFixed(2) + " (subcardioid)";
  }

  function updateBeamMarker() {
    var radAz = beamAz * Math.PI / 180;
    var radEl = beamEl * Math.PI / 180;
    var mx = Math.cos(radEl) * Math.cos(radAz);
    var my = Math.cos(radEl) * Math.sin(radAz);
    var mz = Math.sin(radEl);
    var vx = mx * flip;
    var vy = my * flip;
    var vz = mz;

    var dir = new THREE.Vector3(vx, vy, vz).normalize();
    var linePos = beamLine.geometry.attributes.position;
    linePos.setXYZ(1, dir.x, dir.y, dir.z);
    linePos.needsUpdate = true;

    beamDot.position.copy(dir);
    beamReticle.position.copy(dir);
    beamReticle.quaternion.setFromUnitVectors(new THREE.Vector3(0, 0, 1), dir);
    var ringR = 0.08 + (beamPattern - 0.25) * 0.24;
    beamReticle.scale.set(ringR, ringR, 1);
    beamGroup.visible = audioMode === "beam";
    markDirty();
  }

  function updateNoteText() {
    var clk = $("clock");
    if (clk) {
      var tip = clockStartS !== null
        ? "Left: recording time · Right: synced clock (" + clockStartStr + ")"
        : "Recording time (set clock sync in Sync tab)";
      if (audioSpeed === 0.5 || audioSpeed === 2) {
        tip += " · " + audioSpeed + "× sound (pitch shifts with speed)";
      } else if (!isSoundSpeed(audioSpeed)) {
        tip += " · " + audioSpeed + "× silent scrub";
      }
      clk.title = tip;
    }
    if ($("honestNote")) {
      var bearNote = headingDeg !== null
        ? "Compass bearings use heading " + headingDeg.toFixed(0) + "° CW from North" + (flip < 0 ? " (front/back swapped)." : ".")
        : "Bearings are relative to the mic's front (set mic heading in Sync for compass).";
      $("honestNote").textContent = "\"Louder = closer\" is a guess assuming constant loudness. First-order beam listens toward a direction (~6 dB directivity), not isolating it. " + bearNote;
    }
  }

  function updateGainReadout() {
    var appliedTxt;
    if (audioAutoGain) {
      if (typeof audioAppliedGainDB === "number" && isFinite(audioAppliedGainDB)) {
        appliedTxt = "Auto (" + (audioAppliedGainDB >= 0 ? "+" : "") + audioAppliedGainDB.toFixed(1) + " dB)";
      } else {
        appliedTxt = "Auto (measured on Play)";
      }
      $("audGainCtrl").textContent = "Auto";
    } else {
      var g = audioManualGainDB;
      appliedTxt = "Manual (" + (g >= 0 ? "+" : "") + g.toFixed(1) + " dB)";
      $("audGainCtrl").textContent = (g >= 0 ? "+" : "") + g.toFixed(1) + " dB";
    }
    if (audioLimited > 0) {
      appliedTxt += " · limiting";
    }
    $("audGainv").textContent = "Gain: " + appliedTxt;
    $("audGainAuto").setAttribute("aria-pressed", audioAutoGain ? "true" : "false");
    $("audGain").disabled = audioAutoGain;
  }

  function updateListenUI() {
    $("audOmni").setAttribute("aria-pressed", audioMode === "omni" ? "true" : "false");
    $("audStereoW").setAttribute("aria-pressed", audioMode === "stereo-wide" ? "true" : "false");
    $("audStereoN").setAttribute("aria-pressed", audioMode === "stereo-narrow" ? "true" : "false");
    $("audBeam").setAttribute("aria-pressed", audioMode === "beam" ? "true" : "false");

    $("audPatternv").textContent = patternLabel(beamPattern);
    $("audPattern").disabled = audioMode !== "beam";
    $("audHpv").textContent = audioHp >= 20 ? audioHp + " Hz" : "off";

    if (audioMode === "omni") {
      $("audAim").textContent = "Listening omni (W channel) · click sphere to aim beam";
    } else if (audioMode === "stereo-wide") {
      $("audAim").textContent = "Listening stereo wide (±90°) · click sphere to aim beam";
    } else if (audioMode === "stereo-narrow") {
      $("audAim").textContent = "Listening stereo narrow (±45°) · click sphere to aim beam";
    } else {
      var dispAz = flip < 0 ? beamAz + 180 : beamAz;
      $("audAim").textContent = "Listening toward " + formatAzEl(dispAz, beamEl) + " · click sphere to aim";
    }
    updateBeamMarker();
    updateGainReadout();
    updateNoteText();
  }

  var audioFilterNote = "";
  var lastPlayerState = "idle";
  var lastPlayerErr = "";
  var lastPlayerWarn = "";

  function showAudioState(kind, text) {
    var el = $("audState");
    if (!text) {
      el.className = "";
      el.textContent = "";
      return;
    }
    el.className = kind;
    el.textContent = text;
  }

  function renderAudioBanner() {
    if (lastPlayerState === "buffering") {
      showAudioState("info", "Buffering audio…");
    } else if (lastPlayerState === "stalled") {
      showAudioState("warn", lastPlayerErr || "Audio stalled; retrying…");
    } else if (lastPlayerState === "failed") {
      showAudioState("err", lastPlayerErr || "Audio playback failed.");
    } else if (lastPlayerWarn) {
      showAudioState("warn", lastPlayerWarn);
    } else if (audioFilterNote) {
      showAudioState("info", audioFilterNote);
    } else {
      showAudioState("", "");
    }
  }

  function effectiveAudioFilters() {
    var nyq = (fileSampleRate || 48000) / 2;
    var maxHz = Math.max(100, Math.floor(nyq - 10));
    var hp = audioHp >= 20 ? Math.min(audioHp, maxHz) : 0;
    if (!audioMatchPitch) {
      return { hp: hp, bpLo: 0, bpHi: 0, note: "" };
    }
    var lo = +$("flo").value, hi = +$("fhi").value;
    if (lo > hi) { var tmp = lo; lo = hi; hi = tmp; }
    var effLo = Math.max(20, lo, hp);
    var effHi = Math.min(maxHz, hi);
    if (effHi - effLo < 50) {
      return {
        hp: hp,
        bpLo: 0,
        bpHi: 0,
        note: "Pitch band too narrow for audio filter (<50 Hz above high-pass); playing full band."
      };
    }
    // Fold high-pass into bp_lo with hp=0 so server never sees hp >= bp_hi (H3).
    return { hp: 0, bpLo: effLo, bpHi: effHi, note: "" };
  }

  function pushAudioParams(shouldSteer) {
    var filt = effectiveAudioFilters();
    audioFilterNote = filt.note;
    if (liveCtl && liveCtl.isActive()) {
      liveCtl.pushConfig({
        mode: audioMode,
        az: beamAz,
        el: beamEl,
        pattern: beamPattern,
        hp: audioHp,
        auto_gain: audioAutoGain,
        gain_db: audioManualGainDB,
        swap_front_back: flip < 0
      });
      return;
    }
    renderAudioBanner();
    player.setParams({
      mode: audioMode,
      az: beamAz,
      el: beamEl,
      pattern: beamPattern,
      hp: filt.hp,
      bpLo: filt.bpLo,
      bpHi: filt.bpHi,
      autoGain: audioAutoGain,
      gainDB: audioManualGainDB
    }, shouldSteer);
  }

  var player = new window.AmbixPlayer({
    onState: function (st, errMsg, warnText) {
      lastPlayerState = st;
      lastPlayerErr = errMsg || "";
      lastPlayerWarn = warnText || "";
      if (st === "failed") {
        now = player.currentTimeS();
        playing = false;
        $("play").textContent = "Play";
        sync();
      } else if (st === "ended") {
        if (loopEnabled && playing && isSoundSpeed(audioSpeed)) {
          var loopStart = selectedSpan ? selectedSpan.t0 : 0;
          now = loopStart;
          sync();
          player.play(loopStart, audioSpeed);
        } else {
          now = DUR;
          playing = false;
          $("play").textContent = "Play";
          sync();
        }
      }
      renderAudioBanner();
    },
    onGain: function (gainDB, isAuto, limited) {
      audioAppliedGainDB = gainDB;
      audioLimited = limited || 0;
      if (isAuto && audioAutoGain) {
        audioManualGainDB = Math.round(gainDB * 2) / 2;
        $("audGain").value = Math.max(-12, Math.min(36, audioManualGainDB));
      }
      updateGainReadout();
    },
    onSessionConflict: function () {
      playing = false;
      $("play").textContent = "Play";
      currentRunID = 0;
      clearPoints();
      bootstrap();
    }
  });
  window.__AMBIX_PLAYER = player;

  function setAudioMode(mode) {
    audioMode = mode;
    updateListenUI();
    pushAudioParams(true);
  }

  function aimBeamMic(azDeg, elDeg) {
    while (azDeg > 180) azDeg -= 360;
    while (azDeg < -180) azDeg += 360;
    beamAz = Math.round(azDeg * 10) / 10;
    beamEl = Math.round(Math.max(-90, Math.min(90, elDeg)) * 10) / 10;
    audioMode = "beam";
    updateListenUI();
    pushAudioParams(true);
  }

  $("audOmni").onclick = function () { setAudioMode("omni"); };
  $("audStereoW").onclick = function () { setAudioMode("stereo-wide"); };
  $("audStereoN").onclick = function () { setAudioMode("stereo-narrow"); };
  $("audBeam").onclick = function () { setAudioMode("beam"); };

  $("audPattern").addEventListener("input", function () {
    beamPattern = +this.value;
    updateListenUI();
    pushAudioParams(true);
  });
  $("audHp").addEventListener("input", function () {
    var v = +this.value;
    audioHp = v < 20 ? 0 : v;
    updateListenUI();
    pushAudioParams(true);
  });
  $("audMatchPitch").addEventListener("change", function () {
    audioMatchPitch = this.checked;
    pushAudioParams(true);
  });
  $("audGainAuto").onclick = function () {
    audioAutoGain = !audioAutoGain;
    if (!audioAutoGain && typeof audioAppliedGainDB === "number" && isFinite(audioAppliedGainDB)) {
      audioManualGainDB = Math.round(audioAppliedGainDB * 2) / 2;
      $("audGain").value = Math.max(-12, Math.min(36, audioManualGainDB));
    }
    updateGainReadout();
    pushAudioParams(true);
  };
  $("audGain").addEventListener("input", function () {
    audioAutoGain = false;
    audioManualGainDB = +this.value;
    updateGainReadout();
    pushAudioParams(true);
  });

  /* ---- click the sphere to steer (R6.3) ---- */
  var raycaster = new THREE.Raycaster();
  var unitSphere = new THREE.Sphere(new THREE.Vector3(0, 0, 0), 1.0);
  var canvasDown = null;

  function pickSphereDirection(clientX, clientY) {
    var rect = renderer.domElement.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return null;
    var clickX = clientX - rect.left;
    var clickY = clientY - rect.top;

    // 1. Prefer clicking directly on a visible point in the cloud (within 18 px).
    var w = U.uWin.value;
    var isLive = Boolean(liveCtl && liveCtl.isActive());
    var a = isLive ? 0 : lower(now - w);
    var b = isLive ? N : lower(now + 0.05);
    var lo = U.uFlo.value, hi = U.uFhi.value;
    var minL = U.uMinL.value, minS = U.uMinSnr.value, minD = U.uMinDir.value;
    var useRange = U.uRange.value > 0.5;
    var lref = U.uLref.value;
    var bestDist2 = 18 * 18;
    var bestVec = null;
    var tmpV = new THREE.Vector3();
    for (var i = a; i < b; i++) {
      if (isLive) {
        var age = now - T[i];
        if (age < 0 || age > w) continue;
      }
      if (F[i] < lo || F[i] > hi || L[i] < minL || S[i] < minS || D[i] < minD) continue;
      var px = P[i * 3] * flip, py = P[i * 3 + 1] * flip, pz = P[i * 3 + 2];
      var rad = useRange ? Math.max(0.3, Math.min(4.0, Math.pow(10, (lref - L[i]) / 40))) : 1.0;
      tmpV.set(px * rad, py * rad, pz * rad).project(cam);
      if (tmpV.z < -1 || tmpV.z > 1) continue;
      var sx = (tmpV.x * 0.5 + 0.5) * rect.width;
      var sy = (-tmpV.y * 0.5 + 0.5) * rect.height;
      var d2 = (sx - clickX) * (sx - clickX) + (sy - clickY) * (sy - clickY);
      if (d2 < bestDist2) {
        bestDist2 = d2;
        bestVec = new THREE.Vector3(px, py, pz).normalize();
      }
    }
    if (bestVec) return bestVec;

    // 2. Otherwise intersect the unit sphere directly under the cursor.
    var ndc = new THREE.Vector2((clickX / rect.width) * 2 - 1, -(clickY / rect.height) * 2 + 1);
    raycaster.setFromCamera(ndc, cam);
    var hit = new THREE.Vector3();
    if (raycaster.ray.intersectSphere(unitSphere, hit)) {
      return hit.normalize();
    }
    // 3. Click outside the sphere silhouette: project onto camera-facing plane through origin.
    var camDir = new THREE.Vector3();
    cam.getWorldDirection(camDir);
    var plane = new THREE.Plane(camDir, 0);
    if (raycaster.ray.intersectPlane(plane, hit) && hit.lengthSq() > 1e-6) {
      return hit.normalize();
    }
    return null;
  }

  renderer.domElement.addEventListener("pointerdown", function (e) {
    if (e.button !== 0) return;
    canvasDown = { x: e.clientX, y: e.clientY };
  });
  renderer.domElement.addEventListener("pointerup", function (e) {
    if (!canvasDown || e.button !== 0) return;
    var dx = e.clientX - canvasDown.x;
    var dy = e.clientY - canvasDown.y;
    canvasDown = null;
    if (dx * dx + dy * dy > 25) return; // orbit drag, not a click
    var visDir = pickSphereDirection(e.clientX, e.clientY);
    if (!visDir) return;
    var mx = visDir.x * flip;
    var my = visDir.y * flip;
    var mz = visDir.z;
    var az = Math.atan2(my, mx) * 180 / Math.PI;
    var el = Math.asin(Math.max(-1, Math.min(1, mz))) * 180 / Math.PI;
    aimBeamMic(az, el);
  });

  /* ---- span, undo, preferences & shortcut help ---- */
  function currentFilterSnapshot() {
    return {
      flo: +$("flo").value,
      fhi: +$("fhi").value,
      span: selectedSpan ? { t0: selectedSpan.t0, t1: selectedSpan.t1 } : null
    };
  }

  function pushUndoSnapshot(snap) {
    specHistory.push(snap || currentFilterSnapshot());
  }

  function updateSpanUI() {
    var pill = $("specSpanPill");
    var txt = $("specSpanTxt");
    var mkBtn = $("mkAddBtn");
    if (selectedSpan) {
      if (pill) pill.classList.add("active");
      if (txt) txt.textContent = "Span " + mmss(selectedSpan.t0) + "–" + mmss(selectedSpan.t1);
      if (mkBtn) mkBtn.textContent = "+ Mark span (M)";
    } else {
      if (pill) pill.classList.remove("active");
      if (txt) txt.textContent = "";
      if (mkBtn) mkBtn.textContent = "+ Drop marker (M)";
    }
  }

  function setSelectedSpan(t0, t1, syncTools) {
    if (t0 === null || t0 === undefined || t1 === null || t1 === undefined || !isFinite(t0) || !isFinite(t1)) {
      selectedSpan = null;
    } else {
      var a = Math.max(0, Math.min(DUR, Math.min(t0, t1)));
      var b = Math.max(0, Math.min(DUR, Math.max(t0, t1)));
      if (b - a < 0.05) {
        selectedSpan = null;
      } else {
        selectedSpan = { t0: Math.round(a * 100) / 100, t1: Math.round(b * 100) / 100 };
      }
    }
    if (selectedSpan && syncTools !== false) {
      $("trFrom").value = selectedSpan.t0.toFixed(1);
      $("trTo").value = selectedSpan.t1.toFixed(1);
      $("expBeamT0").value = selectedSpan.t0.toFixed(1);
      $("expBeamT1").value = selectedSpan.t1.toFixed(1);
    }
    updateSpanUI();
    drawStrip();
    drawSpecStrip();
  }

  function undoSpecChange() {
    var prev = specHistory.pop();
    if (!prev) return false;
    $("flo").value = String(prev.flo);
    $("fhi").value = String(prev.fhi);
    setSelectedSpan(prev.span ? prev.span.t0 : null, prev.span ? prev.span.t1 : null, true);
    rebuildActivityBins();
    sync();
    if (audioMatchPitch) pushAudioParams(true);
    return true;
  }

  function applyPrefsUI() {
    var stepLbl = R7.formatStepSeconds(prefs.nudgeS);
    if ($("nudgeBack")) {
      $("nudgeBack").textContent = "-" + stepLbl;
      $("nudgeBack").title = "Jump back " + stepLbl + " (Left arrow)";
    }
    if ($("nudgeFwd")) {
      $("nudgeFwd").textContent = "+" + stepLbl;
      $("nudgeFwd").title = "Jump forward " + stepLbl + " (Right arrow)";
    }
    if ($("helpNudgeDesc")) {
      $("helpNudgeDesc").textContent = "Jump ±" + stepLbl + " (configurable in Prefs)";
    }
    if ($("prefNudgeS")) $("prefNudgeS").value = String(prefs.nudgeS);
    if ($("prefSpecDbl")) $("prefSpecDbl").value = prefs.specDoubleClickClearsSpan ? "filter_span" : "filter";
    if ($("prefSpecZoom")) $("prefSpecZoom").value = prefs.defaultSpecMode;
  }

  function setLoop(on) {
    loopEnabled = Boolean(on);
    if ($("loopBtn")) $("loopBtn").setAttribute("aria-pressed", loopEnabled ? "true" : "false");
  }

  function setHelpOpen(open) {
    var pop = $("helpPop");
    var btn = $("helpBtn");
    if (!pop || !btn) return;
    pop.hidden = !open;
    btn.setAttribute("aria-pressed", open ? "true" : "false");
    btn.setAttribute("aria-expanded", open ? "true" : "false");
  }

  function setPrefsOpen(open) {
    var modal = $("prefsModal");
    if (!modal) return;
    if (open) {
      setHelpOpen(false);
      applyPrefsUI();
      modal.hidden = false;
      if ($("prefNudgeS")) $("prefNudgeS").focus();
    } else {
      modal.hidden = true;
    }
  }

  /* ---- control bindings ---- */
  ["win"].forEach(function (id) { $(id).addEventListener("input", sync); });
  ["flo", "fhi"].forEach(function (id) {
    $(id).addEventListener("pointerdown", function () { pitchSliderUndoArmed = true; });
    $(id).addEventListener("keydown", function () { pitchSliderUndoArmed = true; });
    $(id).addEventListener("input", function () {
      if (pitchSliderUndoArmed) {
        pitchSliderUndoArmed = false;
        pushUndoSnapshot({ flo: U.uFlo.value, fhi: U.uFhi.value, span: selectedSpan ? { t0: selectedSpan.t0, t1: selectedSpan.t1 } : null });
      }
      rebuildActivityBins();
      sync();
      if (audioMatchPitch) pushAudioParams(true);
    });
  });
  ["minLvl", "minSnr", "minDir"].forEach(function (id) {
    $(id).addEventListener("input", function () { rebuildActivityBins(); sync(); });
  });

  function seekTo(targetS) {
    now = Math.max(0, Math.min(DUR, targetS));
    sync();
    player.seek(now);
  }

  $("nudgeBack").onclick = function () { seekTo(now - prefs.nudgeS); };
  $("nudgeFwd").onclick = function () { seekTo(now + prefs.nudgeS); };
  $("loopBtn").onclick = function () { setLoop(!loopEnabled); };
  $("specSpanClear").onclick = function () {
    if (!selectedSpan) return;
    pushUndoSnapshot();
    setSelectedSpan(null, null, false);
  };

  $("helpBtn").onclick = function (e) {
    e.stopPropagation();
    setHelpOpen($("helpPop").hidden);
  };
  $("helpCloseBtn").onclick = function () { setHelpOpen(false); };
  document.addEventListener("pointerdown", function (e) {
    var pop = $("helpPop");
    if (!pop || pop.hidden) return;
    if (!pop.contains(e.target) && e.target !== $("helpBtn")) {
      setHelpOpen(false);
    }
  });

  $("prefsBtn").onclick = function () { setPrefsOpen(true); };
  $("prefsCloseBtn").onclick = function () { setPrefsOpen(false); };
  $("prefsDoneBtn").onclick = function () { setPrefsOpen(false); };
  $("prefsModal").addEventListener("pointerdown", function (e) {
    if (e.target === $("prefsModal")) setPrefsOpen(false);
  });
  $("prefNudgeS").addEventListener("change", function () {
    prefs = R7.normalizePrefs(Object.assign({}, prefs, { nudgeS: parseFloat(this.value) }));
    savePrefs();
    applyPrefsUI();
  });
  Array.prototype.forEach.call(document.querySelectorAll(".prefNudgePreset"), function (btn) {
    btn.onclick = function () {
      var v = parseFloat(this.getAttribute("data-val"));
      prefs = R7.normalizePrefs(Object.assign({}, prefs, { nudgeS: v }));
      savePrefs();
      applyPrefsUI();
    };
  });
  $("prefSpecDbl").addEventListener("change", function () {
    prefs = R7.normalizePrefs(Object.assign({}, prefs, { specDoubleClickClearsSpan: this.value === "filter_span" }));
    savePrefs();
    applyPrefsUI();
  });
  $("prefSpecZoom").addEventListener("change", function () {
    prefs = R7.normalizePrefs(Object.assign({}, prefs, { defaultSpecMode: this.value }));
    savePrefs();
    applyPrefsUI();
    setSpecMode(prefs.defaultSpecMode);
  });
  $("prefsResetBtn").onclick = function () {
    prefs = R7.normalizePrefs(null);
    savePrefs();
    applyPrefsUI();
    setSpecMode(prefs.defaultSpecMode);
  };

  $("t").addEventListener("pointerdown", function () { sliderDragging = true; });
  $("t").addEventListener("input", function () {
    now = +this.value;
    sync();
  });
  $("t").addEventListener("change", function () {
    sliderDragging = false;
    seekTo(+this.value);
    this.blur();
  });
  window.addEventListener("pointerup", function () { sliderDragging = false; });
  window.addEventListener("pointercancel", function () { sliderDragging = false; drag = false; });
  window.addEventListener("blur", function () { sliderDragging = false; drag = false; });

  function press(on, off) { on.setAttribute("aria-pressed", "true"); off.setAttribute("aria-pressed", "false"); }
  $("mSphere").onclick = function () { U.uRange.value = 0; press(this, $("mRange")); markDirty(); };
  $("mRange").onclick = function () { U.uRange.value = 1; press(this, $("mSphere")); markDirty(); };
  function setSwapFrontBack(swapped, persist) {
    flip = swapped ? -1 : 1;
    U.uFlip.value = flip;
    $("flip").setAttribute("aria-pressed", flip < 0 ? "true" : "false");
    if ($("swapSyncChk")) $("swapSyncChk").checked = flip < 0;
    markersDoc.settings.swap_front_back = flip < 0;
    rebuildTrack3D();
    updateCompass3D();
    updateOriNote();
    updateListenUI();
    renderMarkersUI();
    drawTrackPlots();
    sync();
    if (liveCtl && liveCtl.isActive()) {
      liveCtl.updateDomHUD();
      if (persist) liveCtl.pushConfig({ swap_front_back: flip < 0 });
    } else if (persist) {
      saveMarkers("sync");
    }
  }
  $("flip").onclick = function () { setSwapFrontBack(flip > 0, true); };
  $("spin").onclick = function () {
    ctl.autoRotate = !ctl.autoRotate;
    this.setAttribute("aria-pressed", ctl.autoRotate ? "true" : "false");
    markDirty();
  };
  $("pDefault").onclick = function () {
    pushUndoSnapshot();
    $("flo").value = 600; $("fhi").value = Math.min(6000, +$("fhi").max || 6000); rebuildActivityBins(); sync();
    if (audioMatchPitch) pushAudioParams(true);
  };
  $("pBand").onclick = function () {
    pushUndoSnapshot();
    $("flo").value = 900; $("fhi").value = Math.min(2200, +$("fhi").max || 2200); rebuildActivityBins(); sync();
    if (audioMatchPitch) pushAudioParams(true);
  };
  $("pAll").onclick = function () {
    pushUndoSnapshot();
    $("flo").value = 600; $("fhi").value = Math.min(12000, +$("fhi").max || 12000); rebuildActivityBins(); sync();
    if (audioMatchPitch) pushAudioParams(true);
  };

  function setPlay(p) {
    if (p) {
      if (loopEnabled && selectedSpan) {
        if (now < selectedSpan.t0 || now >= selectedSpan.t1 - 0.05) now = selectedSpan.t0;
      } else if (now >= DUR - 0.2) {
        now = 0;
      }
      playing = true;
      $("play").textContent = "Pause";
      if (isSoundSpeed(audioSpeed)) {
        pushAudioParams(false);
        player.play(now, audioSpeed);
      } else {
        player.stop(now);
      }
    } else {
      if (playing && isSoundSpeed(audioSpeed) && (player.state === "playing" || player.state === "stalled")) {
        now = player.currentTimeS();
      }
      playing = false;
      $("play").textContent = "Play";
      player.stop(now);
      sync();
    }
  }
  $("play").onclick = function () { setPlay(!playing); };

  $("speed").addEventListener("change", function () {
    var prevSound = isSoundSpeed(audioSpeed);
    audioSpeed = parseFloat(this.value) || 1;
    var nextSound = isSoundSpeed(audioSpeed);
    updateNoteText();
    if (!playing) {
      if (nextSound) player.setRate(audioSpeed);
      return;
    }
    if (prevSound && nextSound) {
      now = player.currentTimeS();
      player.setRate(audioSpeed);
    } else if (prevSound && !nextSound) {
      now = player.currentTimeS();
      player.stop(now);
      sync();
    } else if (!prevSound && nextSound) {
      pushAudioParams(false);
      player.play(now, audioSpeed);
    }
  });

  window.addEventListener("keydown", function (e) {
    var modalOpen = $("prefsModal") && !$("prefsModal").hidden;
    if (e.code === "Escape") {
      if (modalOpen) {
        e.preventDefault();
        setPrefsOpen(false);
        return;
      }
      if ($("helpPop") && !$("helpPop").hidden) {
        e.preventDefault();
        setHelpOpen(false);
        return;
      }
      if (selectedSpan) {
        e.preventDefault();
        pushUndoSnapshot();
        setSelectedSpan(null, null, false);
      }
      return;
    }
    if (modalOpen) return;
    if (liveCtl && liveCtl.isActive()) {
      // Live mode has no transport: the arrows move the look-back playhead,
      // and the file-mode keys (play, loop, marker) do nothing.
      var inField = /^(input|select|textarea)$/i.test((e.target && e.target.tagName) || "");
      if (!inField && (e.code === "ArrowRight" || e.code === "ArrowLeft")) {
        e.preventDefault();
        liveCtl.nudgePlayhead(e.code === "ArrowRight" ? prefs.nudgeS : -prefs.nudgeS);
      } else if (e.code === "Space" && !inField && !/^button$/i.test((e.target && e.target.tagName) || "")) {
        e.preventDefault();
      }
      return;
    }

    var target = e.target;
    var tag = (target && target.tagName ? target.tagName : "").toLowerCase();
    var isTimeSlider = target === $("t");
    var isOtherInput = (tag === "input" && !isTimeSlider) || tag === "select" || tag === "textarea";

    if (!isOtherInput && (e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.code === "KeyZ") {
      e.preventDefault();
      undoSpecChange();
      return;
    }
    if (e.code === "Space" && tag !== "button" && !isOtherInput) {
      e.preventDefault();
      $("play").click();
    } else if (!isOtherInput && (e.code === "ArrowRight" || e.code === "ArrowLeft")) {
      e.preventDefault();
      seekTo(now + (e.code === "ArrowRight" ? prefs.nudgeS : -prefs.nudgeS));
    } else if (!isOtherInput && !e.repeat && !e.ctrlKey && !e.metaKey && !e.altKey && e.code === "KeyL") {
      e.preventDefault();
      setLoop(!loopEnabled);
    } else if (!isOtherInput && !e.repeat && !e.ctrlKey && !e.metaKey && !e.altKey && e.code === "KeyM") {
      e.preventDefault();
      dropMarker();
    }
  });

  var drag = false;
  function seekFromStripEvent(e, commitAudio) {
    var r = strip.getBoundingClientRect();
    var target = Math.max(0, Math.min(DUR, ((e.clientX - r.left) / r.width) * DUR));
    if (commitAudio) {
      seekTo(target);
    } else {
      now = target;
      sync();
    }
  }
  strip.addEventListener("pointerdown", function (e) {
    drag = true;
    strip.setPointerCapture(e.pointerId);
    seekFromStripEvent(e, false);
  });
  strip.addEventListener("pointermove", function (e) {
    if (drag) seekFromStripEvent(e, false);
  });
  strip.addEventListener("pointerup", function (e) {
    if (!drag) return;
    drag = false;
    seekFromStripEvent(e, true);
  });

  /* ---- API & SSE lifecycle ---- */
  function showStatus(kind, text, prog) {
    var b = $("statusBanner");
    b.className = kind || "";
    $("statusText").textContent = text || "";
    if (typeof prog === "number") {
      $("statusBar").style.width = Math.round(Math.max(0, Math.min(1, prog)) * 100) + "%";
    }
  }

  function showActionMsg(msg) {
    var el = $("actionMsg");
    if (!msg) { el.style.display = "none"; el.textContent = ""; return; }
    el.style.display = "block";
    el.textContent = msg;
  }

  function renderMarkersButtons() {
    var box = $("marks");
    box.innerHTML = "";
    markersList.forEach(function (mk) {
      var b = document.createElement("button");
      b.type = "button";
      var hasSpan = typeof mk.end_time_s === "number" && mk.end_time_s > mk.time_s;
      b.textContent = hasSpan
        ? (mk.label + " " + mmss(mk.time_s).slice(0, 5) + "–" + mmss(mk.end_time_s).slice(0, 5))
        : (mk.label + " " + mmss(mk.time_s).slice(0, 5));
      b.onclick = function () {
        if (hasSpan) setSelectedSpan(mk.time_s, mk.end_time_s, true);
        seekTo(mk.time_s);
      };
      box.appendChild(b);
    });
  }

  function applyFileInfo(f) {
    setPlay(false);
    sessionID = f.session_id;
    filePath = f.path || "";
    fileSampleRate = f.format.sample_rate || 48000;
    fileTotalFrames = f.format.frames || Math.round((f.format.duration_s || 1) * fileSampleRate);
    DUR = Math.max(0.1, f.format.duration_s || (fileTotalFrames / fileSampleRate));
    $("t").max = DUR.toFixed(1);
    var nyqMax = Math.max(200, Math.min(12000, Math.floor(fileSampleRate / 2) - 10));
    $("flo").max = String(nyqMax);
    $("fhi").max = String(nyqMax);
    if (+$("flo").value > nyqMax) $("flo").value = nyqMax;
    if (+$("fhi").value > nyqMax) $("fhi").value = nyqMax;
    $("openPath").value = filePath;
    document.title = f.name + " — ambix";
    var cacheNote = f.cache.fallback ? "fallback cache" : ".ambix cache";
    $("fileMeta").textContent = f.name + " · " + mmss(DUR) + " · " + fileSampleRate + " Hz " +
      f.format.bits_per_sample + "-bit · " + (f.layout.id || f.layout.format) + " (" + cacheNote + ")";

    if (f.problems && f.problems.length > 0) {
      $("problems").style.display = "block";
      $("problems").textContent = "File warnings: " + f.problems.join("; ");
    } else {
      $("problems").style.display = "none";
    }

    if (f.spec && f.spec.zooms && f.spec.zooms.length > 0) {
      specLayout = f.spec;
    }
    specPanS = 0;
    specTileCache.clear();
    selectedSpan = null;
    specHistory.clear();
    updateSpanUI();
    setSpecMode(prefs.defaultSpecMode);
    trackRows = [];
    presenceResult = null;
    rebuildTrack3D();
    renderTrackResults();
    renderPresenceResults();

    var aud = f.audio || {};
    var hpMax = Math.min(500, Math.max(20, Math.floor(fileSampleRate / 2) - 100));
    $("audHp").max = String(hpMax);
    audioHp = typeof aud.highpass_hz === "number" ? Math.round(aud.highpass_hz) : 150;
    audioHp = Math.min(audioHp, hpMax);
    $("audHp").value = Math.max(0, audioHp);
    audioAppliedGainDB = typeof aud.auto_gain_db === "number" ? aud.auto_gain_db : null;
    audioLimited = 0;

    player.setFile({
      sessionID: sessionID,
      sampleRate: fileSampleRate,
      totalFrames: fileTotalFrames,
      autoGainDB: audioAppliedGainDB
    });
    pushAudioParams(false);

    var mObj = f.markers || {};
    var mSettings = mObj.settings || {};
    markersDoc = {
      version: mObj.version || 1,
      settings: {
        layout_id: mSettings.layout_id || "",
        clock_start: mSettings.clock_start || "",
        heading_deg: (typeof mSettings.heading_deg === "number" && isFinite(mSettings.heading_deg)) ? mSettings.heading_deg : null,
        swap_front_back: Boolean(mSettings.swap_front_back)
      },
      markers: Array.isArray(mObj.markers) ? mObj.markers.slice() : []
    };
    markersList = markersDoc.markers;

    // R7.6: Recorder header time is NEVER silently trusted as wall-clock time.
    recorderClockStr = (f.recorder_clock && f.recorder_clock.time) ? f.recorder_clock.time : "";
    if (markersDoc.settings.clock_start) {
      clockStartStr = markersDoc.settings.clock_start;
      clockStartS = R7.parseHMS(clockStartStr);
    } else {
      clockStartStr = "";
      clockStartS = null;
    }
    headingDeg = markersDoc.settings.heading_deg;
    flip = markersDoc.settings.swap_front_back ? -1 : 1;
    U.uFlip.value = flip;
    $("flip").setAttribute("aria-pressed", flip < 0 ? "true" : "false");
    $("swapSyncChk").checked = flip < 0;
    $("syncTimeA").value = "";
    $("syncTimeB").value = "";
    $("syncConfirmChk").checked = false;
    $("expForce").checked = false;

    $("trFrom").value = "0";
    $("trTo").value = Math.min(30, DUR).toFixed(1);
    $("prFrom").value = "0";
    $("prTo").value = "0";
    $("expBeamT0").value = "0";
    $("expBeamT1").value = Math.min(10, DUR).toFixed(1);
    updateDefaultExportPath(true);

    if (now > DUR) now = 0;
    updateCompass3D();
    updateOriNote();
    renderMarkersUI();
    updateSyncUI();
    updateListenUI();
    sync();
  }

  var formSyncedSession = "";
  var currentRunID = 0;
  function clearPoints() {
    setPointBuffers(0, new Float32Array(0), new Float32Array(0), new Float32Array(0), new Float32Array(0), new Float32Array(0), new Float32Array(0));
  }
  function applyAnalysisForm(st, forceSync) {
    if (!st || !st.params) return;
    if (typeof st.level_min_db === "number") levelMinDB = st.level_min_db;
    if (!forceSync && formSyncedSession === sessionID) return;
    formSyncedSession = sessionID;
    $("cfgFlo").value = st.params.FLo != null ? st.params.FLo : 600;
    $("cfgFhi").value = st.params.FHi != null ? st.params.FHi : 12000;
    $("cfgSnr").value = st.params.SNRdB != null ? st.params.SNRdB : 10;
    $("cfgDir").value = st.params.MinDirect != null ? st.params.MinDirect : 0.7;
    $("cfgMed").value = st.params.MedianWindowS > 0 ? "window" : "file";
    $("cfgWinS").value = st.params.MedianWindowS > 0 ? st.params.MedianWindowS : 60;
  }

  function fetchPointsNow() {
    if (fetchInFlight) { fetchQueued = true; return; }
    var wantSession = sessionID;
    var wantRun = currentRunID;
    fetchInFlight = true;
    fetchQueued = false;
    fetch("/api/points", { cache: "no-store" })
      .then(function (resp) {
        if (!resp.ok) throw new Error("HTTP " + resp.status);
        var respSess = resp.headers.get("X-Session-ID") || "";
        var respRun = parseInt(resp.headers.get("X-Run-ID") || "0", 10) || 0;
        var lminHdr = parseFloat(resp.headers.get("X-Level-Min-DB"));
        return resp.arrayBuffer().then(function (buf) {
          return { buf: buf, respSess: respSess, respRun: respRun, lminHdr: lminHdr };
        });
      })
      .then(function (res) {
        if (wantSession && sessionID !== wantSession) return;
        if (res.respSess && sessionID && res.respSess !== sessionID) return;
        if (wantRun && currentRunID && currentRunID !== wantRun) return;
        if (res.respRun && currentRunID && res.respRun !== currentRunID) return;
        if (!isNaN(res.lminHdr)) levelMinDB = res.lminHdr;
        var dec = decodeAMBP(res.buf, levelMinDB);
        setPointBuffers(dec.n, dec.P, dec.T, dec.F, dec.L, dec.S, dec.D);
      })
      .catch(function (err) {
        if (wantSession && sessionID !== wantSession) return;
        showStatus("error", "Could not load points: " + err.message);
      })
      .finally(function () {
        fetchInFlight = false;
        if (fetchQueued) fetchPointsNow();
      });
  }

  function handleAnalysisUpdate(st, isChunk) {
    if (!st) return;
    if (st.session_id && sessionID && st.session_id !== sessionID) {
      setPlay(false);
      currentRunID = 0;
      clearPoints();
      bootstrap();
      return;
    }
    var runChanged = st.run_id && currentRunID && st.run_id !== currentRunID;
    if (st.run_id) currentRunID = st.run_id;
    if (runChanged) {
      chunksSeen = 0;
      clearPoints();
    }
    analysisState = st.state;
    applyAnalysisForm(st, Boolean(runChanged));
    if (isChunk) chunksSeen++;
    if (st.state === "running") {
      if (st.phase === "pass1") {
        showStatus("running", "Pass 1: scanning background noise floor…", 0.05);
      } else {
        var pct = Math.round((st.progress || 0) * 100);
        var chDone = (st.chunks && st.chunks.length) || 0;
        showStatus("running", "Pass 2: analysing " + pct + "% · chunk " + chDone + "/" + (st.total_chunks || "?") +
          " · " + (st.point_count || 0).toLocaleString() + " points", st.progress || 0);
      }
      if ((st.point_count || 0) > N || (runChanged && (st.point_count || 0) > 0)) fetchPointsNow();
    } else if (st.state === "ready") {
      showStatus("", "", 1);
      fetchPointsNow();
    } else if (st.state === "failed") {
      showStatus("error", "Analysis failed: " + (st.error || "unknown error"));
    }
  }

  function connectEvents() {
    if (sse) { sse.close(); sse = null; }
    sse = new EventSource("/api/analysis/events");
    sse.addEventListener("status", function (e) {
      try {
        var ev = JSON.parse(e.data);
        handleAnalysisUpdate(ev.status, false);
      } catch (_) {}
    });
    sse.addEventListener("chunk", function (e) {
      try {
        var ev = JSON.parse(e.data);
        handleAnalysisUpdate(ev.status, true);
      } catch (_) {}
    });
  }

  function bootstrap() {
    var qp = new URLSearchParams(window.location.search);
    if (qp.has("flo")) $("flo").value = qp.get("flo");
    if (qp.has("fhi")) $("fhi").value = qp.get("fhi");
    if (qp.has("minLvl")) $("minLvl").value = qp.get("minLvl");
    if (qp.has("minSnr")) $("minSnr").value = qp.get("minSnr");
    if (qp.has("minDir")) $("minDir").value = qp.get("minDir");
    if (qp.has("t")) now = parseFloat(qp.get("t")) || 0;

    fetch("/api/live/status", { cache: "no-store" })
      .then(function (r) { return r.ok ? r.json() : { active: false }; })
      .catch(function () { return { active: false }; })
      .then(function (liveSt) {
        if (liveSt && liveSt.active && window.AmbixLive) {
          DUR = 30;
          liveCtl = window.AmbixLive.create({
            bindLiveBuffers: function (maxPts, pos, tArr, fArr, lArr, sArr, dArr) {
              N = maxPts; P = pos; T = tArr; F = fArr; L = lArr; S = sArr; D = dArr;
              geo.setAttribute("position", new THREE.BufferAttribute(P, 3));
              geo.setAttribute("aT", new THREE.BufferAttribute(T, 1));
              geo.setAttribute("aF", new THREE.BufferAttribute(F, 1));
              geo.setAttribute("aL", new THREE.BufferAttribute(L, 1));
              geo.setAttribute("aSnr", new THREE.BufferAttribute(S, 1));
              geo.setAttribute("aDir", new THREE.BufferAttribute(D, 1));
              geo.boundingSphere = new THREE.Sphere(new THREE.Vector3(), 20);
              U.uLref.value = 30;
              markDirty();
            },
            markPointsUpdated: function () {
              geo.attributes.position.needsUpdate = true;
              geo.attributes.aT.needsUpdate = true;
              geo.attributes.aF.needsUpdate = true;
              geo.attributes.aL.needsUpdate = true;
              geo.attributes.aSnr.needsUpdate = true;
              geo.attributes.aDir.needsUpdate = true;
              markDirty();
            },
            setLiveNow: function (tSec) {
              now = tSec;
              syncPlayhead(performance.now(), false);
            },
            setTrailSeconds: function (sec) { this.setLiveTrailDefault(sec); },
            setLiveTrailDefault: function (sec) {
              var maxW = Math.min(600, Math.max(10, DUR));
              $("win").value = Math.min(100, Math.max(0, Math.round(Math.log10(sec) / Math.log10(maxW) * 100)));
              sync();
            },
            getFlo: function () { return U.uFlo.value; },
            getFhi: function () { return U.uFhi.value; },
            getWin: function () { return U.uWin.value; },
            getDragBox: function () { return specDragBox; },
            pushListenConfig: function () { pushAudioParams(false); },
            setAppliedGain: function (db) { audioAppliedGainDB = db; },
            syncFilters: function () { sync(); },
            isSwapped: function () { return flip < 0; },
            showStatus: showStatus
          });
          liveCtl.start(liveSt);
          updateListenUI();
          sync();
          return;
        }
        bootstrapFileMode(qp);
      });
  }

  function bootstrapFileMode(qp) {
    fetch("/api/file", { cache: "no-store" })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
      .then(function (res) {
        if (!res.ok) {
          showStatus("error", res.body.error || "No recording is open.");
          return;
        }
        applyFileInfo(res.body);
        if (qp.has("win")) {
          var wantW = parseFloat(qp.get("win"));
          var maxW = Math.min(600, Math.max(10, DUR));
          if (!isNaN(wantW) && wantW > 0) {
            $("win").value = Math.min(100, Math.max(0, Math.round(Math.log10(wantW) / Math.log10(maxW) * 100)));
          }
        } else {
          var defMax = Math.min(600, Math.max(10, DUR));
          $("win").value = Math.round(Math.log10(Math.min(10, defMax)) / Math.log10(defMax) * 100);
        }
        if (qp.has("t")) {
          now = Math.max(0, Math.min(DUR, parseFloat(qp.get("t")) || 0));
        } else {
          now = Math.min(10, DUR * 0.5);
        }
        sync();
        connectEvents();
      })
      .catch(function (err) {
        showStatus("error", "Could not connect to ambix server: " + err.message);
      });
  }

  $("openBtn").onclick = function () {
    showActionMsg("");
    var path = R7.cleanPastedPath($("openPath").value);
    $("openPath").value = path;
    fetch("/api/open", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ path: path })
    })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
      .then(function (res) {
        if (!res.ok) { showActionMsg(res.body.error || "Could not open recording."); return; }
        chunksSeen = 0;
        clearPoints();
        applyFileInfo(res.body);
        now = Math.min(10, DUR * 0.5);
        sync();
        connectEvents();
      })
      .catch(function (err) { showActionMsg("Open failed: " + err.message); });
  };

  $("reanalyseBtn").onclick = function () {
    showActionMsg("");
    var payload = {
      f_lo_hz: parseFloat($("cfgFlo").value),
      f_hi_hz: parseFloat($("cfgFhi").value),
      snr_db: parseFloat($("cfgSnr").value),
      min_direct: parseFloat($("cfgDir").value),
      median: $("cfgMed").value,
      median_window_s: parseFloat($("cfgWinS").value),
      force: false
    };
    fetch("/api/analysis", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload)
    })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
      .then(function (res) {
        if (!res.ok) { showActionMsg(res.body.error || "Re-analysis rejected."); return; }
        chunksSeen = 0;
        clearPoints();
        handleAnalysisUpdate(res.body, false);
      })
      .catch(function (err) { showActionMsg("Re-analysis failed: " + err.message); });
  };

  /* ---- R7: Tools drawer ---- */
  function showMiniMsg(id, kind, text) {
    var el = $(id);
    if (!el) return;
    if (!text) {
      el.className = "miniMsg";
      el.textContent = "";
      return;
    }
    el.className = "miniMsg " + (kind || "info");
    el.textContent = text;
  }

  function setToolTab(tab) {
    activeToolTab = tab || null;
    var tools = $("tools");
    var closeBtn = $("btnToolsClose");
    if (!activeToolTab) {
      tools.classList.add("collapsed");
      closeBtn.style.display = "none";
    } else {
      tools.classList.remove("collapsed");
      closeBtn.style.display = "inline-block";
    }
    var map = {
      markers: { btn: "btnTabMarkers", pane: "paneMarkers" },
      track: { btn: "btnTabTrack", pane: "paneTrack" },
      sync: { btn: "btnTabSync", pane: "paneSync" },
      export: { btn: "btnTabExport", pane: "paneExport" }
    };
    Object.keys(map).forEach(function (k) {
      var active = activeToolTab === k;
      $(map[k].btn).setAttribute("aria-selected", active ? "true" : "false");
      $(map[k].pane).classList.toggle("active", active);
    });
    if (activeToolTab === "track") {
      drawTrackPlots();
      drawPresencePlot();
    } else if (activeToolTab === "sync") {
      updateSyncUI();
    } else if (activeToolTab === "export") {
      updateDefaultExportPath(false);
    }
  }
  ["btnTabMarkers", "btnTabTrack", "btnTabSync", "btnTabExport"].forEach(function (id) {
    $(id).onclick = function () {
      var t = this.getAttribute("data-tab");
      setToolTab(activeToolTab === t ? null : t);
    };
  });
  $("btnToolsClose").onclick = function () { setToolTab(null); };

  /* ---- R7.1: Zoomable spectrogram strip ---- */
  var specCanvas = $("specStrip");

  function specMaxHz() {
    return (specLayout && specLayout.max_hz) ? specLayout.max_hz : Math.min(12000, fileSampleRate / 2);
  }

  function specZoomInfo(tileZoom) {
    var zooms = (specLayout && specLayout.zooms) || [];
    for (var i = 0; i < zooms.length; i++) {
      if (zooms[i].zoom === tileZoom) return zooms[i];
    }
    return { zoom: tileZoom, tile_seconds: tileZoom === 1 ? 15 : 60, tile_count: Math.max(1, Math.ceil(DUR / (tileZoom === 1 ? 15 : 60))) };
  }

  function retryFailedSpecTiles() {
    specTileCache.forEach(function (entry, key) {
      if (entry.status === "error") specTileCache.delete(key);
    });
  }

  function getSpecTile(tileZoom, idx, minCap) {
    if (!sessionID) return null;
    var key = sessionID + ":" + tileZoom + ":" + idx;
    var entry = specTileCache.get(key);
    if (entry) {
      // Refresh LRU order.
      specTileCache.delete(key);
      specTileCache.set(key, entry);
      return entry;
    }
    var cap = Math.max(64, (minCap || 0) + 32);
    while (specTileCache.size >= cap) {
      var oldest = specTileCache.keys().next().value;
      if (oldest === undefined) break;
      specTileCache.delete(oldest);
    }
    var wantSession = sessionID;
    var img = new Image();
    entry = { status: "loading", img: img, error: "", retries: 0 };
    specTileCache.set(key, entry);
    function startLoad() {
      img.removeAttribute("src");
      img.src = "/api/spec/" + tileZoom + "/" + idx + ".png?session_id=" + encodeURIComponent(wantSession);
    }
    img.onload = function () {
      if (sessionID !== wantSession) return;
      entry.status = "ready";
      entry.error = "";
      drawSpecStrip();
    };
    img.onerror = function () {
      if (sessionID !== wantSession) return;
      if (entry.retries < 3) {
        entry.retries++;
        var delayMs = 1000 * Math.pow(2, entry.retries - 1);
        setTimeout(function () {
          if (sessionID !== wantSession || specTileCache.get(key) !== entry) return;
          startLoad(entry.retries);
        }, delayMs);
        drawSpecStrip();
        return;
      }
      entry.status = "error";
      entry.error = "Tile failed to load";
      drawSpecStrip();
    };
    startLoad(0);
    return entry;
  }

  function currentSpecWindow() {
    return R7.specWindowForZoom(specMode, now, DUR, specPanS);
  }

  function drawSpecStrip() {
    if (liveCtl && liveCtl.isActive()) {
      liveCtl.drawWaterfall();
      return;
    }
    var wrap = $("specWrap");
    if (!wrap || !specCanvas) return;
    if (specMode === "off") {
      wrap.classList.add("hidden");
      $("specInfo").textContent = "Spectrogram off";
      return;
    }
    wrap.classList.remove("hidden");
    var dpr = Math.min(2, window.devicePixelRatio || 1);
    var w = specCanvas.clientWidth, h = specCanvas.clientHeight;
    if (w <= 0 || h <= 0) return;
    if (specCanvas.width !== Math.round(w * dpr) || specCanvas.height !== Math.round(h * dpr)) {
      specCanvas.width = Math.round(w * dpr);
      specCanvas.height = Math.round(h * dpr);
    }
    var ctx = specCanvas.getContext("2d");
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.fillStyle = "#0a0f14";
    ctx.fillRect(0, 0, w, h);

    var win = currentSpecWindow();
    var span = Math.max(0.01, win.t1 - win.t0);
    var maxHz = specMaxHz();
    var zi = specZoomInfo(win.tileZoom);
    var tileSec = zi.tile_seconds || 60;
    var tileCount = Math.max(1, zi.tile_count || Math.ceil(DUR / tileSec));
    var firstIdx = Math.max(0, Math.floor(win.t0 / tileSec));
    var lastIdx = Math.min(tileCount - 1, Math.floor(Math.max(0, win.t1 - 1e-6) / tileSec));
    var visibleTiles = Math.max(1, lastIdx - firstIdx + 1);

    var loadingCount = 0;
    var failedCount = 0;
    for (var idx = firstIdx; idx <= lastIdx; idx++) {
      var tileT0 = idx * tileSec;
      var tileT1 = tileT0 + tileSec;
      var x0 = ((tileT0 - win.t0) / span) * w;
      var x1 = ((tileT1 - win.t0) / span) * w;
      var tile = getSpecTile(win.tileZoom, idx, visibleTiles);
      if (tile && tile.status === "ready") {
        ctx.drawImage(tile.img, x0, 0, x1 - x0, h);
      } else if (tile && tile.status === "loading") {
        loadingCount++;
        ctx.fillStyle = "#111c26";
        ctx.fillRect(Math.max(0, x0), 0, Math.min(w, x1) - Math.max(0, x0), h);
      } else if (tile && tile.status === "error") {
        failedCount++;
        var rx0 = Math.max(0, x0);
        var rw = Math.min(w, x1) - rx0;
        ctx.fillStyle = "#3a141a";
        ctx.fillRect(rx0, 0, rw, h);
        if (rw >= 38) {
          ctx.fillStyle = "#ff9ea8";
          ctx.font = "9.5px ui-monospace, Menlo, Consolas, monospace";
          ctx.fillText("tile err", rx0 + 4, h / 2 + 3);
        }
      }
    }

    // Current pitch filter band overlay [flo..fhi].
    var lo = U.uFlo.value, hi = U.uFhi.value;
    var yHi = (1 - Math.min(1, hi / maxHz)) * h;
    var yLo = (1 - Math.min(1, lo / maxHz)) * h;
    ctx.fillStyle = "rgba(53,208,255,.10)";
    ctx.fillRect(0, yHi, w, Math.max(1, yLo - yHi));

    var activeHandle = specBandDrag ? specBandDrag.handle : specHoverHandle;
    function drawFilterLine(yPos, isActive) {
      ctx.strokeStyle = isActive ? "#8be4ff" : "rgba(53,208,255,.65)";
      ctx.lineWidth = isActive ? 2 : 1;
      ctx.beginPath();
      ctx.moveTo(0, yPos + 0.5);
      ctx.lineTo(w, yPos + 0.5);
      ctx.stroke();
      // Subtle edge handle tick so draggable lines are discoverable.
      ctx.fillStyle = isActive ? "#8be4ff" : "rgba(53,208,255,.75)";
      ctx.fillRect(w - 18, Math.max(0, Math.min(h - 3, yPos - 1)), 14, isActive ? 3 : 2);
    }
    drawFilterLine(yHi, activeHandle === "hi");
    drawFilterLine(yLo, activeHandle === "lo");

    // Active time span highlight [t0..t1].
    if (selectedSpan && selectedSpan.t1 >= win.t0 && selectedSpan.t0 <= win.t1) {
      var sx0 = Math.max(0, ((selectedSpan.t0 - win.t0) / span) * w);
      var sx1 = Math.min(w, ((selectedSpan.t1 - win.t0) / span) * w);
      ctx.fillStyle = "rgba(255,176,0,.14)";
      ctx.fillRect(sx0, 0, Math.max(2, sx1 - sx0), h);
      ctx.strokeStyle = "rgba(255,176,0,.85)";
      ctx.lineWidth = 1;
      if (selectedSpan.t0 >= win.t0 && selectedSpan.t0 <= win.t1) {
        ctx.beginPath(); ctx.moveTo(sx0 + 0.5, 0); ctx.lineTo(sx0 + 0.5, h); ctx.stroke();
      }
      if (selectedSpan.t1 >= win.t0 && selectedSpan.t1 <= win.t1) {
        ctx.beginPath(); ctx.moveTo(sx1 - 0.5, 0); ctx.lineTo(sx1 - 0.5, h); ctx.stroke();
      }
    }

    // Frequency scale labels on left.
    ctx.fillStyle = "rgba(223,232,238,.72)";
    ctx.font = "9.5px ui-monospace, Menlo, Consolas, monospace";
    var kSteps = maxHz >= 8000 ? [2000, 6000, 10000] : [1000, 3000, 5000];
    kSteps.forEach(function (hz) {
      if (hz >= maxHz) return;
      var y = (1 - hz / maxHz) * h;
      ctx.fillStyle = "rgba(255,255,255,.12)";
      ctx.fillRect(0, y, w, 1);
      ctx.fillStyle = "rgba(223,232,238,.78)";
      ctx.fillText((hz / 1000).toFixed(0) + "k", 4, Math.max(10, y - 2));
    });

    // Presence intervals highlight at top.
    if (presenceResult && presenceResult.intervals) {
      ctx.fillStyle = "rgba(92,224,158,.75)";
      presenceResult.intervals.forEach(function (iv) {
        if (iv.to_s < win.t0 || iv.from_s > win.t1) return;
        var px0 = Math.max(0, ((iv.from_s - win.t0) / span) * w);
        var px1 = Math.min(w, ((iv.to_s - win.t0) / span) * w);
        ctx.fillRect(px0, 0, Math.max(2, px1 - px0), 4);
      });
    }

    // Markers (point ticks and span brackets).
    markersList.forEach(function (mk) {
      var hasSpan = typeof mk.end_time_s === "number" && mk.end_time_s > mk.time_s;
      if (hasSpan) {
        if (mk.end_time_s < win.t0 || mk.time_s > win.t1) return;
        var mx0 = Math.max(0, ((mk.time_s - win.t0) / span) * w);
        var mx1 = Math.min(w, ((mk.end_time_s - win.t0) / span) * w);
        var mw = Math.max(3, mx1 - mx0);
        ctx.fillStyle = "rgba(255,79,139,.18)";
        ctx.fillRect(mx0, h - 12, mw, 12);
        ctx.fillStyle = "#ff4f8b";
        ctx.fillRect(mx0, h - 3, mw, 3);
        ctx.fillRect(mx0, h - 12, 1.5, 12);
        ctx.fillRect(mx0 + mw - 1.5, h - 12, 1.5, 12);
      } else {
        if (mk.time_s < win.t0 || mk.time_s > win.t1) return;
        var mx = ((mk.time_s - win.t0) / span) * w;
        ctx.fillStyle = "#ff4f8b";
        ctx.fillRect(mx - 1, h - 10, 2, 10);
      }
    });

    // Active 3D trail window [now - uWin .. now] and playhead line.
    var trailT0 = Math.max(0, now - U.uWin.value);
    if (now >= win.t0 && trailT0 <= win.t1) {
      var tx0 = Math.max(0, ((trailT0 - win.t0) / span) * w);
      var tx1 = Math.min(w, ((now - win.t0) / span) * w);
      if (tx1 > tx0 + 1) {
        ctx.fillStyle = "rgba(255,255,255,.10)";
        ctx.fillRect(tx0, 0, tx1 - tx0, h);
        ctx.fillStyle = "rgba(255,255,255,.55)";
        ctx.fillRect(tx0, 0, tx1 - tx0, 2);
        if (trailT0 >= win.t0 && trailT0 <= win.t1) {
          ctx.save();
          ctx.strokeStyle = "rgba(255,255,255,.45)";
          ctx.lineWidth = 1;
          ctx.setLineDash([3, 3]);
          ctx.beginPath();
          ctx.moveTo(tx0 + 0.5, 0);
          ctx.lineTo(tx0 + 0.5, h);
          ctx.stroke();
          ctx.restore();
        }
      }
    }
    if (now >= win.t0 && now <= win.t1) {
      var px = ((now - win.t0) / span) * w;
      ctx.fillStyle = "#fff";
      ctx.fillRect(px - 1, 0, 2, h);
      ctx.beginPath();
      ctx.moveTo(px - 5, 0);
      ctx.lineTo(px + 5, 0);
      ctx.lineTo(px, 6);
      ctx.closePath();
      ctx.fill();
    }

    // Drag selection box (shown once pointer moves past click threshold).
    if (specDragBox) {
      var bx = Math.min(specDragBox.x0, specDragBox.x1);
      var by = Math.min(specDragBox.y0, specDragBox.y1);
      var bw = Math.abs(specDragBox.x1 - specDragBox.x0);
      var bh = Math.abs(specDragBox.y1 - specDragBox.y0);
      if (bw >= 4 || bh >= 4) {
        ctx.fillStyle = "rgba(255,176,0,.20)";
        ctx.fillRect(bx, by, bw, bh);
        ctx.strokeStyle = "#ffb000";
        ctx.lineWidth = 1.5;
        ctx.strokeRect(bx + 0.5, by + 0.5, bw, bh);
      }
    }

    var infoTxt = mmss(win.t0) + "–" + mmss(win.t1) + " · 0–" + (maxHz / 1000).toFixed(1) + " kHz";
    if (failedCount > 0) infoTxt += " · " + failedCount + " tile(s) failed (click Center to retry)";
    else if (loadingCount > 0) infoTxt += " · rendering tile…";
    $("specInfo").textContent = infoTxt;
  }

  function setSpecMode(mode) {
    specMode = mode;
    if (mode === "all" || mode === "off") specPanS = 0;
    retryFailedSpecTiles();
    var btns = { off: "spOff", "15s": "sp15", "60s": "sp60", "5m": "sp5m", all: "spAll" };
    Object.keys(btns).forEach(function (k) {
      $(btns[k]).setAttribute("aria-pressed", k === specMode ? "true" : "false");
    });
    drawSpecStrip();
    syncDockReserve();
  }
  $("spOff").onclick = function () { setSpecMode("off"); };
  $("sp15").onclick = function () { setSpecMode("15s"); };
  $("sp60").onclick = function () { setSpecMode("60s"); };
  $("sp5m").onclick = function () { setSpecMode("5m"); };
  $("spAll").onclick = function () { setSpecMode("all"); };
  $("spPrev").onclick = function () {
    var win = currentSpecWindow();
    specPanS -= Math.max(5, (win.t1 - win.t0) * 0.5);
    retryFailedSpecTiles();
    drawSpecStrip();
  };
  $("spNext").onclick = function () {
    var win = currentSpecWindow();
    specPanS += Math.max(5, (win.t1 - win.t0) * 0.5);
    retryFailedSpecTiles();
    drawSpecStrip();
  };
  $("spFollow").onclick = function () { specPanS = 0; retryFailedSpecTiles(); drawSpecStrip(); };

  var SPEC_DRAG_PX = 8;
  var specPlayDrag = false; // live mode: the playhead is being dragged
  var specTrailDrag = false; // live mode: the trail's tail marker is being dragged

  // nearLiveTrail reports whether CSS x (px) is on the dashed tail of the
  // live trail, which can be dragged to set the trail length.
  function nearLiveTrail(px, width) {
    if (!(liveCtl && liveCtl.isActive())) return false;
    return Math.abs(px - liveCtl.stripGeometry(width).xTrail) <= 7;
  }

  // nearLivePlayhead reports whether CSS x (px) is on the live playhead or in
  // the NOW gutter to its right, where a press grabs the playhead.
  function nearLivePlayhead(px, width) {
    if (!(liveCtl && liveCtl.isActive())) return false;
    var g = liveCtl.stripGeometry(width);
    return Math.abs(px - g.xPlay) <= 8 || px >= g.xNow;
  }

  // finishLiveSpecBox ends a press on the live waterfall. A click moves the
  // playhead there; a box sets the pitch filter from its top and bottom. The
  // waterfall scrolls under the box, so its width carries no meaning.
  function finishLiveSpecBox() {
    var box = specDragBox;
    specDragBox = null;
    var dx = Math.abs(box.x1 - box.x0);
    var dy = Math.abs(box.y1 - box.y0);
    if (dx < SPEC_DRAG_PX && dy < SPEC_DRAG_PX) {
      liveCtl.setPlayheadX(box.x0, box.w);
      return;
    }
    if (dy >= SPEC_DRAG_PX) {
      var maxHz = specMaxHz();
      var minHz = +$("flo").min || 100;
      var nyqMax = +$("fhi").max || 12000;
      var hzAt = function (y) { return R7.specCoordsToTimeFreq(0, y, box.w, box.h, 0, 1, maxHz).freqHz; };
      var fLo = Math.max(minHz, Math.min(nyqMax - 50, Math.round(hzAt(Math.max(box.y0, box.y1)) / 50) * 50));
      var fHi = Math.max(fLo + 50, Math.min(nyqMax, Math.round(hzAt(Math.min(box.y0, box.y1)) / 50) * 50));
      pushUndoSnapshot(currentFilterSnapshot());
      $("flo").value = String(fLo);
      $("fhi").value = String(fHi);
      sync();
    }
    drawSpecStrip();
  }

  specCanvas.addEventListener("pointerdown", function (e) {
    if ((specMode === "off" && !(liveCtl && liveCtl.isActive())) || e.button !== 0) return;
    var r = specCanvas.getBoundingClientRect();
    var px = e.clientX - r.left;
    var py = e.clientY - r.top;
    if (nearLivePlayhead(px, r.width)) {
      specPlayDrag = true;
      specCanvas.style.cursor = "ew-resize";
      try { specCanvas.setPointerCapture(e.pointerId); } catch (_) {}
      liveCtl.setPlayheadX(px, r.width);
      return;
    }
    if (nearLiveTrail(px, r.width)) {
      specTrailDrag = true;
      specCanvas.style.cursor = "ew-resize";
      try { specCanvas.setPointerCapture(e.pointerId); } catch (_) {}
      return;
    }
    var hit = R7.specBandHitTest(py, r.height, U.uFlo.value, U.uFhi.value, specMaxHz(), 7);
    if (hit) {
      specBandDrag = {
        handle: hit,
        anchorHz: hit === "hi" ? U.uFlo.value : U.uFhi.value,
        startSnap: currentFilterSnapshot(),
        changed: false
      };
      specHoverHandle = hit;
      specCanvas.style.cursor = "ns-resize";
      try { specCanvas.setPointerCapture(e.pointerId); } catch (_) {}
      drawSpecStrip();
      return;
    }
    specDragBox = {
      x0: px,
      y0: py,
      x1: px,
      y1: py,
      w: r.width,
      h: r.height,
      win: currentSpecWindow()
    };
    try { specCanvas.setPointerCapture(e.pointerId); } catch (_) {}
    drawSpecStrip();
  });

  specCanvas.addEventListener("pointermove", function (e) {
    if (specMode === "off" && !(liveCtl && liveCtl.isActive())) return;
    var r = specCanvas.getBoundingClientRect();
    var py = Math.max(0, Math.min(r.height, e.clientY - r.top));
    if (specPlayDrag) {
      liveCtl.setPlayheadX(e.clientX - r.left, r.width);
      return;
    }
    if (specTrailDrag) {
      liveCtl.setTrailX(e.clientX - r.left, r.width);
      return;
    }
    if (specBandDrag) {
      var minHz = +$("flo").min || 100;
      var maxHz = +$("fhi").max || specMaxHz();
      var res = R7.dragFilterBand(specBandDrag.handle, py, r.height, specBandDrag.anchorHz, minHz, maxHz, 50);
      specBandDrag.handle = res.handle;
      specHoverHandle = res.handle;
      if (+$("flo").value !== res.fLo || +$("fhi").value !== res.fHi) {
        specBandDrag.changed = true;
        $("flo").value = String(res.fLo);
        $("fhi").value = String(res.fHi);
        rebuildActivityBins();
        sync();
      } else {
        drawSpecStrip();
      }
      return;
    }
    if (specDragBox) {
      specDragBox.x1 = Math.max(0, Math.min(r.width, e.clientX - r.left));
      specDragBox.y1 = py;
      drawSpecStrip();
      return;
    }
    if (nearLivePlayhead(e.clientX - r.left, r.width) || nearLiveTrail(e.clientX - r.left, r.width)) {
      specHoverHandle = null;
      specCanvas.style.cursor = "ew-resize";
      return;
    }
    var hit = R7.specBandHitTest(py, r.height, U.uFlo.value, U.uFhi.value, specMaxHz(), 7);
    if (hit !== specHoverHandle || specCanvas.style.cursor === "ew-resize") {
      specHoverHandle = hit;
      specCanvas.style.cursor = hit ? "ns-resize" : "crosshair";
      drawSpecStrip();
    }
  });

  specCanvas.addEventListener("pointerleave", function () {
    if (specBandDrag || specDragBox) return;
    if (specHoverHandle !== null) {
      specHoverHandle = null;
      specCanvas.style.cursor = "crosshair";
      drawSpecStrip();
    }
  });

  specCanvas.addEventListener("pointercancel", function () {
    specPlayDrag = false;
    specTrailDrag = false;
    if (specBandDrag) {
      specBandDrag = null;
      specHoverHandle = null;
      specCanvas.style.cursor = "crosshair";
      drawSpecStrip();
    }
    if (specDragBox) {
      specDragBox = null;
      drawSpecStrip();
    }
  });

  specCanvas.addEventListener("pointerup", function () {
    if (specPlayDrag || specTrailDrag) {
      specPlayDrag = false;
      specTrailDrag = false;
      specCanvas.style.cursor = "crosshair";
      return;
    }
    if (specDragBox && liveCtl && liveCtl.isActive()) {
      finishLiveSpecBox();
      return;
    }
    if (specBandDrag) {
      var bd = specBandDrag;
      specBandDrag = null;
      if (bd.changed) {
        pushUndoSnapshot(bd.startSnap);
        if (audioMatchPitch) pushAudioParams(true);
      }
      drawSpecStrip();
      return;
    }
    if (!specDragBox) return;
    var box = specDragBox;
    specDragBox = null;
    var win = box.win || currentSpecWindow();
    var maxHz = specMaxHz();
    var dx = Math.abs(box.x1 - box.x0);
    var dy = Math.abs(box.y1 - box.y0);
    if (dx < SPEC_DRAG_PX && dy < SPEC_DRAG_PX) {
      var pt = R7.specCoordsToTimeFreq(box.x0, box.y0, box.w, box.h, win.t0, win.t1, maxHz);
      seekTo(pt.timeS);
      drawSpecStrip();
      return;
    }
    pushUndoSnapshot(currentFilterSnapshot());
    var pA = R7.specCoordsToTimeFreq(Math.min(box.x0, box.x1), Math.max(box.y0, box.y1), box.w, box.h, win.t0, win.t1, maxHz);
    var pB = R7.specCoordsToTimeFreq(Math.max(box.x0, box.x1), Math.min(box.y0, box.y1), box.w, box.h, win.t0, win.t1, maxHz);
    var pitchChanged = false;
    if (dy >= SPEC_DRAG_PX) {
      var minHz = +$("flo").min || 100;
      var nyqMax = +$("fhi").max || 12000;
      var fLo = Math.max(minHz, Math.min(nyqMax - 50, Math.round(pA.freqHz / 50) * 50));
      var fHi = Math.max(fLo + 50, Math.min(nyqMax, Math.round(pB.freqHz / 50) * 50));
      $("flo").value = String(fLo);
      $("fhi").value = String(fHi);
      pitchChanged = true;
    }
    if (dx >= SPEC_DRAG_PX) {
      var t0 = Math.max(0, Math.min(DUR, pA.timeS));
      var t1 = Math.max(t0 + 0.1, Math.min(DUR, pB.timeS));
      setSelectedSpan(t0, t1, true);
      if (pitchChanged) rebuildActivityBins();
      seekTo(t0);
    } else if (pitchChanged) {
      rebuildActivityBins();
      sync();
    }
    if (pitchChanged && audioMatchPitch) pushAudioParams(true);
    drawSpecStrip();
  });

  specCanvas.addEventListener("dblclick", function (e) {
    if (specMode === "off") return;
    e.preventDefault();
    specDragBox = null;
    specBandDrag = null;
    var minHz = +$("flo").min || 100;
    var maxHz = +$("fhi").max || specMaxHz();
    var willChange = (+$("flo").value !== minHz) || (+$("fhi").value !== maxHz) ||
      (prefs.specDoubleClickClearsSpan && selectedSpan !== null);
    if (!willChange) return;
    pushUndoSnapshot(currentFilterSnapshot());
    $("flo").value = String(minHz);
    $("fhi").value = String(maxHz);
    if (prefs.specDoubleClickClearsSpan) {
      setSelectedSpan(null, null, false);
    }
    rebuildActivityBins();
    sync();
    if (audioMatchPitch) pushAudioParams(true);
  });

  /* ---- R7.3: Markers CRUD & persistence ---- */
  function buildMarkersPayload() {
    var settings = {
      swap_front_back: Boolean(markersDoc.settings.swap_front_back)
    };
    if (markersDoc.settings.layout_id) settings.layout_id = markersDoc.settings.layout_id;
    if (markersDoc.settings.clock_start) settings.clock_start = markersDoc.settings.clock_start;
    if (typeof markersDoc.settings.heading_deg === "number" && isFinite(markersDoc.settings.heading_deg)) {
      settings.heading_deg = markersDoc.settings.heading_deg;
    }
    return {
      session_id: sessionID,
      version: markersDoc.version || 1,
      settings: settings,
      markers: markersList.slice()
    };
  }

  function findMarkerByID(id) {
    for (var i = 0; i < markersList.length; i++) {
      if (markersList[i].id === id) return markersList[i];
    }
    return null;
  }

  var markersSaveQueuedTarget = "markers";
  function saveMarkers(msgTarget) {
    if (!sessionID) return Promise.resolve(false);
    if (markersSaveInFlight) {
      markersSaveQueued = true;
      markersSaveQueuedTarget = msgTarget || markersSaveQueuedTarget;
      return Promise.resolve(true);
    }
    markersSaveInFlight = true;
    markersSaveQueued = false;
    var wantSession = sessionID;
    var payload = buildMarkersPayload();
    var targetID = msgTarget === "sync" ? "syncStatus" : "mkStatus";
    return fetch("/api/markers", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload)
    })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
      .then(function (res) {
        if (sessionID !== wantSession) return false;
        if (!res.ok) {
          showMiniMsg(targetID, "err", res.body.error || "Could not save markers.");
          return false;
        }
        // Only adopt server echo when no newer local mutation was queued while in flight.
        if (!markersSaveQueued) {
          markersDoc.version = res.body.version || 1;
          markersDoc.settings = Object.assign({
            layout_id: "",
            clock_start: "",
            heading_deg: null,
            swap_front_back: false
          }, res.body.settings || {});
          if (typeof markersDoc.settings.heading_deg !== "number" || !isFinite(markersDoc.settings.heading_deg)) {
            markersDoc.settings.heading_deg = null;
          }
          markersList = Array.isArray(res.body.markers) ? res.body.markers.slice() : [];
          markersDoc.markers = markersList;
          showMiniMsg(targetID, "ok", "Saved to markers.json.");
          // Do NOT rebuild #mkList here so focus stays intact when editing a label/note (S1).
          renderMarkersButtons();
          syncMarkerSelectOptions();
          drawStrip();
          drawSpecStrip();
        }
        return true;
      })
      .catch(function (err) {
        showMiniMsg(targetID, "err", "Save failed: " + err.message);
        return false;
      })
      .finally(function () {
        markersSaveInFlight = false;
        if (markersSaveQueued) {
          var nextTarget = markersSaveQueuedTarget;
          saveMarkers(nextTarget);
        }
      });
  }

  function makeMarkerID() {
    return "m-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 6);
  }

  // meanBearingOver returns the level-weighted mean bearing (mic-relative) of
  // the dots between t0 and t1 that pass the current filters, or null if there
  // are fewer than 8: the same rule as the readout's mean bearing.
  function meanBearingOver(t0, t1) {
    var lo = U.uFlo.value, hi = U.uFhi.value;
    var minL = U.uMinL.value, minS = U.uMinSnr.value, minD = U.uMinDir.value;
    var sx = 0, sy = 0, sz = 0, n = 0;
    for (var i = lower(t0), b = lower(t1 + 0.05); i < b; i++) {
      if (F[i] < lo || F[i] > hi || L[i] < minL || S[i] < minS || D[i] < minD) continue;
      var wgt = Math.pow(10, L[i] / 20);
      sx += P[i * 3] * wgt; sy += P[i * 3 + 1] * wgt; sz += P[i * 3 + 2] * wgt;
      n++;
    }
    if (n < 8) return null;
    var len = Math.hypot(sx, sy, sz) || 1;
    return {
      az: Math.atan2(sy / len, sx / len) * 180 / Math.PI,
      el: Math.asin(Math.max(-1, Math.min(1, sz / len))) * 180 / Math.PI
    };
  }

  function dropMarker() {
    if (!sessionID) return;
    var lo = +$("flo").value, hi = +$("fhi").value;
    if (lo > hi) { var tmp = lo; lo = hi; hi = tmp; }
    var az = null, el = null;
    if (audioMode === "beam") {
      az = Math.round(beamAz * 10) / 10;
      el = Math.round(beamEl * 10) / 10;
    } else {
      // A span marker's bearing must come from inside its span, not from the
      // three seconds before the playhead.
      var mb = (selectedSpan && selectedSpan.t1 > selectedSpan.t0)
        ? meanBearingOver(selectedSpan.t0, selectedSpan.t1)
        : lastMeanBearing;
      if (mb) {
        az = Math.round(mb.az * 10) / 10;
        el = Math.round(mb.el * 10) / 10;
      }
    }
    var mk = {
      id: makeMarkerID(),
      time_s: selectedSpan ? Math.round(selectedSpan.t0 * 100) / 100 : Math.round(now * 100) / 100,
      label: "Marker " + (markersList.length + 1),
      note: "",
      f_lo_hz: lo,
      f_hi_hz: hi
    };
    if (selectedSpan && selectedSpan.t1 > selectedSpan.t0) {
      mk.end_time_s = Math.round(selectedSpan.t1 * 100) / 100;
    }
    if (az !== null && el !== null) {
      mk.az_deg = az;
      mk.el_deg = el;
    }
    markersList.push(mk);
    markersList.sort(function (a, b) { return a.time_s - b.time_s; });
    renderMarkersUI();
    updateSyncUI();
    drawStrip();
    drawSpecStrip();
    if (!activeToolTab) setToolTab("markers");
    saveMarkers("markers");
  }
  $("mkAddBtn").onclick = dropMarker;

  function renderMarkersUI() {
    renderMarkersButtons();
    var list = $("mkList");
    if (!list) return;
    list.innerHTML = "";
    if (markersList.length === 0) {
      var empty = document.createElement("div");
      empty.className = "mkMeta";
      empty.textContent = "No markers yet. Press M or click \"+ Drop marker\" to capture the current time (or active span), bearing, and pitch filter.";
      list.appendChild(empty);
      return;
    }
    markersList.forEach(function (mk) {
      var mkID = mk.id;
      var card = document.createElement("div");
      card.className = "mkItem";

      var top = document.createElement("div");
      top.className = "mkTop";
      var lblInp = document.createElement("input");
      lblInp.type = "text";
      lblInp.value = mk.label || "";
      lblInp.setAttribute("aria-label", "Marker label");
      lblInp.onchange = function () {
        var cur = findMarkerByID(mkID);
        if (!cur) return;
        var v = this.value.trim();
        if (!v) { this.value = cur.label; return; }
        cur.label = v;
        renderMarkersButtons();
        syncMarkerSelectOptions();
        saveMarkers("markers");
      };
      var jumpBtn = document.createElement("button");
      jumpBtn.type = "button";
      jumpBtn.className = "btn";
      jumpBtn.textContent = "Jump";
      jumpBtn.onclick = function () {
        var cur = findMarkerByID(mkID);
        if (!cur) return;
        if (typeof cur.end_time_s === "number" && cur.end_time_s > cur.time_s) {
          setSelectedSpan(cur.time_s, cur.end_time_s, true);
        }
        seekTo(cur.time_s);
      };
      var applyBtn = document.createElement("button");
      applyBtn.type = "button";
      applyBtn.className = "btn";
      applyBtn.textContent = "View";
      applyBtn.title = "Jump to time, restore span, pitch band, and aim beam if recorded";
      applyBtn.onclick = function () {
        var cur = findMarkerByID(mkID);
        if (!cur) return;
        pushUndoSnapshot();
        if (typeof cur.f_lo_hz === "number" && typeof cur.f_hi_hz === "number") {
          $("flo").value = String(cur.f_lo_hz);
          $("fhi").value = String(cur.f_hi_hz);
          rebuildActivityBins();
        }
        if (typeof cur.end_time_s === "number" && cur.end_time_s > cur.time_s) {
          setSelectedSpan(cur.time_s, cur.end_time_s, true);
        }
        if (typeof cur.az_deg === "number" && typeof cur.el_deg === "number") {
          aimBeamMic(cur.az_deg, cur.el_deg);
        }
        seekTo(cur.time_s);
      };
      var delBtn = document.createElement("button");
      delBtn.type = "button";
      delBtn.className = "btn";
      delBtn.textContent = "✕";
      delBtn.setAttribute("aria-label", "Delete marker " + mk.label);
      delBtn.onclick = function () {
        markersList = markersList.filter(function (x) { return x.id !== mkID; });
        markersDoc.markers = markersList;
        renderMarkersUI();
        updateSyncUI();
        saveMarkers("markers");
      };
      top.appendChild(lblInp);
      top.appendChild(jumpBtn);
      top.appendChild(applyBtn);
      top.appendChild(delBtn);

      var meta = document.createElement("div");
      meta.className = "mkMeta";
      var hasSpan = typeof mk.end_time_s === "number" && mk.end_time_s > mk.time_s;
      var parts = [];
      if (hasSpan) {
        parts.push(mmss(mk.time_s) + "–" + mmss(mk.end_time_s) + " (" + (mk.end_time_s - mk.time_s).toFixed(1) + " s)");
      } else {
        parts.push(mmss(mk.time_s) + " (" + mk.time_s.toFixed(1) + " s)");
      }
      var clk = fmtClock(mk.time_s);
      if (clk) {
        var clkEnd = hasSpan ? fmtClock(mk.end_time_s) : "";
        parts.push(clkEnd ? (clk + "–" + clkEnd) : clk);
      }
      if (typeof mk.az_deg === "number" && typeof mk.el_deg === "number") {
        var effAz = R7.applySwapAz(mk.az_deg, flip < 0);
        parts.push(formatAzEl(effAz, mk.el_deg));
      }
      if (typeof mk.f_lo_hz === "number" && typeof mk.f_hi_hz === "number") {
        parts.push(fmtHz(mk.f_lo_hz) + "–" + fmtHz(mk.f_hi_hz));
      }
      meta.textContent = parts.join(" · ");

      var noteInp = document.createElement("input");
      noteInp.type = "text";
      noteInp.className = "mkNote";
      noteInp.placeholder = "Note…";
      noteInp.value = mk.note || "";
      noteInp.setAttribute("aria-label", "Marker note");
      noteInp.onchange = function () {
        var cur = findMarkerByID(mkID);
        if (!cur) return;
        cur.note = this.value;
        saveMarkers("markers");
      };

      card.appendChild(top);
      card.appendChild(meta);
      card.appendChild(noteInp);
      list.appendChild(card);
    });
  }

  /* ---- R7.4: Harmonic tone tracker ---- */
  function rebuildTrack3D() {
    if (!trackRows || trackRows.length < 2) {
      trackLine.geometry.setAttribute("position", new THREE.BufferAttribute(new Float32Array(0), 3));
      trackGroup.visible = false;
      trackDot.visible = false;
      markDirty();
      return;
    }
    var arr = new Float32Array(trackRows.length * 3);
    for (var i = 0; i < trackRows.length; i++) {
      var r = trackRows[i];
      var azR = r.az * Math.PI / 180;
      var elR = r.el * Math.PI / 180;
      var radius = 1.02;
      arr[i * 3] = Math.cos(elR) * Math.cos(azR) * flip * radius;
      arr[i * 3 + 1] = Math.cos(elR) * Math.sin(azR) * flip * radius;
      arr[i * 3 + 2] = Math.sin(elR) * radius;
    }
    trackLine.geometry.setAttribute("position", new THREE.BufferAttribute(arr, 3));
    trackLine.geometry.computeBoundingSphere();
    trackGroup.visible = true;
    updateTrackDot();
    markDirty();
  }

  function updateTrackDot() {
    if (!trackRows || trackRows.length === 0) {
      trackDot.visible = false;
      return;
    }
    var best = null, bestDt = 1.5;
    for (var i = 0; i < trackRows.length; i++) {
      var dt = Math.abs(trackRows[i].t - now);
      if (dt < bestDt) { bestDt = dt; best = trackRows[i]; }
    }
    if (!best) {
      trackDot.visible = false;
      return;
    }
    var azR = best.az * Math.PI / 180;
    var elR = best.el * Math.PI / 180;
    trackDot.position.set(
      Math.cos(elR) * Math.cos(azR) * flip * 1.02,
      Math.cos(elR) * Math.sin(azR) * flip * 1.02,
      Math.sin(elR) * 1.02
    );
    trackDot.visible = true;
  }

  function drawTrackPlots() {
    var box = $("trPlots");
    if (!box) return;
    if (!trackRows || trackRows.length === 0) {
      box.style.display = "none";
      return;
    }
    box.style.display = "flex";
    var tMin = trackRows[0].t, tMax = trackRows[trackRows.length - 1].t;
    var tSpan = Math.max(0.1, tMax - tMin);
    var fMin = Infinity, fMax = -Infinity;
    trackRows.forEach(function (r) {
      if (r.f0 < fMin) fMin = r.f0;
      if (r.f0 > fMax) fMax = r.f0;
    });
    if (fMax <= fMin) { fMin -= 50; fMax += 50; }
    $("trF0Span").textContent = Math.round(fMin) + "–" + Math.round(fMax) + " Hz";
    $("trAzLbl").textContent = headingDeg !== null ? "Compass bearing (°)" : "Azimuth (°)";

    function drawLineCanvas(canvasId, yFn, yLo, yHi, color) {
      var c = $(canvasId);
      if (!c) return;
      var dpr = Math.min(2, window.devicePixelRatio || 1);
      var w = c.clientWidth, h = c.clientHeight;
      if (w <= 0 || h <= 0) return;
      if (c.width !== Math.round(w * dpr) || c.height !== Math.round(h * dpr)) {
        c.width = Math.round(w * dpr);
        c.height = Math.round(h * dpr);
      }
      var x = c.getContext("2d");
      x.setTransform(dpr, 0, 0, dpr, 0, 0);
      x.fillStyle = "#0a0f14";
      x.fillRect(0, 0, w, h);
      // Midline grid.
      x.strokeStyle = "rgba(255,255,255,.10)";
      x.beginPath();
      x.moveTo(0, h / 2); x.lineTo(w, h / 2);
      x.stroke();
      // Points + polyline (break segments across gaps > 2s or wraparound).
      x.strokeStyle = color;
      x.fillStyle = color;
      x.lineWidth = 1.5;
      var prevPx = null, prevPy = null, prevT = null, prevVal = null;
      for (var i = 0; i < trackRows.length; i++) {
        var r = trackRows[i];
        var val = yFn(r);
        var px = ((r.t - tMin) / tSpan) * (w - 8) + 4;
        var py = h - 6 - ((val - yLo) / Math.max(1e-6, yHi - yLo)) * (h - 12);
        if (prevPx !== null && (r.t - prevT) < 2.0 && Math.abs(val - prevVal) < (yHi - yLo) * 0.45) {
          x.beginPath();
          x.moveTo(prevPx, prevPy);
          x.lineTo(px, py);
          x.stroke();
        }
        x.fillRect(px - 1.5, py - 1.5, 3, 3);
        prevPx = px; prevPy = py; prevT = r.t; prevVal = val;
      }
      // Playhead cursor.
      if (now >= tMin && now <= tMax) {
        var cx = ((now - tMin) / tSpan) * (w - 8) + 4;
        x.fillStyle = "rgba(255,255,255,.85)";
        x.fillRect(cx - 0.5, 0, 1, h);
      }
    }

    drawLineCanvas("trAzPlot", function (r) {
      var eff = R7.applySwapAz(r.az, flip < 0);
      return headingDeg !== null ? R7.compassBearing(headingDeg, eff) : eff;
    }, headingDeg !== null ? 0 : -180, headingDeg !== null ? 360 : 180, "#5ce09e");

    drawLineCanvas("trF0Plot", function (r) { return r.f0; }, fMin - 20, fMax + 20, "#ffb000");
  }

  function bindTrackPlotClick(canvasId) {
    $(canvasId).addEventListener("pointerdown", function (e) {
      if (!trackRows || trackRows.length === 0) return;
      var r = this.getBoundingClientRect();
      var u = Math.max(0, Math.min(1, (e.clientX - r.left) / r.width));
      var tMin = trackRows[0].t, tMax = trackRows[trackRows.length - 1].t;
      seekTo(tMin + u * (tMax - tMin));
      drawTrackPlots();
    });
  }
  bindTrackPlotClick("trAzPlot");
  bindTrackPlotClick("trF0Plot");

  function renderTrackResults() {
    var sum = $("trSummary");
    if (!trackRows || trackRows.length === 0) {
      sum.textContent = "";
      drawTrackPlots();
      return;
    }
    var t0 = trackRows[0].t, t1 = trackRows[trackRows.length - 1].t;
    var fMin = Infinity, fMax = -Infinity;
    trackRows.forEach(function (r) { if (r.f0 < fMin) fMin = r.f0; if (r.f0 > fMax) fMax = r.f0; });
    sum.textContent = trackRows.length + " detections · " + mmss(t0) + "–" + mmss(t1) + " · f0 " + Math.round(fMin) + "–" + Math.round(fMax) + " Hz";
    drawTrackPlots();
  }

  function buildTrackPayload() {
    var exRes = R7.parseExcludeBands($("trExclude").value);
    if (!exRes.ok) return { ok: false, error: exRes.error };
    var t0 = parseFloat($("trFrom").value);
    var t1 = parseFloat($("trTo").value);
    if (!isFinite(t0) || !isFinite(t1) || t1 <= t0) {
      return { ok: false, error: "Track range must have From < To." };
    }
    var payload = {
      session_id: sessionID,
      t0: t0,
      t1: t1,
      f_lo: parseFloat($("trFlo").value),
      f_hi: parseFloat($("trFhi").value),
      threshold: parseFloat($("trThresh").value),
      min_direct: parseFloat($("trMinDir").value)
    };
    if (exRes.bands.length > 0) payload.exclude = exRes.bands;
    return { ok: true, payload: payload };
  }

  $("trSpan30").onclick = function () {
    $("trFrom").value = Math.max(0, now - 15).toFixed(1);
    $("trTo").value = Math.min(DUR, now + 15).toFixed(1);
  };
  $("trSpanSpec").onclick = function () {
    var win = currentSpecWindow();
    $("trFrom").value = win.t0.toFixed(1);
    $("trTo").value = win.t1.toFixed(1);
  };
  $("trSpanAll").onclick = function () {
    $("trFrom").value = "0";
    $("trTo").value = DUR.toFixed(1);
  };
  $("trClearBtn").onclick = function () {
    trackRows = [];
    rebuildTrack3D();
    renderTrackResults();
    showMiniMsg("trStatus", "", "");
  };
  $("trRunBtn").onclick = function () {
    var built = buildTrackPayload();
    if (!built.ok) { showMiniMsg("trStatus", "err", built.error); return; }
    var wantSession = sessionID;
    $("trRunBtn").disabled = true;
    showMiniMsg("trStatus", "info", "Running harmonic tone tracker…");
    fetch("/api/track", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(built.payload)
    })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
      .then(function (res) {
        if (sessionID !== wantSession) return;
        if (!res.ok) { showMiniMsg("trStatus", "err", res.body.error || "Tracker failed."); return; }
        trackRows = res.body.rows || [];
        rebuildTrack3D();
        renderTrackResults();
        if (trackRows.length === 0) {
          showMiniMsg("trStatus", "warn", "No harmonic tone detections in that range.");
        } else {
          showMiniMsg("trStatus", "ok", "Tracked " + trackRows.length + " points (green path on sphere).");
        }
      })
      .catch(function (err) { showMiniMsg("trStatus", "err", "Tracker failed: " + err.message); })
      .finally(function () { $("trRunBtn").disabled = false; });
  };

  /* ---- R7.5: Narrow-band tone presence ---- */
  function drawPresencePlot() {
    var wrap = $("prPlotWrap");
    if (!wrap) return;
    if (!presenceResult || !presenceResult.rows || presenceResult.rows.length === 0) {
      wrap.style.display = "none";
      return;
    }
    wrap.style.display = "flex";
    var rows = presenceResult.rows;
    var thresh = (presenceResult.params && presenceResult.params.threshold_db) || 12;
    $("prCountLbl").textContent = (presenceResult.intervals ? presenceResult.intervals.length : 0) + " intervals";

    var c = $("prPlot");
    var dpr = Math.min(2, window.devicePixelRatio || 1);
    var w = c.clientWidth, h = c.clientHeight;
    if (w <= 0 || h <= 0) return;
    if (c.width !== Math.round(w * dpr) || c.height !== Math.round(h * dpr)) {
      c.width = Math.round(w * dpr);
      c.height = Math.round(h * dpr);
    }
    var x = c.getContext("2d");
    x.setTransform(dpr, 0, 0, dpr, 0, 0);
    x.fillStyle = "#0a0f14";
    x.fillRect(0, 0, w, h);

    var t0 = rows[0].t_s, t1 = rows[rows.length - 1].t_s;
    var maxDB = Math.max(thresh + 10, 30);
    rows.forEach(function (r) { if (r.excess_db > maxDB) maxDB = r.excess_db + 2; });

    var yThr = h - 4 - (thresh / maxDB) * (h - 8);
    x.strokeStyle = "rgba(255,207,92,.65)";
    x.setLineDash([3, 3]);
    x.beginPath();
    x.moveTo(0, yThr); x.lineTo(w, yThr);
    x.stroke();
    x.setLineDash([]);

    var stepW = w / rows.length;
    var bw = Math.max(1, stepW);
    for (var i = 0; i < rows.length; i++) {
      var r = rows[i];
      var px = i * stepW;
      var clamped = Math.max(0, r.excess_db);
      var barH = (clamped / maxDB) * (h - 8);
      x.fillStyle = r.on ? "#5ce09e" : "#2e5266";
      x.fillRect(px, h - 4 - barH, bw, barH);
    }
  }

  $("prPlot").addEventListener("pointerdown", function (e) {
    if (!presenceResult || !presenceResult.rows || presenceResult.rows.length === 0) return;
    var r = this.getBoundingClientRect();
    var u = Math.max(0, Math.min(1, (e.clientX - r.left) / r.width));
    var rows = presenceResult.rows;
    var t0 = rows[0].t_s;
    seekTo(Math.min(DUR, t0 + u * rows.length));
  });

  function renderPresenceResults() {
    drawPresencePlot();
    drawStrip();
    drawSpecStrip();
    var box = $("prList");
    if (!box) return;
    box.innerHTML = "";
    if (!presenceResult || !presenceResult.intervals || presenceResult.intervals.length === 0) return;
    var p = presenceResult.params || {};
    var exLo = Math.max(0, Math.round((p.center_hz || 1880) - (p.half_band_hz || 25)));
    var exHi = Math.round((p.center_hz || 1880) + (p.half_band_hz || 25));

    presenceResult.intervals.forEach(function (iv) {
      var row = document.createElement("div");
      row.className = "ivRow";
      var effAz = R7.applySwapAz(iv.az_deg, flip < 0);
      var clkTxt = fmtClock(iv.from_s);
      var line = document.createElement("div");
      line.textContent = mmss(iv.from_s) + "–" + mmss(iv.to_s) + " (" + iv.duration_s.toFixed(0) + " s)" +
        (clkTxt ? " · " + clkTxt : "") + " · " + Math.round(iv.median_hz) + " Hz · +" + iv.peak_db.toFixed(1) + " dB";
      var line2 = document.createElement("div");
      line2.style.color = "var(--dim)";
      line2.textContent = "DOA: " + formatAzEl(effAz, iv.el_deg);

      var btns = document.createElement("div");
      btns.className = "seg";
      var jBtn = document.createElement("button");
      jBtn.type = "button"; jBtn.textContent = "Jump";
      jBtn.onclick = function () { seekTo(iv.from_s); };
      var aBtn = document.createElement("button");
      aBtn.type = "button"; aBtn.textContent = "Aim beam";
      aBtn.onclick = function () { aimBeamMic(iv.az_deg, iv.el_deg); seekTo(iv.from_s); };
      var exBtn = document.createElement("button");
      exBtn.type = "button"; exBtn.textContent = "Exclude in tracker";
      exBtn.onclick = function () {
        var band = exLo + "-" + exHi;
        var cur = $("trExclude").value.trim();
        if (cur.indexOf(band) < 0) {
          $("trExclude").value = cur ? cur + ", " + band : band;
        }
        showMiniMsg("trStatus", "info", "Added " + band + " Hz to tracker exclude bands.");
      };
      btns.appendChild(jBtn);
      btns.appendChild(aBtn);
      btns.appendChild(exBtn);

      row.appendChild(line);
      row.appendChild(line2);
      row.appendChild(btns);
      box.appendChild(row);
    });
  }

  $("prClearBtn").onclick = function () {
    presenceResult = null;
    renderPresenceResults();
    showMiniMsg("prStatus", "", "");
  };
  $("prRunBtn").onclick = function () {
    var center = parseFloat($("prCenter").value);
    var half = parseFloat($("prHalf").value);
    var thresh = parseFloat($("prThresh").value);
    var gapRaw = parseInt($("prGap").value, 10);
    var fromS = parseFloat($("prFrom").value) || 0;
    var toS = parseFloat($("prTo").value) || 0;
    if (!isFinite(center) || center <= 0) {
      showMiniMsg("prStatus", "err", "Enter a positive center frequency in Hz.");
      return;
    }
    var payload = {
      session_id: sessionID,
      center_hz: center,
      half_band_hz: isFinite(half) ? half : 25,
      threshold_db: isFinite(thresh) ? thresh : 12,
      from_s: fromS,
      to_s: toS,
      merge_gap_s: isFinite(gapRaw) ? Math.max(0, gapRaw) : 2
    };
    var wantSession = sessionID;
    $("prRunBtn").disabled = true;
    showMiniMsg("prStatus", "info", "Scanning narrow-band tone presence…");
    fetch("/api/presence", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload)
    })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
      .then(function (res) {
        if (sessionID !== wantSession) return;
        if (!res.ok) { showMiniMsg("prStatus", "err", res.body.error || "Tone presence scan failed."); return; }
        presenceResult = res.body;
        renderPresenceResults();
        var nIv = (presenceResult.intervals && presenceResult.intervals.length) || 0;
        if (nIv === 0) {
          showMiniMsg("prStatus", "warn", "No tone intervals above +" + payload.threshold_db + " dB.");
        } else {
          showMiniMsg("prStatus", "ok", "Found " + nIv + " tone interval" + (nIv === 1 ? "" : "s") + " (highlighted in green on timeline).");
        }
      })
      .catch(function (err) { showMiniMsg("prStatus", "err", "Tone scan failed: " + err.message); })
      .finally(function () { $("prRunBtn").disabled = false; });
  };

  /* ---- R7.6: Clock sync, heading & orientation ---- */
  function updateCompass3D() {
    if (headingDeg === null || !isFinite(headingDeg)) {
      compassGroup.visible = false;
      markDirty();
      return;
    }
    var radius = 1.24;
    compassSprites.forEach(function (cs) {
      var effAzRad = (headingDeg - cs.deg) * Math.PI / 180;
      cs.sprite.position.set(Math.cos(effAzRad) * radius, Math.sin(effAzRad) * radius, 0);
    });
    compassGroup.visible = true;
    markDirty();
  }

  function updateOriNote() {
    var el = $("oriNote");
    if (!el) return;
    var parts = [];
    if (headingDeg !== null) {
      parts.push("Heading: " + headingDeg.toFixed(1) + "° CW from N (" + R7.cardinal16(headingDeg) + ").");
    } else {
      parts.push("Heading: unset (bearings relative to mic front).");
    }
    parts.push(flip < 0 ? "Front/back swapped (180° Z rotation)." : "Normal mic orientation.");
    el.textContent = parts.join(" ");
  }

  function populateSyncSelect(sel, preferredID) {
    sel.innerHTML = "";
    var empty = document.createElement("option");
    empty.value = "";
    empty.textContent = markersList.length === 0 ? "(drop markers first)" : "— choose marker —";
    sel.appendChild(empty);
    markersList.forEach(function (mk) {
      var o = document.createElement("option");
      o.value = mk.id;
      o.textContent = mk.label + " (" + mk.time_s.toFixed(1) + " s)";
      sel.appendChild(o);
    });
    if (preferredID && markersList.some(function (m) { return m.id === preferredID; })) {
      sel.value = preferredID;
    }
  }

  function syncMarkerSelectOptions() {
    var selA = $("syncMkA"), selB = $("syncMkB");
    if (!selA || !selB) return;
    var prevA = selA.value, prevB = selB.value;
    populateSyncSelect(selA, prevA || (markersList[0] ? markersList[0].id : ""));
    populateSyncSelect(selB, prevB || (markersList[1] ? markersList[1].id : ""));
    updateSyncPreview();
  }

  function updateSyncUI() {
    var hint = $("syncHint");
    if (hint) {
      if (recorderClockStr) {
        hint.textContent = "Recorder header time: " + recorderClockStr + " (untrusted — recorder clocks drift; verify against two independent events before trusting).";
      } else {
        hint.textContent = "No recorder clock metadata in WAV header. Use two independent events to verify clock sync.";
      }
    }
    $("clockStartInput").value = clockStartStr || "";
    $("headingInput").value = headingDeg !== null ? String(headingDeg) : "";
    $("swapSyncChk").checked = flip < 0;

    syncMarkerSelectOptions();
  }

  var pendingSyncStart = "";
  function updateSyncPreview() {
    var box = $("syncPreview");
    var applyBtn = $("syncApplyBtn");
    pendingSyncStart = "";
    applyBtn.disabled = true;

    var idA = $("syncMkA").value;
    var idB = $("syncMkB").value;
    var mkA = markersList.find(function (m) { return m.id === idA; });
    var mkB = markersList.find(function (m) { return m.id === idB; });
    var tA = $("syncTimeA").value.trim();
    var tB = $("syncTimeB").value.trim();

    if (!mkA || !tA) {
      box.style.display = "none";
      box.textContent = "";
      return;
    }
    if (!mkB || mkA.id === mkB.id) {
      box.style.display = "block";
      box.textContent = "Select two distinct markers (Marker A and Marker B) so you can cross-check the sync.";
      return;
    }
    var res = R7.computeTwoMarkerSync(mkA.time_s, tA, mkB.time_s, tB);
    box.style.display = "block";
    if (!res.ok) {
      box.textContent = res.error;
      return;
    }
    pendingSyncStart = res.clockStart;
    var msg = "Derived start: " + res.clockStart + "\n" +
      "Marker B (" + mkB.label + " @ " + mkB.time_s.toFixed(1) + " s) predicts: " + res.markerBPredicted;
    if (res.markerBDiffS !== null) {
      var absD = Math.abs(res.markerBDiffS);
      msg += " (Δ " + (res.markerBDiffS >= 0 ? "+" : "") + res.markerBDiffS.toFixed(1) + " s vs " + tB + ")";
      if (absD > 2) msg += " — check mismatch!";
    }
    box.textContent = msg;
    applyBtn.disabled = !$("syncConfirmChk").checked;
  }

  ["syncMkA", "syncMkB", "syncTimeA", "syncTimeB"].forEach(function (id) {
    function onSyncParamChange() {
      $("syncConfirmChk").checked = false;
      updateSyncPreview();
    }
    $(id).addEventListener("input", onSyncParamChange);
    $(id).addEventListener("change", onSyncParamChange);
  });
  $("syncConfirmChk").addEventListener("change", updateSyncPreview);

  function setClockStart(str) {
    var trimmed = (str || "").trim();
    if (!trimmed) {
      clockStartStr = "";
      clockStartS = null;
      markersDoc.settings.clock_start = "";
      $("clockStartInput").value = "";
      updateNoteText();
      renderMarkersUI();
      sync();
      saveMarkers("sync");
      return;
    }
    var parsed = R7.parseHMS(trimmed);
    if (parsed === null) {
      showMiniMsg("syncStatus", "err", "Clock start must be HH:MM:SS (24-hour, e.g. 06:24:34).");
      return;
    }
    var norm = R7.formatHMS(parsed, false);
    clockStartStr = norm;
    clockStartS = R7.parseHMS(norm);
    markersDoc.settings.clock_start = norm;
    $("clockStartInput").value = norm;
    updateNoteText();
    renderMarkersUI();
    sync();
    saveMarkers("sync");
  }

  $("clockSaveBtn").onclick = function () { setClockStart($("clockStartInput").value); };
  $("clockClearBtn").onclick = function () { setClockStart(""); };
  $("syncApplyBtn").onclick = function () {
    if (!pendingSyncStart || !$("syncConfirmChk").checked) return;
    var toApply = pendingSyncStart;
    $("syncConfirmChk").checked = false;
    updateSyncPreview();
    setClockStart(toApply);
  };

  $("headingSaveBtn").onclick = function () {
    var raw = $("headingInput").value.trim();
    if (!raw) {
      headingDeg = null;
      markersDoc.settings.heading_deg = null;
    } else {
      var v = parseFloat(raw);
      if (!isFinite(v) || v < -360 || v > 360) {
        showMiniMsg("syncStatus", "err", "Heading must be between -360 and 360 degrees.");
        return;
      }
      var norm = ((v % 360) + 360) % 360;
      headingDeg = Math.round(norm * 10) / 10;
      markersDoc.settings.heading_deg = headingDeg;
      $("headingInput").value = String(headingDeg);
    }
    updateCompass3D();
    updateOriNote();
    updateListenUI();
    renderMarkersUI();
    drawTrackPlots();
    sync();
    saveMarkers("sync");
  };
  $("headingClearBtn").onclick = function () {
    headingDeg = null;
    markersDoc.settings.heading_deg = null;
    $("headingInput").value = "";
    updateCompass3D();
    updateOriNote();
    updateListenUI();
    renderMarkersUI();
    drawTrackPlots();
    sync();
    saveMarkers("sync");
  };
  $("swapSyncChk").addEventListener("change", function () {
    setSwapFrontBack(this.checked, true);
  });

  /* ---- R7.7: Safe export ---- */
  var lastAutoExpPath = "";
  function suggestExportPath(kind) {
    if (!filePath) return "";
    if (R7 && typeof R7.suggestExportPath === "function") {
      return R7.suggestExportPath(filePath, kind);
    }
    return "";
  }

  function updateDefaultExportPath(forceReplace) {
    var kind = $("expKind").value;
    $("expBeamOpts").style.display = kind === "beam_wav" ? "grid" : "none";
    var cur = $("expPath").value.trim();
    if (forceReplace || !cur || cur === lastAutoExpPath) {
      var next = suggestExportPath(kind);
      lastAutoExpPath = next;
      $("expPath").value = next;
    }
  }
  $("expKind").addEventListener("change", function () { updateDefaultExportPath(false); });

  $("expRunBtn").onclick = function () {
    var kind = $("expKind").value;
    var outPath = R7.cleanPastedPath($("expPath").value);
    $("expPath").value = outPath;
    var force = Boolean($("expForce").checked);
    if (!outPath) {
      showMiniMsg("expStatus", "err", "Enter an output file path.");
      return;
    }
    var payload = {
      session_id: sessionID,
      kind: kind,
      path: outPath,
      force: force
    };
    if (kind === "track_csv") {
      if (trackRows && trackRows.length > 0) {
        payload.track_rows = trackRows.slice();
      } else {
        var built = buildTrackPayload();
        if (!built.ok) { showMiniMsg("expStatus", "err", built.error); return; }
        payload.track = built.payload;
      }
    } else if (kind === "beam_wav") {
      var t0 = parseFloat($("expBeamT0").value);
      var t1 = parseFloat($("expBeamT1").value);
      if (!isFinite(t0) || !isFinite(t1) || t1 <= t0) {
        showMiniMsg("expStatus", "err", "Beam WAV range must have From < To.");
        return;
      }
      var filt = effectiveAudioFilters();
      var beamReq = {
        t0: t0,
        t1: t1,
        mode: audioMode,
        az: beamAz,
        el: beamEl,
        pattern: beamPattern,
        hp: filt.hp
      };
      if (filt.bpLo > 0 && filt.bpHi > 0) {
        beamReq.bp_lo = filt.bpLo;
        beamReq.bp_hi = filt.bpHi;
      }
      if (!audioAutoGain) {
        beamReq.gain_db = audioManualGainDB;
      }
      payload.beam = beamReq;
    }

    var wantSession = sessionID;
    $("expRunBtn").disabled = true;
    showMiniMsg("expStatus", "info", "Exporting " + kind + "…");
    fetch("/api/export", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload)
    })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
      .then(function (res) {
        if (sessionID !== wantSession) return;
        if (!res.ok) {
          showMiniMsg("expStatus", "err", res.body.error || "Export failed.");
          return;
        }
        $("expForce").checked = false;
        var b = res.body;
        var extra = b.frames ? (" (" + b.frames.toLocaleString() + " frames)") : (b.rows != null ? (" (" + b.rows + " rows)") : "");
        showMiniMsg("expStatus", "ok", "Wrote " + b.path + " · " + b.bytes.toLocaleString() + " bytes" + extra);
      })
      .catch(function (err) { showMiniMsg("expStatus", "err", "Export failed: " + err.message); })
      .finally(function () { $("expRunBtn").disabled = false; });
  };

  /* ---- render loop ---- */
  function syncDockReserve() {
    var dock = $("dock");
    if (!dock) return;
    // 10px top margin on #side/#tools + 10px gap above #dock + 10px bottom margin on #dock = 30px
    var reserve = Math.max(96, Math.round(dock.offsetHeight + 30));
    document.documentElement.style.setProperty("--dock-reserve", reserve + "px");
  }
  if (typeof ResizeObserver !== "undefined" && $("dock")) {
    new ResizeObserver(syncDockReserve).observe($("dock"));
  }

  function size() {
    var w = host.clientWidth, h = host.clientHeight;
    renderer.setSize(w, h, false);
    renderer.domElement.style.width = w + "px";
    renderer.domElement.style.height = h + "px";
    cam.aspect = w / h;
    cam.updateProjectionMatrix();
    U.uPix.value = renderer.getPixelRatio() * Math.max(0.7, h / 800);
    markDirty();
    syncDockReserve();
    drawStrip();
    drawSpecStrip();
    drawTrackPlots();
    drawPresencePlot();
  }
  window.addEventListener("resize", size);

  var last = performance.now();
  function frame(ts) {
    var dt = Math.min(0.1, (ts - last) / 1000);
    last = ts;
    if (playing && !sliderDragging && !drag) {
      if (isSoundSpeed(audioSpeed)) {
        if (player.state === "playing" || player.state === "stalled") {
          var audioT = player.currentTimeS();
          if (player.state === "playing" && loopEnabled && selectedSpan && audioT >= selectedSpan.t1 - 0.02) {
            seekTo(selectedSpan.t0);
          } else {
            if (player.state === "playing" || Math.abs(audioT - now) > 1e-6) {
              now = audioT;
              syncPlayhead(ts, false);
            }
            if (player.state === "playing") {
              // Measure visual uniform against live AudioContext time right after sync.
              var afterAudioT = player.currentTimeS();
              lastSyncDiffMs = Math.abs(U.uNow.value - afterAudioT) * 1000;
              if (lastSyncDiffMs > maxSyncDiffMs) maxSyncDiffMs = lastSyncDiffMs;
            }
          }
        }
      } else {
        now += dt * audioSpeed;
        if (loopEnabled) {
          var l0 = selectedSpan ? selectedSpan.t0 : 0;
          var l1 = selectedSpan ? selectedSpan.t1 : DUR;
          if (now >= l1) {
            now = l0 + ((now - l0) % Math.max(0.1, l1 - l0));
          }
        } else if (now >= DUR) {
          now = DUR;
          setPlay(false);
        }
        syncPlayhead(ts, false);
      }
    }
    ctl.update();
    if (needsRender || playing || ctl.autoRotate) {
      needsRender = false;
      renderer.render(scene, cam);
    }
    requestAnimationFrame(frame);
  }

  window.__AMBIX_AIM = aimBeamMic;
  window.__AMBIX_STATE = function () {
    var audioT = (player.state === "playing" || player.state === "stalled") ? player.currentTimeS() : null;
    return {
      sessionID: sessionID,
      state: analysisState,
      points: N,
      drawRange: { start: geo.drawRange.start, count: geo.drawRange.count },
      chunksSeen: chunksSeen,
      now: now,
      uNow: U.uNow.value,
      dur: DUR,
      playing: playing,
      speed: audioSpeed,
      loopEnabled: loopEnabled,
      selectedSpan: selectedSpan ? { t0: selectedSpan.t0, t1: selectedSpan.t1 } : null,
      undoDepth: specHistory.size(),
      prefs: Object.assign({}, prefs),
      webgl: !!renderer,
      playerState: player.state,
      activeSources: player.activeSourceCount(),
      sampleRate: fileSampleRate,
      ctxSampleRate: player.ctx ? player.ctx.sampleRate : null,
      audioTimeS: audioT,
      lastSyncDiffMs: lastSyncDiffMs,
      maxSyncDiffMs: maxSyncDiffMs,
      mode: audioMode,
      beamAz: beamAz,
      beamEl: beamEl,
      beamVisible: beamGroup.visible,
      appliedGainDB: audioAppliedGainDB,
      markersCount: markersList.length,
      clockStart: clockStartStr,
      headingDeg: headingDeg,
      swapFrontBack: flip < 0,
      compassVisible: compassGroup.visible,
      specMode: specMode,
      specTilesReady: Array.from(specTileCache.values()).filter(function (t) { return t.status === "ready"; }).length,
      trackCount: trackRows.length,
      trackVisible: trackGroup.visible,
      presenceIntervals: (presenceResult && presenceResult.intervals) ? presenceResult.intervals.length : 0,
      activeToolTab: activeToolTab,
      live: liveCtl ? liveCtl.state() : { active: false },
      stats: {
        chunksScheduled: player.stats.chunksScheduled,
        lateChunks: player.stats.lateChunks,
        droppedLateChunks: player.stats.droppedLateChunks,
        lengthMismatches: player.stats.lengthMismatches,
        underruns: player.stats.underruns,
        steersCompleted: player.stats.steersCompleted,
        lastSteerReadyMs: player.stats.lastSteerReadyMs,
        steerReadyMs: player.stats.steerReadyMs.slice()
      }
    };
  };

  applyPrefsUI();
  updateSpanUI();
  size();
  bootstrap();
  requestAnimationFrame(frame);
})();
