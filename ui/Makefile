BINDGEN_VERSION := 0.2.130
LOCAL_CLI := .local/tools/wasm-bindgen-$(BINDGEN_VERSION)-aarch64-apple-darwin/wasm-bindgen
BINDGEN := $(if $(wildcard $(LOCAL_CLI)),$(LOCAL_CLI),wasm-bindgen)
TOOLCHAIN ?= 1.99.0

.PHONY: web native blaze-build blaze-run blaze-status blaze-stop serve app standalone

web:
	RUSTUP_TOOLCHAIN=$(TOOLCHAIN) cargo build -p pock-showcase --lib --release --target wasm32-unknown-unknown --target-dir target/web
	mkdir -p dist .local/dist-stage
	$(BINDGEN) --target web --no-typescript --out-dir .local/dist-stage --out-name pock_showcase target/web/wasm32-unknown-unknown/release/pock_showcase.wasm
	cp crates/pock-showcase/index.html .local/dist-stage/index.html
	mv -f .local/dist-stage/pock_showcase_bg.wasm dist/pock_showcase_bg.wasm
	mv -f .local/dist-stage/pock_showcase.js dist/pock_showcase.js
	mv -f .local/dist-stage/index.html dist/index.html

native:
	RUSTUP_TOOLCHAIN=$(TOOLCHAIN) cargo build -p pock-showcase --bin pock-showcase

blaze-build blaze-run blaze-status blaze-stop:
	@scripts/blaze-dev $(patsubst blaze-%,%,$@)

serve:
	python3 scripts/serve-showcase.py --bind 127.0.0.1 --port 11444 --dir dist

# Build GPUI WebGPU app with content-hashed, gzip/brotli precompressed /assets/ for immutable caching (<1s reloads)
app:
	RUSTUP_TOOLCHAIN=$(TOOLCHAIN) cargo build -p pock-app --lib --release --target wasm32-unknown-unknown --target-dir target/web
	mkdir -p dist-app/assets .local/dist-app-stage
	$(BINDGEN) --target web --no-typescript --out-dir .local/dist-app-stage --out-name pock_app target/web/wasm32-unknown-unknown/release/pock_app.wasm
	python3 scripts/package-app.py

# Build 100% browser-standalone bundle (GPUI WebGPU UI + Go drive-api WASM + sql.js in a Service Worker)
standalone: app
	cd ../api && GOOS=js GOARCH=wasm /opt/homebrew/bin/go build -ldflags="-s -w" -o ../ui/.local/drive_api.wasm ./cmd/drive-api-wasm
	mkdir -p dist-standalone
	cp .local/dist-app-stage/pock_app.js .local/dist-app-stage/pock_app_bg.wasm dist-standalone/
	cp .local/drive_api.wasm dist-standalone/drive_api.wasm
	cp "$$(/opt/homebrew/bin/go env GOROOT)/lib/wasm/wasm_exec.js" dist-standalone/wasm_exec.js
	cp .local/tools/sqljs/sql-wasm.js .local/tools/sqljs/sql-wasm.wasm dist-standalone/
	cp standalone/sw.js standalone/index.html dist-standalone/
	ls -lh dist-standalone/

# Build Native macOS / Linux GPUI Desktop App with Integrated Virtual Disk Mount
desktop:
	RUSTUP_TOOLCHAIN=$(TOOLCHAIN) cargo build -p pock-app --bin pock-desktop --release
	@echo "Built native desktop client: target/release/pock-desktop"
