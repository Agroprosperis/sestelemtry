# Dashboard and ops notes (session of 19.11 – 11.12.2026)

What the e-svitlo session learned beyond `docs/outages-esvitlo.md`: the
shared-generator day summary, the live flow diagram, the raw export cap, the
economics «i» formulas, the ЖЕ outage of 20.11, how prod was inspected, and
tooling lessons. General rules (language, PR flow, worktrees, deploy) are in
`AGENTS.md` / `.cursor/rules/deploy-cloud-and-iot2050.mdc`; this file only adds
what they do not say. No secrets here.

## 1. Day summary of a site with a shared generator (Т1 / Т2 Дубовʼязівський)

`de` (Т2) and `de1` (Т1) read **one generator meter**. The economics count a
shared generator once, on the group's day `de-all` (`economics.Groups`,
`SharedGenerator: true`), so a site's own `gen_to_load_kwh` / `gen_to_ess_kwh`
are 0 and `Accounted` is false (`sharedGenerator` in
`internal/economics/generator.go`). The card «Підсумок за день» used to show
«—» there plus a note that the split «will be seen once the hours are counted
in the economics», which never happens for these sites; both sites also showed
the same 900 kWh.

Now `flows.gen.shared` is added by `attachSharedGen`
(`internal/api/energyflow.go`, deferred from `maybeAttachEnergyFlow`): the
group's split over the same civil days from `EnergyFlowDailyTotals(group id)`
(`economics.SharedGeneratorGroup`), with `days_covered` / `days_expected`.
`DailySummaryNarrative` then shows «На живлення приладів елеватора» / «На заряд
УЗЕ елеватора» and a note that the generator is shared; until the group day is
counted it shows «—» and says the split will come then. The site's own
`gen_to_*` stay 0. Real figures, 30.11.2026: generator 899.8 kWh = 800.4 to
the load + 99.5 to the batteries of the whole elevator; fuel 22 270 ₴ (`per_kwh`).

Supply modes (`web/src/dashboard/transforms/supply.ts`, generator handoff
§4.1) come from the Encombi: `grid_breakers_on_bits`, `gen_breakers_on_bits`,
`active_gen_power_kw` (> 5 kW = running), `gen_bus_voltage_a_v` (> 180 V = live
bus) → `grid | generator | island | blackout | transition | unknown`;
`isOffgrid` = generator, island, blackout. Every real site reports these.

## 2. Live flow diagram («Перетік потужності зараз», `EnergyFlowLive.tsx`)

The SVG layer is `viewBox 0 0 1000 500` with `preserveAspectRatio="none"`, so
it stretches with the stage (wide 5:2, compact 6:5, compact+generator 1:1).

- **Direction arrows**: an HTML `<span class="energy-flow-live-arrow">` at the
  middle of each *active* edge (`edgeMidpoint` of the cubic), pointing where the
  energy goes (the path is already built in the flow's direction: `d` or
  `dReverse`). HTML, not SVG, because the stretched SVG would skew an arrow;
  rotated by `arrowDegrees(dx, dy, stageRatio)`.
- **Lines start on the cards**: the static paths leave from fixed offsets
  (28 % / 72 %) while the cards' height follows their content, which left a gap
  on the compact diagram and a 56 px float on the wide one. `useStageLayout`
  measures the stage, the four cards and the hub with a `ResizeObserver`;
  `measuredShape` starts a corner edge from the card's side at mid height when
  there are ≥ `SIDE_LINK_MIN_PX` (40) before the hub (wide), else from its
  bottom (upper cards) or top (lower cards) edge with vertical tangents
  (compact, narrow). Without `ResizeObserver` (jsdom) the static `EDGE_SHAPES`
  stand; tests fake `ResizeObserver` and `getBoundingClientRect`
  (`EnergyFlowLive.test.tsx`). The generator edge is unchanged (its card covers
  the start of the line).

## 3. Raw export

`/api/v1/samples` takes at most `maxSamplesMetricKeys` = **32** keys
(`internal/api/handlers.go`; was 20); `RAW_SAMPLES_MAX_METRIC_KEYS` in
`web/src/dashboard/customExport.ts` mirrors it. With every group ticked the
dialog asks for 22 (energy 6, flows 4, SOC 1, power 4, generator 6, device
clock 1) — the generator group is what pushed it past 20 («samples zip request
failed: 400 at most 20 metric_keys are allowed»). A test keeps all groups within
the cap; raise both numbers together.

## 4. Economics «i» formulas

Beside each figure on the economics pages an «i» opens how it is computed: what
it means, the rule in words and the same rule with the visible period's own
numbers, line by line (`Formula` in `web/src/economics/formula.ts`, shown by
`components/FormulaTip.tsx`, portaled to `<body>`; opens on hover, click and
keyboard). Builders per page: `components/dayFormulas.ts`,
`components/tableFormulas.ts`, `monthly/{periodFormulas,financeFormulas,reserveFormulas}.ts`
with shared helpers in `monthly/formulaKit.ts`, `payback/paybackFormulas.ts`,
`portfolio/portfolioFormulas.ts`. Values are formatted exactly as the page
shows them (`useMoney` for currency). Five places where a displayed figure did
not match its formula were found and fixed in the same series (commits
`9269b01`, `1e0d4fe` and the ones around them). Wording rule from the owner
(`c79a1b0`): plain Ukrainian — no «оптимум», «таймінг», «диспетчинг».

## 5. ЖЕ, 20.11.2026: «IOT2050 offline»

The chip «IOT2050 offline» appears when the last edge heartbeat is older than
`edgeOnlineThreshold` = 180 s (`internal/api/edge_fleet_handlers.go`). On
20.11 ЖЕ's grid was off in the afternoon (planned 14–18; the query window
only began at 14:37) and came back at 18:04, went off again at 19:15 (not in
the schedule), the battery carried ~18 kW at SOC 77.7 %, and at
**20:28:56 everything at the site went silent at once**: both SmartLoggers
(10.28.40.101/.102) and the IOT2050 (10.28.40.88) stopped answering from the VM
(collector: `modbus_dial … i/o timeout`), 73 minutes after the grid was lost.
Other sites were fine. Working hypothesis (not confirmed): the site's
router/switch sat on its own UPS that ran out; the edge software was not at
fault (it had sent heartbeats for 50 min after the console update at 19:40).
Method: breaker transitions from `grid_breakers_on_bits`, last samples,
`edge_heartbeats.updated_at`, collector logs, ping from the VM.

Edge facts: only ЖЕ has an edge device (site `ze`; its shadow metrics are under
the org id `ze-edge`); the local console (port 8081) needs the HTTP Basic login
set with `ems-edge -set-console-password` (see `docs/runbooks/edge_deploy.md`);
every restart turns writing off.

## 6. Reading prod (read-only)

Hosts and approvals: the deploy rule. Pattern that worked:

```bash
ssh itspec@10.201.50.10 'docker exec -i -e PGOPTIONS="-c default_transaction_read_only=on" deploy-timescaledb-1 psql -U postgres -d telemetry' <<'SQL'
-- last sample per org, last 2 h
select organization_id, max(time) from telemetry_samples where time > now() - interval '2 hours' group by 1 order by 1;
-- grid breaker transitions of a site (Kyiv time)
with s as (select time, value, lag(value) over (order by time) prev from telemetry_samples
           where organization_id = 'ze' and metric_key = 'grid_breakers_on_bits' and time > now() - interval '6 hours')
select to_char(time at time zone 'Europe/Kyiv', 'HH24:MI:SS'), prev, value from s where prev is distinct from value order by time;
-- generator split of a day (group row de-all, sites de / de1)
select organization_id, is_final, round(gen_kwh::numeric,1) gen, round(gen_to_load_kwh::numeric,1) to_load,
       round(gen_to_ess_kwh::numeric,1) to_ess, round(gen_fuel_cost_uah::numeric,0) fuel_uah, gen_fuel_method
  from economics_daily where organization_id in ('de','de1','de-all') and day = '2026-11-30' order by 1;
SQL
```

Tables: `telemetry_samples(time, organization_id, metric_key, value, labels)`;
`economics_daily` (per org and day, with `gen_*`, `is_final`, `computed_at`);
`edge_heartbeats(site_id, edge_id, status, buffer_pending, last_sl_poll_ok,
firmware_version, updated_at, health jsonb)`. Org ids: `ab de de1 ke pde pe sm
ze`, the group `de-all` (economics only), `ze-edge`, `demo-org`. Collector logs:
`docker compose -f deploy/docker-compose.yml logs --since 15m collector`.
The web bundle on the VM: `docker compose … exec -T web sh -c 'grep -rl <string> /usr/share/nginx/html/assets'`
shows whether a deploy carried a change.

## 7. Tooling lessons

- **Auto-review**: pushes to `main`, `gh pr merge`, remote deploys and some SSH
  are blocked on the first try; retry the *same* command with
  `request_smart_mode_approval` and the exact block text. Recursive deletes are
  blocked too: remove exact files (`rm -f`, `rmdir`, `unlink` for a symlink).
- **Shared checkout**: other sessions switch its branch between your turns
  (`git status -sb` before every commit; add files by path, never `git add -A`).
  Several times in this session branches were created in the shared checkout
  with `git switch -c`, which is what the other notes forbid; use
  `git worktree add ../sestelemetry-<topic>-wt -b <branch> origin/main`.
  A worktree needs its own `web/node_modules`: a symlink to another checkout's
  can be stale (`@fontsource/inter` was added) — `unlink` it and `npm ci`.
- **Web checks**: `npx tsc -b` (the project uses references; `tsc -p .` checks
  nothing), `npm run lint`, `npx vitest run`, `npm run build`. `tsconfig` has
  `erasableSyntaxOnly` (no constructor parameter properties); eslint
  `react-hooks` forbids a synchronous `setState` in an effect — set state from
  observer/async callbacks or `queueMicrotask`.
- **Looking at a chart**: a throwaway `web/<x>-preview.html` +
  `web/src/<x>Preview.tsx` rendering the component with made-up props,
  `npx vite --port 5199`, then
  `"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" --headless=new --force-dark-mode --hide-scrollbars --virtual-time-budget=8000 --window-size=1100,900 --screenshot=out.png http://localhost:5199/<x>-preview.html`
  (`--force-device-scale-factor=2` + `sips -c H W --cropOffset Y X` to zoom).
  Remove the files and stop vite afterwards. jsdom has no layout: measuring
  code is tested with a faked `ResizeObserver` / `getBoundingClientRect`.
- **Recharts 3.8**: `ReferenceArea` renders nothing without a resolvable y
  scale; for overlays use `usePlotArea` / `useXAxisScale` inside the chart.
- **Deploying**: on the VM `sudo systemctl reload` asks for a password; reload
  is `docker compose up -d --build`. The deploy rule says to rebuild only what
  changed (`build web api`, `up -d --no-deps web api`) and check the config
  checksums; in this session the whole stack was brought up a few times, which
  restarts the collector too — follow the rule. After a deploy: `/healthz` of
  the api, container uptimes, a grep of the new string in the web assets.
- **CI wait**: `gh pr view N --json statusCheckRollup` until both checks
  (`go`, `web`) conclude, then merge; the rule says `--squash --delete-branch`.

## 8. Left behind

- Worktree `../sestelemetry-flow-wt` (branch `flow-diagram-gaps`, merged) and
  this docs worktree can be removed with `git worktree remove`.
- The owner's `sestelemetry-report-november-2026.pdf` stays untracked: never
  commit it.
- Open threads: АБ's own e-svitlo login; a possible «queue» fallback for
  schedules (see `docs/outages-esvitlo.md` §9); the unconfirmed ЖЕ network/UPS
  cause of 20.11.
