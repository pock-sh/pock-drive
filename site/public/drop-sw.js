// Pock Drop Streaming Service Worker (/drop-sw.js)
// Intercepts /drop/stream/<streamId>/<filename> and serves HTTP 206 Partial Content
// byte-ranges decrypted on-demand over E2EE P2P WebSockets in the controlling /drop tab.
// Zero file bytes ever touch disk; enables instant seekable <video>/<audio>/PDF playback!

const streams = new Map();
let nextReqId = 1;

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (ev) => ev.waitUntil(self.clients.claim()));

self.addEventListener('message', (ev) => {
  const msg = ev.data || {};
  if (msg.type === 'register_stream' && msg.streamId && ev.ports && ev.ports[0]) {
    const port = ev.ports[0];
    const pending = new Map();
    port.onmessage = (pe) => {
      const d = pe.data || {};
      const p = pending.get(d.reqId);
      if (!p) return;
      pending.delete(d.reqId);
      if (d.error) p.reject(new Error(d.error));
      else p.resolve(new Uint8Array(d.bytes));
    };
    port.start();
    streams.set(msg.streamId, {
      fileName: msg.fileName || 'stream.bin',
      fileSize: Number(msg.fileSize) || 0,
      mimeType: msg.mimeType || 'application/octet-stream',
      port,
      pending,
    });
    if (ev.source) ev.source.postMessage({ type: 'stream_registered', streamId: msg.streamId });
  } else if (msg.type === 'unregister_stream' && msg.streamId) {
    const s = streams.get(msg.streamId);
    if (s) {
      for (const [, p] of s.pending) p.reject(new Error('stream closed'));
      s.pending.clear();
      try { s.port.close(); } catch {}
      streams.delete(msg.streamId);
    }
  }
});

function requestRange(stream, start, end) {
  return new Promise((resolve, reject) => {
    const reqId = nextReqId++;
    const timer = setTimeout(() => {
      stream.pending.delete(reqId);
      reject(new Error('P2P range request timed out'));
    }, 30000);
    stream.pending.set(reqId, {
      resolve: (bytes) => { clearTimeout(timer); resolve(bytes); },
      reject: (err) => { clearTimeout(timer); reject(err); },
    });
    stream.port.postMessage({ type: 'range_req', reqId, start, end });
  });
}

self.addEventListener('fetch', (ev) => {
  const url = new URL(ev.request.url);
  const m = url.pathname.match(/^\/drop\/stream\/([^/]+)\//);
  if (!m) return;

  const streamId = decodeURIComponent(m[1]);
  const stream = streams.get(streamId);
  if (!stream || stream.fileSize <= 0) {
    ev.respondWith(new Response('P2P stream not found or closed', { status: 404 }));
    return;
  }

  ev.respondWith((async () => {
    const total = stream.fileSize;
    const rangeHdr = ev.request.headers.get('Range');

    if (rangeHdr) {
      const rm = /bytes=(\d*)-(\d*)/.exec(rangeHdr);
      if (!rm) {
        return new Response('Invalid Range', { status: 416, headers: { 'Content-Range': `bytes */${total}` } });
      }
      let start = rm[1] === '' ? 0 : parseInt(rm[1], 10);
      let end = rm[2] === '' ? Math.min(total - 1, start + (2 * 1024 * 1024) - 1) : parseInt(rm[2], 10);
      if (rm[1] === '' && rm[2] !== '') {
        // Suffix range: bytes=-N
        const suffix = parseInt(rm[2], 10);
        start = Math.max(0, total - suffix);
        end = total - 1;
      }
      if (Number.isNaN(start) || Number.isNaN(end) || start >= total || start > end) {
        return new Response('Range Not Satisfiable', { status: 416, headers: { 'Content-Range': `bytes */${total}` } });
      }
      // Keep each single 206 burst <= 2 MB so video scrubbing is instant
      if (end - start + 1 > 2 * 1024 * 1024) {
        end = start + (2 * 1024 * 1024) - 1;
      }
      if (end >= total) end = total - 1;

      const bytes = await requestRange(stream, start, end);
      return new Response(bytes, {
        status: 206,
        headers: {
          'Content-Type': stream.mimeType,
          'Content-Range': `bytes ${start}-${start + bytes.byteLength - 1}/${total}`,
          'Content-Length': String(bytes.byteLength),
          'Accept-Ranges': 'bytes',
          'Cache-Control': 'no-store',
        },
      });
    }

    // Full stream (e.g., <img> or PDF viewer without Range header) via ReadableStream
    const SLICE = 1024 * 1024;
    let cursor = 0;
    const body = new ReadableStream({
      async pull(controller) {
        if (cursor >= total) {
          controller.close();
          return;
        }
        const end = Math.min(total - 1, cursor + SLICE - 1);
        try {
          const bytes = await requestRange(stream, cursor, end);
          cursor += bytes.byteLength;
          controller.enqueue(bytes);
          if (bytes.byteLength === 0 || cursor >= total) controller.close();
        } catch (err) {
          controller.error(err);
        }
      },
    });
    return new Response(body, {
      status: 200,
      headers: {
        'Content-Type': stream.mimeType,
        'Content-Length': String(total),
        'Accept-Ranges': 'bytes',
        'Cache-Control': 'no-store',
      },
    });
  })());
});
