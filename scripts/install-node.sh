#!/bin/sh
# ============================================================
#  check-host node - one-click installer for Linux servers
#
#  Installs the donated-node client from GitHub Releases and wires it
#  into systemd, OpenRC, or (last resort) a plain nohup fallback.
#  Safe to re-run: it re-downloads the latest binary and restarts the
#  service with the new arguments (idempotent update).
#
#  Pipe-friendly (run as root, or let it re-exec itself via sudo):
#    curl -fsSL https://raw.githubusercontent.com/Sep121/check-host/v0.3.0/scripts/install-node.sh \
#      | sh -s -- --server wss://your-host.example/ws/node
#
#  Flags:
#    --server URL   server WebSocket URL. Default: $CH_SERVER, otherwise
#                   ws://127.0.0.1:8437/ws/node with a loud warning
#                   (useful only when the node runs on the server machine).
#    --name NAME    optional display name for this node (client -name flag).
#    --uninstall    stop the service and remove the binary + unit files.
#    --purge        with --uninstall: also delete /var/lib/check-host-node
#                   (this wipes the node id + token - a new identity is
#                   created on the next install).
#    -h | --help    this text.
#
#  Security note: the download relies on GitHub HTTPS only; releases do
#  not ship checksum files yet (see README "Donate a node").
# ============================================================
set -eu

REPO=Sep121/check-host                       # same contract as scripts/run-node.sh:14
SELF_REF=v0.3.0                                   # release tag carrying this script (pipe mode only)
RAW_URL="https://raw.githubusercontent.com/$REPO/$SELF_REF/scripts/install-node.sh"
BIN=/usr/local/bin/check-host-node
CONF_DIR=/var/lib/check-host-node
LOG_FILE=/var/log/check-host-node.log
PID_FILE=/run/check-host-node.pid
UNIT=/etc/systemd/system/check-host-node.service
INITD=/etc/init.d/check-host-node

usage() {
  cat <<'USAGE'
check-host node installer (github.com/Sep121/check-host)

Usage:
  install-node.sh [--server URL] [--name NAME] [--uninstall [--purge]]

  --server URL   server WebSocket URL (default: $CH_SERVER, else
                 ws://127.0.0.1:8437/ws/node with a loud warning)
  --name NAME    optional display name for this node
  --uninstall    stop the service and remove the binary + unit files
  --purge        with --uninstall: also delete /var/lib/check-host-node
                 (wipes the node id + token)

Example (pipe as root, or it re-execs itself with sudo):
  curl -fsSL https://raw.githubusercontent.com/Sep121/check-host/v0.3.0/scripts/install-node.sh \
    | sh -s -- --server wss://your-host.example/ws/node
USAGE
}

# ---- flag parsing ----------------------------------------------------
SERVER_URL=${CH_SERVER:-}
NAME_ARG=
UNINSTALL=0
PURGE=0
while [ $# -gt 0 ]; do
  case $1 in
    --server)
      [ $# -ge 2 ] || { echo "install-node.sh: --server needs a value" >&2; exit 1; }
      SERVER_URL=$2; shift 2 ;;
    --server=*)
      SERVER_URL=${1#--server=}; shift ;;
    --name)
      [ $# -ge 2 ] || { echo "install-node.sh: --name needs a value" >&2; exit 1; }
      NAME_ARG=$2; shift 2 ;;
    --name=*)
      NAME_ARG=${1#--name=}; shift ;;
    --uninstall)
      UNINSTALL=1; shift ;;
    --purge)
      PURGE=1; shift ;;
    -h|--help)
      usage; exit 0 ;;
    *)
      echo "install-node.sh: unknown argument: $1" >&2
      usage >&2
      exit 1 ;;
  esac
done

# ---- root check (re-exec via sudo when possible) ----------------------
# $0 is a script path for file invocations ("sudo sh install-node.sh")
# but just the shell name when piped ("curl ... | sh"); in the piped
# case we re-fetch this same script over HTTPS and run it under sudo.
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

# ---- architecture ------------------------------------------------------
# The release publishes exactly two Linux node assets; anything else is a
# hard error instead of a silent amd64 guess.
case "$(uname -m)" in
  x86_64|amd64)  ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *)
    echo "ERROR: no release asset for architecture '$(uname -m)'." >&2
    echo "Published node assets: check-host-node-linux-amd64, check-host-node-linux-arm64." >&2
    exit 1 ;;
esac

# ---- distro detection (messages + init selection only) -----------------
# The node binary is a static Go build; it needs no distro packages.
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

# -name fragment for unit files (systemd and openrc-run both honour the
# double quotes around the value); the nohup fallback execs directly and
# passes the name unquoted.
NAME_PART=
if [ -n "$NAME_ARG" ]; then
  NAME_PART=" -name \"$NAME_ARG\""
fi

uninstall_node() {
  echo "==> uninstalling check-host node ..."
  if [ -f "$UNIT" ]; then
    systemctl disable --now check-host-node 2>/dev/null || true
    rm -f "$UNIT"
    systemctl daemon-reload 2>/dev/null || true
    echo "==> removed systemd unit $UNIT"
  fi
  if [ -f "$INITD" ]; then
    rc-service check-host-node stop 2>/dev/null || true
    rc-update del check-host-node default 2>/dev/null || true
    rm -f "$INITD"
    echo "==> removed OpenRC script $INITD"
  fi
  if [ -f "$PID_FILE" ]; then
    PID=$(cat "$PID_FILE" 2>/dev/null || true)
    if [ -n "$PID" ]; then
      # PID files are recycled after a reboot: only kill the process when it
      # is really ours, never an unrelated one that inherited the id.
      if [ -r "/proc/$PID/comm" ] && grep -qx "check-host-node" "/proc/$PID/comm" 2>/dev/null; then
        kill "$PID" 2>/dev/null || true
        echo "==> stopped fallback process $PID"
      else
        echo "==> stale pidfile ($PID is not a check-host-node), left it alone"
      fi
    fi
    rm -f "$PID_FILE"
  fi
  rm -f "$BIN"
  echo "==> removed $BIN"
  if [ "$PURGE" = "1" ]; then
    rm -rf "$CONF_DIR"
    echo "==> purged $CONF_DIR (node id + token gone)"
  else
    echo "==> kept $CONF_DIR (node id + token). Re-run with --purge to delete it."
  fi
  echo "==> check-host node uninstalled."
}

install_node() {
  if [ -z "$SERVER_URL" ]; then
    SERVER_URL=ws://127.0.0.1:8437/ws/node
    echo "===================================================================" >&2
    echo "WARNING: no --server given and \$CH_SERVER unset." >&2
    echo "Defaulting to $SERVER_URL - the node will only be reachable from" >&2
    echo "this machine. For a public deployment pass --server wss://your-host/ws/node" >&2
    echo "(see docs/DEPLOY.md)." >&2
    echo "===================================================================" >&2
  fi

  echo "==> installing check-host node for $DISTRO ($(uname -m) -> linux/$ARCH)"
  URL="https://github.com/$REPO/releases/latest/download/check-host-node-linux-$ARCH"
  TMP=$(mktemp /tmp/check-host-node.XXXXXX)
  if command -v curl >/dev/null 2>&1; then
    curl -fL --retry 3 --retry-delay 2 -o "$TMP" "$URL" || {
      echo "ERROR: download failed: $URL" >&2; rm -f "$TMP"; exit 1; }
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$TMP" "$URL" || {
      echo "ERROR: download failed: $URL" >&2; rm -f "$TMP"; exit 1; }
  else
    echo "ERROR: neither curl nor wget found; download $URL manually." >&2
    exit 1
  fi
  # replace the binary only after a successful download + exec check
  smoke_test "$TMP" "node binary"
  install -m 0755 "$TMP" "$BIN"
  rm -f "$TMP"
  echo "==> installed $BIN"

  if have_systemd; then
    install -d -m 0700 "$CONF_DIR"
    cat > "$UNIT" <<EOF
[Unit]
Description=check-host.net donated node client
After=network-online.target
Wants=network-online.target

[Service]
User=nobody
NoNewPrivileges=yes
Environment=CH_CONFIG_DIR=$CONF_DIR
StateDirectory=check-host-node
StateDirectoryMode=0700
ExecStart=$BIN -server $SERVER_URL$NAME_PART
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable check-host-node >/dev/null
    systemctl restart check-host-node
    SERVICE_DESC="systemd ($UNIT)"
    STATUS_HINT="systemctl status check-host-node"
    echo "==> systemd service enabled and (re)started as user nobody"

  elif have_openrc; then
    # run as nobody like the systemd unit; supervise-daemon restarts on crash
    if id nobody >/dev/null 2>&1; then
      NOGROUP=$(id -gn nobody 2>/dev/null || echo nogroup)
      install -d -m 0700 -o nobody -g "$NOGROUP" "$CONF_DIR"
      USER_LINE='command_user="nobody"'
    else
      install -d -m 0700 "$CONF_DIR"
      USER_LINE=''
    fi
    if command -v supervise-daemon >/dev/null 2>&1; then
      SUP_LINE='supervisor=supervise-daemon'
    else
      # very old OpenRC: background + pidfile instead of supervise-daemon
      SUP_LINE='command_background=yes
pidfile=/run/check-host-node.pid'
    fi
    cat > "$INITD" <<EOF
#!/sbin/openrc-run
$SUP_LINE
name="check-host node client"
description="donated node client for github.com/$REPO"
command="$BIN"
command_args="-server $SERVER_URL$NAME_PART"
output_log="$LOG_FILE"
error_log="$LOG_FILE"
$USER_LINE
export CH_CONFIG_DIR="$CONF_DIR"

depend() {
  need net
}
EOF
    chmod +x "$INITD"
    rc-update add check-host-node default 2>/dev/null || true
    # bare OpenRC inside a container/WSL2 has never been initialised:
    if [ ! -e /run/openrc/softlevel ]; then
      mkdir -p /run/openrc
      touch /run/openrc/softlevel
    fi
    rc-service check-host-node restart
    SERVICE_DESC="OpenRC ($INITD)"
    STATUS_HINT="rc-service check-host-node status"
    echo "==> OpenRC service added to runlevel default and (re)started"

  else
    echo "==> no systemd, no OpenRC: starting with nohup (will NOT survive a reboot)"
    mkdir -p "$CONF_DIR"
    if [ -f "$PID_FILE" ]; then
      OLD_PID=$(cat "$PID_FILE" 2>/dev/null || true)
      if [ -n "$OLD_PID" ] && [ -r "/proc/$OLD_PID/comm" ] && grep -qx "check-host-node" "/proc/$OLD_PID/comm" 2>/dev/null; then
        kill "$OLD_PID" 2>/dev/null || true
      fi
      sleep 1
    fi
    # match the systemd/OpenRC privilege model: drop to nobody when we run
    # as root and nobody exists, so the fallback is not weaker than the
    # real service managers.
    RUN_AS=""
    if [ "$(id -u)" = "0" ] && id nobody >/dev/null 2>&1; then
      RUN_AS=nobody
      NOGROUP=$(id -gn nobody 2>/dev/null || echo nogroup)
      install -d -m 0700 -o nobody -g "$NOGROUP" "$CONF_DIR"
      # pre-create as root then hand over: nobody cannot write /run or /var/log directly
      touch "$LOG_FILE" && chown nobody:"$NOGROUP" "$LOG_FILE" 2>/dev/null || true
      touch "$PID_FILE" && chown nobody:"$NOGROUP" "$PID_FILE" 2>/dev/null || true
    fi
    if [ -n "$RUN_AS" ]; then
      if [ -n "$NAME_ARG" ]; then
        su -s /bin/sh "$RUN_AS" -c "CH_CONFIG_DIR='$CONF_DIR' nohup '$BIN' -server '$SERVER_URL' -name '$NAME_ARG' >>'$LOG_FILE' 2>&1 & echo \$! > '$PID_FILE'"
      else
        su -s /bin/sh "$RUN_AS" -c "CH_CONFIG_DIR='$CONF_DIR' nohup '$BIN' -server '$SERVER_URL' >>'$LOG_FILE' 2>&1 & echo \$! > '$PID_FILE'"
      fi
    else
      if [ -n "$NAME_ARG" ]; then
        CH_CONFIG_DIR="$CONF_DIR" nohup "$BIN" -server "$SERVER_URL" -name "$NAME_ARG" >>"$LOG_FILE" 2>&1 &
      else
        CH_CONFIG_DIR="$CONF_DIR" nohup "$BIN" -server "$SERVER_URL" >>"$LOG_FILE" 2>&1 &
      fi
      echo $! > "$PID_FILE"
    fi
    SERVICE_DESC="nohup fallback (pidfile $PID_FILE${RUN_AS:+, user $RUN_AS})"
    STATUS_HINT="tail -f $LOG_FILE"
    echo "==> WARNING: the fallback is not a real service; after a reboot run this installer again."
  fi

  echo
  echo "check-host node installed:"
  echo "  binary  : $BIN"
  echo "  server  : $SERVER_URL"
  echo "  config  : $CONF_DIR/config.json (node id + token, do not delete)"
  echo "  service : $SERVICE_DESC"
  echo "  status  : $STATUS_HINT"
  echo
  echo "The node starts as *trial* and becomes publicly listed after its first"
  echo "3 successful tasks (see docs/DEPLOY.md for the full server guide)."
}

if [ "$UNINSTALL" = "1" ]; then
  uninstall_node
else
  install_node
fi
