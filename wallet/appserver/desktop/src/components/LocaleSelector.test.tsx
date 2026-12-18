import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useEffect, useReducer } from 'react'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import t, { resetLocale } from '@caribou/shared/intl'
import { loadTestLocale, resetApp } from '@caribou/shared/testUtils'
import LocaleSelector from './LocaleSelector'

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
  window.fetch = vi.fn(async () => new Response('{"Send":"Wyślij"}', { status: 200 })) as any
})

afterEach(() => {
  window.fetch = realFetch
  cleanup()
  resetLocale()
  vi.restoreAllMocks()
  vi.mocked(postJSON).mockReset()
})

const select = () => screen.getByRole('combobox') as HTMLSelectElement

describe('LocaleSelector', () => {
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
})
