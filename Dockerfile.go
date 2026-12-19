# The Go server (go/) in place of the Node one: the same app (public/), data folder (/data), port, user and
# healthcheck as Dockerfile, with one static binary instead of Node. `make up-go` builds and starts it.
# For the Raspberry Pi from another computer (the Pi itself builds its own arm64 natively):
#   docker buildx build --platform linux/arm64 -f Dockerfile.go -t organizer-go --load .
# The binary is compiled for the target on the build machine's own platform (no emulation needed).

# BIN_FROM=prebuilt (make up-go PREBUILT=1): the binary compiled on the host by make go-build, for a Docker whose disk
# has no room for the Go image; the build stage is then skipped (BuildKit builds only the stages used).
ARG BIN_FROM=build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go/go.mod go/go.sum ./
RUN go mod download
COPY go/cmd ./cmd
COPY go/internal ./internal
COPY VERSION ./
# CGO off: pure Go SQLite (modernc.org/sqlite), a static binary that runs on alpine as on anything else. The version
# stamped in it is VERSION's, as make go-build does (the prebuilt binary has it already).
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-s -w -X organizer/internal/tokens.BuildVersion=$(cat VERSION)" -o /out/organizer ./cmd/organizer

FROM scratch AS prebuilt
ARG TARGETARCH
COPY go/bin/organizer-linux-${TARGETARCH} /out/organizer

FROM ${BIN_FROM} AS bin

FROM alpine:3.21

ENV DATA_DIR=/data \
    PORT=8080

WORKDIR /app
# The binary finds public/, VERSION and CHANGELOG.md next to itself.
COPY VERSION CHANGELOG.md ./
COPY public ./public
COPY thunderbird ./thunderbird
COPY --from=bin /out/organizer ./organizer

# uid/gid 1000 as the node user of the Node image: the data folder made by one is the other's (make restore chowns
# to 1000:1000).
RUN addgroup -g 1000 organizer && adduser -D -H -u 1000 -G organizer organizer \
    && mkdir -p /data && chown organizer:organizer /data
USER organizer
VOLUME ["/data"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1

# Maintenance commands: docker compose exec app /app/organizer users (make users GO=1).
CMD ["/app/organizer"]
