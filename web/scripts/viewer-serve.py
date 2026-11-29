#!/usr/bin/env python3
"""Serve the viewer demo or bench folder on localhost (WebGPU needs a secure context).

    python3 serve.py [port]      # default 8765, then open http://127.0.0.1:<port>/demo/ (or /bench/)

Cross-origin isolated (COOP same-origin, COEP require-corp, CORP same-origin), .wasm as application/wasm,
threaded, and bound to 127.0.0.1 only.
"""
import http.server
import os
import sys


class Handler(http.server.SimpleHTTPRequestHandler):
    extensions_map = {**http.server.SimpleHTTPRequestHandler.extensions_map, ".wasm": "application/wasm", ".js": "text/javascript", ".mjs": "text/javascript", ".mdl": "text/plain"}

    def end_headers(self):
        self.send_header("Cross-Origin-Opener-Policy", "same-origin")
        self.send_header("Cross-Origin-Embedder-Policy", "require-corp")
        self.send_header("Cross-Origin-Resource-Policy", "same-origin")
        self.send_header("Cache-Control", "no-cache")
        super().end_headers()


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 8765
    os.chdir(os.path.dirname(os.path.abspath(__file__)))
    server = http.server.ThreadingHTTPServer(("127.0.0.1", port), Handler)
    print(f"http://127.0.0.1:{port}/demo/  (bench: /bench/)")
    server.serve_forever()
