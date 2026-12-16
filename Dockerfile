# syntax=docker/dockerfile:1
#
# llm-hops in a container: one static binary on distroless, run as a non-root user, the SQLite file on
# the volume /data. Built and pushed to ghcr.io/yauhenbichel/llm-hops by .github/workflows/release.yml on
# a version tag; CI builds it and checks it answers on every pull request.
#
#   docker run -d --name llm-hops -p 11602:11602 -v llm-hops-data:/data \
#     -e LLM_HOPS_TOKEN=... ghcr.io/yauhenbichel/llm-hops
#
# It listens on 0.0.0.0 inside the container, so set LLM_HOPS_TOKEN whenever the port is reachable from
# other machines. docs/compose.yaml runs it with Docker Compose. A configuration file can be mounted and named: `... llm-hops serve -config /data/hops.toml`.

FROM --platform=$BUILDPLATFORM golang:1.25 AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
      go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/llm-hops ./cmd/llm-hops \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/llm-hops /llm-hops
# The image's /data belongs to the nonroot user (65532), so a new named volume does too.
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
VOLUME /data
EXPOSE 11602
# No shell or curl in distroless, so the binary checks itself. It asks 127.0.0.1:11602: a container started
# with another -listen port needs its own --health-cmd.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/llm-hops", "health", "-q", "-timeout", "4s"]
ENTRYPOINT ["/llm-hops"]
CMD ["serve", "-listen", "0.0.0.0:11602", "-db", "/data/hops.db"]
