import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import app from './application'
import { SupportedAsset } from './registry'
import { getJSON, postJSON } from './http'
import { LendingOp, lending } from './lending'
import { cashHolding } from './cash'
import { coinText, recentLine, useAddMoney, usdText } from './addMoney'
import { ACCOUNT_POLL_MS, earnHeld, earnMarketRows, earnCoins, heldNotices, leftoverOnly, useEarnScreen } from './earnPage'
import {
  PREVIEW_REFRESH_MS, REFUSED_BUSY, REFUSED_FUND_NEAR, REFUSED_NOT_ADMITTED, REFUSED_PREVIEW_AGAIN, REFUSED_TOO_SMALL, REFUSED_UNAVAILABLE, forgetOpen, openTransfer
} from './transfer'
import {
  RESULT_RETRY_MS, WithdrawPreview, accountProblem, exactCoins, accountProgress, accountRefusal, defaultDestination, destinations, nearTopUp, resultLines, takeOutFigures,
  NEAR_ID, admissionText, mostLent, unlentAfter, unlentCoverText, useTakeOut
} from './takeOut'
import { SweepPreview, unlentFigures, useUnlent } from './unlent'
import { applyLending, englishStrings, loadTestLocale, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp, TEST_MCA } from './testUtils'

let replies: Record<string, unknown> = {}

vi.mock('./http', () => ({
  postJSON: vi.fn(),
  getJSON: vi.fn(async (path: string) => replies[path] ?? { ok: false, msg: 'not served' })
}))

const USDC_TOKEN = '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1'
const btcID = 0
const ethID = 60
const polygonID = 966
const usdcEthID = 60001
const usdtEthID = 60002
const usdcPolygonID = 966001
const T0 = '2026-12-16T12:00:00Z'
const NOW = Date.parse(T0)
const MIN = 60_000

const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

function dollar (id: number, netID: number, symbol: string, ticker: string, atoms: number): SupportedAsset {
  return makeAsset(id, symbol, {
    name: ticker,
    unitInfo: makeUnitInfo(ticker, 1e6),
    assetClass: 'Cash',
    wallet: makeWallet(id, { balance: bal(atoms) }),
    token: { networkID: netID, name: ticker, unitInfo: makeUnitInfo(ticker, 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

// The wallet holds 2,400 USDC and 600 USDT on Ethereum, 50 USDC on Polygon
// with no POL for fees, and 0.01 BTC.
function setup () {
  app.user = makeUser([
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC', 1e8), wallet: makeWallet(btcID, { balance: bal(1e6) }) }),
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
    makeAsset(polygonID, 'polygon', { name: 'Polygon', unitInfo: makeUnitInfo('POL', 1e9), wallet: makeWallet(polygonID, { balance: bal(0) }) }),
    dollar(usdcEthID, ethID, 'usdc.eth', 'USDC', 2400e6),
    dollar(usdtEthID, ethID, 'usdt.eth', 'USDT', 600e6),
    dollar(usdcPolygonID, polygonID, 'usdc.polygon', 'USDC', 50e6)
  ], { [btcID]: 100000, [ethID]: 3000, [polygonID]: 0.5, [usdcEthID]: 1, [usdtEthID]: 1, [usdcPolygonID]: 1 })
  app.prepareTickerAssets()
}

const RATES = {
  ok: true,
  rates: {
    markets: [
      { symbol: 'USDC', tokenID: USDC_TOKEN, now: { rate: 0.0945, time: T0 }, last30Days: { start: T0, end: T0, rate: 0.0889, per1000: 7, checked: true } }
    ]
  }
}
const POOLS = {
  ok: true,
  markets: {
    contractMode: 'Running',
    markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN, decimals: 6, availableLiquidity: '1000000000000', canDeposit: true, canWithdraw: true }]
  }
}
const CATALOG = { ok: true, assets: [{ assetID: usdcEthID }, { assetID: usdtEthID }, { assetID: usdcPolygonID }, { assetID: btcID }] }

// withdrawal is a take-out of $500 USDC to USDC on Ethereum: RHEA's fee is
// 0.01 USDC, and the swap pays about 499 USDC, at least 496.
function withdrawal (over: Partial<WithdrawPreview> = {}): WithdrawPreview {
  return {
    tokenID: USDC_TOKEN,
    symbol: 'USDC',
    decimals: 6,
    destAssetID: usdcEthID,
    amount: '499990000',
    maxAmount: '999990000',
    gross: '500000000',
    maxGross: '1000000000',
    includesFee: true,
    remaining: '500000000',
    fee: '10000',
    feeUSD: 0.01,
    feeCap: '2000000',
    supplied: '1000000000',
    availableLiquidity: '1000000000000',
    registerMCA: false,
    atomsOut: 499e6,
    minAtomsOut: 496e6,
    amountInUSD: '499.99',
    amountOutUSD: '499.00',
    timeEstimate: 60,
    previewID: 'w1',
    ops: [],
    preparing: false,
    ...over
  }
}

// sweep is the 25 USDC in the lending account that isn't lent, sent to
// Bitcoin, whose asset ID is 0; its fee is 0.003 NEAR.
function sweep (over: Partial<SweepPreview> = {}): SweepPreview {
  return {
    tokenID: USDC_TOKEN,
    symbol: 'USDC',
    decimals: 6,
    toSupply: false,
    destAssetID: btcID,
    balance: '25000000',
    amount: '25000000',
    fee: '3000000000000000000000',
    feeInToken: '6000',
    nearAvailable: '100000000000000000000000',
    feeUSD: '0.006',
    amountInUSD: '25.00',
    amountOutUSD: '24.90',
    atomsOut: 24900,
    minAtomsOut: 24700,
    timeEstimate: 600,
    previewID: 's1',
    ops: [],
    preparing: false,
    ...over
  }
}

// setOps serves the operations list and reads it.
async function setOps (ops: LendingOp[]) {
  replies['/api/rhea/ops'] = { ok: true, ops }
  lending.loadOps()
  lending.reloadOps()
  for (let i = 0; i < 5; i++) await Promise.resolve()
}

function op (over: Partial<LendingOp> = {}): LendingOp {
  return {
    id: 'op1',
    kind: 'withdraw',
    state: 'SUBMITTED',
    tokenID: USDC_TOKEN,
    walletAssetID: usdcEthID,
    tokenDecimals: 6,
    amount: '500000000',
    outcome: 'active',
    createdAt: new Date(NOW - 4 * MIN).toISOString(),
    ...over
  }
}

// lend sets the lending summary: 1,000 USDC lent and unlent USDC.
function lend (lent = 1000, unlent = 0) {
  applyLending([makeMarket('USDC', lent, unlent, lent + unlent)])
}

beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

beforeEach(async () => {
  replies = { '/api/rhea/rates': RATES, '/api/rhea/markets': POOLS, '/api/intents/assets': CATALOG }
  resetApp()
  forgetOpen()
  setup()
  lend()
  await lending.fetchRates()
  await lending.fetchPools()
})

afterEach(() => {
  vi.useRealTimers()
  vi.mocked(postJSON).mockReset()
  vi.mocked(getJSON).mockClear()
  forgetOpen()
  resetApp()
})

/*
 * Refusals
 */

describe('refusals', () => {
  const problem = (code: number, details?: Record<string, unknown>, msg = 'server text') => accountProblem({ ok: false, code, msg, details }, 6, 'USDC', 'takeout')

  it('words every code from its figures, never from the text', () => {
    expect(problem(REFUSED_BUSY, { admission: ['pending'] }).lead).toBe('Another transfer from your lending account is still under way. Try again once it has finished.')
    expect(problem(REFUSED_NOT_ADMITTED, { admission: ['window'] }).lead).toBe('Caribou is still running its checks on this lending account. Try again later.')
    expect(problem(REFUSED_NOT_ADMITTED, { admission: ['verifying'] }).lead).toBe('Caribou is still confirming your last transfer. Try again in a few minutes.')
    expect(problem(REFUSED_NOT_ADMITTED, { admission: ['clock'] }).lead).toBe("This computer's clock doesn't match the network's. Check the date and time, then try again.")
    // A least amount is shown in exact coins, as it must be typed, with
    // the reason the server gave, or none.
    const small = problem(REFUSED_TOO_SMALL, { leastAmount: '242250', leastBy: 'fee' })
    expect(small.lead).toBe('The least you can take out is 0.24225 USDC (about $0.24), so that the fee stays under 2%.')
    expect(problem(REFUSED_TOO_SMALL, { leastAmount: '1264000', leastBy: 'swap' }).lead)
      .toBe("The least you can take out is 1.264 USDC (about $1.26), the swap service's minimum.")
    expect(problem(REFUSED_TOO_SMALL, { leastAmount: '1' }).lead).toBe('The least you can take out is 0.000001 USDC.')
    expect(accountProblem({ code: REFUSED_TOO_SMALL, details: { leastAmount: '242250', leastBy: 'fee' } }, 6, 'USDC', 'send').lead)
      .toBe('The least that can be moved is 0.24225 USDC (about $0.24), so that the fee stays under 2%.')
    expect(small.least).toBe('242250')
    expect(problem(REFUSED_UNAVAILABLE, { reason: 'feeCap' }).lead).toBe("RHEA's fee is more than $2 right now, the most Caribou accepts. Try again later.")
    expect(problem(REFUSED_UNAVAILABLE, { reason: 'noRoute' }).lead).toBe("The swap service can't pay out to this coin right now. Pick another.")
    expect(problem(REFUSED_UNAVAILABLE, { reason: 'supplyArriving' }).lead).toBe('Money you lent is still arriving in your lending account. Try again once it has.')
    expect(problem(REFUSED_UNAVAILABLE, { reason: 'poolClosed' }).lead).toBe("The lending pool isn't letting money out right now.")
    const lend = accountProblem({ code: REFUSED_UNAVAILABLE, details: { reason: 'poolClosed' } }, 6, 'USDC', 'lend')
    expect(lend.lead).toBe("The lending pool isn't taking new money right now.")
    expect(lend.other).toBe(true)
    // Too little NEAR offers the other way for unlent money, which may cost
    // less; a take-out has no other way.
    expect(accountProblem({ code: REFUSED_FUND_NEAR, details: { nearMissing: '1' } }, 6, 'USDC', 'send').other).toBe(true)
    expect(problem(REFUSED_FUND_NEAR, { nearMissing: '1' }).other).toBe(false)
    const full = accountProblem({ code: REFUSED_UNAVAILABLE, details: { reason: 'poolFull' } }, 6, 'USDC', 'lend')
    expect(full.lead).toBe("The lending pool is full right now and can't take this money.")
    expect(full.other).toBe(true)
    expect(problem(REFUSED_UNAVAILABLE, { reason: 'leastAboveBalance', leastAmount: '242250', maxAmount: '200000', leastBy: 'fee' }).lead)
      .toBe('Only 0.2 USDC (about $0.20) can be taken out. The least is 0.24225 USDC (about $0.24), so that the fee stays under 2%.')
    expect(problem(REFUSED_UNAVAILABLE, { reason: 'leastAbovePool', leastAmount: '242250', maxAmount: '100000', leastBy: 'fee' }).lead)
      .toBe('Only 0.1 USDC (about $0.10) can be taken out right now. The least is 0.24225 USDC (about $0.24), so that the fee stays under 2%. More frees up as borrowers pay back.')
    expect(problem(REFUSED_UNAVAILABLE, { reason: 'quoteUnusable' }).lead).toBe("The swap service's quote can't be used. Try again in a moment, or pick another coin.")
    // An error with no code shows its text.
    const plain = accountProblem({ ok: false, msg: 'quote failed' }, 6, 'USDC', 'takeout')
    expect(plain.lead).toBe("Couldn't work out the figures.")
    expect(plain.detail).toBe('Quote failed')
  })

  it('asks for the missing NEAR rounded up to what a wallet sends, with the account', () => {
    const p = problem(REFUSED_FUND_NEAR, { nearMissing: '500000000000000000003', account: 'abc.multica.near' })
    expect(p.topUp).toEqual({ amount: '0.00050001', account: 'abc.multica.near' })
    // No build here registers a NEAR wallet: the line says Caribou can't send it.
    expect(app.user.assets[NEAR_ID]).toBeUndefined()
    expect(p.detail).toBe("Send 0.00050001 NEAR to this account, then try again. NEAR you already sent needs to arrive first. Caribou can't send NEAR. Send it from another NEAR wallet or an exchange.")
    // With a NEAR asset registered, the line stays as it is.
    app.user.assets[NEAR_ID] = makeAsset(NEAR_ID, 'near')
    expect(problem(REFUSED_FUND_NEAR, { nearMissing: '500000000000000000003', account: 'abc.multica.near' }).detail)
      .toBe('Send 0.00050001 NEAR to this account, then try again. NEAR you already sent needs to arrive first.')
    delete app.user.assets[NEAR_ID]
    // An exact multiple isn't rounded up.
    expect(nearTopUp({ nearMissing: '10000000000000000000000', account: 'a' })?.amount).toBe('0.01')
    expect(nearTopUp({ nearMissing: '1', account: 'a' })?.amount).toBe('0.00000001')
    expect(nearTopUp({ nearMissing: 'x', account: 'a' })).toBeNull()
  })

  it('says a refused execute sent nothing', () => {
    for (const code of [REFUSED_BUSY, REFUSED_FUND_NEAR, REFUSED_UNAVAILABLE, REFUSED_TOO_SMALL]) {
      expect(accountRefusal(code)).toBe('Nothing was sent. The figures below say why.')
    }
    expect(accountRefusal(REFUSED_NOT_ADMITTED, { admission: ['window'] }))
      .toBe('Nothing was sent. Caribou is still running its checks on this lending account. Try again later.')
    expect(accountRefusal(REFUSED_PREVIEW_AGAIN)).toBe('Something changed since these figures were checked, so nothing was sent. Check the new figures, then confirm again.')
  })
})

/*
 * Where to
 */

describe('where to', () => {
  it('lists the same coin, then the other dollar coin, then the rest, with a hint for a network without its fee coin', () => {
    const d = destinations('USDC', new Set([usdcEthID, usdtEthID, usdcPolygonID, btcID]))
    expect(d.map(x => [x.assetID, x.group])).toEqual([[usdcEthID, 'same'], [usdcPolygonID, 'same'], [usdtEthID, 'dollar'], [btcID, 'other']])
    expect(d.find(x => x.assetID === usdcPolygonID)?.hint).toBe('No POL on Polygon to move it on from there')
    expect(d.find(x => x.assetID === usdcEthID)?.hint).toBe('')
  })

  it('goes to the network of the last supply of the coin, else where the wallet holds the most', async () => {
    const d = destinations('USDC', new Set([usdcEthID, usdtEthID, usdcPolygonID, btcID]))
    expect(defaultDestination('USDC', d)).toBe(usdcEthID)
    await setOps([
      op({ id: 'a', kind: 'supply', outcome: 'done', walletAssetID: usdcPolygonID, createdAt: new Date(NOW - 60 * MIN).toISOString() }),
      op({ id: 'b', kind: 'supply', outcome: 'done', walletAssetID: usdtEthID, createdAt: new Date(NOW - 90 * MIN).toISOString() })
    ])
    expect(defaultDestination('USDC', d)).toBe(usdcPolygonID)
    // Bitcoin's asset ID is 0 and is a destination like any other.
    expect(defaultDestination('USDC', destinations('USDC', new Set([btcID])))).toBe(btcID)
  })
  it('offers a coin\'s own wallet first for a coin that isn\'t cash', () => {
    // BTC in the lending account, with a Bitcoin wallet and dollar wallets:
    // it goes back to Bitcoin before any swap into dollars.
    const d = destinations('BTC', new Set([usdcEthID, usdtEthID, btcID]))
    expect(d[0]).toMatchObject({ assetID: btcID, group: 'same' })
    expect(d.slice(1).map(x => x.group)).toEqual(['dollar', 'dollar'])
    expect(defaultDestination('BTC', d)).toBe(btcID)
  })
})

/*
 * The check step
 */

describe('the check step', () => {
  it('shows what leaves in exact coins with dollars at the preview\'s price, and the least in exact units', () => {
    // 1.264 USDC at a quote price of $0.90.
    const f = takeOutFigures(withdrawal({ gross: '1264000', amount: '1254000', amountInUSD: '1.1286', minAtomsOut: 1215720, atomsOut: 1240000 }), 'USDC')
    expect(coinText(f.takeOut!)).toBe('1.264 USDC')
    expect(usdText(f.takeOut)).toBe('$1.13')
    expect(f.least).toBe('1.21572 USDC')
    // An unpriced sweep of NEAR keeps every digit.
    const near = unlentFigures(sweep({ tokenID: 'wrap.near', symbol: 'NEAR', decimals: 24, amount: '1234567890123456789012345', balance: '1234567890123456789012345', amountInUSD: undefined }), 'NEAR')
    expect(coinText(near.amount!)).toBe('1.234567890123456789012345 NEAR')
    expect(usdText(near.amount)).toBe('')
    expect(coinText({ coins: 2500, ticker: 'USDC', precision: 6, usd: 2500, exact: '2500' })).toBe('2,500 USDC')
    // "About" never reads below "at least": 1.2626 would round to 1.26
    // under a least of 1.262555, so it is written exactly.
    const close = takeOutFigures(withdrawal({ atomsOut: 1262600, minAtomsOut: 1262555 }), 'USDC')
    expect(close.get).toBe('1.2626 USDC')
    expect(close.least).toBe('1.262555 USDC')
    expect(takeOutFigures(withdrawal(), 'USDC').get).toBe('499 USDC')
  })

  it('shows the held amount exactly before a sweep\'s preview arrives', async () => {
    vi.useFakeTimers({ now: NOW })
    applyLending([makeMarket('USDC', 1000, 0, 1000), makeMarket('NEAR', 0, 0, 0, {
      tokenID: 'wrap.near', fiatTicker: 'NEAR', decimals: 24,
      unlent: { amount: '1234567890123456789012345', time: T0, status: 'current' },
      value: { amount: '1234567890123456789012345', time: T0, status: 'current' }
    })])
    server({ sweep: [] })
    const { result } = renderHook(() => useUnlent({ tokenID: 'wrap.near', mode: 'send' }))
    await flush()
    expect(result.current.preview).toBeNull()
    expect(coinText(result.current.amount!)).toBe('1.234567890123456789012345 NEAR')
    expect(result.current.label).toBe('Send 1.234567890123456789012345 NEAR to your wallet')
  })

  it('values the fee and the swap at one coin price', () => {
    const f = takeOutFigures(withdrawal(), 'USDC')
    expect(f.takeOut?.usd).toBe(500)
    expect(f.keeps?.usd).toBe(500)
    expect(f.fee?.usd).toBeCloseTo(0.01)
    // What stays lent under a cent is a leftover, not lent: no line. One
    // atom is what All is expected to leave.
    expect(takeOutFigures(withdrawal({ remaining: '1' }), 'USDC').keeps).toBeNull()
    expect(takeOutFigures(withdrawal({ remaining: '10000' }), 'USDC').keeps?.usd).toBeCloseTo(0.01)
    expect(f.swapUsd).toBeCloseTo(0.99)
    expect(f.totalUsd).toBeCloseTo(1)
    expect(f.get).toBe('499 USDC')
    expect(f.least).toBe('496 USDC')
    expect(f.caribou).toBe('none')
    expect(f.lowered).toBe(false)
    expect(takeOutFigures(withdrawal({ caribouFee: { bps: 20, amount: '1000000', usd: '1.00' } }), 'USDC').caribou).toBe('$1.00')
    expect(f.network).toBe('Ethereum')
  })

  it('writes exact coins, 24 decimals included, and says what lowered an amount only when told', () => {
    expect(exactCoins('1264000', 6)).toBe('1.264')
    expect(exactCoins('1000000', 6)).toBe('1')
    expect(exactCoins('5', 6)).toBe('0.000005')
    expect(exactCoins('123456789012345678901234567', 24)).toBe('123.456789012345678901234567')
    expect(exactCoins('x', 6)).toBe('')
    expect(takeOutFigures(withdrawal({ lowered: true, loweredBy: 'pool' }), 'USDC').loweredWhy).toBe('The rest of the pool is lent out. More frees up as borrowers pay back.')
    expect(takeOutFigures(withdrawal({ lowered: true, loweredBy: 'balance' }), 'USDC').loweredWhy).toBe("That's all you have lent of this coin.")
    expect(takeOutFigures(withdrawal({ lowered: true }), 'USDC').loweredWhy).toBe('')
  })

  it('counts the swap in coins at one price for the same coin, and by the quote\'s two dollar values for two coins', () => {
    // The same coin: 499.99 in, 499 out, at the quote's price of $1.002:
    // 0.99 coins, whatever the quote's dollar value out says.
    const same = takeOutFigures(withdrawal({ amountInUSD: '500.99', amountOutUSD: '400.00' }), 'USDC')
    expect(same.swapUsd).toBeCloseTo(0.99 * 500.99 / 499.99)
    expect(same.fee?.usd).toBeCloseTo(0.01 * 500.99 / 499.99)
    // Two coins: the quote's dollar values, both above zero.
    const btc = takeOutFigures(withdrawal({ destAssetID: btcID, atomsOut: 499000, minAtomsOut: 496000, amountOutUSD: '497.00' }), 'USDC')
    expect(btc.swapUsd).toBeCloseTo(2.99)
    expect(btc.network).toBe('')
    expect(takeOutFigures(withdrawal({ destAssetID: btcID, amountOutUSD: '0' }), 'USDC').swapUsd).toBeNull()
  })

  it('says unlent money may cover a shortfall only when there is some', () => {
    expect(unlentCoverText(USDC_TOKEN)).toBe('')
    lend(1000, 25)
    expect(unlentCoverText(USDC_TOKEN)).toBe("If the pool releases less than this, money in your account that isn't earning may cover some or all of the difference.")
  })
})

/*
 * How a withdrawal ends
 */

describe('how a withdrawal ends', () => {
  const end = (over: Partial<LendingOp>, result = null as Parameters<typeof accountProgress>[2]) => accountProgress(op(over), NOW, result)

  it('asks the pool until the states prove more', () => {
    const p = end({})
    expect(p.end).toBeNull()
    expect(p.stages.map(s => [s.title, s.state])).toEqual([['Asking the pool', 'now'], ['On its way to your wallet', 'wait'], ['Paid out to your wallet', 'wait']])
    const moved = end({ state: 'DELIVERING', leg: { depositAddress: 'addr', depositTxID: '0xabc', status: 'PROCESSING' } })
    expect(moved.stages.map(s => s.state)).toEqual(['done', 'now', 'wait'])
  })

  it('says what the swap service reported when paid out, never the quote', () => {
    const p = end({ outcome: 'done', state: 'WITHDRAWN', walletAtoms: '498500000' })
    expect(p.end).toBe('done')
    expect(p.notice?.text).toBe('498.50 USDC was paid out to your wallet on Ethereum.')
    // A coin that is its own network names none.
    expect(end({ outcome: 'done', state: 'WITHDRAWN', walletAssetID: btcID, walletAtoms: '2275000' }).notice?.text).toBe('0.02275 BTC was paid out to your wallet.')
    expect(end({ outcome: 'done', state: 'WITHDRAWN' }).notice).toBeNull()
  })

  it('makes no claim about the money for a request not carried out', () => {
    const p = end({ outcome: 'failed', state: 'NOT_EXECUTED' })
    expect(p.end).toBe('notExecuted')
    expect(p.title).toBe("This request wasn't carried out")
    expect(p.notice?.text).toBe('Caribou is reading your balances again.')
  })

  it('follows a refund that is still running', () => {
    const p = end({ state: 'DELIVERING', leg: { depositAddress: 'a', depositTxID: '0x', status: 'REFUNDED' } })
    expect(p.end).toBeNull()
    expect(p.notice?.title).toBe('The swap service is sending it back')
  })

  it('says stranded money came back, in the past tense', () => {
    const p = end({ outcome: 'stranded', state: 'STRANDED', stranded: '499000000' })
    expect(p.end).toBe('stranded')
    expect(p.title).toBe('$499.00 came back to your lending account')
  })

  it('says only what the receipts prove when the pool failed, and calls it no refund', () => {
    // What moved into the account is the stranded amount, not the amount
    // released, which includes the fee.
    const p = end({ outcome: 'failed', state: 'EXEC_FAILED', stranded: '199990000' }, { known: true, released: '200000000', fee: '10000' })
    expect(p.end).toBe('execFailed')
    expect(p.notice?.text).toBe('A fee of $0.01 was paid. $199.99 moved into your lending account.')
    expect(p.notice?.text).not.toMatch(/refund/i)
    const unproven = end({ outcome: 'failed', state: 'EXEC_FAILED' }, { known: true, released: '0' })
    expect(unproven.notice?.text).toBe('Check your balance in Earn.')
    // Zero figures are left out of the lines.
    expect(resultLines(op(), { known: true, released: '0', fee: '10000', remaining: '0', remainingAt: T0 }, NOW)).toEqual([{ label: "RHEA's fee, included", value: '$0.01' }])
  })

  it('shows a payout sent back as coming back to the account, the pool done', () => {
    const p = end({ state: 'DELIVERING', leg: { depositAddress: 'a', depositTxID: '0x', status: 'REFUNDED' } })
    expect(p.stages.map(s => [s.title, s.state])).toEqual([['Asking the pool', 'done'], ['Coming back to your lending account', 'now']])
    const sweepBack = end({ kind: 'sweep', amount: '25000000', state: 'DELIVERING', leg: { depositAddress: 'a', depositTxID: '0x', status: 'REFUNDED' } })
    expect(sweepBack.stages.map(s => [s.title, s.state])).toEqual([['Starting the transfer', 'done'], ['Coming back to your lending account', 'now']])
  })

  it('makes no claim after a failed swap, and says what it couldn\'t confirm', () => {
    const failed = end({ outcome: 'failed', state: 'DELIVERING', leg: { depositAddress: 'a', depositTxID: '0x', status: 'FAILED' } })
    expect(failed.end).toBe('failed')
    expect(failed.notice?.text).toBe('Check your balances in Earn and in your wallet.')
    const inferred = end({ outcome: 'failed', state: 'DELIVERING', leg: { depositAddress: 'a', depositTxID: '0x', status: 'SUCCESS', inferred: true } })
    expect(inferred.end).toBe('unknown')
    expect(inferred.title).toBe("Caribou couldn't confirm what happened")
    expect(end({ outcome: 'failed', state: 'NONCE_CONSUMED_UNATTRIBUTED' }).end).toBe('unknown')
  })

  it('lists the released amount with the fee in it, the part unlent money covered, and what still earns as of a reading', () => {
    const lines = resultLines(op(), { known: true, released: '500000000', fee: '10000', drawnFromUnlent: '3000000', remaining: '500000000', remainingAt: new Date(NOW - 2 * MIN).toISOString() }, NOW)
    expect(lines).toEqual([
      { label: 'The pool released', value: '$500.00' },
      { label: "RHEA's fee, included", value: '$0.01' },
      { label: "Covered by money that wasn't earning", value: '$3.00' },
      { label: 'Still earning, as of 2 minutes ago', value: '$500.00' }
    ])
    // An unproven fee and a reading without its time are left out.
    expect(resultLines(op(), { known: true, released: '500000000', remaining: '1' }, NOW)).toEqual([{ label: 'The pool released', value: '$500.00' }])
    expect(resultLines(op(), { known: false }, NOW)).toEqual([])
  })

  it('says earlier activity it cannot confirm holds take-outs until nothing has changed for a while', () => {
    const text = admissionText(['window', 'gap'])
    expect(text).toBe('Caribou is still running its checks on this lending account. Try again later.')
    const held = admissionText(['gap'])
    expect(held).toBe("Caribou found earlier activity on this lending account that it can't confirm. Money can be taken out once nothing has changed for about twelve minutes.")
    expect(held).not.toMatch(/try again/i)
    expect(admissionText(['checkpoint'])).toBe('Caribou is checking earlier requests on this lending account. Try again later.')
  })

  it('leaves out what still earns when it is a leftover under a cent', () => {
    const at = new Date(NOW - 2 * MIN).toISOString()
    const still = (remaining: string) => resultLines(op(), { known: true, released: '500000000', remaining, remainingAt: at }, NOW).map(l => l.label)
    // 0.004 USDC: interest that kept accruing until the request ran.
    expect(still('4000')).toEqual(['The pool released'])
    // A cent or more still shows.
    expect(still('10000')).toEqual(['The pool released', 'Still earning, as of 2 minutes ago'])
    // Without a price nothing says it is a leftover, so it shows.
    app.user.tickerRates = { ...app.user.tickerRates, USDC: 0 }
    expect(still('4000')).toEqual(['The pool released', 'Still earning, as of 2 minutes ago'])
  })

  it('says Caribou stopped checking on a dismissed take-out or sweep, with one title for all', () => {
    for (const over of [{ kind: 'withdraw' }, { kind: 'sweep', leg: { depositAddress: 'a' } }, { kind: 'sweep' }] as Partial<LendingOp>[]) {
      const p = accountProgress(op({ ...over, amount: '25000000', outcome: 'dismissed', state: 'REFUNDED', dismissal: {} }), NOW)
      expect(p.end).toBe('dismissed')
      expect(p.title).toBe('Caribou stopped checking on this')
      expect(p.notice?.text).toBe('Caribou stopped before it knew how this ended, so it may still have gone through. Check your balances in Earn and in your wallet before you try again.')
    }
  })

  it('words a sweep into the pool and one to the wallet by where the money goes', () => {
    const into = accountProgress(op({ kind: 'sweep', amount: '25000000', outcome: 'done', state: 'SUPPLIED', supplied: '25000000' }), NOW)
    expect(into.title).toBe('$25.00 started earning interest')
    const out = accountProgress(op({ kind: 'sweep', amount: '25000000', leg: { depositAddress: 'a' } }), NOW)
    // That money wasn't lent: it is sent, not taken out.
    expect(out.title).toBe('Sending $25.00 to your wallet')
    expect(accountProgress(op({ kind: 'sweep', amount: '', leg: { depositAddress: 'a' } }), NOW).title).toBe('Sending it to your wallet')
    expect(accountProgress(op({ kind: 'withdraw', amount: '25000000' }), NOW).title).toBe('Taking out $25.00')
    expect(out.stages.map(s => s.title)).toEqual(['Starting the transfer', 'On its way to your wallet', 'Paid out to your wallet'])
    const fee = accountProgress(op({ kind: 'sweep', amount: '25000000', outcome: 'failed', state: 'EXEC_FAILED', fees: '3000000000000000000000' }), NOW)
    expect(fee.notice?.text).toBe('A fee of 0.003 NEAR was paid.')
  })

  it('shows both amounts when unlent money was lent in part, and nothing earning before it is settled', () => {
    const part = accountProgress(op({ kind: 'sweep', amount: '25000000', outcome: 'partial', state: 'PARTIAL', supplied: '22000000', stranded: '3000000' }), NOW)
    expect(part.end).toBe('partial')
    expect(part.title).toBe('$22.00 of $25.00 started earning interest')
    expect(part.notice?.text).toBe("$3.00 stayed in your lending account and didn't start earning.")
    // EXECUTED: the exec is recorded, its evidence not settled.
    const open = accountProgress(op({ kind: 'sweep', amount: '25000000', state: 'EXECUTED' }), NOW)
    expect(open.stages.map(s => [s.title, s.state])).toEqual([['Asking the pool', 'now'], ['Earning interest', 'wait']])
    expect(open.notice).toEqual({ kind: 'info', title: 'Caribou is checking on it', text: '' })
    const nonce = accountProgress(op({ state: 'NONCE_CONSUMED_UNATTRIBUTED' }), NOW)
    expect(nonce.notice?.title).toBe('Caribou is checking on it')
    expect(nonce.notice?.text).toBe('')
  })
})

describe('what is under way, by direction', () => {
  it('names each entry by its own source and outcome', () => {
    // What came back is the proved refund, not the amount sent.
    expect(recentLine(op({ outcome: 'stranded', stranded: '499000000' }), NOW)).toBe('You took out $500.00 4 minutes ago. $499.00 came back to your lending account.')
    expect(recentLine(op({ outcome: 'stranded' }), NOW)).toBe('You took out $500.00 4 minutes ago. Some or all of it came back to your lending account.')
    expect(recentLine(op({ kind: 'sweep', amount: '25000000', outcome: 'partial', state: 'PARTIAL', supplied: '22000000', stranded: '3000000' }), NOW))
      .toBe("You lent $22.00 of $25.00 that wasn't earning 4 minutes ago. The rest stayed in your lending account.")
    expect(recentLine(op({ kind: 'sweep', amount: '25000000', leg: { depositAddress: 'a' }, outcome: 'done' }), NOW))
      .toBe("You sent $25.00 that wasn't earning to your wallet 4 minutes ago.")
    expect(recentLine(op({ kind: 'sweep', amount: '25000000', outcome: 'done', supplied: '25000000' }), NOW))
      .toBe("You lent $25.00 that wasn't earning 4 minutes ago.")
    expect(recentLine(op({ kind: 'sweep', amount: '25000000' }), NOW))
      .toBe("You started lending $25.00 that wasn't earning 4 minutes ago. Caribou is checking on it.")
  })
})

/*
 * The leftover rule
 */

describe('leftovers', () => {
  it("doesn't count less than a cent left lent, with one coin", () => {
    applyLending([makeMarket('USDC', 0.004, 0, 0.004)])
    expect(leftoverOnly(cashHolding())).toBe(true)
    expect(earnHeld(cashHolding())).toBe(false)
    expect(earnMarketRows(cashHolding(), earnCoins())).toEqual([])
    applyLending([makeMarket('USDC', 0.02, 0, 0.02)])
    expect(leftoverOnly(cashHolding())).toBe(false)
    expect(earnHeld(cashHolding())).toBe(true)
  })

  it('adds up every coin, and counts nothing with money not earning or on its way', async () => {
    applyLending([makeMarket('USDC', 0.004, 0, 0.004), makeMarket('USDT', 0.004, 0, 0.004)])
    expect(leftoverOnly(cashHolding())).toBe(true)
    applyLending([makeMarket('USDC', 0.006, 0, 0.006), makeMarket('USDT', 0.006, 0, 0.006)])
    expect(leftoverOnly(cashHolding())).toBe(false)
    applyLending([makeMarket('USDC', 0.004, 1, 1.004)])
    expect(leftoverOnly(cashHolding())).toBe(false)
    applyLending([makeMarket('USDC', 0.004, 0, 0.004)])
    await setOps([op()])
    expect(leftoverOnly(cashHolding())).toBe(false)
  })

  it('looks at every listed coin and at unlisted ones, not only cash', () => {
    // 0.004 USDC left, and a NEAR market with money lent and not lent.
    applyLending([makeMarket('USDC', 0.004, 0, 0.004), nearMarket('1500000000000000000000000', '250000000000000000000000')])
    expect(leftoverOnly(cashHolding())).toBe(false)
    expect(earnHeld(cashHolding())).toBe(true)
    applyLending([makeMarket('USDC', 0.004, 0, 0.004)], { unlisted: ['wrap.near'] })
    expect(leftoverOnly(cashHolding())).toBe(false)
  })

  it('needs a current reading', () => {
    applyLending([makeMarket('USDC', 0.004, 0, 0.004, {
      lent: { amount: '4000', time: T0, status: 'checking' },
      value: { amount: '4000', time: T0, status: 'checking' }
    })])
    expect(leftoverOnly(cashHolding())).toBe(false)
  })
})

// nearMarket is a 24-decimal NEAR market with exact amounts in yoctoNEAR.
function nearMarket (lent: string, unlent: string) {
  const at = (amount: string) => ({ amount, time: T0, status: 'current' as const })
  return makeMarket('NEAR', 0, 0, 0, { tokenID: 'wrap.near', decimals: 24, lent: at(lent), unlent: at(unlent), value: at('0'), interestInBalance: at('0') })
}

describe('notice buttons', () => {
  it('shows a coin that is not cash with its exact amounts, to take out or send, never to lend', () => {
    // A restored account that holds only NEAR keeps the page.
    applyLending([nearMarket('1500000000000000000000001', '250000000000000000000000')])
    expect(earnHeld(cashHolding())).toBe(true)
    const n = heldNotices(cashHolding(), NOW).find(x => x.key === 'other:wrap.near')
    expect(n?.title).toBe('1.500000000000000000000001 NEAR lent and 0.25 NEAR not earning in your lending account')
    expect(n?.actions?.map(a => [a.kind, a.label])).toEqual([['takeout', 'Take out'], ['send', 'Send it to your wallet']])
    applyLending([nearMarket('0', '250000000000000000000000')])
    expect(heldNotices(cashHolding(), NOW).find(x => x.key === 'other:wrap.near')?.actions?.map(a => a.kind)).toEqual(['send'])
  })

  it('offers Lend it and Send it at an end only from a summary read after it', () => {
    lend(1000, 25)
    const ended = (endedAt?: string) => op({ outcome: 'stranded', state: 'STRANDED', endedAt })
    // The summary's readings are at T0.
    expect(unlentAfter(ended(new Date(NOW - MIN).toISOString()), USDC_TOKEN, false)).toBe(25)
    expect(unlentAfter(ended(new Date(NOW + MIN).toISOString()), USDC_TOKEN, false)).toBe(0)
    expect(unlentAfter(ended(new Date(NOW + MIN).toISOString()), USDC_TOKEN, true)).toBe(0)
    // With no time to compare, only once the summary was read again.
    expect(unlentAfter(ended(), USDC_TOKEN, false)).toBe(0)
    expect(unlentAfter(ended(), USDC_TOKEN, true)).toBe(25)
    expect(unlentAfter(op(), USDC_TOKEN, true)).toBe(0)
  })

  it('opens Take out on a coin that is lent', () => {
    applyLending([makeMarket('USDC', 0, 500, 500), makeMarket('USDT', 200, 0, 200)])
    expect(mostLent()).toBe('USDT')
  })

  it('offers to lend or send money that arrived without earning', () => {
    lend(1000, 25)
    const n = heldNotices(cashHolding(), NOW).find(x => x.key.startsWith('unlent:'))
    expect(n?.actions?.map(a => [a.kind, a.label, a.tokenID])).toEqual([['lend', 'Lend it', USDC_TOKEN], ['send', 'Send it to your wallet', USDC_TOKEN]])
  })
})

/*
 * The dialogs
 */

function server (opts: { withdraw?: unknown[], sweep?: unknown[], wex?: unknown[], sex?: unknown[], supply?: unknown[], supex?: unknown[] }) {
  const queues: Record<string, unknown[]> = {
    '/api/rhea/withdraw/preview': opts.withdraw ?? [],
    '/api/rhea/sweep/preview': opts.sweep ?? [],
    '/api/rhea/supply/preview': opts.supply ?? []
  }
  const last: Record<string, unknown> = {}
  vi.mocked(postJSON).mockImplementation(async (path: string) => {
    if (path in queues) {
      const q = queues[path]
      const next = q.length ? q.shift() : undefined
      if (next !== undefined) last[path] = next instanceof Promise ? next : (next as { previewID?: string }).previewID ? { ok: true, preview: next } : next
      return await (last[path] ?? { ok: false, msg: 'no preview' })
    }
    if (path === '/api/rhea/withdraw/execute') return opts.wex?.shift() ?? { ok: false, errMsg: 'network error' }
    if (path === '/api/rhea/sweep/execute') return opts.sex?.shift() ?? { ok: false, errMsg: 'network error' }
    if (path === '/api/rhea/supply/execute') return opts.supex?.shift() ?? { ok: false, errMsg: 'network error' }
    return { ok: false }
  })
}

const calls = (path: string) => vi.mocked(postJSON).mock.calls.filter(c => c[0] === path)
const flush = async () => { await act(async () => { await vi.advanceTimersByTimeAsync(0) }) }

describe('the Take out dialog', () => {
  beforeEach(() => {
    vi.useFakeTimers({ now: NOW })
  })

  it('asks with the gross amount and the fee included, and for the most with All', async () => {
    server({ withdraw: [withdrawal(), withdrawal({ previewID: 'w2', gross: '1000000000', amount: '999990000', amountInUSD: '999.99' })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    expect(result.current.destination?.assetID).toBe(usdcEthID)
    expect(postJSON).not.toHaveBeenCalled()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    expect(calls('/api/rhea/withdraw/preview')[0][1]).toEqual({ tokenID: USDC_TOKEN, destAssetID: usdcEthID, amount: '500000000', includesFee: true })
    expect(result.current.label).toBe('Take out $500.00')
    act(() => result.current.back())
    act(() => result.current.takeAll())
    act(() => result.current.toCheck())
    await flush()
    expect(calls('/api/rhea/withdraw/preview')[1][1]).toEqual({ tokenID: USDC_TOKEN, destAssetID: usdcEthID, amount: '', includesFee: true })
    expect(result.current.label).toBe('Take out $1,000.00')
  })

  it('says another when a take-out from the last day is listed', async () => {
    server({ withdraw: [withdrawal({ ops: [op({ id: 'w0', outcome: 'done', state: 'WITHDRAWN' })] })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    expect(result.current.label).toBe('Take out another $500.00')
  })

  it('names the lower amount when the pool lets out less', async () => {
    server({ withdraw: [withdrawal({ gross: '300000000', amount: '299990000', amountInUSD: '299.99', lowered: true })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    expect(result.current.figures?.lowered).toBe(true)
    expect(result.current.label).toBe('Take out $300.00')
    expect(result.current.canTakeOut).toBe(true)
  })

  it('clears the password when a refresh for the same inputs moves another amount', async () => {
    app.appSettings.sendRequiresPassword = true
    // 500 typed, lowered to 200; then the pool frees up and the refresh is for 500.
    server({ withdraw: [withdrawal({ gross: '200000000', amount: '199990000', amountInUSD: '199.99', lowered: true }), withdrawal()] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    act(() => result.current.setPW('secret'))
    expect(result.current.canTakeOut).toBe(true)
    await act(async () => { await vi.advanceTimersByTimeAsync(PREVIEW_REFRESH_MS) })
    expect(result.current.label).toBe('Take out $500.00')
    expect(result.current.pw).toBe('')
    expect(result.current.canTakeOut).toBe(false)
    expect(result.current.note).toBe('The amount changed. Check it, then type your password again.')
    // The request stays the one typed.
    expect(calls('/api/rhea/withdraw/preview').map(c => (c[1] as { amount: string }).amount)).toEqual(['500000000', '500000000'])
    act(() => result.current.setPW('secret'))
    expect(result.current.note).toBe('')
    expect(result.current.canTakeOut).toBe(true)
  })

  // "All" is the whole supplied balance, which interest raises a few base
  // units between previews, and the quote's deliveries with it.
  const allOf = (n: number, previewID: string, delivered = n) => withdrawal({
    gross: String(1000000000 + n),
    amount: String(999990000 + n),
    atomsOut: 999e6 + delivered,
    minAtomsOut: 996e6 + delivered,
    amountInUSD: '999.99',
    previewID
  })
  // checkAll opens the check step for "All" against previews, and types
  // the password.
  const checkAll = async (previews: unknown[]) => {
    app.appSettings.sendRequiresPassword = true
    server({ withdraw: previews })
    const r = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => r.result.current.takeAll())
    act(() => r.result.current.toCheck())
    await flush()
    act(() => r.result.current.setPW('secret'))
    return r.result
  }
  const refresh = async () => { await act(async () => { await vi.advanceTimersByTimeAsync(PREVIEW_REFRESH_MS) }) }
  const CHANGED = 'The amount changed. Check it, then type your password again.'

  it('keeps the password while "All" grows, follows the new figures, and clears it when it falls', async () => {
    const result = await checkAll([allOf(0, 'w1'), allOf(16, 'w2'), allOf(40, 'w3'), allOf(24, 'w4')])
    for (const [gross, previewID] of [['1000000016', 'w2'], ['1000000040', 'w3']]) {
      await refresh()
      expect(result.current.preview?.gross).toBe(gross)
      expect(result.current.preview?.previewID).toBe(previewID)
      expect(result.current.pw).toBe('secret')
      expect(result.current.note).toBe('')
      expect(result.current.canTakeOut).toBe(true)
    }
    // A fall is a change, though it is still above the first.
    await refresh()
    expect(result.current.preview?.gross).toBe('1000000024')
    expect(result.current.pw).toBe('')
    expect(result.current.note).toBe(CHANGED)
    expect(calls('/api/rhea/withdraw/preview').map(c => (c[1] as { amount: string }).amount)).toEqual(['', '', '', ''])
  })

  // A rise of more than one part in ten thousand is no interest: a supply
  // that landed in between, here or on another device.
  it.each([
    ['keeps the password through a rise of "All" of exactly the bound', [100000], true],
    ['clears the password when "All" rises by more than the bound', [100001], false],
    // Each step is within the bound; all of it isn't.
    ['clears the password when "All" rises past the bound in steps', [90000, 180000], false]
  ])('%s', async (_name, rises, held) => {
    const result = await checkAll([allOf(0, 'w1'), ...rises.map((n, i) => allOf(n, `w${i + 2}`))])
    for (let i = 0; i < rises.length - 1; i++) {
      await refresh()
      expect(result.current.pw).toBe('secret')
    }
    await refresh()
    expect(result.current.preview?.previewID).toBe(`w${rises.length + 1}`)
    expect(result.current.pw).toBe(held ? 'secret' : '')
    expect(result.current.note).toBe(held ? '' : CHANGED)
  })

  it('measures a rise of "All" from where the password was last cleared', async () => {
    // 90,000 then a jump clears at 1,000,190,000; from there 90,000 more
    // is within the bound again.
    const result = await checkAll([allOf(0, 'w1'), allOf(90000, 'w2'), allOf(190000, 'w3'), allOf(280000, 'w4')])
    await refresh()
    await refresh()
    expect(result.current.pw).toBe('')
    act(() => result.current.setPW('secret'))
    await refresh()
    expect(result.current.preview?.previewID).toBe('w4')
    expect(result.current.pw).toBe('secret')
    expect(result.current.note).toBe('')
  })

  it('measures a rise of "All" from where the password was emptied by hand', async () => {
    const result = await checkAll([allOf(0, 'w1'), allOf(90000, 'w2'), allOf(180000, 'w3')])
    await refresh()
    expect(result.current.pw).toBe('secret')
    act(() => result.current.setPW(''))
    act(() => result.current.setPW('secret'))
    await refresh()
    expect(result.current.preview?.previewID).toBe('w3')
    expect(result.current.pw).toBe('secret')
    expect(result.current.note).toBe('')
  })

  it('clears the password when "All" comes back down to where it was', async () => {
    const result = await checkAll([allOf(0, 'w1'), allOf(16, 'w2'), allOf(0, 'w3')])
    await refresh()
    expect(result.current.pw).toBe('secret')
    await refresh()
    expect(result.current.preview?.previewID).toBe('w3')
    expect(result.current.pw).toBe('')
    expect(result.current.note).toBe(CHANGED)
  })

  it('clears the password when a typed amount grows', async () => {
    app.appSettings.sendRequiresPassword = true
    server({ withdraw: [withdrawal({ gross: '200000000', amount: '199990000', amountInUSD: '199.99', lowered: true }), withdrawal({ gross: '200000016', amount: '199990016', amountInUSD: '199.99', lowered: true, previewID: 'w2' })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    act(() => result.current.setPW('secret'))
    await refresh()
    expect(result.current.pw).toBe('')
    expect(result.current.note).toBe('The amount changed. Check it, then type your password again.')
  })

  describe('while a phone slide is pressed', () => {
    it('keeps the figures it began on, and shows the new ones at the release', async () => {
      const result = await checkAll([allOf(0, 'w1'), allOf(100001, 'w2')])
      const key = result.current.slideKey
      act(() => result.current.hold(true))
      await refresh()
      expect(calls('/api/rhea/withdraw/preview')).toHaveLength(2)
      expect(result.current.preview?.previewID).toBe('w1')
      expect(result.current.pw).toBe('secret')
      expect(result.current.slideKey).toBe(key)
      act(() => result.current.hold(false))
      expect(result.current.preview?.previewID).toBe('w2')
      expect(result.current.pw).toBe('')
      expect(result.current.note).toBe(CHANGED)
      expect(result.current.slideKey).not.toBe(key)
    })

    it('holds back an answer to a request already out when the drag began', async () => {
      let answer: (v: unknown) => void = () => {}
      const late = new Promise(resolve => { answer = resolve })
      const result = await checkAll([allOf(0, 'w1'), late])
      await refresh()
      expect(calls('/api/rhea/withdraw/preview')).toHaveLength(2)
      act(() => result.current.hold(true))
      await act(async () => { answer({ ok: true, preview: allOf(100001, 'w2') }) })
      await flush()
      expect(result.current.preview?.previewID).toBe('w1')
      act(() => result.current.hold(false))
      expect(result.current.preview?.previewID).toBe('w2')
    })

    it('sends the figures it began on at a release that commits, and drops what arrived', async () => {
      const result = await checkAll([allOf(0, 'w1'), allOf(100001, 'w2')])
      act(() => result.current.hold(true))
      await refresh()
      act(() => { result.current.takeOut(); result.current.hold(false) })
      await flush()
      expect(calls('/api/rhea/withdraw/execute').map(c => c[1])[0]).toEqual({ previewID: 'w1', pass: 'secret' })
      expect(result.current.preview?.previewID).toBe('w1')
    })
  })

  it('without a password, asks for a check of a changed amount and clears it on a press or new inputs', async () => {
    const lowered = withdrawal({ gross: '200000000', amount: '199990000', amountInUSD: '199.99', lowered: true })
    server({ withdraw: [lowered, withdrawal(), withdrawal({ gross: '400000000', amount: '399990000', amountInUSD: '399.99', previewID: 'w3' }), withdrawal({ gross: '200000000', amount: '199990000', amountInUSD: '199.99', lowered: true, previewID: 'w4' })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    await act(async () => { await vi.advanceTimersByTimeAsync(PREVIEW_REFRESH_MS) })
    expect(result.current.note).toBe('The amount changed. Check it before you confirm.')
    expect(result.current.canTakeOut).toBe(true)
    // New inputs clear it.
    act(() => result.current.back())
    act(() => result.current.setAmount('400'))
    act(() => result.current.toCheck())
    await flush()
    expect(result.current.note).toBe('')
    // A press clears it.
    await act(async () => { await vi.advanceTimersByTimeAsync(PREVIEW_REFRESH_MS) })
    expect(result.current.note).toBe('The amount changed. Check it before you confirm.')
    await act(async () => { result.current.takeOut() })
    expect(result.current.note).not.toBe('The amount changed. Check it before you confirm.')
  })

  it('turns the button off when a refresh doesn\'t fit the inputs, until one does', async () => {
    server({ withdraw: [withdrawal(), withdrawal({ destAssetID: btcID, previewID: 'w2' }), { ok: true }, withdrawal({ previewID: 'w3' })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    expect(result.current.canTakeOut).toBe(true)
    // A Bitcoin preview arrives for an Ethereum take-out.
    await act(async () => { await vi.advanceTimersByTimeAsync(PREVIEW_REFRESH_MS) })
    expect(result.current.canTakeOut).toBe(false)
    expect(result.current.problem?.lead).toBe("Couldn't work out the figures.")
    // An empty answer keeps it off.
    await act(async () => { await vi.advanceTimersByTimeAsync(PREVIEW_REFRESH_MS) })
    expect(result.current.canTakeOut).toBe(false)
    expect(result.current.problem).not.toBeNull()
    await act(async () => { await vi.advanceTimersByTimeAsync(PREVIEW_REFRESH_MS) })
    expect(result.current.preview?.previewID).toBe('w3')
    expect(result.current.canTakeOut).toBe(true)
  })

  it('shows a refusal of the preview by its code', async () => {
    server({ withdraw: [{ ok: false, code: REFUSED_BUSY, msg: 'busy', details: { admission: ['pending'] } }] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    expect(result.current.problem?.lead).toBe('Another transfer from your lending account is still under way. Try again once it has finished.')
    expect(result.current.canTakeOut).toBe(false)
  })

  // lostThenRefused sends a take-out whose call is lost, closes the dialog,
  // and opens it again, where the settle call is refused.
  async function lostThenRefused (type: string, lowered = false) {
    const refused = { ok: false, refused: true, code: REFUSED_UNAVAILABLE, msg: 'refused', details: { reason: 'poolClosed' } }
    server({
      withdraw: [withdrawal(lowered ? { gross: '200000000', amount: '199990000', amountInUSD: '199.99', lowered: true } : {})],
      wex: [{ ok: false, errMsg: 'network error' }, refused]
    })
    const first = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => first.result.current.setAmount(type))
    act(() => first.result.current.toCheck())
    await flush()
    await act(async () => { first.result.current.takeOut() })
    expect(openTransfer()?.lost).toBe(true)
    first.unmount()
    vi.mocked(postJSON).mockClear()
    const again = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    expect(openTransfer()).toBeNull()
    expect(again.result.current.frozen).toBe(false)
    return again
  }

  it('after a final refusal, asks for the coin picked, never the old one', async () => {
    applyLending([makeMarket('USDC', 1000, 0, 1000), makeMarket('USDT', 800, 0, 800)])
    const again = await lostThenRefused('500')
    act(() => again.result.current.back())
    act(() => again.result.current.pickMarket('USDT'))
    act(() => again.result.current.setAmount('500'))
    expect(again.result.current.canContinue).toBe(true)
    act(() => again.result.current.toCheck())
    await flush()
    const asked = calls('/api/rhea/withdraw/preview').map(c => (c[1] as { tokenID: string }).tokenID)
    expect(asked[asked.length - 1]).toBe('usdt.tether-token.near')
    // The server answers with the USDC preview it still has: not for the
    // coin shown, so the button doesn't work.
    expect(again.result.current.market).toBe('USDT')
    expect(again.result.current.canTakeOut).toBe(false)
  })

  it('restores a typed amount as typed, never as "All"', async () => {
    const again = await lostThenRefused('500', true)
    expect(again.result.current.all).toBe(false)
    expect(again.result.current.amount).toBe('500')
    const bodies = calls('/api/rhea/withdraw/preview').map(c => c[1] as { amount: string })
    expect(bodies.length).toBeGreaterThan(0)
    expect(bodies.every(b => b.amount === '500000000')).toBe(true)
  })

  it('keeps the destination fixed at Continue, whatever loads later', async () => {
    app.appSettings.sendRequiresPassword = true
    server({ withdraw: [withdrawal(), withdrawal({ previewID: 'w2' })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    act(() => result.current.setPW('secret'))
    // The last supply came from Polygon: the default would now be USDC on
    // Polygon, but the check step keeps what was fixed.
    await setOps([op({ id: 's1', kind: 'supply', walletAssetID: usdcPolygonID, outcome: 'done' })])
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(calls('/api/rhea/withdraw/preview').every(c => (c[1] as { destAssetID: number }).destAssetID === usdcEthID)).toBe(true)
    expect(result.current.destination?.assetID).toBe(usdcEthID)
    expect(result.current.pw).toBe('secret')
    // A fixed destination the catalog no longer lists goes back to ask.
    act(() => result.current.back())
    act(() => result.current.pickDest(usdcPolygonID))
    act(() => result.current.toCheck())
    await flush()
    expect(result.current.step).toBe('check')
  })

  it('clears a typed password when the inputs change', async () => {
    app.appSettings.sendRequiresPassword = true
    server({ withdraw: [withdrawal(), withdrawal({ previewID: 'w2', destAssetID: usdcPolygonID })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    act(() => result.current.setPW('secret'))
    act(() => result.current.back())
    act(() => result.current.pickDest(usdcPolygonID))
    act(() => result.current.toCheck())
    await flush()
    expect(result.current.pw).toBe('')
  })

  it('takes the coin from the lending summary when rates and pools are not read', async () => {
    replies['/api/rhea/rates'] = { ok: false }
    replies['/api/rhea/markets'] = { ok: false }
    resetApp()
    setup()
    applyLending([makeMarket('USDC', 1000, 0, 1000), makeMarket('USDT', 800, 0, 800)])
    server({ withdraw: [withdrawal({ tokenID: 'usdt.tether-token.near', symbol: 'USDT', destAssetID: usdtEthID })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDT' }))
    await flush()
    act(() => result.current.setAmount('500'))
    expect(result.current.amountProblem).toBe('')
    expect(result.current.canContinue).toBe(true)
  })

  it('refuses a quote whose least delivery is zero', async () => {
    server({ withdraw: [withdrawal({ minAtomsOut: 0 })] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    expect(result.current.preview).not.toBeNull()
    expect(result.current.canTakeOut).toBe(false)
  })

  it('asks for a 24-decimal amount exactly', async () => {
    applyLending([makeMarket('USDC', 1000, 0, 1000), nearMarket('2000000000000000000000000', '0')])
    server({ withdraw: [] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'NEAR' }))
    await flush()
    act(() => result.current.setAmount('1.500000000000000000000001'))
    const pickBTC = () => result.current.pickDest(btcID)
    act(pickBTC)
    act(() => result.current.toCheck())
    await flush()
    expect(calls('/api/rhea/withdraw/preview')[0][1]).toEqual({ tokenID: 'wrap.near', destAssetID: btcID, amount: '1500000000000000000000001', includesFee: true })
    act(() => result.current.back())
    act(() => result.current.takeAll())
    expect(result.current.amount).toBe('2')
  })

  it('reads the result again until it is known with a dated reading, and after a failed read', async () => {
    const answers: unknown[] = [
      { ok: false, msg: 'down' },
      { ok: true, result: { known: true, released: '500000000', fee: '10000' } },
      { ok: true, result: { known: true, released: '500000000', fee: '10000', remaining: '500000000', remainingAt: T0 } }
    ]
    server({ withdraw: [withdrawal()], wex: [{ ok: true, op: op({ previewID: 'w1', state: 'FAILED', outcome: 'failed', leg: { depositAddress: 'a', depositTxID: '0x', status: 'FAILED' } }) }] })
    const base = vi.mocked(postJSON).getMockImplementation()!
    vi.mocked(postJSON).mockImplementation(async (path: string, body: unknown) => path === '/api/rhea/withdraw/result' ? answers.shift() ?? { ok: false, msg: 'none' } : base(path, body))
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    await act(async () => { result.current.takeOut() })
    await flush()
    expect(calls('/api/rhea/withdraw/result').length).toBe(1)
    expect(result.current.result).toBeNull()
    await act(async () => { await vi.advanceTimersByTimeAsync(RESULT_RETRY_MS) })
    expect(result.current.result?.known).toBe(true)
    // A failed payout in which the pool acted shows the proven fee.
    expect(resultLines(result.current.op!, result.current.result, NOW).map(l => l.label)).toContain("RHEA's fee, included")
    await act(async () => { await vi.advanceTimersByTimeAsync(RESULT_RETRY_MS) })
    expect(result.current.result?.remainingAt).toBe(T0)
    await act(async () => { await vi.advanceTimersByTimeAsync(3 * RESULT_RETRY_MS) })
    expect(calls('/api/rhea/withdraw/result').length).toBe(3)
  })

  it('reads no result for a request that wasn\'t carried out, and reads the balances again', async () => {
    server({ withdraw: [withdrawal()], wex: [{ ok: true, op: op({ previewID: 'w1', state: 'NOT_EXECUTED', outcome: 'failed' }) }] })
    const { result } = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => result.current.setAmount('500'))
    act(() => result.current.toCheck())
    await flush()
    const accountReads = () => vi.mocked(getJSON).mock.calls.filter(c => c[0] === '/api/rhea/account').length
    const before = accountReads()
    await act(async () => { result.current.takeOut() })
    await flush()
    await act(async () => { await vi.advanceTimersByTimeAsync(4 * RESULT_RETRY_MS) })
    expect(calls('/api/rhea/withdraw/result').length).toBe(0)
    expect(accountReads()).toBeGreaterThan(before)
  })

  it('keeps a lost take-out open, so that Send it sends nothing until it is settled', async () => {
    lend(1000, 25)
    server({ withdraw: [withdrawal()], sweep: [sweep()], wex: [{ ok: false, errMsg: 'network error' }, { ok: true, op: op({ previewID: 'w1' }) }] })
    const t = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => t.result.current.setAmount('500'))
    act(() => t.result.current.toCheck())
    await flush()
    await act(async () => { t.result.current.takeOut() })
    expect(openTransfer()?.kind).toBe('withdraw')
    t.unmount()
    // Send it, while the take-out is open: no preview, and nothing sent.
    const u = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'send' }))
    await flush()
    act(() => u.result.current.pickDest(btcID))
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(calls('/api/rhea/sweep/preview')).toEqual([])
    act(() => u.result.current.go())
    expect(calls('/api/rhea/sweep/execute')).toEqual([])
    u.unmount()
    // The Take out dialog settles it and shows it as what it was.
    const again = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    expect(again.result.current.frozen).toBe(true)
    await flush()
    expect(calls('/api/rhea/withdraw/execute').map(c => c[1])).toEqual([{ previewID: 'w1', pass: '' }, { previewID: 'w1', settle: true }])
    expect(again.result.current.step).toBe('way')
    expect(openTransfer()).toBeNull()
  })

  it('keeps a lost sweep to Bitcoin open, so that Take out sends nothing until it is settled', async () => {
    lend(1000, 25)
    server({ sweep: [sweep()], withdraw: [withdrawal()], sex: [{ ok: false, errMsg: 'network error' }] })
    const u = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'send' }))
    await flush()
    act(() => u.result.current.pickDest(btcID))
    await flush()
    expect(calls('/api/rhea/sweep/preview')[0][1]).toEqual({ tokenID: USDC_TOKEN, destAssetID: 0, amount: '' })
    await act(async () => { u.result.current.go() })
    expect(openTransfer()?.kind).toBe('sweep')
    expect(openTransfer()?.dest).toBe(0)
    u.unmount()
    const t = renderHook(() => useTakeOut({ ticker: 'USDC' }))
    await flush()
    act(() => t.result.current.setAmount('500'))
    act(() => t.result.current.toCheck())
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(calls('/api/rhea/withdraw/preview')).toEqual([])
    t.unmount()
    // The unlent dialog adopts it as a sweep to Bitcoin, whatever button
    // opened it.
    const again = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'lend' }))
    expect(again.result.current.mode).toBe('send')
    expect(again.result.current.frozen).toBe(true)
  })

  it('keeps a lost supply open, so that Lend it sends nothing until it is settled', async () => {
    lend(1000, 25)
    const supplyPV = {
      sourceAssetID: usdcEthID, tokenID: USDC_TOKEN, symbol: 'USDC', decimals: 6, atomsIn: 1000e6, amountInUSD: '1000.00', delivered: '998000000',
      minDelivered: '993000000', amountOutUSD: '998.00', creating: false, minSupplied: '992700000', networkFee: { assetID: ethID, amount: 50_000, usd: '0.15' },
      previewID: 'p1', ops: [], preparing: false, timeEstimate: 60
    }
    await setOps([op({ id: 'old', kind: 'supply', outcome: 'done', createdAt: new Date(NOW - 86400_000 * 3).toISOString() })])
    server({ supply: [supplyPV], sweep: [sweep({ toSupply: true, destAssetID: null })], supex: [{ ok: false, errMsg: 'network error' }] })
    const a = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    act(() => a.result.current.setAmount('1000'))
    act(() => a.result.current.toCheck())
    await flush()
    await act(async () => { a.result.current.lend() })
    expect(openTransfer()?.kind).toBe('supply')
    a.unmount()
    const u = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'lend' }))
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(calls('/api/rhea/sweep/preview')).toEqual([])
    act(() => u.result.current.go())
    expect(calls('/api/rhea/sweep/execute')).toEqual([])
  })
})

describe('the unlent money dialog', () => {
  beforeEach(() => {
    vi.useFakeTimers({ now: NOW })
    lend(1000, 25)
  })

  it('says another when unlent money went the same way in the last day', async () => {
    const sent = op({ id: 'x', kind: 'sweep', amount: '5000000', leg: { depositAddress: 'a' }, outcome: 'done', state: 'DELIVERED' })
    server({ sweep: [sweep({ ops: [sent] })] })
    const u = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'send' }))
    await flush()
    act(() => u.result.current.pickDest(btcID))
    await flush()
    expect(u.result.current.label).toBe('Send another $25.00 to your wallet')
    u.unmount()
    server({ sweep: [sweep({ toSupply: true, destAssetID: null, ops: [sent] })] })
    const l = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'lend' }))
    await flush()
    expect(l.result.current.label).toBe('Lend $25.00')
  })

  it('drops a late answer for the other button, with Bitcoin as the destination', async () => {
    let hold: (v: unknown) => void = () => {}
    server({ sweep: [new Promise(resolve => { hold = resolve }), sweep({ toSupply: true, destAssetID: null, previewID: 's2', atomsOut: undefined, amountOutUSD: undefined })] })
    const { result } = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'send' }))
    await flush()
    act(() => result.current.pickDest(btcID))
    await flush()
    act(() => result.current.switchMode())
    await flush()
    expect(result.current.mode).toBe('lend')
    expect(calls('/api/rhea/sweep/preview').map(c => (c[1] as { destAssetID: unknown }).destAssetID)).toEqual([0, null])
    expect(result.current.preview?.previewID).toBe('s2')
    // The send preview answers late: it is dropped.
    hold({ ok: true, preview: sweep() })
    await flush()
    expect(result.current.preview?.previewID).toBe('s2')
    expect(result.current.preview?.toSupply).toBe(true)
    expect(result.current.label).toBe('Lend $25.00')
  })

  it('asks for consent to lend only when this wallet has no recorded supply', async () => {
    server({ sweep: [sweep({ toSupply: true, destAssetID: null })] })
    const { result } = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'lend' }))
    await flush()
    expect(result.current.needsConsent).toBe(true)
    expect(result.current.canGo).toBe(false)
    act(() => result.current.setTicked(true))
    expect(result.current.canGo).toBe(true)
    // The fee's dollars come from the preview, with no NEAR price here.
    expect(result.current.figures?.fee).toBe('0.003 NEAR (less than $0.01)')
    await setOps([op({ kind: 'supply', outcome: 'done' })])
    const again = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'lend' }))
    await flush()
    expect(again.result.current.needsConsent).toBe(false)
  })

  it('never lends a coin Caribou doesn\'t lend, from any way in', async () => {
    // NEAR in the lending account, not lent: Earn says Caribou doesn't lend it.
    applyLending([makeMarket('USDC', 1000, 0, 1000), makeMarket('NEAR', 0, 12, 12, { tokenID: 'wrap.near', fiatTicker: 'NEAR', decimals: 6 })])
    server({ sweep: [sweep({ tokenID: 'wrap.near', symbol: 'NEAR' }), sweep({ tokenID: 'wrap.near', symbol: 'NEAR' })] })
    // Opened to lend, it opens to send, at the where step.
    const { result } = renderHook(() => useUnlent({ tokenID: 'wrap.near', mode: 'lend' }))
    await flush()
    expect(result.current.canLend).toBe(false)
    expect(result.current.mode).toBe('send')
    expect(result.current.step).toBe('where')
    act(() => result.current.pickDest(btcID))
    await flush()
    // "Lend it instead" does nothing.
    act(() => result.current.switchMode())
    await flush()
    expect(result.current.mode).toBe('send')
    const asked = calls('/api/rhea/sweep/preview').map(c => (c[1] as { destAssetID: unknown }).destAssetID)
    expect(asked.every(d => d !== null)).toBe(true)
    // USDC is still lent.
    const usdc = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'lend' }))
    expect(usdc.result.current.canLend).toBe(true)
    expect(usdc.result.current.mode).toBe('lend')
  })

  it('clears the password when the balance swept grows under it', async () => {
    app.appSettings.sendRequiresPassword = true
    await setOps([op({ kind: 'supply', outcome: 'done' })])
    server({ sweep: [sweep({ toSupply: true, destAssetID: null }), sweep({ toSupply: true, destAssetID: null, amount: '2000000000', balance: '2000000000', amountInUSD: '2000.00', previewID: 's2' })] })
    const { result } = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'lend' }))
    await flush()
    act(() => result.current.setPW('secret'))
    expect(result.current.canGo).toBe(true)
    await act(async () => { await vi.advanceTimersByTimeAsync(PREVIEW_REFRESH_MS) })
    expect(result.current.label).toBe('Lend $2,000.00')
    expect(result.current.pw).toBe('')
    expect(result.current.canGo).toBe(false)
    expect(result.current.note).toBe('The amount changed. Check it, then type your password again.')
  })

  it('offers the other way when one is refused', async () => {
    server({ sweep: [{ ok: false, code: REFUSED_UNAVAILABLE, msg: 'no route', details: { reason: 'noRoute' } }] })
    const { result } = renderHook(() => useUnlent({ tokenID: USDC_TOKEN, mode: 'send' }))
    await flush()
    act(() => result.current.pickDest(btcID))
    await flush()
    expect(result.current.problem?.lead).toBe("The swap service can't pay out to this coin right now. Pick another.")
    expect(result.current.problem?.other).toBe(true)
  })
})

describe('the Earn page while money can\'t be taken out', () => {
  it('reads the lending account again now and then, and stops once it opens', async () => {
    vi.useFakeTimers({ now: NOW })
    let admission = { open: false, codes: ['verifying'] }
    replies['/api/rhea/account'] = { ok: true, account: { mca: TEST_MCA, admission } }
    const reads = () => vi.mocked(getJSON).mock.calls.filter(c => c[0] === '/api/rhea/account').length
    const { unmount } = renderHook(() => useEarnScreen())
    await flush()
    expect(lending.admission?.open).toBe(false)
    const first = reads()
    await act(async () => { await vi.advanceTimersByTimeAsync(ACCOUNT_POLL_MS) })
    expect(reads()).toBe(first + 1)
    admission = { open: true, codes: [] }
    replies['/api/rhea/account'] = { ok: true, account: { mca: TEST_MCA, admission } }
    await act(async () => { await vi.advanceTimersByTimeAsync(ACCOUNT_POLL_MS) })
    expect(lending.admission?.open).toBe(true)
    const opened = reads()
    await act(async () => { await vi.advanceTimersByTimeAsync(3 * ACCOUNT_POLL_MS) })
    expect(reads()).toBe(opened)
    unmount()
  })
})
