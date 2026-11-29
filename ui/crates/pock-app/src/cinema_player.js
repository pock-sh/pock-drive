(function () {
  if (window.__pockCinemaInstalled) return;
  window.__pockCinemaInstalled = true;

  const PROGRESS_KEY = 'pock_watch_progress_v1';
  const PREFS_KEY = 'pock_cinema_prefs_v1';

  function loadJson(key, fallback) {
    try { return JSON.parse(localStorage.getItem(key) || 'null') || fallback; } catch { return fallback; }
  }
  function saveJson(key, val) {
    try { localStorage.setItem(key, JSON.stringify(val)); } catch {}
  }

  function fmtTime(sec) {
    if (!isFinite(sec) || sec < 0) return '0:00';
    sec = Math.floor(sec);
    const h = Math.floor(sec / 3600);
    const m = Math.floor((sec % 3600) / 60);
    const s = sec % 60;
    const pad = (n) => (n < 10 ? '0' + n : '' + n);
    return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
  }

  function srtToVtt(srt) {
    const body = String(srt || '')
      .replace(/^\uFEFF/, '')
      .replace(/\r\n/g, '\n')
      .replace(/\r/g, '\n')
      .replace(/(\d{2}:\d{2}:\d{2}),(\d{3})/g, '$1.$2');
    return 'WEBVTT\n\n' + body;
  }

  function parseVttCues(vttText) {
    const lines = String(vttText || '').replace(/^\uFEFF/, '').replace(/\r\n/g, '\n').replace(/\r/g, '\n').split('\n');
    const cues = [];
    const tsRe = /(?:(\d+):)?(\d{2}):(\d{2})[.,](\d{3})\s*-->\s*(?:(\d+):)?(\d{2}):(\d{2})[.,](\d{3})/;
    const toSec = (h, m, s, ms) => (parseInt(h || '0', 10) * 3600) + (parseInt(m, 10) * 60) + parseInt(s, 10) + parseInt(ms, 10) / 1000;
    for (let i = 0; i < lines.length; i++) {
      const m = lines[i].match(tsRe);
      if (!m) continue;
      const start = toSec(m[1], m[2], m[3], m[4]);
      const end = toSec(m[5], m[6], m[7], m[8]);
      const txt = [];
      i++;
      while (i < lines.length && lines[i].trim() !== '') {
        txt.push(lines[i].replace(/<[^>]+>/g, '').trim());
        i++;
      }
      if (txt.length) cues.push({ start, end, text: txt.join('\n') });
    }
    return cues;
  }

  function injectStyles() {
    if (document.getElementById('pock-cinema-css')) return;
    const st = document.createElement('style');
    st.id = 'pock-cinema-css';
    st.textContent = `
      .pc-root{position:relative;width:100%;height:100%;background:#050507;color:#f5f5f7;font-family:-apple-system,BlinkMacSystemFont,"Inter",system-ui,sans-serif;overflow:hidden;user-select:none;-webkit-user-select:none;outline:none;touch-action:manipulation;}
      .pc-root.pc-idle{cursor:none;}
      .pc-video{width:100%;height:100%;display:block;background:#000;object-fit:contain;transition:transform .2s ease;}
      .pc-video.pc-fill{object-fit:cover;}
      .pc-video.pc-scope{object-fit:cover;transform:scale(1.18);}
      .pc-click-layer{position:absolute;inset:0;z-index:2;}
      .pc-sub-box{position:absolute;left:50%;bottom:84px;transform:translateX(-50%);max-width:min(82%,820px);text-align:center;z-index:5;pointer-events:none;transition:bottom .22s ease;}
      .pc-root.pc-hud-hidden .pc-sub-box{bottom:28px;}
      .pc-sub-line{display:inline-block;padding:6px 14px;border-radius:8px;background:rgba(8,8,12,.78);backdrop-filter:blur(8px);-webkit-backdrop-filter:blur(8px);color:#fff;font-size:clamp(15px,2.1vw,22px);font-weight:500;line-height:1.38;text-shadow:0 1px 4px rgba(0,0,0,.9);white-space:pre-line;}
      .pc-osd{position:absolute;left:50%;top:50%;transform:translate(-50%,-50%) scale(.92);z-index:7;pointer-events:none;opacity:0;transition:opacity .16s ease,transform .16s ease;padding:14px 22px;border-radius:14px;background:rgba(12,12,16,.76);backdrop-filter:blur(14px);-webkit-backdrop-filter:blur(14px);border:1px solid rgba(255,255,255,.12);font-size:18px;font-weight:600;letter-spacing:.01em;display:flex;align-items:center;gap:10px;box-shadow:0 12px 32px rgba(0,0,0,.45);}
      .pc-osd.show{opacity:1;transform:translate(-50%,-50%) scale(1);}
      .pc-spinner{position:absolute;left:50%;top:50%;width:44px;height:44px;margin:-22px 0 0 -22px;border-radius:50%;border:3px solid rgba(255,255,255,.18);border-top-color:var(--pc-accent,#38bdf8);z-index:6;pointer-events:none;display:none;animation:pcSpin .75s linear infinite;}
      .pc-spinner.show{display:block;}
      @keyframes pcSpin{to{transform:rotate(360deg);}}
      .pc-resume{position:absolute;left:16px;top:16px;z-index:9;display:flex;align-items:center;gap:10px;padding:8px 12px;border-radius:10px;background:rgba(14,14,18,.84);backdrop-filter:blur(14px);-webkit-backdrop-filter:blur(14px);border:1px solid rgba(255,255,255,.14);font-size:12.5px;box-shadow:0 8px 24px rgba(0,0,0,.4);}
      .pc-resume button{background:rgba(255,255,255,.12);color:#fff;border:0;border-radius:6px;padding:4px 9px;font-size:12px;font-weight:600;cursor:pointer;}
      .pc-resume button:hover{background:rgba(255,255,255,.22);}
      .pc-stats{position:absolute;left:16px;top:16px;z-index:10;width:min(340px,calc(100% - 32px));padding:12px 14px;border-radius:12px;background:rgba(10,10,14,.86);backdrop-filter:blur(16px);-webkit-backdrop-filter:blur(16px);border:1px solid rgba(255,255,255,.14);font-size:12px;line-height:1.5;box-shadow:0 12px 32px rgba(0,0,0,.5);display:none;}
      .pc-stats.show{display:block;}
      .pc-stats h4{margin:0 0 8px;font-size:12.5px;font-weight:700;display:flex;justify-content:space-between;align-items:center;}
      .pc-stats-grid{display:grid;grid-template-columns:108px 1fr;gap:3px 10px;font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:11px;color:#d4d4d8;}
      .pc-stats-k{color:#a1a1aa;}
      .pc-stats-keys{margin-top:9px;padding-top:8px;border-top:1px solid rgba(255,255,255,.1);font-size:11px;color:#a1a1aa;line-height:1.55;}
      .pc-upnext{position:absolute;right:18px;bottom:86px;z-index:10;width:min(320px,calc(100% - 36px));padding:14px 16px;border-radius:14px;background:rgba(14,14,18,.9);backdrop-filter:blur(18px);-webkit-backdrop-filter:blur(18px);border:1px solid rgba(255,255,255,.16);box-shadow:0 14px 40px rgba(0,0,0,.55);display:none;flex-direction:column;gap:8px;}
      .pc-upnext.show{display:flex;}
      .pc-upnext-lbl{font-size:10.5px;font-weight:700;letter-spacing:.08em;text-transform:uppercase;color:var(--pc-accent,#38bdf8);}
      .pc-upnext-title{font-size:14px;font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;}
      .pc-upnext-btns{display:flex;gap:8px;margin-top:2px;}
      .pc-upnext-btns button{flex:1;padding:7px 10px;border-radius:8px;border:0;font-size:12.5px;font-weight:600;cursor:pointer;}
      .pc-upnext-play{background:var(--pc-accent,#38bdf8);color:#09090b;}
      .pc-upnext-cancel{background:rgba(255,255,255,.12);color:#fff;}
      .pc-hud{position:absolute;left:0;right:0;bottom:0;z-index:8;padding:34px 16px 12px;background:linear-gradient(to top,rgba(0,0,0,.88) 0%,rgba(0,0,0,.52) 60%,rgba(0,0,0,0) 100%);transition:opacity .22s ease,transform .22s ease;}
      .pc-root.pc-hud-hidden .pc-hud{opacity:0;transform:translateY(8px);pointer-events:none;}
      .pc-scrub-wrap{position:relative;height:22px;display:flex;align-items:center;cursor:pointer;touch-action:none;}
      .pc-scrub-bg{position:relative;width:100%;height:4px;border-radius:999px;background:rgba(255,255,255,.22);transition:height .14s ease;}
      .pc-scrub-wrap:hover .pc-scrub-bg,.pc-scrub-wrap.dragging .pc-scrub-bg{height:7px;}
      .pc-scrub-buf{position:absolute;left:0;top:0;bottom:0;border-radius:999px;background:rgba(255,255,255,.32);width:0%;}
      .pc-scrub-fill{position:absolute;left:0;top:0;bottom:0;border-radius:999px;background:var(--pc-accent,#38bdf8);width:0%;box-shadow:0 0 10px color-mix(in srgb,var(--pc-accent,#38bdf8) 55%,transparent);}
      .pc-scrub-thumb{position:absolute;top:50%;width:13px;height:13px;border-radius:50%;background:#fff;transform:translate(-50%,-50%) scale(0);box-shadow:0 1px 6px rgba(0,0,0,.6);transition:transform .12s ease;pointer-events:none;}
      .pc-scrub-wrap:hover .pc-scrub-thumb,.pc-scrub-wrap.dragging .pc-scrub-thumb{transform:translate(-50%,-50%) scale(1);}
      .pc-scrub-tip{position:absolute;bottom:24px;transform:translateX(-50%);padding:3px 7px;border-radius:6px;background:rgba(10,10,14,.92);border:1px solid rgba(255,255,255,.15);font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:11px;color:#fff;white-space:nowrap;pointer-events:none;opacity:0;transition:opacity .1s ease;}
      .pc-scrub-wrap:hover .pc-scrub-tip,.pc-scrub-wrap.dragging .pc-scrub-tip{opacity:1;}
      .pc-chap-dot{position:absolute;top:50%;width:4px;height:4px;border-radius:50%;background:rgba(255,255,255,.72);transform:translate(-50%,-50%);pointer-events:none;}
      .pc-bar{display:flex;align-items:center;justify-content:space-between;gap:8px;margin-top:4px;}
      .pc-grp{display:flex;align-items:center;gap:4px;min-width:0;}
      .pc-btn{appearance:none;border:0;background:transparent;color:#f4f4f5;height:34px;min-width:34px;padding:0 8px;border-radius:8px;display:inline-flex;align-items:center;justify-content:center;gap:5px;cursor:pointer;font-size:12.5px;font-weight:600;transition:background .12s ease,color .12s ease,transform .08s ease;}
      .pc-btn:hover{background:rgba(255,255,255,.13);color:#fff;}
      .pc-btn:active{transform:scale(.95);}
      .pc-btn.active{color:var(--pc-accent,#38bdf8);background:rgba(255,255,255,.1);}
      .pc-btn svg{width:18px;height:18px;fill:none;stroke:currentColor;stroke-width:2;stroke-linecap:round;stroke-linejoin:round;}
      .pc-time{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12px;color:#e4e4e7;padding:4px 7px;border-radius:6px;cursor:pointer;white-space:nowrap;}
      .pc-time:hover{background:rgba(255,255,255,.1);}
      .pc-vol-wrap{display:flex;align-items:center;gap:2px;}
      .pc-vol{width:0;opacity:0;transition:width .16s ease,opacity .16s ease;accent-color:var(--pc-accent,#38bdf8);cursor:pointer;height:4px;}
      .pc-vol-wrap:hover .pc-vol,.pc-vol:focus{width:72px;opacity:1;margin-right:4px;}
      .pc-pop-wrap{position:relative;}
      .pc-pop{position:absolute;right:0;bottom:42px;min-width:168px;max-height:240px;overflow-y:auto;padding:6px;border-radius:12px;background:rgba(14,14,18,.94);backdrop-filter:blur(18px);-webkit-backdrop-filter:blur(18px);border:1px solid rgba(255,255,255,.15);box-shadow:0 14px 36px rgba(0,0,0,.6);display:none;flex-direction:column;gap:2px;z-index:12;}
      .pc-pop.open{display:flex;}
      .pc-pop-item{appearance:none;border:0;background:transparent;color:#e4e4e7;text-align:left;padding:7px 10px;border-radius:7px;font-size:12.5px;cursor:pointer;display:flex;align-items:center;justify-content:space-between;gap:8px;white-space:nowrap;}
      .pc-pop-item:hover{background:rgba(255,255,255,.11);color:#fff;}
      .pc-pop-item.sel{color:var(--pc-accent,#38bdf8);font-weight:700;background:rgba(255,255,255,.07);}
      .pc-pop-sep{height:1px;background:rgba(255,255,255,.1);margin:4px 0;}
      @media (max-width:640px){.pc-vol-wrap .pc-vol{display:none;}.pc-hide-sm{display:none!important;}.pc-hud{padding:26px 10px 10px;}}
    `;
    document.head.appendChild(st);
  }

  const ICONS = {
    play: '<svg viewBox="0 0 24 24"><polygon points="6 4 20 12 6 20 6 4" fill="currentColor" stroke="none"/></svg>',
    pause: '<svg viewBox="0 0 24 24"><rect x="6" y="4" width="4" height="16" rx="1" fill="currentColor" stroke="none"/><rect x="14" y="4" width="4" height="16" rx="1" fill="currentColor" stroke="none"/></svg>',
    rew10: '<svg viewBox="0 0 24 24"><path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/><text x="12" y="15.5" text-anchor="middle" font-size="7.5" font-weight="700" fill="currentColor" stroke="none">10</text></svg>',
    fwd10: '<svg viewBox="0 0 24 24"><path d="M21 12a9 9 0 1 1-3-6.7L21 8"/><path d="M21 3v5h-5"/><text x="12" y="15.5" text-anchor="middle" font-size="7.5" font-weight="700" fill="currentColor" stroke="none">10</text></svg>',
    prev: '<svg viewBox="0 0 24 24"><polygon points="19 20 9 12 19 4 19 20" fill="currentColor" stroke="none"/><line x1="5" y1="5" x2="5" y2="19"/></svg>',
    next: '<svg viewBox="0 0 24 24"><polygon points="5 4 15 12 5 20 5 4" fill="currentColor" stroke="none"/><line x1="19" y1="5" x2="19" y2="19"/></svg>',
    vol: '<svg viewBox="0 0 24 24"><polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/><path d="M15.5 8.5a5 5 0 0 1 0 7"/><path d="M19 5a10 10 0 0 1 0 14"/></svg>',
    mute: '<svg viewBox="0 0 24 24"><polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/><line x1="23" y1="9" x2="17" y2="15"/><line x1="17" y1="9" x2="23" y2="15"/></svg>',
    cc: '<svg viewBox="0 0 24 24"><rect x="2" y="5" width="20" height="14" rx="2"/><path d="M10 10a2.5 2.5 0 1 0 0 4"/><path d="M17 10a2.5 2.5 0 1 0 0 4"/></svg>',
    pip: '<svg viewBox="0 0 24 24"><rect x="2" y="4" width="20" height="15" rx="2"/><rect x="12" y="11" width="7" height="5" rx="1" fill="currentColor" stroke="none"/></svg>',
    fs: '<svg viewBox="0 0 24 24"><polyline points="15 3 21 3 21 9"/><polyline points="9 21 3 21 3 15"/><line x1="21" y1="3" x2="14" y2="10"/><line x1="3" y1="21" x2="10" y2="14"/></svg>',
    fsExit: '<svg viewBox="0 0 24 24"><polyline points="4 14 10 14 10 20"/><polyline points="20 10 14 10 14 4"/><line x1="14" y1="10" x2="21" y2="3"/><line x1="3" y1="21" x2="10" y2="14"/></svg>',
    info: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="9"/><line x1="12" y1="16" x2="12" y2="12"/><line x1="12" y1="8" x2="12.01" y2="8"/></svg>',
    aspect: '<svg viewBox="0 0 24 24"><rect x="2" y="5" width="20" height="14" rx="2"/><polyline points="7 9 5 9 5 11"/><polyline points="17 15 19 15 19 13"/></svg>',
  };

  let activeController = null;

  function destroyActive() {
    if (activeController && activeController.destroy) {
      activeController.destroy();
    }
    activeController = null;
  }

  window.__pockCinemaUnmount = destroyActive;

  window.__pockCinemaControl = function (cmd, val) {
    if (activeController && activeController.control) {
      return activeController.control(cmd, val);
    }
    // Fallback for audio portals
    const portal = document.getElementById('pock-viewer-portal');
    const media = portal && portal.querySelector('video, audio');
    if (!media) return false;
    if (cmd === 'toggle_play') { media.paused ? media.play().catch(() => {}) : media.pause(); return true; }
    if (cmd === 'seek_delta') { media.currentTime = Math.max(0, (media.currentTime || 0) + val); return true; }
    if (cmd === 'volume_delta') { media.volume = Math.max(0, Math.min(1, (media.volume || 1) + val)); return true; }
    if (cmd === 'toggle_mute') { media.muted = !media.muted; return true; }
    return false;
  };

  window.__pockCinemaMount = function (portal, url, mime, title, meta) {
    injectStyles();
    destroyActive();
    meta = meta || {};

    const prefs = loadJson(PREFS_KEY, { volume: 1, muted: false, rate: 1, remaining: false, captionsOn: false });
    const progressMap = loadJson(PROGRESS_KEY, {});
    const nodeId = meta.node_id || url;
    const accent = meta.accent || '#38bdf8';

    // Stop ALL pointer/mouse/wheel events on the portal from leaking to GPUI's window listener!
    if (!portal.__pockIsoBound) {
      portal.__pockIsoBound = true;
      ['pointerdown', 'pointerup', 'mousedown', 'mouseup', 'click', 'dblclick', 'wheel', 'contextmenu', 'touchstart', 'touchmove', 'touchend'].forEach((ev) => {
        portal.addEventListener(ev, (e) => e.stopPropagation(), false);
      });
    }

    const root = document.createElement('div');
    root.className = 'pc-root';
    root.tabIndex = 0;
    root.style.setProperty('--pc-accent', accent);

    const video = document.createElement('video');
    video.className = 'pc-video';
    video.playsInline = true;
    video.preload = 'auto';
    video.autoplay = true;
    video.src = url;
    video.volume = typeof prefs.volume === 'number' ? Math.max(0, Math.min(1, prefs.volume)) : 1;
    video.muted = !!prefs.muted;
    video.playbackRate = prefs.rate || 1;
    if (mime) {
      const s = document.createElement('source');
      s.src = url;
      s.type = mime;
      video.appendChild(s);
    }

    const clickLayer = document.createElement('div');
    clickLayer.className = 'pc-click-layer';

    const spinner = document.createElement('div');
    spinner.className = 'pc-spinner';

    const subBox = document.createElement('div');
    subBox.className = 'pc-sub-box';
    const subLine = document.createElement('span');
    subLine.className = 'pc-sub-line';
    subLine.style.display = 'none';
    subBox.appendChild(subLine);

    const osd = document.createElement('div');
    osd.className = 'pc-osd';

    const statsBox = document.createElement('div');
    statsBox.className = 'pc-stats';
    statsBox.innerHTML = `<h4><span>Playback Info</span><span style="opacity:.6;font-weight:500;">Direct Play</span></h4><div class="pc-stats-grid"></div><div class="pc-stats-keys"><b>Space/K</b> Play · <b>←/→</b> ±5s · <b>J/L</b> ±10s · <b>↑/↓</b> Vol · <b>F</b> Full · <b>M</b> Mute · <b>C</b> CC · <b>[ ]</b> Speed · <b>, .</b> Frame · <b>0-9</b> Jump</div>`;

    const upNext = document.createElement('div');
    upNext.className = 'pc-upnext';
    upNext.innerHTML = `<div class="pc-upnext-lbl">Up Next</div><div class="pc-upnext-title"></div><div class="pc-upnext-btns"><button class="pc-upnext-play">Play Now</button><button class="pc-upnext-cancel">Cancel</button></div>`;

    const hud = document.createElement('div');
    hud.className = 'pc-hud';

    // Scrub bar
    const scrubWrap = document.createElement('div');
    scrubWrap.className = 'pc-scrub-wrap';
    const scrubBg = document.createElement('div');
    scrubBg.className = 'pc-scrub-bg';
    const scrubBuf = document.createElement('div');
    scrubBuf.className = 'pc-scrub-buf';
    const scrubFill = document.createElement('div');
    scrubFill.className = 'pc-scrub-fill';
    const scrubThumb = document.createElement('div');
    scrubThumb.className = 'pc-scrub-thumb';
    const scrubTip = document.createElement('div');
    scrubTip.className = 'pc-scrub-tip';
    scrubTip.textContent = '0:00';
    scrubBg.append(scrubBuf, scrubFill, scrubThumb);
    scrubWrap.append(scrubBg, scrubTip);

    // Controls row
    const bar = document.createElement('div');
    bar.className = 'pc-bar';
    const leftGrp = document.createElement('div');
    leftGrp.className = 'pc-grp';
    const rightGrp = document.createElement('div');
    rightGrp.className = 'pc-grp';

    const mkBtn = (html, tip, cls = '') => {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = 'pc-btn ' + cls;
      b.innerHTML = html;
      if (tip) b.title = tip;
      return b;
    };

    const btnPlay = mkBtn(ICONS.play, 'Play / Pause (Space)');
    const btnRew = mkBtn(ICONS.rew10, 'Back 10s (J)');
    const btnFwd = mkBtn(ICONS.fwd10, 'Forward 10s (L)');
    const btnPrev = meta.has_prev ? mkBtn(ICONS.prev, 'Previous (Shift+P)', 'pc-hide-sm') : null;
    const btnNext = meta.has_next ? mkBtn(ICONS.next, 'Next (Shift+N)', 'pc-hide-sm') : null;

    const volWrap = document.createElement('div');
    volWrap.className = 'pc-vol-wrap';
    const btnMute = mkBtn(ICONS.vol, 'Mute (M)');
    const volSlider = document.createElement('input');
    volSlider.type = 'range';
    volSlider.className = 'pc-vol';
    volSlider.min = '0';
    volSlider.max = '1';
    volSlider.step = '0.02';
    volSlider.value = String(video.muted ? 0 : video.volume);
    volWrap.append(btnMute, volSlider);

    const timeEl = document.createElement('div');
    timeEl.className = 'pc-time';
    timeEl.title = 'Click to toggle remaining time';
    timeEl.textContent = '0:00 / 0:00';

    leftGrp.append(btnPlay, btnRew, btnFwd);
    if (btnPrev) leftGrp.append(btnPrev);
    if (btnNext) leftGrp.append(btnNext);
    leftGrp.append(volWrap, timeEl);

    // Right controls: CC, Speed, Aspect, Stats, PiP, Fullscreen
    const ccWrap = document.createElement('div');
    ccWrap.className = 'pc-pop-wrap';
    const btnCC = mkBtn(ICONS.cc, 'Subtitles / Captions (C)');
    const ccPop = document.createElement('div');
    ccPop.className = 'pc-pop';
    ccWrap.append(btnCC, ccPop);

    const spdWrap = document.createElement('div');
    spdWrap.className = 'pc-pop-wrap';
    const btnSpd = mkBtn(`${video.playbackRate}×`, 'Playback Speed ([ / ])');
    const spdPop = document.createElement('div');
    spdPop.className = 'pc-pop';
    spdWrap.append(btnSpd, spdPop);

    const btnAspect = mkBtn(ICONS.aspect, 'Aspect Mode (Fit / Fill / Cinema)', 'pc-hide-sm');
    const btnStats = mkBtn(ICONS.info, 'Playback Info (I)', 'pc-hide-sm');
    const btnPip = document.pictureInPictureEnabled ? mkBtn(ICONS.pip, 'Picture-in-Picture (P)', 'pc-hide-sm') : null;
    const btnFs = mkBtn(ICONS.fs, 'Fullscreen (F)');

    rightGrp.append(ccWrap, spdWrap, btnAspect, btnStats);
    if (btnPip) rightGrp.append(btnPip);
    rightGrp.append(btnFs);

    bar.append(leftGrp, rightGrp);
    hud.append(scrubWrap, bar);

    root.append(video, clickLayer, spinner, subBox, osd, statsBox, upNext, hud);
    portal.innerHTML = '';
    portal.appendChild(root);

    // State
    let showRemaining = !!prefs.remaining;
    let aspectIdx = 0; // 0 fit, 1 fill, 2 scope
    let osdTimer = null;
    let idleTimer = null;
    let clickTimer = null;
    let dragging = false;
    let upNextTimer = null;
    let statsTimer = null;
    let lastSaveTs = 0;
    let destroyed = false;

    // Subtitle tracks: [{ id, label, cues }]
    const subTracks = [];
    let activeSubId = 'off';

    if (Array.isArray(meta.transcript) && meta.transcript.length > 0) {
      subTracks.push({
        id: 'ai_transcript',
        label: 'AI Transcript Captions',
        cues: meta.transcript.map((s) => ({ start: Number(s.start) || 0, end: Number(s.end) || (Number(s.start) + 4), text: String(s.text || '') })),
      });
    }

    function showOsd(text) {
      osd.textContent = text;
      osd.classList.add('show');
      clearTimeout(osdTimer);
      osdTimer = setTimeout(() => osd.classList.remove('show'), 750);
    }

    function closePops() {
      ccPop.classList.remove('open');
      spdPop.classList.remove('open');
    }

    function wakeHud() {
      root.classList.remove('pc-hud-hidden', 'pc-idle');
      clearTimeout(idleTimer);
      if (!video.paused && !dragging && !ccPop.classList.contains('open') && !spdPop.classList.contains('open')) {
        idleTimer = setTimeout(() => {
          if (!video.paused && !dragging && !ccPop.classList.contains('open') && !spdPop.classList.contains('open')) {
            root.classList.add('pc-hud-hidden');
            if (document.fullscreenElement === root) root.classList.add('pc-idle');
          }
        }, 2600);
      }
    }

    function persistProgress(force) {
      const dur = video.duration;
      const cur = video.currentTime;
      if (!isFinite(dur) || dur < 15) return;
      const now = Date.now();
      if (!force && now - lastSaveTs < 3000) return;
      lastSaveTs = now;
      const map = loadJson(PROGRESS_KEY, {});
      if (cur / dur >= 0.94 || cur < 5) {
        delete map[nodeId];
      } else {
        map[nodeId] = { t: Math.floor(cur), dur: Math.floor(dur), updated: now };
        // Keep latest 120 items
        const keys = Object.keys(map);
        if (keys.length > 120) {
          keys.sort((a, b) => (map[a].updated || 0) - (map[b].updated || 0));
          keys.slice(0, keys.length - 120).forEach((k) => delete map[k]);
        }
      }
      saveJson(PROGRESS_KEY, map);
    }

    function savePrefs() {
      saveJson(PREFS_KEY, {
        volume: video.volume,
        muted: video.muted,
        rate: video.playbackRate,
        remaining: showRemaining,
        captionsOn: activeSubId !== 'off',
      });
    }

    function updatePlayBtn() {
      btnPlay.innerHTML = video.paused ? ICONS.play : ICONS.pause;
      wakeHud();
    }

    function updateVolUi() {
      const eff = video.muted ? 0 : video.volume;
      btnMute.innerHTML = eff === 0 ? ICONS.mute : ICONS.vol;
      volSlider.value = String(eff);
    }

    function updateTimeline() {
      const dur = video.duration || 0;
      const cur = video.currentTime || 0;
      const pct = dur > 0 ? Math.max(0, Math.min(100, (cur / dur) * 100)) : 0;
      scrubFill.style.width = pct + '%';
      scrubThumb.style.left = pct + '%';
      if (dur > 0 && video.buffered && video.buffered.length > 0) {
        let bEnd = 0;
        for (let i = 0; i < video.buffered.length; i++) {
          if (video.buffered.start(i) <= cur + 0.5 && video.buffered.end(i) > bEnd) {
            bEnd = video.buffered.end(i);
          }
        }
        scrubBuf.style.width = Math.min(100, (bEnd / dur) * 100) + '%';
      }
      timeEl.textContent = showRemaining && dur > 0
        ? `${fmtTime(cur)} / -${fmtTime(dur - cur)}`
        : `${fmtTime(cur)} / ${fmtTime(dur)}`;

      // Render active subtitle cue
      if (activeSubId !== 'off') {
        const tr = subTracks.find((x) => x.id === activeSubId);
        const cue = tr && tr.cues.find((c) => cur >= c.start && cur <= c.end);
        if (cue && cue.text) {
          subLine.textContent = cue.text;
          subLine.style.display = 'inline-block';
        } else {
          subLine.style.display = 'none';
        }
      } else {
        subLine.style.display = 'none';
      }
    }

    function renderChapterDots() {
      scrubBg.querySelectorAll('.pc-chap-dot').forEach((n) => n.remove());
      const dur = video.duration || 0;
      if (dur <= 0 || !Array.isArray(meta.transcript)) return;
      const segs = meta.transcript;
      const step = Math.max(1, Math.floor(segs.length / 24));
      for (let i = 0; i < segs.length; i += step) {
        const t = Number(segs[i].start) || 0;
        if (t <= 1 || t >= dur - 1) continue;
        const dot = document.createElement('div');
        dot.className = 'pc-chap-dot';
        dot.style.left = ((t / dur) * 100) + '%';
        scrubBg.appendChild(dot);
      }
    }

    function renderCCMenu() {
      ccPop.innerHTML = '';
      const addItem = (id, label) => {
        const it = document.createElement('button');
        it.type = 'button';
        it.className = 'pc-pop-item' + (activeSubId === id ? ' sel' : '');
        it.innerHTML = `<span>${label}</span>${activeSubId === id ? '<span>✓</span>' : ''}`;
        it.onclick = () => {
          activeSubId = id;
          btnCC.classList.toggle('active', id !== 'off');
          savePrefs();
          renderCCMenu();
          updateTimeline();
          closePops();
          showOsd(id === 'off' ? 'Subtitles Off' : `CC: ${label}`);
        };
        ccPop.appendChild(it);
      };
      addItem('off', 'Off');
      subTracks.forEach((tr) => addItem(tr.id, tr.label));
      const sep = document.createElement('div');
      sep.className = 'pc-pop-sep';
      ccPop.appendChild(sep);
      const loadBtn = document.createElement('button');
      loadBtn.type = 'button';
      loadBtn.className = 'pc-pop-item';
      loadBtn.textContent = '+ Load .srt / .vtt…';
      loadBtn.onclick = () => {
        const inp = document.createElement('input');
        inp.type = 'file';
        inp.accept = '.srt,.vtt,text/vtt';
        inp.onchange = () => {
          const f = inp.files && inp.files[0];
          if (!f) return;
          const reader = new FileReader();
          reader.onload = () => {
            const raw = String(reader.result || '');
            const vtt = f.name.toLowerCase().endsWith('.srt') ? srtToVtt(raw) : raw;
            const id = 'local_' + Date.now();
            subTracks.push({ id, label: f.name, cues: parseVttCues(vtt) });
            activeSubId = id;
            btnCC.classList.add('active');
            renderCCMenu();
            updateTimeline();
            closePops();
            showOsd('Loaded ' + f.name);
          };
          reader.readAsText(f);
        };
        inp.click();
      };
      ccPop.appendChild(loadBtn);
    }

    function renderSpeedMenu() {
      spdPop.innerHTML = '';
      [0.5, 0.75, 1, 1.25, 1.5, 1.75, 2].forEach((r) => {
        const it = document.createElement('button');
        it.type = 'button';
        it.className = 'pc-pop-item' + (Math.abs(video.playbackRate - r) < 0.01 ? ' sel' : '');
        it.innerHTML = `<span>${r === 1 ? 'Normal (1×)' : r + '×'}</span>${Math.abs(video.playbackRate - r) < 0.01 ? '<span>✓</span>' : ''}`;
        it.onclick = () => {
          video.playbackRate = r;
          btnSpd.textContent = r + '×';
          savePrefs();
          renderSpeedMenu();
          closePops();
          showOsd(`Speed ${r}×`);
        };
        spdPop.appendChild(it);
      });
    }

    function updateStats() {
      if (!statsBox.classList.contains('show')) return;
      const q = video.getVideoPlaybackQuality ? video.getVideoPlaybackQuality() : null;
      let bufAhead = 0;
      const cur = video.currentTime || 0;
      for (let i = 0; i < video.buffered.length; i++) {
        if (video.buffered.start(i) <= cur + 0.5 && video.buffered.end(i) > cur) {
          bufAhead = Math.max(bufAhead, video.buffered.end(i) - cur);
        }
      }
      const grid = statsBox.querySelector('.pc-stats-grid');
      if (!grid) return;
      const rows = [
        ['Title', title || 'Video'],
        ['Resolution', video.videoWidth ? `${video.videoWidth} × ${video.videoHeight}` : 'Detecting…'],
        ['Format', mime || 'Direct Stream'],
        ['Buffer Ahead', `${bufAhead.toFixed(1)}s`],
        ['Playback Rate', `${video.playbackRate}×`],
        ['Dropped Frames', q ? `${q.droppedVideoFrames} / ${q.totalVideoFrames}` : '0'],
      ];
      grid.innerHTML = rows.map(([k, v]) => `<div class="pc-stats-k">${k}</div><div style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">${v}</div>`).join('');
    }

    // Auto-fetch sibling .srt / .vtt subtitles
    if (Array.isArray(meta.subtitles)) {
      meta.subtitles.forEach((s, idx) => {
        fetch(s.url, { credentials: 'include' })
          .then((r) => (r.ok ? r.text() : ''))
          .then((txt) => {
            if (!txt || destroyed) return;
            const vtt = (s.format === 'srt' || String(s.label || '').toLowerCase().endsWith('.srt')) ? srtToVtt(txt) : txt;
            const cues = parseVttCues(vtt);
            if (!cues.length) return;
            const id = 'sib_' + idx;
            subTracks.unshift({ id, label: s.label || `Track ${idx + 1}`, cues });
            if (prefs.captionsOn && activeSubId === 'off') {
              activeSubId = id;
              btnCC.classList.add('active');
            }
            renderCCMenu();
          })
          .catch(() => {});
      });
    }

    if (prefs.captionsOn && subTracks.length > 0 && activeSubId === 'off') {
      activeSubId = subTracks[0].id;
      btnCC.classList.add('active');
    }
    renderCCMenu();
    renderSpeedMenu();
    updateVolUi();

    function togglePlay() {
      if (video.paused) {
        video.play().catch(() => {});
        showOsd('▶  Play');
      } else {
        video.pause();
        showOsd('⏸  Paused');
        persistProgress(true);
      }
      updatePlayBtn();
    }

    function toggleFullscreen() {
      if (document.fullscreenElement === root) {
        document.exitFullscreen().catch(() => {});
      } else if (root.requestFullscreen) {
        root.requestFullscreen().catch(() => {});
      } else if (video.webkitEnterFullscreen) {
        video.webkitEnterFullscreen();
      }
    }

    function control(cmd, val) {
      wakeHud();
      switch (cmd) {
        case 'toggle_play':
          togglePlay();
          return true;
        case 'seek_abs':
          video.currentTime = Math.max(0, Number(val) || 0);
          video.play().catch(() => {});
          updateTimeline();
          return true;
        case 'seek_delta': {
          const d = Number(val) || 0;
          video.currentTime = Math.max(0, Math.min(video.duration || 1e9, (video.currentTime || 0) + d));
          updateTimeline();
          showOsd(d >= 0 ? `+${Math.round(d)}s ↻` : `↺ ${Math.round(d)}s`);
          return true;
        }
        case 'seek_percent': {
          if (isFinite(video.duration) && video.duration > 0) {
            const p = Math.max(0, Math.min(0.99, Number(val) || 0));
            video.currentTime = video.duration * p;
            updateTimeline();
            showOsd(`${Math.round(p * 100)}% · ${fmtTime(video.currentTime)}`);
          }
          return true;
        }
        case 'frame_step': {
          video.pause();
          video.currentTime = Math.max(0, (video.currentTime || 0) + ((Number(val) || 1) / 30));
          updatePlayBtn();
          updateTimeline();
          showOsd(val >= 0 ? 'Frame +1' : 'Frame -1');
          return true;
        }
        case 'volume_delta': {
          video.muted = false;
          video.volume = Math.max(0, Math.min(1, video.volume + (Number(val) || 0)));
          updateVolUi();
          savePrefs();
          showOsd(`🔊 ${Math.round(video.volume * 100)}%`);
          return true;
        }
        case 'toggle_mute': {
          video.muted = !video.muted;
          updateVolUi();
          savePrefs();
          showOsd(video.muted ? '🔇 Muted' : `🔊 ${Math.round(video.volume * 100)}%`);
          return true;
        }
        case 'rate_delta': {
          const nr = Math.max(0.25, Math.min(3.0, Math.round((video.playbackRate + (Number(val) || 0)) * 4) / 4));
          video.playbackRate = nr;
          btnSpd.textContent = nr + '×';
          renderSpeedMenu();
          savePrefs();
          showOsd(`Speed ${nr}×`);
          return true;
        }
        case 'toggle_fullscreen':
          toggleFullscreen();
          return true;
        case 'toggle_pip':
          if (document.pictureInPictureElement) {
            document.exitPictureInPicture().catch(() => {});
          } else if (video.requestPictureInPicture) {
            video.requestPictureInPicture().catch(() => {});
          }
          return true;
        case 'toggle_captions':
          if (activeSubId !== 'off') {
            activeSubId = 'off';
            btnCC.classList.remove('active');
            showOsd('Subtitles Off');
          } else if (subTracks.length > 0) {
            activeSubId = subTracks[0].id;
            btnCC.classList.add('active');
            showOsd(`CC: ${subTracks[0].label}`);
          } else {
            showOsd('No subtitle tracks (click CC to load .srt)');
          }
          savePrefs();
          renderCCMenu();
          updateTimeline();
          return true;
        case 'toggle_stats':
          statsBox.classList.toggle('show');
          btnStats.classList.toggle('active', statsBox.classList.contains('show'));
          updateStats();
          return true;
      }
      return false;
    }

    // Wire clicks & gestures (click anywhere = play/pause, dblclick = fullscreen)
    clickLayer.addEventListener('click', () => {
      closePops();
      clearTimeout(clickTimer);
      clickTimer = setTimeout(() => {
        togglePlay();
      }, 175);
    });
    clickLayer.addEventListener('dblclick', () => {
      clearTimeout(clickTimer);
      toggleFullscreen();
    });
    root.addEventListener('mousemove', wakeHud);
    root.addEventListener('mouseleave', () => {
      if (!video.paused && !dragging) root.classList.add('pc-hud-hidden');
    });
    root.addEventListener('wheel', (e) => {
      e.preventDefault();
      const delta = e.deltaY < 0 ? 0.05 : -0.05;
      control('volume_delta', delta);
    }, { passive: false });

    // Scrubbing
    function scrubToClientX(clientX) {
      const r = scrubBg.getBoundingClientRect();
      const frac = Math.max(0, Math.min(1, (clientX - r.left) / Math.max(1, r.width)));
      const dur = video.duration || 0;
      if (dur > 0) {
        video.currentTime = frac * dur;
        updateTimeline();
      }
      scrubTip.textContent = fmtTime(frac * dur);
      scrubTip.style.left = (frac * 100) + '%';
    }
    scrubWrap.addEventListener('pointerdown', (e) => {
      e.preventDefault();
      dragging = true;
      scrubWrap.classList.add('dragging');
      scrubWrap.setPointerCapture && scrubWrap.setPointerCapture(e.pointerId);
      scrubToClientX(e.clientX);
    });
    scrubWrap.addEventListener('pointermove', (e) => {
      const r = scrubBg.getBoundingClientRect();
      const frac = Math.max(0, Math.min(1, (e.clientX - r.left) / Math.max(1, r.width)));
      scrubTip.textContent = fmtTime(frac * (video.duration || 0));
      scrubTip.style.left = (frac * 100) + '%';
      if (dragging) scrubToClientX(e.clientX);
    });
    const endDrag = () => {
      if (!dragging) return;
      dragging = false;
      scrubWrap.classList.remove('dragging');
      persistProgress(true);
      wakeHud();
    };
    scrubWrap.addEventListener('pointerup', endDrag);
    scrubWrap.addEventListener('pointercancel', endDrag);

    // Button listeners
    btnPlay.onclick = () => { closePops(); togglePlay(); };
    btnRew.onclick = () => control('seek_delta', -10);
    btnFwd.onclick = () => control('seek_delta', 10);
    if (btnPrev) btnPrev.onclick = () => window.__pockPlayerAction && window.__pockPlayerAction('prev');
    if (btnNext) btnNext.onclick = () => window.__pockPlayerAction && window.__pockPlayerAction('next');
    btnMute.onclick = () => control('toggle_mute', 0);
    volSlider.oninput = () => {
      video.muted = false;
      video.volume = parseFloat(volSlider.value);
      updateVolUi();
      savePrefs();
    };
    timeEl.onclick = () => { showRemaining = !showRemaining; savePrefs(); updateTimeline(); };
    btnCC.onclick = (e) => { e.stopPropagation(); spdPop.classList.remove('open'); ccPop.classList.toggle('open'); wakeHud(); };
    btnSpd.onclick = (e) => { e.stopPropagation(); ccPop.classList.remove('open'); spdPop.classList.toggle('open'); wakeHud(); };
    btnAspect.onclick = () => {
      aspectIdx = (aspectIdx + 1) % 3;
      video.classList.remove('pc-fill', 'pc-scope');
      if (aspectIdx === 1) video.classList.add('pc-fill');
      if (aspectIdx === 2) video.classList.add('pc-scope');
      showOsd(['Aspect: Fit', 'Aspect: Fill (Crop)', 'Aspect: Cinema 2.35:1'][aspectIdx]);
    };
    btnStats.onclick = () => control('toggle_stats', 0);
    if (btnPip) btnPip.onclick = () => control('toggle_pip', 0);
    btnFs.onclick = () => toggleFullscreen();

    // Video lifecycle events
    video.addEventListener('play', updatePlayBtn);
    video.addEventListener('pause', () => { updatePlayBtn(); persistProgress(true); });
    video.addEventListener('waiting', () => spinner.classList.add('show'));
    video.addEventListener('playing', () => spinner.classList.remove('show'));
    video.addEventListener('canplay', () => spinner.classList.remove('show'));
    video.addEventListener('timeupdate', () => { updateTimeline(); persistProgress(false); });
    video.addEventListener('progress', updateTimeline);
    video.addEventListener('loadedmetadata', () => {
      renderChapterDots();
      updateTimeline();
      updateStats();
      // Plex Continue Watching Auto-Resume!
      const saved = progressMap[nodeId];
      if (saved && saved.t > 8 && isFinite(video.duration) && saved.t < video.duration * 0.94) {
        video.currentTime = saved.t;
        const pill = document.createElement('div');
        pill.className = 'pc-resume';
        pill.innerHTML = `<span>Resumed from <b>${fmtTime(saved.t)}</b></span><button type="button">Start Over</button>`;
        pill.querySelector('button').onclick = () => {
          video.currentTime = 0;
          video.play().catch(() => {});
          pill.remove();
          showOsd('Started from beginning');
        };
        root.appendChild(pill);
        setTimeout(() => pill.remove(), 6500);
      }
    });

    // Up Next Auto-Play overlay on ended
    const upPlayBtn = upNext.querySelector('.pc-upnext-play');
    const upCancelBtn = upNext.querySelector('.pc-upnext-cancel');
    upPlayBtn.onclick = () => {
      clearInterval(upNextTimer);
      upNext.classList.remove('show');
      window.__pockPlayerAction && window.__pockPlayerAction('next');
    };
    upCancelBtn.onclick = () => {
      clearInterval(upNextTimer);
      upNext.classList.remove('show');
    };
    video.addEventListener('ended', () => {
      persistProgress(true);
      updatePlayBtn();
      if (meta.has_next && window.__pockPlayerAction) {
        let secs = 5;
        const tEl = upNext.querySelector('.pc-upnext-title');
        const lEl = upNext.querySelector('.pc-upnext-lbl');
        tEl.textContent = meta.next_title || 'Next video';
        lEl.textContent = `Up Next · Playing in ${secs}s`;
        upNext.classList.add('show');
        clearInterval(upNextTimer);
        upNextTimer = setInterval(() => {
          secs--;
          if (secs <= 0) {
            clearInterval(upNextTimer);
            upNext.classList.remove('show');
            window.__pockPlayerAction('next');
          } else {
            lEl.textContent = `Up Next · Playing in ${secs}s`;
          }
        }, 1000);
      }
    });

    const onFsChange = () => {
      btnFs.innerHTML = document.fullscreenElement === root ? ICONS.fsExit : ICONS.fs;
      wakeHud();
    };
    document.addEventListener('fullscreenchange', onFsChange);

    // Document-level capture keyboard handler so Space/arrows/etc. ALWAYS work even if canvas has focus!
    const onKeyDown = (e) => {
      if (destroyed) return;
      const tag = (e.target && e.target.tagName || '').toLowerCase();
      if (tag === 'input' || tag === 'textarea' || (e.target && e.target.isContentEditable)) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      let handled = false;
      const k = e.key;
      if (k === ' ' || k === 'k' || k === 'K') handled = control('toggle_play', 0);
      else if (k === 'ArrowLeft' && !e.shiftKey) handled = control('seek_delta', -5);
      else if (k === 'ArrowRight' && !e.shiftKey) handled = control('seek_delta', 5);
      else if (k === 'j' || k === 'J') handled = control('seek_delta', -10);
      else if (k === 'l' || k === 'L') handled = control('seek_delta', 10);
      else if (k === 'ArrowUp') handled = control('volume_delta', 0.05);
      else if (k === 'ArrowDown') handled = control('volume_delta', -0.05);
      else if (k === 'm' || k === 'M') handled = control('toggle_mute', 0);
      else if (k === 'f' || k === 'F') handled = control('toggle_fullscreen', 0);
      else if (k === 'p' || k === 'P') {
        if (e.shiftKey && meta.has_prev && window.__pockPlayerAction) { window.__pockPlayerAction('prev'); handled = true; }
        else if (!e.shiftKey) handled = control('toggle_pip', 0);
      } else if ((k === 'N' || (k === 'n' && e.shiftKey)) && meta.has_next && window.__pockPlayerAction) {
        window.__pockPlayerAction('next'); handled = true;
      } else if (k === 'c' || k === 'C') handled = control('toggle_captions', 0);
      else if (k === 'i' || k === 'I') handled = control('toggle_stats', 0);
      else if (k === '[' || k === '<') handled = control('rate_delta', -0.25);
      else if (k === ']' || k === '>') handled = control('rate_delta', 0.25);
      else if (k === ',') handled = control('frame_step', -1);
      else if (k === '.') handled = control('frame_step', 1);
      else if (k >= '0' && k <= '9') handled = control('seek_percent', parseInt(k, 10) / 10);
      if (handled) {
        e.preventDefault();
        e.stopImmediatePropagation();
      }
    };
    window.addEventListener('keydown', onKeyDown, true);

    statsTimer = setInterval(updateStats, 1000);
    wakeHud();
    setTimeout(() => { try { root.focus({ preventScroll: true }); } catch {} }, 30);

    activeController = {
      control,
      destroy() {
        destroyed = true;
        persistProgress(true);
        clearTimeout(osdTimer);
        clearTimeout(idleTimer);
        clearTimeout(clickTimer);
        clearInterval(upNextTimer);
        clearInterval(statsTimer);
        document.removeEventListener('fullscreenchange', onFsChange);
        window.removeEventListener('keydown', onKeyDown, true);
        try { video.pause(); video.removeAttribute('src'); video.load(); } catch {}
      },
    };
  };
})();
