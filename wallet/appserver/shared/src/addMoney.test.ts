import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import app from './application'
import { loadLocale } from './intl'
import { SupportedAsset } from './registry'
import { getJSON, postJSON } from './http'
import { LendingOp, lending } from './lending'
import {
  REFUSED_BUSY, REFUSED_PREVIEW_AGAIN, REFUSED_TOO_SMALL, SupplyPreview, WRONG_PASSWORD, apiErrorText, checkFeeShort, costText, earningLine, earningTitle, executeAnswer,
  forgetPending, marketTicker, mergeShown, minimumText, noAnswerText, settledText, paybackNote, pendingSupply, plainAmount, previewProblem, recentLine, recordedSupply, refusalText,
  sourceOptions, supplyFigures, supplyProgress, toAtoms, usdText, useAddMoney
} from './addMoney'
import { REASON_POOL_CLOSED, REASON_POOL_FULL, REFUSED_UNAVAILABLE } from './transfer'
import { applyNoLending, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'

let replies: Record<string, unknown> = {}

vi.mock('./http', () => ({
  postJSON: vi.fn(),
  getJSON: vi.fn(async (path: string) => replies[path] ?? { ok: false, msg: 'not served' })
}))

const USDC_TOKEN = '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1'
const ethID = 60
const usdcEthID = 60001
const usdtEthID = 60002
const T0 = '2026-12-16T12:00:00Z'
const NOW = Date.parse(T0)
const MIN = 60_000

const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

function dollar (id: number, symbol: string, ticker: string, atoms: number): SupportedAsset {
  return makeAsset(id, symbol, {
    name: ticker,
    unitInfo: makeUnitInfo(ticker, 1e6),
    assetClass: 'Cash',
    wallet: makeWallet(id, { balance: bal(atoms) }),
    token: { networkID: ethID, name: ticker, unitInfo: makeUnitInfo(ticker, 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

// The wallet holds 2,400 USDC and 600 USDT on Ethereum, priced at $1, and
// ETH at $3,000 for the network fee.
function setup () {
  app.user = makeUser([
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
    dollar(usdcEthID, 'usdc.eth', 'USDC', 2400e6),
    dollar(usdtEthID, 'usdt.eth', 'USDT', 600e6)
  ], { [ethID]: 3000, [usdcEthID]: 1, [usdtEthID]: 1 })
  app.prepareTickerAssets()
}

const window30 = (rate: number) => ({ start: '2026-11-16T12:00:00Z', end: T0, rate, per1000: rate * 1000 / 12, checked: true })
const RATES = {
  ok: true,
  rates: { markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN, now: { rate: 0.0945, time: T0 }, last30Days: window30(0.0889) }] }
}
const POOLS = {
  ok: true,
  markets: { contractMode: 'Running', markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN, decimals: 6, availableLiquidity: '1000000000000', canDeposit: true, canWithdraw: true }] }
}

// preview is a first supply of 1,000 USDC: the swap delivers 998 USDC worth
// $998, opening the account costs 0.30 USDC, and the network fee is 0.00005
// ETH, $0.15.
function preview (over: Partial<SupplyPreview> = {}): SupplyPreview {
  return {
    sourceAssetID: usdcEthID,
    tokenID: USDC_TOKEN,
    symbol: 'USDC',
    decimals: 6,
    atomsIn: 1000e6,
    amountInUSD: '1000.00',
    delivered: '998000000',
    minDelivered: '993000000',
    amountOutUSD: '998.00',
    creating: true,
    creationFee: { tokenID: USDC_TOKEN, symbol: 'USDC', decimals: 6, amount: '300000', usd: '0.30', oneTime: true },
    minSupplied: '992700000',
    caribouFee: { bps: 20, amount: '2000000', usd: '2.0000' },
    networkFee: { assetID: ethID, amount: 50_000, usd: '0.15' },
    previewID: 'pv1',
    ops: [],
    preparing: false,
    timeEstimate: 60,
    ...over
  }
}

function op (over: Partial<LendingOp> = {}): LendingOp {
  return {
    id: 'op1',
    kind: 'supply',
    state: 'DEPOSIT_SENT',
    tokenID: USDC_TOKEN,
    walletAssetID: usdcEthID,
    tokenDecimals: 6,
    walletAtoms: '500000000',
    outcome: 'active',
    leg: { depositAddress: 'addr', depositTxID: '0xabc' },
    createdAt: new Date(NOW - 4 * MIN).toISOString(),
    ...over
  }
}

beforeAll(async () => {
  // The locale is served empty, so each string is its own English text.
  vi.mocked(postJSON).mockResolvedValueOnce({})
  await loadLocale('en-US', 'add-money-test', true)
})

beforeEach(async () => {
  replies = { '/api/rhea/rates': RATES, '/api/rhea/markets': POOLS }
  resetApp()
  forgetPending()
  setup()
  applyNoLending()
  await lending.fetchRates()
  await lending.fetchPools()
})

afterEach(() => {
  vi.useRealTimers()
  vi.mocked(postJSON).mockReset()
  vi.mocked(getJSON).mockClear()
  forgetPending()
  resetApp()
})

describe('execute answers', () => {
  it('reads only the shape of an answer', () => {
    expect(executeAnswer({ ok: true, op: { id: 'x', previewID: 'pv1' } }, 'pv1')).toMatchObject({ kind: 'op' })
    expect(executeAnswer({ ok: false, refused: true, code: REFUSED_BUSY, msg: 'busy' }, 'pv1')).toEqual({ kind: 'refused', code: REFUSED_BUSY, msg: 'busy' })
    // A wrong password is an answer from the API, not a refusal.
    expect(executeAnswer({ ok: false, msg: 'password error', code: WRONG_PASSWORD }, 'pv1')).toEqual({ kind: 'error', msg: 'password error', code: WRONG_PASSWORD })
    // A lost connection, an HTTP error, or a body that isn't JSON.
    expect(executeAnswer({ ok: false, errMsg: 'network error' }, 'pv1')).toEqual({ kind: 'lost' })
    expect(executeAnswer(undefined, 'pv1')).toEqual({ kind: 'lost' })
    // Answers of another shape are lost too: a success without an
    // operation, with a message, or with another preview's operation, and
    // a failure without a message.
    expect(executeAnswer({ ok: true }, 'pv1')).toEqual({ kind: 'lost' })
    expect(executeAnswer({ ok: true, msg: 'response lost' }, 'pv1')).toEqual({ kind: 'lost' })
    expect(executeAnswer({ ok: true, op: { id: 'x', previewID: 'pv0' } }, 'pv1')).toEqual({ kind: 'lost' })
    expect(executeAnswer({ ok: true, op: { id: 'x' } }, 'pv1')).toEqual({ kind: 'lost' })
    expect(executeAnswer({ ok: false, msg: '' }, 'pv1')).toEqual({ kind: 'lost' })
  })

  it('words an error of the API by its code, and as a sentence before its own', () => {
    // The wrong password's text comes from its code, never the server's.
    expect(apiErrorText({ msg: 'password error: incorrect password', code: WRONG_PASSWORD })).toBe("That password isn't right.")
    expect(apiErrorText({ msg: 'password error: app pass cannot be empty', code: 0 })).toBe('Password error: app pass cannot be empty. Nothing was sent.')
    expect(noAnswerText()).toBe("There was no answer from Caribou. It's checking whether your transfer started. Please wait.")
    expect(settledText()).toBe("Your transfer didn't start, so nothing was sent. Check the new figures, then confirm again.")
  })

  it('leads a failed preview with its meaning, the server text below it', () => {
    expect(previewProblem({ ok: false, msg: 'quote service unreachable' })).toEqual({ lead: "Couldn't work out the figures.", detail: 'Quote service unreachable', tooSmall: false })
    expect(previewProblem(undefined)).toEqual({ lead: "Couldn't work out the figures.", detail: 'Trying again shortly.', tooSmall: false })
    expect(previewProblem({ ok: false, msg: 'an account creation supply (x) is still in progress', code: REFUSED_BUSY }))
      .toEqual({ lead: "Your first transfer is still opening your lending account. You can add more once that's done.", detail: '', tooSmall: false })
    expect(previewProblem({ ok: false, msg: 'The swap service takes at least 1.264 USDC.', code: REFUSED_TOO_SMALL }))
      .toEqual({ lead: "That's less than the swap service takes.", detail: 'The swap service takes at least 1.264 USDC.', tooSmall: true })
  })

  it('says every refusal sent nothing', () => {
    for (const code of [REFUSED_PREVIEW_AGAIN, REFUSED_TOO_SMALL, REFUSED_BUSY, REFUSED_UNAVAILABLE, 0]) expect(refusalText(code)).toContain('nothing was sent')
  })

  it('words a pool that takes no money from the code and reason, never the text', () => {
    const closed = { ok: false, msg: 'contract is in Maintenance mode', code: REFUSED_UNAVAILABLE, details: { reason: REASON_POOL_CLOSED } }
    const full = { ok: false, msg: "the USDC market's supply limit leaves room for only 3", code: REFUSED_UNAVAILABLE, details: { reason: REASON_POOL_FULL } }
    expect(previewProblem(closed)).toEqual({ lead: "The lending pool isn't taking new money right now.", detail: '', tooSmall: false })
    expect(previewProblem(full)).toEqual({ lead: "The lending pool is full right now and can't take this money.", detail: '', tooSmall: false })
    expect(refusalText(REFUSED_UNAVAILABLE, { reason: REASON_POOL_CLOSED })).toBe("The lending pool isn't taking new money right now, so nothing was sent.")
    expect(refusalText(REFUSED_UNAVAILABLE, { reason: REASON_POOL_FULL })).toBe("The lending pool is full right now and can't take this money, so nothing was sent.")
    // Another reason, or none, is a change since the check.
    expect(refusalText(REFUSED_UNAVAILABLE, { reason: 'feeCap' })).toBe(refusalText(REFUSED_PREVIEW_AGAIN))
    expect(previewProblem({ ok: false, msg: 'other', code: REFUSED_UNAVAILABLE }).lead).toBe("Couldn't work out the figures.")
  })
})

describe('amounts', () => {
  it('converts typed amounts exactly', () => {
    expect(toAtoms('2500', 6)).toBe(2500e6)
    expect(toAtoms('0.1', 6)).toBe(100_000)
    expect(toAtoms('.5', 6)).toBe(500_000)
    expect(toAtoms('1.0000001', 6)).toBeNull()
    expect(toAtoms('', 6)).toBeNull()
    expect(toAtoms('.', 6)).toBeNull()
    expect(toAtoms('1,000', 6)).toBeNull()
    expect(toAtoms('99999999999', 6)).toBeNull()
    expect(plainAmount(2400e6, 6)).toBe('2400')
    expect(plainAmount(1_500_000, 6)).toBe('1.5')
    expect(plainAmount(5, 6)).toBe('0.000005')
  })
})

describe('the check step figures', () => {
  it('gives whole dollars for whole coins, however the quote rounds its dollars', () => {
    // The quote's dollars are rounded to cents: 3 USDC delivers 2.991, worth
    // "2.99". Priced from that, 3 USDC was $2.99.
    for (const coins of [3, 10, 2500]) {
      const out = coins * 0.997
      const f = supplyFigures(preview({
        atomsIn: coins * 1e6, amountInUSD: coins.toFixed(2), delivered: String(Math.round(out * 1e6)), amountOutUSD: out.toFixed(2), creating: false, creationFee: undefined
      }), 'USDC')
      expect(usdText(f.putIn)).toBe(`$${coins.toLocaleString('en-US')}.00`)
    }
    // Without the input's dollars, a price from a division keeps its noise
    // out of the cents: 10.78 / 9.8 is $1.10, and 10 coins times it is
    // 10.999999999999998, which the dollar format rounds down as $11.00.
    const f = supplyFigures(preview({ atomsIn: 10e6, amountInUSD: '', delivered: '9800000', amountOutUSD: '10.78', creating: false, creationFee: undefined }), 'USDC')
    expect(usdText(f.putIn)).toBe('$11.00')
  })

  it('counts the swap in coins when the coin is the same, before the opening cost', () => {
    const f = supplyFigures(preview(), 'USDC')
    expect(f.putIn.coins).toBe(1000)
    expect(f.putIn.usd).toBeCloseTo(1000)
    expect(f.swap.coins).toBeCloseTo(2)
    expect(f.swap.usd).toBeCloseTo(2)
    expect(f.caribouUsd).toBeCloseTo(2)
    expect(f.opening?.coins).toBeCloseTo(0.3)
    expect(f.network?.usd).toBeCloseTo(0.15)
    expect(f.totalUsd).toBeCloseTo(2.45)
    expect(f.startsEarning?.coins).toBeCloseTo(997.7)
    expect(f.minimum?.coins).toBe(993)
    // $2.45 at 8.89% a year on $997.70 is about ten days of interest.
    expect(f.paybackDays).toBeCloseTo(10.08, 1)
    expect(paybackNote(f, 'USDC')).toBeNull()
  })

  it('counts the swap from the quote dollars when the coins differ', () => {
    const f = supplyFigures(preview({ sourceAssetID: usdtEthID, atomsIn: 500e6, amountInUSD: '500.10', delivered: '498900000', amountOutUSD: '498.90', creating: false, creationFee: undefined }), 'USDC')
    expect(f.swap.coins).toBeNull()
    expect(f.swap.usd).toBeCloseTo(1.2)
    expect(f.opening).toBeNull()
    // The source coin's one price is the quote's.
    expect(f.putIn.usd).toBeCloseTo(500.1)
  })

  it('has no cost without a network fee estimate', () => {
    expect(supplyFigures(preview({ networkFee: undefined }), 'USDC').totalUsd).toBeNull()
    expect(supplyFigures(preview({ creationFee: undefined }), 'USDC').totalUsd).toBeNull()
  })

  it('prices the opening cost at the market coin\'s price, as the earnings are', () => {
    // 1,000 USDC valued by the quote at $900, 998 delivered, and 2 USDC to
    // open, which the server priced at $2.00.
    const f = supplyFigures(preview({
      amountInUSD: '900.00', amountOutUSD: '898.20',
      creationFee: { tokenID: USDC_TOKEN, symbol: 'USDC', decimals: 6, amount: '2000000', usd: '2.00', oneTime: true }
    }), 'USDC')
    expect(f.opening?.usd).toBeCloseTo(1.8)
    expect(f.startsEarning?.usd).toBeCloseTo(896.4)
    expect(f.totalUsd).toBeCloseTo(1.8 + 1.8 + 0.15)
  })

  it('needs two dollar values above zero for the cost of a swap between two coins', () => {
    const usdt = (over: Partial<SupplyPreview>) => supplyFigures(preview({ sourceAssetID: usdtEthID, atomsIn: 500e6, delivered: '498000000', ...over }), 'USDC')
    // An input valued at "0" leaves the cost unknown, not a large negative.
    let f = usdt({ amountInUSD: '0', amountOutUSD: '498.00' })
    expect(f.swap.usd).toBeNull()
    expect(f.totalUsd).toBeNull()
    expect(usdt({ amountInUSD: '', amountOutUSD: '498.00' }).swap.usd).toBeNull()
    expect(usdt({ amountInUSD: '500.00', amountOutUSD: '-1' }).swap.usd).toBeNull()
    // Two values: the difference, kept when it is zero or less.
    f = usdt({ amountInUSD: '500.00', amountOutUSD: '498.00' })
    expect(f.swap.usd).toBeCloseTo(2)
    expect(usdt({ amountInUSD: '498.00', amountOutUSD: '498.50' }).swap.usd).toBeCloseTo(-0.5)
  })

  it('says nothing of Caribou without its entry', () => {
    expect(supplyFigures(preview({ caribouFee: undefined }), 'USDC').caribouUsd).toBeNull()
  })

  it('shows a cost of zero or less as less than a cent', () => {
    expect(costText(0)).toBe('less than $0.01')
    expect(costText(-3)).toBe('less than $0.01')
    expect(costText(2.451)).toBe('$2.46')
  })

  it('says how long a small amount takes to pay for itself', () => {
    const f = supplyFigures(preview({ atomsIn: 10e6, amountInUSD: '10.00', delivered: '9900000', amountOutUSD: '9.90', minDelivered: '9800000' }), 'USDC')
    const n = paybackNote(f, 'USDC')!
    expect(n.title).toMatch(/^\$10\.00 would take about \d+ months to pay for itself$/)
    expect(n.text).toContain('It costs about $0.55 to get started.')
  })

  it('says a cost under a cent without "about", and leaves out a month under a cent', () => {
    const f = supplyFigures(preview({ atomsIn: 10e6, amountInUSD: '10.00', delivered: '9900000', amountOutUSD: '9.90', minDelivered: '9800000' }), 'USDC')
    const tiny = { ...f, totalUsd: 0.004, paybackDays: 400, startsEarning: f.startsEarning && { ...f.startsEarning, usd: 0.01 } }
    expect(paybackNote(tiny, 'USDC')!.text).toBe('It costs less than $0.01 to get started.')
  })

  it('gives the creation minimum in the market coin', () => {
    const f = supplyFigures(preview({ belowCreationMinimum: true, creationMinimum: { amount: '5000000', usd: '5.00' } }), 'USDC')
    expect(f.belowMinimum?.coins).toBe(5)
  })
})

describe('the minimum line', () => {
  const fig = (coins: number, exact?: string) => ({ coins, ticker: 'USDC', precision: 6, usd: coins, ...(exact ? { exact } : {}) })
  const plain = "The swap must deliver at least 29.63 USDC. If it can't, the swap service should send your money back, less fees."

  it('ties the minimum to what it leaves lent when this supply opens the account', () => {
    // The minimum's exact digits never stand in for the amount left lent.
    expect(minimumText(fig(29.63, '29.63'), fig(0.3)))
      .toBe("The swap must deliver at least 29.63 USDC, which leaves about 29.33 USDC lent after the one-time opening cost. If it can't, the swap service should send your money back, less fees.")
  })

  it('is the plain sentence otherwise', () => {
    // No account opened, or an opening cost not known.
    expect(minimumText(fig(29.63))).toBe(plain)
    expect(minimumText(fig(29.63), null)).toBe(plain)
    // An opening cost that would leave nothing lent.
    expect(minimumText(fig(29.63), fig(29.63))).toBe(plain)
    expect(minimumText(fig(29.63), fig(40))).toBe(plain)
  })
})

describe('what is under way', () => {
  it('says what an operation did and when', () => {
    // "You lent" is the amount supplied; the amount put in is said as such.
    expect(recentLine(op({ outcome: 'done', supplied: '494000000' }), NOW)).toBe('You lent $494.00 4 minutes ago.')
    expect(recentLine(op({ outcome: 'done' }), NOW)).toBe('You put in $500.00 4 minutes ago.')
    expect(recentLine(op({ outcome: 'partial' }), NOW)).toBe('You put in $500.00 4 minutes ago, and part of it started earning.')
    expect(recentLine(op({ outcome: 'stranded' }), NOW)).toBe("You put in $500.00 4 minutes ago. It arrived but didn't start earning.")
    // On its way only where that is proven: a transaction ID proves it
    // was sent, and a QUOTED supply nothing.
    expect(recentLine(op(), NOW)).toBe('You started lending $500.00 4 minutes ago. Caribou is checking on it.')
    expect(recentLine(op({ state: 'QUOTED', leg: { depositAddress: 'addr' } }), NOW)).toBe('You started lending $500.00 4 minutes ago. Caribou is checking on it.')
    expect(recentLine(op({ state: 'PROCESSING', leg: { depositAddress: 'addr', depositTxID: '0xabc', status: 'PROCESSING' } }), NOW))
      .toBe('You started lending $500.00 4 minutes ago. It is still on its way.')
    expect(recentLine(op({ outcome: 'unconfirmed' }), NOW)).toBe("Lending $500.00 4 minutes ago couldn't be confirmed.")
    expect(recentLine(op({ outcome: 'dismissed' }), NOW)).toBe('Lending $500.00 4 minutes ago was never confirmed, and Caribou stopped checking on it.')
    // The same ending for every kind: the word on the button is the word
    // afterwards.
    expect(recentLine(op({ kind: 'withdraw', outcome: 'dismissed' }), NOW)).toBe('Taking out $500.00 4 minutes ago was never confirmed, and Caribou stopped checking on it.')
    expect(recentLine(op({ kind: 'sweep', outcome: 'dismissed', leg: { depositAddress: 'addr' } }), NOW))
      .toBe("Sending $500.00 that wasn't earning 4 minutes ago was never confirmed, and Caribou stopped checking on it.")
    expect(recentLine(op({ kind: 'sweep', outcome: 'dismissed', leg: undefined }), NOW))
      .toBe("Lending $500.00 that wasn't earning 4 minutes ago was never confirmed, and Caribou stopped checking on it.")
    expect(recentLine(op({ kind: 'withdraw', outcome: 'done', createdAt: new Date(NOW - 3 * 3600_000).toISOString() }), NOW)).toBe('You took out $500.00 3 hours ago.')
  })

  it('keeps every operation shown, with its latest record', () => {
    const a = op({ id: 'a' })
    let m = mergeShown([], [a])
    expect(m.added).toEqual(['a'])
    m = mergeShown(m.shown, [])
    expect(m.shown.map(o => o.id)).toEqual(['a'])
    m = mergeShown(m.shown, [{ ...a, outcome: 'done' }])
    expect(m.added).toEqual([])
    expect(m.shown[0].outcome).toBe('done')
  })

  it('needs consent until a supply is recorded', () => {
    expect(recordedSupply()).toBe(false)
    expect(recordedSupply([op({ kind: 'withdraw' })])).toBe(false)
    expect(recordedSupply([op()])).toBe(true)
  })
})

describe('money on its way', () => {
  it('says "Checking on" without a transaction ID, never "not sent"', () => {
    const p = supplyProgress(op({ state: 'QUOTED', leg: { depositAddress: 'addr' } }))
    expect(p.checking).toBe(true)
    expect(p.title).toBe('Checking on your $500.00')
    expect(p.stages[0]).toMatchObject({ title: 'Sent to the network', state: 'now' })
    expect(JSON.stringify(p)).not.toMatch(/not sent/i)
  })

  it('follows the stages, by the Earn page\'s table of states', () => {
    // A transaction ID proves only that it was sent. Sent 4 minutes ago,
    // it waits for its network to confirm it.
    let p = supplyProgress(op(), NOW)
    expect(p.title).toBe('Waiting for confirmation')
    expect(p.stages.map(s => s.state)).toEqual(['now', 'wait', 'wait'])
    expect(p.stages[0]).toMatchObject({ title: 'Sent to the network', sub: 'Waiting for Ethereum to confirm it' })
    expect(p.stages[2].sub).toBe("Once it's in the pool")
    // Past 10 minutes it is being checked, with the spinner on the first
    // stage not done, which claims no movement.
    p = supplyProgress(op(), NOW + 6 * MIN + 1)
    expect(p.title).toBe('Checking on your $500.00')
    expect(p.stages.map(s => s.state)).toEqual(['done', 'now', 'wait'])
    expect(p.stages[0].sub).toBe('500 USDC from Ethereum')
    expect(p.stages[1].sub).toBe('Caribou is checking on it')
    p = supplyProgress(op({ state: 'PROCESSING', leg: { depositAddress: 'addr', depositTxID: '0xabc', status: 'PROCESSING' } }))
    expect(p.stages.map(s => s.state)).toEqual(['done', 'now', 'wait'])
    expect(p.title).toBe('Putting it to work')
    p = supplyProgress(op({ state: 'SUCCESS', leg: { depositAddress: 'addr', depositTxID: '0xabc', status: 'SUCCESS' } }))
    expect(p.stages.map(s => s.state)).toEqual(['done', 'done', 'now'])
    // A status inferred from a deadline proves nothing, nor does an
    // adverse status, nor an unresolved delivery with a transaction ID.
    for (const o of [
      op({ state: 'SUCCESS', leg: { depositAddress: 'addr', depositTxID: '0xabc', status: 'SUCCESS', inferred: true } }),
      op({ state: 'DELIVERED', leg: { depositAddress: 'addr', depositTxID: '0xabc', status: 'REFUNDED' } }),
      op({ state: 'DELIVERY_UNRESOLVED', leg: { depositAddress: 'addr', depositTxID: '0xabc' } })
    ]) {
      p = supplyProgress(o, NOW)
      expect(p.stages.map(s => s.state)).toEqual(['done', 'now', 'wait'])
      expect(p.stages[1].sub).toBe('Caribou is checking on it')
      expect(p.title).toBe('Checking on your $500.00')
    }
    p = supplyProgress(op({ state: 'SUPPLIED', outcome: 'done', supplied: '499000000' }))
    expect(p.end).toBe('done')
    expect(earningTitle(op({ state: 'SUPPLIED', outcome: 'done', supplied: '499000000' }))).toBe('$499.00 is earning interest')
  })

  it('leaves a month under a cent out of the done line', () => {
    expect(earningLine(op({ state: 'SUPPLIED', outcome: 'done', supplied: '499000000' }))).toMatch(/^About \$\d\.\d\d a month at the 30-day average\./)
    expect(earningLine(op({ state: 'SUPPLIED', outcome: 'done', supplied: '100000' }))).toBe('Watch it add up in Earn.')
  })

  it('replaces the first stage with a rejected transaction', () => {
    const p = supplyProgress(op({ state: 'DEPOSIT_FAILED', outcome: 'failed' }))
    expect(p.stages[0]).toMatchObject({ title: 'The network rejected the transaction', state: 'failed' })
    expect(p.end).toBe('rejected')
  })

  it('names a refund reason only when there is one', () => {
    let p = supplyProgress(op({ state: 'REFUNDED', outcome: 'failed' }))
    expect(p.end).toBe('refunded')
    // What came back isn't known, and fees are gone: no amount and no
    // check mark.
    expect(p.title).toBe('Your money was sent back')
    expect(p.notice?.kind).toBe('info')
    expect(p.notice?.text).toBe('Nothing was lent. It was sent back to your wallet on Ethereum, less fees.')
    expect(p.notice?.detail).toBeUndefined()
    p = supplyProgress(op({ state: 'REFUNDED', outcome: 'failed', leg: { depositAddress: 'a', depositTxID: '0x1', refundReason: 'the price moved' } }))
    // The service's reason, maybe a code, stands apart from the sentence.
    expect(p.notice?.text).toBe('Nothing was lent. It was sent back to your wallet on Ethereum, less fees.')
    expect(p.notice?.detail).toBe('Reason given by the swap service: the price moved')
    p = supplyProgress(op({ state: 'REFUNDED', outcome: 'failed', leg: { depositAddress: 'a', depositTxID: '0x1', refundReason: 'SOME_REASON' } }))
    expect(p.notice?.detail).toBe('Reason given by the swap service: SOME_REASON')
  })

  it('shows both amounts of a partly lent supply', () => {
    const p = supplyProgress(op({ state: 'PARTIAL', outcome: 'partial', supplied: '400000000', stranded: '98000000' }))
    expect(p.notice?.text).toBe("$400.00 started earning interest. $98.00 arrived in your lending account but didn't start earning.")
  })

  it("ends a supply never seen as couldn't be confirmed", () => {
    const p = supplyProgress(op({ state: 'EXPIRED', outcome: 'unconfirmed', leg: { depositAddress: 'a', unconfirmed: true } }))
    expect(p.end).toBe('unknown')
    expect(p.title).toBe("Lending couldn't be confirmed")
    // Nothing follows it any more, so the holder is sent to the balance.
    expect(p.notice?.text).toBe('Caribou found no sign of the money arriving. Check your USDC balance on Ethereum before you try again.')
    // No stage was reached.
    expect(p.stages).toEqual([])
  })

  it('says Caribou stopped checking on a dismissed supply, not that nothing arrived', () => {
    const p = supplyProgress(op({ state: 'DELIVERY_UNRESOLVED', outcome: 'dismissed' }))
    expect(p.end).toBe('unknown')
    expect(p.title).toBe('Caribou stopped checking on this')
    expect(p.notice?.text).toBe('Caribou stopped before it knew how this ended, so it may still have gone through. Check your USDC balance on Ethereum and your balance in Earn before you try again.')
    expect(JSON.stringify(p)).not.toMatch(/no sign/)
  })

  it('says where the records show the money was sent, unresolved or dismissed', () => {
    const AM = "Caribou's records show 99.09 USDC of it was sent back to multica.near, the lending service's account, which RHEA Finance runs. Caribou can't move money out of that account."
    const VER = "Caribou's records show 2.50 USDC of it was sent back to intents.near, the swap service's account. The swap service may still return it to your wallet."
    const am = { party: 'accountManager', account: 'multica.near', amount: '99095812' }
    const ver = { party: 'verifier', account: 'intents.near', amount: '2500000' }
    const active = (returnedTo?: LendingOp['returnedTo']) =>
      supplyProgress(op({ tokenDecimals: 6, returnedTo, state: 'DELIVERY_UNRESOLVED', leg: { depositAddress: 'a', depositTxID: '0xd' } }))
    expect(active(am).notice?.text).toBe(`${AM} Check your balances in Earn and in your wallet.`)
    expect(active(ver).notice?.text).toBe(`${VER} Check your balances in Earn and in your wallet.`)
    expect(active(undefined).notice).toBeNull()
    const dismissed = (returnedTo?: LendingOp['returnedTo']) =>
      supplyProgress(op({ tokenDecimals: 6, returnedTo, state: 'DELIVERY_UNRESOLVED', outcome: 'dismissed' }))
    expect(dismissed(am).title).toBe('Caribou stopped checking on this')
    expect(dismissed(am).notice?.text).toBe(`${AM} Check your USDC balance on Ethereum and your balance in Earn before you try again.`)
    expect(dismissed(ver).notice?.text).toBe(`${VER} Check your USDC balance on Ethereum and your balance in Earn before you try again.`)
    expect(dismissed(undefined).notice?.text).toBe('Caribou stopped before it knew how this ended, so it may still have gone through. Check your USDC balance on Ethereum and your balance in Earn before you try again.')
  })

  it('names a market coin by its token ID, and gives no dollars when it is unknown', () => {
    const USDT_TOKEN = 'usdt.tether-token.near'
    const usdt = (over: Partial<LendingOp> = {}) => op({ tokenID: USDT_TOKEN, walletAssetID: usdtEthID, state: 'SUPPLIED', outcome: 'done', supplied: '494000000', ...over })
    // Neither the rates nor the pools have USDT: never USDC's name or
    // price, and the amount put in doesn't stand in.
    expect(marketTicker(usdt())).toBe('')
    expect(earningTitle(usdt())).toBe('Your money is earning interest')
    expect(recentLine(usdt(), NOW)).toBe('You put in $500.00 4 minutes ago.')
    // The pools know it.
    lending.pools = { ...lending.pools!, markets: [...lending.pools!.markets, { ...lending.pools!.markets[0], symbol: 'USDT', tokenID: USDT_TOKEN }] }
    expect(marketTicker(usdt())).toBe('USDT')
    expect(earningTitle(usdt())).toBe('$494.00 is earning interest')
    expect(recentLine(usdt(), NOW)).toBe('You lent $494.00 4 minutes ago.')
  })

  it('says the money left the wallet when a failed supply was sent', () => {
    let p = supplyProgress(op({ state: 'FAILED', outcome: 'failed' }))
    expect(p.end).toBe('failed')
    expect(p.title).toBe("Lending didn't go through")
    expect(p.notice).toEqual({ kind: 'warn', title: '', text: "The swap service couldn't finish this, and Caribou saw no sign of the money coming back." })
    expect(p.stages.map(s => s.title)).toEqual(['Sent to the network'])
    p = supplyProgress(op({ state: 'FAILED', outcome: 'failed', leg: { depositAddress: 'a' } }))
    expect(p.notice).toEqual({ kind: 'info', title: '', text: 'Nothing was lent.' })
  })

  it('titles an ended supply with its result and leaves out the stages not reached', () => {
    const p = supplyProgress(op({ state: 'STRANDED', outcome: 'stranded', stranded: '98000000' }))
    expect(p.title).toBe("$98.00 arrived but didn't start earning")
    expect(p.stages.map(s => s.title)).toEqual(['Sent to the network', 'Moving to the lending pool'])
    // A stage passed says nothing of how long it usually takes.
    expect(p.stages.map(s => s.sub)).toEqual(['500 USDC from Ethereum', ''])
  })
})

describe('sources', () => {
  it('lists the market coin first, then the others to be swapped', () => {
    const o = sourceOptions('USDC')
    expect(o.map(x => [x.row.ticker, x.swapped])).toEqual([['USDC', false], ['USDT', true]])
  })
})

/*
 * The dialog
 */

// server answers previews from the queue pv, falling back to its last
// entry, and execute calls from ex.
function server (pv: Array<SupplyPreview | Record<string, unknown> | Promise<unknown>>, ex: unknown[] = []) {
  let last: unknown = { ok: false, msg: 'no preview' }
  vi.mocked(postJSON).mockImplementation(async (path: string) => {
    if (path === '/api/rhea/supply/preview') {
      const next = pv.length ? pv.shift() : undefined
      if (next !== undefined) last = next instanceof Promise ? next : (next as { previewID?: string }).previewID ? { ok: true, preview: next } : next
      return await last
    }
    if (path === '/api/rhea/supply/execute') return ex.shift() ?? { ok: false, errMsg: 'network error' }
    return { ok: false }
  })
}

const calls = (path: string) => vi.mocked(postJSON).mock.calls.filter(c => c[0] === path)
const executeIDs = () => calls('/api/rhea/supply/execute').map(c => (c[1] as { previewID: string }).previewID)

async function toCheck (result: { current: ReturnType<typeof useAddMoney> }) {
  act(() => result.current.setAmount('1000'))
  act(() => result.current.toCheck())
  await act(async () => { await Promise.resolve() })
}

describe('the Add money dialog', () => {
  beforeEach(() => {
    vi.useFakeTimers({ now: NOW })
  })

  it('asks for nothing and confirms nothing for a coin that isn\'t cash, with no summary held', async () => {
    // The rates list a token for ETH, as the mainnet list does for NEAR and
    // ZEC; nothing is held in a lending account yet.
    lending.rates = [...(lending.rates ?? []), { symbol: 'ETH', tokenID: 'eth.omft.near', now: { rate: 0.01, time: T0 }, last30Days: window30(0.01) }]
    server([preview({ tokenID: 'eth.omft.near', sourceAssetID: ethID })])
    const { result } = renderHook(() => useAddMoney({ ticker: 'ETH' }))
    act(() => result.current.setAmount('0.5'))
    expect(result.current.amountProblem).toBe("Caribou doesn't lend this coin.")
    expect(result.current.canContinue).toBe(false)
    act(() => result.current.toCheck())
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(calls('/api/rhea/supply/preview')).toEqual([])
    expect(result.current.canLend).toBe(false)
  })

  it('makes no lending request before Continue', async () => {
    server([preview()])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    expect(result.current.sourceID).toBe(usdcEthID)
    expect(result.current.amount).toBe('2400')
    expect(result.current.isAll).toBe(true)
    expect(postJSON).not.toHaveBeenCalled()
    await toCheck(result)
    expect(calls('/api/rhea/supply/preview')).toEqual([['/api/rhea/supply/preview', { sourceAssetID: usdcEthID, tokenID: USDC_TOKEN, value: 1000e6 }]])
  })

  it('needs consent, a fresh preview and the inputs it was made for', async () => {
    let hold: (v: unknown) => void = () => {}
    server([preview(), new Promise(resolve => { hold = resolve })])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    expect(result.current.needsConsent).toBe(true)
    expect(result.current.canLend).toBe(false)
    act(() => result.current.setTicked(true))
    expect(result.current.canLend).toBe(true)
    expect(result.current.lendLabel).toBe('Lend $1,000.00')
    // The refresh after 10 seconds never answers, so the preview grows old.
    await act(async () => { vi.advanceTimersByTime(31_000) })
    expect(result.current.fresh).toBe(false)
    expect(result.current.canLend).toBe(false)
    hold({ ok: true, preview: preview({ previewID: 'pv2' }) })
    await act(async () => { await Promise.resolve() })
    expect(result.current.preview?.previewID).toBe('pv2')
    expect(result.current.canLend).toBe(true)
    // The check step confirms what was fixed at "Continue": text typed
    // after it changes nothing that is asked for or confirmed.
    const atomsIn = result.current.preview?.atomsIn
    act(() => result.current.setAmount('999'))
    expect(result.current.canLend).toBe(true)
    expect(result.current.preview?.atomsIn).toBe(atomsIn)
  })

  it('marks an operation a refresh adds and clears the password', async () => {
    app.appSettings.sendRequiresPassword = true
    const a = op({ id: 'a', createdAt: new Date(NOW).toISOString() })
    server([preview(), preview({ previewID: 'pv2', ops: [a] }), preview({ previewID: 'pv3' }), preview({ previewID: 'pv4', ops: [{ ...a, outcome: 'done' }] })])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => { result.current.setTicked(true); result.current.setPW('secret') })
    expect(result.current.canLend).toBe(true)
    await act(async () => { vi.advanceTimersByTime(10_000) })
    expect(result.current.highlight).toEqual(['a'])
    expect(result.current.pw).toBe('')
    expect(result.current.lendLabel).toBe('Lend another $1,000.00')
    // A preview that no longer lists it leaves it shown, and a later one
    // updates its outcome.
    await act(async () => { vi.advanceTimersByTime(10_000) })
    expect(result.current.shown.map(o => o.id)).toEqual(['a'])
    await act(async () => { vi.advanceTimersByTime(10_000) })
    expect(result.current.shown[0].outcome).toBe('done')
  })

  it('only settles a lost call, with the same preview ID, until an operation comes back', async () => {
    server([preview()], [{ ok: false, errMsg: 'network error' }, { ok: false, errMsg: 'network error' }, { ok: true, op: op({ previewID: 'pv1' }) }])
    const { result, unmount } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    await act(async () => { result.current.lend() })
    expect(result.current.waiting).toBe(true)
    expect(result.current.frozen).toBe(true)
    expect(result.current.canLend).toBe(false)
    expect(pendingSupply()?.previewID).toBe('pv1')
    const previews = calls('/api/rhea/supply/preview').length
    // Going back is off, and no preview is asked for meanwhile.
    act(() => result.current.back())
    expect(result.current.step).toBe('check')

    // The dialog closes and opens again: it settles the same transfer at
    // once, then again after each answer.
    unmount()
    const again = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    expect(again.result.current.step).toBe('check')
    expect(again.result.current.frozen).toBe(true)
    expect(again.result.current.waiting).toBe(true)
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    await act(async () => { await vi.advanceTimersByTimeAsync(3_000) })
    expect(calls('/api/rhea/supply/execute').map(c => c[1])).toEqual([
      { previewID: 'pv1', pass: '' }, { previewID: 'pv1', settle: true }, { previewID: 'pv1', settle: true }
    ])
    expect(calls('/api/rhea/supply/preview').length).toBe(previews)
    expect(again.result.current.step).toBe('way')
    expect(again.result.current.op?.id).toBe('op1')
    expect(pendingSupply()).toBeNull()
  })

  it('says a settled call started nothing, and previews again', async () => {
    server([preview(), preview({ previewID: 'pv2' })], [{ ok: false, errMsg: 'network error' }, { ok: false, refused: true, code: REFUSED_PREVIEW_AGAIN, msg: 'settled' }])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    await act(async () => { result.current.lend() })
    await act(async () => { await vi.advanceTimersByTimeAsync(3_000) })
    expect(pendingSupply()).toBeNull()
    expect(result.current.waiting).toBe(false)
    expect(result.current.frozen).toBe(false)
    expect(result.current.note).toBe(settledText())
    expect(result.current.preview?.previewID).toBe('pv2')
  })

  it('settles a transfer with no answer once the operations list shows it', async () => {
    server([preview()], [{ ok: false, errMsg: 'network error' }])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    await act(async () => { result.current.lend() })
    expect(pendingSupply()?.previewID).toBe('pv1')
    replies['/api/rhea/ops'] = { ok: true, ops: [op({ id: 'stored', previewID: 'pv1' })] }
    await act(async () => { lending.engage(); await vi.advanceTimersByTimeAsync(0) })
    expect(result.current.step).toBe('way')
    expect(result.current.op?.id).toBe('stored')
    expect(pendingSupply()).toBeNull()
  })

  it('drops the transfer after an error of the API when no call was lost', async () => {
    app.appSettings.sendRequiresPassword = true
    server([preview(), preview({ previewID: 'pv2' })], [{ ok: false, msg: 'password error: incorrect password', code: WRONG_PASSWORD }, { ok: true, op: op({ previewID: 'pv2' }) }])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => { result.current.setTicked(true); result.current.setPW('wrong') })
    await act(async () => { result.current.lend() })
    // Nothing is open: the error shows, the password is cleared, and the
    // dialog stays usable, Back included.
    expect(pendingSupply()).toBeNull()
    expect(result.current.waiting).toBe(false)
    expect(result.current.frozen).toBe(false)
    expect(result.current.note).toBe("That password isn't right.")
    expect(result.current.pw).toBe('')
    // Not asked again on its own; new figures come.
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(executeIDs()).toEqual(['pv1'])
    expect(result.current.preview?.previewID).toBe('pv2')
    act(() => result.current.setPW('right'))
    await act(async () => { result.current.lend() })
    expect(calls('/api/rhea/supply/execute')[1][1]).toEqual({ previewID: 'pv2', pass: 'right' })
    expect(result.current.step).toBe('way')
  })

  it('goes back after an error of the API when no call was lost', async () => {
    server([preview()], [{ ok: false, msg: 'supply error: quote service unreachable' }])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    await act(async () => { result.current.lend() })
    expect(result.current.note).toBe('Supply error: quote service unreachable. Nothing was sent.')
    act(() => result.current.back())
    expect(result.current.step).toBe('amount')
  })

  it('never sends a password typed while a lost call is settled', async () => {
    // Codex #90.1: lose the answer, get a wrong-password error, type the
    // right password and wait: the timer must not send it.
    app.appSettings.sendRequiresPassword = true
    server([preview()], [
      { ok: false, errMsg: 'network error' },
      { ok: false, msg: 'incorrect password', code: WRONG_PASSWORD },
      { ok: true, op: op({ previewID: 'pv1' }) }
    ])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => { result.current.setTicked(true); result.current.setPW('secret') })
    await act(async () => { result.current.lend() })
    expect(result.current.waiting).toBe(true)
    expect(result.current.pw).toBe('')
    act(() => result.current.setPW('right'))
    await act(async () => { await vi.advanceTimersByTimeAsync(3_000) })
    // An error of the API doesn't end the settling.
    expect(pendingSupply()?.previewID).toBe('pv1')
    expect(result.current.waiting).toBe(true)
    act(() => result.current.setPW('right'))
    act(() => result.current.lend())
    await act(async () => { await vi.advanceTimersByTimeAsync(3_000) })
    expect(calls('/api/rhea/supply/execute').map(c => c[1])).toEqual([
      { previewID: 'pv1', pass: 'secret' }, { previewID: 'pv1', settle: true }, { previewID: 'pv1', settle: true }
    ])
    expect(result.current.step).toBe('way')
    expect(pendingSupply()).toBeNull()
  })

  it('keeps an open transfer\'s market, source, amount and figures, wherever it is opened from', async () => {
    // Codex #90.2: lose the USDC answer, then open from the USDT row.
    server([preview()], [{ ok: false, errMsg: 'network error' }])
    const first = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(first.result)
    act(() => first.result.current.setTicked(true))
    await act(async () => { first.result.current.lend() })
    first.unmount()
    const usdt = renderHook(() => useAddMoney({ ticker: 'USDT', sourceAssetID: usdtEthID }))
    const m = usdt.result.current
    expect(m.market).toBe('USDC')
    expect(m.sourceID).toBe(usdcEthID)
    expect(m.amount).toBe('1000')
    expect(m.preview?.previewID).toBe('pv1')
    expect(m.figures?.startsEarning?.ticker).toBe('USDC')
    expect(m.figures?.putIn.ticker).toBe('USDC')
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(executeIDs()).toEqual(['pv1', 'pv1'])
  })

  it('drops a preview for another source, token or amount than asked', async () => {
    for (const wrong of [{ atomsIn: 999e6 }, { sourceAssetID: usdtEthID }, { tokenID: 'usdt.tether-token.near' }]) {
      vi.mocked(postJSON).mockReset()
      server([preview(wrong)])
      const { result, unmount } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
      await toCheck(result)
      expect(result.current.preview).toBeNull()
      expect(result.current.figures).toBeNull()
      expect(result.current.previewErr?.lead).toBe("Couldn't work out the figures.")
      expect(result.current.canLend).toBe(false)
      unmount()
    }
  })

  it('takes the operation from the list during a call that never answers, and ignores its late answer', async () => {
    // Codex #90.3: execute never answers, and the list shows the operation.
    let late: (v: unknown) => void = () => {}
    server([preview()], [new Promise(resolve => { late = resolve })])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    act(() => { result.current.lend() })
    expect(result.current.sending).toBe(true)
    replies['/api/rhea/ops'] = { ok: true, ops: [op({ id: 'stored', previewID: 'pv1' })] }
    await act(async () => { lending.engage(); await vi.advanceTimersByTimeAsync(0) })
    expect(result.current.step).toBe('way')
    expect(result.current.sending).toBe(false)
    expect(result.current.op?.id).toBe('stored')
    // The late answer changes nothing.
    await act(async () => { late({ ok: false, refused: true, code: REFUSED_PREVIEW_AGAIN, msg: 'x' }); await vi.advanceTimersByTimeAsync(0) })
    expect(result.current.step).toBe('way')
    expect(result.current.note).toBe('')
  })

  it('counts an execute call over 90 seconds as lost, and a settle call over 30', async () => {
    const never = new Promise(() => {})
    server([preview()], [never, never, { ok: true, op: op({ previewID: 'pv1' }) }])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    act(() => { result.current.lend() })
    await act(async () => { await vi.advanceTimersByTimeAsync(89_000) })
    expect(result.current.waiting).toBe(false)
    expect(executeIDs()).toEqual(['pv1'])
    await act(async () => { await vi.advanceTimersByTimeAsync(1_000) })
    expect(result.current.waiting).toBe(true)
    // The first settle call never answers either: lost after 30 seconds,
    // and asked again.
    await act(async () => { await vi.advanceTimersByTimeAsync(3_000) })
    expect(calls('/api/rhea/supply/execute').map(c => c[1])).toEqual([{ previewID: 'pv1', pass: '' }, { previewID: 'pv1', settle: true }])
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000) })
    await act(async () => { await vi.advanceTimersByTimeAsync(3_000) })
    expect(executeIDs()).toEqual(['pv1', 'pv1', 'pv1'])
    expect(result.current.step).toBe('way')
  })

  it('treats an answer of another shape as lost', async () => {
    // Codex #90.4: {ok: true, msg} with no operation, and another
    // preview's operation, leave the transfer open.
    for (const odd of [{ ok: true, msg: 'response lost' }, { ok: true, op: op({ previewID: 'pv0' }) }]) {
      forgetPending()
      vi.mocked(postJSON).mockReset()
      server([preview()], [odd])
      const { result, unmount } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
      await toCheck(result)
      act(() => result.current.setTicked(true))
      await act(async () => { result.current.lend() })
      expect(pendingSupply()?.previewID).toBe('pv1')
      expect(result.current.waiting).toBe(true)
      expect(result.current.frozen).toBe(true)
      expect(result.current.note).toBe('')
      expect(result.current.canLend).toBe(false)
      expect(result.current.step).toBe('check')
      unmount()
    }
  })

  it('counts a preview\'s age from its request, and checks it again at the click', async () => {
    // Codex #90.5: the wall clock moves 45 seconds with no timer firing.
    server([preview(), preview({ previewID: 'pv2' })])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    expect(result.current.canLend).toBe(true)
    vi.setSystemTime(NOW + 45_000)
    await act(async () => { result.current.lend() })
    expect(executeIDs()).toEqual([])
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(result.current.preview?.previewID).toBe('pv2')
  })

  it('ages a slow preview from its request, not its answer', async () => {
    // Each preview answers 20 seconds after it was asked for.
    let n = 0
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path !== '/api/rhea/supply/preview') return { ok: false }
      const id = `pv${++n}`
      await new Promise(resolve => setTimeout(resolve, 20_000))
      return { ok: true, preview: preview({ previewID: id }) }
    })
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    await act(async () => { await vi.advanceTimersByTimeAsync(20_000) })
    act(() => result.current.setTicked(true))
    expect(result.current.canLend).toBe(true)
    // 31 seconds after the request, 11 after the answer: too old.
    await act(async () => { await vi.advanceTimersByTimeAsync(11_000) })
    expect(result.current.preview?.previewID).toBe('pv1')
    expect(result.current.fresh).toBe(false)
    expect(result.current.canLend).toBe(false)
  })

  it('gets previews that take longer than the refresh, one at a time', async () => {
    // Codex #90.5: each preview takes 11.5 seconds.
    let n = 0
    let out = 0
    let most = 0
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path !== '/api/rhea/supply/preview') return { ok: false }
      const id = `pv${++n}`
      out++
      most = Math.max(most, out)
      await new Promise(resolve => setTimeout(resolve, 11_500))
      out--
      return { ok: true, preview: preview({ previewID: id }) }
    })
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000) })
    // Asked at 0, 21.5 and 43 seconds, each 10 seconds after the last
    // answer, and all three answered.
    expect(most).toBe(1)
    expect(n).toBe(3)
    expect(result.current.preview?.previewID).toBe('pv3')
    act(() => result.current.setTicked(true))
    expect(result.current.fresh).toBe(true)
    expect(result.current.canLend).toBe(true)
  })

  it('drops the old figures when the inputs change', async () => {
    server([preview(), new Promise(() => {})])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    expect(result.current.figures).not.toBeNull()
    act(() => result.current.back())
    act(() => result.current.setAmount('999'))
    act(() => result.current.toCheck())
    expect(result.current.preview).toBeNull()
    expect(result.current.figures).toBeNull()
  })

  it('starts over with fresh figures after a refund or another balance', async () => {
    // Codex #90.6: "Try again" after a refund, and "Add that too".
    for (const end of [op({ previewID: 'pv1', state: 'REFUNDED', outcome: 'failed' }), op({ previewID: 'pv1', state: 'SUPPLIED', outcome: 'done' })]) {
      forgetPending()
      vi.mocked(postJSON).mockReset()
      server([preview(), preview({ previewID: 'pv2', ops: [end] })], [{ ok: true, op: end }])
      const { result, unmount } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
      await toCheck(result)
      act(() => result.current.setTicked(true))
      await act(async () => { result.current.lend() })
      expect(result.current.step).toBe('way')
      act(() => result.current.startOver(usdcEthID))
      expect(result.current.step).toBe('amount')
      expect(result.current.frozen).toBe(false)
      await toCheck(result)
      expect(result.current.preview?.previewID).toBe('pv2')
      expect(result.current.shown.map(o => o.id)).toEqual(['op1'])
      expect(result.current.lendLabel).toBe('Lend another $1,000.00')
      act(() => result.current.setTicked(true))
      expect(result.current.canLend).toBe(true)
      unmount()
    }
  })

  it('previews again after a refusal, which is final for its ID', async () => {
    server([preview(), preview({ previewID: 'pv2' })], [{ ok: false, refused: true, code: REFUSED_PREVIEW_AGAIN, msg: 'x' }])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    await act(async () => { result.current.lend() })
    expect(pendingSupply()).toBeNull()
    expect(result.current.note).toBe(refusalText(REFUSED_PREVIEW_AGAIN))
    expect(result.current.frozen).toBe(false)
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(result.current.preview?.previewID).toBe('pv2')
    // No call asks about the refused ID again.
    await act(async () => { vi.advanceTimersByTime(3_000) })
    expect(executeIDs()).toEqual(['pv1'])
  })

  it('says how much of the fee coin a short preview needs, and has no button', async () => {
    // 109,373 gwei of ETH for the fee, which the wallet doesn't cover.
    const short = preview({ networkFee: { assetID: ethID, amount: 109_373, usd: '0.33' }, feeShort: true })
    expect(checkFeeShort(short)).toEqual({
      title: 'You need a little more Ethereum first',
      text: 'This transfer needs about 0.00011 ETH for the network fee.',
      feeTicker: 'ETH'
    })
    expect(checkFeeShort(preview())).toBeNull()
    // No estimate at all names the network that pays the fee.
    expect(checkFeeShort(preview({ networkFee: undefined }))).toEqual({
      title: "The network fee couldn't be estimated",
      text: 'There may not be enough Ethereum in this wallet to pay it.',
      feeTicker: 'ETH'
    })
    server([short], [])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    expect(result.current.figures?.network?.usd).toBeCloseTo(0.33)
    expect(result.current.canLend).toBe(false)
  })

  it('has no button without a known cost', async () => {
    server([preview({ networkFee: undefined })])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    expect(result.current.figures?.totalUsd).toBeNull()
    expect(result.current.canLend).toBe(false)
  })

  it('keeps the button off while another transfer is being prepared', async () => {
    server([preview({ preparing: true })])
    const { result } = renderHook(() => useAddMoney({ ticker: 'USDC' }))
    await toCheck(result)
    act(() => result.current.setTicked(true))
    expect(result.current.canLend).toBe(false)
  })
})
