import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import app from './application'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from './testUtils'
import { WalletTransaction } from './registry'
import { TxType } from './tx'
import { IntentsSwap, StateProcessing, StateSuccess } from './intents'
import { ActivityFilter, FeedEntry, TxSource, mergeFeed, mergeSwaps, upsertSwap } from './activity'

const btcID = 0
const ethID = 60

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
    makeAsset(ethID, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID) })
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
