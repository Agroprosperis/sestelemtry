# SESTelemetry — notes for coding agents

Telemetry, economics and control for solar + battery (СЕС + УЗЕ) sites of
Agroprosperis elevators: a Go backend (pgx, TimescaleDB on PostgreSQL 16) with
a collector, API and daemons, a React/Vite/TypeScript frontend in `web/`
(recharts, vitest), and the `ems-edge` controller for the Siemens IoT2050 in
`internal/edge` / `cmd/edge`.

## Read before you work

Start with the handoff: the user's standing rules, hosts, what is deployed and
the work in progress. Then read what matches the task.

| Topic | File |
| --- | --- |
| Standing rules, hosts, deployed versions, work in progress, know-how of past sessions | [`docs/agent-handoff.md`](docs/agent-handoff.md) |
| Deploying the cloud and the IoT2050, prod hosts, SSH, approvals (before any deploy, restart or prod read) | [`.cursor/rules/deploy-cloud-and-iot2050.mdc`](.cursor/rules/deploy-cloud-and-iot2050.mdc) |
| Roles and permissions, sessions, users page, edge console login, domain and certificate, incidents | [`docs/agent-knowledge/access-and-operations.md`](docs/agent-knowledge/access-and-operations.md) |
| Economics: currency, CAPEX, ROCE/payback, performance, prod investigation | [`docs/economics-knowledge.md`](docs/economics-knowledge.md) |
| Dashboard and ops notes: shared-generator sites, live flow, raw export, «i» formulas | [`docs/dashboard-and-ops-notes-2026-12.md`](docs/dashboard-and-ops-notes-2026-12.md) |
| Planned outages from e-svitlo on the day chart | [`docs/outages-esvitlo.md`](docs/outages-esvitlo.md) |
| Daily grid-outage reports to the CRM: contract, what the CRM answered, prod state, next steps. Switching them on or posting a day creates real CRM records | [`.cursor/rules/crm-outage-reports.mdc`](.cursor/rules/crm-outage-reports.mdc), [`docs/runbooks/crm_outage_reports.md`](docs/runbooks/crm_outage_reports.md) |
| Telegram bot: linking by phone number, switching it on, the token, what is done and what is next | [`docs/runbooks/telegram_bot.md`](docs/runbooks/telegram_bot.md) |
| When each site's live data starts (coverage, gaps, imports) | [`.cursor/rules/elevator-start-dates.mdc`](.cursor/rules/elevator-start-dates.mdc) |
| Dashboard metrics and Modbus registers | [`docs/dashboard-metrics.md`](docs/dashboard-metrics.md) |
| The web on a phone: how it fits, the rules that keep it fitting, what is left | [`docs/web-mobile-layout.md`](docs/web-mobile-layout.md) |
| Edge install, PIN, console password, write cutover; edge reports | [`docs/runbooks/edge_deploy.md`](docs/runbooks/edge_deploy.md), [`docs/reports/`](docs/reports/) |
| Where the code departs from ems-spec, and why | [`docs/spec-remarks/`](docs/spec-remarks/) |
| Monthly work report for the customer (PDF): template, content, build | [`docs/reports/work-report/README.md`](docs/reports/work-report/README.md) |

The `.cursor/rules/*.mdc` files are plain markdown with a short front matter;
read them the same way.

## Hard rules

- Never turn SmartLogger writing on and never set the PIN. Never touch the
  IoT2050 without the user's explicit approval while writing is on; update it
  only on the grid, with the guarded script from the deploy rule.
- Prod is read-only unless the user asks for a deploy; DB reads go through a
  `default_transaction_read_only=on` session.
- The spec (`Agroprosperis/ems-spec`) is not edited here; remarks go to
  `docs/spec-remarks/`.
- Never commit `sestelemetry-report-november-2026.pdf` or temporary build dirs.

## Workflow

- Branch from a fresh `origin/main`, open a PR, wait for CI (`go`, `web`),
  squash-merge.
- Several agent sessions share the main checkout. Never `git switch` it for
  your own branch: work in a `git worktree` outside the repo.
- CI runs `go build/vet/test ./...`, `staticcheck`, and in `web/`
  `npx eslint .`, `npx vitest run`, `npm run build`. Run the relevant ones
  locally first.
- Local migrations: `supabase migration up` (local stack), never
  `supabase db push`. Tables are also created by `storage.Init*Schema` at API
  start.

## Talking to the user

The user writes in Ukrainian: answer in Ukrainian, result first, short,
without step-by-step accounts of the work unless asked.
