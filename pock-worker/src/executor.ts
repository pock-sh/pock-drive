import { Runtime, fromBytes } from "psychoscript";
import { createHostContext, detectCapabilities } from "./capabilities.ts";
import type { JobEnvelope, JobExecutionResult } from "./types.ts";

export interface ExecuteOptions {
  apiBase?: string;
  timeoutMs?: number;
  onProgress?: (pct: number, detail?: { stage?: string; display_name?: string }) => void;
}

/**
 * Core portable job executor shared across ALL worker adapters:
 * - Native Pull daemon (Mac mini M4, RTX PC, remote Tailscale node)
 * - AWS Lambda Push handler (src/lambda.ts)
 * - Firecracker / CLI oneshot (src/cli.ts oneshot)
 */
export async function executeJob(
  envelope: JobEnvelope,
  opts: ExecuteOptions = {},
): Promise<JobExecutionResult> {
  const t0 = Date.now();
  const info = await detectCapabilities();
  const host = await createHostContext(envelope, info, {
    apiBase: opts.apiBase,
    onProgress: opts.onProgress,
  });

  const controller = new AbortController();
  const timeoutMs = opts.timeoutMs ?? Math.max(30_000, (envelope.lease_seconds || 120) * 1000 - 5000);
  const timer = setTimeout(() => controller.abort("job timeout"), timeoutMs);

  try {
    const rt = Runtime.make({
      globals: () => host.globals,
    });

    const outcome = envelope.snapshot_b64
      ? await rt.resume(fromBytes(Buffer.from(envelope.snapshot_b64, "base64")), {
          signal: controller.signal,
        })
      : await rt.execute(envelope.script, {
          signal: controller.signal,
        });

    const logs: string[] = Array.isArray(outcome.logs)
      ? outcome.logs.map((l: unknown) => (typeof l === "string" ? l : JSON.stringify(l)))
      : [];

    const runMs = Math.max(1, Date.now() - t0);

    if (outcome.ok) {
      const val =
        outcome.value && typeof outcome.value === "object" && !Array.isArray(outcome.value)
          ? (outcome.value as Record<string, unknown>)
          : { value: outcome.value ?? null };
      return { status: "ok", result: val, logs, run_ms: runMs };
    }

    const errMsg =
      outcome.error && typeof outcome.error === "object" && "message" in outcome.error
        ? `${String((outcome.error as { kind?: unknown }).kind || "error")}: ${String((outcome.error as { message?: unknown }).message)}`
        : String(outcome.error || "script execution failed");

    return { status: "error", error: errMsg, logs, run_ms: runMs };
  } catch (err) {
    const runMs = Math.max(1, Date.now() - t0);
    return {
      status: "error",
      error: err instanceof Error ? err.message : String(err),
      logs: [],
      run_ms: runMs,
    };
  } finally {
    clearTimeout(timer);
    await host.cleanup();
  }
}
