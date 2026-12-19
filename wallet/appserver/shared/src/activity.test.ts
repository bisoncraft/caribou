import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import app from './application'
import { postJSON } from './http'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'
import { CoreNote, WalletTransaction } from './registry'
import { TxType } from './tx'
import { IntentsSwap, StateDepositFailed, StateExpired, StateProcessing, StateRefunded, StateSuccess } from './intents'
import { ActivityFilter, FeedEntry, TxSource, classFeed, fetchSources, loadClassFeed, mergeFeed, mergeSwaps, refetchesTxList, upsertSwap } from './activity'

vi.mock('./http', () => ({ postJSON: vi.fn() }))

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

describe('mergeFeed', () => {
  // Shared fixture: BTC holds a mempool send and two confirmed txs; ETH holds
  // a receive, an exotic approval, and a swap deposit; two swap records, one
  // still active.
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

  const tests: { name: string, filter: ActivityFilter, query: string, btcMore: boolean, ethMore: boolean, want: string[] }[] = [
    {
      name: 'all, fully loaded: newest first, mempool on top, active swap excluded',
      filter: 'all',
      query: '',
      btcMore: false,
      ethMore: false,
      want: ['btc-mempool', 'btc-send', 'eth-recv', 'eth-approve', 'swap:dep-done', 'eth-swap', 'btc-redeem']
    },
    {
      name: 'sent',
      filter: 'sent',
      query: '',
      btcMore: false,
      ethMore: false,
      want: ['btc-mempool', 'btc-send']
    },
    {
      name: 'received includes redeems',
      filter: 'received',
      query: '',
      btcMore: false,
      ethMore: false,
      want: ['eth-recv', 'btc-redeem']
    },
    {
      name: 'swapped includes swap records',
      filter: 'swapped',
      query: '',
      btcMore: false,
      ethMore: false,
      want: ['swap:dep-done', 'eth-swap']
    },
    {
      // ETH has more history below 600, so anything older than 600 could
      // still be preceded by unfetched ETH rows and is held back.
      name: 'watermark hides rows below the deepest incomplete source',
      filter: 'all',
      query: '',
      btcMore: false,
      ethMore: true,
      want: ['btc-mempool', 'btc-send', 'eth-recv', 'eth-approve', 'swap:dep-done', 'eth-swap']
    },
    {
      // The watermark is the newest boundary among incomplete sources.
      name: 'watermark takes the newest incomplete boundary',
      filter: 'all',
      query: '',
      btcMore: true,
      ethMore: true,
      want: ['btc-mempool', 'btc-send', 'eth-recv', 'eth-approve', 'swap:dep-done', 'eth-swap']
    },
    {
      // A search overrides both the filter and the watermark.
      name: 'query overrides filter and watermark',
      filter: 'sent',
      query: ' BTC-REDEEM ',
      btcMore: false,
      ethMore: true,
      want: ['btc-redeem']
    },
    {
      name: 'query matches a swap by a leg txid',
      filter: 'all',
      query: 'btc-deposit',
      btcMore: false,
      ethMore: false,
      want: ['swap:dep-done']
    }
  ]

  for (const tt of tests) {
    it(tt.name, () => {
      const src = sources(['BTC', btcTxs(), tt.btcMore], ['ETH', ethTxs(), tt.ethMore])
      expect(ids(mergeFeed(src, swaps(), tt.filter, tt.query))).toEqual(tt.want)
    })
  }

  it('skips an all-mempool source when computing the watermark', () => {
    const src = sources(
      ['BTC', [tx('btc-mempool', btcID, TxType.Send, 0)], true],
      ['ETH', [tx('eth-old', ethID, TxType.Receive, 100)], false]
    )
    expect(ids(mergeFeed(src, [], 'all', ''))).toEqual(['btc-mempool', 'eth-old'])
  })

  it('drops a transaction whose asset is not in the ticker group', () => {
    const src = sources(['BTC', [tx('stray', ethID, TxType.Send, 100)], false])
    expect(mergeFeed(src, [], 'all', '')).toEqual([])
  })

  it('relates a deposit transaction to its swap', () => {
    const src = sources(['BTC', [tx('btc-deposit', btcID, TxType.Send, 650)], false])
    const feed = mergeFeed(src, [swap('dep-done', 650, StateSuccess, { depositTxID: 'BTC-DEPOSIT' })], 'all', '')
    const row = feed.find(e => e.tx)
    expect(row?.tx?.swapRelation?.role).toBe('deposit')
    expect(row?.tx?.swapRelation?.swap.depositAddress).toBe('dep-done')
  })
})

describe('swap record merging', () => {
  it('keeps note-delivered records over a stale fetch', () => {
    const live = swap('a', 100, StateSuccess)
    const merged = mergeSwaps([live], [swap('a', 100, StateProcessing), swap('b', 50)])
    expect(merged.map(s => [s.depositAddress, s.state])).toEqual([['a', StateSuccess], ['b', StateSuccess]])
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

  it('fetches every active ticker without a filter', async () => {
    const got = await fetchSources(20)
    expect(Array.from(got.keys()).sort()).toEqual(['BTC', 'ETH', 'XAUT'])
    expect(post.mock.calls.map(c => c[1].ticker).sort()).toEqual(['BTC', 'ETH', 'XAUT'])
    for (const c of post.mock.calls) expect(c[1]).toMatchObject({ n: 20, past: true })
  })

  it('fetches only the tickers the filter keeps', async () => {
    const got = await fetchSources(10, ta => ta.assetClass === 'Gold')
    expect(Array.from(got.keys())).toEqual(['XAUT'])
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

describe('refetchesTxList', () => {
  const usdcEthID = 60001
  const usdcPolygonID = 966001
  const base = { topic: '', subject: '', details: '', severity: 0, stamp: 0, acked: false, id: '', data: {} }
  const walletNote = (assetID: number, route: string): CoreNote =>
    ({ ...base, type: 'walletnote', payload: { route, assetID } }) as CoreNote
  const syncNote = (assetID: number, synced: boolean): CoreNote =>
    ({
      ...base,
      type: 'walletsync',
      assetID,
      syncStatus: { synced, targetHeight: 100, startingBlocks: 0, blocks: synced ? 100 : 50, txs: undefined },
      syncProgress: synced ? 1 : 0.5
    }) as CoreNote

  it('refetches on a transaction note', () => {
    expect(refetchesTxList(walletNote(btcID, 'transaction'))).toBe(true)
  })

  it('ignores other wallet note routes and other note types', () => {
    expect(refetchesTxList(walletNote(btcID, 'balanceWarning'))).toBe(false)
    expect(refetchesTxList({ ...base, type: 'balance' } as CoreNote)).toBe(false)
  })

  it('refetches on a sync note that reports the wallet synced', () => {
    expect(refetchesTxList(syncNote(btcID, true))).toBe(true)
  })

  it('ignores a sync note that reports the wallet syncing', () => {
    expect(refetchesTxList(syncNote(btcID, false))).toBe(false)
    expect(refetchesTxList(syncNote(btcID, false), [btcID])).toBe(false)
  })

  it('ignores notes for an asset outside the list', () => {
    expect(refetchesTxList(syncNote(ethID, true), [btcID])).toBe(false)
    expect(refetchesTxList(walletNote(ethID, 'transaction'), [btcID])).toBe(false)
  })

  it('refetches for any variant of a multi-variant asset', () => {
    const variants = [usdcEthID, usdcPolygonID]
    expect(refetchesTxList(syncNote(usdcPolygonID, true), variants)).toBe(true)
    expect(refetchesTxList(walletNote(usdcEthID, 'transaction'), variants)).toBe(true)
    expect(refetchesTxList(syncNote(btcID, true), variants)).toBe(false)
  })
})
