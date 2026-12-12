# Agent handoff — state, rules and know-how (11.12.2026)

What an AI agent working on this repository must know that the code does
not say. Written at the end of a long chat (09–11.12.2026) for the next
agent or harness. Keep it current: change the «State» section when work
lands, the rest when a rule or a procedure changes.

## 1. The user's standing rules

- Answer in Ukrainian, briefly. No step-by-step story of what was done
  unless asked: the result, the key decisions, what is needed next.
- **Never turn SmartLogger writing on and never set the PIN.** Only a person
  does it, on the IoT2050's local console.
- **Never touch the IoT2050 without the user's explicit approval while
  writing is on** (it is on at ЖЕ — the controller is in industrial
  operation since 09.12.2026). Update it only on the grid.
- The cloud (web, api) the agent updates by itself; small web-only tasks
  need no permission. Planner or advice changes that move live control:
  replay on history first and ask before deploying.
- The spec (`Agroprosperis/ems-spec`) is never edited from here. Remarks and
  deviations go to `docs/spec-remarks/` in this repository.
- Never commit `sestelemetry-report-november-2026.pdf`. No temp build dirs
  in the repo. Clean `/tmp` on the IoT2050 by literal paths only.
- Local Supabase: `supabase migration up`, never `supabase db push`.
- Production configs are checksum-guarded (section 3).

## 2. Hosts and how to update them

The full procedure, with the scripts, is in
[`.cursor/rules/deploy-cloud-and-iot2050.mdc`](../.cursor/rules/deploy-cloud-and-iot2050.mdc).
Short version:

| What | Where |
| --- | --- |
| Cloud | `itspec@10.201.50.10`, repo `/home/itspec/sestelemtry` (sic), `deploy/docker-compose.yml`, containers `deploy-web-1`, `deploy-api-1`, `deploy-timescaledb-1` (db `telemetry`, user `postgres`) |
| IoT2050 ЖЕ | `root@10.28.40.88`, `/opt/ems-edge/ems-edge` (+`.prev`), `/etc/ems-edge/config.yaml`, `/var/lib/ems-edge/write_gate.json`, unit `ems-edge` (runs as user `ems-edge`) |
| SmartLoggers ЖЕ | 10.28.40.101 (PV), 10.28.40.102 (ESS); Encombi 10.28.40.103 |

- Both hosts are reachable only over the user's VPN. «Operation timed out»
  on SSH = VPN off: stop and ask, do not retry in a loop.
- Cloud deploy: PR → CI green → squash-merge → on the cloud `git pull
  --ff-only`, `docker compose build -q <svc>`, `up -d --no-deps <svc>`, check
  the 4 prod configs' sha256 unchanged, `https://localhost/ -k` = 200,
  `http://localhost:8080/healthz` = 200 (can 404 for a few seconds at start).
- New tables are created by `storage.Init*Schema` at api start, mirrored in
  `migrations/NNN_*.sql` (latest: 033 `telegram`; 031 `user_view_prefs`, 032
  `dispatch_plan_defaults`).
- In shell over SSH, `$$` inside double quotes expands to a PID — quote SQL
  literals with `'"'"'…'"'"'`.

## 3. Checksums and versions in force

- IoT2050 config `/etc/ems-edge/config.yaml`: sha256 prefix
  `9aca1cd8ba45d102` (since 09.12, rule 8 added; backup
  `config.yaml.bak-20261209` = old `e4aabb10ddb8922a`).
- IoT2050 runs **`ecaac86`**. Built and waiting: `dist/ems-edge_60592bb_linux_arm64.tar.gz`
  (planned update with write resume, PR #213). `dist/ems-edge_fa5d3fb_…` is
  not to be deployed (conflicts with offgrid spec §4.3 п.1).
- Cloud: main at the time of writing ≥ `d579071` + #213 (edge only).
- ЖЕ latest plan version v50 (andrey@itspec.ua, 09.12) carries standing
  reserve 30 % and minimum at an outage's start 80 % explicitly. Site plan
  defaults (§15.2) are not saved yet.

## 4. The IoT2050: write gate, restarts and the planned update

- `WriteGate` (`internal/edge/writegate.go`) always comes up off after a
  restart (`WRITE_OFF_AFTER_RESTART`); only a person turns it on with the
  PIN and the site code.
- Rule `ecaac86` (#200): for 2 h after a restart that took writing off, the
  precondition «УЗЕ зупинена» is not asked — writing may come back on the
  running battery. #201 (fa5d3fb) then takes it as started: hold at 0, then
  the plan.
- **Planned update (#213, `internal/edge/update.go`)**: `POST
  http://127.0.0.1:8081/api/update/prepare {"to":"<sha>"}` (loopback only,
  no login) — on the grid with the switch in PQ, nothing under way, the
  battery goes to 0 kW running and `/var/lib/ems-edge/update_marker.json`
  is left. After the start, a marker ≤ 5 min, the mode settled (≥ 5 s, fresh
  Encombi, not settling), grid + PQ, battery running and all write
  preconditions met → writing back by itself, the battery taken as started
  (hold `initial_hold`, then the plan). Events `UPDATE_PREPARED`,
  `UPDATE_REFUSED`, `WRITE_RESUMED_AFTER_UPDATE`, `WRITE_RESUME_SKIPPED`.
  No marker / stale / conditions not met → writing stays off, a person.
- **The first update from `ecaac86` is a bridge**: the old binary has no
  `/api/update/prepare`, so the deploy script writes the marker itself
  (owner `ems-edge`, 0600) after checking the cloud heartbeat
  `grid|pq|true` and no outage in the schedule now or within 15 min. The
  battery keeps the last plan setpoint for the ~15–20 s of the restart
  (agreed with the user: «робимо як є»). From then on use
  `/api/update/prepare` before every restart.
- Bridge script (run only with the user's «оновлюй IoT», on the grid):

```bash
sha=60592bb
hb=$(ssh itspec@10.201.50.10 "docker exec deploy-timescaledb-1 psql -U postgres -d telemetry -At -c \"select health->'supply'->>'mode', health->'supply'->>'switch', health->'write'->>'enabled' from edge_heartbeats where site_id='ze'\"")
out=$(ssh itspec@10.201.50.10 "docker exec deploy-timescaledb-1 psql -U postgres -d telemetry -At -c \"select count(*) from outage_intervals where organization_id='ze' and start_at < now() + interval '15 minutes' and end_at > now()\"")
[ "$hb" = "grid|pq|true" ] && [ "$out" = "0" ] || exit 1
scp dist/ems-edge_${sha}_linux_arm64.tar.gz root@10.28.40.88:/tmp/ems-edge_new.tar.gz
ssh root@10.28.40.88 "NEW=$sha bash -s" <<'EOF'
set -euo pipefail
trap 'rm -rf /tmp/edge-upd /tmp/ems-edge_new.tar.gz' EXIT
/opt/ems-edge/ems-edge -version 2>&1 | grep -q ecaac86
sha256sum /etc/ems-edge/config.yaml | cut -c1-16 | grep -qx 9aca1cd8ba45d102
grep -q '"enabled": *true' /var/lib/ems-edge/write_gate.json
grep -E '^\s*initial_hold:' /etc/ems-edge/config.yaml || echo 'initial_hold not set (15m)'
mkdir -p /tmp/edge-upd && tar -xzf /tmp/ems-edge_new.tar.gz -C /tmp/edge-upd ./ems-edge ./huawei_smartlogger.yaml
/tmp/edge-upd/ems-edge -version 2>&1 | grep -q "$NEW"
cmp -s /etc/ems-edge/huawei_smartlogger.yaml /tmp/edge-upd/huawei_smartlogger.yaml
cp -p /opt/ems-edge/ems-edge /opt/ems-edge/ems-edge.prev
install -m 0755 /tmp/edge-upd/ems-edge /opt/ems-edge/ems-edge
printf '{"at":"%s","version":"ecaac86","to":"%s","write_enabled":true,"ess_started":true,"by":"deploy-script"}' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$NEW" > /var/lib/ems-edge/update_marker.json
chown ems-edge:ems-edge /var/lib/ems-edge/update_marker.json; chmod 0600 /var/lib/ems-edge/update_marker.json
t0=$(date '+%Y-%m-%d %H:%M:%S'); systemctl restart ems-edge; sleep 15
if ! systemctl is-active -q ems-edge || journalctl -u ems-edge --since "$t0" --no-pager | grep -qE '"level":"ERROR"|panic'; then
  install -m 0755 /opt/ems-edge/ems-edge.prev /opt/ems-edge/ems-edge; systemctl restart ems-edge; exit 1
fi
for i in $(seq 1 30); do grep -q '"enabled": *true' /var/lib/ems-edge/write_gate.json && break; sleep 3; done
cat /var/lib/ems-edge/write_gate.json; /opt/ems-edge/ems-edge -version; echo DEPLOY_OK
EOF
```

  11.12 it was tried three times and stopped by its own checks each time
  (an outage in progress, the VPN off, an island). ЖЕ outages that day:
  10–12, 14–18, 22–24; the update windows are ≥ 15 min away from them.

- Before an IoT2050 release: `make -s edge-mutation` (all 329 killed;
  `ARGS="-only IDs -update"` records new mutants), `scripts/edge_replay/compare.sh
  origin/main WORKTREE ~/.cache/sestelemetry/edge-replay/ze-2026-11-30.csv <manifests>`
  (decisions byte-identical unless intended), `TestCoreLoopStateStaysInTheCoreLoop`,
  `TestServiceTimeComesFromItsClock` (no `time.Now()` in decisions; use `s.now()`).
  A mutant's `Old` text must stay unique in `internal/edge`.
- Build only from a clean tree: `git archive origin/main | tar -x -C
  /tmp/edge-clean-build --exclude='.cursor'`, `make -s edge-package
  EDGE_VERSION=<sha>`, copy to `dist/`, remove the build dir.

## 5. Facts learned on site

- 30.11 forensics (ЖЕ): the IoT2050 wrote 40378 = 0, read back 220, logger
  answered `PV_WRITE_REFUSED` exception 4 «СЕС не в роботі» → variant B of
  offgrid §4.7 (on every loss of voltage the IoT2050 stops the PV with 40196
  and restarts it itself). Saved in
  `~/.cache/sestelemetry/forensics/ze-2026-11-30T1510-1520-*.jsonl`.
- ЖЕ: `planner_load_estimate: true`, `offgrid_auto` removed.
- Every site in the cloud config polls an Encombi (pe, ze, ab,
  ke, pde, de, de1, sm). СМ (sm) 10–11.12: Encombi shows the generator
  never on; 10.12 22:03–23:54 no data at all from the site (link lost) —
  if the generator ran then, it was not seen.
- Restarting the IoT2050 in an island happened once (09.12) — the scripts now
  refuse anything but `grid|pq`.

## 6. Tooling nuances of this harness (Cursor)

- Approval cards for merges and prod commands often hang after the action
  already ran. When interrupted, check the real state (`gh pr view N --json
  state,mergeCommit`, `git log -1` on the cloud, `docker ps` uptime) before
  re-running. A merge without the card (`gh pr merge N --squash
  --delete-branch`) usually works.
- Web checks: `npx tsc -b`, `npm run -s lint` (react-hooks: no refs in
  render, no setState in effects; fast-refresh: a `.tsx` exports components
  only — helpers go to `.ts`), `npx vitest run`, `npm run -s build`. Never
  run prettier on whole files.
- Go: `gofmt -l` only on files you touched (some files are unformatted on
  main); adding struct fields can re-align a whole block — put new fields
  in their own group.
- `ChatDrawer.test.tsx` is flaky under the full suite; passes alone.

## 7. Spec 10.12 plan and its state

Spec clone: `git clone https://github.com/Agroprosperis/ems-spec`. Plan agreed
with the user: cloud first, IoT2050 after; rules 50/90 wait for rule 3 (done);
the override button with a separate «адміністратор» login on the console.

| Stage | What | State |
| --- | --- | --- |
| 0 | 30.11 log, #202 operator desk, ЖЕ all-day estimate | done |
| 1а | desk texts §14.10 п.110–114, 117–119, «вистачить на …» §14.12, day once §15.5 | done, #203 |
| 1б | island with grid on an incomer counted by the plan §14.13 | done, #206 |
| 1в | planner rule 3 per outage, `planner.auto_charge_mode`, `outage_extend_hours`, `target_deadband_pct` 2 % | done, #207 (settings via API only — no UI yet) |
| 1г | plan chart §15.1 (#209), mode strip §15.3 (#210), limits as site settings §15.2 (#212) | done |
| 2 | IoT2050 release 1 | **in progress**: planned update #213 built, not deployed. Left: take over a running battery with the first setpoint = 40392 and no hold (replaces #201); `initial_hold` as a console setting 1–15 min (ЖЕ 1 min); console texts п.115, 120–126; console autonomy line; admin login + «Увімкнути запис попри передумови» (`WRITE_ENABLED_OVERRIDE`); `charge_sun_first` (planner §2.9, needs the edge); the four shortcomings of offgrid §8.3 (09–10.12) |
| 3 | IoT2050: §4.7 п.3 (a person's PV stop holds; «Пуск СЕС» in the island), п.5, PV ceiling 0 until the source is confirmed | pending |
| 4 | IoT2050: §4.7 п.1–2 variant B + web texts п.116, п.47 together | pending |

Also pending: `docs/spec-remarks/` entries for #200/#201 and the 30.11 result
(variant B), questions for the author; UI fields for the three planner
settings on the «Обмеження» tab; after the first planned update, add the
`/api/update/prepare` procedure to the deploy rule.

## 8. PRs of 09–11.12.2026

#197 toasts and hide-able top bar · #198 console fixes · #199 role note ·
#200 restart rule (deployed as `ecaac86`) · #201 running battery taken as
started (`fa5d3fb`, not deployed) · #202 operator desk on the tablet ·
#203 stage 1а · #205 CRM outage reports (another chat) · #206 stage 1б ·
#207 planner rule 3 · #209 chart legend · #210 mode strip · #211 deploy rule ·
#212 site plan defaults · #213 planned update.
