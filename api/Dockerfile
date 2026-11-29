# drive-api with the built SPA. Build from the repo root:
#   docker build -f api/Dockerfile .
# Optional Rosetta WASM preview component:
#   docker build -f api/Dockerfile --build-arg ROSETTA_IMAGE=ghcr.io/nano112/olsyn-rosetta-wasm:<tag> .
ARG ROSETTA_IMAGE=alpine:3.22
FROM ${ROSETTA_IMAGE} AS rosetta-src

FROM alpine:3.22 AS rosetta
COPY --from=rosetta-src / /rosetta-in/
RUN mkdir -p /out && if [ -f /rosetta-in/rosetta_component.wasm ]; then cp /rosetta-in/rosetta_component.wasm /out/rosetta_component.wasm; fi

FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
COPY web/vendor/ ./vendor/
RUN npm ci --no-audit --no-fund
COPY web/ ./
COPY --from=rosetta /out/ /tmp/rosetta/
COPY docs/*.md docs/docs.json /src/docs/
RUN if [ -f /tmp/rosetta/rosetta_component.wasm ]; then ROSETTA_COMPONENT=/tmp/rosetta/rosetta_component.wasm npm run build; else npm run build; fi

FROM golang:1.27-alpine AS api
WORKDIR /src/api
COPY api/go.mod api/go.sum ./
RUN go mod download
COPY api/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/drive-api ./cmd/drive-api

FROM golang:1.27-alpine AS geoip
ARG DBIP_MONTH=2026-11
ARG DBIP_SHA256=b69c625515f636ac92112b71df26bb92a5748f648c79bad124ecd9ba1c97bf4a
RUN if wget -q -U "pock-drive-build" -O /tmp/dbip.mmdb.gz "https://download.db-ip.com/free/dbip-city-lite-${DBIP_MONTH}.mmdb.gz"; then \
      echo "${DBIP_SHA256}  /tmp/dbip.mmdb.gz" | sha256sum -c - && gunzip -c /tmp/dbip.mmdb.gz > /dbip-city-lite.mmdb && rm /tmp/dbip.mmdb.gz; \
    else echo "DB-IP ${DBIP_MONTH} unavailable: visitor places off" && : > /dbip-city-lite.mmdb; fi

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=geoip /dbip-city-lite.mmdb /geoip/dbip-city-lite.mmdb
COPY --from=api /out/drive-api /drive-api
COPY --from=web /src/web/dist /web
ENV DRIVE_WEB_DIR=/web \
    DRIVE_GEOIP_DB=/geoip/dbip-city-lite.mmdb \
    DRIVE_LISTEN=0.0.0.0:8080
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/drive-api"]
CMD ["serve"]
