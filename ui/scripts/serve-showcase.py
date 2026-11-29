#!/usr/bin/env python3
"""HTTP server for the Pock Drive GPUI WASM Showcase with live build reload."""
from __future__ import annotations

import argparse
import http.server
import json
import mimetypes
import socketserver
from pathlib import Path

mimetypes.add_type("application/wasm", ".wasm")
mimetypes.add_type("application/javascript", ".js")


def build_stamp(dist_dir: Path) -> str:
    wasm = dist_dir / "pock_showcase_bg.wasm"
    js = dist_dir / "pock_showcase.js"
    html = dist_dir / "index.html"
    parts = []
    for f in (wasm, js, html):
        if f.exists():
            st = f.stat()
            parts.append(f"{f.name}:{st.st_mtime_ns}:{st.st_size}")
    return "|".join(parts)


class ShowcaseHandler(http.server.SimpleHTTPRequestHandler):
    dist_path: Path

    def do_GET(self) -> None:
        if self.path.split("?", 1)[0] == "/__version":
            payload = json.dumps({"version": build_stamp(self.dist_path)}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
            return
        super().do_GET()

    def end_headers(self) -> None:
        self.send_header("Cache-Control", "no-store, max-age=0")
        self.send_header("Cross-Origin-Opener-Policy", "same-origin")
        self.send_header("Cross-Origin-Embedder-Policy", "require-corp")
        super().end_headers()

    def log_message(self, fmt: str, *args) -> None:
        pass


class ThreadingHTTPServer(socketserver.ThreadingMixIn, http.server.HTTPServer):
    allow_reuse_address = True
    daemon_threads = True


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--bind", default="127.0.0.1")
    ap.add_argument("--port", type=int, default=11444)
    ap.add_argument("--dir", default=str(Path(__file__).resolve().parents[1] / "dist"))
    args = ap.parse_args()
    dist_dir = Path(args.dir).resolve()

    class BoundHandler(ShowcaseHandler):
        dist_path = dist_dir

    def factory(*hargs, **hkwargs):
        return BoundHandler(*hargs, directory=str(dist_dir), **hkwargs)

    with ThreadingHTTPServer((args.bind, args.port), factory) as httpd:
        print(f"pock-showcase serving {dist_dir} on http://{args.bind}:{args.port}", flush=True)
        httpd.serve_forever()


if __name__ == "__main__":
    main()
