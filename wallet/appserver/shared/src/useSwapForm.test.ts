import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { ChangeEvent } from 'react'
import app from './application'
import { getJSON, postJSON } from './http'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from './testUtils'
import { IntentsAsset, IntentsPreview } from './intents'
import { useSwapForm, UseSwapFormOptions } from './useSwapForm'

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

vi.mock('./http', () => ({ getJSON: vi.fn(), postJSON: vi.fn() }))

const catalog: IntentsAsset[] = [
  { assetID: 0, symbol: 'btc', intentsID: 'btc', decimals: 8, atomDecimals: 8, priceUSD: 100000, walletReady: true },
  { assetID: 60, symbol: 'eth', intentsID: 'eth', decimals: 18, atomDecimals: 9, priceUSD: 3000, walletReady: true },
  { assetID: 2, symbol: 'ltc', intentsID: 'ltc', decimals: 8, atomDecimals: 8, priceUSD: 100, walletReady: true }
]

function balance (available: number) {
  return { available, immature: 0, locked: 0, stamp: '', other: {} }
}

function previewFor (atomsOut: number): IntentsPreview {
  return {
    atomsIn: 5e7,
    atomsOut,
    minAtomsOut: atomsOut - 1000,
    minAtomsIn: 0,
    amountInUSD: '',
    amountOutUSD: '',
    timeEstimate: 120,
    appFees: [],
    refundFee: '',
    withdrawFee: ''
  }
}

// deferred returns a promise and its resolver, for responses a test releases
// out of order.
function deferred<T> () {
  let release: (v: T) => void = () => {}
  const promise = new Promise<T>(resolve => { release = resolve })
  return { promise, resolve: (v: T) => release(v) }
}

function typed (v: string) {
  return { target: { value: v } } as ChangeEvent<HTMLInputElement>
}

// flush lets resolved fetches settle and their state updates apply.
async function flush () {
  await act(async () => { await Promise.resolve() })
}

async function renderForm (opts: Partial<UseSwapFormOptions> = {}) {
  const onExecuted = vi.fn()
  const hook = renderHook(() => useSwapForm({ liveView: 'form', onExecuted, ...opts }))
  await flush()
  return { ...hook, onExecuted }
}

beforeEach(() => {
  vi.useFakeTimers()
  localStorage.clear()
  resetApp()
  app.user = makeUser([
    // BTC: 0.5 * 100k = 50k; ETH: 2 * 3k = 6k; LTC: unfunded.
    makeAsset(0, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0, { balance: balance(5e7) }) }),
    makeAsset(60, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60, { balance: balance(2e9) }) }),
    makeAsset(2, 'ltc', { unitInfo: makeUnitInfo('LTC'), wallet: makeWallet(2) })
  ])
  vi.mocked(getJSON).mockResolvedValue({ ok: true, assets: catalog })
  vi.mocked(postJSON).mockImplementation(async (path: string) => {
    if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
    return { ok: false }
  })
})

afterEach(() => {
  vi.useRealTimers()
  vi.mocked(getJSON).mockReset()
  vi.mocked(postJSON).mockReset()
  resetApp()
})

describe('useSwapForm pair selection', () => {
  it('defaults to the two most valuable ready wallets', async () => {
    const { result } = await renderForm()
    expect(result.current.sellID).toBe(0)
    expect(result.current.buyID).toBe(60)
  })

  it('restores the last-used pair', async () => {
    localStorage.setItem('intentsPair', JSON.stringify({ sellID: 2, buyID: 0 }))
    const { result } = await renderForm()
    expect(result.current.sellID).toBe(2)
    expect(result.current.buyID).toBe(0)
  })

  it('puts a requested held asset on the sell side', async () => {
    const { result } = await renderForm({ ticker: 'eth' })
    expect(result.current.sellID).toBe(60)
    expect(result.current.buyID).toBe(0)
  })

  it('puts a requested unfunded asset on the buy side', async () => {
    const { result } = await renderForm({ ticker: 'LTC' })
    expect(result.current.sellID).toBe(0)
    expect(result.current.buyID).toBe(2)
  })

  describe('a launch to get a fee coin the wallet lacks', () => {
    // BTC $1,000, LTC $100, ETH empty, and two Ethereum tokens: XAUT
    // $5,000, of the Gold class, and USDC $2,000.
    const feeCatalog: IntentsAsset[] = [
      ...catalog,
      { assetID: 1001, symbol: 'xaut.eth', intentsID: 'xaut', decimals: 6, atomDecimals: 6, priceUSD: 5000, walletReady: true },
      { assetID: 1002, symbol: 'usdc.eth', intentsID: 'usdc', decimals: 6, atomDecimals: 6, priceUSD: 1, walletReady: true }
    ]
    function fund ({ btc = 1e6, ltc = 1e8, eth = 0, usdc = 2000e6 } = {}) {
      app.user = makeUser([
        makeAsset(0, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0, { balance: balance(btc) }) }),
        makeAsset(60, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60, { balance: balance(eth) }) }),
        makeAsset(2, 'ltc', { unitInfo: makeUnitInfo('LTC'), wallet: makeWallet(2, { balance: balance(ltc) }) }),
        makeAsset(1001, 'xaut.eth', { unitInfo: makeUnitInfo('XAUT', 1e6), wallet: makeWallet(1001, { balance: balance(1e6) }), token: { networkID: 60 } as any, assetClass: 'Gold' }),
        makeAsset(1002, 'usdc.eth', { unitInfo: makeUnitInfo('USDC', 1e6), wallet: makeWallet(1002, { balance: balance(usdc) }), token: { networkID: 60 } as any })
      ])
      vi.mocked(getJSON).mockResolvedValue({ ok: true, assets: feeCatalog })
    }

    it('pays with the most valuable asset that can pay its own fee and is not on the focus chain', async () => {
      fund()
      const { result } = await renderForm({ ticker: 'eth' })
      expect(result.current.buyID).toBe(60)
      expect(result.current.sellID).toBe(0)
    })

    it('keeps a stored sell side that can pay its own fee', async () => {
      fund()
      localStorage.setItem('intentsPair', JSON.stringify({ sellID: 2, buyID: 0 }))
      const { result } = await renderForm({ ticker: 'eth' })
      expect(result.current.buyID).toBe(60)
      expect(result.current.sellID).toBe(2)
    })

    it('replaces a stored sell side with no balance, though its fee coin is funded, passing over gold', async () => {
      fund({ ltc: 0, eth: 1e8, usdc: 0 })
      localStorage.setItem('intentsPair', JSON.stringify({ sellID: 1002, buyID: 0 }))
      const { result } = await renderForm({ ticker: 'ltc' })
      expect(result.current.buyID).toBe(2)
      // XAUT is worth more, but gold has its own Sell dialog.
      expect(result.current.sellID).toBe(0)
    })

    it('keeps the sell side as it was when nothing else qualifies', async () => {
      fund({ btc: 0, ltc: 0 })
      localStorage.setItem('intentsPair', JSON.stringify({ sellID: 1002, buyID: 0 }))
      const { result } = await renderForm({ ticker: 'eth' })
      expect(result.current.buyID).toBe(60)
      expect(result.current.sellID).toBe(1002)
    })
  })

  describe('a trade for dollars', () => {
    // BTC $1,000, ETH $300, and two Ethereum dollar coins of the Cash class:
    // USDT $5,000 and USDC $2,000.
    const cashCatalog: IntentsAsset[] = [
      ...catalog,
      { assetID: 1002, symbol: 'usdc.eth', intentsID: 'usdc', decimals: 6, atomDecimals: 6, priceUSD: 1, walletReady: true },
      { assetID: 1003, symbol: 'usdt.eth', intentsID: 'usdt', decimals: 6, atomDecimals: 6, priceUSD: 1, walletReady: true }
    ]
    beforeEach(() => {
      app.user = makeUser([
        makeAsset(0, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0, { balance: balance(1e6) }) }),
        makeAsset(60, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60, { balance: balance(1e8) }) }),
        makeAsset(2, 'ltc', { unitInfo: makeUnitInfo('LTC'), wallet: makeWallet(2) }),
        makeAsset(1002, 'usdc.eth', { unitInfo: makeUnitInfo('USDC', 1e6), wallet: makeWallet(1002, { balance: balance(2000e6) }), token: { networkID: 60 } as any, assetClass: 'Cash' }),
        makeAsset(1003, 'usdt.eth', { unitInfo: makeUnitInfo('USDT', 1e6), wallet: makeWallet(1003, { balance: balance(5000e6) }), token: { networkID: 60 } as any, assetClass: 'Cash' })
      ])
      vi.mocked(getJSON).mockResolvedValue({ ok: true, assets: cashCatalog })
    })

    it('puts a held dollar coin on the buy side when asked to', async () => {
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.buyID).toBe(1002)
      // USDT is worth more, but it is another dollar coin.
      expect(result.current.sellID).toBe(0)
    })

    it('replaces a stored dollar coin on the sell side', async () => {
      localStorage.setItem('intentsPair', JSON.stringify({ sellID: 1003, buyID: 60 }))
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.buyID).toBe(1002)
      expect(result.current.sellID).toBe(0)
    })

    it('keeps a stored coin of another class on the sell side', async () => {
      localStorage.setItem('intentsPair', JSON.stringify({ sellID: 60, buyID: 0 }))
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.buyID).toBe(1002)
      expect(result.current.sellID).toBe(60)
    })

    it('still sells a held dollar coin without the side', async () => {
      const { result } = await renderForm({ ticker: 'usdc' })
      expect(result.current.sellID).toBe(1002)
    })

    it('leaves the pair empty when the dollar wallet is not connected', async () => {
      const stored = JSON.stringify({ sellID: 60, buyID: 0 })
      localStorage.setItem('intentsPair', stored)
      vi.mocked(getJSON).mockResolvedValue({ ok: true, assets: cashCatalog.map(a => a.assetID === 1002 ? { ...a, walletReady: false } : a) })
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.sellID).toBeNull()
      expect(result.current.buyID).toBeNull()
      expect(result.current.formStatus).toBe('select')
      expect(result.current.focusNote).toBe('Your USDC wallet is not connected. Reconnect it to trade for USDC.')
      expect(localStorage.getItem('intentsPair')).toBe(stored)
    })

    it('leaves the pair empty when the dollar coin is not in the swap list', async () => {
      vi.mocked(getJSON).mockResolvedValue({ ok: true, assets: cashCatalog.filter(a => a.assetID !== 1002) })
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.sellID).toBeNull()
      expect(result.current.buyID).toBeNull()
      expect(result.current.focusNote).toBe('Trades for USDC are not available right now.')
      expect(localStorage.getItem('intentsPair')).toBeNull()
    })

    it('asks for the dollar wallet to be added when there is none', async () => {
      app.user.assets[1002].wallet = undefined as any
      vi.mocked(getJSON).mockResolvedValue({ ok: true, assets: cashCatalog.map(a => a.assetID === 1002 ? { ...a, walletReady: false } : a) })
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.buyID).toBeNull()
      expect(result.current.focusNote).toBe('USDC needs to be added to this wallet before a trade can deliver it.')
    })

    it('passes over a stored coin whose wallet is not connected', async () => {
      localStorage.setItem('intentsPair', JSON.stringify({ sellID: 60, buyID: 0 }))
      vi.mocked(getJSON).mockResolvedValue({ ok: true, assets: cashCatalog.map(a => a.assetID === 60 ? { ...a, walletReady: false } : a) })
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.buyID).toBe(1002)
      expect(result.current.sellID).toBe(0)
    })

    it('leaves the sell side empty with nothing that can pay', async () => {
      // Gold, another dollar coin and 50 cents of ether: none is offered.
      app.user = makeUser([
        makeAsset(60, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60, { balance: balance(166666) }) }),
        makeAsset(1002, 'usdc.eth', { unitInfo: makeUnitInfo('USDC', 1e6), wallet: makeWallet(1002), token: { networkID: 60 } as any, assetClass: 'Cash' }),
        makeAsset(1003, 'usdt.eth', { unitInfo: makeUnitInfo('USDT', 1e6), wallet: makeWallet(1003, { balance: balance(5000e6) }), token: { networkID: 60 } as any, assetClass: 'Cash' }),
        makeAsset(1004, 'paxg.eth', { unitInfo: makeUnitInfo('PAXG', 1e6), wallet: makeWallet(1004, { balance: balance(2e6) }), token: { networkID: 60 } as any, assetClass: 'Gold' })
      ])
      localStorage.setItem('intentsPair', JSON.stringify({ sellID: 1004, buyID: 60 }))
      vi.mocked(getJSON).mockResolvedValue({
        ok: true,
        assets: [
          ...cashCatalog.filter(a => a.assetID !== 0 && a.assetID !== 2),
          { assetID: 1004, symbol: 'paxg.eth', intentsID: 'paxg', decimals: 18, atomDecimals: 6, priceUSD: 3000, walletReady: true }
        ]
      })
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.buyID).toBe(1002)
      expect(result.current.sellID).toBeNull()
      expect(result.current.focusNote).toBe('None of your coins can be traded for USDC right now.')
    })

    it('prefers a payer priced by the app over one priced only by the catalog', async () => {
      // ETH is worth more by the catalog, but only BTC has an app rate, and
      // the Cash view names only app-priced coins.
      app.user.fiatRates = { 0: 100000 }
      localStorage.setItem('intentsPair', JSON.stringify({ sellID: 60, buyID: 0 }))
      vi.mocked(getJSON).mockResolvedValue({ ok: true, assets: cashCatalog.map(a => a.assetID === 60 ? { ...a, priceUSD: 1e6 } : a) })
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.buyID).toBe(1002)
      expect(result.current.sellID).toBe(0)
    })

    it('takes a payer priced only by the catalog when no other can pay', async () => {
      app.user.fiatRates = {}
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.sellID).toBe(0)
      expect(result.current.focusNote).toBe('')
    })

    it('clears the note once a coin is picked', async () => {
      vi.mocked(getJSON).mockResolvedValue({ ok: true, assets: cashCatalog.filter(a => a.assetID !== 1002) })
      const { result } = await renderForm({ ticker: 'usdc', tickerSide: 'buy' })
      expect(result.current.focusNote).not.toBe('')
      act(() => result.current.pick('sell', cashCatalog[0]))
      expect(result.current.focusNote).toBe('')
    })
  })

  it('surfaces an unavailable engine', async () => {
    vi.mocked(getJSON).mockResolvedValue({ ok: false, msg: 'intents engine not running' })
    const { result } = await renderForm()
    expect(result.current.assetsErr).toBe('intents engine not running')
    expect(result.current.assets).toBeNull()
  })
})

describe('useSwapForm quoting', () => {
  it('applies only the newest preview response', async () => {
    const first = deferred<any>()
    const second = deferred<any>()
    const pending = [first, second]
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return pending.shift()?.promise
      return { ok: false }
    })
    const { result } = await renderForm()
    expect(result.current.formStatus).toBe('amount')

    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    expect(result.current.formStatus).toBe('quoting')

    act(() => result.current.amountChanged('sell', 'asset')(typed('0.2')))
    await act(async () => { vi.advanceTimersByTime(350) })

    second.resolve({ ok: true, preview: previewFor(6e9) })
    await flush()
    first.resolve({ ok: true, preview: previewFor(3e9) })
    await flush()

    expect(result.current.preview?.atomsOut).toBe(6e9)
    expect(result.current.formStatus).toBe('ready')
    expect(result.current.buyAssetValue).toBe('6')
  })

  it('reports an amount over the available balance', async () => {
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.75')))
    expect(result.current.overBalance).toBe(true)
    expect(result.current.formStatus).toBe('balance')
  })

  // A native asset pays the deposit fee from the swapped balance, so Max
  // leaves room for it and the full balance counts as over.
  it('keeps the deposit fee out of Max on a native sell asset', async () => {
    const { result } = await renderForm()
    await flush()
    act(() => result.current.setMax())
    expect(result.current.amount).toBe('0.49999')
    expect(result.current.overBalance).toBe(false)
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.5')))
    expect(result.current.overBalance).toBe(true)
  })

  it('rejects malformed entry and accepts a comma decimal', async () => {
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('1,5')))
    expect(result.current.amount).toBe('1.5')
    act(() => result.current.amountChanged('sell', 'asset')(typed('1.5.')))
    expect(result.current.amount).toBe('1.5')
  })

  it('schedules refreshes only while a live view shows', async () => {
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    expect(result.current.nextRefreshAt).toBeGreaterThan(0)

    const { result: idle } = await renderForm({ liveView: null })
    act(() => idle.current.amountChanged('sell', 'asset')(typed('0.1')))
    expect(idle.current.nextRefreshAt).toBe(0)
  })
})

describe('useSwapForm execute', () => {
  it('posts the accepted bound and hands over the swap record', async () => {
    const swap = { depositAddress: 'dep1' }
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      if (path === '/api/intents/execute') return { ok: true, swap }
      return { ok: false }
    })
    const { result, onExecuted } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.canExecute).toBe(true)

    await act(async () => { await result.current.execute() })
    expect(postJSON).toHaveBeenCalledWith('/api/intents/execute', {
      originAssetID: 0,
      destAssetID: 60,
      value: 1e7,
      slippageBps: 100,
      exactOutput: false,
      minAtomsOut: 6e9 - 1000,
      maxAtomsIn: 0,
      pass: ''
    })
    expect(onExecuted).toHaveBeenCalledWith(swap)
  })

  it('cannot execute an amount over the balance even with a quote', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.75')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.preview).not.toBeNull()
    expect(result.current.canExecute).toBe(false)
  })

  it('requires the password when sends require one', async () => {
    app.appSettings = { sendRequiresPassword: true, autoLockMinutes: 0 }
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.canExecute).toBe(false)
    act(() => result.current.setPW('pw'))
    expect(result.current.canExecute).toBe(true)
  })
})

describe('useSwapForm deposit fee', () => {
  // A native sell asset's spendable balance is net of the deposit fee, so an
  // estimate that has not arrived must block the swap rather than count as
  // zero.
  it('blocks review and execute until the fee is known', async () => {
    const fee = deferred<any>()
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return fee.promise
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.5')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.preview).not.toBeNull()
    expect(result.current.depositFeeReady).toBe(false)
    expect(result.current.formStatus).toBe('fee')
    expect(result.current.canExecute).toBe(false)

    // Max waits for the fee too.
    act(() => result.current.setMax())
    expect(result.current.amount).toBe('0.5')

    fee.resolve({ ok: true, feeState: { rate: 10, send: 1000 } })
    await flush()
    expect(result.current.overBalance).toBe(true)
    expect(result.current.formStatus).toBe('balance')
  })

  it('reports a failed estimate and retries on request', async () => {
    let fail = true
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return fail ? { ok: false, msg: 'no fee rate' } : { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.formStatus).toBe('fee')
    expect(result.current.depositFeeErr).toBe('no fee rate')

    fail = false
    act(() => result.current.retryDepositFee())
    await flush()
    expect(result.current.depositFeeErr).toBe('')
    expect(result.current.formStatus).toBe('ready')
    expect(result.current.canExecute).toBe(true)
  })

  it('reads a zero fee rate as no estimate', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 0, send: 0 } }
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.5')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    // The whole balance is not spendable on a fee read as zero.
    expect(result.current.depositFee).toBeNull()
    expect(result.current.depositFeeErr).toBe('Could not estimate the network fee.')
    expect(result.current.formStatus).toBe('fee')
    expect(result.current.canExecute).toBe(false)
  })

  it('keeps an earlier estimate when a later one has a zero rate', async () => {
    let rate = 10
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate, send: rate > 0 ? 1000 : 0 } }
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.depositFee).toBe(1000)
    rate = 0
    await act(async () => { vi.advanceTimersByTime(10000) })
    await flush()
    expect(result.current.depositFee).toBe(1000)
    expect(result.current.depositFeeErr).toBe('Could not estimate the network fee.')
  })

  it('keeps the last estimate across a change of view', async () => {
    let calls = 0
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') {
        calls++
        return calls === 1 ? { ok: true, feeState: { rate: 10, send: 1000 } } : new Promise(() => {})
      }
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
    const onExecuted = vi.fn()
    const { result, rerender } = renderHook(
      ({ liveView }: { liveView: 'form' | 'review' }) => useSwapForm({ liveView, onExecuted }),
      { initialProps: { liveView: 'form' } }
    )
    await flush()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.canExecute).toBe(true)

    rerender({ liveView: 'review' })
    await flush()
    expect(calls).toBe(2)
    expect(result.current.depositFee).toBe(1000)
    expect(result.current.canExecute).toBe(true)
  })

  it('does not wait on a fee for a token sell asset', async () => {
    app.user = makeUser([
      makeAsset(0, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0, { balance: balance(5e7) }), token: { networkID: 60 } as any }),
      makeAsset(60, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60, { balance: balance(2e9) }) }),
      makeAsset(2, 'ltc', { unitInfo: makeUnitInfo('LTC'), wallet: makeWallet(2) })
    ])
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return new Promise(() => {})
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.5')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.depositFeeReady).toBe(true)
    expect(result.current.formStatus).toBe('ready')
  })
})

describe('useSwapForm pinned side', () => {
  it('pins an asset to the buy side and never moves it', async () => {
    const { result } = await renderForm({ pin: { side: 'buy', assetID: 2 } })
    expect(result.current.buyID).toBe(2)
    expect(result.current.sellID).toBe(0)
    expect(result.current.canFlip).toBe(false)

    act(() => result.current.flip())
    expect(result.current.buyID).toBe(2)
    act(() => result.current.pick('buy', catalog[1]))
    expect(result.current.buyID).toBe(2)
    // Picking the pinned asset for the other side does not swap the pair.
    act(() => result.current.pick('sell', catalog[2]))
    expect(result.current.sellID).toBe(0)
    expect(result.current.buyID).toBe(2)
    act(() => result.current.pick('sell', catalog[1]))
    expect(result.current.sellID).toBe(60)
    // A pinned pair is not the generic form's last-used pair.
    expect(localStorage.getItem('intentsPair')).toBeNull()
  })

  it('pins an asset to the sell side over a stored pair', async () => {
    localStorage.setItem('intentsPair', JSON.stringify({ sellID: 0, buyID: 60 }))
    const { result } = await renderForm({ pin: { side: 'sell', assetID: 60 }, ticker: 'ltc' })
    expect(result.current.sellID).toBe(60)
    expect(result.current.buyID).toBe(0)
  })
})

describe('useSwapForm target mode', () => {
  const target = 1e9 // 1 ETH, the buy side of the default pair
  const sized = (minAtomsOut: number, sizedAtomsIn = 3e6, extra: Partial<IntentsPreview> = {}): IntentsPreview =>
    ({ ...previewFor(minAtomsOut + 1e7), minAtomsOut, atomsIn: sizedAtomsIn, sized: true, sizedAtomsIn, ...extra })

  function mockPreviews (previews: IntentsPreview[], swap = { depositAddress: 'dep1' }) {
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return { ok: true, preview: previews.length > 1 ? previews.shift() : previews[0] }
      if (path === '/api/intents/execute') return { ok: true, swap }
      return { ok: false }
    })
  }

  const previewCalls = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/intents/preview')

  it('asks core to size the payment and keeps the target across refreshes', async () => {
    mockPreviews([sized(target + 1e5), sized(target + 2e5, 3.1e6)])
    const { result } = await renderForm({ targetMinAtomsOut: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(previewCalls()).toEqual([['/api/intents/preview', { originAssetID: 0, destAssetID: 60, targetMinAtomsOut: target, slippageBps: 100 }]])
    expect(result.current.sizedAtomsIn).toBe(3e6)
    expect(result.current.formStatus).toBe('ready')
    expect(result.current.canExecute).toBe(true)

    await act(async () => { vi.advanceTimersByTime(10000) })
    await flush()
    expect(previewCalls()).toHaveLength(2)
    // The refresh starts from the payment the last preview sized.
    expect(previewCalls()[1][1]).toEqual({ originAssetID: 0, destAssetID: 60, targetMinAtomsOut: target, slippageBps: 100, hintAtomsIn: 3e6 })
    expect(result.current.sizedAtomsIn).toBe(3.1e6)
    expect(result.current.amount).toBe('')
    expect(result.current.buyAtomsShown).toBe(target)
  })

  it('withholds confirm when a refresh drops the minimum below the target', async () => {
    mockPreviews([sized(target), sized(target - 1)])
    const { result } = await renderForm({ targetMinAtomsOut: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.canExecute).toBe(true)

    await act(async () => { vi.advanceTimersByTime(10000) })
    await flush()
    expect(result.current.preview?.minAtomsOut).toBe(target - 1)
    expect(result.current.canExecute).toBe(false)
    await act(async () => { await result.current.execute() })
    expect(postJSON).not.toHaveBeenCalledWith('/api/intents/execute', expect.anything())
  })

  it('reports a purchase that could not be sized', async () => {
    mockPreviews([sized(target - 5e7, 3e6, { sizingFailed: true })])
    const { result } = await renderForm({ targetMinAtomsOut: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.formStatus).toBe('unsized')
    expect(result.current.sizingFailed).toBe(true)
    expect(result.current.sizedAtomsIn).toBe(0)
    expect(result.current.canExecute).toBe(false)
  })

  it('checks the sized payment against the balance', async () => {
    mockPreviews([sized(target + 1e5, 6e7)])
    const { result } = await renderForm({ targetMinAtomsOut: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.overBalance).toBe(true)
    expect(result.current.formStatus).toBe('balance')
    expect(result.current.canExecute).toBe(false)
  })

  it('waits for an amount and requotes a new target', async () => {
    mockPreviews([sized(target + 1e5)])
    const onExecuted = vi.fn()
    const { result, rerender } = renderHook(
      ({ t }: { t: number }) => useSwapForm({ liveView: 'form', onExecuted, targetMinAtomsOut: t }),
      { initialProps: { t: 0 } }
    )
    await flush()
    expect(result.current.formStatus).toBe('amount')
    await act(async () => { vi.advanceTimersByTime(350) })
    expect(previewCalls()).toHaveLength(0)

    rerender({ t: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(previewCalls()).toHaveLength(1)
    rerender({ t: target / 2 })
    expect(result.current.preview).toBeNull()
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(previewCalls()[1][1]).toMatchObject({ targetMinAtomsOut: target / 2 })
    // A hint sized for another target is not passed.
    expect(previewCalls()[1][1]).not.toHaveProperty('hintAtomsIn')
  })

  it('drops the hint when the slippage or an asset changes', async () => {
    mockPreviews([sized(target + 1e5)])
    const { result } = await renderForm({ targetMinAtomsOut: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    act(() => result.current.setSlippageBps(50))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(previewCalls()[1][1]).toEqual({ originAssetID: 0, destAssetID: 60, targetMinAtomsOut: target, slippageBps: 50 })
    // Resized at the new slippage, the next refresh hints again.
    await act(async () => { vi.advanceTimersByTime(10000) })
    await flush()
    expect(previewCalls()[2][1]).toMatchObject({ slippageBps: 50, hintAtomsIn: 3e6 })

    act(() => result.current.pick('sell', catalog[2]))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(previewCalls()[3][1]).toEqual({ originAssetID: 2, destAssetID: 60, targetMinAtomsOut: target, slippageBps: 50 })
  })

  it('never hints from an unsized preview, and keeps the hint through a failed request', async () => {
    const responses: any[] = [
      { ok: true, preview: sized(target + 1e5) },
      { ok: true, preview: sized(target - 5e7, 3e6, { sizingFailed: true }) },
      { ok: true, preview: sized(target + 1e5) },
      { ok: false, msg: 'Amount is too low for bridge' }
    ]
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return responses.shift() ?? { ok: true, preview: sized(target + 1e5) }
      return { ok: false }
    })
    await renderForm({ targetMinAtomsOut: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    for (let i = 0; i < 4; i++) {
      await act(async () => { vi.advanceTimersByTime(10000) })
      await flush()
    }
    const hints = previewCalls().map(c => (c[1] as { hintAtomsIn?: number }).hintAtomsIn)
    // sized → hint; unsized → none; sized → hint; a failed request on the
    // same basis leaves the hint.
    expect(hints).toEqual([undefined, 3e6, undefined, 3e6, 3e6])
  })

  it('keeps a sized preview that outlasts the refresh interval', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') {
        return new Promise(resolve => setTimeout(() => resolve({ ok: true, preview: sized(target + 1e5) }), 12000))
      }
      return { ok: false }
    })
    const { result } = await renderForm({ targetMinAtomsOut: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    // The tick at 10 s finds the request still out and leaves it be.
    await act(async () => { vi.advanceTimersByTime(12000) })
    await flush()
    expect(previewCalls()).toHaveLength(1)
    expect(result.current.sizedAtomsIn).toBe(3e6)
    expect(result.current.formStatus).toBe('ready')

    // With nothing in flight the next tick refreshes, from the hint.
    await act(async () => { vi.advanceTimersByTime(10000) })
    expect(previewCalls()).toHaveLength(2)
    expect(previewCalls()[1][1]).toMatchObject({ targetMinAtomsOut: target, hintAtomsIn: 3e6 })
  })

  it('discards a response for a target that has since changed', async () => {
    const slow = deferred<any>()
    const answers: Array<Promise<any> | any> = [slow.promise, { ok: true, preview: sized(target / 2 + 1e5, 1.5e6) }]
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return answers.shift() ?? { ok: true, preview: sized(target / 2 + 1e5, 1.5e6) }
      return { ok: false }
    })
    const onExecuted = vi.fn()
    const { result, rerender } = renderHook(
      ({ t }: { t: number }) => useSwapForm({ liveView: 'form', onExecuted, targetMinAtomsOut: t }),
      { initialProps: { t: target } }
    )
    await flush()
    await act(async () => { vi.advanceTimersByTime(350) })
    rerender({ t: target / 2 })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    slow.resolve({ ok: true, preview: sized(target + 1e5, 4e6) })
    await flush()
    expect(result.current.target).toBe(target / 2)
    expect(result.current.sizedAtomsIn).toBe(1.5e6)
    expect(result.current.preview?.minAtomsOut).toBe(target / 2 + 1e5)

    // The old target's payment is not passed as the new target's hint.
    await act(async () => { vi.advanceTimersByTime(10000) })
    expect(previewCalls()[2][1]).toMatchObject({ targetMinAtomsOut: target / 2, hintAtomsIn: 1.5e6 })
  })

  it('keeps the hint from a response superseded on the same target', async () => {
    const slow = deferred<any>()
    const answers: Array<Promise<any> | any> = [slow.promise, { ok: false, msg: 'busy' }]
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return answers.shift() ?? { ok: true, preview: sized(target + 1e5) }
      return { ok: false }
    })
    const { result } = await renderForm({ targetMinAtomsOut: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    // A retry supersedes the first request and fails.
    await act(async () => { await result.current.fetchPreview() })
    expect(result.current.formStatus).toBe('retry')
    slow.resolve({ ok: true, preview: sized(target + 1e5, 3.2e6) })
    await flush()
    // The superseded response is not shown, but its payment seeds the next
    // refresh.
    expect(result.current.preview).toBeNull()
    await act(async () => { vi.advanceTimersByTime(10000) })
    expect(previewCalls()[2][1]).toMatchObject({ targetMinAtomsOut: target, hintAtomsIn: 3.2e6 })
  })

  it('executes the sized payment with the target as the floor', async () => {
    mockPreviews([sized(target + 1e5)])
    const { result, onExecuted } = await renderForm({ targetMinAtomsOut: target })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    await act(async () => { await result.current.execute() })
    expect(postJSON).toHaveBeenCalledWith('/api/intents/execute', {
      originAssetID: 0,
      destAssetID: 60,
      value: 3e6,
      slippageBps: 100,
      exactOutput: false,
      minAtomsOut: target + 1e5,
      maxAtomsIn: 0,
      targetMinAtomsOut: target,
      pass: ''
    })
    expect(onExecuted).toHaveBeenCalled()
  })
})

describe('useSwapForm network fee for a token payment', () => {
  // BTC stands in for a token on Ethereum, as in the deposit-fee tests.
  function tokenUser (ethAtoms: number) {
    app.user = makeUser([
      makeAsset(0, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0, { balance: balance(5e7) }), token: { networkID: 60 } as any }),
      makeAsset(60, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60, { balance: balance(ethAtoms) }) }),
      makeAsset(2, 'ltc', { unitInfo: makeUnitInfo('LTC'), wallet: makeWallet(2) })
    ])
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
  }

  it('reports a parent chain that cannot pay the deposit fee', async () => {
    tokenUser(999)
    localStorage.setItem('intentsPair', JSON.stringify({ sellID: 0, buyID: 2 }))
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.gasShort).toBe(true)
    expect(result.current.depositFeeAssetID).toBe(60)
    expect(result.current.formStatus).toBe('gas')
    expect(result.current.canExecute).toBe(false)
  })

  it('is ready when the parent chain covers the fee', async () => {
    tokenUser(1000)
    localStorage.setItem('intentsPair', JSON.stringify({ sellID: 0, buyID: 2 }))
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.gasShort).toBe(false)
    expect(result.current.formStatus).toBe('ready')
    expect(result.current.canExecute).toBe(true)
  })
})

describe('useSwapForm fee gate for a gold dialog', () => {
  // In the pinned and target modes a token payment waits for the fee
  // estimate, so the parent-chain check has run before confirm.
  it('waits for the fee on a token payment in target mode', async () => {
    app.user = makeUser([
      makeAsset(0, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0, { balance: balance(5e7) }), token: { networkID: 60 } as any }),
      makeAsset(60, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60, { balance: balance(2e9) }) }),
      makeAsset(2, 'ltc', { unitInfo: makeUnitInfo('LTC'), wallet: makeWallet(2) })
    ])
    const fee = deferred<any>()
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return fee.promise
      if (path === '/api/intents/preview') {
        return { ok: true, preview: { ...previewFor(1e9 + 1e7), minAtomsOut: 1e9, sized: true, sizedAtomsIn: 3e6 } }
      }
      return { ok: false }
    })
    const { result } = await renderForm({ targetMinAtomsOut: 1e9, pin: { side: 'buy', assetID: 60 } })
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    expect(result.current.depositFeeReady).toBe(false)
    expect(result.current.formStatus).toBe('fee')
    expect(result.current.canExecute).toBe(false)

    fee.resolve({ ok: true, feeState: { rate: 10, send: 1000 } })
    await flush()
    expect(result.current.formStatus).toBe('ready')
    expect(result.current.canExecute).toBe(true)
  })
})

describe('useSwapForm without the new options', () => {
  // The generic form's request bodies carry exactly the fields they always
  // have, for both directions.
  it('sends the same preview bodies as before', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 1000 } }
      if (path === '/api/intents/preview') return { ok: true, preview: previewFor(6e9) }
      return { ok: false }
    })
    const { result } = await renderForm()
    act(() => result.current.amountChanged('sell', 'asset')(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    act(() => result.current.amountChanged('buy', 'asset')(typed('2')))
    await act(async () => { vi.advanceTimersByTime(350) })
    await flush()
    const bodies = vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/intents/preview').map(c => c[1])
    expect(bodies).toEqual([
      { originAssetID: 0, destAssetID: 60, value: 1e7, slippageBps: 100, exactOutput: false },
      { originAssetID: 0, destAssetID: 60, value: 2e9, slippageBps: 100, exactOutput: true }
    ])
    expect(result.current.targetMode).toBe(false)
    expect(result.current.canFlip).toBe(true)
    expect(JSON.parse(localStorage.getItem('intentsPair') ?? 'null')).toEqual({ sellID: 0, buyID: 60 })
  })
})
