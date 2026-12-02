// JournalTab — the «Журнал» tab: published manifest versions with
// delivery status plus the edge event feed (manifest applied/rejected,
// poll failures, overrides…) — the shadow-phase command audit.

import { useEffect, useState } from 'react'
import { fetchManifestJournal, forensicsURL, type EdgeSiteStatus, type ManifestJournal as Journal } from './controlClient'
import { ManifestJournal } from './ManifestJournal'

type Props = {
  site: string
  status: EdgeSiteStatus | null
  // manifests shows the published versions too; the desk operator
  // (control.monitor only) gets the edge events alone.
  manifests?: boolean
}

// Human labels for edge event codes (incl. the diagnostics-spec ones:
// SL_ALARM, INVERTER_FAULT/RECOVERED).
const EVENT_CODE_LABELS: Record<string, string> = {
  SL_POLL_FAIL: 'збій опитування SmartLogger',
  SL_POLL_RECOVERED: 'опитування SL відновлено',
  UPLINK_OFFLINE: 'uplink недоступний',
  UPLINK_BACKLOG: 'черга uplink росте',
  SHADOW_ANOMALY: 'аномалія shadow-двигуна',
  DISPATCH_DEGRADED: 'команду обрізано лімітами',
  MANIFEST_APPLIED: 'manifest застосовано',
  MANIFEST_EXPIRED: 'manifest прострочено',
  MANIFEST_REJECTED: 'manifest відхилено',
  OVERRIDE_SET: 'локальний override увімкнено',
  OVERRIDE_CLEARED: 'локальний override знято',
  SL_ALARM: 'аварія SmartLogger (50000…50007)',
  SL_ALARM_WORDS_FALLBACK: 'логер відмовив 50006/50007 — читаємо 6 слів',
  METER_READ_DISABLED: 'лічильник не віддає регістри — опитування вимкнено',
  INVERTER_FAULT: 'аварія / втрата інвертора',
  INVERTER_RECOVERED: 'інвертор відновився',
  PV_BELOW_FORECAST: 'СЕС дає значно менше прогнозу',
  PV_BELOW_FORECAST_CLEARED: 'СЕС знову дає за прогнозом',
  ISLAND_START: '«Пуск острова»',
  ISLAND_STEP: 'крок входу в острів',
  ISLAND_START_FAILED: 'острів не зібрано',
  ISLAND_UP: 'острів зібрано',
  ISLAND_EXIT: 'вихід з острова',
  ISLAND_DONE: 'острів завершено',
  ISLAND_ALARM: 'тривога в острові',
  ISLAND_SOC_WARN: 'заряд в острові: попередження',
  ISLAND_SOC_LOW: 'заряд в острові: зупинка',
  DEEP_DISCHARGE_ALLOWED: 'розряд до 10 % дозволено',
  DEEP_DISCHARGE_CANCELLED: 'дозвіл на розряд до 10 % знято',
  DEEP_DISCHARGE_PLAN: 'дозвіл на розряд у плані',
  ESS_STOP_SWITCH_OFF: 'перемикач в OFF: УЗЕ зупинена',
}

function fmtTime(iso: string): string {
  return new Intl.DateTimeFormat('uk-UA', {
    day: '2-digit',
    month: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }).format(new Date(iso))
}

// localMinute is a Date as the «datetime-local» field writes it.
function localMinute(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}

const FORENSICS_MAX_MS = 24 * 3600_000

// ForensicsExport is §9.1's export: one file of the site's readings,
// decisions and events, second by second, for the interval picked.
export function ForensicsExport({ site }: { site: string }) {
  const [range, setRange] = useState(() => {
    const now = new Date()
    return { from: localMinute(new Date(now.getTime() - 10 * 60_000)), to: localMinute(now) }
  })
  const from = new Date(range.from)
  const to = new Date(range.to)
  const span = to.getTime() - from.getTime()
  const invalid =
    !Number.isFinite(span) || span <= 0 ? 'Кінець має бути пізніше за початок.' : span > FORENSICS_MAX_MS ? 'Не довше 24 годин.' : ''
  return (
    <section className="ctl-card">
      <h2>Вивантаження для розбору</h2>
      <p className="ctl-card-sub">
        Заміри, рішення й події IoT2050 посекундно, одним файлом JSON Lines, до 24 годин. Час місцевий; перший рядок каже, до
        якого часу хмара вже має дані.
      </p>
      <div className="ctl-forensics">
        <label>
          З
          <input type="datetime-local" value={range.from} onChange={(e) => setRange({ ...range, from: e.target.value })} />
        </label>
        <label>
          До
          <input type="datetime-local" value={range.to} onChange={(e) => setRange({ ...range, to: e.target.value })} />
        </label>
        {invalid ? (
          <span className="ctl-placeholder" role="alert">
            {invalid}
          </span>
        ) : (
          <a className="ctl-btn primary" href={forensicsURL(site, range.from, range.to)} download>
            Вивантажити
          </a>
        )}
      </div>
    </section>
  )
}

export function JournalTab({ site, status, manifests = true }: Props) {
  const [journal, setJournal] = useState<{ data: Journal; at: number } | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!manifests) return
    let cancelled = false
    const load = () =>
      fetchManifestJournal(site)
        .then((j) => !cancelled && setJournal({ data: j, at: Date.now() }))
        .catch((e) => !cancelled && setError(String(e)))
    void load()
    const id = window.setInterval(load, 30_000)
    return () => {
      cancelled = true
      window.clearInterval(id)
    }
  }, [site, manifests])

  const events = status?.events ?? []

  return (
    <div style={{ display: 'grid', gap: 20 }}>
      {manifests && error && <div className="ctl-notice err">{error}</div>}
      {manifests && journal && <ManifestJournal journal={journal.data} fetchedAt={journal.at} />}

      <ForensicsExport site={site} />

      <section className="ctl-card">
        <h2>Події edge-пристрою</h2>
        <p className="ctl-card-sub">
          Аудит: застосування manifest, збої опитування SmartLogger, аномалії shadow-двигуна,
          локальні перекриття з консолі пристрою.
        </p>
        {events.length === 0 ? (
          <div className="ctl-placeholder">Подій ще немає.</div>
        ) : (
          <div className="ctl-table-scroll">
            <table className="ctl-events-table">
              <thead>
                <tr>
                  <th>Час</th>
                  <th>Рівень</th>
                  <th>Код</th>
                  <th>Повідомлення</th>
                </tr>
              </thead>
              <tbody>
                {events.map((e, i) => (
                  <tr key={`${e.time}-${i}`}>
                    <td>{fmtTime(e.time)}</td>
                    <td>
                      <span className={'ctl-sev ' + e.severity}>{e.severity}</span>
                    </td>
                    <td className="mono">
                      {e.code}
                      {EVENT_CODE_LABELS[e.code] && (
                        <div className="ctl-event-code-label">{EVENT_CODE_LABELS[e.code]}</div>
                      )}
                    </td>
                    <td>{e.message}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  )
}
