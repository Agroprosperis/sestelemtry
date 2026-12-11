# SESTelemetry — notes for coding agents

Telemetry and economics for solar + battery (СЕС + УЗЕ) sites: a Go backend
(pgx, TimescaleDB on PostgreSQL 16) with a collector, API and daemons, a
React/Vite/TypeScript frontend in `web/` (recharts, vitest), and the `ems-edge`
controller for the IoT2050 in `internal/edge` / `cmd/edge`.

## Read before you work

| Topic | File |
| --- | --- |
| Deploying the cloud and the IoT2050, prod hosts, SSH, approvals | [`.cursor/rules/deploy-cloud-and-iot2050.mdc`](.cursor/rules/deploy-cloud-and-iot2050.mdc) |
| When each site's live data starts (coverage, gaps, imports) | [`.cursor/rules/elevator-start-dates.mdc`](.cursor/rules/elevator-start-dates.mdc) |
| Economics dashboard: currency, CAPEX, ROCE/payback, performance, prod investigation | [`docs/economics-knowledge.md`](docs/economics-knowledge.md) |
| Dashboard metrics and Modbus registers | [`docs/dashboard-metrics.md`](docs/dashboard-metrics.md) |
| Edge deploy runbook, edge reports | [`docs/runbooks/`](docs/runbooks/), [`docs/reports/`](docs/reports/) |

## Workflow

- Branch from a fresh `origin/main`, open a PR, wait for CI (`go`, `web`), squash-merge.
- CI runs `go build/vet/test ./...`, `staticcheck`, and in `web/`
  `npx eslint .`, `npx vitest run`, `npm run build`. Run the relevant ones locally first.
- Local migrations: `supabase migration up` (local stack), never `supabase db push`.
  Tables are also created by `storage.Init*Schema` at API start.
- Prod is read-only unless the user asks for a deploy; DB reads go through a
  `default_transaction_read_only=on` session.
- Never commit `sestelemetry-report-november-2026.pdf` or temporary build dirs.

## Talking to the user

The user writes in Ukrainian: answer in Ukrainian, result first, short, without
step-by-step accounts of the work unless asked.
