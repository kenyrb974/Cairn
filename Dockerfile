# syntax=docker/dockerfile:1
# Cairn: one static binary on a distroless base, running as a non-root user.
#   docker build -t cairn .
#   docker run --rm cairn version
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X github.com/kenyrb974/cairn/internal/cli.Version=${VERSION}" \
    -o /out/cairn ./cmd/cairn && mkdir /out/state

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.title="Cairn" \
      org.opencontainers.image.description="Control panel for hosters: billing, game panels, Proxmox and network in one view" \
      org.opencontainers.image.source="https://github.com/kenyrb974/Cairn" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/cairn /usr/local/bin/cairn
# The licenses ask that they follow the program, in derived images too.
COPY LICENSE NOTICE THIRD-PARTY-LICENSES /usr/share/doc/cairn/
# Where extensions live, when a volume is mounted here (docs/INSTALL.md).
COPY --from=build --chown=nonroot:nonroot /out/state /var/lib/cairn
# cairn.json and finance.json are mounted here, read-only. Tokens come from
# the environment, never from the image.
WORKDIR /etc/cairn
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/cairn"]
# TLS is expected from a reverse proxy in front of the container, and the
# console refuses to start until an account exists (cairn user add).
CMD ["web", "-listen", "0.0.0.0:8080", "-tls-proxy", "-refresh", "15m"]
