import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import app from './application'
import { CoreNote } from './registry'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'
import { REFRESH_PAUSE_MS, RefreshQueue, WatchEnv, followsHistoryNotes, historyNetworks, watchHistory } from './refresh'

// gate is a request the test finishes by hand.
function gate () {
  let finish: (ok: boolean) => void = () => {}
  const done = new Promise<boolean>(resolve => { finish = resolve })
  return { done, finish }
}

// flush lets resolved promises run their continuations.
const flush = async () => { for (let i = 0; i < 10; i++) await Promise.resolve() }

describe('RefreshQueue', () => {
  beforeEach(() => { vi.useFakeTimers() })
  afterEach(() => { vi.useRealTimers() })

  it('keeps a refresh asked for during one, and runs it once after the pause', async () => {
    const gates: ReturnType<typeof gate>[] = []
    const q = new RefreshQueue({
      refresh: async () => { const g = gate(); gates.push(g); return g.done },
      load: async () => true
    }, () => {})
    q.refresh()
    expect(gates.length).toBe(1)
    q.refresh()
    q.refresh()
    q.refresh()
    expect(gates.length).toBe(1) // not restarted
    gates[0].finish(true)
    await flush()
    expect(gates.length).toBe(1)
    await vi.advanceTimersByTimeAsync(REFRESH_PAUSE_MS - 1)
    expect(gates.length).toBe(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(gates.length).toBe(2) // one, after the pause from the end of the first
    gates[1].finish(true)
    await vi.advanceTimersByTimeAsync(10 * REFRESH_PAUSE_MS)
    expect(gates.length).toBe(2)
  })

  it('finishes every refresh with slow requests and a note every second', async () => {
    let running = 0
    let maxRunning = 0
    let finished = 0
    const starts: number[] = []
    const ends: number[] = []
    const q = new RefreshQueue({
      refresh: async () => {
        running++
        maxRunning = Math.max(maxRunning, running)
        starts.push(Date.now())
        await new Promise(resolve => setTimeout(resolve, 3000)) // a slow read
        running--
        finished++
        ends.push(Date.now())
        return true
      },
      load: async () => true
    }, () => {})
    const notes = setInterval(() => q.refresh(), 1000)
    q.refresh()
    await vi.advanceTimersByTimeAsync(30000)
    clearInterval(notes)
    expect(maxRunning).toBe(1)
    // Every refresh started ran to its end; none was given up for a newer note.
    expect(finished).toBeGreaterThanOrEqual(starts.length - 1)
    expect(finished).toBeGreaterThanOrEqual(7)
    for (let i = 1; i < starts.length; i++) expect(starts[i] - ends[i - 1]).toBeGreaterThanOrEqual(REFRESH_PAUSE_MS)
  })

  it('runs a load asked for during a refresh after it, and a refresh asked for during a load after that', async () => {
    const order: string[] = []
    const gates: ReturnType<typeof gate>[] = []
    const step = (name: string) => async () => {
      order.push(`start ${name}`)
      const g = gate()
      gates.push(g)
      const ok = await g.done
      order.push(`end ${name}`)
      return ok
    }
    const q = new RefreshQueue({ refresh: step('refresh'), load: step('load') }, () => {})
    q.refresh()
    let loaded = false
    q.load().then(() => { loaded = true })
    expect(order).toEqual(['start refresh'])
    gates[0].finish(true)
    await flush()
    expect(order).toEqual(['start refresh', 'end refresh', 'start load'])
    expect(loaded).toBe(false)
    q.refresh()
    gates[1].finish(true)
    await flush()
    expect(loaded).toBe(true)
    // A refresh asked for while no refresh ran is not paused.
    expect(order).toEqual(['start refresh', 'end refresh', 'start load', 'end load', 'start refresh'])
  })

  it('keeps the list after a failed refresh and runs again only on a retry or a new request', async () => {
    const gates: ReturnType<typeof gate>[] = []
    let changes = 0
    const q = new RefreshQueue({
      refresh: async () => { const g = gate(); gates.push(g); return g.done },
      load: async () => true
    }, () => { changes++ })
    q.refresh()
    q.refresh() // asked for during the one that fails
    gates[0].finish(false)
    await flush()
    expect(q.failed).toBe('refresh')
    expect(changes).toBeGreaterThan(0)
    await vi.advanceTimersByTimeAsync(60000)
    expect(gates.length).toBe(1) // never by itself
    q.retry()
    expect(gates.length).toBe(2)
    expect(q.failed).toBe('refresh') // until a refresh succeeds
    gates[1].finish(false)
    await flush()
    expect(q.failed).toBe('refresh')
    q.refresh() // the next event
    expect(gates.length).toBe(3)
    gates[2].finish(true)
    await flush()
    expect(q.failed).toBe(null)
  })

  it('keeps a failed refresh through a later failed load, releasing loads without a request', async () => {
    const calls: string[] = []
    const gates: ReturnType<typeof gate>[] = []
    const step = (name: string) => async () => {
      calls.push(name)
      const g = gate()
      gates.push(g)
      return g.done
    }
    const q = new RefreshQueue({ refresh: step('refresh'), load: step('load') }, () => {})
    q.refresh()
    let released = false
    q.load().then(() => { released = true })
    gates[0].finish(false)
    await flush()
    expect(q.failed).toBe('refresh')
    // The load asked for during the refresh ends without a request.
    expect(released).toBe(true)
    expect(calls).toEqual(['refresh'])
    await q.load()
    expect(calls).toEqual(['refresh'])
    // A retry reads from the top first; its success clears the failure, and
    // loads run again.
    q.retry()
    expect(calls).toEqual(['refresh', 'refresh'])
    expect(q.failed).toBe('refresh')
    gates[1].finish(true)
    await flush()
    expect(q.failed).toBe(null)
    q.load()
    expect(calls).toEqual(['refresh', 'refresh', 'load'])
  })

  it('keeps a failed load through a successful refresh', async () => {
    let loadOK = false
    const q = new RefreshQueue({ refresh: async () => true, load: async () => loadOK }, () => {})
    await q.load()
    await flush()
    expect(q.failed).toBe('load')
    q.refresh()
    await flush()
    expect(q.failed).toBe('load')
    loadOK = true
    q.retry()
    await flush()
    expect(q.failed).toBe(null)
  })

  it('retries a failed load as a load', async () => {
    let loads = 0
    let refreshes = 0
    const q = new RefreshQueue({
      refresh: async () => { refreshes++; return true },
      load: async () => { loads++; return loads > 1 }
    }, () => {})
    await q.load()
    expect(q.failed).toBe('load')
    q.retry()
    await flush()
    expect([loads, refreshes, q.failed]).toEqual([2, 0, null])
  })

  it('discards the work in progress on reset', async () => {
    const gates: ReturnType<typeof gate>[] = []
    const current: (() => boolean)[] = []
    const q = new RefreshQueue({
      refresh: async isCurrent => { current.push(isCurrent); const g = gate(); gates.push(g); return g.done },
      load: async () => true
    }, () => {})
    q.refresh()
    let released = false
    q.load().then(() => { released = true })
    q.reset()
    await flush()
    expect(released).toBe(true) // the queued load is dropped
    expect(current[0]()).toBe(false)
    q.refresh() // a start over does not wait for the discarded read
    expect(gates.length).toBe(2)
    expect(current[1]()).toBe(true)
    gates[0].finish(false) // the discarded read's end changes nothing
    await flush()
    expect(q.failed).toBe(null)
    expect(q.refreshing).toBe(true)
  })
})

// fakeEnv is a WatchEnv the test drives.
function fakeEnv (open = false) {
  let receiver: ((n: CoreNote) => void) | null = null
  const openers = new Set<() => void>()
  const env: WatchEnv = {
    registerNoteFeed: f => { receiver = f; return 'k' },
    unregisterNoteFeed: () => { receiver = null },
    socketOpen: () => open,
    onSocketOpen: f => { openers.add(f); return () => { openers.delete(f) } },
    doc: document
  }
  return {
    env,
    note: (n: Partial<CoreNote> & Record<string, unknown>) => receiver?.(n as CoreNote),
    open: () => { open = true; for (const f of Array.from(openers)) f() },
    listening: () => receiver !== null,
    openers
  }
}

function setVisibility (state: DocumentVisibilityState) {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state })
  document.dispatchEvent(new Event('visibilitychange'))
}

describe('watchHistory', () => {
  afterEach(() => { setVisibility('visible') })

  it('refreshes on every history note without a network list', () => {
    const f = fakeEnv(true)
    const refresh = vi.fn()
    watchHistory({ refresh }, f.env)
    f.note({ type: 'history', networks: [0] })
    f.note({ type: 'walletnote', payload: { route: 'transaction' } })
    f.note({ type: 'history', networks: [60] })
    expect(refresh).toHaveBeenCalledTimes(2)
  })

  it('follows only notes that list one of its networks, network 0 included', () => {
    const f = fakeEnv(true)
    const refresh = vi.fn()
    watchHistory({ refresh, networks: [0] }, f.env)
    f.note({ type: 'history', networks: [60, 966] })
    expect(refresh).not.toHaveBeenCalled()
    f.note({ type: 'history', networks: [0, 60] })
    expect(refresh).toHaveBeenCalledTimes(1)
  })

  it('refreshes on the first opening of the socket only when it was not open', () => {
    const closed = fakeEnv(false)
    const refresh = vi.fn()
    const socketOpened = vi.fn()
    watchHistory({ refresh, socketOpened }, closed.env)
    closed.open()
    closed.open()
    expect([refresh.mock.calls.length, socketOpened.mock.calls.length]).toEqual([1, 1])

    const open = fakeEnv(true)
    const refresh2 = vi.fn()
    watchHistory({ refresh: refresh2, socketOpened }, open.env)
    expect(open.openers.size).toBe(0)
    open.open()
    expect(refresh2).not.toHaveBeenCalled()
  })

  it('refreshes when a hidden page becomes visible, not when it is hidden', () => {
    const f = fakeEnv(true)
    const refresh = vi.fn()
    const stop = watchHistory({ refresh }, f.env)
    setVisibility('hidden')
    expect(refresh).not.toHaveBeenCalled()
    setVisibility('visible')
    expect(refresh).toHaveBeenCalledTimes(1)
    stop()
    setVisibility('hidden')
    setVisibility('visible')
    expect(refresh).toHaveBeenCalledTimes(1)
    expect(f.listening()).toBe(false)
  })

  it('reports a change of the wallet set on any note', () => {
    const f = fakeEnv(true)
    let set = '0,60'
    const changed = vi.fn()
    watchHistory({ refresh: () => {}, walletSet: () => set, walletSetChanged: changed }, f.env)
    f.note({ type: 'balance' })
    expect(changed).not.toHaveBeenCalled()
    set = '0' // a wallet removed: no history note says so
    f.note({ type: 'walletstate' })
    f.note({ type: 'balance' })
    expect(changed).toHaveBeenCalledTimes(1)
  })
})

describe('asset page networks', () => {
  beforeEach(() => {
    resetApp()
    app.user = makeUser([
      makeAsset(0, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0) }),
      makeAsset(60, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60) }),
      makeAsset(966, 'polygon', { unitInfo: makeUnitInfo('POL', 1e9), wallet: makeWallet(966) }),
      makeAsset(60001, 'usdc.eth', {
        unitInfo: makeUnitInfo('USDC', 1e6),
        wallet: makeWallet(60001),
        token: { networkID: 60, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
      }),
      makeAsset(966001, 'usdc.polygon', {
        unitInfo: makeUnitInfo('USDC', 1e6),
        wallet: makeWallet(966001),
        token: { networkID: 966, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
      }),
      makeAsset(128, 'xmr', { unitInfo: makeUnitInfo('XMR', 1e12), wallet: makeWallet(128) })
    ])
    app.prepareTickerAssets()
  })
  afterEach(() => { resetApp() })

  it('follows the parent chains of a token, not its asset IDs', () => {
    expect(historyNetworks(app.tickerMap.USDC).sort((a, b) => a - b)).toEqual([60, 966])
    expect(historyNetworks(app.tickerMap.BTC)).toEqual([0])
  })

  it('leaves Monero out of the history notes', () => {
    expect(followsHistoryNotes(app.tickerMap.XMR)).toBe(false)
    expect(followsHistoryNotes(app.tickerMap.BTC)).toBe(true)
    expect(followsHistoryNotes(app.tickerMap.USDC)).toBe(true)
  })
})
