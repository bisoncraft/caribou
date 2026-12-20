import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import app from './application'
import { getJSON } from './http'
import { loadLocale } from './intl'
import { CoreNote, SupportedAsset, WalletBalance, WalletTransaction } from './registry'
import { TEST_MCA, applyLookup, applyNoLending, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'
import { LendingMarket, LendingOp, LendingPair, LendingSummary, couldMakeMonthly, currentRate, lending, projectionRate } from './lending'
import { cashHolding } from './cash'
import { cashCard, cashSplit, earnRows, heroAmounts, heroNote, idleCard, idleLine, lendingNote, nothingLent, rowState, transitNote } from './cashView'
import { assetEarning, assetIdleLine, earnCard, earningUsd, notEarningUsd, totalLabel, totalView } from './earnView'
import { claimingOp, opClaimsSwap, opView } from './lendingFeed'
import { interestCounter } from './earnPage'
import { classFeed, mergeFeed } from './activity'
import { IntentsSwap } from './intents'

vi.mock('./http', () => ({
  postJSON: vi.fn(async () => ({ ok: true })),
  getJSON: vi.fn(async () => ({ ok: false }))
}))

const ethID = 60
const polID = 966
const usdcEthID = 60001
const usdcPolID = 966001
const usdtEthID = 60002
const USDC_TOKEN = '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1'
const USDT_TOKEN = 'usdt.tether-token.near'

const RATES = { [ethID]: 3000, [polID]: 0.2, [usdcEthID]: 1, [usdcPolID]: 1, [usdtEthID]: 1 }

function bal (available: number): WalletBalance {
  return { available, locked: 0, immature: 0, stamp: '', other: {} }
}

function chain (id: number, symbol: string, unit: string, name: string, cf: number, b?: number): SupportedAsset {
  return makeAsset(id, symbol, {
    name,
    unitInfo: makeUnitInfo(unit, cf),
    wallet: b === undefined ? undefined : makeWallet(id, { balance: bal(b) })
  } as Partial<SupportedAsset>)
}

function dollar (id: number, symbol: string, unit: string, net: number, b?: number): SupportedAsset {
  return makeAsset(id, symbol, {
    name: unit,
    unitInfo: makeUnitInfo(unit, 1e6),
    assetClass: 'Cash',
    wallet: b === undefined ? undefined : makeWallet(id, { balance: bal(b) }),
    token: { networkID: net, name: unit, unitInfo: makeUnitInfo(unit, 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

// setup builds Ethereum and Polygon with USDC on both and USDT on Ethereum.
// Balances are in atoms; an undefined one leaves the asset without a wallet.
function setup (b: { eth?: number, pol?: number, usdcEth?: number, usdcPol?: number, usdtEth?: number } = {}) {
  app.user = makeUser([
    chain(ethID, 'eth', 'ETH', 'Ethereum', 1e9, b.eth),
    chain(polID, 'polygon', 'POL', 'Polygon', 1e9, b.pol),
    dollar(usdcEthID, 'usdc.eth', 'USDC', ethID, b.usdcEth),
    dollar(usdcPolID, 'usdc.polygon', 'USDC', polID, b.usdcPol),
    dollar(usdtEthID, 'usdt.eth', 'USDT', ethID, b.usdtEth)
  ], { ...RATES })
  app.prepareTickerAssets()
}

const amt = (n: number, status: 'current' | 'old' | 'checking' | 'unknown' = 'current') =>
  ({ amount: String(Math.round(n * 1e6)), time: '2026-12-16T12:00:00Z', status })
const none = { status: 'unknown' as const }

function market (ticker: string, lent: number, unlent: number, value: number, over: Partial<LendingMarket> = {}): LendingMarket {
  return {
    symbol: ticker,
    tokenID: ticker === 'USDC' ? USDC_TOKEN : USDT_TOKEN,
    fiatTicker: ticker,
    decimals: 6,
    lent: amt(lent),
    unlent: amt(unlent),
    collateral: amt(0),
    debt: amt(0),
    value: amt(value),
    interestAllPeriods: amt(55.17),
    interestThisPeriod: amt(55.17),
    interestInBalance: amt(55.17),
    // Go sets started whenever a counting period has begun.
    started: '2026-09-17T10:00:00Z',
    interestSince: '2026-09-17T10:00:00Z',
    ...over
  }
}

// summary names a lending account and, as core does, lists a reason for each
// market whose value is withheld; over replaces either.
function summary (markets: LendingMarket[], over: Partial<LendingSummary> = {}, revision = 1): LendingSummary {
  const withheld = markets.filter(m => m.value.status === 'unknown').map(m => `the ${m.symbol} lending value is withheld`)
  return { revision, mca: TEST_MCA, markets, ...(withheld.length > 0 ? { incomplete: withheld } : {}), ...over }
}

// pair pairs the live wallet balances with a summary, as core serves them.
function pair (s: LendingSummary | null, lendingError?: string): LendingPair {
  const balances: Record<number, WalletBalance> = {}
  for (const a of Object.values(app.user?.assets ?? {})) if (a.wallet?.balance) balances[a.id] = { ...a.wallet.balance }
  return { balances, lending: s, lendingError }
}

function use (p: LendingPair) {
  lending.accept(lending.issue(), p)
}

function checkedRates (usdc = 0.08873, usdt = 0.06866) {
  lending.rates = [
    { symbol: 'USDC', tokenID: USDC_TOKEN, now: { rate: 0.10234, time: '' }, last30Days: { rate: usdc, per1000: 7.01, checked: true } },
    { symbol: 'USDT', tokenID: USDT_TOKEN, now: { rate: 0.045, time: '' }, last30Days: { rate: usdt, per1000: 5.47, checked: true } }
  ]
}

beforeAll(async () => {
  await loadLocale('en-US', 'lending-test', true)
})

beforeEach(() => {
  resetApp()
  lending.reset()
  vi.mocked(getJSON).mockReset()
  vi.mocked(getJSON).mockResolvedValue({ ok: false })
})

describe('the lending store', () => {
  it('applies pairs in request order and drops an older summary', () => {
    setup({ usdcEth: 100e6 })
    const first = lending.issue()
    const second = lending.issue()
    expect(lending.accept(second, pair(summary([market('USDC', 10, 0, 10)], {}, 5)))).toBe(true)
    // The earlier request's answer arrives late: dropped, even though its
    // summary has the same revision.
    expect(lending.accept(first, pair(summary([market('USDC', 99, 0, 99)], {}, 5)))).toBe(false)
    expect(lending.markets()[0].lent.amount).toBe('10000000')
    // A later request with an older revision is dropped too.
    expect(lending.accept(lending.issue(), pair(summary([market('USDC', 1, 0, 1)], {}, 4)))).toBe(false)
  })

  it('keeps the last summary read while the records fail', () => {
    setup({ usdcEth: 100e6 })
    use(pair(summary([market('USDC', 10, 0, 10)])))
    use(pair(null, 'database closed'))
    expect(lending.state()).toBe('error')
    expect(lending.known?.markets[0].lent.amount).toBe('10000000')
  })

  it('reads balances from the pair, not the live wallet', () => {
    setup({ usdcEth: 100e6 })
    use(pair(summary([])))
    app.user!.assets[usdcEthID].wallet!.balance = bal(500e6)
    expect(app.tickerMap.USDC.avail).toBe(100)
  })
})

describe('rates still to come', () => {
  it('are pending before the first read, until a read answers, and again after a reset', async () => {
    expect(lending.ratesPending).toBe(true)
    vi.mocked(getJSON).mockResolvedValue({ ok: true, rates: { markets: [] } })
    const read = lending.fetchRates()
    expect(lending.ratesPending).toBe(true)
    await read
    expect(lending.ratesPending).toBe(false)
    lending.reset()
    expect(lending.ratesPending).toBe(true)
  })

  it('are not pending after a failed read, which the page says as it does today', async () => {
    vi.mocked(getJSON).mockResolvedValue({ ok: false, msg: 'down' })
    await lending.fetchRates()
    expect(lending.ratesPending).toBe(false)
    expect(lending.ratesError).toBe('down')
    // A read that answers after a failed one ends it.
    vi.mocked(getJSON).mockResolvedValue({ ok: true, rates: { markets: [] } })
    await lending.fetchRates()
    expect(lending.ratesPending).toBe(false)
    expect(lending.rates).toEqual([])
  })
})

describe('totals', () => {
  it('adds each market by its value, never lent plus unlent', () => {
    setup({ usdcEth: 1000e6, usdtEth: 200e6 })
    // A withdrawal in flight makes value differ from lent + unlent.
    use(pair(summary([market('USDC', 2549.52, 10, 2500)])))
    const t = app.portfolioTotals()
    expect(t.earning).toBeCloseTo(2500, 6)
    expect(t.available).toBeCloseTo(1200, 6)
    expect(t.total).toBeCloseTo(3700, 6)
    expect(t.rule.state).toBe('complete')
    expect(app.tickerMap.USDC.total).toBeCloseTo(3500, 6)
    expect(app.tickerMap.USDC.avail).toBeCloseTo(1000, 6)
    expect(app.tickerMap.USDC.lent).toBeCloseTo(2549.52, 6)
    expect(app.portfolioShare(1850)).toBeCloseTo(50, 6)
  })

  it('counts lent money with no coin wallets at all', () => {
    setup()
    use(pair(summary([market('USDC', 300, 0, 300)])))
    const t = app.portfolioTotals()
    expect(t.numWallets).toBe(0)
    expect(t.hasLending).toBe(true)
    expect(t.total).toBeCloseTo(300, 6)
    expect(app.tickerMap.USDC.hasLending).toBe(true)
    expect(app.tickerMap.USDC.hasWallets).toBeFalsy()
  })

  it('keeps the last complete total while being checked, with no shares', () => {
    setup({ usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500)])))
    expect(app.portfolioTotals().total).toBeCloseTo(1500, 6)
    use(pair(summary([market('USDC', 500, 0, 500)], { checking: true }, 2)))
    const t = app.portfolioTotals()
    expect(t.rule.state).toBe('withheld')
    expect(t.rule.shown).toBeCloseTo(1500, 6)
    expect(totalView(t)).toMatchObject({ usd: t.rule.shown, note: 'Lent money is being checked, so this is the last full amount.' })
    expect(app.portfolioShare(500, t)).toBeNull()
  })

  // nearMarket is NEAR in the lending account: no build registers a NEAR
  // wallet, so it has no ticker group.
  const nearMarket = (value: number): LendingMarket => ({
    ...market('NEAR', value, 0, 0, { interestSince: undefined }),
    symbol: 'wNEAR',
    tokenID: 'wrap.near',
    decimals: 24,
    lent: { amount: `${value}${'0'.repeat(24)}`, time: '2026-12-16T12:00:00Z', status: 'current' },
    unlent: { amount: '0', time: '2026-12-16T12:00:00Z', status: 'current' },
    value: { amount: `${value}${'0'.repeat(24)}`, time: '2026-12-16T12:00:00Z', status: 'current' }
  })

  it('leaves a coin with no wallet here out of the total, named, and never withholds it', () => {
    setup({ usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500, { found: true }), nearMarket(12)])))
    expect(app.tickerMap.NEAR).toBeUndefined()
    const t = app.portfolioTotals()
    expect(t.rule.state).toBe('partial')
    expect(t.rule.shown).toBeCloseTo(1500, 6)
    expect(t.rule.missing).toEqual(["NEAR in your lending account isn't counted"])
    expect(t.rule.store).toBe(false)
    expect(lending.lastComplete).toBeNull()
    expect(totalView(t)).toMatchObject({ usd: t.rule.shown, note: "NEAR in your lending account isn't counted" })
    expect(app.portfolioShare(500, t)).toBeNull()
  })

  it('counts a coin with no wallet here at its rate when one is served', () => {
    setup({ usdcEth: 1000e6 })
    app.user.tickerRates.NEAR = 2.5
    use(pair(summary([market('USDC', 500, 0, 500), nearMarket(12)])))
    const t = app.portfolioTotals()
    expect(t.rule.state).toBe('complete')
    expect(t.earning).toBeCloseTo(530, 6)
    expect(t.total).toBeCloseTo(1530, 6)
    expect(lending.lastComplete?.usd).toBeCloseTo(1530, 6)
  })

  it('shows the wallets with a note when no total was complete', () => {
    setup({ usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 0, 0, 0, { value: none, lent: none, unlent: none })], { incomplete: ['USDC never read'] })))
    const t = app.portfolioTotals()
    expect(t.lendingState).toBe('incomplete')
    expect(t.rule).toMatchObject({ state: 'partial', shares: false, store: false, byLending: true })
    expect(totalView(t)).toMatchObject({ usd: 1000, note: "Money in Earn isn't fully counted yet" })
  })

  it('never reads an unreadable lending side as zero or unused', () => {
    setup({ usdcEth: 1000e6 })
    use(pair(null, 'database closed'))
    const t = app.portfolioTotals()
    expect(t.lendingState).toBe('error')
    expect(t.hasLending).toBe(true)
    expect(t.rule).toMatchObject({ state: 'partial', shown: 1000, shares: false, store: false })
    expect(totalView(t).note).toBe("Money in Earn isn't counted right now")
    expect(totalLabel(t)).toBe('NOT EVERYTHING COUNTED')
  })

  // A position read earlier may overlap newer balances: it is never added
  // to them. The last full total stands in, or with none, the wallets.
  it('shows the last full total while the records can\'t be read', () => {
    setup({ usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500)])))
    expect(app.portfolioTotals().rule.state).toBe('complete')
    use(pair(null, 'database closed'))
    const t = app.portfolioTotals()
    expect(t.rule).toMatchObject({ state: 'withheld', withheld: 'error', shares: false, store: false })
    expect(t.rule.shown).toBeCloseTo(1500, 6)
    expect(totalView(t).note).toBe("Money in Earn can't be read right now, so this is the last full amount.")
    expect(totalLabel(t)).toBe('LAST FULL AMOUNT')
    expect(app.portfolioShare(500, t)).toBeNull()
  })

  it('counts the wallets alone when the records can\'t be read and no total was full', () => {
    // A payout reached the wallet after the last summary read, which still
    // counts the money as lent: adding the two would count it twice.
    setup({ usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500, { sourceUnread: true })], { checking: true })))
    use(pair(null, 'database closed'))
    const t = app.portfolioTotals()
    expect(t.rule).toMatchObject({ state: 'partial', shown: 1000, byLending: true, shares: false, store: false })
    expect(totalView(t).note).toBe("Money in Earn isn't counted right now")
  })

  it('counts a restored account during the window in full', () => {
    // Before the window ends, the reading isn't settled: its amounts count,
    // and its interest is unknown.
    setup({ usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500, { interestAllPeriods: none, interestThisPeriod: none, interestInBalance: none, interestSince: undefined })])))
    const t = app.portfolioTotals()
    expect(t.rule.state).toBe('complete')
    expect(t.total).toBeCloseTo(1500, 6)
  })

  it('shows a restore lookup with nothing in the wallets as a zero with its note', () => {
    setup({})
    use(pair(summary([market('USDC', 0, 0, 0, { value: none, lent: none, unlent: none })], { lookup: { pending: true, status: 'pending' }, mca: undefined, incomplete: undefined })))
    const t = app.portfolioTotals()
    expect(t.lendingState).toBe('lookup')
    expect(totalView(t)).toMatchObject({ usd: 0, note: 'Still looking for lent money' })
  })

  it('leaves money on its way out of the total and says so', () => {
    setup({ usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500, {
      transit: [{ opID: 'op1', kind: 'supply', assetID: usdcEthID, amount: '250000000', unit: 'wallet', createdAt: '' }]
    })])))
    const t = app.portfolioTotals()
    expect(t.total).toBeCloseTo(1500, 6)
    expect(totalView(t).transit).toBe('The total leaves out $250.00 on its way to or from Earn.')
  })

  it('is unchanged for a wallet that never used lending', () => {
    setup({ usdcEth: 1000e6 })
    const t = app.portfolioTotals()
    expect(t.lendingState).toBe('none')
    expect(t.hasLending).toBe(false)
    expect(t.rule).toMatchObject({ applies: false, state: 'complete' })
    expect(t.earning).toBe(0)
  })
})

describe('what idle money could make', () => {
  it('uses only a checked 30-day figure', () => {
    setup()
    expect(couldMakeMonthly(3940.65, 'USDC')).toBeNull()
    lending.rates = [{ symbol: 'USDC', tokenID: USDC_TOKEN, last30Days: { rate: 0.08873, checked: false, unchecked: "RHEA's figures" } }]
    expect(projectionRate('USDC')).toBeNull()
    expect(couldMakeMonthly(3940.65, 'USDC')).toBeNull()
    checkedRates()
    // 30 days at 8.873% a year, compounded: about $27.6.
    expect(couldMakeMonthly(3940.65, 'USDC')).toBeCloseTo(27.6, 1)
    // A figure without a rate (served as absent) gives none.
    lending.rates = [{ symbol: 'USDC', tokenID: USDC_TOKEN, last30Days: { checked: true } }]
    expect(couldMakeMonthly(3940.65, 'USDC')).toBeNull()
  })
})

describe('the Cash view', () => {
  it('splits the cash into ready and earning money', () => {
    setup({ eth: 1e9, pol: 1e9, usdcPol: 1640.25e6, usdtEth: 860.4e6 })
    checkedRates()
    use(pair(summary([market('USDC', 2549.52, 0, 2549.52)])))
    const h = cashHolding()
    expect(h.usd).toBeCloseTo(1640.25 + 860.4 + 2549.52, 6)
    expect(h.readyUsd).toBeCloseTo(2500.65, 6)
    expect(heroAmounts(h).usd).toBe('$5,050.17')
    const s = cashSplit(h)
    expect(s).toMatchObject({ ready: '$2,500.65', earning: '$2,549.52', earningPct: 50, readyPct: 50, unlent: '' })
    expect(s?.interestSince).toBe('+$55.17 since September 17')
    expect(s?.interestSoFar).toBe('+$55.17 so far')
    expect(idleLine(h)).toBe('Lent out, this could make about $17 a month.')
    // The views show the idle card only without a split.
    const rows = earnRows(h)
    expect(rows.map(r => [r.name, r.sub, r.state, r.main, r.detail])).toEqual([
      ['USDC', 'Lent out', 'Earning 10.2%', '$2,549.52', '+$55.17 interest']
    ])
    expect(rowState(h.rows[0], h)).toBe('Ready to use')
  })

  it('prompts with what the cash could make while nothing is lent', () => {
    setup({ eth: 1e9, usdcEth: 6440.65e6 })
    checkedRates()
    const h = cashHolding()
    expect(h.lending).toBeNull()
    expect(cashSplit(h)).toBeNull()
    expect(idleCard(h)).toEqual({
      head: 'This money is making you nothing.',
      amount: '$45',
      per: 'a month',
      line: 'is about what it could make if you lent it out, going by the last 30 days.'
    })
    expect(rowState(h.rows[0], h)).toBe('Idle')
    // Without a checked figure the sentence is left out.
    lending.rates = null
    expect(idleCard(cashHolding())).toBeNull()
    expect(rowState(h.rows[0], cashHolding())).toBe('')
  })

  it('shows money on its way on its own row and out of the holding', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500, {
      transit: [{ opID: 'op1', kind: 'supply', assetID: ethID, amount: '100000000', unit: 'wallet', createdAt: '' }]
    })])))
    const h = cashHolding()
    expect(h.usd).toBeCloseTo(1500, 6)
    const row = earnRows(h).find(r => r.key === 'transit:op1')
    expect(row).toMatchObject({ sub: 'On its way to Earn', main: '$300.00', detail: '0.10 ETH', state: 'Not counted yet', stateBusy: false })
    expect(transitNote(h)).toBe("$300.00 on its way between your wallet and Earn isn't counted until it arrives.")
    // Being checked, the row's state is drawn with a spinner.
    use(pair(summary([market('USDC', 500, 0, 500, {
      transit: [{ opID: 'op1', kind: 'supply', assetID: ethID, amount: '100000000', unit: 'wallet', createdAt: '', checking: true }]
    })], {}, 2)))
    expect(earnRows(cashHolding()).find(r => r.key === 'transit:op1')).toMatchObject({ state: 'Being checked', stateBusy: true })
  })

  it('holds the last complete amount while being checked, and never a partial sum', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500)])))
    expect(cashHolding().complete).toBe(true)
    use(pair(summary([market('USDC', 400, 0, 400)], { checking: true }, 2)))
    const h = cashHolding()
    expect(h.complete).toBe(false)
    expect(h.share).toBeNull()
    expect(heroAmounts(h).usd).toBe('$1,500.00')
    expect(heroNote(h)).toBe('Lent money is being checked, so this is the last full amount.')
    expect(cashSplit(h)?.earningPct).toBeNull()
    expect(cashCard()).toMatchObject({ usd: '$1,500.00', note: 'Last full amount' })
  })

  it("says lent money can't be read, with the last known value", () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500)])))
    expect(cashHolding().rule.shares).toBe(true)
    use(pair(null, 'database closed'))
    const h = cashHolding()
    expect(h.hasCash).toBe(true)
    // The hero shows the last full amount; the lending note says why.
    expect(heroAmounts(h).usd).toBe('$1,500.00')
    expect(heroNote(h)).toBe('Last full amount')
    expect(lendingNote(h)).toBe("Your lent money can't be read right now.")
  })

  it('says a withheld value is being checked, and only a value never read is not read yet', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 0, { value: none, lent: amt(500, 'checking') })], { checking: true })))
    expect(earnRows(cashHolding()).map(r => [r.sub, r.notes.map(n => n.text)])).toEqual([['Lent out', ['Being checked']]])
    // Being checked is drawn with a spinner; a value never read isn't.
    expect(earnRows(cashHolding())[0].notes[0].busy).toBe(true)
    // A value never read names the lending account, never money lent or
    // earning.
    use(pair(summary([market('USDC', 0, 0, 0, { value: none, lent: none, unlent: none })], { incomplete: ['USDC never read'] }, 2)))
    const [r] = earnRows(cashHolding())
    expect([r.sub, r.state, r.stateEarning, r.stateBusy, r.main, r.notes]).toEqual(['Lending account', 'Not read yet', false, false, '—', []])
  })

  it('says an amount not read yet after a transfer is being checked, never that it is lent', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 0, 0, 0, { value: none, lent: none, unlent: none })], { checking: true })))
    const [r] = earnRows(cashHolding())
    expect([r.sub, r.state, r.stateEarning, r.stateBusy]).toEqual(['Lending account', 'Being checked', false, true])
  })

  it('names what sits in the lending account without being lent', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 20, 520)])))
    const h = cashHolding()
    expect(cashSplit(h)?.unlent).toBe("$20.00 is in your lending account and isn't lent.")
    expect(earnRows(h).map(r => r.sub)).toEqual(['Lent out', 'In your lending account'])
  })
})

describe('the Portfolio and asset views', () => {
  it('names the lending account on an asset card whose lent amount is not read yet', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    checkedRates()
    use(pair(summary([market('USDC', 0, 0, 0, { value: none, lent: none, unlent: none })], { incomplete: ['USDC never read'] }, 2)))
    expect(assetEarning(app.tickerMap.USDC)).toMatchObject({ title: 'Lending account', coins: '—', usd: '', note: 'Not read yet' })
  })

  it('shows the rate only when this session has it', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 2549.52, 0, 2549.52)])))
    expect(earnCard()).toEqual({ amount: '$2,549.52', unlent: '', rate: '', interest: '+$55.17', interestLabel: 'interest', note: '', age: '' })
    checkedRates()
    expect(earnCard()?.rate).toBe('at 10.2%')
    const e = assetEarning(app.tickerMap.USDC)
    expect(e).toMatchObject({ title: 'Lent out at 10.2% a year', interest: '+$55.17 since September 17', coins: '2,549.52 USDC', usd: '$2,549.52' })
    expect(assetIdleLine(app.tickerMap.USDC)).toBe('This $1,000.00 is idle. It could make about $7.01 a month.')
    expect(assetEarning(app.tickerMap.USDT)).toBeNull()
  })
})

describe('lending operations in the activity lists', () => {
  const supply: LendingOp = {
    id: 'op1',
    kind: 'supply',
    state: 'SUPPLIED',
    outcome: 'done',
    tokenID: USDC_TOKEN,
    walletAssetID: usdcEthID,
    tokenDecimals: 6,
    walletAtoms: '2500000000',
    createdAt: '2026-09-17T10:00:00Z',
    leg: { depositAddress: '0xDeposit', depositTxID: '0xAbC' }
  }
  const withdrawal: LendingOp = {
    id: 'op2',
    kind: 'withdraw',
    state: 'WITHDRAWN',
    outcome: 'done',
    tokenID: USDC_TOKEN,
    walletAssetID: usdcPolID,
    amount: '1000000000',
    tokenDecimals: 6,
    walletAtoms: '999460000',
    interestToken: '540000',
    createdAt: '2026-12-10T10:00:00Z',
    leg: { depositAddress: 'near-deposit', destTxIDs: ['0xPayout'] }
  }
  const tx = (id: string, recipient = '', assetID = usdcEthID): WalletTransaction =>
    ({ id, recipient, assetID, type: 1, amount: 2500e6, timestamp: 1758103200, confirmed: true } as unknown as WalletTransaction)

  it('claims its transactions by network, ID and deposit address', () => {
    setup({ eth: 1e9, pol: 1e9, usdcEth: 1e6, usdcPol: 1e6 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    expect(claimingOp([supply], tx('0xabc'), usdcEthID)).toBe(supply)
    // The deposit address claims only while there is no deposit ID.
    expect(claimingOp([supply], tx('0xother', '0xdeposit'), usdcEthID)).toBeUndefined()
    const unsent = { ...supply, outcome: 'active', leg: { depositAddress: '0xDeposit' } }
    expect(claimingOp([unsent], tx('0xother', '0xdeposit'), usdcEthID)).toBe(unsent)
    // The same ID on another network, or of another asset on the same one,
    // is someone else's.
    expect(claimingOp([supply], tx('0xabc'), usdcPolID)).toBeUndefined()
    expect(claimingOp([supply], tx('0xabc', '', usdtEthID), usdtEthID)).toBeUndefined()
    expect(claimingOp([supply], tx('0xabc', '', ethID), ethID)).toBeUndefined()
    // The payout claims by its own ID; the deposit's ID plays no part in a
    // withdrawal's payout.
    expect(claimingOp([withdrawal], tx('0xpayout', '', usdcPolID), usdcPolID)).toBe(withdrawal)
    // Only 0x IDs are compared without regard to case.
    const btcLike = { ...supply, leg: { depositAddress: 'bc1qdeposit', depositTxID: 'AbCdEf' } }
    expect(claimingOp([btcLike], tx('abcdef'), usdcEthID)).toBeUndefined()
    expect(claimingOp([btcLike], tx('AbCdEf'), usdcEthID)).toBe(btcLike)
    // An operation that isn't listed claims nothing.
    const neverSent = { ...supply, outcome: 'failed', leg: { depositAddress: '0xDeposit' } }
    expect(claimingOp([neverSent], tx('0xother', '0xdeposit'), usdcEthID)).toBeUndefined()
    expect(opClaimsSwap([supply], { depositAddress: '0xdeposit', originAssetID: usdcEthID } as IntentsSwap)).toBe(true)
    // A swap of another asset to the same address is not the leg.
    expect(opClaimsSwap([supply], { depositAddress: '0xdeposit', originAssetID: usdtEthID } as IntentsSwap)).toBe(false)
  })

  it('lists the operation once, in place of its transaction and swap', () => {
    setup({ eth: 1e9, pol: 1e9, usdcEth: 1e6, usdcPol: 1e6 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    const ta = app.tickerMap.USDC
    const sources = new Map([['USDC', { ta, txs: [tx('0xabc'), tx('0xunrelated')], more: false }]])
    const swap = { depositAddress: '0xDeposit', state: 'SUCCESS', createdAt: '2026-09-17T10:00:00Z', originAssetID: usdcEthID, destAssetID: 0 } as unknown as IntentsSwap
    const feed = mergeFeed(sources, [swap], 'all', '', [supply])
    expect(feed.map(e => e.op ? `op:${e.op.id}` : e.tx ? `tx:${e.tx.tx.id}` : 'swap')).toEqual(['op:op1', 'tx:0xunrelated'])
  })

  it('lists an operation under way once: pinned, not again by date', () => {
    setup({ eth: 1e9, pol: 1e9, usdcEth: 1e6, usdcPol: 1e6 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    const ta = app.tickerMap.USDC
    const sources = new Map([['USDC', { ta, txs: [tx('0xunrelated')], more: false }]])
    const active: LendingOp = { ...supply, id: 'op3', state: 'DEPOSITED', outcome: 'active', createdAt: new Date().toISOString(), leg: { depositAddress: '0xdep3', depositTxID: '0xdeadbeef' } }
    const ids = (feed: Array<{ op?: LendingOp }>) => feed.filter(e => e.op).map(e => e.op?.id)
    // The dated feed leaves it to the pinned list.
    expect(ids(mergeFeed(sources, [], 'all', '', [supply, active]))).toEqual(['op1'])
    // A transaction-ID search, which hides the pinned list, finds it.
    expect(ids(mergeFeed(sources, [], 'all', 'deadbeef', [supply, active]))).toEqual(['op3'])
    // Cash's recent list pins it, once.
    const recent = classFeed(sources, [], id => id === usdcEthID, 10, [supply, active])
    expect(ids(recent)).toEqual(['op3', 'op1'])
  })

  it('reads as starting to earn and taking out, with the interest', () => {
    setup({ eth: 1e9, pol: 1e9, usdcEth: 1e6, usdcPol: 1e6 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    expect(opView(supply)).toMatchObject({ title: 'Started earning', amount: '2,500 USDC', usd: '$2,500.00', incoming: false })
    expect(opView(supply).sub).toMatch(/^From Ethereum · Sep 17$/)
    const w = opView(withdrawal)
    expect(w).toMatchObject({ title: 'Took out', amount: '+999.46 USDC', interest: '$0.54 interest, before fees', incoming: true })
    // No figure shows fractions of a cent.
    expect(opView({ ...withdrawal, interestToken: '123' }).interest).toBe('less than $0.01 interest, before fees')
    expect(opView({ ...supply, amount: '4000', walletAtoms: '4000' }).usd).toBe('less than $0.01')
    // Under way, the payout isn't delivered: the market amount, in the
    // market's coin.
    expect(opView({ ...withdrawal, state: 'SIGNED', outcome: 'active', walletAtoms: undefined })).toMatchObject({ title: 'Taking out', amount: '+1,000 USDC', interest: '' })
    // A FAILED withdrawal failed, whatever its state's name.
    expect(opView({ ...withdrawal, state: 'FAILED', outcome: 'failed' })).toMatchObject({ title: "Taking out didn't go through", amount: '' })
    expect(opView({ ...supply, state: 'PARTIAL', outcome: 'partial' })).toMatchObject({ title: 'Some of it started earning', amount: '2,500 USDC' })
    expect(opView({ ...supply, state: 'STRANDED', outcome: 'stranded' }).title).toBe("Lending didn't go through")
  })

  it('reads a dismissed operation as not known, never as failed', () => {
    setup({ eth: 1e9, pol: 1e9, usdcEth: 1e6, usdcPol: 1e6 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    expect(opView({ ...supply, state: 'DISMISSED', outcome: 'dismissed' })).toMatchObject({ title: "Lending couldn't be confirmed", amount: '', incoming: false })
    expect(opView({ ...withdrawal, state: 'DISMISSED', outcome: 'dismissed' })).toMatchObject({ title: "Taking out couldn't be confirmed", amount: '', incoming: false })
  })

  it('notes where the records show the money was sent, from the list as read after a launch', async () => {
    setup({ eth: 1e9, pol: 1e9, usdcEth: 1e6, usdcPol: 1e6 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    // Created four days before, so long gone from any preview's recent list.
    const old = new Date(Date.now() - 4 * 86400_000).toISOString()
    const am = { party: 'accountManager', account: 'multica.near', amount: '99095812' }
    const ver = { party: 'verifier', account: 'intents.near', amount: '2500000' }
    const served: LendingOp[] = [
      { ...supply, id: 'am', state: 'DELIVERY_UNRESOLVED', outcome: 'dismissed', createdAt: old, returnedTo: am },
      { ...supply, id: 'ver', state: 'DELIVERY_UNRESOLVED', outcome: 'dismissed', createdAt: old, returnedTo: ver },
      { ...supply, id: 'plain', state: 'DELIVERY_UNRESOLVED', outcome: 'dismissed', createdAt: old },
      { ...supply, id: 'active', state: 'DELIVERY_UNRESOLVED', outcome: 'active', createdAt: old, returnedTo: am },
      { ...withdrawal, id: 'w', state: 'DISMISSED', outcome: 'dismissed', createdAt: old }
    ]
    // A launch: nothing kept from before, the list read from the server.
    lending.reset()
    use(pair(summary([market('USDC', 1, 0, 1)])))
    vi.mocked(getJSON).mockImplementation(path => Promise.resolve(path === '/api/rhea/ops' ? { ok: true, ops: served } : { ok: false }))
    lending.loadOps()
    await vi.waitFor(() => expect(lending.ops).toHaveLength(5))
    const note = (id: string) => opView(lending.ops!.find(o => o.id === id)!).note
    expect(note('am')).toBe("Caribou's records show 99.09 USDC of it was sent back to multica.near, the lending service's account, which RHEA Finance runs. Caribou can't move money out of that account.")
    expect(note('ver')).toBe("Caribou's records show 2.50 USDC of it was sent back to intents.near, the swap service's account. The swap service may still return it to your wallet.")
    expect(note('plain')).toBe('')
    // Whenever the server stamps it, active or dismissed, the row says it.
    expect(note('active')).toBe(note('am'))
    expect(note('w')).toBe('')
  })

  it('reads an active supply the records show was sent back as being checked on, never as on its way', () => {
    // The start date in the machine's time zone, as the row gives it.
    const day = (at: string) => new Date(at).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
    setup({ eth: 1e9, pol: 1e9, usdcEth: 1e6, usdcPol: 1e6 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    const returnedTo = { party: 'accountManager', account: 'multica.near', amount: '99095812' }
    const active = { ...supply, state: 'DELIVERY_UNRESOLVED', outcome: 'active' }
    const checking = opView({ ...active, returnedTo })
    expect(checking).toMatchObject({ title: 'Checking on this transfer', outcome: 'active', amount: '2,500 USDC', usd: '$2,500.00' })
    expect(checking.sub).toBe(`From Ethereum · ${day(supply.createdAt)}`)
    // Without it, as before.
    expect(opView(active)).toMatchObject({ title: 'Putting money to work', sub: 'From Ethereum · On its way', note: '' })
    // Dismissed, unchanged.
    expect(opView({ ...supply, state: 'DELIVERY_UNRESOLVED', outcome: 'dismissed', returnedTo }))
      .toMatchObject({ title: "Lending couldn't be confirmed", sub: `From Ethereum · ${day(supply.createdAt)}` })
  })
})

describe('requests', () => {
  const paths = () => vi.mocked(getJSON).mock.calls.map(c => c[0] as string)

  it('a wallet that never used lending asks nothing of lending at startup or on notes', async () => {
    setup({ usdcEth: 1e6 })
    vi.mocked(getJSON).mockResolvedValue({ ok: true, user: app.user, inited: true, lang: app.lang, langs: [] })
    await app.fetchAppState()
    app.notify({ type: 'balance', assetID: usdcEthID, balance: bal(2e6) } as unknown as CoreNote)
    app.notify({ type: 'walletstate', wallet: app.user!.assets[usdcEthID].wallet } as unknown as CoreNote)
    app.portfolioTotals()
    await Promise.resolve()
    expect(paths().filter(p => p.startsWith('/api/rhea'))).toEqual([])
  })

  it('a wallet in use reads a new pair on a balance note', async () => {
    setup({ usdcEth: 1e6 })
    const user = { ...app.user!, lending: pair(summary([market('USDC', 1, 0, 1)])) }
    vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/user'
      ? { ok: true, user, inited: true, lang: app.lang, langs: [] }
      : { ok: true, portfolio: pair(summary([market('USDC', 2, 0, 2)], {}, 2)) })
    await app.fetchAppState()
    expect(lending.inUse).toBe(true)
    app.notify({ type: 'balance', assetID: usdcEthID, balance: bal(2e6) } as unknown as CoreNote)
    await vi.waitFor(() => expect(lending.pair?.lending?.revision).toBe(2))
    expect(paths().filter(p => p.startsWith('/api/rhea'))).toEqual(['/api/rhea/portfolio'])
  })

  it('a lock and an unlock with money lent work totals out once the user is in place', async () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    const state = (lent: number, revision: number) => ({
      ok: true, inited: true, lang: app.lang, langs: [], user: { ...app.user!, lending: pair(summary([market('USDC', lent, 0, lent)], {}, revision)) }
    })
    let answer: unknown = state(500, 1)
    vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/user' ? answer : { ok: true, ops: [] })
    await app.fetchAppState()
    expect(lending.lastComplete?.usd).toBeCloseTo(4500, 6)
    const unlocked = state(600, 2)
    // Locking: the session ended, so lending is forgotten. The coins stay.
    answer = { ok: true, inited: true, lang: app.lang, langs: [] }
    await app.fetchAppState()
    expect(app.user).toBeFalsy()
    expect(lending.inUse).toBe(false)
    expect(lending.lastComplete).toBeNull()
    expect(app.tickerList.length).toBeGreaterThan(0)
    // Unlocking with money lent: the pair is published after the user and
    // the coins are in place, and the complete total is kept.
    answer = unlocked
    await app.fetchAppState()
    expect(app.user).toBeTruthy()
    expect(lending.state()).toBe('complete')
    expect(lending.lastComplete?.usd).toBeCloseTo(4600, 6)
    expect(lending.lastCoinTotals.USDC).toBeCloseTo(1600, 6)
    expect(app.portfolioTotals().rule.state).toBe('complete')
  })

  it('asks nothing more once a pair says lending is not used, until a lending note', async () => {
    setup({ usdcEth: 1e6 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    lending.loadOps()
    // A restore's lookup ended with no account.
    use(pair(null))
    expect(lending.inUse).toBe(false)
    vi.mocked(getJSON).mockClear()
    app.notify({ type: 'balance', assetID: usdcEthID, balance: bal(2e6) } as unknown as CoreNote)
    lending.resume()
    await lending.refresh()
    app.portfolioTotals()
    await Promise.resolve()
    expect(paths().filter(p => p.startsWith('/api/rhea'))).toEqual([])
    // A lending note brings it back into use: the pair and the operations
    // are read again.
    vi.mocked(getJSON).mockResolvedValue({ ok: true, ops: [], portfolio: pair(summary([market('USDC', 2, 0, 2)], {}, 2)) })
    app.notify({ type: 'rheasummary', revision: 2 } as unknown as CoreNote)
    await vi.waitFor(() => expect(lending.pair?.lending?.revision).toBe(2))
    expect(paths().filter(p => p.startsWith('/api/rhea')).sort()).toEqual(['/api/rhea/ops', '/api/rhea/portfolio'])
  })

  it('a lending note brings lending into use', async () => {
    setup({ usdcEth: 1e6 })
    vi.mocked(getJSON).mockResolvedValue({ ok: true, portfolio: pair(summary([market('USDC', 1, 0, 1)])) })
    app.notify({ type: 'rheasummary', revision: 1 } as unknown as CoreNote)
    await vi.waitFor(() => expect(lending.pair?.lending?.revision).toBe(1))
    expect(app.portfolioTotals().hasLending).toBe(true)
  })
})

describe('a restored wallet', () => {
  it('leaves out what a pending lookup may find, and keeps the total once it finds nothing', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    const full = app.portfolioTotals().total
    applyLookup()
    // While the lookup is pending, the wallets' sum is shown with a note
    // that lent money may be missing: it is not kept, and no shares are
    // given. Nothing reads as lent, and nothing as idle.
    expect(lending.state()).toBe('lookup')
    let t = app.portfolioTotals()
    expect(t.rule).toMatchObject({ state: 'partial', shares: false, store: false })
    expect(totalView(t)).toMatchObject({ usd: full, note: 'Still looking for lent money' })
    lending.lastComplete = null
    app.portfolioTotals()
    expect(lending.lastComplete).toBeNull()
    expect(app.portfolioShare(100, t)).toBeNull()
    expect(app.tickerMap.USDC.hasLending).toBe(false)
    expect(earnCard()).toBeNull()
    expect(idleCard(cashHolding())).toBeNull()
    // The lookup ends with no account: lending isn't used, and the total is
    // the ordinary one.
    applyNoLending()
    expect(lending.state()).toBe('none')
    expect(lending.inUse).toBe(false)
    t = app.portfolioTotals()
    expect(totalView(t)).toMatchObject({ usd: full, note: '' })
    expect(app.portfolioShare(100, t)).not.toBeNull()
    expect(earnCard()).toBeNull()
    // A later summary with money lent is counted as usual.
    use(pair(summary([market('USDC', 500, 0, 500)], {}, 3)))
    expect(app.portfolioTotals()).toMatchObject({ hasLending: true, total: full + 500, rule: { state: 'complete' } })
  })

  it('counts a summary as unfinished only when the server says so', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    // An account whose market was read with nothing in it, and a market of
    // the account never read that the server doesn't need: complete.
    use(pair(summary([market('USDC', 500, 0, 500), market('USDT', 0, 0, 0, { value: none, lent: none, unlent: none })], { incomplete: undefined })))
    expect(lending.state()).toBe('complete')
    expect(earnRows(cashHolding()).map(r => r.ticker)).toEqual(['USDC'])
  })
})

describe('the lent row', () => {
  it('shows interest as a gain, and "No price" plainly', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500)])))
    expect(earnRows(cashHolding())[0]).toMatchObject({ detail: '+$55.17 interest', detailGain: true })
    delete app.user!.fiatRates[usdcEthID]
    app.user!.tickerRates = { ...app.user!.tickerRates, USDC: 0 }
    expect(earnRows(cashHolding())[0]).toMatchObject({ detail: 'No price', detailGain: false })
  })
})

describe("a coin's kept total", () => {
  it('is kept lent or not, so a total from before a withdrawal never comes back', () => {
    setup({ eth: 1e9, usdcEth: 30e6 })
    use(pair(summary([market('USDC', 2500, 0, 2500)])))
    expect(lending.lastCoinTotals.USDC).toBeCloseTo(2530, 6)
    // Everything is taken out and sent elsewhere: 30 USDC is held, nothing
    // lent.
    use(pair(summary([market('USDC', 0, 0, 0)], {}, 2)))
    expect(app.tickerMap.USDC.hasLending).toBe(false)
    expect(lending.lastCoinTotals.USDC).toBeCloseTo(30, 6)
    // A later check shows the last complete total, the one after the
    // withdrawal.
    use(pair(summary([market('USDC', 100, 0, 0, { value: none, lent: amt(100, 'checking') })], { checking: true }, 3)))
    expect(app.tickerMap.USDC.rule).toMatchObject({ state: 'withheld', shown: 30 })
  })
})

describe('balances for spending and for totals', () => {
  it('spends from the live wallet and totals from the pair', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500)])))
    app.user!.assets[usdcEthID].wallet!.balance = bal(400e6)
    const v = app.tickerMap.USDC.variantLookup[usdcEthID]
    expect(v.bal.available).toBe(400e6)
    expect(v.pairBal.available).toBe(1000e6)
    expect(app.tickerMap.USDC.spendable).toBe(400)
    expect(app.tickerMap.USDC.avail).toBe(1000)
    // The Cash row adds up to the holding from the pair; whether it can be
    // sent reads the wallet.
    app.user!.assets[usdcEthID].wallet!.balance = bal(0)
    const row = cashHolding().rows.find(r => r.assetID === usdcEthID)
    expect(row).toMatchObject({ available: 1000, canSend: false })
  })
})

describe('a total that is not a complete sum', () => {
  it('is not kept and gives no shares when a held coin has no price', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    delete app.user!.fiatRates[ethID]
    app.user!.tickerRates = { ...app.user!.tickerRates, ETH: 0 }
    use(pair(summary([market('USDC', 500, 0, 500)])))
    const t = app.portfolioTotals()
    expect(t.rule).toMatchObject({ state: 'partial', shares: false, missing: ['Ethereum not counted: no price right now'] })
    expect(lending.lastComplete).toBeNull()
    expect(app.portfolioShare(100, t)).toBeNull()
  })

  it('is not kept when a wallet has no balance in the pair', () => {
    setup({ eth: 1e9, usdcEth: 1000e6, usdcPol: 5e6 })
    app.user!.assets[usdcPolID].wallet!.balance = undefined
    use(pair(summary([market('USDC', 500, 0, 500)])))
    const t = app.portfolioTotals()
    expect(t.rule).toMatchObject({ state: 'partial', shares: false })
    expect(lending.lastComplete).toBeNull()
    expect(lending.lastCoinTotals.USDC).toBeUndefined()
    const h = cashHolding()
    expect(h.rule.shares).toBe(false)
    expect(lending.lastCash).toBeNull()
    expect(cashSplit(h)).toBeNull()
  })

  it('keeps master\'s shares when lending was never used', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    delete app.user!.fiatRates[ethID]
    app.user!.tickerRates = { ...app.user!.tickerRates, ETH: 0 }
    const t = app.portfolioTotals()
    expect(t.rule.shares).toBe(true)
    expect(app.portfolioShare(100, t)).not.toBeNull()
  })
})

describe('the earning figures', () => {
  it('use the lent amount, never the value', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 20, 520)])))
    expect(earningUsd(app.portfolioTotals())).toBeCloseTo(500, 6)
    expect(earnCard()?.amount).toBe('$500.00')
  })

  it('name the money not lent beside the lent amount, so they add up to the total', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 20, 520)])))
    const totals = app.portfolioTotals()
    expect(notEarningUsd(totals)).toBeCloseTo(20, 6)
    expect(earnCard()).toMatchObject({ amount: '$500.00', unlent: '$20.00 not earning' })
    // Under a cent, the money not lent is a leftover: neither says it.
    use(pair(summary([market('USDC', 500, 0.004, 500.004)])))
    expect(notEarningUsd(app.portfolioTotals())).toBeNull()
    expect(earnCard()?.unlent).toBe('')
    // With nothing lent, the card's own figure is the money not lent, once.
    use(pair(summary([market('USDC', 0, 25, 25)])))
    expect(earnCard()).toMatchObject({ amount: '$25.00 not earning', unlent: '' })
    expect(notEarningUsd(app.portfolioTotals())).toBeCloseTo(25, 6)
  })

  it('test amounts lent under a cent in several coins together, and keep a known amount not lent when the lent one is unknown', () => {
    setup({ eth: 1e9, usdcEth: 1000e6, usdtEth: 1000e6 })
    // $0.006 lent in each coin is $0.012 lent in all: something is lent.
    use(pair(summary([market('USDC', 0.006, 10, 10.006), market('USDT', 0.006, 20, 20.006)])))
    expect(earnCard()).toMatchObject({ amount: '$0.01', unlent: '$30.00 not earning' })
    // Under a cent in all, nothing is lent.
    use(pair(summary([market('USDC', 0.004, 10, 10.004), market('USDT', 0.004, 20, 20.004)])))
    expect(earnCard()).toMatchObject({ amount: '$30.00 not earning', unlent: '' })
    // A lent amount that wasn't read leaves the money not lent named.
    use(pair(summary([market('USDC', 0, 20, 520, { lent: none })])))
    expect(earnCard()).toMatchObject({ amount: '—', unlent: '$20.00 not earning' })
  })

  it('count a known zero as $0 without a price, so it hides no other figure', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    // 1 ZEC lent and none not lent, with no ZEC price: the lent total is
    // unknown, and the USDC not lent is still named.
    const zec = (lent: number, unlent: number) => market('ZEC', lent, unlent, lent + unlent, { tokenID: 'zec.omft.near' })
    use(pair(summary([market('USDC', 20, 30, 50), zec(1, 0)])))
    expect(earnCard()).toMatchObject({ amount: '—', unlent: '$30.00 not earning' })
    // ZEC not lent that has no price leaves the money not lent unknown.
    use(pair(summary([market('USDC', 20, 30, 50), zec(1, 2)])))
    expect(earnCard()).toMatchObject({ amount: '—', unlent: '' })
    // An unread amount not lent stays unknown.
    use(pair(summary([market('USDC', 20, 30, 50), zec(1, 0)].map((m, i) => i === 1 ? { ...m, unlent: none } : m))))
    expect(earnCard()).toMatchObject({ amount: '—', unlent: '' })
    // Nothing lent in ZEC: the lent total is known.
    use(pair(summary([market('USDC', 20, 30, 50), zec(0, 0)])))
    expect(earnCard()).toMatchObject({ amount: '$20.00', unlent: '$30.00 not earning' })
  })

  it('show an unknown lent amount as unknown on the coin', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 0, 0, 500, { lent: none })])))
    expect(assetEarning(app.tickerMap.USDC)).toMatchObject({ coins: '—', usd: '' })
    expect(app.tickerMap.USDC.lent).toBeNull()
  })
})

describe('old figures', () => {
  it('counts lending in use without a pair as being checked', () => {
    setup({ eth: 1e9 })
    lending.inUse = true
    expect(lending.state()).toBe('checking')
    // No pair yet and no earlier total: the wallets, with a note.
    expect(app.portfolioTotals().rule).toMatchObject({ state: 'partial', shown: 3000, byLending: true })
  })

  it('shows no current rate the server marks unavailable', () => {
    setup({ eth: 1e9 })
    checkedRates()
    lending.rates![0].nowUnavailable = 'stale reading'
    expect(currentRate('USDC')).toBeNull()
  })

  it('drops the rates held when a read fails', async () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    checkedRates()
    expect(couldMakeMonthly(1000, 'USDC')).not.toBeNull()
    vi.mocked(getJSON).mockResolvedValue({ ok: false, msg: 'down' })
    await lending.fetchRates()
    expect(lending.rates).toBeNull()
    expect(couldMakeMonthly(1000, 'USDC')).toBeNull()
  })

  it('says when an old reading in a total was read', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    const time = new Date(Date.now() - 2 * 3600e3).toISOString()
    use(pair(summary([market('USDC', 500, 0, 500, { value: { ...amt(500, 'old'), time }, lent: { ...amt(500, 'old'), time } })])))
    expect(totalView(app.portfolioTotals()).note).toMatch(/^Lent money last read 2 h.* ago$/)
    expect(heroNote(cashHolding())).toMatch(/^Lent money last read 2 h.* ago$/)
    expect(earnCard()?.age).toMatch(/^Last read 2 h.* ago$/)
  })
})

describe('sessions and operations', () => {
  const op = (id: string, outcome = 'active'): LendingOp => ({
    id, kind: 'supply', state: 'DEPOSIT_SENT', outcome, tokenID: USDC_TOKEN, walletAssetID: usdcEthID, createdAt: '2026-12-16T10:00:00Z', leg: { depositAddress: '0x' + id }
  })

  it('reads the operations again on a note and applies the lists in request order', async () => {
    setup({ eth: 1e9 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    const answers: Array<(v: unknown) => void> = []
    vi.mocked(getJSON).mockImplementation(path => path === '/api/rhea/ops'
      ? new Promise(resolve => answers.push(resolve))
      : Promise.resolve({ ok: false }))
    lending.loadOps()
    // A note's operation is never merged: the list is read again.
    app.notify({ type: 'rheaop', op: op('noted', 'done') } as unknown as CoreNote)
    expect(answers).toHaveLength(2)
    answers[1]({ ok: true, ops: [op('a', 'done')] })
    await vi.waitFor(() => expect(lending.ops?.map(o => o.id)).toEqual(['a']))
    // The first request's answer arrives late: dropped.
    answers[0]({ ok: true, ops: [op('a')] })
    await Promise.resolve()
    await Promise.resolve()
    expect(lending.ops?.[0].outcome).toBe('done')
    // Resuming the app reads them again.
    document.dispatchEvent(new Event('visibilitychange'))
    lending.resume()
    expect(answers.length).toBeGreaterThan(2)
  })

  it('loads them for a view open before lending was used, with the first note, and again after a failed load', async () => {
    setup({ eth: 1e9 })
    const paths = () => vi.mocked(getJSON).mock.calls.map(c => c[0] as string)
    vi.mocked(getJSON).mockClear()
    // Activity or Cash is open: nothing is read while lending isn't used.
    lending.loadOps()
    expect(paths()).toEqual([])
    let opsOK = false
    vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/rhea/ops'
      ? (opsOK ? { ok: true, ops: [op('a', 'done')] } : { ok: false })
      : { ok: true, portfolio: pair(summary([market('USDC', 1, 0, 1)])) })
    app.notify({ type: 'rheaop', op: op('a') } as unknown as CoreNote)
    await vi.waitFor(() => expect(paths()).toContain('/api/rhea/ops'))
    await Promise.resolve()
    expect(lending.ops).toBeNull()
    // The first read failed: the next note tries again.
    opsOK = true
    app.notify({ type: 'rheaop', op: op('a', 'done') } as unknown as CoreNote)
    await vi.waitFor(() => expect(lending.ops?.map(o => o.id)).toEqual(['a']))
  })

  it('loads them for a view open before lending was used, once the user state carries it', async () => {
    setup({ eth: 1e9 })
    vi.mocked(getJSON).mockResolvedValue({ ok: true, ops: [op('b', 'done')] })
    lending.loadOps()
    expect(vi.mocked(getJSON)).not.toHaveBeenCalledWith('/api/rhea/ops')
    use(pair(summary([market('USDC', 1, 0, 1)])))
    await vi.waitFor(() => expect(lending.ops?.map(o => o.id)).toEqual(['b']))
  })

  it('drops the answers to an earlier session\'s requests, and its Cash total', async () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([market('USDC', 500, 0, 500)])))
    cashHolding()
    expect(lending.lastCash).not.toBeNull()
    let answer: (v: unknown) => void = () => {}
    vi.mocked(getJSON).mockImplementation(() => new Promise(resolve => { answer = resolve }))
    const refreshing = lending.refresh()
    // The session ends: the user is gone before the store is reset.
    app.user = null
    lending.reset()
    expect(lending.lastCash).toBeNull()
    answer({ ok: true, portfolio: pair(summary([market('USDC', 9, 0, 9)], {}, 9)) })
    await refreshing
    expect(lending.pair).toBeNull()
    expect(lending.inUse).toBe(false)
  })

  it('drops an earlier session\'s operations and rates', async () => {
    setup({ eth: 1e9 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    const answers: Record<string, (v: unknown) => void> = {}
    vi.mocked(getJSON).mockImplementation(path => new Promise(resolve => { answers[path] = resolve }))
    lending.loadOps()
    const rates = lending.fetchRates()
    lending.reset()
    answers['/api/rhea/ops']({ ok: true, ops: [op('old', 'done')] })
    answers['/api/rhea/rates']({ ok: true, rates: { markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN }] } })
    await rates
    await Promise.resolve()
    expect(lending.ops).toBeNull()
    expect(lending.rates).toBeNull()
  })

  it('refuses a summary older than the last good one, also after an error', () => {
    setup({ eth: 1e9 })
    use(pair(summary([market('USDC', 10, 0, 10)], {}, 5)))
    use(pair(null, 'database closed'))
    expect(lending.accept(lending.issue(), pair(summary([market('USDC', 1, 0, 1)], {}, 4)))).toBe(false)
    expect(lending.state()).toBe('error')
  })
})

describe('sweeps', () => {
  it('lists a payout to a wallet as taking out, without interest, and not a move inside the account', () => {
    setup({ eth: 1e9, pol: 1e9, usdcEth: 1e6, usdcPol: 1e6 })
    use(pair(summary([market('USDC', 1, 0, 1)])))
    const payout: LendingOp = {
      id: 's1', kind: 'sweep', state: 'WITHDRAWN', outcome: 'done', tokenID: USDC_TOKEN, walletAssetID: usdcPolID,
      amount: '20000000', tokenDecimals: 6, walletAtoms: '19900000', interestToken: '1000000',
      createdAt: '2026-12-10T10:00:00Z', leg: { depositAddress: 'near-deposit', destTxIDs: ['0xsweep'] }
    }
    const inside: LendingOp = { id: 's2', kind: 'sweep', state: 'SUPPLIED', outcome: 'done', tokenID: USDC_TOKEN, walletAssetID: 0, createdAt: '2026-12-10T10:00:00Z' }
    expect(opView(payout)).toMatchObject({ title: 'Took out', amount: '+19.90 USDC', interest: '' })
    const ta = app.tickerMap.USDC
    const sources = new Map([['USDC', { ta, txs: [], more: false }]])
    const ids = mergeFeed(sources, [], 'all', '', [payout, inside]).map(e => e.op?.id)
    expect(ids).toEqual(['s1'])
  })
})

describe('operation amounts', () => {
  const bnbID = 56
  const usdcBnbID = 56001

  // USDC on BNB Smart Chain has 18 decimals at the swap service and 6 in
  // the wallet; the server serves the wallet's atoms.
  function setupBnb () {
    app.user = makeUser([
      chain(ethID, 'eth', 'ETH', 'Ethereum', 1e9, 1e9),
      chain(bnbID, 'bnb', 'BNB', 'BNB Smart Chain', 1e9, 1e9),
      dollar(usdcBnbID, 'usdc.bnb', 'USDC', bnbID, 0)
    ], { [ethID]: 3000, [bnbID]: 600, [usdcBnbID]: 1 })
    app.prepareTickerAssets()
    use(pair(summary([market('USDC', 1, 0, 1)])))
  }

  it('reads amounts in the wallet asset, never at the swap service\'s scale', () => {
    setupBnb()
    const supply = {
      id: 'b1', kind: 'supply', state: 'SUPPLIED', outcome: 'done', tokenID: USDC_TOKEN, walletAssetID: usdcBnbID, tokenDecimals: 6,
      walletAtoms: '2500000000', createdAt: '2026-12-10T10:00:00Z', leg: { depositAddress: '0xb1', amountIn: '2500000000000000000000' }
    } as LendingOp
    expect(opView(supply)).toMatchObject({ amount: '2,500 USDC', usd: '$2,500.00' })
    // A payout in ETH, served in gwei.
    const toEth: LendingOp = {
      id: 'b2', kind: 'withdraw', state: 'WITHDRAWN', outcome: 'done', tokenID: USDC_TOKEN, walletAssetID: ethID, tokenDecimals: 6,
      amount: '1500000000', walletAtoms: '500000000', createdAt: '2026-12-10T10:00:00Z', leg: { depositAddress: 'near-b2' }
    }
    expect(opView(toEth)).toMatchObject({ amount: '+0.50 ETH', usd: '$1,500.00' })
    // Stored before the server kept decimals: no amount, never a guess.
    const old = { ...supply, walletAtoms: undefined, tokenDecimals: undefined }
    expect(opView(old)).toMatchObject({ amount: '', usd: '' })
    expect(opView({ ...toEth, walletAtoms: undefined, tokenDecimals: undefined, outcome: 'active' })).toMatchObject({ amount: '', usd: '' })
  })

  it('reads a supply on its way in the wallet asset', () => {
    setupBnb()
    use(pair(summary([market('USDC', 500, 0, 500, {
      transit: [
        { opID: 't1', kind: 'supply', assetID: usdcBnbID, amount: '100000000', unit: 'wallet', createdAt: '' },
        { opID: 't2', kind: 'supply', assetID: usdcBnbID, amount: '', unit: 'wallet', createdAt: '' }
      ]
    })], {}, 2)))
    const rows = earnRows(cashHolding())
    expect(rows.find(r => r.key === 'transit:t1')).toMatchObject({ main: '$100.00', detail: '100 USDC' })
    expect(rows.find(r => r.key === 'transit:t2')).toMatchObject({ main: '—' })
  })

  it('reads a withdrawal on its way in whole coins, whatever the market reading', () => {
    setupBnb()
    // The market was never read with decimals: the server converts with
    // the operation's own, and serves no amount without them.
    use(pair(summary([market('USDC', 500, 0, 500, {
      decimals: 0,
      transit: [
        { opID: 't1', kind: 'withdraw', assetID: usdcBnbID, amount: '100', unit: 'coins', createdAt: '' },
        { opID: 't2', kind: 'sweep', assetID: usdcBnbID, amount: '0.000001', unit: 'coins', createdAt: '' },
        { opID: 't3', kind: 'withdraw', assetID: usdcBnbID, amount: '', unit: 'coins', createdAt: '' }
      ]
    })], {}, 2)))
    const rows = earnRows(cashHolding())
    expect(rows.find(r => r.key === 'transit:t1')).toMatchObject({ main: '$100.00', detail: '100 USDC' })
    expect(rows.find(r => r.key === 'transit:t2')?.detail).toBe('0.000001 USDC')
    expect(rows.find(r => r.key === 'transit:t3')).toMatchObject({ main: '—' })
  })
})

describe('the interest so far', () => {
  // Codex's case: $100 lent in USDC with $5 of interest, and USDT taken
  // out in full with $25 recorded.
  const both = (usdt: Partial<LendingMarket> = {}) => use(pair(summary([
    market('USDC', 100, 0, 100, { interestAllPeriods: amt(5), interestThisPeriod: amt(5) }),
    market('USDT', 0, 0, 0, { interestAllPeriods: amt(25), interestThisPeriod: amt(0), interestInBalance: amt(0), ...usdt })
  ])))

  it('is the same on the Earn card, on Cash and on Earn, markets taken out included', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    both()
    expect(earnCard()?.interest).toBe('+$30.00')
    expect(cashSplit(cashHolding())?.interestSoFar).toBe('+$30.00 so far')
    expect(interestCounter(cashHolding(), Date.parse('2026-12-16T12:05:00Z')).base).toBeCloseTo(30, 6)
  })

  it('keeps the current period of the markets held for "since"', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    both()
    expect(cashSplit(cashHolding())?.interestSince).toBe('+$5.00 since September 17')
  })

  it('gives "so far" when the periods held began on different days', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([
      market('USDC', 100, 0, 100, { interestAllPeriods: amt(5), interestThisPeriod: amt(5) }),
      market('USDT', 50, 0, 50, { interestAllPeriods: amt(25), interestThisPeriod: amt(1), interestSince: '2026-11-02T10:00:00Z' })
    ])))
    expect(cashSplit(cashHolding())?.interestSince).toBe('+$30.00 so far')
  })

  it('gives no figure anywhere when one market\'s interest isn\'t known', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    both({ interestAllPeriods: none })
    expect(earnCard()?.interest).toBe('')
    expect(cashSplit(cashHolding())?.interestSoFar).toBe('')
    expect(interestCounter(cashHolding(), Date.parse('2026-12-16T12:05:00Z')).base).toBeNull()
  })

  it('is said to be on cash when the account holds a coin that isn\'t cash', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    use(pair(summary([
      market('USDC', 100, 0, 100, { interestAllPeriods: amt(5) }),
      market('NEAR', 12, 0, 12, { tokenID: 'wrap.near', fiatTicker: 'NEAR', interestAllPeriods: amt(3) })
    ])))
    // NEAR's interest isn't counted, priced or not.
    expect(earnCard()).toMatchObject({ interest: '+$5.00', interestLabel: 'interest on cash' })
    app.user.tickerRates = { ...app.user.tickerRates, NEAR: 2 }
    expect(earnCard()?.interest).toBe('+$5.00')
  })
})

describe('the Earn card with nothing lent', () => {
  it('gives no rate and says what isn\'t earning', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    checkedRates()
    use(pair(summary([market('USDC', 0, 25, 25, { interestAllPeriods: amt(0.5) })])))
    expect(earnCard()).toMatchObject({ amount: '$25.00 not earning', rate: '', interest: '+$0.50' })
  })

  it('gives no figure with only money on its way', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    checkedRates()
    use(pair(summary([market('USDC', 0, 0, 0, {
      transit: [{ opID: 'op1', kind: 'supply', assetID: usdcEthID, amount: '25000000', unit: 'wallet', createdAt: '2026-12-16T11:55:00Z' }]
    })])))
    expect(earnCard()).toBeNull()
  })

  it('treats a leftover below a cent as nothing lent', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    checkedRates()
    use(pair(summary([market('USDC', 0.004, 0, 0.004)])))
    expect(earnCard()).toBeNull()
  })
})

describe('the Earn card without a dollar price', () => {
  // Nothing lent, 25 USDC not lent, a public rate and no price for USDC.
  it('gives no figure and no rate for money not lent', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    checkedRates()
    app.user.tickerRates = { ...app.user.tickerRates, USDC: 0 }
    for (const id of [usdcEthID, usdcPolID]) delete app.user.fiatRates[id]
    use(pair(summary([market('USDC', 0, 25, 25)])))
    expect(earnCard()).toBeNull()
  })

  it('gives no rate beside a lent amount it can\'t price', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    checkedRates()
    app.user.tickerRates = { ...app.user.tickerRates, USDC: 0 }
    for (const id of [usdcEthID, usdcPolID]) delete app.user.fiatRates[id]
    use(pair(summary([market('USDC', 100, 0, 100)])))
    expect(earnCard()).toMatchObject({ amount: '—', rate: '' })
  })
})

describe('a leftover on Cash', () => {
  // leftover leaves 0.004 USDC lent after everything was taken out, with
  // 1,000 USDC ready on Ethereum.
  function leftover (over: Partial<LendingMarket> = {}) {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    checkedRates()
    use(pair(summary([market('USDC', 0.004, 0, 0.004, over)])))
  }

  it('reads a leftover only as nothing lent', () => {
    leftover()
    const h = cashHolding()
    expect(nothingLent(h)).toBe(true)
    // The hero is the idle card: no split, so no "since" line and no "See
    // what it's making".
    expect(cashSplit(h)).toBeNull()
    expect(idleCard(h)).not.toBeNull()
    // No "Lent out" row, and the wallet row reads as idle.
    expect(earnRows(h)).toEqual([])
    expect(rowState(h.rows[0], h)).toBe('Idle')
    // The Portfolio card and figures say nothing lent either.
    expect(cashCard().names).toBe('USDC')
    expect(earnCard()).toBeNull()
    expect(earningUsd(app.portfolioTotals())).toBeNull()
    expect(assetEarning(app.tickerMap.USDC)).toBeNull()
    // The totals still count it.
    expect(h.usd).toBeCloseTo(1000.004, 6)
    expect(app.portfolioTotals().total).toBeCloseTo(1000.004 + 3000, 6)
  })

  it('reads a cent or more as lent', () => {
    setup({ eth: 1e9, usdcEth: 1000e6 })
    checkedRates()
    use(pair(summary([market('USDC', 0.02, 0, 0.02)])))
    const h = cashHolding()
    expect(nothingLent(h)).toBe(false)
    expect(cashSplit(h)).not.toBeNull()
    expect(idleCard(h)).toBeNull()
    expect(earnRows(h).map(r => r.key)).toEqual(['lent:USDC'])
    expect(earningUsd(app.portfolioTotals())).toBeCloseTo(0.02, 6)
  })

  it('reads a leftover with money on its way as lent', () => {
    leftover({ transit: [{ opID: 'op1', kind: 'supply', assetID: usdcEthID, amount: '100000000', unit: 'wallet', createdAt: '' }] })
    const h = cashHolding()
    expect(nothingLent(h)).toBe(false)
    expect(earnRows(h).map(r => r.key)).toEqual(['lent:USDC', 'transit:op1'])
  })

  it('reads a leftover with an operation under way as lent', async () => {
    leftover()
    const op = {
      id: 'w1', kind: 'withdraw', state: 'SUBMITTED', outcome: 'active', tokenID: USDC_TOKEN, walletAssetID: usdcEthID,
      tokenDecimals: 6, amount: '100000000', createdAt: '2026-12-16T12:00:00Z'
    }
    vi.mocked(getJSON).mockImplementation(path => Promise.resolve(path === '/api/rhea/ops' ? { ok: true, ops: [op] } : { ok: false }))
    lending.loadOps()
    await vi.waitFor(() => expect(lending.ops).toHaveLength(1))
    const h = cashHolding()
    expect(nothingLent(h)).toBe(false)
    expect(cashSplit(h)).not.toBeNull()
    expect(earnRows(h)).toHaveLength(1)
  })
})
