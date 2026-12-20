# listmonk_diy

[简体中文](README_ZH.md) | **English**

[![listmonk-logo](https://user-images.githubusercontent.com/547147/231084896-835dba66-2dfe-497c-ba0f-787564c0819e.png)](https://github.com/knadh/listmonk)

> **This repository is an unofficial fork of [listmonk](https://github.com/knadh/listmonk)** and is not affiliated with or endorsed by the upstream project.
>
> - Upstream project: **listmonk** — [GitHub](https://github.com/knadh/listmonk) | [Website](https://listmonk.app) | [Live demo](https://demo.listmonk.app), developed and maintained by Kailash Nadh / Zerodha Tech
> - License: **GNU AGPLv3**, see [LICENSE](LICENSE) for the full text
> - Modification notice: This repository is a modified version of listmonk, modified from 2026-12 onward. See "Features added on top of upstream" below.

listmonk is a standalone, self-hosted, fast, and high-performance newsletter and mailing list manager, shipped as a single binary and backed by PostgreSQL.

## Two Lists, One Invite

In this 60-second demo, a pottery studio uses listmonk DIY to avoid duplicate invitations across two mailing lists, preview a personalized email on mobile, and track replies. The video includes English narration and captions.

https://github.com/user-attachments/assets/8481498e-9f8f-4972-b868-102f734813c4

[![listmonk-dashboard](https://github.com/user-attachments/assets/689b5fbb-dd25-4956-a36f-e3226a65f9c4)](https://listmonk.app)

Visit [listmonk.app](https://listmonk.app) for more info. Check out the [**live demo**](https://demo.listmonk.app). Website, demo, and upstream documentation links throughout this README refer to the upstream project.

## Features added on top of upstream

While keeping listmonk's upstream architecture and features, this fork adds and maintains the following capabilities:

### 1. Admin UI and localization

- The visual editor follows the admin language for controls, block settings and JSON import messages.
- The admin interface and login page follow your browser’s preferred languages. Chinese locales use Simplified Chinese. Other languages fall back to English if there is no supported match.
- Choose Simplified Chinese or English in the top-right menu to override the browser preference. Select **Browser default** to clear the override. Public pages, signup forms and emails retain the site language.
- New admin strings are maintained in both Simplified Chinese and English. See [后台国际化与验收](docs/agents/后台国际化与验收.md) (Chinese) for acceptance criteria.

### 2. Campaign editing and delivery tracking

- Preview unsaved campaigns with sample data, custom attributes or a contact from an authorized campaign list. No email is sent.
- Compare template versions, save a copy or restore a snapshot as a new version. The editor checks for concurrent changes.
- **Audience estimate**: The campaign editor shows an estimated recipient count deduplicated by subscriber, counting only subscribers eligible for first claim (this is not the final delivered count).
- **Send confirmation and draft protection**: Sending requires confirmation; leaving a page with unsaved changes prompts a warning, and in-app navigation can be cancelled to keep the draft.
- **Per-recipient delivery records**: The subscriber list is frozen when a campaign first starts. Delivery status is recorded per campaign and subscriber; after pause/resume or process restarts, only pending records are resumed, avoiding duplicate sends from a stale cursor. Deliveries with an unknown result are left for manual verification.
- **Delivery log center**: Filter and search by email, campaign name, subject, message ID, messenger, status, and date, with status/reason summaries and per-recipient details.
- **Reconciliation of abnormal deliveries**: Manually reconcile `unknown` deliveries using messenger evidence, retry single deliveries that explicitly failed, and keep an audit trail. CSV export follows the current filters.

### 3. Subscriber management and data import

- Export one row per list subscription with optional contact tags, or keep the original seven-column CSV.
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
- **Deployment and upgrades**: Improve versioned releases, Docker upgrades, backups, and rollbacks to make self-hosting easier.
- **Testing and documentation**: Expand automated regression tests, bilingual documentation, and contributor guidelines, and improve Issue / PR workflows.

## Installation

[Download this fork's stable release and checksums](https://github.com/afsecondcurve/listmonk_diy/releases/latest). You can disable update checks in the general settings. When enabled, versioned builds check this repository's GitHub Releases 15 minutes after startup and every 24 hours thereafter. Updates require manual installation.

### Docker

The [Compose file](docker-compose.yml) pulls **`ghcr.io/afsecondcurve/listmonk_diy:latest`** from GitHub Container Registry. This tag follows stable releases. You only need the Compose file, Docker with a Compose plugin that supports `--wait`, curl and OpenSSL.

#### First installation

These commands create the installation directory, generate a database password and start the app and PostgreSQL 17.

```shell
mkdir listmonk_diy &&
cd listmonk_diy &&
curl -fsSL https://raw.githubusercontent.com/afsecondcurve/listmonk_diy/master/docker-compose.yml -o docker-compose.yml &&
(umask 077 && password=$(openssl rand -hex 32) && printf 'POSTGRES_PASSWORD=%s\n' "$password" > .env) &&
docker compose up -d --wait
```

Open the [admin login page](http://127.0.0.1:9000/admin/login) to create the first administrator. For a remote server, use an SSH tunnel for initial setup and configure HTTPS and the site's root URL before making it public. To create the administrator automatically, set both `LISTMONK_ADMIN_USER` and `LISTMONK_ADMIN_PASSWORD` in `.env` before the first startup.

- Keep `.env` private and reuse it for updates. The app binds to `127.0.0.1:9000`. To change the port, set `LISTMONK_BIND=127.0.0.1:9090` in `.env`.
- PostgreSQL is accessible on the Compose network and stores data in the `listmonk-data` volume. Uploads live in `./uploads`. The app waits for the database, checks whether installation is needed, and applies pending migrations.
- Check `docker compose ps` and `docker compose logs --tail=100 app db` if startup fails. To pin a release, set `LISTMONK_IMAGE=ghcr.io/afsecondcurve/listmonk_diy:v7.1.1` in `.env`. Remove the override to follow `latest` again.

#### Update to the latest version of this fork

Keep the original directory, Compose project name, database credentials and mounts. Pause campaigns and wait for sending to stop. **Back up the database, configuration and uploads before updating.** The app checks for a new image on `docker compose up`. A running container stays on its current image until it is recreated.

**Switching from a local build?** In the existing Compose file for this fork, replace `build: .` under `services.app` with `image: ${LISTMONK_IMAGE:-ghcr.io/afsecondcurve/listmonk_diy:latest}` and `pull_policy: always`, or merge the [current Compose file](docker-compose.yml) with your local settings. Leave `.env` and the data volume in place. If you used upstream listmonk, test with an isolated backup first because migration histories can differ.

If you already have a verified backup and the database is running, update just the app from the deployment directory.

```shell
docker compose pull app &&
docker compose up -d --no-deps --pull never --wait app &&
docker compose exec -T app ./listmonk --version
```

Alternatively, this script saves the running image, configuration, database and uploads in a timestamped sibling directory. It pulls the replacement before stopping the app. Compose then starts the image just pulled and leaves PostgreSQL running.

```shell
(
  set -e
  umask 077
  stamp=$(date +%Y%m%d-%H%M%S)
  backup="../listmonk-backup-$stamp"
  mkdir "$backup"
  old_image=$(docker inspect --format '{{.Image}}' "$(docker compose ps -q app)")
  docker image tag "$old_image" "listmonk-diy:backup-$stamp"
  docker image save -o "$backup/app.tar" "listmonk-diy:backup-$stamp"
  cp docker-compose.yml "$backup/"
  if [ -f .env ]; then cp .env "$backup/"; fi

  docker compose pull app
  docker compose stop app
  docker compose exec -T db sh -c 'pg_dump -Fc -U "$POSTGRES_USER" -d "$POSTGRES_DB"' > "$backup/db.dump"
  docker compose exec -T db pg_restore -l < "$backup/db.dump" > /dev/null
  cp -R uploads "$backup/"
  docker compose up -d --no-deps --pull never --wait app
  docker compose exec -T app ./listmonk --version
)
```

If the backup fails before the app is replaced, restart the original container with `docker compose start app`. Listing the dump with `pg_restore -l` only checks the archive directory. After a migration, follow the [restore procedure](docs/docs/content/upgrade.md#downgrade) to recover the matching database and image. **Avoid `docker compose down -v` and manual non-idempotent `--install`** because they can delete the volume or recreate tables.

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

---

## Contact

For custom feature development, contact: [zhuhong2049@gmail.com](mailto:zhuhong2049@gmail.com)
