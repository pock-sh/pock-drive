const REPO = "pock-sh/pock-drive";
const RAW_BASE = `https://raw.githubusercontent.com/${REPO}/main`;
const RELEASE_BASE = `https://github.com/${REPO}/releases`;

const SPA_PREFIXES = ["/app", "/f/", "/s/", "/settings"];
const SPA_EXACT = new Set(["/recent", "/shared", "/trash", "/search", "/tags", "/transfers", "/activity", "/photos"]);

async function serveRawScript(filename) {
  const res = await fetch(`${RAW_BASE}/${filename}`, {
    headers: { "User-Agent": "pock-drive-edge/1.0" },
    cf: { cacheTtl: 300, cacheEverything: true },
  });
  if (!res.ok) {
    return new Response(`Failed to fetch ${filename} (${res.status})\n`, {
      status: 502,
      headers: { "Content-Type": "text/plain; charset=utf-8" },
    });
  }
  return new Response(res.body, {
    status: 200,
    headers: {
      "Content-Type": "text/plain; charset=utf-8",
      "Cache-Control": "public, max-age=300",
      "X-Content-Type-Options": "nosniff",
    },
  });
}

async function serveAppcast() {
  const res = await fetch(`${RELEASE_BASE}/latest/download/appcast.xml`, {
    headers: { "User-Agent": "pock-drive-edge/1.0" },
    redirect: "follow",
    cf: { cacheTtl: 300, cacheEverything: true },
  });
  if (res.ok) {
    return new Response(res.body, {
      status: 200,
      headers: {
        "Content-Type": "application/xml; charset=utf-8",
        "Cache-Control": "public, max-age=300",
      },
    });
  }
  const fallback = `<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <title>Pock Drive Updates</title>
    <link>https://drive.pock.sh</link>
    <description>Signed Pock Drive Desktop and Server releases</description>
  </channel>
</rss>`;
  return new Response(fallback, {
    status: 200,
    headers: {
      "Content-Type": "application/xml; charset=utf-8",
      "Cache-Control": "public, max-age=60",
    },
  });
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const path = url.pathname;
    const ua = request.headers.get("User-Agent") || "";

    // Smart root shortcut for terminal installers
    if (path === "/" || path === "") {
      if (/PowerShell/i.test(ua)) {
        return serveRawScript("install.ps1");
      }
      if (/^(curl|wget|fetch|httpie|libcurl)/i.test(ua)) {
        return serveRawScript("install.sh");
      }
    }

    if (path === "/install.sh" || path === "/install" || path === "/sh") {
      return serveRawScript("install.sh");
    }
    if (path === "/install.ps1" || path === "/ps1" || path === "/install.bat") {
      return serveRawScript("install.ps1");
    }
    if (path === "/appcast.xml") {
      return serveAppcast();
    }
    if (path.startsWith("/download/")) {
      const asset = path.slice("/download/".length);
      return Response.redirect(`${RELEASE_BASE}/latest/download/${asset}`, 302);
    }
    if (path === "/releases" || path.startsWith("/releases/")) {
      return Response.redirect(`https://github.com/${REPO}${path}`, 302);
    }
    if (path === "/github" || path === "/repo") {
      return Response.redirect(`https://github.com/${REPO}`, 302);
    }

    // Zero-auth blind P2P WebSocket relay for X-Wing E2EE CLI/Web Direct Drops
    if (path.startsWith("/p2p/ws/")) {
      const room = path.slice("/p2p/ws/".length).split("/")[0];
      if (!room || room.length < 8 || room.length > 128) {
        return new Response("invalid room", { status: 400 });
      }
      if (!env.DROP_RELAY) {
        return new Response("relay not bound", { status: 503 });
      }
      const id = env.DROP_RELAY.idFromName(room);
      return env.DROP_RELAY.get(id).fetch(request);
    }

    // Zero-auth Browser <-> Terminal P2P Drop page (/drop and /drop/<code>)
    if (path === "/drop" || path === "/drop/" || path.startsWith("/drop/")) {
      let res = await env.ASSETS.fetch(new Request(new URL("/drop/page", url.origin), { method: request.method }));
      if (res.status >= 300 && res.status < 400 && res.headers.get("Location")) {
        res = await env.ASSETS.fetch(new Request(new URL(res.headers.get("Location"), url.origin), { method: request.method }));
      }
      const headers = new Headers(res.headers);
      headers.set("Content-Type", "text/html; charset=utf-8");
      headers.set("Cache-Control", "no-cache");
      return new Response(res.body, { status: 200, headers });
    }

    // Serve Online Client HTML for /app, /try, and direct SPA navigation routes
    if (
      path === "/app" ||
      path === "/app/" ||
      path === "/app/index.html" ||
      path === "/try" ||
      path === "/client" ||
      SPA_EXACT.has(path) ||
      SPA_PREFIXES.some((p) => p !== "/app" && path.startsWith(p))
    ) {
      const assetReq = new Request(new URL("/app/client.html", url.origin), { method: request.method });
      const res = await env.ASSETS.fetch(assetReq);
      const h = new Headers(res.headers);
      h.set("Cache-Control", "no-cache");
      return new Response(res.body, { status: 200, headers: h });
    }

    // Ensure Service Workers are never stale-cached
    if (path === "/app-sw.js") {
      const swRes = await env.ASSETS.fetch(request);
      const h = new Headers(swRes.headers);
      h.set("Cache-Control", "no-cache");
      h.set("Service-Worker-Allowed", "/");
      return new Response(swRes.body, { status: swRes.status, headers: h });
    }
    if (path === "/drop-sw.js") {
      const swRes = await env.ASSETS.fetch(request);
      const h = new Headers(swRes.headers);
      h.set("Content-Type", "application/javascript; charset=utf-8");
      h.set("Cache-Control", "no-cache");
      h.set("Service-Worker-Allowed", "/drop/");
      return new Response(swRes.body, { status: swRes.status, headers: h });
    }

    return env.ASSETS.fetch(request);
  },
};

// Zero-knowledge durable WebSocket relay Durable Object.
// Stores ONLY opaque room lifecycle metadata (never filenames, plaintext, or file bytes)
// so peers can seamlessly re-find each other and resume after disconnects, IP changes
// (e.g. phone Wi-Fi -> 5G), or simultaneous dropouts, and supports --keep-open rooms.
const DROP_GRACE_MS = 30 * 60 * 1000;   // 30m idle reconnect grace window
const DROP_MAX_LIFE_MS = 6 * 60 * 60 * 1000; // 6h hard room lifetime

export class DropRelay {
  constructor(state) {
    this.state = state;
  }

  async loadMeta() {
    return (await this.state.storage.get("meta")) || null;
  }

  async saveMeta(meta) {
    await this.state.storage.put("meta", meta);
    const expiry = Math.min(meta.createdAt + DROP_MAX_LIFE_MS, meta.lastActiveAt + DROP_GRACE_MS);
    await this.state.storage.setAlarm(expiry);
  }

  async alarm() {
    const sockets = this.state.getWebSockets();
    const meta = await this.loadMeta();
    const now = Date.now();
    if (!meta) return;
    const hardExpired = now >= meta.createdAt + DROP_MAX_LIFE_MS;
    const idleExpired = sockets.length === 0 && now >= meta.lastActiveAt + DROP_GRACE_MS;
    if (hardExpired || idleExpired || meta.closed) {
      for (const ws of sockets) {
        try { ws.close(1008, "room expired"); } catch {}
      }
      await this.state.storage.deleteAll();
      return;
    }
    await this.state.storage.setAlarm(Math.min(meta.createdAt + DROP_MAX_LIFE_MS, now + DROP_GRACE_MS));
  }

  async fetch(request) {
    if (request.headers.get("Upgrade") !== "websocket") {
      return new Response("Expected WebSocket", { status: 426 });
    }
    const u = new URL(request.url);
    const role = u.searchParams.get("role") || "receiver";
    if (role !== "sender" && role !== "receiver") {
      return new Response("role must be sender or receiver", { status: 400 });
    }
    const keepOpenParam = u.searchParams.get("keep_open") === "1" || u.searchParams.get("keep_open") === "true";

    const now = Date.now();
    let meta = await this.loadMeta();
    if (meta && (meta.closed || now >= meta.createdAt + DROP_MAX_LIFE_MS)) {
      meta = null;
      await this.state.storage.deleteAll();
    }

    const existing = this.state.getWebSockets();
    if (existing.length >= 2) {
      return new Response("Room full", { status: 409 });
    }
    for (const ws of existing) {
      const att = ws.deserializeAttachment() || {};
      if (att.role === role) {
        return new Response(`Room already has a ${role}`, { status: 409 });
      }
    }

    // Reconnecting receiver is allowed if room already exists in durable grace storage!
    let rejoined = false;
    if (!meta) {
      meta = {
        createdAt: now,
        lastActiveAt: now,
        keepOpen: keepOpenParam,
        senderSeen: role === "sender",
        hadPaired: false,
        lastOffset: 0,
        closed: false,
      };
    } else {
      rejoined = Boolean(meta.hadPaired || existing.length === 0);
      meta.lastActiveAt = now;
      if (role === "sender") {
        meta.senderSeen = true;
        if (keepOpenParam) meta.keepOpen = true;
      }
    }
    if (existing.length === 1) {
      meta.hadPaired = true;
    }
    await this.saveMeta(meta);

    const pair = new WebSocketPair();
    const [client, server] = Object.values(pair);
    server.serializeAttachment({ role });
    this.state.acceptWebSocket(server);

    const joinMsg = JSON.stringify({
      type: "peer_joined",
      role,
      rejoined,
      keep_open: meta.keepOpen,
      last_offset: meta.lastOffset || 0,
    });
    for (const peer of existing) {
      try { peer.send(joinMsg); } catch {}
    }
    if (existing.length === 0 && role === "receiver" && meta.senderSeen) {
      try {
        server.send(JSON.stringify({
          type: "room_waiting",
          last_offset: meta.lastOffset || 0,
          keep_open: meta.keepOpen,
        }));
      } catch {}
    }
    return new Response(null, { status: 101, webSocket: client });
  }

  async webSocketMessage(ws, message) {
    const att = ws.deserializeAttachment() || {};
    if (typeof message === "string" && message.length < 4096) {
      try {
        const ctrl = JSON.parse(message);
        if (ctrl && (ctrl.type === "progress" || ctrl.type === "close_room" || ctrl.type === "done")) {
          const meta = await this.loadMeta();
          if (meta) {
            meta.lastActiveAt = Date.now();
            if (ctrl.type === "progress" && typeof ctrl.offset === "number" && ctrl.offset > (meta.lastOffset || 0)) {
              meta.lastOffset = ctrl.offset;
            } else if (ctrl.type === "close_room" && att.role === "sender") {
              meta.closed = true;
              meta.keepOpen = false;
            } else if (ctrl.type === "done" && meta.keepOpen) {
              // Reset checkpoint for the next receiver in a --keep-open room
              meta.lastOffset = 0;
            }
            await this.saveMeta(meta);
          }
        }
      } catch {}
    }
    for (const peer of this.state.getWebSockets()) {
      if (peer !== ws) {
        try { peer.send(message); } catch {}
      }
    }
  }

  async webSocketClose(ws) {
    const att = ws.deserializeAttachment() || {};
    try { ws.close(); } catch {}
    const meta = await this.loadMeta();
    if (meta) {
      meta.lastActiveAt = Date.now();
      await this.saveMeta(meta);
    }
    const discMsg = JSON.stringify({
      type: "peer_disconnected",
      role: att.role || "peer",
      keep_open: Boolean(meta && meta.keepOpen),
      last_offset: (meta && meta.lastOffset) || 0,
    });
    for (const peer of this.state.getWebSockets()) {
      if (peer !== ws) {
        try { peer.send(discMsg); } catch {}
      }
    }
  }

  async webSocketError(ws) {
    await this.webSocketClose(ws);
  }
}
