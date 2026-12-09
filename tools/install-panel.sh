#!/bin/bash
# Install or update the realm panel. Run as root on the panel server.
#
#   install-panel.sh <realm-panel binary> [config.json]
#
# The panel listens on the config's "listen" (default 127.0.0.1:18460) only;
# a reverse proxy (nginx, OpenResty, Caddy, ...) serves https://<domain> and
# passes requests to it. This script does not touch the proxy, MySQL or any
# other service. Without a config argument the existing
# /etc/realm-panel/config.json is kept. A database check runs before the new
# binary replaces the old one.
#
# Environment:
#   PANEL_AFTER  extra systemd units to start after, e.g. "mysql.service" or
#                "docker.service" when MySQL runs on this machine
set -euo pipefail
BIN=${1:?usage: install-panel.sh <binary> [config.json]}
CFG=${2:-}
AFTER=${PANEL_AFTER:-}
CONF=/etc/realm-panel/config.json
[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
[[ -d /run/systemd/system ]] || { echo "systemd is required" >&2; exit 1; }
if [[ -e /etc/systemd/system/realm-agent.service ]]; then
  echo "this machine runs the agent (realm-agent.service); the panel goes on another server" >&2
  exit 1
fi

# json_get KEY FILE: a string value from the config
json_get() { { grep -o "\"$1\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" "$2" || true; } | head -n 1 | sed 's/.*"\([^"]*\)"$/\1/'; }

id realmpanel >/dev/null 2>&1 || useradd --system --home-dir /var/lib/realm-panel --no-create-home --shell /usr/sbin/nologin realmpanel
install -d -m 750 -o root -g realmpanel /etc/realm-panel
if [[ -n "$CFG" ]]; then
  install -m 640 -o root -g realmpanel "$CFG" "$CONF"
fi
[[ -s $CONF ]] || { echo "no $CONF" >&2; exit 1; }
[[ $(json_get role "$CONF") == panel ]] || { echo "$CONF: \"role\" must be \"panel\"" >&2; exit 1; }
LISTEN=$(json_get listen "$CONF")
LISTEN=${LISTEN:-127.0.0.1:18460}
CHECK=$LISTEN
[[ $CHECK != :* ]] || CHECK=127.0.0.1$CHECK
STATE=$(json_get state_dir "$CONF")
STATE=${STATE:-/var/lib/realm-panel}
install -d -m 700 -o realmpanel -g realmpanel "$STATE"

install -m 755 "$BIN" /usr/local/bin/realm-panel.new
echo "== database check"
runuser -u realmpanel -- /usr/local/bin/realm-panel.new -config "$CONF" -check-db
mv -f /usr/local/bin/realm-panel.new /usr/local/bin/realm-panel

cat > /etc/systemd/system/realm-panel.service <<UNIT
[Unit]
Description=realm panel (reverse proxy → $LISTEN)
After=network-online.target $AFTER
Wants=network-online.target

[Service]
User=realmpanel
Group=realmpanel
ExecStart=/usr/local/bin/realm-panel -config $CONF
Restart=always
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ReadWritePaths=$STATE
MemoryMax=512M
Nice=5

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable realm-panel >/dev/null 2>&1
systemctl restart realm-panel
for i in $(seq 20); do
  curl -fsS -m 2 "http://$CHECK/healthz" >/dev/null 2>&1 && break
  sleep 1
done
curl -fsS -m 2 "http://$CHECK/healthz" >/dev/null && echo "== panel is up on http://$CHECK" \
  || { echo "panel did not come up:"; journalctl -u realm-panel -n 30 --no-pager; exit 1; }
journalctl -u realm-panel -n 8 --no-pager -o cat
