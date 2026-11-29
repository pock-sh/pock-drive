// Pock Drive Live Performance HUD — Floating Widget & Dock
// Lazy-loaded ONLY when ?perf=1|float|dock|bottom|right|mini is present or Alt+Shift+P is pressed.
// Runs outside GPUI's scene graph (zero observer effect on GPUI layout/paint/idle).

const MAX_SAMPLES = 180;

function createRing(size) {
  return { buf: new Float32Array(size), idx: 0, count: 0, size };
}
function pushRing(r, val) {
  r.buf[r.idx] = val;
  r.idx = (r.idx + 1) % r.size;
  if (r.count < r.size) r.count++;
}
function orderedRing(r) {
  const out = new Float32Array(r.count);
  const start = r.count < r.size ? 0 : r.idx;
  for (let i = 0; i < r.count; i++) out[i] = r.buf[(start + i) % r.size];
  return out;
}
function pct(sorted, p) {
  if (!sorted.length) return 0;
  return sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * p))];
}

function fmtNum(n) {
  return Number(n || 0).toLocaleString();
}

export function mountPerfHud(opts = {}) {
  if (window.__pockPerfInstance) {
    window.__pockPerfInstance.show(opts.mode);
    return window.__pockPerfInstance;
  }

  const normalizeMode = (m) => {
    const v = String(m || 'float').toLowerCase();
    if (v === 'dock' || v === 'bottom') return 'bottom';
    if (v === 'right') return 'right';
    if (v === 'mini' || v === 'pill') return 'mini';
    return 'float';
  };

  let mode = normalizeMode(opts.mode);
  let paused = false;
  let visible = true;
  let rafId = 0;
  let lastRaf = performance.now();
  let lastUiUpdate = 0;
  let lastMemSample = 0;

  // Rolling ring buffers
  const frameRing = createRing(MAX_SAMPLES);    // rAF frame deltas (ms)
  const renderRing = createRing(MAX_SAMPLES);   // GPUI PockApp::render() duration (ms)
  const velRing = createRing(MAX_SAMPLES);      // scroll velocity (px/s)
  const wasmMemRing = createRing(MAX_SAMPLES);  // WASM linear memory (MB)
  const jsHeapRing = createRing(MAX_SAMPLES);   // JS used heap (MB)
  const decodeRing = createRing(MAX_SAMPLES);   // Native createImageBitmap decode (ms)

  // Counters
  let jankCount = 0;         // frames > 20ms
  let dropCount = 0;         // frames > 34ms
  let longTaskCount = 0;     // PerformanceObserver longtask (>50ms)
  let longTaskMaxMs = 0;
  let rendersInSec = 0;
  let rendersPerSec = 0;
  let renderSecAnchor = performance.now();
  let renderPendingMaxMs = 0;
  let renderTotalCount = 0;

  // Decode & thumbnail network stats
  let decodeCount = 0;
  let decodeSumMs = 0;
  let decodePendingMs = 0;
  let thumbHttp200 = 0;
  let thumbHttp202 = 0;
  let thumbHttpErr = 0;

  // Latest GPUI snapshot pushed from Rust WASM
  const gpui = {
    renderMs: 0,
    mounted: 0,
    total: 0,
    cols: 0,
    firstRow: 0,
    lastRow: 0,
    totalRows: 0,
    scrollY: 0,
    lastScrollY: 0,
    lastScrollTs: performance.now(),
    scrollVel: 0,
    scrolling: false,
    thumbCached: 0,
    thumbMax: 320,
    thumbInflight: 0,
    thumbQueued: 0,
    viewKind: 0, // 0=other, 1=grid, 2=list
    viewportW: window.innerWidth,
    viewportH: window.innerHeight,
  };

  const bootMeta = window.__pockPerfBoot || {};

  // Hook into Rust WASM push bridge (16 flat primitive numbers, zero alloc)
  window.__pockPerfActive = true;
  window.__pockPerfPush = (
    renderMs, mounted, total, cols, firstRow, lastRow, totalRows,
    scrollY, scrolling, thumbCached, thumbMax, thumbInflight, thumbQueued,
    viewKind, vpW, vpH
  ) => {
    const now = performance.now();
    const dt = Math.max(1, now - gpui.lastScrollTs);
    const dy = Math.abs(scrollY - gpui.lastScrollY);
    if (dy > 0.5) {
      gpui.scrollVel = (dy / dt) * 1000;
      gpui.lastScrollY = scrollY;
      gpui.lastScrollTs = now;
    } else if (now - gpui.lastScrollTs > 120) {
      gpui.scrollVel = 0;
    }
    gpui.renderMs = renderMs;
    gpui.mounted = mounted;
    gpui.total = total;
    gpui.cols = cols;
    gpui.firstRow = firstRow;
    gpui.lastRow = lastRow;
    gpui.totalRows = totalRows;
    gpui.scrollY = scrollY;
    gpui.scrolling = Boolean(scrolling);
    gpui.thumbCached = thumbCached;
    gpui.thumbMax = thumbMax || 320;
    gpui.thumbInflight = thumbInflight;
    gpui.thumbQueued = thumbQueued;
    gpui.viewKind = viewKind;
    if (vpW > 0) gpui.viewportW = Math.round(vpW);
    if (vpH > 0) gpui.viewportH = Math.round(vpH);

    renderTotalCount++;
    rendersInSec++;
    if (renderMs > renderPendingMaxMs) renderPendingMaxMs = renderMs;
    if (now - renderSecAnchor >= 1000) {
      rendersPerSec = Math.round((rendersInSec * 1000) / (now - renderSecAnchor));
      rendersInSec = 0;
      renderSecAnchor = now;
    }
  };

  window.__pockPerfDecode = (ms) => {
    decodeCount++;
    decodeSumMs += ms;
    if (ms > decodePendingMs) decodePendingMs = ms;
  };

  // Patch window.fetch once (ONLY when perf HUD is enabled) to track thumbnail 200 vs 202 hits
  if (!window.__pockPerfFetchPatched && typeof window.fetch === 'function') {
    window.__pockPerfFetchPatched = true;
    const origFetch = window.fetch.bind(window);
    window.fetch = async (...args) => {
      const url = typeof args[0] === 'string' ? args[0] : (args[0]?.url || '');
      const isThumb = url.includes('/thumbnail');
      try {
        const res = await origFetch(...args);
        if (isThumb && window.__pockPerfActive) {
          if (res.status === 200) thumbHttp200++;
          else if (res.status === 202) thumbHttp202++;
          else thumbHttpErr++;
        }
        return res;
      } catch (e) {
        if (isThumb && window.__pockPerfActive) thumbHttpErr++;
        throw e;
      }
    };
  }

  // Long Tasks PerformanceObserver
  let longTaskObs = null;
  try {
    if (typeof PerformanceObserver !== 'undefined') {
      longTaskObs = new PerformanceObserver((list) => {
        if (paused || !visible) return;
        for (const entry of list.getEntries()) {
          longTaskCount++;
          if (entry.duration > longTaskMaxMs) longTaskMaxMs = entry.duration;
        }
      });
      longTaskObs.observe({ entryTypes: ['longtask'] });
    }
  } catch {}

  // Inject scoped stylesheet
  const styleId = 'pock-perf-hud-style';
  if (!document.getElementById(styleId)) {
    const st = document.createElement('style');
    st.id = styleId;
    st.textContent = `
      #pock-perf-hud {
        position: fixed;
        z-index: 10050;
        font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
        font-size: 11px;
        line-height: 1.35;
        color: #E7E5E4;
        background: rgba(18, 17, 16, 0.90);
        backdrop-filter: blur(14px);
        -webkit-backdrop-filter: blur(14px);
        border: 1px solid rgba(255, 255, 255, 0.11);
        box-shadow: 0 14px 40px rgba(0, 0, 0, 0.55);
        user-select: none;
        box-sizing: border-box;
        font-variant-numeric: tabular-nums;
      }
      #pock-perf-hud * { box-sizing: border-box; }
      #pock-perf-hud.mode-float {
        width: min(444px, calc(100vw - 20px));
        max-height: calc(100vh - 24px);
        border-radius: 12px;
        overflow: hidden;
        display: flex;
        flex-direction: column;
      }
      #pock-perf-hud.mode-bottom {
        left: 0 !important;
        right: 0 !important;
        bottom: 0 !important;
        top: auto !important;
        width: 100vw;
        max-height: 48vh;
        border-radius: 12px 12px 0 0;
        border-left: none;
        border-right: none;
        border-bottom: none;
        display: flex;
        flex-direction: column;
      }
      #pock-perf-hud.mode-right {
        top: 0 !important;
        right: 0 !important;
        bottom: 0 !important;
        left: auto !important;
        width: min(370px, 92vw);
        height: 100vh;
        border-radius: 12px 0 0 12px;
        border-top: none;
        border-right: none;
        border-bottom: none;
        display: flex;
        flex-direction: column;
      }
      #pock-perf-hud.mode-mini {
        width: auto;
        border-radius: 999px;
        padding: 5px 10px;
        display: inline-flex;
        align-items: center;
        gap: 8px;
        cursor: pointer;
      }
      .pph-hdr {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: 6px;
        padding: 7px 10px;
        border-bottom: 1px solid rgba(255,255,255,0.08);
        background: rgba(255,255,255,0.025);
        flex-shrink: 0;
      }
      #pock-perf-hud.mode-float .pph-hdr { cursor: grab; }
      #pock-perf-hud.mode-float .pph-hdr:active { cursor: grabbing; }
      .pph-title {
        display: flex;
        align-items: center;
        gap: 6px;
        font-weight: 700;
        font-size: 11px;
        letter-spacing: 0.02em;
        color: #F5F5F4;
        white-space: nowrap;
      }
      .pph-dot {
        width: 7px;
        height: 7px;
        border-radius: 50%;
        background: #22C55E;
        box-shadow: 0 0 8px rgba(34, 197, 94, 0.7);
      }
      .pph-dot.paused { background: #F59E0B; box-shadow: none; }
      .pph-controls {
        display: flex;
        align-items: center;
        gap: 3px;
        flex-wrap: wrap;
      }
      .pph-btn {
        background: rgba(255,255,255,0.05);
        color: #A8A29E;
        border: 1px solid rgba(255,255,255,0.08);
        border-radius: 5px;
        padding: 2px 6px;
        font-family: inherit;
        font-size: 10px;
        cursor: pointer;
        line-height: 1.4;
      }
      .pph-btn:hover { background: rgba(255,255,255,0.12); color: #FAFAF9; }
      .pph-btn.active {
        background: rgba(34, 197, 94, 0.18);
        border-color: rgba(34, 197, 94, 0.45);
        color: #4ADE80;
      }
      .pph-body {
        padding: 9px 10px;
        overflow-y: auto;
        display: flex;
        flex-direction: column;
        gap: 8px;
      }
      #pock-perf-hud.mode-bottom .pph-graphs {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 8px;
      }
      @media (max-width: 900px) {
        #pock-perf-hud.mode-bottom .pph-graphs {
          grid-template-columns: 1fr;
        }
      }
      .pph-graphs {
        display: flex;
        flex-direction: column;
        gap: 7px;
      }
      .pph-card {
        background: rgba(255,255,255,0.03);
        border: 1px solid rgba(255,255,255,0.07);
        border-radius: 8px;
        padding: 7px 8px;
        display: flex;
        flex-direction: column;
        gap: 5px;
      }
      .pph-card-top {
        display: flex;
        align-items: baseline;
        justify-content: space-between;
        gap: 6px;
      }
      .pph-lbl {
        font-size: 10px;
        text-transform: uppercase;
        letter-spacing: 0.05em;
        color: #A8A29E;
      }
      .pph-val {
        font-size: 12px;
        font-weight: 700;
        color: #FAFAF9;
        white-space: nowrap;
      }
      .pph-sub {
        display: flex;
        flex-wrap: wrap;
        gap: 8px;
        font-size: 10px;
        color: #A8A29E;
      }
      .pph-sub b { color: #E7E5E4; font-weight: 600; }
      .pph-canvas {
        display: block;
        width: 100%;
        height: 54px;
        border-radius: 5px;
        background: rgba(0, 0, 0, 0.32);
      }
      .pph-grid-2 {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 7px;
      }
      #pock-perf-hud.mode-bottom .pph-grid-2 {
        grid-template-columns: repeat(2, minmax(0, 1fr));
      }
      @media (max-width: 900px) {
        #pock-perf-hud.mode-bottom .pph-grid-2 {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
      }
      .pph-bar-bg {
        height: 5px;
        width: 100%;
        background: rgba(255,255,255,0.08);
        border-radius: 99px;
        overflow: hidden;
      }
      .pph-bar-fill {
        height: 100%;
        background: linear-gradient(90deg, #22C55E, #38BDF8);
        border-radius: 99px;
        transition: width 120ms linear;
      }
      .pph-badge {
        display: inline-block;
        padding: 1px 5px;
        border-radius: 4px;
        font-size: 9.5px;
        font-weight: 700;
        letter-spacing: 0.04em;
      }
      .pph-badge.ok { background: rgba(34,197,94,0.16); color: #4ADE80; }
      .pph-badge.warn { background: rgba(245,158,11,0.18); color: #FBBF24; }
      .pph-badge.bad { background: rgba(239,68,68,0.18); color: #F87171; }
      .pph-footer {
        display: flex;
        flex-wrap: wrap;
        justify-content: space-between;
        gap: 6px;
        padding: 5px 10px;
        border-top: 1px solid rgba(255,255,255,0.07);
        font-size: 10px;
        color: #78716C;
        flex-shrink: 0;
      }
      .pph-ok { color: #4ADE80; }
      .pph-warn { color: #FBBF24; }
      .pph-bad { color: #F87171; }
    `;
    document.head.appendChild(st);
  }

  // Build root container
  const root = document.createElement('div');
  root.id = 'pock-perf-hud';
  // Prevent HUD clicks/wheels from bubbling to GPUI canvas
  for (const ev of ['wheel', 'mousedown', 'pointerdown', 'click', 'contextmenu']) {
    root.addEventListener(ev, (e) => e.stopPropagation());
  }

  // Float position state
  let floatX = Math.max(12, window.innerWidth - 462);
  let floatY = 14;
  let dragging = false;
  let dragOx = 0;
  let dragOy = 0;

  const clampFloat = () => {
    const w = root.offsetWidth || 392;
    const h = root.offsetHeight || 120;
    floatX = Math.max(8, Math.min(window.innerWidth - w - 8, floatX));
    floatY = Math.max(8, Math.min(window.innerHeight - Math.min(h, 80) - 8, floatY));
    if (mode === 'float' || mode === 'mini') {
      root.style.left = `${floatX}px`;
      root.style.top = `${floatY}px`;
      root.style.right = 'auto';
      root.style.bottom = 'auto';
    }
  };

  root.innerHTML = `
    <div class="pph-mini-view" style="display:none;align-items:center;gap:8px;">
      <span class="pph-dot" id="pph-mini-dot"></span>
      <span id="pph-mini-text">-- FPS · --ms</span>
      <button class="pph-btn" data-act="mode-float" title="Expand">Expand</button>
      <button class="pph-btn" data-act="close" title="Close (Alt+Shift+P)">×</button>
    </div>
    <div class="pph-full-view" style="display:flex;flex-direction:column;min-height:0;flex:1;">
      <div class="pph-hdr" id="pph-drag-handle">
        <div class="pph-title">
          <span class="pph-dot" id="pph-dot"></span>
          <span>POCK PERF</span>
          <span class="pph-badge ok" id="pph-scroll-badge">IDLE</span>
        </div>
        <div class="pph-controls">
          <button class="pph-btn" data-act="mode-float" title="Floating widget">Float</button>
          <button class="pph-btn" data-act="mode-bottom" title="Dock bottom">Dock</button>
          <button class="pph-btn" data-act="mode-right" title="Dock right">Side</button>
          <button class="pph-btn" data-act="mode-mini" title="Collapse to mini pill">Mini</button>
          <button class="pph-btn" data-act="pause" id="pph-pause-btn" title="Freeze graphs">Pause</button>
          <button class="pph-btn" data-act="reset" title="Reset counters">Reset</button>
          <button class="pph-btn" data-act="copy" id="pph-copy-btn" title="Copy JSON snapshot">JSON</button>
          <button class="pph-btn" data-act="close" title="Close (Alt+Shift+P)">×</button>
        </div>
      </div>
      <div class="pph-body">
        <div class="pph-graphs">
          <div class="pph-card">
            <div class="pph-card-top">
              <span class="pph-lbl">Frame Time &amp; FPS</span>
              <span class="pph-val" id="pph-fps-val">-- FPS</span>
            </div>
            <canvas class="pph-canvas" id="pph-cv-frame"></canvas>
            <div class="pph-sub" id="pph-fps-sub">p50 --ms · p95 --ms · 1% -- · jank 0</div>
          </div>

          <div class="pph-card">
            <div class="pph-card-top">
              <span class="pph-lbl">GPUI Render (WASM) &amp; Scroll</span>
              <span class="pph-val" id="pph-ren-val">0.00 ms</span>
            </div>
            <canvas class="pph-canvas" id="pph-cv-render"></canvas>
            <div class="pph-sub" id="pph-ren-sub">p95 --ms · peak --ms · 0/s · 0 px/s</div>
          </div>

          <div class="pph-card">
            <div class="pph-card-top">
              <span class="pph-lbl">Memory (WASM / JS) &amp; Decode</span>
              <span class="pph-val" id="pph-mem-val">-- MB</span>
            </div>
            <canvas class="pph-canvas" id="pph-cv-mem"></canvas>
            <div class="pph-sub" id="pph-mem-sub">WASM --MB · JS --MB · WebP --ms</div>
          </div>
        </div>

        <div class="pph-grid-2">
          <div class="pph-card">
            <div class="pph-card-top">
              <span class="pph-lbl">Virtualization</span>
              <span class="pph-val" id="pph-virt-val">0 / 0</span>
            </div>
            <div class="pph-bar-bg"><div class="pph-bar-fill" id="pph-virt-bar" style="width:0%"></div></div>
            <div class="pph-sub" id="pph-virt-sub">rows -- · cols -- · y 0px</div>
          </div>

          <div class="pph-card">
            <div class="pph-card-top">
              <span class="pph-lbl">Thumbnail Pipeline</span>
              <span class="pph-val" id="pph-thumb-val">0 / 320</span>
            </div>
            <div class="pph-bar-bg"><div class="pph-bar-fill" id="pph-thumb-bar" style="width:0%"></div></div>
            <div class="pph-sub" id="pph-thumb-sub">inflight 0 · queue 0 · 200:0 202:0</div>
          </div>
        </div>
      </div>
      <div class="pph-footer">
        <span id="pph-gpu-info">GPU: detecting…</span>
        <span id="pph-env-info">Boot --ms · --×--</span>
      </div>
    </div>
  `;
  document.body.appendChild(root);

  const $ = (id) => root.querySelector(`#${id}`);
  const miniView = root.querySelector('.pph-mini-view');
  const fullView = root.querySelector('.pph-full-view');
  const cvFrame = $('pph-cv-frame');
  const cvRender = $('pph-cv-render');
  const cvMem = $('pph-cv-mem');

  const applyMode = (next) => {
    mode = normalizeMode(next);
    root.className = `mode-${mode}`;
    const isMini = mode === 'mini';
    miniView.style.display = isMini ? 'inline-flex' : 'none';
    fullView.style.display = isMini ? 'none' : 'flex';
    root.querySelectorAll('[data-act^="mode-"]').forEach((b) => {
      b.classList.toggle('active', b.dataset.act === `mode-${mode}`);
    });
    if (mode === 'float' || mode === 'mini') {
      requestAnimationFrame(clampFloat);
    } else {
      root.style.left = '';
      root.style.top = '';
      root.style.right = '';
      root.style.bottom = '';
    }
    try { localStorage.setItem('pock_perf_mode', mode); } catch {}
  };

  // Dragging in float / mini mode
  const dragHandle = $('pph-drag-handle');
  const startDrag = (e) => {
    if ((mode !== 'float' && mode !== 'mini') || e.target.closest('button')) return;
    dragging = true;
    const rect = root.getBoundingClientRect();
    dragOx = e.clientX - rect.left;
    dragOy = e.clientY - rect.top;
    e.preventDefault();
  };
  dragHandle.addEventListener('pointerdown', startDrag);
  miniView.addEventListener('pointerdown', startDrag);
  window.addEventListener('pointermove', (e) => {
    if (!dragging) return;
    floatX = e.clientX - dragOx;
    floatY = e.clientY - dragOy;
    clampFloat();
  });
  window.addEventListener('pointerup', () => { dragging = false; });
  window.addEventListener('resize', clampFloat);

  // Controls
  root.addEventListener('click', (e) => {
    const btn = e.target.closest('button[data-act]');
    if (!btn) return;
    const act = btn.dataset.act;
    if (act === 'mode-float') applyMode('float');
    else if (act === 'mode-bottom') applyMode('bottom');
    else if (act === 'mode-right') applyMode('right');
    else if (act === 'mode-mini') applyMode('mini');
    else if (act === 'pause') {
      paused = !paused;
      $('pph-pause-btn').classList.toggle('active', paused);
      $('pph-pause-btn').textContent = paused ? 'Resume' : 'Pause';
      $('pph-dot').classList.toggle('paused', paused);
      $('pph-mini-dot').classList.toggle('paused', paused);
    } else if (act === 'reset') {
      for (const r of [frameRing, renderRing, velRing, wasmMemRing, jsHeapRing, decodeRing]) {
        r.idx = 0; r.count = 0; r.buf.fill(0);
      }
      jankCount = 0; dropCount = 0; longTaskCount = 0; longTaskMaxMs = 0;
      decodeCount = 0; decodeSumMs = 0; thumbHttp200 = 0; thumbHttp202 = 0; thumbHttpErr = 0;
      renderTotalCount = 0;
    } else if (act === 'copy') {
      const snap = getSnapshot();
      navigator.clipboard?.writeText(JSON.stringify(snap, null, 2)).then(() => {
        const cb = $('pph-copy-btn');
        cb.textContent = 'Copied!';
        cb.classList.add('active');
        setTimeout(() => { cb.textContent = 'JSON'; cb.classList.remove('active'); }, 1200);
      }).catch(() => {});
    } else if (act === 'close') {
      hide();
    }
  });

  // High-DPI canvas sizing helper
  function prepCanvas(cv) {
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    const w = cv.clientWidth || 300;
    const h = cv.clientHeight || 54;
    const tw = Math.round(w * dpr);
    const th = Math.round(h * dpr);
    if (cv.width !== tw || cv.height !== th) {
      cv.width = tw;
      cv.height = th;
    }
    const ctx = cv.getContext('2d');
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    return { ctx, w, h };
  }

  function drawFrameGraph() {
    const { ctx, w, h } = prepCanvas(cvFrame);
    const data = orderedRing(frameRing);
    const maxMs = 45;

    // Reference lines: 16.67ms (60 FPS) & 8.33ms (120 FPS)
    const drawGuide = (ms, color, label) => {
      const y = h - (ms / maxMs) * h;
      ctx.save();
      ctx.strokeStyle = color;
      ctx.setLineDash([3, 3]);
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.moveTo(0, y);
      ctx.lineTo(w, y);
      ctx.stroke();
      ctx.fillStyle = color;
      ctx.font = '9px ui-monospace, monospace';
      ctx.fillText(label, 3, Math.max(9, y - 2));
      ctx.restore();
    };
    drawGuide(16.67, 'rgba(250, 204, 21, 0.40)', '60fps');
    drawGuide(8.33, 'rgba(74, 222, 128, 0.35)', '120fps');

    if (!data.length) return;
    const step = w / MAX_SAMPLES;
    const offset = (MAX_SAMPLES - data.length) * step;
    for (let i = 0; i < data.length; i++) {
      const v = data[i];
      const bh = Math.max(1.5, Math.min(h, (v / maxMs) * h));
      ctx.fillStyle = v <= 10.5 ? '#22C55E' : v <= 18.5 ? '#34D399' : v <= 34.5 ? '#F59E0B' : '#EF4444';
      ctx.fillRect(offset + i * step, h - bh, Math.max(1, step - 0.5), bh);
    }
  }

  function drawRenderGraph() {
    const { ctx, w, h } = prepCanvas(cvRender);
    const rData = orderedRing(renderRing);
    const vData = orderedRing(velRing);
    let maxR = 16;
    for (let i = 0; i < rData.length; i++) if (rData[i] > maxR) maxR = rData[i];
    maxR = Math.ceil(maxR / 4) * 4;

    // 16.7ms budget guide
    const y16 = h - (16.67 / maxR) * h;
    if (y16 > 4 && y16 < h - 4) {
      ctx.save();
      ctx.strokeStyle = 'rgba(250, 204, 21, 0.32)';
      ctx.setLineDash([3, 3]);
      ctx.beginPath();
      ctx.moveTo(0, y16);
      ctx.lineTo(w, y16);
      ctx.stroke();
      ctx.restore();
    }

    const step = w / MAX_SAMPLES;
    const offset = (MAX_SAMPLES - rData.length) * step;
    // Render duration bars
    for (let i = 0; i < rData.length; i++) {
      const v = rData[i];
      if (v <= 0.001) continue;
      const bh = Math.max(2, Math.min(h, (v / maxR) * h));
      ctx.fillStyle = v <= 8 ? '#22C55E' : v <= 16 ? '#38BDF8' : '#F59E0B';
      ctx.fillRect(offset + i * step, h - bh, Math.max(1.2, step - 0.4), bh);
    }

    // Scroll velocity amber line overlay
    if (vData.length > 1) {
      const maxVel = 16000;
      ctx.beginPath();
      ctx.strokeStyle = 'rgba(251, 191, 36, 0.72)';
      ctx.lineWidth = 1.25;
      for (let i = 0; i < vData.length; i++) {
        const x = offset + i * step;
        const y = h - Math.min(1, vData[i] / maxVel) * (h - 6) - 2;
        if (i === 0) ctx.moveTo(x, y);
        else ctx.lineTo(x, y);
      }
      ctx.stroke();
    }
  }

  function drawMemGraph() {
    const { ctx, w, h } = prepCanvas(cvMem);
    const wData = orderedRing(wasmMemRing);
    const jData = orderedRing(jsHeapRing);
    const dData = orderedRing(decodeRing);

    let maxMb = 32;
    for (let i = 0; i < wData.length; i++) if (wData[i] > maxMb) maxMb = wData[i];
    for (let i = 0; i < jData.length; i++) if (jData[i] > maxMb) maxMb = jData[i];
    maxMb = Math.ceil((maxMb * 1.15) / 16) * 16;

    const step = w / MAX_SAMPLES;
    const drawLine = (arr, color) => {
      if (arr.length < 2) return;
      const off = (MAX_SAMPLES - arr.length) * step;
      ctx.beginPath();
      ctx.strokeStyle = color;
      ctx.lineWidth = 1.5;
      for (let i = 0; i < arr.length; i++) {
        const x = off + i * step;
        const y = h - Math.min(1, arr[i] / maxMb) * (h - 6) - 3;
        if (i === 0) ctx.moveTo(x, y);
        else ctx.lineTo(x, y);
      }
      ctx.stroke();
    };

    // WebP decode latency spikes (violet, scaled 0..20ms)
    if (dData.length) {
      const off = (MAX_SAMPLES - dData.length) * step;
      ctx.fillStyle = 'rgba(167, 139, 250, 0.65)';
      for (let i = 0; i < dData.length; i++) {
        const v = dData[i];
        if (v <= 0.01) continue;
        const bh = Math.max(2, Math.min(h * 0.7, (v / 20) * h));
        ctx.fillRect(off + i * step, h - bh, Math.max(1.2, step - 0.4), bh);
      }
    }

    drawLine(wData, '#22C55E');
    drawLine(jData, '#38BDF8');
  }

  function getMemMB() {
    const wasmMem = window.__pockWasmMemory;
    const wasmMB = wasmMem ? wasmMem.buffer.byteLength / (1024 * 1024) : 0;
    const jsMB = performance.memory ? performance.memory.usedJSHeapSize / (1024 * 1024) : 0;
    return { wasmMB, jsMB };
  }

  function getSnapshot() {
    const frames = orderedRing(frameRing);
    const fSorted = Float32Array.from(frames).sort();
    const p50 = pct(fSorted, 0.5);
    const p95 = pct(fSorted, 0.95);
    const p99 = pct(fSorted, 0.99);
    const maxF = fSorted.length ? fSorted[fSorted.length - 1] : 0;
    const fps = p50 > 0 ? 1000 / p50 : 0;
    const low1Fps = p99 > 0 ? 1000 / p99 : 0;

    const renders = orderedRing(renderRing).filter((x) => x > 0);
    const rSorted = Float32Array.from(renders).sort();
    const rP95 = pct(rSorted, 0.95);
    const rPeak = rSorted.length ? rSorted[rSorted.length - 1] : 0;
    const { wasmMB, jsMB } = getMemMB();

    return {
      ts: new Date().toISOString(),
      url: location.pathname + location.search,
      engine: bootMeta.mode || 'WebGPU GPUI',
      gpu: bootMeta.gpu || 'Unknown',
      bootToCanvasMs: bootMeta.bootMs || 0,
      viewport: `${gpui.viewportW}x${gpui.viewportH}@${(window.devicePixelRatio || 1).toFixed(1)}x`,
      fps: +fps.toFixed(1),
      low1Fps: +low1Fps.toFixed(1),
      frameMs: { p50: +p50.toFixed(2), p95: +p95.toFixed(2), max: +maxF.toFixed(2) },
      jankFramesGt20ms: jankCount,
      droppedFramesGt34ms: dropCount,
      longTasksGt50ms: longTaskCount,
      gpuiRenderMs: { last: +gpui.renderMs.toFixed(2), p95: +rP95.toFixed(2), peak: +rPeak.toFixed(2), perSec: rendersPerSec },
      virtualization: {
        mounted: gpui.mounted,
        total: gpui.total,
        cols: gpui.cols,
        rows: `${gpui.firstRow}-${gpui.lastRow}/${gpui.totalRows}`,
        scrollY: Math.round(gpui.scrollY),
        scrollVelPxPerSec: Math.round(gpui.scrollVel),
        scrolling: gpui.scrolling,
      },
      thumbnails: {
        cached: gpui.thumbCached,
        maxCache: gpui.thumbMax,
        inflight: gpui.thumbInflight,
        queued: gpui.thumbQueued,
        decodedCount: decodeCount,
        decodeAvgMs: decodeCount ? +(decodeSumMs / decodeCount).toFixed(2) : 0,
        http200: thumbHttp200,
        http202: thumbHttp202,
        httpErr: thumbHttpErr,
      },
      memoryMB: { wasm: +wasmMB.toFixed(1), jsHeap: +jsMB.toFixed(1) },
    };
  }

  function tick(now) {
    if (!visible) return;
    rafId = requestAnimationFrame(tick);

    const dt = now - lastRaf;
    lastRaf = now;

    if (!paused && dt > 0 && dt < 1000) {
      pushRing(frameRing, dt);
      if (dt > 20) jankCount++;
      if (dt > 34) dropCount++;

      pushRing(renderRing, renderPendingMaxMs);
      renderPendingMaxMs = 0;

      pushRing(velRing, gpui.scrollVel);

      if (now - lastMemSample >= 150) {
        lastMemSample = now;
        const { wasmMB, jsMB } = getMemMB();
        pushRing(wasmMemRing, wasmMB);
        pushRing(jsHeapRing, jsMB);
        pushRing(decodeRing, decodePendingMs);
        decodePendingMs = 0;
      }
    }

    // Throttle DOM text + canvas redraw to ~15Hz (super light, <0.3ms!)
    if (now - lastUiUpdate < 66) return;
    lastUiUpdate = now;

    const s = getSnapshot();

    if (mode === 'mini') {
      const cls = s.fps >= 55 ? 'pph-ok' : s.fps >= 30 ? 'pph-warn' : 'pph-bad';
      $('pph-mini-text').innerHTML =
        `<b class="${cls}">${Math.round(s.fps)} FPS</b> · ${s.frameMs.p50.toFixed(1)}ms · ` +
        `${s.virtualization.mounted}/${fmtNum(s.virtualization.total)} · ${s.memoryMB.wasm.toFixed(0)}MB`;
      return;
    }

    // Update KPI readouts
    const fpsCls = s.fps >= 55 ? 'pph-ok' : s.fps >= 30 ? 'pph-warn' : 'pph-bad';
    $('pph-fps-val').innerHTML = `<span class="${fpsCls}">${s.fps.toFixed(0)} FPS</span> <span style="font-weight:400;color:#A8A29E">(${s.frameMs.p50.toFixed(1)}ms)</span>`;
    $('pph-fps-sub').innerHTML =
      `<span>p95 <b>${s.frameMs.p95.toFixed(1)}ms</b></span>` +
      `<span>1% <b>${s.low1Fps.toFixed(0)}</b></span>` +
      `<span>jank <b>${s.jankFramesGt20ms}</b></span>` +
      `<span>long <b>${s.longTasksGt50ms}</b></span>`;

    const badge = $('pph-scroll-badge');
    if (gpui.scrolling) {
      badge.className = 'pph-badge warn';
      badge.textContent = 'SCROLLING';
    } else if (gpui.thumbInflight > 0) {
      badge.className = 'pph-badge ok';
      badge.textContent = `DECODING (${gpui.thumbInflight})`;
    } else {
      badge.className = 'pph-badge ok';
      badge.textContent = 'SETTLED';
    }

    $('pph-ren-val').textContent = `${s.gpuiRenderMs.last.toFixed(2)} ms`;
    $('pph-ren-sub').innerHTML =
      `<span>p95 <b>${s.gpuiRenderMs.p95.toFixed(2)}ms</b></span>` +
      `<span>peak <b>${s.gpuiRenderMs.peak.toFixed(1)}ms</b></span>` +
      `<span><b>${s.gpuiRenderMs.perSec}</b>/s</span>` +
      `<span><b>${fmtNum(s.virtualization.scrollVelPxPerSec)}</b> px/s</span>`;

    $('pph-mem-val').textContent = s.memoryMB.wasm > 0
      ? `${s.memoryMB.wasm.toFixed(1)} MB WASM`
      : `${s.memoryMB.jsHeap.toFixed(1)} MB JS`;
    $('pph-mem-sub').innerHTML =
      `<span>WASM <b>${s.memoryMB.wasm.toFixed(1)}MB</b></span>` +
      `<span>JS <b>${s.memoryMB.jsHeap > 0 ? s.memoryMB.jsHeap.toFixed(1) + 'MB' : 'n/a'}</b></span>` +
      `<span>WebP <b>${s.thumbnails.decodeAvgMs.toFixed(2)}ms</b> (${s.thumbnails.decodedCount})</span>`;

    // Virtualization card
    const vPct = s.virtualization.total > 0
      ? Math.min(100, (s.virtualization.mounted / s.virtualization.total) * 100)
      : 0;
    const viewName = gpui.viewKind === 1 ? 'Grid' : gpui.viewKind === 2 ? 'List' : 'View';
    $('pph-virt-val').textContent = s.virtualization.total > 0
      ? `${fmtNum(s.virtualization.mounted)} / ${fmtNum(s.virtualization.total)}`
      : '—';
    $('pph-virt-bar').style.width = `${Math.max(s.virtualization.mounted > 0 ? 2 : 0, vPct).toFixed(1)}%`;
    $('pph-virt-sub').innerHTML =
      `<span>${viewName} <b>${gpui.cols || 1}c</b></span>` +
      `<span>rows <b>${gpui.firstRow}–${gpui.lastRow}/${gpui.totalRows}</b></span>` +
      `<span>y <b>${fmtNum(s.virtualization.scrollY)}px</b></span>`;

    // Thumbnail pipeline card
    const tPct = gpui.thumbMax > 0 ? Math.min(100, (gpui.thumbCached / gpui.thumbMax) * 100) : 0;
    $('pph-thumb-val').textContent = `${gpui.thumbCached} / ${gpui.thumbMax}`;
    $('pph-thumb-bar').style.width = `${tPct.toFixed(1)}%`;
    $('pph-thumb-sub').innerHTML =
      `<span>act <b>${gpui.thumbInflight}</b></span>` +
      `<span>q <b>${gpui.thumbQueued}</b></span>` +
      `<span>200:<b>${thumbHttp200}</b></span>` +
      `<span>202:<b>${thumbHttp202}</b></span>`;

    // Footer
    $('pph-gpu-info').textContent = `${s.engine} · ${s.gpu}`;
    $('pph-env-info').textContent = `Boot ${Math.round(s.bootToCanvasMs)}ms · ${s.viewport}`;

    if (!paused) {
      drawFrameGraph();
      drawRenderGraph();
      drawMemGraph();
    }
  }

  function show(nextMode) {
    visible = true;
    window.__pockPerfActive = true;
    root.style.display = '';
    if (nextMode) applyMode(nextMode);
    if (!rafId) {
      lastRaf = performance.now();
      rafId = requestAnimationFrame(tick);
    }
  }

  function hide() {
    visible = false;
    window.__pockPerfActive = false;
    root.style.display = 'none';
    if (rafId) {
      cancelAnimationFrame(rafId);
      rafId = 0;
    }
  }

  function toggle() {
    if (visible) hide();
    else show();
  }

  applyMode(mode);
  rafId = requestAnimationFrame(tick);

  const api = { show, hide, toggle, setMode: applyMode, getSnapshot };
  window.__pockPerfInstance = api;
  return api;
}
