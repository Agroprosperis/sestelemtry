// Feature-local API client for the «Керування» mode (mirrors
// internal/api/edge_fleet_handlers.go, the sites / settings / journal
// endpoints in internal/api/edge_plan_handlers.go and the republish
// endpoint in edge_planner.go). The desk has its own client in
// ../dispatch/dispatchClient.ts.

import { apiFetch, buildURL, withBase } from '../api'

export type EdgeHeartbeatInfo = {
  online: boolean
  updated_at?: string
  age_seconds?: number
  edge_id?: string
  status?: string
  buffer_pending: number
  last_sl_poll_ok?: string
  firmware?: string
}

export type ManifestPlanInterval = {
  ts: string
  ess_kw: number
  soc_target_pct?: number
  action?: string
  rdn_uah_per_kwh?: number
}

// One confirmed desk block the edge executes every second.
export type ManifestManualCommand = {
  command_id: string
  type: string
  value?: number
  direction?: string
  from: string
  until: string
}

export type ManifestPayload = {
  schema_version: string
  manifest_id: string
  site_id: string
  issued_at: string
  valid_from: string
  valid_until: string
  manifest_seq?: number
  mode: string
  write_enabled: boolean
  preset: string
  source?: string
  // "dispatch vN": the desk version the manifest was built from.
  note?: string
  limits?: { ess_charge_max_kw?: number; ess_discharge_max_kw?: number }
  grid_limits?: { import_limit_kw?: number; target_import_kw?: number; pv_rated_kw?: number; export_cap_kw?: number }
  soc_policy?: { min_economic_pct?: number; max_economic_pct?: number }
  plan?: { granularity: string; load_source?: string; intervals: ManifestPlanInterval[] | null }
  manual_commands?: ManifestManualCommand[] | null
}

export type EdgeManifestState = 'none' | 'pending' | 'applied' | 'expired'

export type EdgeManifestStatus = {
  state: EdgeManifestState
  manifest_id?: string
  issued_at?: string
  valid_until?: string
  applied_at?: string
  payload?: ManifestPayload
}

export type EdgeDecisionRecord = {
  site_id: string
  ts: string
  mode: string
  preset: string
  state_machine: string
  plan_source: string
  inputs?: {
    soc_percent?: number
    pv_power_kw?: number
    ess_power_kw?: number
    grid_power_kw?: number
    load_power_kw?: number
    p_bess_plan_kw?: number
    data_quality?: string
  }
  outputs?: {
    p_bess_virtual_kw?: number
    p_pv_limit_virtual_kw?: number
    would_write_40381?: number
    would_write_40378?: number
    clamps?: string[]
  }
  reason_code?: string
  rationale?: string
}

export type EdgeDecisionStatus = {
  at: string
  age_seconds: number
  record: EdgeDecisionRecord
}

export type EdgeEventInfo = {
  time: string
  severity: string
  code: string
  message: string
  context?: Record<string, unknown>
}

// --- Diagnostics snapshot (ems_edge_shadow_diagnostics.md §8.3),
// relayed verbatim from the edge heartbeat. Absent on old edge builds.

export type HealthCheck = {
  id: string
  ok: boolean
  severity: 'ok' | 'info' | 'warning' | 'alarm'
  label: string
  expected: string
  actual: string
  detail?: string
}

export type BessHealth = {
  class: string
  class_label: string
  soc_percent: number | null
  soh_percent: number | null
  soe_percent: number | null
  soc_min_pct: number
  soc_max_pct: number
  p_kw: number | null
  q_kvar: number | null
  p_plan_kw: number | null
  p_shadow_kw: number | null
  clamps: string[]
  charge_max_kw: number | null
  discharge_max_kw: number | null
  chargeable_kwh: number | null
  dischargeable_kwh: number | null
  rated_kw: number | null
  rated_kwh: number | null
  passport_kw: number | null
  passport_kwh: number | null
  passport_ess_count: number | null
  n_ess: number | null
  n_pcs: number | null
  pcs_in_operation: number | null
  pcs_shutdown: number | null
  pcs_label: string
  charged_kwh: number | null
  discharged_kwh: number | null
  poll_ok: boolean
  poll_error: string | null
  ts: string
}

export type InverterHealth = {
  device_address: number
  register_base: number
  label?: string
  class: string
  status_raw?: string
  status_label: string
  p_kw: number | null
  q_kvar: number | null
  p_dc_kw: number | null
  i_dc_a: number | null
  pf: number | null
  insulation_mohm: number | null
  temp_c: number | null
  major_fault?: string
  minor_fault?: string
  warning?: string
  /** Розшифровки з канону ems-spec (huawei inverter_alarm_decode). */
  status_label_uk?: string
  major_label_uk?: string
  minor_label_uk?: string
  warning_label_uk?: string
  poll_ok: boolean
  poll_error: string | null
  ts: string
}

/** One SmartLogger register the IoT2050 wrote, with its readback. */
export type EdgeWriteRegister = {
  register: string
  host: string
  at: string
  kw: number
  raw: number
  readback_kw?: number
  ok: boolean
  error?: string
}

/** One start/stop button on the device console and its two-stage feedback. */
export type EdgeWriteCommand = {
  id: string
  label: string
  register: number
  host: string
  by: string
  sent_at: string
  answer: 'pending' | 'accepted' | 'refused' | 'no_response' | 'not_sent'
  exception?: number
  error?: string
  state: 'waiting' | 'confirmed' | 'not_confirmed' | 'failed'
  done_at?: string
  live?: Record<string, number>
  note?: string
}

/** One action now: open, or closed with why (offgrid §4.3). */
export type EdgeAvail = { ok: boolean; reason?: string }

/** What the cloud's commands and the console's buttons may do now. */
export type EdgeActions = {
  restriction?: string
  /** Why the cabinet switch's start waits, and what to do (offgrid §4.3 rule 8). */
  auto_note?: string
  power: EdgeAvail
  plan: EdgeAvail
  manual: Record<string, EdgeAvail>
  buttons: Record<string, EdgeAvail>
}

export type SupplyMode = 'grid' | 'generator' | 'island' | 'blackout' | 'transition' | 'unknown'

/** The status line from the IoT2050's own read of Encombi (offgrid §4.3). */
export type EdgeSupply = {
  mode: SupplyMode
  mode_label: string
  mode_since: string
  switch: 'pq' | 'off' | 'vsg' | 'unknown'
  switch_label: string
  ess_mode: string
  ess_mode_label: string
  controller: 'ems' | 'encombi' | 'none'
  controller_label: string
  restriction?: string
  di_bits?: number
  inputs?: Record<string, boolean>
  gen_power_kw?: number
  gen_load_pct?: number
  gen_min_pct: number
  gen_best_pct: [number, number]
  bus_voltage_v?: number
  soc_percent?: number
  soc_floor_pct: number
  load_kw?: number
  autonomy_min?: number
  actions?: EdgeActions
  island_power_max_kw?: number
  /** Island §5.2: the grid is on an incomer while the island runs. */
  warning?: string
  /** Since when an incomer relay has had voltage without a break. */
  incomer_since?: string
  // off_since: when the grid went, as the IoT2050 saw it; switch_auto: the
  // cabinet switch's transitions are on (§4.3 rule 8).
  off_since?: string
  switch_auto?: boolean
  /** The mode before this one, as the IoT2050 saw it. */
  prev_mode?: SupplyMode
  /** §4.5: the check that stopped writing before the grid went. */
  stop_warning?: string
  /** §5.1: «Пуск острова» or its exit under way — the step, how long, 44361 by order Б. */
  island_entry?: {
    step: string
    label: string
    seconds: number
    black_start: boolean
    black_start_status?: number
    black_start_label?: string
    // How long the step usually takes: «зазвичай 2–3 хв» (offgrid §5.1).
    typical?: string
    pcs_mode?: string
    ess_running?: boolean
    bus_voltage_v?: number
  }
  /** Offgrid §5.2: a permission to go down to the deep floor in force now. */
  deep_discharge?: { floor_pct: number; source: 'plan' | 'console'; window?: string; by?: string; label: string }
}

/** The device write flag and what goes into the loggers (cutover §4, §8). */
export type EdgeWriteHealth = {
  enabled: boolean
  writer: 'iot2050' | 'other'
  state:
    | 'off'
    | 'await_start'
    | 'hold'
    | 'run'
    | 'stopped'
    | 'stopping'
    | 'mode_stop'
    | 'gen_run'
    | 'island_start'
    | 'island'
    | 'island_stop'
  reason?: string
  // stopped_at: when the latched stop came (IoT2050 since 03.12.2026).
  stopped_at?: string
  gate: { enabled: boolean; at: string; by: string; reason?: string }
  /** The PIN that turns writing on is set on the device. */
  pin_set?: boolean
  /** «Утримання після пуску УЗЕ», whole minutes — set on the local console. */
  initial_hold_min?: number
  command?: {
    at: string
    state: string
    ess_kw: number
    pv_limit_kw: number
    pv_known: boolean
    reason: string
    clamps?: string[]
  }
  registers?: EdgeWriteRegister[]
  applied_manifest_seq?: number
  equipment?: {
    ess: 'running' | 'stopped' | 'unknown'
    pv: 'running' | 'not_running' | 'unknown'
    ess_started: boolean
    pv_started_by_test: boolean
    pv_refusing: boolean
  }
  commands?: EdgeWriteCommand[]
}

export type EdgeHealth = {
  ts: string
  ok: boolean
  checks: HealthCheck[]
  bess?: BessHealth
  inverters?: InverterHealth[]
  alarms?: { words: string[] }
  write?: EdgeWriteHealth
  /** Absent while the IoT2050 does not read Encombi. */
  supply?: EdgeSupply
}

export type EdgeSiteStatus = {
  site_id: string
  heartbeat: EdgeHeartbeatInfo
  manifest: EdgeManifestStatus
  decision?: EdgeDecisionStatus
  events?: EdgeEventInfo[]
  health?: EdgeHealth
}

export type EdgeFleet = {
  now: string
  sites: EdgeSiteStatus[]
}

export type EdgeSiteSettings = {
  soc_target_pct?: number
  soc_reserve_pct?: number
  auto_charge_max_kw?: number
  auto_discharge_max_kw?: number
  island_charge_max_kw?: number
  island_discharge_max_kw?: number
  grid_import_kw?: number
  grid_target_kw?: number
  pv_rated_kw?: number
  // Passport paragraph of the export cap: self_production = 50 % of
  // grid_import_kw, storage = 100 %; absent = not chosen (export off).
  export_regime?: ExportRegime
  export_pcc_kw?: number
  // Work without the grid (ems_offgrid_advice.md §12); absent = default.
  outage_reserve_apply?: boolean
  island_soc_floor_pct?: number
  outage_reserve_max_pct?: number
  outage_error_margin_pct?: number
  extra_stop_threshold_uah?: number
  generator_min_kw?: number
  generator_target_kw?: number
  generator_rated_kw?: number
  island_power_max_kw?: number
  generator_switch_soc_pct?: number
  // The sun of an outage (ems_planner_offgrid.md §2.7); absent = default.
  pv_outage_lookback_days?: number
  pv_outage_no_fact_share?: number
  pv_after_cleaning_share?: number
  // «Панелі почищено»: until a day of fact after it the sun is a share
  // of the forecast.
  pv_cleaned_at?: string
  // «Auto з відключеннями» (ems_planner_offgrid.md §2.10), with
  // outage_reserve_apply only; absent = the spec's 50 %, 2 h, 10 %, 90 %.
  // The site's grid incomers, 1 or 2 (ems_offgrid_block_ui.md §6);
  // absent = as Encombi's inputs show.
  incomers?: number
  offgrid_auto?: boolean
  offgrid_auto_standing_reserve_pct?: number
  offgrid_auto_wait_cheaper_max_h?: number
  offgrid_auto_wait_cheaper_min_gain_pct?: number
  offgrid_auto_pre_outage_target_pct?: number
  // AUTO's charge with «Без мережі» (ems_planner_offgrid.md §2.10):
  // «у дешевші години» (absent) or «одразу на повну»; the hours added to
  // each outage for its target, 0 absent; the target zone, 2 % absent.
  planner_auto_charge_mode?: 'cheaper_hours' | 'asap'
  planner_outage_extend_hours?: number
  planner_target_deadband_pct?: number
  // «Регулятор обміну з мережею» (ems_mvp_edge_shadow_spec.md §5.4.1);
  // absent = default. The target may be 0.
  pcc_target_kw?: number
  pcc_deadband_kw?: number
  pcc_window_s?: number
  pcc_settle_s?: number
  pcc_gain?: number
  pcc_jump_kw?: number
  pcc_export_fast_kw?: number
}

export type ExportRegime = '' | 'self_production' | 'storage'

// exportCeilingKw mirrors the backend: min(passport ceiling, PCC limit).
export function exportCeilingKw(s: EdgeSiteSettings): number | null {
  const contract = s.grid_import_kw ?? 0
  if (contract <= 0) return null
  let cap: number
  if (s.export_regime === 'self_production') cap = Math.floor(0.5 * contract)
  else if (s.export_regime === 'storage') cap = contract
  else return null
  const pcc = s.export_pcc_kw ?? 0
  return pcc > 0 && pcc < cap ? pcc : cap
}

export type PublishResult = {
  site_id: string
  manifest_id: string
  published: boolean
  intervals: number
  load_source: string
  valid_until: string
  source?: string
}

export type ManifestJournalRow = {
  manifest_id: string
  issued_at: string
  valid_from?: string
  valid_until?: string
  preset: string
  load_source?: string
  intervals: number
  status: 'applied' | 'rejected' | 'pending'
  applied_at?: string
  rejected_at?: string
}

export type ManifestJournal = {
  site_id: string
  manifests: ManifestJournalRow[] | null
  heartbeat_at?: string | null
  heartbeat?: string
}

async function ensureOK(res: Response, what: string): Promise<Response> {
  if (!res.ok) {
    const body = await res.text().catch(() => '')
    throw new Error(`${what}: ${res.status}${body ? ` — ${body.trim()}` : ''}`)
  }
  return res
}

export async function fetchEdgeStatus(
  siteID: string,
  events = 30,
  signal?: AbortSignal,
): Promise<EdgeSiteStatus> {
  const res = await ensureOK(
    await apiFetch(buildURL('/api/v1/edge/status', { site_id: siteID, events: String(events) }), {
      signal,
    }),
    'edge status',
  )
  return (await res.json()) as EdgeSiteStatus
}

export async function fetchEdgeFleet(signal?: AbortSignal): Promise<EdgeFleet> {
  const res = await ensureOK(await apiFetch(withBase('/api/v1/edge/fleet'), { signal }), 'edge fleet')
  return (await res.json()) as EdgeFleet
}

export async function fetchEdgeSettings(
  siteID: string,
  signal?: AbortSignal,
): Promise<{ saved: boolean; settings: EdgeSiteSettings }> {
  const res = await ensureOK(
    await apiFetch(buildURL('/api/v1/edge/settings', { site_id: siteID }), { signal }),
    'edge settings',
  )
  return (await res.json()) as { saved: boolean; settings: EdgeSiteSettings }
}

export async function saveEdgeSettings(
  siteID: string,
  settings: EdgeSiteSettings,
): Promise<void> {
  await ensureOK(
    await apiFetch(buildURL('/api/v1/edge/settings', { site_id: siteID }), {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(settings),
    }),
    'save edge settings',
  )
}

export async function fetchEdgeSites(signal?: AbortSignal): Promise<string[]> {
  const res = await ensureOK(await apiFetch(withBase('/api/v1/edge/sites'), { signal }), 'edge sites')
  const body = (await res.json()) as { sites: string[] | null }
  return body.sites ?? []
}

// forensicsURL is the one-file export of a site's readings, decisions
// and events second by second (ems_blackbox_offline_buffer.md §9.1);
// from and to are local «2006-01-02T15:04» in tz.
export function forensicsURL(siteID: string, from: string, to: string, tz = 'Europe/Kyiv'): string {
  return buildURL('/api/v1/edge/forensics', { site_id: siteID, from, to, tz })
}

export async function fetchManifestJournal(siteID: string, signal?: AbortSignal): Promise<ManifestJournal> {
  const res = await ensureOK(
    await apiFetch(buildURL('/api/v1/edge/manifests', { site_id: siteID, limit: '20' }), { signal }),
    'manifest journal',
  )
  return (await res.json()) as ManifestJournal
}

// publishAutoManifest republishes the applied desk plan right away
// (POST /api/v1/edge/manifest/publish), e.g. after «Обмеження» changed.
export async function publishAutoManifest(siteID: string): Promise<PublishResult> {
  const res = await ensureOK(
    await apiFetch(buildURL('/api/v1/edge/manifest/publish', { site_id: siteID }), {
      method: 'POST',
    }),
    'publish manifest',
  )
  return (await res.json()) as PublishResult
}

/** One power mode the IoT2050 held, to the minute (ems_plan_block_client.md §15.3). */
export type SupplyModeSpan = { from: string; to: string; mode: string }

export async function fetchSupplyModes(siteID: string, from: Date, to: Date, signal?: AbortSignal): Promise<SupplyModeSpan[]> {
  const res = await ensureOK(
    await apiFetch(buildURL('/api/v1/edge/supply-modes', { site_id: siteID, from: from.toISOString(), to: to.toISOString() }), { signal }),
    'supply modes',
  )
  return (await res.json()) as SupplyModeSpan[]
}
