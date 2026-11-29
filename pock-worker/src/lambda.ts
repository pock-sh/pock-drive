import { executeJob } from "./executor.ts";
import type { JobEnvelope, JobExecutionResult } from "./types.ts";

/**
 * AWS Lambda / Function URL Push Worker adapter.
 * Deploy this bundle with a static ffmpeg + poppler Lambda Layer and register
 * the Function URL via POST /api/v1/admin/workers/push.
 */
export async function handler(event: unknown): Promise<JobExecutionResult | { statusCode: number; headers: Record<string, string>; body: string }> {
  const isHttp =
    Boolean(event) &&
    typeof event === "object" &&
    "body" in (event as Record<string, unknown>);

  const envelope: JobEnvelope = isHttp
    ? JSON.parse(String((event as { body: string }).body))
    : (event as JobEnvelope);

  const res = await executeJob(envelope);

  if (isHttp) {
    return {
      statusCode: res.status === "error" ? 500 : 200,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(res),
    };
  }
  return res;
}
