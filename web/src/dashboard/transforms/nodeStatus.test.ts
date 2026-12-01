import { describe, expect, it } from 'vitest'
import { flowCommands } from '../../control/flowCommands'
import type { EdgeSiteStatus } from '../../control/controlClient'
import { NO_DATA_ALLOCATION, type LiveAllocation } from './liveAllocation'
import { essStatus, pvStatus, sunUp } from './nodeStatus'

const a = (over: Partial<LiveAllocation>): LiveAllocation => ({ ...NO_DATA_ALLOCATION, status: 'normal', ...over })
const kyiv = { latitude: 50.45, longitude: 30.52 }

// ems_offgrid_advice.md §10.7: the nodes say what the equipment does.
describe('node status', () => {
  it('the battery: stopped, starting, island, charging, waiting', () => {
    // ze 01.12 13:30: 40540 = 1 read as «0 кВт, очікує».
    expect(essStatus(a({ essStopped: true }))).toBe('Зупинена')
    expect(essStatus(a({ essStopped: true }), { ess: 'starting' })).toBe('Запускається')
    expect(essStatus(a({ supplyMode: 'island', essKw: 120, essState: 'discharging' }))).toBe('Острів: тримає шину')
    expect(essStatus(a({ essStopped: false, essKw: 218, essState: 'charging' }))).toBe('Заряд')
    expect(essStatus(a({ essStopped: false, essKw: 1.5, essState: 'discharging' }))).toBe('Очікує')
  })

  it('the PV: stopped by day, night, limited, working', () => {
    expect(pvStatus(a({ pvRatedKw: 0 }), undefined, false)).toBe('Зупинена')
    expect(pvStatus(a({ pvRatedKw: 0 }), undefined, true)).toBe('Ніч')
    expect(pvStatus(a({ pvRatedKw: 660, pvCeilingKw: 110, pvKw: 109 }), undefined, false)).toBe('Обмежена до 110 кВт')
    expect(pvStatus(a({ pvRatedKw: 660, pvCeilingKw: 660, pvKw: 300 }), undefined, false)).toBe('Працює')
    expect(pvStatus(a({ pvRatedKw: 660, pvCeilingKw: 400, pvKw: 300 }), undefined, false)).toBe('Працює')
    expect(pvStatus(a({ pvRatedKw: 0 }), { pv: 'starting' }, false)).toBe('Запускається')
  })

  it('the sun over Kyiv: up at noon, down at midnight, in December', () => {
    expect(sunUp(new Date('2026-12-01T10:00:00Z'), kyiv)).toBe(true)
    expect(sunUp(new Date('2026-12-01T22:00:00Z'), kyiv)).toBe(false)
    expect(sunUp(new Date('2026-12-01T05:00:00Z'), kyiv)).toBe(false) // 07:00, before the ~07:40 sunrise
    expect(sunUp(new Date('2026-12-01T06:30:00Z'), kyiv)).toBe(true)
  })

  it('a start the logger took and nobody confirmed yet is under way; a confirmed one is done', () => {
    const st = (cmds: object[]) => ({ health: { write: { commands: cmds } } }) as unknown as EdgeSiteStatus
    expect(flowCommands(st([{ id: 'gen_ess_start', state: 'waiting', answer: 'accepted', sent_at: '1' }]))).toEqual({ ess: 'starting' })
    expect(
      flowCommands(
        st([
          { id: 'gen_ess_start', state: 'confirmed', answer: 'accepted', sent_at: '1' },
          { id: 'pv_stop', state: 'waiting', answer: 'pending', sent_at: '2' },
        ]),
      ),
    ).toEqual({ ess: undefined, pv: 'stopping' })
  })
})
