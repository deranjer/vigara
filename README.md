# Vigara

Self-hosted monitoring and backup for household devices. This repository contains the initial development scaffold; architecture and platform support are still being refined.

## Development

Requirements: Go (see `go.mod`), Node.js with pnpm, Docker Compose, Task, and the `sqlc` CLI. The `migrate` CLI is optional for manual database maintenance.

```sh
cp .env.example .env
task dev:db
task dev:api
```

In another terminal, `task dev:web` starts the Vite development server. The API health endpoint is `http://localhost:8080/healthz`; OpenAPI is served at `/docs`.

Task loads settings from `.env`; exported environment variables take precedence. Set `VIGARA_DATABASE_URL` to override the local PostgreSQL URL. Set `VIGARA_COOKIE_SECURE=true` when serving through HTTPS. When running the binary directly, export these settings into its environment. The server automatically applies its embedded database migrations before serving requests. A failed or dirty migration prevents startup. Run `task db:generate` after changing sqlc queries/schema. Useful commands: `task build`, `task check`, and `task dev:down`.

Login and first-user setup share a limit of five attempts per connection IP per minute and 30 attempts per minute across the server, with at most two requests being processed concurrently. Throttled requests return HTTP 429 with `Retry-After`. Limits reset on server restart. Forwarding headers are ignored; clients behind a reverse proxy share its connection IP budget.

Go integration tests run when `VIGARA_TEST_DATABASE_URL` points to a test PostgreSQL database whose user can create schemas. Each run creates and removes an isolated schema. CI supplies this database automatically.

## Documentation and staging

**Admin → Scheduled tasks** lists server maintenance jobs, manual run controls,
last/next run times, and agent bundle retention. Enabled tasks run at startup;
bundle scans repeat every 24 hours and keep two compatible versions by default.
See [scheduled tasks](docs/scheduled-tasks.md).

For an interactive initial Linux server deployment, run `bash deploy/setup.sh`.
It checks prerequisites, generates private configuration, and offers Caddy proxy
labels or direct port access. With approval it can deploy Caddy, then verify HTTPS
and MCP discovery. See the [setup guide](docs/deployment/docker.md#interactive-linux-setup).

The [documentation site](https://deranjer.github.io/vigara/docs/) is built with Fumadocs from the Markdown files in `docs/`. Run `pnpm docs:dev` and open `http://localhost:3000/vigara/docs/` to preview changes, or run `pnpm docs:build` to generate and check the static site. GitHub Actions deploys it to GitHub Pages when changes reach `main`.

Container builds publish to `ghcr.io/deranjer/vigara`: `main` updates the `staging` tag, and version tags publish numbered releases. See the [Docker deployment guide](docs/deployment/docker.md) for the staging Compose setup, database migrations, and upgrades.

## Layout

- `apps/api`: Go HTTP API and migrations
- `apps/agent`: Go host agent starter
- `apps/web`: React, TypeScript, Vite UI
- `internal/protocol`: versioned server/agent types
- `internal/modules`: module contracts
- `docs`: operator and architecture notes

The initial deployment uses one Go process, embedded web assets, PostgreSQL, and local account authentication. Windows and Linux agents enroll through one-use capability-scoped tokens, poll over HTTPS, and can be revoked by an administrator. See [docs/agent.md](docs/agent.md) for Linux systemd and Windows service setup.

For standalone recovery of Vigara's database, server configuration, agent credentials, and Restic file snapshots, see the [recovery runbook](docs/recovery.md).

For bundled Restic, automatic device backup setup, editable paths, and web snapshot browsing/downloads, see [managed device backups](docs/managed-backups.md).

For local Restic snapshot browsing, repository checks, alternate-destination restore, and retention planning, see the [snapshot recovery guide](docs/snapshot-recovery.md).

For the Android operator app (devices, containers, stacks) see [mobile client](docs/mobile.md). For the native Android companion, its selected-file upload storage, and operator download API, see [Android companion setup](docs/android.md).

Compose stack editing and deployment: [Git-backed stacks setup](docs/git-backed-stacks.md).

Claude and ChatGPT monitoring tools: [MCP and OAuth setup](docs/mcp.md).

Container image checks and opt-in managed-stack updates: [image update monitoring](docs/image-updates.md).

## License

MIT. See [LICENSE](LICENSE).
