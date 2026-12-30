# Deploying llm-hops

One binary, one SQLite file, one port on loopback. Reach it through an SSH tunnel or put an authenticating
reverse proxy in front; the API has no accounts.

## A user service with systemd

```toml
# ~/.config/llm-hops/hops.toml   (llm-hops config > hops.toml prints a documented example)
listen = "127.0.0.1:11602"
db = "/home/me/.local/share/llm-hops/hops.db"
keep_days = 30
tail = ["/home/me/yllm-gateway/var/requests.jsonl"]
from_start = true
```

```ini
# ~/.config/systemd/user/llm-hops.service
[Unit]
Description=llm-hops: every hop of a request through the local LLM system
After=network.target

[Service]
ExecStart=%h/.local/bin/llm-hops serve -config %h/.config/llm-hops/hops.toml
# Environment=LLM_HOPS_TOKEN=...   when the page must be guarded; or `token` in the file (mode 600)
Restart=always
RestartSec=3
MemoryMax=512M
Nice=5

[Install]
WantedBy=default.target
```

```bash
mkdir -p ~/.local/bin ~/.local/share/llm-hops ~/.config/llm-hops
cp llm-hops-linux-amd64 ~/.local/bin/llm-hops
llm-hops config > ~/.config/llm-hops/hops.toml   # then edit it
systemctl --user daemon-reload
systemctl --user enable --now llm-hops.service
journalctl --user -u llm-hops -f
```

## A token

With `token` set (or `LLM_HOPS_TOKEN` in the unit's environment), every call but the health check needs it:
senders put `Authorization: Bearer <token>` on their posts (the CLI takes `-token` or `LLM_HOPS_TOKEN`), and a
browser opens the page once as `http://127.0.0.1:11602/#token=<token>`, which sets a cookie for thirty days.
Behind an SSH tunnel on loopback the token is optional; on anything wider it is not.

## Metrics, export, restore

`GET /metrics` is Prometheus text: requests, errors, model switches and percentiles per hop and per model
over the last five minutes, plus spans received and rejected since start.

```bash
llm-hops export -db hops.db > spans.jsonl            # every span, oldest first
llm-hops import spans.jsonl -to http://127.0.0.1:11602   # into another server; the same span never doubles
```

Spans older than `keep_days` are rolled up into one row per day and model (requests, errors, tokens, the
day's p50 and p95) and dropped, every ten minutes. The stats view then shows the rolled-up days too, marked
approximate: a percentile over rolled-up days is a request-weighted mean of the days' percentiles.

## Limits and the size of the file

| Setting | Default | What it does |
|---|---|---|
| `max_spans_per_trace` (`-max-spans-per-trace`) | 5000 | spans one trace may hold. Further spans of that trace are dropped: the sender's answer carries `dropped` and a `note`, and `llm_hops_spans_dropped_total` counts them. A span sent again still replaces its earlier self. `0` removes the cap; `/stats` and `/flow` then take about 0.3 s for a trace of 20 000 spans |
| `otlp_to` (`-otlp-to`) | empty (off) | send every span on to this OpenTelemetry Collector, see [integrations.md](integrations.md#sending-spans-on-to-opentelemetry). Keys go in the environment variable `OTEL_EXPORTER_OTLP_HEADERS` |
| `otlp_settle` (`-otlp-settle`) | `30s` | with `otlp_to`: how long a trace must be quiet before it is sent |
| `max_db_mb` (`-max-db-mb`) | 0 (off) | when the data is larger, whole days are rolled up and dropped, oldest first, before `keep_days` would. The current day is never touched; a warning is logged when it alone is larger |

Fixed limits: an id (`trace_id`, `span_id`, `parent_id`) is at most 64 bytes without control characters, and a
longer one is rejected (up to v0.2.4 it was cut to 64, which merged traces and could not be looked up).
`start_ms` is not negative and at most a day ahead of the server's clock; a span lasts at most 24 hours. A
filter value (`q`, `model`, ...) is at most 200 bytes.

The first start after an update adds an index to the file (a few seconds for a million spans; it is logged)
and every start checks the file with `PRAGMA quick_check`, refusing a damaged one with the reason.

A file made by this version gives room back to the disk after every prune. A file made by v0.2.4 or older
cannot (SQLite fixes that when the file is made) and the server says so at the start. To change it once:

```bash
systemctl --user stop llm-hops
llm-hops vacuum -db ~/.local/share/llm-hops/hops.db   # needs free disk of about the file's size
systemctl --user start llm-hops
```

`from_start` reads the whole log on the first run (the same line never makes two traces, so a restart is
safe) and follows it from then on. Drop it if you want history to start now.

## Docker

The image `ghcr.io/yauhenbichel/llm-hops` holds the static binary on distroless, for linux/amd64 and
linux/arm64, and runs as the non-root user 65532. Each release tag pushes `X.Y.Z`, `X.Y` and `latest`. By
default it runs `serve -listen 0.0.0.0:11602 -db /data/hops.db`, so keep `/data` on a volume. A new named
volume takes the image's ownership of `/data`; a host directory mounted there instead must be writable by
65532 (`chown 65532:65532 dir`, or `--user` with your own uid):

```bash
docker run -d --name llm-hops --restart unless-stopped \
  -p 127.0.0.1:11602:11602 -v llm-hops-data:/data \
  ghcr.io/yauhenbichel/llm-hops:latest
```

`-p 127.0.0.1:11602:11602` keeps the port on the host's loopback, as the binary does by default. To reach
it from other machines, publish the port more widely and set a token: `-e LLM_HOPS_TOKEN=...`, or
`--env-file` with a file of mode 600. The server warns at startup when it listens beyond loopback without
one. With a configuration file, put it on the volume and name it:
`docker run ... ghcr.io/yauhenbichel/llm-hops serve -config /data/hops.toml` (the file's `listen` must then
be `0.0.0.0:11602`, and `db` a path under `/data`).

Commands other than `serve` work the same way, for example
`docker exec llm-hops /llm-hops version`. A backup is `docker cp llm-hops:/data/hops.db .` with the
container stopped, or `llm-hops export` against the running server.

**Health.** The image has no shell or `curl`, so its `HEALTHCHECK` runs the binary itself:
`llm-hops health` exits 0 when `GET /api/v1/health` answers ok (that route never needs the token).
`docker ps` shows the container as `healthy` within about ten seconds. The check asks
`127.0.0.1:11602`; a container started with another `-listen` port needs
`--health-cmd '["/llm-hops","health","-to","http://127.0.0.1:PORT"]'`. Outside Docker the same command works
against any server: `llm-hops health -to http://host:11602`.

**Compose.** [compose.yaml](compose.yaml) runs it with the data on a named volume, the port on the host's
loopback, the token from an optional `llm-hops.env`, and yllm-gateway's log directory mounted read-only and
followed with `-tail`. Other services wait for it with `depends_on: {llm-hops: {condition: service_healthy}}`
and reach it by name at `http://llm-hops:11602`.

**OpenTelemetry from other containers.** Point the exporter at the container's name, on the same Compose or
Docker network: `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://llm-hops:11602/v1/traces` with
`OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=http/json` (see [integrations.md](integrations.md#sending-spans)).

**MCP.** An assistant on the host reaches the server through the container, so nothing needs installing:
`claude mcp add llm-hops -- docker exec -i llm-hops /llm-hops mcp`. The `-i` matters: MCP talks over stdin.
In a client's JSON configuration that is `"command": "docker", "args": ["exec", "-i", "llm-hops", "/llm-hops", "mcp"]`.
The server inherits the container's `LLM_HOPS_TOKEN`, so a token needs no extra flag.

**Ollama's model loads** (`-ollama-journal`) need `journalctl` and the host's journal, which the container
has neither of: run that part with the binary on the host for now (#59).

Build it yourself with `docker build -t llm-hops .`, which needs only the repository.

## From another machine

Run the server where the page is read, and the adapter where the log is:

```bash
llm-hops tail /path/to/requests.jsonl -to http://127.0.0.1:11602 -from-start
```

## The setup on the author's server

The gateway logs to `~/yllm-gateway/var/requests.jsonl`. llm-hops runs as the unit above on port 11602
of the loopback interface, the SSH tunnel from the laptop forwards the same port, and the page is read at
http://127.0.0.1:11602/ on the laptop. The server has 128 GB of unified memory that belongs to the models;
llm-hops uses about 20 MB of it.

## Upgrading

Replace the binary and restart the unit (with Docker: `docker pull`, then remove and run the container again
on the same volume). The schema is created if missing and never migrated destructively.
