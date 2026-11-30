// PowerBlock — everything about the power, at the top of the desk
// (ems_offgrid_advice.md §10.1). One block whose size follows what goes
// on: the grid with nothing ahead is one line; an outage on the schedule
// ahead adds a short card; the grid gone makes it the page's headline
// with three tiles. Every figure shows once. Hints only: people decide.

import type { ReactNode } from 'react'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import { writeMode } from '../control/writeState'
import type { Advice, LoadSource, OffgridAdviceResponse, OutageReserve } from './offgridClient'
import { clock, duration, kw, uah, when } from './offgridText'
import {
  actionOf,
  benefitText,
  lastsTone,
  nextOutage,
  offTitle,
  powerState,
  priceOfChoice,
  recommended,
  scheduledEnd,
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

function GenBar({ sp }: { sp: EdgeSupply }) {
  const load = sp.gen_load_pct ?? 0
  return (
    <span className="d-supply-gen" aria-label="Навантаження генератора">
      Генератор {kw(sp.gen_power_kw)} · {sp.gen_load_pct ?? '—'} %
      <span className="d-gen-bar">
        <span className="d-gen-band" style={{ left: sp.gen_best_pct[0] + '%', width: sp.gen_best_pct[1] - sp.gen_best_pct[0] + '%' }} />
        <span className="d-gen-fill" style={{ width: Math.max(0, Math.min(100, load)) + '%' }} />
        <span className="d-gen-min" style={{ left: sp.gen_min_pct + '%' }} />
      </span>
      <span className="d-small">
        мінімум {sp.gen_min_pct} % · найдешевше {sp.gen_best_pct[0]}–{sp.gen_best_pct[1]} %
      </span>
    </span>
  )
}

function AdviceTable({ a, tz, now }: { a: Advice; tz: string; now: Date }) {
  return (
    <table className="d-offgrid-advice">
      <tbody>
        {a.variants.map((v) => (
          <tr key={v.id} className={v.id === a.recommended ? 'rec' : v.feasible ? '' : 'off'}>
            <th>
              {v.id}. {v.label}
              {v.id === a.recommended ? ' — порада' : ''}
            </th>
            {v.feasible ? (
              <td>
                {uah(v.cost_uah)} · пальне {v.fuel_l.toLocaleString('uk-UA')} л · зупинок {v.stops} · заряд на кінець {v.end_soc_pct} %
                {v.switch_at ? ' · генератор з ' + when(v.switch_at, tz, now) : ''}
                {(v.notes ?? []).length > 0 ? ' · ' + (v.notes ?? []).join('; ') : ''}
              </td>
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
  return when(r.start, tz, now) + '–' + clock(r.end, tz) + (r.kind === 'other' ? ' · позапланове' : '')
}

// Ahead is state 2's card: does the battery cover the next outage, what
// the advice is, and the arithmetic on demand.
function Ahead({ data, r, socNow, tz, now }: { data: OffgridData; r: OutageReserve; socNow?: number; tz: string; now: Date }) {
  const adv = data.advice
  const o = adv?.outage && adv.outage.start === r.start ? adv.outage : undefined
  const planned = o && !o.final ? o.soc_pct : undefined
  const v = verdict(r, planned, tz)
  const rec = recommended(o?.advice)
  const benefit = benefitText(o?.advice)
  const settings = data.reserve?.settings
  const later = (data.reserve?.reserves ?? []).filter((x) => x !== r && Date.parse(x.start) > Date.parse(r.start))
  return (
    <>
      <div className={'d-power-strip ' + v.tone}>
        <strong>{v.text}</strong>
        <span>
          {planned !== undefined ? 'заряд на початок за планом ' + Math.round(planned) + ' %' : socNow !== undefined ? 'зараз ' + Math.round(socNow) + ' %' : ''}
          {r.need_kwh !== null ? (planned !== undefined || socNow !== undefined ? ' · ' : '') + 'потрібно ' + r.target_pct + ' %' : ''}
        </span>
        {v.note && <span className="d-small">{v.note}</span>}
      </div>
      {rec && (
        <p className="d-power-advice">
          Порада: <b>{rec.label}</b>
          {benefit ? ' — ' + benefit : ''}
        </p>
      )}
      {o && <LimitLoad a={o.advice} />}
      <details className="d-power-more">
        <summary>Докладніше</summary>
        <p>
          Заряд: зараз {socNow === undefined ? '—' : Math.round(socNow) + ' %'} · потрібно на початок {r.target_pct} % · залишиться після{' '}
          {rec ? rec.end_soc_pct + ' %' : '—'}
        </p>
        <p>
          {r.need_kwh === null
            ? 'Споживання за відключення невідоме (' + SOURCE.none + '): запас ' + r.target_pct + ' %'
            : 'Споживання за відключення ' + Math.round(r.need_kwh).toLocaleString('uk-UA') + ' кВт·год (' + SOURCE[r.source] + ', +' + r.error_margin_pct + ' % на помилку плану)'}
          {settings ? (settings.apply ? ' · у плані: враховано' : ' · у плані: лише показ («Обмеження» → «Без мережі»)') : ''}
        </p>
        {later.length > 0 && (
          <p className="d-small">
            Далі за графіком: {later.map((x) => outageSpan(x, tz, now) + ' (потрібно ' + x.target_pct + ' %)').join('; ')}
          </p>
        )}
        {o && (
          <>
            <AdviceTable a={o.advice} tz={tz} now={now} />
            <Recharge o={o} />
          </>
        )}
      </details>
    </>
  )
}

// Off is state 3: the grid is gone and this is the page's headline.
function Off({ sp, data, tz, now }: { sp: EdgeSupply; data: OffgridData; tz: string; now: Date }) {
  const adv = data.advice
  const a = adv?.available
  const end = scheduledEnd(adv, now)
  const onSchedule = adv ? end !== undefined : undefined
  const minutes = sp.autonomy_min ?? a?.autonomy_now_min
  const since = sp.mode !== 'unknown' && sp.mode_since ? duration((now.getTime() - Date.parse(sp.mode_since)) / 60_000) : ''
  const outageAdvice = adv?.outage?.final ? adv.outage : undefined
  const rec = recommended(outageAdvice?.advice)

  let action = adv ? '—' : 'завантаження…'
  let reason = adv ? 'поради немає: невідоме споживання' : ''
  let lines: string[] = []
  if (sp.mode === 'generator' && adv?.gen_charge) {
    action = 'Заряд від генератора до ' + adv.gen_charge.target_kw + ' кВт'
    reason = adv.gen_charge.why
  } else if (outageAdvice && rec) {
    action = actionOf(rec, a?.start_generator_by, tz, now)
    reason = [outageAdvice.advice.why, benefitText(outageAdvice.advice)].filter(Boolean).join('; ')
  } else if ((adv?.unscheduled ?? []).length > 0) {
    action = 'Тривалість невідома'
    reason = ''
    lines = (adv?.unscheduled ?? []).map((u) => {
      const v = recommended(u.advice)
      return u.hours + ' год: ' + (v ? actionOf(v, a?.start_generator_by, tz, now) + (v.cost_uah !== null ? ', ' + uah(v.cost_uah) : '') : 'немає варіанта з відомою вартістю')
    })
  }

  const room = a
    ? 'можна до ' + kw(a.island_kw) + '; із генератором до ' + kw(a.generator_kw)
    : sp.island_power_max_kw !== undefined
      ? 'можна до ' + kw(sp.island_power_max_kw)
      : undefined

  return (
    <section className={'d-power off ' + (MODE_SEV[sp.mode] ?? 'err')} aria-label="Стан живлення">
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
      <div className="d-power-tiles">
        <Tile
          title="На скільки вистачить"
          tone={lastsTone(minutes, end, now)}
          value={duration(minutes)}
          sub={
            'до ' + sp.soc_floor_pct + ' % · заряд ' + (sp.soc_percent === undefined ? '—' : Math.round(sp.soc_percent) + ' %') + ' · споживання ' + kw(sp.load_kw)
          }
        />
        <Tile title="Навантаження зараз" value={kw(sp.load_kw)} sub={room}>
          {sp.mode === 'generator' && <GenBar sp={sp} />}
        </Tile>
        <Tile title="Порада" value={action} sub={reason || undefined}>
          {lines.map((l) => (
            <span key={l} className="d-small">
              {l}
            </span>
          ))}
        </Tile>
      </div>
      {outageAdvice && (
        <>
          <LimitLoad a={outageAdvice.advice} />
          <details className="d-power-more" open={priceOfChoice(outageAdvice.advice)}>
            <summary>Порівняти варіанти і як пораховано</summary>
            <AdviceTable a={outageAdvice.advice} tz={tz} now={now} />
            <Recharge o={outageAdvice} />
          </details>
        </>
      )}
    </section>
  )
}

type Props = { status: EdgeSiteStatus | null | undefined; timeZone: string; data: OffgridData; now?: Date }

export function PowerBlock({ status, timeZone, data, now = new Date() }: Props) {
  if (!status) return null
  const tz = timeZone
  const reserves = data.reserve?.reserves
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
        <Off sp={sp} data={data} tz={tz} now={now} />
        {error}
      </>
    )
  const next = nextOutage(reserves, now)
  const island = data.advice?.available?.island_kw
  const socNow = sp?.soc_percent ?? data.advice?.live.soc_pct
  return (
    <div className={'d-supply d-power ' + (sp ? (MODE_SEV[sp.mode] ?? 'plain') : 'plain')} aria-label="Стан живлення">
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
      {sp?.warning && (
        <p className="d-power-warn" role="alert">
          {sp.warning}
        </p>
      )}
      {next && <Ahead data={data} r={next} socNow={socNow} tz={tz} now={now} />}
      {error}
    </div>
  )
}
