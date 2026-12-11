// SettingsTab — the «Обмеження» tab: per-site SOC policy, power and
// grid limits (GET/PUT /api/v1/edge/settings). Saved values feed the
// desk LP and every next manifest; «Опублікувати» pushes them to the
// edge immediately instead of waiting for the 15-minute cycle.

import { useEffect, useState } from 'react'
import {
  exportCeilingKw,
  fetchEdgeSettings,
  publishAutoManifest,
  saveEdgeSettings,
  type EdgeSiteSettings,
  type ExportRegime,
} from './controlClient'

type Props = {
  site: string
  // canEdit is technical.write on the site; without it the limits are
  // shown read-only.
  canEdit?: boolean
  onChanged: () => void
  // initialHoldMin: «Утримання після пуску УЗЕ» the IoT2050 reports — set
  // on its local console, shown here only (offgrid, 09.12.2026 п.5).
  initialHoldMin?: number
}

type FieldKey = Exclude<keyof EdgeSiteSettings, 'export_regime' | 'outage_reserve_apply' | 'offgrid_auto' | 'pv_cleaned_at' | 'planner_auto_charge_mode'>

// active_consumer_export_power_cap.md: which paragraph applies is a
// per-site legal choice; until it is made no export limit exists.
const EXPORT_REGIMES: { value: ExportRegime; label: string }[] = [
  { value: '', label: 'Не задано — експорт вимкнено' },
  { value: 'self_production', label: 'Самовиробництво — 50 % договірної потужності' },
  { value: 'storage', label: 'УЗЕ не за самовиробництвом — 100 % договірної потужності' },
]

const FIELDS: { key: FieldKey; label: string; hint: string }[] = [
  { key: 'soc_target_pct', label: 'Цільовий SOC, %', hint: 'верхня межа економічного циклу (SocMax)' },
  { key: 'soc_reserve_pct', label: 'Резерв SOC за замовчуванням, %', hint: 'стартове значення для чернетки пульта; діючий резерв задає пульт' },
  { key: 'auto_charge_max_kw', label: 'Заряд макс., кВт', hint: 'ліміт заряду в AUTO' },
  { key: 'auto_discharge_max_kw', label: 'Розряд макс., кВт', hint: 'ліміт розряду в AUTO' },
  { key: 'grid_import_kw', label: 'Ліміт імпорту, кВт', hint: 'договірна межа з мережі' },
  { key: 'grid_target_kw', label: 'Цільовий імпорт, кВт', hint: 'бажаний рівень споживання з мережі' },
  { key: 'pv_rated_kw', label: 'СЕС номінал, кВт', hint: 'для прогнозу генерації (fallback)' },
  { key: 'island_charge_max_kw', label: 'Заряд (острів), кВт', hint: 'резерв на автономний режим' },
  { key: 'island_discharge_max_kw', label: 'Розряд (острів), кВт', hint: 'резерв на автономний режим' },
  { key: 'export_pcc_kw', label: 'Технічний ліміт експорту PCC, кВт', hint: 'межа точки приєднання; порожньо — немає' },
]

// Work without the grid (ems_offgrid_advice.md §12); empty = the spec's value.
const OFFGRID_FIELDS: { key: FieldKey; label: string; hint: string }[] = [
  { key: 'island_soc_floor_pct', label: 'Нижня межа заряду без мережі, %', hint: 'типово 20' },
  { key: 'outage_reserve_max_pct', label: 'Верхня межа запасу, %', hint: 'типово 90' },
  { key: 'outage_error_margin_pct', label: 'Запас на помилку плану, %', hint: 'типово 20' },
  { key: 'generator_switch_soc_pct', label: 'Заряд для переходу на генератор, %', hint: 'типово 30' },
  { key: 'generator_min_kw', label: 'Мінімум генератора, кВт', hint: 'типово 220 (30 %)' },
  { key: 'generator_target_kw', label: 'Ціль генератора, кВт', hint: 'типово 480 (60–70 %)' },
  { key: 'generator_rated_kw', label: 'Номінал генератора, кВт', hint: 'типово 734' },
  { key: 'island_power_max_kw', label: 'Потужність УЗЕ в острові, кВт', hint: 'типово 576 (2/3 номіналу)' },
  { key: 'incomers', label: 'Кількість вводів', hint: '1 або 2; порожньо — за входами Encombi' },
  { key: 'extra_stop_threshold_uah', label: 'Поріг вигоди зайвої зупинки, грн', hint: 'типово 1 000' },
  // ems_planner_offgrid.md §2.7.
  { key: 'pv_outage_lookback_days', label: 'Сонце без мережі: днів факту', hint: 'типово 3: найбільше за ці дні в ту саму годину' },
  { key: 'pv_outage_no_fact_share', label: 'Сонце без днів факту, частка прогнозу', hint: 'від 0 до 1, типово 0,5' },
  { key: 'pv_after_cleaning_share', label: 'Сонце після очищення панелей, частка прогнозу', hint: 'від 0 до 1, типово 0,7' },
]

// Rule 2 of AUTO's outage rules (ems_planner_offgrid.md §2.10), on with
// «Без мережі»; empty = the spec's value. The reserve and the target are
// the plan's own now, in «Обмеження на всі години плану»
// (ems_plan_block_client.md §12 п.9).
const AUTO_FIELDS: { key: FieldKey; label: string; hint: string }[] = [
  { key: 'offgrid_auto_wait_cheaper_max_h', label: 'Чекати дешевшої години, год', hint: 'типово 2: заряд понад резерв чекає не довше' },
  { key: 'offgrid_auto_wait_cheaper_min_gain_pct', label: 'Дешевша щонайменше на, %', hint: 'типово 10' },
  // Rule 3 and the target zone (§2.10, 09–10.12.2026).
  { key: 'planner_outage_extend_hours', label: 'Подовження графіка, год', hint: 'типово 0: до кожного відключення — ще стільки годин зі споживанням останньої, без сонця' },
  { key: 'planner_target_deadband_pct', label: 'Зона цілі, %', hint: 'типово 2: коли до цілі бракує менше, дозаряду немає; 0 — без зони' },
]

// The PCC regulator of «Покривати споживання» and «Сонце»
// (ems_mvp_edge_shadow_spec.md §5.4.1); empty = the default.
const PCC_FIELDS: { key: FieldKey; label: string; hint: string; min: number; max: number }[] = [
  { key: 'pcc_target_kw', label: 'Ціль імпорту, кВт', hint: 'від 0 до 50; типово 3, де експорт дозволено, інакше 10', min: 0, max: 50 },
  { key: 'pcc_deadband_kw', label: 'Зона спокою, ± кВт', hint: 'від 3 до 50; типово 5, де експорт дозволено, інакше 10', min: 3, max: 50 },
  { key: 'pcc_window_s', label: 'Вікно усереднення, с', hint: 'до 60; типово 3', min: 0, max: 60 },
  { key: 'pcc_settle_s', label: 'Пауза після кроку, с', hint: 'до 60; типово з конфігу IoT2050', min: 0, max: 60 },
  { key: 'pcc_gain', label: 'Підсилення кроку', hint: 'від 0 до 1; типово з конфігу IoT2050', min: 0, max: 1 },
  { key: 'pcc_jump_kw', label: 'Поріг стрибка, кВт', hint: 'відхилення, яке виправляється одразу цілком', min: 0, max: 500 },
  { key: 'pcc_export_fast_kw', label: 'Швидке зняття експорту, кВт', hint: 'експорт понад це двічі поспіль знімається одразу', min: 0, max: 500 },
]

// The target 0 is a value, not «не задано»; so is the zone 0.
const ZERO_IS_VALUE = new Set<FieldKey>(['pcc_target_kw', 'planner_target_deadband_pct'])

const ALL_FIELDS = [...FIELDS, ...OFFGRID_FIELDS, ...AUTO_FIELDS, ...PCC_FIELDS]

const stamp = (iso: string) =>
  new Intl.DateTimeFormat('uk-UA', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' }).format(new Date(iso))

export function SettingsTab({ site, canEdit = true, onChanged, initialHoldMin }: Props) {
  // base is the settings as loaded: a save keeps what the form does not
  // show, the PUT replacing the whole of them.
  const [base, setBase] = useState<EdgeSiteSettings>({})
  const [form, setForm] = useState<Record<string, string>>({})
  const [regime, setRegime] = useState<ExportRegime>('')
  const [apply, setApply] = useState(false)
  const [asap, setAsap] = useState(false)
  const [cleanedAt, setCleanedAt] = useState<string | undefined>()
  const [saved, setSaved] = useState(false)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')

  // The parent keys the tab by site, so a site switch remounts it with
  // loading on and no error.
  useEffect(() => {
    let cancelled = false
    fetchEdgeSettings(site)
      .then((res) => {
        if (cancelled) return
        const next: Record<string, string> = {}
        for (const f of ALL_FIELDS) {
          const v = res.settings[f.key]
          next[f.key] = v != null && (v !== 0 || ZERO_IS_VALUE.has(f.key)) ? String(v) : ''
        }
        setBase(res.settings)
        setForm(next)
        setRegime(res.settings.export_regime ?? '')
        setApply(res.settings.outage_reserve_apply ?? false)
        setAsap(res.settings.planner_auto_charge_mode === 'asap')
        setCleanedAt(res.settings.pv_cleaned_at)
        setSaved(res.saved)
      })
      .catch((e) => !cancelled && setError(String(e)))
      .finally(() => !cancelled && setLoading(false))
    return () => {
      cancelled = true
    }
  }, [site])

  // cleaned: the «Панелі почищено» mark to save; null takes it off.
  const parse = (cleaned: string | null | undefined = cleanedAt): EdgeSiteSettings | null => {
    const out: EdgeSiteSettings = { ...base }
    for (const f of ALL_FIELDS) {
      delete out[f.key]
      const raw = (form[f.key] ?? '').trim()
      if (raw === '') continue
      const v = Number(raw.replace(',', '.'))
      if (!Number.isFinite(v) || v < 0) {
        setError(`«${f.label}» має бути невід'ємним числом`)
        return null
      }
      const pcc = PCC_FIELDS.find((p) => p.key === f.key)
      if (pcc && (v < pcc.min || v > pcc.max)) {
        setError(`«${f.label}»: від ${pcc.min} до ${pcc.max}`)
        return null
      }
      out[f.key] = v
    }
    delete out.export_regime
    delete out.outage_reserve_apply
    delete out.pv_cleaned_at
    delete out.planner_auto_charge_mode
    if (asap) out.planner_auto_charge_mode = 'asap'
    if (regime) out.export_regime = regime
    if (apply) out.outage_reserve_apply = true
    if (cleaned) out.pv_cleaned_at = cleaned
    return out
  }

  const preview: EdgeSiteSettings = { export_regime: regime }
  for (const key of ['grid_import_kw', 'export_pcc_kw'] as const) {
    const v = Number((form[key] ?? '').replace(',', '.'))
    if (Number.isFinite(v) && v > 0) preview[key] = v
  }
  const ceiling = exportCeilingKw(preview)

  const save = async (settings = parse(), notice = 'Збережено. Значення підуть у наступний manifest (перерахунок кожні 15 хв).') => {
    if (!settings) return
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await saveEdgeSettings(site, settings)
      setBase(settings)
      setCleanedAt(settings.pv_cleaned_at)
      setSaved(true)
      setNotice(notice)
      onChanged()
    } catch (e) {
      setError(String(e))
    } finally {
      setBusy(false)
    }
  }

  // ems_planner_offgrid.md §2.7 п. 6: the snow's days tell nothing of
  // clean panels.
  const markCleaned = (on: boolean) =>
    void save(
      parse(on ? new Date().toISOString() : null),
      on ? 'Позначено: панелі почищено. План перераховується.' : 'Позначку «панелі почищено» знято.',
    )

  const saveAndPublish = async () => {
    const settings = parse()
    if (!settings) return
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await saveEdgeSettings(site, settings)
      setBase(settings)
      setSaved(true)
      const res = await publishAutoManifest(site)
      if (res.published) {
        setNotice(`Збережено й опубліковано ${res.manifest_id} — edge підхопить протягом хвилини.`)
      } else {
        setNotice('Збережено; план не змінився, чинна версія лишається.')
      }
      onChanged()
    } catch (e) {
      setError(String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div style={{ display: 'grid', gap: 20 }}>
      {notice && <div className="ctl-notice">{notice}</div>}
      {error && <div className="ctl-notice err">{error}</div>}

      <section className="ctl-card">
        <h2>Обмеження та політика SOC</h2>
        <p className="ctl-card-sub">
          {loading
            ? 'Завантаження…'
            : saved
              ? 'Порожнє поле = не задано (діють паспортні значення з інвентаря).'
              : 'Налаштування ще не зберігались — діють паспортні значення з інвентаря.'}
        </p>
        <div className="ctl-settings-grid">
          {FIELDS.map((f) => (
            <label key={f.key} className="ctl-field">
              <span>{f.label}</span>
              <input
                inputMode="decimal"
                placeholder="не задано"
                value={form[f.key] ?? ''}
                disabled={loading || busy || !canEdit}
                onChange={(e) => setForm({ ...form, [f.key]: e.target.value })}
              />
              <small>{f.hint}</small>
            </label>
          ))}
          <label className="ctl-field">
            <span>Режим відпуску в мережу</span>
            <select
              value={regime}
              disabled={loading || busy || !canEdit}
              onChange={(e) => setRegime(e.target.value as ExportRegime)}
            >
              {EXPORT_REGIMES.map((r) => (
                <option key={r.value} value={r.value}>
                  {r.label}
                </option>
              ))}
            </select>
            <small>
              {ceiling !== null
                ? `Стеля відпуску PCC: ${ceiling.toLocaleString('uk-UA')} кВт`
                : regime
                  ? 'Задайте ліміт імпорту (договірну потужність) — від нього рахується стеля'
                  : 'Поки режим не обрано, пульт не дозволяє експорт'}
            </small>
          </label>
        </div>
        {canEdit ? (
          <div className="ctl-form-actions">
            <button type="button" className="ctl-btn" disabled={busy || loading} onClick={() => void save()}>
              Зберегти
            </button>
            <button
              type="button"
              className="ctl-btn primary"
              disabled={busy || loading}
              onClick={() => void saveAndPublish()}
            >
              Зберегти й опублікувати manifest
            </button>
          </div>
        ) : (
          <p className="ctl-card-sub">Змінювати обмеження може інженер-керування або адміністратор обʼєкта.</p>
        )}
      </section>

      <section className="ctl-card" aria-label="Регулятор обміну з мережею">
        <h2>Регулятор обміну з мережею</h2>
        <p className="ctl-card-sub">
          Тримає обмін із мережею біля цілі в «Покривати споживання» і «Сонце». Значення їдуть на IoT2050 з manifest і діють без
          перезапуску й без вимкнення запису. Для обʼєкта з дозволеним експортом типові 3 кВт і ± 5 кВт — значення на тест. Порожнє
          поле — типове значення. Зміни пишуться в журнал.
        </p>
        <div className="ctl-settings-grid">
          {PCC_FIELDS.map((f) => (
            <label key={f.key} className="ctl-field">
              <span>{f.label}</span>
              <input
                inputMode="decimal"
                placeholder="типово"
                value={form[f.key] ?? ''}
                disabled={loading || busy || !canEdit}
                onChange={(e) => setForm({ ...form, [f.key]: e.target.value })}
              />
              <small>{f.hint}</small>
            </label>
          ))}
        </div>
        {canEdit && (
          <div className="ctl-form-actions">
            <button type="button" className="ctl-btn" disabled={busy || loading} onClick={() => void saveAndPublish()}>
              Зберегти й опублікувати manifest
            </button>
          </div>
        )}
      </section>

      <section className="ctl-card" aria-label="Без мережі">
        <h2>Без мережі</h2>
        <p className="ctl-card-sub">
          Запас заряду під кожне відключення з графіка: нижня межа плюс планове споживання за години відключення (без плану —
          середнє за 7 днів) із запасом на помилку, мінус обережне сонце, не вище верхньої межі. Обережне сонце — прогноз, але не
          більше, ніж СЕС дала в ту саму годину за останні дні, коли її ніщо не обмежувало. Пульт показує запас завжди; у план він
          іде лише з позначкою нижче. Порожнє поле — значення зі специфікації.
        </p>
        <div className="ctl-settings-grid">
          {OFFGRID_FIELDS.map((f) => (
            <label key={f.key} className="ctl-field">
              <span>{f.label}</span>
              <input
                inputMode="decimal"
                placeholder="типово"
                value={form[f.key] ?? ''}
                disabled={loading || busy || !canEdit}
                onChange={(e) => setForm({ ...form, [f.key]: e.target.value })}
              />
              <small>{f.hint}</small>
            </label>
          ))}
        </div>
        <label className="ctl-field ctl-check">
          <input type="checkbox" checked={apply} disabled={loading || busy || !canEdit} onChange={(e) => setApply(e.target.checked)} />
          <span>Враховувати запас під відключення в плані</span>
          <small>Вимкнено — пульт лише показує ціль заряду. Увімкнено — план заряджає до неї до початку відключення.</small>
        </label>
        {apply && (
          <div className="ctl-settings-grid" aria-label="AUTO з відключеннями: заряд понад запас">
            <label className="ctl-field">
              <span>Заряд у AUTO</span>
              <select value={asap ? 'asap' : 'cheaper_hours'} disabled={loading || busy || !canEdit} onChange={(e) => setAsap(e.target.value === 'asap')}>
                <option value="cheaper_hours">у дешевші години</option>
                <option value="asap">одразу на повну потужність</option>
              </select>
              <small>
                {asap
                  ? 'Щойно мережа є й УЗЕ запущена — заряд найбільшою потужністю до цілі, ціна години не впливає.'
                  : 'Мінімум одразу, решта — у дешевшу годину, якщо вона не пізніше ніж за 2 год і дешевша на 10 %.'}
              </small>
            </label>
            {AUTO_FIELDS.map((f) => (
              <label key={f.key} className="ctl-field">
                <span>{f.label}</span>
                <input
                  inputMode="decimal"
                  placeholder="типово"
                  value={form[f.key] ?? ''}
                  disabled={loading || busy || !canEdit}
                  onChange={(e) => setForm({ ...form, [f.key]: e.target.value })}
                />
                <small>{f.hint}</small>
              </label>
            ))}
          </div>
        )}
        {initialHoldMin !== undefined && (
          <div className="ctl-field" aria-label="Утримання після пуску УЗЕ">
            <span>Утримання після пуску УЗЕ: {initialHoldMin} хв</span>
            <small>Налаштування IoT2050: змінює адміністратор із PIN на локальній консолі, від 1 до 15 хв.</small>
          </div>
        )}
        <div className="ctl-field" aria-label="Панелі почищено">
          <span>Панелі почищено</span>
          <small>
            {cleanedAt
              ? 'Позначено ' + stamp(cleanedAt) + '. До першого дня з фактом після позначки сонце без мережі — частка прогнозу (типово 0,7).'
              : 'Після очищення від снігу позначте: дні зі снігом не рахуватимуться для сонця без мережі.'}
          </small>
        </div>
        {canEdit && (
          <div className="ctl-form-actions">
            <button type="button" className="ctl-btn" disabled={busy || loading} onClick={() => void save()}>
              Зберегти
            </button>
            <button type="button" className="ctl-btn" disabled={busy || loading} onClick={() => markCleaned(true)}>
              Панелі почищено
            </button>
            {cleanedAt && (
              <button type="button" className="ctl-btn" disabled={busy || loading} onClick={() => markCleaned(false)}>
                Зняти позначку
              </button>
            )}
          </div>
        )}
      </section>
    </div>
  )
}
