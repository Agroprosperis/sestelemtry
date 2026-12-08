import type { WriteMode } from '../control/writeState'
import type { DeskHour, Issue, SimResult } from './dispatchClient'
import { FUTURE_HOURS, cfgSummary, issueLine, timeLabel, unknownForecastText, type Clock, type DeskModel, type ReviewGroup } from './model'

const CONFIRM_NOTES: Record<WriteMode, string> = {
  writing: 'Запис увімкнено: план піде на edge і виконається на обладнанні.',
  shadow: 'Shadow: план піде на контролер погодинно, запису в SmartLogger немає.',
  unknown: 'План піде на контролер погодинно.',
}

export function ReviewPanel({
  clock,
  working,
  review,
  result,
  hours,
  blockers,
  warnings = [],
  confirmIssues,
  canConfirm,
  confirmBusy,
  stale,
  pendingFields,
  onStageFields,
  writeMode,
  onClose,
  onEditIssue,
  onEnterLoad,
  onConfirm,
  onConfirmCurrent,
  deepNote = '',
  loadNote = '',
}: {
  clock: Clock
  socMinPct: number
  socMaxPct: number
  reserve: string
  reserveError: string
  onReserve: (raw: string) => void
  working: DeskModel
  onBlockExport: (on: boolean) => void
  review: { loads: ReviewGroup[]; commands: ReviewGroup[]; cfgChanged: boolean }
  result: SimResult | null
  hours: DeskHour[]
  blockers: Issue[]
  warnings?: Issue[]
  confirmIssues: string
  canConfirm: boolean
  confirmBusy: boolean
  stale: boolean
  // pendingFields describes a command left in the fields, not in the
  // draft ('' = none); onStageFields adds it.
  pendingFields: string
  onStageFields: () => void
  // writeMode words the footer: with writing on the plan acts on equipment.
  writeMode: WriteMode
  onClose: () => void
  onEditIssue: (hour: number) => void
  onEnterLoad?: (hour: number) => void
  onConfirm: () => void
  // onConfirmCurrent: the draft is blocked by a later hour only; the
  // current hour can go alone (ems_planner_offgrid.md §2.8 п. 3).
  onConfirmCurrent?: () => void
  // deepNote: the deep floor for an outage changed in the draft.
  deepNote?: string
  // loadNote: the planned load changed since the page read it.
  loadNote?: string
}) {
  const cfg = working.cfg
  return (
    <section className="d-review" aria-label="Підтвердження чернетки">
      <div className="d-row" style={{ justifyContent: 'space-between' }}>
        <h3>Перевірте чернетку</h3>
        <button type="button" className="d-quiet" onClick={onClose} aria-label="Закрити чернетку">
          ✕
        </button>
      </div>
      <div className="d-review-list">
        {review.loads.map((g) => (
          <div className="d-review-item" key={'l' + g.start}>
            <strong>
              {timeLabel(clock, g.start)}–{timeLabel(clock, g.end)}
            </strong>
            <span>{g.text}</span>
          </div>
        ))}
        {review.commands.map((g) => (
          <div className="d-review-item" key={'c' + g.start}>
            <strong>
              {timeLabel(clock, g.start)}–{timeLabel(clock, g.end)}
            </strong>
            <span>{g.text}</span>
          </div>
        ))}
        {loadNote && (
          <div className="d-review-item">
            <strong>Споживання</strong>
            <span>{loadNote}</span>
          </div>
        )}
        {deepNote && (
          <div className="d-review-item">
            <strong>Відключення</strong>
            <span>{deepNote}</span>
          </div>
        )}
        {review.cfgChanged && (
          <div className="d-review-item">
            <strong>Для всієї чернетки</strong>
            <span>{cfgSummary(cfg)}</span>
          </div>
        )}
      </div>
      <div className="d-review-checks">
        {pendingFields && (
          <div className="d-warning" role="alert">
            <strong>У полях команди лишилась дія, якої немає в чернетці:</strong> {pendingFields}. «Підтвердити» застосує чернетку без неї.
            <div className="d-issue-edit">
              <button type="button" onClick={onStageFields}>
                Додати у чернетку
              </button>
            </div>
          </div>
        )}
        {result && result.known_hours < FUTURE_HOURS && (
          <p className="d-small">
            {unknownForecastText(clock, result, working, hours)} Команди можна зберегти; досяжність у цих годинах ще не оцінена.
          </p>
        )}
        {blockers.length > 0 && (
          <div className="d-warning">
            <strong>Перед застосуванням виправте позначені інтервали.</strong>
            {blockers.map((x) => (
              <div className="d-issue-edit" key={x.hour + x.text}>
                <span>
                  {timeLabel(clock, x.hour)}–{timeLabel(clock, x.hour + 1)}: {x.text}
                </span>
                <button type="button" onClick={() => onEditIssue(x.hour)}>
                  Редагувати {timeLabel(clock, x.hour)}–{timeLabel(clock, x.hour + 1)}
                </button>
              </div>
            ))}
          </div>
        )}
        {warnings.length > 0 && (
          <div className="d-warning" role="status" aria-label="Попередження">
            <strong>Попередження — план можна застосувати.</strong>
            {warnings.map((x) => (
              <div className="d-issue-edit" key={x.hour + x.text}>
                <span>{issueLine(clock, x)}</span>
                {x.kind === 'load_estimate' && onEnterLoad && (
                  <button type="button" onClick={() => onEnterLoad(x.hour)}>
                    Ввести споживання
                  </button>
                )}
              </div>
            ))}
          </div>
        )}
        {confirmIssues && (
          <div className="d-warning" style={{ whiteSpace: 'pre-line' }}>
            {confirmIssues}
          </div>
        )}
      </div>
      {writeMode === 'writing' && (
        <div className="d-warning" role="alert">
          <strong>Запис у SmartLogger увімкнено.</strong> Після підтвердження контролер виконає цей план на обладнанні: батарея заряджатиметься
          й розряджатиметься за ним.
        </div>
      )}
      <div className="d-review-foot">
        {writeMode !== 'writing' && <span className="d-small">{CONFIRM_NOTES[writeMode]}</span>}
        {onConfirmCurrent && (
          <button type="button" onClick={onConfirmCurrent}>
            Застосувати лише поточну годину
          </button>
        )}
        <button type="button" className="d-primary" disabled={!canConfirm} onClick={onConfirm}>
          {confirmBusy ? 'Підтвердження…' : stale ? 'Розрахунок…' : 'Підтвердити'}
        </button>
      </div>
    </section>
  )
}
