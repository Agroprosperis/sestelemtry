// Client of the cloud's work without the grid (internal/api
// offgrid_handlers.go, ems_offgrid_advice.md): hints only.

import { apiFetch, buildURL } from '../api'

export type LoadSource = 'plan' | 'avg7d' | 'none' | 'mixed'

// pv_kw is the sun the hour counts on, PV_обер (ems_planner_offgrid.md §2.7).
export type OutageHourNeed = { ts: string; load_kw: number | null; source: LoadSource; fraction: number; pv_kw?: number }

export type OutageReserve = {
  start: string
  end: string
  kind: string
  hours: OutageHourNeed[]
  source: LoadSource
  error_margin_pct: number
  need_kwh: number | null
  // What the sun covers of need_kwh; target_pct holds the rest.
  sun_kwh?: number
  target_pct: number
  // target_exact_pct: target_pct unrounded, the block rounds it once.
  target_exact_pct?: number
  short: boolean
  runs_out_at?: string
  // The plan's own charge at the outage's start and end, and the load it
  // leaves uncovered (§10.4); absent where the plan does not reach.
  plan_soc_start_pct?: number
  plan_soc_end_pct?: number
  plan_unserved_kwh?: number
  // Under way by the schedule, the grid there in fact
  // (ems_planner_offgrid.md §2.5): the power block's line.
  not_come?: string
  // grid_back: it came and the grid is back — the rest of it is the grid's.
  grid_back?: string
}

export type OffgridSettings = {
  apply: boolean
  island_soc_floor_pct: number
  outage_reserve_max_pct: number
  outage_error_margin_pct: number
  extra_stop_threshold_uah: number
  generator_min_kw: number
  generator_target_kw: number
  generator_rated_kw: number
  island_power_max_kw: number
  generator_switch_soc_pct: number
  // The sun of an outage (ems_planner_offgrid.md §2.7).
  pv_outage_lookback_days?: number
  pv_outage_no_fact_share?: number
  pv_after_cleaning_share?: number
  pv_cleaned_at?: string
  // «Auto з відключеннями» (ems_planner_offgrid.md §2.10).
  auto?: boolean
  // The site's grid incomers for the energy panel; absent = by the inputs.
  incomers?: number
  // gen_breaker_by_power: Encombi does not see the generator's breaker here.
  gen_breaker_by_power?: boolean
}

export type OffgridReserveResponse = {
  site_id: string
  now: string
  timezone: string
  settings: OffgridSettings
  reserves: OutageReserve[]
}

export async function fetchOffgridReserve(site: string, signal?: AbortSignal): Promise<OffgridReserveResponse> {
  const res = await apiFetch(buildURL('/api/v1/offgrid/reserve', { site_id: site }), { signal })
  if (!res.ok) throw new Error('запас під відключення: ' + res.status)
  return (await res.json()) as OffgridReserveResponse
}

export type AdviceVariant = {
  id: 'A' | 'B' | 'C'
  label: string
  feasible: boolean
  // Short with the margin, enough without it (§10.6 п. 4): why says so.
  tight?: boolean
  why?: string
  cost_uah: number | null
  fuel_l: number
  stops: number
  end_soc_pct: number
  switch_at?: string
  notes?: string[]
}

export type Advice = {
  variants: AdviceVariant[]
  recommended?: string
  why?: string
  limit_load_kw?: number
}

export type OffgridAvailable = {
  island_kw: number
  generator_kw: number
  autonomy_now_min?: number
  autonomy_plan_min?: number
  runs_out_at?: string
  start_generator_by?: string
  // In an outage on the schedule: the load the charge lasts to its end
  // at (§10.5 п. 7).
  hold_kw?: number
  hold_until?: string
  capacity_kwh?: number
  // discharge_eta: what of the battery's energy reaches the bus (§13.1 п.39).
  discharge_eta?: number
}

export type OutageAdvice = {
  start: string
  end: string
  kind: string
  final: boolean
  soc_pct: number
  recharge_uah_per_kwh: number
  recharge_estimated: boolean
  advice: Advice
  // Until when the island lasts with the margin and by the load as
  // planned; absent when it lasts (§10.5 п. 3).
  lasts_until?: string
  plain_until?: string
  start_generator_by?: string
  // sun_label: the sun lasts_until is counted with, PV_обер; forecast_until
  // the same with the sun's forecast, absent when that lasts
  // (ems_planner_offgrid.md §2.7).
  sun_label?: string
  forecast_until?: string
  // What the counted sun covers of the load from the start, and what the
  // forecast's would.
  sun_kwh?: number
  forecast_sun_kwh?: number
  // The charge after the outage, the margin in: the block's one figure.
  end_soc_pct?: number
  // §10.5 п. 6: deep — allowed down to deep_floor_pct and counted so;
  // short without it, deep_lasts or deep_until says what the deep floor
  // would give. restart_min_pct: the charge a new island needs.
  // deep_available: the IoT2050 holds the deep floor; without it none of
  // this is offered.
  deep_available?: boolean
  deep?: boolean
  deep_floor_pct?: number
  deep_lasts?: boolean
  deep_until?: string
  // With the deep floor held: when the usual floor comes, and when the
  // deep one at the same load past the end while it lasts.
  floor_until?: string
  // merged: the island is off the schedule and this outage begins within
  // its 2 hours; from_now: it begins later, counted from the charge now.
  merged?: boolean
  from_now?: boolean
  charge_until?: string
  // deep_pending: the applied plan allows it, the IoT2050 has not taken it
  // yet — the advice counts without it (ems_offgrid_block_ui.md §8.6 п. 3).
  deep_pending?: boolean
  restart_min_pct?: number
  // nosun_until: until when without any sun, when the plan's sun moves it.
  nosun_until?: string
  // start_soc_pct: a row counted from the charge now — the charge at its
  // start without the grid, the margin in; absent when it runs out before.
  start_soc_pct?: number
  // plan_grid_from: counted by the plan while an island off the schedule
  // goes on — the hour the plan waits for the grid from.
  plan_grid_from?: string
  // if_back: the grid's voltage on an incomer — counted by the plan on
  // condition of going back by plan_grid_from; stay_until: what the
  // battery lasts from the charge now if the island goes on (§14.13).
  if_back?: boolean
  stay_until?: string
}

// OffgridPlan is work without the grid as one plan shows it: the desk's
// preview returns it for a draft (§10.4 п. 3). outages: the advice for
// each outage not over yet (§10.5), outage the next one's.
export type OffgridPlan = { reserves: OutageReserve[]; outage?: OutageAdvice; outages?: OutageAdvice[] }

export type OffgridAdviceResponse = {
  site_id: string
  now: string
  timezone: string
  live: { online: boolean; mode?: string; soc_pct?: number; load_kw?: number; pv_kw?: number }
  available?: OffgridAvailable
  outage?: OutageAdvice
  outages?: OutageAdvice[]
  unscheduled?: { hours: number; advice: Advice; recharge_uah_per_kwh?: number; recharge_estimated?: boolean }[]
  // unscheduled_source: the load the tables off the schedule are counted from.
  unscheduled_source?: LoadSource
  gen_charge?: { target_kw: number; why: string; gen_charge_uah_per_kwh: number; recharge_uah_per_kwh: number }
  // The sun gives far less than forecast; the advice counts no more
  // than it gives (ems_pv_underperformance_alarm.md §5).
  pv_alarm?: PvAlarm
}

export type PvAlarm = {
  active: boolean
  since: string
  fact_kw?: number
  forecast_kw?: number
  text: string
}

export async function fetchOffgridAdvice(site: string, signal?: AbortSignal): Promise<OffgridAdviceResponse> {
  const res = await apiFetch(buildURL('/api/v1/offgrid/advice', { site_id: site }), { signal })
  if (!res.ok) throw new Error('поради без мережі: ' + res.status)
  return (await res.json()) as OffgridAdviceResponse
}

export type OutageRecord = {
  scheduled_start?: string
  scheduled_end?: string
  kind: string
  happened: boolean
  start?: string
  end?: string
  sequence: string[] | null
  minutes_generator: number
  minutes_island: number
  minutes_blackout: number
  stops: number
  gen_kwh: number
  gen_below_min_minutes: number
  fuel_l: number
  fuel_uah: number
  ess_kwh: number
  soc_start_pct?: number
  soc_end_pct?: number
  reserve_target_pct?: number
  load_plan_kwh?: number
  load_fact_kwh: number
  deviation_pct?: number
  cost_fact_uah: number
  advised?: string
  variants?: AdviceVariant[]
}

export type OutagesResponse = {
  site_id: string
  from: string
  to: string
  timezone: string
  records: OutageRecord[]
  summary: {
    outages: number
    unscheduled: number
    hours_offgrid: number
    fuel_l: number
    fuel_uah: number
    cost_fact_uah: number
    cost_advised_uah: number
    underestimate_pct?: number
    with_plan: number
  }
  error_margin_pct: number
}

export async function fetchOffgridOutages(site: string, signal?: AbortSignal): Promise<OutagesResponse> {
  const res = await apiFetch(buildURL('/api/v1/offgrid/outages', { site_id: site }), { signal })
  if (!res.ok) throw new Error('відключення: ' + res.status)
  return (await res.json()) as OutagesResponse
}
