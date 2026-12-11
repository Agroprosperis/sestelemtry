# Agents

Read before any work on this repository:

1. [`docs/agent-handoff.md`](docs/agent-handoff.md) — the user's standing
   rules, hosts, what is deployed, the work in progress and the know-how of
   past sessions.
2. [`.cursor/rules/deploy-cloud-and-iot2050.mdc`](.cursor/rules/deploy-cloud-and-iot2050.mdc)
   — how the cloud and the IoT2050 are updated, with the guarded scripts.
3. [`.cursor/rules/elevator-start-dates.mdc`](.cursor/rules/elevator-start-dates.mdc)
   — per-site data start dates.

Hard rules, in short:

- Answer the user in Ukrainian, briefly.
- Never turn SmartLogger writing on and never set the PIN; never touch the
  IoT2050 without the user's explicit approval while writing is on; update
  it only on the grid, by the guarded script.
- The spec (`Agroprosperis/ems-spec`) is not edited here; remarks go to
  `docs/spec-remarks/`.
- Never commit `sestelemetry-report-november-2026.pdf`.
- Local migrations: `supabase migration up`, not `supabase db push`.
