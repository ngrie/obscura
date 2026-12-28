# Versions match the CI workflow. Builds with BuildKit and with the legacy
# builder alike.
ARG NODE_VERSION=24.21.0
ARG GO_VERSION=1.27.5
ARG ALPINE_VERSION=3.24

FROM node:${NODE_VERSION}-alpine${ALPINE_VERSION} AS frontend
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
# Writes to /src/internal/web/dist.
RUN npm run build

FROM golang:${GO_VERSION}-alpine${ALPINE_VERSION} AS backend
ENV GOTOOLCHAIN=local CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY --from=frontend /src/internal/web/dist/ internal/web/dist/
RUN go build -trimpath -ldflags="-s -w" -o /out/obscura ./cmd/obscura

FROM alpine:${ALPINE_VERSION}
LABEL org.opencontainers.image.source=https://github.com/ngrie/obscura \
    org.opencontainers.image.licenses=AGPL-3.0-only
# ffmpeg also provides ffprobe; the pipeline needs libx264, aac and png.
RUN apk add --no-cache ffmpeg \
    && ffmpeg -hide_banner -encoders | grep -qE ' libx264 ' \
    && addgroup -S -g 10001 obscura \
    && adduser -S -D -H -u 10001 -G obscura -h /nonexistent -s /sbin/nologin obscura \
    && install -d -m 0700 -o obscura -g obscura /data /work
COPY --from=backend /out/obscura /usr/local/bin/obscura
COPY LICENSE /usr/share/licenses/obscura/LICENSE
# Also covers golang.org/x/*, which uses the same license text.
COPY --from=backend /usr/local/go/LICENSE /usr/share/licenses/obscura/go.txt
COPY --from=frontend /src/internal/web/dist/third-party-licenses.txt /usr/share/licenses/obscura/frontend.txt

ENV OBSCURA_LISTEN_ADDR=:8080 \
    OBSCURA_DATA_DIR=/data \
    OBSCURA_WORK_DIR=/work \
    TMPDIR=/work
USER 10001:10001
EXPOSE 8080
VOLUME /data
# busybox wget ships with the base image; the status endpoint is public and
# does not touch sessions.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/api/status || exit 1
ENTRYPOINT ["/usr/local/bin/obscura"]
