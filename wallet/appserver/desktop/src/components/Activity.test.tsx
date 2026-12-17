import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import ws from '@caribou/shared/ws'
import { CoreNote } from '@caribou/shared/registry'
import { TxType } from '@caribou/shared/tx'
import { StateProcessing, StateSuccess } from '@caribou/shared/intents'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import { getJSON, postJSON } from '@caribou/shared/http'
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

const feedCalls = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/txfeed').map(c => c[1])
const swapCalls = () => vi.mocked(getJSON).mock.calls.filter(c => c[0] === '/api/intents/swaps').length
const note = (n: Record<string, unknown>) => act(async () => { app.notify(n as unknown as CoreNote) })
// settle lets chained requests and the renders between them finish.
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
  await act(async () => { render(<Activity />) })
}

beforeEach(() => {
  resetApp()
  feedRows = Array.from({ length: 30 }, (_, i) => row(`t${i}`, 1000 - i, i % 2 === 0 ? TxType.Receive : TxType.Send))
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
})

describe('desktop Activity', () => {
  it('reads one page of the whole feed and shows ten rows a page', async () => {
    await show()
    expect(feedCalls()).toEqual([{ n: 25, cursor: '' }])
    expect(rowsShown()).toBe(10)
    await act(async () => { fireEvent.click(screen.getByLabelText('Next page')) })
    await act(async () => { fireEvent.click(screen.getByLabelText('Next page')) })
    expect(screen.getByText('Page 3')).toBeTruthy()
    // The third page needs rows past the first request.
    expect(feedCalls()[1]).toEqual({ n: 25, cursor: '24' })
  })

  it('asks for the pill types, and for all types during a search', async () => {
    await show()
    await act(async () => { fireEvent.click(screen.getByText('Sent')) })
    expect(feedCalls()[1]).toEqual({ n: 25, cursor: '', types: [TxType.Send, TxType.SelfSend, TxType.SwapOrSend] })
    const search = screen.getByPlaceholderText('Search transaction ID')
    await act(async () => { fireEvent.change(search, { target: { value: 't1' } }) })
    expect(feedCalls()[2]).toEqual({ n: 100, cursor: '' })
    // The search request scanned the whole feed. A change of the search text
    // alone does not start over, and needs nothing more.
    await act(async () => { fireEvent.change(search, { target: { value: 't12' } }) })
    await settle()
    expect(feedCalls().length).toBe(3)
    expect(rowsShown()).toBe(1)
  })

  it('reads again on a history note and when the socket first opens, fetching the swaps again', async () => {
    await show()
    feedRows.unshift(row('new', 2000))
    await note({ type: 'history', networks: [btcID] })
    expect(feedCalls().length).toBe(2)
    expect(feedCalls()[1]).toEqual({ n: 25, cursor: '' })
    expect(swapCalls()).toBe(1)
    await act(async () => { for (const f of Array.from(ws.openListeners)) f() })
    expect(swapCalls()).toBe(2)
    expect(feedCalls().length).toBe(3)
  })

  it('keeps the rows after a failed refresh and reads again on Retry', async () => {
    await show()
    failFeed = true
    await note({ type: 'history', networks: [btcID] })
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    expect(rowsShown()).toBe(10)
    failFeed = false
    await act(async () => { fireEvent.click(screen.getByText('Retry')) })
    expect(screen.queryByText('Could not update the list.')).toBeNull()
    expect(rowsShown()).toBe(10)
  })

  it('fills a page that a filter left short', async () => {
    feedRows = [...Array.from({ length: 40 }, (_, i) => row(`s${i}`, 1000 - i, TxType.Send)), row('deep', 1, TxType.Receive)]
    await show()
    await act(async () => { fireEvent.click(screen.getByText('Received')) })
    await settle()
    expect(screen.getAllByText(/Received BTC/).length).toBe(1)
    expect(feedCalls().map(c => c.cursor)).toEqual(['', '', '29'])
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

  it('decides on the swaps a note brought while Next loaded', async () => {
    // Ten swap rows fill the first page under Swapped; the rest of the
    // history holds none, so the next page adds no row.
    feedRows = [
      ...Array.from({ length: 10 }, (_, i) => row(`w${i}`, 1000 - i, TxType.Swap)),
      ...Array.from({ length: 30 }, (_, i) => row(`r${i}`, 900 - i))
    ]
    const held: (() => void)[] = []
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
      if (path !== '/api/txfeed') return { ok: true }
      if (body.cursor !== '') await new Promise<void>(resolve => { held.push(resolve) })
      return serveFeed(body)
    })
    await show()
    await act(async () => { fireEvent.click(screen.getByText('Swapped')) })
    await settle()
    await act(async () => { fireEvent.click(screen.getByLabelText('Next page')) })
    expect(held.length).toBe(1)
    // A finished swap arrives above the loaded rows: an eleventh entry.
    await note({ type: 'intentsswap', swap: swapRecord('new', 2000, StateSuccess) })
    for (const release of held.splice(0)) await act(async () => { release() })
    await settle()
    // The swap sorts first, so the second page holds the last swap row.
    expect(screen.getByText('Page 2')).toBeTruthy()
    expect(screen.getAllByText(/Swapped BTC/).length).toBe(1)
  })

  it('does not move a new search to the next page when a Next from the old one ends', async () => {
    // The first page holds 15 rows to find with 'other' and 10 with 'match';
    // more with 'match' lie behind it.
    feedRows = [
      ...Array.from({ length: 15 }, (_, i) => row(`other${i}`, 1000 - i)),
      ...Array.from({ length: 25 }, (_, i) => row(`match${i}`, 900 - i))
    ]
    const held: (() => void)[] = []
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
      if (path !== '/api/txfeed') return { ok: true }
      if (body.cursor !== '') await new Promise<void>(resolve => { held.push(resolve) })
      return serveFeed(body)
    })
    await show()
    const search = screen.getByPlaceholderText('Search transaction ID')
    await act(async () => { fireEvent.change(search, { target: { value: 'match' } }) })
    expect(rowsShown()).toBe(10)
    await act(async () => { fireEvent.click(screen.getByLabelText('Next page')) })
    expect(held.length).toBe(1)
    await act(async () => { fireEvent.change(search, { target: { value: 'other' } }) })
    for (const release of held.splice(0)) await act(async () => { release() })
    await settle()
    expect(screen.getByText('Page 1')).toBeTruthy()
    expect(screen.getAllByText(/Received BTC/).length).toBe(10)
  })
})
