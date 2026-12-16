# Contributing

Issues and pull requests are welcome. The most useful contributions, in order:

1. **An adapter for a log you have.** `internal/adapters/yllmgateway` is the template: a function from one
   line to its spans, a test with three real lines, and the follower. Ollama's own log, llama.cpp's server,
   vLLM, LiteLLM and Open WebUI all write something that could become traces.
2. **A report from a different system.** A screenshot of the flow view of your setup, and what the page got
   wrong or did not show.
3. **The page.** It is one HTML file, one script and one stylesheet, no build step. Keep it that way: every
   piece of server text goes through `textContent`, never `innerHTML`; colours come from the CSS variables so
   both themes stay right; every chart keeps its hover.

Before a pull request:

```bash
make lint test        # go vet, gofmt, go test -race
make sdk-test         # ruff, mypy --strict, pytest for the Python SDK
```

Keep prompts and completions out of everything: spans, tests, screenshots.

A change someone using llm-hops would notice gets a line under `## [Unreleased]` in
[CHANGELOG.md](CHANGELOG.md). The API under `/api/v1/` only grows: a new field or a new route is fine, but a
rename, a removal or a new meaning goes to `/api/v2/` with `/api/v1/` kept answering. A new route goes into
the OpenAPI document (`internal/server/openapi.go`) too, or `TestEveryRouteIsDocumented` fails.

## Releasing (maintainers)

A tag `vX.Y.Z` on `main` starts `.github/workflows/release.yml`: GoReleaser (`.goreleaser.yaml`) builds
linux, darwin and windows binaries for amd64 and arm64 and puts them, with `checksums.txt`, on the GitHub
release; the Docker image goes to `ghcr.io/yauhenbichel/llm-hops`; then a pull request in
[homebrew-tap](https://github.com/YauhenBichel/homebrew-tap) moves the formula to the tag. Before the tag, rename `## [Unreleased]` in CHANGELOG.md to the version and date, start a
new empty `[Unreleased]`, and update the links at the bottom. `make snapshot` builds the same files locally
without publishing. The workflow needs the repository secret `HOMEBREW_TAP_TOKEN` and fails at its first step without it.
The first push creates the ghcr package as private: make it public once in the package's settings, and
link it to this repository if GitHub has not done so from the image's `org.opencontainers.image.source` label.
