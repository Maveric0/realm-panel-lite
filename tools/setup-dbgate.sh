#!/usr/bin/env bash
# 可选。一般部署不需要：面板配置里的 db.plain 直连 MySQL 即可（见 README.md）。
# 只有 MySQL 在另一台机器上、又不想把 3306 开放到公网时，才在数据库服务器上装 realm-dbgate
# （双向 TLS 入口，没有客户端证书连不上），由它转到本机 MySQL。
#
# 本脚本在数据库服务器上安装 realm-dbgate，并建库建账号。适用于跑在 Docker 容器里的 MySQL：
# 不改容器、不重启 MySQL、不碰其他库和账号。可重复运行。需要先准备：
#   dist/realm-dbgate-linux-amd64   GOOS=linux GOARCH=amd64 go build -o dist/realm-dbgate-linux-amd64 ./cmd/realm-dbgate
#   <secrets-dir>/db.pass           数据库账号 realm_panel 的密码
#   <secrets-dir>/db-certs/         tools/gen-db-certs.sh <secrets-dir>/db-certs 生成的证书
# 运行（在本机，经 ssh 装到数据库服务器）：
#   CONTAINER=<MySQL 容器名> tools/setup-dbgate.sh root@db.example.com <secrets-dir>
# 面板配置里相应地填 db.gate（数据库服务器:23306）、db.ca / db.cert / db.key（ca.pem、client.pem、client.key），不填 db.plain。
# 撤销：
#   systemctl disable --now realm-dbgate; rm -rf /etc/realm-dbgate /usr/local/bin/realm-dbgate /etc/systemd/system/realm-dbgate.service
#   docker exec -i <MySQL 容器名> sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot' <<< "DROP DATABASE realm_panel; DROP USER 'realm_panel'@'<MYSQL_HOST>';"
set -euo pipefail
HOST=${1:?用法: setup-dbgate.sh <user@host> <secrets-dir>}
S=${2:?用法: setup-dbgate.sh <user@host> <secrets-dir>}
CONTAINER=${CONTAINER:?设置 CONTAINER=<MySQL 容器名>}
PORT=${PORT:-23306}
MYSQL_HOST=${MYSQL_HOST:-172.18.0.1}   # MySQL 看到的 realm-dbgate 来源地址：MySQL 容器在 Docker 自建网络里时是该网络的网关（第一个自建网络通常是 172.18.0.1，用 docker network inspect 查）
cd "$(dirname "$0")/.."
BIN=dist/realm-dbgate-linux-amd64
for f in "$BIN" "$S/db.pass" "$S/db-certs/ca.pem" "$S/db-certs/server.pem" "$S/db-certs/server.key"; do
  [[ -s $f ]] || { echo "缺少 $f" >&2; exit 1; }
done
TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT
umask 077
cat > "$TMP/setup.sql" <<SQL
CREATE DATABASE IF NOT EXISTS realm_panel CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS 'realm_panel'@'${MYSQL_HOST}' IDENTIFIED BY '$(cat "$S/db.pass")';
ALTER USER 'realm_panel'@'${MYSQL_HOST}' IDENTIFIED BY '$(cat "$S/db.pass")';
GRANT ALL PRIVILEGES ON realm_panel.* TO 'realm_panel'@'${MYSQL_HOST}';
SQL
cat > "$TMP/realm-dbgate.service" <<UNIT
[Unit]
Description=realm-dbgate: mutual-TLS entry to MySQL for realm-panel
After=network-online.target docker.service
Wants=network-online.target

[Service]
User=realm-dbgate
Group=realm-dbgate
ExecStart=/usr/local/bin/realm-dbgate -listen :${PORT} -backend 127.0.0.1:3306 -cert /etc/realm-dbgate/server.pem -key /etc/realm-dbgate/server.key -client-ca /etc/realm-dbgate/ca.pem
Restart=always
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
MemoryMax=256M

[Install]
WantedBy=multi-user.target
UNIT
RD=/root/.realm-dbgate-setup
ssh "$HOST" "umask 077; rm -rf $RD; mkdir -p $RD"
scp -q "$BIN" "$S/db-certs/ca.pem" "$S/db-certs/server.pem" "$S/db-certs/server.key" "$TMP/setup.sql" "$TMP/realm-dbgate.service" "$HOST:$RD/"
ssh "$HOST" bash -s -- "$RD" "$CONTAINER" "$PORT" <<'REMOTE'
set -euo pipefail
RD=$1; CONTAINER=$2; PORT=$3
trap 'shred -u "$RD/setup.sql" 2>/dev/null; rm -rf "$RD"' EXIT
other=$(ss -Hltnp "sport = :$PORT" | grep -v realm-dbgate || true)
[[ -z $other ]] || { echo "端口 $PORT 已被占用: $other" >&2; exit 1; }
id realm-dbgate >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin realm-dbgate
install -m 755 "$RD/realm-dbgate-linux-amd64" /usr/local/bin/realm-dbgate
install -d -m 750 -o root -g realm-dbgate /etc/realm-dbgate
install -m 644 -o root -g realm-dbgate "$RD/ca.pem" "$RD/server.pem" /etc/realm-dbgate/
install -m 640 -o root -g realm-dbgate "$RD/server.key" /etc/realm-dbgate/
install -m 644 "$RD/realm-dbgate.service" /etc/systemd/system/realm-dbgate.service
docker exec -i "$CONTAINER" sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot' < "$RD/setup.sql"
systemctl daemon-reload
systemctl enable realm-dbgate >/dev/null 2>&1
systemctl restart realm-dbgate
sleep 1
systemctl is-active realm-dbgate
ss -Hltn "sport = :$PORT"
docker exec "$CONTAINER" sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot -N -e "SELECT user, host, plugin FROM mysql.user WHERE user=\"realm_panel\"; SHOW DATABASES LIKE \"realm_panel\";"'
REMOTE
echo "完成：realm-dbgate 监听 :$PORT；数据库 realm_panel 和账号 realm_panel@$MYSQL_HOST 已就绪。"
