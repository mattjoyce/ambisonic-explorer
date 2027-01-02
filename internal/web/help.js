// Hover help for the panel: every entry gives a control a one-line
// description and a short explanation. Entries marked q also get a small "?"
// beside their label, for the ideas a newcomer has to learn (directness, SNR,
// beam pattern). The text lives here, in one table, so it can be read and
// corrected in one place.
(function (root) {
  "use strict";

  // id -> { d: what the control does, x: why and how to use it, q: show a "?" }.
  // The id is the control's; for a slider or field the help attaches to its label.
  var HELP = {
    // Live input
    liveLatency: { q: true, d: "Delay between a sound reaching the mic and its dot appearing.",
      x: "An estimate: the analysis window and smoothing, the capture pipe, and the server-to-browser hop, plus 20–50 ms of USB and system buffering that cannot be measured from here. The headphone monitor adds its own buffer, shown as “mon +”." },
    liveClock: { d: "Time since this live session started." },
    liveDom: { d: "Bearing of the strongest direct sound right now.",
      x: "Held for about 0.7 s so a clap stays readable. Left and right are from the mic's front; “el” is elevation above (+) or below (−) the horizon." },
    liveLayout: { q: true, d: "How the four input channels are arranged.",
      x: "A-format is the four raw capsules of a Zoom H3-VR standing upright (front-left-up, front-right-down, back-left-down, back-right-up). B-format is already converted to W, X, Y, Z: AmbiX orders them W Y Z X, FuMa orders them W X Y Z. The wrong choice gives wrong bearings, not an error. Only the A-format setting has been checked against a real recording." },
    liveMonBtn: { d: "Listen to the mic live through the Listen box's settings.",
      x: "Use headphones: speakers feed back into the mic. The monitor always plays NOW, even when the playhead is dragged back." },
    liveFreezeBtn: { d: "Hold the picture still so you can study it.",
      x: "New sound is not drawn while frozen, and is not kept: on Resume the view picks up from the present. Recording to WAV carries on regardless." },
    liveClearBtn: { d: "Wipe the dots and the waterfall and start the picture again." },
    liveRecBtn: { d: "Record the raw four channels to a 24-bit WAV file.",
      x: "It never overwrites an existing file, and stops at 4 GB (about two hours at 48 kHz). The file does not record which mic format was selected, so to open it later run ambix with --layout (for the H3-VR: --layout h3vr-a-upright)." },
    liveChLbl0: { d: "Input level of each of the four channels, before any conversion.",
      x: "With the H3-VR's raw capsules, all four should move together for a sound in the room; one bar stuck low points to a cable or capsule problem. A bar turns red when that channel is within 1 dB of clipping." },

    // Listen
    audOmni: { d: "Hear everything equally, from all directions (the W channel)." },
    audStereoW: { d: "Stereo from two virtual mics pointing 90° left and right.",
      x: "The widest image; sounds ahead and behind land in the middle." },
    audStereoN: { d: "Stereo from two virtual mics pointing 45° left and right.",
      x: "A narrower image that favours what is in front." },
    audBeam: { q: true, d: "Listen toward one direction with a virtual microphone.",
      x: "Click the sphere to aim it. A first-order beam leans toward a direction: at best about 6 dB more of what is there than of everything else. It does not isolate a source." },
    audPattern: { q: true, d: "Shape of the virtual microphone.",
      x: "0.25 is hypercardioid: the tightest front, but with a lobe behind (measured 5 dB front-to-back here). 0.5 is cardioid: heart-shaped, quietest directly behind (13 dB). 1 is omni: no direction at all. Only used in Beam mode." },
    audHp: { q: true, d: "Cut the sound below this frequency when listening.",
      x: "Wind and handling noise are huge below about 150 Hz and hide everything else. This changes what you hear, not the dots." },
    audMatchPitch: { d: "Listen only to the pitch range the dots are filtered to.",
      x: "Band-passes the audio between Lowest and Highest pitch shown, so you hear what you are looking at. Recordings only; not available live." },
    audGain: { q: true, d: "Playback volume.",
      x: "Field recordings are quiet, so Auto raises the level: by one amount for a whole recording, or continuously when live, where loudness from moment to moment is then not comparable. Switch to manual when you need to compare." },

    // Filters on what is drawn
    win: { q: true, d: "How many seconds of dots stay on the sphere.",
      x: "Each dot fades as it ages and vanishes at this age. Short shows where a sound is now; long shows the path it took. In live mode you can also drag the dashed tail of the trail on the spectrogram." },
    flo: { q: true, d: "Hide dots below this pitch.",
      x: "The same filter as the lower cyan line on the spectrogram. Drag that line, or drag a box there, to set it by eye." },
    fhi: { q: true, d: "Hide dots above this pitch.",
      x: "The same filter as the upper cyan line on the spectrogram. Above about 6 kHz the mic's capsules are too far apart for the wavelength, so bearings are less trustworthy and those dots are dimmed." },
    minLvl: { q: true, d: "Hide dots quieter than this level.",
      x: "Level is in dB on the recording's own scale; it is not calibrated to real sound pressure. Use it to drop faint clutter." },
    minSnr: { q: true, d: "Hide dots that do not stand out from the background.",
      x: "SNR is how many dB a frequency is above its usual (median) level: over the whole recording, or over the last 6 seconds when live. A steady hum has a high level but a low SNR; a bird call over it has a high SNR. Live, a sound that holds steady for several seconds becomes the background and loses its dots; the slider also cannot go below what the live analysis keeps." },
    minDir: { q: true, d: "Hide dots whose sound did not come from one clear direction.",
      x: "Directness runs from 0 (diffuse: arriving from everywhere, like reverberation or wind) to 1 (a single clean wavefront). In the reference recording about a tenth of the sound was above 0.7." },
    mSphere: { d: "Draw every dot at the same distance: direction only.",
      x: "This is the honest view. One ambisonic mic measures direction, not distance." },
    mRange: { q: true, d: "Draw louder dots nearer the centre.",
      x: "A guess, not a measurement: it assumes the source is always equally loud. A quiet source nearby and a loud one far away look the same." },
    flip: { q: true, d: "Turn the picture 180° so front and back change places.",
      x: "For when the mic was pointing the other way from what the file says. Left and right stay correct relative to the new front." },
    spin: { d: "Rotate the view slowly so depth is easier to see." },

    // Re-analysis settings
    cfgFlo: { d: "Lowest frequency the analysis looks at. Takes effect when you press Re-analyse." },
    cfgFhi: { d: "Highest frequency the analysis looks at. Takes effect when you press Re-analyse." },
    cfgSnr: { d: "How far above its usual level a frequency must be to become a dot.",
      x: "10 dB worked on the reference recording. Lower gives more dots and more clutter." },
    cfgDir: { d: "Minimum directness for a sound to become a dot.",
      x: "0.7 keeps roughly the clearest tenth of the reference recording." },
    cfgMed: { d: "What “usual level” means for the SNR test.",
      x: "Whole file compares each moment with the entire recording. Sliding window compares it with the seconds around it, which suits a recording whose background changes." },
    cfgWinS: { d: "Length of the sliding window, in seconds." },

    // Tone tracker
    trFlo: { d: "Lowest fundamental pitch the tracker will consider." },
    trFhi: { d: "Highest fundamental pitch the tracker will consider." },
    trThresh: { d: "How strongly a tone must stand out to be tracked.",
      x: "The score adds up how far the fundamental and its 2nd and 3rd harmonics rise above nearby frequencies. 3.4 worked across the reference recording; a quadcopter close by scored 5 to 6." },
    trMinDir: { d: "Minimum directness for a tracked tone's bearing to count." },
    trExclude: { d: "Frequency ranges the tracker should ignore.",
      x: "Use it for a steady tone that is not your source, such as a mains hum or another machine." },
    prCenter: { d: "The frequency to look for." },
    prHalf: { d: "How far either side of the centre still counts as the tone." },
    prThresh: { d: "How many dB the tone must rise above the frequencies beside it." },
    prGap: { d: "Detections closer together than this are joined into one interval." },

    // Sync and heading
    clockStartInput: { d: "The real time of day at the start of the recording.",
      x: "Recorder clocks drift and are often wrong, so a time is only shown once you set one." },
    headingInput: { d: "Compass direction the mic's front was facing.",
      x: "Degrees clockwise from north. Until it is set, bearings are relative to the mic's front, not the compass." }
  };

  var SHOW_DELAY_MS = 350;

  function buildTip() {
    var tip = document.createElement("div");
    tip.id = "tip";
    tip.setAttribute("role", "tooltip");
    tip.hidden = true;
    document.body.appendChild(tip);
    return tip;
  }

  // anchorFor picks the element the help belongs to: the label of a field or
  // slider, otherwise the control itself.
  function anchorFor(el) {
    var tag = el.tagName;
    if (tag === "INPUT" || tag === "SELECT") {
      var lbl = el.id ? document.querySelector('label[for="' + el.id + '"]') : null;
      return lbl || el.closest("label") || el;
    }
    return el;
  }

  // addQuestionMark puts a small "?" after a row label's text, before its value.
  function addQuestionMark(label) {
    var q = document.createElement("button");
    q.type = "button";
    q.className = "qMark";
    q.textContent = "?";
    q.setAttribute("aria-label", "Explain");
    var first = label.firstChild;
    if (first && first.nodeType === 3 && label.matches(".row label")) {
      var wrap = document.createElement("span");
      wrap.className = "lblTxt";
      label.insertBefore(wrap, first);
      wrap.appendChild(first);
      wrap.appendChild(q);
    } else if (label.tagName === "BUTTON" || label.tagName === "SPAN") {
      label.parentNode.insertBefore(q, label.nextSibling);
    } else {
      label.appendChild(q);
    }
    return q;
  }

  function install() {
    var tip = buildTip();
    var timer = 0;
    var pinnedBy = null;

    function place(anchor) {
      var r = anchor.getBoundingClientRect();
      var side = anchor.closest("#side, #tools");
      var tw = tip.offsetWidth, th = tip.offsetHeight;
      var x, y;
      if (side) {
        // Beside the panel, so the tip never covers the control it explains.
        var pr = side.getBoundingClientRect();
        x = pr.right + 8;
        if (x + tw > window.innerWidth - 8) x = pr.left - tw - 8;
        y = r.top - 4;
      } else {
        x = r.left;
        y = r.top - th - 8;
      }
      tip.style.left = Math.max(8, Math.min(window.innerWidth - tw - 8, x)) + "px";
      tip.style.top = Math.max(8, Math.min(window.innerHeight - th - 8, y)) + "px";
    }

    function show(anchor, entry) {
      tip.textContent = "";
      var d = document.createElement("strong");
      d.textContent = entry.d;
      tip.appendChild(d);
      if (entry.x) {
        var x = document.createElement("span");
        x.textContent = entry.x;
        tip.appendChild(x);
      }
      tip.hidden = false;
      place(anchor);
    }

    function hide() {
      clearTimeout(timer);
      if (pinnedBy) return;
      tip.hidden = true;
    }

    function unpin() {
      pinnedBy = null;
      tip.classList.remove("pinned");
      tip.hidden = true;
    }

    function hover(el, anchor, entry) {
      el.addEventListener("pointerenter", function () {
        if (pinnedBy) return;
        clearTimeout(timer);
        timer = setTimeout(function () { show(anchor, entry); }, SHOW_DELAY_MS);
      });
      el.addEventListener("pointerleave", hide);
      el.addEventListener("pointerdown", hide);
    }

    Object.keys(HELP).forEach(function (id) {
      var el = document.getElementById(id);
      if (!el) return;
      var entry = HELP[id];
      var anchor = anchorFor(el);
      // The styled tip replaces the browser's own, so the two never overlap.
      // The latency badge keeps its title: live.js fills it with the breakdown.
      if (id !== "liveLatency") anchor.removeAttribute("title");
      hover(anchor, anchor, entry);
      if (!entry.q) return;
      var q = addQuestionMark(anchor);
      hover(q, anchor, entry);
      q.addEventListener("focus", function () { if (!pinnedBy) show(anchor, entry); });
      q.addEventListener("blur", hide);
      q.addEventListener("click", function (e) {
        // A click pins the tip open, for touch screens and for reading slowly.
        e.preventDefault();
        e.stopPropagation();
        if (pinnedBy === q) { unpin(); return; }
        pinnedBy = q;
        tip.classList.add("pinned");
        show(anchor, entry);
      });
    });

    document.addEventListener("pointerdown", function (e) {
      if (pinnedBy && e.target !== pinnedBy && !tip.contains(e.target)) unpin();
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && pinnedBy) {
        unpin();
        e.stopPropagation(); // or the same key would also clear the time span
      }
    });
  }

  root.AmbixHelp = { HELP: HELP, install: install };
  if (root.document) {
    if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", install);
    else install();
  }
})(typeof window !== "undefined" ? window : globalThis);
