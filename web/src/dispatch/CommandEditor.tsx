import type { ChargePace, Command, Issue, SiteInfo } from './dispatchClient'
import {
  FUTURE_HOURS,
  commandDesc,
  optionTime,
  paramLabel,
  scenarioOptions,
  timeLabel,
  type Clock,
  type DeskScenario,
} from './model'

const fromOptions = Array.from({ length: FUTURE_HOURS }, (_, i) => i)

// One or two sentences under the action (the proposal): what it does, in
// the client's words; nothing for AUTO — one AUTO on every site, its outage
// rules in the card «Обмеження на всі години плану» (§12 п. 9) — and
// nothing for an export, which is not in the list (§12 п. 10).
const INTENT: Partial<Record<DeskScenario, string>> = {
  cover: 'УЗЕ покриває дефіцит після СЕС у межах потужності та резерву.',
  solar: 'Заряд лише фактичним надлишком СЕС. Без надлишку команда дає 0 кВт.',
  target: 'Заряджає до заданого SOC наприкінці інтервалу або якнайшвидше.',
  cap: 'AUTO обирає заряд, розряд або очікування так, щоб загальний імпорт з мережі не перевищив ліміт.',
  fixed: 'Фіксована потужність УЗЕ. Імпорт чи експорт мережі залежить від СЕС і споживання.',
  hold: 'УЗЕ не заряджається й не розряджається (0 кВт); це не AUTO.',
}
const intentLine = (s: DeskScenario, mixed: boolean): string => (mixed ? '' : (INTENT[s] ?? ''))

// The list shows what stands in the hours: «AUTO» first (it was «Повернути
// в AUTO»), then the actions under their names in prod; no «Нічого не
// змінювати» — choosing an action is the change itself. «Експортувати в
// мережу» is not offered (§12 п. 10: the command stays in the API, the
// manifest and the controller); an export already in the hours chosen —
// set through the API or in a version before — shows under its name with
// its figure, and only there.
const deskOptions = (current: DeskScenario): { value: DeskScenario; label: string }[] => [
  { value: 'auto', label: 'AUTO' },
  ...scenarioOptions.filter((o) => o.value !== 'none' && o.value !== 'auto' && (o.value !== 'export' || current === 'export')),
]

export function IntervalHead({
  clock,
  span,
  start,
  end,
  onStart,
  onEnd,
  onShift,
}: {
  clock: Clock
  span: string
  start: number
  end: number
  onStart: (start: number) => void
  onEnd: (end: number) => void
  // onShift: on a touch screen a finger covers two or three hours of the
  // chart, so the first tap may take a neighbour; «‹ ›» move the chosen
  // hours by one, keeping their length (the proposal §7).
  onShift?: (by: -1 | 1) => void
}) {
  // Between the arrows on a narrow panel the title breaks only at « · ».
  const title = onShift ? (
    <strong aria-live="polite">
      <span className="d-nw">Інтервал ·</span> <span className="d-nw">{span}</span> <span className="d-nw">· {end - start} год</span>
    </strong>
  ) : (
    <strong aria-live="polite">
      Інтервал · {span} · {end - start} год
    </strong>
  )
  return (
    <div className="d-edit-head">
      {onShift ? (
        <div className="d-head-shift">
          <button type="button" className="d-shift" aria-label="На годину раніше" title="На годину раніше" disabled={start <= 0} onClick={() => onShift(-1)}>
            ‹
          </button>
          {title}
          <button type="button" className="d-shift" aria-label="На годину пізніше" title="На годину пізніше" disabled={end >= FUTURE_HOURS} onClick={() => onShift(1)}>
            ›
          </button>
        </div>
      ) : (
        title
      )}
      <div className="d-range">
        <label>
          Від
          <select aria-label="Початок ручного інтервалу" value={start} onChange={(e) => onStart(Number(e.target.value))}>
            {fromOptions.map((i) => (
              <option key={i} value={i}>
                {optionTime(clock, i)}
              </option>
            ))}
          </select>
        </label>
        <label>
          До
          <select aria-label="Кінець ручного інтервалу" value={end} onChange={(e) => onEnd(Number(e.target.value))}>
            {fromOptions
              .filter((i) => i + 1 > start)
              .map((i) => (
                <option key={i + 1} value={i + 1}>
                  {optionTime(clock, i + 1) + ' · ' + (i + 1 - start) + ' год'}
                </option>
              ))}
          </select>
        </label>
      </div>
    </div>
  )
}

export function LoadEditor({
  value,
  uniform,
  inDraft,
  canClear,
  error,
  onChange,
  onSet,
  onClear,
  marginPct,
}: {
  value: string
  uniform: boolean
  inDraft: boolean
  canClear: boolean
  error: string
  onChange: (value: string) => void
  onSet: () => void
  onClear: () => void
  // marginPct: the plan adds it to the hours without the grid (§10.5 п. 4).
  marginPct?: number
}) {
  return (
    <section className="d-load-editor" aria-label="Споживання у вибрані години">
      <label className="d-field">
        Очікуване споживання
        <span className="d-input-unit">
          <input
            type="number"
            min={0}
            step={10}
            placeholder={uniform ? 'Не задано' : 'Різні значення'}
            value={value}
            onChange={(e) => onChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                onSet()
              }
            }}
            aria-label="Споживання для вибраних годин"
          />
          <span>кВт</span>
        </span>
      </label>
      <div className="d-load-actions">
        <button type="button" aria-label="Задати споживання для вибраного інтервалу" onClick={onSet}>
          Задати
        </button>
        <button type="button" className="d-quiet" disabled={!canClear} onClick={onClear}>
          Очистити
        </button>
      </div>
      <p className="d-small" aria-live="polite">
        {inDraft ? 'У чернетці. ' : ''}
        Порожньо = невідомо; 0 = споживання немає.
      </p>
      {marginPct !== undefined && marginPct > 0 && (
        <p className="d-small">Вводьте очікуване споживання без запасу: на години без мережі система сама додає {marginPct} %.</p>
      )}
      {error && (
        <p className="d-small d-error" role="alert">
          {error}
        </p>
      )}
    </section>
  )
}

export function CommandFields({
  site,
  exportCapKw,
  scenario,
  onScenario,
  param,
  onParam,
  direction,
  onDirection,
  pace = 'spread',
  onPace,
  closed = {},
  note = '',
  mixed = false,
  onParamCommit,
  paramPlaceholder = '',
  limitText = '',
}: {
  site: SiteInfo
  exportCapKw: number | null
  scenario: DeskScenario
  onScenario: (s: DeskScenario) => void
  param: string
  onParam: (value: string) => void
  reserve?: string
  onReserve?: (value: string) => void
  direction: 'charge' | 'discharge'
  onDirection: (d: 'charge' | 'discharge') => void
  /** «Зарядити до SOC»: evenly to the end or at once (manual control §2.4). */
  pace?: ChargePace
  onPace?: (p: ChargePace) => void
  /** Commands closed for the hours chosen, with why. */
  closed?: Record<string, string>
  /** A span over hours with the grid and without: what the command covers. */
  note?: string
  /** The hours chosen hold different actions (the proposal: the list shows
   *  the action in the hours, not a form's own state). */
  mixed?: boolean
  /** The figure goes into the draft on Enter or when the field is left. */
  onParamCommit?: () => void
  /** A new action's empty figure: «напр. 90». */
  paramPlaceholder?: string
  /** The bound under the figure: «до 864 кВт». */
  limitText?: string
}) {
  const closedNow = scenario !== 'none' ? closed[scenario] : undefined
  return (
    <div className="d-fields">
      <label className="d-field">
        Що потрібно зробити
        <select value={scenario} onChange={(e) => onScenario(e.target.value as DeskScenario)}>
          {mixed && (
            <option value="none" disabled>
              Різні дії
            </option>
          )}
          {deskOptions(scenario).map((o) => (
            <option key={o.value} value={o.value} disabled={o.value !== scenario && closed[o.value] !== undefined}>
              {o.label}
              {closed[o.value] !== undefined ? ' — недоступно: ' + closed[o.value] : ''}
            </option>
          ))}
        </select>
      </label>
      {intentLine(scenario, mixed) && <p className="d-small d-intent-line">{intentLine(scenario, mixed)}</p>}
      {closedNow && (
        <p className="d-small d-error" role="status">
          Недоступно: {closedNow}.
        </p>
      )}
      {note && (
        <p className="d-small" role="status">
          {note}
        </p>
      )}
      {scenario !== 'none' && scenario !== 'hold' && scenario !== 'auto' && (
        <label className="d-field">
          <span>{paramLabel(scenario)}</span>
          <span className="d-input-unit">
            <input
              type="number"
              min={0}
              step={scenario === 'target' ? 5 : 10}
              max={
                scenario === 'target'
                  ? site.soc_max_pct
                  : scenario === 'cap'
                    ? site.import_kw
                    : scenario === 'export'
                      ? (exportCapKw ?? undefined)
                      : Math.max(site.charge_kw, site.discharge_kw)
              }
              value={param}
              placeholder={paramPlaceholder}
              onChange={(e) => onParam(e.target.value)}
              onBlur={() => onParamCommit?.()}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  onParamCommit?.()
                }
              }}
            />
            <span>{scenario === 'target' ? '%' : 'кВт'}</span>
          </span>
        </label>
      )}
      {scenario !== 'none' && scenario !== 'hold' && scenario !== 'auto' && limitText && <p className="d-small d-limit-line">{limitText}</p>}
      {scenario === 'target' && onPace && (
        <label className="d-field d-field-wide">
          Коли заряджати
          <select value={pace} onChange={(e) => onPace(e.target.value as ChargePace)}>
            <option value="spread">До кінця інтервалу</option>
            <option value="asap">Якнайшвидше</option>
          </select>
        </label>
      )}
      {scenario === 'fixed' && (
        <label className="d-field d-field-wide">
          Напрямок потужності
          <select value={direction} onChange={(e) => onDirection(e.target.value as 'charge' | 'discharge')}>
            <option value="discharge">Розряд</option>
            <option value="charge">Заряд</option>
          </select>
        </label>
      )}
    </div>
  )
}


function IssueGroup({ label, items, clock, commands }: { label: string; items: Issue[]; clock: Clock; commands: (Command | null)[] }) {
  if (!items.length) return null
  const rows = (xs: Issue[]) =>
    xs.map((x) => (
      <li key={x.hour + x.text}>
        {timeLabel(clock, x.hour)}–{timeLabel(clock, x.hour + 1)} · {commandDesc(commands[x.hour])}: {x.text}
      </li>
    ))
  return (
    <>
      <div className="d-warning-group">{label}</div>
      <ul>{rows(items.slice(0, 2))}</ul>
      {items.length > 2 && (
        <details>
          <summary>Ще {items.length - 2} інтервалів</summary>
          <ul>{rows(items.slice(2))}</ul>
        </details>
      )}
    </>
  )
}

// CommandPreview shows the selected interval's outcome, or why the
// command is invalid and which hours fall short.
export function CommandPreview({
  invalid,
  line,
  issues,
  clock,
  commands,
  start,
  end,
}: {
  invalid: string
  // line: the result of the hours chosen, one line (the proposal).
  line: string
  issues: Issue[]
  clock: Clock
  commands: (Command | null)[]
  start: number
  end: number
}) {
  const commandIssues = issues.filter((x) => x.hour >= start && x.hour < end)
  const others = issues.length - commandIssues.length
  return (
    <>
      {!invalid && line && (
        <p className="d-result-line" aria-live="polite">
          {line}
        </p>
      )}
      {(invalid || commandIssues.length > 0) && (
        <div className="d-warning" role="alert">
          {invalid ? (
            invalid
          ) : (
            <>
              <strong>Команда не виконується повністю.</strong>
              <IssueGroup label="У вибраному інтервалі" items={commandIssues} clock={clock} commands={commands} />
            </>
          )}
        </div>
      )}
      {!invalid && others > 0 && <p className="d-small">Є невиконані умови в інших годинах.</p>}
    </>
  )
}
