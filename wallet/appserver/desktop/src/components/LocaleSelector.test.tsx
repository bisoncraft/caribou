import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useEffect, useReducer } from 'react'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import t, { resetLocale } from '@caribou/shared/intl'
import { loadTestLocale, resetApp } from '@caribou/shared/testUtils'
import { readFileSync } from 'fs'
import { resolve } from 'path'
import LocaleSelector, { localeData } from './LocaleSelector'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

// Shell stands in for the app shell, re-rendering on app.reRender.
function Shell () {
  const [, tick] = useReducer(x => x + 1, 0)
  useEffect(() => { app.reRender = tick }, [])
  return <LocaleSelector />
}

const realFetch = window.fetch

beforeEach(async () => {
  resetApp()
  await loadTestLocale({ Send: 'Senden' }, 'de-DE')
  app.lang = 'de-DE'
  app.langs = ['de-DE', 'en-US', 'pl-PL']
  window.fetch = vi.fn(async () => new Response('{"Send":"Wyślij"}', { status: 200 })) as any
})

afterEach(() => {
  window.fetch = realFetch
  cleanup()
  resetLocale()
  vi.restoreAllMocks()
  vi.mocked(postJSON).mockReset()
  vi.mocked(getJSON).mockReset()
})

const select = () => screen.getByRole('combobox') as HTMLSelectElement

// dictionaryLanguages reads the language list the server embeds
// (locales/locales.go), so the name table is checked against it.
function dictionaryLanguages (): string[] {
  const src = readFileSync(resolve(__dirname, '../../../locales/locales.go'), 'utf8')
  const m = /var languages = \[\]string\{([^}]*)\}/.exec(src)
  if (!m) throw new Error('language list not found in locales.go')
  const tags: string[] = []
  const quoted = /"([^"]+)"/g
  let q: RegExpExecArray | null
  while ((q = quoted.exec(m[1])) !== null) tags.push(q[1])
  return tags
}

describe('LocaleSelector', () => {
  it('names exactly the languages the server has a dictionary for', () => {
    expect(Object.keys(localeData).sort()).toEqual(dictionaryLanguages().sort())
    expect(dictionaryLanguages()).toHaveLength(6)
  })

  it('offers the server\'s languages by name, a tag without a name as the tag', () => {
    app.langs = ['zh-CN', 'xx-YY', 'de-DE', 'en-US']
    render(<Shell />)
    const options = Array.from(select().options).map(o => [o.value, o.textContent])
    // Which options, regardless of order.
    expect([...options].sort((a, b) => a[0] < b[0] ? -1 : 1)).toEqual([
      ['de-DE', '🇩🇪 Deutsch'],
      ['en-US', '🇺🇸 English'],
      ['xx-YY', 'xx-YY'],
      ['zh-CN', '🇨🇳 中文']
    ])
    // Their order follows the names under the host's collation, which puts
    // 中文 first under a Chinese locale and last under an English one.
    const names = ['Deutsch', 'English', 'xx-YY', '中文'].sort((a, b) => a.localeCompare(b))
    const byName: Record<string, string> = { 'Deutsch': 'de-DE', 'English': 'en-US', 'xx-YY': 'xx-YY', '中文': 'zh-CN' }
    expect(options.map(o => o[0])).toEqual(names.map(n => byName[n]))
  })

  it('offers nothing before the server has listed its languages', () => {
    app.langs = undefined as any
    render(<Shell />)
    expect(select().options).toHaveLength(0)
  })

  it('shows the installed language, is disabled during a switch, and follows the switch', async () => {
    let answer!: (v: any) => void
    vi.mocked(postJSON).mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    render(<Shell />)
    expect(select().value).toBe('de-DE')

    fireEvent.change(select(), { target: { value: 'pl-PL' } })
    expect(select().disabled).toBe(true)
    expect(select().value).toBe('de-DE')

    const picker = vi.fn()
    select().showPicker = picker
    fireEvent.click(select().parentElement!)
    expect(picker).not.toHaveBeenCalled()

    await act(async () => { answer({ ok: true }) })
    expect(select().disabled).toBe(false)
    expect(select().value).toBe('pl-PL')
    expect(t('Send')).toBe('Wyślij')
  })

  it('stays on the installed language when the switch fails', async () => {
    const logged = vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(postJSON).mockResolvedValueOnce({ ok: false, msg: 'unsupported' })
    render(<Shell />)
    await act(async () => { fireEvent.change(select(), { target: { value: 'pl-PL' } }) })
    expect(select().disabled).toBe(false)
    expect(select().value).toBe('de-DE')
    expect(t('Send')).toBe('Senden')
    expect(logged).toHaveBeenCalled()
  })

  it('reports a failed switch and takes up the language the server kept', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    app.authed = false
    // The server takes the language, but its dictionary fails to arrive.
    vi.mocked(postJSON).mockResolvedValueOnce({ ok: true })
    vi.mocked(window.fetch).mockResolvedValueOnce(new Response('', { status: 500 }))
    vi.mocked(getJSON).mockResolvedValueOnce({ ok: true, user: null, inited: true, lang: 'pl-PL', langs: app.langs })
    render(<Shell />)
    await act(async () => { fireEvent.change(select(), { target: { value: 'pl-PL' } }) })
    expect(screen.getByRole('alert').textContent).toBe('Could not change the language.')
    expect(getJSON).toHaveBeenCalledWith('/api/user')
    // The refresh loads the server's language, so the UI matches it.
    expect(select().value).toBe('pl-PL')
    expect(t('Send')).toBe('Wyślij')

    // The next switch clears the error.
    vi.mocked(postJSON).mockResolvedValueOnce({ ok: true })
    await act(async () => { fireEvent.change(select(), { target: { value: 'de-DE' } }) })
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
