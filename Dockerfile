# syntax=docker/dockerfile:1
ARG GO_VERSION=1.27.5
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
# Empty for releases from main; the number itself comes from internal/version/VERSION.
ARG CHANNEL=dev
ARG COMMIT=unknown
ARG DATE=unknown
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    export CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH; \
    go build -trimpath \
    -ldflags="-s -w -X github.com/daknoblo/mcp-pastebin/internal/version.Channel=${CHANNEL} -X github.com/daknoblo/mcp-pastebin/internal/version.Commit=${COMMIT} -X github.com/daknoblo/mcp-pastebin/internal/version.Date=${DATE}" \
    -o /out/mcp-pastebin ./cmd/mcp-pastebin && \
    go build -trimpath -ldflags="-s -w" -o /out/container-init ./cmd/container-init
RUN mkdir -m 0700 /out/appdata

FROM gcr.io/distroless/static:nonroot
WORKDIR /app
COPY --from=builder /out/mcp-pastebin /app/mcp-pastebin
COPY --from=builder /out/container-init /container-init
COPY --from=builder --chown=65532:65532 /out/appdata /appdata
# No MCP_PASTEBIN_*/PASTER_*/TRANSFER_* defaults here: an image default would override the
# legacy settings of existing Compose files. The app defaults to :8080 and /appdata.
ENV TZ=Europe/Berlin TMPDIR=/appdata SQLITE_TMPDIR=/appdata
EXPOSE 8080
VOLUME ["/appdata"]
USER 0:0
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD ["/container-init", "-healthcheck"]
ENTRYPOINT ["/container-init"]
