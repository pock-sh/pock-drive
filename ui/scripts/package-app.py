#!/usr/bin/env python3
"""Package wasm-bindgen output into content-hashed, precompressed /assets/ files."""
import hashlib
import pathlib
import shutil
import subprocess
import sys

root = pathlib.Path(__file__).resolve().parent.parent
stage = root / ".local" / "dist-app-stage"
dist = root / "dist-app"
assets = dist / "assets"
assets.mkdir(parents=True, exist_ok=True)

# Clean old hashed builds and legacy unhashed top-level bundles
for old in list(assets.glob("pock_app*")) + list(assets.glob("perf-hud*")) + list(assets.glob("p2p-bridge*")) + list(assets.glob("passkey-bridge*")):
    old.unlink()
for old_snip in list(assets.glob("snippets*")):
    if old_snip.is_dir():
        shutil.rmtree(old_snip)
    else:
        old_snip.unlink()
for legacy in ("pock_app.js", "pock_app_bg.wasm"):
    lp = dist / legacy
    if lp.exists():
        lp.unlink()


js_raw = (stage / "pock_app.js").read_bytes()
wasm_bytes = (stage / "pock_app_bg.wasm").read_bytes()
snippets_src = stage / "snippets"

# Hash JS + all wasm-bindgen inline snippets together so immutable caching never collides
# even if wasm-bindgen reorders inline0.js / inline1.js between builds.
h = hashlib.sha256(js_raw)
if snippets_src.exists():
    for f in sorted(snippets_src.rglob("*")):
        if f.is_file():
            h.update(str(f.relative_to(snippets_src)).encode())
            h.update(f.read_bytes())
js_hash = h.hexdigest()[:12]
wasm_hash = hashlib.sha256(wasm_bytes).hexdigest()[:12]

if snippets_src.exists():
    snippets_dst = assets / f"snippets.{js_hash}"
    shutil.copytree(snippets_src, snippets_dst)
    js_text = js_raw.decode("utf-8")
    js_text = js_text.replace("from './snippets/", f"from './snippets.{js_hash}/")
    js_text = js_text.replace('from "./snippets/', f'from "./snippets.{js_hash}/')
    js_bytes = js_text.encode("utf-8")
else:
    js_bytes = js_raw

perf_bytes = (root / "crates" / "pock-app" / "perf-hud.js").read_bytes()
perf_hash = hashlib.sha256(perf_bytes).hexdigest()[:12]
p2p_bytes = (root / "crates" / "pock-app" / "p2p-bridge.js").read_bytes()
p2p_hash = hashlib.sha256(p2p_bytes).hexdigest()[:12]
pk_bytes = (root / "crates" / "pock-app" / "passkey-bridge.js").read_bytes()
pk_hash = hashlib.sha256(pk_bytes).hexdigest()[:12]

js_out = assets / f"pock_app.{js_hash}.js"
wasm_out = assets / f"pock_app_bg.{wasm_hash}.wasm"
perf_out = assets / f"perf-hud.{perf_hash}.js"
p2p_out = assets / f"p2p-bridge.{p2p_hash}.js"
pk_out = assets / f"passkey-bridge.{pk_hash}.js"
js_out.write_bytes(js_bytes)
wasm_out.write_bytes(wasm_bytes)
perf_out.write_bytes(perf_bytes)
p2p_out.write_bytes(p2p_bytes)
pk_out.write_bytes(pk_bytes)

subprocess.run(["gzip", "-9", "-k", "-f", str(js_out), str(wasm_out), str(perf_out), str(p2p_out), str(pk_out)], check=True)
if shutil.which("brotli"):
    subprocess.run(["brotli", "-q", "9", "-f", str(js_out), str(wasm_out), str(perf_out), str(p2p_out), str(pk_out)], check=True)


logo_png = root / "crates" / "pock-app" / "pock-logo.png"
if logo_png.exists():
    shutil.copy2(logo_png, assets / "pock-logo.png")
logo_svg = root.parent / "docs" / "assets" / "pock-drive-logo.svg"
if logo_svg.exists():
    shutil.copy2(logo_svg, assets / "pock-logo.svg")

html = (root / "crates" / "pock-app" / "index.html").read_text()
html = html.replace("__POCK_JS_URL__", f"/assets/{js_out.name}")
html = html.replace("__POCK_WASM_URL__", f"/assets/{wasm_out.name}")
html = html.replace("__POCK_PERF_URL__", f"/assets/{perf_out.name}")
html = html.replace("__POCK_P2P_URL__", f"/assets/{p2p_out.name}")
html = html.replace("__POCK_PASSKEY_URL__", f"/assets/{pk_out.name}")
(dist / "index.html").write_text(html)
for pwa_file in ("manifest.webmanifest", "sw.js"):
    src_pwa = root / "crates" / "pock-app" / pwa_file
    if src_pwa.exists():
        shutil.copy2(src_pwa, dist / pwa_file)

wasm_gz = assets / (wasm_out.name + ".gz")
print(
    f"Packaged /assets/: {js_out.name} ({len(js_bytes)//1024} KB), "
    f"{wasm_out.name} ({len(wasm_bytes)//1024} KB raw -> {wasm_gz.stat().st_size//1024} KB gz)"
)
