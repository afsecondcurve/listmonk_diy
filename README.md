# listmonk_diy

[![listmonk-logo](https://user-images.githubusercontent.com/547147/231084896-835dba66-2dfe-497c-ba0f-787564c0819e.png)](https://github.com/knadh/listmonk)

> **本仓库是基于 [listmonk](https://github.com/knadh/listmonk) 的二次开发版本（非官方 fork）**，与上游项目及其维护者没有隶属关系，也不是上游官方发行版。
>
> - 上游项目：**listmonk** — [GitHub](https://github.com/knadh/listmonk) ｜ [官网](https://listmonk.app) ｜ [在线演示](https://demo.listmonk.app)，由 Kailash Nadh / Zerodha Tech 开发与维护
> - 开源协议：**GNU AGPLv3**，完整条款见 [LICENSE](LICENSE)
>
> **Fork notice:** This is an unofficial fork of [listmonk](https://github.com/knadh/listmonk) licensed under AGPLv3. It is not affiliated with or endorsed by the upstream project.

listmonk 是一个独立、可自托管、高性能的 Newsletter 与邮件列表管理系统，打包为单个二进制文件，使用 PostgreSQL 作为数据存储。

[![listmonk-dashboard](https://github.com/user-attachments/assets/689b5fbb-dd25-4956-a36f-e3226a65f9c4)](https://listmonk.app)

Visit [listmonk.app](https://listmonk.app) for more info. Check out the [**live demo**](https://demo.listmonk.app). 本节及下文的官网、演示和文档链接均指上游官方资源。

## 本仓库说明

本仓库基于 listmonk 上游 `master` 进行二次开发，在保留上游架构与功能的前提下，目前包含以下本地定制：

- **后台中文界面**：管理后台首次访问默认简体中文，右上角可切换「简体中文 / English」。语言偏好通过 Cookie `lm_admin_lang` 保存在浏览器中，只影响当前管理员的后台界面，不修改全局站点语言 `app.lang`，也不影响公开订阅页、对外表单和邮件内容。
- **邮件任务编辑体验**：编辑页显示收件人预估（按联系人去重，仅统计符合首次领取条件的联系人，不代表最终送达）；发送前需要确认；存在未保存修改时离开页面会提示，站内跳转可选择取消并保留草稿。
- **投递明细与发送记录**：新增逐封投递明细（按任务与联系人建档，避免任务重启后重复发送），提供发送记录中心、搜索及异常投递人工对账、导出。
- **联系人管理与邮箱质量**：Excel 导入取消 5000 行上限并记录导入批次；支持联系人标签、动态分组、邮箱质量检测、个人收件邮箱及 IMAP 回复追溯。
- **工程规范与验收清单**：见 [AGENTS.md](AGENTS.md) 以及 [后台国际化与验收](docs/agents/后台国际化与验收.md)、[邮件发送与统计](docs/agents/邮件发送与统计.md)。

> 本仓库不是上游官方仓库：遇到问题请先确认是否由本地定制改动引起，并反馈到本仓库而非上游；本仓库在 `internal/migrations/` 中新增了本地迁移版本，与上游不同，合并上游变更前请先阅读 [AGENTS.md](AGENTS.md)。

## Installation

### Docker

上游镜像位于 [`listmonk/listmonk:latest`](https://hub.docker.com/r/listmonk/listmonk/tags?page=1&ordering=last_updated&name=latest)，**不包含本仓库的定制改动**。本仓库需先按「从源码构建」生成 `./listmonk` 二进制，再使用根目录的 `Dockerfile` 制作镜像。

上游示例 compose 文件用法：

```shell
# Download the compose file to the current directory.
curl -LO https://github.com/knadh/listmonk/raw/master/docker-compose.yml

# Run the services in the background.
docker compose up -d
```

> 注意：上游 compose 文件默认使用 `listmonk/listmonk:latest` 官方镜像，不包含本仓库的定制改动。要使用本仓库改动，请用本地构建的 `./listmonk` 和根目录 `Dockerfile` 自行构建镜像，并在 compose 中替换 `image`。

Visit `http://localhost:9000`

See [installation docs](https://listmonk.app/docs/installation)

__________________

### Binary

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

验收要求与场景见 [后台国际化与验收](docs/agents/后台国际化与验收.md) 和 [邮件发送与统计](docs/agents/邮件发送与统计.md)。开发和测试发送邮件时使用隔离数据库、合成联系人和本地捕获服务（如 Mailpit），不要向真实收件人发送邮件。

## Developers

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