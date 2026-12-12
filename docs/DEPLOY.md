# Deploying the check-host server

This guide takes you from a bare VPS to a publicly reachable check-host server
with donated nodes connecting over `wss://`.

> **Version note:** the one-click scripts and `check-host-server-web.zip`
> referenced here ship with **v0.3.0**. The scripts download Linux binaries
> that are built statically (CGO_ENABLED=0) from that release onward — older
> releases' `linux/amd64` binaries are glibc-dynamic and will not run on
> Alpine/musl.

## 1. Prerequisites

- One VPS with a **public IP** (Ubuntu 22/24, Debian 12, Alpine 3.19+, Arch,
  Fedora/CentOS all work).
- A **domain** pointing at it (only needed if you want HTTPS/wss — you do:
  donated nodes outside your LAN cannot connect to plain `ws://` usefully).
- Open ports: **80 + 443** for the reverse proxy, or **8437** directly if you
  run without one (plain `ws://`, no TLS — for testing only).

## 2. Install the server (one click)

```sh
curl -fsSL https://raw.githubusercontent.com/sinaspooler/check-host/v0.3.0/scripts/install-server.sh | sh -s --
```

The script (see `scripts/install-server.sh`):

- downloads `check-host-server-linux-<arch>` and `check-host-server-web.zip`
  from GitHub Releases;
- installs the binary to `/opt/check-host/bin/check-host-server` and the web
  UI to `/opt/check-host/web`;
- creates system user `checkhost`, db directory `/opt/check-host/db` (mode
  0700, owned by `checkhost`);
- generates an `ADMIN_TOKEN` into `/etc/default/check-host-server` (mode 600,
  never overwritten on re-runs);
- wires a service: **systemd** on Ubuntu/Debian/Fedora/CentOS/Arch, **OpenRC**
  on Alpine — and health-checks `/api/health` at the end.

Useful flags: `--addr 127.0.0.1:8437`, `--version v0.3.0`, `--uninstall`,
`--uninstall --purge` (also deletes the database with all reports).

### systemd unit (Ubuntu / Arch — installed automatically)

`/etc/systemd/system/check-host-server.service`:

```ini
[Unit]
Description=check-host server (web UI + node hub)
After=network-online.target
Wants=network-online.target

[Service]
User=checkhost
NoNewPrivileges=yes
EnvironmentFile=/etc/default/check-host-server
ExecStart=/opt/check-host/bin/check-host-server -addr :8437 -db /opt/check-host/db/check-host.db -web /opt/check-host/web
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

The flags map 1:1 to `cmd/server` (`-addr` listen address, `-db` bbolt file,
`-web` static UI directory; `-admin-token` defaults to `$ADMIN_TOKEN`).

When upgrading an existing install, keep the existing database file and
service logs if you need their history. The database contains node records
and reports; removing it starts the server with an empty database. The
installer does not migrate or delete existing data during a normal upgrade.

### OpenRC script (Alpine — installed automatically)

`/etc/init.d/check-host-server`:

```sh
#!/sbin/openrc-run
supervisor=supervise-daemon
name="check-host server"
command="/opt/check-host/bin/check-host-server"
command_args="-addr :8437 -db /opt/check-host/db/check-host.db -web /opt/check-host/web"
output_log="/var/log/check-host-server.log"
error_log="/var/log/check-host-server.log"
command_user="checkhost"

depend() { need net; }
# ADMIN_TOKEN / CH_GEO_PROXY come from /etc/conf.d/check-host-server,
# which sources /etc/default/check-host-server (shared with systemd).
```

On Alpine in a container/WSL2 where OpenRC was never initialised, the script
creates `/run/openrc/softlevel` before starting (standard trick); on a real
Alpine VPS that file already exists.

## 3. Admin API (ADMIN_TOKEN)

The token lives in `/etc/default/check-host-server`:

```sh
grep ADMIN_TOKEN /etc/default/check-host-server
```

List all nodes (including trial/banned ones — the public `/api/nodes` only
shows `active` ones):

```sh
curl -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8437/admin/api/nodes
curl -H "X-Admin-Token: $ADMIN_TOKEN" -X POST http://127.0.0.1:8437/admin/api/node/<node-id>/ban
curl -H "X-Admin-Token: $ADMIN_TOKEN" -X POST http://127.0.0.1:8437/admin/api/node/<node-id>/unban
```

If `ADMIN_TOKEN` is empty, every admin request is rejected (`adminOK` refuses
to authenticate against an empty token), while the public API keeps working.
Admin authentication reads `X-Admin-Token` from the request header only; a
token in a URL, query string, or request body is not accepted. Avoid putting
the token in URLs, where it can be recorded in access logs and browser history.

### Enable Xray checks only for trusted nodes

Set `XRAY_TRUSTED_NODE_IDS` in the **server's** environment to a
comma-separated list of the full node IDs approved to run Xray checks. Include
the full ID for every approved node; an empty or unset list disables Xray
checks for all nodes.

```sh
XRAY_TRUSTED_NODE_IDS=full-node-id-1,full-node-id-2
```

For example, add the setting to `/etc/default/check-host-server` and restart
the server. Find node IDs in the admin node list in section 3. This allowlist
only controls Xray task assignment; it does not bypass the node's normal
status and capability checks.

## 4. Geo-IP lookups behind censored networks (CH_GEO_PROXY)

The server resolves each node's country/city/ISP through public geo-IP APIs
(ip-api.com, then ipwho.is / ipapi.co as HTTPS fallbacks). On networks where
those APIs are DNS-poisoned or blocked, point the lookups through a local
proxy by adding to `/etc/default/check-host-server`:

```sh
CH_GEO_PROXY=socks5://127.0.0.1:10808
```

then `systemctl restart check-host-server` (or `rc-service check-host-server
restart`). If unset, the standard `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY`
variables apply instead; lookups that fail degrade gracefully to "unknown".

**Note:** this variable is for the *server's* geo lookups. Donated nodes use
their own chain (ip-api.com → api.ipify.org → icanhazip.com) to learn their
public IP; there is currently no env override for that on the node side.

## 5. Firewall

```sh
# Ubuntu/Debian (ufw)
ufw allow 80,443/tcp

# Fedora/CentOS/RHEL (firewalld)
firewall-cmd --permanent --add-service={http,https}
firewall-cmd --reload

# Alpine (iptables) — the OpenRC script lives in a subpackage:
apk add iptables iptables-openrc
iptables -A INPUT -p tcp -m multiport --dports 80,443 -j ACCEPT
# persist across reboots:
/etc/init.d/iptables save && rc-update add iptables
```

(No reverse proxy / testing setup: allow `8437/tcp` as well.)

## 6. TLS with Caddy (automatic HTTPS + websocket)

Install Caddy, then `/etc/caddy/Caddyfile`:

```caddyfile
your-domain.example {
  reverse_proxy /ws/node* localhost:8437
  reverse_proxy /* localhost:8437
}
```

Caddy obtains and renews certificates automatically and proxies websockets
with no extra configuration. `systemctl reload caddy` (or `rc-service caddy
reload` on Alpine). The address you give to donated nodes is:

```
wss://your-domain.example/ws/node
```

The public `POST /api/check` endpoint allows 10 requests per minute per direct
peer IP. Behind a reverse proxy, the server sees the proxy's IP as the peer,
so clients can share the proxy's limit. Forwarded-IP headers do not affect
this limit; with a single proxy address, the limit applies collectively to
all clients using it.

## 7. Donate a node (one click, per distro)

The node installer downloads the static `check-host-node-linux-<arch>`
binary (amd64/arm64), installs it as `/usr/local/bin/check-host-node`, and
registers a service: systemd (Ubuntu/Debian/Fedora/CentOS/Arch), OpenRC
(Alpine), or a nohup fallback with a clear warning if neither exists.

**Ubuntu / Debian / Fedora / CentOS / Arch** (curl):

```sh
curl -fsSL https://raw.githubusercontent.com/sinaspooler/check-host/v0.3.0/scripts/install-node.sh | sh -s -- --server wss://your-domain.example/ws/node
```

**Alpine** (wget — busybox has no curl by default):

```sh
wget -qO- https://raw.githubusercontent.com/sinaspooler/check-host/v0.3.0/scripts/install-node.sh | sh -s -- --server wss://your-domain.example/ws/node
```

(Not root? The script re-execs itself with sudo automatically. Extra flags:
`--name my-node` for a display name; `--uninstall` / `--uninstall --purge`.)

### Nodes behind censored networks: CH_XRAY_MIRROR

The **xray probe runs on the node** and downloads Xray-core from GitHub
Releases on first xray task. Nodes that cannot reach GitHub directly should
be given a mirror serving the Xray-core release assets verbatim:

```sh
CH_XRAY_MIRROR=https://mirror.example.internal/Xray-core-releases
```

With the mirror set, the node skips the rate-limited GitHub API entirely and
fetches deterministic asset names from the mirror; if every attempt fails it
falls back to an error telling the operator to install the core manually and
point `CH_XRAY_PATH` at it. This env belongs in the **node's** environment
(e.g. `Environment=CH_XRAY_MIRROR=...` in the unit) — not on the server.

## 8. Trial → active

A freshly donated node registers as **trial**. After **3 successful tasks**
(`trialPromotion` in `internal/server/jobs/jobs.go`) it is promoted to
`active` and from then on appears in the public `GET /api/nodes` list — until
then it executes checks but stays hidden. The admin API (section 3) can ban
misbehaving nodes or unban them back to trial.

## 9. Troubleshooting

| Symptom | Check |
|---|---|
| Node service not running | `systemctl status check-host-node` / `rc-service check-host-node status` / `tail -f /var/log/check-host-node.log` |
| Server not starting | `journalctl -u check-host-server -e` / `tail /var/log/check-host-server.log` |
| Server up? | `curl http://127.0.0.1:8437/api/health` → `{"status":"ok","connected_nodes":N,...}` |
| Node connects but stays invisible | It is still **trial** (section 8) or banned — check `/admin/api/nodes` |
| Node in container/WSL, OpenRC "crashed" | The installer pre-creates `/run/openrc/softlevel`; re-run the installer after recreating the container |
| Web UI 404 but API works | `check-host-server-web.zip` was missing at install time; copy the repo's `web/` to `/opt/check-host/web` |
| Node binary "not found"/exit 127 on Alpine | You installed a pre-v0.3.0 glibc-linked binary; use the v0.3.0 release (static builds) |

## 10. Security note on `curl | sh`

The one-click scripts trust GitHub HTTPS only: releases currently ship **no
checksum files**, so the URL scheme (HTTPS + the GitHub release CDN) is the
only integrity guarantee. A future release should add a `checksums.txt`
artifact (sha256 of every asset) so installers can verify downloads before
installing. Until then, if your threat model requires it, verify the binary
yourself before running it.
