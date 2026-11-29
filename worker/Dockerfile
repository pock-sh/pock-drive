# drive-worker: extraction, thumbnails, previews, embeddings and transforms.
# Build from the repo root:
#   docker build -f worker/Dockerfile .
FROM ghcr.io/astral-sh/uv:0.9.5 AS uv

# rosetta's WASI component (Nano112/olsyn-rosetta): Revit, USD and glTF
# previews. A scratch image holding /rosetta_component.wasm, pinned by digest;
# the worker precompiles it on first use (preview.rosetta_component).
ARG ROSETTA_IMAGE=alpine:3.22
FROM ${ROSETTA_IMAGE} AS rosetta-src
FROM alpine:3.22 AS rosetta
COPY --from=rosetta-src / /rosetta-in/
RUN mkdir -p /opt/rosetta && if [ -f /rosetta-in/rosetta_component.wasm ]; then cp /rosetta-in/rosetta_component.wasm /opt/rosetta/rosetta_component.wasm; fi

# LibreDWG's dwg2dxf, so DWG drawings get previews (converted to DXF first).
# Debian doesn't package it; build the GNU release once (cached in buildcache).
FROM python:3.13-slim AS libredwg
ARG LIBREDWG_VERSION=0.13.3
RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential ca-certificates curl xz-utils \
 && rm -rf /var/lib/apt/lists/*
RUN curl -fsSL "https://ftp.gnu.org/gnu/libredwg/libredwg-${LIBREDWG_VERSION}.tar.xz" | tar -xJ -C /tmp \
 && cd "/tmp/libredwg-${LIBREDWG_VERSION}" \
 && ./configure --prefix=/opt/libredwg --disable-bindings --disable-python --disable-static \
 && make -j"$(nproc)" -C src && make -j"$(nproc)" -C programs \
 && make -C src install-strip && make -C programs install-strip \
 && /opt/libredwg/bin/dwg2dxf --version

FROM python:3.13-slim AS runtime
COPY --from=uv /uv /usr/local/bin/uv
# fonts: ezdxf draws DXF/DWG text with real glyphs instead of boxes.
# ffmpeg: video poster frames, size and length (preview/video.py), keyframes
# and audio windows for search (media.py).
# tesseract-ocr: text in scanned PDF pages and pictures (ocr.py; English data).
# libreoffice-*-nogui: legacy .doc/.xls/.ppt, OpenDocument and RTF converted to
# OOXML for their text (extract.convert_office); no Java, no GUI.
RUN apt-get update \
 && apt-get install -y --no-install-recommends fonts-dejavu-core ffmpeg tesseract-ocr \
      imagemagick-7.q16 libmagickcore-7.q16-10-extra \
      libreoffice-writer-nogui libreoffice-calc-nogui libreoffice-impress-nogui \
 && magick -version | grep -F "ImageMagick 7." \
 && rm /etc/ImageMagick-7/policy.xml \
 && rm -rf /var/lib/apt/lists/*
COPY --from=libredwg /opt/libredwg/bin/dwg2dxf /opt/libredwg/bin/dwg2dxf
COPY --from=libredwg /opt/libredwg/lib /opt/libredwg/lib
RUN echo /opt/libredwg/lib > /etc/ld.so.conf.d/libredwg.conf && ldconfig && /opt/libredwg/bin/dwg2dxf --version
COPY --from=rosetta /opt/rosetta/ /opt/rosetta/
# XDG_CACHE_HOME: the drive user has no home; ezdxf keeps its font cache there.
ENV UV_COMPILE_BYTECODE=1 UV_LINK_MODE=copy UV_PYTHON_DOWNLOADS=never \
    PATH=/app/.venv/bin:/opt/libredwg/bin:$PATH \
    XDG_CACHE_HOME=/tmp/.cache
WORKDIR /app
COPY worker/pyproject.toml worker/uv.lock ./
# --extra aec: ifcopenshell (IFC thumbnails) and pye57 (E57 points). Too big for
# laptops, so they're only in the image; the worker skips those previews without them.
RUN uv sync --frozen --no-dev --extra aec --no-install-project
COPY worker/README.md ./
COPY worker/src ./src
ENV MAGICK_CONFIGURE_PATH=/app/src/drive_worker/transforms
RUN test "$(magick -list policy | sed -n '/^Path: /{ /\[built-in\]$/!s/^Path: //p; }')" = "$MAGICK_CONFIGURE_PATH/policy.xml"
RUN uv sync --frozen --no-dev --extra aec
RUN useradd --uid 10001 --no-create-home drive
USER 10001
CMD ["drive-worker"]

# CI runs the worker tests in this image, with the tools they ship with
# (ImageMagick 7, ffmpeg, rosetta, LibreOffice, ...): the runtime plus pytest.
#   docker build -f worker/Dockerfile --target test .
FROM runtime AS test
USER root
# Production mounts an emptyDir over /tmp; here the build's root-owned
# /tmp/.cache would stop wasmtime and LibreOffice writing theirs.
RUN uv sync --frozen --extra aec && rm -rf /tmp/.cache
USER 10001
ENV PYTHONDONTWRITEBYTECODE=1 HOME=/tmp

# The default target stays the runtime image.
FROM runtime
