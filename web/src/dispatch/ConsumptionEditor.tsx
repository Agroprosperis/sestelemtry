// ConsumptionEditor — «Очікуване споживання» of the hours chosen, put in
// force at once by «Зберегти»: not in the draft of actions, under its own
// right (control.load). The field holds only what a person entered; the
// estimate is said in words under it (the proposal).
import { Ic } from './blockIcons'
import { fmt } from './model'

export function ConsumptionEditor({
  value,
  hint,
  canClear,
  error,
  onChange,
  onSave,
  onClear,
  busy,
  message,
  onUndo,
  marginPct,
  trying = false,
  clearLabel = 'Очистити — повернути оцінку за 7 днів',
  issues = [],
}: {
  value: string
  // hint: «Зараз — оцінка ≈ 254 кВт…», «Задано 420 кВт.», «Різні: 208–420 кВт.»
  hint: string
  // canClear: some hour chosen holds a value someone entered.
  canClear: boolean
  error: string
  onChange: (value: string) => void
  onSave: () => void
  onClear: () => void
  busy: boolean
  message: string
  // onUndo: puts back what the last «Зберегти» or «Очистити» replaced.
  onUndo?: () => void
  marginPct?: number
  // trying: the typed figure is on the chart and not saved yet.
  trying?: boolean
  // clearLabel: says what clearing leaves — the estimate, or no plan where
  // the plan takes no estimate (prod: after the last outage).
  clearLabel?: string
  // issues: what the plan in force cannot do since this save.
  issues?: string[]
}) {
  return (
    <section className="d-load-editor" aria-label="Споживання у вибрані години">
      <label className="d-field">
        Очікуване споживання
        <span className="d-input-unit">
          <input
            type="text"
            inputMode="decimal"
            autoComplete="off"
            value={value}
            onChange={(e) => onChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                if (!busy) onSave()
              }
            }}
            aria-label="Споживання для вибраних годин"
          />
          <span>кВт</span>
        </span>
      </label>
      <div className="d-load-actions">
        <button type="button" disabled={busy || value.trim() === ''} onClick={onSave}>
          Зберегти
        </button>
      </div>
      <p className="d-small">{hint}</p>
      {trying && <p className="d-small d-trying">На графіку — як буде після «Зберегти».</p>}
      {marginPct !== undefined && marginPct > 0 && (
        <p className="d-small">Вводьте очікуване споживання без запасу: на години без мережі система сама додає {fmt(marginPct)} %.</p>
      )}
      {error && (
        <p className="d-small d-error" role="alert">
          {error}
        </p>
      )}
      {message && (
        <p className="d-small d-saved" role="status">
          {message}
          {onUndo && (
            <>
              {' '}
              <button type="button" className="d-link d-undo" disabled={busy} onClick={onUndo}>
                <Ic n="undo" />
                Повернути як було
              </button>
            </>
          )}
        </p>
      )}
      {message && issues.length > 0 && (
        <div className="d-warning" role="alert">
          <strong>Із цим споживанням план не виконується повністю:</strong>
          <ul>
            {issues.map((x) => (
              <li key={x}>{x}</li>
            ))}
          </ul>
        </div>
      )}
      {canClear && (
        <button type="button" className="d-link d-clear" disabled={busy} onClick={onClear}>
          {clearLabel}
        </button>
      )}
    </section>
  )
}
