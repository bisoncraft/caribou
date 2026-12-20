import { afterEach, describe, expect, it, vi } from 'vitest'
import { loadLocale, pluralCategory, tparts, tplural } from './intl'
import { goldEnglishStrings } from './testUtils'

const strings: Record<string, string> = {
  'apple_one': '{{ n }} apple',
  'apple_other': '{{ n }} apples',
  'pear_other': '{{ n }} pears',
  'Read the <terms>terms</terms> first': 'Lisez d\'abord les <terms>conditions</terms>'
}

vi.mock('./http', () => ({
  postJSON: vi.fn(async () => strings)
}))

describe('tplural', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('selects the English form by count and decimals shown', async () => {
    await loadLocale('en-US', 'intl-test', true)
    expect(tplural('apple', 1, { n: '1' })).toBe('1 apple')
    expect(tplural('apple', 2, { n: '2' })).toBe('2 apples')
    expect(tplural('apple', 0, { n: '0' })).toBe('0 apples')
    // "1.0" is plural in English.
    expect(tplural('apple', 1, { n: '1.0' }, 1)).toBe('1.0 apples')
  })

  it('falls back to the other form when the locale\'s form is missing, without recording a miss', async () => {
    await loadLocale('pl-PL', 'intl-test', true)
    expect(pluralCategory(2)).toBe('few')
    expect(pluralCategory(5)).toBe('many')
    expect(pluralCategory(2.5, 1)).toBe('other')
    window.recordMissingTranslations(true)
    const logSpy = vi.spyOn(console, 'log').mockImplementation(() => {})
    expect(tplural('apple', 2, { n: '2' })).toBe('2 apples')
    expect(tplural('pear', 1, { n: '1' })).toBe('1 pears')
    expect(logSpy).not.toHaveBeenCalled()
    window.recordMissingTranslations(false)
  })

  it('applies Arabic plural rules', async () => {
    await loadLocale('ar', 'intl-test', true)
    expect(pluralCategory(0)).toBe('zero')
    expect(pluralCategory(2)).toBe('two')
    expect(tplural('apple', 2, { n: '2' })).toBe('2 apples')
  })
})

describe('tparts', () => {
  // A sentence keeps its links inline, so it is translated whole.
  it('splits a sentence into its text and its marked links', () => {
    expect(tparts('I have read <terms>the terms</terms> and <privacy>the policy</privacy>, and agree')).toEqual([
      { text: 'I have read ' }, { text: 'the terms', tag: 'terms' }, { text: ' and ' }, { text: 'the policy', tag: 'privacy' }, { text: ', and agree' }
    ])
  })

  it('reads the translation, links and all', async () => {
    await loadLocale('fr-FR', 'tparts-test', true)
    expect(tparts('Read the <terms>terms</terms> first')).toEqual([{ text: "Lisez d'abord les " }, { text: 'conditions', tag: 'terms' }])
  })

  it('leaves a sentence without marks whole, and an unclosed mark as text', () => {
    expect(tparts('No links here')).toEqual([{ text: 'No links here' }])
    expect(tparts('Half <terms>open')).toEqual([{ text: 'Half <terms>open' }])
  })
})

describe('goldEnglishStrings', () => {
  it('parses one-line gold_ entries and ignores other entries', () => {
    const src = [
      '\t"Receive": {T: "Receive"},',
      '\t"gold_a":     {T: "A \\"quoted\\" line, 3.06 × 10²¹"},',
      '\t"gold_b": {T: "{{ n }} b"},'
    ].join('\n')
    expect(goldEnglishStrings(src)).toEqual({ gold_a: 'A "quoted" line, 3.06 × 10²¹', gold_b: '{{ n }} b' })
  })

  it('fails on a gold_ line of another form', () => {
    expect(() => goldEnglishStrings('\t"gold_a": {T: "a", Notes: "x"},')).toThrow(/malformed/)
    expect(() => goldEnglishStrings('\t"gold_a": {T: `a`},')).toThrow(/malformed/)
  })

  it('fails on an escape Go and JSON do not share', () => {
    expect(() => goldEnglishStrings('\t"gold_a": {T: "\\x41"},')).toThrow(/escape/)
  })

  it('fails on a duplicate slug', () => {
    expect(() => goldEnglishStrings('\t"gold_a": {T: "a"},\n\t"gold_a": {T: "b"},')).toThrow(/duplicate/)
  })
})
