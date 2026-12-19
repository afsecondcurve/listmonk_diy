# Upgrade

!!! Warning
    Always take a backup of the Postgres database before upgrading listmonk

## Binary
- Stop the running instance of listmonk.
- Download the [latest release](https://github.com/knadh/listmonk/releases) and extract the listmonk binary and overwrite the previous version.
- `./listmonk --upgrade` to upgrade an existing database schema. Upgrades are idempotent and running them multiple times has no side effects.
- Run `./listmonk` again.

If you installed listmonk as a service, you will need to stop it before overwriting the binary. Something like `sudo systemctl stop listmonk` or `sudo service listmonk stop` should work. Then overwrite the binary with the new version, then run `./listmonk --upgrade`, and `start` it back with the same commands.

If it's not running as a service, `pkill -9 listmonk` will stop the listmonk process.

## Docker

Use the [upgrade steps in this fork's README](https://github.com/afsecondcurve/listmonk_diy#update-to-the-latest-version-of-this-fork). Keep the original Compose project name, database credentials, data volume and uploads. Compose pulls `ghcr.io/afsecondcurve/listmonk_diy:latest` by default. The app runs migrations at startup.

## Nightly
See [here](installation.md#nightly) for instructions on how to access the nightly builds.

## Downgrade

Stop all application instances before restoring. Preserve the current database and uploads. A rollback can lose changes made since the backup, including delivery records. Reconcile any in-flight deliveries before allowing campaigns to resume.

### Restore a Docker backup into a new database

Keep the original `db` service running. Run these commands in the original Compose project and replace the backup path. The README creates a custom-format archive with `pg_dump -Fc`. Listing it with `pg_restore -l` only checks the archive directory.

```shell
(
  set -e
  backup=../listmonk-backup-YYYYMMDD-HHMMSS
  test -s "$backup/db.dump"
  docker compose stop app
  docker compose exec -T db sh -ec '
    createdb -U "$POSTGRES_USER" -T template0 listmonk_restore
    pg_restore --exit-on-error --single-transaction --no-owner -U "$POSTGRES_USER" -d listmonk_restore
  ' < "$backup/db.dump"
  docker compose exec -T db sh -ec 'psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d listmonk_restore' <<'SQL'
SELECT value->>-1 FROM settings WHERE key = 'migrations';
SELECT count(*) FROM subscribers;
SELECT count(*) FROM campaigns;
SQL
)
```

The example requires an unused database name. If any step fails, leave the app stopped. Check the error, extension privileges and backup format. Retry with a new empty database. The app's startup sequence can initialize an empty database if the settings table is missing.

**Plain SQL backups only.** For a single-database SQL dump without database creation, connection switches or transaction control, replace the archive restore step with the following block. Use it on its own, with the application stopped and a fresh target name. Perform the same verification queries afterward.

```shell
docker compose exec -T db sh -ec '
  createdb -U "$POSTGRES_USER" -T template0 listmonk_restore
  psql -X -v ON_ERROR_STOP=1 --single-transaction -U "$POSTGRES_USER" -d listmonk_restore -f -
' < listmonk-preupgrade-db.sql
```

Check the migration version, row counts and uploads against the backup. Restore the matching Compose file, `.env` and uploads. Keep the original volume and project name. Set `POSTGRES_DB=listmonk_restore` in `.env` and check that your shell does not override it.

The README backup script saves the previous app image as `app.tar`. Load it and set `LISTMONK_IMAGE` in `.env` to the tag printed by Docker, such as `listmonk-diy:backup-YYYYMMDD-HHMMSS`. For backups without an image archive, pull the exact previous version and set `LISTMONK_IMAGE` to that image reference.

```shell
docker image load -i ../listmonk-backup-YYYYMMDD-HHMMSS/app.tar
```

Before starting the app, run `docker compose config --images` and confirm that it lists the restored image. Only after verification, run `docker compose up -d --pull never --wait`. Always use `--pull never` with a local backup tag. Check the logs and reconcile pending deliveries before resuming campaigns.

## Upgrading to v4.x.x
v4 is a major upgrade from prior versions with significant changes to certain important features and behaviour. It is the first version to have multi-user support and full fledged user management. Prior versions only had a simple BasicAuth for both admin login (browser prompt) and API calls, with the username and password defined in the TOML configuration file.

It is safe to upgrade an older installation with `--upgrade`, but there are a few important things to keep in mind. The upgrade automatically imports the `admin_username` and `admin_password` defined in the TOML configuration into the new user management system.

1. **New login UI**: Once you upgrade an older installation, the admin dashboard will no longer show the native browser prompt for login. Instead, a new login UI rendered by listmonk is displayed at the URI `/admin/login`.

1. **API credentials**: If you are using APIs to interact with listmonk, after logging in, go to Settings -> Users and create a new API user with the necessary permissions. Change existing API integrations to use these credentials instead of the old username and password defined in the legacy TOML configuration file or environment variables.

1. **Credentials in TOML file or old environment variables**: The admin dashboard shows a warning until the `admin_username` and `admin_password` fields are removed from the configuration file or old environment variables. In v4.x.x, these are irrelevant as user credentials are stored in the database and managed from the admin UI. IMPORTANT: if you are using APIs to interact with listmonk, follow the previous step before removing the legacy credentials.


## Railway
- Head to your dashboard, and select your Listmonk project.
- Select the GitHub deployment service.
- In the Deployment tab, head to the latest deployment, click on the three vertical dots to the right, and select "Redeploy".

![Railway Redeploy option](https://user-images.githubusercontent.com/55474996/226517149-6dc512d5-f862-46f7-a57d-5e55b781ff53.png)
