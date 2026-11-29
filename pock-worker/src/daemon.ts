import os from "node:os";
import { detectCapabilities } from "./capabilities.ts";
import { executeJob } from "./executor.ts";
import type { JobEnvelope } from "./types.ts";

export interface DaemonConfig {
  apiUrl: string;
  token: string;
  workerId: string;
  name: string;
  kind: "native" | "remote";
  slots: number;
  localMounts: string[];
}

export async function runDaemon(cfg: DaemonConfig): Promise<void> {
  const api = cfg.apiUrl.replace(/\/+$/, "");
  const info = await detectCapabilities();
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    Authorization: `Bearer ${cfg.token}`,
  };

  let activeJobs = 0;
  let stopping = false;

  process.on("SIGINT", () => { stopping = true; });
  process.on("SIGTERM", () => { stopping = true; });

  const post = async (p: string, body: unknown): Promise<Response> => {
    return fetch(`${api}${p}`, {
      method: "POST",
      headers,
      body: JSON.stringify(body),
    });
  };

  // Register (with retry if API is still booting)
  while (!stopping) {
    try {
      const r = await post("/api/worker/v1/register", {
        id: cfg.workerId,
        name: cfg.name,
        kind: cfg.kind,
        capabilities: info.capabilities,
        local_mounts: cfg.localMounts,
        slots: cfg.slots,
        platform: info.platform,
      });
      if (r.ok) {
        console.log(
          JSON.stringify({
            msg: "pock-worker registered",
            worker_id: cfg.workerId,
            name: cfg.name,
            kind: cfg.kind,
            slots: cfg.slots,
            hw: info.hwVideoAccel,
            capabilities: info.capabilities,
          }),
        );
        break;
      }
      console.error("register failed:", r.status, await r.text());
    } catch (e) {
      console.error("register error:", e instanceof Error ? e.message : String(e));
    }
    await new Promise((res) => setTimeout(res, 2000));
  }

  // Heartbeat loop every 10s
  const hbTimer = setInterval(async () => {
    if (stopping) return;
    try {
      const load1 = os.loadavg()[0] || 0;
      const cpuPct = Math.min(100, Math.round((load1 / Math.max(1, os.cpus().length)) * 1000) / 10);
      const memMB = Math.round(process.memoryUsage().rss / (1024 * 1024));
      await post("/api/worker/v1/heartbeat", {
        worker_id: cfg.workerId,
        active_jobs: activeJobs,
        cpu_pct: cpuPct,
        mem_mb: memMB,
      });
    } catch {
      // ignore transient heartbeat failure
    }
  }, 10_000);

  // Spawn `slots` parallel claim loops
  const loop = async (slotIdx: number) => {
    while (!stopping) {
      try {
        const r = await post("/api/worker/v1/claim", {
          worker_id: cfg.workerId,
          capabilities: info.capabilities,
          wait_seconds: 12,
        });
        if (r.status === 204) continue;
        if (!r.ok) {
          await new Promise((res) => setTimeout(res, 2000));
          continue;
        }
        const env = (await r.json()) as JobEnvelope;
        activeJobs++;
        try {
          const res = await executeJob(env, {
            apiBase: api,
            onProgress: (pct, detail) => {
              void post(`/api/worker/v1/jobs/${env.job_id}/progress`, {
                worker_id: cfg.workerId,
                lease_token: env.lease_token,
                progress: Math.round(pct),
                stage: detail?.stage || "",
                display_name: detail?.display_name || "",
              }).catch(() => {});
            },
          });
          if (res.status === "ok") {
            await post(`/api/worker/v1/jobs/${env.job_id}/complete`, {
              worker_id: cfg.workerId,
              lease_token: env.lease_token,
              result: res.result || {},
              logs: res.logs,
              run_ms: res.run_ms,
            });
            console.log(
              JSON.stringify({
                msg: "job done",
                slot: slotIdx,
                job_id: env.job_id,
                ext: env.extension_id,
                op: env.op,
                file: env.file_name,
                run_ms: res.run_ms,
              }),
            );
          } else {
            await post(`/api/worker/v1/jobs/${env.job_id}/fail`, {
              worker_id: cfg.workerId,
              lease_token: env.lease_token,
              error: res.error || "unknown error",
              logs: res.logs,
            });
            console.error(
              JSON.stringify({
                msg: "job failed",
                slot: slotIdx,
                job_id: env.job_id,
                ext: env.extension_id,
                file: env.file_name,
                error: res.error,
              }),
            );
          }
        } finally {
          activeJobs--;
        }
      } catch (e) {
        if (!stopping) {
          console.error("claim loop error:", e instanceof Error ? e.message : String(e));
          await new Promise((res) => setTimeout(res, 2000));
        }
      }
    }
  };

  await Promise.all(Array.from({ length: cfg.slots }, (_, i) => loop(i)));
  clearInterval(hbTimer);
}
