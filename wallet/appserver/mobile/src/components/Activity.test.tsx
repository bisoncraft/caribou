import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import ws from '@caribou/shared/ws'
import { CoreNote } from '@caribou/shared/registry'
import { TxType } from '@caribou/shared/tx'
import { StateProcessing, StateSuccess } from '@caribou/shared/intents'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import { getJSON, postJSON } from '@caribou/shared/http'
import { fakeNav, WithNav } from '../navTestUtils'
import Activity from './Activity'

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(),
  getJSON: vi.fn(async () => ({ ok: true, swaps: [] }))
}))

const btcID = 0

function row (id: string, time: number, type: number = TxType.Receive) {
  return {
    type,
    id,
    amount: 1e8,
    fees: 0,
    timestamp: time,
    blockNumber: 1,
    networkID: btcID,
    assetID: btcID,
    additionalData: {},
    isUserOp: false,
    userOpTxID: '',
    confirmed: true,
    rejected: false,
    time
  }
}

// feedRows is the server's history, newest first. The mock pages it as
// /api/txfeed does, with the index of the last row checked as the cursor, and
// checks at most SCAN_LIMIT rows a request.
const SCAN_LIMIT = 30
let feedRows: ReturnType<typeof row>[] = []
let failFeed = false

function serveFeed (body: any) {
  if (failFeed) return { ok: false }
  const start = body.cursor === '' ? 0 : parseInt(body.cursor, 10) + 1
  const txs: ReturnType<typeof row>[] = []
  let last = -1
  for (let i = start; i < feedRows.length && txs.length < body.n && i - start < SCAN_LIMIT; i++) {
    last = i
    if (!body.types || body.types.includes(feedRows[i].type)) txs.push(feedRows[i])
  }
  return {
    ok: true,
    txs,
    cursor: last < 0 ? body.cursor : String(last),
    cursorTime: last < 0 ? 0 : feedRows[last].time,
    more: last + 1 < feedRows.length
  }
}

// observers holds the scroll observers the screen made. inView reports the
// sentinel in view to the newest one, as scrolling to the end would.
let observers: { cb: IntersectionObserverCallback, live: boolean }[] = []
class FakeObserver {
  entry: { cb: IntersectionObserverCallback, live: boolean }
  constructor (cb: IntersectionObserverCallback) {
    this.entry = { cb, live: true }
    observers.push(this.entry)
  }

  observe () {}
  disconnect () { this.entry.live = false }
}
const inView = () => act(async () => {
  const o = observers.filter(o => o.live).pop()
  o?.cb([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver)
})

const feedCalls = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/txfeed').map(c => c[1])
const swapCalls = () => vi.mocked(getJSON).mock.calls.filter(c => c[0] === '/api/intents/swaps').length
const note = (n: Record<string, unknown>) => act(async () => { app.notify(n as unknown as CoreNote) })
const settle = async () => { for (let i = 0; i < 5; i++) await act(async () => {}) }
const rowsShown = () => screen.queryAllByText(/Received BTC|Sent BTC/).length

// swapRecord is a cross-chain swap between assets the user does not hold,
// which shows its destination ticker, BAR.
function swapRecord (depositAddress: string, createdSec: number, state: string) {
  const at = new Date(createdSec * 1000).toISOString()
  return {
    depositAddress,
    state,
    originAssetID: 9001,
    destAssetID: 9002,
    originAsset: 'FOO',
    destAsset: 'BAR',
    atomsIn: 0,
    amountIn: '1',
    amountOut: '2',
    atomsOut: 0,
    recipient: '',
    refundTo: '',
    deadline: at,
    timeEstimate: 0,
    createdAt: at,
    updatedAt: at
  }
}
const swapsShown = () => screen.queryAllByText(/BAR/).length

async function show () {
  await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><Activity /></WithNav>) })
}

beforeEach(() => {
  resetApp()
  observers = []
  vi.stubGlobal('IntersectionObserver', FakeObserver)
  feedRows = Array.from({ length: 60 }, (_, i) => row(`t${i}`, 1000 - i, i % 2 === 0 ? TxType.Receive : TxType.Send))
  failFeed = false
  vi.mocked(postJSON).mockReset()
  vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => path === '/api/txfeed' ? serveFeed(body) : { ok: true })
  vi.mocked(getJSON).mockReset()
  vi.mocked(getJSON).mockImplementation(async () => ({ ok: true, swaps: [] }))
  app.user = makeUser([makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID) })])
  app.prepareTickerAssets()
})

afterEach(() => {
  cleanup()
  resetApp()
  vi.unstubAllGlobals()
})

describe('mobile Activity', () => {
  it('shows every row of a page, and reads the next page when the end scrolls into view', async () => {
    await show()
    expect(feedCalls()).toEqual([{ n: 25, cursor: '' }])
    expect(rowsShown()).toBe(25)
    await inView()
    expect(feedCalls()[1]).toEqual({ n: 25, cursor: '24' })
    expect(rowsShown()).toBe(50)
  })

  it('reads on past pages with no row to show while the end stays in view', async () => {
    feedRows = [...Array.from({ length: 80 }, (_, i) => row(`s${i}`, 1000 - i, TxType.Send)), row('deep', 1, TxType.Receive)]
    await show()
    await act(async () => { fireEvent.click(screen.getByText('Received')) })
    await settle()
    expect(feedCalls()[1]).toEqual({ n: 25, cursor: '', types: [TxType.Receive, TxType.Redeem, TxType.Refund] })
    for (let i = 0; i < 3; i++) await inView()
    expect(feedCalls().slice(2).map(c => c.cursor)).toEqual(['29', '59'])
    expect(screen.getAllByText(/Received BTC/).length).toBe(1)
  })

  it('reads again on a history note, and on the first opening of the socket with the swaps', async () => {
    await show()
    feedRows.unshift(row('new', 2000))
    await note({ type: 'history', networks: [btcID] })
    // Before the reader pages, a refresh reads one page of the normal size.
    expect(feedCalls()[1]).toEqual({ n: 25, cursor: '' })
    expect(rowsShown()).toBe(25)
    expect(swapCalls()).toBe(1)
    await act(async () => { for (const f of Array.from(ws.openListeners)) f() })
    expect(swapCalls()).toBe(2)
    expect(feedCalls().length).toBe(3)
  })

  it('keeps the rows after a failed refresh, stops loading, and reads again on Retry', async () => {
    await show()
    failFeed = true
    await note({ type: 'history', networks: [btcID] })
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    expect(rowsShown()).toBe(25)
    const asked = feedCalls().length
    await inView()
    expect(feedCalls().length).toBe(asked)
    failFeed = false
    await act(async () => { fireEvent.click(screen.getByText('Retry')) })
    expect(screen.queryByText('Could not update the list.')).toBeNull()
    expect(feedCalls().length).toBe(asked + 1)
  })
  it('shows the retry line for a failed swap request, without the empty text, and fetches the swaps again on Retry', async () => {
    feedRows = []
    vi.mocked(getJSON).mockResolvedValueOnce({ ok: false, errMsg: 'network error' })
    await show()
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    expect(screen.queryByText('No transactions yet.')).toBeNull()
    vi.mocked(getJSON).mockResolvedValueOnce({ ok: true, swaps: [swapRecord('done', 900, StateSuccess)] })
    await act(async () => { fireEvent.click(screen.getByText('Retry')) })
    await settle()
    expect(swapCalls()).toBe(2)
    expect(feedCalls().length).toBe(1)
    expect(screen.queryByText('Could not update the list.')).toBeNull()
    expect(swapsShown()).toBeGreaterThan(0)
  })

  it('shows finished swaps only once a page has loaded, and active swaps at once', async () => {
    failFeed = true
    vi.mocked(getJSON).mockResolvedValueOnce({ ok: true, swaps: [swapRecord('live', 2000, StateProcessing), swapRecord('done', 1999, StateSuccess)] })
    await show()
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    const activeOnly = swapsShown()
    expect(activeOnly).toBeGreaterThan(0)
    failFeed = false
    await act(async () => { fireEvent.click(screen.getByText('Retry')) })
    await settle()
    expect(swapsShown()).toBeGreaterThan(activeOnly)
  })

  it('asks for nothing from the end of the list while a load runs', async () => {
    await show()
    const held: (() => void)[] = []
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
      if (path !== '/api/txfeed') return { ok: true }
      await new Promise<void>(resolve => { held.push(resolve) })
      return serveFeed(body)
    })
    await inView()
    for (let i = 0; i < 3; i++) await inView()
    expect(feedCalls().length).toBe(2)
    for (const release of held.splice(0)) await act(async () => { release() })
    await settle()
    expect(feedCalls().length).toBe(2)
    // Armed again once the load has ended.
    await inView()
    expect(feedCalls().length).toBe(3)
  })

  it('asks for nothing from the end of the list while a retried load runs', async () => {
    await show()
    failFeed = true
    await inView()
    expect(feedCalls().length).toBe(2)
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    const held: (() => void)[] = []
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
      if (path !== '/api/txfeed') return { ok: true }
      await new Promise<void>(resolve => { held.push(resolve) })
      return serveFeed(body)
    })
    await act(async () => { fireEvent.click(screen.getByText('Retry')) })
    expect(feedCalls().length).toBe(3)
    for (let i = 0; i < 3; i++) await inView()
    expect(feedCalls().length).toBe(3)
    // The retry fails too: still nothing more until the next Retry.
    for (const release of held.splice(0)) await act(async () => { release() })
    await settle()
    for (let i = 0; i < 3; i++) await inView()
    expect(feedCalls().length).toBe(3)
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
  })

  it('asks for the most rows a request while searching', async () => {
    await show()
    const search = screen.getByPlaceholderText('Search transaction ID')
    await act(async () => { fireEvent.change(search, { target: { value: 't5' } }) })
    await inView()
    expect(feedCalls()[1]).toMatchObject({ n: 100 })
    await act(async () => { fireEvent.change(search, { target: { value: '' } }) })
    await inView()
    expect(feedCalls()[feedCalls().length - 1]).toMatchObject({ n: 25 })
  })
})
