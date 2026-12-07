import { useLayoutEffect, useRef, type ReactNode } from 'react'

// The block's typography (the mockup v7.5, ems_offgrid_block_ui.md §12.1
// criterion 2): a short preposition or particle holds to the next word, a
// dash to the word before it, «ввід» to its number, a negative number to
// the word before it, a number to its unit.
const NB = '\u00a0'
const SHORT = /(?<=^|[\s(«\u00a0])(з|із|зі|в|у|о|об|до|на|за|під|без|від|для|по|при|про|через|і|й|а|та|не|ні|чи|що|поза) /giu
const BEFORE_NUM = /(?<=^|[\s(«\u00a0])(ввід|вводі|близько|після) (?=[−\d])/giu

const UNIT = /(?<=\d) (?=(?:%|кВт|грн|хв|год|с|л|днів)(?!\p{L}))/gu

export function typo(s: string): string {
  return s
    .replace(SHORT, '$1' + NB)
    .replace(BEFORE_NUM, '$1' + NB)
    .replace(/ —/g, NB + '—')
    .replace(/ (?=−\d)/g, NB)
    .replace(UNIT, NB)
}

// nowrap keeps the part of a text that matches together on one line, as
// the mockup's {…} does.
export function nowrap(s: string, re: RegExp, className = 't'): ReactNode {
  const m = re.exec(s)
  if (!m || !m[0]) return s
  return (
    <>
      {s.slice(0, m.index)}
      <span className={className}>{m[0]}</span>
      {s.slice(m.index + m[0].length)}
    </>
  )
}

// tnum sets the times of a text in tabular figures, as the mockup's {…}
// does; with durations, «2 год 35 хв», «46 хв», «7 с» too.
const TIME = /\d{1,2}:\d{2}/g
const TIME_DUR = /\d{1,2}:\d{2}|\d+[ \u00a0]год(?: \d{2}[ \u00a0]хв)?|\d+[ \u00a0](?:хв|с)(?!\p{L})/gu

export function tnum(s: string, durations = false): ReactNode {
  const re = new RegExp(durations ? TIME_DUR : TIME)
  const out: ReactNode[] = []
  let last = 0
  for (const m of s.matchAll(re)) {
    out.push(s.slice(last, m.index))
    out.push(
      <span className="t" key={m.index}>
        {m[0]}
      </span>,
    )
    last = (m.index ?? 0) + m[0].length
  }
  if (out.length === 0) return s
  out.push(s.slice(last))
  return <>{out}</>
}

// useTypography sets the block's text in the mockup's typography after each
// render; React writes a changed text whole, so a later render is set again.
export function useTypography<T extends HTMLElement>() {
  const ref = useRef<T>(null)
  useLayoutEffect(() => {
    const root = ref.current
    if (!root) return
    const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      const v = n.nodeValue ?? ''
      const t = typo(v)
      if (t !== v) n.nodeValue = t
    }
  })
  return ref
}
