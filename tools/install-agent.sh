#!/usr/bin/env bash
# 在转发服务器上安装 realm-panel 的 agent 和 gost。用 root 运行；需要 systemd
# （Debian / Ubuntu、RHEL / Rocky / Alma 等），支持 x86_64 和 arm64。可以重复运行。
#
# 安装（面板「管理 → 服务器 → 添加服务器」里有填好面板地址的命令）：
#   curl -fsSL https://panel.example.com/dl/install-agent.sh | bash -s -- \
#     --panel https://panel.example.com --token <AGENT_TOKEN> --name hk-1 --region hk
# 升级（保留配置，换成面板当前版本的程序）：
#   curl -fsSL https://panel.example.com/dl/install-agent.sh | bash -s -- --upgrade
# 卸载（删除服务、程序、配置和状态）：
#   curl -fsSL https://panel.example.com/dl/install-agent.sh | bash -s -- --uninstall
#
# 选项：
#   --panel URL         面板地址（https://）
#   --token TOKEN       面板配置里的 agent_token；也可以用环境变量 AGENT_TOKEN 传入
#   --name NAME         服务器名称，默认主机名
#   --region CODE       地区代码：hk jp sg kr tw us de uk；不填则由管理员在面板里指定，或用面板的默认地区
#   --capacity MBPS     带宽上限（Mbps），用于负载撤解析；默认 0 = 不设置
#   --port-min N / --port-max N   规则端口范围，要和面板配置一致；默认 10001 / 55000（重新安装时沿用现有配置）
#   --health-port N     健康检查端口，要和面板配置一致；默认 9999（重新安装时沿用现有配置）
#   --public-ip4 IP     固定公网 IPv4（默认每 20 秒用 ip.sb 查询）
#   --public-ip6 IP     固定公网 IPv6；none 表示没有 IPv6
#   --binary-url URL    从别处下载 agent 程序（要求同时提供 URL.sha256），或填本机文件路径；
#                       面板只提供它自己架构的程序，架构不同时用这个
#   --upgrade           升级：保留 /etc/realm-panel/agent.json，只更新程序、gost 和系统设置
#   --uninstall         卸载
#
# 重新运行安装（不带 --upgrade）会按这次的参数重写配置，server_id 和 gost 接口密码保留。
set -euo pipefail
umask 022
# 整个脚本放在一个块里：bash 读完全部内容才开始执行，curl | bash 时子进程读标准输入也不会吞掉后面的脚本
{

GOST_VERSION=3.3.3
ETC=/etc/realm-panel
CFG=$ETC/agent.json
PASSF=$ETC/gost-api.pass
STATE=/var/lib/realm-panel
GOST_CFG=$STATE/gost.json
BIN=/usr/local/bin/realm-panel
GOST=/usr/local/bin/gost
UNITS=/etc/systemd/system
SYSCTL=/etc/sysctl.d/90-realm-agent.conf
MODLOAD=/etc/modules-load.d/realm-agent.conf
RUSER=realmfwd
MARK="# installed by realm-panel install-agent.sh"
GOST_OWN=$ETC/gost.installed # 有这个文件：$GOST 是本脚本下载安装的
# 和面板的默认值一致（config.go）；面板改过时用 --port-min / --port-max / --health-port
PORT_MIN=10001
PORT_MAX=55000
HEALTH_PORT=9999
GOST_API=127.0.0.1:18080
GOST_USER=panel
REGIONS="hk jp sg kr tw us de uk"

die() { echo "错误：$*" >&2; exit 1; }
say() { echo "== $*"; }

usage() {
  cat <<'USAGE'
用法：install-agent.sh --panel https://面板域名 --token <AGENT_TOKEN> [--name 名称] [--region hk]
        [--capacity Mbps] [--public-ip4 IP] [--public-ip6 IP|none] [--binary-url URL|文件]
        [--port-min N] [--port-max N] [--health-port N]
      install-agent.sh --upgrade
      install-agent.sh --uninstall
USAGE
}

PANEL="" TOKEN=${AGENT_TOKEN:-} NAME="" REGION="" CAPACITY=0 IP4="" IP6="" BINARY_URL="" MODE=install
OPT_PORT_MIN="" OPT_PORT_MAX="" OPT_HEALTH_PORT=""
while (($#)); do
  case $1 in
    --panel | --token | --name | --region | --capacity | --public-ip4 | --public-ip6 | --binary-url | --port-min | --port-max | --health-port)
      [[ $# -ge 2 && -n ${2-} ]] || die "$1 需要一个值"
      case $1 in
        --panel) PANEL=$2 ;;
        --token) TOKEN=$2 ;;
        --name) NAME=$2 ;;
        --region) REGION=$2 ;;
        --capacity) CAPACITY=$2 ;;
        --public-ip4) IP4=$2 ;;
        --public-ip6) IP6=$2 ;;
        --binary-url) BINARY_URL=$2 ;;
        --port-min) OPT_PORT_MIN=$2 ;;
        --port-max) OPT_PORT_MAX=$2 ;;
        --health-port) OPT_HEALTH_PORT=$2 ;;
      esac
      shift 2
      ;;
    --upgrade) MODE=upgrade; shift ;;
    --uninstall) MODE=uninstall; shift ;;
    -h | --help) usage; exit 0 ;;
    *) die "不认识的参数 $1（--help 查看用法）" ;;
  esac
done

[[ $EUID -eq 0 ]] || die "请用 root 运行"
[[ -d /run/systemd/system ]] || die "需要 systemd"
# 面板和 agent 用同一个程序和目录，不能装在同一台机器上
[[ ! -e $UNITS/realm-panel.service ]] || die "这台机器运行着面板（realm-panel.service），agent 请装在另一台服务器上"

ours() { [[ -f $1 ]] && grep -qxF "$MARK" "$1"; }

# json_get KEY FILE：读出本脚本写的配置里的一个值（一行一个键）
# 文件不存在时输出空（不让 set -e / pipefail 中断脚本）
json_get() { { sed -n 's/^ *"'"$1"'": *"\{0,1\}\([^",]*\)"\{0,1\},\{0,1\} *$/\1/p' "$2" 2>/dev/null || true; } | head -n 1; }

# json_str VALUE：JSON 字符串
json_str() {
  local s=$1
  [[ $s != *[[:cntrl:]]* ]] || die "参数里不能有控制字符"
  s=${s//\\/\\\\}
  s=${s//\"/\\\"}
  printf '"%s"' "$s"
}

uninstall() {
  if ours "$UNITS/realm-agent.service"; then
    systemctl disable --now realm-agent >/dev/null 2>&1 || true
    rm -f "$UNITS/realm-agent.service"
  fi
  if ours "$UNITS/gost.service"; then
    systemctl disable --now gost >/dev/null 2>&1 || true
    rm -f "$UNITS/gost.service" "$GOST"
  elif [[ -e $GOST_OWN ]]; then
    rm -f "$GOST" # 安装半途失败：gost 已装好，服务还没写
  fi
  systemctl daemon-reload
  rm -f "$BIN" "$SYSCTL" "$MODLOAD"
  rm -rf "$ETC" "$STATE"
  if id "$RUSER" >/dev/null 2>&1; then userdel "$RUSER" >/dev/null 2>&1 || true; fi
  say "已卸载 agent 和 gost。内核参数（$SYSCTL 里的出站端口范围、BBR）在重启后恢复系统默认。"
  say "这台服务器如果还在面板列表里，请在「管理 → 服务器」里把它移除。"
}

if [[ $MODE == uninstall ]]; then
  uninstall
  exit 0
fi

# 不覆盖别人装的 gost
if [[ -e $UNITS/gost.service ]] && ! ours "$UNITS/gost.service"; then
  die "$UNITS/gost.service 已存在，不是本脚本装的；请先停用并删除它，再运行"
fi
if [[ -e $GOST && ! -e $UNITS/gost.service && ! -d $ETC ]]; then
  die "$GOST 已存在，不是本脚本装的；请先删除它，再运行"
fi

case $(uname -m) in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) die "不支持的架构 $(uname -m)（支持 x86_64、arm64）" ;;
esac

# 依赖
need=()
command -v curl >/dev/null || need+=(curl)
command -v tar >/dev/null || need+=(tar)
command -v sha256sum >/dev/null || need+=(coreutils)
command -v ss >/dev/null || need+=(iproute)
if ((${#need[@]})); then
  say "安装依赖：${need[*]}"
  if command -v apt-get >/dev/null; then
    need=("${need[@]/#iproute/iproute2}")
    DEBIAN_FRONTEND=noninteractive apt-get update -qq </dev/null
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "${need[@]}" </dev/null >/dev/null
  elif command -v dnf >/dev/null; then
    dnf install -y -q "${need[@]}" </dev/null
  elif command -v yum >/dev/null; then
    yum install -y -q "${need[@]}" </dev/null
  else
    die "请先安装：${need[*]}"
  fi
fi

# 参数
if [[ $MODE == upgrade ]]; then
  [[ -s $CFG ]] || die "没有 $CFG，请先安装（不带 --upgrade）"
  [[ -z $OPT_PORT_MIN$OPT_PORT_MAX$OPT_HEALTH_PORT ]] || die "--upgrade 不改配置；改端口请重新运行安装命令（不带 --upgrade）"
  PANEL=$(json_get panel_url "$CFG")
  PORT_MAX=$(json_get port_max "$CFG")
  PORT_MIN=$(json_get port_min "$CFG")
  HEALTH_PORT=$(json_get health_port "$CFG")
  [[ $PORT_MIN =~ ^[0-9]+$ && $PORT_MAX =~ ^[0-9]+$ && $HEALTH_PORT =~ ^[0-9]+$ ]] || die "$CFG 里的 port_min / port_max / health_port 读不出来"
else
  [[ -n $PANEL ]] || die "缺少 --panel"
  [[ -n $TOKEN ]] || die "缺少 --token（或环境变量 AGENT_TOKEN）"
  ((${#TOKEN} >= 32)) || die "agent_token 至少 32 个字符"
  [[ -n $NAME ]] || NAME=$(uname -n)
  ((${#NAME} <= 64)) || die "--name 最长 64 个字符"
  REGION=$(tr '[:upper:]' '[:lower:]' <<<"$REGION" | tr -d '[:space:]')
  if [[ -n $REGION && " $REGIONS " != *" $REGION "* ]]; then
    die "--region 只能是：$REGIONS"
  fi
  [[ $CAPACITY =~ ^[0-9]+$ ]] || die "--capacity 要填整数（Mbps）"
  [[ -z $IP4 || $IP4 =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || die "--public-ip4 不是 IPv4 地址"
  [[ -z $IP6 || $IP6 == none || $IP6 == *:* ]] || die "--public-ip6 不是 IPv6 地址（没有 IPv6 填 none）"
  # 重新安装：端口范围沿用现有配置（要和面板一致，可能改过）
  if [[ -s $CFG ]]; then
    v=$(json_get port_min "$CFG"); [[ ! $v =~ ^[0-9]+$ ]] || PORT_MIN=$v
    v=$(json_get port_max "$CFG"); [[ ! $v =~ ^[0-9]+$ ]] || PORT_MAX=$v
    v=$(json_get health_port "$CFG"); [[ ! $v =~ ^[0-9]+$ ]] || HEALTH_PORT=$v
  fi
  PORT_MIN=${OPT_PORT_MIN:-$PORT_MIN}
  PORT_MAX=${OPT_PORT_MAX:-$PORT_MAX}
  HEALTH_PORT=${OPT_HEALTH_PORT:-$HEALTH_PORT}
  [[ $PORT_MIN =~ ^[1-9][0-9]{0,4}$ && $PORT_MAX =~ ^[1-9][0-9]{0,4}$ && $HEALTH_PORT =~ ^[1-9][0-9]{0,4}$ ]] || die "--port-min / --port-max / --health-port 要填整数"
  ((PORT_MIN >= 1 && PORT_MIN <= PORT_MAX && PORT_MAX <= 65535)) || die "端口范围 $PORT_MIN-$PORT_MAX 不对（1-65535，--port-min 不能大于 --port-max）"
  ((HEALTH_PORT >= 1 && HEALTH_PORT <= 65535)) || die "--health-port 要在 1-65535 之间"
  ((HEALTH_PORT < PORT_MIN || HEALTH_PORT > PORT_MAX)) || die "健康检查端口 $HEALTH_PORT 不能在规则端口范围 $PORT_MIN-$PORT_MAX 里"
fi
PANEL=${PANEL%/}
[[ $PANEL =~ ^https://[^/]+$ ]] || die "面板地址要写成 https://域名（不带路径）"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
fetch() { curl -fsSL --retry 3 --connect-timeout 15 -o "$2" "$1"; }

# 用户和目录
id "$RUSER" >/dev/null 2>&1 || useradd --system --home-dir "$STATE" --no-create-home --shell /usr/sbin/nologin "$RUSER"
install -d -m 750 -o root -g "$RUSER" "$ETC"
install -d -m 700 -o "$RUSER" -g "$RUSER" "$STATE"

# agent 程序（和面板是同一个程序）
url=${BINARY_URL:-$PANEL/dl/realm-panel-linux-$ARCH}
if [[ $url == http://* || $url == https://* ]]; then
  fetch "$url.sha256" "$TMP/bin.sha256" || die "下载 $url.sha256 失败（面板只提供它自己架构的程序，其他架构请用 --binary-url）"
  want=$(awk '{ print $1; exit }' "$TMP/bin.sha256")
  [[ $want =~ ^[0-9a-f]{64}$ ]] || die "$url.sha256 格式不对"
  if [[ -x $BIN ]] && [[ $(sha256sum "$BIN" | awk '{print $1}') == "$want" ]]; then
    say "agent 程序已是面板当前版本"
  else
    say "下载 agent 程序"
    fetch "$url" "$TMP/realm-panel" || die "下载 $url 失败"
    [[ $(sha256sum "$TMP/realm-panel" | awk '{print $1}') == "$want" ]] || die "agent 程序校验失败"
    install -m 755 "$TMP/realm-panel" "$BIN.new"
    mv -f "$BIN.new" "$BIN"
  fi
else
  [[ -f $url ]] || die "找不到文件 $url"
  install -m 755 "$url" "$BIN.new"
  mv -f "$BIN.new" "$BIN"
fi

# gost
GOST_CHANGED=0
if [[ -x $GOST ]] && "$GOST" -V 2>/dev/null | grep -q "gost $GOST_VERSION "; then
  say "gost $GOST_VERSION 已安装"
else
  say "下载 gost $GOST_VERSION（linux/$ARCH）"
  base=https://github.com/go-gost/gost/releases/download/v$GOST_VERSION
  tgz=gost_${GOST_VERSION}_linux_${ARCH}.tar.gz
  fetch "$base/$tgz" "$TMP/$tgz" || die "下载 $base/$tgz 失败"
  fetch "$base/checksums.txt" "$TMP/checksums.txt" || die "下载 $base/checksums.txt 失败"
  want=$(awk -v f="$tgz" '$2 == f || $2 == "*" f { print $1; exit }' "$TMP/checksums.txt")
  [[ $want =~ ^[0-9a-f]{64}$ ]] || die "checksums.txt 里没有 $tgz"
  [[ $(sha256sum "$TMP/$tgz" | awk '{print $1}') == "$want" ]] || die "gost 校验失败"
  mkdir "$TMP/gost"
  tar -xzf "$TMP/$tgz" -C "$TMP/gost" gost
  install -m 755 "$TMP/gost/gost" "$GOST.new"
  mv -f "$GOST.new" "$GOST"
  : >"$GOST_OWN"
  GOST_CHANGED=1
fi

# gost 接口密码和配置
NEWPASS=0
if [[ ! -s $PASSF ]]; then
  (umask 077 && head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$TMP/pass")
  install -m 640 -o root -g "$RUSER" "$TMP/pass" "$PASSF"
  NEWPASS=1
fi
if [[ $NEWPASS == 1 || ! -s $GOST_CFG ]]; then
  # agent 第一次连上 gost 之后会自己维护这个文件；这里只放接口和健康检查端口
  cat >"$TMP/gost.json" <<JSON
{
  "services": [
    {
      "name": "health",
      "addr": ":$HEALTH_PORT",
      "handler": {"type": "tcp"},
      "listener": {"type": "tcp"},
      "forwarder": {"nodes": [{"name": "t", "addr": "127.0.0.1:9"}]}
    }
  ],
  "limiters": null,
  "api": {
    "addr": "$GOST_API",
    "auth": {"username": "$GOST_USER", "password": "$(cat "$PASSF")"}
  },
  "log": {"level": "warn"}
}
JSON
  install -m 600 -o "$RUSER" -g "$RUSER" "$TMP/gost.json" "$GOST_CFG"
  GOST_CHANGED=1
fi

# agent 配置
if [[ $MODE == install ]]; then
  SERVER_ID=$(json_get server_id "$CFG")
  [[ $SERVER_ID =~ ^[A-Za-z0-9._-]{1,64}$ ]] || SERVER_ID=$(tr -d '-' </proc/sys/kernel/random/uuid)
  cat >"$TMP/agent.json" <<JSON
{
  "role": "agent",
  "panel_url": $(json_str "$PANEL"),
  "agent_token": $(json_str "$TOKEN"),
  "server_id": "$SERVER_ID",
  "server_name": $(json_str "$NAME"),
  "region": "$REGION",
  "capacity_mbps": $CAPACITY,
  "public_ip4": "$IP4",
  "public_ip6": "$IP6",
  "port_min": $PORT_MIN,
  "port_max": $PORT_MAX,
  "health_port": $HEALTH_PORT,
  "state_dir": "$STATE",
  "gost": {
    "api": "$GOST_API",
    "user": "$GOST_USER",
    "password_file": "$PASSF",
    "config_file": "$GOST_CFG"
  }
}
JSON
  install -m 640 -o root -g "$RUSER" "$TMP/agent.json" "$CFG"
fi

# 内核参数：出站连接用规则端口范围以上的端口；有 BBR 就用 fq + BBR
{
  echo "$MARK"
  if ((PORT_MAX + 1000 <= 65535)); then
    echo "net.ipv4.ip_local_port_range = $((PORT_MAX + 1)) 65535"
  else
    echo "警告：port_max（$PORT_MAX）太大，留给出站连接的端口不足 1000 个，没有修改 ip_local_port_range" >&2
  fi
  modprobe tcp_bbr >/dev/null 2>&1 || true
  if grep -qw bbr /proc/sys/net/ipv4/tcp_available_congestion_control 2>/dev/null; then
    echo "net.core.default_qdisc = fq"
    echo "net.ipv4.tcp_congestion_control = bbr"
  fi
} >"$TMP/sysctl.conf"
install -m 644 "$TMP/sysctl.conf" "$SYSCTL"
if [[ -d /sys/module/tcp_bbr ]]; then
  printf '%s\ntcp_bbr\n' "$MARK" >"$MODLOAD"
fi
sysctl -q -p "$SYSCTL" || echo "警告：部分内核参数没能生效（容器类 VPS 常见），请检查 $SYSCTL" >&2

# systemd
mem_kb=$(awk '/^MemTotal:/ { print $2 }' /proc/meminfo)
MEMLIMIT=$((mem_kb * 6 / 10 / 1024))
UNIT_CHANGED=0
put_unit() { # name content
  if [[ ! -f $UNITS/$1 ]] || [[ $(cat "$UNITS/$1") != "$2" ]]; then
    printf '%s\n' "$2" >"$UNITS/$1"
    [[ $1 != gost.service ]] || UNIT_CHANGED=1
  fi
}
put_unit gost.service "[Unit]
Description=gost (forwarding for realm-panel)
$MARK
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=0

[Service]
User=$RUSER
Group=$RUSER
Environment=GOMEMLIMIT=${MEMLIMIT}MiB
ExecStart=$GOST -C $GOST_CFG
LimitNOFILE=1048576
Restart=always
RestartSec=1

[Install]
WantedBy=multi-user.target"
put_unit realm-agent.service "[Unit]
Description=realm-panel agent
$MARK
After=network-online.target gost.service
Wants=network-online.target gost.service
StartLimitIntervalSec=0

[Service]
User=$RUSER
Group=$RUSER
ExecStart=$BIN -config $CFG
AmbientCapabilities=CAP_NET_ADMIN
CapabilityBoundingSet=CAP_NET_ADMIN
LimitNOFILE=65536
Nice=5
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target"
systemctl daemon-reload
systemctl enable gost realm-agent >/dev/null 2>&1
if ! systemctl is-active -q gost; then
  systemctl start gost
elif [[ $GOST_CHANGED == 1 || $UNIT_CHANGED == 1 ]]; then
  say "重启 gost（正在转发的连接会断开一次）"
  systemctl restart gost
fi
systemctl restart realm-agent

sleep 5
if ! systemctl is-active -q gost || ! systemctl is-active -q realm-agent; then
  journalctl -u gost -u realm-agent -n 30 --no-pager -o cat || true
  die "服务没有正常运行，见上面的日志"
fi
journalctl -u realm-agent -n 8 --no-pager -o cat || true

PORT_MIN=$(json_get port_min "$CFG")
PORT_MAX=$(json_get port_max "$CFG")
HEALTH_PORT=$(json_get health_port "$CFG")
echo
say "完成：agent 和 gost 已运行（服务器 ID：$(json_get server_id "$CFG")，名称：$(json_get server_name "$CFG")）"
echo "   一般 10 秒内出现在面板「管理 → 服务器」里。"
echo "   请在云服务商的防火墙 / 安全组里放行入站："
echo "     TCP + UDP  $PORT_MIN-$PORT_MAX（转发端口）"
echo "     TCP        $HEALTH_PORT（健康检查，面板据此判断服务器能否连通）"
if command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q '^Status: active'; then
  echo "   本机 ufw 已启用，还要放行："
  echo "     ufw allow $PORT_MIN:$PORT_MAX/tcp; ufw allow $PORT_MIN:$PORT_MAX/udp; ufw allow $HEALTH_PORT/tcp"
fi
if command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1; then
  echo "   本机 firewalld 已启用，还要放行："
  echo "     firewall-cmd --permanent --add-port=$PORT_MIN-$PORT_MAX/tcp --add-port=$PORT_MIN-$PORT_MAX/udp --add-port=$HEALTH_PORT/tcp && firewall-cmd --reload"
fi
exit 0
}
