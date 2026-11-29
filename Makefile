# Local development. Ports and hostnames come from gerry; nothing is hardcoded.
PG_PORT = $(shell gerry port --owner pock-drive/postgres -q)

.PHONY: dev services services-down test test-api test-worker test-web build build-gpui

dev:            ## everything: Postgres + RustFS, worker, API, SPA
	./scripts/dev.sh

services:       ## just the containers
	./scripts/dev-services.sh

services-down:
	./scripts/dev-services.sh down

test: test-api test-worker test-web

test-api:       ## Go unit + e2e (needs `make services`)
	cd api && go vet ./... && DRIVE_TEST_DATABASE_URL="postgres://drive:drive-local@127.0.0.1:$(PG_PORT)/drive?sslmode=disable" go test -count=1 -timeout 30m ./...

test-worker:
	cd worker && uv run pytest -q

test-web:
	cd web && npm run -s typecheck && npm test -- --run

build:
	cd web && npm run build
	cd api && go build -o bin/drive-api ./cmd/drive-api

build-gpui:     ## build the Rust GPUI WASM frontend (ui/dist-app) and Go drive-api
	cd ui && make app
	cd api && go build -o bin/drive-api ./cmd/drive-api
