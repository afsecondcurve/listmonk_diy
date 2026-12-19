# listmonk\_diy 宝塔面板部署操作指南

本文档说明如何把本仓库（listmonk 二次开发版）部署到已安装 **宝塔 Linux 面板** 的服务器上。所有命令在宝塔面板「终端」或 SSH 中以 root 身份执行，面板界面操作会单独标注。

部署形态：



* 单个 `./listmonk` 二进制（内嵌后台前端、模板、SQL、语言包）

* 宝塔安装的 Nginx + PostgreSQL

* systemd 托管 `listmonk` 进程

* 宝塔站点 + Let's Encrypt 提供 HTTPS 反向代理

> 本仓库包含后台中文界面、邮件任务编辑、逐封投递明细、IMAP 回复追溯等定制功能，
>
> **不能使用上游&#x20;**
>
> `listmonk/listmonk`
>
> **&#x20;镜像或上游二进制**
>
> ，必须用本仓库源码执行 
>
> `make dist`
>
>  构建。



***

## 一、前置条件



* 已安装宝塔 Linux 面板（建议使用最新稳定版），并已登录面板

* 一台 Linux 服务器，x86\_64（amd64）或 arm64

* 一个解析到服务器公网 IP 的域名，例如 `mail.example.com`

* 云服务器安全组放行 `22`、`80`、`443`

* 构建机（开发机或 CI）需要：Go（版本见 `go.mod`，当前 1.27.3）、Bun、Python 3、GNU make、git



***

## 二、宝塔面板安装软件

进入宝塔面板 → **软件商店**，安装以下软件：



1. **Nginx**（任意稳定版本，推荐 1.24+）

2. **PostgreSQL 管理器**，并在其中安装 PostgreSQL 15/16/17/18（最低 12；已安装 18.x 无需降级，可直接使用）

> 也可以只通过终端安装 PostgreSQL，但本文按宝塔「PostgreSQL 管理器」的路径 
>
> `/www/server/pgsql`
>
>  编写命令；如实际安装路径不同，用 
>
> `which psql`
>
>  或 
>
> `psql --version`
>
>  确认并替换。

面板 → **安全**，确认放行 `22`、`80`、`443` 端口；**不要**放行 `5432` 和 `9000`。



***

## 三、创建数据库和用户

### 方式 1：宝塔面板创建（推荐）

面板 → **数据库** → **PostgreSQL** → **添加数据库**：



| 配置项  | 值                                     |
| ---- | ------------------------------------- |
| 数据库名 | `listmonk`                            |
| 用户名  | `listmonk`                            |
| 密码   | 自定义强密码（记下来，稍后写入配置）                    |
| 编码   | `UTF8`                                |
| 访问权限 | 本地服务器（[localhost](https://localhost)） |

### 方式 2：终端命令创建



```
PG_BIN=/www/server/pgsql/bin

sudo -u postgres "$PG_BIN/psql" <<'SQL'
CREATE USER listmonk WITH PASSWORD '请替换为强密码';
CREATE DATABASE listmonk OWNER listmonk ENCODING 'UTF8' TEMPLATE template0;
SQL
```

### 创建必需扩展（两种方式都需要执行）

`listmonk` 初始化数据库时会用到 `pgcrypto` 和 `pg_trgm`，需提前用超级用户创建（宝塔 PostgreSQL 管理器的「扩展安装」列表可能显示不全，以 SQL 执行结果为准）：



```
PG_BIN=/www/server/pgsql/bin

sudo -u postgres "$PG_BIN/psql" -d listmonk -c "CREATE EXTENSION IF NOT EXISTS pgcrypto;"
sudo -u postgres "$PG_BIN/psql" -d listmonk -c "CREATE EXTENSION IF NOT EXISTS pg_trgm;"
```

测试本地密码连接：



```
"$PG_BIN/psql" "host=127.0.0.1 port=5432 user=listmonk password='请替换为强密码' dbname=listmonk" -c "SELECT 1;"
```

> 如 PostgreSQL 端口不是默认 5432，后续 
>
> `config.toml`
>
>  里同步修改。



***

## 四、构建二进制

在开发机 / 构建机执行（不要在服务器上使用上游二进制）：



```
cd /path/to/listmonk_diy
git status

# Linux x86_64
make dist GOOS=linux GOARCH=amd64
# ARM64 服务器改为：
# make dist GOOS=linux GOARCH=arm64

file listmonk   # 应显示 ELF 64-bit LSB executable, x86-64
```

> 注意：
>
> `make dist`
>
>  产出的 
>
> `listmonk`
>
>  是 Linux ELF 文件，无法在 macOS 上直接执行 
>
> `./listmonk --version`
>
> ，属正常现象。
>
> `make build`
>
>  只编译不带静态资源的二进制，不能用于部署。

通过 SFTP 或宝塔面板 → **文件**，把 `listmonk` 上传到服务器临时目录 `/tmp/listmonk`。



***

## 五、安装程序和目录权限

在宝塔终端执行：



```
# 创建专用运行用户
useradd --system --home-dir /var/lib/listmonk --shell /usr/sbin/nologin listmonk 2>/dev/null || true

# 程序目录、配置目录、数据目录
mkdir -p /opt/listmonk /etc/listmonk
install -d -o listmonk -g listmonk -m 0750 /var/lib/listmonk /var/lib/listmonk/uploads

# 安装二进制
install -o root -g root -m 0755 /tmp/listmonk /opt/listmonk/listmonk
/opt/listmonk/listmonk --version
```



***

## 六、创建配置文件

在宝塔终端执行（把密码替换为第三步设置的密码）：



```
cat > /etc/listmonk/config.toml <<'TOML'
[app]
# 只监听本机，由宝塔 Nginx 反向代理对外提供 HTTPS
address = "127.0.0.1:9000"

[db]
host = "127.0.0.1"
port = 5432
user = "listmonk"
password = "请替换为强密码"
database = "listmonk"
ssl_mode = "disable"
max_open = 25
max_idle = 25
max_lifetime = "300s"
params = ""
TOML

chown root:listmonk /etc/listmonk/config.toml
chmod 640 /etc/listmonk/config.toml
```

说明：



* `root_url`、上传目录、SMTP 等应用配置保存在数据库中，后续在后台「设置」中修改；不要写进 `config.toml`（同名配置会被数据库设置覆盖）。

* 配置文件含数据库密码，权限保持 `640 root:listmonk`，不要放到网站根目录下。



***

## 七、初始化数据库（仅首次）



```
sudo -u listmonk /opt/listmonk/listmonk --config /etc/listmonk/config.toml --install --yes
```

可选：初始化时直接创建超级管理员（推荐，避免首次打开页面时再创建）：



```
sudo -u listmonk env \
  LISTMONK_ADMIN_USER=admin \
  LISTMONK_ADMIN_PASSWORD='请替换为至少8位强密码' \
  LISTMONK_ADMIN_API_USER=api \
  /opt/listmonk/listmonk --config /etc/listmonk/config.toml --install --yes
```



* 用户名至少 3 个字符，密码至少 8 个字符。

* 设置 `LISTMONK_ADMIN_API_USER` 时，API Token 会只在 stderr 输出一次（`export LISTMONK_ADMIN_API_TOKEN="..."`），请立即保存。

* 未使用环境变量创建管理员时，首次访问 `/admin` 会进入创建管理员页面。

* 不要对已初始化的数据库重复执行非幂等 `--install`；升级使用 `--upgrade --yes`。



***

## 八、配置 systemd 服务

在宝塔终端执行：



```
cat > /etc/systemd/system/listmonk.service <<'UNIT'
[Unit]
Description=listmonk newsletter & mailing list manager
Documentation=https://listmonk.app/docs/
Wants=network-online.target
After=network-online.target postgresql.service

[Service]
Type=simple
User=listmonk
Group=listmonk
WorkingDirectory=/var/lib/listmonk
StateDirectory=listmonk
StateDirectoryMode=0750
Environment=TZ=Asia/Shanghai

# 每次启动前自动执行幂等的数据库升级
ExecStartPre=/opt/listmonk/listmonk --config /etc/listmonk/config.toml --upgrade --yes
ExecStart=/opt/listmonk/listmonk --config /etc/listmonk/config.toml

Restart=on-failure
RestartSec=5
TimeoutStopSec=30
LimitNOFILE=65535

# 基础安全加固
NoNewPrivileges=true
CapabilityBoundingSet=
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictNamespaces=true
RestrictRealtime=true
LockPersonality=true
MemoryDenyWriteExecute=true
RestrictAddressFamilies=AF_INET AF_INET6
SystemCallArchitectures=native
UMask=0027

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
systemctl enable --now listmonk
systemctl status listmonk --no-pager
```

确认只监听本机：



```
ss -lntp | grep 9000
# 应显示 127.0.0.1:9000
```

查看日志：



```
journalctl -u listmonk -f
```

> 说明：同一数据库只允许一个 "主动" 实例（负责发送调度、质量检测、IMAP 抓取等）。如需部署多个仅提供 Web 的实例，额外实例启动命令加 
>
> `--passive`
>
> 。一般单实例部署无需关心。
> 不建议在宝塔「进程守护管理器」里再启动一份 
>
> `listmonk`
>
> ，避免和 systemd 冲突或重复消费任务。



***

## 九、宝塔站点、反向代理与 HTTPS

### 1. 添加站点

宝塔面板 → **网站** → **添加站点**：



| 配置项    | 值                                            |
| ------ | -------------------------------------------- |
| 域名     | `mail.example.com`                           |
| 根目录    | `/www/wwwroot/mail.example.com`（保持默认即可，不放程序） |
| PHP 版本 | 纯静态                                          |
| 创建数据库  | 不创建                                          |
| 创建 FTP | 不创建                                          |

### 2. 申请 HTTPS 证书

进入该站点 → **设置** → **SSL** → **Let's Encrypt**：



1. 选择域名 `mail.example.com`

2. 点击申请，等待签发成功

3. 开启 **强制 HTTPS**

> 申请前确认域名已解析到本机，且宝塔面板「安全」和云安全组已放行 80 端口。

### 3. 添加反向代理

站点设置 → **反向代理** → **添加反向代理**：



| 配置项    | 值                       |
| ------ | ----------------------- |
| 名称     | `listmonk`              |
| 目标 URL | `http://127.0.0.1:9000` |
| 发送域名   | `$host`                 |
| 缓存     | 关闭                      |

保存后，在反向代理列表点「配置文件」，确认或补充以下代理头与超时：



```
proxy_http_version 1.1;
proxy_set_header Host $host;
proxy_set_header X-Real-IP $remote_addr;
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
proxy_set_header X-Forwarded-Proto $scheme;
proxy_read_timeout 300s;
```

### 4. 补充上传上限与 SSE 事件流配置

站点设置 → **配置文件**，在 `server { ... }` 内增加：



```
# 媒体上传、联系人/邮件导入的请求体上限
client_max_body_size 100m;

# 后台错误/日志事件流（SSE），关闭缓冲并延长超时
location = /api/events {
    proxy_pass http://127.0.0.1:9000;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header Connection "";
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_buffering off;
    proxy_cache off;
    proxy_read_timeout 3600s;
}
```

应用配置并重载 Nginx：



```
/www/server/nginx/sbin/nginx -t && /www/server/nginx/sbin/nginx -s reload
```

或在宝塔面板保存配置文件后自动重载；如提示错误按报错行修正。

> 说明：宝塔反向代理生成的 
>
> `location ^~ /`
>
>  不会影响 
>
> `location = /api/events`
>
> ，精确匹配优先级最高。



***

## 十、首次登录与后台配置



1. 浏览器访问 `https://mail.example.com/admin`，使用管理员账号登录（未通过环境变量创建时，首次访问会创建管理员）。后台默认简体中文，右上角可切换「简体中文 / English」。

2. **设置 → 常规**：将 `root_url` 设为 `https://mail.example.com`（不要带结尾斜杠）。跟踪链接、退订链接、公开订阅页都会使用该地址，请在建任务前设置正确。

3. **设置 → 媒体**：上传方式选 `filesystem`，上传目录填写 `/var/lib/listmonk/uploads`，URL 前缀 `/uploads`。

4. **设置 → SMTP**：填写发信服务器并发送测试邮件。部分云厂商封禁 25 端口，改用 465/587 或申请解封。

5. 按需配置站点名称、发件人、公开订阅页、退信处理、IMAP 信箱等。

6. 如保存设置后提示需要重启，执行：



```
systemctl restart listmonk
```



***

## 十一、部署验证



```
# 服务状态与日志
systemctl status listmonk --no-pager
journalctl -u listmonk -n 100 --no-pager

# 本机直连
curl -I http://127.0.0.1:9000/admin

# 公网 HTTPS
curl -I https://mail.example.com/admin
```

浏览器实测建议至少覆盖：



* 管理员登录、中英文切换、保存设置

* 新建列表、添加 / 导入联系人

* 上传一张媒体图片，确认 `https://mail.example.com/uploads/...` 可打开，文件保存在 `/var/lib/listmonk/uploads`

* 绑定 SMTP 后给自己发一封测试邮件，确认跟踪链接和退订链接域名为 `https://mail.example.com`



***

## 十二、备份（宝塔计划任务）

数据库和上传目录需要一起备份；数据库包含设置和 `internal.secret_key`，丢失后所有联系人、任务、签名链接都会受影响。

进入宝塔面板 → **计划任务** → **添加任务**：



| 配置项  | 值             |
| ---- | ------------- |
| 任务类型 | Shell 脚本      |
| 任务名称 | `listmonk 备份` |
| 执行周期 | 每天 03:30      |

脚本内容：



```
#!/bin/bash
set -euo pipefail

PG_BIN=/www/server/pgsql/bin
BACKUP_DIR=/www/backup/listmonk
STAMP=$(date +%F-%H%M)
mkdir -p "$BACKUP_DIR"

runuser -u postgres -- "$PG_BIN/pg_dump" -Fc listmonk > "$BACKUP_DIR/listmonk-$STAMP.dump"
tar czf "$BACKUP_DIR/uploads-$STAMP.tar.gz" -C /var/lib/listmonk uploads

# 保留 14 天，按需调整
find "$BACKUP_DIR" -type f -mtime +14 -delete
```

添加后先点「执行」测试一次，并确认 `/www/backup/listmonk` 下生成了 `.dump` 和 `.tar.gz` 文件。建议定期下载或同步到异地存储。

### 恢复要点

在维护窗口停掉所有应用实例，保留当前数据库、配置和上传目录。将 `STAMP` 替换为同一批备份的时间，确认 `listmonk_restore` 和暂存目录尚不存在。以下命令将归档恢复到新库，任一步失败都会中止，应用保持停止。

```bash
(
  set -e
  umask 077
  PG_BIN=/www/server/pgsql/bin
  BACKUP_DIR=/www/backup/listmonk
  STAMP=YYYY-MM-DD-HHMM
  STAGE="/var/lib/listmonk/restore-$STAMP"
  test -s "$BACKUP_DIR/listmonk-$STAMP.dump"
  test -s "$BACKUP_DIR/uploads-$STAMP.tar.gz"
  systemctl stop listmonk
  mkdir "$STAGE"
  tar xzf "$BACKUP_DIR/uploads-$STAMP.tar.gz" -C "$STAGE"
  chown -R listmonk:listmonk "$STAGE/uploads"

  sudo -u postgres "$PG_BIN/createdb" -O listmonk -E UTF8 -T template0 listmonk_restore
  sudo -u postgres "$PG_BIN/psql" -X -v ON_ERROR_STOP=1 -d listmonk_restore \
    -c "CREATE EXTENSION IF NOT EXISTS pgcrypto; CREATE EXTENSION IF NOT EXISTS pg_trgm;"
  sudo -u postgres "$PG_BIN/pg_restore" --exit-on-error --single-transaction \
    --no-owner --no-comments --role=listmonk -d listmonk_restore < "$BACKUP_DIR/listmonk-$STAMP.dump"
  sudo -u postgres "$PG_BIN/psql" -X -v ON_ERROR_STOP=1 -d listmonk_restore <<'SQL'
SET ROLE listmonk;
SELECT value->>-1 FROM settings WHERE key = 'migrations';
SELECT count(*) FROM subscribers;
SELECT count(*) FROM campaigns;
SQL
)
```

扩展由 `postgres` 创建，应用角色无权改写扩展注释，因此这里用 `--no-comments` 跳过归档里的所有数据库对象注释。若恢复失败，检查备份格式、磁盘空间和扩展权限，另选空库和暂存目录重试。

核对迁移版本、联系人和任务数量、上传文件及备份后的新增数据。确认无误后，将 `/etc/listmonk/config.toml` 的 `[db]` 下 `database` 指向 `listmonk_restore`，把原 `/var/lib/listmonk/uploads` 改名保留，再将暂存目录中的 `uploads` 移到原位置。回滚时先换回匹配的二进制，核对在途投递记录，确认不会重复发送后再执行 `systemctl start listmonk`。后续备份命令也要使用切换后的库名。

***

## 十三、升级

升级前按第十二节备份数据库。

在构建机重新打包：



```
make dist GOOS=linux GOARCH=amd64
```

上传新的 `listmonk` 到服务器 `/tmp/listmonk-new` 后执行：



```
systemctl stop listmonk
cp -a /opt/listmonk/listmonk /opt/listmonk/listmonk.bak
install -o root -g root -m 0755 /tmp/listmonk-new /opt/listmonk/listmonk
systemctl start listmonk
systemctl status listmonk --no-pager
```

`systemd` 启动前会自动执行 `--upgrade --yes`。也可以先手动升级再启动：



```
sudo -u listmonk /opt/listmonk/listmonk --config /etc/listmonk/config.toml --upgrade --yes
```

注意：



* 升级包含数据库迁移，部分迁移不可回退；异常时用升级前备份恢复。

* 必须使用 `make dist` 打包过静态资源的二进制，否则页面样式 / 脚本仍是旧版甚至 404。

* `--upgrade` 幂等，可重复执行。



***

## 十四、常见问题排查



| 现象                                                         | 排查方向                                                                                                                                               |
| ---------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| `exec format error: ./listmonk`                            | 在 macOS 上执行了 Linux 二进制；该文件给服务器用，到服务器上运行                                                                                                            |
| 启动报 `database does not appear to be setup. Run --install.` | 尚未初始化数据库，执行第七节 `--install --yes`                                                                                                                   |
| 启动报 `error connecting to DB`                               | 检查宝塔 PostgreSQL 是否运行、端口 / 账号 / 密码是否一致、扩展是否已创建、本机密码登录是否正常                                                                                           |
| `--install` 报 `extension "pgcrypto" is not available`       | 说明 `listmonk` 库里没有该扩展：先在 `listmonk` 库执行 `CREATE EXTENSION IF NOT EXISTS pgcrypto;` 和 `pg_trgm`；若 `pg_available_extensions` 里也查不到，检查 `/www/server/pgsql/share/extension/pgcrypto*` 是否缺失，缺失时需在宝塔重装/修复 PostgreSQL                                                              |
| 启动报 `config file not found`                                | 检查 `/etc/listmonk/config.toml` 是否存在，权限是否能被 `listmonk` 用户读取                                                                                         |
| 宝塔站点访问 502                                                 | `systemctl status listmonk` 看进程是否存活；确认应用监听 `127.0.0.1:9000`；查看反向代理目标 URL 是否正确                                                                      |
| 上传媒体 / 导入文件失败                                              | 上传目录需对 `listmonk` 用户可写；默认 `StateDirectory=/var/lib/listmonk` 下只有该目录可写，改到其他绝对路径需调整目录权限和 systemd 的 `ReadWritePaths=`；同时确认 `client_max_body_size` 足够大 |
| 后台日志 / 错误提示不实时刷新                                           | Nginx 未对 `/api/events` 关闭缓冲，按第九节添加 `proxy_buffering off` 并重载 Nginx                                                                                 |
| 邮件里的退订 / 跟踪链接是 [localhost](https://localhost) 或旧域名         | 后台「设置 → 常规」修改 `root_url` 为 `https://mail.example.com`，保存后按提示重启                                                                                     |
| 发信连接 SMTP 超时                                               | 云厂商封禁出站 25 端口，改用 465/587 或申请解封                                                                                                                     |
| 升级后页面样式错乱或功能是旧版                                            | 替换的二进制不是 `make dist` 产物，重新构建打包后替换并重启                                                                                                               |
| 本机 `psql: command not found`                               | 使用完整路径 `/www/server/pgsql/bin/psql`，或确认宝塔 PostgreSQL 管理器安装路径                                                                                       |



***

## 十五、部署检查清单



* [ ] 宝塔软件商店已安装 Nginx、PostgreSQL 管理器（PostgreSQL 版本 >= 12）

* [ ] 已创建 `listmonk` 数据库和用户，并创建 `pgcrypto`、`pg_trgm` 扩展

* [ ] 使用本仓库源码 `make dist GOOS=linux GOARCH=amd64` 生成 Linux 二进制

* [ ] `/opt/listmonk/listmonk` 权限 755，`/etc/listmonk/config.toml` 权限 640（root:listmonk）

* [ ] 已执行 `--install --yes` 初始化数据库并创建管理员

* [ ] systemd 服务已 `enable --now`，自动执行 `--upgrade --yes`

* [ ] 宝塔站点已添加域名、申请 Let's Encrypt 证书并开启强制 HTTPS

* [ ] 反向代理指向 `http://127.0.0.1:9000`，已配置 `client_max_body_size 100m` 和 `/api/events` SSE 关闭缓冲

* [ ] 宝塔「安全」和云安全组仅放行 22/80/443，未放行 5432/9000

* [ ] 后台已配置 `root_url`、上传目录、SMTP，并完成测试发信

* [ ] 宝塔计划任务已配置数据库 + 上传目录备份并测试执行成功