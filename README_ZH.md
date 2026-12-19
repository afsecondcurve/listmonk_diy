# listmonk_diy

**简体中文** | [English](README.md)

[![listmonk-logo](https://user-images.githubusercontent.com/547147/231084896-835dba66-2dfe-497c-ba0f-787564c0819e.png)](https://github.com/knadh/listmonk)

> **本仓库是基于 [listmonk](https://github.com/knadh/listmonk) 的二次开发版本（非官方 fork）**，与上游项目及其维护者没有隶属关系，也不是上游官方发行版。
>
> - 上游项目：**listmonk** — [GitHub](https://github.com/knadh/listmonk) ｜ [官网](https://listmonk.app) ｜ [在线演示](https://demo.listmonk.app)，由 Kailash Nadh / Zerodha Tech 开发与维护
> - 开源协议：**GNU AGPLv3**，完整条款见 [LICENSE](LICENSE)
> - 修改说明：本仓库自 2026-12 起基于上游 listmonk 修改，主要新增内容见下文「相对上游的新增功能」
>
> **Fork notice:** This is an unofficial fork of [listmonk](https://github.com/knadh/listmonk) licensed under AGPLv3. It is not affiliated with or endorsed by the upstream project.

listmonk 是一个独立、可自托管、高性能的 Newsletter 与邮件列表管理系统，打包为单个二进制文件，使用 PostgreSQL 作为数据存储。

[![listmonk-dashboard](https://github.com/user-attachments/assets/689b5fbb-dd25-4956-a36f-e3226a65f9c4)](https://listmonk.app)

Visit [listmonk.app](https://listmonk.app) for more info. Check out the [**live demo**](https://demo.listmonk.app). 本节及下文的官网、演示和上游文档链接均指上游官方资源。

## 相对上游的新增功能

在保留 listmonk 上游架构与功能的基础上，本仓库新增并持续维护以下能力：

### 1. 后台界面与国际化

- **后台简体中文界面**：管理后台首次访问默认简体中文，右上角可切换「简体中文 / English」。
- **语言偏好本地隔离**：通过 Cookie `lm_admin_lang` 按浏览器保存，只影响当前管理员的后台界面，不修改全局站点语言 `app.lang`，也不影响公开订阅页、对外表单和邮件内容。
- 新增后台文案同步维护简体中文和英文；验收标准见[后台国际化与验收](docs/agents/后台国际化与验收.md)。

### 2. 邮件任务与编辑体验

- **收件人预估**：编辑页显示预估人数，按联系人去重，仅统计符合首次领取条件的联系人（不代表最终送达）。
- **发送确认与草稿保护**：发送前需要确认；存在未保存修改时离开页面会提示，站内跳转可选择取消并保留草稿。
- **逐封投递明细**：任务首次启动时冻结联系人名单，按任务与联系人建档并逐封记录投递状态；暂停恢复或进程重启时只恢复待处理记录，避免凭旧游标重复发送，结果未知的投递留待人工核对。
- **发送记录中心**：支持按邮箱、任务名称、主题、消息 ID、通道、状态和时间筛选搜索，查看状态与原因汇总及逐封详情。
- **异常投递对账**：支持依据通道证据对 `unknown` 投递进行人工核对、对明确失败的投递单封重试，并保留操作记录；可按当前筛选导出 CSV。

### 3. 联系人管理与数据导入

- **Excel 导入**：提供 `.xlsx` 模板下载、预检、预览和提交，按规范化邮箱去重并校验列表权限；数据行数不设业务上限（仅受文件大小、解压后大小及 Excel 1048576 行格式上限约束）。
- **导入历史**：记录导入批次、文件名和结果汇总，方便追溯（不保存源文件）。
- **联系人标签与动态分组**：支持为联系人维护标签，并按标签、属性、关键词和订阅状态保存个人动态分组。
- **大数据量优化**：联系人列表与回复详情按页加载，发送记录支持双向分页和模糊搜索索引（`pg_trgm`）。

### 4. 邮箱质量检测与回复追溯

- **邮箱质量检测**：基于系统 DNS 解析与 MX 记录检测邮箱域名质量，不向外部服务提交完整邮箱，不发送探测邮件；支持批量任务、结果筛选和导出。
- **个人收件邮箱**：后台用户可在个人资料中维护自己的回复邮箱（`Reply-To`），新建邮件任务时默认预选并可另选或使用通道默认地址。
- **IMAP 回复追溯**：支持为个人收件邮箱配置 IMAP，按 `In-Reply-To` / `References` 将未读回复关联到已发送的逐封投递，在客户档案和任务回复报告中展示可追溯的回复情况（当前使用 IMAP LOGIN 授权码，未接入 OAuth）。

### 5. 部署与工程文档

- 提供[宝塔面板部署文档](install.md)和本地发布脚本 `scripts/deploy-prod.sh`。
- 开发规范见 [AGENTS.md](AGENTS.md)，功能口径与验收场景见[后台国际化与验收](docs/agents/后台国际化与验收.md)和[邮件发送与统计](docs/agents/邮件发送与统计.md)。

> 本仓库不是上游官方仓库：遇到问题请先确认是否由本地定制改动引起，并反馈到本仓库而非上游；本仓库在 `internal/migrations/` 中新增了本地迁移版本，与上游不同，合并上游变更前请先阅读 [AGENTS.md](AGENTS.md)。

## 后续规划

以下为当前计划中的维护方向，可能随实际需求调整，具体进展以 GitHub Issues、Releases 和提交记录为准：

- **保持上游同步**：持续跟进 listmonk 上游的安全修复、功能更新和语言包，验证与本地迁移、权限和发送链路的兼容性。
- **完善邮件与回复能力**：继续改进投递对账、回复追溯和任务统计口径，探索个人收件邮箱的 OAuth 授权等接入方式。
- **联系人数据体验**：优化大数据量下的联系人、标签、分组、导入与导出体验，完善任务受众预估和权限控制。
- **部署与升级体验**：完善版本化发布和 Docker 升级、备份与回滚流程，降低自托管部署成本。
- **测试与文档**：继续补充自动化回归测试、中英文文档和贡献指南，完善 Issue / PR 处理流程。

## 安装

[下载本项目的正式版和校验文件](https://github.com/afsecondcurve/listmonk_diy/releases/latest)。后台「设置 → 常规」可关闭版本检查。启用后，带版本号的程序在启动 15 分钟后首次查询本仓库的 GitHub Releases，之后每 24 小时检查一次，仅提示新的正式版本。

### Docker

正式版镜像为 `ghcr.io/afsecondcurve/listmonk_diy:v7.0.0`。以下源码安装命令使用本仓库的 [docker-compose.yml](docker-compose.yml) 和 [Dockerfile](Dockerfile) 构建当前源码，包含后台、邮件编辑器和数据库迁移。上游镜像 `listmonk/listmonk:latest` 不包含本仓库的改动。

#### 首次安装

准备 Git、OpenSSL、启用 BuildKit 的 Docker 和支持 `--wait` 的 Docker Compose 插件。宿主机无需安装 Go、Bun 或 PostgreSQL。以下命令在新目录中安装 `master` 分支的最新代码。

```shell
git clone --branch master https://github.com/afsecondcurve/listmonk_diy.git &&
cd listmonk_diy &&
(umask 077 && password=$(openssl rand -hex 32) && printf 'POSTGRES_PASSWORD=%s\n' "$password" > .env) &&
docker compose build --build-arg REVISION="$(git rev-parse --short HEAD)" \
  --build-arg LISTMONK_VERSION="$(git describe --tags --abbrev=0 --match 'v[0-9]*' --exclude '*-*' 2>/dev/null || echo listmonk_diy)" app &&
docker compose up -d --wait
```

源码构建会记录最近的正式版标签和当前提交号。没有可用标签时以 `listmonk_diy` 标识，跳过版本比较。

打开 [管理后台](http://127.0.0.1:9000/admin/login) 创建首位管理员。也可以在首次启动前向 `.env` 写入 `LISTMONK_ADMIN_USER` 和 `LISTMONK_ADMIN_PASSWORD`。请妥善保管 `.env`，已有安装不要重新生成。

- 默认只监听宿主机 `127.0.0.1:9000`。远程服务器可通过 SSH 隧道完成首次设置，再配置 HTTPS 反向代理和后台的站点根地址。要改端口，在 `.env` 中设置 `LISTMONK_BIND=127.0.0.1:9090` 后重新运行 `docker compose up -d`。
- PostgreSQL 17 使用 `listmonk-data` 卷，仅在容器网络内开放。上传文件保存在 `./uploads`。应用等待数据库就绪后执行幂等安装检查和待处理的迁移。
- 用 `docker compose ps` 查看健康状态。启动失败时运行 `docker compose logs --tail=100 app db`，检查数据库凭据和迁移日志。

#### 更新到本仓库最新版

在原项目目录操作，沿用原 Compose 项目名、数据库凭据和上传目录。仅执行 `docker compose pull` 不会更新本地构建的应用。请在维护窗口暂停发送任务，确认没有正在发送的任务后再执行以下步骤。

```shell
(
  set -e
  umask 077
  backup="../listmonk-backup-$(date +%Y%m%d-%H%M%S)"
  mkdir "$backup"
  git rev-parse HEAD > "$backup/revision"
  git pull --ff-only
  docker compose build --build-arg REVISION="$(git rev-parse --short HEAD)" \
    --build-arg LISTMONK_VERSION="$(git describe --tags --abbrev=0 --match 'v[0-9]*' --exclude '*-*' 2>/dev/null || echo listmonk_diy)" app

  docker compose stop app
  docker compose exec -T db sh -c 'pg_dump -Fc -U "$POSTGRES_USER" -d "$POSTGRES_DB"' > "$backup/db.dump"
  docker compose exec -T db pg_restore -l < "$backup/db.dump" > /dev/null
  cp -R uploads "$backup/"
  if [ -f .env ]; then cp .env "$backup/"; fi
  docker compose up -d --wait
  docker compose exec -T app ./listmonk --version
)
```

脚本先拉取并构建新版本，再停应用备份。备份失败会中止更新，此时可用 `docker compose start app` 重新启动原容器。升级成功后，版本输出中的提交号应与 `git rev-parse --short HEAD` 一致。

`pg_restore -l` 只读取备份目录。按[恢复步骤](docs/docs/content/upgrade.md#downgrade)使用 `pg_restore --exit-on-error --single-transaction` 将归档恢复至新库。恢复或核验失败时，保持应用停止。

**不要执行 `docker compose down -v` 或手动运行非幂等的 `--install`**，这会删除数据卷或重建表。迁移后如需回滚，先停应用，用备份中的 `revision` 找回原代码，将 `db.dump` 恢复到空库，并恢复对应的配置和上传文件，再启动旧版。

旧部署请留意端口和容器名的变化。应用默认只允许本机访问，数据库不再映射宿主机的 5432 端口。容器名由 Compose 生成，依赖固定名称的脚本可改用 `docker compose exec app` 或 `docker compose exec db`。

如果之前按旧 README 下载了上游 Compose 文件，请先核对镜像来源、PostgreSQL 主版本、项目名、卷名和挂载路径。上游与本仓库的迁移记录可能不同，先在隔离的备份副本上验证兼容性，勿将新安装直接指向原库。

### 二进制

- 使用本仓库源码构建出的 `./listmonk`（见下文「从源码构建」）。
- `./listmonk --new-config` 生成 `config.toml`，按需编辑数据库等配置。
- `./listmonk --install` 初始化 PostgreSQL 数据库（已有数据库使用 `--upgrade`；升级是幂等的，可重复执行）。
- 运行 `./listmonk`，访问 `http://localhost:9000`。

See [installation docs](https://listmonk.app/docs/installation)
__________________

## 从源码构建

依赖：Go（版本要求见 `go.mod`）、[Bun](https://bun.sh)、Python 3（生成图标）、PostgreSQL。

后台前端为服务端渲染（SSR），源码位于 `static/admin/assets`，由 Bun 构建到 `static/admin/dist`，再随模板、SQL、语言包等静态资源通过 stuffbin 打包进单个二进制文件。

```shell
make build-frontend   # 构建可视化邮件编辑器与后台 SSR 前端（自动安装 Bun 依赖）
make build            # 编译后端二进制 ./listmonk
make dist             # 编译并打包全部静态资源到 ./listmonk
```

注意：修改模板、脚本或样式后，必须重新执行 `make build-frontend` 并重新编译 Go 二进制（`make build`/`make dist` 会注入新的 `main.buildString`），否则运行的程序仍会提供旧脚本和样式。

## 测试

```shell
go test ./...
node --test static/admin/tests/*.test.*
```

验收要求与场景见[后台国际化与验收](docs/agents/后台国际化与验收.md)和[邮件发送与统计](docs/agents/邮件发送与统计.md)。开发和测试发送邮件时使用隔离数据库、合成联系人和本地捕获服务（如 Mailpit），不要向真实收件人发送邮件。

## 开发

技术栈与目录：

- 后端：Go（Echo v5）、PostgreSQL、sqlx + goyesql；入口与处理器在 `cmd/`，核心业务在 `internal/core/`，发送调度在 `internal/manager/`，数据访问封装在 `models/`，SQL 在 `queries/`。
- 后台前端：Go `html/template` 服务端渲染 + Alpine.js + Oat，Bun 打包，无 Vue/Buefy。

上游 listmonk 是采用 AGPLv3 协议的自由开源软件，上游开发者配置见 [developer setup](https://listmonk.app/docs/developer-setup)。

## License

本仓库基于上游 listmonk，与上游一样采用 **GNU Affero General Public License v3.0（AGPLv3）** 协议发布，完整条款见 [LICENSE](LICENSE)。

- 上游项目 [listmonk](https://github.com/knadh/listmonk) 由 Kailash Nadh / Zerodha Tech 开发与维护，原版权及许可声明予以保留；本仓库的本地修改部分同样以 AGPLv3 授权。
- 若将本项目部署为对外提供网络服务的站点，请按 AGPLv3 第 13 条要求，向用户提供获取对应源码的入口（例如在页面中保留指向本仓库的链接）。
- 如需同步上游代码：

```shell
git remote add upstream https://github.com/knadh/listmonk.git
git fetch upstream
```

---

## 联系与特殊功能开发

特殊功能开发请联系：[zhuhong2049@gmail.com](mailto:zhuhong2049@gmail.com)