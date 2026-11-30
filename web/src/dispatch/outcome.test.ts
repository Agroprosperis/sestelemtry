import { describe, expect, it } from 'vitest'
import type { HourResult, SimResult } from './dispatchClient'
import { commandOutcome } from './outcome'

const hour = (over: Partial<HourResult>): HourResult => ({
  p_kw: 0, wanted_kw: null, soc_pct: 80, soc_before_pct: 80, import_kw: 0, export_kw: 0, curtailed_kw: 0,
  charge_kw: 0, discharge_kw: 0, reasons: [], unknown: false, ...over,
})

// ems_planner_offgrid.md §2.6: the current hour counts for the time left.
describe('commandOutcome', () => {
  it('weighs the current hour by the part of it left', () => {
    const result = { hours: [hour({ p_kw: -300, hours: 0.25 }), hour({ p_kw: -300 })] } as unknown as SimResult
    const o = commandOutcome(null as never, result, null as never, [], 'fixed', '300', 'charge', 0, 2)
    expect(o.value).toBe('375 кВт·год')
    expect(o.comparison).toBe('Запитано 375 кВт·год · виконується повністю')
  })

  // Manual control §2.4: «Якнайшвидше» says when the goal is in.
  it('says when an asap charge reaches its goal', () => {
    const result = { hours: [hour({ p_kw: -180, soc_pct: 90, target_at: 0.21 }), hour({ p_kw: 0, soc_pct: 90 })] } as unknown as SimResult
    const o = commandOutcome({ nowHour: 13 } as never, result, null as never, [], 'target', '90', 'charge', 0, 2)
    expect(o.detail).toBe('Ціль 90% · заряд 180 кВт·год · ціль о 13:12')
  })

  // §2.4: a charge stopped by the limit — asked and what there will be.
  it('sets the asked against what there will be', () => {
    const result = { hours: [hour({ p_kw: -36 })] } as unknown as SimResult
    const o = commandOutcome(null as never, result, null as never, [], 'fixed', '400', 'charge', 0, 1)
    expect(o.comparison).toBe('Запитано 400 кВт·год, буде 36 кВт·год')
  })
})
