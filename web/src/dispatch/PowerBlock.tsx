// PowerBlock — everything about the power, at the top of the desk
// (ems_offgrid_advice.md §10.1), drawn as the approved mockup
// (ems_offgrid_block_ui.md, ems-spec reference/client_reports/
// offgrid_block_mockup): the state line with the cabinet fields and the
// limits, the energy panel beside it, one «Порада» and the outages'
// rows. Every figure shows once. Hints only: people decide.

import { Fragment, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import { writeMode } from '../control/writeState'
import type { LiveAllocation } from '../dashboard/transforms/liveAllocation'
import type { FlowCommands, Location } from '../dashboard/transforms/nodeStatus'
import { Ic, type IconName } from './blockIcons'
import type { Advice, LoadSource, OffgridPlan, OutageAdvice, OutageReserve, PvAlarm } from './offgridClient'
import { clock, dayOf, daysFrom, daysIn, duration, held, kw, rowTime, span, uah, when, withDay, type Days } from './offgridText'
import {
  benefitText,
  cheaperText,
  clock5,
  controllerLabel,
  countdown,
  floor5,
  gridBack,
  gridNote,
  incomerHeldSec,
  nextOutage,
  offTitle,
  powerState,
  recommended,
  rightFor,
  scheduledEnd,
  verdict,
  type Tone,
} from './power'
import { EnergyPanel } from './EnergyPanel'
import { nowrap, tnum, useTypography } from './offgridTypo'
import type { OffgridData } from './useOffgrid'
import './offgridBlock.css'

const NB = '\u00a0'

const SOURCE: Record<LoadSource, string> = {
  plan: 'план споживання',
  avg7d: 'середнє за 7 днів',
  mixed: 'план споживання і середнє за 7 днів',
  none: 'немає ні плану, ні історії',
}

// MODE_ICON: the state line's neutral icon of the power mode; none for
// «Знеструмлено», «Перехід» and «Невідомо» (§13 п.15).
function modeIcon(sp: EdgeSupply | undefined): IconName | undefined {
  switch (sp?.mode) {
    case 'grid':
      return 'lightning'
    case 'generator':
      return 'engine'
    case 'island':
      // §14.10 п.92: battery-medium at any charge; by the charge only the
      // battery's node on the panel.
      return 'battery-medium'
    default:
      return undefined
  }
}

function Mark() {
  return (
    <span className="og-mark">
      <Ic n="check" />
      <span>
        Порада<span className="vp">:</span>
      </span>
    </span>
  )
}

function Caret() {
  return (
    <span className="og-car">
      <Ic n="caret-down" />
    </span>
  )
}

type FieldRow = { label: string; value: string; sev?: Tone }

function cabinet(sp: EdgeSupply): FieldRow[] {
  return [
    // §13.1 п.44: the positions as on the cabinet — PQ, OFF, VSG.
    { label: 'Перемикач на шафі', value: sp.switch === 'off' ? 'OFF' : sp.switch_label, sev: 'plain' },
    { label: 'Режим УЗЕ', value: sp.ess_mode_label, sev: (sp.ess_mode === 'vsg' || sp.ess_mode === 'mixed') && !rightFor(sp) ? 'warn' : 'plain' },
    // §1 п.6, §14.10 п.99: no red in the state line's fields.
    { label: 'Хто керує', value: controllerLabel(sp), sev: 'plain' },
  ]
}

const SEV_CLASS: Partial<Record<Tone, string>> = { warn: 'w', err: 'err' }

// Head is the state line (ems_offgrid_block_ui.md §5): the mode's icon,
// the mode with its start, how long and what the grid does; the cabinet
// fields beside it with «✓ як треба»; the limits under it; then what
// the IoT2050 warns of.
function Head({
  icon,
  lead,
  more,
  fields,
  ok,
  limits,
  extra,
  restriction,
  children,
}: {
  icon?: IconName
  lead: string
  more: string[]
  fields: FieldRow[]
  ok?: string
  // restriction: what is wrong, at the place of «✓ як треба» (§5, §13 п.23).
  restriction?: string
  limits?: string
  extra?: string
  children?: ReactNode
}) {
  return (
    <div className="og-head">
      <div className="og-st">
        <h3 className="og-st-h">
          {icon && (
            <span className="og-st-ic">
              <Ic n={icon} />
            </span>
          )}
          <span>
            <span className="og-st-lead">
              {tnum(lead)}
              {more.length > 0 && <span className="vp">,</span>}
            </span>{' '}
            {more.length > 0 && (
              <span className="og-st-more">
                {more.map((p, i) => (
                  <Fragment key={p}>
                    {i > 0 && (
                      <>
                        <span className="og-sep" aria-hidden="true">
                          ·
                        </span>{' '}
                      </>
                    )}
                    <span className="og-st-p">
                      {tnum(p, true)}
                      {i < more.length - 1 && <span className="vp">,</span>}
                    </span>
                  </Fragment>
                ))}
              </span>
            )}
          </span>
        </h3>
        <div className="og-st-fw">
          <dl className="og-st-f">
            {fields.map((f) => (
              <div className="og-sf" key={f.label}>
                <dt>{f.label}</dt>
                <dd className={f.sev ? SEV_CLASS[f.sev] : undefined}>{f.value}</dd>
              </div>
            ))}
          </dl>
          {ok && (
            <p className="og-st-ok">
              <Ic n="check-circle" />
              <span aria-hidden="true">як треба</span>
              <span className="vh">Перемикач і режим — як треба {ok}</span>
            </p>
          )}
          {!ok && restriction && (
            <p className="og-st-ok og-st-r">
              <Ic n="warning-circle" />
              <span>Обмеження: {restriction}</span>
            </p>
          )}
        </div>
      </div>
      {limits && <p className="og-lim">{nowrap(limits, /(?<=; ).+$/)}</p>}
      {extra && <p className="og-st-x">{tnum(extra, true)}</p>}
      {children}
    </div>
  )
}

// Flow is the diagram of «Система» in the block (§10.7): its data, the
// starts and stops under way, the site's place for the PV's night.
export type Flow = { allocation: LiveAllocation; location: Location | null; commands: FlowCommands }

// FlowSide is the block's right column: «Енергія зараз» (§6); a click
// opens «Система».
function FlowSide({
  flow,
  sp,
  essWarn,
  incomers,
  genByPower,
  tz,
  now,
  onOpen,
}: {
  flow: Flow
  sp?: EdgeSupply
  essWarn?: boolean
  incomers?: number
  genByPower?: boolean
  tz: string
  now: Date
  onOpen?: () => void
}) {
  return (
    <div className="og-en">
      <EnergyPanel
        allocation={flow.allocation}
        commands={flow.commands}
        location={flow.location}
        sp={sp}
        essWarn={essWarn}
        incomers={incomers}
        genByPower={genByPower}
        timeZone={tz}
        now={now}
        onOpen={onOpen}
      />
    </div>
  )
}

// ISLAND_SHORT: the cloud's «Острів до кінця» that does not last
// (IslandShortWhy, internal/offgrid/advice.go).
const ISLAND_SHORT = 'не вистачить до мережі'

// Options is «Варіанти» (§7.1 п. 3): a row per variant, the advised one
// marked, «Впритул» on the tight one; the notes under the table.
function Options({
  title = 'Варіанти',
  a,
  tz,
  now,
  switchPct,
  islandNote,
  notes = [],
  days = daysIn(tz, now),
  end,
  merged = false,
}: {
  title?: string
  a: Advice
  tz: string
  now: Date
  days?: Days
  switchPct?: number
  islandNote?: ReactNode
  notes?: ReactNode[]
  // end: the grid the table counts to — the outage's end, or now + N h.
  end?: string
  // merged: the island goes on into an outage on the schedule; its end is
  // not the grid's (§13 п.41, §13.1 п.23).
  merged?: boolean
}) {
  // §1 п.13, 17: one basis, under the table; «✓ Порада» first, the other
  // possible ones by their cost, the impossible or needless last.
  const all = notes.filter(Boolean)
  const rank = (v: Advice['variants'][number]) => (v.id === a.recommended ? 0 : v.feasible ? 1 : 2)
  const variants = [...a.variants].sort((x, y) => rank(x) - rank(y) || (x.cost_uah ?? Infinity) - (y.cost_uah ?? Infinity))
  // §14.10 п.95, §13.1 п.23: the cloud's neutral words with the time —
  // «не вистачить до мережі о 16:00»; merged, «до 22:00» for «до мережі».
  const note = (v: Advice['variants'][number]) => {
    if (!end || !v.why) return v.why
    const until = withDay(days(end), clock(end, tz))
    if (v.why === ISLAND_SHORT) return merged ? 'не вистачить до ' + until : v.why + ' ' + withDay(days(end), 'о' + NB + clock(end, tz))
    return merged ? v.why.replace(/^не потрібен: до мережі /, 'не потрібен: до ' + until + ' ') : v.why
  }
  // A tight variant has its figures; one not possible or not needed says why across them.
  const across = (v: Advice['variants'][number]) => !v.feasible && !(v.tight && v.cost_uah !== null)
  const figures = (v: Advice['variants'][number]) => [uah(v.cost_uah), fuel(v.fuel_l), String(v.stops), Math.round(v.end_soc_pct) + NB + '%']
  // The mockup's name of a variant: a hidden mark ends each piece, so a
  // screen reader hears one sentence (v7.4, TP26).
  const name = (v: Advice['variants'][number]) => {
    const rec = v.id === a.recommended
    const sub = [
      v.switch_at ? 'генератор ' + withDay(days(v.switch_at), 'о' + NB + clock(v.switch_at, tz)) + (switchPct !== undefined ? ', коли заряд дійде до ' + switchPct + NB + '%' : '') : '',
      ...(v.notes ?? []),
    ]
      .filter(Boolean)
      .join('; ')
    const extra = v.id === 'A' ? islandNote : undefined
    const next = sub ? NB + '—' : extra ? '.' : ''
    return (
      <>
        <span className="og-o-h">
          {rec && <Mark />}
          <span className="og-o-n">
            {v.label}
            {(v.tight ? ',' : next) && <span className="vp">{v.tight ? ',' : next}</span>}
          </span>
          {v.tight && (
            <span className="og-tag">
              <span>
                Впритул
                {next && <span className="vp">{next}</span>}
              </span>
            </span>
          )}
        </span>
        {sub && (
          <span className="og-o-sub">
            {tnum(sub)}
            {extra && <span className="vp">.</span>}
          </span>
        )}
        {extra && <span className="og-o-note">{extra}</span>}
      </>
    )
  }
  return (
    <div className="og-sec og-opts">
      <h5 className="og-sec-h">{tnum(title, true)}</h5>
      <div className="og-tblw">
        <table className="og-tbl">
          <thead>
            <tr>
              <th scope="col">Варіант</th>
              <th scope="col" className="n">
                Вартість
              </th>
              <th scope="col" className="n">
                Пальне
              </th>
              <th scope="col" className="n">
                Короткі зупинки
              </th>
              <th scope="col" className="n">
                Заряд на кінець
              </th>
            </tr>
          </thead>
          <tbody>
            {variants.map((v) => (
              <tr key={v.id} className={v.id === a.recommended ? 'is-rec' : undefined}>
                <th scope="row">{name(v)}</th>
                {across(v) ? (
                  <td colSpan={4} className="og-o-na">
                    {tnum(note(v) ?? '')}
                  </td>
                ) : (
                  figures(v).map((x, i) => (
                    <td key={i} className="n">
                      {x}
                    </td>
                  ))
                )}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <ul className="og-cards" role="list">
        {variants.map((v) => (
          <li key={v.id} className={'og-card' + (v.id === a.recommended ? ' is-rec' : '')}>
            {name(v)}
            {across(v) ? (
              <p className="og-o-na">{tnum(note(v) ?? '')}</p>
            ) : (
              <dl className="og-card-dl">
                {figures(v).map((x, i) => (
                  <div key={i}>
                    <dt>{['Вартість', 'Пальне', 'Короткі зупинки', 'Заряд на кінець'][i]}</dt>
                    <dd>{x}</dd>
                  </div>
                ))}
              </dl>
            )}
          </li>
        ))}
      </ul>
      {all.length > 0 && (
        <ul className="og-notes" role="list">
          {all.map((n, i) => (
            <li key={i}>{typeof n === 'string' ? tnum(n) : n}</li>
          ))}
        </ul>
      )}
    </div>
  )
}

// fuel is the variant's fuel: one decimal, «0 л» with none (the mockup v7.4).
const fuel = (l: number) => (l === 0 ? '0' : l.toLocaleString('uk-UA', { minimumFractionDigits: 1, maximumFractionDigits: 1 })) + NB + 'л'

// basisText is the one basis of «Варіанти»: the load the outage's rows
// were counted from (§7.4, §13 п.9).
// §13.1 п.6, п.35: the basis the rows were counted from.
function basisText(source: LoadSource | undefined, margin: number): string {
  const by = { avg7d: 'за середнім споживанням за 7 днів', plan: 'за планом споживання', mixed: 'за планом споживання і середнім за 7 днів' }
  return source && source !== 'none' ? 'Пораховано ' + by[source] + ' плюс запас ' + margin + NB + '%.' : ''
}

function rechargeText(o: { recharge_uah_per_kwh?: number; recharge_estimated?: boolean }): ReactNode {
  if (o.recharge_uah_per_kwh === undefined) return ''
  const v = o.recharge_uah_per_kwh.toLocaleString('uk-UA', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  return (
    <>
      Дозаряд після відключення — <span className="nw">{v + NB + 'грн/кВт·год'}</span>
      {(o.recharge_estimated ? ', оцінка' : '') + '.'}
    </>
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
      <b>{e.label}</b>, {e.seconds} с{e.typical ? ' (' + e.typical + ')' : ''}
      {facts.length > 0 ? ' · ' + facts.join(' · ') : ''}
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

// Across midnight as the row says it: «22:00 – завтра 02:00» (§1 п.20).
function outageSpan(r: OutageReserve, tz: string, now: Date): string {
  const across = dayOf(new Date(Date.parse(r.end) - 1).toISOString(), tz, new Date(r.start)) !== ''
  return (across ? when(r.start, tz, now) + ' – ' + when(r.end, tz, now) : span(r.start, r.end, tz, now)) + (r.kind === 'other' ? ' · позапланове' : '')
}

// groupDay names an outage's day for its group: «сьогодні, 01.12»,
// «завтра, 02.12» or the date.
function groupDay(iso: string, tz: string, now: Date): string {
  const w = dayWord(iso, tz, now)
  return w === 'сьогодні' || w === 'завтра' ? w + ', ' + dm(new Date(iso), tz) : w
}

const dm = (d: Date, tz: string) => new Intl.DateTimeFormat('uk-UA', { day: '2-digit', month: '2-digit', timeZone: tz }).format(d)

function dayWord(iso: string, tz: string, now: Date): string {
  const n = daysFrom(iso, tz, now)
  return n === 0 ? 'сьогодні' : n === 1 ? 'завтра' : dm(new Date(iso), tz)
}

// View is what the block counts from: the plan on the chart — the
// applied one, or the draft while it differs (§10.4 п. 3) — and the
// advice for each of its outages (§10.5).
type View = { reserves: OutageReserve[]; outages: OutageAdvice[]; draft: boolean }

const DRAFT_MARK = 'за чернеткою, не застосовано'

const pct = (v: number | undefined) => (v === undefined ? '—' : Math.round(v) + NB + '%')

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
  days,
}: {
  o: OutageAdvice
  tz: string
  end: string
  floorPct: number
  onDeep?: (on: boolean) => void
  days: Days
}) {
  const [anchorRef, pad, hold, release] = useAnchor(o)
  const id = useId()
  const floor = o.deep_floor_pct ?? 10
  if (!o.deep_available || (!o.deep && !o.lasts_until)) return null
  const held = !!o.deep && !o.deep_pending
  // While the device has not confirmed, the advice counts without it: the
  // hint and what the box gives stay (§8.3).
  const hint = held
    ? ''
    : o.deep_lasts
      ? 'З дозволом нижче ' + floorPct + NB + '% вистачить до мережі — без генератора і без зайвої зупинки.'
      : 'І з дозволом нижче ' + floorPct + NB + '% до' + NB + withDay(days(end), clock(end, tz)) + ' не вистачить — генератор однаково потрібен.'
  const gives = !held && o.deep_until ? withDay(days(o.deep_until), clock5(o.deep_until, tz)) : ''
  const same = held && !!o.lasts_until
  const described = [o.deep_pending && id + '-wait', hint && id + '-hint', id + '-note', same && id + '-same'].filter(Boolean).join(' ')
  return (
    <div className="og-chk" onPointerLeave={release} onBlur={release}>
      {pad > 0 && <div aria-hidden="true" data-anchor-pad style={{ height: pad }} />}
      {hint && (
        <p className="og-hint" id={id + '-hint'}>
          {tnum(hint)}
        </p>
      )}
      {onDeep && (
        <label className="og-chk-l" ref={anchorRef}>
          <input
            type="checkbox"
            checked={!!o.deep}
            aria-describedby={described}
            onChange={(e) => {
              hold()
              onDeep(e.target.checked)
            }}
          />
          <span className="og-chk-t">
            Дозволити розряд до {floor + NB}%{' '}
            <span className="og-chk-end">
              на{NB}це{NB}відключення
              {gives && (
                <span className="og-pv">
                  <span className="vp">, </span>
                  {'до' + NB}
                  <span className="t">{gives}</span>
                </span>
              )}
            </span>
            {o.deep_pending && (
              <span className="og-chk-w" id={id + '-wait'} aria-hidden="true">
                чекає підтвердження пристрою<span className="vp">.</span>
              </span>
            )}
          </span>
        </label>
      )}
      {onDeep && (
        <p className="og-chk-n" id={id + '-note'}>
          Без дозволу острів зупиняється на {floorPct + NB}%; 5{NB}% — межа виробника. Дозвіл діє лише на це відключення.
        </p>
      )}
      {same && (
        <p className="og-chk-x" id={id + '-same'}>
          Час генератора той самий: дозвіл не змінює порога переходу на генератор.
        </p>
      )}
    </div>
  )
}

// rowAdvice is the row's «✓ Порада» line (§9): the advised variant and
// what it takes.
function rowAdvice(o: OutageAdvice | undefined, tz: string, days: Days, switchPct?: number): string {
  const rec = recommended(o?.advice)
  if (!o || !rec) return ''
  if (rec.id === 'C' && rec.switch_at)
    return rec.label + ' — генератор ' + withDay(days(rec.switch_at), 'о' + NB + clock(rec.switch_at, tz)) + (switchPct !== undefined ? ', коли заряд дійде до ' + switchPct + NB + '%' : '') + '.'
  if (rec.id === 'A') return rec.label + ' — генератор не потрібен.'
  const benefit = benefitText(o.advice)
  return rec.label + (benefit ? ' — ' + benefit : '') + '.'
}

type Field = { label: string; value: string; sub?: string }

// OutageRow is one outage of the horizon (§9, §10.5 п. 1–3, 5): the
// verdict in a word with a neutral tail, the figures, the advice, the
// permission and the variants on demand.
function OutageRow({
  data,
  view,
  r,
  tz,
  now,
  mark,
  onDeep,
}: {
  data: OffgridData
  view: View
  r: OutageReserve
  tz: string
  now: Date
  mark: boolean
  onDeep?: (r: OutageReserve, on: boolean) => void
}) {
  const id = useId()
  const o = adviceOf(view, r)
  const planned = o?.final ? undefined : (r.plan_soc_start_pct ?? o?.soc_pct)
  const v = verdict(r, planned, tz, o)
  const settings = data.reserve?.settings
  const switchPct = settings?.generator_switch_soc_pct
  const floorPct = settings?.island_soc_floor_pct ?? 20
  const ok = v.tone === 'ok'
  const rec = recommended(o?.advice)
  const margin = r.error_margin_pct
  // §1 п.20: no day on the row's own day, else against now.
  const days = daysIn(tz, now, r.start)
  const [open, setOpen] = useOpen('outage.' + r.start, false)
  // §11: what the tick changed, said once the plan has counted it.
  const [said, say] = useSay()
  const ticked = useRef<boolean | null>(null)
  useEffect(() => {
    if (ticked.current === null || !o || !!o.deep !== ticked.current) return
    ticked.current = null
    const floor = o.deep_floor_pct ?? 10
    if (o.deep && o.deep_pending) {
      say('Дозвіл розряду до ' + floor + ' % чекає підтвердження пристрою.')
      return
    }
    const deep = o.deep ? ', з розрядом до ' + floor + ' %' : ''
    const until = o.lasts_until ? ' до ' + withDay(days(o.lasts_until), clock5(o.lasts_until, tz)) : ' до мережі'
    const same = o.deep && o.lasts_until ? ' Час генератора той самий: дозвіл не змінює порога переходу на генератор.' : ''
    say('Батареї вистачить' + until + deep + ', із запасом ' + margin + ' %.' + same)
  }, [o, tz, margin, say, days])
  const tick = onDeep
    ? (on: boolean) => {
        ticked.current = on
        onDeep(r, on)
      }
    : undefined

  const word = r.need_kwh === null ? 'Розрахунок неможливий' : ok ? 'Вистачить' : 'Не вистачить'
  // §14.13: the grid on an incomer — enough on the plan's condition; not
  // enough even so goes by the usual rules, no «якщо».
  const ifBack = !!o?.if_back && !!o.plan_grid_from && ok
  const tail = ifBack
    ? 'якщо повернетесь на мережу до ' + withDay(days(o.plan_grid_from as string), clock(o.plan_grid_from as string, tz))
    : rec?.id === 'C' && rec.switch_at
      ? 'генератор ' + withDay(days(rec.switch_at), 'о' + NB + clock(rec.switch_at, tz))
      : r.short && r.runs_out_at
        ? 'батареї лише до ' + withDay(days(r.runs_out_at), clock5(r.runs_out_at, tz))
        : !ok && !o?.lasts_until
          ? v.note
          : undefined
  const marks = [
    ...(o?.deep ? ['розряд до ' + (o.deep_floor_pct ?? 10) + NB + '% дозволено'] : []),
    ...(r.kind === 'other' ? ['позапланове'] : []),
    ...(mark && view.draft ? [DRAFT_MARK] : []),
  ]
  const startAt = clock(r.start, tz)
  // §13 п.41, §13.1 п.21–22: a row counted from the charge now — the first
  // later one, or the merged one once the grid is on an input.
  const fromNow = !!o && (!!o.from_now || !!o.merged)
  const fields: Field[] = fromNow
    ? o?.start_soc_pct !== undefined
      ? [{ label: 'Заряд на ' + startAt + ' без мережі', value: pct(o.start_soc_pct), sub: 'із запасом ' + margin + NB + '%' }]
      : []
    : [{ label: 'Заряд на ' + startAt + ' за планом', value: pct(planned ?? r.plan_soc_start_pct) }]
  if (o?.lasts_until) {
    const deep = o.deep && !o.deep_pending ? 'з розрядом до ' + (o.deep_floor_pct ?? 10) + NB + '%, ' : ''
    fields.push(
      { label: 'Батареї вистачить', value: 'до' + NB + withDay(days(o.lasts_until), clock5(o.lasts_until, tz)), sub: deep + 'із запасом ' + margin + NB + '%' },
      { label: 'Мережа за графіком', value: withDay(days(r.end), 'о' + NB + clock(r.end, tz)) },
    )
    // §13 п.36: the row says the time with the plan's sun; without it, here.
    if (o.nosun_until && o.nosun_until !== o.lasts_until)
      fields.push({ label: 'Без сонця вистачить до', value: withDay(days(o.nosun_until), clock5(o.nosun_until, tz)) })
  } else {
    fields.push(
      // §13.1 п.39: the plan's own number, the УЗЕ's losses in, rounded once.
      { label: 'Потрібно на ' + startAt, value: Math.round(r.target_exact_pct ?? r.target_pct) + NB + '%', sub: 'нижня межа ' + floorPct + NB + '% і втрати УЗЕ' },
    )
    fields.push(
      r.need_kwh === null
        ? { label: 'Споживання за відключення', value: 'невідоме', sub: SOURCE.none + ': запас ' + r.target_pct + NB + '%' }
        : {
            label: 'Споживання за відключення',
            value: Math.round(r.need_kwh).toLocaleString('uk-UA') + NB + 'кВт·год',
            sub: SOURCE[r.source] + ' плюс запас ' + r.error_margin_pct + NB + '%',
          },
    )
  }
  const notes = [v.note && v.note !== tail && !o?.lasts_until ? v.note : ''].filter(Boolean)
  const line = rowAdvice(o, tz, days, switchPct)
  // §13.1 п.40: an outage the plan does not reach yet — its day's prices
  // come later; no verdict, no icon, no variants.
  if ((data.advice?.outages?.length ?? 0) > 0 && !o && r.plan_soc_start_pct === undefined && !view.draft)
    return (
      <li className="og-li" aria-label={'Відключення ' + outageSpan(r, tz, now)}>
        <h5>
          <span className="og-row og-row-n">
            <span className="og-ico" />
            <span className="og-txt">
              <span className="og-r-time t">{rowTime(r.start, r.end, tz, now)}</span>{' '}
              <span className="og-r-tail">
                <span className="og-r-tt">план на {dm(new Date(r.start), tz)} — після цін РДН</span>
              </span>
            </span>
          </span>
        </h5>
      </li>
    )
  return (
    <li className="og-li" aria-label={'Відключення ' + outageSpan(r, tz, now)}>
      <p className="vh" role="status">
        {said}
      </p>
      <h5>
        <button
          type="button"
          className="og-trg og-row"
          id={id + '-t'}
          aria-expanded={open}
          aria-controls={id + '-p'}
          aria-label={[rowTime(r.start, r.end, tz, now), word.toLowerCase(), tail ?? '', ...marks].filter(Boolean).join(', ')}
          onClick={() => setOpen(!open)}
        >
          <span className={'og-ico ' + (ok ? 'is-ok' : 'is-w')}>
            <Ic n={ok ? 'check-circle' : 'warning-circle'} />
          </span>
          <span className="og-txt">
            <span className="og-r-time t">{rowTime(r.start, r.end, tz, now)}</span>{' '}
            <span className={'og-r-verdict' + (ok ? ' is-ok' : '') + (tail || marks.length > 0 ? ' has-tail' : '')}>
              {word}
              <span className="vp">.</span>
            </span>
            {(tail || marks.length > 0) && (
              <>
                {' '}
                <span className="og-r-tail">
                  {tail && <span className="og-r-tt">{tnum(tail)}</span>}
                  {marks.map((m, i) => (
                    <Fragment key={m}>
                      {(tail || i > 0) && ' '}
                      <span className="og-allow">{m}</span>
                    </Fragment>
                  ))}
                </span>
              </>
            )}
          </span>
          <span className="og-aside">
            <Caret />
          </span>
        </button>
      </h5>
      <div className="og-panel" id={id + '-p'} role="region" aria-labelledby={id + '-t'} hidden={!open}>
        {fromNow && (
          <p className="og-hint">
            Пораховано так, ніби мережа не повернеться до <span className="t">{clock(r.start, tz)}</span>: від заряду зараз.
          </p>
        )}
        {!fromNow && o?.plan_grid_from && (
          <p className="og-hint">
            Пораховано за планом: план чекає мережу з <span className="t">{clock(o.plan_grid_from, tz)}</span>.
          </p>
        )}
        <div className="og-sec">
          <dl className="og-fields">
            {fields.map((f) => (
              <div className="og-f" key={f.label}>
                <dt>
                  <span>{tnum(f.label)}</span>
                </dt>
                <dd>
                  <span className="og-f-v">{tnum(f.value)}</span>
                  {f.sub && <span className="og-f-sub">{nowrap(f.sub, /(?<=, )із запасом \d+\u00a0%$/)}</span>}
                </dd>
              </div>
            ))}
          </dl>
        </div>
        {line && (
          <p className="og-adv">
            <Mark />
            <span>{tnum(line)}</span>
          </p>
        )}
        {ifBack && o?.stay_until && (
          <p className="og-adv og-stay">
            <span className="og-ico is-w">
              <Ic n="warning-circle" />
            </span>
            <span>
              Якщо лишитесь в острові: батареї вистачить до <span className="t">{withDay(days(o.stay_until), clock5(o.stay_until, tz))}</span>, далі генератор
            </span>
          </p>
        )}
        {o && <Deep o={o} tz={tz} end={r.end} floorPct={floorPct} onDeep={tick} days={days} />}
        {o && <LimitLoad a={o.advice} />}
        {o && !ifBack && <Options a={o.advice} tz={tz} now={now} days={days} switchPct={switchPct} end={r.end} notes={[cheaperText(o.advice), rechargeText(o), SHORT_STOP]} />}
        {notes.length > 0 && (
          <ul className="og-notes" role="list">
            {notes.map((n) => (
              <li key={n}>{n}</li>
            ))}
          </ul>
        )}
      </div>
    </li>
  )
}

// Outages are the rows of the horizon in a group per day (§9).
function Outages({
  rows,
  back,
  data,
  view,
  tz,
  now,
  onDeep,
}: {
  rows: OutageReserve[]
  // back: the outage the grid came back early from — a neutral line in
  // its day's group, no fold (§13 п.19, §13.1 п.1).
  back?: OutageReserve
  data: OffgridData
  view: View
  tz: string
  now: Date
  onDeep?: (r: OutageReserve, on: boolean) => void
}) {
  const all = back ? [back, ...rows].sort((x, y) => Date.parse(x.start) - Date.parse(y.start)) : rows
  if (all.length === 0) return null
  const days: { day: string; rows: OutageReserve[] }[] = []
  for (const r of all) {
    const day = groupDay(r.start, tz, now)
    const last = days[days.length - 1]
    if (last?.day === day) last.rows.push(r)
    else days.push({ day, rows: [r] })
  }
  return (
    <>
      {days.map((g) => (
        <div className="og-grp" key={g.day}>
          <h4 className="og-grp-h">
            <span>Відключення {g.day}</span>
          </h4>
          <ul className="og-rows" role="list">
            {g.rows.map((r) =>
              r === back ? (
                <li key={r.start} className="og-li og-li-n">
                  <p className="og-n">{(r.not_come ?? '').charAt(0).toUpperCase() + (r.not_come ?? '').slice(1)}</p>
                </li>
              ) : (
                <OutageRow key={r.start} data={data} view={view} r={r} tz={tz} now={now} mark={r === rows[0]} onDeep={onDeep} />
              ),
            )}
          </ul>
        </div>
      ))}
    </>
  )
}

// Card is the one «Порада» of the block (§7): the action in words, the
// big time with its countdown and condition, the lines under it, then
// what opens on demand. calm: nothing to do — no tint, no yellow.
type Card = {
  icon: IconName
  action: string
  // day: «завтра» or the date before the time on another day (§1 п.18).
  day?: string
  time?: string
  countdown?: string
  condition?: string
  calm?: boolean
}

function AdviceCard({ c, children, more, moreLabel, open: initial }: { c: Card; children?: ReactNode; more?: ReactNode; moreLabel?: string; open?: boolean }) {
  const [open, setOpen] = useOpen('advice.' + (moreLabel ?? ''), !!initial)
  const id = useId()
  return (
    <section className={'og-act' + (c.calm ? ' is-calm' : '')} aria-label="Порада">
      <div className="og-act-body">
        <span className="og-tile">
          <Ic n={c.icon} />
        </span>
        <div className="og-eyebrow" aria-hidden="true">
          <Mark />
        </div>
        <div className="og-act-text">
          <h4 className={'og-act-h' + (c.time ? ' is-inline' : '')} id={id + '-h'}>
            <span className="vh">Порада: </span>
            <span className="og-verb">{c.action}</span>
            {c.time && (
              <>
                {' '}
                <span className="og-when">
                  <span className="og-np">{c.day ? c.day + ' о' : 'о'}</span>
                  {NB}
                  <span className="og-big t">{c.time}</span>
                </span>
              </>
            )}
          </h4>
          {c.countdown && (
            <p className="og-count">{tnum(c.countdown, true)}</p>
          )}
          {c.condition && <p className="og-cond">{c.condition}</p>}
          {children}
        </div>
      </div>
      {more && (
        <>
          <button
            type="button"
            className="og-trg og-band"
            id={id + '-t'}
            aria-expanded={open}
            aria-controls={id + '-p'}
            aria-describedby={id + '-h'}
            onClick={() => setOpen(!open)}
          >
            <span className="og-aside">
              <span className="og-lbl">{moreLabel}</span>
              <Caret />
            </span>
          </button>
          <div className="og-panel" id={id + '-p'} role="region" aria-labelledby={id + '-t'} hidden={!open}>
            {more}
          </div>
        </>
      )}
    </section>
  )
}

function Bullets({ title, items }: { title?: string; items: ReactNode[] }) {
  return (
    <div className="og-sec">
      {title && <h5 className="og-sec-h">{title}</h5>}
      <ul className="og-bul" role="list">
        {items.map((x, i) => (
          <li key={i}>{typeof x === 'string' ? tnum(x) : x}</li>
        ))}
      </ul>
    </div>
  )
}

// Steps is «Порядок подій» (§7.1): the outage's times in order, each
// with its icon; the past muted, now outlined, the generator in yellow.
type Step = { at: string; text: string; icon: IconName; tone?: 'past' | 'now' | 'warn'; sub?: string }

function Steps({ steps, tz, now }: { steps: Step[]; tz: string; now: Date }) {
  const id = useId()
  const sorted = [...steps].sort((a, b) => Date.parse(a.at) - Date.parse(b.at))
  return (
    <figure className="og-sec og-lad" aria-labelledby={id}>
      <h5 className="og-sec-h" id={id}>
        Порядок подій
      </h5>
      <ol role="list">
        {sorted.map((st) => (
          <li key={st.at + st.text} className={st.tone ? 'is-' + st.tone : undefined}>
            <span className="og-lad-ic">
              <Ic n={st.icon} />
            </span>
            <span className="og-lad-time t">{when(st.at, tz, now)}</span>
            <span className="og-lad-name">
              {st.text}
              {st.sub && <span className="vp">,</span>}
            </span>
            {st.sub && <span className="og-lad-sub">{st.sub}</span>}
          </li>
        ))}
      </ol>
    </figure>
  )
}

// SHORT_STOP is the variants' «коротка зупинка» (ems_offgrid_advice.md §6.2, 02.12).
const SHORT_STOP = (
  <>
    Коротка зупинка — перерва живлення: перехід на острів чи генератор — <span className="t">2–4{NB}хв</span>, повернення на мережу — лише на час
    перемикання вимикачів; рахуються від початку відключення.
  </>
)

// Off is state 3: the grid is gone and this is the page's headline —
// the status line, the limits, one «Порада» (ems_offgrid_block_ui.md
// §5, §7); the diagram on the right.
// useSecond re-renders every second while on: a counter that runs.
function useSecond(on: boolean): Date | undefined {
  const [at, setAt] = useState<Date>()
  useEffect(() => {
    if (!on) return
    const id = setInterval(() => setAt(new Date()), 1000)
    return () => clearInterval(id)
  }, [on])
  return on ? at : undefined
}

// The steps back to the grid (ems_offgrid_block_ui.md §7.5): word for word
// for an island Encombi holds; for one the IoT2050 holds, §13 п.17's.
const BACK_ENCOMBI = [
  'Поставте перемикач на шафі в OFF: острів тримає Encombi, тож кнопка «Зупинка острова» його не зупинить.',
  'Переконайтесь, що УЗЕ зупинена: шина лишиться без живлення до ввімкнення вводу.',
  'Лише тоді вмикайте ввід — кнопкою на самому вимикачі; блокування на неї не діє.',
  'Потім перемикач — у PQ: УЗЕ і СЕС підключаться самі за кілька хвилин (УЗЕ запускає Encombi).',
]
// «Як діяти» of «Порада» (§7.1, §7.4): with the generator to start, and
// with the island lasting. The order is the site's (§13.1 п.43): the island
// stopped by OFF first, the generator and its breaker, PQ once its voltage is
// there; buttons: the IoT2050 holds the island without rule 8.
const whoGen = (buttons: boolean): ReactNode[] => [
  <>
    Генератор запускають <b>вручну на його панелі</b>, близько 4 хв.
  </>,
  'Генератор, вводи й перемикач на шафі — вручну: система сама генератор не запускає.',
  <>
    Спершу перемикач на шафі — <b>в OFF</b>: острів зупиниться. Потім запустіть генератор і ввімкніть його вимикач. Коли з'явиться напруга генератора — перемикач{' '}
    <b>у PQ</b>
    {buttons ? ', і натисніть «Пуск УЗЕ з генератором» на локальній консолі IoT2050' : ''}: УЗЕ підлаштується під генератор.
  </>,
  <>
    Перехід з острова на генератор — коротка зупинка живлення <span className="t">2–4{NB}хв</span>.
  </>,
]

// whoCalm: the island lasting. The way back ends with PQ (§13.1 п.45); the
// sun's words wait for ems_offgrid_island_generator.md §4.7 п.1–2 (§14.10
// п.116).
function whoCalm(deepHeld: boolean, floorPct: number, buttons: boolean): ReactNode[] {
  return [
    <>
      Острів триває до мережі
      {deepHeld && (
        <>
          {'; нижче ' + floorPct + ' % — лише '}
          <span className="t">з цим дозволом</span>
        </>
      )}
      .
    </>,
    <>
      Повернення на мережу — з короткою зупинкою живлення: спершу перемикач на шафі — <b>в OFF</b>, острів зупиниться; потім вмикайте ввід; потім перемикач{' '}
      <b>у PQ</b>
      {buttons ? ', і натисніть «Пуск УЗЕ» і «Пуск СЕС».' : ' — УЗЕ і СЕС підключаться за кілька хвилин.'}
    </>,
    <>
      Якщо заряд падає швидше за прогноз, генератор лишається запасним: спершу перемикач на шафі — <b>в OFF</b>, а в PQ — коли з'явиться напруга генератора.
    </>,
  ]
}

// protectStop is the protection's stop the card says (§7.3, §14.10 п.99):
// latched now, or from the line the IoT2050 keeps once writing has gone
// on to «mode_stop» — «13:10 УЗЕ зупинена захистом: <причина>. Запис …».
function protectStop(write: { state?: string; reason?: string; stopped_at?: string } | undefined, sp: EdgeSupply | undefined, tz: string): { at?: string; reason?: string } | undefined {
  if (write?.state === 'stopped') return { at: write.stopped_at ? clock(write.stopped_at, tz) : undefined, reason: write.reason }
  const m = sp?.stop_warning?.match(/^(\d{2}:\d{2}) УЗЕ зупинена захистом: (.*?)\. Запис увімкнено/)
  return m ? { at: m[1], reason: m[2] } : undefined
}

// The generator's steps back (§13.1 п.11–13, 36): by the switch under
// Encombi and with rule 8, by the console's buttons without it.
const GEN_BACK_OFF = 'Зупиніть генератор на його панелі й вимкніть вимикач генератора: шина лишиться без живлення до ввімкнення вводу.'
const GEN_BACK_IN = 'Лише тоді вмикайте ввід мережі — кнопкою на самому вимикачі; блокування на неї не діє.'
const GEN_BACK_SWITCH = [
  'Поставте перемикач на шафі в OFF: УЗЕ зупиниться.',
  GEN_BACK_OFF,
  GEN_BACK_IN,
  'Потім перемикач — у PQ: УЗЕ і СЕС підключаться самі за кілька хвилин.',
]
const GEN_BACK_BUTTONS = ['Зупиніть УЗЕ: «Зупинка УЗЕ» на локальній консолі IoT2050.', GEN_BACK_OFF, GEN_BACK_IN, 'Потім натисніть «Пуск УЗЕ» і «Пуск СЕС».']

// The last step by the cabinet switch's transitions (§4.3 rule 8, §13 п.17;
// §14.10 п.51–52): with them the switch through OFF starts all.
const BACK_BY_SWITCH = 'Потім перемикач — на кілька секунд в OFF, далі в PQ: УЗЕ і СЕС підключаться самі за кілька хвилин.'
const backIot = (auto: boolean) => [
  'Натисніть «Зупинка острова» на локальній консолі IoT2050 або поставте перемикач на шафі в OFF.',
  BACK_ENCOMBI[1],
  BACK_ENCOMBI[2],
  auto ? BACK_BY_SWITCH : 'Потім перемикач — у PQ, і натисніть «Пуск УЗЕ» і «Пуск СЕС».',
]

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
  write?: { state?: string; reason?: string; stopped_at?: string }
  onOpenSystem?: () => void
}) {
  const adv = data.advice
  const a = adv?.available
  const back = gridBack(sp)
  const tick = useSecond(back && !!sp.incomer_since)
  const end = scheduledEnd(adv, now)
  const onSchedule = adv ? end !== undefined : undefined
  const minutes = sp.autonomy_min ?? a?.autonomy_now_min
  const dayNow = daysIn(tz, now)
  const on = (iso: string) => {
    const d = dayNow(iso)
    return d ? d + ' ' : ''
  }
  // §1 п.19: both times down to the minute first, as the screen shows them.
  const since = sp.mode !== 'unknown' && sp.mode_since ? duration(Math.floor(now.getTime() / 60_000) - Math.floor(Date.parse(sp.mode_since) / 60_000)) : ''
  // §1 п.21: one picture of the data — the panel's load and sun.
  const loadNow = flow ? flow.allocation.loadKw : sp.load_kw
  const pvNow = flow?.allocation.pvKw
  const o = adv?.outage?.final ? adv.outage : undefined
  const rec = recommended(o?.advice)
  // §13 п.41: a scheduled outage the island off the schedule runs into has no row.
  // The outage under way is the card's, not a row: merged into an island
  // off the schedule, or a start the grid went just before (§14.10 п.59).
  const later = view.reserves.filter(
    (r) => Date.parse(r.start) > now.getTime() && !(adv?.outage?.final && r.start === adv.outage.start && !(back && adv.outage.merged)),
  )
  const settings = data.reserve?.settings
  const margin = settings?.outage_error_margin_pct ?? 20
  const switchPct = settings?.generator_switch_soc_pct ?? 30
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
    const base = settings?.island_power_max_kw ?? sp.island_power_max_kw
    const island = base !== undefined && pvNow !== undefined ? base + pvNow : a.island_kw
    limits = 'Можна до ' + kw(island) + '; із генератором — до ' + kw(a.generator_kw)
  } else if (sp.island_power_max_kw !== undefined) {
    limits = 'Можна до ' + kw(sp.island_power_max_kw)
  }

  let card: Card | undefined
  let lines: ReactNode
  let more: ReactNode = null
  let moreLabel = 'Чому і які варіанти'
  const deepHeld = !!o?.deep && !o.deep_pending
  // The IoT2050 holds the island without rule 8: the steps go by its buttons.
  const buttons = sp.controller === 'ems' && !sp.switch_auto
  const deepNote = deepHeld ? 'з розрядом до ' + (o?.deep_floor_pct ?? 10) + NB + '%, ' : ''
  if (back) {
    // §7.5: the grid is back on an incomer, the bus still held by the island;
    // §13 п.17: by the generator, or already dead.
    const sec = incomerHeldSec(sp, tick ?? now)
    const stable = sec !== undefined && sec >= 60
    const dead = sp.mode === 'blackout'
    const was = sp.prev_mode === 'island' ? 'Острів зупинено' : 'Шина без живлення'
    const first =
      sp.mode === 'generator'
        ? 'Мережа на вводі є. Спершу зупиніть УЗЕ і генератор, потім вмикайте ввід.'
        : dead
          ? was + (stable ? ': можна вмикати ввід.' : '.')
          : 'Мережа на вводі є. Спершу зупиніть острів, потім вмикайте ввід.'
    card = { icon: 'lightning', action: 'Повернутись на мережу' }
    lines = (
      <>
        <p className="og-cause">{first}</p>
        {sec !== undefined && (
          <p className="og-why">
            Напруга на вводі тримається <b className="t">{held(sec)}</b>
            {sec < 60 && (
              <>
                {' — '}
                <span className="w">зачекайте, мережа ще не стабільна</span>
              </>
            )}
          </p>
        )}
      </>
    )
    moreLabel = 'Як повернутись на мережу'
    const auto = !!sp.switch_auto
    const steps = sp.controller === 'ems' ? backIot(auto) : BACK_ENCOMBI
    const genSteps = sp.controller === 'ems' && !auto ? GEN_BACK_BUTTONS : GEN_BACK_SWITCH
    // §14.10 п.112: a dead bus after the generator — its list's last two.
    more = (
      <Bullets items={sp.mode === 'generator' ? genSteps : dead ? (sp.prev_mode === 'generator' ? genSteps : steps).slice(2) : steps} />
    )
  } else if (gen && essStopped) {
    // §7.3, §10.7 п. 4: the battery stopped is started first.
    const stop = protectStop(write, sp, tz)
    card = { icon: 'battery-charging', action: 'Пуск УЗЕ з генератором' }
    lines = (
      <p className="og-cause">
        {stop ? (
          <>
            УЗЕ <span className="w warn">зупинена захистом</span>
            {stop.at && (
              <>
                {' о '}
                <span className="t">{stop.at}</span>
              </>
            )}
            {(stop.reason ? ': ' + stop.reason.replace(/\.$/, '') : '') + '.'}
          </>
        ) : (
          'УЗЕ зупинена' + (full ? '' : ': після пуску вона дозавантажить генератор')
        )}
      </p>
    )
    moreLabel = 'Як запустити і повернутись на мережу'
    more = (
      <Bullets
        items={[
          'Кнопка «Пуск УЗЕ з генератором» — на локальній консолі IoT2050.',
          // §14.10 п.114: with rule 8 the switch is the other way.
          ...(sp.switch_auto ? ['Або перемикач — на кілька секунд в OFF, далі в PQ: УЗЕ запуститься сама.'] : []),
          'Перемикач на шафі в PQ — так і має бути з генератором.',
          <>
            {end ? (
              <>
                Мережа за графіком {on(end)}о <span className="t">{clock(end, tz)}</span>; повертатись
              </>
            ) : (
              'Повертатись на мережу'
            )}
            {NB + '— після' + NB}
            <span className="t">60{NB}с</span> стабільної напруги на вводі.
          </>,
          'Вводи й перемикач на шафі — вручну.',
        ]}
      />
    )
  } else if (gen && full) {
    card = { icon: 'battery-full', action: 'Заряд не потрібен', calm: true }
    lines = <p className="og-cond">батарея повна</p>
  } else if (gen && adv?.gen_charge) {
    card = { icon: 'battery-charging', action: 'Заряд від генератора до ' + adv.gen_charge.target_kw + ' кВт', calm: true }
    lines = <p className="og-cond">{adv.gen_charge.why}</p>
  } else if (o && rec) {
    const lasts = !o.lasts_until
    if (rec.id === 'C' && rec.switch_at) {
      card = {
        icon: 'engine',
        action: 'Запустити генератор',
        day: dayOf(rec.switch_at, tz, now),
        time: clock(rec.switch_at, tz),
        countdown: countdown(rec.switch_at, now),
        condition: 'коли заряд дійде до ' + switchPct + NB + '%',
      }
    } else if (rec.id === 'B') {
      card = { icon: 'engine', action: 'Генератор одразу' }
    } else {
      card = { icon: 'battery-medium', action: 'Острів до кінця', condition: 'генератор не потрібен', calm: true }
    }
    lines = (
      <>
        <p className="og-why" aria-label="На скільки вистачить">
          {lasts ? (
            <>
              {o.merged ? (
                <>
                  Батареї <span className="ok">вистачить</span> до {on(o.end)}
                  <span className="t">{clock(o.end, tz)}</span> — кінця відключення за графіком
                </>
              ) : (
                <>
                  Батареї <span className="ok">вистачить</span> до мережі {on(o.end)}о <span className="t">{clock(o.end, tz)}</span>
                </>
              )}
              {deepHeld && o.charge_until && (
                <>
                  <span className="og-why-s" aria-hidden="true">
                    ·
                  </span>
                  <span className="vp">,</span> заряду — до {on(o.charge_until)}
                  <b className="t">{clock5(o.charge_until, tz)}</b>
                </>
              )}
            </>
          ) : (
            <>
              Батареї вистачить лише до {on(o.lasts_until as string)}
              <b className="t">{clock5(o.lasts_until as string, tz)}</b>
            </>
          )}
          <span className="vp">,</span>
          <span className="og-why-n">
            {' ' + deepNote}
            {deepNote ? <span className="t">{'із запасом ' + margin + NB + '% на навантаження'}</span> : 'із запасом ' + margin + NB + '% на навантаження'}
          </span>
        </p>
        <LimitLoad a={o.advice} />
      </>
    )
    const calm = card.calm
    // §1 п.18: a real time, never the horizon's end; past it, the horizon
    // of the cloud's calculation, 4 h (§14 п.5).
    // §1 п.21: the advice counted at another minute than the panel names
    // its own load and minute.
    const advAt = adv?.now
    const advLoad = adv?.live.load_kw
    const apart = !!advAt && advLoad !== undefined && Math.floor(Date.parse(advAt) / 60_000) !== Math.floor(now.getTime() / 60_000)
    // §14.10 п.45, п.108: the time from the very load the note names, less
    // the sun of the same minute, to the floor, with the УЗЕ's losses — as
    // the cloud's autonomy_now_min; the sun over the load lasts past 4 h.
    const lastsAt = (soc: number | null | undefined, load: number | undefined, pv: number | undefined) => {
      if (!a?.capacity_kwh || soc === null || soc === undefined || load === undefined || load <= 0.5) return undefined
      const net = load - Math.max(0, pv ?? 0)
      return net <= 0.5 ? 24 * 60 : ((Math.max(0, soc - sp.soc_floor_pct) / 100) * a.capacity_kwh * (a.discharge_eta ?? 1)) / net * 60
    }
    const socNow = flow?.allocation.socPercent ?? sp.soc_percent
    const basis = apart
      ? { load: advLoad, min: lastsAt(adv?.live.soc_pct, advLoad, adv?.live.pv_kw) ?? a?.autonomy_now_min ?? minutes, from: new Date(advAt) }
      : { load: loadNow, min: lastsAt(socNow, loadNow, flow?.allocation.pvKw) ?? minutes, from: now }
    const atLoad =
      basis.min !== undefined && basis.min !== null && basis.load !== undefined
        ? (apart ? 'За навантаження ' + kw(basis.load) + ' о ' + clock(advAt as string, tz) : 'За поточного навантаження ' + kw(basis.load)) +
          ' вистачить ' +
          (basis.min >= 4 * 60
            ? 'більш як на 4' + NB + 'год'
            : 'до ' + withDay(dayNow(new Date(basis.from.getTime() + basis.min * 60_000).toISOString()), clock5(new Date(basis.from.getTime() + basis.min * 60_000).toISOString(), tz))) +
          (o.lasts_until ? ', а із запасом ' + margin + ' % — лише до ' + withDay(dayNow(o.lasts_until), clock5(o.lasts_until, tz)) : '')
        : ''
    const hold = a?.hold_kw !== undefined && loadNow !== undefined ? a.hold_kw : undefined
    const steps: Step[] = [
      ...(sp.mode_since ? [{ at: sp.mode_since, text: (OFF_WORDS[sp.mode] ?? sp.mode_label).toLowerCase(), icon: modeIcon(sp) ?? 'warning-circle', tone: 'past' as const }] : []),
      // §1 п.18: «живлення від батареї» only while the sun gives nothing.
      { at: now.toISOString(), text: 'зараз', sub: pvNow !== undefined && pvNow <= 0.5 ? 'живлення від батареї' : undefined, icon: 'clock', tone: 'now' },
      ...(rec.id === 'C' && rec.switch_at
        ? [{ at: rec.switch_at, text: 'генератор, коли заряд дійде до ' + switchPct + ' %', icon: 'engine' as const, tone: 'warn' as const, sub: 'спершу перемикач на шафі — в OFF' }]
        : []),
      ...(o.lasts_until && !deepHeld ? [{ at: floor5(o.lasts_until), text: 'батарея до ' + floorPct + ' % (із запасом)', icon: 'battery-low' as const }] : []),
      ...(deepHeld && o.floor_until
        ? [{ at: floor5(o.floor_until), text: 'заряд ' + floorPct + ' %', sub: 'острів триває: дозвіл до ' + (o.deep_floor_pct ?? 10) + ' %', icon: 'battery-low' as const }]
        : []),
      ...(end ? [{ at: end, text: 'мережа за графіком', icon: 'lightning' as const }] : []),
    ]
    // §7.2, §14.10 п.101: with the permission held, the note names its floor.
    const deepAt = o.charge_until ?? o.lasts_until
    const deepFloor = o.deep_floor_pct ?? 10
    const islandNote =
      deepHeld && deepAt ? (
        <>
          <span className={deepFloor <= 5 ? 'err' : undefined}>З розрядом до {deepFloor + NB}%</span> вистачить до {on(deepAt)}
          <span className="t">{clock5(deepAt, tz)}</span> (<span className="t">із запасом {margin + NB}%</span>).
        </>
      ) : atLoad || hold !== undefined ? (
        <>
          {tnum(atLoad, true)}
          {hold !== undefined && (
            <span className={hold < (loadNow as number) ? 'w warn' : undefined} aria-label="Тримайте навантаження">
              {(atLoad ? '; ' : '') + 'без генератора тримайте навантаження до ' + kw(hold)}
            </span>
          )}
          .
        </>
      ) : undefined
    more = (
      <>
        <div className="og-pair">
          <div>
            <Bullets
              title="Як діяти"
              items={calm ? whoCalm(deepHeld, floorPct, buttons) : whoGen(buttons)}
            />
          </div>
          <div>
            <Steps steps={steps} tz={tz} now={now} />
          </div>
        </div>
        <Options
          a={o.advice}
          tz={tz}
          now={now}
          switchPct={settings?.generator_switch_soc_pct}
          islandNote={islandNote}
          end={o.end}
          merged={o.merged}
          notes={[
            cheaperText(o.advice),
            basisText(view.reserves.find((r) => r.start === o.start)?.source, margin),
            rechargeText(o),
            SHORT_STOP,
          ]}
        />
      </>
    )
  } else if ((adv?.unscheduled ?? []).length > 0) {
    // §13 п.18, п.41: off the schedule, the end unknown — the card on 2 hours,
    // the variants for 1, 2 and 4.
    // §13.1 п.24: an outage on the schedule 2–4 hours on answers «long»
    // itself — no table for 4 hours then.
    const soon = view.reserves.some((r) => !r.grid_back && Date.parse(r.start) > now.getTime() + 2 * 3_600_000 && Date.parse(r.start) <= now.getTime() + 4 * 3_600_000)
    const us = (adv?.unscheduled ?? []).filter((u) => !(soon && u.hours === 4))
    const u2 = us.find((u) => u.hours === 2) ?? us[0]
    const v = recommended(u2.advice)
    if (v?.id === 'C' && v.switch_at) {
      card = {
        icon: 'engine',
        action: 'Запустити генератор',
        day: dayOf(v.switch_at, tz, now),
        time: clock(v.switch_at, tz),
        countdown: countdown(v.switch_at, now),
        condition: 'коли заряд дійде до ' + switchPct + NB + '%',
      }
    } else if (v?.id === 'B') {
      card = { icon: 'engine', action: 'Генератор одразу' }
    } else if (v) {
      card = { icon: 'battery-medium', action: 'Острів до кінця', condition: 'генератор не потрібен', calm: true }
    } else {
      card = { icon: 'battery-medium', action: 'Поради немає', calm: true }
    }
    // §13.1 п.7–8: the true time to 20 % with the margin, then what the
    // advice is counted for.
    const toFloor = a?.autonomy_plan_min
    const floorAt = toFloor !== undefined ? floor5(new Date(now.getTime() + toFloor * 60_000).toISOString()) : undefined
    const short = toFloor !== undefined && toFloor < u2.hours * 60
    lines = (
      <>
        {toFloor !== undefined && (
          <p className="og-why" aria-label="На скільки вистачить">
            {toFloor >= 4 * 60 ? (
              <>
                Батареї <span className="ok">вистачить</span> більш як на <span className="t">4{NB}год</span>
              </>
            ) : short ? (
              <>
                Батареї вистачить лише до {on(floorAt as string)}
                <b className="t">{clock(floorAt as string, tz)}</b>
              </>
            ) : (
              <>
                Батареї <span className="ok">вистачить</span> до {on(floorAt as string)}
                <span className="t">{clock(floorAt as string, tz)}</span>
              </>
            )}
            <span className="vp">,</span>
            <span className="og-why-n">{' із запасом ' + margin + NB + '% на навантаження'}</span>
          </p>
        )}
        <p className="og-why-n is-line">
          Порада — якщо мережі не буде <span className="t">{u2.hours + NB}год</span>.
        </p>
      </>
    )
    // §14.10 п.102: «Хто і як» and «Порядок подій» by the advice on 2 hours.
    const ladder: Step[] = [
      ...(sp.mode_since ? [{ at: sp.mode_since, text: (OFF_WORDS[sp.mode] ?? sp.mode_label).toLowerCase(), icon: modeIcon(sp) ?? 'warning-circle', tone: 'past' as const }] : []),
      { at: now.toISOString(), text: 'зараз', sub: pvNow !== undefined && pvNow <= 0.5 ? 'живлення від батареї' : undefined, icon: 'clock', tone: 'now' },
      ...(v?.id === 'C' && v.switch_at
        ? [{ at: v.switch_at, text: 'генератор, коли заряд дійде до ' + switchPct + ' %', icon: 'engine' as const, tone: 'warn' as const, sub: 'спершу перемикач на шафі — в OFF' }]
        : []),
      ...(short && floorAt ? [{ at: floorAt, text: 'батарея до ' + floorPct + ' % (із запасом)', icon: 'battery-low' as const }] : []),
    ]
    const basis = basisText(adv?.unscheduled_source, margin)
    more = (
      <>
        <div className="og-pair">
          <div>
            <Bullets title="Як діяти" items={card.calm ? whoCalm(false, floorPct, buttons) : whoGen(buttons)} />
          </div>
          <div>
            <Steps steps={ladder} tz={tz} now={now} />
          </div>
        </div>
        {us.map((u) => (
          <Options
            key={u.hours}
            title={'Якщо мережі не буде ' + u.hours + NB + 'год'}
            a={u.advice}
            tz={tz}
            now={now}
            switchPct={settings?.generator_switch_soc_pct}
            end={new Date(now.getTime() + u.hours * 3600e3).toISOString()}
            notes={[cheaperText(u.advice), basis, rechargeText(u), SHORT_STOP]}
          />
        ))}
      </>
    )
  } else {
    card = { icon: 'battery-medium', action: adv ? 'Поради немає' : 'завантаження…', calm: true }
    lines = adv ? <p className="og-cond">невідоме споживання</p> : null
  }

  const grid = gridNote(end, onSchedule, tz, now, back)
  const head = (
    <Head
      icon={modeIcon(sp)}
      lead={offTitle(sp, tz)}
      more={[since, grid ?? ''].filter(Boolean)}
      fields={cabinet(sp)}
      ok={rightFor(sp)}
      // §5: not where «Порада» already says what is wrong (§7.3, §7.5).
      // §14.10 п.117: no «Обмеження» while «Пуск острова» is under way.
      restriction={back || (gen && essStopped) || sp.island_entry ? undefined : sp.restriction}
      limits={limits}
      extra={gen && minutes !== undefined && minutes !== null ? 'Якщо генератор зупинити — батареї вистачить на ' + duration(Math.floor(minutes / 5) * 5) : undefined}
    >
      <Notes sp={sp} pvAlarm={pvAlarm} tz={tz} />
    </Head>
  )
  return (
    <Frame>
      {head}
      {flow && (
        <FlowSide
          flow={flow}
          sp={sp}
          essWarn={!!protectStop(write, sp, tz) && essStopped}
          incomers={settings?.incomers}
          genByPower={settings?.gen_breaker_by_power}
          tz={tz}
          now={now}
          onOpen={onOpenSystem}
        />
      )}
      <div className="og-rest">
        {card && (
          <AdviceCard c={card} more={more} moreLabel={moreLabel}>
            {lines}
          </AdviceCard>
        )}
        <Outages rows={later} data={data} view={view} tz={tz} now={now} onDeep={onDeep} />
      </div>
    </Frame>
  )
}

// Notes are the IoT2050's warnings under the limits: what to do on the
// cabinet, the permission it holds, the island's start under way.
function Notes({
  sp,
  pvAlarm,
  tz,
  next,
}: {
  sp?: EdgeSupply
  pvAlarm?: PvAlarm | null
  tz: string
  next?: OutageReserve
}) {
  const items = [
    sp?.actions?.auto_note && (
      <p key="auto" className="d-power-note" role="status">
        Перемикач: {sp.actions.auto_note}
      </p>
    ),
    next?.not_come && (
      <p key="notcome" className="d-power-note" role="status">
        {next.not_come.charAt(0).toUpperCase() + next.not_come.slice(1)}
      </p>
    ),
    sp && <IslandEntry key="entry" sp={sp} />,
    <PvMiss key="pv" alarm={pvAlarm} tz={tz} />,
  ].filter(Boolean)
  return <div className="og-st-n">{items}</div>
}

// Frame is the block's one frame, with its heading for the screen reader.
function Frame({ children }: { children: ReactNode }) {
  const ref = useTypography<HTMLElement>()
  return (
    <section className="og-host" aria-label="Стан живлення" ref={ref}>
      <div className="og">
        <h2 className="vh">Стан живлення</h2>
        <div className="og-grid">{children}</div>
      </div>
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
  // §2.5, 03.12.2026: an outage over before its end is a line, not a row.
  const back = (reserves ?? []).find((r) => r.grid_back && Date.parse(r.end) > now.getTime())
  const live = (reserves ?? []).filter((r) => !r.grid_back)
  const next = nextOutage(live, now)
  const avail = data.advice?.available
  const rows = live.filter((r) => Date.parse(r.end) > now.getTime())
  // §13 п.19: the grid back before the schedule's end says so in the line.
  const ahead = back
    ? 'мережа повернулась раніше за графік'
    : next
    ? Date.parse(next.start) <= now.getTime()
      ? 'відключення ' + outageSpan(next, tz, now)
      : 'відключення ' + dayWord(next.start, tz, now) + ' о ' + clock(next.start, tz)
    : 'відключень за графіком немає'
  const island = avail?.island_kw ?? sp?.island_power_max_kw
  const limits =
    island !== undefined
      ? 'Якщо мережа зникне: острів до ' + kw(island) + (avail?.generator_kw !== undefined ? '; із генератором — до ' + kw(avail.generator_kw) : '')
      : undefined
  const writing = writeMode(status) === 'writing'
  const since = sp?.mode_since ? duration(Math.floor(now.getTime() / 60_000) - Math.floor(Date.parse(sp.mode_since) / 60_000)) : ''
  const head = sp ? (
    <Head
      icon={modeIcon(sp)}
      lead={sp.mode_label + (sp.mode_since ? ' з ' + clock(sp.mode_since, tz) : '')}
      more={[since, ahead].filter(Boolean)}
      fields={cabinet(sp)}
      ok={rightFor(sp)}
      restriction={sp.restriction}
      limits={limits}
    >
      <Notes sp={sp} pvAlarm={alarm} tz={tz} next={back ? undefined : next} />
    </Head>
  ) : (
    <Head
      lead="Режим живлення невідомий"
      more={['IoT2050 не читає Encombi']}
      fields={[{ label: 'Хто керує', value: writing ? 'IoT2050, запис увімкнено' : 'Encombi' }]}
      limits={limits}
    >
      <Notes pvAlarm={alarm} tz={tz} next={back ?? next} />
    </Head>
  )
  return (
    <>
      <Frame>
        {head}
        {flow && (
          <FlowSide
            flow={flow}
            sp={sp}
            essWarn={!!protectStop(status.health?.write, sp, tz) && sp?.ess_mode === 'stopped'}
            incomers={data.reserve?.settings.incomers}
            genByPower={data.reserve?.settings.gen_breaker_by_power}
            tz={tz}
            now={now}
            onOpen={onOpenSystem}
          />
        )}
        <div className="og-rest">
          <Outages rows={rows} back={back} data={data} view={view} tz={tz} now={now} onDeep={onDeepDischarge} />
        </div>
      </Frame>
      {error}
    </>
  )
}
