import { useState, type ReactNode } from 'react'
import type { Constraints, SiteInfo } from './dispatchClient'
import { cfgWords, formToLimits, limitsToForm, type CfgField, type LimitsForm } from './deskDraft'
import { fmt } from './model'

type Marks = {
  // changed: the field differs from the site's limit; reset puts it back.
  changed: (k: CfgField) => boolean
  reset: (k: CfgField) => void
  defaults: Constraints
}

// Fields are the card's inputs, the same for the site's limits and for a
// version's own (ems_plan_block_client.md §15.2 п.3).
function Fields({
  site,
  form,
  onForm,
  onCommit,
  outageRules,
  marks,
  label,
}: {
  site: SiteInfo
  form: LimitsForm
  onForm: (f: LimitsForm) => void
  onCommit?: (f: LimitsForm) => void
  outageRules: boolean
  marks?: Marks
  label: string
}) {
  const exportCeiling = site.export_ceiling_kw
  const check = (f: LimitsForm) => {
    onForm(f)
    onCommit?.(f)
  }
  const mark = (k: CfgField): ReactNode =>
    marks?.changed(k) ? (
      <span className="d-limit-own">
        змінено для цієї версії · типово {cfgWords(marks.defaults, k)}{' '}
        <button type="button" className="d-link" onClick={() => marks.reset(k)}>
          як типово
        </button>
      </span>
    ) : null
  const minNone = String(site.soc_min_pct)
  return (
    <>
      <label className="d-field">
        Резерв SOC
        <span className="d-input-unit">
          <input
            type="number"
            min={site.soc_min_pct}
            max={site.soc_max_pct}
            step={5}
            value={form.reserve}
            onChange={(e) => onForm({ ...form, reserve: e.target.value })}
            onBlur={() => onCommit?.(form)}
            aria-label={'Резерв SOC на всі години плану' + label}
          />
          <span>%</span>
        </span>
        {mark('reserve_pct')}
      </label>
      <label className="d-check">
        <input type="checkbox" checked={form.grid} onChange={(e) => check({ ...form, grid: e.target.checked })} />
        Дозволити заряд із мережі
        {mark('grid_charge')}
      </label>
      <label className="d-check">
        <input type="checkbox" checked={form.blockExport} onChange={(e) => check({ ...form, blockExport: e.target.checked })} />
        Повністю заборонити експорт · СЕС та УЗЕ
        {mark('block_export')}
      </label>
      <label className="d-check">
        <input
          type="checkbox"
          checked={form.essSale}
          disabled={form.blockExport || exportCeiling === null}
          onChange={(e) => check({ ...form, essSale: e.target.checked })}
        />
        Продаж енергії УЗЕ
        {mark('ess_sale')}
      </label>
      <label className="d-field">
        Ліміт імпорту, кВт
        <input
          type="number"
          min={0}
          max={site.import_kw}
          step={10}
          value={form.importCap}
          onChange={(e) => onForm({ ...form, importCap: e.target.value })}
          onBlur={() => onCommit?.(form)}
          aria-label={'Ліміт імпорту, кВт' + label}
        />
        {mark('import_cap_kw')}
      </label>
      <label className="d-field">
        Ліміт експорту в мережу, кВт
        <input
          type="number"
          min={0}
          max={exportCeiling ?? undefined}
          step={10}
          placeholder="Не заданий"
          disabled={form.blockExport || exportCeiling === null}
          value={form.exportCap}
          onChange={(e) => onForm({ ...form, exportCap: e.target.value })}
          onBlur={() => onCommit?.(form)}
          aria-label={'Ліміт експорту в мережу, кВт' + label}
        />
        {mark('export_cap_kw')}
      </label>
      {outageRules && form.standing !== null && form.preOutage !== null && (
        <>
          <label className="d-field">
            Запас на непланові відключення, %
            <input
              type="number"
              min={site.soc_min_pct}
              max={site.soc_max_pct}
              step={5}
              value={form.standing}
              onChange={(e) => onForm({ ...form, standing: e.target.value })}
              onBlur={() => onCommit?.(form)}
              aria-label={'Запас на непланові відключення, %' + label}
            />
            {mark('standing_reserve_pct')}
          </label>
          <label className="d-field">
            Мінімум на початок відключення, %
            <input
              type="number"
              min={site.soc_min_pct}
              max={site.soc_max_pct}
              step={5}
              placeholder="не задано"
              value={form.preOutage === minNone ? '' : form.preOutage}
              onChange={(e) => onForm({ ...form, preOutage: e.target.value.trim() === '' ? minNone : e.target.value })}
              onBlur={() => onCommit?.(form)}
              aria-label={'Мінімум на початок відключення, %' + label}
            />
            {mark('pre_outage_target_pct')}
          </label>
          <div className="d-rule-note">
            Запас AUTO тримає між відключеннями — на відключення поза графіком; {fmt(site.soc_min_pct)} % — вимкнено. Ціль на початок
            кожного відключення з графіка AUTO рахує сам — за потребою на це відключення, не нижче запасу; мінімум, якщо задано, піднімає
            її. Обидва діють, поки ввімкнено «Без мережі».
          </div>
        </>
      )}
    </>
  )
}

export function ConstraintsPanel({
  site,
  form,
  onForm,
  cfg,
  defaultReserve,
  changed = false,
  onCommit,
  outageRules = false,
  defaults,
  defaultsSeed,
  overrides = [],
  onSaveDefaults,
  saveBlocked = '',
}: {
  site: SiteInfo
  form: LimitsForm
  onForm: (f: LimitsForm) => void
  cfg: Constraints
  defaultReserve: number
  // changed: the draft holds other limits than the plan in force.
  changed?: boolean
  // onCommit: a checkbox at once, a figure on Enter or when it is left.
  onCommit?: (f: LimitsForm) => void
  // outageRules: «Без мережі» is on, so AUTO plans by the outage rules
  // (ems_planner_offgrid.md §2.10) with the two numbers of this card.
  outageRules?: boolean
  // defaults: the site's limits (§15.2); defaultsSeed what the site's form
  // starts from — the plan in force's while the site has none saved.
  defaults?: Constraints
  defaultsSeed?: Constraints
  // overrides: the limits the plan in force set for itself (§15.2 п.5).
  overrides?: CfgField[]
  // onSaveDefaults: who publishes the plan keeps the site's limits; it
  // says what went wrong, '' when saved.
  onSaveDefaults?: (c: Constraints) => Promise<string>
  // saveBlocked: why the site's limits cannot be saved now.
  saveBlocked?: string
}) {
  const exportCeiling = site.export_ceiling_kw
  const [mode, setMode] = useState<'site' | 'version'>(onSaveDefaults ? 'site' : 'version')
  const [siteForm, setSiteForm] = useState<LimitsForm | null>(null)
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')
  const seed = defaultsSeed ?? defaults
  const shownSite = siteForm ?? (seed ? limitsToForm(seed) : null)
  const marks: Marks | undefined = defaults
    ? {
        defaults,
        changed: (k) => (cfg[k] ?? null) !== (defaults[k] ?? null),
        reset: (k) => {
          const f = { ...form, ...pick(limitsToForm(defaults), k) }
          onForm(f)
          onCommit?.(f)
        },
      }
    : undefined
  const save = async () => {
    if (!onSaveDefaults || !shownSite) return
    setBusy(true)
    const err = await onSaveDefaults(formToLimits(shownSite))
    setBusy(false)
    setMsg(err)
    if (!err) setSiteForm(null)
  }
  return (
    // A card of its own under the chart, with the figures in force as
    // chips: it is a setting of the whole plan, not a line of the hour's
    // details next to it (the author, 06.12.2026: «він тут губиться»).
    <details className="d-limits">
      <summary>
        <span className="d-limits-title">Обмеження на всі години плану</span>
        <span className="d-limit-chips">
          <span className="d-limit-chip">резерв {fmt(cfg.reserve_pct)} %</span>
          <span className="d-limit-chip">імпорт до {fmt(cfg.import_cap_kw)} кВт</span>
          <span className="d-limit-chip">
            {cfg.block_export ? 'експорт заборонено' : cfg.export_cap_kw === null ? 'без експорту' : 'експорт до ' + fmt(cfg.export_cap_kw) + ' кВт'}
          </span>
          {overrides.length > 0 && (
            <span className="d-limit-chip is-own">змінено для цієї версії: {overrides.map((k) => cfgWords(cfg, k)).join(', ')}</span>
          )}
          {changed && <span className="d-limit-chip is-changed">змінено в чернетці</span>}
        </span>
      </summary>
      {onSaveDefaults && (
        <div className="d-limits-modes" role="group" aria-label="Що змінювати">
          <button type="button" aria-pressed={mode === 'site'} onClick={() => setMode('site')}>
            Типові для об'єкта
          </button>
          <button type="button" aria-pressed={mode === 'version'} onClick={() => setMode('version')}>
            Лише для цієї версії
          </button>
        </div>
      )}
      <div className="d-constraints">
        {mode === 'site' && shownSite ? (
          <>
            <Fields site={site} form={shownSite} onForm={setSiteForm} outageRules={outageRules} label=" · типово для об'єкта" />
            <div className="d-rule-note">
              Діють у кожній версії плану й у плані без оператора, поки версія не змінила їх для себе. Збереження перераховує план і
              публікує його новою версією.
            </div>
            <div className="d-limits-save">
              <button type="button" className="d-primary" disabled={busy || !!saveBlocked || !siteForm} onClick={() => void save()}>
                {busy ? 'Збереження…' : 'Зберегти типові'}
              </button>
              {saveBlocked && <span className="d-limit-note">{saveBlocked}</span>}
              {msg && (
                <span className="d-limit-note err" role="alert">
                  {msg}
                </span>
              )}
            </div>
          </>
        ) : (
          <Fields site={site} form={form} onForm={onForm} onCommit={onCommit} outageRules={outageRules} marks={marks} label="" />
        )}
        <div className="d-rule-note">
          Паспорт: імпорт до {site.import_set ? fmt(site.import_kw) + ' кВт' : 'не задано'}; заряд / розряд УЗЕ до {fmt(site.charge_kw)} /{' '}
          {fmt(site.discharge_kw)} кВт; ємність {fmt(site.capacity_kwh)} кВт·год; СЕС до {fmt(site.pv_rated_kw)} кВт AC. Вікно SOC{' '}
          {fmt(site.soc_min_pct)}–{fmt(site.soc_max_pct)}% за паспортом. Резерв за замовчуванням {fmt(defaultReserve)}% —
          налаштування «Обмежень», а не паспортна межа.
        </div>
        <div className="d-rule-note">
          {form.blockExport
            ? 'Експорт у точці приєднання = 0 кВт для СЕС і УЗЕ. Надлишок СЕС заряджає батарею, коли це можливо; решта обмежується. Після зняття заборони повернеться заданий ліміт.'
            : exportCeiling === null
              ? 'Режим відпуску в мережу для обʼєкта не обрано («Обмеження»), тому ліміту експорту немає й експорт вимкнений; надлишок СЕС обмежується.'
              : cfg.export_cap_kw === null
                ? 'Ліміт експорту не заданий. До його введення експорт вимкнений; надлишок СЕС обмежується.'
                : 'Експорт у мережу до ' + fmt(cfg.export_cap_kw) + ' кВт; стеля за паспортом — ' + fmt(exportCeiling) +
                  ' кВт. Продаж енергії УЗЕ дозволяється окремо.'}
        </div>
      </div>
    </details>
  )
}

function pick(f: LimitsForm, k: CfgField): Partial<LimitsForm> {
  switch (k) {
    case 'reserve_pct':
      return { reserve: f.reserve }
    case 'grid_charge':
      return { grid: f.grid }
    case 'ess_sale':
      return { essSale: f.essSale }
    case 'block_export':
      return { blockExport: f.blockExport }
    case 'import_cap_kw':
      return { importCap: f.importCap }
    case 'export_cap_kw':
      return { exportCap: f.exportCap }
    case 'standing_reserve_pct':
      return { standing: f.standing }
    case 'pre_outage_target_pct':
      return { preOutage: f.preOutage }
  }
}
