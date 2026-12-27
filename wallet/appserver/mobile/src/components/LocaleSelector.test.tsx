import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useEffect, useReducer } from 'react'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import t, { resetLocale } from '@caribou/shared/intl'
import { loadTestLocale, resetApp } from '@caribou/shared/testUtils'
import { readFileSync } from 'fs'
import { resolve } from 'path'
import LocaleSelector, { autonyms } from './LocaleSelector'
import Settings from './Settings'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

// Shell stands in for the app shell, re-rendering on app.reRender.
function Shell ({ settings }: { settings?: boolean }) {
  const [, tick] = useReducer(x => x + 1, 0)
  useEffect(() => { app.reRender = tick }, [])
  return settings ? <Settings /> : <LocaleSelector />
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

const select = () => screen.getByRole('combobox', { name: 'Language' }) as HTMLSelectElement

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

describe('language names', () => {
  it('names exactly the languages the server has a dictionary for', () => {
    expect(Object.keys(autonyms).sort()).toEqual(dictionaryLanguages().sort())
    expect(dictionaryLanguages()).toHaveLength(6)
  })
})

// failedSwitch switches to pl-PL with a server that takes the language but
// fails to send its dictionary, then checks that the error shows, that the
// refresh after it installs the language the server kept, and that the next
// switch clears the error.
async function failedSwitch (settings: boolean) {
  vi.spyOn(console, 'error').mockImplementation(() => {})
  app.authed = false
  vi.mocked(postJSON).mockResolvedValue({ ok: true })
  vi.mocked(window.fetch).mockResolvedValueOnce(new Response('', { status: 500 }))
  vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/user'
    ? { ok: true, user: null, inited: true, lang: 'pl-PL', langs: app.langs }
    : { ok: false })
  render(<Shell settings={settings} />)
  await act(async () => { fireEvent.change(select(), { target: { value: 'pl-PL' } }) })
  expect(screen.getByRole('alert').textContent).toBe('Could not change the language.')
  expect(getJSON).toHaveBeenCalledWith('/api/user')
  expect(select().value).toBe('pl-PL')
  expect(t('Send')).toBe('Wyślij')

  await act(async () => { fireEvent.change(select(), { target: { value: 'de-DE' } }) })
  expect(screen.queryByRole('alert')).toBeNull()
}

describe('LocaleSelector', () => {
  it('shows the installed language, is disabled during a switch, and follows the switch', async () => {
    let answer!: (v: any) => void
    vi.mocked(postJSON).mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    render(<Shell />)
    expect(select().value).toBe('de-DE')

    fireEvent.change(select(), { target: { value: 'pl-PL' } })
    expect(select().disabled).toBe(true)
    expect(select().value).toBe('de-DE')
    expect(select().parentElement!.classList.contains('disabled')).toBe(true)

    await act(async () => { answer({ ok: true }) })
    expect(select().disabled).toBe(false)
    expect(select().parentElement!.classList.contains('disabled')).toBe(false)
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
    await failedSwitch(false)
  })
})

describe('Settings language row', () => {
  it('shows the installed language, is disabled during a switch, and follows the switch', async () => {
    let answer!: (v: any) => void
    vi.mocked(postJSON).mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    render(<Shell settings />)
    expect(select().value).toBe('de-DE')

    fireEvent.change(select(), { target: { value: 'pl-PL' } })
    expect(select().disabled).toBe(true)
    expect(select().value).toBe('de-DE')

    await act(async () => { answer({ ok: true }) })
    expect(select().disabled).toBe(false)
    expect(select().value).toBe('pl-PL')
    expect(t('Send')).toBe('Wyślij')
  })

  it('stays on the installed language when the switch fails', async () => {
    const logged = vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(postJSON).mockResolvedValueOnce({ ok: false, msg: 'unsupported' })
    render(<Shell settings />)
    await act(async () => { fireEvent.change(select(), { target: { value: 'pl-PL' } }) })
    expect(select().disabled).toBe(false)
    expect(select().value).toBe('de-DE')
    expect(t('Send')).toBe('Senden')
    expect(logged).toHaveBeenCalled()
  })

  it('reports a failed switch and takes up the language the server kept', async () => {
    await failedSwitch(true)
  })
})
