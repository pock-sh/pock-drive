import http from "node:http";
import os from "node:os";
import { detectCapabilities } from "./capabilities.ts";
import { runDaemon } from "./daemon.ts";
import { executeJob } from "./executor.ts";
import type { JobEnvelope } from "./types.ts";

const cmd = process.argv[2] || "daemon";

if (cmd === "caps") {
  const info = await detectCapabilities();
  console.log(JSON.stringify(info, null, 2));
} else if (cmd === "oneshot") {
  // Firecracker microVM / CLI oneshot adapter: reads JobEnvelope JSON on stdin, writes result JSON to stdout.
  const chunks: Buffer[] = [];
  for await (const ch of process.stdin) {
    chunks.push(Buffer.isBuffer(ch) ? ch : Buffer.from(ch));
  }
  const env = JSON.parse(Buffer.concat(chunks).toString("utf8")) as JobEnvelope;
  const res = await executeJob(env, { apiBase: process.env.POCK_API_URL });
  process.stdout.write(JSON.stringify(res) + "\n");
  process.exit(res.status === "error" ? 1 : 0);
} else if (cmd === "http") {
  // Push-worker HTTP adapter (matches AWS Lambda Function URL & Firecracker supervisor contract)
  const port = Number(process.env.POCK_PUSH_PORT || "11499");
  const server = http.createServer(async (req, res) => {
    if (req.method !== "POST") {
      res.writeHead(405).end();
      return;
    }
    const chunks: Buffer[] = [];
    for await (const ch of req) chunks.push(Buffer.isBuffer(ch) ? ch : Buffer.from(ch));
    try {
      const env = JSON.parse(Buffer.concat(chunks).toString("utf8")) as JobEnvelope;
      const out = await executeJob(env, { apiBase: process.env.POCK_API_URL });
      res.writeHead(out.status === "error" ? 500 : 200, { "Content-Type": "application/json" });
      res.end(JSON.stringify(out));
    } catch (e) {
      res.writeHead(400, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ status: "error", error: String(e), logs: [], run_ms: 0 }));
    }
  });
  server.listen(port, "127.0.0.1", () => {
    console.log(`pock-worker push HTTP adapter listening on http://127.0.0.1:${port}`);
  });
} else {
  const apiUrl = process.env.POCK_API_URL || "http://127.0.0.1:11446";
  const token = process.env.POCK_WORKER_TOKEN || "";
  const workerId = process.env.POCK_WORKER_ID || `worker-${os.hostname().toLowerCase().replace(/[^a-z0-9-]/g, "-")}`;
  const name = process.env.POCK_WORKER_NAME || os.hostname();
  const kind = (process.env.POCK_WORKER_KIND === "remote" ? "remote" : "native") as "native" | "remote";
  const slots = Math.max(1, Number(process.env.POCK_WORKER_SLOTS || "4"));
  const localMounts = (process.env.POCK_LOCAL_MOUNTS || "").split(",").map((s) => s.trim()).filter(Boolean);

  await runDaemon({ apiUrl, token, workerId, name, kind, slots, localMounts });
}
