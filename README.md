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
# switch on "Sign in with Google" (needs https + the Google credentials)
CH_BASE_URL=https://your-host CH_GOOGLE_CLIENT_ID=… CH_GOOGLE_CLIENT_SECRET=… go run ./cmd/server
```

Open `http://localhost:8437/`, type a host and hit **Ping**. Results stream in live
from every connected node. Loading the page runs nothing: every check is one of
the day's tests (see below).

### Donate a node (the whole point!)

**Windows** — download `check-host-node-windows-amd64.exe` from
[Releases](https://github.com/Sep121/check-host/releases), put it next to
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
curl -fsSL https://raw.githubusercontent.com/Sep121/check-host/v0.3.0/scripts/install-node.sh | sh -s -- --server wss://your-host.example/ws/node
```

Alpine (busybox `wget` instead of curl):

```sh
wget -qO- https://raw.githubusercontent.com/Sep121/check-host/v0.3.0/scripts/install-node.sh | sh -s -- --server wss://your-host.example/ws/node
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
| `POST /api/check` | `{probe: ping\|http\|tcp\|udp\|dns\|xray, target, port?, max_nodes?}` → `{request_id, quota, ...}`. Each call is one test against the caller's daily limit; over the limit it answers `429` with `Retry-After` |
| `GET /api/check/{id}` | report with one row per node (status, rtt, resolved IP) |
| `GET /api/me` | who is signed in, the plan and the tests left, what a payment buys, which logins the site offers |
| `POST /api/buy` | signed in: opens a crypto payment for one month → `{url, order}`; the browser is sent to Heleket's payment page |
| `GET /api/order/{id}` | how one of the caller's payments is going (`pending`, `paid`, `failed`); asks Heleket for a pending one |
| `POST /pay/heleket/callback` | where Heleket announces a payment; the report is believed only with a valid signature |
| `GET /auth/google/start` | begin a sign-in (OpenID Connect); Google returns to `/auth/google/callback` |
| `POST /auth/logout` | end the session |
| `GET /api/nodes` | active node list (country, city, ISP, ASN) |
| `GET /api/health` | liveness + connected node count |
| `WS /ws/node` | donated nodes connect here (JSON messages, see `internal/proto`) |
| `GET /admin/api/nodes` + `/admin/api/node/{id}/{ban\|unban}` | admin (needs `X-Admin-Token`) |
| `GET /admin/api/users`, `POST /admin/api/user/{account}/{plan\|ban\|unban}` | admin: accounts and their plans (needs `X-Admin-Token`) |
| `GET /admin/api/orders` | admin: every payment, newest first (needs `X-Admin-Token`) |

Reports are permanent links: `http://your-host/?report=<request_id>`. Reading a
report is free.

## Accounts, daily limits and paid plans

Every check is one **test**. Each visitor has a daily allowance of free tests
(`CH_FREE_DAILY_LIMIT`, default 5) that resets at 00:00 UTC — counted per IP
address when not signed in, and per account when signed in.

A **paid plan** holds more: one payment of `CH_PRO_PRICE` USD (default 1) buys a
month of `CH_PRO_DAYS` days (default 30) with `CH_PRO_TESTS` tests (default 500).
The next payment buys the month after it, unless the current month's tests are
used up already, in which case the new month starts at once. Tests not used in
their month do not carry over. While a plan runs, a test comes out of the month
first and then out of the free ones for the day.

A check that does not start — over the limit, an invalid target, no node
online — never uses up a test.

Signing in is **Sign in with Google** (OpenID Connect, see
`internal/server/auth`). It stays off until its credentials are set.

Payments are taken by **Heleket** in crypto (`internal/server/heleket`): the
signed-in user is sent to Heleket's payment page, and the month is granted when
Heleket's signed callback reports the money arrived — once, however many times
the report is delivered. Buying needs an account, and payments stay off until
`CH_HELEKET_MERCHANT` and `CH_HELEKET_API_KEY` are set. The settings and where
the credentials come from are in [docs/DEPLOY.md](docs/DEPLOY.md), section 11.
An operator who takes a payment by hand records it with
`POST /admin/api/user/{account}/plan {"days":30}`; the account key is listed by
`GET /admin/api/users`, and every payment by `GET /admin/api/orders`.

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

## Xray config testing (next release)

The probe layer is pluggable (`internal/probes`): implement
`probes.Probe{Name(), Run(task)}` and register it — the protocol, dispatcher and UI
already carry arbitrary probe names (`"xray"` is reserved server-side and answers
with a friendly "next release" error). Planned client behaviour: accept a config
URI (vmess/vless/trojan/ss), boot a bundled xray-core with that config, measure
connect/auth/latency through the local inbound, report like a ping.

## Privacy & abuse

- Nodes run checks **only** against public internet targets; private ranges are refused server-side.
- Node identities are random ids + tokens; the server stores only the node's exit IP geo (country/city/ASN/ISP).
- Accounts (optional sign-in) store what the login provider reports — name, profile picture URL and, for Google, the verified email address — plus the plan status. Each session records the IP address and browser it was opened from; session cookies are `HttpOnly`, `Secure` and `SameSite=Lax`, and only a hash of the session token is stored.
- Admins can ban misbehaving nodes and accounts; trial gating slows fake-node spam, and the daily limit caps how much any one visitor can ask of the donated nodes.

## License

MIT — see [LICENSE](LICENSE).
