import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { EdgeSupply } from '../control/controlClient'
import { NO_DATA_ALLOCATION, type LiveAllocation } from '../dashboard/transforms/liveAllocation'
import { EnergyPanel } from './EnergyPanel'
import { flowSpeed, motionSetting, setMotionSetting } from './energyMotion'
import { FORM, flowPaths, wires, type Port } from './energyWires'

const TZ = 'Europe/Kyiv'
const ze = { latitude: 50.4, longitude: 30.5 }
const sp = (over: Partial<EdgeSupply>): EdgeSupply =>
  ({ mode: 'island', gen_min_pct: 30, gen_best_pct: [60, 70], soc_floor_pct: 20, ...over }) as unknown as EdgeSupply
const alloc = (over: Partial<LiveAllocation>): LiveAllocation => ({ ...NO_DATA_ALLOCATION, status: 'normal', genState: 'idle', ...over })
const inputs = (t1: boolean, t2: boolean, gen: boolean) => ({ t1, t2, gen, rn1: t1, rn2: t2, section: true, ess: true })
const node = (c: HTMLElement, k: string) => c.querySelector(`.en-node[data-n="${k}"]`) as HTMLElement

describe('EnergyPanel', () => {
  // ems_offgrid_block_ui.md §6, the island 30.11 20:40 as the mockup: the
  // text says every node, both incomers and the generator's breaker.
  it('the island: the battery holds the bus, the grid gone, every knife open', () => {
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'island', essKw: 270, essState: 'discharging', loadKw: 270, loadState: 'consuming', socPercent: 44.6, gridState: 'offline', pvRatedKw: 0 })}
        location={ze}
        sp={sp({ inputs: inputs(false, false, false) })}
        timeZone={TZ}
        now={new Date('2026-11-30T18:40:00Z')}
      />,
    )
    expect(screen.getByText(/Енергія зараз/)).toHaveTextContent('Енергія зараз · 20:40')
    expect(container.querySelector('.vh')).toHaveTextContent(
      'УЗЕ: острів, тримає шину; розряд 270 кВт; заряд 45 %, межа 20 %. Споживання 270 кВт. СЕС: ніч. Генератор не працює, вимикач генератора вимкнено. Мережі немає; ввід 1 вимкнено, ввід 2 вимкнено.',
    )
    const ess = node(container, 'ess')
    expect(ess).toHaveClass('is-on')
    expect(ess).toHaveAttribute('data-flow', 'to')
    expect(ess).toHaveTextContent('УЗЕОстрів: тримає шинуРозряд 270 кВтзаряд 45 % межа 20 %')
    expect(node(container, 'gen')).toHaveClass('is-slim')
    expect(node(container, 'gen')).toHaveAttribute('data-brk', 'open')
    expect(node(container, 'gen')).toHaveTextContent('ГенераторНе працює')
    expect([...container.querySelectorAll('.en-in')].map((i) => [i.textContent?.replace(/\u00a0/g, ' '), i.getAttribute('data-brk')])).toEqual([
      ['ввід 1', 'open'],
      ['ввід 2', 'open'],
    ])
    // Phosphor icons in every node.
    expect([...container.querySelectorAll('.en-h [data-ic]')].map((i) => i.getAttribute('data-ic'))).toEqual(['sun', 'engine', 'battery-medium', 'buildings', 'lightning'])
  })

  // ems_offgrid_block_ui.md §14.12 п.8: what the battery lasts, in every
  // state, under the charge and in the text.
  it('the battery node: what it lasts on the island, on the grid, to the deep floor, at the floor', () => {
    const island = (over: Partial<EdgeSupply>) =>
      render(
        <EnergyPanel
          allocation={alloc({ supplyMode: 'island', essKw: 44, essState: 'discharging', loadKw: 44, loadState: 'consuming', socPercent: 87, gridState: 'offline', pvRatedKw: 0 })}
          location={ze}
          sp={sp({ inputs: inputs(false, false, false), soc_percent: 87, load_kw: 44, ...over })}
          timeZone={TZ}
          now={new Date('2026-12-09T17:00:00Z')}
        />,
      )
    let r = island({ autonomy_min: 1510 })
    expect(r.container.querySelector('.en-last')).toHaveTextContent('вистачить на 25 год за поточних 44 кВт')
    expect(r.container.querySelector('.vh')).toHaveTextContent('УЗЕ: острів, тримає шину; розряд 44 кВт; заряд 87 %, межа 20 %; вистачить на 25 год за поточних 44 кВт.')
    r.unmount()
    r = island({ autonomy_min: 1700, soc_floor_pct: 10, deep_discharge: { floor_pct: 10, source: 'plan', label: 'x' } })
    expect(r.container.querySelector('.en-last')).toHaveTextContent('вистачить на 28 год за поточних 44 кВт (до 10 %)')
    r.unmount()
    r = island({ autonomy_min: 95 })
    expect(r.container.querySelector('.en-last')).toHaveTextContent('вистачить на 1 год 35 хв')
    r.unmount()
    r = island({ autonomy_min: 3000 })
    expect(r.container.querySelector('.en-last')).toHaveTextContent('вистачить понад 2 доби')
    r.unmount()
    r = island({ soc_percent: 20, autonomy_min: undefined })
    expect(r.container.querySelector('.en-last')).toHaveTextContent('заряд на межі')
    expect(r.container.querySelector('.en-last')).toHaveClass('is-w')
    r.unmount()
    r = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'grid', loadKw: 75, loadState: 'consuming', gridKw: 75, gridState: 'importing', socPercent: 90 })}
        location={ze}
        sp={sp({ mode: 'grid', inputs: inputs(true, false, false), soc_percent: 90, load_kw: 75, autonomy_min: 905 })}
        timeZone={TZ}
        now={new Date('2026-12-09T17:00:00Z')}
      />,
    )
    expect(r.container.querySelector('.en-last')).toHaveTextContent('якщо мережа зникне — на 15 год за поточних 75 кВт')
    r.unmount()
    // Charging: no line.
    r = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'grid', loadKw: 75, essKw: 100, essState: 'charging', loadState: 'consuming', gridKw: 175, gridState: 'importing', socPercent: 60 })}
        location={ze}
        sp={sp({ mode: 'grid', inputs: inputs(true, false, false), soc_percent: 60, load_kw: 75, autonomy_min: 500 })}
        timeZone={TZ}
        now={new Date('2026-12-09T17:00:00Z')}
      />,
    )
    expect(r.container.querySelector('.en-last')).toBeNull()
  })

  // §14.10 п.118–119: a dead bus by day — the sun «Зупинена», not «Працює»;
  // the battery «Чорний старт» while the entry runs, «Зупинена» after it.
  it('a dead bus: the sun stopped by day, the battery in its black start', () => {
    const dead = (over: Partial<EdgeSupply>) =>
      render(
        <EnergyPanel
          allocation={alloc({ supplyMode: 'blackout', gridState: 'offline', pvRatedKw: 780, socPercent: 70 })}
          location={ze}
          sp={sp({ mode: 'blackout', inputs: inputs(false, false, false), ...over })}
          timeZone={TZ}
          now={new Date('2026-12-09T09:44:00Z')}
        />,
      )
    let r = dead({ ess_mode: 'stopped', island_entry: { step: 'black_start', label: 'Чорний старт', seconds: 40, black_start: true } })
    expect(node(r.container, 'pv')).toHaveTextContent('СЕСЗупинена')
    expect(node(r.container, 'ess')).toHaveTextContent('УЗЕЧорний старт')
    r.unmount()
    r = dead({ ess_mode: 'stopped' })
    expect(node(r.container, 'ess')).toHaveTextContent('УЗЕЗупинена')
  })

  // The grid 01.12 06:00: the import through incomer 1, its knife closed.
  it('the grid: the incomer that carries the power closed, the current through it', () => {
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'grid', loadKw: 278, loadState: 'consuming', gridKw: 278, gridState: 'importing', socPercent: 90 })}
        location={ze}
        sp={sp({ mode: 'grid', inputs: inputs(true, false, false) })}
        timeZone={TZ}
        now={new Date('2026-12-01T04:00:00Z')}
      />,
    )
    expect(node(container, 'grid')).toHaveTextContent('МережаІмпорт 278 кВтввід 1ввід 2')
    expect(container.querySelector('.en-in[data-in="1"]')).toHaveAttribute('data-flow', 'to')
    expect(container.querySelector('.en-in[data-in="2"]')).toHaveAttribute('data-brk', 'open')
    expect(node(container, 'ess')).toHaveTextContent('УЗЕОчікуєзаряд 90 % межа 20 %')
    expect(container.querySelector('.vh')).toHaveTextContent('Мережа: імпорт 278 кВт через ввід 1; ввід 1 увімкнено, ввід 2 вимкнено.')
  })

  // 5 % is red; the generator at work says its loading under the node.
  it('the deep floor and the generator at work', () => {
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'generator', genKw: 400, genState: 'running', loadKw: 400, loadState: 'consuming', socPercent: 90, gridState: 'offline', essStopped: true })}
        location={ze}
        sp={sp({ mode: 'generator', soc_floor_pct: 5, gen_load_pct: 54, inputs: inputs(false, false, true) })}
        essWarn
        timeZone={TZ}
        now={new Date('2026-12-01T11:31:00Z')}
      />,
    )
    expect(screen.getByText('Зупинена')).toHaveClass('is-w')
    expect(container.querySelector('.en-soc-b .err')).toHaveTextContent('5 %')
    expect(node(container, 'gen')).toHaveTextContent('ГенераторПрацює 400 кВт54 % · мінімум 30 % найдешевше 60–70 %')
    expect(node(container, 'gen')).toHaveAttribute('data-brk', 'closed')
    expect(container.querySelector('.vh')).toHaveTextContent(
      'Генератор працює, 400 кВт: 54 %, мінімум 30 %, найдешевше 60–70 %; вимикач генератора увімкнено. Споживання 400 кВт. УЗЕ зупинена; заряд 90 %, межа 5 %.',
    )
  })

  // ems_offgrid_block_ui.md §6: the incomers are the site's parameter; one
  // incomer is one feeder, «ввід».
  it('one incomer by the site', () => {
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'grid', loadKw: 100, loadState: 'consuming', gridKw: 100, gridState: 'importing', socPercent: 90 })}
        location={ze}
        sp={sp({ mode: 'grid', inputs: inputs(true, false, false) })}
        incomers={1}
        timeZone={TZ}
        now={new Date('2026-12-01T04:00:00Z')}
      />,
    )
    expect([...container.querySelectorAll('.en-in')].map((i) => i.textContent)).toEqual(['ввід'])
    expect(container.querySelector('.vh')).toHaveTextContent('Мережа: імпорт 100 кВт, ввід увімкнено.')
  })
})

// The wires from measured ports (the mockup's drawScheme).
describe('wires', () => {
  const port = (k: string, side: 'l' | 'r', top: number, bot: number, over: Partial<Port> = {}): Port => ({
    k,
    side,
    flow: 'off',
    brk: '',
    top,
    bot,
    y: (top + bot) / 2,
    x: side === 'l' ? 140 : 215,
    ...over,
  })
  const parse = (svg: string) => {
    const doc = new DOMParser().parseFromString('<svg xmlns="http://www.w3.org/2000/svg">' + svg + '</svg>', 'image/svg+xml')
    return doc.documentElement
  }
  const num = (el: Element, a: string) => Number(el.getAttribute(a))

  it('the island: an arrow into the bus from the battery and out to the load; every open knife clear of its bar', () => {
    const N = [
      port('pv', 'l', 0, 22),
      port('gen', 'l', 28, 50, { brk: 'open' }),
      port('ess', 'l', 56, 140, { flow: 'to' }),
      port('load', 'r', 0, 62, { flow: 'from' }),
      port('grid1', 'r', 60, 140, { brk: 'open', y: 100, fixed: true }),
      port('grid2', 'r', 60, 140, { brk: 'open', y: 120, fixed: true }),
    ]
    const svg = parse(wires(N, FORM.roomy))
    expect(svg.querySelectorAll('.en-ah')).toHaveLength(2)
    const blades = [...svg.querySelectorAll('.en-blade')]
    expect(blades.map((b) => b.getAttribute('data-state'))).toEqual(['open', 'open', 'open'])
    for (const b of blades) {
      const bar = svg.querySelector(`[data-k="${b.getAttribute('data-k')}"][data-part="bar"]`) as Element
      // Stroke edge to stroke edge: the blade 2.5 px, the bar 2 px.
      const gap = Math.hypot(num(b, 'x2') - num(bar, 'x1'), num(b, 'y2') - num(bar, 'y1')) - (2.5 + 2) / 2
      expect(gap).toBeGreaterThanOrEqual(2)
    }
    // §6: no right port faces a left one across the bus (≥ 16 px).
    const y = (k: string) => num(svg.querySelector(`[data-k="${k}"][data-part="feeder"]`) as Element, 'y1')
    for (const r of ['load', 'grid1', 'grid2']) for (const l of ['pv', 'gen', 'ess']) expect(Math.abs(y(r) - y(l))).toBeGreaterThanOrEqual(16)
  })

  it('the generator alone feeding the load: straight across, its knife closed and lit', () => {
    const N = [
      port('pv', 'l', 0, 22),
      port('gen', 'l', 28, 100, { flow: 'to', brk: 'closed' }),
      port('ess', 'l', 106, 140),
      port('load', 'r', 40, 90, { flow: 'from' }),
      port('grid1', 'r', 96, 140, { brk: 'open', y: 118, fixed: true }),
    ]
    const svg = parse(wires(N, FORM.compact))
    const feeder = (k: string) => svg.querySelector(`[data-k="${k}"][data-part="feeder"]`) as Element
    expect(num(feeder('gen'), 'y1')).toBe(num(feeder('load'), 'y1'))
    const blade = svg.querySelector('[data-k="gen"][data-part="blade"]') as Element
    expect(blade.getAttribute('class')).toBe('en-k is-on en-blade')
    expect(blade.getAttribute('data-state')).toBe('closed')
  })
})

// ems_offgrid_block_ui.md §6 «Рух енергії»: the paths the energy takes,
// the speed by the power, the user's setting.
describe('motion', () => {
  const port = (k: string, side: 'l' | 'r', y: number, over: Partial<Port> = {}): Port => ({
    k, side, flow: 'off', brk: '', top: y - 20, bot: y + 20, y, x: side === 'l' ? 140 : 215, ...over,
  })
  it('the island: from the battery into the bus, up the bus, out to the load; nothing idle moves', () => {
    const N = [
      port('pv', 'l', 10),
      port('gen', 'l', 40, { brk: 'open' }),
      port('ess', 'l', 100, { flow: 'to', kw: 270 }),
      port('load', 'r', 20, { flow: 'from', kw: 270 }),
      port('grid1', 'r', 120, { brk: 'open', fixed: true }),
    ]
    wires(N, FORM.roomy)
    const fl = flowPaths(N, 3.5)
    expect(fl.map((f) => f.k)).toEqual(['ess', 'load', 'bus:load-ess'])
    const bus = fl.find((f) => f.bus)!
    expect(bus.y0).toBeGreaterThan(bus.y1 as number) // up the bus, to the load
    expect(fl.every((f) => f.kw === 270)).toBe(true)
  })
  it('the speed grows with the power by its logarithm', () => {
    expect(flowSpeed(0.4)).toBe(0)
    expect(flowSpeed(1)).toBe(12)
    expect(Math.round(flowSpeed(5))).toBe(20)
    expect(Math.round(flowSpeed(36))).toBe(31)
    expect(Math.round(flowSpeed(270))).toBe(41)
    expect(flowSpeed(5000)).toBe(48)
  })
  it('«Рух на схемі» is on until the user turns it off', () => {
    localStorage.removeItem('ems.motion')
    expect(motionSetting()).toBe(true)
    setMotionSetting(false)
    expect(motionSetting()).toBe(false)
    const { container } = render(
      <EnergyPanel allocation={alloc({ supplyMode: 'grid', loadKw: 10, loadState: 'consuming', gridKw: 10, gridState: 'importing' })} location={ze} timeZone={TZ} now={new Date()} />,
    )
    expect(container.querySelector('figure')).toHaveAttribute('data-motion', 'off')
    setMotionSetting(true)
    localStorage.removeItem('ems.motion')
  })
})

// ems_offgrid_block_ui.md §7.5, ЖЕ 04.12 10:01: voltage back on input 1,
// both inputs open — the tile says where, the feeder to its switch is
// live up to the fixed contact, the switches stand nearer the bus, no
// arrow and no beads on it.
describe('voltage back on an input', () => {
  const inputsV = (rn1: boolean, rn2: boolean, t1 = false) => ({ t1, t2: false, gen: false, rn1, rn2, section: true, ess: true })
  const show = (rn1: boolean, rn2: boolean, incomers?: number, t1 = false) =>
    render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'island', essKw: 9, essState: 'discharging', loadKw: 47, loadState: 'consuming', pvKw: 37, socPercent: 87, gridState: 'offline' })}
        location={ze}
        sp={sp({ inputs: inputsV(rn1, rn2, t1) })}
        incomers={incomers}
        timeZone={TZ}
        now={new Date('2026-12-04T08:01:00Z')}
      />,
    )
  it('input 1: «Напруга на вводі 1» in amber, its line a shade stronger', () => {
    const { container } = show(true, false)
    const st = node(container, 'grid').querySelector('.en-st') as HTMLElement
    expect(st).toHaveTextContent('Напруга на вводі 1')
    expect(st).toHaveClass('is-w', 'is-wr')
    expect(container.querySelector('.en-in[data-in="1"]')).toHaveClass('is-v')
    expect(container.querySelector('.en-in[data-in="2"]')).not.toHaveClass('is-v')
    expect(container.querySelector('.vh')).toHaveTextContent('Мережа: напруга на вводі 1; ввід 1 вимкнено, ввід 2 вимкнено.')
  })
  it('both inputs, one input, and none once an input is closed', () => {
    expect(node(show(true, true).container, 'grid')).toHaveTextContent('Напруга на обох вводах')
    expect(node(show(true, false, 1).container, 'grid').querySelector('.en-st')).toHaveTextContent('Напруга на вводі')
    // Another input closed: the open one under voltage is drawn as any open one (instance в)).
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'grid', loadKw: 50, loadState: 'consuming', gridKw: 50, gridState: 'importing' })}
        location={ze}
        sp={sp({ mode: 'grid', inputs: inputsV(true, true, true) })}
        timeZone={TZ}
        now={new Date()}
      />,
    )
    expect(node(container, 'grid')).toHaveTextContent('Імпорт 50 кВт')
    expect(container.querySelector('.en-in.is-v')).toBeNull()
  })
  it('the wires: the live feeder to the fixed contact, the switches nearer the bus, no arrow', () => {
    const port = (k: string, side: 'l' | 'r', y: number, over: Partial<Port> = {}): Port => ({
      k, side, flow: 'off', brk: '', top: y - 20, bot: y + 20, y, x: side === 'l' ? 140 : 215, ...over,
    })
    const N = [
      port('ess', 'l', 100, { flow: 'to', kw: 9 }),
      port('load', 'r', 20, { flow: 'from', kw: 47 }),
      port('grid1', 'r', 120, { brk: 'open', fixed: true, v: true }),
      port('grid2', 'r', 140, { brk: 'open', fixed: true }),
    ]
    const doc = new DOMParser().parseFromString('<svg xmlns="http://www.w3.org/2000/svg">' + wires(N, FORM.roomy) + '</svg>', 'image/svg+xml')
    const feeder = doc.querySelector('[data-k="grid1"][data-part="feeder"][data-v="1"]') as Element
    expect(feeder.getAttribute('class')).toBe('en-w is-v')
    expect(Math.abs(Number(feeder.getAttribute('x2')) - Number(feeder.getAttribute('x1')))).toBe(FORM.roomy.C0 + FORM.roomy.VSH)
    expect(doc.querySelector('[data-k="grid1"][data-part="bar"]')?.getAttribute('class')).toBe('en-k is-v')
    expect(doc.querySelector('[data-k="grid2"][data-part="feeder"]')?.getAttribute('class')).toBe('en-w')
    expect(doc.querySelectorAll('[data-k^="grid"][data-part="arrow"]')).toHaveLength(0)
  })

  // The mockup v7.5, «Панель енергії: інші підписи» 1 and 4: what feeds the
  // bus first, the larger first, then the load, then what it feeds, then
  // the nodes at rest; a charging battery «заряджається»; no PV reading.
  it('says the panel in the mockup\'s order, the charging battery and the PV without data', () => {
    const { container, unmount } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'grid', pvKw: 320, pvState: 'generating', pvRatedKw: 432, pvToLoadKw: 120, pvToEssKw: 150, pvToGridKw: 50, essKw: 150, essState: 'charging', loadKw: 120, loadState: 'consuming', socPercent: 62, gridKw: 50, gridState: 'exporting' })}
        location={ze}
        sp={sp({ mode: 'grid', inputs: inputs(true, false, false) })}
        timeZone={TZ}
        now={new Date('2026-12-01T10:00:00Z')}
      />,
    )
    expect(container.querySelector('.vh')?.textContent?.replace(/\u00a0/g, ' ')).toBe(
      'СЕС працює, 320 кВт. Споживання 120 кВт. УЗЕ заряджається, 150 кВт; заряд 62 %, межа 20 %. Мережа: експорт 50 кВт через ввід 1; ввід 1 увімкнено, ввід 2 вимкнено. Генератор не працює, вимикач генератора вимкнено.',
    )
    unmount()
    const four = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'generator', genKw: 400, genState: 'running', genToLoadKw: 400, pvMissing: true, loadKw: 400, loadState: 'consuming', socPercent: 90, gridState: 'offline' })}
        commands={{ ess: 'starting' }}
        location={ze}
        sp={sp({ mode: 'generator', gen_load_pct: 54, inputs: inputs(false, false, true) })}
        timeZone={TZ}
        now={new Date('2026-12-01T11:40:00Z')}
      />,
    )
    expect(node(four.container, 'pv')).toHaveTextContent('СЕСНемає даних')
    expect(four.container.querySelector('.vh')?.textContent?.replace(/\u00a0/g, ' ')).toMatch(/^Генератор працює, 400 кВт.*Споживання 400 кВт\. УЗЕ запускається; заряд 90 %, межа 20 %\. СЕС: немає даних\. Мережі немає/)
  })

  // §14.10 п.70: no current data — every node says so, no numbers.
  it('without current data every node says «Немає даних»', () => {
    const { container } = render(
      <EnergyPanel allocation={NO_DATA_ALLOCATION} location={ze} sp={sp({ mode: 'grid', inputs: inputs(true, false, false) })} timeZone={TZ} now={new Date('2026-12-01T10:00:00Z')} />,
    )
    for (const k of ['pv', 'ess', 'load', 'grid']) expect(node(container, k)).toHaveTextContent('Немає даних')
    expect(container.querySelector('.en-num')).toBeNull()
    expect(container.querySelector('.vh')?.textContent).toBe('Споживання: немає даних. УЗЕ: немає даних. СЕС: немає даних. Генератор: немає даних. Мережа: немає даних.')
  })

  // §14.10 п.71, 73: on a site with Encombi the generator is always there —
  // «Немає даних» when its data are stale; at work without the IoT2050's
  // inputs, its loading and breaker from Encombi in the cloud.
  it('the generator without fresh data, and from the cloud\'s Encombi data', () => {
    const stale = render(
      <EnergyPanel allocation={alloc({ supplyMode: 'grid', genState: 'stale', loadKw: 100, loadState: 'consuming' })} location={ze} sp={sp({ mode: 'grid' })} timeZone={TZ} now={new Date('2026-12-01T10:00:00Z')} />,
    )
    expect(node(stale.container, 'gen')).toHaveTextContent('ГенераторНемає даних')
    stale.unmount()
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'generator', genKw: 400, genState: 'running', genLoadingPct: 54.4, genBreakerOn: true, genToLoadKw: 400, loadKw: 400, loadState: 'consuming', gridState: 'offline' })}
        location={ze}
        sp={sp({ mode: 'generator' })}
        timeZone={TZ}
        now={new Date('2026-12-01T11:31:00Z')}
      />,
    )
    expect(node(container, 'gen')).toHaveAttribute('data-brk', 'closed')
    expect(node(container, 'gen')).toHaveTextContent(/54\s%\s·\sмінімум\s30\s%/)
  })

  // §13.1 п.28, п.34, п.30, §14.10 п.106 («інші підписи» 5 і 6).
  it('the generator by its breaker or over 5 кВт; nothing seen — «Немає даних» and the knives unknown', () => {
    const closed = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'grid', genState: 'idle', genKw: 0, pvKw: 35, pvState: 'generating', pvRatedKw: 432, loadKw: 35, loadState: 'consuming', gridState: 'offline' })}
        location={ze}
        sp={sp({ mode: 'island', inputs: inputs(false, false, true) })}
        timeZone={TZ}
        now={new Date('2026-12-01T09:40:00Z')}
      />,
    )
    expect(node(closed.container, 'gen')).toHaveTextContent('ГенераторПрацює')
    expect(node(closed.container, 'gen')).not.toHaveTextContent('кВт')
    expect(closed.container.querySelector('.vh')?.textContent).toContain('Генератор працює, вимикач генератора увімкнено.')
    closed.unmount()
    const blind = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: null, genState: null, socPercent: 58, loadKw: 0, loadState: 'idle', gridState: 'idle' })}
        location={ze}
        sp={sp({ mode: 'unknown' })}
        incomers={2}
        timeZone={TZ}
        now={new Date('2026-12-01T17:15:00Z')}
      />,
    )
    for (const k of ['gen', 'grid', 'load']) expect(node(blind.container, k)).toHaveTextContent('Немає даних')
    expect([...blind.container.querySelectorAll('.en-in')].map((i) => i.textContent?.replace(/\u00a0/g, ' '))).toEqual(['ввід 1', 'ввід 2'])
    expect(blind.container.querySelector('.vh')?.textContent?.replace(/\u00a0/g, ' ')).toBe(
      'Споживання: немає даних. УЗЕ очікує; заряд 58 %, межа 20 %. СЕС: ніч. Генератор: немає даних. Мережа: немає даних; стан вимикачів невідомий.',
    )
  })
})
