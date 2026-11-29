import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import { CommandFields } from './CommandEditor'
import type { SiteInfo } from './dispatchClient'
import { closedScenarios } from './supply'

const sp: EdgeSupply = {
  mode: 'generator',
  mode_label: 'Генератор',
  mode_since: '2026-11-26T08:00:00Z',
  switch: 'pq',
  switch_label: 'PQ',
  ess_mode: 'pq',
  ess_mode_label: 'PQ',
  controller: 'encombi',
  controller_label: 'Encombi',
  gen_min_pct: 30,
  gen_best_pct: [60, 70],
  soc_floor_pct: 20,
  actions: {
    power: { ok: false, reason: 'робота від генератора' },
    plan: { ok: false, reason: 'робота від генератора' },
    manual: {
      hold: { ok: true },
      target: { ok: true },
      fixed: { ok: false, reason: 'робота від генератора' },
      cover: { ok: false, reason: 'робота від генератора' },
    },
    buttons: {},
  },
}

const status = (online: boolean): EdgeSiteStatus =>
  ({
    site_id: 'ze',
    heartbeat: { online, buffer_pending: 0 },
    manifest: { state: 'applied' },
    health: { ts: '', ok: true, checks: [], supply: sp },
  }) as unknown as EdgeSiteStatus

describe('closed commands', () => {
  it('maps the edge actions onto the desk, not when the link is down', () => {
    expect(closedScenarios(status(true))).toEqual({ fixed: 'робота від генератора', cover: 'робота від генератора' })
    expect(closedScenarios(status(false))).toEqual({})
  })

  it('greys the closed ones with why and warns on the chosen one', () => {
    const site = { soc_max_pct: 90, soc_min_pct: 20, import_kw: 1700, charge_kw: 864, discharge_kw: 864 } as SiteInfo
    const noop = () => {}
    render(
      <CommandFields
        site={site}
        exportCapKw={850}
        scenario="fixed"
        onScenario={noop}
        param="200"
        onParam={noop}
        reserve="20"
        onReserve={noop}
        direction="discharge"
        onDirection={noop}
        closed={closedScenarios(status(true))}
      />,
    )
    const cover = screen.getByRole('option', { name: /Покривати споживання з УЗЕ — недоступно: робота від генератора/ })
    expect(cover).toBeDisabled()
    expect(screen.getByRole('option', { name: 'Пауза · 0 кВт' })).not.toBeDisabled()
    expect(screen.getByText(/Зараз недоступно: робота від генератора/)).toBeInTheDocument()
  })
})
