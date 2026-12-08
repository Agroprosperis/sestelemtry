import type { ReactElement } from 'react'
import type { SeriesToggles } from './chartSvg'
import { flowMeta, fmt, hasValue, priceFmt, splitBessFlow, timeLabel, type ChartPoint, type Clock, type PlanOverlay } from './model'

type InspectorProps = {
  clock: Clock
  i: number
  point: ChartPoint
  pv: number | null
  load: number | null
  price: number | null
  buy: number | null
  sell: number | null
  plan: PlanOverlay | null
  state: { label: string; detail: string }
  series: SeriesToggles
  // full: control.write — the flows, the plan on the controller and the
  // tariffs, each only where it adds something (the proposal).
  full?: boolean
  // estimated: the hour's load is the 7-day average.
  estimated?: boolean
  // onStep: a touch screen without the panel — «‹ ›» step to the
  // neighbouring hour, since a finger covers two or three of them.
  onStep?: (by: -1 | 1) => void
  canPrev?: boolean
  canNext?: boolean
}

// Inspector — exact values of the hovered / clicked hour (renderInspector).
export function Inspector({ clock, i, point: d, pv, load, price, buy, sell, plan, state, series, full = true, estimated = false, onStep, canPrev = true, canNext = true }: InspectorProps): ReactElement {
  const knownPower = hasValue(d.p)
  const knownGrid = hasValue(d.import) && hasValue(d.export)
  const knownSoc = hasValue(d.before) && hasValue(d.soc)
  // The plan's own sun where it is not the forecast (ems_planner_offgrid.md §2.7).
  const sun = d.pvPlan ?? pv
  const flows = knownPower && hasValue(load) && hasValue(sun) ? splitBessFlow(d.p as number, sun, load, d.margin ?? 0) : []
  const gridCharge = flows.find((f) => f.key === 'grid')
  const gridChargeKw = gridCharge ? Math.abs(gridCharge.power) : 0
  return (
    <div className="d-inspect" aria-label="Точні значення вибраної години">
      {onStep ? (
        <div className="d-inspect-head">
          <button type="button" className="d-shift" aria-label="Попередня година" title="Попередня година" disabled={!canPrev} onClick={() => onStep(-1)}>
            ‹
          </button>
          <strong className="d-inspect-time" aria-live="polite">
            {timeLabel(clock, i)}–{timeLabel(clock, i + 1)} · {state.label}
          </strong>
          <button type="button" className="d-shift" aria-label="Наступна година" title="Наступна година" disabled={!canNext} onClick={() => onStep(1)}>
            ›
          </button>
        </div>
      ) : (
        <strong className="d-inspect-time">
          {timeLabel(clock, i)}–{timeLabel(clock, i + 1)} · {state.label}
        </strong>
      )}
      {i >= 0 && state.label !== 'AUTO' && <span className="d-flow-detail">{state.detail}</span>}
      {series.pv && (
        <span>
          {i < 0 ? 'СЕС' : 'СЕС (прогноз)'} <strong>{fmt(pv)} кВт</strong>
          {hasValue(d.pvPlan) && ' · без мережі план рахує ' + fmt(d.pvPlan) + ' кВт'}
        </span>
      )}
      {series.load && (
        <span>
          Споживання <strong>{hasValue(load) ? (estimated ? '≈ ' : '') + fmt(load) + ' кВт' : 'Не задано'}</strong>
          {estimated && ' · оцінка'}
        </span>
      )}
      {series.price && (
        <span>
          РДН <strong>{hasValue(price) ? fmt(price) + ' грн/кВт·год' : 'не опублікована'}</strong>
        </span>
      )}
      {series.bess && (
        <span>
          УЗЕ{knownPower ? ' · ' + ((d.p as number) < 0 ? 'заряд' : (d.p as number) > 0 ? 'розряд' : 'утримання') : ''}{' '}
          <strong>{knownPower ? fmt(Math.abs(d.p as number)) + ' кВт' : 'Немає прогнозу'}</strong>
        </span>
      )}
      <span>
        {knownGrid ? ((d.export as number) > 0 ? 'Експорт у мережу' : 'Імпорт з мережі') : 'Мережа'}{' '}
        <strong>{knownGrid ? fmt((d.import as number) || (d.export as number)) + ' кВт' : 'Немає прогнозу'}</strong>
      </span>
      {series.soc && (
        <span>
          SOC <strong>{knownSoc ? fmt(d.before) + ' → ' + fmt(d.soc) + '%' : hasValue(d.soc) ? fmt(d.soc) + '%' : 'Немає прогнозу'}</strong>
        </span>
      )}
      {full && series.bess && knownPower && hasValue(load) && flows.length > 1 && (
        <span className="d-flow-detail">
          {flows.length
            ? ((d.p as number) < 0 ? 'Заряд УЗЕ' : 'Розряд УЗЕ') +
              ' · ' +
              flows.map((part) => flowMeta[part.key].detail + ' ' + fmt(Math.abs(part.power)) + ' кВт').join(' · ')
            : 'УЗЕ · утримання, 0 кВт'}
        </span>
      )}
      {full && knownGrid && (d.import as number) > 0.05 && gridChargeKw > 0.05 && (
        <span className="d-flow-detail">
          Імпорт із мережі · на споживання <strong>{fmt(Math.max(0, (d.import as number) - gridChargeKw))} кВт</strong> · на заряд УЗЕ{' '}
          <strong>{fmt(gridChargeKw)} кВт</strong>
        </span>
      )}
      {hasValue(d.curtailed) && d.curtailed > 0.05 && (
        <span className="d-flow-detail">
          Обмеження СЕС <strong>{fmt(d.curtailed)} кВт</strong> · надлишок не приймають батарея або мережа
        </span>
      )}
      {full && plan && (!hasValue(d.p) || Math.abs((plan.ess ?? 0) - (d.p as number)) > 1 || !hasValue(d.soc) || Math.abs((plan.soc ?? 0) - (d.soc as number)) > 0.5) && (
        <span className="d-flow-detail">
          План на цю годину · УЗЕ <strong>{fmt(plan.ess)} кВт</strong> · SOC <strong>{fmt(plan.soc)}%</strong> · мережа{' '}
          <strong>{fmt(plan.grid)} кВт</strong>
          {plan.command && (
            <>
              {' '}
              · команда <strong>{plan.command}</strong>
            </>
          )}
        </span>
      )}
      {full && series.price && i >= 0 && hasValue(buy) && hasValue(sell) && (
        <span>
          Тарифи AUTO: купівля <strong>{priceFmt(buy)}</strong> · продаж <strong>{priceFmt(sell)}</strong> грн/кВт·год
        </span>
      )}
    </div>
  )
}
