# Changelog

All notable changes to llm-hops are recorded in this file. The format follows
[Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

The HTTP API under `/api/v1/` is stable: fields may be added, but nothing is renamed or removed and no
meaning changes. A change that would break a client goes to `/api/v2/`, and `/api/v1/` keeps answering
next to it. `POST /v1/traces` is OpenTelemetry's own path and follows that protocol.

## [Unreleased]

### Added

- OpenTelemetry out: `llm-hops serve -otlp-to URL` (`otlp_to`, `otlp_settle`) sends every span on to a collector
  as OTLP/JSON over HTTP, from a queue in the database that survives a restart and a collector that is down.
  `llm-hops export -otlp-to URL` sends what was stored earlier. `/metrics` has `llm_hops_otlp_*` while it is on.
- `GET /api/v1/openapi.json`. `/api/openapi.json` stays as an alias, and neither needs the token.
- `GET /api/v1/loads` is in the OpenAPI document and the README. A test keeps the document in step with the
  routes the server answers.
- This changelog, and the API stability rule above.
- Releases built by GoReleaser (`.goreleaser.yaml`, `make snapshot`) with `checksums.txt`, and a pull request
  in the Homebrew tap that moves the formula to each new tag (#49).
- Release binaries for Windows, amd64 and arm64: a `.zip` and a bare `.exe` next to the Linux and macOS
  ones. CI runs `goreleaser check` and builds every release platform on each pull request (#28).
- A Docker image, `ghcr.io/yauhenbichel/llm-hops`, for linux/amd64 and linux/arm64: distroless, a non-root
  user, the data on the volume `/data`. Each release tag pushes it, and CI builds it and checks that it
  answers (#29).
- `llm-hops health [-to URL] [-timeout 3s] [-q]`: exits 0 when the server answers. The Docker image's
  `HEALTHCHECK` runs it, and `docs/compose.yaml` runs the image with Compose. docs/deploy.md covers MCP
  through `docker exec -i` and OpenTelemetry from other containers (#58).
- npm packages (`npx llm-hops`): one per platform plus a launcher, built by the release workflow and not
  published yet (#50, #54).
- Issue templates: a bug, an adapter request, a report from a different system (#47).
- How to connect Grok Build and other MCP clients (#48).

### Changed

- The README says what llm-hops is for and when not to use it (#52).

### Fixed

- Requests finish and event streams end on shutdown (#46).
- The stress-test findings: slow reads, writes starved by reads, MCP answers without a size limit (#51).
- The prune test no longer depends on the time of day (#53).

## [0.2.4] - 2026-09-26

### Added

- The model timeline: a band across the traces view with every model load from Ollama's journal as a mark
  and the model in the GPU as the band after it, with a legend and hover; `GET /api/v1/loads`.
- `kind=load|unload|any` on `GET /api/v1/traces`.

### Changed

- The traces list shows requests only, unless `kind` asks for loads.

## [0.2.3] - 2026-09-26

### Added

- `serve -ollama-journal` (or `ollama_journal = true`): every model load in `journalctl -u ollama` becomes a
  trace of its own, with the model's name, the blob and the seconds; `ollama_since` reads the history first.
- The stats count loads and time spent loading apart from requests, with a tile on the flow view.
- The Makefile stamps the version from the git tag.

## [0.2.2] - 2026-09-26

### Added

- The yllm-gateway adapter uses the `trace_id` and span ids of the gateway's log lines, so a trace fed both
  from the log and by the gateway's own spans merges.
- `if_absent` on `POST /api/v1/spans`: log-derived spans are inserted only where nothing exists.

### Changed

- `serve -tail`, `tail` and `import` use `if_absent`, so a service's own spans win whichever arrives first.

## [0.2.0] - 2026-09-26

### Added

- A configuration file (`llm-hops config`) with an optional token; `LLM_HOPS_TOKEN`.
- `GET /metrics` in Prometheus text.
- Daily rollups per model, so the stats reach past the span retention.
- `export`, `import` and `bench`.
- Local or cloud: the stats split requests, errors and tokens by backend and provider, with a live split
  panel on the flow view.
- An OpenTelemetry OTLP/JSON receiver at `POST /v1/traces`: GenAI attributes are mapped and prompt text is
  dropped.
- `llm-hops mcp`: a Model Context Protocol server over stdio with five read-only tools.
- `GET /api/openapi.json`, `docs/integrations.md` and `docs/ROADMAP.md`.

## [0.1.0] - 2026-09-26

### Added

- The first release: one static binary that takes spans over HTTP, keeps them in SQLite, serves traces,
  statistics and a live stream, and shows the page (a flow map with live requests, traces with a waterfall
  each, stats per hop and per model).
- An adapter that follows yllm-gateway's request log.
- A stdlib-only Python SDK in `sdk/python` with a pure ASGI middleware and W3C `traceparent`.
- Binaries for Linux amd64 and arm64 and macOS arm64.

[Unreleased]: https://github.com/YauhenBichel/llm-hops/compare/v0.2.4...HEAD
[0.2.4]: https://github.com/YauhenBichel/llm-hops/compare/v0.2.3...v0.2.4
[0.2.3]: https://github.com/YauhenBichel/llm-hops/compare/v0.2.2...v0.2.3
[0.2.2]: https://github.com/YauhenBichel/llm-hops/compare/v0.2.0...v0.2.2
[0.2.0]: https://github.com/YauhenBichel/llm-hops/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/YauhenBichel/llm-hops/releases/tag/v0.1.0
