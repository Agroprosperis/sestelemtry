import { useCallback, useEffect, useState } from 'react'
import '../alerts/alerts.css'
import { formatOrganizationLabel } from '../dashboard/config'
import { useOrganizationParam } from '../dashboard/hooks/useOrganizationParam'
import { formatMoment } from '../outages/outageText'
import { ModeTopBar } from '../shell/ModeTopBar'
import './crm.css'
import {
  fetchCrmSettings,
  previewCrmDay,
  saveCrmSettings,
  sendCrmDay,
  type CrmPreview,
  type CrmReport,
  type CrmSettings,
  type CrmSettingsState,
} from './crmClient'
import { eventLine, formatDay, parseEvents, reportLine, signalText, statusText, yesterday } from './crmText'

type DayState =
  | { status: 'running'; what: 'preview' | 'send' }
  | { status: 'preview'; result: CrmPreview }
  | { status: 'sent'; result: CrmReport }
  | { status: 'error'; message: string }
  | null

const errorText = (e: unknown, fallback: string) => (e instanceof Error && e.message ? e.message : fallback)

function settingsOf(s: CrmSettings): CrmSettings {
  return { enabled: s.enabled, url: s.url, origin: s.origin ?? '' }
}

function sameSettings(a: CrmSettings, b: CrmSettings): boolean {
  return a.enabled === b.enabled && a.url.trim() === b.url.trim() && a.origin.trim() === b.origin.trim()
}

function bodyJSON(body: unknown): string {
  return JSON.stringify(body, null, 2)
}

// CrmSettingsPage is where an administrator of every organization
// switches the daily outage reports to the CRM on and says where they go.
// Each site reports once a day when the oblenergo's voltage left and came
// back on its incomers (the mains breakers where no mask is set);
// the ЄДРПОУ and the sender id are on the station passports. A day can be
// previewed and posted here by hand, also before the reports are on.
export function CrmSettingsPage() {
  const { organizationID, options, change } = useOrganizationParam('service')
  const [stored, setStored] = useState<CrmSettingsState | null>(null)
  const [form, setForm] = useState<CrmSettings | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState(false)

  const [site, setSite] = useState('')
  const [date, setDate] = useState(() => yesterday())
  const [day, setDay] = useState<DayState>(null)

  const apply = useCallback((state: CrmSettingsState) => {
    setStored(state)
    setForm(settingsOf(state))
    setSite((current) => current || state.sites.find((s) => s.ready)?.organization_id || state.sites[0]?.organization_id || '')
  }, [])

  const reload = useCallback(
    (signal?: AbortSignal) =>
      fetchCrmSettings(signal)
        .then(apply)
        .catch((e: unknown) => {
          if (e instanceof DOMException && e.name === 'AbortError') return
          setError(errorText(e, 'Не вдалося завантажити налаштування'))
        }),
    [apply],
  )

  useEffect(() => {
    const ac = new AbortController()
    void reload(ac.signal)
    return () => ac.abort()
  }, [reload])

  const update = (patch: Partial<CrmSettings>) => {
    setForm((f) => (f ? { ...f, ...patch } : f))
    setSaved(false)
  }

  const dirty = !!stored && !!form && !sameSettings(form, settingsOf(stored))

  const save = async () => {
    if (!form) return
    setSaving(true)
    setError(null)
    try {
      apply(await saveCrmSettings({ enabled: form.enabled, url: form.url.trim(), origin: form.origin.trim() }))
      setSaved(true)
    } catch (e: unknown) {
      setError(errorText(e, 'Не вдалося зберегти налаштування'))
    } finally {
      setSaving(false)
    }
  }

  const preview = async () => {
    setDay({ status: 'running', what: 'preview' })
    try {
      setDay({ status: 'preview', result: await previewCrmDay(site, date) })
    } catch (e: unknown) {
      setDay({ status: 'error', message: errorText(e, 'Не вдалося порахувати звіт') })
    }
  }

  const send = async () => {
    setDay({ status: 'running', what: 'send' })
    try {
      const result = await sendCrmDay(site, date)
      setDay({ status: 'sent', result })
      void reload()
    } catch (e: unknown) {
      setDay({ status: 'error', message: errorText(e, 'Не вдалося надіслати звіт') })
    }
  }

  const sync = stored?.sync
  const picked = stored?.sites.find((s) => s.organization_id === site)
  const dayRunning = day?.status === 'running'

  return (
    <main className="alerts-page">
      <ModeTopBar
        mode="none"
        organizationID={organizationID}
        options={options}
        onOrganizationChange={change}
        title="Звіти відключень у CRM"
      />

      <p className="alerts-subtitle">
        Раз на добу кожен елеватор повідомляє CRM, коли зникала й поверталась напруга обленерго на вводах (реле РН
        контролера Encombi; де біти РН не задані в паспорті — за вводовими автоматами). Звіт іде за закриту добу за київським часом, час подій — UTC. ЄДРПОУ і
        ідентифікатор відправника задаються в паспорті кожної станції. Налаштування спільні для всіх обʼєктів і діють
        одразу після збереження.
      </p>

      {error ? <div className="alerts-banner alerts-banner-error">{error}</div> : null}
      {!form && !error ? <p className="alerts-muted">Завантаження…</p> : null}

      {form && stored ? (
        <>
          <section className="alerts-card">
            <span className="alerts-card-accent" />
            <div className="alerts-card-head">
              <h2 className="alerts-section-title">Надсилання</h2>
              <label className="alerts-switch">
                <input type="checkbox" checked={form.enabled} onChange={(e) => update({ enabled: e.target.checked })} />
                <span>Надсилати щодобові звіти в CRM</span>
              </label>
            </div>
            <div className="alerts-grid">
              <label className="alerts-field alerts-field-wide">
                <span>Адреса CRM</span>
                <input
                  className="alerts-input"
                  value={form.url}
                  placeholder={stored.default_url}
                  onChange={(e) => update({ url: e.target.value })}
                />
              </label>
              <label className="alerts-field alerts-field-wide">
                <span>Origin</span>
                <input
                  className="alerts-input"
                  value={form.origin}
                  placeholder="https://…"
                  onChange={(e) => update({ origin: e.target.value })}
                />
              </label>
            </div>
            <p className="alerts-section-sub">
              Порожня адреса — робоча CRM Agroprosperis. Вхід без авторизації, лише з мережі групи.
            </p>
            <p className="alerts-section-sub">
              Origin — заголовок, який шлюз CRM вимагає з кожним запитом: без нього відповідає «Origin cannot be null»,
              з незнайомим — «Invalid CORS request». Значення дає CRM; порожнє поле — заголовок не надсилається.
            </p>
            {sync && !sync.enabled ? <p className="alerts-section-sub">Надсилання вимкнено.</p> : null}
            {sync?.enabled && sync.last_error ? (
              <p className="alerts-section-sub">
                Остання спроба {formatMoment(sync.last_attempt)}: {sync.last_error}
              </p>
            ) : null}
            {sync?.enabled && !sync.last_error && formatMoment(sync.last_success) ? (
              <p className="alerts-section-sub">Остання перевірка: {formatMoment(sync.last_success)}.</p>
            ) : null}
          </section>

          <div className="alerts-actions">
            {dirty ? <span className="alerts-dirty-note">Є незбережені зміни.</span> : null}
            <button type="button" className="alerts-save" disabled={saving || !dirty} onClick={() => void save()}>
              {saving ? 'Збереження…' : 'Зберегти'}
            </button>
            {!dirty && saved ? <span className="alerts-saved-note">Збережено</span> : null}
          </div>

          <section className="alerts-card">
            <span className="alerts-card-accent alerts-card-accent-violet" />
            <div className="alerts-card-head">
              <h2 className="alerts-section-title">Обʼєкти</h2>
              <button type="button" className="alerts-secondary" onClick={() => void reload()}>
                Оновити
              </button>
            </div>
            <div className="alerts-table-scroll">
              <table className="alerts-orgs crm-sites">
                <thead>
                  <tr>
                    <th>Обʼєкт</th>
                    <th>ЄДРПОУ</th>
                    <th>Відправник</th>
                    <th>Остання доба</th>
                  </tr>
                </thead>
                <tbody>
                  {stored.sites.map((s) => (
                    <tr key={s.organization_id}>
                      <td className="crm-site">
                        <span className="alerts-org-name">{formatOrganizationLabel(s.organization_id)}</span>
                        <span className="alerts-org-id">{s.organization_id}</span>
                      </td>
                      <td className="crm-code">{s.edrpou || '—'}</td>
                      <td className="crm-code">{s.sender_id || '—'}</td>
                      <td className="crm-last">
                        {!s.ready ? (
                          <span className="alerts-muted">не надсилається: немає ЄДРПОУ або відправника</span>
                        ) : s.last ? (
                          reportLine(s.last)
                        ) : (
                          <span className="alerts-muted">ще не було</span>
                        )}
                      </td>
                    </tr>
                  ))}
                  {stored.sites.length === 0 ? (
                    <tr>
                      <td colSpan={4}>
                        <span className="alerts-muted">Жодного паспорта ще немає.</span>
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
            <p className="alerts-section-sub">
              Кожну годину перевіряються закриті доби за останні 7 днів. Доба, яку CRM уже прийняла чи відхилила в
              тому самому вигляді, вдруге не надсилається; невдалу спробу повторюють.
            </p>
          </section>

          <section className="alerts-card">
            <span className="alerts-card-accent" />
            <div className="alerts-card-head">
              <h2 className="alerts-section-title">Доба вручну</h2>
            </div>
            <div className="alerts-grid crm-day">
              <label className="alerts-field">
                <span>Обʼєкт</span>
                <select className="alerts-input" value={site} onChange={(e) => setSite(e.target.value)}>
                  {stored.sites.map((s) => (
                    <option key={s.organization_id} value={s.organization_id}>
                      {formatOrganizationLabel(s.organization_id)} ({s.organization_id})
                    </option>
                  ))}
                </select>
              </label>
              <label className="alerts-field">
                <span>Доба (за київським часом)</span>
                <input
                  className="alerts-input"
                  type="date"
                  value={date}
                  max={yesterday()}
                  onChange={(e) => setDate(e.target.value)}
                />
              </label>
            </div>
            <div className="alerts-actions">
              <button
                type="button"
                className="alerts-secondary"
                disabled={dayRunning || !site || !date}
                title="Порахувати звіт за добу й показати тіло запиту, нічого не надсилаючи"
                onClick={() => void preview()}
              >
                {day?.status === 'running' && day.what === 'preview' ? 'Рахуємо…' : 'Переглянути тіло'}
              </button>
              <button
                type="button"
                className="alerts-save"
                disabled={dayRunning || !site || !date || !picked?.ready}
                title={
                  picked?.ready
                    ? 'Надіслати добу в CRM зараз, навіть якщо таке тіло вже приймали'
                    : 'У паспорті обʼєкта немає ЄДРПОУ або ідентифікатора відправника'
                }
                onClick={() => void send()}
              >
                {day?.status === 'running' && day.what === 'send' ? 'Надсилаємо…' : 'Надіслати за дату'}
              </button>
            </div>

            {day?.status === 'error' ? <div className="alerts-banner alerts-banner-error">{day.message}</div> : null}
            {day?.status === 'preview' ? <PreviewView result={day.result} /> : null}
            {day?.status === 'sent' ? <SentView result={day.result} /> : null}
          </section>

          <p className="alerts-hint">
            <strong>Що вважається відключенням.</strong> Мережі немає, коли напруги обленерго немає на жодному вводі
            (без бітів РН у паспорті — коли всі вводові автомати розімкнені); новий стан має протриматись 30 с. Пауза в телеметрії понад 2 хв відключенням не є. Доба без жодного
            виміру не надсилається: порожній перелік означав би «відключень не було».
          </p>
        </>
      ) : null}
    </main>
  )
}

function PreviewView({ result }: { result: CrmPreview }) {
  if (!result.has_data) {
    return (
      <div className="alerts-banner alerts-banner-info">
        За {formatDay(result.date)} немає жодного виміру мережі, звіт не надсилається.
      </div>
    )
  }
  const events = parseEvents(result.body)
  return (
    <div className="alerts-banner alerts-banner-info">
      <div>
        {formatDay(result.date)}: подій {result.event_count}, покриття {String(result.coverage_pct).replace('.', ',')} %
        {events.length > 0 ? ` — ${eventLine(events)}` : ''}.
      </div>
      <div>Події — {signalText(result.signal)}.</div>
      {!result.ready ? <div>У паспорті обʼєкта бракує ЄДРПОУ або відправника: цей звіт не піде.</div> : null}
      {result.existing ? <div>У журналі: {reportLine(result.existing)}.</div> : null}
      <pre aria-label="Тіло запиту">{bodyJSON(result.body)}</pre>
    </div>
  )
}

function SentView({ result }: { result: CrmReport }) {
  const ok = result.status === 'sent'
  const neutral = result.status === 'no_data'
  const cls = ok ? 'alerts-banner-ok' : neutral ? 'alerts-banner-info' : 'alerts-banner-error'
  return (
    <div className={`alerts-banner ${cls}`}>
      <div>
        {reportLine(result)}
        {result.http_status ? ` (HTTP ${result.http_status})` : ''}
      </div>
      {neutral ? <div>За цю добу немає жодного виміру, нічого не надіслано.</div> : null}
      {result.body ? <pre aria-label="Надіслане тіло">{bodyJSON(result.body)}</pre> : null}
      <div className="alerts-muted">Стан у журналі: {statusText(result.status)}.</div>
    </div>
  )
}
