import { execFile, spawn } from "node:child_process";
import { mkdtemp, readFile, rm, stat, writeFile, readdir } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { promisify } from "node:util";
import { Host } from "psychoscript";
import type { JobEnvelope, WorkerRuntimeInfo } from "./types.ts";

const execFileAsync = promisify(execFile);

const SEARCH_PATH = [
  "/opt/homebrew/bin",
  "/usr/local/bin",
  "/usr/bin",
  "/bin",
  process.env.PATH || "",
]
  .filter(Boolean)
  .join(path.delimiter);

async function which(bin: string): Promise<string | null> {
  try {
    const { stdout } = await execFileAsync("which", [bin], {
      env: { ...process.env, PATH: SEARCH_PATH },
      timeout: 3000,
    });
    const p = stdout.trim().split("\n")[0];
    return p || null;
  } catch {
    return null;
  }
}

let cachedInfo: WorkerRuntimeInfo | null = null;

export async function detectCapabilities(): Promise<WorkerRuntimeInfo> {
  if (cachedInfo) return cachedInfo;

  const [ffmpegPath, ffprobePath, sipsPath, pdftoppmPath, qlmanagePath, ytdlpPath] = await Promise.all([
    which("ffmpeg"),
    which("ffprobe"),
    which("sips"),
    which("pdftoppm"),
    which("qlmanage"),
    which("yt-dlp"),
  ]);

  const caps = new Set<string>(["psychoscript.v1"]);
  let hwVideoAccel: "videotoolbox" | "nvenc" | "cpu" = "cpu";

  if (ffmpegPath) {
    caps.add("media.frame");
    caps.add("media.encode");
    caps.add("image.thumb");
    if (ffprobePath) caps.add("media.probe");
    try {
      const { stdout } = await execFileAsync(ffmpegPath, ["-hide_banner", "-encoders"], { timeout: 5000 });
      if (stdout.includes("videotoolbox")) {
        hwVideoAccel = "videotoolbox";
        caps.add("media.hw.videotoolbox");
        caps.add("media.encode.hevc.videotoolbox");
        caps.add("media.encode.h264.videotoolbox");
      } else if (stdout.includes("_nvenc")) {
        hwVideoAccel = "nvenc";
        caps.add("media.hw.nvenc");
        caps.add("media.encode.hevc.nvenc");
        caps.add("media.encode.h264.nvenc");
      }
    } catch {
      // keep cpu fallback
    }
  }

  if (sipsPath) {
    caps.add("image.thumb");
    caps.add("image.hw.sips");
  }
  if (pdftoppmPath) {
    caps.add("pdf.render");
    caps.add("pdf.poppler");
  }
  if (qlmanagePath && os.platform() === "darwin") {
    caps.add("quicklook.thumb");
    caps.add("macos.quicklook");
  }
  if (ytdlpPath) {
    caps.add("media.download");
    caps.add("media.download.ytdlp");
  }

  const cpuModel = os.cpus()[0]?.model || os.arch();
  cachedInfo = {
    capabilities: Array.from(caps).sort(),
    platform: `${os.platform()}/${os.arch()} (${cpuModel})`,
    hwVideoAccel,
    ffmpegPath,
    ffprobePath,
    sipsPath,
    pdftoppmPath,
    qlmanagePath,
    ytdlpPath,
  };
  return cachedInfo;
}

export function rewriteUrlIfLocal(rawUrl: string | undefined, apiBase?: string): string {
  if (!rawUrl) return "";
  if (!apiBase || process.env.POCK_REWRITE_LOCAL !== "1") return rawUrl;
  try {
    const u = new URL(rawUrl);
    const b = new URL(apiBase);
    u.protocol = b.protocol;
    u.host = b.host;
    return u.toString();
  } catch {
    return rawUrl;
  }
}

async function runBin(
  bin: string,
  args: string[],
  signal?: AbortSignal,
  timeoutMs = 60_000,
): Promise<{ stdout: string; stderr: string }> {
  const { stdout, stderr } = await execFileAsync(bin, args, {
    env: { ...process.env, PATH: SEARCH_PATH },
    timeout: timeoutMs,
    maxBuffer: 16 * 1024 * 1024,
    signal,
  });
  return { stdout, stderr };
}

function runBinStream(
  bin: string,
  args: string[],
  signal?: AbortSignal,
  timeoutMs = 600_000,
  onLine?: (line: string, isStderr: boolean) => void,
): Promise<{ stdout: string; stderr: string }> {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, args, {
      env: { ...process.env, PATH: SEARCH_PATH },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    let outBuf = "";
    let errBuf = "";
    let settled = false;
    const finish = (err: Error | null) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (signal) signal.removeEventListener("abort", onAbort);
      if (err) reject(err);
      else resolve({ stdout, stderr });
    };
    const onAbort = () => {
      try { child.kill("SIGTERM"); } catch {}
      finish(new Error("command aborted"));
    };
    if (signal) {
      if (signal.aborted) { onAbort(); return; }
      signal.addEventListener("abort", onAbort, { once: true });
    }
    const timer = setTimeout(() => {
      try { child.kill("SIGKILL"); } catch {}
      finish(new Error(`command timed out after ${timeoutMs}ms`));
    }, timeoutMs);

    const pump = (chunk: Buffer, isErr: boolean) => {
      const txt = chunk.toString("utf8");
      if (isErr) {
        stderr += txt;
        errBuf += txt;
        const lines = errBuf.split(/[\r\n]+/);
        errBuf = lines.pop() || "";
        for (const ln of lines) if (ln.trim()) onLine?.(ln, true);
      } else {
        stdout += txt;
        outBuf += txt;
        const lines = outBuf.split(/[\r\n]+/);
        outBuf = lines.pop() || "";
        for (const ln of lines) if (ln.trim()) onLine?.(ln, false);
      }
    };
    child.stdout?.on("data", (c: Buffer) => pump(c, false));
    child.stderr?.on("data", (c: Buffer) => pump(c, true));
    child.on("error", (e) => finish(e));
    child.on("close", (code) => {
      if (outBuf.trim()) onLine?.(outBuf, false);
      if (errBuf.trim()) onLine?.(errBuf, true);
      if (code === 0) finish(null);
      else finish(new Error(stderr.trim() || `exit code ${code}`));
    });
  });
}

async function downloadToFile(url: string, destPath: string, signal?: AbortSignal): Promise<number> {
  const resp = await fetch(url, { signal });
  if (!resp.ok) {
    throw new Error(`fetch input failed: HTTP ${resp.status}`);
  }
  const buf = Buffer.from(await resp.arrayBuffer());
  await writeFile(destPath, buf);
  return buf.length;
}

async function probeImageDims(ffprobePath: string | null, filePath: string): Promise<{ width: number; height: number }> {
  if (!ffprobePath) return { width: 512, height: 512 };
  try {
    const { stdout } = await runBin(
      ffprobePath,
      ["-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "json", filePath],
      undefined,
      5000,
    );
    const parsed = JSON.parse(stdout);
    const st = parsed.streams?.[0];
    return { width: Number(st?.width) || 512, height: Number(st?.height) || 512 };
  } catch {
    return { width: 512, height: 512 };
  }
}


const YOUTUBE_CLIENTS = "android_vr,web_safari,android";

function detectPlatform(url: string): string {
  const patterns: Array<[string, RegExp]> = [
    ["youtube", /youtube\.com|youtu\.be/i],
    ["reddit", /reddit\.com|redd\.it|v\.redd\.it/i],
    ["twitter", /twitter\.com|x\.com/i],
    ["tiktok", /tiktok\.com|vm\.tiktok\.com/i],
    ["instagram", /instagram\.com/i],
    ["twitch", /twitch\.tv|clips\.twitch\.tv/i],
    ["streamable", /streamable\.com/i],
    ["imgur", /imgur\.com|i\.imgur\.com/i],
    ["discord", /discord\.com|cdn\.discordapp\.com/i],
  ];
  for (const [name, re] of patterns) {
    if (re.test(url)) return name;
  }
  return "web";
}

function guessMimeForExt(ext: string): string {
  switch (ext.toLowerCase()) {
    case ".mp4": case ".m4v": return "video/mp4";
    case ".webm": return "video/webm";
    case ".mov": return "video/quicktime";
    case ".mkv": return "video/x-matroska";
    case ".mp3": return "audio/mpeg";
    case ".m4a": return "audio/mp4";
    case ".opus": case ".ogg": return "audio/ogg";
    case ".wav": return "audio/wav";
    case ".gif": return "image/gif";
    case ".webp": return "image/webp";
    case ".png": return "image/png";
    case ".jpg": case ".jpeg": return "image/jpeg";
    default: return "application/octet-stream";
  }
}

function sanitizeStem(raw: string): string {
  return raw
    .trim()
    .replace(/[\\/:*?"<>|\x00-\x1f]+/g, "_")
    .replace(/\s+/g, " ")
    .slice(0, 140)
    .trim();
}

async function probeHasVideo(ffprobePath: string | null, filePath: string): Promise<boolean> {
  if (!ffprobePath) return true;
  try {
    const { stdout } = await runBin(
      ffprobePath,
      ["-v", "quiet", "-select_streams", "v", "-show_entries", "stream=codec_type", "-of", "csv=p=0", filePath],
      undefined,
      15_000,
    );
    return stdout.includes("video");
  } catch {
    return false;
  }
}

export interface HostContext {
  globals: Record<string, unknown>;
  cleanup: () => Promise<void>;
}

export async function createHostContext(
  envelope: JobEnvelope,
  info: WorkerRuntimeInfo,
  opts: {
    apiBase?: string;
    onProgress?: (pct: number, detail?: { stage?: string; display_name?: string }) => void;
  } = {},
): Promise<HostContext> {
  const workDir = await mkdtemp(path.join(os.tmpdir(), "pock-job-"));
  const handles = new Map<string, string>();
  let handleSeq = 0;

  const registerHandle = (filePath: string): string => {
    const id = `h_${++handleSeq}`;
    handles.set(id, filePath);
    return id;
  };

  const inputUrl = rewriteUrlIfLocal(envelope.input_url, opts.apiBase);
  const outputUrl = rewriteUrlIfLocal(envelope.output_url, opts.apiBase);

  const globals: Record<string, unknown> = {
    input: {
      url: inputUrl,
      name: envelope.file_name || "",
      mime: envelope.mime || "",
      size: envelope.size || 0,
    },
    params: envelope.params || {},
    runtime: {
      platform: info.platform,
      hwVideoAccel: info.hwVideoAccel,
      capabilities: info.capabilities,
    },
    job: {
      id: envelope.job_id,
      progress: Host.fn(([pct]) => {
        const n = Math.max(0, Math.min(100, Math.round(Number(pct) || 0)));
        opts.onProgress?.(n);
        return n;
      }),
    },
    media: {
      probe: Host.fn(
        async ([urlArg], call) => {
          const url = String(urlArg || inputUrl);
          if (!info.ffprobePath) throw new Error("ffprobe not available on this worker");
          const { stdout } = await runBin(
            info.ffprobePath,
            ["-v", "error", "-show_format", "-show_streams", "-of", "json", url],
            call.signal,
            25_000,
          );
          const j = JSON.parse(stdout);
          const vStream = (j.streams || []).find((s: Record<string, unknown>) => s.codec_type === "video");
          const aStream = (j.streams || []).find((s: Record<string, unknown>) => s.codec_type === "audio");
          return {
            duration: Number(j.format?.duration) || 0,
            size: Number(j.format?.size) || 0,
            width: Number(vStream?.width) || 0,
            height: Number(vStream?.height) || 0,
            codec: String(vStream?.codec_name || aStream?.codec_name || ""),
          };
        },
        { type: "async" },
      ),

      frame: Host.fn(
        async ([urlArg, optArg], call) => {
          const url = String(urlArg || inputUrl);
          const o = (optArg && typeof optArg === "object" ? optArg : {}) as Record<string, unknown>;
          const atSec = Math.max(0, Number(o.at) || 0);
          const width = Math.min(1024, Math.max(64, Number(o.width) || 512));
          if (!info.ffmpegPath) throw new Error("ffmpeg not available on this worker");

          const outPath = path.join(workDir, `frame_${handleSeq + 1}.webp`);
          const baseArgs = [
            "-y",
            "-hide_banner",
            "-loglevel",
            "error",
            "-ss",
            atSec.toFixed(2),
            "-i",
            url,
            "-frames:v",
            "1",
            "-vf",
            `scale='min(${width},iw)':-2:flags=lanczos`,
            "-c:v",
            "libwebp",
            "-quality",
            "82",
            outPath,
          ];

          let usedHw = "cpu";
          if (info.hwVideoAccel === "videotoolbox") {
            try {
              await runBin(info.ffmpegPath, ["-hwaccel", "videotoolbox", ...baseArgs], call.signal, 30_000);
              usedHw = "videotoolbox";
            } catch {
              await runBin(info.ffmpegPath, baseArgs, call.signal, 30_000);
            }
          } else if (info.hwVideoAccel === "nvenc") {
            try {
              await runBin(info.ffmpegPath, ["-hwaccel", "cuda", ...baseArgs], call.signal, 30_000);
              usedHw = "cuda";
            } catch {
              await runBin(info.ffmpegPath, baseArgs, call.signal, 30_000);
            }
          } else {
            await runBin(info.ffmpegPath, baseArgs, call.signal, 30_000);
          }

          const dims = await probeImageDims(info.ffprobePath, outPath);
          return { handle: registerHandle(outPath), width: dims.width, height: dims.height, hw: usedHw };
        },
        { type: "async" },
      ),

      coverArt: Host.fn(
        async ([urlArg, optArg], call) => {
          const url = String(urlArg || inputUrl);
          const o = (optArg && typeof optArg === "object" ? optArg : {}) as Record<string, unknown>;
          const width = Math.min(1024, Math.max(64, Number(o.width) || 512));
          if (!info.ffmpegPath) throw new Error("ffmpeg not available on this worker");
          const outPath = path.join(workDir, `cover_${handleSeq + 1}.webp`);
          await runBin(
            info.ffmpegPath,
            [
              "-y",
              "-hide_banner",
              "-loglevel",
              "error",
              "-i",
              url,
              "-an",
              "-vcodec",
              "libwebp",
              "-frames:v",
              "1",
              "-vf",
              `scale='min(${width},iw)':-2`,
              outPath,
            ],
            call.signal,
            25_000,
          );
          const st = await stat(outPath);
          if (st.size === 0) throw new Error("no embedded cover art");
          const dims = await probeImageDims(info.ffprobePath, outPath);
          return { handle: registerHandle(outPath), width: dims.width, height: dims.height };
        },
        { type: "async" },
      ),

      encode: Host.fn(
        async ([urlArg, optArg], call) => {
          const url = String(urlArg || inputUrl);
          const o = (optArg && typeof optArg === "object" ? optArg : {}) as Record<string, unknown>;
          const codec = String(o.codec || "h264").toLowerCase();
          const maxHeight = Math.min(2160, Math.max(240, Number(o.maxHeight) || 1080));
          if (!info.ffmpegPath) throw new Error("ffmpeg not available on this worker");

          const outPath = path.join(workDir, `enc_${handleSeq + 1}.mp4`);
          let vcodec = "libx264";
          let hw = "cpu";
          const extra: string[] = [];
          if (info.hwVideoAccel === "videotoolbox") {
            vcodec = codec === "hevc" || codec === "h265" ? "hevc_videotoolbox" : "h264_videotoolbox";
            hw = "videotoolbox";
            extra.push("-q:v", "65");
          } else if (info.hwVideoAccel === "nvenc") {
            vcodec = codec === "hevc" || codec === "h265" ? "hevc_nvenc" : "h264_nvenc";
            hw = "nvenc";
            extra.push("-preset", "p4", "-cq", "24");
          } else {
            extra.push("-preset", "veryfast", "-crf", "23");
          }
          await runBin(
            info.ffmpegPath,
            [
              "-y",
              "-hide_banner",
              "-loglevel",
              "error",
              "-i",
              url,
              "-vf",
              `scale=-2:'min(${maxHeight},ih)'`,
              "-c:v",
              vcodec,
              ...extra,
              "-c:a",
              "aac",
              "-b:a",
              "128k",
              "-movflags",
              "+faststart",
              outPath,
            ],
            call.signal,
            600_000,
          );
          const st = await stat(outPath);
          return { handle: registerHandle(outPath), size: st.size, codec: vcodec, hw };
        },
        { type: "async" },
      ),
      download: Host.fn(
        async ([urlArg, optArg], call) => {
          const url = String(urlArg || "").trim();
          if (!url || !/^https?:\/\//i.test(url)) {
            throw new Error("a valid http(s) URL is required");
          }
          const o = (optArg && typeof optArg === "object" ? optArg : {}) as Record<string, unknown>;
          const audioOnly = Boolean(o.audio_only);
          const customFilename = typeof o.filename === "string" ? o.filename.trim() : "";
          const cookiesFile = String(o.cookies_file || process.env.YTDLP_COOKIE_FILE || "").trim();
          const maxHeight = Math.min(2160, Math.max(240, Number(o.max_height) || 1080));
          const platform = detectPlatform(url);

          const dlDir = await mkdtemp(path.join(workDir, "dl-"));
          opts.onProgress?.(10);

          // Direct image/gif/video asset fallback when URL ends in an image extension
          const urlPath = (() => { try { return new URL(url).pathname; } catch { return ""; } })();
          const directExt = path.extname(urlPath).toLowerCase();
          if ([".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif"].includes(directExt)) {
            const base = sanitizeStem(customFilename || path.basename(urlPath, directExt) || `media_${Date.now()}`);
            const finalName = base.toLowerCase().endsWith(directExt) ? base : `${base}${directExt}`;
            const dest = path.join(dlDir, finalName);
            const size = await downloadToFile(url, dest, call.signal);
            opts.onProgress?.(92, { stage: "Saving to Drive…", display_name: finalName });
            return {
              handle: registerHandle(dest),
              filename: finalName,
              size,
              mime: guessMimeForExt(directExt),
              platform,
              title: base,
              webpage_url: url,
            };
          }

          if (!info.ytdlpPath) {
            throw new Error("yt-dlp is not installed on this worker");
          }

          const outputTemplate = path.join(dlDir, "%(id)s.%(ext)s");
          const formatExpr = audioOnly
            ? "bestaudio[ext=m4a]/bestaudio/best"
            : `bestvideo[vcodec^=avc1][height<=${maxHeight}]+bestaudio[acodec^=mp4a]/bestvideo[vcodec^=avc1]+bestaudio/bestvideo+bestaudio/best`;

          const args: string[] = [
            "--no-warnings",
            "--no-playlist",
            "--newline",
            "--progress",
            "-f",
            formatExpr,
            "--output",
            outputTemplate,
            "--print-json",
          ];
          if (!audioOnly) {
            args.push("--merge-output-format", "mp4");
          }
          if (platform === "youtube") {
            args.push("--extractor-args", `youtube:player_client=${YOUTUBE_CLIENTS}`);
          }
          if (cookiesFile) {
            args.push("--cookies", cookiesFile);
          }
          args.push(url);

          let liveName = customFilename ? sanitizeStem(customFilename) : "";
          let lastEmitMs = 0;
          let lastPct = 8;
          const emitProg = (pct: number, stage: string, force = false) => {
            const now = Date.now();
            const clamped = Math.max(lastPct, Math.min(98, Math.round(pct)));
            if (!force && now - lastEmitMs < 280 && clamped === lastPct) return;
            lastEmitMs = now;
            lastPct = clamped;
            opts.onProgress?.(clamped, { stage, display_name: liveName });
          };
          emitProg(8, "Resolving media…", true);
          let stdout = "";
          try {
            const res = await runBinStream(info.ytdlpPath, args, call.signal, 600_000, (line) => {
              const destM = line.match(/\[download\]\s+Destination:\s+(.+)$/);
              if (destM && !liveName) {
                const bn = path.basename(destM[1].trim());
                if (bn) {
                  liveName = bn;
                  emitProg(Math.max(lastPct, 12), "Downloading…", true);
                }
                return;
              }
              const pctM = line.match(/\[download\]\s+(\d+(?:\.\d+)?)%(?:\s+of\s+\S+)?(?:\s+at\s+(\S+))?/);
              if (pctM) {
                const rawPct = parseFloat(pctM[1]) || 0;
                const spd = pctM[2] && pctM[2] !== "Unknown" ? ` · ${pctM[2]}` : "";
                const mapped = 12 + (rawPct / 100) * 72;
                emitProg(mapped, `Downloading ${Math.round(rawPct)}%${spd}`);
                return;
              }
              if (/\[Merger\]|\[ExtractAudio\]|\[ffmpeg\]/i.test(line)) {
                emitProg(86, "Merging video & audio…", true);
              }
            });
            stdout = res.stdout;
          } catch (e: unknown) {
            // If yt-dlp says unsupported URL on a direct media link, try direct fetch fallback
            const msg = e instanceof Error ? e.message : String(e);
            if (/Unsupported URL/i.test(msg) && [".mp4", ".webm", ".mov", ".mp3", ".m4a"].includes(directExt)) {
              const base = sanitizeStem(customFilename || path.basename(urlPath, directExt) || `media_${Date.now()}`);
              const finalName = base.toLowerCase().endsWith(directExt) ? base : `${base}${directExt}`;
              const dest = path.join(dlDir, finalName);
              const size = await downloadToFile(url, dest, call.signal);
              opts.onProgress?.(90);
              return {
                handle: registerHandle(dest),
                filename: finalName,
                size,
                mime: guessMimeForExt(directExt),
                platform,
                title: base,
                webpage_url: url,
              };
            }
            throw e;
          }

          emitProg(88, "Finalizing media…", true);
          const lines = stdout.trim().split(/[\r\n]+/).map((l) => l.trim()).filter(Boolean);
          const jsonLine = [...lines].reverse().find((l) => l.startsWith("{") && l.endsWith("}")) || "{}";
          let infoJson: Record<string, unknown> = {};
          try {
            infoJson = JSON.parse(jsonLine) as Record<string, unknown>;
          } catch {
            infoJson = {};
          }
          let downloadedPath = String(infoJson._filename || infoJson.filename || "");

          if (downloadedPath) {
            try {
              await stat(downloadedPath);
            } catch {
              const mp4Candidate = downloadedPath.replace(/\.[^.]+$/, ".mp4");
              try {
                await stat(mp4Candidate);
                downloadedPath = mp4Candidate;
              } catch {
                downloadedPath = "";
              }
            }
          }

          if (!downloadedPath) {
            const files = await readdir(dlDir);
            const mediaFile = files.find((f) => /\.(mp4|webm|mkv|mov|m4a|mp3|opus|ogg|gif|jpg|jpeg|png|webp)$/i.test(f));
            if (mediaFile) downloadedPath = path.join(dlDir, mediaFile);
          }

          if (!downloadedPath) {
            throw new Error("yt-dlp completed but output file was not found");
          }

          const ext = path.extname(downloadedPath).toLowerCase() || (audioOnly ? ".m4a" : ".mp4");
          const isVideoExt = [".mp4", ".webm", ".mkv", ".mov"].includes(ext);
          if (!audioOnly && isVideoExt && o.reject_audio_only !== false) {
            const hasVideo = await probeHasVideo(info.ffprobePath, downloadedPath);
            if (!hasVideo) {
              throw new Error(
                "yt-dlp returned audio-only (no video stream found). Try setting YTDLP_COOKIE_FILE or enable audio_only.",
              );
            }
          }

          const st = await stat(downloadedPath);
          let finalName = path.basename(downloadedPath);
          if (customFilename) {
            const clean = sanitizeStem(customFilename);
            if (clean) {
              finalName = clean.toLowerCase().endsWith(ext) ? clean : `${clean}${ext}`;
            }
          }

          opts.onProgress?.(90);
          return {
            handle: registerHandle(downloadedPath),
            filename: finalName,
            size: st.size,
            mime: guessMimeForExt(ext),
            duration: Number(infoJson.duration) || 0,
            title: String(infoJson.title || ""),
            uploader: String(infoJson.uploader || ""),
            platform,
            webpage_url: String(infoJson.webpage_url || url),
            extractor: String(infoJson.extractor || ""),
          };
        },
        { type: "async" },
      ),

    },

    image: {
      thumb: Host.fn(
        async ([urlArg, optArg], call) => {
          const url = String(urlArg || inputUrl);
          const o = (optArg && typeof optArg === "object" ? optArg : {}) as Record<string, unknown>;
          const width = Math.min(1024, Math.max(64, Number(o.width) || 512));
          const ext = path.extname(String(o.name || envelope.file_name || "")).toLowerCase() || ".img";
          const inPath = path.join(workDir, `in_${handleSeq + 1}${ext}`);
          const outPath = path.join(workDir, `thumb_${handleSeq + 1}.webp`);
          await downloadToFile(url, inPath, call.signal);

          // Fast path: macOS hardware ImageIO (sips) -> PNG -> WebP (handles HEIC/RAW/PNG/JPG natively)
          let engine = "ffmpeg";
          if (info.sipsPath && info.ffmpegPath && (ext === ".heic" || ext === ".heif" || ext === ".jpg" || ext === ".jpeg" || ext === ".png")) {
            try {
              const tmpPng = path.join(workDir, `sips_${handleSeq + 1}.png`);
              await runBin(info.sipsPath, ["-Z", String(width), "-s", "format", "png", inPath, "--out", tmpPng], call.signal, 15_000);
              await runBin(
                info.ffmpegPath,
                ["-y", "-hide_banner", "-loglevel", "error", "-i", tmpPng, "-c:v", "libwebp", "-quality", "82", outPath],
                call.signal,
                15_000,
              );
              engine = "sips+webp";
            } catch {
              engine = "ffmpeg";
            }
          }
          if (engine === "ffmpeg") {
            if (!info.ffmpegPath) throw new Error("no image thumbnail engine available");
            await runBin(
              info.ffmpegPath,
              [
                "-y",
                "-hide_banner",
                "-loglevel",
                "error",
                "-i",
                inPath,
                "-frames:v",
                "1",
                "-vf",
                `scale='min(${width},iw)':'min(${width},ih)':force_original_aspect_ratio=decrease`,
                "-c:v",
                "libwebp",
                "-quality",
                "82",
                outPath,
              ],
              call.signal,
              20_000,
            );
          }
          const dims = await probeImageDims(info.ffprobePath, outPath);
          return { handle: registerHandle(outPath), width: dims.width, height: dims.height, engine };
        },
        { type: "async" },
      ),
    },

    pdf: {
      renderPage: Host.fn(
        async ([urlArg, optArg], call) => {
          const url = String(urlArg || inputUrl);
          const o = (optArg && typeof optArg === "object" ? optArg : {}) as Record<string, unknown>;
          const width = Math.min(1024, Math.max(64, Number(o.width) || 512));
          const page = Math.max(1, Number(o.page) || 1);
          if (!info.pdftoppmPath || !info.ffmpegPath) throw new Error("pdftoppm/ffmpeg not available");

          const inPath = path.join(workDir, `in_${handleSeq + 1}.pdf`);
          const prefix = path.join(workDir, `page_${handleSeq + 1}`);
          const outPath = path.join(workDir, `pdf_${handleSeq + 1}.webp`);
          await downloadToFile(url, inPath, call.signal);
          await runBin(
            info.pdftoppmPath,
            ["-png", "-f", String(page), "-l", String(page), "-singlefile", "-scale-to", String(width), inPath, prefix],
            call.signal,
            25_000,
          );
          await runBin(
            info.ffmpegPath,
            ["-y", "-hide_banner", "-loglevel", "error", "-i", `${prefix}.png`, "-c:v", "libwebp", "-quality", "84", outPath],
            call.signal,
            15_000,
          );
          const dims = await probeImageDims(info.ffprobePath, outPath);
          return { handle: registerHandle(outPath), width: dims.width, height: dims.height };
        },
        { type: "async" },
      ),
    },

    quicklook: {
      thumb: Host.fn(
        async ([urlArg, optArg], call) => {
          const url = String(urlArg || inputUrl);
          const o = (optArg && typeof optArg === "object" ? optArg : {}) as Record<string, unknown>;
          const width = Math.min(1024, Math.max(64, Number(o.width) || 512));
          if (!info.qlmanagePath || !info.ffmpegPath) throw new Error("qlmanage not available");

          const ext = path.extname(String(o.name || envelope.file_name || "")).toLowerCase() || ".bin";
          const inPath = path.join(workDir, `ql_${handleSeq + 1}${ext}`);
          const qlDir = path.join(workDir, `qlout_${handleSeq + 1}`);
          await downloadToFile(url, inPath, call.signal);
          await runBin(info.qlmanagePath, ["-t", "-s", String(width), "-o", workDir, inPath], call.signal, 25_000);
          const files = await readdir(workDir);
          const png = files.find((f) => f.startsWith(path.basename(inPath)) && f.endsWith(".png"));
          if (!png) throw new Error("QuickLook produced no thumbnail");
          const outPath = path.join(workDir, `ql_thumb_${handleSeq + 1}.webp`);
          await runBin(
            info.ffmpegPath,
            ["-y", "-hide_banner", "-loglevel", "error", "-i", path.join(workDir, png), "-c:v", "libwebp", "-quality", "84", outPath],
            call.signal,
            15_000,
          );
          void qlDir;
          const dims = await probeImageDims(info.ffprobePath, outPath);
          return { handle: registerHandle(outPath), width: dims.width, height: dims.height };
        },
        { type: "async" },
      ),
    },

    artifact: {
      put: Host.fn(
        async ([handleArg, contentTypeArg, filenameArg], call) => {
          if (!outputUrl) throw new Error("job has no output_url");
          const fp = handles.get(String(handleArg));
          if (!fp) throw new Error(`unknown artifact handle: ${String(handleArg)}`);
          const body = await readFile(fp);
          const ct = String(contentTypeArg || envelope.output_mime || "application/octet-stream");
          const headers: Record<string, string> = { "Content-Type": ct };
          const fname = typeof filenameArg === "string" && filenameArg.trim()
            ? filenameArg.trim()
            : path.basename(fp);
          if (fname) {
            headers["X-Pock-Filename"] = encodeURIComponent(fname);
          }
          const resp = await fetch(outputUrl, {
            method: "PUT",
            headers,
            body,
            signal: call.signal,
          });
          if (!resp.ok) {
            throw new Error(`artifact upload failed: HTTP ${resp.status} ${await resp.text()}`);
          }
          let meta: Record<string, unknown> = {};
          try {
            meta = (await resp.json()) as Record<string, unknown>;
          } catch {
            // binary/empty response ok
          }
          return { bytes: body.length, content_type: ct, filename: fname, ...meta };
        },
        { type: "async" },
      ),
    },
  };

  return {
    globals,
    cleanup: async () => {
      await rm(workDir, { recursive: true, force: true });
    },
  };
}
