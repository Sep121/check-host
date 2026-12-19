#!/usr/bin/env sh
# ============================================================
#  check-host node - single click launcher for Linux / macOS
#  1. Downloads the client binary from GitHub Releases if missing
#  2. Runs it and keeps it connected to the server
#
#  Usage:  ./run-node.sh [server-url]
#          ./run-node.sh --service   (install as systemd service)
#  Edit SERVER_URL below if you self-host the server.
# ============================================================
set -e
cd "$(dirname "$0")"

REPO=Sep121/check-host
SERVER_URL="${1:-${SERVER_URL:-ws://127.0.0.1:8437/ws/node}}"

# pick the right release asset
case "$(uname -m)" in
  x86_64|amd64)  ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *)             ARCH=amd64 ;;
esac
case "$(uname -s)" in
  Darwin) OS=darwin ;;
  *)      OS=linux ;;
esac
BIN="check-host-node-${OS}-${ARCH}"

install_service() {
  if [ "$(id -u)" != "0" ]; then
    echo "--service needs root (sudo ./run-node.sh --service)"; exit 1
  fi
  cp "$BIN" /usr/local/bin/check-host-node
  cat > /etc/systemd/system/check-host-node.service <<EOF
[Unit]
Description=check-host.net donated node client
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/check-host-node
Restart=always
RestartSec=5
User=nobody
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload
  systemctl enable --now check-host-node
  echo "service installed: systemctl status check-host-node"
  exit 0
}

if [ "$SERVER_URL" = "--service" ] || [ "$1" = "--service" ]; then
  install_service
fi

if [ ! -f "$BIN" ]; then
  echo "$BIN not found next to this script."
  echo "Downloading the latest release from github.com/$REPO ..."
  URL="https://github.com/$REPO/releases/latest/download/$BIN"
  if command -v curl >/dev/null 2>&1; then
    curl -fL --progress-bar -o "$BIN" "$URL"
  elif command -v wget >/dev/null 2>&1; then
    wget -q --show-progress -O "$BIN" "$URL"
  else
    echo "Neither curl nor wget found. Download $URL manually."
    exit 1
  fi
  chmod +x "$BIN"
fi

echo "Starting check-host node client (server: $SERVER_URL) ..."
exec "./$BIN" -server "$SERVER_URL"
