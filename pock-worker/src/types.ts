export interface JobEnvelope {
  job_id: string;
  kind: string;
  extension_id: string;
  op: string;
  file_name?: string;
  mime?: string;
  size?: number;
  input_url?: string;
  output_url?: string;
  output_key?: string;
  output_mime?: string;
  script: string;
  params?: Record<string, unknown>;
  snapshot_b64?: string;
  lease_seconds?: number;
  /** The claim's secret: progress, complete and fail must send it back. */
  lease_token?: string;
  callback_base?: string;
}

export interface JobExecutionResult {
  status: "ok" | "suspend" | "error";
  result?: Record<string, unknown>;
  snapshot_b64?: string;
  error?: string;
  logs: string[];
  run_ms: number;
}

export interface WorkerRuntimeInfo {
  capabilities: string[];
  platform: string;
  hwVideoAccel: "videotoolbox" | "nvenc" | "cpu";
  ffmpegPath: string | null;
  ffprobePath: string | null;
  sipsPath: string | null;
  pdftoppmPath: string | null;
  qlmanagePath: string | null;
  ytdlpPath: string | null;
}
