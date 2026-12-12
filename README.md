# SESTelemetry

Modbus telemetry collector for Huawei SmartLogger + dashboard stack.

## Services

- `collector` (Go): polls Modbus and writes telemetry to TimescaleDB
- `api` (Go): serves dashboard endpoints from TimescaleDB
- `dam-collector` (Go): once per day, fetches Day-Ahead Market (RDN) prices from oree.com.ua and stores them in `market_dam_prices`
- `weather-collector` (Go): caches Open-Meteo forecasts per org in TimescaleDB
- `economics-recompute` (Go): on a schedule, recomputes + persists hourly/daily economics into `economics_hourly` / `economics_daily` so the dashboard reads a warm cache (reads only the local DB; no external API)
- `alert-watchdog` (Go): emails operators when a Modbus device stops writing telemetry
- `telegram-bot` (Go): the Telegram bot; knows a person by the phone number in their account
- `web` (React + Vite): dashboard UI

## API endpoints

- `GET /healthz`
- `GET /api/v1/dashboard-config`
- `GET /api/v1/current?organization_id=demo-org`
- `GET /api/v1/timeseries?organization_id=demo-org&metric_keys=active_pv_power_kw,load_power_kw&from=2026-04-26T00:00:00Z&to=2026-04-26T23:59:59Z&bucket=15 minutes`
- `GET /api/v1/generator?organization_id=ke` (generator passport of a site with an Encombi)
- `GET /swagger` (Swagger UI)
- `GET /swagger/openapi.yaml` (OpenAPI spec)

## Authentication and roles

Every route except `/healthz`, `/readyz`, `POST /api/v1/auth/login|logout`
and the Bearer-authenticated edge uplink (`/api/v1/edge/batch`,
`/heartbeat`, `/manifest`) needs a session cookie (`ses_session`, httpOnly,
SameSite=Lax, 14 days, sliding). State-changing requests must also carry an
`X-Requested-With` header. The access table lives in
`internal/api/routes.go`; roles and permissions in `internal/auth`.

| Role | Access |
| --- | --- |
| `admin` | everything within its organizations; on all organizations also users, site-wide alert settings and the AI assistant settings |
| `economist` | view only: economics mode and tariffs |
| `engineer` | analytics for any period (day, month, year) |
| `control_engineer` | analytics for any period, the «Керування» mode with confirming the УЗЕ plan and publishing manifests, and the per-site limits |
| `ceo`, `investor` | view only: analytics for any period, economics and the «Керування» mode; no changes, no admin tools |
| `energy_operator` | view only, the «Керування» mode alone: «Стан» (live flow and the day chart), «План УЗЕ» (the plan in force) and the edge events; no other mode, no limits, no changes |
| `load_planner` | as `energy_operator`, and sets the expected load on «План УЗЕ» (saved and published at once, outside the draft of actions) |

A role is granted on one organization, several, or all of them (including
organizations added to `config.yaml` later).

- On a database without accounts the API creates `admin` / `admin`. Sign in
  right after the first start: until that account sets its own password
  (≥ 10 characters), nothing else opens. Setting `AUTH_BOOTSTRAP_EMAIL` and
  `AUTH_BOOTSTRAP_PASSWORD` together creates that administrator instead.
  Further accounts are managed on `?view=users`, which generates a password
  for each; a password an administrator sets for someone is temporary, and
  that user sets their own at the first sign-in. An account can be disabled
  or deleted there; the last enabled administrator of every organization
  can be neither, and nobody deletes their own account.
- The API needs `-config`: its organizations scope every grant.
- When the browser calls the API on another origin (`VITE_API_BASE_URL`),
  `-allow-origin` must name the web origin exactly; the cookie never crosses
  origins to `*`. Behind the Vite proxy (empty `VITE_API_BASE_URL`) the
  dashboard and API share one origin.
- Pass `-cookie-secure` only when the dashboard is served over HTTPS (as
  `deploy/docker-compose.yml` does). Over plain HTTP the password travels
  unencrypted.

## AI assistant (OpenAI)

The top bar's **ШІ-асистент** opens a side panel where a signed-in user asks,
in Ukrainian, about the selected object; the ✦ button on the period summary,
battery and economics AI-analysis cards asks it about that card. The browser
never talks to OpenAI: `POST /api/v1/chat?organization_id=` (an NDJSON
stream) runs the turn on the API against the OpenAI Responses API, and the
model answers from read-only tools the API runs itself — the live snapshot,
the energy balance of a period, PV plan against the meter, the economics
day/month/year rollups, the УЗЕ optimum plan, DAM prices, the weather
forecast, the station passport (service roles) and the portfolio of every
object whose economics the user reads. The tools read what the dashboard
reads: nothing is written, no raw samples go out, and every tool but the
portfolio is bound to the organization in the request.

An administrator of every organization connects it on the **ШІ-асистент**
page (`?view=ai`, in the user menu): the switch, the API key, the model
(one with function calling), the reasoning effort (reasoning models only —
others reject it), an optional compatible gateway instead of
`https://api.openai.com`, and the turns per user per Kyiv day (default
100), and whether to offer the next questions as buttons under every
answer (on by default; one more short structured-output request per turn,
picked from what that user's assistant can read). **Перевірити зʼєднання**
asks the model one short question with the settings as typed. Until the
assistant is switched on with a key and a model, `/api/v1/chat` answers 503
and the button is hidden.

The settings live in `ai_settings` (`migrations/022_ai_settings.sql`, also
created on startup) behind `GET`/`PUT /api/v1/ai-settings`, and a save takes
effect without a restart. Like the SMTP password, the key sits in its own
column in plain text and is never returned by the API — the page only learns
whether one is stored, and saving without touching the field leaves it alone.
The stored key only goes to the address it was saved with: changing the
gateway takes typing the key again.

Every role may ask about its organizations; the tools it gets are the ones
its screens would show. An economist gets no live telemetry, and a role
without `economics.read` gets energy figures with the money left out, even
where the route behind a tool would return it.

What goes to OpenAI: the question, the earlier turns of the conversation
(kept only in the browser tab) and the aggregated figures the tools return,
sent with `store: false`. The API logs one row per turn in `ai_chat_usage`
(`migrations/021_ai_chat.sql`, also created on startup) — user,
organization, tools, tokens, status, never the text — and the daily limit
counts those rows. A user runs one turn at a time, and a turn is cut off
after two minutes.

## Run with Docker Compose (DB + collector + API + web)

The `web` service is nginx: it serves the built dashboard over HTTPS on 443
(80 redirects) and proxies `/api` to the API. It reads the certificate from
`/etc/sestelemetry/tls` (override with `SESTELEMETRY_HOST_TLS_PATH`):
`tls.crt` is the server certificate followed by the intermediate CA,
`tls.key` its private key. From a corporate PFX:

```bash
sudo install -d -m 700 /etc/sestelemetry/tls
openssl pkcs12 -in cert.pfx -nokeys | sudo tee /etc/sestelemetry/tls/tls.crt >/dev/null
openssl pkcs12 -in cert.pfx -nocerts -nodes | openssl pkey | sudo tee /etc/sestelemetry/tls/tls.key >/dev/null
sudo chmod 600 /etc/sestelemetry/tls/tls.key
```

For a local try-out a self-signed certificate will do:

```bash
mkdir -p /tmp/ses-tls && openssl req -x509 -newkey rsa:2048 -nodes -days 30 \
  -subj /CN=localhost -keyout /tmp/ses-tls/tls.key -out /tmp/ses-tls/tls.crt
cd deploy
SESTELEMETRY_HOST_TLS_PATH=/tmp/ses-tls docker compose up --build
```

Open `https://localhost/?organization_id=docker-demo`, sign in as `admin` /
`admin` and set a new password. The API stays published on `:8080` for the
edge devices' uplink; Postgres listens on the host's `127.0.0.1:5432` only.

## Run web dashboard separately

```bash
cd web
npm install
npm run dev
```

Dashboard opens on Vite default URL (`http://localhost:5173`), and expects API at `http://localhost:8080`.

Use query param for organization:

`http://localhost:5173/?organization_id=demo-org`

## Environment notes

- `DATABASE_URL` can override DB connection for collector and api
- For web API target override, set `VITE_API_BASE_URL`
- Set `modbus.host: mock` for an in-process mocked Modbus source
- `SESTELEMETRY_MAX_REGISTERS_PER_READ` can reduce FC3/FC4 batch size (1-125, default 125)

## Multiple Modbus devices per organization

An organization can be backed by either a single `modbus:` block (the
legacy single-device shape) or by a list of `modbus_devices:`. Each device
declares its own host plus an optional `metric_keys` whitelist that picks
which catalog entries that physical box is responsible for. Samples from
all devices are written under the same `organization_id`, so the dashboard
keeps showing one tenant.

```yaml
organizations:
  - id: ze
    name: ZE
    poll_interval: 1s
    modbus_devices:
      - host: 10.28.40.102            # ESS / UZE smartlogger
        metric_keys:
          - active_ess_power_kw
          - energy_charged_day_kwh
          - energy_discharged_day_kwh
      - host: 10.28.40.101            # PV / load smartlogger
        metric_keys:
          - pv_energy_yield_day_kwh
          - load_power_kw
          - grid_connected_active_power_kw
```

Notes:

- `modbus:` and `modbus_devices:` are mutually exclusive on a single org.
- Per-device defaults (`port: 502`, `unit_id: 99`, 5s timeouts) match the
  legacy single-modbus block, so you only set what you want to override.
- Unknown `metric_keys` are caught at startup and produce a clear
  `bootstrap` error naming the offending org and device host.
- The collector spawns one goroutine and one TCP session per device;
  device-A failures do not stall device-B.

### A device that is not a SmartLogger (Encombi)

A device can bring its own register map, read function and poll
interval. The Encombi ECpvX generator controller is read this way, input
registers only; nothing ever writes to it.

```yaml
    modbus_devices:
      - host: 10.24.40.238            # SmartLogger, the main catalog
      - host: 10.24.40.239            # Encombi ECpvX
        unit_id: 1
        register_catalog: /etc/sestelemetry/registers/encombi_ecpvx.yaml
        register_map: input           # FC4; default: modbus_register_map
        poll_interval: 5s             # default: the org's poll_interval
        reconnect_backoff: true
```

- `metric_keys`, if set, scope the device's own catalog.
- The catalog's `addressing` applies; the top-level `register_addressing`
  override is for the main catalog only.
- A catalog may declare `read_blocks`: ranges the device answers in one
  request, so entries that are not adjacent share a read.
- Its `device:` block names the device in alert emails and picks the
  freshness probe (`probe_metric_key`) of the alert watchdog.
- Such a device never feeds the SmartLogger optional reads or the plant
  inventory snapshot, and the API container mounts the registers
  directory to tell it apart. The Encombi's readings are the exception the
  allocator knows about: they give the supply mode and the generator's
  part of the flows, the economics and the dashboard (the fifth node of
  the live diagram, the generator series and supply strip of the day
  chart, the export columns and the passport's «Генератор» block from
  `GET /api/v1/generator`); see `docs/dashboard-metrics.md` §4.1.1.
- Check it before enabling, from the host, at no more than 3 requests a
  second, with a throwaway config that lists the device:
  `docker compose -f deploy/docker-compose.yml run --rm --no-deps -v /tmp/check.yaml:/tmp/check.yaml:ro --entrypoint /usr/local/bin/modbuscheck collector -config /tmp/check.yaml -org ke -device 1 -delay 400ms`.

## Energy flow (PV / Grid / ESS / Load)

The API computes four directional energy flows on the fly from the
SmartLogger accumulators and surfaces them in
`/api/v1/energy-summary` alongside the raw counter deltas. The
dashboard renders them as a live diagram (kW) plus a four-line
period summary (kWh).

| `metric_key`        | meaning                                    |
| ------------------- | ------------------------------------------ |
| `pv_to_ess_kwh`     | PV energy that charged the ESS             |
| `grid_to_ess_kwh`   | Grid imports that charged the ESS          |
| `ess_to_load_kwh`   | ESS discharge that fed the load            |
| `ess_to_grid_kwh`   | ESS discharge that exported to the grid    |

These four values are NOT persisted in `telemetry_samples`. When the
dashboard asks for any of the four keys, the EnergySummary handler
(`internal/api/energyflow.go`) pulls the raw Modbus counter rows for
[from, to] from `telemetry_samples`, hands them to
`energyflow.Recompute` in `internal/energyflow/recompute.go`, and
returns the totals in the response's typed `flows` field. The
allocation rule itself lives in `internal/energyflow/allocate.go`.
On-the-fly compute is gated to day-sized windows (see
`maxEnergyFlowWindow`). Wider windows are summed from the per-day flow
totals in `economics_daily`, which the economics-recompute daemon
produced with the same allocator one day at a time — a live pass over a
month would take minutes. The response's `flows_meta.source` says which
pipeline answered (`allocator` or `daily_cache`), and for the cache it
reports `days_covered` / `days_expected` so a period the daemon has not
fully computed can be flagged rather than silently under-reported.
Month/year flows therefore require the economics daemon to be running.

### Plan vs actual (planned PV generation)

The summary card compares actual generation against a generation plan
on every preset. Each station's plan comes from one of two sources,
switched per station in the passport («Паспорт станції» → «Генерація
СЕС», `technical.write`):

- **`n8n`** — the Update SES Plan flow, as before. Every station starts
  here, so deploying changes nothing until a station is switched.
- **`model`** — the same model computed in-house (`internal/pvplan`):
  Open-Meteo plane-of-array irradiance for each orientation of the
  passport, a NOCT 45 °C cell-temperature correction, a 0.90 system
  loss, then one clip per station to its nameplate and inverter limit.

Whatever reads a plan — the day chart and CSV export
(`/api/v1/pv-forecast`), the month/year card, economics and the
assistant (`/api/v1/pv-plan-summary`), tomorrow's УЗЕ plan, the edge
planner and dispatch — follows the station's source. The browser never
calls n8n itself: the API reads the flow through a server-side cache.
Each source keeps its own numbers (`pv_plan_daily` for n8n,
`pv_plan_hourly` for the model), so switching back and forth loses
nothing.

The model runs for every station with a passport whatever its source,
at startup and at 06:00 and 18:00 Kyiv, for today and tomorrow. It keeps
two plans per hour: `day_ahead`, frozen at the last run before the day
starts — what plan-vs-actual compares against — and `latest`, which
control acts on. On first start each station's past plan is rebuilt from
Open-Meteo Previous Runs (the value forecast 24 h ahead) from its first
telemetry day; the passport's «Перерахувати історію плану» reruns it
after an edit. The passports are seeded once from the n8n orientation
table with its duplicate rows dropped (`internal/pvplan/orientations_seed.json`).

On n8n, month and year sum per-day forecasts cached in `pv_plan_daily`:
the flow answers one site-day per call, so a year is 365 calls and a
page view can't make them. A past day's forecast never changes, so its
cache entry is permanent; today's is refreshed every 30 minutes, and
days the flow has no forecast for are cached as a miss and retried
daily. Missing days are fetched inline within a bounded budget, which
means a cold year fills over the first few polls.

The window's end is clamped to today — the forecast horizon is short,
and counting the rest of the month would compare a full-month plan
against elapsed-month actuals. `days_covered` below `days_expected`
means part of the period has no plan, which the dashboard prints next
to the plan instead of passing a partial plan off as the whole period.

Where both sources live is set on the «Прогноз СЕС» page (user menu,
administrators of every organization; `/api/v1/pv-plan-settings`): the
Open-Meteo forecast and previous-runs addresses, the Open-Meteo key,
and the n8n webhook. Empty fields mean the public Open-Meteo API (free
for non-commercial use only) and the flow the console was built
against. The settings live in `pv_plan_settings`, the key in a column
the API never returns, and a save takes effect without a restart; the
page's connection test asks each upstream once before anything is
saved.

### Topology auto-detection

The site topology (single SmartLogger covering both PV and ESS, or
two SmartLoggers split by role) is detected automatically from each
device's `metric_keys` whitelist. There is no separate YAML field —
just declare which metrics each device polls:

- A device whose whitelist covers all three PV accumulators **and**
  both ESS accumulators is classified as `RoleSingle`.
- A device whose whitelist covers only the PV accumulators is the
  PV side of a dual deployment (`RolePV`).
- A device whose whitelist covers only the ESS accumulators is the
  ESS side (`RoleESS`).
- An organization that does not cover both PV and ESS across all
  its devices has no rows for the on-the-fly compute to chew on, so
  the API returns `flows` with zero values; the dashboard hides the
  period-flow card on the day preset only when the request didn't
  ask for synthetic keys at all.

For the `ze` deployment to enable energy flow, expand the existing
whitelists, e.g.:

```yaml
modbus_devices:
  - host: 10.28.40.101            # PV / load smartlogger
    metric_keys:
      - active_pv_power_kw
      - load_power_kw
      - grid_connected_active_power_kw
      - accumulated_pv_energy_yield_kwh
      - accumulated_electricity_purchased_kwh
      - accumulated_electricity_sold_kwh
      - accumulated_power_consumption_kwh
  - host: 10.28.40.102            # ESS smartlogger
    metric_keys:
      - active_ess_power_kw
      - soc_percent
      - total_energy_charged_kwh
      - total_energy_discharged_kwh
```

### Optional: `ess_discharge_sign`

By convention `active_ess_power_kw > 0` means the battery is
discharging. Some inverter firmwares invert that — set
`ess_discharge_sign: -1` on the organization to silence the
diagnostic warning. The cumulative `total_energy_charged_kwh` /
`total_energy_discharged_kwh` accumulators are not affected by this
flag, so the four flow totals stay correct regardless.

```yaml
organizations:
  - id: ze
    ess_discharge_sign: -1     # firmware reports charge as positive
```

Allowed values: `0` (= default 1), `1`, `-1`. Any other value
fails validation at startup.

## Day-Ahead Market collector (RDN)

`dam-collector` downloads the OREE DAM XLS once per day and upserts hourly
prices/volumes into `market_dam_prices`. The container is part of every stack
but the daemon is gated by `oree.enabled` in `config.yaml` — with the section
absent or `enabled: false` it idles without touching the network, so existing
modbus-only deployments are unaffected by an update.

Configure under the `oree:` section in `config.yaml` (see
`config.example.yaml`):

```yaml
oree:
  enabled: true
  zone: 2                     # 1 = Burshtyn island, 2 = unified UA grid
  run_at: "15:30"             # local time of day in `timezone`
  timezone: "Europe/Kyiv"
  delivery_offset_days: 1     # 1 = fetch tomorrow's prices
```

To turn the service on, flip `oree.enabled: true` in
`/etc/sestelemetry/config.yaml` and run `sudo systemctl restart sestelemetry`.
The service performs an idempotent catch-up on startup (skipped if 24 rows
are already present for the target date) and then sleeps until the next
`run_at` in the configured timezone. URL hit per fetch:
`https://www.oree.com.ua/index.php/PXS/downloadxlsx/DD.MM.YYYY/DAM/{zone}`.

For operator-driven backfill (OREE published late, network blip, etc) the
API exposes `POST /api/v1/dam-prices/refresh?date=YYYY-MM-DD&zone=N` which
runs a single synchronous fetch and upsert. The economics dashboard wires
this up via the "Оновити ціни РДН" button.

## Economics recompute scheduler

`economics-recompute` recomputes and persists economics in the background so
the dashboard always reads the stored `economics_hourly` / `economics_daily`
tables instead of triggering a slow live recompute on each request. The
container ships with every stack but is gated by `economics.enabled` in
`config.yaml` — absent or `enabled: false` and the daemon idles. It reads only
the local database (telemetry, DAM prices, tariffs, any already-imported
canonical KPIs) and never calls FusionSolar or any other external API.

Two schedules run concurrently for all configured organizations:

- nightly at `run_at`: recompute the last `finalize_days` days (ending
  yesterday). Those days are final, so the API serves them straight from cache.
- every `today_interval`: recompute the current, still-open day so the
  dashboard's "today" stays fresh. The API serves this cached non-final day
  while it is within `2 x today_interval` of being written, falling back to a
  live recompute if the daemon is stopped.

Configure under the `economics:` section in `config.yaml` (see
`config.example.yaml`):

```yaml
economics:
  enabled: true
  run_at: "03:00"             # local time of day in `timezone`
  timezone: "Europe/Kyiv"
  finalize_days: 3            # nightly: recompute the last N days
  today_interval: 1h          # refresh the current day this often
  max_concurrency: 2          # how many orgs to recompute in parallel
```

The manual recompute dialog on the economics dashboard still works (forced
backfills after tariff/DAM edits); FusionSolar reconciliation still requires
the manual archive import. The daemon supports a one-shot `-once` flag (single
finalize + today pass, then exit) for cron or testing.

## Economics in USD / EUR

The ₴ / $ / € switch in the economics header (`?currency=USD|EUR`) shows
money in dollars or euros. Economics stay computed and stored in UAH; with
`currency=` the `economics/daily`, `monthly`, `annual` and `portfolio`
routes convert every stored day at that day's own rate on the way out, so a
month, a year, the payback and the portfolio are sums of converted days.
CAPEX converts each stage's increment at the rate of its tariff version's
date. Tariffs, the CAPEX form, the Excel exports, the УЗЕ plan on «Система»
and the AI assistant stay in UAH.

The rate of a day is the ERP «apbank» service's rate at 12:00 Kyiv time on
that date; today's is refreshed hourly until then. A background sync in the
API keeps one rate per day and currency in `fx_rates` from 2024-08-01 on
(`migrations/024_fx_rates.sql`, also created on startup) and fills missing
past days once; a day without a rate of its own borrows the nearest one.
Request paths only read the table. `GET /api/v1/fx-rates?currency=&from=&to=`
serves the rates by day.

An administrator of every organization sets the service on the **Курси
валют ERP** page (`?view=fx`, in the user menu and the economics «Сервіс»
menu; `/api/v1/fx-settings`): the address (empty means the APGroup base),
the login and the password. **Перевірити зʼєднання** asks for today's rates
with the settings as typed. A save takes effect without a restart and wakes
the sync; the first backfill takes about two minutes. As with the AI key,
the password sits in its own column, is never returned by the API and only
goes to the address it was saved with.

## Daily outage reports to the CRM

Once a day every elevator tells the group's CRM when its grid went and came
back. The API's background sync posts, for each site and closed Kyiv day,
one report to the CRM (`POST …/api/v1/crm/ap_outagereports`, no
authorization inside the Agroprosperis network):

```json
{
  "ap_date": "2026-12-08",
  "ap_edrpou": "34072570",
  "ap_senderid": "sestelemetry-de",
  "ap_events": "[{\"type\":\"powerOff\",\"date\":\"2026-12-08T10:01:00Z\"},{\"type\":\"powerOn\",\"date\":\"2026-12-08T12:03:00Z\"}]"
}
```

`ap_events` is a string that holds a JSON array, in UTC; a day with
readings and no outage is `"[]"`. The events come from the telemetry, not
the e-svitlo schedule: the grid is the oblenergo's voltage on an
incomer — a bit of the site's mask set in the Encombi's `encombi_di_bits`
(the incomers' voltage relays; `0xC0` on ze and ab), so an island that goes
on with the grid back counts as the grid back. A site without a mask falls
back to the mains breakers (`grid_breakers_on_bits` above zero, the rule
the dashboard draws the off-grid stretches by). A new state counts once it has held 30 s; a pause
in the readings longer than 2 minutes is not an outage; a grid that is
already down at midnight makes no `powerOff` at 00:00; a day without a
single reading is not sent at all (an empty list would claim there was no
outage). A day closes 15 minutes after Kyiv midnight; every hour the last
7 closed days of each site are looked at, never before its first reading.

Nothing of this is in YAML. An administrator of every organization switches
the sync on and sets the address on the **Звіти відключень у CRM** page
(`?view=crm`, user menu; `/api/v1/crm-outage-settings`); it is off until
then. The same page holds the `Origin` header every report carries: the
CRM's gateway answers a request without one `400 Origin cannot be null`
and one outside its allow-list `403 Invalid CORS request`, so the value is
the one the CRM allows (empty sends none). Each station's ЄДРПОУ and
sender id (any string up to 100 characters) are on its passport
(`/api/v1/crm-outage-site`, set by the station's admin); the known
elevators are seeded on startup, the sender id being `sestelemetry-<site>`.
A report goes only when both are filled in.
The same page previews the body of any closed day and posts it by hand
(`Надіслати за дату`, also while the sync is off), always, even a body the
CRM already has.

`crm_outage_reports` (`migrations/030_crm_outage_reports.sql`, also created
on startup) keeps one row per site and day with the exact body that went
out and how it ended: `sent` (any 2xx), `failed` (no answer, timeout, 5xx,
408, 429: tried again at the next pass), `rejected` (another 4xx: the CRM's
`error.code` and `error.message` are kept as they came and the same body is
not posted again until it changes, e.g. after a passport fix) and `no_data`.
A day whose body the CRM already took is not posted again; a day recomputed
within 24 hours of its end that now differs (late readings, a changed
passport) is.

The handoff — what the CRM answered, the state of prod, what is not yet
verified and the next steps — is `docs/runbooks/crm_outage_reports.md`.

## Telegram bot

`telegram-bot` is a separate service that long-polls the Telegram Bot API
(outbound HTTPS to `api.telegram.org` only; no webhook and no published
port). It answers in private chats, reads the database and never controls
a site. Subscriptions and reports come in later releases; for now it
links accounts and lists a person's organizations.

How a person gets in:

1. They enter their own phone number for their account
   (`PUT /api/v1/auth/phone`, with the current password; the form in the
   dashboard's user menu is a separate web change). Numbers are
   stored in E.164 and are unique. An account that still has a temporary
   password can't set one.
2. In Telegram they send `/start` and press «Поділитися номером». The bot
   takes only the sender's own contact (Telegram vouches for it), not a
   forwarded one, and links the Telegram account to the user with that
   number.
3. What the bot shows follows the user's role grants, read anew on every
   message. Changing or clearing the number, disabling or deleting the
   account, or `/stop` ends the link. An administrator of every
   organization sees the numbers on the users page and can clear one.

Five refused attempts within an hour silence the bot for that Telegram
account for the rest of the hour. Every refusal reads the same, so the bot
doesn't tell which numbers have an account.

Configuration is a setting, not a server edit. An administrator of every
organization saves it through `PUT /api/v1/telegram-settings` (the
settings page of the dashboard):

- `bot_token` — the token from @BotFather. It is checked with Telegram
  (`getMe`) before it is stored, kept in its own column, and never
  returned: the answer carries only `bot_token_configured` and
  `bot_username`. Omitting the field keeps the stored token, an empty
  string clears it. Who changed it is written to `telegram_audit`.
- `enabled` — the switch, off by default; it can't be on without a token.
- `allow_user_ids` — when not empty, only these user ids may use the bot
  (a pilot).

The service reads all of it from the database on every round, so a change
— a new token included — takes effect within half a minute, with no
restart and nothing to add to `deploy/.env` or `config.yaml`. (The
`TELEGRAM_BOT_TOKEN` environment variable is still honoured as a fallback
while no token is saved; the compose file doesn't use it.)

In @BotFather, switch off adding the bot to groups (`/setjoingroups`).

Runbook: [`docs/runbooks/telegram_bot.md`](docs/runbooks/telegram_bot.md).

## Connectivity alerts by email

`alert-watchdog` emails operators when a site stops reporting. Every
`check_interval` it reads the freshest telemetry timestamp of each configured
Modbus device; a device silent for longer than `stale_after` is announced as a
lost connection, and (optionally) again when it comes back. Because detection
reads the database rather than the Modbus link, a crashed collector produces
the same alert as a dead network or a powered-off SmartLogger.

Devices that change state in one check and share a destination address share a
single email — a site-wide outage sends one message, not one per elevator.
While a device stays down a reminder goes out every `repeat_interval`. If a
send fails (the uplink that died often took the mail relay with it), that
message's devices are not marked as notified and the next check retries them;
mail that did go out to other recipients is unaffected.

### Configuring it

The dashboard's **Сповіщення** page (`?view=alerts`) is where this is set up:
the SMTP server, the thresholds above, a default recipient list, and per
organization a switch plus its own address list. **An organization's own list
replaces the default one** — that is how a site gets routed to its operator
alone. Leave it empty to inherit the default list.

Settings live in `alert_settings` / `organization_alert_settings`
(`migrations/011_alert_settings.sql`, also created on startup) and the watchdog
re-reads them every check, so a change takes effect without restarting the
container. The SMTP password is stored in its own column and is never returned
by the API: the page only learns whether one is set, and saving without
touching the field leaves it alone.

> **Access.** Per-organization lists need an administrator of that
> organization; the SMTP server and the default list need an administrator of
> every organization. The mail password still sits in Postgres as plain text,
> and without HTTPS the dashboard login travels unencrypted — do not expose the
> API port to the internet without an HTTPS proxy.

The `alerts:` block in `config.yaml` is the fallback used until the page is
saved for the first time (the page shows those values, so a first save does not
silently downgrade a YAML-configured deployment):

```yaml
alerts:
  enabled: true
  check_interval: 1m          # how often to sample freshness
  stale_after: 10m            # silence longer than this = connection lost
  repeat_interval: 6h         # remind while still down; negative disables
  notify_recovery: true       # also email when a device comes back
  smtp:
    host: smtp.example.com
    port: 587                 # defaults: 587 (starttls/none), 465 (implicit)
    tls: starttls             # starttls | implicit | none
    username: alerts@example.com
    password: ""              # prefer the SMTP_PASSWORD env var
    from: "СЕС Моніторинг <alerts@example.com>"
    to:
      - ops@example.com
    timeout: 20s
```

Keep the password out of the YAML: `SMTP_PASSWORD` overrides
`alerts.smtp.password`, and `deploy/docker-compose.yml` passes it through from
`deploy/.env`. A password saved on the settings page wins over both.

An internal relay on port 25 works too. Credentials are only sent when the
relay advertises `AUTH` (`PLAIN`, or `LOGIN` for Exchange), so a relay that
authorizes by source IP is fine with the username field filled in or empty;
with `tls: none` they travel in the clear, which is a private-network-only
proposition.

The page's **Надіслати тестовий лист** button verifies delivery to the real
address list; the same check from a shell (works even with alerts disabled, and
without a reachable database):

```bash
cd deploy
docker compose run --rm alert-watchdog -config /etc/sestelemetry/config.yaml -test-email
```

`-once` runs a single check pass and exits, for cron or debugging. Device state
lives in `device_alert_state` (`migrations/010_alerts.sql`, also created on
startup), so restarting the container does not re-announce an outage operators
already know about.

## Run locally without Docker

```bash
cp config.example.yaml config.yaml
bash scripts/run-local.sh all
```

Or start only backend services:

```bash
bash scripts/run-local.sh backend
```

## Run as Linux service (production)

Production builds the stack from a git clone: `deploy/docker-compose.yml`
under the systemd unit `deploy/sestelemetry.service`, which runs
`docker compose up -d --build` at boot. The unit names the clone
`/home/itspec/sestelemtry`; change its paths for a clone elsewhere.

What the host keeps outside git, so a pull never touches it:

- `/etc/sestelemetry/config.yaml` and `/etc/sestelemetry/registers/`:
  organizations and Modbus devices;
- `/etc/sestelemetry/fusionsolar.yaml`: FusionSolar import defaults;
- `/etc/sestelemetry/tls/`: the dashboard certificate (see «Run with Docker
  Compose»);
- `deploy/.env` (`chmod 600`): `EDGE_SITE_TOKENS`, `SMTP_PASSWORD`, and
  optionally `AUTH_BOOTSTRAP_EMAIL` / `AUTH_BOOTSTRAP_PASSWORD`.

First install:

```bash
git clone https://github.com/Agroprosperis/sestelemtry.git ~/sestelemtry
sudo install -d /etc/sestelemetry/registers
sudo cp ~/sestelemtry/config.docker.yaml /etc/sestelemetry/config.yaml
sudo cp -r ~/sestelemtry/registers/. /etc/sestelemetry/registers/
# Must exist as a file: Docker mounts a directory in place of a missing one.
sudo cp ~/sestelemtry/fusionsolar.example.yaml /etc/sestelemetry/fusionsolar.yaml
sudo cp ~/sestelemtry/deploy/sestelemetry.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now sestelemetry
```

Update (roll back the same way with `git checkout <commit>`):

```bash
cd ~/sestelemtry && git pull
sudo systemctl reload sestelemetry   # rebuilds and recreates what changed
```

Check:

```bash
systemctl status sestelemetry
docker compose -f ~/sestelemtry/deploy/docker-compose.yml ps
curl -fsS http://localhost:8080/healthz
```

Containers restart after a failure (`restart: unless-stopped`). TimescaleDB
data lives in the Docker volume `sestelemetry_timescaledb_data` and survives
rebuilds.

