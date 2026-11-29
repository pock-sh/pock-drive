// Cloudflare Workers Edge Frontend + API Proxy for Pock Drive
// Serves the GPUI WebGPU SPA from Cloudflare's edge (dist/) and proxies API,
// WebDAV, blob streaming, and custom share-subdomain resolution to DRIVE_API_ORIGIN.
export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const p = url.pathname;
    const isApi =
      p.startsWith("/api/") ||
      p.startsWith("/_blob/") ||
      p.startsWith("/dav") ||
      p.startsWith("/auth/") ||
      p === "/mcp" ||
      p === "/healthz" ||
      p === "/readyz" ||
      p.startsWith("/.well-known/");

    if (isApi) {
      const origin = (env.DRIVE_API_ORIGIN || "").replace(/\/+$/, "");
      if (!origin) {
        return new Response(JSON.stringify({ error: "missing_origin", message: "Set DRIVE_API_ORIGIN in wrangler.jsonc" }), {
          status: 502,
          headers: { "content-type": "application/json" },
        });
      }
      const target = origin + url.pathname + url.search;
      const hdrs = new Headers(request.headers);
      hdrs.set("X-Forwarded-Host", url.host);
      hdrs.set("X-Forwarded-Proto", url.protocol.replace(":", ""));
      // Preserve incoming Host on custom share subdomains via X-Forwarded-Host while routing cleanly to origin
      const upstream = new Request(target, {
        method: request.method,
        headers: hdrs,
        body: request.method === "GET" || request.method === "HEAD" ? undefined : request.body,
        redirect: "manual",
      });
      return fetch(upstream);
    }

    // Serve static WebGPU assets & SPA routes (/, /s/<slug>, custom subdomains) directly from Cloudflare Edge!
    return env.ASSETS.fetch(request);
  },
};
