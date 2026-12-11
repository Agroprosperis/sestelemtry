import { useEffect, useState } from 'react'
import { formatMoment } from '../outages/outageText'
import { fetchCrmSite, MAX_SENDER_ID, MAX_VOLTAGE_MASK, saveCrmSite, type CrmSite } from './crmClient'
import { maskText, reportLine, signalText } from './crmText'
import './crm.css'

type Props = {
  organizationID: string
  // canEdit is the station's admin (service); without it the block only
  // shows how the reports go.
  canEdit: boolean
}

const errorText = (e: unknown) => (e instanceof Error && e.message ? e.message : String(e))

// Form is the block's fields as typed; the mask is hex, empty = 0.
type Form = { edrpou: string; sender_id: string; mask: string }

function formOf(s: CrmSite): Form {
  return { edrpou: s.edrpou, sender_id: s.sender_id, mask: s.grid_voltage_mask ? maskText(s.grid_voltage_mask) : '' }
}

// maskOf reads «0xC0», «C0» or empty; NaN when it is not a mask.
function maskOf(raw: string): number {
  const v = raw.trim().replace(/^0x/i, '')
  if (v === '') return 0
  if (!/^[0-9a-f]+$/i.test(v)) return NaN
  const n = parseInt(v, 16)
  return n <= MAX_VOLTAGE_MASK ? n : NaN
}

function sameForm(a: Form, b: Form): boolean {
  return a.edrpou.trim() === b.edrpou.trim() && a.sender_id.trim() === b.sender_id.trim() && maskOf(a.mask) === maskOf(b.mask)
}

const validEDRPOU = (v: string) => v === '' || (/^\d+$/.test(v) && (v.length === 8 || v.length === 10))

// CrmSiteSection is the «Звіти відключень у CRM» block of the station
// passport: the legal entity (ЄДРПОУ) and the sender id the site's daily
// outage report goes under, and how the latest days went. The parent keys
// it by station.
export function CrmSiteSection({ organizationID, canEdit }: Props) {
  const [site, setSite] = useState<CrmSite | null>(null)
  const [form, setForm] = useState<Form | null>(null)
  const [loadError, setLoadError] = useState('')
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    const ac = new AbortController()
    fetchCrmSite(organizationID, ac.signal)
      .then((s) => {
        setSite(s)
        setForm(formOf(s))
      })
      .catch((e: unknown) => {
        if (ac.signal.aborted) return
        setLoadError(errorText(e))
      })
    return () => ac.abort()
  }, [organizationID])

  if (loadError) {
    return (
      <section className="station-section pvplan">
        <h2>Звіти відключень у CRM</h2>
        <div className="station-error" role="alert">
          Не вдалося завантажити дані для CRM: {loadError}
        </div>
      </section>
    )
  }
  if (!site || !form) {
    return (
      <section className="station-section pvplan">
        <h2>Звіти відключень у CRM</h2>
        <div className="station-loading">Завантаження…</div>
      </section>
    )
  }

  const edrpou = form.edrpou.trim()
  const sender = form.sender_id.trim()
  const edrpouBad = !validEDRPOU(edrpou)
  const senderBad = [...sender].length > MAX_SENDER_ID
  const mask = maskOf(form.mask)
  const maskBad = Number.isNaN(mask)
  const dirty = !sameForm(form, formOf(site))
  const last = site.recent[0]

  const update = (patch: Partial<Form>) => {
    setForm((f) => (f ? { ...f, ...patch } : f))
    setNotice('')
    setError('')
  }

  const save = async () => {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const next = await saveCrmSite(organizationID, { edrpou, sender_id: sender, grid_voltage_mask: mask })
      setSite(next)
      setForm(formOf(next))
      setNotice('Збережено. Звіти за закриті доби перевірить найближчий прохід.')
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="station-section pvplan">
      <h2>Звіти відключень у CRM</h2>
      <p className="pvplan-lead">
        Раз на добу станція повідомляє CRM групи, коли зникала й поверталась мережа. ЄДРПОУ — юридична особа, за яку йде
        звіт; ідентифікатор відправника — будь-який рядок до {MAX_SENDER_ID} символів, за яким у CRM видно автора даних.
      </p>
      <p className="pvplan-hint">
        Події рахуються {signalText(site.signal)}
        {site.grid_voltage_mask ? ` (біти ${maskText(site.grid_voltage_mask)} входів Encombi)` : ''}.
      </p>

      {!site.ready ? (
        <p className="pvplan-status">Звіт не надсилається: заповніть ЄДРПОУ і ідентифікатор відправника.</p>
      ) : !site.enabled ? (
        <p className="pvplan-status">
          Надсилання в CRM вимкнено для всієї системи. Вмикає адміністратор усіх обʼєктів на сторінці «Звіти відключень у
          CRM».
        </p>
      ) : last ? (
        <p className={`pvplan-status${last.status === 'failed' || last.status === 'rejected' ? ' err' : ''}`}>
          Остання доба: {reportLine(last)}.
          {last.sent_at ? ` Прийнято ${formatMoment(last.sent_at)}.` : ''}
        </p>
      ) : (
        <p className="pvplan-status">Звітів ще не було: перший піде за найближчу закриту добу.</p>
      )}

      {canEdit ? (
        <>
          <div className="pvplan-grid">
            <label className="pvplan-field">
              ЄДРПОУ
              <input
                value={form.edrpou}
                inputMode="numeric"
                maxLength={10}
                placeholder="8 цифр"
                autoComplete="off"
                disabled={busy}
                onChange={(e) => update({ edrpou: e.target.value })}
              />
            </label>
            <label className="pvplan-field">
              Ідентифікатор відправника
              <input
                value={form.sender_id}
                placeholder="sestelemetry-…"
                autoComplete="off"
                disabled={busy}
                onChange={(e) => update({ sender_id: e.target.value })}
              />
            </label>
            <label className="pvplan-field">
              Біти напруги вводів (encombi_di_bits), hex
              <input
                value={form.mask}
                placeholder="порожньо — за вимикачами"
                autoComplete="off"
                disabled={busy}
                onChange={(e) => update({ mask: e.target.value })}
              />
            </label>
          </div>
          <div className="pvplan-actions">
            <button
              type="button"
              className="pvplan-btn primary"
              disabled={busy || !dirty || edrpouBad || senderBad || maskBad}
              onClick={() => void save()}
            >
              {busy ? 'Збереження…' : 'Зберегти'}
            </button>
            {dirty ? (
              <button
                type="button"
                className="pvplan-btn"
                disabled={busy}
                onClick={() => {
                  setForm(formOf(site))
                  setNotice('')
                  setError('')
                }}
              >
                Скасувати зміни
              </button>
            ) : null}
          </div>
          {edrpouBad ? <p className="pvplan-notice err">ЄДРПОУ — 8 цифр (для ФОП — 10).</p> : null}
          {senderBad ? (
            <p className="pvplan-notice err">Ідентифікатор відправника — не довше {MAX_SENDER_ID} символів.</p>
          ) : null}
          {maskBad ? (
            <p className="pvplan-notice err">Біти напруги — шістнадцяткове число до 0xFFFF, напр. 0xC0 (РН1 і РН2).</p>
          ) : null}
        </>
      ) : (
        <p className="pvplan-hint">
          ЄДРПОУ: {site.edrpou || '—'}. Відправник: {site.sender_id || '—'}. Змінити їх може адміністратор елеватора.
        </p>
      )}

      {site.recent.length > 0 ? (
        <>
          <p className="pvplan-hint">Останні доби:</p>
          <ul className="crm-recent">
            {site.recent.map((r) => (
              <li key={r.date} className={r.status === 'failed' || r.status === 'rejected' ? 'err' : ''}>
                {reportLine(r)}
              </li>
            ))}
          </ul>
        </>
      ) : null}

      {notice ? <p className="pvplan-notice">{notice}</p> : null}
      {error ? (
        <p className="pvplan-notice err" role="alert">
          {error}
        </p>
      ) : null}
    </section>
  )
}
