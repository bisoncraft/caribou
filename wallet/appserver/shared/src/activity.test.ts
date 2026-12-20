import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import app from './application'
import { getJSON, postJSON } from './http'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'
import { WalletTransaction } from './registry'
import { TxType } from './tx'
import { IntentsSwap, intentsUnavailableCode, StateDepositFailed, StateExpired, StateProcessing, StateRefunded, StateSuccess } from './intents'
import { FeedEntry, SwapList, TxSource, classFeed, fetchSources, loadClassFeed, loadMoreSources, upsertSwap } from './activity'

vi.mock('./http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

const btcID = 0
const ethID = 60
const xautID = 60001

function tx (id: string, assetID: number, type: number, timestamp: number, recipient?: string): WalletTransaction {
  return {
    type,
    id,
    amount: 1,
    fees: 0,
    timestamp,
    blockNumber: 0,
    networkID: assetID,
    assetID,
    recipient,
    additionalData: {},
    isUserOp: false,
    userOpTxID: '',
    confirmed: timestamp !== 0
  } as WalletTransaction
}

function swap (depositAddress: string, createdSec: number, state = StateSuccess, extra: Partial<IntentsSwap> = {}): IntentsSwap {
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
    updatedAt: at,
    ...extra
  }
}

// sources builds the per-ticker source map from (ticker, txs, more) triples.
function sources (...specs: [string, WalletTransaction[], boolean][]): Map<string, TxSource> {
  const m = new Map<string, TxSource>()
  for (const [ticker, txs, more] of specs) m.set(ticker, { ta: app.tickerMap[ticker], txs, more })
  return m
}

// ids names each feed entry: a transaction by txid, a swap by deposit address.
function ids (feed: FeedEntry[]): string[] {
  return feed.map(e => e.tx ? e.tx.tx.id : `swap:${e.swap?.depositAddress}`)
}

beforeEach(() => {
  resetApp()
  app.user = makeUser([
    makeAsset(btcID, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID) }),
    makeAsset(ethID, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID) }),
    makeAsset(xautID, 'xaut.eth', {
      unitInfo: makeUnitInfo('XAUT', 1e6),
      wallet: makeWallet(xautID),
      assetClass: 'Gold',
      token: { networkID: ethID, name: 'Tether Gold', unitInfo: makeUnitInfo('XAUT', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
    })
  ])
  app.prepareTickerAssets()
})

afterEach(() => { resetApp() })

describe('the per-ticker merge of the Gold view', () => {
  // classFeed selecting every asset shows the merge itself. BTC holds a
  // mempool send and two confirmed txs; ETH holds a receive, an exotic
  // approval, and a swap deposit; two swap records, one still active, which
  // classFeed pins first.
  const all = () => true
  const btcTxs = () => [
    tx('btc-mempool', btcID, TxType.Send, 0),
    tx('btc-send', btcID, TxType.Send, 900),
    tx('btc-redeem', btcID, TxType.Redeem, 500)
  ]
  const ethTxs = () => [
    tx('eth-recv', ethID, TxType.Receive, 800),
    tx('eth-approve', ethID, TxType.ApproveToken, 700),
    tx('eth-swap', ethID, TxType.Swap, 600)
  ]
  const swaps = () => [
    swap('dep-done', 650, StateSuccess, { depositTxID: 'BTC-DEPOSIT' }),
    swap('dep-live', 950, StateProcessing)
  ]

  const tests: { name: string, btcMore: boolean, ethMore: boolean, want: string[] }[] = [
    {
      name: 'fully loaded: newest first, mempool on top',
      btcMore: false,
      ethMore: false,
      want: ['swap:dep-live', 'btc-mempool', 'btc-send', 'eth-recv', 'eth-approve', 'swap:dep-done', 'eth-swap', 'btc-redeem']
    },
    {
      // ETH has more history below 600, so anything older than 600 could
      // still be preceded by unfetched ETH rows and is held back.
      name: 'watermark hides rows below the deepest incomplete source',
      btcMore: false,
      ethMore: true,
      want: ['swap:dep-live', 'btc-mempool', 'btc-send', 'eth-recv', 'eth-approve', 'swap:dep-done', 'eth-swap']
    },
    {
      // The watermark is the newest boundary among incomplete sources.
      name: 'watermark takes the newest incomplete boundary',
      btcMore: true,
      ethMore: true,
      want: ['swap:dep-live', 'btc-mempool', 'btc-send', 'eth-recv', 'eth-approve', 'swap:dep-done', 'eth-swap']
    }
  ]

  for (const tt of tests) {
    it(tt.name, () => {
      const src = sources(['BTC', btcTxs(), tt.btcMore], ['ETH', ethTxs(), tt.ethMore])
      expect(ids(classFeed(src, swaps(), all, 100))).toEqual(tt.want)
    })
  }

  it('skips an all-mempool source when computing the watermark', () => {
    const src = sources(
      ['BTC', [tx('btc-mempool', btcID, TxType.Send, 0)], true],
      ['ETH', [tx('eth-old', ethID, TxType.Receive, 100)], false]
    )
    expect(ids(classFeed(src, [], all, 100))).toEqual(['btc-mempool', 'eth-old'])
  })

  it('drops a transaction whose asset is not in the ticker group', () => {
    const src = sources(['BTC', [tx('stray', ethID, TxType.Send, 100)], false])
    expect(classFeed(src, [], all, 100)).toEqual([])
  })
})

describe('SwapList', () => {
  it('replaces the list with a fetch, except the swaps a note updated during it', async () => {
    let finish: (s: IntentsSwap[] | null) => void = () => {}
    const list = new SwapList(() => {}, () => new Promise(resolve => { finish = resolve }))
    list.swaps = [swap('gone', 10), swap('a', 100, StateProcessing)]
    const done = list.fetch()
    list.upsert(swap('b', 50, StateSuccess))
    finish([swap('a', 100, StateSuccess), swap('b', 50, StateProcessing), swap('c', 20)])
    await done
    expect(list.swaps.map(s => [s.depositAddress, s.state])).toEqual([['b', StateSuccess], ['a', StateSuccess], ['c', StateSuccess]])
  })

  it('keeps the list when the request fails', async () => {
    const list = new SwapList(() => {}, async () => null)
    list.swaps = [swap('a', 100, StateProcessing)]
    await list.fetch()
    expect(list.swaps.map(s => s.depositAddress)).toEqual(['a'])
  })

  it('tells a failed request from a session without the swap engine', async () => {
    const get = vi.mocked(getJSON)
    const list = new SwapList(() => {})
    expect([list.loaded, list.failed]).toEqual([false, false])
    // A request that got no answer leaves the list unknown.
    get.mockResolvedValueOnce({ ok: false, errMsg: 'network error' })
    expect(await list.fetch()).toBe(false)
    expect([list.loaded, list.failed]).toEqual([false, true])
    get.mockResolvedValueOnce({ ok: true, swaps: [swap('a', 100)] })
    expect(await list.fetch()).toBe(true)
    expect([list.loaded, list.failed]).toEqual([true, false])
    // A database error after a good list keeps that list.
    get.mockResolvedValueOnce({ ok: false, msg: 'error reading swap records' })
    expect(await list.fetch()).toBe(false)
    expect(list.swaps.map(s => s.depositAddress)).toEqual(['a'])
    expect([list.loaded, list.failed]).toEqual([true, true])
    // Only the unavailable engine's code means no swaps.
    get.mockResolvedValueOnce({ ok: false, msg: 'cross-chain swap engine not available', code: intentsUnavailableCode })
    expect(await list.fetch()).toBe(true)
    expect(list.swaps).toEqual([])
    expect([list.loaded, list.failed]).toEqual([true, false])
  })

  it('upserts a record to the front without duplicating it', () => {
    const prev = [swap('a', 100), swap('b', 50, StateProcessing)]
    const next = upsertSwap(prev, swap('b', 50, StateSuccess))
    expect(next.map(s => [s.depositAddress, s.state])).toEqual([['b', StateSuccess], ['a', StateSuccess]])
  })
})

describe('fetchSources', () => {
  const post = vi.mocked(postJSON)
  beforeEach(() => {
    post.mockReset()
    post.mockImplementation(async (_path: string, body: any) => ({ ok: true, txs: [tx(`${body.ticker}-1`, 0, TxType.Receive, 1)], moreAvailable: false }))
  })

  it('fetches only the tickers the filter keeps', async () => {
    const got = await fetchSources(10, ta => ta.assetClass === 'Gold')
    expect(Array.from(got?.keys() ?? [])).toEqual(['XAUT'])
    expect(post.mock.calls.map(c => c[1])).toEqual([{ ticker: 'XAUT', n: 10, past: true }])
  })
})

describe('classFeed', () => {
  const isGold = (assetID: number) => assetID === xautID
  // XAUT holds a plain receive, the payout of a purchase and the deposit of a
  // sale. The swaps: the purchase (done), the sale (refunded), one still
  // running, an expired quote and a failed deposit for gold, and a BTC to ETH
  // swap that does not touch gold.
  const xautTxs = () => [
    tx('xaut-payout', xautID, TxType.Receive, 900),
    tx('xaut-sale-deposit', xautID, TxType.Send, 800, 'dep-sale'),
    tx('xaut-recv', xautID, TxType.Receive, 500)
  ]
  const gold = (extra: Partial<IntentsSwap>) => ({ destAssetID: xautID, destAsset: 'XAUT', ...extra })
  const swaps = () => [
    swap('dep-buy', 880, StateSuccess, gold({ destinationTxs: ['xaut-payout'] })),
    swap('dep-sale', 790, StateRefunded, { originAssetID: xautID, originAsset: 'XAUT' }),
    swap('dep-live', 100, StateProcessing, gold({})),
    swap('dep-expired', 950, StateExpired, gold({})),
    swap('dep-failed-deposit', 940, StateDepositFailed, gold({})),
    swap('dep-other', 990, StateSuccess)
  ]

  it('keeps swaps touching the class, legs folded into them, running swaps first', () => {
    const feed = classFeed(sources(['XAUT', xautTxs(), false]), swaps(), isGold, 5)
    expect(ids(feed)).toEqual(['swap:dep-live', 'swap:dep-buy', 'swap:dep-sale', 'xaut-recv'])
  })

  it('stops at n', () => {
    const feed = classFeed(sources(['XAUT', xautTxs(), false]), swaps(), isGold, 2)
    expect(ids(feed)).toEqual(['swap:dep-live', 'swap:dep-buy'])
  })

  it('drops entries below the watermark of a source with more history', () => {
    const feed = classFeed(sources(['XAUT', xautTxs().slice(0, 2), true]), swaps(), isGold, 5)
    expect(ids(feed)).toEqual(['swap:dep-live', 'swap:dep-buy'])
  })
})

describe('loadMoreSources', () => {
  const post = vi.mocked(postJSON)
  // history serves each ticker's rows newest first. Like the server, a request
  // with a refID returns a page that begins with the refID transaction.
  const history: Record<string, WalletTransaction[]> = {
    BTC: [500, 400, 300, 200, 100].map(ts => tx(`btc-${ts}`, btcID, TxType.Send, ts)),
    ETH: [450, 350, 250].map(ts => tx(`eth-${ts}`, ethID, TxType.Receive, ts))
  }
  beforeEach(() => {
    post.mockReset()
    post.mockImplementation(async (_path: string, body: any) => {
      const rows = history[body.ticker] ?? []
      const start = body.refID ? rows.findIndex(t => t.id === body.refID) : 0
      if (start < 0) return { ok: false }
      return { ok: true, txs: rows.slice(start, start + body.n), moreAvailable: start + body.n < rows.length }
    })
  })

  const loadedIDs = (sources: Map<string, TxSource>, ticker: string) => (sources.get(ticker)?.txs ?? []).map(t => t.id)

  it('pages through each source without repeating the cursor row', async () => {
    const sources = await fetchSources(2, () => true) as Map<string, TxSource>
    for (let i = 0; i < 10 && Array.from(sources.values()).some(s => s.more); i++) {
      await loadMoreSources(sources, 2, () => true)
    }
    expect(loadedIDs(sources, 'BTC')).toEqual(history.BTC.map(t => t.id))
    expect(loadedIDs(sources, 'ETH')).toEqual(history.ETH.map(t => t.id))
    expect(sources.get('BTC')?.more).toBe(false)
  })

  it('resumes from the last loaded row on its network', async () => {
    const sources = await fetchSources(2, () => true) as Map<string, TxSource>
    await loadMoreSources(sources, 2, () => true)
    expect(post).toHaveBeenCalledWith('/api/txhistoryticker', expect.objectContaining({ ticker: 'BTC', refID: 'btc-400', refNetwork: btcID, past: true }))
  })

  it('reports no progress for a page that holds only the cursor row', async () => {
    // A batch of one returns the cursor alone: nothing is added and the
    // cursor does not move, so a caller stops paging.
    const sources = await fetchSources(1, () => true) as Map<string, TxSource>
    expect(await loadMoreSources(sources, 1, () => true)).toBe(false)
    expect(loadedIDs(sources, 'BTC')).toEqual(['btc-500'])
  })

  // pageFrom serves BTC pages keyed by refID and fails anything else.
  const pageFrom = (pages: Record<string, { txs: WalletTransaction[], more: boolean }>) =>
    post.mockImplementation(async (_path: string, body: any) => {
      const p = body.ticker === 'BTC' ? pages[body.refID] : undefined
      return p ? { ok: true, txs: p.txs, moreAvailable: p.more } : { ok: false }
    })

  it('keeps paging when the cursor row moved to the top', async () => {
    const [A, B, P, Z] = [tx('A', btcID, TxType.Send, 300), tx('B', btcID, TxType.Send, 200), tx('P', btcID, TxType.Send, 100), tx('Z', btcID, TxType.Send, 50)]
    // P was stored again and is now the newest row, so the page from P
    // repeats every loaded row. Progress is a moved cursor, not a new row.
    const movedP = tx('P', btcID, TxType.Send, 400)
    pageFrom({ P: { txs: [movedP, A, B], more: true }, B: { txs: [B, Z], more: false } })
    const srcs = sources(['BTC', [A, B, P], true])
    expect(await loadMoreSources(srcs, 3, () => true)).toBe(true)
    expect(loadedIDs(srcs, 'BTC')).toEqual(['P', 'A', 'B'])
    expect(await loadMoreSources(srcs, 3, () => true)).toBe(true)
    expect(loadedIDs(srcs, 'BTC')).toEqual(['P', 'A', 'B', 'Z'])
    expect(srcs.get('BTC')?.more).toBe(false)
  })

  it('ends on the last row the server sent, so the watermark keeps what was read', async () => {
    // p was pending when loaded and has since been mined at 150: the page
    // from a returns it below b. The source must end on p, not b, or the
    // watermark hides p and the swap at 175.
    const pending = tx('p', btcID, TxType.Send, 0)
    const a = tx('a', btcID, TxType.Receive, 300)
    pageFrom({ a: { txs: [a, tx('b', btcID, TxType.Receive, 200), tx('p', btcID, TxType.Send, 150)], more: true } })
    const srcs = sources(['BTC', [pending, a], true])
    await loadMoreSources(srcs, 3, () => true)
    expect(loadedIDs(srcs, 'BTC')).toEqual(['a', 'b', 'p'])
    expect(ids(classFeed(srcs, [swap('dep-mid', 175)], () => true, 100))).toEqual(['a', 'b', 'swap:dep-mid', 'p'])
  })

  it('pages from a row whose variant cannot be resolved, network 0 included', async () => {
    // The cursor's network comes from the row itself, not from its variant.
    const odd = { ...tx('odd', 99999, TxType.Send, 300), networkID: 0 }
    pageFrom({ odd: { txs: [odd, tx('next', btcID, TxType.Send, 200)], more: false } })
    const srcs = sources(['BTC', [odd], true])
    expect(await loadMoreSources(srcs, 2, () => true)).toBe(true)
    expect(post).toHaveBeenCalledWith('/api/txhistoryticker', expect.objectContaining({ refID: 'odd', refNetwork: 0 }))
    expect(loadedIDs(srcs, 'BTC')).toEqual(['odd', 'next'])
  })
})

describe('loadClassFeed', () => {
  const post = vi.mocked(postJSON)
  const isGold = (assetID: number) => assetID === xautID
  const isGoldTicker = (ta: { assetClass: string }) => ta.assetClass === 'Gold'
  // The first batch holds only the legs of two purchases; receives follow in
  // the second.
  const legs = [tx('leg-1', xautID, TxType.Receive, 900), tx('leg-2', xautID, TxType.Receive, 800)]
  const later = [1, 2, 3, 4, 5].map(i => tx(`recv-${i}`, xautID, TxType.Receive, 700 - i))
  const swaps = [
    swap('dep-1', 900, StateSuccess, { destAssetID: xautID, destinationTxs: ['leg-1'] }),
    swap('dep-2', 800, StateSuccess, { destAssetID: xautID, destinationTxs: ['leg-2'] })
  ]
  beforeEach(() => {
    post.mockReset()
    post.mockImplementation(async (_path: string, body: any) => body.refID
      ? { ok: true, txs: later, moreAvailable: false }
      : { ok: true, txs: legs, moreAvailable: true })
  })

  it('loads further batches until n entries survive the folding', async () => {
    const sources = await loadClassFeed(isGoldTicker, isGold, swaps, 5, 2, () => true)
    expect(post).toHaveBeenCalledTimes(2)
    expect(ids(classFeed(sources, swaps, isGold, 5))).toEqual(['swap:dep-1', 'swap:dep-2', 'recv-1', 'recv-2', 'recv-3'])
  })

  it('stops after the first batch when it already fills the feed', async () => {
    await loadClassFeed(isGoldTicker, isGold, swaps, 2, 2, () => true)
    expect(post).toHaveBeenCalledTimes(1)
  })

  it('stops when superseded', async () => {
    await loadClassFeed(isGoldTicker, isGold, swaps, 5, 2, () => false)
    expect(post).toHaveBeenCalledTimes(1)
  })
})
