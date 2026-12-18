import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import ws from '@caribou/shared/ws'
import { resetLocale } from '@caribou/shared/intl'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import { App } from './App'

// The wallet screens and the setup wizard are real here: a session end
// followed by a redraw must not render them for a user that is gone, and a
// finished wizard must not come back after a failed state refresh.
vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(async () => ({ ok: true })), getJSON: vi.fn() }))
vi.mock('./components/UnlockForm', () => ({ default: () => <div>unlock form</div> }))

const dicts: Record<string, Record<string, string>> = {
  'en-US': { Portfolio: 'Portfolio' },
  'de-DE': { Portfolio: 'Portfolio (de)' }
}

const realFetch = window.fetch

beforeEach(() => {
  resetApp()
  resetLocale()
  app.lang = undefined as any
  vi.mocked(postJSON).mockResolvedValue({ ok: true })
  vi.spyOn(ws, 'connect').mockImplementation(() => {})
  vi.spyOn(ws, 'disconnect').mockImplementation(() => {})
  window.fetch = vi.fn(async (_addr: any, init: any) =>
    new Response(JSON.stringify(dicts[JSON.parse(init.body)]), { status: 200 })) as any
})

afterEach(() => {
  window.fetch = realFetch
  cleanup()
  vi.restoreAllMocks()
  vi.mocked(getJSON).mockReset()
})

describe('App session end', () => {
  it('shows the unlock screen, not a stale wallet, when the session ends with a language change', async () => {
    const btc = makeAsset(0, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0) })
    const ltc = makeAsset(2, 'ltc', { unitInfo: makeUnitInfo('LTC'), wallet: makeWallet(2) })
    const state = { ok: true, inited: true, termsAccepted: true, langs: ['en-US', 'de-DE'] }
    let user: any = { ...state, lang: 'en-US', user: makeUser([btc, ltc]) }
    vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/user' ? user : { ok: true, revision: '' })
    render(<App />)
    expect(await screen.findByRole('button', { name: /Portfolio/ })).toBeDefined()
    expect(app.tickerList.map(ta => ta.ticker)).toEqual(['BTC', 'LTC'])

    // The server ended the session and its language is now de-DE, so the
    // refresh installs that dictionary and redraws.
    user = { ...state, lang: 'de-DE', user: null }
    await act(async () => { await app.fetchAppState() })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(app.lang).toBe('de-DE')
    expect(screen.getByText('unlock form')).toBeDefined()
    expect(screen.queryByRole('button', { name: /Portfolio/ })).toBeNull()
  })

  it('shows the failure screen, not the wizard, when the refresh after a restore fails', async () => {
    vi.mocked(postJSON).mockResolvedValue({ ok: true, mnemonic: '' })
    let user: any = { ok: true, inited: false, termsAccepted: true, user: null, lang: 'en-US', langs: ['en-US'] }
    vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/user' ? user : { ok: true, revision: '' })
    render(<App />)

    fireEvent.click(await screen.findByRole('button', { name: 'Restore from seed' }))
    fireEvent.change(screen.getByLabelText('Recovery seed'), { target: { value: 'abandon '.repeat(11) + 'about' } })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Continue' })) })

    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'hunter2hunter2' } })
    fireEvent.change(screen.getByLabelText('Confirm password'), { target: { value: 'hunter2hunter2' } })
    user = { ok: false, errMsg: 'HTTP 500' }
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Continue' })) })

    const retry = screen.getByRole('button', { name: 'Retry' })
    expect(vi.mocked(postJSON).mock.calls.filter(([addr]) => addr === '/api/init')).toHaveLength(1)
    expect(screen.queryByLabelText('Recovery seed')).toBeNull()
    expect(screen.queryByLabelText('Password')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Continue' })).toBeNull()

    const realLocation = window.location
    const reload = vi.fn()
    Object.defineProperty(window, 'location', { configurable: true, value: { ...realLocation, reload } })
    try {
      fireEvent.click(retry)
      expect(reload).toHaveBeenCalledTimes(1)
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: realLocation })
    }
  })
})
