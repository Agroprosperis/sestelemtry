import type { Constraints, SiteInfo } from './dispatchClient'
import type { LimitsForm } from './deskDraft'
import { fmt } from './model'

export function ConstraintsPanel({
  site,
  form,
  onForm,
  cfg,
  defaultReserve,
  changed = false,
  onCommit,
  outageRules = false,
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
}) {
  const exportCeiling = site.export_ceiling_kw
  // The one place of the plan-wide settings (the proposal): a change goes
  // straight into the draft, as an action does.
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
          {changed && <span className="d-limit-chip is-changed">змінено в чернетці</span>}
        </span>
      </summary>
      <div className="d-constraints">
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
              aria-label="Резерв SOC на всі години плану"
            />
            <span>%</span>
          </span>
        </label>
        <label className="d-check">
          <input
            type="checkbox"
            checked={form.grid}
            onChange={(e) => {
              const f = { ...form, grid: e.target.checked }
              onForm(f)
              onCommit?.(f)
            }}
          />
          Дозволити заряд із мережі
        </label>
        <label className="d-check">
          <input
            type="checkbox"
            checked={form.blockExport}
            onChange={(e) => {
              const f = { ...form, blockExport: e.target.checked }
              onForm(f)
              onCommit?.(f)
            }}
          />
          Повністю заборонити експорт · СЕС та УЗЕ
        </label>
        <label className="d-check">
          <input
            type="checkbox"
            checked={form.essSale}
            disabled={form.blockExport || exportCeiling === null}
            onChange={(e) => {
              const f = { ...form, essSale: e.target.checked }
              onForm(f)
              onCommit?.(f)
            }}
          />
          Продаж енергії УЗЕ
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
          />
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
          />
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
              />
            </label>
            <label className="d-field">
              Заряд на початок відключення, %
              <input
                type="number"
                min={site.soc_min_pct}
                max={site.soc_max_pct}
                step={5}
                value={form.preOutage}
                onChange={(e) => onForm({ ...form, preOutage: e.target.value })}
                onBlur={() => onCommit?.(form)}
              />
            </label>
            <div className="d-rule-note">
              Запас AUTO тримає між відключеннями — на відключення поза графіком; типово 50 %, {fmt(site.soc_min_pct)} % — вимкнено. До
              кожного відключення з графіка AUTO приходить із зарядом на початок, а не з розрахунковою потребою; типово 90 %. Обидва діють,
              поки ввімкнено «Без мережі».
            </div>
          </>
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
