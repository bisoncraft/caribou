import { describe, expect, it } from 'vitest'
import { amountExample, amountFormat, amountText, parseAmount, pastedAmount, pointText } from './amount'
import { toAtoms } from './addMoney'
import { atomsText } from './takeOut'

const EN = ['en-US']
const DE = ['de-DE']

describe('amountFormat', () => {
  it('reads the decimal character from the locale', () => {
    expect(amountFormat(EN).decimal).toBe('.')
    expect(amountFormat(DE).decimal).toBe(',')
    expect(amountFormat(['fr-FR']).decimal).toBe(',')
    expect(amountFormat(['de-CH']).decimal).toBe('.')
  })

  it('reads the separator written with Latin digits in a locale with digits of its own', () => {
    for (const l of ['ar-EG', 'ar-SA', 'fa-IR', 'hi-IN', 'bn-BD']) expect(amountFormat([l]).decimal).toBe('.')
  })

  it.each([['ar-EG'], ['fa-IR']])('in %s reads "1.5", gives the example with a point and writes All with one', (l) => {
    expect(pointText('1.5', [l])).toBe('1.5')
    expect(toAtoms('1.5', 6, [l])).toBe(1_500_000)
    expect(amountExample([l])).toBe('1250.50')
    expect(amountText('2400.5', [l])).toBe('2400.5')
  })
})

describe('pointText', () => {
  it.each([
    [EN, '12.50', '12.50'],
    [EN, '12', '12'],
    [EN, '.5', '.5'],
    [EN, '1.', '1.'],
    [EN, ' 7 ', '7'],
    [EN, '12,50', null],
    [EN, '1,000', null],
    [EN, '1.2.3', null],
    [EN, '1 000', null],
    [EN, '', null],
    [EN, '.', null],
    [EN, '-1', null],
    [DE, '12,50', '12.50'],
    [DE, '1,5', '1.5'],
    [DE, '1.250', null],
    [DE, '0.5', null],
    [DE, '1.250,5', null],
    [DE, "1'000", null],
    [['fr-FR'], '0.5', null],
    [['fr-FR'], '0,5', '0.5']
  ])('in %s reads %j as %j', (locales, typed, want) => {
    expect(pointText(typed, locales)).toBe(want)
  })
})

describe('parseAmount', () => {
  it('gives 0 for nothing, the value for an amount, null otherwise', () => {
    expect(parseAmount('', DE)).toBe(0)
    expect(parseAmount('12,5', DE)).toBe(12.5)
    expect(parseAmount('12.5', DE)).toBeNull()
  })
})

describe('pastedAmount', () => {
  it('turns each run of line breaks into a space, over the selection', () => {
    expect(pastedAmount('1000', 0, 4, '12\n50')).toBe('12 50')
    expect(pastedAmount('1000', 0, 4, '1250\r\n')).toBe('1250 ')
    expect(pastedAmount('10', 1, 1, '2\n\n3')).toBe('12 30')
    expect(pastedAmount('1000', 0, 4, '12.50')).toBeNull()
  })

  it('leaves a trailing break to trim away and makes an inner one invalid', () => {
    expect(pointText(pastedAmount('', 0, 0, '1250\n')!, EN)).toBe('1250')
    expect(pointText(pastedAmount('', 0, 0, '12\n50')!, EN)).toBeNull()
  })
})

describe('amountText and the exact readers', () => {
  it('writes the locale form, and reads back the same atoms', () => {
    expect(amountText('2400.5', DE)).toBe('2400,5')
    expect(amountText('2400', DE)).toBe('2400')
    expect(amountText('2400.5', EN)).toBe('2400.5')
    expect(toAtoms(amountText('2400.123456', DE), 6, DE)).toBe(2400123456)
    expect(atomsText(amountText('1.000000000000000000000001', DE), 24, DE)).toBe('1000000000000000000000001')
  })

  it('reads the typed text exactly in the locale, and refuses the other form', () => {
    expect(toAtoms('12,50', 6, DE)).toBe(12500000)
    expect(toAtoms('12,50', 6, EN)).toBeNull()
    expect(toAtoms('1.250', 6, DE)).toBeNull()
    expect(atomsText('12,50', 6, DE)).toBe('12500000')
    expect(atomsText('12,50', 6, EN)).toBeNull()
    expect(atomsText('1.250', 6, DE)).toBeNull()
  })

  it('gives an example in the locale form', () => {
    expect(amountExample(EN)).toBe('1250.50')
    expect(amountExample(DE)).toBe('1250,50')
  })
})
