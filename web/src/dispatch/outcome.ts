import type { DeskHour, SimResult } from './dispatchClient'
import { fmt, unknownForecastText, type Clock, type DeskModel, type DeskScenario } from './model'

export type CommandOutcome = { label: string; value: string; detail: string; comparison: string }

// clockAtHours is a moment so many hours past the desk's hour 0, HH:MM.
function clockAtHours(c: Clock, h: number): string {
  const whole = Math.floor(h)
  const hh = (((c.nowHour + whole) % 24) + 24) % 24
  const mm = Math.min(59, Math.floor((h - whole) * 60))
  return String(hh).padStart(2, '0') + ':' + String(mm).padStart(2, '0')
}

// commandOutcome is the preview metric for the selected interval: energy
// moved by the command, the import peak under a cap, or the SOC reached.
// With no command in the fields it describes the plan shown.
export function commandOutcome(
  clock: Clock,
  result: SimResult,
  model: DeskModel,
  hours: DeskHour[],
  scenario: DeskScenario,
  paramRaw: string,
  direction: 'charge' | 'discharge',
  start: number,
  end: number,
): CommandOutcome {
  const selected = result.hours.slice(start, end)
  const complete = selected.every((h) => !h.unknown)
  // The current hour counts for the time left in it (§2.6).
  const span = (x: { hours?: number }) => x.hours || 1
  const charged = selected.reduce((n, x) => n + Math.max(0, -(x.p_kw ?? 0)) * span(x), 0)
  const discharged = selected.reduce((n, x) => n + Math.max(0, x.p_kw ?? 0) * span(x), 0)
  const exported = selected.reduce((n, x) => n + (x.export_kw ?? 0) * span(x), 0)
  const hoursLeft = selected.reduce((n, x) => n + span(x), 0) + Math.max(0, end - start - selected.length)
  const endSoc = result.hours[end - 1]?.soc_pct ?? null

  let label: string
  let value: string
  let detail: string
  let comparison = ''
  if (!complete) {
    label = scenario === 'none' ? 'План за інтервал' : 'Результат команди'
    value = 'Немає прогнозу'
    detail = unknownForecastText(clock, result, model, hours)
    if (scenario === 'export' || scenario === 'fixed') comparison = 'Запитано ' + fmt(Number(paramRaw) * hoursLeft) + ' кВт·год'
  } else if (scenario === 'cap') {
    const peak = Math.max(...selected.map((x) => x.import_kw ?? 0))
    const limit = Number(paramRaw)
    label = 'AUTO · пік імпорту'
    value = fmt(peak) + ' кВт'
    detail =
      'Заданий ліміт ' + fmt(limit) + ' кВт' + (peak > limit + 0.05 ? ' · перевищення ' + fmt(peak - limit) + ' кВт' : ' · дотримано') +
      '. AUTO: заряд ' + fmt(charged) + ' · розряд ' + fmt(discharged) + ' кВт·год'
  } else if (scenario === 'target') {
    label = 'SOC наприкінці команди'
    value = fmt(endSoc) + '%'
    detail = 'Ціль ' + fmt(Number(paramRaw)) + '% · заряд ' + fmt(charged) + ' кВт·год'
    // §2.4 of the manual control: «Якнайшвидше» says when the goal is in.
    const at = selected.find((x) => x.target_at !== undefined)?.target_at
    if (at !== undefined && clock) detail += ' · ціль о ' + clockAtHours(clock, at)
  } else {
    label =
      scenario === 'export' ? 'Експорт у мережу за інтервал' : discharged > 0 ? 'Розряд УЗЕ за інтервал' : charged > 0 ? 'Заряд УЗЕ за інтервал' : 'УЗЕ за інтервал'
    if (scenario === 'none') label = 'План · ' + label.charAt(0).toLowerCase() + label.slice(1)
    value = fmt(scenario === 'export' ? exported : discharged > 0 ? discharged : charged) + ' кВт·год'
    detail =
      scenario === 'export'
        ? 'УЗЕ: заряд ' + fmt(charged) + ' · розряд ' + fmt(discharged) + ' кВт·год'
        : charged > 0 && discharged > 0
          ? 'Заряд УЗЕ за інтервал: ' + fmt(charged) + ' кВт·год'
          : discharged > 0
            ? 'Енергія, віддана УЗЕ'
            : charged > 0
              ? 'Енергія, отримана УЗЕ'
              : 'Заряд і розряд відсутні'
    if (scenario === 'export' || scenario === 'fixed') {
      const requested = Number(paramRaw) * hoursLeft
      const actual = scenario === 'export' ? exported : direction === 'charge' ? charged : discharged
      const shortfall = Math.max(0, requested - actual)
      // §2.4: the asked and what there will be, side by side.
      comparison = 'Запитано ' + fmt(requested) + ' кВт·год' + (shortfall > 0.05 ? ', буде ' + fmt(actual) + ' кВт·год' : ' · виконується повністю')
    }
  }
  return { label, value, detail, comparison }
}
