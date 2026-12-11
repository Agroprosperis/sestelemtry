# Economics dashboard: decisions, data facts, investigation recipes

What was decided and learned on the economics dashboard (Sep–Dec 2026), so a
new agent does not re-derive it. Deploy and prod access rules live in
[`.cursor/rules/deploy-cloud-and-iot2050.mdc`](../.cursor/rules/deploy-cloud-and-iot2050.mdc);
per-object live-data start dates in
[`.cursor/rules/elevator-start-dates.mdc`](../.cursor/rules/elevator-start-dates.mdc).

## Currency views (UAH / USD / EUR)

- Economics are stored in UAH. `?currency=` views convert every stored day at
  its own rate (`economics.InCurrency`, `currencyBackend` in
  `internal/economics/currency.go`); months and years are sums of converted
  days. Rates are AP Bank at 12:00 from the ERP `apbank` service
  (`internal/fxrates`), one per civil day in `fx_rates`; a day without its own
  rate borrows the nearest stored one.
- `fx_rate_avg` / `money.rate` is the period's EBITDA-weighted rate
  (`EbitdaWeights.Rate()`): Σ UAH ÷ Σ converted, abs-weighted when signs mix.
- **CAPEX converts at the same period rate as the EBITDA it is set against**
  (PR #215). ROCE, payback, coverage share and ROI are therefore identical in
  every currency; only amounts differ. Frontend: `EconomicsPage` keeps CAPEX in
  UAH and passes `money.fromUah(...)`; backend portfolio: `capexInView` divides
  each object's UAH CAPEX by that object's `EbitdaWeights.Rate()` for the
  period (no EBITDA → rate of the period's last day).
  - Rejected earlier design: CAPEX at the rate of each stage's investment date.
    The client saw ROCE/payback change on a currency switch (`ab` June: 28.5% UAH
    / 26.8% USD / 24.3% EUR; `ke` payback 9.7 vs 11.1 years in EUR) and called it
    a bug. Do not reintroduce investment-date rates.
- The fx sync accepts any positive rate without a sanity check. Prod rates were
  clean as of 11.12.2026 (largest day-to-day jump 2.3%).

## CAPEX schedule rules

- CAPEX lives in the tariff schedule (`organization_tariff_schedule.tariffs->>'capex_uah'`),
  each version holding the TOTAL invested by its date; the tariff form
  (`organization_tariffs`) holds a flat value used only when no dated version
  carries CAPEX.
- The `1970-01-01` catch-all version is a machine copy of the form and is never
  a stage (`fundedCapexSteps`, `capexSchedule`). Versions with CAPEX 0 mean
  "not filled in". Months before the first funded stage inherit it.
- Two resolvers, same in TS (`web/src/economics/payback.ts`) and Go
  (`internal/api/economics_handlers.go`):
  - standing by the end of a month — `capexResolver` / `resolveCapexUah`: year
    and window ROCE, `capexNow` on the payback page;
  - day-weighted month average — `capexMonthAverage` / `resolveMonthCapexUah`
    (PR #214): month ROCE, payback chart rows and the ROI capital average,
    portfolio month scope. A stage added mid-month counts from its own day.
- Prod stages added mid-month (why June/July ROCE dips): `pe` 26.06, `ab` and
  `ze` 13.07, `de` 17.07 (and `de` back to 23.6 M on 24.09 when 7.55 M moved to
  `de1`). In `ab`/`ze` EBITDA did not grow after the second stage — worth
  confirming the commissioning date with the client if it comes up.

## Generator in the economic distribution

- Generator economics need `FuelSet` in the tariff and a non-shared generator
  (`GenAccounting`); `gen_to_load` / `gen_to_ess` are set only on accounted
  hours. PR #150 added the generator to the month/year views: donut segment,
  «Джерела / Напрямки» balance, flow table, «Заряд УЗЕ» card
  (`financeFormulas.ts` `balanceFigures`, `periodFormulas.ts` `coverageFormula`).

## Performance work

- Portfolio / payback (20–30 s → ~1 s): the DB was never the bottleneck (PK
  reads in tens of ms); time was single-core CPU in the API. Rollups and the
  УЗЕ optimum were rewritten (`optimum.go`, `monthly.go`, `annual.go`).
  `cycle.go` `optimizeDaySchedule` deliberately keeps the original arithmetic:
  the faster DP changed tie-breaking between equal-price hours and with it the
  cycle charts and day plans.
- The hourly `economics-recompute` daemon (1–3.5 min per pass) competes for CPU
  with page requests — the source of the 20 vs 30 s spread.
- Day chart (5–10 s, cold days 36–51 s): raw per-second telemetry scans.
  `Store.queryRawScan` runs them with `SET LOCAL work_mem = '64MB'` so Postgres
  picks a bitmap heap scan and does not spill; finished days come from the
  economics cache (`attachFinalDaysFromCache`, `SumFinalEconomicsDailyFlows`).
  Compressed chunks answer in ~0.4 s, so compression is now aggressive
  (`internal/storage/compression.go`: chunk `1 day`, compress after `1 hour`,
  job every hour).

## Investigating on prod (read-only)

- Needs the VPN to reach `10.201.50.10`; an SSH timeout usually means it is off.
- psql read-only:
  `ssh itspec@10.201.50.10 'docker exec -i -e PGOPTIONS="-c default_transaction_read_only=on" deploy-timescaledb-1 psql -U postgres -d telemetry -X -P pager=off' <<'SQL' … SQL`.
  Avoid `day`/`month` as bare column aliases in these heredocs (write `AS dd`).
- API endpoints need the `ses_session` cookie, so compute from tables instead:
  `economics_daily` (daily totals incl. `ebitda_uah`, `hours_with_data`,
  `pv_kwh`), `fx_rates`, `organization_tariff_schedule`, `organization_tariffs`.
- To reproduce frontend math on real data: export JSON to `/tmp`, run a
  temporary vitest file that imports the real functions (`buildPaybackModel`,
  `capexResolver`, …), print with `--silent=false --reporter=verbose`, then
  delete the file and the export.
- Docker disk: `docker builder prune -f --filter until=168h` is safe; never
  `docker volume prune`, `system prune --volumes` or `compose down -v` (the
  TimescaleDB volume is the whole database).

## Environment gotchas

- The project sits in iCloud-synced `~/Documents`; sync conflicts drop
  byte-identical `name 2.ext` copies across the tree, which break the Go build
  with duplicate declarations. Check with `cmp` against the original and delete.
- Agent sandboxes use a temporary Go module cache: the first `go test` downloads
  every module and hangs without network permission.
- Several files in `internal/api` are not gofmt-clean on `main`; do not reformat
  unrelated code in a feature PR.

## Open ideas (not requested yet)

- Allocator full-day scan; move the startup cagg refresh off the collector's
  startup path; drop the duplicate `economics_hourly_org_time_idx`; sum
  `flagged_days` in year totals; `supply_unknown` minutes; `ke` Modbus down since
  19.09.2026.
