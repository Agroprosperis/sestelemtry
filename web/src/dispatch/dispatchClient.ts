// Feature-local API client for the manual-control desk (mirrors
// internal/api/dispatch_handlers.go and internal/dispatch).

import { apiFetch, apiError, buildURL } from '../api'
import type { OffgridPlan, PvAlarm } from './offgridClient'
import type { LineKey } from './chartSvg'

export type CommandType = 'cover' | 'solar' | 'target' | 'cap' | 'export' | 'fixed' | 'hold' | 'auto'

// ChargePace is when a «target» block charges (ems_manual_control_mvp.md
// §2.4): spread — evenly to the block's end (the default); asap — at once.
export type ChargePace = 'spread' | 'asap'

export type Command = {
  type: CommandType
  value: number
  direction?: 'charge' | 'discharge'
  id?: string
  charge_pace?: ChargePace
}

export type Constraints = {
  reserve_pct: number
  grid_charge: boolean
  ess_sale: boolean
  block_export: boolean
  import_cap_kw: number
  export_cap_kw: number | null
  // The outage rules of AUTO (ems_planner_offgrid.md §2.10) act wherever
  // «Без мережі» is on (the proposal §12 п. 9); the plan carries their two
  // numbers there: the standing reserve for an outage off the schedule,
  // 20 = off, and the charge each outage on the schedule starts with.
  // Absent on a site without «Без мережі».
  standing_reserve_pct?: number
  pre_outage_target_pct?: number
}

export type HourResult = {
  p_kw: number | null
  wanted_kw: number | null
  soc_pct: number | null
  soc_before_pct: number | null
  import_kw: number | null
  export_kw: number | null
  curtailed_kw: number | null
  charge_kw: number
  discharge_kw: number
  reasons: string[]
  unknown: boolean
  // The load the plan used; estimated: the plan had none and the 7-day
  // average stood in (ems_planner_offgrid.md §4).
  load_kw?: number | null
  load_estimated?: boolean
  // An outage on the schedule touches the hour; the load the battery and
  // the sun leave uncovered in it.
  offgrid?: boolean
  unserved_kw?: number
  // The island load's margin on plan errors: discharge for it is no
  // export (ems_planner_offgrid.md §2.3 п. 4).
  margin_kw?: number
  // The sun the hour's balance stands on where it is not the forecast:
  // the cautious one without the grid (ems_planner_offgrid.md §2.7). The
  // battery's power splits by it: the rest of the forecast is no export.
  pv_plan_kw?: number
  // The current hour's part the plan acts in, when less than all of it
  // (ems_planner_offgrid.md §2.6): its energy is the powers × this.
  hours?: number
  // An «asap» target reaches its goal in this hour, at so many hours from
  // the plan's start.
  target_at?: number
}

// outage: the warning covers a whole outage and its text says when
// (ems_planner_offgrid.md §2.3).
export type Issue = {
  hour: number
  text: string
  wanted_kw: number | null
  p_kw: number
  source: 'manual' | 'network'
  blocking: boolean
  outage?: boolean
  // 'load_estimate': the hours on the 7-day average, «Ввести споживання».
  kind?: string
}

export type SimResult = {
  hours: HourResult[]
  issues: Issue[]
  known_hours: number
  end_soc_pct: number | null
  min_soc_pct: number | null
  peak_import_kw: number | null
}

export type SiteInfo = {
  capacity_kwh: number
  charge_kw: number
  discharge_kw: number
  import_kw: number
  import_set: boolean
  soc_min_pct: number
  soc_max_pct: number
  eta: number
  pv_rated_kw: number
  export_regime: string
  export_ceiling_kw: number | null
  // load_max_7d_kw: the most the site took in one hour over the past 7 days,
  // measured — never what someone entered (the proposal §5); null without data.
  load_max_7d_kw?: number | null
}

export type Tariffs = {
  distribution_uah_per_kwh: number
  transmission_uah_per_kwh: number
  supplier_margin_uah_per_kwh: number
  supplier_margin_mode: string
  supplier_margin_pct: number
  other_fees_uah_per_kwh: number
  export_discount: number
  degradation_uah_per_kwh: number
  include_vat: boolean
  vat_rate: number
  roundtrip_efficiency: number
}

export type Fact = {
  pv_kw: number | null
  load_kw: number | null
  grid_kw: number | null
  ess_kw: number | null
  soc_pct: number | null
}

export type PlanHour = {
  ts: string
  load_kw: number
  pv_kw: number
  ess_kw: number
  soc_pct: number
  import_kw: number
  export_kw: number
  curtailed_kw: number
  command?: Command
}

export type DeskHour = {
  ts: string
  offset: number
  rdn_uah_per_kwh: number | null
  buy_uah_per_kwh: number | null
  sell_uah_per_kwh: number | null
  pv_kw: number
  fact?: Fact
  plan?: PlanHour
  // The proposal §5, from the server: the most the site can take in this
  // hour (passport and the hour's PV) and why; the 7-day estimate the plan
  // takes here when nothing is entered (null where it takes none).
  load_max_kw?: number | null
  load_max_kind?: 'grid' | 'island' | 'usual'
  load_estimate_kw?: number | null
}

// deep_discharge: the outages the island may go down to the deep floor in
// (ems_offgrid_island_generator.md §5.2), applied with the plan.
export type DeepWindow = { start: string; end: string }

export type WireModel = {
  loads: (number | null)[]
  commands: (Command | null)[]
  cfg: Constraints
  deep_discharge?: DeepWindow[]
}

export type DeskState = {
  site_id: string
  timezone: string
  now: string
  start_hour: string
  history_hours: number
  future_hours: number
  site: SiteInfo
  tariffs: Tariffs
  start_soc_pct: number
  start_soc_known: boolean
  hours: DeskHour[]
  defaults: Constraints
  // defaults: the site's plan limits (ems_plan_block_client.md §15.2) when
  // defaults_saved, else the computed ones.
  defaults_saved?: boolean
  defaults_by?: string
  defaults_at?: string
  applied: {
    version: number
    confirmed_at: string | null
    confirmed_by: string
    // cfg_overrides: the limits this version set for itself; null for one
    // from before, all of its limits its own.
    cfg_overrides?: string[] | null
    model: WireModel
  }
  result: SimResult
  // The applied plan's commands a changed schedule put into an outage,
  // taken off (ems_planner_offgrid.md §6).
  dropped?: string[]
  // Today's PV forecast is not coming true (ems_pv_underperformance_alarm.md §5).
  pv_alarm?: PvAlarm
}

export type PreviewResponse = {
  start_hour: string
  invalid?: string
  result?: SimResult
  offgrid?: OffgridPlan
}

export type ConfirmResponse = {
  version: number
  publish?: { manifest_id: string; published: boolean; intervals: number }
  invalid?: string
  issues?: Issue[]
  // Went with the applied plan: load an island hour leaves uncovered
  // (ems_planner_offgrid.md §2.2).
  warnings?: Issue[]
  conflict?: boolean
  message?: string
}

export type DayResponse = {
  site_id: string
  timezone: string
  date: string
  site: SiteInfo
  hours: {
    ts: string
    rdn_uah_per_kwh: number | null
    buy_uah_per_kwh: number | null
    sell_uah_per_kwh: number | null
    fact?: Fact
    plan?: PlanHour
  }[]
}

async function ensureOK(res: Response, what: string): Promise<Response> {
  if (!res.ok) throw await apiError(res, what)
  return res
}

export async function fetchDeskState(site: string, signal?: AbortSignal): Promise<DeskState> {
  const res = await ensureOK(await apiFetch(buildURL('/api/v1/dispatch/state', { site_id: site }), { signal }), 'стан пульта')
  return (await res.json()) as DeskState
}

// current_only: the current hour alone over the applied plan
// (ems_planner_offgrid.md §2.8 п. 3).
// loads_try: hours whose load is typed and not saved yet (the proposal §5);
// the server lays them over the last saved load for this preview only.
export type DraftBody = WireModel & {
  start_hour: string
  base_version: number
  current_only?: boolean
  loads_try?: { ts: string; kw: number | null }[]
  // cfg_overrides: the limits the draft sets for this version alone (§15.2).
  cfg_overrides?: string[]
}

export async function previewDraft(site: string, body: DraftBody, signal?: AbortSignal): Promise<PreviewResponse> {
  const res = await ensureOK(
    await apiFetch(buildURL('/api/v1/dispatch/preview', { site_id: site }), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      signal,
    }),
    'розрахунок плану',
  )
  return (await res.json()) as PreviewResponse
}

// confirmDraft answers 422 (shortfalls / invalid input) and 409 (someone
// confirmed another version) with a JSON body the desk shows as is.
export async function confirmDraft(site: string, body: DraftBody): Promise<{ status: number; body: ConfirmResponse }> {
  const res = await apiFetch(buildURL('/api/v1/dispatch/confirm', { site_id: site }), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (res.status === 200 || res.status === 409 || res.status === 422) {
    return { status: res.status, body: (await res.json()) as ConfirmResponse }
  }
  throw await apiError(res, 'підтвердження плану')
}

export async function fetchDeskDay(site: string, date: string, signal?: AbortSignal): Promise<DayResponse> {
  const res = await ensureOK(
    await apiFetch(buildURL('/api/v1/dispatch/day', { site_id: site, date }), { signal }),
    'день',
  )
  return (await res.json()) as DayResponse
}

// The plan chart's lines the user hid on the site, kept in his profile in
// the cloud (ems_plan_block_client.md §15.1 п.5).
export async function fetchPlanView(site: string, signal?: AbortSignal): Promise<LineKey[]> {
  const res = await ensureOK(await apiFetch(buildURL('/api/v1/dispatch/view', { site_id: site }), { signal }), 'вигляд графіка')
  return ((await res.json()) as { hidden?: LineKey[] }).hidden ?? []
}

export async function savePlanView(site: string, hidden: LineKey[]): Promise<void> {
  await ensureOK(
    await apiFetch(buildURL('/api/v1/dispatch/view', { site_id: site }), {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ hidden }),
    }),
    'вигляд графіка',
  )
}

// saveDefaults keeps the site's plan limits; the plan is saved on them as a
// new version and published (§15.2 п.2).
export async function saveDefaults(site: string, cfg: Constraints): Promise<{ status: number; body: ConfirmResponse }> {
  const res = await apiFetch(buildURL('/api/v1/dispatch/defaults', { site_id: site }), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(cfg),
  })
  if (res.status === 200 || res.status === 409 || res.status === 422) {
    return { status: res.status, body: (await res.json()) as ConfirmResponse }
  }
  throw await apiError(res, 'типові обмеження')
}
