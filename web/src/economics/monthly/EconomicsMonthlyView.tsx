import { useMemo, useState } from 'react'
import type { MouseEvent as ReactMouseEvent, ReactNode } from 'react'
import type {
  EconomicsDataQuality,
  EconomicsMonthlyDay,
  EconomicsMonthlyDayMargin,
  EconomicsMonthlyResponse,
  EconomicsMonthlyTotals,
  EconomicsUzeCycle,
} from '../../api'
import { fetchEconomicsMonthly } from '../../api'
import { UzeCyclesAccordion } from './UzeCycleChart'
import { EconomicsTopSection, type EconomicsPvPlan } from '../components/EconomicsTopSection'
import { EconomicsOverviewRow } from '../components/EconomicsOverviewRow'
import { ExportButton } from '../components/ExportButton'
import { FormulaTip } from '../components/FormulaTip'
import { explain, type Formula } from '../formula'
import {
  balanceFigures,
  balanceFormulas,
  financeFigures,
  financeFormulas,
  heatmapFormula,
  periodColumnFormulas,
  type FinanceLeg,
  type FlowId,
} from './financeFormulas'
import { ExplainButton } from '../../chat/ExplainButton'
import { formatOrganizationLabel } from '../../dashboard/config'
import { useMoney, type Money } from '../currency'
import {
  formatCycles,
  formatDayLabel,
  formatDayOfMonth,
  formatKwhNumber,
  formatMonthTitle,
  formatMwh,
  formatMwhNumber,
  formatPercent,
  formatPercentNumber,
  formatShare,
} from './format'
import {
  type AiCard,
  type AiPanel,
  buildAiPanel,
  dayQualityTip,
  HEATMAP_METRIC_TIP,
  heatLegend,
  HOURS,
  heatCellTip,
  heatTier,
  importPriceUahPerKwh,
  PERIOD_WORDS,
  type PeriodScope,
  type ReserveKey,
  signClass,
  unitCostUahPerKwh,
} from './rollup'
import { panelFormulas } from './reserveFormulas'
import { exportFileName, monthDetailSheet } from '../exportSheets'
import { tipLeft } from '../tipPosition'
import { downloadXlsx } from '../xlsx'

type Props = {
  data: EconomicsMonthlyResponse
  organizationID: string
  // prior — попередній календарний місяць для дельт верхніх карток.
  prior?: EconomicsMonthlyTotals | null
  // pvPlan — планова генерація СЕС за місяць (null ховає рядок плану).
  pvPlan?: EconomicsPvPlan | null
  // capexUah — інвестований капітал, що діє в цьому місяці (ROCE).
  capexUah?: number
}

export function EconomicsMonthlyView({ data, organizationID, prior, pvPlan, capexUah }: Props) {
  const t = data.totals
  return (
    <>
      <EconomicsTopSection
        totals={t}
        scope="month"
        prior={prior}
        pvPlan={pvPlan}
        capexUah={capexUah}
        annualizeMonths={1}
      />
      <EconomicsOverviewRow
        totals={t}
        scope="month"
        profile={data.days.map((d) => ({
          label: formatDayOfMonth(d.date),
          loadKwh: d.load_kwh,
          pvKwh: d.pv_kwh,
          gridImportKwh: d.grid_import_kwh,
          essDischargeKwh: d.ess_discharged_kwh,
        }))}
      />
      <MonthlyAiAnalysis totals={t} cycles={data.uze_cycles} organizationID={organizationID} month={data.month} />
      <div className="economics-month-grid2">
        <MonthlyFinance totals={t} />
        <MonthlyBalance totals={t} />
      </div>
      <MonthlyHeatmap margins={data.hourly_margin} />
      <MonthlyDailyTable days={data.days} totals={t} organizationID={organizationID} month={data.month} />
    </>
  )
}

// --- Finance breakdown + mini grid ---

// MonthlyFinance is «Фінансова розкладка»: the two sides of EBITDA —
// what the project earned and saved, and what charging the battery cost
// — so «Дохід» − «Витрати» is the EBITDA beside them. The battery wear,
// which EBITDA leaves out, is shown under the expenses, outside their sum.
export function MonthlyFinance({ totals, scope = 'month' }: { totals: EconomicsMonthlyTotals; scope?: PeriodScope }) {
  const money = useMoney()
  const w = PERIOD_WORDS[scope]
  const fig = financeFigures(totals)
  const ff = financeFormulas(totals, money, scope)
  const { revenueLegs, expenseLegs, expenseTotal, wear, savingShare } = fig

  return (
    <section className="economics-card economics-month-section" aria-label={`Фінансова розкладка ${w.per}`}>
      <div className="economics-month-section-head">
        <h3 className="economics-month-section-title">Фінансова розкладка {w.per}</h3>
        <div className="economics-month-legend">
          <span><i style={{ background: '#16a34a' }} />дохід / економія</span>
          <span><i style={{ background: '#dc2626' }} />витрати</span>
        </div>
      </div>
      <div className="economics-finance">
        <FinanceBox
          title="Дохід / економія"
          total={totals.revenue_total_uah}
          lines={revenueLegs}
          formula={ff.revenue}
          legs={ff.legs}
        />
        <FinanceBox
          title="Витрати"
          total={expenseTotal}
          lines={expenseLegs}
          formula={ff.expenses}
          legs={ff.legs}
          aside={
            wear > 0 ? (
              <div className="economics-metric-row economics-month-muted">
                <span>
                  Знос УЗЕ — поза EBITDA
                  <FormulaTip label="Знос УЗЕ" formula={ff.wear} />
                </span>
                <span className="economics-money">{money.format(wear)}</span>
                <span />
              </div>
            ) : null
          }
        />
      </div>
      <div className="economics-month-mini-grid">
        <MiniCard
          label="EBITDA"
          value={money.format(totals.ebitda_uah)}
          note={`${formatPercent(savingShare)} від бази`}
          good
          formula={ff.ebitda}
        />
        <MiniCard
          label="Найкращий день"
          value={money.format(totals.best_day.effect_uah)}
          note={totals.best_day.date ? formatDayLabel(totals.best_day.date) : '—'}
          good
          formula={ff.bestDay}
        />
        <MiniCard
          label="Мінімальний ефект"
          value={money.format(totals.min_effect_day.effect_uah)}
          note={totals.min_effect_day.date ? formatDayLabel(totals.min_effect_day.date) : '—'}
          formula={ff.minDay}
        />
        <MiniCard label="Розряд УЗЕ" value={formatMwh(totals.ess_discharged_kwh)} note={w.per} formula={ff.discharge} />
      </div>
    </section>
  )
}

function FinanceBox({
  title,
  total,
  lines,
  formula,
  legs,
  aside,
}: {
  title: string
  total: number
  lines: FinanceLeg[]
  // formula is the box total's; legs holds each line's by its key.
  formula?: Formula
  legs?: Record<string, Formula>
  // aside renders under the lines, outside the total.
  aside?: ReactNode
}) {
  const money = useMoney()
  return (
    <div className="economics-finance-box">
      <div className="economics-finance-title">
        <span>
          {title}
          {formula ? <FormulaTip label={title} formula={formula} /> : null}
        </span>
        <span>{money.format(total)}</span>
        <span>100%</span>
      </div>
      {lines.map((line) => (
        <div key={line.key} className="economics-metric-row">
          <span>
            {line.label}
            {legs?.[line.key] ? <FormulaTip label={line.label} formula={legs[line.key]} /> : null}
          </span>
          <span className="economics-money">{money.format(line.amount)}</span>
          <span className="economics-month-muted">{formatShare(line.amount, total)}</span>
        </div>
      ))}
      {aside}
    </div>
  )
}

function MiniCard({
  label,
  value,
  note,
  good,
  formula,
}: {
  label: string
  value: string
  note: string
  good?: boolean
  formula?: Formula
}) {
  return (
    <div className="economics-month-mini">
      <span className="economics-month-mini-label">
        {label}
        {formula ? <FormulaTip label={label} formula={formula} /> : null}
      </span>
      <span className={good ? 'economics-month-mini-value good' : 'economics-month-mini-value'}>{value}</span>
      <span className="economics-month-mini-note">{note}</span>
    </div>
  )
}

// --- ESS fact vs optimum ---
//
// "Optimum" is the best dispatch the battery could have achieved within
// its demonstrated operating envelope (power, SOC range and round-trip
// efficiency derived from the month's own telemetry), valued with the
// same essNet objective as the realised figure. Reserve = optimum − fact
// is the under-used opportunity (not a loss).

export function OptimumInfo({ tip, label, formula }: { tip: string; label?: string; formula?: Formula }) {
  return <FormulaTip label={label} formula={explain(tip, formula) ?? { text: tip }} />
}

// --- Shared AI panel blocks ---
//
// AiLead renders the management lead: the bold one-line summary, the
// numbered brief, the data sources and the side "result" panel. AiCardGrid
// renders the action cards. Both are driven entirely by the deterministic
// AiPanel model (see buildAiPanel in ./rollup) and are reused by the
// annual view.

// ReserveFormulas are the reserve figures' formulas, by the key the panel
// model tags them with.
type ReserveFormulas = Partial<Record<ReserveKey, Formula>>

export function AiLead({ panel, formulas }: { panel: AiPanel; formulas?: ReserveFormulas }) {
  return (
    <div className="economics-ai-lead">
      <div className="economics-ai-lead-text">
        <strong className="economics-ai-summary">{panel.summaryLine}</strong>
        <div className="economics-ai-brief" aria-label="Короткий підсумок AI-аналізу">
          {panel.briefRows.map((row, i) => (
            <div key={row.label} className={`economics-ai-brief-row ${row.kind}`}>
              <span className="economics-ai-brief-num">{i + 1}</span>
              <span>
                <b>{row.label}</b>
                {row.text}
              </span>
            </div>
          ))}
        </div>
        <div className="economics-ai-sources" aria-label="Джерела аналізу">
          <span className="economics-ai-source-label">На основі даних:</span>
          {panel.sources.map((s) => (
            <span key={s}>{s}</span>
          ))}
        </div>
        {panel.weatherNote ? <p className="economics-ai-weather-note">{panel.weatherNote}</p> : null}
      </div>
      <div className="economics-ai-result">
        {panel.result.map((r) => {
          const formula = r.reserve ? formulas?.[r.reserve] : undefined
          return (
            <div key={r.label} className="economics-ai-result-row">
              <span>
                {r.label}
                {formula ? <FormulaTip label={r.label} formula={formula} /> : null}
              </span>
              <strong className={r.amber ? 'economics-ai-amber' : undefined}>{r.value}</strong>
            </div>
          )
        })}
      </div>
    </div>
  )
}

export function AiCardGrid({ cards, formulas }: { cards: AiCard[]; formulas?: ReserveFormulas }) {
  return (
    <div className="economics-ai-grid">
      {cards.map((c) => {
        const formula = c.reserve ? formulas?.[c.reserve] : undefined
        return (
          <div key={c.title} className={`economics-ai-card ${c.variant}`}>
            <span className="economics-ai-status">{c.status}</span>
            <h4 className="economics-ai-card-title">{c.title}</h4>
            <div className="economics-ai-impact">
              {c.impact}
              {formula ? <FormulaTip label={c.title} formula={formula} /> : null}
            </div>
            <div className="economics-ai-action">{c.action}</div>
            {c.chips.length > 0 ? (
              <div className="economics-ai-days">
                {c.chips.map((chip) => (
                  <span key={chip}>{chip}</span>
                ))}
              </div>
            ) : null}
          </div>
        )
      })}
    </div>
  )
}

// EssDataQualityNote renders the ⚠ УЗЕ anomaly-filter note when one or more
// hours were excluded from the fact/optimum/reserve (§3.4). It is shared by
// the monthly and annual reserve sections.
const ANOMALY_REASON_UA: Record<string, string> = {
  peak_spike: 'стрибок потужності (пік)',
  hourly_over_limit: 'годинний заряд/розряд понад ліміт',
  after_gap: 'після розриву звʼязку / пропуску даних',
}

function formatAnomalyReasons(reasons: string[] | null | undefined): string {
  if (!reasons || reasons.length === 0) return ''
  return reasons
    .map((r) => ANOMALY_REASON_UA[r] ?? r)
    .filter(Boolean)
    .join('; ')
}

function formatAnomalyHourLabel(a: { date: string; hour: number; site?: string }): string {
  const dm = /^\d{4}-\d{2}-\d{2}$/.test(a.date)
    ? `${a.date.slice(8, 10)}.${a.date.slice(5, 7)}`
    : a.date
  return `${a.site ? `${a.site} · ` : ''}${dm} ${String(a.hour).padStart(2, '0')}:00`
}

export function EssDataQualityNote({ dq }: { dq?: EconomicsDataQuality }) {
  if (!dq || dq.data_ok || (dq.anomalous_hours ?? dq.anomalous_days) <= 0) return null
  const hours = dq.anomalous_hours ?? 0
  const days = dq.anomalous_days ?? 0
  const dates = (dq.anomalous_dates ?? []).filter(Boolean)
  const anomalies = dq.anomalies ?? []
  const reasonKeys = Object.keys(dq.reason_counts ?? {}).sort()
  const countLabel =
    hours > 0
      ? `${hours} год.${days > 0 ? ` (${days} дн.)` : ''}`
      : `${days} дн.`
  const reasonSummary = formatAnomalyReasons(reasonKeys)
  const detailLimit = 8
  return (
    <div id="ess-data-quality" className="economics-ai-dq-note" role="note" tabIndex={-1}>
      <p>
        ⚠ Дані УЗЕ: виключено {countLabel} з аномальними показаннями.
        Факт, можливий максимум і резерв пораховано без цих годин.
        {reasonSummary ? <> Причини: {reasonSummary}.</> : null}
        {dates.length > 0 && anomalies.length === 0 ? <> Дати: {dates.join(', ')}.</> : null}
      </p>
      {anomalies.length > 0 ? (
        <ul className="economics-ai-dq-list">
          {anomalies.slice(0, detailLimit).map((a) => (
            <li key={`${a.site ?? ''}-${a.date}-${a.hour}-${a.at}`}>
              {formatAnomalyHourLabel(a)} — {formatAnomalyReasons(a.reasons) || 'аномалія'}
              {a.peak_kw > 0 ? ` (пік ${Math.round(a.peak_kw)} кВт)` : null}
            </li>
          ))}
          {anomalies.length > detailLimit ? (
            <li>… ще {anomalies.length - detailLimit} год.</li>
          ) : null}
        </ul>
      ) : null}
    </div>
  )
}

// --- Monthly AI analysis ---
//
// A management-facing panel: deterministic lead + result summary, three
// action cards (elevator schedule, battery timing, weak day), and the
// per-day ESS reserve decomposition kept as a collapsible detail.

function MonthlyAiAnalysis({
  totals,
  cycles,
  organizationID,
  month,
}: {
  totals: EconomicsMonthlyTotals
  cycles: EconomicsUzeCycle[]
  organizationID: string
  month: string
}) {
  const money = useMoney()
  const heading = `${formatOrganizationLabel(organizationID)} · ${formatMonthTitle(month)}`
  const panel = useMemo(() => {
    const weakest =
      totals.min_effect_day && totals.min_effect_day.date
        ? { label: formatDayLabel(totals.min_effect_day.date), sub: money.format(totals.min_effect_day.effect_uah) }
        : null
    return buildAiPanel(totals, { heading, scope: 'month', periodLabel: formatMonthTitle(month), weakest, money })
  }, [totals, heading, month, money])
  const reserves = panelFormulas(totals, money)

  return (
    <section className="economics-card economics-month-section economics-ai" aria-label="AI-аналіз місяця">
      <div className="economics-ai-head">
        <div className="economics-ai-title">
          <span className="economics-ai-mark" aria-hidden="true">AI</span>
          <h3 className="economics-month-section-title">AI-аналіз місяця</h3>
        </div>
        <ExplainButton
          question={`Поясни AI-аналіз за ${formatMonthTitle(month)}: що головне в цифрах, звідки резерви і що варто зробити першим.`}
        />
        <span className="economics-ai-badge">управлінський висновок</span>
      </div>

      <AiLead panel={panel} formulas={reserves} />
      <AiCardGrid cards={panel.cards} formulas={reserves} />

      <EssDataQualityNote dq={totals.ess_data_quality} />

      {cycles.length > 0 ? (
        <UzeCyclesAccordion cycles={cycles} />
      ) : (
        <p className="economics-month-empty-note">Батарея працювала надто мало, щоб оцінити її можливий максимум.</p>
      )}
    </section>
  )
}

// --- Energy balance ---
//
// Boundary balance of the month: what entered the object (Джерела =
// PV + grid import + the generator) must equal where it went (Напрямки =
// consumption + export + net ESS storage). Both bars and the flow table
// read straight off the monthly totals; no figure is derived as a residual.

type BalanceSegClass = 'green' | 'blue' | 'orange' | 'amber' | 'violet' | 'red'
type TipLine = { k: string; v: string }
type BalanceSeg = { cls: BalanceSegClass; kwh: number; title: string; lines: TipLine[] }
type BalanceBar = { name: string; total: number; segs: BalanceSeg[]; formula: Formula }
type SegTip = { title: string; lines: TipLine[]; x: number; y: number }
type FlowMode = 'detail' | 'source' | 'destination'

// The max-width of .economics-seg-tip.
const SEG_TIP_WIDTH = 260

export function MonthlyBalance({ totals, scope = 'month' }: { totals: EconomicsMonthlyTotals; scope?: PeriodScope }) {
  const money = useMoney()
  const w = PERIOD_WORDS[scope]
  const [flowMode, setFlowMode] = useState<FlowMode>('detail')
  const [tip, setTip] = useState<SegTip | null>(null)
  const bf = balanceFormulas(totals, money, scope)
  const {
    sourcesTotal,
    consumption,
    exportTotal,
    essNet,
    checkTotal,
    gridToLoadCost,
    genKwh,
    genToLoad,
    genToEss,
    genToLoadCost,
  } = balanceFigures(totals)
  const hasGen = genKwh > 0
  const genSourceSegs: BalanceSeg[] = hasGen
    ? [
        {
          cls: 'orange',
          kwh: genKwh,
          title: 'Генератор',
          lines: [
            { k: 'Обсяг', v: formatMwh(genKwh) },
            { k: 'Частка', v: formatShare(genKwh, sourcesTotal) },
            { k: 'На споживання', v: formatMwh(genToLoad) },
            { k: 'На заряд УЗЕ', v: formatMwh(genToEss) },
          ],
        },
      ]
    : []

  const bars: BalanceBar[] = [
    {
      name: 'Джерела',
      total: sourcesTotal,
      formula: bf.sources,
      segs: [
        {
          cls: 'green',
          kwh: totals.pv_kwh,
          title: 'СЕС',
          lines: [
            { k: 'Обсяг', v: formatMwh(totals.pv_kwh) },
            { k: 'Частка', v: formatShare(totals.pv_kwh, sourcesTotal) },
          ],
        },
        {
          cls: 'blue',
          kwh: totals.grid_import_kwh,
          title: 'Імпорт з мережі',
          lines: [
            { k: 'Обсяг', v: formatMwh(totals.grid_import_kwh) },
            { k: 'Частка', v: formatShare(totals.grid_import_kwh, sourcesTotal) },
            { k: 'На споживання', v: formatMwh(totals.grid_to_load_kwh) },
            { k: 'На заряд УЗЕ', v: formatMwh(totals.grid_to_ess_kwh) },
          ],
        },
        ...genSourceSegs,
      ],
    },
    {
      name: 'Напрямки',
      total: checkTotal,
      formula: bf.directions,
      segs: [
        {
          cls: 'amber',
          kwh: consumption,
          title: "Споживання об'єкта",
          lines: [
            { k: 'Разом', v: formatMwh(consumption) },
            { k: 'від СЕС', v: formatMwh(totals.pv_to_load_kwh) },
            { k: 'від УЗЕ', v: formatMwh(totals.ess_to_load_kwh) },
            { k: 'від мережі', v: formatMwh(totals.grid_to_load_kwh) },
            ...(hasGen ? [{ k: 'від генератора', v: formatMwh(genToLoad) }] : []),
          ],
        },
        {
          cls: 'red',
          kwh: exportTotal,
          title: 'Експорт у мережу',
          lines: [
            { k: 'Разом', v: formatMwh(exportTotal) },
            { k: 'від СЕС', v: formatMwh(totals.pv_to_grid_kwh) },
            { k: 'від УЗЕ', v: formatMwh(totals.ess_to_grid_kwh) },
          ],
        },
        {
          cls: 'violet',
          kwh: Math.max(essNet, 0),
          title: 'Накопичено в УЗЕ (нетто)',
          lines: [
            { k: 'Заряд', v: formatMwh(totals.ess_charged_kwh) },
            { k: 'Розряд', v: formatMwh(totals.ess_discharged_kwh) },
            { k: 'Нетто', v: formatMwh(essNet) },
          ],
        },
      ],
    },
  ]

  // The detailed flows: seven, plus the generator's two on a site that has
  // one. Energy through the battery is counted twice (charge +
  // discharge), so their sum exceeds the sources total — the table share
  // is therefore relative to this sum, not to the boundary.
  const flows = [
    { id: 'pv_to_load', label: 'СЕС → споживання', source: 'СЕС', destination: 'споживання', dot: 'consume', kwh: totals.pv_to_load_kwh, effect: totals.revenue_pv_self_uah, cls: 'good' },
    { id: 'pv_to_grid', label: 'СЕС → мережа', source: 'СЕС', destination: 'мережа', dot: 'export', kwh: totals.pv_to_grid_kwh, effect: totals.revenue_pv_export_uah, cls: 'good' },
    { id: 'pv_to_ess', label: 'СЕС → УЗЕ', source: 'СЕС', destination: 'УЗЕ', dot: 'ess', kwh: totals.pv_to_ess_kwh, effect: 0, cls: 'neutral' },
    { id: 'ess_to_load', label: 'УЗЕ → споживання', source: 'УЗЕ', destination: 'споживання', dot: 'consume', kwh: totals.ess_to_load_kwh, effect: totals.revenue_ess_self_uah, cls: 'good' },
    { id: 'ess_to_grid', label: 'УЗЕ → мережа', source: 'УЗЕ', destination: 'мережа', dot: 'export', kwh: totals.ess_to_grid_kwh, effect: totals.revenue_ess_export_uah, cls: 'good' },
    { id: 'grid_to_load', label: 'Мережа → споживання', source: 'Мережа', destination: 'споживання', dot: 'grid', kwh: totals.grid_to_load_kwh, effect: -gridToLoadCost, cls: 'bad' },
    { id: 'grid_to_ess', label: 'Мережа → УЗЕ', source: 'Мережа', destination: 'УЗЕ', dot: 'ess', kwh: totals.grid_to_ess_kwh, effect: -totals.expense_grid_charge_uah, cls: 'bad' },
    ...(hasGen
      ? [
          { id: 'gen_to_load', label: 'Генератор → споживання', source: 'Генератор', destination: 'споживання', dot: 'gen', kwh: genToLoad, effect: -genToLoadCost, cls: 'bad' },
          { id: 'gen_to_ess', label: 'Генератор → УЗЕ', source: 'Генератор', destination: 'УЗЕ', dot: 'ess', kwh: genToEss, effect: -(totals.expense_gen_charge_uah ?? 0), cls: 'bad' },
        ]
      : []),
  ]
  const flowTotalKwh = flows.reduce((acc, f) => acc + f.kwh, 0)

  const groupBy = (field: 'source' | 'destination') => {
    const order: string[] = []
    const sums = new Map<string, number>()
    for (const f of flows) {
      const key = f[field]
      if (!sums.has(key)) order.push(key)
      sums.set(key, (sums.get(key) ?? 0) + f.kwh)
    }
    return order.map((name) => ({ name, kwh: sums.get(name) ?? 0 }))
  }

  const showTip = (s: BalanceSeg) => (e: ReactMouseEvent<HTMLSpanElement>) =>
    setTip({ title: s.title, lines: s.lines, x: tipLeft(e.clientX, SEG_TIP_WIDTH), y: e.clientY + 14 })
  const moveTip = (e: ReactMouseEvent<HTMLSpanElement>) =>
    setTip((t) => (t ? { ...t, x: tipLeft(e.clientX, SEG_TIP_WIDTH), y: e.clientY + 14 } : t))
  const hideTip = () => setTip(null)

  return (
    <section className="economics-card economics-month-section" aria-label={`Енергетичний баланс ${w.per}`}>
      <div className="economics-month-section-head">
        <h3 className="economics-month-section-title">Енергетичний баланс {w.per}</h3>
        <span className="economics-month-muted">МВт·год {w.per}</span>
      </div>
      <div className="economics-flow-legend">
        <span><i className="economics-seg-dot green" />СЕС</span>
        <span><i className="economics-seg-dot blue" />імпорт</span>
        {hasGen ? <span><i className="economics-seg-dot orange" />генератор</span> : null}
        <span><i className="economics-seg-dot amber" />споживання</span>
        <span><i className="economics-seg-dot red" />експорт</span>
        <span><i className="economics-seg-dot violet" />УЗЕ нетто</span>
      </div>
      <div className="economics-month-balance">
        {bars.map((bar) => (
          <div className="economics-balance-row" key={bar.name}>
            <strong className="economics-balance-name">
              {bar.name}
              <FormulaTip label={bar.name} formula={bar.formula} />
            </strong>
            <div className="economics-balance-bar">
              {bar.segs.map((s) => (
                <BalanceSegment
                  key={s.title}
                  seg={s}
                  width={segWidth(s.kwh, bar.total)}
                  onEnter={showTip(s)}
                  onMove={moveTip}
                  onLeave={hideTip}
                />
              ))}
            </div>
            <span className="economics-balance-value">{formatMwh(bar.total)}</span>
          </div>
        ))}
      </div>
      <p className="economics-balance-note">
        Джерела {formatMwh(sourcesTotal)} = напрямки {formatMwh(checkTotal)} (споживання + експорт + нетто-заряд УЗЕ).
        Наведіть на сегмент для деталей.
      </p>

      <div className="economics-balance-subtabs" role="tablist">
        <SubTab mode="detail" active={flowMode} onSelect={setFlowMode}>Детальні потоки</SubTab>
        <SubTab mode="source" active={flowMode} onSelect={setFlowMode}>За джерелом</SubTab>
        <SubTab mode="destination" active={flowMode} onSelect={setFlowMode}>За призначенням</SubTab>
      </div>
      <div className="economics-table-scroll" style={{ marginTop: 10 }}>
        {flowMode === 'detail' ? (
          <table className="economics-table economics-month-table">
            <thead>
              <tr>
                <th>Потік</th>
                <th>МВт·год</th>
                <th>
                  Частка
                  <FormulaTip label="Частка потоку" formula={bf.flowShare} />
                </th>
                <th>Фін. ефект</th>
              </tr>
            </thead>
            <tbody>
              {flows.map((f) => (
                <tr key={f.id}>
                  <td className="economics-month-table-left">
                    <span className={`economics-flow-dot ${f.dot}`} aria-hidden="true" />
                    {f.label}
                  </td>
                  <td>{formatMwhNumber(f.kwh)}</td>
                  <td>{formatShare(f.kwh, flowTotalKwh)}</td>
                  <td className={`cell-${f.cls === 'good' ? 'positive' : f.cls === 'bad' ? 'negative' : 'neutral'}`}>
                    {money.format(f.effect)}
                    <FormulaTip label={`Фін. ефект: ${f.label}`} formula={bf.flowEffects[f.id as FlowId]} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        ) : (
          <table className="economics-table economics-month-table">
            <thead>
              <tr>
                <th>{flowMode === 'source' ? 'Джерело' : 'Призначення'}</th>
                <th>МВт·год</th>
                <th>
                  Частка
                  <FormulaTip label="Частка потоку" formula={bf.flowShare} />
                </th>
              </tr>
            </thead>
            <tbody>
              {groupBy(flowMode).map((g) => (
                <tr key={g.name}>
                  <td className="economics-month-table-left">{g.name}</td>
                  <td>{formatMwhNumber(g.kwh)}</td>
                  <td>{formatShare(g.kwh, flowTotalKwh)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>

      {tip ? (
        <div className="economics-seg-tip" style={{ left: tip.x, top: tip.y }} role="tooltip">
          <strong>{tip.title}</strong>
          {tip.lines.map((l) => (
            <div className="economics-seg-tip-line" key={l.k}>
              <span>{l.k}</span>
              <b>{l.v}</b>
            </div>
          ))}
        </div>
      ) : null}
    </section>
  )
}

// segWidth keeps a hairline-visible slice for any non-zero flow while
// scaling the rest proportionally to the row total.
function segWidth(kwh: number, total: number): number {
  if (kwh <= 0 || total <= 0) return 0
  return Math.max((kwh / total) * 100, 0.4)
}

function SubTab({
  mode,
  active,
  onSelect,
  children,
}: {
  mode: FlowMode
  active: FlowMode
  onSelect: (m: FlowMode) => void
  children: ReactNode
}) {
  return (
    <button
      type="button"
      role="tab"
      aria-selected={active === mode}
      className={`economics-balance-subtab${active === mode ? ' active' : ''}`}
      onClick={() => onSelect(mode)}
    >
      {children}
    </button>
  )
}

// BalanceSegment is one coloured slice of a balance bar. Zero-width
// slices are skipped so an empty flow leaves no stray sliver. Hovering a
// slice raises a cursor-following breakdown tooltip.
function BalanceSegment({
  seg,
  width,
  onEnter,
  onMove,
  onLeave,
}: {
  seg: BalanceSeg
  width: number
  onEnter: (e: ReactMouseEvent<HTMLSpanElement>) => void
  onMove: (e: ReactMouseEvent<HTMLSpanElement>) => void
  onLeave: () => void
}) {
  if (width <= 0) return null
  return (
    <span
      className={`economics-seg ${seg.cls} economics-seg-hover`}
      style={{ width: `${width}%` }}
      onMouseEnter={onEnter}
      onMouseMove={onMove}
      onMouseLeave={onLeave}
    />
  )
}

// --- ESS marginality heatmap ---

const HEATMAP_TIP =
  `${HEATMAP_METRIC_TIP} Години з розрядом до 1 кВт·год не показуємо. ` +
  'Наведіть на клітинку — покаже її розрахунок.'

export function MonthlyHeatmap({ margins }: { margins: EconomicsMonthlyDayMargin[] }) {
  const money = useMoney()
  return (
    <section className="economics-card economics-month-section" aria-label="Заробіток УЗЕ на кВт·год">
      <div className="economics-month-section-head">
        <h3 className="economics-month-section-title">
          Теплова карта: заробіток УЗЕ на кВт·год
          <OptimumInfo
            tip={HEATMAP_TIP}
            label="Заробіток УЗЕ на кВт·год"
            formula={heatmapFormula(
              margins.map((r) => r.hours),
              money,
              'month',
            )}
          />
        </h3>
        <span className="economics-month-muted">{money.priceUnit} розряду</span>
      </div>
      <div className="economics-heatmap-scroll">
        <table className="economics-heatmap">
          <thead>
            <tr>
              <th className="economics-heatmap-corner">Дата</th>
              {HOURS.map((h) => (
                <th key={h}>{String(h).padStart(2, '0')}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {margins.map((row) => (
              <tr key={row.date}>
                <th scope="row">{formatDayOfMonth(row.date)}</th>
                {HOURS.map((h) => {
                  const c = row.hours[h] ?? null
                  return (
                    <td
                      key={h}
                      className={heatTier(c === null ? null : c.margin_uah_per_kwh, money)}
                      title={
                        c === null
                          ? undefined
                          : heatCellTip(`${formatDayLabel(row.date)} ${String(h).padStart(2, '0')}:00`, c, money)
                      }
                    >
                      {c === null ? '' : money.formatCompactPrice(c.margin_uah_per_kwh)}
                    </td>
                  )
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="economics-month-explain">
        Клітинка — скільки заробила година розряду на кожній відданій кВт·год: виручка мінус собівартість саме тієї
        енергії, що була в батареї, мінус знос. Наведіть на клітинку, щоб побачити цей розрахунок {money.inWords}.
        Порожньо там, де УЗЕ не розряджався. Колір: {heatLegend(money)}.
      </p>
    </section>
  )
}

// --- Daily detail table + Excel export ---

// Fourteen columns only fit without a horizontal scrollbar if the unit
// lives in the header rather than in every cell, so each column carries
// its unit as a second, smaller header line.
function columns(money: Money): { label: string; unit?: string }[] {
  return [
    { label: 'Дата' },
    { label: 'СЕС', unit: 'кВт·год' },
    { label: 'Споживання', unit: 'кВт·год' },
    { label: 'Імпорт', unit: 'кВт·год' },
    // Reads as the cost of the import column it follows, so the header
    // needs no second word — and the numbers here are far narrower than
    // "Вартість імпорту" would force the column to be.
    { label: 'Вартість', unit: money.unit },
    { label: 'Ціна імпорту', unit: money.priceUnit },
    { label: 'Факт. ціна', unit: money.priceUnit },
    { label: 'РДН сер.', unit: money.priceUnit },
    { label: 'Експорт', unit: 'кВт·год' },
    { label: 'Самоспож.', unit: '%' },
    { label: 'УЗЕ цикли', unit: 'екв.' },
    // EBITDA alone closes the row: the project effect and the УЗЕ effect
    // it used to sit beside are both broken out in full by the finance
    // and fact-vs-optimum sections above.
    { label: 'EBITDA', unit: money.unit },
  ]
}

// DayQualityMark is the small amber "!" beside a flagged day. Native
// title (not the CSS data-tip bubble) because the daily table lives in
// an overflow-x scroller that would clip an absolutely-positioned tip.
function DayQualityMark({ flags }: { flags?: string[] }) {
  const tip = dayQualityTip(flags)
  if (!tip) return null
  return (
    <span className="economics-info economics-info-warn" title={tip} role="img" aria-label={tip}>
      !
    </span>
  )
}

function MonthlyDailyTable({
  days,
  totals,
  organizationID,
  month,
}: {
  days: EconomicsMonthlyDay[]
  totals: EconomicsMonthlyTotals
  organizationID: string
  month: string
}) {
  const money = useMoney()
  const pvSelf = totals.pv_to_load_kwh + totals.pv_to_ess_kwh
  const selfShare = totals.pv_kwh > 0 ? pvSelf / totals.pv_kwh : 0
  const columnFormulas = periodColumnFormulas(totals, money, 'month')
  return (
    <section id="economics-detail-table" className="economics-table-wrap" aria-label="Денна деталізація місяця">
      <div className="economics-month-section-head">
        <h3>
          Денна деталізація місяця
          <span className="economics-table-context"> · {formatOrganizationLabel(organizationID)}</span>
        </h3>
        <ExportButton
          run={async (uahOnScreen) => {
            const uah = uahOnScreen
              ? { days, totals }
              : await fetchEconomicsMonthly({ organizationID, month, tz: 'Europe/Kyiv' })
            downloadXlsx(
              exportFileName(month, organizationID),
              monthDetailSheet(uah.days, uah.totals, month, organizationID, dayQualityTip),
            )
          }}
        />
      </div>
      <div className="economics-table-scroll">
        <table className="economics-table economics-month-table">
          <thead>
            <tr>
              {columns(money).map((c) => (
                <th key={c.label}>
                  {c.label}
                  {columnFormulas[c.label] ? <FormulaTip label={c.label} formula={columnFormulas[c.label]} /> : null}
                  {c.unit ? <small>{c.unit}</small> : null}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {days.map((d) => (
              <tr key={d.date}>
                <td className="economics-month-table-left">
                  {formatDayLabel(d.date)}
                  <DayQualityMark flags={d.quality_flags} />
                </td>
                <td>{formatKwhNumber(d.pv_kwh)}</td>
                <td>{formatKwhNumber(d.load_kwh)}</td>
                <td>{formatKwhNumber(d.grid_import_kwh)}</td>
                <td>{money.formatNumber(d.import_cost_uah)}</td>
                <td>{money.formatPrice(importPriceUahPerKwh(d.import_cost_uah, d.grid_import_kwh))}</td>
                <td>{money.formatPrice(unitCostUahPerKwh(d.import_cost_uah, d.load_kwh))}</td>
                <td>{money.formatPrice(d.rdn_avg_uah_per_kwh)}</td>
                <td>{formatKwhNumber(d.grid_export_kwh)}</td>
                <td>{formatPercentNumber(d.pv_kwh > 0 ? (d.pv_to_load_kwh + d.pv_to_ess_kwh) / d.pv_kwh : 0)}</td>
                <td>{formatCycles(d.equivalent_cycles)}</td>
                <td className={signClass(d.ebitda_uah)}>{money.formatNumber(d.ebitda_uah)}</td>
              </tr>
            ))}
            <tr className="economics-table-summary-row">
              <td className="economics-month-table-left">Разом</td>
              <td>{formatKwhNumber(totals.pv_kwh)}</td>
              <td>{formatKwhNumber(totals.load_kwh)}</td>
              <td>{formatKwhNumber(totals.grid_import_kwh)}</td>
              <td>{money.formatNumber(totals.import_cost_uah)}</td>
              <td>{money.formatPrice(importPriceUahPerKwh(totals.import_cost_uah, totals.grid_import_kwh))}</td>
              <td>{money.formatPrice(unitCostUahPerKwh(totals.import_cost_uah, totals.load_kwh))}</td>
              <td>{money.formatPrice(totals.rdn_avg_uah_per_kwh)}</td>
              <td>{formatKwhNumber(totals.grid_export_kwh)}</td>
              <td>{formatPercentNumber(selfShare)}</td>
              <td>{formatCycles(totals.equivalent_cycles)}</td>
              <td className={signClass(totals.ebitda_uah)}>{money.formatNumber(totals.ebitda_uah)}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  )
}
