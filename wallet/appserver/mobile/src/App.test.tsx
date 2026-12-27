import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON } from '@caribou/shared/http'
import app, { bootDeadlineMS } from '@caribou/shared/application'
import ws from '@caribou/shared/ws'
import t, { resetLocale } from '@caribou/shared/intl'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import { App } from './App'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))
vi.mock('./components/Portfolio', () => ({ default: () => <div>portfolio</div> }))
vi.mock('./components/UnlockForm', () => ({ default: () => <div>unlock form</div> }))
vi.mock('./components/InitWizard', () => ({ default: () => <div>init wizard</div> }))
vi.mock('./components/TermsScreen', () => ({ default: () => <div>terms</div> }))

const realFetch = window.fetch
// localeStatus is the status /api/locale answers with.
let localeStatus = 200

const state = { ok: true, inited: true, termsAccepted: true, lang: 'en-US', langs: ['en-US'] }

// serve answers /api/user with user and /api/buildinfo with build.
const serve = (user: any, build: any = { ok: true, revision: 'abcdef0123' }) =>
  vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/user' ? user : build)

beforeEach(() => {
  resetApp()
  resetLocale()
  app.lang = undefined as any
  localeStatus = 200
  vi.spyOn(ws, 'connect').mockImplementation(() => {})
  vi.spyOn(ws, 'disconnect').mockImplementation(() => {})
  window.fetch = vi.fn(async () => new Response(localeStatus === 200 ? '{"Send":"Send (en)"}' : 'internal error', { status: localeStatus })) as any
})

afterEach(() => {
  window.fetch = realFetch
  cleanup()
  vi.restoreAllMocks()
  vi.mocked(getJSON).mockReset()
})

describe('App startup', () => {
  const failures: [string, () => void][] = [
    ['a failed /api/user', () => serve({ ok: false, errMsg: 'network error' })],
    ['a state with no language', () => serve({ ...state, lang: undefined, user: null })],
    ['a language the server does not list', () => serve({ ...state, lang: 'fr-FR', user: null })],
    ['a failed dictionary for an unlocked wallet', () => { localeStatus = 500; serve({ ...state, user: makeUser([]) }) }]
  ]
  for (const [name, setup] of failures) {
    it(`shows the failure screen, untranslated, on ${name}`, async () => {
      vi.spyOn(console, 'error').mockImplementation(() => {})
      setup()
      render(<App />)
      const retry = await screen.findByRole('button', { name: 'Retry' })
      expect(retry.closest('[lang="en"]')).not.toBeNull()
      expect(screen.getByRole('alert').textContent).toBe('Could not load Caribou.')
      expect(screen.queryByText('unlock form')).toBeNull()
      expect(screen.queryByText('portfolio')).toBeNull()
    })
  }

  it('reloads the page on Retry', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    serve({ ok: false, errMsg: 'network error' })
    const realLocation = window.location
    const reload = vi.fn()
    Object.defineProperty(window, 'location', { configurable: true, value: { ...realLocation, reload } })
    try {
      render(<App />)
      fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
      expect(reload).toHaveBeenCalledTimes(1)
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: realLocation })
    }
  })

  it('shows the failure screen when startup has no answer within the deadline', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.useFakeTimers()
    try {
      vi.mocked(getJSON).mockImplementation((addr: string) => addr === '/api/user' ? new Promise(() => {}) : Promise.resolve({ ok: true, revision: '' }))
      render(<App />)
      await vi.advanceTimersByTimeAsync(bootDeadlineMS)
      expect(screen.getByRole('button', { name: 'Retry' })).toBeDefined()
    } finally {
      vi.useRealTimers()
    }
  })

  it('starts without build info', async () => {
    serve({ ...state, user: null }, { ok: false, errMsg: 'HTTP 500' })
    render(<App />)
    expect(await screen.findByText('unlock form')).toBeDefined()
  })

  it('boots once after a failed attempt: one /api/user request, one notify route, tickers prepared', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    ws.handlers = {}
    // The socket must open with its routes already registered.
    const routesAtConnect: number[][] = []
    vi.mocked(ws.connect).mockImplementation(() => {
      routesAtConnect.push([ws.handlers.notify?.length ?? 0, ws.handlers.close?.length ?? 0])
    })
    serve({ ok: false, errMsg: 'network error' })
    render(<App />)
    await screen.findByRole('button', { name: 'Retry' })
    cleanup()
    vi.mocked(getJSON).mockReset()

    const btc = makeAsset(0, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0) })
    serve({ ...state, user: makeUser([btc]) })
    render(<App />)
    expect(await screen.findByText('portfolio')).toBeDefined()
    expect(vi.mocked(getJSON).mock.calls.filter(([addr]) => addr === '/api/user')).toHaveLength(1)
    expect(ws.handlers.notify).toHaveLength(1)
    expect(app.tickerList.map(ta => ta.ticker)).toEqual(['BTC'])
    expect(app.lang).toBe('en-US')
    expect(t('Send')).toBe('Send (en)')
    expect(routesAtConnect).toEqual([[1, 1]])
  })
})
