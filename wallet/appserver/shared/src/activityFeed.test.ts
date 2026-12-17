import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import app from './application'
import { CoreNote } from './registry'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from './testUtils'
import { TxType } from './tx'
import { IntentsSwap, StateProcessing, StateSuccess } from './intents'
import { ActivityFeed, FEED_REFRESH_ROWS, FeedEntry, FeedPage, FeedRequest, FeedTx, SwapList, feedEntries, feedTypes } from './activity'
import { REFRESH_PAUSE_MS, WatchEnv, watchHistory } from './refresh'

vi.mock('./http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

const btcID = 0
const ethID = 60
const unknownID = 424242

function row (id: string, time: number, type: number = TxType.Send, assetID = btcID): FeedTx {
  return {
    type,
    id,
    amount: 1,
    fees: 0,
    timestamp: time,
    blockNumber: 0,
    networkID: assetID,
    assetID,
    additionalData: {},
    isUserOp: false,
    userOpTxID: '',
    confirmed: true,
    rejected: false,
    time
  } as FeedTx
}

function swap (depositAddress: string, createdSec: number, state = StateSuccess): IntentsSwap {
  const at = new Date(createdSec * 1000).toISOString()
  return {
    depositAddress,
    state,
    originAssetID: btcID,
    destAssetID: ethID,
    originAsset: 'BTC',
    destAsset: 'ETH',
    atomsIn: 0,
    amountIn: '',
    amountOut: '',
    atomsOut: 0,
    recipient: '',
    refundTo: '',
    deadline: at,
    timeEstimate: 0,
    createdAt: at,
    updatedAt: at
  }
}

// FakeServer pages its rows as /api/txfeed does: newest first by time, ties
// by network and ID; a cursor is the position of the last row checked, and a
// page resumes strictly after it, so it still works when that row moved or
// went away. A page ends at n matching rows or after scanLimit rows checked.
class FakeServer {
  rows: FeedTx[] = []
  scanLimit = 2000
  requests: FeedRequest[] = []
  fail = false
  // manual holds each request until release is called.
  manual = false
  private held: (() => void)[] = []

  static key (r: { time: number, networkID: number, id: string }): [number, number, string] {
    return [r.time, r.networkID, r.id]
  }

  // before reports whether position a comes before b in feed order.
  static before (a: [number, number, string], b: [number, number, string]): boolean {
    if (a[0] !== b[0]) return a[0] > b[0]
    if (a[1] !== b[1]) return a[1] < b[1]
    return a[2] < b[2]
  }

  page (req: FeedRequest): FeedPage {
    const sorted = this.rows.slice().sort((a, b) => FakeServer.before(FakeServer.key(a), FakeServer.key(b)) ? -1 : 1)
    const after = req.cursor ? JSON.parse(req.cursor) as [number, number, string] : null
    const rest = after ? sorted.filter(r => FakeServer.before(after, FakeServer.key(r))) : sorted
    const n = Math.min(req.n, FEED_REFRESH_ROWS)
    const txs: FeedTx[] = []
    let last: FeedTx | null = null
    let scanned = 0
    for (const r of rest) {
      if (txs.length >= n || scanned >= this.scanLimit) break
      scanned++
      last = r
      if (!req.types || req.types.includes(r.type)) txs.push({ ...r })
    }
    const lastIdx = last ? rest.indexOf(last) : -1
    return {
      txs,
      cursor: last ? JSON.stringify(FakeServer.key(last)) : (req.cursor ?? ''),
      cursorTime: last ? last.time : 0,
      more: lastIdx + 1 < rest.length
    }
  }

  fetch = async (req: FeedRequest): Promise<FeedPage | null> => {
    this.requests.push({ ...req, types: req.types ? [...req.types] : null })
    if (this.manual) await new Promise<void>(resolve => { this.held.push(resolve) })
    if (this.fail) return null
    return this.page(req)
  }

  // release lets the oldest held request answer.
  async release () {
    this.held.shift()?.()
    await flush()
  }

  heldCount () { return this.held.length }
}

const flush = async () => { for (let i = 0; i < 20; i++) await Promise.resolve() }

function newFeed (server: FakeServer, pageRows = 5) {
  return new ActivityFeed({ pageRows, onChange: () => {}, fetchPage: server.fetch })
}

const ids = (feed: { rows: FeedTx[] }) => feed.rows.map(r => r.id)
const entryIDs = (entries: FeedEntry[]) => entries.map(e => e.tx ? e.tx.tx.id : `swap:${e.swap?.depositAddress}`)

beforeEach(() => {
  resetApp()
  app.user = makeUser([
    makeAsset(btcID, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID) }),
    makeAsset(ethID, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID) })
  ])
  app.prepareTickerAssets()
})

afterEach(() => {
  resetApp()
  vi.useRealTimers()
})

describe('feedTypes', () => {
  it('leaves the list out for All and during a search, and lists the pill types otherwise', () => {
    expect(feedTypes('all', '')).toBe(null)
    expect(feedTypes('sent', ' abc ')).toBe(null)
    expect(feedTypes('sent', '')).toEqual([TxType.Send, TxType.SelfSend, TxType.SwapOrSend])
    expect(feedTypes('received', '')).toEqual([TxType.Receive, TxType.Redeem, TxType.Refund])
    expect(feedTypes('swapped', '')).toEqual([TxType.Swap])
  })
})

describe('ActivityFeed', () => {
  it('reads one page first, then pages by the cursor, in server order', async () => {
    const server = new FakeServer()
    server.rows = [9, 8, 7, 6, 5, 4, 3].map(t => row(`r${t}`, t * 100))
    const feed = newFeed(server, 3)
    feed.startOver(null)
    await flush()
    expect(ids(feed)).toEqual(['r9', 'r8', 'r7'])
    expect(feed.more).toBe(true)
    await feed.queue.load()
    await feed.queue.load()
    expect(ids(feed)).toEqual(['r9', 'r8', 'r7', 'r6', 'r5', 'r4', 'r3'])
    expect(feed.more).toBe(false)
    expect(server.requests.map(r => r.cursor)).toEqual(['', JSON.stringify([700, 0, 'r7']), JSON.stringify([400, 0, 'r4'])])
  })

  it('pages through several pages without a match', async () => {
    const server = new FakeServer()
    server.scanLimit = 3
    server.rows = [
      ...[20, 19, 18, 17, 16, 15, 14, 13, 12, 11].map(t => row(`send${t}`, t, TxType.Send)),
      row('swap2', 2, TxType.Swap), row('swap1', 1, TxType.Swap)
    ]
    const feed = newFeed(server, 5)
    feed.startOver([TxType.Swap])
    await flush()
    expect(ids(feed)).toEqual([])
    expect(feed.more).toBe(true)
    for (let i = 0; i < 10 && feed.more; i++) await feed.queue.load()
    expect(ids(feed)).toEqual(['swap2', 'swap1'])
    // Each empty page still moved the cursor down.
    const times = server.requests.slice(1).map(r => JSON.parse(r.cursor)[0])
    expect(times).toEqual([18, 15, 12])
    for (const r of server.requests) expect(r.types).toEqual([TxType.Swap])
  })

  it('hides a row whose asset is unknown, which still counts for paging', async () => {
    const server = new FakeServer()
    server.rows = [row('a', 30), row('stray', 20, TxType.Send, unknownID), row('b', 10)]
    const feed = newFeed(server, 2)
    feed.startOver(null)
    await flush()
    expect(ids(feed)).toEqual(['a', 'stray'])
    expect(entryIDs(feedEntries(feed, [], 'all', ''))).toEqual(['a'])
    await feed.queue.load()
    expect(entryIDs(feedEntries(feed, [], 'all', ''))).toEqual(['a', 'b'])
  })

  it('reads a pending row that moved from below the cursor to above it when mined', async () => {
    const server = new FakeServer()
    server.rows = [row('top', 500), row('mid', 400), row('low', 300), row('pending', 100)]
    const feed = newFeed(server, 2)
    feed.startOver(null)
    await flush()
    expect(ids(feed)).toEqual(['top', 'mid'])
    // Mined: its block time is later than the time it was stored.
    server.rows[3] = row('pending', 600)
    await feed.queue.load()
    expect(ids(feed)).toEqual(['top', 'mid', 'low']) // paging cannot return it
    feed.queue.refresh()
    await flush()
    expect(ids(feed)).toEqual(['pending', 'top', 'mid', 'low'])
  })

  it('reads once after a single note following the first page, and no more', async () => {
    vi.useFakeTimers()
    const server = new FakeServer()
    server.rows = [5, 4, 3, 2, 1].map(t => row(`r${t}`, t))
    const feed = newFeed(server, 2)
    feed.startOver(null)
    await flush()
    expect(server.requests.length).toBe(1)
    server.rows.push(row('new', 9))
    feed.queue.refresh()
    await flush()
    expect(server.requests.length).toBe(2)
    // Without a target, a refresh reads one page of the normal size.
    expect(server.requests[1]).toEqual({ n: 2, types: null, cursor: '' })
    expect(ids(feed)).toEqual(['new', 'r5'])
    await vi.advanceTimersByTimeAsync(10 * REFRESH_PAUSE_MS)
    expect(server.requests.length).toBe(2)
  })

  it('reads one page on each refresh before the reader pages, from an empty first page', async () => {
    vi.useFakeTimers()
    const server = new FakeServer()
    const feed = newFeed(server, 25)
    feed.startOver(null)
    await flush()
    expect(feed.loaded).toBe(true)
    expect(feed.rows).toEqual([])
    // An import lands after the first, empty page.
    for (let t = 1; t <= 501; t++) server.rows.push(row(`r${t}`, t))
    for (let i = 0; i < 10; i++) {
      const before = server.requests.length
      feed.queue.refresh()
      await vi.advanceTimersByTimeAsync(REFRESH_PAUSE_MS)
      expect(server.requests.slice(before)).toEqual([{ n: 25, types: null, cursor: '' }])
    }
    expect(feed.rows.length).toBe(25)
  })

  it('reads one page on a refresh over unchanged rows that share a time', async () => {
    const server = new FakeServer()
    for (let i = 0; i < 501; i++) server.rows.push(row(`r${String(i).padStart(3, '0')}`, 100))
    const feed = newFeed(server, 25)
    feed.startOver(null)
    await flush()
    feed.queue.refresh()
    await flush()
    expect(server.requests.length).toBe(2)
    expect(ids(feed)).toEqual(server.rows.slice(0, 25).map(r => r.id))
  })

  it('reads no more pages on ten refreshes than on the first, deep in the list', async () => {
    const server = new FakeServer()
    for (let t = 1000; t > 0; t--) server.rows.push(row(`r${t}`, t))
    const feed = newFeed(server, 25)
    feed.startOver(null)
    await flush()
    for (let i = 0; i < 9; i++) await feed.queue.load() // 250 rows read
    expect(feed.rows.length).toBe(250)
    const pagesPer: number[] = []
    for (let i = 0; i < 10; i++) {
      // A new row on top before each refresh shifts the pages it reads, so a
      // target that followed the refresh would sink a little each time.
      server.rows.push(row(`new${i}`, 2000 + i))
      const before = server.requests.length
      feed.queue.refresh()
      await flush()
      pagesPer.push(server.requests.length - before)
      expect(feed.rows.length).toBe(300)
    }
    expect(pagesPer).toEqual(Array(10).fill(3)) // 300 rows: past the target, not further
    // Paging resumes where the last refresh stopped.
    await feed.queue.load()
    expect(server.requests[server.requests.length - 1].cursor).toBe(JSON.stringify([711, 0, 'r711']))
  })

  it('makes a load asked for during a refresh send the cursor the refresh left', async () => {
    const server = new FakeServer()
    for (let t = 150; t > 0; t--) server.rows.push(row(`r${t}`, t))
    const feed = newFeed(server, 10)
    feed.startOver(null)
    await flush()
    await feed.queue.load() // the target is now at r131
    server.manual = true
    feed.queue.refresh()
    const loading = feed.queue.load()
    expect(server.heldCount()).toBe(1) // the load waits for the refresh
    await server.release()
    expect(feed.rows.length).toBe(100) // one refresh page passed the target
    expect(server.heldCount()).toBe(1)
    expect(server.requests[server.requests.length - 1].cursor).toBe(JSON.stringify([51, 0, 'r51']))
    await server.release()
    await loading
    expect(feed.rows.length).toBe(110)
  })

  it('keeps the rows after a failed refresh and reads again on a retry', async () => {
    vi.useFakeTimers()
    const server = new FakeServer()
    server.rows = [row('a', 2), row('b', 1)]
    const feed = newFeed(server, 5)
    feed.startOver(null)
    await flush()
    server.fail = true
    server.rows.unshift(row('new', 3))
    feed.queue.refresh()
    await flush()
    expect(feed.queue.failed).toBe('refresh')
    expect(ids(feed)).toEqual(['a', 'b'])
    const asked = server.requests.length
    await vi.advanceTimersByTimeAsync(60000)
    expect(server.requests.length).toBe(asked)
    server.fail = false
    feed.queue.retry()
    await flush()
    expect(feed.queue.failed).toBe(null)
    expect(ids(feed)).toEqual(['new', 'a', 'b'])
  })

  it('starts over on a new filter, discarding a refresh still running', async () => {
    const server = new FakeServer()
    server.rows = [row('send', 2, TxType.Send), row('recv', 1, TxType.Receive)]
    const feed = newFeed(server, 5)
    feed.startOver(null)
    await flush()
    server.manual = true
    feed.queue.refresh()
    feed.startOver([TxType.Receive])
    expect(feed.rows).toEqual([])
    expect(server.heldCount()).toBe(2)
    await server.release() // the discarded refresh answers first
    expect(feed.loaded).toBe(false)
    await server.release()
    expect(ids(feed)).toEqual(['recv'])
  })
})

describe('feedEntries', () => {
  // A page ends at n rows (the first reason) or at the scan limit (the
  // second). Either way, a finished swap at the cursor's time waits until no
  // more rows exist, since a transaction on the next page could belong above
  // it; one later than the cursor's time shows.
  for (const reason of ['rows', 'scan limit'] as const) {
    it(`places swaps by the time at the cursor when a page ends at its ${reason}`, async () => {
      const server = new FakeServer()
      server.rows = [row('a', 50, TxType.Send), row('b', 40, TxType.Receive), row('c', 30, TxType.Send), row('d', 20, TxType.Send)]
      const types = reason === 'rows' ? null : [TxType.Send]
      if (reason === 'scan limit') server.scanLimit = 2
      const feed = newFeed(server, 2)
      feed.startOver(types)
      await flush()
      expect(feed.cursorTime).toBe(40)
      const swaps = [swap('above', 45), swap('at', 40), swap('below', 35), swap('live', 10, StateProcessing)]
      expect(entryIDs(feedEntries(feed, swaps, 'all', ''))).toEqual(['a', 'swap:above', ...(reason === 'rows' ? ['b'] : [])])
      while (feed.more) await feed.queue.load()
      const all = entryIDs(feedEntries(feed, swaps, 'all', ''))
      expect(all).toEqual(reason === 'rows'
        ? ['a', 'swap:above', 'b', 'swap:at', 'swap:below', 'c', 'd']
        : ['a', 'swap:above', 'swap:at', 'swap:below', 'c', 'd'])
    })
  }

  it('puts a transaction before a swap at the same time', () => {
    const feed = { rows: [row('tx', 40)], cursorTime: 40, more: false, loaded: true }
    expect(entryIDs(feedEntries(feed, [swap('s', 40)], 'all', ''))).toEqual(['tx', 'swap:s'])
  })

  it('searches the loaded rows and swaps without moving the boundary', () => {
    const feed = { rows: [row('abc1', 50), row('xyz', 40)], cursorTime: 40, more: true, loaded: true }
    const deep = { ...swap('abc-deep', 30), depositTxID: 'abc9' }
    expect(entryIDs(feedEntries(feed, [swap('abc-top', 45), deep], 'sent', 'ABC'))).toEqual(['abc1', 'swap:abc-top'])
  })

  it('shows no finished swap before a page has loaded', () => {
    const feed = { rows: [], cursorTime: 0, more: false, loaded: false }
    expect(entryIDs(feedEntries(feed, [swap('s', 10)], 'all', ''))).toEqual([])
    expect(entryIDs(feedEntries(feed, [swap('s', 10)], 'all', 'S'))).toEqual([])
  })

  it('shows swaps under All and Swapped only', () => {
    const feed = { rows: [row('a', 50)], cursorTime: 50, more: false, loaded: true }
    expect(entryIDs(feedEntries(feed, [swap('s', 10)], 'sent', ''))).toEqual(['a'])
    expect(entryIDs(feedEntries(feed, [swap('s', 10)], 'swapped', ''))).toEqual(['a', 'swap:s'])
  })
})

// fakeEnv is a WatchEnv the test drives, with the socket not yet open.
function fakeEnv () {
  let receiver: ((n: CoreNote) => void) | null = null
  const openers = new Set<() => void>()
  const env: WatchEnv = {
    registerNoteFeed: f => { receiver = f; return 'k' },
    unregisterNoteFeed: () => { receiver = null },
    socketOpen: () => false,
    onSocketOpen: f => { openers.add(f); return () => { openers.delete(f) } },
    doc: document
  }
  return {
    env,
    note: (n: Record<string, unknown>) => receiver?.(n as unknown as CoreNote),
    open: () => { for (const f of Array.from(openers)) f() }
  }
}

describe('the Activity feed with its triggers', () => {
  it('reads a store that landed before the socket was up when it opens', async () => {
    const server = new FakeServer()
    server.rows = [row('old', 1)]
    const feed = newFeed(server)
    const f = fakeEnv()
    watchHistory({ refresh: () => feed.queue.refresh() }, f.env)
    feed.startOver(null)
    await flush()
    server.rows.push(row('early', 2)) // its note went nowhere
    expect(ids(feed)).toEqual(['old'])
    f.open()
    await flush()
    expect(ids(feed)).toEqual(['early', 'old'])
  })

  it('fetches the swaps again on the opening, keeping one a note updated during the request', async () => {
    const answers: ((s: IntentsSwap[]) => void)[] = []
    const list = new SwapList(() => {}, () => new Promise(resolve => { answers.push(resolve) }))
    const f = fakeEnv()
    watchHistory({ refresh: () => {}, socketOpened: () => { list.fetch() } }, f.env)
    const first = list.fetch()
    answers[0]([swap('a', 10, StateProcessing), swap('b', 20, StateProcessing)])
    await first
    // a finished before the socket was up, and sends no further note.
    f.open()
    list.upsert(swap('b', 20, StateSuccess)) // noted during the second request
    answers[1]([swap('a', 10, StateSuccess), swap('b', 20, StateProcessing)])
    await flush()
    const states = Object.fromEntries(list.swaps.map(s => [s.depositAddress, s.state]))
    expect(states).toEqual({ a: StateSuccess, b: StateSuccess })
  })

  it('starts over when a wallet is removed', async () => {
    const server = new FakeServer()
    server.rows = [row('btc', 2, TxType.Send, btcID), row('eth', 1, TxType.Send, ethID)]
    const feed = newFeed(server)
    const f = fakeEnv()
    let set = '0,60'
    watchHistory({ refresh: () => feed.queue.refresh(), walletSet: () => set, walletSetChanged: () => feed.startOver(null) }, f.env)
    feed.startOver(null)
    await flush()
    expect(ids(feed)).toEqual(['btc', 'eth'])
    server.rows = server.rows.filter(r => r.assetID !== ethID)
    set = '0'
    f.note({ type: 'walletstate' })
    await flush()
    expect(ids(feed)).toEqual(['btc'])
    expect(server.requests[server.requests.length - 1].cursor).toBe('')
  })
})
