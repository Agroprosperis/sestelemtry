// PowerBlock — everything about the power, at the top of the desk
// (ems_offgrid_advice.md §10.1). One block whose size follows what goes
// on: the grid with nothing ahead is one line; an outage on the schedule
// ahead adds a short card; the grid gone makes it the page's headline
// with three tiles. Every figure shows once. Hints only: people decide.

import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import { writeMode } from '../control/writeState'
import type { LiveAllocation } from '../dashboard/transforms/liveAllocation'
import { essStatus, type FlowCommands, type Location } from '../dashboard/transforms/nodeStatus'
import type { Advice, LoadSource, OffgridAdviceResponse, OffgridPlan, OutageAdvice, OutageReserve, PvAlarm } from './offgridClient'
import { clock, duration, kw, span, uah, when } from './offgridText'
import {
  actionOf,
  adviceFor,
  cheaperText,
  clock5,
  controllerLabel,
  countdown,
  gridNote,
  howOf,
  nextOutage,
  offTitle,
  powerState,
  priceOfChoice,
  recommended,
  rightFor,
  scheduledEnd,
  sunNote,
  sunTimes,
  verdict,
  type Tone,
} from './power'
import { EnergyPanel } from './EnergyPanel'
import type { OffgridData } from './useOffgrid'

const SOURCE: Record<LoadSource, string> = {
  plan: 'план енергетика',
  avg7d: 'середнє за 7 днів',
  mixed: 'план енергетика і середнє за 7 днів',
  none: 'немає ні плану, ні історії',
}

const MODE_SEV: Record<string, Tone> = {
  grid: 'ok',
  generator: 'warn',
  island: 'warn',
  blackout: 'err',
  transition: 'err',
  unknown: 'err',
}

function Field({ label, value, sev = 'plain' }: { label: string; value: string; sev?: Tone }) {
  return (
    <span className="d-supply-f">
      <span>{label}</span>
      <strong className={sev}>{value}</strong>
    </span>
  )
}

function Fields({ sp, timeZone, withMode }: { sp: EdgeSupply; timeZone: string; withMode: boolean }) {
  return (
    <div className="d-supply-row">
      {withMode && (
        <Field
          label="Живлення"
          value={sp.mode_label + (sp.mode_since ? ' з ' + clock(sp.mode_since, timeZone) : '')}
          sev={MODE_SEV[sp.mode]}
        />
      )}
      <Field label="Перемикач на шафі" value={sp.switch_label} sev={sp.switch === 'unknown' ? 'err' : 'plain'} />
      <Field label="Режим УЗЕ" value={sp.ess_mode_label} sev={(sp.ess_mode === 'vsg' || sp.ess_mode === 'mixed') && !rightFor(sp) ? 'warn' : 'plain'} />
      <Field label="Хто керує" value={controllerLabel(sp)} sev={sp.controller === 'none' ? 'err' : 'plain'} />
      {rightFor(sp) && (
        <span className="d-power-right" aria-label={'Перемикач і режим — як треба ' + rightFor(sp)}>
          ✓ як треба
        </span>
      )}
    </div>
  )
}

// Flow is the diagram of «Система» in the block (§10.7): its data, the
// starts and stops under way, the site's place for the PV's night.
export type Flow = { allocation: LiveAllocation; location: Location | null; commands: FlowCommands }

// FlowSide is the block's right column: the compact «Енергія зараз»
// (ems_offgrid_block_ui.md §6); a click opens «Система».
function FlowSide({
  flow,
  sp,
  essWarn,
  incomers,
  tz,
  now,
  onOpen,
}: {
  flow: Flow
  sp?: EdgeSupply
  essWarn?: boolean
  incomers?: number
  tz: string
  now: Date
  onOpen?: () => void
}) {
  return (
    <div
      className={'d-power-flow' + (onOpen ? ' link' : '')}
      aria-label="Поточне енергоспоживання"
      role={onOpen ? 'link' : undefined}
      tabIndex={onOpen ? 0 : undefined}
      onClick={onOpen}
      onKeyDown={(e) => e.key === 'Enter' && onOpen?.()}
    >
      <EnergyPanel
        allocation={flow.allocation}
        commands={flow.commands}
        location={flow.location}
        sp={sp}
        essWarn={essWarn}
        incomers={incomers}
        timeZone={tz}
        now={now}
      />
    </div>
  )
}

// FlowLine is the diagram folded into numbers on the one-line block
// (§10.1 state 1); a click unfolds it.
function FlowLine({ flow, onOpen }: { flow: Flow; onOpen: () => void }) {
  const a = flow.allocation
  if (a.status === 'no_data') return null
  const ess = essStatus(a, flow.commands)
  const essText = ess === 'Заряд' || ess === 'Розряд' ? ess.toLowerCase() + ' ' + kw(a.essKw) : ess.toLowerCase()
  const grid = a.gridState === 'importing' ? 'імпорт ' + kw(a.gridKw) : a.gridState === 'exporting' ? 'експорт ' + kw(a.gridKw) : kw(0)
  return (
    <button type="button" className="d-power-flowline" onClick={onOpen} aria-label="Показати схему">
      СЕС {kw(a.pvKw)} · УЗЕ {essText} · мережа {grid} · споживання {kw(a.loadKw)}
    </button>
  )
}

function AdviceTable({ a, tz, now, margin, switchPct }: { a: Advice; tz: string; now: Date; margin?: number; switchPct?: number }) {
  return (
    <table className="d-offgrid-advice">
      {margin !== undefined && margin > 0 && <caption className="d-small">Варіанти пораховано із запасом +{margin} % на помилку плану</caption>}
      <tbody>
        {a.variants.map((v) => (
          <tr key={v.id} className={v.id === a.recommended ? 'rec' : v.feasible ? '' : v.tight ? 'tight' : 'off'}>
            <th>
              {v.id}. {v.label}
              {v.id === a.recommended ? ' — порада' : ''}
            </th>
            {v.feasible ? (
              <td>
                {uah(v.cost_uah)} · пальне {v.fuel_l.toLocaleString('uk-UA')} л · зупинок {v.stops} · заряд на кінець {v.end_soc_pct} %
                {v.switch_at ? ' · генератор з ' + when(v.switch_at, tz, now) + (switchPct !== undefined ? ' (при заряді ' + switchPct + ' %)' : '') : ''}
                {(v.notes ?? []).length > 0 ? ' · ' + (v.notes ?? []).join('; ') : ''}
              </td>
            ) : v.tight ? (
              <td>{v.why}</td>
            ) : (
              <td>неможливо: {v.why}</td>
            )}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function Recharge({ o }: { o: NonNullable<OffgridAdviceResponse['outage']> }) {
  return (
    <p className="d-small">
      {o.advice.why ? o.advice.why + ' · ' : ''}дозаряд після відключення {o.recharge_uah_per_kwh.toLocaleString('uk-UA')} грн/кВт·год
      {o.recharge_estimated ? ' (оцінка)' : ''}
    </p>
  )
}

// PvMiss is the alarm «СЕС дає значно менше прогнозу» on the block
// (ems_pv_underperformance_alarm.md §5): the advice counts the sun as
// no more than it gives.
function PvMiss({ alarm, tz }: { alarm?: PvAlarm | null; tz: string }) {
  if (!alarm?.active) return null
  return (
    <p className="d-offgrid-warn" role="status" aria-label="Прогноз СЕС">
      <b>Прогноз СЕС сьогодні не справджується</b> (з {clock(alarm.since, tz)}). {alarm.text} Порада рахує сонце не більше, ніж є зараз.
    </p>
  )
}

// IslandEntry is «Пуск острова» under way as the IoT2050 reports it
// (ems_offgrid_island_generator.md §5.1): the step, how long it lasts,
// and the black start's 44361 in words.
function IslandEntry({ sp }: { sp: EdgeSupply }) {
  const e = sp.island_entry
  if (!e) return null
  const facts = [
    e.black_start_label ? 'стан: ' + e.black_start_label + ' (44361 = ' + e.black_start_status + ')' : '',
    e.pcs_mode ? 'режим PCS: ' + e.pcs_mode : '',
    e.ess_running === undefined ? '' : e.ess_running ? 'перетворювачі працюють' : 'перетворювачі стоять',
    e.black_start ? 'шина ' + Math.round(e.bus_voltage_v ?? 0) + ' В' : '',
  ].filter(Boolean)
  return (
    <p className="d-power-entry" role="status" aria-label="Крок входу в острів">
      <b>{e.label}</b>, {e.seconds} с{e.typical ? ' (' + e.typical + ')' : ''}{facts.length > 0 ? ' · ' + facts.join(' · ') : ''}
    </p>
  )
}

function LimitLoad({ a }: { a: Advice }) {
  if (a.limit_load_kw === undefined) return null
  return <p className="d-offgrid-warn">Потрібно обмежити навантаження до {a.limit_load_kw} кВт: жоден варіант не покриває все.</p>
}

function NoLink({ status, timeZone }: { status: EdgeSiteStatus; timeZone: string }) {
  const last = status.heartbeat.updated_at
  return (
    <div className="d-supply err" role="status" aria-label="Стан живлення">
      <strong>Немає звʼязку з IoT2050</strong>
      <span>{last ? 'останній звʼязок о ' + clock(last, timeZone) : 'звʼязку ще не було'}</span>
      <span>стан живлення й обладнання невідомий</span>
    </div>
  )
}

function outageSpan(r: OutageReserve, tz: string, now: Date): string {
  return span(r.start, r.end, tz, now) + (r.kind === 'other' ? ' · позапланове' : '')
}

// View is what the block counts from: the plan on the chart — the
// applied one, or the draft while it differs (§10.4 п. 3) — and the
// advice for each of its outages (§10.5).
type View = { reserves: OutageReserve[]; outages: OutageAdvice[]; draft: boolean }

const DRAFT_MARK = 'за чернеткою, не застосовано'

const pct = (v: number | undefined) => (v === undefined ? '—' : Math.round(v) + ' %')

function adviceOf(view: View, r: OutageReserve): OutageAdvice | undefined {
  return view.outages.find((o) => o.start === r.start)
}

// useOpen is a fold the browser remembers (ems_offgrid_block_ui.md §11):
// opened stays open across the data's refresh and the page's reload.
function useOpen(key: string, initial: boolean): [boolean, (open: boolean) => void] {
  const name = 'ems.desk.open.' + key
  const [open, setOpen] = useState(() => {
    const v = typeof localStorage === 'undefined' ? null : localStorage.getItem(name)
    return v === null ? initial : v === '1'
  })
  const set = (v: boolean) => {
    setOpen(v)
    try {
      localStorage.setItem(name, v ? '1' : '0')
    } catch {
      // A browser without storage keeps it for the page only.
    }
  }
  return [open, set]
}

// useSay is the hidden «role=status» of §11: a change said once, empty
// again after 7 s, never repeated by a redraw.
function useSay(): [string, (text: string) => void] {
  const [text, setText] = useState('')
  useEffect(() => {
    if (!text) return
    const t = setTimeout(() => setText(''), 7_000)
    return () => clearTimeout(t)
  }, [text])
  return [text, setText]
}

// useAnchor keeps an element where it was on the screen after a change
// made by hand, while the pointer stays in its group
// (ems_offgrid_block_ui.md §8.5): the page scrolls by the shift at once,
// and what it cannot scroll an empty space above the group holds.
function useAnchor(data: unknown) {
  const ref = useRef<HTMLLabelElement>(null)
  const top = useRef<number | null>(null)
  const last = useRef<number | null>(null)
  const [pad, setPad] = useState(0)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || top.current === null) return
    const shift = el.getBoundingClientRect().top - top.current
    if (Math.abs(shift) < 0.5) {
      last.current = null
      return
    }
    if (last.current !== null && Math.abs(shift - last.current) < 0.5) {
      // The last correction moved nothing: stop rather than grow.
      top.current = null
      return
    }
    last.current = shift
    const y = window.scrollY
    window.scrollTo({ top: y + shift, behavior: 'instant' })
    const left = shift - (window.scrollY - y)
    if (Math.abs(left) >= 0.5) setPad((p) => Math.min(400, Math.max(0, p - left)))
  }, [data, pad])
  const hold = () => {
    if (ref.current) top.current = ref.current.getBoundingClientRect().top
  }
  const release = () => {
    top.current = null
    last.current = null
    setPad(0)
  }
  return [ref, pad, hold, release] as const
}

// Deep is ems_offgrid_block_ui.md §8 for an outage short at the island
// floor: before the tick what the permission gives, the checkbox in its
// words with the time it gives, the note; ticked, «Час генератора той
// самий» while it still does not last, or that the IoT2050 has not
// taken it yet (§8.6 п. 3).
function Deep({
  o,
  tz,
  end,
  floorPct,
  onDeep,
}: {
  o: OutageAdvice
  tz: string
  end: string
  floorPct: number
  onDeep?: (on: boolean) => void
}) {
  const [anchorRef, pad, hold, release] = useAnchor(o)
  const id = useId()
  const floor = o.deep_floor_pct ?? 10
  if (!o.deep_available || (!o.deep && !o.lasts_until)) return null
  const held = !!o.deep && !o.deep_pending
  const hint = o.deep
    ? ''
    : o.deep_lasts
      ? 'З дозволом нижче ' + floorPct + '\u00a0% вистачить до мережі — без генератора і без зайвої зупинки.'
      : 'І з дозволом нижче ' + floorPct + '\u00a0% до\u00a0' + clock(end, tz) + ' не вистачить — генератор однаково потрібен.'
  const gives = !o.deep && o.deep_until ? clock5(o.deep_until, tz) : ''
  const same = held && !!o.lasts_until
  const restart = held && o.end_soc_pct !== undefined && o.restart_min_pct !== undefined && o.end_soc_pct < o.restart_min_pct
  const described = [hint && id + '-hint', id + '-note', same && id + '-same'].filter(Boolean).join(' ')
  return (
    <div className="d-power-deep" onPointerLeave={release} onBlur={release}>
      {pad > 0 && <div aria-hidden="true" data-anchor-pad style={{ height: pad, flexBasis: '100%' }} />}
      {hint && (
        <p className="d-small" id={id + '-hint'}>
          {hint}
        </p>
      )}
      {onDeep && (
        <label className="d-check" ref={anchorRef}>
          <input
            type="checkbox"
            checked={!!o.deep}
            aria-describedby={described}
            onChange={(e) => {
              hold()
              onDeep(e.target.checked)
            }}
          />
          <span>
            Дозволити розряд до {floor}{'\u00a0'}% на це відключення
            {gives && <span className="d-muted">{'\u00a0· до\u00a0' + gives}</span>}
            {o.deep_pending && <span className="d-muted"> · чекає підтвердження пристрою</span>}
          </span>
        </label>
      )}
      {same && (
        <p className="d-small" id={id + '-same'}>
          Час генератора той самий: дозвіл не змінює порога переходу на генератор.
        </p>
      )}
      {onDeep && (
        <p className="d-small d-muted" id={id + '-note'}>
          Без дозволу острів зупиняється на {floorPct}{'\u00a0'}%; 5{'\u00a0'}% — межа виробника. Дозвіл діє лише на це відключення.
        </p>
      )}
      {restart && (
        <span className="d-small d-power-restart">
          після нього заряд нижче {o.restart_min_pct} %: до дозаряду новий острів не почати
        </span>
      )}
    </div>
  )
}

// OutageRow is one outage of the horizon (§10.5 п. 1–3, 5): whether the
// battery covers it, until when with the margin and without, the advice,
// and the arithmetic on demand.
function OutageRow({
  data,
  view,
  r,
  socNow,
  tz,
  now,
  mark,
  onDeep,
}: {
  data: OffgridData
  view: View
  r: OutageReserve
  socNow?: number
  tz: string
  now: Date
  mark: boolean
  onDeep?: (r: OutageReserve, on: boolean) => void
}) {
  const o = adviceOf(view, r)
  const planned = o?.final ? undefined : (r.plan_soc_start_pct ?? o?.soc_pct)
  const v = verdict(r, planned, tz, o)
  const settings = data.reserve?.settings
  const advice = adviceFor(o, tz, now, howOf(settings))
  const sun = sunTimes(o, tz)
  const sunLine = sunNote(o)
  const unserved = r.plan_unserved_kwh
  const tone = v.tone === 'ok' && unserved !== undefined ? 'warn' : v.tone
  const after = o?.end_soc_pct
  const [open, setOpen] = useOpen('outage.' + r.start, false)
  // §11: what the tick changed, said once the plan has counted it.
  const [said, say] = useSay()
  const ticked = useRef<boolean | null>(null)
  const margin = r.error_margin_pct
  useEffect(() => {
    if (ticked.current === null || !o || !!o.deep !== ticked.current) return
    ticked.current = null
    const floor = o.deep_floor_pct ?? 10
    if (o.deep && o.deep_pending) {
      say('Дозвіл розряду до ' + floor + ' % чекає підтвердження пристрою.')
      return
    }
    const deep = o.deep ? ', з розрядом до ' + floor + ' %' : ''
    const until = o.lasts_until ? ' до ' + clock5(o.lasts_until, tz) : ' до мережі'
    const same = o.deep && o.lasts_until ? ' Час генератора той самий: дозвіл не змінює порога переходу на генератор.' : ''
    say('Батареї вистачить' + until + deep + ', із запасом ' + margin + ' %.' + same)
  }, [o, tz, margin, say])
  const tick = onDeep
    ? (on: boolean) => {
        ticked.current = on
        onDeep(r, on)
      }
    : undefined
  return (
    <div className="d-power-outage" aria-label={'Відключення ' + outageSpan(r, tz, now)}>
      <p className="d-sr" role="status">
        {said}
      </p>
      <div className={'d-power-strip ' + tone}>
        <strong>
          {outageSpan(r, tz, now)}: {v.text}
        </strong>
        {v.note && <span className="d-small">{v.note}</span>}
        {sun && <span className="d-small">{sun}</span>}
        {unserved !== undefined && <span className="d-small">за планом не покрито {unserved.toLocaleString('uk-UA')} кВт·год</span>}
        {o?.deep && !o.deep_pending && <span className="d-power-mark">розряд до {o.deep_floor_pct ?? 10}{'\u00a0'}% дозволено</span>}
        {mark && view.draft && <span className="d-power-mark">{DRAFT_MARK}</span>}
      </div>
      {advice && (
        <p className="d-power-advice">
          Порада: <b>{advice.label}</b>
          {advice.detail ? ' — ' + advice.detail : ''}
        </p>
      )}
      {o && (
        <Deep o={o} tz={tz} end={r.end} floorPct={settings?.island_soc_floor_pct ?? 20} onDeep={tick} />
      )}
      {o && <LimitLoad a={o.advice} />}
      <details className="d-power-more" open={open} onToggle={(e) => e.currentTarget.open !== open && setOpen(e.currentTarget.open)}>
        <summary>Докладніше</summary>
        <p>
          Заряд: зараз {pct(socNow)} · потрібно на початок {r.target_pct} % · на початок за планом {pct(r.plan_soc_start_pct)} · після
          відключення {after !== undefined ? pct(after) + ' (із запасом, як варіанти)' : pct(r.plan_soc_end_pct) + ' (за планом)'}
        </p>
        <p>
          {r.need_kwh === null
            ? 'Споживання за відключення невідоме (' + SOURCE.none + '): запас ' + r.target_pct + ' %'
            : 'Споживання за відключення ' + Math.round(r.need_kwh).toLocaleString('uk-UA') + ' кВт·год (' + SOURCE[r.source] + ', +' + r.error_margin_pct + ' % на помилку плану)'}
          {settings
            ? settings.apply
              ? ' · у плані: враховано' + (settings.auto ? ', Auto з відключеннями' : '')
              : ' · у плані: лише показ («Обмеження» → «Без мережі»)'
            : ''}
        </p>
        {sunLine && <p>{sunLine}</p>}
        {o && (
          <>
            <AdviceTable a={o.advice} tz={tz} now={now} margin={r.error_margin_pct} switchPct={settings?.generator_switch_soc_pct} />
            <Recharge o={o} />
          </>
        )}
      </details>
    </div>
  )
}

// Icon is the advice card's tile (ems_offgrid_block_ui.md §7): the
// generator or the battery, drawn, no words.
function Icon({ of }: { of: 'generator' | 'ess' }) {
  return (
    <svg className="d-advice-icon" viewBox="0 0 24 24" width="28" height="28" aria-hidden="true">
      {of === 'generator' ? (
        <>
          <circle cx="12" cy="12" r="8" fill="none" stroke="currentColor" strokeWidth="1.8" />
          <path d="M8 12c1.3-2.6 2.7-2.6 4 0s2.7 2.6 4 0" fill="none" stroke="currentColor" strokeWidth="1.8" />
        </>
      ) : (
        <>
          <rect x="4" y="7" width="15" height="10" rx="1.5" fill="none" stroke="currentColor" strokeWidth="1.8" />
          <rect x="19.5" y="10" width="2" height="4" fill="currentColor" />
          <path d="M11.5 9l-2 3.5h3l-2 3.5" fill="none" stroke="currentColor" strokeWidth="1.6" />
        </>
      )}
    </svg>
  )
}

// Card is the one «Порада» of the block (§7): the action in words, the
// big time with its countdown and condition, the lines under it, then
// what opens on demand. calm: nothing to do — no tint, no yellow.
type Card = {
  icon: 'generator' | 'ess'
  action: string
  aside?: string
  time?: string
  countdown?: string
  condition?: string
  calm?: boolean
}

function AdviceCard({ c, children, more, moreLabel, open: initial }: { c: Card; children?: ReactNode; more?: ReactNode; moreLabel?: string; open?: boolean }) {
  const [open, setOpen] = useOpen('advice.' + (moreLabel ?? ''), !!initial)
  return (
    <section className={'d-advice' + (c.calm ? ' calm' : '')} aria-label="Порада">
      <div className="d-advice-head">
        <span className="d-advice-tag">✓ Порада</span>
        <Icon of={c.icon} />
        <strong className="d-advice-action">{c.action}</strong>
        {c.aside && <span className="d-advice-aside">{c.aside}</span>}
      </div>
      {c.time && (
        <p className="d-advice-time">
          <strong>{c.time}</strong>
          {c.countdown && <span>{c.countdown}</span>}
        </p>
      )}
      {c.condition && <p className="d-advice-cond">{c.condition}</p>}
      {children}
      {more && (
        <details className="d-advice-more" open={open} onToggle={(e) => e.currentTarget.open !== open && setOpen(e.currentTarget.open)}>
          <summary>{moreLabel}</summary>
          {more}
        </details>
      )}
    </section>
  )
}

// Steps is «Порядок подій» (§7.1): the outage's times in order.
type Step = { at: string; text: string; warn?: boolean; sub?: string }

function Steps({ steps, tz, now }: { steps: Step[]; tz: string; now: Date }) {
  const sorted = [...steps].sort((a, b) => Date.parse(a.at) - Date.parse(b.at))
  return (
    <ol className="d-advice-steps" aria-label="Порядок подій">
      {sorted.map((st) => (
        <li key={st.at + st.text} className={st.warn ? 'warn' : undefined}>
          <b>{when(st.at, tz, now)}</b> {st.text}
          {st.sub && <span className="d-small">{st.sub}</span>}
        </li>
      ))}
    </ol>
  )
}

// SHORT_STOP is the variants' «коротка зупинка» (ems_offgrid_advice.md §6.2, 02.12).
const SHORT_STOP =
  'Коротка зупинка — перерва живлення: перехід на острів чи генератор — 2–4 хв, повернення на мережу — лише на час перемикання вимикачів; рахуються від початку відключення.'

// Off is state 3: the grid is gone and this is the page's headline —
// the status line, the limits, one «Порада» (ems_offgrid_block_ui.md
// §5, §7); the diagram on the right.
function Off({
  sp,
  data,
  view,
  tz,
  now,
  pvAlarm,
  onDeep,
  flow,
  socMax,
  write,
  onOpenSystem,
}: {
  sp: EdgeSupply
  data: OffgridData
  view: View
  tz: string
  now: Date
  pvAlarm?: PvAlarm | null
  onDeep?: (r: OutageReserve, on: boolean) => void
  flow?: Flow
  socMax: number
  write?: { state?: string; reason?: string }
  onOpenSystem?: () => void
}) {
  const adv = data.advice
  const a = adv?.available
  const end = scheduledEnd(adv, now)
  const onSchedule = adv ? end !== undefined : undefined
  const minutes = sp.autonomy_min ?? a?.autonomy_now_min
  const since = sp.mode !== 'unknown' && sp.mode_since ? duration((now.getTime() - Date.parse(sp.mode_since)) / 60_000) : ''
  const o = adv?.outage?.final ? adv.outage : undefined
  const rec = recommended(o?.advice)
  const later = view.reserves.filter((r) => Date.parse(r.start) > now.getTime())
  const settings = data.reserve?.settings
  const how = howOf(settings)
  const margin = settings?.outage_error_margin_pct ?? 20
  const switchPct = how.switchPct ?? 30
  const floorPct = settings?.island_soc_floor_pct ?? sp.soc_floor_pct ?? 20
  const genRated = settings?.generator_rated_kw
  const essStopped = sp.ess_mode === 'stopped'
  const full = sp.soc_percent !== undefined && sp.soc_percent >= socMax - 0.5
  const gen = sp.mode === 'generator'

  // §5: the limit now, then with the second source.
  let limits: string | undefined
  if (gen && genRated !== undefined) {
    limits = 'Можна до ' + kw(genRated) + (a && a.generator_kw > genRated ? '; з УЗЕ — до ' + kw(a.generator_kw) : '')
  } else if (a) {
    limits = 'Можна до ' + kw(a.island_kw) + '; із генератором — до ' + kw(a.generator_kw)
  } else if (sp.island_power_max_kw !== undefined) {
    limits = 'Можна до ' + kw(sp.island_power_max_kw)
  }

  let card: Card | undefined
  let lines: ReactNode
  let more: ReactNode = null
  let moreLabel = 'Чому і які варіанти'
  const deepHeld = !!o?.deep && !o.deep_pending
  const deepNote = deepHeld ? 'з розрядом до ' + (o?.deep_floor_pct ?? 10) + ' %, ' : ''
  if (gen && essStopped) {
    // §7.3, §10.7 п. 4: the battery stopped is started first.
    const protect = write?.state === 'stopped'
    card = { icon: 'ess', action: 'Пуск УЗЕ з генератором' }
    lines = (
      <p className="d-advice-line">
        {protect ? (
          <>
            УЗЕ <span className="warn">зупинена захистом</span>
            {write?.reason ? ': ' + write.reason : ''}
          </>
        ) : (
          'УЗЕ зупинена' + (full ? '' : ': після пуску вона дозавантажить генератор')
        )}
      </p>
    )
    moreLabel = 'Як запустити і повернутись на мережу'
    more = (
      <ul className="d-advice-list">
        <li>Кнопка «Пуск УЗЕ з генератором» — на локальній консолі IoT2050.</li>
        <li>Перемикач на шафі в PQ — так і має бути з генератором.</li>
        <li>
          {end ? 'Мережа за графіком о ' + clock(end, tz) + '; повертатись' : 'Повертатись на мережу'} — після 60 секунд стабільної напруги на вводі.
        </li>
        <li>Вводи й перемикач на шафі — вручну.</li>
      </ul>
    )
  } else if (gen && full) {
    card = { icon: 'ess', action: 'Заряд не потрібен', calm: true }
    lines = <p className="d-advice-line">батарея повна</p>
  } else if (gen && adv?.gen_charge) {
    card = { icon: 'ess', action: 'Заряд від генератора до ' + adv.gen_charge.target_kw + ' кВт', calm: true }
    lines = <p className="d-advice-line">{adv.gen_charge.why}</p>
  } else if (o && rec) {
    const lasts = !o.lasts_until
    if (rec.id === 'C' && rec.switch_at) {
      card = {
        icon: 'generator',
        action: 'Запустити генератор',
        time: 'о ' + when(rec.switch_at, tz, now),
        countdown: countdown(rec.switch_at, now),
        condition: 'коли заряд дійде до ' + switchPct + ' %',
      }
    } else if (rec.id === 'B') {
      card = { icon: 'generator', action: 'Перейти на генератор зараз' }
    } else {
      card = { icon: 'ess', action: 'Острів до кінця', aside: 'генератор не потрібен', calm: true }
    }
    lines = (
      <>
        <p className="d-advice-line" aria-label="На скільки вистачить">
          {lasts ? (
            <>
              Батареї <span className="ok">вистачить</span> до мережі о <b>{clock(o.end, tz)}</b>
            </>
          ) : (
            <>
              Батареї вистачить лише до <b>{clock5(o.lasts_until as string, tz)}</b>
            </>
          )}
          <span className="d-small"> · {deepNote}із запасом {margin} % на навантаження</span>
        </p>
        <LimitLoad a={o.advice} />
      </>
    )
    const calm = card.calm
    const atLoad =
      minutes !== undefined && minutes !== null && sp.load_kw !== undefined
        ? 'За поточного навантаження ' +
          kw(sp.load_kw) +
          ' вистачить до ' +
          clock5(new Date(now.getTime() + minutes * 60_000).toISOString(), tz) +
          (o.lasts_until ? ', а із запасом ' + margin + ' % — лише до ' + clock5(o.lasts_until, tz) : '')
        : ''
    const hold = a?.hold_kw !== undefined && sp.load_kw !== undefined ? a.hold_kw : undefined
    const steps: Step[] = [
      ...(sp.mode_since ? [{ at: sp.mode_since, text: (OFF_WORDS[sp.mode] ?? sp.mode_label).toLowerCase() }] : []),
      { at: now.toISOString(), text: 'зараз, живлення від батареї' },
      ...(rec.id === 'C' && rec.switch_at
        ? [{ at: rec.switch_at, text: 'генератор, коли заряд дійде до ' + switchPct + ' %', warn: true, sub: 'спершу перемикач на шафі — у PQ' }]
        : []),
      ...(o.lasts_until && !deepHeld ? [{ at: o.lasts_until, text: 'батарея до ' + floorPct + ' % (із запасом)' }] : []),
      ...(end ? [{ at: end, text: 'мережа за графіком' }] : []),
    ]
    more = (
      <>
        <h4>Хто і як</h4>
        <ul className="d-advice-list">
          {calm ? (
            <>
              <li>Острів триває до мережі{deepHeld ? '; нижче ' + floorPct + ' % — лише з цим дозволом' : ''}.</li>
              <li>
                Повернення на мережу: спершу зупиніть острів, потім вмикайте ввід — коротка зупинка живлення; УЗЕ і СЕС підключаться за кілька
                хвилин.
              </li>
              <li>Якщо заряд падає швидше за прогноз, генератор лишається запасним: перед ним перемикач на шафі — у PQ.</li>
            </>
          ) : (
            <>
              <li>Генератор запускають вручну на його панелі, близько 4 хв.</li>
              <li>Генератор, вводи й перемикач на шафі — вручну: система сама генератор не запускає.</li>
              <li>Перед генератором перемикач на шафі — у PQ: з генератором УЗЕ працює лише в PQ; поки перемикач у VSG, острів триває.</li>
              <li>Перехід з острова на генератор — коротка зупинка живлення 2–4 хв.</li>
            </>
          )}
        </ul>
        <h4>Порядок подій</h4>
        <Steps steps={steps} tz={tz} now={now} />
        <h4>Варіанти</h4>
        <AdviceTable a={o.advice} tz={tz} now={now} margin={margin} switchPct={how.switchPct} />
        {(atLoad || hold !== undefined) && (
          <p className="d-small" aria-label="Острів до кінця">
            {atLoad}
            {hold !== undefined && (
              <span className={hold < (sp.load_kw as number) ? 'warn' : undefined} aria-label="Тримайте навантаження">
                {(atLoad ? '; ' : '') + 'без генератора тримайте навантаження до ' + kw(hold) + ' (зараз ' + kw(sp.load_kw) + ')'}
              </span>
            )}
            .
          </p>
        )}
        {cheaperText(o.advice) && <p className="d-small">{cheaperText(o.advice)}</p>}
        {sp.load_kw !== undefined && (
          <p className="d-small">
            Пораховано з навантаженням {kw(sp.load_kw * (1 + margin / 100))}: {kw(sp.load_kw)} + запас {margin} %.
          </p>
        )}
        <p className="d-small">{SHORT_STOP}</p>
        <Recharge o={o} />
      </>
    )
  } else if ((adv?.unscheduled ?? []).length > 0) {
    card = { icon: 'generator', action: 'Тривалість невідома' }
    lines = (adv?.unscheduled ?? []).map((u) => {
      const v = recommended(u.advice)
      const l = u.hours + ' год: ' + (v ? actionOf(v, tz, now) + (v.cost_uah !== null ? ', ' + uah(v.cost_uah) : '') : 'немає варіанта з відомою вартістю')
      return (
        <p key={l} className="d-advice-line">
          {l}
        </p>
      )
    })
  } else {
    card = { icon: 'ess', action: adv ? 'Поради немає' : 'завантаження…', calm: true }
    lines = adv ? <p className="d-advice-line">невідоме споживання</p> : null
  }

  const main = (
    <>
      <div className="d-power-head">
        <h3>{offTitle(sp, tz)}</h3>
        {since && <span>{since}</span>}
        {gridNote(end, onSchedule, tz, now) && <span>{gridNote(end, onSchedule, tz, now)}</span>}
        <Fields sp={sp} timeZone={tz} withMode={false} />
      </div>
      {limits && <p className="d-small d-power-room">{limits}</p>}
      {gen && minutes !== undefined && minutes !== null && (
        <p className="d-small d-power-room">Якщо генератор зупинити — батареї вистачить на {duration(minutes)}</p>
      )}
      {sp.warning && (
        <p className="d-power-warn" role="alert">
          {sp.warning}
        </p>
      )}
      {sp.stop_warning && <p className="d-offgrid-warn">{sp.stop_warning}</p>}
      {sp.deep_discharge && (
        <p className="d-power-note" role="status">
          {sp.deep_discharge.label}
        </p>
      )}
      <IslandEntry sp={sp} />
      <PvMiss alarm={pvAlarm} tz={tz} />
    </>
  )
  // §1 п. 8: narrow, the energy panel comes between the limits and «Порада».
  const bottom = (
    <>
      {card && (
        <AdviceCard c={card} more={more} moreLabel={moreLabel} open={!!o && priceOfChoice(o.advice)}>
          {lines}
        </AdviceCard>
      )}
      {later.map((r, k) => (
        <OutageRow key={r.start} data={data} view={view} r={r} socNow={sp.soc_percent} tz={tz} now={now} mark={k === 0} onDeep={onDeep} />
      ))}
    </>
  )
  return (
    <section className={'d-power off ' + (MODE_SEV[sp.mode] ?? 'err')} aria-label="Стан живлення">
      <h2 className="d-sr">Стан живлення</h2>
      {flow ? (
        <div className="d-power-grid">
          <div className="d-power-main d-power-top">{main}</div>
          <FlowSide
            flow={flow}
            sp={sp}
            essWarn={write?.state === 'stopped' && essStopped}
            incomers={settings?.incomers}
            tz={tz}
            now={now}
            onOpen={onOpenSystem}
          />
          <div className="d-power-main d-power-bottom">{bottom}</div>
        </div>
      ) : (
        <>
          {main}
          {bottom}
        </>
      )}
    </section>
  )
}

const OFF_WORDS: Record<string, string> = { island: 'Острів', generator: 'Генератор', blackout: 'Знеструмлено', transition: 'Перехід' }

// draft is the work without the grid for the draft on the chart, given
// only while it differs from the applied plan.
// pvAlarm is the desk state's; the advice's stands in without it.
type Props = {
  status: EdgeSiteStatus | null | undefined
  timeZone: string
  data: OffgridData
  draft?: OffgridPlan | null
  pvAlarm?: PvAlarm | null
  now?: Date
  // onDeepDischarge allows or takes back the deep floor for an outage in
  // the draft (§10.5 п. 6); absent where the plan cannot be edited.
  onDeepDischarge?: (r: OutageReserve, on: boolean) => void
  // flow is the diagram of «Система» for the right column (§10.7);
  // onOpenSystem opens that tab.
  flow?: Flow
  onOpenSystem?: () => void
}

export function PowerBlock({ status, timeZone, data, draft, pvAlarm, now = new Date(), onDeepDischarge, flow, onOpenSystem }: Props) {
  const [flowOpen, setFlowOpen] = useState(false)
  if (!status) return null
  const tz = timeZone
  const alarm = pvAlarm ?? data.advice?.pv_alarm
  const outagesOf = (p: { outage?: OutageAdvice; outages?: OutageAdvice[] } | null | undefined) => p?.outages ?? (p?.outage ? [p.outage] : [])
  const view: View = draft
    ? { reserves: draft.reserves, outages: outagesOf(draft), draft: true }
    : { reserves: data.reserve?.reserves ?? [], outages: outagesOf(data.advice), draft: false }
  const reserves = data.reserve || draft ? view.reserves : undefined
  const state = powerState(status, reserves, now)
  const error = data.error ? <p className="d-small d-error">Без мережі: {data.error}</p> : null
  if (state === 'nolink')
    return (
      <>
        <NoLink status={status} timeZone={tz} />
        {error}
      </>
    )
  const sp = status.health?.supply
  if (state === 'off' && sp)
    return (
      <>
        <Off
          sp={sp}
          data={data}
          view={view}
          tz={tz}
          now={now}
          pvAlarm={alarm}
          onDeep={onDeepDischarge}
          flow={flow}
          socMax={status.health?.bess?.soc_max_pct ?? 90}
          write={status.health?.write}
          onOpenSystem={onOpenSystem}
        />
        {error}
      </>
    )
  const next = nextOutage(reserves, now)
  const island = data.advice?.available?.island_kw
  const socNow = sp?.soc_percent ?? data.advice?.live.soc_pct
  const rows = (reserves ?? []).filter((r) => Date.parse(r.end) > now.getTime())
  // State 1 of §10.1 is one line: the diagram folds into numbers there.
  const oneLine = rows.length === 0 && !sp?.restriction && !sp?.actions?.auto_note && !sp?.warning && !alarm?.active
  const main = (
    <>
      <div className="d-power-line">
        {sp ? (
          <Fields sp={sp} timeZone={tz} withMode />
        ) : (
          <div className="d-supply-row">
            <Field label="Живлення" value="—" />
            <Field label="Хто керує" value={writeMode(status) === 'writing' ? 'IoT2050, запис увімкнено' : 'Encombi'} />
            <span className="d-supply-note">IoT2050 не читає Encombi: режим живлення невідомий</span>
          </div>
        )}
        <span className="d-power-aside">
          {next
            ? 'Відключення ' + outageSpan(next, tz, now)
            : 'Відключень за графіком немає' + (island !== undefined ? '; якщо мережа зникне: острів до ' + kw(island) : '')}
        </span>
      </div>
      {sp?.restriction && (
        <p className="d-supply-restr" role="status">
          Обмеження: {sp.restriction}
        </p>
      )}
      {sp?.actions?.auto_note && (
        <p className="d-power-note" role="status">
          Перемикач: {sp.actions.auto_note}
        </p>
      )}
      {sp?.warning && (
        <p className="d-power-warn" role="alert">
          {sp.warning}
        </p>
      )}
      {next?.not_come && (
        <p className="d-power-note" role="status">
          {next.not_come.charAt(0).toUpperCase() + next.not_come.slice(1)}
        </p>
      )}
      <PvMiss alarm={alarm} tz={tz} />
      {rows.map((r, k) => (
        <OutageRow key={r.start} data={data} view={view} r={r} socNow={socNow} tz={tz} now={now} mark={k === 0} onDeep={onDeepDischarge} />
      ))}
      {error}
    </>
  )
  const side = flow && (!oneLine || flowOpen)
  return (
    <section className={'d-supply d-power ' + (sp ? (MODE_SEV[sp.mode] ?? 'plain') : 'plain')} aria-label="Стан живлення">
      <h2 className="d-sr">Стан живлення</h2>
      {side ? (
        <div className="d-power-grid">
          <div className="d-power-main d-power-top">{main}</div>
          <FlowSide
            flow={flow}
            sp={sp}
            essWarn={status.health?.write?.state === 'stopped' && sp?.ess_mode === 'stopped'}
            incomers={data.reserve?.settings.incomers}
            tz={tz}
            now={now}
            onOpen={onOpenSystem}
          />
        </div>
      ) : (
        main
      )}
      {flow && oneLine && !flowOpen && <FlowLine flow={flow} onOpen={() => setFlowOpen(true)} />}
    </section>
  )
}
