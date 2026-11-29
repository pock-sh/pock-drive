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

    // Ensure Service Worker is never stale-cached
    if (path === "/app-sw.js") {
      const swRes = await env.ASSETS.fetch(request);
      const h = new Headers(swRes.headers);
      h.set("Cache-Control", "no-cache");
      h.set("Service-Worker-Allowed", "/");
      return new Response(swRes.body, { status: swRes.status, headers: h });
    }

    return env.ASSETS.fetch(request);
  },
};

// Zero-knowledge blind WebSocket relay Durable Object (0 bytes stored on disk).
// Pairs up to 2 peers per room and forwards opaque X-Wing E2EE frames directly.
export class DropRelay {
  constructor(state) {
    this.state = state;
  }

  async fetch(request) {
    if (request.headers.get("Upgrade") !== "websocket") {
      return new Response("Expected WebSocket", { status: 426 });
    }
    const existing = this.state.getWebSockets();
    if (existing.length >= 2) {
      return new Response("Room full", { status: 409 });
    }
    const pair = new WebSocketPair();
    const [client, server] = Object.values(pair);
    this.state.acceptWebSocket(server);
    for (const peer of existing) {
      try {
        peer.send(JSON.stringify({ type: "peer_joined" }));
      } catch {}
    }
    return new Response(null, { status: 101, webSocket: client });
  }

  webSocketMessage(ws, message) {
    for (const peer of this.state.getWebSockets()) {
      if (peer !== ws) {
        try {
          peer.send(message);
        } catch {}
      }
    }
  }

  webSocketClose(ws) {
    try { ws.close(); } catch {}
  }

  webSocketError(ws) {
    try { ws.close(); } catch {}
  }
}
