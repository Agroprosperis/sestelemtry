import { describe, expect, it } from 'vitest'
import type { Constraints } from './dispatchClient'
import {
  commandDesc,
  actionGroups,
  buildPreview,
  emptyModel,
  hourPlanState,
  makeClock,
  reviewGroups,
  shiftModel,
  splitBessFlow,
  tariffSummary,
  spanLabel,
  timeLabel,
  withDeep,
} from './model'

// ems_offgrid_advice.md §10.5 п. 6: the permission is the draft's, one an
// outage, and it moves with the draft's hours.
describe('deep discharge in the draft', () => {
  it('adds, replaces and takes back the permission for one outage', () => {
    const m = emptyModel(cfg)
    const on = withDeep(m, '2026-11-30T16:00:00Z', '2026-11-30T20:00:00Z', true)
    expect(on.deep_discharge).toEqual([{ start: '2026-11-30T16:00:00Z', end: '2026-11-30T20:00:00Z' }])
    expect(m.deep_discharge).toBeUndefined()
    expect(withDeep(on, '2026-11-30T16:00:00.000Z', '2026-11-30T20:00:00Z', true).deep_discharge).toHaveLength(1)
    expect(shiftModel(on, 2).deep_discharge).toEqual(on.deep_discharge)
    expect('deep_discharge' in withDeep(on, '2026-11-30T16:00:00Z', '2026-11-30T20:00:00Z', false)).toBe(false)
  })
})

const cfg: Constraints = {
  reserve_pct: 20,
  grid_charge: true,
  ess_sale: true,
  block_export: false,
  import_cap_kw: 1700,
  export_cap_kw: 850,
}

describe('desk model', () => {
  it('previews the command on the selected hours only', () => {
    const working = emptyModel(cfg)
    const m = buildPreview(working, cfg, 'cover', 300, 'discharge', 2, 4)
    expect(m.commands[1]).toBeNull()
    expect(m.commands[2]).toEqual({ type: 'cover', value: 300, id: 'block-2-4-cover' })
    expect(m.commands[3]?.id).toBe('block-2-4-cover')
    expect(m.commands[4]).toBeNull()
    // «Повернути в AUTO» clears the hours instead of storing an auto command.
    const cleared = buildPreview(m, cfg, 'auto', 0, 'discharge', 2, 3)
    expect(cleared.commands[2]).toBeNull()
    expect(cleared.commands[3]).not.toBeNull()
  })

  // ems_manual_control_mvp.md §2.4: the pace goes with a «target» block only.
  it('carries the charge pace of a target block', () => {
    const working = emptyModel(cfg)
    const asap = buildPreview(working, cfg, 'target', 90, 'discharge', 0, 2, 'asap')
    expect(asap.commands[0]).toEqual({ type: 'target', value: 90, id: 'block-0-2-target', charge_pace: 'asap' })
    expect(commandDesc(asap.commands[0])).toBe('Заряд до SOC 90% якнайшвидше')
    expect(buildPreview(working, cfg, 'target', 90, 'discharge', 0, 2).commands[0]?.charge_pace).toBeUndefined()
    expect(buildPreview(working, cfg, 'cover', 300, 'discharge', 0, 2, 'asap').commands[0]?.charge_pace).toBeUndefined()
  })

  it('marks draft, manual and AUTO hours', () => {
    const active = emptyModel(cfg)
    active.commands[0] = { type: 'hold', value: 0, id: 'h' }
    const working = buildPreview(active, cfg, 'fixed', 200, 'charge', 1, 2)
    expect(hourPlanState(active, working, -1).key).toBe('history')
    expect(hourPlanState(active, working, 0).key).toBe('manual')
    expect(hourPlanState(active, working, 1).key).toBe('draft')
    expect(hourPlanState(active, working, 2).key).toBe('auto')
  })

  it('merges equal neighbouring hours into one action band', () => {
    const active = emptyModel(cfg)
    const working = emptyModel(cfg)
    const preview = buildPreview(working, cfg, 'export', 300, 'discharge', 3, 6)
    const groups = actionGroups(preview, active, working, [-1, 0, 1, 2, 3, 4, 5, 6])
    const exportGroup = groups.find((g) => g.cmd?.type === 'export')
    expect(exportGroup).toMatchObject({ start: 3, end: 6, status: 'preview' })
    expect(exportGroup?.mark.name).toBe('Експорт у мережу')
    expect(groups[0]).toMatchObject({ start: 0, end: 3, status: 'auto' })
  })

  it('reads «острів» in the hours of a scheduled outage', () => {
    const m = emptyModel(cfg)
    const groups = actionGroups(m, m, m, [0, 1, 2, 3, 4], new Set([1, 2]))
    expect(groups.map((g) => [g.start, g.end, g.mark.name, !!g.offgrid])).toEqual([
      [0, 1, 'AUTO', false],
      [1, 3, 'острів', true],
      [3, 5, 'AUTO', false],
    ])
  })

  it('lists load, command and limit changes for the review', () => {
    const active = emptyModel(cfg)
    const working = buildPreview(active, { ...cfg, reserve_pct: 30 }, 'cover', 300, 'discharge', 0, 2)
    working.loads[0] = 200
    working.loads[1] = 200
    const r = reviewGroups(active, working)
    expect(r.loads).toEqual([{ start: 0, end: 2, text: 'Споживання: 200 кВт' }])
    expect(r.commands).toEqual([{ start: 0, end: 2, text: 'Покривати споживання · до 300 кВт' }])
    expect(r.cfgChanged).toBe(true)
  })

  it('shifts a draft when hours go by', () => {
    const m = emptyModel(cfg)
    m.loads[2] = 150
    m.commands[3] = { type: 'hold', value: 0, id: 'h' }
    const later = shiftModel(m, 2)
    expect(later.loads[0]).toBe(150)
    expect(later.commands[1]?.type).toBe('hold')
    expect(later.loads).toHaveLength(24)
  })

  it('splits BESS power by source and destination', () => {
    expect(splitBessFlow(-300, 500, 300)).toEqual([
      { key: 'solar', power: -200 },
      { key: 'grid', power: -100 },
    ])
    expect(splitBessFlow(500, 0, 200)).toEqual([
      { key: 'load', power: 200 },
      { key: 'export', power: 300 },
    ])
    // ems_planner_offgrid.md §2.3 п. 4: an island hour's margin is no export.
    expect(splitBessFlow(360, 0, 300, 60)).toEqual([
      { key: 'load', power: 300 },
      { key: 'margin', power: 60 },
    ])
  })

  it('labels hours in local time with the next-day prefix', () => {
    // 16:00Z = 19:00 Kyiv (EEST): midnight is 5 hours away.
    const c = makeClock('2026-10-07T16:00:00Z', 'Europe/Kyiv')
    expect(c).toEqual({ nowHour: 19, midnight: 5 })
    expect(timeLabel(c, 0)).toBe('19:00')
    expect(timeLabel(c, 6)).toBe('завтра 01:00')
    expect(timeLabel(c, -3)).toBe('16:00')
  })

  // ems_plan_block_client.md §15.5: the day once per interval.
  it('spells an interval with its day once', () => {
    const c = makeClock('2026-12-09T21:41:00Z', 'Europe/Kyiv')
    expect(spanLabel(c, 0, 1)).toBe('23:00 – завтра 00:00')
    expect(spanLabel(c, 17, 18)).toBe('завтра 16:00–17:00')
    expect(spanLabel(c, 23, 24)).toBe('завтра 22:00–23:00')
    expect(spanLabel(c, 24, 26)).toBe('завтра 23:00 – післязавтра 01:00')
    expect(spanLabel(c, 0, 24)).toBe('23:00 – завтра 23:00')
    expect(spanLabel(makeClock('2026-12-09T16:00:00Z', 'Europe/Kyiv'), 0, 1)).toBe('18:00–19:00')
  })

  it('spells the tariffs as stored, like the mockup', () => {
    const text = tariffSummary({
      distribution_uah_per_kwh: 2.75218, transmission_uah_per_kwh: 0.74291, supplier_margin_uah_per_kwh: 0,
      supplier_margin_mode: 'abs', supplier_margin_pct: 0, other_fees_uah_per_kwh: 0, export_discount: 0.05,
      degradation_uah_per_kwh: 0.6, include_vat: false, vat_rate: 0.2, roundtrip_efficiency: 0.913,
    })
    expect(text).toBe(
      'Купівля: РДН + 2,75218 розподіл + 0,74291 передача; націнка постачальника та інші платежі — 0 грн/кВт·год. ' +
        'Продаж: РДН − 5%. Знос: 0,6 грн на кВт·год розряду. Без ПДВ. ККД повного циклу: 91,3%.',
    )
  })
})
