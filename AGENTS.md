# Agent guide — sestelemetry

SES/УЗЕ telemetry and control for Agroprosperis elevators: Go collectors and API
(`cmd/`, `internal/`), a React dashboard (`web/`), TimescaleDB, and the EMS edge
controller on a Siemens IoT2050 (`cmd/edge`, `internal/edge`).

## Read before working

| When | Read |
| --- | --- |
| Roles, permissions, sessions, users page, edge console login, prod facts, past incidents | [docs/agent-knowledge/access-and-operations.md](docs/agent-knowledge/access-and-operations.md) |
| Any deploy, restart or read on prod over SSH | [.cursor/rules/deploy-cloud-and-iot2050.mdc](.cursor/rules/deploy-cloud-and-iot2050.mdc) |
| Edge install, PIN, console password, write cutover | [docs/runbooks/edge_deploy.md](docs/runbooks/edge_deploy.md) |
| The daily grid-outage reports to the Agroprosperis CRM (contract, what the CRM answered, prod state, next steps; switching them on or posting a day creates real CRM records) | [docs/runbooks/crm_outage_reports.md](docs/runbooks/crm_outage_reports.md) |
| Data coverage, gaps, archive import bounds | [.cursor/rules/elevator-start-dates.mdc](.cursor/rules/elevator-start-dates.mdc) |
| Metrics the dashboard shows | [docs/dashboard-metrics.md](docs/dashboard-metrics.md) |
| Where we deviate from ems-spec, and why | [docs/spec-remarks/](docs/spec-remarks/) |

The `.cursor/rules/*.mdc` files are plain markdown with a short front matter;
read them the same way.

## Working agreements

- Talk to the user in Ukrainian. Lead with the result; keep it short.
- Changes go through a PR: CI (`go`, `web`) green, then squash-merge, then
  deploy what changed (see the deploy rule).
- Several agent sessions share this checkout. Never `git switch` the shared
  working tree for your own branch: use `git worktree add` outside the repo.
- Never commit `sestelemetry-report-november-2026.pdf` or temp build dirs.
- Local database: `supabase migration up` (local stack), never `supabase db push`.
- Checks before a PR: `go vet ./...`, `go test ./...`; in `web/`:
  `npm run lint`, `npm run build`, `npx vitest run`.
