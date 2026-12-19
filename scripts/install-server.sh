#!/bin/sh
# ============================================================
#  check-host server - one-click installer for Linux servers
#
#  Installs the check-host server binary + web UI from GitHub Releases
#  under /opt/check-host, creates a system user, wires it into systemd
#  (Ubuntu/Debian/Fedora/CentOS/RHEL/Arch) or OpenRC (Alpine), generates
#  an ADMIN_TOKEN and health-checks the result. Safe to re-run.
#
#  Pipe-friendly (run as root, or let it re-exec itself via sudo):
#    curl -fsSL https://raw.githubusercontent.com/Sep121/check-host/v0.3.0/scripts/install-server.sh \
#      | sh -s --
#
#  Flags:
#    --addr ADDR      listen address fed to the server's -addr flag
#                     (default :8437; no spaces allowed).
#    --version vX.Y.Z pin the release instead of "latest".
#    --uninstall      stop the service and remove the binary + unit files.
#    --purge          with --uninstall: also delete /opt/check-host/db
#                     (all stored reports!), the env file and the user.
#    -h | --help      this text.
#
#  Security note: the download relies on GitHub HTTPS only; releases do
#  not ship checksum files yet (see docs/DEPLOY.md).
# ============================================================
set -eu

REPO=Sep121/check-host                       # same contract as scripts/run-node.sh:14
SELF_REF=v0.3.0                                   # release tag carrying this script (pipe mode only)
RAW_URL="https://raw.githubusercontent.com/$REPO/$SELF_REF/scripts/install-server.sh"
SRV_DIR=/opt/check-host
SRV_BIN=$SRV_DIR/bin/check-host-server
SRV_WEB=$SRV_DIR/web
SRV_DB=$SRV_DIR/db/check-host.db
ENV_FILE=/etc/default/check-host-server
CONF_D=/etc/conf.d/check-host-server
LOG_FILE=/var/log/check-host-server.log
UNIT=/etc/systemd/system/check-host-server.service
INITD=/etc/init.d/check-host-server
SRV_USER=checkhost
ADDR=:8437
VERSION_ARG=
UNINSTALL=0
PURGE=0

usage() {
  cat <<'USAGE'
check-host server installer (github.com/Sep121/check-host)

Usage:
  install-server.sh [--addr ADDR] [--version vX.Y.Z] [--uninstall [--purge]]

  --addr ADDR     listen address fed to the server's -addr flag (default :8437)
  --version vX.Y.Z pin the release instead of "latest"
  --uninstall     stop the service and remove the binary + unit files
  --purge         with --uninstall: also delete /opt/check-host/db (all
                  stored reports), the env file and the system user

Example (pipe as root, or it re-execs itself with sudo):
  curl -fsSL https://raw.githubusercontent.com/Sep121/check-host/v0.3.0/scripts/install-server.sh | sh -s --
USAGE
}

# ---- flag parsing ------------------------------------------------------
while [ $# -gt 0 ]; do
  case $1 in
    --addr)
      [ $# -ge 2 ] || { echo "install-server.sh: --addr needs a value" >&2; exit 1; }
      ADDR=$2; shift 2 ;;
    --addr=*)
      ADDR=${1#--addr=}; shift ;;
    --version)
      [ $# -ge 2 ] || { echo "install-server.sh: --version needs a value" >&2; exit 1; }
      VERSION_ARG=$2; shift 2 ;;
    --version=*)
      VERSION_ARG=${1#--version=}; shift ;;
    --uninstall)
      UNINSTALL=1; shift ;;
    --purge)
      PURGE=1; shift ;;
    -h|--help)
      usage; exit 0 ;;
    --server|--server=*)
      echo "install-server.sh installs the SERVER; it has no --server flag." >&2
      echo "Use --addr HOST:PORT for the listen address, or install a node with" >&2
      echo "install-node.sh --server wss://your-host/ws/node (see docs/DEPLOY.md)." >&2
      exit 1 ;;
    *)
      echo "install-server.sh: unknown argument: $1" >&2
      usage >&2
      exit 1 ;;
  esac
done

# the listen address is baked into unit files: forbid whitespace/splitting
case $ADDR in
  *[[:space:]]*)
    echo "install-server.sh: --addr must not contain whitespace: '$ADDR'" >&2
    exit 1 ;;
esac
case ${VERSION_ARG:-} in
  "") REL_URL="https://github.com/$REPO/releases/latest/download" ;;
  v[0-9]*.[0-9]*.[0-9]*)
    REL_URL="https://github.com/$REPO/releases/download/$VERSION_ARG" ;;
  *)
    echo "install-server.sh: --version expects vX.Y.Z (got '$VERSION_ARG')" >&2
    exit 1 ;;
esac

# ---- root check (re-exec via sudo when possible) ------------------------
if [ "$(id -u)" != "0" ]; then
  if ! command -v sudo >/dev/null 2>&1; then
    echo "ERROR: this installer needs root privileges (no sudo found). Run it as root." >&2
    exit 1
  fi
  if [ -f "$0" ] && [ -r "$0" ]; then
    echo "==> not root: re-running with sudo"
    exec sudo sh "$0" "$@"
  fi
  echo "==> not root: fetching the installer again and re-running it with sudo"
  exec sudo sh -c '
    set -eu
    url=$1; shift
    if command -v curl >/dev/null 2>&1; then
      curl -fsSL --retry 3 --retry-delay 2 "$url" | sh -s -- "$@"
    else
      wget -qO- "$url" | sh -s -- "$@"
    fi
  ' sh "$RAW_URL" "$@"
fi

# ---- architecture -------------------------------------------------------
case "$(uname -m)" in
  x86_64|amd64)  ARCH=amd64 ;;
  aarch64|arm64)
    echo "ERROR: no release asset for arm64 yet — only check-host-server-linux-amd64 is published." >&2
    echo "Either build from source (go build ./cmd/server) or run this on an amd64 host." >&2
    exit 1 ;;
  *)
    echo "ERROR: no release asset for architecture '$(uname -m)'." >&2
    echo "Server assets published: check-host-server-linux-amd64 (arm64 may follow)." >&2
    exit 1 ;;
esac

# ---- distro detection ---------------------------------------------------
DISTRO=unknown
ID=
ID_LIKE=
if [ -r /etc/os-release ]; then
  # /etc/os-release is a system-provided shell-readable key=value file
  . /etc/os-release
fi
ID=${ID:-}
ID_LIKE=${ID_LIKE:-}
for candidate in "$ID" $ID_LIKE; do   # $ID_LIKE is an intentional word-split list
  case $candidate in
    debian|ubuntu)                      DISTRO=debian ;;
    fedora|centos|rhel|rocky|almalinux) DISTRO=rhel ;;
    alpine)                             DISTRO=alpine ;;
    arch|manjaro)                       DISTRO=arch ;;
  esac
  # never "[ ... ] && break" under set -e: a failed test would abort the script
  [ "$DISTRO" = "unknown" ] || break
done

have_systemd() { [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; }
have_openrc()  { command -v rc-service >/dev/null 2>&1; }

fetch() {   # fetch DEST URL - curl first, wget as fallback
  if command -v curl >/dev/null 2>&1; then
    curl -fL --retry 3 --retry-delay 2 -o "$1" "$2" || {
      echo "ERROR: download failed: $2" >&2; return 1; }
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$1" "$2" || {
      echo "ERROR: download failed: $2" >&2; return 1; }
  else
    echo "ERROR: neither curl nor wget found; download $2 manually." >&2
    return 1
  fi
}

# fails loudly if the downloaded binary cannot execute on this system
# (exit 126/127 typically means a glibc-linked binary on musl/Alpine)
smoke_test() {  # smoke_test BINPATH WHAT
  chmod 0755 "$1" 2>/dev/null || true   # mktemp creates 0600 files
  set +e
  "$1" -h >/dev/null 2>&1               # -h only prints usage; nothing is started
  RC=$?
  set -e
  if [ "$RC" = "126" ] || [ "$RC" = "127" ]; then
    echo "ERROR: the downloaded $2 cannot be executed on this system (exit $RC)." >&2
    echo "This usually means the release binary is dynamically linked against" >&2
    echo "glibc while this distro uses musl (Alpine). The static per-ABI builds" >&2
    echo "ship from v0.3.0 onwards (CGO_ENABLED=0); older releases are affected." >&2
    exit 1
  fi
}

generate_token() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 24
  else
    tr -dc 'a-f0-9' </dev/urandom | head -c 48
  fi
}

unzip_any() {   # unzip_any ZIP DESTDIR - unzip, then python3 as fallback
  if command -v unzip >/dev/null 2>&1; then
    unzip -o -q "$1" -d "$2"
  elif command -v python3 >/dev/null 2>&1; then
    python3 -m zipfile -e "$1" "$2"
  else
    echo "ERROR: need 'unzip' (or python3) to extract the web UI archive." >&2
    return 1
  fi
}

uninstall_server() {
  echo "==> uninstalling check-host server ..."
  if [ -f "$UNIT" ]; then
    systemctl disable --now check-host-server 2>/dev/null || true
    rm -f "$UNIT"
    systemctl daemon-reload 2>/dev/null || true
    echo "==> removed systemd unit $UNIT"
  fi
  if [ -f "$INITD" ]; then
    rc-service check-host-server stop 2>/dev/null || true
    rc-update del check-host-server default 2>/dev/null || true
    rm -f "$INITD"
    echo "==> removed OpenRC script $INITD"
  fi
  rm -f "$SRV_BIN"
  echo "==> removed $SRV_BIN"
  if [ "$PURGE" = "1" ]; then
    rm -rf "$SRV_DIR"
    rm -f "$ENV_FILE" "$CONF_D"
    userdel "$SRV_USER" 2>/dev/null || deluser "$SRV_USER" 2>/dev/null || true
    echo "==> purged $SRV_DIR (including the database with all reports),"
    echo "    $ENV_FILE (ADMIN_TOKEN) and system user '$SRV_USER'"
  else
    echo "==> kept $SRV_DIR/db (all stored reports) and $ENV_FILE (ADMIN_TOKEN)."
    echo "    Re-run with --purge to delete those too."
  fi
  echo "==> check-host server uninstalled."
}

install_server() {
  echo "==> installing check-host server for $DISTRO ($(uname -m) -> linux/$ARCH)"

  # 1. binary ------------------------------------------------------------
  TMP_BIN=$(mktemp /tmp/check-host-server.XXXXXX)
  fetch "$TMP_BIN" "$REL_URL/check-host-server-linux-$ARCH" || {
    rm -f "$TMP_BIN"; exit 1; }
  smoke_test "$TMP_BIN" "server binary"

  # 2. system user (before the db dir is chowned) -------------------------
  if id "$SRV_USER" >/dev/null 2>&1; then
    echo "==> system user '$SRV_USER' already exists"
  elif [ "$DISTRO" = "alpine" ]; then
    adduser -S -D -H -h "$SRV_DIR" -s /sbin/nologin "$SRV_USER"
  else
    useradd --system --user-group \
      --home-dir "$SRV_DIR" --no-create-home --shell /usr/sbin/nologin "$SRV_USER"
  fi
  UGROUP=$(id -gn "$SRV_USER")

  # 3. layout --------------------------------------------------------------
  install -d -m 0755 "$SRV_DIR" "$SRV_DIR/bin"
  install -m 0755 "$TMP_BIN" "$SRV_BIN"
  rm -f "$TMP_BIN"
  # the server writes here; only the service account needs access
  install -d -m 0700 -o "$SRV_USER" -g "$UGROUP" "$SRV_DIR/db"
  echo "==> installed $SRV_BIN"

  # 4. web UI (fail-soft: the API works without it, like the CI xray
  #    packaging in .github/workflows/release.yml) -------------------------
  TMP_WEB=$(mktemp /tmp/check-host-web.XXXXXX)
  if fetch "$TMP_WEB" "$REL_URL/check-host-server-web.zip"; then
    WEB_TMP=$(mktemp -d /tmp/check-host-web-src.XXXXXX)
    unzip_any "$TMP_WEB" "$WEB_TMP"
    # tolerate both layouts: files at the zip root or wrapped in web/
    if [ -f "$WEB_TMP/index.html" ]; then
      WEB_SRC=$WEB_TMP
    elif [ -f "$WEB_TMP/web/index.html" ]; then
      WEB_SRC=$WEB_TMP/web
    else
      WEB_SRC=$WEB_TMP
    fi
    rm -rf "$SRV_WEB"
    install -d -m 0755 "$SRV_WEB"
    cp -r "$WEB_SRC"/. "$SRV_WEB"/
    rm -rf "$WEB_TMP"
    rm -f "$TMP_WEB"
    echo "==> installed web UI in $SRV_WEB"
    if [ ! -f "$SRV_WEB/index.html" ]; then
      echo "WARNING: web archive had no index.html; the UI will 404 until the" >&2
      echo "repo's web/ directory is copied to $SRV_WEB manually." >&2
    fi
  else
    rm -f "$TMP_WEB"
    echo "WARNING: check-host-server-web.zip is not available in this release." >&2
    echo "The API will work, but the web UI will 404 until you copy the repo's" >&2
    echo "web/ directory to $SRV_WEB." >&2
  fi

  # 5. env file with ADMIN_TOKEN (never clobber an existing one) ----------
  # Neither parent is guaranteed to exist: Alpine has no /etc/default
  # (alpine-baselayout does not create it) and systemd distros have no
  # /etc/conf.d - without this the `cat >` below aborts the whole install
  # under set -e before any service is created (seen on alpine:3.19,
  # ubuntu:24.04, debian:12, fedora:41 and archlinux).
  install -d -m 0755 "${ENV_FILE%/*}" "${CONF_D%/*}"
  if [ ! -f "$ENV_FILE" ]; then
    ADMIN_TOKEN=$(generate_token)
    umask 077
    cat > "$ENV_FILE" <<EOF
# check-host server configuration (systemd EnvironmentFile / OpenRC conf.d)
# Deleting or regenerating ADMIN_TOKEN invalidates admin API access.
ADMIN_TOKEN=$ADMIN_TOKEN
# Optional proxy ONLY for the geo-IP lookups, on networks where the geo
# APIs are blocked or DNS-poisoned (see docs/DEPLOY.md):
#CH_GEO_PROXY=socks5://127.0.0.1:10808
# Accounts, daily limits and paid plans (docs/DEPLOY.md section 11). Google
# login stays off until CH_BASE_URL and the client id + secret are set.
#CH_BASE_URL=https://your-domain.example
#CH_FREE_DAILY_LIMIT=5
# One payment buys a month of CH_PRO_TESTS tests for CH_PRO_PRICE USD, taken in
# crypto by Heleket (payments off until CH_HELEKET_MERCHANT and
# CH_HELEKET_API_KEY are both set).
#CH_PRO_PRICE=1
#CH_PRO_TESTS=500
#CH_PRO_DAYS=30
#CH_GOOGLE_CLIENT_ID=
#CH_GOOGLE_CLIENT_SECRET=
#CH_HELEKET_MERCHANT=
#CH_HELEKET_API_KEY=
EOF
    chmod 600 "$ENV_FILE"
    echo "==> generated ADMIN_TOKEN in $ENV_FILE (mode 600)"
  else
    echo "==> keeping existing $ENV_FILE"
  fi
  if [ ! -f "$CONF_D" ]; then
    cat > "$CONF_D" <<'EOF'
# OpenRC configuration for check-host-server.
# Real values live in /etc/default/check-host-server, shared with systemd.
set -a
if [ -r /etc/default/check-host-server ]; then
  . /etc/default/check-host-server
fi
set +a
EOF
    chmod 600 "$CONF_D"
  fi

  # 6. service ------------------------------------------------------------
  if have_systemd; then
    cat > "$UNIT" <<EOF
[Unit]
Description=check-host server (web UI + node hub)
After=network-online.target
Wants=network-online.target

[Service]
User=$SRV_USER
NoNewPrivileges=yes
EnvironmentFile=$ENV_FILE
ExecStart=$SRV_BIN -addr $ADDR -db $SRV_DB -web $SRV_WEB
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable check-host-server >/dev/null
    systemctl restart check-host-server
    SERVICE_DESC="systemd ($UNIT)"
    STATUS_HINT="systemctl status check-host-server"

  elif have_openrc; then
    cat > "$INITD" <<EOF
#!/sbin/openrc-run
supervisor=supervise-daemon
name="check-host server"
description="check-host server: web UI + node hub (github.com/$REPO)"
command="$SRV_BIN"
command_args="-addr $ADDR -db $SRV_DB -web $SRV_WEB"
output_log="$LOG_FILE"
error_log="$LOG_FILE"
command_user="$SRV_USER"

depend() {
  need net
}

# ADMIN_TOKEN / CH_GEO_PROXY come from the shared env file
if [ -r "$CONF_D" ]; then
  . "$CONF_D"
fi
EOF
    chmod +x "$INITD"
    rc-update add check-host-server default 2>/dev/null || true
    # bare OpenRC inside a container/WSL2 has never been initialised:
    if [ ! -e /run/openrc/softlevel ]; then
      mkdir -p /run/openrc
      touch /run/openrc/softlevel
    fi
    rc-service check-host-server restart
    SERVICE_DESC="OpenRC ($INITD)"
    STATUS_HINT="rc-service check-host-server status"

  else
    echo "WARNING: neither systemd nor OpenRC detected - the server was NOT" >&2
    echo "enabled at boot and is not running. Start it manually with:" >&2
    echo "  $SRV_BIN -addr $ADDR -db $SRV_DB -web $SRV_WEB" >&2
    SERVICE_DESC="none (manual start)"
    STATUS_HINT="see the command printed above"
  fi

  # 7. health check ---------------------------------------------------------
  HEALTH_PORT=${ADDR##*:}
  HEALTH_HOST=${ADDR%:*}
  case $HEALTH_HOST in
    ""|0.0.0.0) HEALTH_HOST=127.0.0.1 ;;
    "[::1")     HEALTH_HOST="[::1]" ;;
  esac
  HEALTH_URL="http://$HEALTH_HOST:$HEALTH_PORT/api/health"
  if [ "$SERVICE_DESC" != "none (manual start)" ]; then
    echo "==> waiting for $HEALTH_URL ..."
    i=0
    while [ "$i" -lt 15 ]; do
      if curl -fsS "$HEALTH_URL" >/dev/null 2>&1 || wget -qO- "$HEALTH_URL" >/dev/null 2>&1; then
        break
      fi
      i=$((i + 1))
      sleep 1
    done
    if [ "$i" -lt 15 ]; then
      echo "==> server is up: $HEALTH_URL"
    else
      echo "WARNING: $HEALTH_URL did not answer within 15s." >&2
      echo "  systemd : journalctl -u check-host-server -e" >&2
      echo "  OpenRC  : rc-service check-host-server status; tail $LOG_FILE" >&2
    fi
  fi

  echo
  echo "check-host server installed:"
  echo "  binary : $SRV_BIN"
  echo "  web UI : $SRV_WEB"
  echo "  db     : $SRV_DB"
  echo "  listen : $ADDR  (service: $SERVICE_DESC)"
  echo "  admin  : ADMIN_TOKEN is in $ENV_FILE (mode 600); read it with:"
  echo "           grep ADMIN_TOKEN $ENV_FILE"
  echo "  status : $STATUS_HINT"
  echo
  echo "Next step: put Caddy (automatic HTTPS) in front for wss:// -"
  echo "the ready-made Caddyfile + node one-liners are in docs/DEPLOY.md."
}

if [ "$UNINSTALL" = "1" ]; then
  uninstall_server
else
  install_server
fi
