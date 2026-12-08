// Desk form and draft persistence: the constraints form keeps the raw
// input strings; the draft survives reloads in this browser until it is
// confirmed or a newer version invalidates it.

import type { Constraints } from './dispatchClient'
import type { DeskModel } from './model'

export type CfgForm = {
  reserve: string
  grid: boolean
  essSale: boolean
  blockExport: boolean
  importCap: string
  exportCap: string
}

export const cfgToForm = (c: Constraints): CfgForm => ({
  reserve: String(c.reserve_pct),
  grid: c.grid_charge,
  essSale: c.ess_sale,
  blockExport: c.block_export,
  importCap: String(c.import_cap_kw),
  exportCap: c.export_cap_kw === null ? '' : String(c.export_cap_kw),
})

export const formToCfg = (f: CfgForm): Constraints => ({
  reserve_pct: Number(f.reserve),
  grid_charge: f.grid,
  ess_sale: f.essSale,
  block_export: f.blockExport,
  import_cap_kw: Number(f.importCap),
  export_cap_kw: f.exportCap.trim() === '' ? null : Number(f.exportCap),
})

export type Selection = { start: number; end: number; anchor: number; inspect: number }

export type SavedDraft = { start_hour: string; base_version: number; working: DeskModel; history: DeskModel[] }

export const HISTORY_LIMIT = 30

const draftKey = (site: string) => 'dispatch-desk:' + site

export function readDraft(site: string): SavedDraft | null {
  try {
    const raw = window.localStorage.getItem(draftKey(site))
    return raw ? (JSON.parse(raw) as SavedDraft) : null
  } catch {
    return null
  }
}

export function writeDraft(site: string, d: SavedDraft | null) {
  try {
    if (d) window.localStorage.setItem(draftKey(site), JSON.stringify(d))
    else window.localStorage.removeItem(draftKey(site))
  } catch {
    /* storage full or blocked — the draft lives in memory only */
  }
}

// LimitsForm: the card's fields as typed — the plan's limits and, where
// the plan has them, the two numbers of the outage rules (the proposal
// §12 п. 9); null: the plan has none, no field.
export type LimitsForm = CfgForm & { standing: string | null; preOutage: string | null }

const pctField = (v: number | undefined): string | null => (v === undefined || v === null ? null : String(v))
const pctValue = (raw: string): number => (raw.trim() === '' ? NaN : Number(raw.replace(',', '.')))

export const limitsToForm = (c: Constraints): LimitsForm => ({
  ...cfgToForm(c),
  standing: pctField(c.standing_reserve_pct),
  preOutage: pctField(c.pre_outage_target_pct),
})

export const formToLimits = (f: LimitsForm): Constraints => ({
  ...formToCfg(f),
  ...(f.standing === null ? {} : { standing_reserve_pct: pctValue(f.standing) }),
  ...(f.preOutage === null ? {} : { pre_outage_target_pct: pctValue(f.preOutage) }),
})
