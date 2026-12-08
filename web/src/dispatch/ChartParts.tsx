import type { SeriesToggles } from './chartSvg'
import { flowMeta, fmt, hasValue, timeLabel, type ActionGroup, type Clock } from './model'

export type ChartLayoutMode = 'split' | 'combined'

const seriesKeys = [
  ['price', 'd-price', 'РДН'],
  ['pv', 'd-pv', 'СЕС'],
  ['load', 'd-load', 'Споживання'],
  ['grid', 'd-grid', 'Мережа'],
  ['bess', 'd-bess', 'УЗЕ'],
  ['soc', 'd-soc', 'SOC'],
  ['before', 'd-old', 'До зміни'],
  ['plan', 'd-plan', 'План на контролері'],
] as const

export function ChartToolbar({
  stale,
  layout,
  onLayout,
  series,
  onToggle,
  interactive = true,
  showBefore = true,
  margin = false,
}: {
  stale: boolean
  layout: ChartLayoutMode
  onLayout: (l: ChartLayoutMode) => void
  series: SeriesToggles
  onToggle: (key: keyof SeriesToggles) => void
  // interactive: who may change the plan switches the series and the
  // layout; everyone else sees the same legend, not switches (the
  // proposal §3). showBefore: «До зміни» only while there is a change.
  interactive?: boolean
  showBefore?: boolean
  // margin: the island hours' margin is on the chart, so it is in the legend.
  margin?: boolean
}) {
  const keys = seriesKeys.filter(([key]) => key !== 'before' || showBefore)
  if (!interactive)
    return (
      <>
        <div className="d-chart-head">
          <h3>Прогноз і керування{stale ? ' · розрахунок…' : ''}</h3>
        </div>
        <div className="d-series-controls d-legend-static" aria-label="Показники на графіку">
          {seriesKeys.map(([key, cls, label]) =>
            key === 'bess' ? (
              Object.entries(flowMeta)
                .filter(([k]) => margin || k !== 'margin')
                .map(([k, meta]) => (
                  <span key={k} className="d-key d-key-flow">
                    <b style={{ background: meta.color }} />
                    {meta.name}
                  </span>
                ))
            ) : (
              <span key={key} className="d-key" style={key === 'before' && !showBefore ? { visibility: 'hidden' } : undefined}>
                <b className={cls} />
                {key === 'grid' ? 'Мережа: + імпорт, − експорт' : key === 'load' ? 'Споживання, пунктир — оцінка' : key === 'pv' ? 'СЕС, пунктир — прогноз' : key === 'soc' ? 'SOC (заряд)' : label}
              </span>
            ),
          )}
        </div>
      </>
    )
  return (
    <>
      <div className="d-chart-head">
        <h3>Прогноз і керування{stale ? ' · розрахунок…' : ''}</h3>
        <div className="d-chart-modes" role="group" aria-label="Компонування графіка">
          {(['split', 'combined'] as const).map((l) => (
            <button key={l} type="button" aria-pressed={layout === l} onClick={() => onLayout(l)}>
              {l === 'split' ? 'Розділено' : 'Разом'}
            </button>
          ))}
        </div>
      </div>
      <div className="d-series-controls" role="group" aria-label="Показники на графіку">
        {keys.map(([key, cls, label]) => (
          <button
            key={key}
            type="button"
            className="d-key"
            aria-pressed={series[key]}
            aria-label={key === 'bess' ? 'УЗЕ: заряд від СЕС жовтим, із мережі сірим; споживання зеленим, експорт помаранчевим' : undefined}
            onClick={() => onToggle(key)}
          >
            <b className={cls} />
            {label}
          </button>
        ))}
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
                {k + 1}. {timeLabel(clock, g.start)}–{timeLabel(clock, g.end)} · {g.mark.detail}
                {g.status === 'draft' ? ' · чернетка' : ''}
              </button>
            ) : (
              <span key={k}>
                {k + 1}. {timeLabel(clock, g.start)}–{timeLabel(clock, g.end)} · {g.mark.detail}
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
