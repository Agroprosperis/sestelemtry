import { describe, expect, it } from 'vitest'
import { typo } from './offgridTypo'

const nb = (s: string) => s.replace(/~/g, '\u00a0')

describe('typo', () => {
  // The mockup v7.5, instances а), г), ж).
  it('holds the short words, the dash, «ввід» and a negative number as the mockup', () => {
    expect(typo('Батареї вистачить лише до 21:55, із запасом 20 % на навантаження')).toBe(nb('Батареї вистачить лише до~21:55, із~запасом 20~% на~навантаження'))
    expect(typo('Перемикач і режим — як треба для острова')).toBe(nb('Перемикач і~режим~— як треба для~острова'))
    expect(typo('вистачить до 22:10, а із запасом')).toBe(nb('вистачить до~22:10, а~із~запасом'))
    expect(typo('Мережа: напруга на вводі 1; ввід 1 вимкнено')).toBe(nb('Мережа: напруга на~вводі~1; ввід~1 вимкнено'))
    expect(typo('(факт −218 кВт, команда −230 кВт)')).toBe(nb('(факт~−218~кВт, команда~−230~кВт)'))
    expect(typo('через 46 хв, 2–4 хв, 3 841 грн, 7 днів, 88,0 л, 7 с')).toBe(nb('через~46~хв, 2–4~хв, 3 841~грн, 7~днів, 88,0~л, 7~с'))
    expect(typo('Не вистачить.')).toBe(nb('Не~вистачить.'))
  })

  it('leaves the other words and a text already set', () => {
    expect(typo('Острів, потім генератор')).toBe('Острів, потім генератор')
    expect(typo('УЗЕ о 21:26 через')).toBe(nb('УЗЕ о~21:26 через'))
    const set = nb('на~шафі~— у~PQ')
    expect(typo(set)).toBe(set)
  })
})
