// The block's stand without the console around it, for the shots of
// scripts/block_stand (ems_offgrid_block_ui.md §12.1): built on its own,
// never part of the console's build. In the console it is ?view=stand.
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import '@fontsource/inter/400.css'
import '@fontsource/inter/500.css'
import '@fontsource/inter/600.css'
import '@fontsource/inter/700.css'
import '../src/index.css'
import { BlockStand } from '../src/stand/BlockStand'
import { EXTRA_WIDTHS, STAND_STATES, STAND_WIDTHS } from '../src/stand/blockStates'

// The shot list for the script.
Object.assign(window, { STAND: { s: STAND_STATES.map((s) => ({ n: s.n, one: !!s.one })), w: STAND_WIDTHS, x: EXTRA_WIDTHS } })

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <BlockStand />
  </StrictMode>,
)
