import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import t, { installLocale, loadLocale, pluralCategory, resetLocale, tplural, tvar } from './intl'
import type * as IntlModule from './intl'
import { loadTestLocale } from './testUtils'

const strings: Record<string, string> = {
  apple_one: '{{ n }} apple',
  apple_other: '{{ n }} apples',
  pear_other: '{{ n }} pears'
}

// answer is a window.fetch stand-in that answers every request with status and
// the raw body text, recording each request.
function answer (status: number, body: string) {
  const calls: { addr: string, init: RequestInit }[] = []
  window.fetch = vi.fn(async (addr: any, init: any) => {
    calls.push({ addr, init })
    return new Response(body, { status, headers: { 'Content-Type': 'application/json' } })
  }) as any
  return calls
}

const realFetch = window.fetch

afterEach(() => {
  window.fetch = realFetch
  resetLocale()
  vi.restoreAllMocks()
})

describe('loadLocale', () => {
  it('posts the language as JSON and returns the answer as sent', async () => {
    const calls = answer(200, JSON.stringify({ Send: 'Senden' }))
    expect(await loadLocale('de-DE')).toEqual({ Send: 'Senden' })
    expect(calls).toHaveLength(1)
    expect(calls[0].addr).toBe('/api/locale')
    expect(calls[0].init.method).toBe('POST')
    expect(calls[0].init.body).toBe('"de-DE"')
    expect(new Headers(calls[0].init.headers).get('content-type')).toBe('application/json')
  })

  it('rejects every answer that is not a usable dictionary', async () => {
    const bad: [number, string][] = [
      [500, 'internal error'],
      [404, '{"Send": "Senden"}'],
      [200, 'not json'],
      [200, JSON.stringify({ ok: false, msg: 'no locale for language "xx"' })],
      [200, '{}'],
      [200, '[]'],
      [200, '["Send"]'],
      [200, 'null'],
      [200, '"Send"'],
      [200, JSON.stringify({ Send: 'Senden', Swap: null })],
      [200, JSON.stringify({ Send: 'Senden', Swap: { T: 'Swap' } })]
    ]
    for (const [status, body] of bad) {
      answer(status, body)
      await expect(loadLocale('de-DE'), `${status} ${body}`).rejects.toThrow()
    }
  })

  it('accepts empty values, which sentence keys carry', async () => {
    const dict = { 'Send': '', 'Page {{ n }}': '', 'language_desc': 'Language of the app' }
    answer(200, JSON.stringify(dict))
    await expect(loadLocale('de-DE')).resolves.toEqual(dict)
  })

  it('rejects when the request itself fails', async () => {
    window.fetch = vi.fn(async () => { throw new TypeError('network error') }) as any
    await expect(loadLocale('de-DE')).rejects.toThrow('network error')
  })

  it('leaves the installed dictionary in place when a load fails, and installs a later good one', async () => {
    await loadTestLocale({ Send: 'Envoyer' }, 'fr-FR')
    answer(200, JSON.stringify({ ok: false, msg: 'down' }))
    await expect(loadLocale('de-DE')).rejects.toThrow()
    expect(t('Send')).toBe('Envoyer')
    expect(pluralCategory(0)).toBe('one') // French plural rules still apply

    answer(200, JSON.stringify({ Send: 'Senden' }))
    installLocale('de-DE', await loadLocale('de-DE'))
    expect(t('Send')).toBe('Senden')
    expect(pluralCategory(0)).toBe('other')
  })
})

describe('t', () => {
  it('reads only the dictionary, never an inherited member', async () => {
    await loadTestLocale({ Send: 'Send' })
    expect(t('constructor')).toBe('constructor')
    expect(t('toString')).toBe('toString')
    expect(t('__proto__')).toBe('__proto__')
  })

  it('returns the key for an empty value, and a value as it is', async () => {
    await loadTestLocale({ Send: '', language_desc: 'Language of the app' })
    expect(t('Send')).toBe('Send')
    expect(t('language_desc')).toBe('Language of the app')
    await loadTestLocale({ Send: 'Senden', Swap: '' }, 'de-DE')
    expect(t('Send')).toBe('Senden')
    expect(t('Swap')).toBe('Swap')
  })

  it('records an absent key as missing, never a present one with an empty value', async () => {
    await loadTestLocale({ 'Empty sentence': '', 'short_key': 'Text' })
    const logSpy = vi.spyOn(console, 'log').mockImplementation(() => {})
    window.recordMissingTranslations(true)
    try {
      expect(t('Empty sentence')).toBe('Empty sentence')
      expect(t('short_key')).toBe('Text')
      expect(logSpy).not.toHaveBeenCalled()
      expect(t('Absent sentence')).toBe('Absent sentence')
      expect(logSpy).toHaveBeenCalledTimes(1)
      expect(logSpy.mock.calls[0][0]).toContain("'Absent sentence'")
    } finally {
      window.recordMissingTranslations(false)
    }
  })
})

describe('tvar', () => {
  it('fills the key\'s placeholders when the value is empty', async () => {
    await loadTestLocale({ 'Page {{ n }}': '', 'Add {{ name }}': 'Hinzufügen: {{ name }}' }, 'de-DE')
    expect(tvar('Page {{ n }}', { n: '5' })).toBe('Page 5')
    expect(tvar('Add {{ name }}', { name: 'BTC' })).toBe('Hinzufügen: BTC')
  })
})

describe('locale storage', () => {
  // These tests import a fresh copy of the module, which installs its own
  // window.recordMissingTranslations and dumpMissingTranslations. The other
  // tests drive the recorder of the statically imported t, so the originals
  // are put back afterwards.
  let recordMissing: typeof window.recordMissingTranslations
  let dumpMissing: typeof window.dumpMissingTranslations
  beforeEach(() => {
    recordMissing = window.recordMissingTranslations
    dumpMissing = window.dumpMissingTranslations
  })
  afterEach(() => {
    window.recordMissingTranslations = recordMissing
    window.dumpMissingTranslations = dumpMissing
  })

  it('removes the dictionary copies earlier builds stored', async () => {
    window.localStorage.setItem('localeLK', JSON.stringify({ terms_intro: 'old text' }))
    window.localStorage.setItem('localeSpecsLK', JSON.stringify({ lang: 'en-US', commitHash: '' }))
    vi.resetModules()
    await vi.importActual<typeof IntlModule>('./intl')
    expect(window.localStorage.getItem('localeLK')).toBeNull()
    expect(window.localStorage.getItem('localeSpecsLK')).toBeNull()
  })

  it('loads when storage throws', async () => {
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => { throw new Error('denied') })
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('denied') })
    vi.resetModules()
    const intl = await vi.importActual<typeof IntlModule>('./intl')
    expect(intl.default('Send')).toBe('Send')
  })
})

describe('tplural', () => {
  it('selects the English form by count and decimals shown', async () => {
    await loadTestLocale(strings, 'en-US')
    expect(tplural('apple', 1, { n: '1' })).toBe('1 apple')
    expect(tplural('apple', 2, { n: '2' })).toBe('2 apples')
    expect(tplural('apple', 0, { n: '0' })).toBe('0 apples')
    // "1.0" is plural in English.
    expect(tplural('apple', 1, { n: '1.0' }, 1)).toBe('1.0 apples')
  })

  it('falls back to the other form when the locale\'s form is missing, without recording a miss', async () => {
    await loadTestLocale(strings, 'pl-PL')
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
    await loadTestLocale(strings, 'ar')
    expect(pluralCategory(0)).toBe('zero')
    expect(pluralCategory(2)).toBe('two')
    expect(tplural('apple', 2, { n: '2' })).toBe('2 apples')
  })
})
