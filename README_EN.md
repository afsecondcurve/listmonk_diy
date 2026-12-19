# listmonk_diy

[简体中文](README.md) | **English**

[![listmonk-logo](https://user-images.githubusercontent.com/547147/231084896-835dba66-2dfe-497c-ba0f-787564c0819e.png)](https://github.com/knadh/listmonk)

> **This repository is an unofficial fork of [listmonk](https://github.com/knadh/listmonk)** and is not affiliated with or endorsed by the upstream project.
>
> - Upstream project: **listmonk** — [GitHub](https://github.com/knadh/listmonk) | [Website](https://listmonk.app) | [Live demo](https://demo.listmonk.app), developed and maintained by Kailash Nadh / Zerodha Tech
> - License: **GNU AGPLv3**, see [LICENSE](LICENSE) for the full text

listmonk is a standalone, self-hosted, fast, and high-performance newsletter and mailing list manager, shipped as a single binary and backed by PostgreSQL.

[![listmonk-dashboard](https://github.com/user-attachments/assets/689b5fbb-dd25-4956-a36f-e3226a65f9c4)](https://listmonk.app)

Visit [listmonk.app](https://listmonk.app) for more info. Check out the [**live demo**](https://demo.listmonk.app). Website, demo, and upstream documentation links throughout this README refer to the upstream project.

## Features added on top of upstream

While keeping listmonk's upstream architecture and features, this fork adds and maintains the following capabilities:

### 1. Admin UI and localization

- **Simplified Chinese admin UI**: The admin panel defaults to Simplified Chinese on first visit, with a "简体中文 / English" switcher in the top-right corner.
- **Browser-local language preference**: Stored in the `lm_admin_lang` cookie per browser. It only affects the current admin's UI and does not change the global site language (`app.lang`), public subscription pages, external forms, or email content.
- New admin strings are maintained in both Simplified Chinese and English. See [后台国际化与验收](docs/agents/后台国际化与验收.md) (Chinese) for acceptance criteria.

### 2. Campaign editing and delivery tracking

- **Audience estimate**: The campaign editor shows an estimated recipient count deduplicated by subscriber, counting only subscribers eligible for first claim (this is not the final delivered count).
- **Send confirmation and draft protection**: Sending requires confirmation; leaving a page with unsaved changes prompts a warning, and in-app navigation can be cancelled to keep the draft.
- **Per-recipient delivery records**: The subscriber list is frozen when a campaign first starts. Delivery status is recorded per campaign and subscriber; after pause/resume or process restarts, only pending records are resumed, avoiding duplicate sends from a stale cursor. Deliveries with an unknown result are left for manual verification.
- **Delivery log center**: Filter and search by email, campaign name, subject, message ID, messenger, status, and date, with status/reason summaries and per-recipient details.
- **Reconciliation of abnormal deliveries**: Manually reconcile `unknown` deliveries using messenger evidence, retry single deliveries that explicitly failed, and keep an audit trail. CSV export follows the current filters.

### 3. Subscriber management and data import

- **Excel import**: Download an `.xlsx` template, then run preflight, preview, and commit with normalized-email deduplication and list permission checks. There is no business row limit (only file-size, decompressed-size, and Excel's 1,048,576-row format limits).
- **Import history**: Records import batches, filenames, and result summaries for traceability (source files are not stored).
- **Subscriber tags and dynamic segments**: Maintain tags on subscribers and save personal dynamic segments based on tags, attributes, keywords, and subscription status.
- **Optimizations for large datasets**: Paginated loading for subscriber lists and reply details, bidirectional pagination for delivery records, and a trigram search index (`pg_trgm`).

### 4. Email quality checks and reply tracking

- **Email quality checks**: Checks mailbox domains using system DNS and MX lookups without sending full addresses to external services or sending probe emails. Supports batch jobs, result filtering, and export.
- **Personal reply mailboxes**: Admin users can maintain their own reply mailbox (`Reply-To`) addresses in their profile; new campaigns preselect the default address, which can be changed or replaced with the messenger default.
- **IMAP reply tracking**: Configure IMAP for a personal reply mailbox to match unread replies to accepted per-recipient deliveries via `In-Reply-To` / `References` headers, shown on subscriber profiles and campaign reply reports. Currently uses IMAP LOGIN with an app-specific password; OAuth is not supported yet.

### 5. Deployment and engineering docs

- Includes a Baota (BT Panel) deployment guide at [install.md](install.md) and a local release script at `scripts/deploy-prod.sh`.
- Development guidelines are in [AGENTS.md](AGENTS.md); feature requirements and acceptance scenarios are in [后台国际化与验收](docs/agents/后台国际化与验收.md) and [邮件发送与统计](docs/agents/邮件发送与统计.md) (both in Chinese).

> This is not the official upstream repository: please check whether an issue comes from this fork's customizations and report it here rather than upstream. This fork adds its own migration versions under `internal/migrations/`, which differ from upstream; read [AGENTS.md](AGENTS.md) before merging upstream changes.

## Roadmap

The following are the current planned maintenance directions. They may change based on actual needs; see GitHub Issues, Releases, and commit history for up-to-date progress:

- **Stay in sync with upstream**: Keep following listmonk security fixes, features, and translations, and verify compatibility with local migrations, permissions, and the sending pipeline.
- **Email and reply capabilities**: Continue improving delivery reconciliation, reply tracking, and campaign metrics; explore OAuth support for personal reply mailboxes.
- **Subscriber data experience**: Further optimize subscriber, tag, segment, import, and export workflows at large scale, and improve audience estimation and permission controls.
- **Deployment and upgrades**: Add versioned releases, Docker image builds, and documentation for upgrades, backups, and rollbacks to make self-hosting easier.
- **Testing and documentation**: Expand automated regression tests, bilingual documentation, and contributor guidelines, and improve Issue / PR workflows.

## Installation

### Docker

The upstream image [`listmonk/listmonk:latest`](https://hub.docker.com/r/listmonk/listmonk/tags?page=1&ordering=last_updated&name=latest) **does not include this fork's customizations**. Build `./listmonk` from source as described below, then build an image using the `Dockerfile` at the repository root.

Using the upstream example compose file:

```shell
# Download the compose file to the current directory.
curl -LO https://github.com/knadh/listmonk/raw/master/docker-compose.yml

# Run the services in the background.
docker compose up -d
```

> Note: the upstream compose file uses the `listmonk/listmonk:latest` image by default, which does not contain this fork's changes. To use this fork, build a local image from `./listmonk` and the root `Dockerfile`, then replace `image` in the compose file.

Visit `http://localhost:9000`

See [installation docs](https://listmonk.app/docs/installation)

__________________

### Binary

- Use the `./listmonk` binary built from this repository (see "Build from source" below).
- Run `./listmonk --new-config` to generate `config.toml`, then edit database settings etc. as needed.
- Run `./listmonk --install` to initialize PostgreSQL (use `--upgrade` for an existing database; upgrades are idempotent and safe to re-run).
- Run `./listmonk` and visit `http://localhost:9000`.

See [installation docs](https://listmonk.app/docs/installation)
__________________

## Build from source

Dependencies: Go (see `go.mod` for the version), [Bun](https://bun.sh), Python 3 (for icon generation), PostgreSQL.

The admin frontend is server-side rendered (SSR). Sources live in `static/admin/assets`, are built by Bun into `static/admin/dist`, and are bundled with templates, SQL, language packs, and other static assets via stuffbin into a single binary.

```shell
make build-frontend   # build the visual email editor and admin SSR frontend (installs Bun deps automatically)
make build            # compile the ./listmonk binary
make dist             # compile and bundle all static assets into ./listmonk
```

Note: after changing templates, scripts, or styles, re-run `make build-frontend` and rebuild the Go binary (`make build` / `make dist` inject a new `main.buildString`); otherwise the running binary still serves old scripts and styles.

## Tests

```shell
go test ./...
node --test static/admin/tests/*.test.*
```

See [后台国际化与验收](docs/agents/后台国际化与验收.md) and [邮件发送与统计](docs/agents/邮件发送与统计.md) (Chinese) for acceptance requirements and scenarios. Use an isolated database, synthetic subscribers, and a local mail capture service (such as Mailpit) for development and tests; do not send email to real recipients.

## Development

Stack and layout:

- Backend: Go (Echo v5), PostgreSQL, sqlx + goyesql; entrypoints and handlers in `cmd/`, core logic in `internal/core/`, sending manager in `internal/manager/`, data access in `models/`, SQL in `queries/`.
- Admin frontend: Go `html/template` SSR + Alpine.js + Oat, bundled by Bun; no Vue/Buefy.

Upstream listmonk is free and open source software licensed under AGPLv3. See the upstream [developer setup](https://listmonk.app/docs/developer-setup) for developer environment setup.

## License

This repository is based on upstream listmonk and is released under the **GNU Affero General Public License v3.0 (AGPLv3)**, the same as upstream. See [LICENSE](LICENSE) for the full text.

- Upstream [listmonk](https://github.com/knadh/listmonk) is developed and maintained by Kailash Nadh / Zerodha Tech. Original copyright and license notices are retained; local modifications are likewise licensed under AGPLv3.
- If you run this project as a network service, provide users a way to obtain the corresponding source code (for example, a link to this repository in the site footer) as required by AGPLv3 section 13.
- To sync with upstream:

```shell
git remote add upstream https://github.com/knadh/listmonk.git
git fetch upstream
```