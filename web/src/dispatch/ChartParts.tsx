import type { LineKey, SeriesToggles } from './chartSvg'
import { flowMeta, fmt, hasValue, spanLabel, type ActionGroup, type Clock } from './model'

export type ChartLayoutMode = 'split' | 'combined'

// LINES are the legend's rows: each line and each fill its own, the solid
// and the dashed apart (ems_plan_block_client.md §15.1 п.3).
const LINES: [LineKey, string, string][] = [
  ['price', 'd-price', 'РДН'],
  ['pv', 'd-pv', 'СЕС'],
  ['pv_forecast', 'd-pv-fc', 'СЕС, прогноз'],
  ['load', 'd-load', 'Споживання'],
  ['load_estimate', 'd-load-est', 'Споживання, оцінка'],
  ['grid', 'd-grid', 'Мережа: + імпорт, − експорт'],
  ['bess', 'd-bess', 'УЗЕ'],
  ['soc', 'd-soc', 'SOC (заряд)'],
  ['before', 'd-old', 'До зміни'],
]

export function ChartToolbar({
  stale,
  layout,
  onLayout,
  hidden,
  onToggle,
  onShowAll,
  canLayout = true,
  showBefore = true,
  margin = false,
  delivery,
}: {
  stale: boolean
  layout: ChartLayoutMode
  onLayout: (l: ChartLayoutMode) => void
  // hidden: the rows the user hid; a click on a row hides or shows its line
  // for everyone who sees the chart — a view, not the plan (§15.1 п.4).
  hidden: readonly LineKey[]
  onToggle: (key: LineKey) => void
  onShowAll: () => void
  // canLayout: who may change the plan picks the layout too.
  canLayout?: boolean
  // showBefore: «До зміни» only while there is a change.
  showBefore?: boolean
  // margin: the island hours' margin is on the chart, so it is in the legend.
  margin?: boolean
  // delivery: the controller runs another version than the cloud's (§15.1 п.2).
  delivery?: string
}) {
  const rows = LINES.filter(([key]) => key !== 'before' || showBefore)
  return (
    <>
      <div className="d-chart-head">
        <h3>Прогноз і керування{stale ? ' · розрахунок…' : ''}</h3>
        {canLayout && (
          <div className="d-chart-modes" role="group" aria-label="Компонування графіка">
            {(['split', 'combined'] as const).map((l) => (
              <button key={l} type="button" aria-pressed={layout === l} onClick={() => onLayout(l)}>
                {l === 'split' ? 'Розділено' : 'Разом'}
              </button>
            ))}
          </div>
        )}
      </div>
      {delivery && (
        <p className="d-chart-delivery" role="status">
          {delivery}
        </p>
      )}
      <div className="d-series-controls" role="group" aria-label="Показники на графіку">
        {rows.map(([key, cls, label]) => (
          <button key={key} type="button" className="d-key" aria-pressed={!hidden.includes(key)} onClick={() => onToggle(key)}>
            {key === 'bess' ? (
              Object.entries(flowMeta)
                .filter(([k]) => margin || k !== 'margin')
                .map(([k, meta]) => (
                  <span key={k} className="d-key d-key-flow">
                    <b style={{ background: meta.color }} />
                    {meta.name}
                  </span>
                ))
            ) : (
              <>
                <b className={cls} />
                {label}
              </>
            )}
          </button>
        ))}
        {hidden.some((k) => k !== 'before' || showBefore) && (
          <button type="button" className="d-show-all" onClick={onShowAll}>
            показати все
          </button>
        )}
      </div>
    </>
  )
}

// margin: the chart has island hours with their margin on plan errors
// (ems_planner_offgrid.md §2.3 п. 4); only then is it in the legend.
export function ChartNotes({
  series,
  overflow,
  clock,
  span,
  startSoc,
  endSoc,
  selectedSoc,
  completeSoc,
  reserve,
  margin = false,
  showSoc = true,
  hasManual = false,
  hasDraft = false,
  onPick,
  flowLegend = true,
}: {
  series: SeriesToggles
  overflow: ActionGroup[]
  clock: Clock
  span: string
  startSoc: number | null
  endSoc: number | null
  selectedSoc: (number | null)[]
  completeSoc: boolean
  reserve: number
  margin?: boolean
  // The proposal: the SOC line moves into the panel's result where there is
  // a panel; the legend of the row «Дія» names only the states it shows;
  // a numbered short action takes its hours on a tap.
  showSoc?: boolean
  hasManual?: boolean
  hasDraft?: boolean
  onPick?: (g: ActionGroup) => void
  // flowLegend: the battery's parts under the chart; off where the legend
  // above already names them (the proposal).
  flowLegend?: boolean
}) {
  return (
    <>
      {overflow.length > 0 && (
        <div className="d-action-overflow" aria-label="Команди коротких інтервалів">
          {overflow.map((g, k) =>
            onPick ? (
              <button key={k} type="button" className={'d-overflow-pick' + (g.status === 'draft' ? ' is-draft' : '')} onClick={() => onPick(g)}>
                {k + 1}. {spanLabel(clock, g.start, g.end)} · {g.mark.detail}
                {g.status === 'draft' ? ' · чернетка' : ''}
              </button>
            ) : (
              <span key={k}>
                {k + 1}. {spanLabel(clock, g.start, g.end)} · {g.mark.detail}
              </span>
            ),
          )}
        </div>
      )}
      <div className="d-chart-note">
        {series.bess && flowLegend && (
          <span className="d-flow-legend" aria-label="Джерела заряду та призначення розряду УЗЕ">
            {Object.entries(flowMeta)
              .filter(([key]) => margin || key !== 'margin')
              .map(([key, meta]) => (
                <span className="d-key" key={key}>
                  <b style={{ background: meta.color }} />
                  {meta.name}
                </span>
              ))}
          </span>
        )}
        {(hasManual || hasDraft) && (
          <span className="d-flow-legend d-action-legend" aria-label="Стани в рядку «Дія»">
            Дія:
            {hasManual && (
              <span className="d-key">
                <b className="d-mode-manual-swatch" />
                Ручне
              </span>
            )}
            {hasDraft && (
              <span className="d-key">
                <b className="d-mode-draft-swatch" />
                Чернетка
              </span>
            )}
          </span>
        )}
        {series.soc && showSoc && (
          <span className="d-soc-readout" aria-live="polite">
            <span>SOC · {span}</span>
            {completeSoc ? (
              <>
                <strong>
                  {fmt(startSoc)}% → {fmt(endSoc)}%
                </strong>
                <span>
                  мін. {fmt(Math.min(startSoc as number, ...(selectedSoc as number[])))}% · резерв {fmt(reserve)}%
                </span>
              </>
            ) : (
              <>
                <strong>Немає прогнозу</strong>
                <span>
                  {hasValue(startSoc) ? 'на початку ' + fmt(startSoc) + '% · ' : ''}резерв {fmt(reserve)}%
                </span>
              </>
            )}
          </span>
        )}
      </div>
    </>
  )
}
