# Planned outages from e-svitlo: plan and fact on the day chart

State of 11.12.2026, code on `main`. Written for the next agent: what the
feature does, how the e-svitlo cabinet behaves (observed, not documented by
the operator), where the code is, what runs on prod and what was decided.
Secrets are not here: logins and passwords live in the DB (station passports).

The daily grid-outage reports to the CRM are a different feature (from
telemetry, not from this schedule): `docs/runbooks/crm_outage_reports.md`.

## 1. What it does

Each station may hold the login of **its own** e-svitlo cabinet (passport →
«Відключення e-svitlo»; EIC of its metering point is required). The API
process signs in once an hour per distinct credentials, reads the planned
outages of the station's point and stores them. They are used in three places:

- the **day chart** (Dashboard day preset, «Керування» → «Стан»): two bars on
  the plot's top edge — red «Відключення за планом» (the schedule) and, right
  under it, orange «Фактично без мережі» (the fact, from the Encombi breakers);
- the **planner** (offgrid advice / the desk): `internal/api/dispatch_env.go`
  reads `Intervals` over the desk's horizon into `offgrid.OutageShares`;
  `dispatch_fact.go` (`applySupplyFact`) corrects the current hour by the
  fact: if the grid held for `outageNotComeAfter` (2 min) inside an outage of
  the schedule under way, that outage «has not come» and the hour is left to
  the grid; the grid gone off the schedule makes the hour one without the
  grid; future outages stay the schedule's. `scripts/plan_replay` replays
  plans on the stored schedule;
- the passport itself shows the last read and the next 48 hours.

The schedule is stored from **20.11.2026** (first successful read); earlier
days have no plan.

## 2. The cabinet (observed)

Operators: `vn.e-svitlo.com.ua` (Вінницяобленерго) is the only one used live.
`sm.e-svitlo.com.ua` (Сумиобленерго) is in `outages.Operators` but never
exercised. The cabinet is a web2py app behind Cloudflare; neither the probe
(from a dev machine) nor the prod VM was ever shown a bot challenge for it.

| Step | Request |
| --- | --- |
| session cookie | `GET /` (cookie `session_id_ip_cabinet`) |
| sign in | `POST /registr_all_user/login_all_user`, form `email`, `password`; a refusal carries a `w2p_flash` message; success pages link `/user/logout` |
| legal accounts | `GET /account_legal` links `/account_legal/view_main_details?a=<id>` |
| outages (JSON) | `GET /account_household/show_only_disconnections?eic=&type_user=2&a=<id>` → `{planned_list_cab, current_list_cab, fields, keys_s}` |

Item fields: `accidentid` (0 = hourly schedule «ГПВ», `typeid` «Заходи
обмеження»), `acc_begin`, `accend_plan`, `eic`, `name_to`, `filiya`, `address`.
Times have no zone — Kyiv wall clock — and come in several shapes: ISO
(`2026-11-19T06:00:00`), quoted, and Ukrainian with genitive months
(`21 листопада 2026, 20:00`). A day's last stretch ends at `23:59` and means
the next midnight (`parseLocal`: minute 59 is the next full hour). Items under
way with no end are skipped. A household (побутовий) cabinet is asked by
`eic` instead of `a=`; the code supports it, only legal was verified live.

**EIC semantics — the part that bites.** The schedule is **per metering point**,
and the list names points, not the site:

- ЖЕ's legal account has one «площадка» with a site EIC (shown only in the
  «Площадки комерційного обліку» page) and **four** metering points (ТКО);
  the outage list repeats each outage once per point with the point's EIC.
  The site EIC never appears in the outage list. On ЖЕ the four points
  happen to share the same hours, which looked like «one schedule per
  account»; the client says a point may have its own.
- Therefore the passport EIC must be a **point** EIC. An EIC that no item
  names yields no outages. There is deliberately **no fallback to the whole
  account** (owner, 27.11: «no EIC means no outages»); an empty EIC is refused
  on save and test.
- One login sees only its own consumer. The ЖЕ login's cabinet has only ЖЕ's
  account; the «add personal account» button exists for households only.
  **АБ (Агродар Бар) is not in it**, so АБ reads 0 outages until its own login
  is entered in its passport (pending, owner).
- Overlapping items of one kind are merged (`merge`), so the four ТКО rows
  become one stretch per outage.

The cabinet is **flaky**: on 30.11 it answered `522` and then hung past 20 s
for hours. The client timeout is one minute for that reason.

## 3. Code map

Backend:

| What | Where |
| --- | --- |
| model, validation, operators | `internal/outages/outages.go` (`Account.Validate`: known host, login, EIC `^[0-9A-Z-]{16}$`, required) |
| cabinet client and parsing | `internal/outages/esvitlo.go` (`SignIn`, `Outages`, `read` keeps only the EIC's items, `parseUkrainian`, `Probe`) |
| hourly sync | `internal/outages/sync.go` |
| tables | `internal/storage/outages.go` (`InitOutagesSchema`, mirrored by `migrations/027_outages.sql`) |
| API | `internal/api/outages_handlers.go`, routes in `internal/api/routes.go`, OpenAPI in `swagger.go` |
| wiring | `cmd/api/main.go` (`outages.NewSyncer`, `go outagesSync.Run(ctx)`) |
| exploring a cabinet | `cmd/esvitlo-probe` |

Web:

| What | Where |
| --- | --- |
| clients | `web/src/outages/outagesClient.ts` |
| passport section | `web/src/outages/OutageAccountSection.tsx`, rendered by `web/src/station/StationPage.tsx` (`canEdit = access.can('service', org)`) |
| text helpers | `web/src/outages/outageText.ts` (`outageDays`, `stalePlanAsOf`) |
| chart data | `web/src/dashboard/hooks/useOutageSchedule.ts` (5-min cache; returns `areas`, `asOf`), `web/src/dashboard/transforms/outages.ts` (`outageAreas`, `outageKindAt`, `offgridAreas`) |
| chart drawing | `web/src/dashboard/components/OutageMarker.tsx` (two bars via `usePlotArea`/`useXAxisScale`), legend and tooltip in `EnergyChart.tsx`, `PowerTooltip.tsx` |

## 4. Data and API

Tables (created idempotently at API start):

- `outage_station_accounts(organization_id PK, host, login, password, eic, updated_at)`
  — the password is a plain `text` column; the API is write-only for it
  (never returned, never logged). Known limitation: not encrypted at rest.
- `outage_intervals(organization_id, start_at, end_at, kind schedule|other)`,
  PK `(organization_id, start_at, kind)` — **history is kept**.
- `outage_reads(organization_id PK, attempted_at, succeeded_at, error)`.

| Route | Who | Notes |
| --- | --- | --- |
| `GET /api/v1/outage-account?organization_id=` | `service` or `technical.write` (passport) | host, login, eic, `password_configured`, `saved`, `read`, `operators`, `upcoming` (next 48 h) |
| `PUT` same | `service` (station admin) | body `host, login, eic, password`; password tri-state: omitted/`null` keeps, `""` clears, else replaces; a kept password is refused for another host/login (400); empty login deletes the account (stored intervals stay); a save calls `Wake()` |
| `POST /api/v1/outage-account/test` | `service` | signs in with the typed or stored password (30 s), returns `ok, signed_in, accounts, outages, error` |
| `GET /api/v1/outages?organization_id=&from=&to=` | `analytics.day` | intervals overlapping Kyiv days (≤ 3 days apart) and `read`, so the UI can tell how old the plan is |

## 5. Sync behaviour

- `Syncer.Run`: at start, then every `SyncEvery` = 1 h; after a pass that
  failed for any station, again after `RetryAfterFailure` = 15 min; `Wake()`
  runs a pass at once (after a passport save). It rereads the accounts every
  pass, so no restart is needed.
- Stations are grouped by `(host, login, password)`; **one sign-in per group**
  per pass, then one `Outages(eic)` per station.
- A good read: `ReplaceIntervals(org, dayStart(Kyiv), list)` deletes the
  station's intervals with `start_at >= dayStart` and inserts the list — earlier
  days stay (history to compare with telemetry).
- A failed read: `MarkRead` stores `attempted_at` and `error` only;
  `succeeded_at` and the stored intervals stay. **While the cabinet hangs the
  chart keeps the last plan read** — owner: «the old schedule lies there, it
  often hangs».
- Logs (api container): `outages_read` (intervals count), `outages_read_failed`,
  `outages_sync_failed`, `outages_sync_not_configured`.

## 6. On the chart

- Plan bar: every item of the cabinet for the day, red `#dc2626`. «Інше
  відключення» is not a separate kind in the UI any more (owner: three kinds
  of bars are pointless); `kind` still exists in the API.
- Fact bar: `offgridAreas(supplySeries, labels)` — consecutive 5-minute
  buckets whose supply mode is generator / island / blackout (Encombi
  breakers, thresholds in `dashboard/transforms/supply.ts`); changeover,
  unknown and future buckets do not count. Orange `#f97316`. Sites without an
  Encombi have no fact bar.
- Reading: fact under plan = went off by the schedule; fact without plan = off
  outside it; plan without fact = the light stayed on (cancelled, or the cabinet
  is stale).
- **Stale plan**: if the last attempt failed, or the last good read is over 2 h
  old, and the day is today or later, the plan bar fades to 40 % and the legend
  reads «Відключення за планом (станом на 11:06)» (`stalePlanAsOf`).
- Tooltip: a row «За графіком без світла» in plan hours. Tomorrow's chart is
  drawn from the schedule alone.
- Recharts 3.8 note: a `ReferenceArea` draws nothing when its y axis has no
  scale (a day with no readings), so the bars are drawn inside the chart with
  `usePlotArea` + `useXAxisScale`, which need no y scale.

## 7. Inspecting prod (read-only)

Hosts and approvals: `.cursor/rules/deploy-cloud-and-iot2050.mdc`. Reads:

```bash
ssh itspec@10.201.50.10 'docker exec -i -e PGOPTIONS="-c default_transaction_read_only=on" deploy-timescaledb-1 psql -U postgres -d telemetry' <<'SQL'
select organization_id, host, login, eic, password <> '' as has_password, updated_at from outage_station_accounts;
select * from outage_reads;
select organization_id, start_at at time zone 'Europe/Kyiv' s, end_at at time zone 'Europe/Kyiv' e, kind
  from outage_intervals where end_at > now() - interval '1 day' order by 1, 2;
SQL
ssh itspec@10.201.50.10 'cd ~/sestelemtry && docker compose -f deploy/docker-compose.yml logs --since 3h api | grep outages_'
```

On 27.11.2026: `ze` and `ab` configured with the same (ЖЕ) login; `ze` read
3–4 intervals a day, `ab` 0 (its EIC is not in that cabinet). The passport EIC
of `ze` is one of the four point EICs. The state may have changed since; read
it as above.

## 8. Exploring a cabinet: `cmd/esvitlo-probe`

```bash
ESVITLO_LOGIN=<login> go run ./cmd/esvitlo-probe [-host vn.e-svitlo.com.ua] [-eic 62Z…] [-pages 25] [-out tmp/esvitlo-probe] [-keep-session]
```

The password is asked at a hidden prompt (`golang.org/x/term`) or taken from
`ESVITLO_PASSWORD`; **never ask for it in chat**. It signs in, crawls view
pages (depth ≤ 3, only links that look worth opening), dumps every page/JSON to
`tmp/esvitlo-probe/<time>/` (gitignored) with an `index.txt`, and signs out.
`-keep-session` leaves `cookies.txt` (Netscape format) for curl — then log out
via `/user/logout` and delete the file. The first runs found no EIC because the
outages are loaded by AJAX by account id; the endpoint is in the page script of
`view_main_details`.

## 9. Public schedule sources (researched, not used)

Policy: we do **not** bypass bot protection (Cloudflare, Imperva, captchas) or
imitate a browser.

- `www.voe.com.ua/disconnection/detailed` («Пошук по EIC коду» for legal
  consumers) is behind Cloudflare: from a dev machine `403 Just a moment`; from
  the prod VM (28.11.2026) a hard block «Sorry, you have been blocked».
  `disconnection.voe.com.ua` is behind a challenge.
- `github.com/vn-progr/gpv-voe-vinnytsia` (looked at 02.12.2026) publishes
  `data/Vinnytsiaoblenerho.json` every 10 min (GitHub Actions): by **queue**
  (12 queues 1.1–6.2), not by EIC; `fact.data[<epoch day>]["GPV4.2"]["1".."24"]`
  = `yes|no|first|second` (first/second half of the hour off). Its parser takes
  the data from the aggregators `bezsvitla.com.ua` and `kolybude.com/api/status`
  through `curl_cffi` browser impersonation («bypass Cloudflare 403» in its own
  comment); its README (login + 12 EICs of e-svitlo) is outdated. No licence.
  Owner, 02.12: «поки не робимо». If revived: a «queue» field on the passport
  (АБ's point was queue 4.2 on the VOE site on 27.11: 10–12 and 14–18),
  clearly labelled unofficial, and not copying the bypass.

## 10. Open

- АБ needs its own cabinet login (owner); until then no plan bar for АБ.
- Other stations have no account; `sm` host never exercised.
- No alert when the plan stays stale for many hours (the chart only fades).
- The password is stored unencrypted (write-only through the API); revisit if
  secrets handling gets a common mechanism.

## 11. Tests

Go: `internal/outages` (httptest cabinet: sign-in, legal answer, Ukrainian
dates, EIC filtering with no fallback, Cloudflare/refusal, sync grouping and
retry), `internal/api/outages_handlers_test.go` and the route matrix in
`auth_test.go`, `internal/storage/outages_test.go` (skipped without
`OUTAGES_TEST_DATABASE_URL`). Web: `transforms/outages.test.ts`,
`outages/outageText.test.ts`, `EnergyChart.outlook.test.tsx`,
`PowerTooltip.test.tsx`.
