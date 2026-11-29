(() => {
  const CHUNK_SIZE = 64 * 1024;
  const ICE_SERVERS = [{ urls: ['stun:stun.l.google.com:19302', 'stun:stun.cloudflare.com:3478'] }];

  function detectBrowserInfo() {
    const ua = navigator.userAgent || '';
    let os = 'Desktop';
    if (/iPhone/i.test(ua)) os = 'iPhone';
    else if (/iPad/i.test(ua) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)) os = 'iPad';
    else if (/Android/i.test(ua)) os = 'Android';
    else if (/Mac OS X|Macintosh/i.test(ua)) os = 'Mac';
    else if (/Windows/i.test(ua)) os = 'Windows';
    else if (/Linux/i.test(ua)) os = 'Linux';

    let browser = 'Browser';
    if (/Edg\//i.test(ua)) browser = 'Edge';
    else if (/Firefox|FxiOS/i.test(ua)) browser = 'Firefox';
    else if (/Chrome|CriOS/i.test(ua)) browser = 'Chrome';
    else if (/Safari/i.test(ua)) browser = 'Safari';

    return { os, browser, name: `${os} · ${browser}` };
  }

  function getOrCreateDeviceId() {
    try {
      let id = sessionStorage.getItem('pock_nearby_dev_id');
      if (!id) {
        const arr = new Uint8Array(8);
        crypto.getRandomValues(arr);
        id = 'web-' + Array.from(arr).map(b => b.toString(16).padStart(2, '0')).join('');
        sessionStorage.setItem('pock_nearby_dev_id', id);
      }
      return id;
    } catch (_) {
      return 'web-' + Math.random().toString(16).slice(2, 14);
    }
  }

  const devInfo = detectBrowserInfo();
  const selfDeviceId = getOrCreateDeviceId();

  const state = {
    active: false,
    role: '',
    code: '',
    session_id: '',
    file_name: '',
    file_size: 0,
    bytes_done: 0,
    speed_mbps: 0,
    status: 'idle',
    pq_cipher: 'X-Wing (ML-KEM-768 + X25519) · XChaCha20-Poly1305',
    transport: '',
    verified: false,
    error: '',
    has_saved_blob: false,
  };

  const nearbyState = {
    self_id: selfDeviceId,
    self_name: devInfo.name,
    peers: [],
    offers: [],
  };

  let heartbeatTimer = null;
  let hbCfg = { apiBase: '', bearerToken: '' };

  function setState(patch) {
    Object.assign(state, patch);
  }

  async function sha256Hex(bytes) {
    const dig = await crypto.subtle.digest('SHA-256', bytes);
    return Array.from(new Uint8Array(dig)).map(b => b.toString(16).padStart(2, '0')).join('');
  }

  function waitIceGather(pc, timeoutMs = 2000) {
    return new Promise((resolve) => {
      if (pc.iceGatheringState === 'complete') return resolve();
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        pc.removeEventListener('icegatheringstatechange', onState);
        resolve();
      };
      const onState = () => { if (pc.iceGatheringState === 'complete') finish(); };
      pc.addEventListener('icegatheringstatechange', onState);
      setTimeout(finish, timeoutMs);
    });
  }

  async function detectTransportRoute(pc) {
    try {
      const stats = await pc.getStats();
      let pair = null;
      const cands = new Map();
      stats.forEach((s) => {
        if (s.type === 'local-candidate' || s.type === 'remote-candidate') cands.set(s.id, s);
        if (s.type === 'candidate-pair' && (s.selected || s.state === 'succeeded')) pair = s;
      });
      if (pair) {
        const lc = cands.get(pair.localCandidateId);
        const rc = cands.get(pair.remoteCandidateId);
        if (lc && rc && lc.candidateType === 'host' && rc.candidateType === 'host') {
          setState({ transport: 'Direct Wi-Fi LAN' });
          return;
        }
        setState({ transport: 'Direct WebRTC P2P' });
      }
    } catch (_) {}
  }

  function authHeaders(bearerToken) {
    const h = { 'Content-Type': 'application/json', 'X-Drive-Request': '1' };
    if (bearerToken) h['Authorization'] = 'Bearer ' + bearerToken;
    return h;
  }

  async function apiReq(base, path, method, bearerToken, body) {
    const url = (base || '') + path;
    const opts = {
      method,
      headers: authHeaders(bearerToken),
      credentials: bearerToken ? 'omit' : 'include',
    };
    if (body !== undefined) opts.body = JSON.stringify(body);
    const resp = await fetch(url, opts);
    const text = await resp.text();
    let json = {};
    try { json = text ? JSON.parse(text) : {}; } catch {}
    if (!resp.ok) throw new Error(json.message || json.error || ('HTTP ' + resp.status));
    return json;
  }

  let localRelayKem = null;
  function ensureLocalRelayKem() {
    if (!localRelayKem && window.__POCK_PQ__ && window.__POCK_PQ__.generateKem) {
      try { localRelayKem = JSON.parse(window.__POCK_PQ__.generateKem()); } catch (_) {}
    }
    return localRelayKem;
  }

  async function pollNearbyOnce() {
    try {
      const kem = ensureLocalRelayKem();
      const res = await apiReq(hbCfg.apiBase, '/api/v1/p2p/nearby/heartbeat', 'POST', hbCfg.bearerToken, {
        device_id: selfDeviceId,
        kind: 'web',
        name: devInfo.name,
        os: devInfo.os,
        browser: devInfo.browser,
        kem_pub_b64: (kem && kem.kem_pub_b64) || '',
      });
      nearbyState.peers = res.peers || [];
      nearbyState.offers = res.offers || [];
    } catch (_) {}
  }

  async function sendFileViaPQRelay(file, apiBase, bearerToken, targetPeer) {
    if (!window.__POCK_PQ__) throw new Error('PQ WASM crypto not loaded yet');
    if (!targetPeer || !targetPeer.kem_pub_b64) throw new Error('Target device PQ key missing');
    const arr = new Uint8Array(8);
    crypto.getRandomValues(arr);
    const sessionId = 'rly-' + Array.from(arr).map(b => b.toString(16).padStart(2, '0')).join('');
    setState({
      active: true, role: 'sender', code: '', session_id: sessionId,
      file_name: file.name, file_size: file.size, bytes_done: 0, speed_mbps: 0,
      status: 'pq_encrypting', transport: 'E2E PQ Wi-Fi Bridge', verified: false, error: '', has_saved_blob: false,
    });

    const initRes = JSON.parse(window.__POCK_PQ__.initiate(targetPeer.kem_pub_b64, sessionId));
    const sessionKeyB64 = initRes.key_b64;
    const raw = new Uint8Array(await file.arrayBuffer());
    const RELAY_CHUNK = 256 * 1024;
    const totalChunks = Math.max(1, Math.ceil(raw.length / RELAY_CHUNK));
    const framedParts = [];
    for (let idx = 0; idx < totalChunks; idx++) {
      const start = idx * RELAY_CHUNK;
      const slice = raw.subarray(start, Math.min(raw.length, start + RELAY_CHUNK));
      const isFinal = idx === totalChunks - 1;
      const ct = window.__POCK_PQ__.sealChunk(sessionKeyB64, sessionId, idx, isFinal, slice);
      const hdr = new Uint8Array(5);
      new DataView(hdr.buffer).setUint32(0, ct.length, false);
      hdr[4] = isFinal ? 1 : 0;
      framedParts.push(hdr, ct);
    }
    const encBlob = new Blob(framedParts, { type: 'application/octet-stream' });

    setState({ status: 'streaming' });
    const t0 = performance.now();
    await new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open('PUT', (apiBase || '') + '/api/v1/p2p/relay/' + encodeURIComponent(sessionId));
      xhr.withCredentials = !bearerToken;
      xhr.setRequestHeader('X-Drive-Request', '1');
      if (bearerToken) xhr.setRequestHeader('Authorization', 'Bearer ' + bearerToken);
      xhr.upload.onprogress = (e) => {
        if (e.lengthComputable) {
          const dt = Math.max(0.01, (performance.now() - t0) / 1000);
          setState({
            bytes_done: Math.min(file.size, Math.round((e.loaded / Math.max(1, e.total)) * file.size)),
            speed_mbps: +(e.loaded / (1024 * 1024) / dt).toFixed(2),
          });
        }
      };
      xhr.onload = () => (xhr.status >= 200 && xhr.status < 300) ? resolve() : reject(new Error('Relay HTTP ' + xhr.status));
      xhr.onerror = () => reject(new Error('Relay upload network error'));
      xhr.send(encBlob);
    });

    await apiReq(apiBase, '/api/v1/p2p/nearby/offer', 'POST', bearerToken, {
      mode: 'relay',
      from_device_id: selfDeviceId,
      from_name: devInfo.name,
      to_device_id: targetPeer.device_id,
      code: sessionId,
      session_id: sessionId,
      kem_ct_b64: initRes.kem_ct_b64,
      file_name: file.name,
      file_size: file.size,
    });
    setState({ status: 'completed', bytes_done: file.size, verified: true });
  }

  async function receiveViaPQRelay(sessionId, kemCtB64, fileName, fileSize, apiBase, bearerToken) {
    if (!window.__POCK_PQ__) throw new Error('PQ WASM crypto not loaded yet');
    const kem = ensureLocalRelayKem();
    if (!kem || !kem.kem_sec_b64) throw new Error('Local PQ key not ready');
    setState({
      active: true, role: 'receiver', code: '', session_id: sessionId,
      file_name: fileName || 'pock-file', file_size: fileSize || 0, bytes_done: 0, speed_mbps: 0,
      status: 'streaming', transport: 'E2E PQ Wi-Fi Bridge', verified: false, error: '', has_saved_blob: false,
    });

    const sessionKeyB64 = window.__POCK_PQ__.accept(kem.kem_sec_b64, kemCtB64, sessionId);
    const t0 = performance.now();
    const resp = await fetch((apiBase || '') + '/api/v1/p2p/relay/' + encodeURIComponent(sessionId), {
      method: 'GET',
      headers: { 'X-Drive-Request': '1', ...(bearerToken ? { 'Authorization': 'Bearer ' + bearerToken } : {}) },
      credentials: bearerToken ? 'omit' : 'include',
    });
    if (!resp.ok) throw new Error('Relay download HTTP ' + resp.status);
    const encBuf = new Uint8Array(await resp.arrayBuffer());
    const dv = new DataView(encBuf.buffer, encBuf.byteOffset, encBuf.byteLength);
    let off = 0;
    let idx = 0;
    const plainParts = [];
    let totalPlain = 0;
    while (off + 5 <= encBuf.length) {
      const ctLen = dv.getUint32(off, false);
      const isFinal = encBuf[off + 4] === 1;
      off += 5;
      if (off + ctLen > encBuf.length) throw new Error('Truncated PQ relay frame');
      const ct = encBuf.subarray(off, off + ctLen);
      off += ctLen;
      const plain = window.__POCK_PQ__.openChunk(sessionKeyB64, sessionId, idx, isFinal, ct);
      plainParts.push(plain);
      totalPlain += plain.length;
      idx++;
      if (isFinal) break;
    }
    const dt = Math.max(0.01, (performance.now() - t0) / 1000);
    const blob = new Blob(plainParts, { type: 'application/octet-stream' });
    window.__POCK_P2P_LAST_RECEIVED__ = { name: fileName || 'pock-file', size: totalPlain, verified: true, blob };
    if (!window.__POCK_P2P_NO_AUTO_DOWNLOAD__) {
      triggerBlobDownload(blob, fileName || 'pock-file');
    }
    setState({
      bytes_done: totalPlain,
      file_size: totalPlain,
      speed_mbps: +(totalPlain / (1024 * 1024) / dt).toFixed(2),
      status: 'completed',
      verified: true,
      has_saved_blob: true,
    });
  }

  function startNearbyHeartbeat(apiBase, bearerToken) {
    hbCfg = { apiBase: apiBase || '', bearerToken: bearerToken || '' };
    if (heartbeatTimer) return;
    pollNearbyOnce();
    heartbeatTimer = setInterval(pollNearbyOnce, 2500);
  }

  async function dismissNearbyOffer(offerId) {
    nearbyState.offers = nearbyState.offers.filter(o => o.offer_id !== offerId);
    try {
      await apiReq(hbCfg.apiBase, '/api/v1/p2p/nearby/dismiss', 'POST', hbCfg.bearerToken, {
        offer_id: offerId,
        device_id: selfDeviceId,
      });
    } catch (_) {}
  }

  async function startSend(file, apiBase, bearerToken, senderCertJson, kemSecB64, targetDeviceId) {
    if (!window.__POCK_PQ__) throw new Error('PQ WASM crypto not loaded yet');
    let senderCert = null;
    try { if (senderCertJson) senderCert = JSON.parse(senderCertJson); } catch {}
    setState({
      active: true, role: 'sender', code: '', session_id: '',
      file_name: file.name, file_size: file.size, bytes_done: 0, speed_mbps: 0,
      status: 'creating_offer', transport: '', verified: false, error: '', has_saved_blob: false,
    });

    const pc = new RTCPeerConnection({ iceServers: ICE_SERVERS });
    const dc = pc.createDataChannel('pock-pq-p2p', { ordered: true });
    dc.binaryType = 'arraybuffer';
    dc.bufferedAmountLowThreshold = 512 * 1024;

    const offer = await pc.createOffer();
    await pc.setLocalDescription(offer);
    await waitIceGather(pc, 1500);

    const sess = await apiReq(apiBase, '/api/v1/p2p/sessions', 'POST', bearerToken, {
      file_name: file.name,
      file_size: file.size,
      sender_cert: senderCert,
      offer_sdp: pc.localDescription.sdp,
    });
    setState({ code: sess.code, session_id: sess.id, status: targetDeviceId ? 'ringing_peer' : 'waiting_peer' });

    // If sending to a discovered Same-Wi-Fi browser, ring it immediately (zero code typing!)
    if (targetDeviceId) {
      try {
        await apiReq(apiBase, '/api/v1/p2p/nearby/offer', 'POST', bearerToken, {
          from_device_id: selfDeviceId,
          from_name: devInfo.name,
          to_device_id: targetDeviceId,
          code: sess.code,
          file_name: file.name,
          file_size: file.size,
        });
      } catch (e) {
        console.warn('Nearby offer ring failed (code still works):', e);
      }
    }

    // Poll signaling for receiver answer + X-Wing KEM ciphertext (the
    // session route answers only the sender, and isn't the rate-limited
    // public join route)
    let answered = null;
    for (let i = 0; i < 300; i++) {
      const cur = await apiReq(apiBase, '/api/v1/p2p/sessions/' + encodeURIComponent(sess.id), 'GET', bearerToken);
      if (cur.answer_sdp && cur.kem_ciphertext) {
        answered = cur;
        break;
      }
      await new Promise(r => setTimeout(r, 350));
    }
    if (!answered) {
      pc.close();
      setState({ status: 'failed', error: 'Timed out waiting for receiver' });
      throw new Error('Timed out waiting for receiver');
    }

    setState({ status: 'pq_handshake' });
    const sessionKeyB64 = window.__POCK_PQ__.accept(kemSecB64, answered.kem_ciphertext, sess.id);

    const openPromise = new Promise((resolve, reject) => {
      if (dc.readyState === 'open') return resolve();
      dc.onopen = resolve;
      dc.onerror = (e) => reject(new Error('DataChannel error: ' + String(e)));
    });
    await pc.setRemoteDescription({ type: 'answer', sdp: answered.answer_sdp });
    await openPromise;
    detectTransportRoute(pc);

    setState({ status: 'streaming' });
    const allBytes = new Uint8Array(await file.arrayBuffer());
    const digest = await sha256Hex(allBytes);
    const totalChunks = Math.max(1, Math.ceil(allBytes.length / CHUNK_SIZE));
    dc.send(JSON.stringify({ type: 'meta', name: file.name, size: allBytes.length, chunks: totalChunks, sha256: digest }));

    const t0 = performance.now();
    for (let seq = 0; seq < totalChunks; seq++) {
      if (dc.bufferedAmount > 1536 * 1024) {
        await new Promise(res => { dc.onbufferedamountlow = res; });
      }
      const start = seq * CHUNK_SIZE;
      const slice = allBytes.subarray(start, Math.min(allBytes.length, start + CHUNK_SIZE));
      const isFinal = seq === totalChunks - 1;
      const ct = window.__POCK_PQ__.sealChunk(sessionKeyB64, sess.id, seq, isFinal, slice);
      const frame = new Uint8Array(5 + ct.length);
      new DataView(frame.buffer).setUint32(0, seq, false);
      frame[4] = isFinal ? 1 : 0;
      frame.set(ct, 5);
      dc.send(frame);
      const done = Math.min(allBytes.length, start + slice.length);
      const elapsed = Math.max(0.001, (performance.now() - t0) / 1000);
      setState({
        bytes_done: done,
        speed_mbps: +(done / (1024 * 1024) / elapsed).toFixed(2),
      });
    }
    dc.send(JSON.stringify({ type: 'done', sha256: digest }));
    setState({ status: 'completed', verified: true, bytes_done: allBytes.length });
    setTimeout(() => pc.close(), 1500);
    return { code: sess.code, bytes: allBytes.length, sha256: digest };
  }

  function triggerBlobDownload(blob, fileName) {
    const a = document.createElement('a');
    const url = URL.createObjectURL(blob);
    a.href = url;
    a.download = fileName;
    a.rel = 'noopener';
    document.body.appendChild(a);
    a.click();
    setTimeout(() => { URL.revokeObjectURL(url); a.remove(); }, 10000);
  }

  function saveLastReceived() {
    const last = window.__POCK_P2P_LAST_RECEIVED__;
    if (last && last.blob) {
      triggerBlobDownload(last.blob, last.name || 'pock-file');
    }
  }

  async function startReceive(code, apiBase, bearerToken, receiverCertJson) {
    if (!window.__POCK_PQ__) throw new Error('PQ WASM crypto not loaded yet');
    let receiverCert = null;
    try { if (receiverCertJson) receiverCert = JSON.parse(receiverCertJson); } catch {}
    const cleanCode = (code || '').trim().toUpperCase();
    setState({
      active: true, role: 'receiver', code: cleanCode, session_id: '',
      file_name: '', file_size: 0, bytes_done: 0, speed_mbps: 0,
      status: 'joining', transport: '', verified: false, error: '', has_saved_blob: false,
    });

    const sess = await apiReq(apiBase, '/api/v1/p2p/join/' + encodeURIComponent(cleanCode), 'GET', bearerToken);
    if (!sess.offer_sdp || !sess.sender_cert || !sess.sender_cert.device_kem_pubkey) {
      throw new Error('Sender offer or X-Wing KEM pubkey missing');
    }
    setState({ session_id: sess.id, file_name: sess.file_name, file_size: sess.file_size, status: 'pq_handshake' });

    const initRes = JSON.parse(window.__POCK_PQ__.initiate(sess.sender_cert.device_kem_pubkey, sess.id));
    const sessionKeyB64 = initRes.key_b64;

    const pc = new RTCPeerConnection({ iceServers: ICE_SERVERS });
    const receivedChunks = [];
    let meta = null;
    let receivedBytes = 0;
    const t0 = performance.now();

    const transferDone = new Promise((resolve, reject) => {
      pc.ondatachannel = (ev) => {
        detectTransportRoute(pc);
        const dc = ev.channel;
        dc.binaryType = 'arraybuffer';
        dc.onmessage = async (msg) => {
          try {
            if (typeof msg.data === 'string') {
              const ctl = JSON.parse(msg.data);
              if (ctl.type === 'meta') {
                meta = ctl;
                setState({ file_name: ctl.name, file_size: ctl.size, status: 'streaming' });
              } else if (ctl.type === 'done') {
                const totalLen = receivedChunks.reduce((a, b) => a + b.length, 0);
                const full = new Uint8Array(totalLen);
                let off = 0;
                for (const c of receivedChunks) { full.set(c, off); off += c.length; }
                const actualHash = await sha256Hex(full);
                if (meta && meta.sha256 && actualHash !== meta.sha256) {
                  throw new Error('SHA-256 mismatch after PQ decryption');
                }
                const blob = new Blob([full], { type: 'application/octet-stream' });
                const fileName = (meta && meta.name) || sess.file_name || 'pock-p2p-file';
                window.__POCK_P2P_LAST_RECEIVED__ = {
                  name: fileName, size: full.length, sha256: actualHash, verified: true, blob,
                };
                if (!window.__POCK_P2P_NO_AUTO_DOWNLOAD__) {
                  triggerBlobDownload(blob, fileName);
                }
                setState({ bytes_done: full.length, status: 'completed', verified: true, has_saved_blob: true });
                setTimeout(() => pc.close(), 1000);
                resolve(window.__POCK_P2P_LAST_RECEIVED__);
              }
            } else {
              const frame = new Uint8Array(msg.data);
              const seq = new DataView(frame.buffer, frame.byteOffset, frame.byteLength).getUint32(0, false);
              const isFinal = frame[4] === 1;
              const ct = frame.subarray(5);
              const plain = window.__POCK_PQ__.openChunk(sessionKeyB64, sess.id, seq, isFinal, ct);
              receivedChunks[seq] = plain;
              receivedBytes += plain.length;
              const elapsed = Math.max(0.001, (performance.now() - t0) / 1000);
              setState({
                bytes_done: receivedBytes,
                speed_mbps: +(receivedBytes / (1024 * 1024) / elapsed).toFixed(2),
              });
            }
          } catch (err) {
            setState({ status: 'failed', error: String(err) });
            reject(err);
          }
        };
      };
    });

    await pc.setRemoteDescription({ type: 'offer', sdp: sess.offer_sdp });
    const answer = await pc.createAnswer();
    await pc.setLocalDescription(answer);
    await waitIceGather(pc, 1500);

    await apiReq(apiBase, '/api/v1/p2p/join/' + encodeURIComponent(cleanCode) + '/signal', 'POST', bearerToken, {
      answer_sdp: pc.localDescription.sdp,
      kem_ciphertext: initRes.kem_ct_b64,
      receiver_cert: receiverCert,
      status: 'connected',
    });

    return await transferDone;
  }

  function pickAndSend(apiBase, bearerToken, senderCertJson, kemSecB64, targetDeviceId) {
    const inp = document.createElement('input');
    inp.type = 'file';
    inp.style.display = 'none';
    document.body.appendChild(inp);
    inp.addEventListener('change', () => {
      const f = inp.files && inp.files[0];
      inp.remove();
      if (f) {
        const targetPeer = targetDeviceId ? (nearbyState.peers || []).find(p => p.device_id === targetDeviceId) : null;
        const job = (targetPeer && targetPeer.kind === 'desktop' && targetPeer.kem_pub_b64)
          ? sendFileViaPQRelay(f, apiBase, bearerToken, targetPeer)
          : startSend(f, apiBase, bearerToken, senderCertJson, kemSecB64, targetDeviceId || '');
        job.catch(err => {
          setState({ status: 'failed', error: String(err) });
          console.error('P2P send failed:', err);
        });
      }
    });
    inp.click();
  }

  function clearState() {
    setState({ active: false, status: 'idle', error: '', code: '', transport: '', has_saved_blob: false });
  }

  window.__POCK_P2P__ = {
    startSend,
    startReceive,
    receiveViaPQRelay,
    pickAndSend,
    saveLastReceived,
    clearState,
    startNearbyHeartbeat,
    dismissNearbyOffer,
    getState: () => JSON.stringify(state),
    getNearby: () => JSON.stringify(nearbyState),
  };
})();
