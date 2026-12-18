import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import app from './application'
import { SupportedAsset } from './registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'
import { IntentsAsset, IntentsSwap } from './intents'
import { cannotPayFee } from './swap'
import { leafView, rungName, weightUnit } from './gold'
import {
  GOAL_FEE_SHARE, aboutTime, refusalText, tradeAmount, feeShare, goalQuickAmount, otherFunds, paidInOptions, parseAmount, payOptions,
  plainWeight, tradeStage, useGoldUnit
} from './goldTrade'
import { newRung } from './goldSeries'
import State from './state'
import { act, renderHook } from '@testing-library/react'

const english = englishStrings()

const ethID = 60
const usdcID = 60003
const xautID = 60001
const paxgID = 60002
const btcID = 0
const ltcID = 2

const USD_PER_GRAM = 117.3

function balance (available: number) {
  return { available, immature: 0, locked: 0, stamp: '', other: {} }
}

function token (id: number, symbol: string, unit: string, cFactor: number, atoms: number | null, assetClass = 'Coins'): SupportedAsset {
  return makeAsset(id, symbol, {
    name: unit,
    unitInfo: makeUnitInfo(unit, cFactor),
    assetClass,
    wallet: atoms === null ? undefined : makeWallet(id, { balance: balance(atoms) }),
    token: { networkID: ethID, name: unit, unitInfo: makeUnitInfo(unit, cFactor), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

function catalogEntry (assetID: number, symbol: string, atomDecimals: number, priceUSD: number, walletReady = true): IntentsAsset {
  return { assetID, symbol, intentsID: symbol, decimals: atomDecimals, atomDecimals, priceUSD, walletReady }
}

interface Fixture {
  eth?: number
  usdc?: number
  btc?: number
  ltc?: number | null
}

function setup ({ eth = 1e8, usdc = 500e6, btc = 1e6, ltc = null }: Fixture = {}) {
  app.user = makeUser([
    makeAsset(ethID, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: balance(eth) }) }),
    makeAsset(btcID, 'btc', { unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID, { balance: balance(btc) }) }),
    makeAsset(ltcID, 'ltc', { unitInfo: makeUnitInfo('LTC'), wallet: ltc === null ? undefined : makeWallet(ltcID, { balance: balance(ltc) }) }),
    token(usdcID, 'usdc.eth', 'USDC', 1e6, usdc, 'Cash'),
    token(xautID, 'xaut.eth', 'XAUT', 1e6, 0, 'Gold'),
    token(paxgID, 'paxg.eth', 'PAXG', 1e9, 5e8, 'Gold')
  ], { [ethID]: 3000, [btcID]: 100000, [usdcID]: 1, [xautID]: 3648.43, [paxgID]: 3651.2 })
}

const catalog = [
  catalogEntry(ethID, 'eth', 9, 3000),
  catalogEntry(btcID, 'btc', 8, 100000),
  catalogEntry(ltcID, 'ltc', 8, 100, false),
  catalogEntry(usdcID, 'usdc', 6, 1),
  catalogEntry(xautID, 'xaut', 6, 3648.43),
  catalogEntry(paxgID, 'paxg', 9, 3651.2)
]

beforeAll(async () => {
  await loadTestLocale(english)
})

beforeEach(() => {
  resetApp()
  setup()
})

afterEach(() => {
  resetApp()
})

describe('goalQuickAmount', () => {
  it('is the next goal when the fee is nothing', () => {
    const held = 6.656
    const next = leafView(held).next
    expect(next?.kind).toBe('rung')
    const g = goalQuickAmount(held, USD_PER_GRAM, 0)
    expect(g).not.toBeNull()
    expect(g!.grams).toBeCloseTo(next!.toGoGrams, 9)
    expect(g!.usd).toBeCloseTo(next!.toGoGrams * USD_PER_GRAM, 6)
    if (next?.kind === 'rung') expect(g!.name).toBe(rungName(next.rung))
  })

  it('skips goals whose fees would be more than 5% of the purchase', () => {
    // From nothing the first rungs cost cents.
    const first = goalQuickAmount(0, USD_PER_GRAM, 0)!
    expect(first.usd).toBeLessThan(0.1)
    const fee = 0.42
    const g = goalQuickAmount(0, USD_PER_GRAM, fee)!
    expect(fee).toBeLessThanOrEqual(GOAL_FEE_SHARE * g.usd)
    // The goal before it fails the rule: a fee just above its limit moves on.
    const before = goalQuickAmount(0, USD_PER_GRAM, GOAL_FEE_SHARE * g.usd * 0.999)!
    expect(before.grams).toBeLessThanOrEqual(g.grams)
    const after = goalQuickAmount(0, USD_PER_GRAM, GOAL_FEE_SHARE * g.usd * 1.001)!
    expect(after.grams).toBeGreaterThan(g.grams)
  })

  it('counts the whole purchase from the holding, not from the previous goal', () => {
    const g = goalQuickAmount(0, USD_PER_GRAM, 5)!
    // The purchase reaches the goal from nothing, so holding it covers the goal.
    expect(leafView(g.grams * (1 + 1e-9)).reached).toBeGreaterThanOrEqual(0)
    expect(g.usd).toBeGreaterThanOrEqual(5 / GOAL_FEE_SHARE)
  })

  it('names solid goals above the solid switch', () => {
    const g = goalQuickAmount(40, USD_PER_GRAM, 0.42)!
    expect(g.name).toMatch(/gold/)
    expect(g.grams).toBeGreaterThan(0)
  })

  it('is null without a price or a fee estimate', () => {
    expect(goalQuickAmount(1, 0, 0.42)).toBeNull()
    expect(goalQuickAmount(1, USD_PER_GRAM, null)).toBeNull()
  })
})

describe('payOptions', () => {
  it('lists funded wallets, largest value first, leaving out gold', () => {
    // BTC holds $1,000, USDC $500 and ETH $300.
    const list = payOptions(catalog, xautID, 100, 0)
    expect(list.map(o => o.asset.assetID)).toEqual([btcID, usdcID, ethID])
    expect(list.every(o => o.status === 'ok')).toBe(true)
  })

  it('marks an asset worth less than the purchase, with the allowance for a weight', () => {
    // BTC holds $1,000.
    expect(payOptions(catalog, xautID, 995, 0).find(o => o.asset.assetID === btcID)?.status).toBe('ok')
    expect(payOptions(catalog, xautID, 995, 100).find(o => o.asset.assetID === btcID)?.status).toBe('short')
  })

  it('marks a token whose chain has no coin for the fee', () => {
    resetApp()
    setup({ eth: 0 })
    const list = payOptions(catalog, xautID, 100, 0)
    expect(list.find(o => o.asset.assetID === usdcID)).toMatchObject({ status: 'gas', feeTicker: 'ETH' })
    expect(list.find(o => o.asset.assetID === ethID)).toBeUndefined()
  })

  it('is empty with nothing to pay with', () => {
    resetApp()
    setup({ eth: 0, usdc: 0, btc: 0 })
    expect(payOptions(catalog, xautID, 100, 0)).toEqual([])
  })
})

describe('paidInOptions', () => {
  it('puts ready wallets first by value and the rest by symbol', () => {
    const { ready, other } = paidInOptions(catalog, xautID)
    expect(ready.map(a => a.assetID)).toEqual([btcID, usdcID, ethID])
    expect(other.map(a => a.assetID)).toEqual([ltcID])
  })
})

describe('fees', () => {
  it('compares the fee coin balance with the estimate, or with zero before one', () => {
    resetApp()
    setup({ eth: 1000 })
    expect(cannotPayFee(xautID, null)).toBe(false)
    expect(cannotPayFee(xautID, 999)).toBe(false)
    expect(cannotPayFee(xautID, 1001)).toBe(true)
    resetApp()
    setup({ eth: 0 })
    expect(cannotPayFee(xautID, null)).toBe(true)
  })

  it('never lets a zero fee coin balance pay, even with a zero estimate', () => {
    resetApp()
    setup({ eth: 0 })
    expect(cannotPayFee(xautID, 0)).toBe(true)
    resetApp()
    setup({ eth: 1 })
    expect(cannotPayFee(xautID, 0)).toBe(false)
  })

  it('finds other funds to swap for the fee coin', () => {
    expect(otherFunds(catalog, ethID)).toBe(true)
    resetApp()
    setup({ eth: 0, usdc: 0, btc: 0 })
    expect(otherFunds(catalog, ethID)).toBe(false)
  })

  it('states fees and spread as a share of the payment', () => {
    expect(feeShare(100, 97, 1)).toBeCloseTo(0.04, 9)
    expect(feeShare(100, 101, 0)).toBe(0)
    expect(feeShare(0, 10, 1)).toBe(0)
  })
})

describe('tradeStage', () => {
  const swap = (state: string, depositTxID?: string) => ({ state, depositTxID }) as IntentsSwap
  it('follows the deposit and the service states', () => {
    expect(tradeStage(swap('QUOTED'))).toBe('sending')
    expect(tradeStage(swap('DEPOSIT_SENT'))).toBe('sending')
    expect(tradeStage(swap('DEPOSIT_SENT', 'tx'))).toBe('swapping')
    expect(tradeStage(swap('PROCESSING', 'tx'))).toBe('swapping')
    expect(tradeStage(swap('SUCCESS', 'tx'))).toBe('arrived')
    expect(tradeStage(swap('REFUNDED', 'tx'))).toBe('refunded')
    expect(tradeStage(swap('FAILED', 'tx'))).toBe('failed')
    expect(tradeStage(swap('DEPOSIT_FAILED'))).toBe('failed')
    expect(tradeStage(swap('EXPIRED'))).toBe('expired')
  })
})

describe('entry', () => {
  it('reads amounts with a point or a comma', () => {
    expect(parseAmount('1.5')).toBe(1.5)
    expect(parseAmount('1,5')).toBe(1.5)
    expect(parseAmount('')).toBe(0)
    expect(parseAmount('.')).toBe(0)
  })

  it('writes four significant figures in the requested direction', () => {
    const g = weightUnit('g')
    expect(plainWeight(0.91234, g, 'ceil')).toBe('0.9124')
    expect(plainWeight(0.91234, g, 'floor')).toBe('0.9123')
    expect(plainWeight(123.45, g, 'ceil')).toBe('123.5')
    expect(plainWeight(12345, g, 'floor')).toBe('12345')
    expect(plainWeight(0, g, 'ceil')).toBe('')
  })
})

describe('aboutTime', () => {
  it('states the estimate in plain words', () => {
    expect(aboutTime(20)).toBe('under a minute')
    expect(aboutTime(50)).toBe('about a minute')
    expect(aboutTime(120)).toBe('about 2 minutes')
    expect(aboutTime(60 * 89)).toBe('about 89 minutes')
    expect(aboutTime(60 * 95)).toBe('about 2 hours')
    expect(aboutTime(60 * 60 * 1.2)).toBe('about 72 minutes')
  })

  it('takes the English form by English rules in a language with one plural category', async () => {
    // Chinese rules call every count "other", which once gave "about 1 minutes".
    await loadTestLocale(english, 'zh-CN')
    try {
      expect(aboutTime(50)).toBe('about a minute')
      expect(aboutTime(60 * 95)).toBe('about 2 hours')
      expect(aboutTime(120)).toBe('about 2 minutes')
    } finally {
      await loadTestLocale(english)
    }
  })
})

describe('tradeAmount', () => {
  it('shows Cash to the cent, up for payments and down for receipts', () => {
    expect(tradeAmount(107_390_001, usdcID, 'USDC', 'ceil')).toBe('107.40 USDC')
    expect(tradeAmount(107_390_001, usdcID, 'USDC', 'floor')).toBe('107.39 USDC')
    expect(tradeAmount(107_390_000, usdcID, 'USDC', 'ceil')).toBe('107.39 USDC')
    expect(tradeAmount(2_500_000_000, usdcID, 'USDC', 'floor')).toBe('2,500.00 USDC')
  })

  it('shows other assets exactly', () => {
    expect(tradeAmount(123_456, btcID, 'BTC', 'ceil')).toBe('0.00123456 BTC')
  })
})

describe('refusalText', () => {
  it('words the minimum refusal plainly and passes anything else through', () => {
    expect(refusalText('HTTP status 400 from /v0/quote: {"message":"Amount is too low for bridge, try at least 1264000"}'))
      .toBe("That's less than the smallest amount the swap service takes. Try a larger amount.")
    expect(refusalText('route unavailable')).toBe("The swap service can't do this one right now: route unavailable")
  })
})

describe('stored preferences', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('reads a stored unit that does not parse, or is not a unit, as troy ounces', () => {
    localStorage.setItem(State.goldUnitLK, '{not json')
    expect(renderHook(() => useGoldUnit()).result.current[0].id).toBe('ozt')
    localStorage.setItem(State.goldUnitLK, '5')
    expect(renderHook(() => useGoldUnit()).result.current[0].id).toBe('ozt')
  })

  it('changes the unit when the write fails', () => {
    const { result } = renderHook(() => useGoldUnit())
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('QuotaExceededError') })
    act(() => result.current[1]('g'))
    expect(result.current[0].id).toBe('g')
  })

  it('reads a stored rung that does not parse as none', () => {
    localStorage.setItem(State.goldRungLK, '{not json')
    expect(newRung(0, 1000)).toBe(leafView(1000).reached)
  })
})
