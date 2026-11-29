# Multi-stage Pock Drive container (serves embedded GPUI WebGPU UI by default;
# build with --build-arg EMBED_WEB=0 or run with DRIVE_SERVE_WEB=false for headless API-only).
FROM golang:1.24-alpine AS builder
ARG EMBED_WEB=1
WORKDIR /src
COPY api/ ./api/
COPY ui/dist-app/ ./api/internal/webembed/dist/
RUN cd api && if [ "$EMBED_WEB" = "1" ]; then \
      CGO_ENABLED=0 go build -tags embedweb -ldflags="-s -w" -o /out/pock-drive ./cmd/drive-api; \
    else \
      CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/pock-drive ./cmd/drive-api; \
    fi

FROM alpine:3.21
RUN apk add --no-cache ca-certificates ffmpeg tzdata
COPY --from=builder /out/pock-drive /usr/local/bin/pock-drive
ENV DRIVE_LISTEN=0.0.0.0:8080 \
    DRIVE_DB=sqlite \
    DRIVE_STORAGE=disk \
    DRIVE_DATA_DIR=/data \
    DRIVE_AUTH_MODE=local \
    DRIVE_SERVE_WEB=true \
    DRIVE_WEB_URL=""
VOLUME ["/data", "/mounts"]
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/pock-drive", "serve"]
