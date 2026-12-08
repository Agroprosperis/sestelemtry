import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import { NO_DATA_ALLOCATION, type LiveAllocation } from '../dashboard/transforms/liveAllocation'
import type { FlowCommands } from '../dashboard/transforms/nodeStatus'
import type { AdviceVariant, OffgridAdviceResponse, OffgridSettings, OutageAdvice, OutageReserve } from '../dispatch/offgridClient'
import type { Flow } from '../dispatch/PowerBlock'
import type { OffgridData } from '../dispatch/useOffgrid'

// The states of the block's mockup v7.6 (ems_offgrid_block_ui.md §12.1):
// the facts of each instance as the cloud and IoT2050 would send them; the
// block makes the texts itself. Times are Kyiv's winter time.

export const STAND_TZ = 'Europe/Kyiv'
const ZE = { latitude: 50.4, longitude: 30.5 }

const k = (local: string) => new Date(local.replace(' ', 'T') + ':00+02:00').toISOString()

export type StandInput = { inputs: 1 | 2 }

export type StandState = {
  n: string
  name: string
  // mockup: the data are the mockup's; dev: the developer's (§2.2)
  source: 'mockup' | 'dev'
  // the inputs the state is shot with besides 2 (§12.1)
  one?: boolean
  now: string
  // the folds open on the shot, by their keys in PowerBlock
  open?: string[]
  // build: the block's data; panel: the energy panel alone, as «Панель
  // енергії: інші підписи» of the mockup shows it (state 24).
  build?: (o: StandInput) => { status: EdgeSiteStatus; data: OffgridData; flow: Flow }
  panel?: (o: StandInput) => { sp: EdgeSupply; flow: Flow }
}

const settings = (incomers: number): OffgridSettings => ({
  apply: true,
  island_soc_floor_pct: 20,
  outage_reserve_max_pct: 90,
  outage_error_margin_pct: 20,
  extra_stop_threshold_uah: 1000,
  generator_min_kw: 220,
  generator_target_kw: 480,
  generator_rated_kw: 734,
  island_power_max_kw: 576,
  generator_switch_soc_pct: 30,
  incomers,
})

const supply = (over: Partial<EdgeSupply>): EdgeSupply => ({
  mode: 'grid',
  mode_label: 'Мережа',
  mode_since: k('2026-11-30 22:00'),
  switch: 'pq',
  switch_label: 'PQ',
  ess_mode: 'pq',
  ess_mode_label: 'PQ',
  controller: 'encombi',
  controller_label: 'Encombi',
  gen_min_pct: 30,
  gen_best_pct: [60, 70],
  soc_floor_pct: 20,
  island_power_max_kw: 576,
  ...over,
})

const island = { mode: 'island', mode_label: 'Острів', switch: 'vsg', switch_label: 'VSG', ess_mode: 'vsg', ess_mode_label: 'VSG' } as const

const inputs = (n: number, { t1 = false, rn1 = false, rn2 = false, gen = false } = {}): Record<string, boolean> =>
  n === 2 ? { t1, t2: false, rn1, rn2, gen, section: true, ess: true } : { t1, rn1, gen, section: true, ess: true }

const status = (now: string, sp: EdgeSupply, write?: Record<string, unknown>): EdgeSiteStatus =>
  ({
    site_id: 'ze',
    heartbeat: { online: true, buffer_pending: 0, updated_at: now },
    manifest: { state: 'applied' },
    health: { ts: now, ok: true, checks: [], supply: sp, write: { enabled: false, writer: 'other', state: 'off', gate: {}, ...write } },
  }) as unknown as EdgeSiteStatus

const flow = (now: string, over: Partial<LiveAllocation>, commands: FlowCommands = {}): Flow => ({
  allocation: { ...NO_DATA_ALLOCATION, status: 'normal', genState: 'idle', loadState: 'consuming', gridState: 'offline', observedAt: new Date(now), ...over },
  location: ZE,
  commands,
})

type AdviceFacts = Pick<OffgridAdviceResponse, 'available' | 'outage' | 'outages' | 'unscheduled' | 'unscheduled_source'>

// counted: the advice counted at another minute than the panel's, with
// the load it took (§1 п.21, state 23).
const data = (now: string, n: number, reserves: OutageReserve[], advice: AdviceFacts, mode: string, soc: number, counted?: { now: string; load: number }): OffgridData => ({
  reserve: { site_id: 'ze', now, timezone: STAND_TZ, settings: settings(n), reserves } as unknown as OffgridData['reserve'],
  advice: { site_id: 'ze', now: counted?.now ?? now, timezone: STAND_TZ, live: { online: true, mode, soc_pct: soc, ...(counted ? { load_kw: counted.load } : {}) }, ...advice },
  error: '',
})

const reserve = (start: string, end: string, over: Partial<OutageReserve> = {}): OutageReserve => ({
  start: k(start),
  end: k(end),
  kind: 'schedule',
  hours: [],
  source: 'avg7d',
  error_margin_pct: 20,
  need_kwh: null,
  target_pct: 20,
  short: false,
  ...over,
})

const v = (id: AdviceVariant['id'], cost: number | null, fuel: number, stops: number, end: number, over: Partial<AdviceVariant> = {}): AdviceVariant => ({
  id,
  label: { A: 'Острів до кінця', B: 'Генератор одразу', C: 'Острів, потім генератор' }[id],
  feasible: true,
  cost_uah: cost,
  fuel_l: fuel,
  stops,
  end_soc_pct: end,
  ...over,
})

const NOT_NEEDED = 'не потрібен: до мережі заряд не дійде до 30 %'
const BELOW_MIN = ['генератор працюватиме нижче мінімуму']

const outage = (start: string, end: string, over: Partial<OutageAdvice> & Pick<OutageAdvice, 'advice' | 'soc_pct'>): OutageAdvice => ({
  start: k(start),
  end: k(end),
  kind: 'schedule',
  final: false,
  recharge_uah_per_kwh: 8.35,
  recharge_estimated: true,
  ...over,
})

// 01.12 08:00–10:00 and 13:00–16:00: the rows of а), б), в).
const r0800 = (day: string) => reserve(day + ' 08:00', day + ' 10:00', { need_kwh: 293, target_pct: 37, plan_soc_start_pct: 90, plan_soc_end_pct: 73 })
const r1300 = (day: string) => reserve(day + ' 13:00', day + ' 16:00', { need_kwh: 1548, target_pct: 90, short: true, plan_soc_start_pct: 90, runs_out_at: k(day + ' 15:20') })
const o0800 = (day: string) =>
  outage(day + ' 08:00', day + ' 10:00', {
    soc_pct: 90,
    end_soc_pct: 73,
    advice: { recommended: 'A', variants: [v('A', 2447, 0, 2, 73), v('B', 7255, 88, 2, 90, { notes: BELOW_MIN }), v('C', null, 0, 0, 0, { feasible: false, why: NOT_NEEDED })] },
  })
const o1300 = (day: string, deep?: { pending?: boolean }) =>
  outage(day + ' 13:00', day + ' 16:00', {
    soc_pct: 90,
    lasts_until: k(day + ' 15:20'),
    deep_available: true,
    deep_floor_pct: 10,
    deep_lasts: false,
    deep_until: k(day + ' 15:40'),
    ...(deep ? { deep: true, deep_pending: deep.pending } : {}),
    advice: {
      recommended: 'C',
      variants: [
        v('C', 21395, 154.9, 3, 30, { switch_at: k(day + ' 15:00') }),
        v('B', 38332, 464.7, 2, 90),
        v('A', null, 0, 0, 0, { feasible: false, why: 'не вистачить до мережі' }),
      ],
    },
  })

// а), б): the island of 30.11, 20:40.
const islandB = (open: string[], row1300?: { pending?: boolean }): Omit<StandState, 'n' | 'name'> => {
  const now = k('2026-11-30 20:40')
  return {
    source: 'mockup',
    now,
    open,
    build: ({ inputs: n }) => ({
      status: status(now, supply({ ...island, mode_since: k('2026-11-30 18:05'), soc_percent: 44.5, load_kw: 270, autonomy_min: 93.6, inputs: inputs(n) })),
      data: data(
        now,
        n,
        [reserve('2026-11-30 18:00', '2026-11-30 22:00'), r0800('2026-12-01'), r1300('2026-12-01')],
        {
          available: { capacity_kwh: 1720, island_kw: 576, generator_kw: 1598, autonomy_now_min: 93.6, hold_kw: 316 },
          outage: outage('2026-11-30 18:00', '2026-11-30 22:00', {
            final: true,
            soc_pct: 44.5,
            lasts_until: k('2026-11-30 21:58'),
            advice: {
              recommended: 'C',
              variants: [
                v('C', 6863, 57.8, 3, 30, { switch_at: k('2026-11-30 21:26') }),
                v('B', 10704, 129.7, 3, 45),
                v('A', 3607, 0, 2, 19, { feasible: false, tight: true }),
              ],
            },
          }),
          outages: [o0800('2026-12-01'), o1300('2026-12-01', row1300)],
        },
        'island',
        44.5,
      ),
      flow: flow(now, { supplyMode: 'island', essKw: 270, essState: 'discharging', essToLoadKw: 270, loadKw: 270, socPercent: 44.5, pvRatedKw: 0 }),
    }),
  }
}

// в): the grid of 01.12, 06:00.
const gridA = (open: string[], outages = true): Omit<StandState, 'n' | 'name'> => {
  const now = k('2026-12-01 06:00')
  return {
    source: 'mockup',
    one: true,
    now,
    open,
    build: ({ inputs: n }) => ({
      status: status(now, supply({ soc_percent: 90, load_kw: 278, inputs: inputs(n, { t1: true, rn1: true }) })),
      data: data(
        now,
        n,
        outages ? [r0800('2026-12-01'), r1300('2026-12-01')] : [],
        { available: { capacity_kwh: 1720, island_kw: 576, generator_kw: 1598 }, outages: outages ? [o0800('2026-12-01'), o1300('2026-12-01')] : [] },
        'grid',
        90,
      ),
      flow: flow(now, { supplyMode: 'grid', gridKw: 278, gridState: 'importing', gridToLoadKw: 278, loadKw: 278, socPercent: 90 }),
    }),
  }
}

// г): the generator of 01.12, 13:31, the УЗЕ stopped by its protection.
const genC = (open: string[]): Omit<StandState, 'n' | 'name'> => {
  const now = k('2026-12-01 13:31')
  return {
    source: 'mockup',
    one: true,
    now,
    open,
    build: ({ inputs: n }) => ({
      status: status(
        now,
        supply({
          mode: 'generator',
          mode_label: 'Генератор',
          mode_since: k('2026-12-01 13:03'),
          ess_mode: 'stopped',
          ess_mode_label: 'зупинена',
          controller: 'ems',
          controller_label: 'IoT2050',
          soc_percent: 89.5,
          load_kw: 400,
          gen_power_kw: 400,
          gen_load_pct: 54,
          autonomy_min: 179.3,
          inputs: inputs(n, { gen: true }),
        }),
        { enabled: true, writer: 'iot2050', state: 'stopped', reason: 'не виконувала команду (факт −218 кВт, команда −230 кВт)', stopped_at: k('2026-12-01 13:10') },
      ),
      data: data(
        now,
        n,
        [reserve('2026-12-01 13:00', '2026-12-01 16:00')],
        {
          available: { capacity_kwh: 1720, island_kw: 576, generator_kw: 1598 },
          outage: outage('2026-12-01 13:00', '2026-12-01 16:00', { final: true, soc_pct: 89.5, advice: { variants: [] } }),
        },
        'generator',
        89.5,
      ),
      flow: flow(now, { supplyMode: 'generator', genKw: 400, genState: 'running', genLoadingPct: 54, genToLoadKw: 400, loadKw: 400, socPercent: 89.5, essStopped: true, pvRatedKw: 0 }),
    }),
  }
}

// д), е): the island of 03.12, 13:20 that lasts to the grid.
const islandD = (open: string[], capped = false, adviceAt?: { at: string; load: number }): Omit<StandState, 'n' | 'name'> => {
  const now = k('2026-12-03 13:20')
  return {
    source: 'mockup',
    one: true,
    now,
    open,
    build: ({ inputs: n }) => ({
      status: status(now, supply({ ...island, mode_since: k('2026-12-03 13:03'), soc_percent: 89.3, load_kw: 34, autonomy_min: 14303, inputs: inputs(n) })),
      data: data(
        now,
        n,
        [reserve('2026-12-03 13:00', '2026-12-03 16:00'), reserve('2026-12-03 20:00', '2026-12-03 22:00', { need_kwh: 467, target_pct: 47, plan_soc_start_pct: 66.2, plan_soc_end_pct: 39 })],
        {
          available: { capacity_kwh: 1720, island_kw: 576, generator_kw: 1598, autonomy_now_min: 14303, hold_kw: 487 },
          outage: outage('2026-12-03 13:00', '2026-12-03 16:00', {
            final: true,
            soc_pct: 89.3,
            end_soc_pct: 75,
            advice: { recommended: 'A', variants: [v('A', 1984, 0, 2, 75), v('B', 5810, 71.7, 3, 90, { notes: BELOW_MIN }), v('C', null, 0, 0, 0, { feasible: false, why: NOT_NEEDED })] },
          }),
          outages: [
            outage('2026-12-03 20:00', '2026-12-03 22:00', {
              soc_pct: 66.2,
              end_soc_pct: 39,
              advice: { recommended: 'A', variants: [v('A', 3899, 0, 2, 39), v('B', 11564, 140.2, 2, 66), v('C', null, 0, 0, 0, { feasible: false, why: NOT_NEEDED })] },
            }),
          ],
        },
        'island',
        89.3,
        adviceAt && { now: k(adviceAt.at), load: adviceAt.load },
      ),
      flow: flow(now, {
        supplyMode: 'island',
        pvKw: 29,
        pvState: 'generating',
        pvToLoadKw: 29,
        pvRatedKw: 432,
        pvCeilingKw: capped ? 29 : undefined,
        essKw: 5,
        essState: 'discharging',
        essToLoadKw: 5,
        loadKw: 34,
        socPercent: 89.3,
      }),
    }),
  }
}

// ж): the island of 04.12, 10:01 with the voltage back on an input.
const islandE = (open: string[], heldSec: number, both: boolean): Omit<StandState, 'n' | 'name'> => {
  const now = k('2026-12-04 10:01')
  return {
    source: 'mockup',
    one: !both,
    now,
    open,
    build: ({ inputs: n }) => ({
      status: status(
        now,
        supply({
          ...island,
          mode_since: k('2026-12-04 08:06'),
          soc_percent: 87,
          load_kw: 47,
          inputs: inputs(n, { rn1: true, rn2: both }),
          incomer_since: new Date(new Date(now).getTime() - heldSec * 1000).toISOString(),
        }),
      ),
      data: data(
        now,
        n,
        [],
        {
          available: { capacity_kwh: 1720, island_kw: 576, generator_kw: 1598, hold_kw: 613 },
          unscheduled: [1, 2, 4].map((h) => ({
            hours: h,
            advice: { recommended: 'A', variants: [v('A', 47 * h * 8.35, 0, 2, 87 - Math.round((47 * h * 100) / 1720)), v('B', 47 * h * 0.3 * 82.48, 47 * h * 0.3, 3, 87)] },
          })),
        },
        'island',
        87,
      ),
      flow: flow(now, { supplyMode: 'island', pvKw: 37, pvState: 'generating', pvToLoadKw: 37, pvRatedKw: 432, essKw: 9, essState: 'discharging', essToLoadKw: 9, loadKw: 47, socPercent: 87 }),
    }),
  }
}

// з): the island off the schedule of 06.12, 13:00 (since 12:28), 62 %, the
// sun 30 кВт; the load 400 кВт (29–32) or 42 кВт (33–35). The cloud's
// answers as the server counts them with the mockup's data (п.15 of «Що
// уточнити в даних»), no losses: 18:00–19:00 from the charge now, 20:00–22:00
// by the plan, which waits for the grid from 14:00 (§13.1 п.17–21).
const islandZ = (open: string[], load: 400 | 42): Omit<StandState, 'n' | 'name'> => {
  const now = k('2026-12-06 13:00')
  const big = load === 400
  const rec = (a: AdviceVariant['id'], variants: AdviceVariant[]) => ({ recommended: a, why: 'найдешевший із можливих', variants })
  const short = { feasible: false, why: 'не вистачить до мережі' }
  const notNeeded = { feasible: false, why: NOT_NEEDED }
  const unscheduled = big
    ? [
        { hours: 1, advice: rec('A', [v('A', 3758, 0, 2, 35.8), v('B', 11143, 135.1, 3, 62), v('C', null, 0, 3, 0, notNeeded)]) },
        { hours: 2, advice: rec('C', [v('A', 7599, 0, 2, 9.1, short), v('B', 22534, 273.2, 3, 62), v('C', 13500, 108, 3, 30, { switch_at: k('2026-12-06 14:13') })]) },
        { hours: 4, advice: rec('C', [v('A', 15548, 0, 2, 0, short), v('B', 46107, 559, 3, 62), v('C', 37074, 393.8, 3, 30, { switch_at: k('2026-12-06 14:13') })]) },
      ]
    : [
        { hours: 1, advice: rec('A', [v('A', 170, 0, 2, 60.8), v('B', 3781, 66, 3, 73.6), v('C', null, 0, 3, 0, notNeeded)]) },
        { hours: 2, advice: rec('A', [v('A', 424, 0, 2, 59), v('B', 7646, 132.1, 3, 84.6), v('C', null, 0, 3, 0, notNeeded)]) },
        { hours: 4, advice: rec('A', [v('A', 1199, 0, 2, 53.7), v('B', 11460, 187.7, 3, 90, { notes: BELOW_MIN }), v('C', null, 0, 3, 0, notNeeded)]) },
      ]
  const first = outage('2026-12-06 18:00', '2026-12-06 19:00', {
    from_now: true,
    soc_pct: 62,
    sun_label: 'із сонцем за фактом 3 днів',
    sun_kwh: 58,
    ...(big
      ? {
          end_soc_pct: 0,
          lasts_until: k('2026-12-06 14:35'),
          plain_until: k('2026-12-06 14:55'),
          start_generator_by: k('2026-12-06 14:21'),
          advice: rec('C', [v('A', 23564, 0, 2, 0, short), v('B', 69879, 847.2, 3, 62), v('C', 60846, 682, 3, 30, { switch_at: k('2026-12-06 14:13') })]),
        }
      : {
          end_soc_pct: 47.8,
          start_soc_pct: 50.7,
          advice: rec('A', [v('A', 2041, 0, 2, 47.8), v('B', 13956, 218, 3, 90, { notes: BELOW_MIN }), v('C', null, 0, 3, 0, notNeeded)]),
        }),
  })
  const later = outage('2026-12-06 20:00', '2026-12-06 22:00', {
    soc_pct: 90,
    sun_label: 'без сонця',
    deep_available: true,
    deep_floor_pct: 10,
    plan_grid_from: k('2026-12-06 14:00'),
    end_soc_pct: big ? 34.2 : 84.1,
    advice: big
      ? rec('A', [v('A', 8016, 0, 2, 34.2), v('B', 23772, 288.2, 2, 90), v('C', null, 0, 3, 0, notNeeded)])
      : rec('A', [v('A', 842, 0, 2, 84.1), v('B', 2496, 30.3, 2, 90, { notes: BELOW_MIN }), v('C', null, 0, 3, 0, notNeeded)]),
  })
  return {
    source: 'mockup',
    one: true,
    now: k('2026-12-06 13:00').replace(':00.000Z', ':30.000Z'),
    open,
    build: ({ inputs: n }) => ({
      status: status(now, supply({ ...island, mode_since: k('2026-12-06 12:28'), prev_mode: 'blackout', soc_percent: 62, load_kw: load, autonomy_min: big ? 117 : 3612, inputs: inputs(n) })),
      data: data(
        now,
        n,
        [
          reserve('2026-12-06 18:00', '2026-12-06 19:00', { need_kwh: big ? 480 : 50.4, target_pct: big ? 47.9 : 22.9, target_exact_pct: big ? 47.91 : 22.93, plan_soc_start_pct: 90 }),
          reserve('2026-12-06 20:00', '2026-12-06 22:00', { need_kwh: big ? 960 : 100.8, target_pct: big ? 75.8 : 25.9, target_exact_pct: big ? 75.81 : 25.86, plan_soc_start_pct: 90 }),
        ],
        {
          available: { capacity_kwh: 1720, discharge_eta: 1, island_kw: 606, generator_kw: 1598, autonomy_now_min: big ? 117 : 3612, autonomy_plan_min: big ? 96 : 929 },
          outage: first,
          outages: [first, later],
          unscheduled: unscheduled.map((u) => ({ ...u, recharge_uah_per_kwh: 8.35, recharge_estimated: true })),
          unscheduled_source: 'avg7d',
        },
        'island',
        62,
      ),
      flow: flow(now, {
        supplyMode: 'island',
        pvKw: 30,
        pvState: 'generating',
        pvToLoadKw: 30,
        pvRatedKw: 432,
        pvCeilingKw: 45,
        essKw: load - 30,
        essState: 'discharging',
        essToLoadKw: load - 30,
        loadKw: load,
        socPercent: 62,
      }),
    }),
  }
}

// и): the generator of 06.12, 16:03 (since 14:17), the voltage back on
// input 1 since 16:02:36; the IoT2050 drives, the battery held at 0 till
// «Пуск УЗЕ з генератором». Rule 8 on (37): the steps by the switch; off
// (38): by the buttons (§13.1 п.11–13).
const genI = (open: string[], rule8: boolean): Omit<StandState, 'n' | 'name'> => {
  const now = k('2026-12-06 16:03')
  return {
    source: 'mockup',
    one: true,
    now,
    open,
    build: ({ inputs: n }) => ({
      status: status(
        now,
        supply({
          ...GEN,
          switch_label: 'PQ',
          ess_mode_label: 'PQ',
          controller: 'ems',
          controller_label: 'IoT2050',
          mode_since: k('2026-12-06 14:17'),
          prev_mode: 'blackout',
          soc_percent: 30,
          load_kw: 400,
          autonomy_min: 26,
          gen_power_kw: 400,
          gen_load_pct: 54,
          inputs: inputs(n, { rn1: true, gen: true }),
          incomer_since: k('2026-12-06 16:02').replace(':00.000Z', ':36.000Z'),
          ...(rule8 ? { switch_auto: true } : {}),
        }),
        { enabled: true, writer: 'iot2050', state: 'mode_stop', reason: 'живлення: Генератор — УЗЕ 0, дії режиму лише кнопками', gate: { enabled: true, at: now, by: '' } },
      ),
      data: data(now, n, [], { available: { capacity_kwh: 1720, island_kw: 576, generator_kw: 1598, autonomy_now_min: 26, autonomy_plan_min: 22 } }, 'generator', 30),
      flow: flow(now, { supplyMode: 'generator', genKw: 400, genState: 'running', genLoadingPct: 54, genToLoadKw: 400, pvRatedKw: 432, essKw: 0, essStopped: false, loadKw: 400, socPercent: 30 }),
    }),
  }
}

// «Панель енергії: інші підписи»: the panel alone with the labels the
// states never show; the numbers are the mockup's format samples.
const gallery = (time: string, sp: Partial<EdgeSupply>, a: Partial<LiveAllocation>, commands: FlowCommands = {}): Omit<StandState, 'n' | 'name'> => {
  const now = k('2026-12-01 ' + time)
  return {
    source: 'mockup',
    one: true,
    now,
    panel: ({ inputs: n }) => ({
      sp: supply({ ...sp, inputs: inputs(n, { t1: !sp.mode, rn1: !sp.mode, gen: sp.mode === 'generator' }) }),
      flow: flow(now, a, commands),
    }),
  }
}
const GEN = { mode: 'generator', mode_label: 'Генератор', switch: 'pq', ess_mode: 'pq' } as const

const ADVICE = 'advice.Чому і які варіанти'
const BACK = 'advice.Як повернутись на мережу'
const row = (local: string) => 'outage.' + k(local)

export const STAND_STATES: StandState[] = [
  { n: '01', name: 'Острів 30.11, 20:40, усе згорнуто', ...islandB([]), one: true },
  { n: '02', name: 'Острів, розкрито «Чому і які варіанти»', ...islandB([ADVICE]) },
  { n: '07', name: 'Острів, етап 1', ...islandB([]) },
  { n: '08', name: 'Острів, розкрито 08:00–10:00', ...islandB([row('2026-12-01 08:00')]) },
  { n: '09', name: 'Острів, розкрито 13:00–16:00', ...islandB([row('2026-12-01 13:00')]) },
  { n: '10', name: '13:00–16:00, позначено 10 %', ...islandB([row('2026-12-01 13:00')], {}) },
  { n: '12', name: '13:00–16:00, позначено 10 %, підтвердження немає', ...islandB([row('2026-12-01 13:00')], { pending: true }) },
  { n: '13', name: '13:00–16:00, етап 1', ...islandB([row('2026-12-01 13:00')]) },
  { n: '14', name: 'Мережа 01.12, 06:00, усе згорнуто', ...gridA([]) },
  { n: '15', name: 'Мережа, розкрито 08:00–10:00', ...gridA([row('2026-12-01 08:00')]), one: false },
  { n: '16', name: 'Мережа, розкрито 13:00–16:00', ...gridA([row('2026-12-01 13:00')]), one: false },
  { n: '17', name: 'Мережа, відключень за графіком немає', ...gridA([], false) },
  { n: '18', name: 'Генератор 01.12, 13:31, усе згорнуто', ...genC([]) },
  { n: '19', name: 'Генератор, розкрито «Як запустити і повернутись на мережу»', ...genC(['advice.Як запустити і повернутись на мережу']), one: false },
  { n: '20', name: 'Острів 03.12, 13:20, усе згорнуто', ...islandD([]) },
  { n: '21', name: 'Те саме, СЕС обмежена', ...islandD([], true) },
  { n: '22', name: 'Острів 03.12, 13:20, розкрито «Чому і які варіанти» і 20:00–22:00', ...islandD([ADVICE, row('2026-12-03 20:00')]), one: false },
  { n: '23', name: 'Те саме, порада о 13:15', ...islandD([ADVICE, row('2026-12-03 20:00')], false, { at: '2026-12-03 13:15', load: 36 }), one: false },
  {
    n: '24-1',
    name: 'Панель: мережа вдень, СЕС заряджає УЗЕ, надлишок — у мережу',
    ...gallery(
      '12:00',
      { soc_percent: 62 },
      { supplyMode: 'grid', pvKw: 320, pvState: 'generating', pvRatedKw: 432, pvToLoadKw: 120, pvToEssKw: 150, pvToGridKw: 50, essKw: 150, essState: 'charging', loadKw: 120, socPercent: 62, gridKw: 50, gridState: 'exporting' },
    ),
  },
  {
    n: '24-2',
    name: 'Панель: генератор разом із СЕС, УЗЕ заряджається',
    ...gallery(
      '14:00',
      { ...GEN, soc_percent: 41, gen_power_kw: 400, gen_load_pct: 54 },
      { supplyMode: 'generator', genKw: 400, genState: 'running', genLoadingPct: 54, genToLoadKw: 300, genToEssKw: 100, pvKw: 120, pvState: 'generating', pvRatedKw: 432, pvToLoadKw: 120, essKw: 100, essState: 'charging', loadKw: 420, socPercent: 41 },
    ),
  },
  {
    n: '24-3',
    name: 'Панель: чотиризначні числа, генератор і УЗЕ разом',
    ...gallery(
      '21:00',
      { ...GEN, soc_percent: 55, gen_power_kw: 734, gen_load_pct: 100 },
      { supplyMode: 'generator', genKw: 734, genState: 'running', genLoadingPct: 100, genToLoadKw: 734, pvRatedKw: 0, essKw: 576, essState: 'discharging', essToLoadKw: 576, loadKw: 1310, socPercent: 55 },
    ),
  },
  {
    n: '24-4',
    name: 'Панель: УЗЕ запускається, від СЕС немає даних',
    ...gallery(
      '13:40',
      { ...GEN, soc_percent: 90, gen_power_kw: 400, gen_load_pct: 54 },
      { supplyMode: 'generator', genKw: 400, genState: 'running', genLoadingPct: 54, genToLoadKw: 400, pvMissing: true, loadKw: 400, socPercent: 90 },
      { ess: 'starting' },
    ),
  },
  { n: '25', name: 'Острів 04.12, 10:01, на вводі напруга, усе згорнуто', ...islandE([], 7, false) },
  { n: '26', name: 'Те саме, розкрито «Як повернутись на мережу»', ...islandE(['advice.Як повернутись на мережу'], 7, false), one: false },
  { n: '27', name: 'Те саме, напруга тримається 60 с і довше', ...islandE([], 75, false), one: false },
  { n: '28', name: 'Те саме, напруга на обох вводах', ...islandE([], 7, true) },
  {
    n: '24-5',
    name: 'Панель: вимикач генератора увімкнено, потужності немає',
    ...gallery(
      '11:40',
      { ...GEN, soc_percent: 71, gen_power_kw: 0, gen_load_pct: 0, load_kw: 35 },
      { supplyMode: 'generator', genKw: 0, genState: 'running', genLoadingPct: 0, pvKw: 35, pvState: 'generating', pvRatedKw: 432, pvToLoadKw: 35, loadKw: 35, socPercent: 71 },
    ),
  },
  {
    n: '24-6',
    name: 'Панель: даних Encombi немає довше 30 с',
    source: 'dev',
    one: true,
    now: k('2026-11-30 19:15'),
    panel: () => ({
      sp: supply({ mode: 'unknown', mode_label: 'Невідомо', mode_since: k('2026-11-30 19:14'), switch: 'unknown', switch_label: 'не читається', soc_percent: 58 }),
      flow: flow(k('2026-11-30 19:15'), { supplyMode: 'unknown', genState: 'stale', pvRatedKw: 0, socPercent: 58, gridKw: 278, gridState: 'importing', loadState: 'idle' }),
    }),
  },
  { n: '29', name: 'Острів поза графіком 06.12, 13:00, батареї не вистачає на 2 год, усе згорнуто', ...islandZ([], 400) },
  { n: '30', name: 'Те саме, розкрито «Чому і які варіанти» (таблиці на 1, 2 і 4 год)', ...islandZ([ADVICE], 400), one: false },
  { n: '31', name: 'Те саме, розкрито 18:00–19:00: від заряду зараз', ...islandZ([row('2026-12-06 18:00')], 400), one: false },
  { n: '32', name: 'Те саме, розкрито 20:00–22:00: за планом, «план чекає мережу з 14:00»', ...islandZ([row('2026-12-06 20:00')], 400), one: false },
  { n: '33', name: 'Острів поза графіком, батареї вистачає більш як на 4 год, усе згорнуто', ...islandZ([], 42) },
  { n: '34', name: 'Те саме, розкрито «Чому і які варіанти»', ...islandZ([ADVICE], 42), one: false },
  { n: '35', name: 'Те саме, розкрито 18:00–19:00: «Заряд на 18:00 без мережі — 51 %»', ...islandZ([row('2026-12-06 18:00')], 42), one: false },
  { n: '36', name: 'Генератор 06.12, 16:03, на вводі напруга, УЗЕ працює, усе згорнуто', ...genI([], true) },
  { n: '37', name: 'Те саме, розкрито «Як повернутись на мережу»: пункти через перемикач', ...genI([BACK], true), one: false },
  { n: '38', name: 'Те саме, правило 8 вимкнене: пункти кнопками', ...genI([BACK], false), one: false },
]

// The widths of §12.1: the three of the mockup for every state, the others
// for the states that show their forms.
export const STAND_WIDTHS = [1352, 940, 358]
export const EXTRA_WIDTHS: Record<number, string[]> = {
  290: ['01', '02', '09', '14', '18', '25', '29', '36'],
  480: ['01', '02', '09', '14', '18', '25', '29', '36'],
  1280: ['01', '02', '09', '14', '18', '25', '29', '36'],
  760: ['01', '02', '09', '14', '18', '25', '29', '36'],
  620: ['02', '09'],
  300: STAND_STATES.map((s) => s.n),
}
