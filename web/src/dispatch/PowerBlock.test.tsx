import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, onTestFinished, vi } from 'vitest'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import type { Advice, OffgridAdviceResponse, OffgridReserveResponse, OutageReserve } from './offgridClient'
import { NO_DATA_ALLOCATION } from '../dashboard/transforms/liveAllocation'
import { PowerBlock } from './PowerBlock'
import type { OffgridData } from './useOffgrid'

// txt finds the element whose whole text is s, times and durations set in
// their own spans (ems_offgrid_block_ui.md §12.1, the mockup's {…}).
const txt = (s: string) => (_: string, el: Element | null) => {
  const norm = (t: string | null) => (t ?? '').replace(/\s+/g, ' ').trim()
  return !!el && norm(el.textContent) === s && ![...el.children].some((c) => norm(c.textContent) === s)
}


const TZ = 'Europe/Kyiv'
const now = new Date('2026-11-29T17:43:00Z') // 19:43 in Kyiv

const supply = (over: Partial<EdgeSupply> = {}): EdgeSupply => ({
  mode: 'grid',
  mode_label: 'Мережа',
  mode_since: '2026-11-29T08:00:00Z',
  switch: 'pq',
  switch_label: 'PQ',
  ess_mode: 'pq',
  ess_mode_label: 'PQ',
  controller: 'encombi',
  controller_label: 'Encombi',
  gen_min_pct: 30,
  gen_best_pct: [60, 70],
  soc_floor_pct: 20,
  soc_percent: 86,
  island_power_max_kw: 576,
  ...over,
})

const status = (online: boolean, sp?: EdgeSupply, writing = false): EdgeSiteStatus =>
  ({
    site_id: 'ze',
    heartbeat: { online, buffer_pending: 0, updated_at: online ? '2026-11-29T17:42:50Z' : '2026-11-29T09:41:00Z' },
    manifest: { state: 'applied' },
    health: { ts: '', ok: true, checks: [], supply: sp, write: { enabled: writing, writer: 'other', state: 'off', gate: {} } },
  }) as unknown as EdgeSiteStatus

const settings = {
  apply: false,
  island_soc_floor_pct: 20,
  outage_reserve_max_pct: 90,
  outage_error_margin_pct: 20,
  extra_stop_threshold_uah: 1000,
  generator_min_kw: 220,
  generator_target_kw: 480,
  generator_rated_kw: 734,
  island_power_max_kw: 576,
  generator_switch_soc_pct: 30,
}

const reserve = (over: Partial<OutageReserve> = {}): OutageReserve => ({
  start: '2026-11-30T10:00:00Z',
  end: '2026-11-30T12:00:00Z',
  kind: 'schedule',
  hours: [],
  source: 'avg7d',
  error_margin_pct: 20,
  need_kwh: 206,
  target_pct: 32,
  short: false,
  ...over,
})

const advice = (recommended: 'A' | 'B' | 'C'): Advice => ({
  recommended,
  why: 'найдешевший із можливих',
  variants: [
    { id: 'A', label: 'Острів на все відключення', feasible: true, cost_uah: 900, fuel_l: 0, stops: 2, end_soc_pct: 70 },
    { id: 'B', label: 'Генератор одразу', feasible: true, cost_uah: 9000, fuel_l: 300, stops: 2, end_soc_pct: 86 },
    { id: 'C', label: 'Острів, потім генератор', feasible: true, cost_uah: 5000, fuel_l: 100, stops: 3, end_soc_pct: 30, switch_at: '2026-11-30T15:00:00Z' },
  ],
})

// short: «Острів до кінця» does not last, the generator later is not needed
// — the cloud's words, the pult puts the time in (§14.10 п.95, §13.1 п.23).
const short = (): Advice => ({
  ...advice('B'),
  variants: [
    { id: 'A', label: 'Острів до кінця', feasible: false, why: 'не вистачить до мережі', cost_uah: null, fuel_l: 0, stops: 2, end_soc_pct: 0 },
    { id: 'B', label: 'Генератор одразу', feasible: true, cost_uah: 9000, fuel_l: 300, stops: 2, end_soc_pct: 86 },
    { id: 'C', label: 'Острів, потім генератор', feasible: false, why: 'не потрібен: до мережі заряд не дійде до 30 %', cost_uah: null, fuel_l: 0, stops: 3, end_soc_pct: 0 },
  ],
})

const data = (reserves: OutageReserve[], adv: Partial<OffgridAdviceResponse> = {}): OffgridData => ({
  reserve: { site_id: 'ze', now: now.toISOString(), timezone: TZ, settings, reserves } as OffgridReserveResponse,
  advice: { site_id: 'ze', now: now.toISOString(), timezone: TZ, live: { online: true, mode: 'grid', soc_pct: 86 }, ...adv },
  error: '',
})

const view = (st: EdgeSiteStatus, d: OffgridData) => render(<PowerBlock status={st} timeZone={TZ} data={d} now={now} />)

describe('PowerBlock', () => {
  it('says there is no link rather than the last state', () => {
    view(status(false, supply()), data([]))
    expect(screen.getByText('Немає звʼязку з IoT2050')).toBeInTheDocument()
    expect(screen.getByText(txt('останній звʼязок о 11:41'))).toBeInTheDocument()
    expect(screen.queryByText(/^Мережа з/)).toBeNull()
  })

  it('state 1: one line, and the island at hand if the grid goes', () => {
    view(status(true, supply()), data([], { available: { island_kw: 576, generator_kw: 1598 } }))
    const line = screen.getByLabelText('Стан живлення')
    expect(within(line).getByRole('heading', { name: /^Мережа\sз\s10:00, 9\sгод\s43\sхв, відключень\sза\sграфіком\sнемає$/ })).toBeInTheDocument()
    expect(within(line).getByText('Encombi')).toBeInTheDocument()
    expect(within(line).getByText('Перемикач і режим — як треба для мережі')).toBeInTheDocument()
    expect(line.querySelector('.og-lim')).toHaveTextContent('Якщо мережа зникне: острів до 576 кВт; із генератором — до 1 598 кВт')
    expect(within(line).queryByText(/Обмеження/)).toBeNull()
  })

  it('§4.3 rule 8: why the switch did not start the battery, and what to do', () => {
    const closed = { ok: false, reason: 'x' }
    const note = 'автопуск не виконано: зупинено кнопкою «Зупинка УЗЕ» (оператор) — поставте перемикач в OFF на кілька секунд і поверніть, або натисніть „Пуск“'
    view(status(true, supply({ actions: { power: closed, plan: closed, manual: {}, buttons: {}, auto_note: note } })), data([]))
    // §13.1 п.44: the IoT2050's «OFF» as on the cabinet.
    expect(screen.getByText('Перемикач: ' + note)).toBeInTheDocument()
  })

  // ems_offgrid_block_ui.md §14 п.13: no fragment «у плані: враховано» on the screen.
  it('§2.10: the outage counted in the plan of «Auto з відключеннями» says nothing of it', () => {
    const d = data([reserve()])
    d.reserve = { ...(d.reserve as OffgridReserveResponse), settings: { ...settings, apply: true, auto: true } }
    view(status(true, supply()), d)
    expect(screen.queryByText(/У плані/)).toBeNull()
  })

  it('without the Encombi read: the mode is unknown, who drives is the write flag', () => {
    view(status(true, undefined, true), data([]))
    expect(screen.getByText('IoT2050, запис увімкнено')).toBeInTheDocument()
    expect(screen.getByText(/не читає Encombi/)).toBeInTheDocument()
  })

  it('state 2: the outage ahead, whether the battery covers it, the advice and the arithmetic', () => {
    const r = reserve({ plan_soc_start_pct: 74, plan_soc_end_pct: 61 })
    view(
      status(true, supply()),
      data([r, reserve({ start: '2026-11-30T16:00:00Z', end: '2026-11-30T18:00:00Z', target_pct: 41 })], {
        outage: { start: r.start, end: r.end, kind: 'schedule', final: false, soc_pct: 74, recharge_uah_per_kwh: 5, recharge_estimated: true, advice: advice('A') },
      }),
    )
    // ems_offgrid_block_ui.md §9: the row in a few words, the figures in its fields.
    expect(screen.getByRole('heading', { name: /^Мережа\sз\s10:00, 9\sгод\s43\sхв, відключення\sзавтра\sо\s12:00/ })).toBeInTheDocument()
    expect(screen.getByText('Відключення завтра, 30.11')).toBeInTheDocument()
    const first = screen.getByLabelText('Відключення завтра 12:00–14:00')
    expect(within(first).getByText(txt('12:00–14:00'))).toBeInTheDocument()
    expect(within(first).getByText('Вистачить')).toBeInTheDocument()
    const field = (label: string) => within(first).getByText(txt(label)).closest('.og-f')
    expect(field('Заряд на 12:00 за планом')).toHaveTextContent('74 %')
    expect(field('Потрібно на 12:00')).toHaveTextContent('32 %нижня межа 20 %')
    expect(field('Споживання за відключення')).toHaveTextContent('206 кВт·годсереднє за 7 днів плюс запас 20 %')
    expect(within(first).queryByText('Лишиться після')).toBeNull()
    expect(within(first).getByText('Острів на все відключення — генератор не потрібен.')).toBeInTheDocument()
    expect(within(within(first).getByRole('table', { hidden: true })).getByText('Острів на все відключення').closest('tr')).toHaveClass('is-rec')
    expect(screen.queryByText(/на помилку плану/)).toBeNull()
    expect(within(first).getByText(/^Дозаряд після відключення/)).toHaveTextContent('Дозаряд після відключення — 5,00 грн/кВт·год, оцінка.')
    expect(within(first).getByRole('button', { name: '12:00–14:00, вистачить' })).toBeInTheDocument()
    // The later outage has its own line.
    expect(screen.getByLabelText('Відключення завтра 18:00–20:00')).toBeInTheDocument()
    expect(screen.queryByText('за чернеткою, не застосовано')).toBeNull()
  })

  // ems_offgrid_advice.md §10.5, the spec's check: two outages, a line for
  // each; the evening one with the generator advice and both times.
  it('state 2: a line and advice for every outage of the day', () => {
    const day = reserve({ start: '2026-11-30T12:00:00Z', end: '2026-11-30T14:00:00Z', target_pct: 69, plan_soc_start_pct: 90 })
    const eve = reserve({ start: '2026-11-30T16:00:00Z', end: '2026-11-30T20:00:00Z', target_pct: 90, plan_soc_start_pct: 90 })
    const adv = (r: OutageReserve, over: object) => ({
      start: r.start, end: r.end, kind: 'schedule', final: false, soc_pct: 90, recharge_uah_per_kwh: 5, recharge_estimated: false, advice: advice('A'), ...over,
    })
    const short = advice('C')
    short.variants[0] = { ...short.variants[0], feasible: false, why: 'заряду не вистачить до кінця: 90 % мало' }
    short.variants[2] = { ...short.variants[2], switch_at: '2026-11-30T19:23:00Z' }
    view(
      status(true, supply()),
      data([day, eve], {
        outages: [
          adv(day, { end_soc_pct: 41.2 }),
          adv(eve, { advice: short, lasts_until: '2026-11-30T19:11:00Z', plain_until: '2026-11-30T19:50:00Z', start_generator_by: '2026-11-30T18:57:00Z' }),
        ],
      }),
    )
    const noon = within(screen.getByLabelText('Відключення завтра 14:00–16:00'))
    expect(noon.getByText('Вистачить')).toBeInTheDocument()
    expect(noon.getByText(txt('Потрібно на 14:00')).closest('.og-f')).toHaveTextContent('69 %')
    const evening = screen.getByLabelText('Відключення завтра 18:00–22:00')
    expect(within(evening).getByText('Не вистачить')).toBeInTheDocument()
    expect(within(evening).getByText(txt('генератор о 21:23'))).toBeInTheDocument()
    expect(within(evening).getByText('Батареї вистачить').closest('.og-f')).toHaveTextContent('до 21:10із запасом 20 %')
    expect(within(evening).getByText('Мережа за графіком').closest('.og-f')).toHaveTextContent('о 22:00')
    // §10.6 п. 2, 3: the advice is the advised variant, and its generator
    // time is the variant's, with how it is counted.
    expect(within(evening).getByText(txt('Острів, потім генератор — генератор о 21:23, коли заряд дійде до 30 %.'))).toBeInTheDocument()
    expect(within(evening).getAllByText(txt('генератор о 21:23, коли заряд дійде до 30 %'))[0]).toBeInTheDocument()
    // §14 п.18: the charge after it only in the variants.
  })

  // ems_planner_offgrid.md §2.7 and ems_offgrid_advice.md §10.6, ze 01.12
  // 08:00–10:00: snow on the panels, the advice the generator at once.
  it('state 2: the sun the outage is counted with, and the advised variant as the headline', () => {
    const r = reserve({ start: '2026-11-30T06:00:00Z', end: '2026-11-30T08:00:00Z', target_pct: 35, plan_soc_start_pct: 35 })
    const gen = advice('B')
    gen.variants[0] = { ...gen.variants[0], feasible: false, tight: true, why: 'впритул: без запасу вистачає' }
    view(
      status(true, supply()),
      data([r], {
        outages: [
          {
            start: r.start, end: r.end, kind: 'schedule', final: false, soc_pct: 35, recharge_uah_per_kwh: 5, recharge_estimated: false, advice: gen,
            lasts_until: '2026-11-30T06:50:00Z', sun_label: 'без сонця', sun_kwh: 0, forecast_sun_kwh: 190,
          },
        ],
      }),
    )
    const line = screen.getByLabelText('Відключення завтра 08:00–10:00')
    expect(within(line).getByText('Не вистачить')).toBeInTheDocument()
    expect(within(line).getByText('Батареї вистачить').closest('.og-f')).toHaveTextContent('до 08:50')
    // §13 п.36, §14.10 п.105: one time with the plan's sun; no line of the sun.
    expect(within(line).queryByText(/із сонцем за прогнозом/)).toBeNull()
    expect(within(line).queryByText(/^Сонце за відключення/)).toBeNull()
    const table = within(within(line).getByRole('table', { hidden: true }))
    expect(table.getByText('Генератор одразу').closest('tr')).toHaveClass('is-rec')
    expect(within(line).queryByText(/^Острів до .*, потім генератор$/)).toBeNull()
    // §10.6 п. 4: A is tight, not impossible.
    // The mockup v7.5: the tight one has its figures and the tag.
    expect(table.getByText('Впритул').closest('tr')).toHaveTextContent('900 грн0 л270 %')
  })

  it('state 2: the block counts from the draft on the chart, and says so', () => {
    const r = reserve({ plan_soc_start_pct: 74 })
    const d = data([r], {
      outage: { start: r.start, end: r.end, kind: 'schedule', final: false, soc_pct: 74, recharge_uah_per_kwh: 5, recharge_estimated: true, advice: advice('A') },
    })
    const draft = { reserves: [reserve({ plan_soc_start_pct: 25, plan_unserved_kwh: 12.5 })] }
    render(<PowerBlock status={status(true, supply())} timeZone={TZ} data={d} draft={draft} now={now} />)
    expect(screen.getByText('Не вистачить')).toBeInTheDocument()
    expect(screen.getByText('за планом заряду на початок менше потрібного')).toBeInTheDocument()
    expect(screen.getByText(txt('Заряд на 12:00 за планом')).closest('.og-f')).toHaveTextContent('25 %')
    // §13.1 п.32: no «За планом не покрито …» in the fold.
    expect(screen.queryByText(/За планом не покрито/)).toBeNull()
    expect(screen.getByText('за чернеткою, не застосовано')).toBeInTheDocument()
  })

  it('state 2: «лише до» when even the full reserve runs out', () => {
    // §14.10 п.83: the tail's time down to 5 min, as everywhere.
    view(status(true, supply()), data([reserve({ short: true, runs_out_at: '2026-11-30T11:23:00Z', target_pct: 90 })]))
    expect(screen.getByText('Не вистачить')).toBeInTheDocument()
    expect(screen.getByText(txt('батареї лише до 13:20'))).toBeInTheDocument()
    expect(screen.getByText('далі потрібен генератор')).toBeInTheDocument()
  })

  // ems_planner_offgrid.md §2.5, ze 30.11: on the schedule 14:00–16:00,
  // the grid there.
  it('state 2: an outage under way by the schedule that has not come', () => {
    view(status(true, supply()), data([reserve({ not_come: 'відключення 12:00–14:00 за графіком не настало, мережа є' })]))
    expect(screen.getByText(txt('Відключення 12:00–14:00 за графіком не настало, мережа є'))).toBeInTheDocument()
  })

  // §2.5, answer of 03.12.2026: the outage came and the grid is back —
  // one line, no row, no verdict.
  it('state 2: an outage that came and is over before its end', () => {
    const r = reserve({ start: '2026-11-29T17:00:00Z', end: '2026-11-29T20:00:00Z', not_come: 'відключення 19:00–22:00 за графіком: мережа повернулась раніше, о 19:30', grid_back: '2026-11-29T17:30:00Z' })
    view(status(true, supply()), data([r]))
    expect(screen.getByText(txt('Відключення 19:00–22:00 за графіком: мережа повернулась раніше, о 19:30'))).toBeInTheDocument()
    expect(screen.queryByLabelText(/^Відключення /)).toBeNull()
    // §13 п.19: in the status line, and a neutral line in the day's group.
    expect(screen.getByRole('heading', { name: /мережа\sповернулась\sраніше\sза\sграфік$/ })).toBeInTheDocument()
    expect(screen.getByText(txt('Відключення 19:00–22:00 за графіком: мережа повернулась раніше, о 19:30')).closest('.og-grp')).toHaveTextContent(/^Відключення сьогодні, 29\.11/)
  })

  // ze 29.11 19:43, in the island since 18:05: what the page should have said.
  // ems_offgrid_block_ui.md §5, §7.2: the status line with what the
  // grid does, «✓ як треба», the limits, one calm «Порада» when the
  // battery lasts; no tiles, no «не пізніше», the variants folded.
  it('state 3: the status line, the limits and one «Порада»', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T16:05:00Z', switch: 'vsg', switch_label: 'VSG', ess_mode: 'vsg', ess_mode_label: 'VSG', load_kw: 27, autonomy_min: 1352 })
    view(
      status(true, sp),
      data([reserve({ start: '2026-11-29T16:00:00Z', end: '2026-11-29T18:00:00Z' })], {
        live: { online: true, mode: 'island', soc_pct: 86 },
        available: { island_kw: 576, generator_kw: 1598, autonomy_now_min: 1352, start_generator_by: '2026-11-30T16:01:00Z' },
        outage: { start: '2026-11-29T16:00:00Z', end: '2026-11-29T18:00:00Z', kind: 'schedule', final: true, soc_pct: 86, recharge_uah_per_kwh: 5, recharge_estimated: false, advice: advice('A') },
      }),
    )
    const block = screen.getByLabelText('Стан живлення')
    expect(within(block).getByRole('heading', { name: /^Острів\sз\s18:05, 1\sгод\s38\sхв, мережа\sза\sграфіком\sо\s20:00$/ })).toBeInTheDocument()
    expect(within(block).getByText(txt('1 год 38 хв'))).toBeInTheDocument()
    expect(within(block).getByText(txt('мережа за графіком о 20:00'))).toBeInTheDocument()
    expect(within(block).getByText('Перемикач і режим — як треба для острова')).toBeInTheDocument()
    expect(within(block).getByText('як треба')).toBeInTheDocument()
    expect(block.querySelector('.og-lim')).toHaveTextContent('Можна до 576 кВт; із генератором — до 1 598 кВт')
    const tip = within(block).getByLabelText('Порада')
    expect(tip).toHaveClass('is-calm')
    expect(within(tip).getByText('Острів до кінця')).toBeInTheDocument()
    expect(within(tip).getByText('генератор не потрібен')).toBeInTheDocument()
    expect(within(tip).getByLabelText('На скільки вистачить')).toHaveTextContent('Батареї вистачить до мережі о 20:00, із запасом 20 % на навантаження')
    expect(screen.queryByLabelText('Навантаження зараз')).toBeNull()
    expect(screen.queryByText(/не пізніше/)).toBeNull()
    expect(screen.queryByText(/за поточним навантаженням 27 кВт/)).toBeNull()
    expect(within(tip).getByText('Чому і які варіанти').closest('button')).toHaveAttribute('aria-expanded', 'false')
  })

  // §10.6 п. 3, 4, ze 30.11 20:33: one generator time, the advised
  // variant's; each time says how it is counted.
  // ems_offgrid_block_ui.md §7.1, ze 30.11 20:40: the action in words,
  // the big time with its countdown and condition, the verdict with how
  // it is counted; open: who and how word for word, the order of events,
  // the variants, the second figure about the same.
  it('state 3: «Запустити генератор о 21:23», the order of events and the variants', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T16:05:00Z', load_kw: 271, soc_percent: 47, autonomy_min: 151 })
    const c = advice('C')
    c.variants[0] = { ...c.variants[0], feasible: false, cost_uah: null, why: 'впритул' }
    c.variants[2] = { ...c.variants[2], switch_at: '2026-11-29T19:23:00Z' }
    view(
      status(true, sp),
      data([], {
        live: { online: true, mode: 'island' },
        available: { island_kw: 576, generator_kw: 1598, autonomy_now_min: 151, start_generator_by: '2026-11-29T19:56:00Z', hold_kw: 302, hold_until: '2026-11-29T20:00:00Z' },
        outage: {
          start: '2026-11-29T16:00:00Z', end: '2026-11-29T20:00:00Z', kind: 'schedule', final: true, soc_pct: 47, recharge_uah_per_kwh: 5,
          recharge_estimated: false, advice: c, lasts_until: '2026-11-29T19:59:00Z',
        },
      }),
    )
    const tip = screen.getByLabelText('Порада')
    expect(tip).not.toHaveClass('is-calm')
    expect(within(tip).getByText('Запустити генератор')).toBeInTheDocument()
    expect(tip.querySelector('.og-when')).toHaveTextContent('о 21:23')
    expect(within(tip).getByText(txt('через 1 год 40 хв'))).toBeInTheDocument()
    expect(within(tip).getByText('коли заряд дійде до 30 %')).toBeInTheDocument()
    expect(within(tip).getByLabelText('На скільки вистачить')).toHaveTextContent('Батареї вистачить лише до 21:55, із запасом 20 % на навантаження')
    expect(screen.queryByText(/не пізніше/)).toBeNull()
    // §14.10 п.42: nothing opens by itself, the price of the choice too.
    expect(within(tip).getByText('Чому і які варіанти').closest('button')).toHaveAttribute('aria-expanded', 'false')
    expect(
      within(tip).getByText(
        txt("Спершу перемикач на шафі — в OFF: острів зупиниться. Потім запустіть генератор і ввімкніть його вимикач. Коли з'явиться напруга генератора — перемикач у PQ: УЗЕ підлаштується під генератор."),
      ),
    ).toBeInTheDocument()
    const steps = within(tip).getByLabelText('Порядок подій')
    expect(steps).toHaveTextContent(
      /18:05острів19:43зараз21:23генератор, коли заряд дійде до 30 %,спершу перемикач на шафі — в OFF21:55батарея до 20 % \(із запасом\)22:00мережа за графіком/,
    )
    expect([...steps.querySelectorAll('[data-ic]')].map((i) => i.getAttribute('data-ic'))).toEqual(['battery-medium', 'clock', 'engine', 'battery-low', 'lightning'])
    expect(within(tip).getAllByText(txt('генератор о 21:23, коли заряд дійде до 30 %'))).toHaveLength(2)
    expect(tip.querySelector('.og-o-note')).toHaveTextContent(
      'За поточного навантаження 271 кВт вистачить до 22:10, а із запасом 20 % — лише до 21:55; без генератора тримайте навантаження до 302 кВт.',
    )
    expect(within(tip).getByText('Порада дешевша за «Генератор одразу» на 4 000 грн.')).toBeInTheDocument()
    // §13 п.9: the basis is the rows' own; without the outage's reserve there is none.
    expect(within(tip).queryByText(/^Пораховано/)).toBeNull()
  })

  // ems_offgrid_block_ui.md §7.2, §8.2, answers of 03.12.2026: with the
  // deep floor held and lasting, the card says when the charge would end
  // past the grid; the step «заряд 20 %» — its time down to 5 min; a row's box says
  // what it gives even when it lasts.
  it('state 3: the deep floor held — the charge past the grid, the 20 % step', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T16:05:00Z', load_kw: 200, soc_percent: 40, autonomy_min: 90 })
    view(
      status(true, sp),
      data([], {
        live: { online: true, mode: 'island' },
        available: { island_kw: 576, generator_kw: 1598, autonomy_now_min: 90 },
        outage: {
          start: '2026-11-29T16:00:00Z', end: '2026-11-29T18:00:00Z', kind: 'schedule', final: true, soc_pct: 40, recharge_uah_per_kwh: 5,
          recharge_estimated: false, advice: advice('A'), deep_available: true, deep: true, deep_floor_pct: 10,
          floor_until: '2026-11-29T17:54:00Z', charge_until: '2026-11-29T18:31:00Z',
        },
      }),
    )
    const tip = screen.getByLabelText('Порада')
    expect(within(tip).getByLabelText('На скільки вистачить')).toHaveTextContent(
      'Батареї вистачить до мережі о 20:00·, заряду — до 20:30, з розрядом до 10 %, із запасом 20 % на навантаження',
    )
    // §14.10 п.83: the step «заряд 20 %» down to 5 min too.
    expect(within(tip).getByLabelText('Порядок подій')).toHaveTextContent(/19:50заряд 20 %,острів триває: дозвіл до 10 %20:00мережа за графіком/)
  })

  it('state 2: the box says what it gives even when the deep floor lasts', () => {
    const eve = reserve({ start: '2026-11-30T16:00:00Z', end: '2026-11-30T20:00:00Z', target_pct: 90, plan_soc_start_pct: 90 })
    const o = {
      start: eve.start, end: eve.end, kind: 'schedule', final: false, soc_pct: 90, recharge_uah_per_kwh: 5, recharge_estimated: false,
      advice: advice('C'), deep_available: true, deep_floor_pct: 10, lasts_until: '2026-11-30T19:11:00Z', deep_lasts: true, deep_until: '2026-11-30T20:31:00Z',
    }
    render(<PowerBlock status={status(true, supply())} timeZone={TZ} data={data([eve], { outages: [o as never] })} now={now} onDeepDischarge={() => {}} />)
    expect(screen.getByText('З дозволом нижче 20 % вистачить до мережі — без генератора і без зайвої зупинки.')).toBeInTheDocument()
    expect(screen.getByLabelText('Дозволити розряд до 10 % на це відключення, до 22:30')).toBeInTheDocument()
  })

  // §5, §13 п.23, §14.10 п.47: off the grid too, what is wrong stands at
  // the place of «✓ як треба».
  it('island: the restriction at the place of «як треба»', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', switch: 'pq', switch_label: 'PQ', ess_mode: 'vsg', ess_mode_label: 'VSG', restriction: 'перемикач не у VSG, острів зупиняється' })
    view(status(true, sp), data([]))
    const line = screen.getByLabelText('Стан живлення')
    expect(line.querySelector('.og-st-r')).toHaveTextContent('Обмеження: перемикач не у VSG, острів зупиняється')
    expect(within(line).queryByText('як треба')).toBeNull()
  })

  // §14.10 п.49: «Невідомо» with the voltage on an open input — the tile
  // and the card.
  it('«невідомо» with the voltage on an open input: «Повернутись на мережу»', () => {
    const sp = supply({ mode: 'unknown', mode_label: 'Невідомо', inputs: { t1: false, t2: false, rn1: true, rn2: false, section: true, ess: true, gen: false } })
    view(status(true, sp), data([]))
    expect(screen.getByLabelText('Порада')).toHaveTextContent('Повернутись на мережу')
  })

  // §14.10 п.108: the note's time with the УЗЕ's losses and less the sun of
  // the same minute; the sun over most of the load lasts past 4 h.
  it('state 3: the note counts the losses and the sun now', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T16:05:00Z', load_kw: 200, soc_percent: 40, autonomy_min: 151 })
    const c = advice('C')
    c.variants[0] = { ...c.variants[0], feasible: false, cost_uah: null, why: 'впритул' }
    const note = (pvKw: number) => {
      const flow = {
        allocation: { ...NO_DATA_ALLOCATION, status: 'normal' as const, supplyMode: 'island' as const, gridState: 'offline' as const, genState: 'idle' as const, loadKw: 200, pvKw, socPercent: 40 },
        location: null,
        commands: {},
      }
      const d = data([], {
        live: { online: true, mode: 'island', soc_pct: 40 },
        available: { capacity_kwh: 1720, discharge_eta: 0.9555, island_kw: 576, generator_kw: 1598, hold_kw: 302, hold_until: '2026-11-29T20:00:00Z' },
        outage: { start: '2026-11-29T16:00:00Z', end: '2026-11-29T20:00:00Z', kind: 'schedule', final: true, soc_pct: 40, recharge_uah_per_kwh: 5, recharge_estimated: false, advice: c, lasts_until: '2026-11-29T18:55:00Z' },
      })
      const { unmount } = render(<PowerBlock status={status(true, sp)} timeZone={TZ} data={d} now={now} flow={flow} />)
      const text = screen.getByLabelText('Порада').querySelector('.og-o-note')?.textContent?.replace(/\u00a0/g, ' ')
      unmount()
      return text
    }
    // 20 % × 1 720 × 0,9555 ÷ 200 = 98,6 min from 19:43 → 21:20.
    expect(note(0)).toMatch(/^За поточного навантаження 200 кВт вистачить до 21:20, /)
    // ÷ (200 − 150) — over 4 h.
    expect(note(150)).toMatch(/^За поточного навантаження 200 кВт вистачить більш як на 4 год, /)
  })

  // §13 п.17, §14.10 п.54: the grid on an incomer, the data not saying which.
  it('island: the voltage on an incomer not said which — «Напруга на вводі» and the card', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', switch: 'vsg', ess_mode: 'vsg', inputs: { t1: false, t2: false, gen: false, section: true, ess: true }, warning: 'Мережа на вводі є. Спершу зупиніть острів, потім вмикайте ввід' })
    const flow = { allocation: { ...NO_DATA_ALLOCATION, status: 'normal' as const, supplyMode: 'island' as const, gridState: 'offline' as const, genState: 'idle' as const }, location: null, commands: {} }
    render(<PowerBlock status={status(true, sp)} timeZone={TZ} data={data([])} now={now} flow={flow} />)
    expect(screen.getByLabelText('Порада')).toHaveTextContent('Повернутись на мережу')
    expect(document.querySelector('.en-node[data-n="grid"]')).toHaveTextContent(/Напруга на\sвводі/)
  })

  // §13 п.41, §14.10 п.59: the island from 19:35, the outage on the
  // schedule 20:00–22:00 not come yet — it is the one under way.
  it('island just before a scheduled outage: the grid on the schedule, no row of it', () => {
    const r = reserve({ start: '2026-11-29T18:00:00Z', end: '2026-11-29T20:00:00Z' })
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T17:35:00Z', switch: 'vsg', ess_mode: 'vsg', load_kw: 100, autonomy_min: 600 })
    view(
      status(true, sp),
      data([r], {
        live: { online: true, mode: 'island', soc_pct: 80 },
        available: { island_kw: 576, generator_kw: 1598 },
        outage: { start: r.start, end: r.end, kind: 'schedule', final: true, soc_pct: 80, recharge_uah_per_kwh: 5, recharge_estimated: false, advice: advice('A') },
      }),
    )
    expect(screen.getByRole('heading', { name: /мережа\sза\sграфіком\sо\s22:00$/ })).toBeInTheDocument()
    expect(screen.queryByLabelText(/^Відключення /)).toBeNull()
  })

  // §13 п.17, §14.10 п.52: the island IoT2050 holds — the last step by
  // whether the switch's transitions are on.
  it('island IoT2050 holds: the last step back by the switch\'s transitions', () => {
    const inputs = { t1: false, t2: false, rn1: true, rn2: false, section: true, ess: true, gen: false }
    for (const [auto, last] of [
      [true, 'Потім перемикач — на кілька секунд в OFF, далі в PQ: УЗЕ і СЕС підключаться самі за кілька хвилин.'],
      [false, 'Потім перемикач — у PQ, і натисніть «Пуск УЗЕ» і «Пуск СЕС».'],
    ] as const) {
      const sp = supply({ mode: 'island', mode_label: 'Острів', switch: 'vsg', ess_mode: 'vsg', controller: 'ems', inputs, switch_auto: auto })
      const { unmount } = view(status(true, sp, true), data([]))
      const items = [...screen.getByLabelText('Порада').querySelectorAll('.og-bul li')].map((li) => li.textContent?.replace(/\s+/g, ' '))
      expect(items[items.length - 1]).toBe(last)
      unmount()
    }
  })

  // §13.1 п.9: with the voltage on an input, over 45 s without news is no link.
  it('the voltage on an input and no news for over 45 s: no link', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', switch: 'vsg', ess_mode: 'vsg', inputs: { t1: false, t2: false, rn1: true, rn2: false, section: true, ess: true, gen: false } })
    const st = status(true, sp)
    st.heartbeat.updated_at = '2026-11-29T17:42:00Z'
    view(st, data([]))
    expect(screen.getByText('Немає звʼязку з IoT2050')).toBeInTheDocument()
  })

  // §13.1 п.19–21, п.40: rows while an island off the schedule goes on.
  it('off the schedule: a row from the charge now, a row by the plan, a row past the plan', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T10:28:00Z', load_kw: 42, autonomy_min: 900 })
    const a = reserve({ start: '2026-11-29T18:00:00Z', end: '2026-11-29T19:00:00Z' })
    const b = reserve({ start: '2026-11-29T20:00:00Z', end: '2026-11-29T22:00:00Z', plan_soc_start_pct: 90 })
    const c = reserve({ start: '2026-11-30T16:00:00Z', end: '2026-11-30T20:00:00Z' })
    const o = (r: OutageReserve, over: object) => ({ start: r.start, end: r.end, kind: 'schedule', final: false, soc_pct: 62, recharge_uah_per_kwh: 5, recharge_estimated: false, advice: advice('A'), ...over })
    view(
      status(true, sp),
      data([a, b, c], {
        live: { online: true, mode: 'island' },
        unscheduled: [{ hours: 2, advice: advice('A') }],
        outages: [o(a, { from_now: true, start_soc_pct: 50.7 }) as never, o(b, { plan_grid_from: '2026-11-29T18:00:00Z' }) as never],
      }),
    )
    const first = within(screen.getByLabelText('Відключення 20:00–21:00'))
    expect(first.getByText(txt('Пораховано так, ніби мережа не повернеться до 20:00: від заряду зараз.'))).toBeInTheDocument()
    expect(first.getByText(txt('Заряд на 20:00 без мережі')).closest('.og-f')).toHaveTextContent('51 %із запасом 20 %')
    expect(within(screen.getByLabelText('Відключення 22:00–00:00')).getByText(txt('Пораховано за планом: план чекає мережу з 20:00.'))).toBeInTheDocument()
    expect(within(screen.getByLabelText('Відключення завтра 18:00–22:00')).getByText(txt('план на 30.11 — після цін РДН'))).toBeInTheDocument()
  })

  // §14.13 «Як перевірити»: the grid on an incomer — the row by the plan on
  // its condition, what staying costs in one line, no variants table.
  it('the grid on an incomer: the row by the plan, «якщо повернетесь», no variants', () => {
    const inputs = { t1: false, t2: false, rn1: true, rn2: true, section: true, ess: true, gen: false }
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T10:28:00Z', switch: 'vsg', ess_mode: 'vsg', inputs, load_kw: 42, autonomy_min: 900 })
    const b = reserve({ start: '2026-11-29T20:00:00Z', end: '2026-11-29T22:00:00Z', plan_soc_start_pct: 90 })
    const o = { start: b.start, end: b.end, kind: 'schedule', final: false, soc_pct: 90, recharge_uah_per_kwh: 5, recharge_estimated: false, advice: advice('A'),
      plan_grid_from: '2026-11-29T18:00:00Z', if_back: true, stay_until: '2026-11-29T19:27:00Z' }
    view(status(true, sp), data([b], { live: { online: true, mode: 'island' }, unscheduled: [{ hours: 2, advice: advice('A') }], outages: [o as never] }))
    const row = screen.getByLabelText('Відключення 22:00–00:00')
    expect(within(row).getByRole('button')).toHaveAccessibleName(/^22:00–00:00, вистачить, якщо повернетесь на мережу до 20:00/)
    fireEvent.click(within(row).getByRole('button'))
    expect(within(row).getByText(txt('Якщо лишитесь в острові: батареї вистачить до 21:25, далі генератор'))).toBeInTheDocument()
    expect(within(row).queryByText('Варіанти')).toBeNull()
  })

  // §14.10 п.50: without the relays' data there is no §7.5 state and no
  // red strip either.
  it('island §5.2: the warning without the relays is no red strip', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', warning: 'Мережа на вводі є. Спершу зупиніть острів, потім вмикайте ввід' })
    view(status(true, sp), data([]))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByText(/Мережа на вводі є/)).toBeNull()
    expect(screen.getByText('відключення поза графіком, кінець невідомий')).toBeInTheDocument()
  })

  // ems_offgrid_block_ui.md §7.5, §14.8 «Як перевірити», ze 04.12 10:01: the
  // voltage back on input 1, both open — no red strip; one «Порада»,
  // «Повернутись на мережу», the warning word for word, the seconds; the
  // steps back for an island Encombi holds.
  it('island: the grid back on an incomer — «Повернутись на мережу»', () => {
    const inputs = { t1: false, t2: false, rn1: true, rn2: false, section: true, ess: true, gen: false }
    const warning = 'Мережа на вводі є. Спершу зупиніть острів, потім вмикайте ввід. Напруга на вводі тримається 7 с — зачекайте, мережа ще не стабільна'
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T15:48:00Z', switch: 'vsg', switch_label: 'VSG', ess_mode: 'vsg', ess_mode_label: 'VSG', inputs, warning })
    const { rerender } = view(status(true, sp), data([]))
    expect(screen.queryByRole('alert')).toBeNull()
    const tip = screen.getByLabelText('Порада')
    expect(tip).not.toHaveClass('is-calm')
    expect(tip.querySelector('.og-verb')).toHaveTextContent('Повернутись на мережу')
    expect(within(tip).getByText('Мережа на вводі є. Спершу зупиніть острів, потім вмикайте ввід.')).toBeInTheDocument()
    expect(within(tip).getByText('зачекайте, мережа ще не стабільна')).toHaveClass('w')
    expect(tip.querySelector('.og-why')).toHaveTextContent('Напруга на вводі тримається 7 с — зачекайте, мережа ще не стабільна')
    expect(within(tip).getByText('Як повернутись на мережу')).toBeInTheDocument()
    expect(within(tip).getByText('Поставте перемикач на шафі в OFF: острів тримає Encombi, тож кнопка «Зупинка острова» його не зупинить.')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: /відключення\sпоза\sграфіком$/ })).toBeInTheDocument()
    // From 60 s the seconds alone; the IoT2050's own time counts on.
    rerender(<PowerBlock status={status(true, { ...sp, incomer_since: new Date(now.getTime() - 75_000).toISOString() })} timeZone={TZ} data={data([])} now={now} />)
    expect(screen.getByLabelText('Порада').querySelector('.og-why')).toHaveTextContent(/^Напруга на вводі тримається 1 хв 1\d с$/)
  })

  // ems_offgrid_block_ui.md §13 п.17 (proposals): the grid back on an
  // incomer while the generator holds the bus, and with the bus already
  // dead after the island — the same card, its own first line and steps;
  // «OFF» as on the cabinet (§13.1 п.44).
  it('the grid back on an incomer with the generator, and on a dead bus after the island', () => {
    const inputs = { t1: false, t2: false, rn1: true, rn2: false, section: true, ess: true, gen: true }
    const since = new Date(now.getTime() - 75_000).toISOString()
    const gen = supply({ mode: 'generator', mode_label: 'Генератор', ess_mode: 'pq', inputs, incomer_since: since })
    const { unmount } = view(status(true, gen), data([]))
    let tip = screen.getByLabelText('Порада')
    expect(tip.querySelector('.og-verb')).toHaveTextContent('Повернутись на мережу')
    expect(within(tip).getByText('Мережа на вводі є. Спершу зупиніть УЗЕ і генератор, потім вмикайте ввід.')).toBeInTheDocument()
    // §13.1 п.11–13: by the switch under Encombi.
    expect(within(tip).getByText(txt('Поставте перемикач на шафі в OFF: УЗЕ зупиниться.'))).toBeInTheDocument()
    expect(within(tip).getByText(txt('Зупиніть генератор на його панелі й вимкніть вимикач генератора: шина лишиться без живлення до ввімкнення вводу.'))).toBeInTheDocument()
    unmount()
    const dead = supply({ mode: 'blackout', mode_label: 'Знеструмлено', prev_mode: 'island', switch: 'off', switch_label: 'OFF', inputs: { ...inputs, gen: false }, incomer_since: since,
      restriction: 'перемикач в OFF — УЗЕ зупинена' })
    view(status(true, dead), data([]))
    tip = screen.getByLabelText('Порада')
    expect(within(tip).getByText('Острів зупинено: можна вмикати ввід.')).toBeInTheDocument()
    expect(within(tip).queryByText(/Поставте перемикач на шафі в OFF/)).toBeNull()
    expect(within(tip).getByText('Лише тоді вмикайте ввід — кнопкою на самому вимикачі; блокування на неї не діє.')).toBeInTheDocument()
    expect(screen.getByText('Перемикач на шафі').closest('.og-sf')).toHaveTextContent('OFF')
    expect(screen.queryByText(/вимкнено»/)).toBeNull()
    cleanup()
    // §14.10 п.112: dead after the generator — its list's last two.
    view(status(true, { ...dead, prev_mode: 'generator' }), data([]))
    tip = screen.getByLabelText('Порада')
    expect(within(tip).getByText(txt('Лише тоді вмикайте ввід мережі — кнопкою на самому вимикачі; блокування на неї не діє.'))).toBeInTheDocument()
    expect(within(tip).queryByText(/Зупиніть генератор/)).toBeNull()
  })

  // ems_offgrid_block_ui.md §5, §3: from the generator the limit now,
  // then with the battery; under it what the battery lasts if the
  // generator stops; the advice the charge target.
  it('with the generator: the limits, what it lasts without the generator, the charge target', () => {
    const sp = supply({ mode: 'generator', mode_label: 'Генератор', gen_power_kw: 300, gen_load_pct: 41, load_kw: 250, soc_percent: 60, autonomy_min: 155 })
    view(
      status(true, sp),
      data([], {
        live: { online: true, mode: 'generator' },
        available: { island_kw: 576, generator_kw: 1598 },
        gen_charge: { target_kw: 480, why: 'заряд від генератора дешевший', gen_charge_uah_per_kwh: 4, recharge_uah_per_kwh: 6 },
      }),
    )
    expect(document.querySelector('.og-lim')).toHaveTextContent('Можна до 734 кВт; з УЗЕ — до 1 598 кВт')
    expect(screen.getByText(txt('Якщо генератор зупинити — батареї вистачить на 2 год 35 хв'))).toBeInTheDocument()
    const tip = screen.getByLabelText('Порада')
    expect(within(tip).getByText('Заряд від генератора до 480 кВт')).toBeInTheDocument()
    expect(within(tip).getByText('заряд від генератора дешевший')).toBeInTheDocument()
  })

  // §10.7, «Як перевірити»: the generator, the battery and the PV
  // stopped, 400 kW — the diagram on the right with the equipment's own
  // state, the generator's loading under it, no load card, the advice to
  // start the battery first.
  it('with the generator and the battery stopped: the diagram, its words, the advice', () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-01T11:31:00Z'))
    onTestFinished(() => void vi.useRealTimers())
    const sp = supply({ mode: 'generator', mode_label: 'Генератор', ess_mode: 'stopped', ess_mode_label: 'зупинена', gen_power_kw: 400, gen_load_pct: 54, load_kw: 400, soc_percent: 90, autonomy_min: 180 })
    const flow = {
      allocation: {
        ...NO_DATA_ALLOCATION, status: "normal" as const, observedAt: new Date(), loadKw: 400, loadState: 'consuming' as const,
        supplyMode: 'generator' as const, gridState: 'offline' as const, genKw: 400, genState: 'running' as const, genLoadingPct: 54,
        essStopped: true, pvRatedKw: 0, socPercent: 90,
      },
      location: { latitude: 50.4, longitude: 30.5 },
      commands: {},
    }
    render(
      <PowerBlock
        status={status(true, sp)}
        timeZone={TZ}
        now={new Date('2026-12-01T11:31:00Z')}
        flow={flow}
        onOpenSystem={() => {}}
        data={data([], { live: { online: true, mode: 'generator' }, available: { island_kw: 576, generator_kw: 734, autonomy_now_min: 180 }, gen_charge: { target_kw: 220, why: 'дозавантаження', gen_charge_uah_per_kwh: 4, recharge_uah_per_kwh: 6 } })}
      />,
    )
    const diagram = document.querySelector('.og-en') as HTMLElement
    expect(within(diagram).getByRole('link', { name: 'Відкрити «Систему»' })).toBeInTheDocument()
    expect(within(diagram).getByText(/Енергія зараз/)).toHaveTextContent('Енергія зараз · 13:31')
    expect(diagram).toHaveTextContent(
      'Генератор працює, 400 кВт: 54 %, мінімум 30 %, найдешевше 60–70 %. Споживання 400 кВт. УЗЕ зупинена; заряд 90 %, межа 20 %; без генератора вистачить на 3 год за поточних 400 кВт. СЕС зупинена. Мережі немає.',
    )
    expect(diagram).toHaveTextContent('54 % · мінімум 30 % найдешевше 60–70 %')
    expect(screen.queryByLabelText('Навантаження зараз')).toBeNull()
    expect(screen.getByText('Можна до 734 кВт')).toBeInTheDocument()
    expect(screen.queryByText(/до 0 кВт/)).toBeNull()
    const tip = screen.getByLabelText('Порада')
    expect(within(tip).getByText('Пуск УЗЕ з генератором')).toBeInTheDocument()
    expect(within(tip).getByText('УЗЕ зупинена')).toBeInTheDocument()
    expect(within(tip).getByText('Як запустити і повернутись на мережу')).toBeInTheDocument()
    expect(within(tip).getByText('Кнопка «Пуск УЗЕ з генератором» — на локальній консолі IoT2050.')).toBeInTheDocument()
    expect(screen.queryByText(/Заряд від генератора/)).toBeNull()
  })

  // ems_offgrid_block_ui.md §7.3, ze 01.12 13:31: stopped by a check — it
  // says so, in yellow only those words, and why.
  it('with the generator and the battery stopped by a check', () => {
    const sp = supply({ mode: 'generator', mode_label: 'Генератор', ess_mode: 'stopped', ess_mode_label: 'зупинена', controller: 'ems', controller_label: 'EMS (запис увімкнено)', soc_percent: 90 })
    const st = status(true, sp, true)
    st.health!.write = { ...st.health!.write, state: 'stopped', reason: 'УЗЕ не виконує команду: факт −218,1 кВт, команда −230,3 кВт', stopped_at: '2026-11-29T11:10:00Z' } as never
    view(st, data([], { live: { online: true, mode: 'generator' } }))
    const tip = screen.getByLabelText('Порада')
    expect(within(tip).getByText('зупинена захистом')).toHaveClass('warn')
    expect(tip).toHaveTextContent('УЗЕ зупинена захистом о 13:10: УЗЕ не виконує команду: факт −218,1 кВт, команда −230,3 кВт')
    expect(screen.getByText('IoT2050, запис увімкнено')).toBeInTheDocument()
    expect(screen.queryByText(/EMS/)).toBeNull()
  })

  // ems_offgrid_block_ui.md §13 п.41, §14.9 п.31: an island off the
  // schedule runs into a scheduled outage within its 2 hours — the advice
  // to that one's end, no «до мережі», no row of its own; one later is its
  // own row, counted from the charge now.
  it('off the schedule: a scheduled outage inside the 2 hours, and one later', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T10:28:00Z', load_kw: 42 })
    const soon = reserve({ start: '2026-11-29T18:00:00Z', end: '2026-11-29T20:00:00Z' })
    const late = reserve({ start: '2026-11-30T06:00:00Z', end: '2026-11-30T08:00:00Z' })
    const o = (r: OutageReserve, over: object) => ({
      start: r.start, end: r.end, kind: 'schedule', soc_pct: 81, recharge_uah_per_kwh: 5, recharge_estimated: false, advice: advice('A'), ...over,
    })
    view(
      status(true, sp),
      data([soon, late], { live: { online: true, mode: 'island' }, outages: [o(soon, { final: true, merged: true, advice: short() }), o(late, { final: false, from_now: true })] as never, outage: o(soon, { final: true, merged: true, advice: short() }) as never }),
    )
    const tip = screen.getByLabelText('Порада')
    expect(tip.querySelector('.og-why')).toHaveTextContent(/^Батареї вистачить до 22:00 — кінця відключення за графіком/)
    expect(screen.queryByText(/до мережі/)).toBeNull()
    expect(within(tip).getAllByText(txt('не вистачить до 22:00')).length).toBeGreaterThan(0)
    expect(within(tip).getAllByText(txt('не потрібен: до 22:00 заряд не дійде до 30 %')).length).toBeGreaterThan(0)
    expect(screen.queryByLabelText('Відключення 20:00–22:00')).toBeNull()
    expect(screen.getByRole('heading', { name: /відключення\sпоза\sграфіком, кінець\sневідомий$/ })).toBeInTheDocument()
    expect(within(screen.getByLabelText('Відключення завтра 08:00–10:00')).getByText(txt('Пораховано так, ніби мережа не повернеться до 08:00: від заряду зараз.'))).toBeInTheDocument()
  })

  it('off the schedule: the advice for each possible length', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', load_kw: 100, autonomy_min: 600 })
    view(
      status(true, sp),
      data([], { live: { online: true, mode: 'island' }, available: { island_kw: 576, generator_kw: 1598, autonomy_plan_min: 900 }, unscheduled: [{ hours: 1, advice: advice('A') }, { hours: 2, advice: advice('A') }, { hours: 4, advice: short() }] }),
    )
    // ems_offgrid_block_ui.md §13 п.18, п.41, §13.1 п.7–8: the card on 2
    // hours, its true time to 20 %, what it is counted for; the variants
    // for 1, 2 and 4 hours in the fold, after «Хто і як» and the steps.
    const tip = screen.getByLabelText('Порада')
    expect(tip.querySelector('.og-verb')).toHaveTextContent('Острів до кінця')
    expect(tip.querySelector('.og-why')).toHaveTextContent('Батареї вистачить більш як на 4 год, із запасом 20 % на навантаження')
    expect(tip.querySelector('.og-why-n.is-line')).toHaveTextContent('Порада — якщо мережі не буде 2 год.')
    expect(within(tip).getByLabelText('Порядок подій')).toBeInTheDocument()
    expect([...tip.querySelectorAll('.og-opts > .og-sec-h')].map((h) => h.textContent?.replace(/\u00a0/g, ' '))).toEqual(['Якщо мережі не буде 1 год', 'Якщо мережі не буде 2 год', 'Якщо мережі не буде 4 год'])
    expect(screen.getByRole('heading', { name: /відключення\sпоза\sграфіком, кінець\sневідомий$/ })).toBeInTheDocument()
    // §13 п.44: the tables' own grid, now + N h.
    expect(tip.querySelector('.og-why')).not.toHaveTextContent(/до мережі о/)
    expect(within(tip).getAllByText(txt('не вистачить до мережі о 23:43')).length).toBeGreaterThan(0)
  })

  it('«невідомо» with the inputs showing no grid is still the grid gone', () => {
    const sp = supply({ mode: 'unknown', mode_label: 'Невідомо', inputs: { t1: false, t2: false, rn1: false, rn2: false, section: true, ess: true } })
    view(status(true, sp), data([]))
    expect(screen.getByRole('heading', { name: /^Без\sмережі · режим\sневідомий/ })).toBeInTheDocument()
  })

  // §10.5 п. 6: short at 20 %, the line says what 10 % would give and
  // offers the permission; allowed, it says so, and that a new island
  // then waits for the charge.
  // ems_offgrid_block_ui.md §8: before the tick what it gives, the label
  // in its words with its time, the note; ticked, the row says so and the
  // time is to 10 %; not taken by the IoT2050 yet, it says that instead.
  it('state 2: the permission to go down to 10 % on one outage', () => {
    const eve = reserve({ start: '2026-11-30T16:00:00Z', end: '2026-11-30T20:00:00Z', target_pct: 90, plan_soc_start_pct: 90 })
    const base = {
      start: eve.start, end: eve.end, kind: 'schedule', final: false, soc_pct: 90, recharge_uah_per_kwh: 5, recharge_estimated: false,
      advice: advice('C'), deep_available: true, deep_floor_pct: 10, restart_min_pct: 25,
    }
    const note = 'Без дозволу острів зупиняється на 20 %; 5 % — межа виробника. Дозвіл діє лише на це відключення.'
    const toggled: boolean[] = []
    const show = (o: Record<string, unknown>, onDeep?: (on: boolean) => void) =>
      render(
        <PowerBlock
          status={status(true, supply())}
          timeZone={TZ}
          data={data([eve], { outages: [{ ...base, ...o } as never] })}
          now={now}
          onDeepDischarge={onDeep ? (_, on) => onDeep(on) : undefined}
        />,
      )
    const row = () => screen.getByLabelText('Відключення завтра 18:00–22:00')

    let r = show({ lasts_until: '2026-11-30T19:11:00Z', deep_lasts: true }, (on) => toggled.push(on))
    expect(screen.getByText('З дозволом нижче 20 % вистачить до мережі — без генератора і без зайвої зупинки.')).toBeInTheDocument()
    expect(screen.getByText(note)).toBeInTheDocument()
    fireEvent.click(screen.getByLabelText(/^Дозволити розряд до 10 % на це відключення$/))
    expect(toggled).toEqual([true])
    r.unmount()

    r = show({ lasts_until: '2026-11-30T19:11:00Z', deep_until: '2026-11-30T19:42:00Z' }, () => {})
    expect(screen.getByText(txt('І з дозволом нижче 20 % до 22:00 не вистачить — генератор однаково потрібен.'))).toBeInTheDocument()
    expect(screen.getByLabelText('Дозволити розряд до 10 % на це відключення, до 21:40')).toBeInTheDocument()
    r.unmount()

    r = show({ deep: true, lasts_until: '2026-11-30T19:40:00Z', plain_until: '2026-11-30T19:55:00Z' }, () => {})
    expect(within(row()).getByText('розряд до 10 % дозволено')).toBeInTheDocument()
    expect(screen.getByText('Час генератора той самий: дозвіл не змінює порога переходу на генератор.')).toBeInTheDocument()
    expect(within(row()).getByText('Батареї вистачить').closest('.og-f')).toHaveTextContent('до 21:40з розрядом до 10 %, із запасом 20 %')
    expect(screen.queryByText(/З дозволом нижче|І з дозволом нижче/)).toBeNull()
    expect(screen.getByLabelText(/^Дозволити розряд до 10 % на це відключення$/)).toBeChecked()
    r.unmount()

    r = show({ deep: true, deep_pending: true, lasts_until: '2026-11-30T19:11:00Z', deep_lasts: true }, () => {})
    const waiting = screen.getByLabelText(/^Дозволити розряд до 10 % на це відключення/)
    expect(waiting).toBeChecked()
    expect(waiting.closest('label')).toHaveTextContent('чекає підтвердження пристрою')
    // §11, the mockup v7.5 state 12: the mark and the hint stay while it waits.
    expect(within(row()).getByText('розряд до 10 % дозволено')).toBeInTheDocument()
    expect(screen.getByText('З дозволом нижче 20 % вистачить до мережі — без генератора і без зайвої зупинки.')).toBeInTheDocument()
    r.unmount()

    // Without a way to edit the plan: the row says it, no checkbox.
    r = show({ deep: true, end_soc_pct: 12 })
    expect(screen.getByText('розряд до 10 % дозволено')).toBeInTheDocument()
    // §14.10 п.98: no line of the charge after it.
    expect(screen.queryByText(/до дозаряду новий острів не почати/)).toBeNull()
    expect(screen.queryByLabelText(/Дозволити розряд до 10 %/)).toBeNull()
    r.unmount()

    // The IoT2050 does not hold 10 % yet: nothing of it shows.
    show({ deep_available: false, lasts_until: '2026-11-30T19:11:00Z', deep_lasts: true }, () => {})
    expect(screen.queryByText(/З дозволом нижче/)).toBeNull()
    expect(screen.queryByLabelText(/Дозволити розряд до 10 %/)).toBeNull()
  })

  // ems_offgrid_block_ui.md §8.5: the tick takes the lines above the
  // checkbox away; at the page's top nothing scrolls, so a space holds the
  // checkbox under the pointer until the pointer leaves the group.
  it('§8.5: the checkbox stays under the pointer', () => {
    const eve = reserve({ start: '2026-11-30T16:00:00Z', end: '2026-11-30T20:00:00Z', target_pct: 90, plan_soc_start_pct: 90 })
    const base = {
      start: eve.start, end: eve.end, kind: 'schedule', final: false, soc_pct: 90, recharge_uah_per_kwh: 5, recharge_estimated: false,
      advice: advice('A'), deep_available: true, deep_floor_pct: 10, restart_min_pct: 25, lasts_until: '2026-11-30T19:11:00Z',
    }
    let above = 100
    const pad = () => parseFloat(document.querySelector<HTMLElement>('[data-anchor-pad]')?.style.height ?? '0') || 0
    const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(() => ({ top: above + pad() }) as DOMRect)
    const scroll = vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
    onTestFinished(() => {
      rect.mockRestore()
      scroll.mockRestore()
    })
    const Desk = () => {
      const [deep, setDeep] = useState(false)
      const o = deep ? { ...base, deep: true } : { ...base, deep_lasts: true }
      return (
        <PowerBlock
          status={status(true, supply())}
          timeZone={TZ}
          data={data([eve], { outages: [o as never] })}
          now={now}
          onDeepDischarge={(_, on) => {
            above = 60 // the hint over the checkbox goes
            setDeep(on)
          }}
        />
      )
    }
    render(<Desk />)
    const box = screen.getByLabelText(/^Дозволити розряд до 10 % на це відключення$/)
    fireEvent.click(box)
    expect(box).toBeChecked()
    expect(pad()).toBe(40)
    // The same checkbox, not drawn anew: the focus stays on it.
    expect(screen.getByLabelText(/^Дозволити розряд до 10 % на це відключення$/)).toBe(box)
    fireEvent.pointerLeave(box.closest('.og-chk') as HTMLElement)
    expect(pad()).toBe(0)
  })

  // ems_offgrid_block_ui.md §11: the tick's new verdict is said once the
  // plan has counted it, then the region is empty again after 7 s; a fold
  // opened by hand stays open after a reload.
  it('§11: the tick said once, the fold remembered', () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    onTestFinished(() => {
      vi.useRealTimers()
      localStorage.clear()
    })
    const eve = reserve({ start: '2026-11-30T11:00:00Z', end: '2026-11-30T14:00:00Z', target_pct: 90, plan_soc_start_pct: 90 })
    const base = {
      start: eve.start, end: eve.end, kind: 'schedule', final: false, soc_pct: 90, recharge_uah_per_kwh: 5, recharge_estimated: false,
      advice: advice('C'), deep_available: true, deep_floor_pct: 10, restart_min_pct: 25,
    }
    const Desk = () => {
      const [deep, setDeep] = useState(false)
      const o = deep ? { ...base, deep: true, lasts_until: '2026-11-30T13:40:00Z' } : { ...base, lasts_until: '2026-11-30T13:20:00Z', deep_until: '2026-11-30T13:40:00Z' }
      return <PowerBlock status={status(true, supply())} timeZone={TZ} data={data([eve], { outages: [o as never] })} now={now} onDeepDischarge={(_, on) => setDeep(on)} />
    }
    const { unmount } = render(<Desk />)
    const row = screen.getByLabelText('Відключення завтра 13:00–16:00')
    const status_ = within(row).getByRole('status')
    expect(status_).toBeEmptyDOMElement()
    fireEvent.click(screen.getByLabelText(/^Дозволити розряд до 10 % на це відключення/))
    expect(status_).toHaveTextContent(
      'Батареї вистачить до 15:40, з розрядом до 10 %, із запасом 20 %. Час генератора той самий: дозвіл не змінює порога переходу на генератор.',
    )
    act(() => void vi.advanceTimersByTime(7_000))
    expect(status_).toBeEmptyDOMElement()
    fireEvent.click(screen.getByLabelText(/^Дозволити розряд до 10 % на це відключення/))
    expect(status_).toHaveTextContent('Батареї вистачить до 15:20, із запасом 20 %.')

    const fold = () => screen.getByLabelText('Відключення завтра 13:00–16:00').querySelector('.og-row') as HTMLElement
    expect(fold()).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(fold())
    unmount()
    render(<Desk />)
    expect(fold()).toHaveAttribute('aria-expanded', 'true')
  })

  // offgrid §5.2: the permission the IoT2050 holds now, as it says it.
  it('state 3: the deep floor allowed for this outage', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T16:05:00Z', soc_floor_pct: 10,
      deep_discharge: { floor_pct: 10, source: 'plan', window: '18:00–22:00', by: 'energy@ze', label: 'Розряд до 10 % дозволено на 18:00–22:00' } })
    view(status(true, sp), data([]))
    // §14.10 п.100: the permission in force is in the conclusion and on the
    // panel, no line of its own.
    expect(screen.queryByText(/Розряд до 10 % дозволено на/)).toBeNull()
  })

  // ems_offgrid_block_ui.md §3: «тримайте не більше» only when opened,
  // on «Острів до кінця»; yellow under the load now.
  // §1 п.21, the mockup's state 23: the advice counted at another minute
  // than the panel names its own load and minute.
  it('state 3: the advice of another minute says its load and minute', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T16:05:00Z', load_kw: 34, autonomy_min: 2000 })
    const outage = {
      start: '2026-11-29T16:00:00Z', end: '2026-11-29T20:00:00Z', kind: 'schedule', final: true, soc_pct: 89, recharge_uah_per_kwh: 5,
      recharge_estimated: false, advice: advice('A'),
    }
    const d = data([], { now: '2026-11-29T17:38:00Z', live: { online: true, mode: 'island', load_kw: 36 }, available: { island_kw: 576, generator_kw: 1598, autonomy_now_min: 1900, hold_kw: 487 }, outage })
    view(status(true, sp), d)
    expect(document.querySelector('.og-o-note')).toHaveTextContent('За навантаження 36 кВт о 19:38 вистачить більш як на 4 год; без генератора тримайте навантаження до 487 кВт.')
  })

  it('state 3: the load the charge lasts the outage at, only when opened', () => {
    const sp = supply({ mode: 'island', mode_label: 'Острів', mode_since: '2026-11-29T16:05:00Z', load_kw: 300, autonomy_min: 90 })
    const avail = { island_kw: 576, generator_kw: 1598, autonomy_now_min: 90, hold_kw: 240, hold_until: '2026-11-29T20:00:00Z' }
    const outage = {
      start: '2026-11-29T16:00:00Z', end: '2026-11-29T20:00:00Z', kind: 'schedule', final: true, soc_pct: 40, recharge_uah_per_kwh: 5,
      recharge_estimated: false, advice: advice('B'), lasts_until: '2026-11-29T19:10:00Z',
    }
    view(status(true, sp), data([], { live: { online: true, mode: 'island' }, available: avail, outage }))
    const tip = screen.getByLabelText('Порада')
    expect(tip.querySelector('.og-verb')).toHaveTextContent('Генератор одразу')
    const hold = within(tip).getAllByLabelText('Тримайте навантаження')[0]
    expect(hold.closest('.og-panel')).toBeInTheDocument()
    expect(hold).toHaveTextContent('без генератора тримайте навантаження до 240 кВт')
    expect(hold).not.toHaveTextContent('зараз')
    expect(hold).toHaveClass('warn')
  })

  // ems_offgrid_island_generator.md §5.1: «Пуск острова» under way — the
  // step, how long, 44361 and the island facts (§5.1 after 30.11).
  it('shows the island entry step while the IoT2050 runs it', () => {
    const entry = {
      step: 'bs_one', label: 'Чорний старт', seconds: 42, typical: 'зазвичай 2–3 хв', black_start: true, black_start_status: 1, black_start_label: 'іде підготовка',
      pcs_mode: 'VSG', ess_running: true, bus_voltage_v: 231,
    }
    const restriction = 'острів запускається з локальної консолі'
    view(status(true, supply({ mode: 'blackout', mode_label: 'Знеструмлено', island_entry: entry, restriction })), data([]))
    expect(screen.getByLabelText('Крок входу в острів')).toHaveTextContent(
      'Чорний старт, 42 с (зазвичай 2–3 хв) · стан: іде підготовка (44361 = 1) · режим PCS: VSG · перетворювачі працюють · шина 231 В',
    )
    // §14.10 п.117: the entry's line says the state, no «Обмеження».
    expect(screen.queryByText(/^Обмеження/)).toBeNull()
  })

  // ems_pv_underperformance_alarm.md §5: the alarm on the block, on the
  // grid and off it; gone once cleared.
  it('says the PV forecast is not coming true while the alarm is up', () => {
    const alarm = { active: true, since: '2026-11-29T15:10:00Z', fact_kw: 40, forecast_kw: 310, text: 'СЕС дає 40 кВт при прогнозі 310 кВт уже 30 хвилин.' }
    const { unmount } = view(status(true, supply()), data([], { pv_alarm: alarm }))
    const note = screen.getByLabelText('Прогноз СЕС')
    expect(note).toHaveTextContent('Прогноз СЕС сьогодні не справджується (з 17:10). СЕС дає 40 кВт при прогнозі 310 кВт уже 30 хвилин.')
    unmount()
    const off = view(status(true, supply({ mode: 'island', mode_label: 'Острів' })), data([], { pv_alarm: alarm }))
    expect(screen.getByLabelText('Прогноз СЕС')).toBeInTheDocument()
    off.unmount()
    view(status(true, supply()), data([], { pv_alarm: { ...alarm, active: false } }))
    expect(screen.queryByLabelText('Прогноз СЕС')).toBeNull()
  })
})
