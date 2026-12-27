import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app, { bootDeadlineMS } from '@caribou/shared/application'
import ws from '@caribou/shared/ws'
import t, { resetLocale } from '@caribou/shared/intl'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import { reportActivity } from './activity'
import { App } from './App'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))
vi.mock('./components/MainFrame', () => ({ default: () => <div>main frame</div> }))
vi.mock('./components/UnlockForm', () => ({ default: ({ setUnlocked }: { setUnlocked: () => void }) => <button type="button" onClick={setUnlocked}>unlock form</button> }))
vi.mock('./components/InitWizard', () => ({ default: () => <div>init wizard</div> }))

const realFetch = window.fetch
// localeStatus is the status /api/locale answers with.
let localeStatus = 200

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
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.mocked(postJSON).mockReset()
  vi.mocked(getJSON).mockReset()
})

describe('App', () => {
  it('shows the unlock form when the server ends the session, but not on a failed request', async () => {
    const state = { ok: true, inited: true, termsAccepted: true, lang: 'en-US', langs: ['en-US'] }
    let user: any = { ...state, user: makeUser([]) }
    vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/user' ? user : { ok: true, revision: 'abcdef0123' })
    render(<App />)
    expect(await screen.findByText('main frame')).toBeDefined()

    // A failed request keeps the last good state, in the shell and in app,
    // and leaves the socket alone.
    const disconnects = vi.mocked(ws.disconnect).mock.calls.length
    user = { ok: false, errMsg: 'network error' }
    await act(async () => { await app.fetchAppState() })
    expect(screen.queryByText('main frame')).not.toBeNull()
    expect(app.user).not.toBeNull()
    expect(app.authed).toBe(true)
    expect(app.langs).toEqual(['en-US'])
    expect(vi.mocked(ws.disconnect).mock.calls.length).toBe(disconnects)

    // So the next answer without a user still ends the session.
    user = { ...state, user: null }
    await act(async () => { await app.fetchAppState() })
    expect(screen.queryByText('unlock form')).not.toBeNull()
    expect(app.authed).toBe(false)
    expect(vi.mocked(ws.disconnect).mock.calls.length).toBe(disconnects + 1)
  })

  it('shows the failure screen when the refresh after unlocking fails', async () => {
    const state = { ok: true, inited: true, termsAccepted: true, lang: 'en-US', langs: ['en-US'] }
    vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/user' ? { ...state, user: null } : { ok: true, revision: '' })
    render(<App />)
    expect(await screen.findByText('unlock form')).toBeDefined()
    vi.mocked(getJSON).mockResolvedValue({ ok: false, errMsg: 'network error' })
    await act(async () => { fireEvent.click(screen.getByText('unlock form')) })
    expect(vi.mocked(getJSON)).toHaveBeenLastCalledWith('/api/user')
    expect(screen.getByRole('button', { name: 'Retry' })).toBeDefined()
    expect(screen.queryByText('unlock form')).toBeNull()
    expect(screen.queryByText('init wizard')).toBeNull()
  })
})

describe('App startup', () => {
  const state = { ok: true, inited: true, termsAccepted: true, lang: 'en-US', langs: ['en-US'] }

  // serve answers /api/user with user and /api/buildinfo with build.
  const serve = (user: any, build: any = { ok: true, revision: 'abcdef0123' }) =>
    vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/user' ? user : build)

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
      expect(screen.queryByText('main frame')).toBeNull()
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

  it('shows the failure screen when the first navigation fails', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    window.history.replaceState(null, '', '/')
    vi.spyOn(window.history, 'pushState').mockImplementation(() => { throw new DOMException('denied', 'SecurityError') })
    serve({ ...state, user: makeUser([]) })
    render(<App />)
    expect(await screen.findByRole('button', { name: 'Retry' })).toBeDefined()
    expect(screen.queryByText('main frame')).toBeNull()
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
    expect(await screen.findByText('main frame')).toBeDefined()
    expect(vi.mocked(getJSON).mock.calls.filter(([addr]) => addr === '/api/user')).toHaveLength(1)
    expect(ws.handlers.notify).toHaveLength(1)
    expect(app.tickerList.map(ta => ta.ticker)).toEqual(['BTC'])
    expect(app.lang).toBe('en-US')
    expect(t('Send')).toBe('Send (en)')
    expect(routesAtConnect).toEqual([[1, 1]])
  })
})

describe('reportActivity', () => {
  it('reports at most every 30 seconds, and only unlocked with auto-lock on', () => {
    vi.useFakeTimers()
    app.authed = true
    app.appSettings.autoLockMinutes = 0
    const stop = reportActivity()
    fireEvent.mouseMove(window)
    expect(postJSON).not.toHaveBeenCalled()

    app.appSettings.autoLockMinutes = 15
    fireEvent.mouseMove(window)
    fireEvent.keyDown(window)
    expect(postJSON).toHaveBeenCalledTimes(1)
    expect(postJSON).toHaveBeenCalledWith('/api/activity')

    vi.advanceTimersByTime(30 * 1000)
    fireEvent.keyDown(window)
    expect(postJSON).toHaveBeenCalledTimes(2)

    vi.advanceTimersByTime(30 * 1000)
    app.authed = false
    fireEvent.keyDown(window)
    app.authed = true
    stop()
    fireEvent.keyDown(window)
    expect(postJSON).toHaveBeenCalledTimes(2)
  })
})
