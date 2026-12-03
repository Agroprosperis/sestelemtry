// PowerBlock — everything about the power, at the top of the desk
// (ems_offgrid_advice.md §10.1). One block whose size follows what goes
// on: the grid with nothing ahead is one line; an outage on the schedule
// ahead adds a short card; the grid gone makes it the page's headline
// with three tiles. Every figure shows once. Hints only: people decide.

import { useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import { writeMode } from '../control/writeState'
import { EnergyFlowLive } from '../dashboard/components/EnergyFlowLive'
import type { LiveAllocation } from '../dashboard/transforms/liveAllocation'
import { essStatus, type FlowCommands, type Location } from '../dashboard/transforms/nodeStatus'
import type { Advice, LoadSource, OffgridAdviceResponse, OffgridPlan, OutageAdvice, OutageReserve, PvAlarm } from './offgridClient'
import { clock, duration, kw, span, uah, when } from './offgridText'
import {
  actionOf,
  adviceFor,
  clock5,
  benefitText,
  howOf,
  lastsNote,
  lastsTone,
  nextOutage,
  offTitle,
  powerState,
  priceOfChoice,
  recommended,
  scheduledEnd,
  sunNote,
  sunTimes,
  switchNote,
  verdict,
  type Tone,
} from './power'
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
      <Field label="Режим УЗЕ" value={sp.ess_mode_label} sev={sp.ess_mode === 'vsg' || sp.ess_mode === 'mixed' ? 'warn' : 'plain'} />
      <Field label="Хто керує" value={sp.controller_label} sev={sp.controller === 'none' ? 'err' : 'plain'} />
    </div>
  )
}

// Flow is the diagram of «Система» in the block (§10.7): its data, the
// starts and stops under way, the site's place for the PV's night.
export type Flow = { allocation: LiveAllocation; location: Location | null; commands: FlowCommands }

// FlowSide is the block's right column: the diagram, the generator's
// loading under it; a click opens «Система».
function FlowSide({ flow, sp, onOpen }: { flow: Flow; sp?: EdgeSupply; onOpen?: () => void }) {
  return (
    <div
      className={'d-power-flow' + (onOpen ? ' link' : '')}
      aria-label="Поточне енергоспоживання"
      role={onOpen ? 'link' : undefined}
      tabIndex={onOpen ? 0 : undefined}
      onClick={onOpen}
      onKeyDown={(e) => e.key === 'Enter' && onOpen?.()}
    >
      <EnergyFlowLive allocation={flow.allocation} variant="compact" wrapInSection={false} live commands={flow.commands} location={flow.location} />
      {sp?.mode === 'generator' && sp.gen_load_pct !== undefined && (
        <span className="d-small" aria-label="Навантаження генератора">
          Генератор {sp.gen_load_pct} % · мінімум {sp.gen_min_pct} % · найдешевше {sp.gen_best_pct[0]}–{sp.gen_best_pct[1]} %
        </span>
      )}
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

function Tile({ title, value, sub, tone = 'plain', children }: { title: string; value: string; sub?: string; tone?: Tone; children?: ReactNode }) {
  return (
    <div className={'d-power-tile ' + tone} aria-label={title}>
      <span className="d-small">{title}</span>
      <strong>{value}</strong>
      {sub && <span className="d-small">{sub}</span>}
      {children}
    </div>
  )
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
  return (
    <div className="d-power-outage" aria-label={'Відключення ' + outageSpan(r, tz, now)}>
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
        <Deep o={o} tz={tz} end={r.end} floorPct={settings?.island_soc_floor_pct ?? 20} onDeep={onDeep ? (on) => onDeep(r, on) : undefined} />
      )}
      {o && <LimitLoad a={o.advice} />}
      <details className="d-power-more">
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

// Hold is §10.5 п. 7 in the island: the load the charge lasts the
// outage at, red when the load now is over it.
function Hold({ a, sp, tz }: { a: OffgridAdviceResponse['available']; sp: EdgeSupply; tz: string }) {
  if (a?.hold_kw === undefined || !a.hold_until) return null
  const over = sp.load_kw !== undefined && sp.load_kw > a.hold_kw
  return (
    <p className={'d-power-hold' + (over ? ' err' : '')} role="status" aria-label="Тримайте навантаження">
      Щоб дотягнути до {clock(a.hold_until, tz)}, тримайте від зараз не більше {kw(a.hold_kw)}
    </p>
  )
}

// Off is state 3: the grid is gone and this is the page's headline.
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
  onOpenSystem?: () => void
}) {
  const adv = data.advice
  const a = adv?.available
  const end = scheduledEnd(adv, now)
  const onSchedule = adv ? end !== undefined : undefined
  const minutes = sp.autonomy_min ?? a?.autonomy_now_min
  const since = sp.mode !== 'unknown' && sp.mode_since ? duration((now.getTime() - Date.parse(sp.mode_since)) / 60_000) : ''
  const outageAdvice = adv?.outage?.final ? adv.outage : undefined
  const rec = recommended(outageAdvice?.advice)
  const later = view.reserves.filter((r) => Date.parse(r.start) > now.getTime())
  const settings = data.reserve?.settings
  const how = howOf(settings)
  const [lastsSub, ...lastsMore] = lastsNote(sp, minutes, outageAdvice, settings?.outage_error_margin_pct, tz, now)

  const essStopped = sp.ess_mode === 'stopped'
  const full = sp.soc_percent !== undefined && sp.soc_percent >= socMax - 0.5
  let action = adv ? '—' : 'завантаження…'
  let reason = adv ? 'поради немає: невідоме споживання' : ''
  let lines: string[] = []
  // §10.7 п. 4: the advice follows the battery — stopped, it is started
  // first; full, no charge is advised.
  if (sp.mode === 'generator' && essStopped) {
    action = '«Пуск УЗЕ з генератором»'
    reason = 'УЗЕ зупинена' + (full ? '' : ': після пуску вона дозавантажить генератор')
  } else if (sp.mode === 'generator' && full) {
    action = 'Заряд не потрібен'
    reason = 'заряд ' + Math.round(sp.soc_percent ?? 0) + ' %'
  } else if (sp.mode === 'generator' && adv?.gen_charge) {
    action = 'Заряд від генератора до ' + adv.gen_charge.target_kw + ' кВт'
    reason = adv.gen_charge.why
  } else if (outageAdvice && rec) {
    action = actionOf(rec, tz, now)
    reason = [rec.id === 'C' && rec.switch_at ? switchNote(how) : '', outageAdvice.advice.why, benefitText(outageAdvice.advice)].filter(Boolean).join('; ')
  } else if ((adv?.unscheduled ?? []).length > 0) {
    action = 'Тривалість невідома'
    reason = ''
    lines = (adv?.unscheduled ?? []).map((u) => {
      const v = recommended(u.advice)
      return u.hours + ' год: ' + (v ? actionOf(v, tz, now) + (v.cost_uah !== null ? ', ' + uah(v.cost_uah) : '') : 'немає варіанта з відомою вартістю')
    })
  }

  // §10.7 п. 3: a stopped battery takes nothing — no «до 0 кВт».
  const room = a
    ? (essStopped ? 'УЗЕ зупинена' : 'можна до ' + kw(a.island_kw)) + '; із генератором до ' + kw(a.generator_kw)
    : sp.island_power_max_kw !== undefined && !essStopped
      ? 'можна до ' + kw(sp.island_power_max_kw)
      : undefined
  // §10.7 п. 2: from the generator the battery does not discharge; the
  // card says what it would give if the generator stopped.
  const lasts =
    sp.mode === 'generator'
      ? {
          value: 'Заряд ' + pct(sp.soc_percent),
          sub:
            minutes !== undefined && minutes !== null
              ? 'якщо генератор зупинити — батареї вистачить на ' + duration(minutes) + (sp.load_kw !== undefined ? ' за навантаження ' + kw(sp.load_kw) : '')
              : undefined,
          more: [] as string[],
          tone: 'plain' as Tone,
        }
      : { value: duration(minutes), sub: lastsSub, more: lastsMore, tone: lastsTone(minutes, end, now, outageAdvice?.lasts_until) }

  const main = (
    <>
      <div className="d-power-head">
        <h3>{offTitle(sp, tz)}</h3>
        {since && <span>{since}</span>}
        {onSchedule !== undefined && <span className="d-power-mark">{onSchedule ? 'за графіком до ' + clock(end, tz) : 'поза графіком'}</span>}
        <Fields sp={sp} timeZone={tz} withMode={false} />
      </div>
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
      {room && <p className="d-small d-power-room">{room}</p>}
      <div className="d-power-tiles two">
        <Tile title="На скільки вистачить" tone={lasts.tone} value={lasts.value} sub={lasts.sub}>
          {lasts.more.length > 0 && (
            <details className="d-power-more">
              <summary>Докладніше</summary>
              {lasts.more.map((l) => (
                <span key={l} className="d-small">
                  {l}
                </span>
              ))}
            </details>
          )}
        </Tile>
        <Tile title="Порада" value={action} sub={reason || undefined}>
          {lines.map((l) => (
            <span key={l} className="d-small">
              {l}
            </span>
          ))}
          {sp.mode !== 'generator' && <Hold a={a} sp={sp} tz={tz} />}
        </Tile>
      </div>
      {later.map((r, k) => (
        <OutageRow key={r.start} data={data} view={view} r={r} socNow={sp.soc_percent} tz={tz} now={now} mark={k === 0} onDeep={onDeep} />
      ))}
      {outageAdvice && (
        <>
          <LimitLoad a={outageAdvice.advice} />
          <details className="d-power-more" open={priceOfChoice(outageAdvice.advice)}>
            <summary>Порівняти варіанти і як пораховано</summary>
            <AdviceTable a={outageAdvice.advice} tz={tz} now={now} margin={settings?.outage_error_margin_pct} switchPct={how.switchPct} />
            <Recharge o={outageAdvice} />
          </details>
        </>
      )}
    </>
  )
  return (
    <section className={'d-power off ' + (MODE_SEV[sp.mode] ?? 'err')} aria-label="Стан живлення">
      {flow ? (
        <div className="d-power-grid">
          <div className="d-power-main">{main}</div>
          <FlowSide flow={flow} sp={sp} onOpen={onOpenSystem} />
        </div>
      ) : (
        main
      )}
    </section>
  )
}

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
            <Field label="Хто керує" value={writeMode(status) === 'writing' ? 'EMS (запис увімкнено)' : 'Encombi'} />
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
    <div className={'d-supply d-power ' + (sp ? (MODE_SEV[sp.mode] ?? 'plain') : 'plain')} aria-label="Стан живлення">
      {side ? (
        <div className="d-power-grid">
          <div className="d-power-main">{main}</div>
          <FlowSide flow={flow} sp={sp} onOpen={onOpenSystem} />
        </div>
      ) : (
        main
      )}
      {flow && oneLine && !flowOpen && <FlowLine flow={flow} onOpen={() => setFlowOpen(true)} />}
    </div>
  )
}
