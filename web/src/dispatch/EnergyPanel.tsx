// EnergyPanel is the block's «Енергія зараз» (ems_offgrid_block_ui.md §6)
// as the approved mockup draws it: our sources in a column on the left —
// the sun, the generator, the battery — the load over the grid on the
// right, a short bus between. The nodes are tiles; the bus, the feeders,
// the knives and the arrows are drawn over them from their real boxes,
// so a tile that grows keeps its wire. The same data and words as
// «Система» (ems_offgrid_advice.md §10.7).

import { Fragment, useId, useLayoutEffect, useRef, type ReactNode } from 'react'
import type { EdgeSupply } from '../control/controlClient'
import type { LiveAllocation } from '../dashboard/transforms/liveAllocation'
import { essStatus, pvStatus, sunUp, type FlowCommands, type Location } from '../dashboard/transforms/nodeStatus'
import { Ic, type IconName } from './blockIcons'
import { clock } from './offgridText'
import { useTypography } from './offgridTypo'
import { batteryIcon, lastsWords, voltageUnplaced } from './power'
import { flowDraw, useMotionSetting, watch } from './energyMotion'
import { FORM, flowPaths, q, wires, type Brk, type Flow, type Port } from './energyWires'

// ACTIVE: a flow under it is drawn idle; the battery's own threshold is
// ± 2 кВт, «Очікує» (ems_offgrid_advice.md §10.7).
const ACTIVE_KW = 0.5
// GEN_WORKS_KW: over it the generator «Працює» where its breaker is not seen (§13.1 п.34).
const GEN_WORKS_KW = 5
const ESS_REST_KW = 2
const NB = '\u00a0'

type Props = {
  allocation: LiveAllocation
  commands?: FlowCommands
  location: Location | null
  sp?: EdgeSupply
  // essWarn: the battery waits for a person (stopped by a check).
  essWarn?: boolean
  // incomers: the site's grid incomers, 1 or 2; absent = as the inputs show.
  incomers?: number
  timeZone: string
  now: Date
  // onOpen: the whole panel is one link to «Система» (§3, mockup v7.4).
  onOpen?: () => void
  // genByPower: Encombi does not see the generator's breaker on this site;
  // its knife follows the power (§13.1 п.29).
  genByPower?: boolean
}

type Input = { n: number; name: string; brk: Brk; flow?: Flow; v?: boolean }
type NodeData = {
  icon?: IconName
  flow?: Flow
  status?: string
  warn?: boolean
  lead?: ReactNode
  verb?: string
  kw?: number
  note?: ReactNode[]
  soc?: number
  // lasts: «вистачить на …» under the charge (§14.12).
  lasts?: { text: string; warn?: boolean }
  brk?: Brk
  inputs?: Input[]
  // wrap: a long state may break between its words («Напруга на вводі 1»).
  wrap?: boolean
}
type Key = 'pv' | 'gen' | 'ess' | 'load' | 'grid'

const META: Record<Key, { name: string; icon: IconName; side: 'l' | 'r' }> = {
  pv: { name: 'СЕС', icon: 'sun', side: 'l' },
  gen: { name: 'Генератор', icon: 'engine', side: 'l' },
  ess: { name: 'УЗЕ', icon: 'battery-medium', side: 'l' },
  load: { name: 'Споживання', icon: 'buildings', side: 'r' },
  grid: { name: 'Мережа', icon: 'lightning', side: 'r' },
}

const round = (v: number) => Math.round(Math.abs(v))
const kwText = (v: number) => round(v).toLocaleString('uk-UA') + NB + 'кВт'

// lead: «Острів: тримає шину» with what it does unbroken.
function lead(text: string): ReactNode {
  const i = text.indexOf(': ')
  if (i < 0) return text
  return (
    <>
      {text.slice(0, i + 1)} <span className="t">{text.slice(i + 2)}</span>
    </>
  )
}

function Node({ k, d, floor }: { k: Key; d: NodeData; floor?: number }) {
  const m = META[k]
  const on = !!d.flow
  return (
    <div
      className={'en-node ' + (on ? 'is-on' : 'is-off is-slim')}
      data-n={k}
      data-side={m.side}
      data-flow={on ? d.flow : 'off'}
      data-kw={on ? (d.kw ?? 0) : 0}
      data-brk={d.brk}
    >
      <span className="en-h">
        <Ic n={d.icon ?? m.icon} />
        <span>{m.name}</span>
      </span>
      {d.status && <span className={'en-st' + (d.warn ? ' is-w' : '') + (d.wrap ? ' is-wr' : '')}>{d.status}</span>}
      {d.lead && <span className="en-lead">{d.lead}</span>}
      {on && d.kw !== undefined && (
        <span className="en-r">
          {d.verb && <span className="en-verb">{d.verb}</span>}
          {d.verb && (/\s(до|о|з)$/.test(d.verb) ? NB : ' ')}
          <span className="en-kw">{round(d.kw).toLocaleString('uk-UA')}</span>
          {NB}
          <span className="en-u">кВт</span>
        </span>
      )}
      {d.note && (
        <span className="en-n">
          {d.note.map((x, i) => (
            <Fragment key={i}>
              {i > 0 && ' '}
              <span className="en-nl">{x}</span>
            </Fragment>
          ))}
        </span>
      )}
      {d.soc !== undefined && (
        <span className="en-soc">
          <span className="en-soc-a">
            заряд <b className="en-soc-v">{d.soc + NB + '%'}</b>
          </span>{' '}
          {floor !== undefined && (
            <span className="en-soc-b">
              межа {floor <= 5 ? <span className="err">{floor + NB + '%'}</span> : floor + NB + '%'}
            </span>
          )}
        </span>
      )}
      {d.lasts && <span className={'en-last' + (d.lasts.warn ? ' is-w' : '')}>{d.lasts.text}</span>}
      {d.inputs && d.inputs.length > 0 && (
        <span className="en-ins">
          {d.inputs.map((i) => (
            <span
              key={i.n}
              className={'en-in' + (i.flow ? ' is-on' : d.wrap && i.v ? ' is-v' : '')}
              data-v={d.wrap && i.v ? '1' : undefined}
              data-in={i.n}
              data-brk={i.brk}
              data-flow={i.flow ?? 'off'}
              data-kw={i.flow && d.kw ? Math.round((d.kw / (d.inputs ?? []).filter((x) => x.flow).length) * 10) / 10 : 0}
            >
              {i.name}
            </span>
          ))}
        </span>
      )}
    </div>
  )
}

// drawScheme measures the tiles of one scheme and draws its wires.
function drawScheme(dia: HTMLElement) {
  const svg = dia.querySelector('.en-wires')
  const B = dia.getBoundingClientRect()
  if (!svg || !B.width) return
  const dcs = getComputedStyle(dia)
  const form = (dcs.getPropertyValue('--form').trim() || 'roomy') as keyof typeof FORM
  // A sub-form may shorten the blade and the arrow (the narrowest phones).
  const F = { ...(FORM[form] ?? FORM.roomy) }
  const bl = parseFloat(dcs.getPropertyValue('--blade'))
  const ah = parseFloat(dcs.getPropertyValue('--ah'))
  if (bl) F.L = bl
  if (ah) F.AH = ah
  const shown = (c: Element | null): c is Element => !!c && getComputedStyle(c).display !== 'none'
  // The middle of a line's first row: a wrapped line still meets text.
  const mid = (c: Element) => {
    const b = c.getBoundingClientRect()
    const lh = parseFloat(getComputedStyle(c).lineHeight)
    return (lh && b.height > lh * 1.5 ? b.top + lh / 2 : (b.top + b.bottom) / 2) - B.top
  }
  const N: Port[] = []
  dia.querySelectorAll<HTMLElement>('.en-node').forEach((el) => {
    const r = el.getBoundingClientRect()
    const side = el.dataset.side === 'l' ? 'l' : 'r'
    const k = el.dataset.n ?? ''
    const x = side === 'l' ? r.right - B.left : r.left - B.left
    const top = r.top - B.top
    const bot = r.bottom - B.top
    const ins = el.querySelectorAll<HTMLElement>('.en-in')
    if (k === 'grid' && ins.length > 0) {
      ins.forEach((li) =>
        N.push({
          k: 'grid' + li.dataset.in,
          side,
          flow: (li.dataset.flow as Flow | 'off') || 'off',
          kw: Number(li.dataset.kw) || 0,
          brk: (li.dataset.brk as Brk) || '',
          v: li.dataset.v === '1',
          top,
          bot,
          y: mid(li),
          x,
          fixed: true,
        }),
      )
      return
    }
    let y = (top + bot) / 2
    let lines: number[] | null = null
    // A text row on a narrow panel is tapped at one of its lines.
    if (form === 'narrow' && el.classList.contains('is-slim')) {
      lines = ['.en-st', '.en-h', '.en-soc']
        .map((s) => el.querySelector(s))
        .filter(shown)
        .map(mid)
      if (lines.length > 0) y = lines[0]
    }
    N.push({ k, side, flow: (el.dataset.flow as Flow | 'off') || 'off', kw: Number(el.dataset.kw) || 0, brk: (el.dataset.brk as Brk) || '', top, bot, y, lines, x })
  })
  svg.setAttribute('viewBox', `0 0 ${q(B.width)} ${q(B.height)}`)
  svg.setAttribute('data-form', form)
  svg.innerHTML = wires(N, F)
  const R = (parseFloat(dcs.getPropertyValue('--bead')) || 7) / 2
  flowDraw(dia, svg.querySelector('.en-flow'), flowPaths(N, R), 'en')
}

export function EnergyPanel({ allocation: a, commands, location, sp, essWarn, incomers: count, timeZone, now, onOpen, genByPower }: Props) {
  const dia = useRef<HTMLDivElement>(null)
  // The block's typography on the panel's own words too (§12.1 criterion 2).
  const typoRef = useTypography<HTMLElement>()
  const srId = useId()
  const motion = useMotionSetting()
  // The motion follows the scheme while it is on screen.
  useLayoutEffect(() => {
    const d = dia.current
    return d ? watch(d) : undefined
  }, [])
  // Every render may move a tile; a resize of the scheme or of a tile too.
  useLayoutEffect(() => {
    const d = dia.current
    if (!d) return
    drawScheme(d)
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => drawScheme(d))
    ro.observe(d)
    d.querySelectorAll('.en-node').forEach((n) => ro.observe(n))
    return () => ro.disconnect()
  })

  const night = location ? !sunUp(now, location) : null
  const inputs = sp?.inputs
  const two = count !== undefined ? count === 2 : !!inputs && 't2' in inputs
  // §13.1 п.30, §14.10 п.106: no Encombi data and no IoT2050 inputs — the
  // breakers, the inputs and the generator are not seen.
  const blind = !!sp && !inputs && (a.genState === null || a.genState === 'stale') && a.status !== 'no_data'
  // The IoT2050's input first, else Encombi's bits in the cloud (§14.10 п.73),
  // else, where Encombi does not see it, by the power (§13.1 п.29).
  const genBreaker = inputs && 'gen' in inputs ? !!inputs.gen : (a.genBreakerOn ?? (genByPower ? a.genKw > GEN_WORKS_KW : undefined))
  // §13.1 п.28, п.34: «Працює» by the breaker where it is seen, else over
  // 5 кВт; the number and the motion from 0,5 кВт.
  const genRuns = a.genState !== null && a.genState !== 'stale' && (genBreaker !== undefined ? genBreaker : a.genKw > GEN_WORKS_KW)
  const genOn = genRuns && a.genKw > ACTIVE_KW
  const pvOn = a.pvKw > ACTIVE_KW
  const essMoving = a.essKw > ESS_REST_KW && a.essState !== 'idle'
  const charging = a.essState === 'charging'
  const loadOn = a.loadKw > ACTIVE_KW
  const gridOff = a.gridState === 'offline' || (sp !== undefined && sp.mode !== 'grid' && sp.mode !== 'unknown')
  const importing = !gridOff && a.gridState === 'importing' && a.gridKw > ACTIVE_KW
  const exporting = !gridOff && a.gridState === 'exporting' && a.gridKw > ACTIVE_KW
  const gridFlow: Flow | undefined = importing ? 'to' : exporting ? 'from' : undefined
  const floor = sp?.soc_floor_pct
  // §14.10 п.118–119: on a dead bus the sun's inverters are out by day, and
  // a stopped battery never «Очікує»; «Пуск острова» under way is its own word.
  const deadBus = sp?.mode === 'blackout' || !!sp?.island_entry
  const pvRaw = pvStatus(a, commands, night)
  const pvState = deadBus && !pvOn && pvRaw === 'Працює' ? 'Зупинена' : pvRaw
  const essRaw = essStatus(a, commands)
  const essState =
    sp?.island_entry && !essMoving ? 'Чорний старт' : essRaw === 'Очікує' && sp?.ess_mode === 'stopped' ? 'Зупинена' : essRaw
  const lasts = blind ? undefined : lastsWords(sp, a.loadKw, a.pvKw, charging && essMoving)
  const soc = a.socPercent !== null ? Math.round(a.socPercent) : undefined
  const brk = (on: boolean): Brk => (on ? 'closed' : 'open')

  const ins: Input[] = blind
    ? (two || count === undefined ? [1, 2] : [1]).map((n) => ({ n, name: count === 1 ? 'ввід' : 'ввід ' + n, brk: 'unknown' as Brk, v: false }))
    : inputs
    ? two
      ? [
          { n: 1, name: 'ввід 1', brk: brk(!!inputs.t1), flow: inputs.t1 ? gridFlow : undefined, v: !!inputs.rn1 },
          { n: 2, name: 'ввід 2', brk: brk(!!inputs.t2), flow: inputs.t2 ? gridFlow : undefined, v: !!inputs.rn2 },
        ]
      : [{ n: 1, name: 'ввід', brk: brk(!!inputs.t1), flow: inputs.t1 ? gridFlow : undefined, v: !!inputs.rn1 || !!inputs.rn2 }]
    : []
  // §7.5: voltage back on an input, every input open — where, in amber.
  const vIns = ins.filter((i) => i.v)
  const gridV =
    !gridFlow && voltageUnplaced(sp) && ins.every((i) => i.brk === 'open')
      ? 'Напруга на' + NB + 'вводі'
      : !gridFlow && vIns.length > 0 && ins.every((i) => i.brk === 'open')
      ? ins.length === 1
        ? 'Напруга на' + NB + 'вводі'
        : vIns.length === ins.length
          ? 'Напруга на' + NB + 'обох вводах'
          : 'Напруга на' + NB + 'вводі' + NB + vIns[0].n
      : undefined
  const nodes: Partial<Record<Key, NodeData>> = {
    // §14 п.23: «Працює …» or «Обмежена до …» by the ceiling 40378, the
    // number in its place.
    pv: pvOn ? { flow: 'to', verb: pvState.startsWith('Обмежена') ? 'Обмежена до' : 'Працює', kw: a.pvKw } : { status: pvState },
    ess: {
      icon: batteryIcon(soc),
      ...(essMoving
        ? { flow: charging ? 'from' : 'to', verb: charging ? 'Заряд' : 'Розряд', kw: a.essKw, lead: essState !== 'Заряд' && essState !== 'Розряд' ? lead(essState) : undefined }
        : { status: essState, warn: essWarn }),
      soc,
      lasts,
    },
    load: blind ? { status: 'Немає даних' } : loadOn ? { flow: 'from', kw: a.loadKw } : { status: 'немає' },
    grid: {
      ...(blind
        ? { status: 'Немає даних' }
        : gridFlow
        ? { flow: gridFlow, verb: importing ? 'Імпорт' : 'Експорт', kw: a.gridKw }
        : gridV
          ? { status: gridV, warn: true, wrap: true }
          : { status: gridOff ? 'Мережі немає' : 'обміну немає' }),
      inputs: ins,
    },
  }
  // On a site with Encombi the node is always there; without fresh data it
  // says so (§13 п.16, §14.10 п.71).
  const genPct = sp?.gen_load_pct ?? (a.genLoadingPct !== null ? Math.round(a.genLoadingPct) : undefined)
  if (sp && (a.genState === null || a.genState === 'stale')) nodes.gen = { status: 'Немає даних', brk: blind ? 'unknown' : undefined }
  else if (a.genState !== null || genBreaker !== undefined)
    nodes.gen = genOn
      ? {
          flow: 'to',
          verb: 'Працює',
          kw: a.genKw,
          brk: genBreaker === undefined ? undefined : brk(genBreaker),
          note:
            genPct !== undefined && sp
              ? [
                  genPct + NB + '%' + NB + '· мінімум' + NB + sp.gen_min_pct + NB + '%',
                  <>
                    найдешевше <span className="t">{sp.gen_best_pct[0] + '–' + sp.gen_best_pct[1] + NB + '%'}</span>
                  </>,
                ]
              : undefined,
        }
      : { status: genRuns ? 'Працює' : 'Не працює', brk: genBreaker === undefined ? undefined : brk(genBreaker) }
  // §13 п.16, §14.10 п.70: no current data — no state nobody measured.
  const none = a.status === 'no_data'
  if (none)
    for (const k of Object.keys(nodes) as Key[]) {
      const d = nodes[k] as NodeData
      nodes[k] = { status: 'Немає даних', icon: d.icon, inputs: d.inputs }
    }

  // The text alternative: what feeds the bus first, then the load, then
  // the rest (§6).
  const NAMES: Record<Key, string> = { pv: 'СЕС', gen: 'Генератор', ess: 'УЗЕ', load: 'Споживання', grid: 'Мережа' }
  const said: Record<Key, string> = none
    ? (Object.fromEntries((Object.keys(NAMES) as Key[]).map((k) => [k, nodes[k] ? NAMES[k] + ': немає даних.' : ''])) as Record<Key, string>)
    : {
    ess:
      (essMoving && essState === 'Заряд'
        ? 'УЗЕ заряджається, ' + kwText(a.essKw)
        : essMoving
        ? 'УЗЕ: ' + essState.toLowerCase().replace(': ', ', ') + (essState === 'Заряд' || essState === 'Розряд' ? ' ' : '; ' + (charging ? 'заряд ' : 'розряд ')) + kwText(a.essKw)
        : 'УЗЕ ' + essState.toLowerCase()) +
      (soc !== undefined ? '; заряд ' + soc + NB + '%' + (floor !== undefined ? ', межа ' + floor + NB + '%' : '') : '') +
      (lasts ? '; ' + lasts.text : '') +
      '.',
    load: blind ? 'Споживання: немає даних.' : 'Споживання ' + kwText(a.loadKw) + '.',
    pv: pvOn
      ? pvState.startsWith('Обмежена')
        ? 'СЕС ' + pvState.charAt(0).toLowerCase() + pvState.slice(1) + '.'
        : 'СЕС працює, ' + kwText(a.pvKw) + '.'
      : pvState === 'Зупинена'
        ? 'СЕС зупинена.'
        : 'СЕС: ' + pvState.toLowerCase() + '.',
    gen: nodes.gen?.status === 'Немає даних'
      ? 'Генератор: немає даних.'
      : nodes.gen
      ? (genOn
          ? 'Генератор працює, ' + kwText(a.genKw) + (genPct !== undefined && sp ? ': ' + genPct + NB + '%, мінімум ' + sp.gen_min_pct + NB + '%, найдешевше ' + sp.gen_best_pct[0] + '–' + sp.gen_best_pct[1] + NB + '%' : '')
          : genRuns
            ? 'Генератор працює'
            : 'Генератор не працює') +
        (genBreaker !== undefined ? (genOn ? '; ' : ', ') + 'вимикач генератора ' + (genBreaker ? 'увімкнено' : 'вимкнено') : '') +
        '.'
      : '',
    grid: blind
      ? 'Мережа: немає даних' + (ins.length === 1 ? ', ' : '; ') + 'стан вимикачів невідомий.'
      : (gridFlow
        ? 'Мережа: ' + (importing ? 'імпорт ' : 'експорт ') + kwText(a.gridKw) + (ins.length > 1 && ins.some((i) => i.flow) ? ' через ' + ins.filter((i) => i.flow).map((i) => i.name).join(' і ') : '')
        : gridV
          ? 'Мережа: ' + gridV.replace(/\u00a0/g, ' ').toLowerCase()
          : gridOff
            ? 'Мережі немає'
            : 'Мережа: обміну немає') +
      (ins.length > 0 ? (ins.length === 1 ? ', ' : '; ') + ins.map((i) => i.name + ' ' + (i.brk === 'closed' ? 'увімкнено' : 'вимкнено')).join(', ') : '') +
      '.',
  }
  const diagram = (
    <div className="en-dia" aria-hidden="true" ref={dia}>
      <svg className="en-wires" focusable="false" />
      <span className="en-bus" />
      {(['pv', 'gen', 'ess', 'load', 'grid'] as Key[]).map((k) => {
        const d = nodes[k]
        return d ? <Node key={k} k={k} d={d} floor={k === 'ess' ? floor : undefined} /> : null
      })}
    </div>
  )
  // The text says what feeds the bus first (the battery holding an island
  // before all), the larger first, then the load, then what the bus feeds,
  // then the nodes at rest (the mockup v7.5).
  const power: Record<Key, number> = { ess: a.essKw, gen: a.genKw, grid: a.gridKw, pv: a.pvKw, load: a.loadKw }
  const by = (dir: 'to' | 'from') =>
    (['ess', 'gen', 'grid', 'pv'] as Key[])
      .filter((k) => nodes[k]?.flow === dir)
      .sort((x, y) => (dir === 'to' && a.supplyMode === 'island' ? Number(y === 'ess') - Number(x === 'ess') : 0) || power[y] - power[x])
  const moving = [...by('to'), 'load' as Key, ...by('from')]
  const alt = [...moving, ...(['ess', 'pv', 'gen', 'grid'] as Key[]).filter((k) => !moving.includes(k))]
    .map((k) => said[k])
    .filter(Boolean)
    .join(' ')

  return (
    <figure className="en" data-motion={motion ? 'on' : 'off'} ref={typoRef}>
      <figcaption className="en-cap">
        Енергія зараз · <span className="t">{clock(now.toISOString(), timeZone)}</span>
      </figcaption>
      <p className="vh d-sr" id={srId}>
        {alt}
      </p>
      {onOpen ? (
        <a
          className="en-a"
          href="#system"
          aria-describedby={srId}
          onClick={(e) => {
            e.preventDefault()
            onOpen()
          }}
        >
          {diagram}
          <span className="vh">Відкрити «Систему»</span>
        </a>
      ) : (
        diagram
      )}
    </figure>
  )
}
