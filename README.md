# check-host — community server checking with donated nodes

A self-hostable, **open** alternative to check-host.net: everyone can **donate a node**
by running a tiny client on their server, PC or Android phone. The central server fans
checks (ping / HTTP / TCP / UDP / DNS) out to all donated nodes and shows their results
in the familiar check-host style UI.

```
 ┌──────────────┐   WebSocket    ┌─────────────┐
 │   Server     │◄──────────────►│  Node (any  │
 │  (Go + web)  │   tasks        │  OS/device) │
 └──────┬───────┘   results      └─────────────┘
        │  REST + static UI
        ▼
   Browser (check-host style table)
```

## Quick start

### Run the server

```sh
# from the repo root: serve the web UI + API on :8437
./scripts/run-server.sh            # or: go run ./cmd/server
# custom port / db / web dir
go run ./cmd/server -addr :8080 -db data.db -web ./web
# enable the admin API
ADMIN_TOKEN=change-me go run ./cmd/server
```

Open `http://localhost:8437/`, type a host and hit **Ping**. Results stream in live
from every connected node.

### Donate a node (the whole point!)

**Windows** — download `check-host-node-windows-amd64.exe` from
[Releases](https://github.com/sinaspooler/check-host/releases), put it next to
`scripts/run-node.bat` and double-click the script. Done.

**Linux / macOS** — same idea: `scripts/run-node.sh` downloads the right binary and
runs it. To keep it running forever:

```sh
sudo ./scripts/run-node.sh --service   # installs a systemd unit
```

**Linux servers — one-click install** — the installer downloads the binary from
Releases and registers a real service (systemd, or OpenRC on Alpine, with a
nohup fallback otherwise). It is idempotent: re-running it updates the binary
and restarts the service.

Ubuntu / Debian:

```sh
curl -fsSL https://raw.githubusercontent.com/sinaspooler/check-host/v0.3.0/scripts/install-node.sh | sh -s -- --server wss://your-host.example/ws/node
```

Alpine (busybox `wget` instead of curl):

```sh
wget -qO- https://raw.githubusercontent.com/sinaspooler/check-host/v0.3.0/scripts/install-node.sh | sh -s -- --server wss://your-host.example/ws/node
```

Fedora / CentOS / Arch — the same `curl -fsSL … | sh -s -- --server …` one-liner
as Ubuntu/Debian.

`--name my-node` gives the node a display name; `--uninstall` (plus `--purge`
to also wipe the node identity) removes it. The server-side guide — reverse
proxy, firewall, admin API, geo/xray mirror env vars — lives in
[docs/DEPLOY.md](docs/DEPLOY.md).

> Security note: the `curl | sh` flow relies on GitHub HTTPS alone — releases
> do not ship checksum files yet. A future release should add a `checksums.txt`
> artifact so installers can verify what they download.

**Android** — four APKs are published, one per common ABI (`arm64-v8a`,
`armeabi-v7a`, `x86_64`, `x86`); take the APK that matches your phone, enter
the server URL and press **Start node**. The app keeps a foreground service
alive.

The client stores its identity in `%APPDATA%\check-host-node\config.json`
(Windows) or `~/.config/check-host-node/config.json` (Linux) and reconnects with the
same node id. Point it somewhere else with `-server ws://your-host/ws/node`.

> Nodes start as **trial** and become publicly listed after a few successful checks.
> The server never asks donated machines to probe private/loopback targets (SSRF-safe).

## Server API

| Endpoint | Description |
|---|---|
| `POST /api/check` | `{probe: ping\|http\|tcp\|udp\|dns, target, port?, max_nodes?}` → `{request_id, ...}` |
| `GET /api/check/{id}` | report with one row per node (status, rtt, resolved IP) |
| `GET /api/nodes` | active node list (country, city, ISP, ASN) |
| `GET /api/health` | liveness + connected node count |
| `WS /ws/node` | donated nodes connect here (JSON messages, see `internal/proto`) |
| `GET /admin/api/nodes` + `/admin/api/node/{id}/{ban\|unban}` | admin (needs `X-Admin-Token`) |

Reports are permanent links: `http://your-host/?report=<request_id>`.

## Building from source

```sh
# clients (cross-compile from any machine with Go 1.25+)
GOOS=windows GOARCH=amd64 go build -o node.exe ./cmd/client
GOOS=linux   GOARCH=amd64 go build -o node     ./cmd/client

# Android: the Go agent is packaged as a native library; no NDK needed
GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -o client-android/app/src/main/jniLibs/arm64-v8a/libclient.so ./cmd/client
cd client-android && gradle :app:assembleDebug   # → app-debug.apk
# since v0.3.0 the Android agent is built for all four common ABIs
# (GOARCH arm64, arm, amd64, 386 → jniLibs arm64-v8a, armeabi-v7a, x86_64, x86)
# and CI publishes one APK per ABI

# server
go build -o server ./cmd/server
```

Tag a release (`git tag v0.1.0 && git push --tags`) and GitHub Actions builds every
artifact (Windows EXE, Linux binaries, macOS, Android APK) automatically.

## Xray config testing

Xray checks use only explicitly trusted nodes. Configure the server's
`XRAY_TRUSTED_NODE_IDS` environment variable as a comma-separated list of exact,
full node IDs, for example `XRAY_TRUSTED_NODE_IDS=id-from-admin,id-from-admin-2`.
The server does not fall back to another node when this list is empty or none of
the listed nodes are available. Choose trusted IDs deliberately and keep this
setting private; it controls which donated machines receive Xray configurations.

Xray testing requires compatible, upgraded clients. Older clients do not support
the Xray task protocol and cannot run these checks. Upgrade the clients whose IDs
are trusted before enabling Xray checks.

## Privacy & abuse

- Nodes run checks **only** against public internet targets; private ranges are refused server-side.
- Node identities are random ids + tokens; the server stores only the node's exit IP geo (country/city/ASN/ISP).
- Admins can ban misbehaving nodes; trial gating slows fake-node spam.
- Xray configurations and their embedded credentials are sensitive. Send Xray checks only to the exact node IDs listed in `XRAY_TRUSTED_NODE_IDS`, and trust those node operators with the configuration. The server does not select unapproved nodes as a fallback.
- Legacy Xray report data may contain information produced by older client behavior and may not reflect the current trusted-node restrictions. Treat existing reports as historical data; the restriction governs new Xray task dispatches.

## License

MIT — see [LICENSE](LICENSE).
