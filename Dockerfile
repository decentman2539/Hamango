ARG RUNTIME_IMAGE=debian:trixie-slim
FROM node:22-alpine AS frontend
WORKDIR /src/web
COPY web/package*.json ./
RUN npm ci
COPY CHANGELOG.md /src/
COPY web/ ./
RUN npm run build

FROM golang:1.26-trixie AS backend
RUN apt-get update && apt-get install -y --no-install-recommends libavif-dev libwebp-dev libjpeg62-turbo-dev liblcms2-dev curl make patch && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY scripts/native-go.sh ./scripts/
COPY internal/archive/png ./internal/archive/png
COPY internal/archive/deflate ./internal/archive/deflate
RUN sh scripts/native-go.sh prepare
COPY go.mod go.sum ./
ARG GOPROXY
RUN go mod download
COPY internal ./internal
COPY cmd ./cmd
COPY VERSION version.go ./
ARG VERSION
ARG REVISION
RUN test "$VERSION" = "$(cat VERSION)" && test -n "$REVISION" && CGO_ENABLED=1 sh scripts/native-go.sh build -trimpath -ldflags "-X main.revision=$REVISION" -o /out/hamango ./cmd/hamango

FROM ${RUNTIME_IMAGE} AS runtime
ARG RUNTIME_APT_MIRROR
RUN set -eu; \
    set -- curl poppler-utils libavif16 libwebp7 libjpeg62-turbo liblcms2-2; \
    sources=/etc/apt/sources.list.d/debian.sources; \
    if [ -n "${RUNTIME_APT_MIRROR:-}" ]; then \
        sed -i.orig "s|^URIs: http://deb.debian.org/|URIs: $RUNTIME_APT_MIRROR/|" "$sources"; \
        if ! (apt-get -o Acquire::http::Timeout=10 --error-on=any update && \
              apt-get -o Acquire::http::Timeout=10 install --download-only -y --no-install-recommends "$@"); then \
            echo "Runtime APT mirror failed, retrying with Debian sources" >&2; \
            mv "$sources.orig" "$sources"; \
        fi; \
    fi; \
    if [ ! -f "$sources.orig" ]; then apt-get --error-on=any update; fi; \
    apt-get install -y --no-install-recommends "$@"; \
    if [ -f "$sources.orig" ]; then mv "$sources.orig" "$sources"; fi; \
    rm -rf /var/lib/apt/lists/*; \
    install -d -o 65532 -g 65532 /data /books
WORKDIR /app

FROM runtime AS configured
ARG RUNTIME_TIMEZONE
RUN if [ -n "${RUNTIME_TIMEZONE:-}" ]; then \
      test -f "/usr/share/zoneinfo/$RUNTIME_TIMEZONE" && \
      ln -snf "/usr/share/zoneinfo/$RUNTIME_TIMEZONE" /etc/localtime; \
    fi
COPY LICENSE /usr/share/doc/hamango/LICENSE
# Keep small codec allocations in two reusable arenas as Go moves work
# between threads. Return large buffers to the OS between pages.
ENV MALLOC_MMAP_THRESHOLD_=262144 MALLOC_ARENA_MAX=2
ARG VERSION
ARG REVISION
LABEL org.opencontainers.image.version=$VERSION org.opencontainers.image.revision=$REVISION
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=4s CMD curl -fsS http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["hamango"]
CMD ["-listen", ":8080", "-library", "/books", "-database", "/data/catalog.sqlite"]

FROM configured AS checked-application
COPY web/dist ./web/dist
COPY .local/check-server /usr/local/bin/hamango

FROM configured AS checked-frontend
COPY web/dist ./web/dist
COPY --from=backend /out/hamango /usr/local/bin/hamango

FROM configured AS application
COPY --from=frontend /src/web/dist ./web/dist
COPY --from=backend /out/hamango /usr/local/bin/hamango
