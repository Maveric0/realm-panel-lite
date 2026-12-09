# realm-panel

TCP/UDP 端口转发面板，含转发服务器上的 agent。转发服务器可以是任何 VPS 或独立服务器，任何服务商都可以。

一个程序，两种角色：

- **面板**（`"role": "panel"`）：网站、用户、套餐、计费（易支付 + USDT）、Telegram 机器人、规则、流量统计和限额、分组、地区、Cloudflare 入口域名（分组入口域名 + 用户专属 CNAME 域名）、监控页、探针页、管理后台、负载过高时暂停解析、CPU / steal 显示、被墙检测。只跑一台，放在反向代理后面，数据存在 MySQL。
- **agent**（`"role": "agent"`）：跑在每台转发服务器上，用 gost v3 按面板下发的规则转发，上报流量、带宽、负载和连通性。

## 准备

- 面板服务器：Linux + systemd，能跑 MySQL 8（同机或另一台都行），有反向代理（nginx、OpenResty、Caddy 等）负责 HTTPS。
- MySQL 8.0 以上。
- 一个域名，DNS 托管在 Cloudflare：面板自己的域名（如 `panel.example.com`），以及给用户用的入口域名（可以是同一个 zone）。
- Cloudflare API 令牌：权限为 **区域 → 区域 → 读取** 和 **区域 → DNS → 编辑**，资源包含入口域名所在的 zone。
- 转发服务器：Debian / Ubuntu 或 RHEL 系（Rocky、Alma 等），systemd，x86_64 或 arm64，root 权限。

编译（需要 Go，版本见 `go.mod`）：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/realm-panel-linux-amd64 ./cmd/realm-panel
```

面板和 agent 是同一个程序。面板会把它自己的程序提供给转发服务器下载（`/dl/realm-panel-linux-<架构>`），所以只提供和面板相同架构的版本；转发服务器架构不同时，另外编译一份（`GOARCH=arm64`），用 `install-agent.sh --binary-url` 安装。

## 安装面板

1. 建库和账号（MySQL 在本机时）：

   ```sql
   CREATE DATABASE realm_panel CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
   CREATE USER 'realm_panel'@'127.0.0.1' IDENTIFIED BY '数据库密码';
   GRANT ALL PRIVILEGES ON realm_panel.* TO 'realm_panel'@'127.0.0.1';
   ```

   表由面板自动创建。

2. 写配置 `config.json`（字段说明见下面的[配置参考](#配置参考)）：

   ```json
   {
     "role": "panel",
     "domain": "panel.example.com",
     "admin_emails": ["admin@example.com"],
     "agent_token": "用 openssl rand -hex 32 生成",
     "secret_key": "用 openssl rand -base64 32 生成",
     "cf_token": "Cloudflare API 令牌",
     "default_region": "hk",
     "db": {
       "plain": "127.0.0.1:3306",
       "user": "realm_panel",
       "password": "数据库密码",
       "name": "realm_panel"
     }
   }
   ```

   `secret_key` 用来加密数据库里保存的密钥（支付密钥、机器人令牌等）并签名探针页的登录，装好后不要再改。

3. 安装（root）：

   ```bash
   tools/install-panel.sh dist/realm-panel-linux-amd64 config.json
   ```

   脚本会先检查数据库（连接、建表），通过后再安装程序和 systemd 服务 `realm-panel`，配置放在 `/etc/realm-panel/config.json`。MySQL 跑在本机时，可以加上 `PANEL_AFTER=mysql.service`（或 `docker.service`），让面板在它之后启动。

4. 配置反向代理，把 `https://panel.example.com` 转到 `http://127.0.0.1:18460`。nginx 示例：

   ```nginx
   location / {
       proxy_pass http://127.0.0.1:18460;
       proxy_set_header Host $host;
       proxy_set_header X-Real-IP $remote_addr;
       proxy_http_version 1.1;
       proxy_read_timeout 120s;      # agent 长轮询 50 秒
       client_max_body_size 16m;     # agent 断线后补报的流量、批量导入规则
   }
   ```

   面板只认本机反向代理传来的 `X-Real-IP`。

5. 打开网站，用 `admin_emails` 里的邮箱注册，这个账号就是管理员。在「管理」里依次设置：入口域名、套餐、支付（易支付 / USDT）、Telegram 机器人等。

   首次启动时套餐只有两个：「免费」（0 个端口）和处于下架状态、0 个端口的「按流量」。包月套餐在「管理 → 套餐」里新增。要卖按流量，先在「管理 → 设置 → 流量价格」填每 TB 价格（可加批量价），再在「管理 → 套餐」给「按流量」设端口数并上架。包月套餐没有单独设置流量重置价时，重置价按套餐流量 TB 数（向上取整）× 每 TB 价格计算。程序没有内置的每 TB 价格：填写之前，「按流量」不能上架，没有单独设置重置价的包月套餐也不能买流量重置。

### 数据库在另一台机器上

最简单的做法是 `db.plain` 直连（MySQL 只对面板服务器的 IP 开放 3306）。如果不想把 MySQL 开放到公网，可以选用 `realm-dbgate`：一个双向 TLS 入口，装在数据库服务器上，没有客户端证书连不上。见 `tools/gen-db-certs.sh`（生成证书）和 `tools/setup-dbgate.sh`（安装，脚本开头有说明），面板配置改填 `db.gate`、`db.ca`、`db.cert`、`db.key`，不填 `db.plain`。

## 添加转发服务器

在面板「管理 → 服务器 → 添加服务器」里复制安装命令，在新服务器上用 root 运行：

```bash
curl -fsSL https://panel.example.com/dl/install-agent.sh | bash -s -- \
  --panel https://panel.example.com --token <AGENT_TOKEN> --name hk-1 --region hk
```

`<AGENT_TOKEN>` 换成面板配置里的 `agent_token`（也可以不写 `--token`，改用环境变量 `AGENT_TOKEN` 传入）。脚本：

- 创建系统用户 `realmfwd`；
- 从 GitHub 下载 gost v3.3.3，按发布页的 `checksums.txt` 校验后装到 `/usr/local/bin/gost`；
- 从面板下载 agent 程序并按 `.sha256` 校验，装到 `/usr/local/bin/realm-panel`；
- 写配置 `/etc/realm-panel/agent.json`（随机生成 `server_id`，以后升级保留）、gost 接口密码 `/etc/realm-panel/gost-api.pass` 和初始的 `/var/lib/realm-panel/gost.json`；
- 安装 systemd 服务 `gost` 和 `realm-agent`；
- 写 `/etc/sysctl.d/90-realm-agent.conf`：出站连接只用规则端口范围以上的端口（`net.ipv4.ip_local_port_range`），内核支持时启用 fq + BBR。

其他选项：

| 选项 | 说明 |
| --- | --- |
| `--name` | 服务器名称，默认主机名 |
| `--region` | 地区代码：`hk` `jp` `sg` `kr` `tw` `us` `de` `uk`。不填则由管理员在后台指定，否则用面板的默认地区 |
| `--capacity` | 带宽上限（Mbps），用于负载过高时暂停解析；不填 = 不暂停 |
| `--public-ip4` / `--public-ip6` | 固定公网地址（默认每 20 秒用 ip.sb 查询）；没有 IPv6 填 `none` |
| `--binary-url` | 从别处下载 agent 程序（同时要有 `URL.sha256`），或填本机文件路径 |
| `--port-min` / `--port-max` / `--health-port` | 规则端口范围和健康检查端口，要和面板配置一致；默认 `10001` / `55000` / `9999`。面板改过这几项时，「添加服务器」里的命令会自动带上 |

装好后约 10 秒服务器就会出现在后台列表里，进默认组。**记得在服务商的防火墙 / 安全组里放行**：转发端口（默认 TCP + UDP 10001-55000）和健康检查端口（默认 TCP 9999，面板据此判断服务器能否连通）。脚本最后会列出这些端口；本机开着 ufw / firewalld 时也会给出放行命令。

重新运行安装命令（不带 `--upgrade`）会按新参数重写配置，`server_id` 和 gost 接口密码保留；端口范围和健康检查端口没给 `--port-min` / `--port-max` / `--health-port` 时也沿用现有配置。

## 升级

面板：编译新版本，然后

```bash
tools/install-panel.sh dist/realm-panel-linux-amd64
```

不给配置文件参数时沿用现有配置。

转发服务器：面板升级后，在每台服务器上运行

```bash
curl -fsSL https://panel.example.com/dl/install-agent.sh | bash -s -- --upgrade
```

它保留 `/etc/realm-panel/agent.json`，换成面板当前版本的程序（已经一样就跳过），gost 版本不对时更新 gost，并更新 systemd 服务和内核参数。只有 gost 本身或它的服务文件变了才会重启 gost（正在转发的连接会断开一次），重启 agent 不影响转发。

## 被墙检测和解析

每台转发服务器上的 agent 每 30 秒检测一次本机能否连到中国大陆：IPv4 连大陆的几家公共 DNS，IPv6 连大陆的高校和运营商网站，同时连几个境外地址作对照（境外也连不上时算本机断网，这次检测不计）。连续两次失败判定为被墙，IPv4 和 IPv6 分开判断。

- 被墙的 IPv4 从入口域名撤下，后台服务器列表里标为「被墙」。它是某个入口域名的最后一条记录时暂时保留，免得域名没有解析。换 IP 由管理员自己操作：在服务商那里给服务器换一个 IPv4，agent 上报新地址后，面板按新地址更新解析（配置里固定了 `public_ip4` 的，要同时改掉）。
- 被墙的 IPv6 从入口域名撤下 AAAA 记录，双栈域名的客户端改走 IPv4；`v6-` 开头的域名保留最后一条。
- 地址恢复连通后自动加回入口域名。
- 多台服务器同时失联时，面板认为是自己断网，不因为失联撤解析，等有服务器重新上报后再处理。

不需要这项检测时，在 agent 配置里设 `"no_gfw_check": true`。

## 移除服务器

在「管理 → 服务器」里点「移除服务器」：

- 立即删除它的入口解析，清掉它的分组、地区、解析开关等设置；
- 面板拒收它的上报；它用现有规则再转发 10 分钟（让还缓存着旧地址的用户不断线），之后清空所有转发，在服务器上待机；
- 它留在列表里，标为「已移除」。点「允许重新接入」后，它一般在 10 分钟内重新连上面板，按新服务器处理。

离线的服务器以「离线」留在列表里，直到管理员移除。

这台机器不再使用时，登录服务器卸载（见下）。卸载后列表里的「已移除」那一行可以点「允许重新接入」清掉：它不会再上报，也就不会再出现。同一台机器卸载后重新安装会得到新的 `server_id`，按新服务器处理。

## 卸载

转发服务器：

```bash
curl -fsSL https://panel.example.com/dl/install-agent.sh | bash -s -- --uninstall
```

删除 `gost`、`realm-agent` 服务、两个程序、`/etc/realm-panel`、`/var/lib/realm-panel`、内核参数文件和 `realmfwd` 用户。已经生效的内核参数在重启后恢复系统默认。

面板：

```bash
systemctl disable --now realm-panel
rm -f /etc/systemd/system/realm-panel.service /usr/local/bin/realm-panel
rm -rf /etc/realm-panel /var/lib/realm-panel
userdel realmpanel
```

数据库 `realm_panel` 需要时自行删除。

## 配置参考

配置是一个 JSON 文件（面板 `/etc/realm-panel/config.json`，agent `/etc/realm-panel/agent.json`）。程序里不含任何密钥，全部来自配置文件。

### 两种角色都用

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `role` | — | `"panel"` 或 `"agent"` |
| `agent_token` | — | agent 和面板通信用的共享密钥，至少 32 个字符，两边必须一致 |
| `state_dir` | `/var/lib/realm-panel` | 状态目录：面板放快照缓存，agent 放规则缓存、gost 配置和移除标记 |
| `port_min` / `port_max` | `10001` / `55000` | 规则可用的端口范围。面板按它检查规则；agent 按它找被其他程序占用的端口，并检查出站端口范围是否和它重叠。两边要一致 |
| `health_port` | `9999` | 健康检查端口：agent 让 gost 在这个端口上监听，面板连它判断服务器能否连通；规则不能用这个端口 |
| `public_ip4` / `public_ip6` | 空 | 固定本机公网地址；空 = 每 20 秒用 ip.sb 查询；`public_ip6` 填 `"none"` 表示没有 IPv6 |

### 面板

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `domain` | — | 面板域名，如 `panel.example.com`（必填） |
| `listen` | `127.0.0.1:18460` | 面板监听的 HTTP 地址，给反向代理用 |
| `admin_emails` | — | 这些邮箱的账号是管理员 |
| `secret_key` | — | base64 编码的 32 字节，加密数据库里保存的密钥、签名探针页登录（必填，装好后不要改） |
| `cf_token` | — | Cloudflare API 令牌，用来维护入口域名和用户专属域名的解析 |
| `default_region` | `hk` | 没有指定地区、配置里也没写地区的服务器算在这个地区 |
| `reserved_ports` | 空 | 规则不能使用的端口，如 `"8080,30000-30010"` |
| `db.plain` | 空 | MySQL 的 `host:port`，直连（一般用这个） |
| `db.user` / `db.password` | — | 数据库账号 |
| `db.name` | `realm_panel` | 数据库名 |
| `db.gate` | 空 | 不填 `db.plain` 时：realm-dbgate 的 `host:port` |
| `db.gate_name` | `realm-dbgate` | realm-dbgate 证书里的名字 |
| `db.ca` / `db.cert` / `db.key` | — | 连 realm-dbgate 用的 CA 证书、客户端证书和私钥的文件路径 |
| `no_dns` | `false` | 测试用：完全不改 DNS 记录 |
| `test_allow_loopback` | `false` | 本地测试用：允许 127.0.0.1 作为转发目标（agent 也认这个字段，并允许 `http://` 的面板地址） |

### agent

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `panel_url` | — | 面板地址，必须是 `https://` |
| `server_name` | 主机名 | 在后台和监控页显示的名字 |
| `server_id` | `/etc/machine-id` | 服务器在面板里的标识。用同一个镜像克隆的机器 machine id 相同，所以安装脚本会随机生成一个并在升级时保留 |
| `region` | 空 | 地区代码（`hk` `jp` `sg` `kr` `tw` `us` `de` `uk`）；管理员在后台指定的地区优先 |
| `capacity_mbps` | `0` | 带宽上限（Mbps）。同组同地区有多台服务器时，带宽长时间超过上限的 75% 就暂停解析到它一段时间；`0` = 不设置，不暂停 |
| `ephemeral_min` / `ephemeral_max` | `0` | 出站连接使用的端口范围，用于「临时端口占用」；`0` = 读内核的 `net.ipv4.ip_local_port_range` |
| `no_kill` | `false` | 删除规则时不断开已有连接。给没有 `CAP_NET_ADMIN` 权限的主机用 |
| `no_gfw_check` | `false` | 关闭被墙检测 |
| `gost.api` | `127.0.0.1:18080` | gost 的 API 地址 |
| `gost.user` | `panel` | gost API 用户名 |
| `gost.password_file` | `/etc/realm-panel/gost-api.pass` | gost API 密码所在的文件 |
| `gost.config_file` | `/var/lib/realm-panel/gost.json` | gost 的配置文件。agent 每次改完规则都把完整配置写进去，gost 重启后不用等面板就能恢复所有规则 |

出站端口范围和 `port_min`-`port_max` 重叠时，出站连接可能占用规则要用的端口，后台服务器列表的状态栏会提示「设置有问题」；安装脚本已经把出站端口范围设到 `port_max` 以上。

## 开发

```bash
gofmt -l internal cmd tools
go vet ./...
go test ./... -count=1
# 带 MySQL 的测试
REALM_TEST_MYSQL=127.0.0.1:3306 REALM_TEST_DB=realm_test go test ./... -count=1
```
