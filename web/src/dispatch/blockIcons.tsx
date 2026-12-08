// The block's icons (ems_offgrid_block_ui.md, the mockup): Phosphor,
// regular, the prod icon set.

import {
  ArrowUUpLeft,
  BatteryCharging,
  BatteryFull,
  BatteryHigh,
  BatteryLow,
  BatteryMedium,
  Buildings,
  CalendarBlank,
  CaretDown,
  Check,
  CheckCircle,
  Clock,
  Engine,
  Lightning,
  Sun,
  Timer,
  WarningCircle,
  type Icon,
} from '@phosphor-icons/react'

const ICONS = {
  // undo: «Скасувати» and «Повернути як було» — the glyph «↶» is not in
  // Inter and came out thin from a fallback font (the author, 06.12.2026).
  undo: ArrowUUpLeft,
  'battery-charging': BatteryCharging,
  'battery-full': BatteryFull,
  'battery-high': BatteryHigh,
  'battery-low': BatteryLow,
  'battery-medium': BatteryMedium,
  buildings: Buildings,
  'calendar-blank': CalendarBlank,
  'caret-down': CaretDown,
  check: Check,
  'check-circle': CheckCircle,
  clock: Clock,
  engine: Engine,
  lightning: Lightning,
  sun: Sun,
  timer: Timer,
  'warning-circle': WarningCircle,
} satisfies Record<string, Icon>

export type IconName = keyof typeof ICONS

export function Ic({ n }: { n: IconName }) {
  const C = ICONS[n]
  return <C className="ic" aria-hidden="true" focusable="false" data-ic={n} />
}
