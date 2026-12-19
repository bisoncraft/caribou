import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import app from './application'
import { loadLocale } from './intl'
import { SupportedAsset } from './registry'
import { getJSON } from './http'
import { LendingMarket, LendingOp, POOLS_KEEP_MS, lending } from './lending'
import { cashHolding, recordedInterest } from './cash'
import {
  OLD_MS, SLOW_MS, chartScale, counterDigits, counterNote, counterValue, earnCoins, earnHeld, earnMarketRows, foundChecks, heldIdle,
  earningSince, heldNotices, interestCounter, interestTitle, lentFigure, makingLine, offerRows, rateChartNote, risks, startHero,
  earnedSoFar, startNotices, startProjection
} from './earnPage'
import {
  TEST_MCA, applyLending, applyLookup, applyNoLending, lendingAmount, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet,
  makeWalletDefinition, resetApp
} from './testUtils'

// replies maps a request path to the answer the mocked server gives.
let replies: Record<string, unknown> = {}

vi.mock('./http', () => ({
  postJSON: vi.fn(async () => ({ ok: true })),
  getJSON: vi.fn(async (path: string) => replies[path] ?? { ok: false, msg: 'not served' })
}))

const USDC_TOKEN = '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1'
const USDT_TOKEN = 'usdt.tether-token.near'
const ethID = 60
const usdcEthID = 60001
const usdtEthID = 60002
const T0 = '2026-12-16T12:00:00Z'
const NOW = Date.parse(T0)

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

// The wallet holds 2,400 USDC and 600 USDT, all priced at $1.
function setup () {
  app.user = makeUser([
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
    dollar(usdcEthID, 'usdc.eth', 'USDC', 2400e6),
    dollar(usdtEthID, 'usdt.eth', 'USDT', 600e6)
  ], { [ethID]: 3000, [usdcEthID]: 1, [usdtEthID]: 1 })
  app.prepareTickerAssets()
}

const window30 = (rate: number, checked = true) => ({ start: '2026-11-16T12:00:00Z', end: T0, rate, per1000: rate * 1000 / 12, checked })

// RATES serve USDC at 9.45% now and 8.89% over 30 days, with three months
// of this year from 1.61% to 9.99%, and USDT at 3.19% now, about half its
// 30-day 6.76%.
const USDT_RATES = { symbol: 'USDT', tokenID: USDT_TOKEN, now: { rate: 0.0319, time: T0 }, last30Days: window30(0.0676) }
const RATES = {
  ok: true,
  rates: {
    markets: [USDT_RATES, {
      symbol: 'USDC',
      tokenID: USDC_TOKEN,
      now: { rate: 0.0945, time: T0 },
      last30Days: window30(0.0889),
      months: [
        { month: '2026-04', growth: { rate: 0.0161 } },
        { month: '2026-10', growth: { rate: 0.0999 } },
        { month: '2026-12', partial: true, growth: { rate: 0.0879 } }
      ]
    }]
  }
}
const ratesWith = (markets: unknown[]) => ({ ok: true, rates: { markets } })
const USDC_RATES = RATES.rates.markets[1]

const pool = (tokenID: string, symbol: string, free: number, over: Record<string, unknown> = {}) => ({
  symbol, tokenID, decimals: 6, availableLiquidity: String(Math.round(free * 1e6)), canDeposit: true, canWithdraw: true, ...over
})

function pools (usdc: Record<string, unknown> = {}, mode = 'Running', usdcFree = 1_183_400, usdt: Record<string, unknown> = {}, usdtFree = 532_900) {
  return { ok: true, markets: { contractMode: mode, markets: [pool(USDC_TOKEN, 'USDC', usdcFree, usdc), pool(USDT_TOKEN, 'USDT', usdtFree, usdt)] } }
}

const lent = () => applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
const OPEN = { ok: true, account: { admission: { open: true, reasons: [], codes: [] } } }
const closed = (...codes: string[]) => ({ ok: true, account: { admission: { open: false, reasons: codes.map(c => `technical ${c}`), codes } } })

async function load () {
  await lending.fetchRates()
  await lending.fetchPools()
  await lending.fetchAccount()
}

const accountReads = () => vi.mocked(getJSON).mock.calls.filter(c => c[0] === '/api/rhea/account').length
const keys = (ns: { key: string }[]) => ns.map(n => n.key.split(':')[0])

beforeAll(async () => {
  await loadLocale('en-US', 'earn-page-test', true)
})

beforeEach(() => {
  vi.mocked(getJSON).mockClear()
  replies = { '/api/rhea/rates': RATES, '/api/rhea/markets': pools(), '/api/rhea/account': OPEN }
  resetApp()
  setup()
})

describe('the first-time page', () => {
  it('reads no lending account', async () => {
    applyNoLending()
    await load()
    expect(accountReads()).toBe(0)
    expect(lending.admission).toBeNull()
    expect(earnHeld(cashHolding())).toBe(false)
  })

  it('offers all the idle cash, and projects it at the 30-day average', async () => {
    applyNoLending()
    await load()
    const hero = startHero(cashHolding())
    expect(hero.idle).toBe(3000)
    expect(hero.amount).toBe(3000)
    const p = startProjection(1000, 'USDC')!
    expect(p.avg).toBe('8.8%')
    // 30 days at 8.89% a year make $7.02; today's 9.45% would make $7.44.
    expect(p.month).toBe('$7.02')
    // "Could make about" under a cent a month says nothing: no projection.
    expect(startProjection(0.5, 'USDC')).toBeNull()
  })

  it('says what was earned here once everything was taken out', async () => {
    // A leftover of one atom, with $12.34 of interest recorded.
    applyLending([makeMarket('USDC', 0.000001, 0, 0.000001, {
      interestAllPeriods: { amount: '12340000', time: '2026-12-16T12:00:00Z', status: 'current' }
    })])
    await load()
    expect(earnHeld(cashHolding())).toBe(false)
    expect(earnedSoFar()).toBe("You've earned $12.34 in interest here so far.")
    // Under a cent, nothing is said.
    applyLending([makeMarket('USDC', 0.000001, 0, 0.000001, {
      interestAllPeriods: { amount: '4000', time: '2026-12-16T12:00:00Z', status: 'current' }
    })])
    await load()
    expect(earnedSoFar()).toBe('')
    applyNoLending()
    await load()
    expect(earnedSoFar()).toBe('')
  })

  it('has no projection without a measured 30-day rate', async () => {
    replies['/api/rhea/rates'] = ratesWith([{ ...USDC_RATES, last30Days: window30(0.0889, false) }])
    applyNoLending()
    await load()
    expect(startProjection(1000, 'USDC')).toBeNull()
  })

  it('says when rates fail, without a word on a balance', async () => {
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    applyNoLending()
    await load()
    const ns = startNotices()
    expect(keys(ns)).toEqual(['rates'])
    expect(ns[0].text).toBe('')
  })
})

describe('the page with money lent', () => {
  it('reads the lending account', async () => {
    lent()
    await load()
    expect(accountReads()).toBe(1)
    expect(earnHeld(cashHolding())).toBe(true)
  })

  it('has nothing to say when all is well', async () => {
    lent()
    await load()
    expect(heldNotices(cashHolding(), NOW)).toEqual([])
  })

  it('runs the counter at today\'s rate, labeled as an estimate', async () => {
    lent()
    await load()
    const c = interestCounter(cashHolding(), NOW)
    expect(c.base).toBeCloseTo(55.17, 6)
    expect(c.parts).not.toBeNull()
    // 2,549.52 at 9.45% a year makes about $0.63 a day; at the 30-day
    // 8.89% it would be $0.60.
    expect(c.parts![0].perMs * 86_400_000).toBeCloseTo(2549.52 * Math.expm1(Math.log1p(0.0945) / 365), 9)
    expect(counterNote(c)).toBe("An estimate between readings, at today's rate.")
    expect(makingLine(cashHolding(), NOW)).toEqual({ line: 'Making about $0.63 a day, $18 a month', note: "at today's rate" })
  })

  it('marks the figures busy while a transfer is put in order, and only then', async () => {
    const unread = { status: 'unknown' as const }
    // 'checking': the lent figure and the counter show it loading.
    applyLending([makeMarket('USDC', 2549.52, 0, null, { lent: lendingAmount(2549.52, 'checking'), interestAllPeriods: unread })], { checking: true })
    await load()
    let h = cashHolding()
    expect(lentFigure(h)).toMatchObject({ amount: '—', note: 'Being checked', busy: true })
    expect(interestCounter(h, NOW)).toMatchObject({ base: null, busy: true })
    // 'incomplete': still being checked, but not busy.
    applyLending([makeMarket('USDC', 2549.52, 0, null, { interestAllPeriods: unread })])
    await load()
    h = cashHolding()
    expect(h.lending?.state).toBe('incomplete')
    expect(lentFigure(h).busy).toBe(false)
    expect(interestCounter(h, NOW).busy).toBe(false)
    // The records can't be read: a warning, not busy.
    applyLending(null)
    await load()
    h = cashHolding()
    expect(lentFigure(h)).toMatchObject({ note: "Your lent money can't be read right now.", busy: false })
    // Read in full: no mark.
    lent()
    await load()
    expect(lentFigure(cashHolding()).busy).toBe(false)
  })

  it('marks the rate cells loading until the rates are read', async () => {
    lent()
    await lending.fetchAccount()
    expect(lending.ratesPending).toBe(true)
    let row = earnMarketRows(cashHolding(), earnCoins())[0]
    expect(row).toMatchObject({ now: '—', avg: '—', ratesPending: true })
    await load()
    row = earnMarketRows(cashHolding(), earnCoins())[0]
    expect(row.ratesPending).toBe(false)
    expect(row.now).not.toBe('—')
    // A failed read: the dash, not loading.
    lending.reset()
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    lent()
    await load()
    expect(earnMarketRows(cashHolding(), earnCoins())[0]).toMatchObject({ now: '—', ratesPending: false })
  })

  it('names the figures as cash when other coins are in the account, and leaves the cash one out with no cash held', async () => {
    lent()
    await load()
    expect(lentFigure(cashHolding()).label).toBe('Lent out, interest included')
    expect(interestTitle()).toBe('Interest so far')
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52), makeMarket('NEAR', 12, 0, 12, { fiatTicker: 'NEAR' })])
    await load()
    expect(lentFigure(cashHolding())).toMatchObject({ label: 'Cash lent out, interest included', shown: true })
    expect(interestTitle()).toBe('Interest so far on cash')
    applyLending([makeMarket('USDC', 0, 0, 0), makeMarket('NEAR', 12, 0, 12, { fiatTicker: 'NEAR' })])
    await load()
    expect(lentFigure(cashHolding()).shown).toBe(false)
  })

  it('shows amounts under a cent as less than $0.01, and no making line under a cent a month', async () => {
    // NEAR in the account keeps the USDC leftover from being the only
    // thing there, so its row is shown.
    applyLending([makeMarket('USDC', 0.004, 0, 0.004, {
      interestAllPeriods: { amount: '3000', time: '2026-12-16T12:00:00Z', status: 'current' }
    }), makeMarket('NEAR', 12, 0, 12, { fiatTicker: 'NEAR' })])
    await load()
    const h = cashHolding()
    expect(makingLine(h, NOW)).toBeNull()
    expect(lentFigure(h).amount).toBe('less than $0.01')
    const row = earnMarketRows(h, [])[0]
    expect(row.usd).toBe('less than $0.01')
    expect(row.interest).toBe('less than $0.01')
    // A cent a month or more keeps the line.
    applyLending([makeMarket('USDC', 1, 0, 1)])
    await load()
    expect(makingLine(cashHolding(), NOW)).toBeNull()
    applyLending([makeMarket('USDC', 5, 0, 5)])
    await load()
    // A day under a cent is left out of the line, not shown in fractions.
    expect(makingLine(cashHolding(), NOW)?.line).toMatch(/^Making about \$0\.0\d a month$/)
    applyLending([makeMarket('USDC', 1000, 0, 1000)])
    await load()
    expect(makingLine(cashHolding(), NOW)?.line).toMatch(/^Making about \$0\.\d\d a day, \$\d+(\.\d\d)? a month$/)
  })

  it('doesn\'t move back at the next reading when today\'s rate is half the 30-day one', async () => {
    // $1,000,000 of USDT, lent at 3.19% today against 6.76% over 30 days,
    // read ten minutes apart.
    const L = 1_000_000
    const T1 = Date.parse(T0) + 600_000
    const grown = L * Math.expm1(600_000 / (365 * 86_400_000) * Math.log1p(0.0319))
    const at = (n: number, time: number) => ({ amount: String(Math.round(n * 1e6)), time: new Date(time).toISOString(), status: 'current' as const })
    const market = (time: number, interest: number, value: number): LendingMarket => makeMarket('USDT', value, 0, value, {
      lent: at(value, time), value: at(value, time), interestAllPeriods: at(interest, time), interestThisPeriod: at(interest, time), interestInBalance: at(interest, time)
    })
    app.user!.assets[usdtEthID].wallet!.balance!.available = 0
    applyLending([market(Date.parse(T0), 100, L)])
    await load()
    const before = counterValue(interestCounter(cashHolding(), T1), T1)!
    applyLending([market(T1, 100 + grown, L + grown)])
    const after = counterValue(interestCounter(cashHolding(), T1), T1)!
    expect(Math.abs(after - before)).toBeLessThan(0.01)
    // At the 30-day rate the counter would have run about twice as fast.
    expect(grown).toBeGreaterThan(0.5)
  })

  it('stops the counter and the making line without a rate today', async () => {
    replies['/api/rhea/rates'] = ratesWith([USDT_RATES, { ...USDC_RATES, nowUnavailable: 'no final block' }])
    lent()
    await load()
    const h = cashHolding()
    expect(interestCounter(h, NOW).parts).toBeNull()
    expect(makingLine(h, NOW)).toBeNull()
  })

  it('stops the counter on an old reading', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, null, { lent: lendingAmount(2549.52, 'old'), value: lendingAmount(2549.52, 'old') })])
    await load()
    const c = interestCounter(cashHolding(), NOW)
    expect(c.parts).toBeNull()
    expect(counterNote(c)).toMatch(/^As of the last reading, .* ago\.$/)
  })

  it('keeps the lent money when rates fail', async () => {
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    lent()
    await load()
    const h = cashHolding()
    expect(lentFigure(h).amount).toBe('$2,549.52')
    const ns = heldNotices(h, NOW)
    expect(keys(ns)).toEqual(['rates'])
    expect(ns[0].text).toBe("This doesn't change your balance.")
    // Without a rate the counter stands still.
    expect(interestCounter(h, NOW).parts).toBeNull()
  })

  it('gives the last rate known when today\'s can\'t be read', async () => {
    replies['/api/rhea/rates'] = ratesWith([USDT_RATES, { ...USDC_RATES, nowUnavailable: 'no final block' }])
    lent()
    await load()
    const ns = heldNotices(cashHolding(), NOW)
    expect(keys(ns)).toEqual(['rates'])
    expect(ns[0].text).toMatch(/^This doesn't change your balance\. Last known: 9\.4%, .* ago\.$/)
  })
})

describe('the pool', () => {
  it('is paused when it lets no money out, and the counter stops', async () => {
    replies['/api/rhea/markets'] = pools({ canWithdraw: false, canDeposit: false })
    lent()
    await load()
    const h = cashHolding()
    const ns = heldNotices(h, NOW)
    expect(keys(ns)).toEqual(['paused'])
    expect(ns[0].title).toBe('Nobody can take USDC out right now')
    expect(ns[0].text).toBe("The lending pool isn't letting money out. Your $2,549.52 is still recorded as yours.")
    expect(interestCounter(h, NOW).parts).toBeNull()
    expect(makingLine(h, NOW)).toBeNull()
    expect(heldIdle(h)).toBeNull()
  })

  it('is never paused on a failed read or an unknown flag, and gives no estimate until read', async () => {
    replies['/api/rhea/markets'] = { ok: false, msg: 'no final block' }
    lent()
    await load()
    const h = cashHolding()
    expect(heldNotices(h, NOW)).toEqual([])
    // Before a first good read the plain figure shows.
    expect(interestCounter(h, NOW).parts).toBeNull()
    expect(interestCounter(h, NOW).base).toBeCloseTo(55.17, 6)
    expect(makingLine(h, NOW)).toBeNull()

    replies['/api/rhea/markets'] = pools({ unavailable: 'unreadable', canWithdraw: false })
    await lending.fetchPools()
    expect(heldNotices(cashHolding(), NOW)).toEqual([])
    expect(makingLine(cashHolding(), NOW)).toBeNull()
  })

  it('keeps a paused read through failed ones until it is old, then is unknown, and runs again when open', async () => {
    const read = async (reply: unknown) => {
      replies['/api/rhea/markets'] = reply
      await lending.fetchPools()
    }
    replies['/api/rhea/markets'] = pools({ canWithdraw: false, canDeposit: false })
    lent()
    await load()
    const at = lending.poolsAt!
    const state = () => {
      const h = cashHolding()
      return { paused: keys(heldNotices(h, NOW)).includes('paused'), runs: interestCounter(h, NOW).parts !== null, making: makingLine(h, NOW) !== null }
    }
    expect(state()).toEqual({ paused: true, runs: false, making: false })
    await read({ ok: false, msg: 'no final block' })
    expect(lending.poolsAt).toBe(at)
    lending.expirePools(at + POOLS_KEEP_MS)
    expect(state()).toEqual({ paused: true, runs: false, making: false })
    lending.expirePools(at + POOLS_KEEP_MS + 1)
    expect(lending.pools).toBeNull()
    // Unknown: never called paused, and no estimate.
    expect(state()).toEqual({ paused: false, runs: false, making: false })
    await read({ ok: false, msg: 'no final block' })
    expect(state()).toEqual({ paused: false, runs: false, making: false })
    await read(pools())
    expect(state()).toEqual({ paused: false, runs: true, making: true })
  })

  it('takes no new money while it still lets money out, and isn\'t called paused', async () => {
    replies['/api/rhea/markets'] = pools({}, 'Maintenance')
    lent()
    await load()
    const ns = heldNotices(cashHolding(), NOW)
    expect(keys(ns)).toEqual(['closed'])
    expect(ns[0].title).toBe('No new money can be lent right now')
    expect(ns[0].text).toBe("The lending pool isn't taking new money. Taking money out isn't affected.")
    expect(ns[0].title + ns[0].text).not.toMatch(/paused/i)
    expect(keys(startNotices())).toEqual(['closed'])
    expect(heldIdle(cashHolding())).toBeNull()
  })

  it('never says taking money out is unaffected while a dollar pool lets none out', async () => {
    replies['/api/rhea/markets'] = pools({ canWithdraw: false }, 'Maintenance')
    lent()
    await load()
    const ns = heldNotices(cashHolding(), NOW)
    expect(keys(ns)).toEqual(['paused', 'closed'])
    expect(ns[1].text).toBe("The lending pool isn't taking new money.")

    // Nor when a dollar pool couldn't be read.
    replies['/api/rhea/markets'] = pools({ unavailable: 'unreadable' }, 'Maintenance')
    await lending.fetchPools()
    expect(heldNotices(cashHolding(), NOW).find(n => n.key === 'closed')!.text).toBe("The lending pool isn't taking new money.")
  })

  it('offers the idle money while the pool takes new money and lets it out', async () => {
    lent()
    await load()
    expect(heldIdle(cashHolding())).not.toBeNull()
  })

  it('says only part is free when less than the money lent is', async () => {
    replies['/api/rhea/markets'] = pools({}, 'Running', 1180)
    lent()
    await load()
    const ns = heldNotices(cashHolding(), NOW)
    expect(keys(ns)).toEqual(['partial'])
    expect(ns[0].title).toBe('Only about $1,180.00 in USDC is free in the pool right now')
    expect(ns[0].text).toBe('The rest of the pool is lent out. More frees up as borrowers pay back. Until then your money keeps earning, and usually at a higher rate.')
  })

  it('says less than a cent is free without "about"', async () => {
    replies['/api/rhea/markets'] = pools({}, 'Running', 0.004)
    lent()
    await load()
    const ns = heldNotices(cashHolding(), NOW)
    expect(ns[0].title).toBe('Less than $0.01 in USDC is free in the pool right now')
  })

  it('says none is free in the pool when nothing is free', async () => {
    replies['/api/rhea/markets'] = pools({}, 'Running', 0)
    lent()
    await load()
    const ns = heldNotices(cashHolding(), NOW)
    expect(keys(ns)).toEqual(['partial'])
    expect(ns[0].title).toBe('No USDC is free in the pool right now')
    expect(ns[0].text).toBe('All of the pool is lent out. More frees up as borrowers pay back. Until then your money keeps earning, and usually at a higher rate.')
    expect(ns[0].title).not.toContain('$0.00')
  })
})

describe('money in the lending account', () => {
  it('that arrived but isn\'t lent is named, and the figure says so', async () => {
    applyLending([makeMarket('USDC', 2549.52, 20, 2569.52)])
    await load()
    const h = cashHolding()
    const ns = heldNotices(h, NOW)
    expect(keys(ns)).toEqual(['unlent'])
    expect(ns[0].title).toBe("$20.00 arrived but didn't start earning")
    expect(lentFigure(h).label).toBe('In Earn, interest included')
    // The money earning is only what is lent.
    const row = earnMarketRows(h, [])[0]
    expect(row.usd).toBe('$2,549.52')
    expect(row.coins).toBe('2,549.52 USDC')
  })
})

describe('a restored account', () => {
  const found = () => applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { found: true, interestSince: T0, started: T0 })])
  const CARD = "It's tied to your recovery phrase. Caribou checks its earlier activity before money can be taken out, which takes about twelve minutes after a restore. Interest from before December 16 can't be shown."

  it('shows the card while the checks are under way, never with the raw reasons', async () => {
    replies['/api/rhea/account'] = closed('window', 'gap')
    found()
    await load()
    const n = foundChecks(cashHolding())!
    expect(n.title).toBe('Found $2,549.52 earning interest')
    expect(n.text).toBe(CARD)
    expect(n.text).not.toContain('technical')
  })

  it('has no card before the first answer', async () => {
    found()
    expect(foundChecks(cashHolding())).toBeNull()
    replies['/api/rhea/account'] = { ok: false, msg: 'down' }
    await load()
    expect(foundChecks(cashHolding())).toBeNull()
  })

  it('keeps what the last answer said when a read fails', async () => {
    replies['/api/rhea/account'] = closed('window', 'gap')
    found()
    await load()
    replies['/api/rhea/account'] = { ok: false, msg: 'down' }
    await lending.fetchAccount()
    expect(foundChecks(cashHolding())!.text).toBe(CARD)

    replies['/api/rhea/account'] = OPEN
    await lending.fetchAccount()
    replies['/api/rhea/account'] = { ok: false, msg: 'down' }
    await lending.fetchAccount()
    expect(foundChecks(cashHolding())).toBeNull()
  })

  it('doesn\'t come back after the checks, when a withdrawal closes the gate', async () => {
    replies['/api/rhea/account'] = closed('window', 'gap')
    found()
    await load()
    expect(foundChecks(cashHolding())).not.toBeNull()
    replies['/api/rhea/account'] = OPEN
    await lending.fetchAccount()
    expect(foundChecks(cashHolding())).toBeNull()
    // A withdrawal: pending until it is admitted, then verifying its nonce.
    for (const codes of [['pending'], ['verifying'], ['pending', 'verifying'], ['clock']]) {
      replies['/api/rhea/account'] = closed(...codes)
      await lending.fetchAccount()
      expect(foundChecks(cashHolding())).toBeNull()
    }
  })

  it('has no card unless found', async () => {
    replies['/api/rhea/account'] = closed('window', 'gap')
    lent()
    await load()
    expect(foundChecks(cashHolding())).toBeNull()
  })

  // unread is an account whose amounts have never been read: every value
  // unknown, as before the first reading.
  const unknown = { status: 'unknown' as const }
  const unread = () => applyLending(['USDC', 'USDT'].map(tk => makeMarket(tk, 0, 0, null, {
    lent: unknown, unlent: unknown, value: unknown, interestAllPeriods: unknown, interestThisPeriod: unknown, interestInBalance: unknown, interestSince: undefined, started: undefined
  })))
  const serveOps = async (ops: LendingOp[]) => {
    replies['/api/rhea/ops'] = { ok: true, ops }
    lending.loadOps()
    await vi.waitFor(() => expect(lending.ops).not.toBeNull())
  }

  it('names an account found with nothing read yet during the window, never one this wallet opened', async () => {
    replies['/api/rhea/account'] = closed('window', 'gap')
    unread()
    await load()
    // Until the operations are read, nothing says whether it was opened here.
    expect(foundChecks(cashHolding())).toBeNull()
    await serveOps([])
    const n = foundChecks(cashHolding())!
    expect(n.title).toBe('Found your lending account')
    expect(n.text).toBe("It's tied to your recovery phrase. Caribou checks its earlier activity before money can be taken out, which takes about twelve minutes after a restore.")
  })

  it('has no found card for an account this wallet opened', async () => {
    replies['/api/rhea/account'] = closed('window')
    unread()
    await load()
    await serveOps([{
      id: 's1', kind: 'supply', state: 'SUPPLIED', outcome: 'done', tokenID: USDC_TOKEN, walletAssetID: usdcEthID,
      amount: '100000000', tokenDecimals: 6, createdAt: new Date(NOW - 60_000).toISOString()
    }])
    expect(foundChecks(cashHolding())).toBeNull()
  })

  it('says, after the window, that earlier activity it cannot confirm holds take-outs until nothing has changed for about twelve minutes', async () => {
    replies['/api/rhea/account'] = closed('gap')
    unread()
    await load()
    const n = foundChecks(cashHolding())!
    expect(n.key).toBe('gap')
    expect(n.title).toBe('Checking earlier activity')
    expect(n.text).toBe("Caribou found earlier activity on this lending account that it can't confirm, possibly from another device using your recovery phrase. Money can be taken out once nothing has changed for about twelve minutes. Your balance is shown as usual.")
    expect(keys(heldNotices(cashHolding(), NOW))).toContain('gap')
    // Nothing read yet: what is lent keeps its place, as being checked.
    expect(lentFigure(cashHolding())).toMatchObject({ amount: '—', note: 'Being checked' })
    // The same with found money, and without any record of the operations,
    // whose amount shows.
    found()
    expect(foundChecks(cashHolding())!.key).toBe('gap')
    expect(lentFigure(cashHolding()).amount).toMatch(/^\$\d/)
  })
})

describe('operations', () => {
  const op = (over: Partial<LendingOp>): LendingOp => ({
    id: 'op1', kind: 'withdraw', state: 'SIGNED', outcome: 'active', tokenID: USDC_TOKEN, walletAssetID: usdcEthID,
    amount: '100000000', tokenDecimals: 6, createdAt: new Date(NOW - 60_000).toISOString(), ...over
  })

  async function withOps (ops: LendingOp[]) {
    replies['/api/rhea/ops'] = { ok: true, ops }
    lent()
    await load()
    lending.loadOps()
    await vi.waitFor(() => expect(lending.ops).not.toBeNull())
  }

  it('says a take-out without an answer is being checked', async () => {
    await withOps([op({ state: 'SUBMIT_UNKNOWN' })])
    const ns = heldNotices(cashHolding(), NOW)
    expect(keys(ns)).toEqual(['noword'])
    expect(ns[0].title).toBe('Checking on your $100.00')
    expect(ns[0].text).toContain("Please don't send it again.")
  })

  const DAYS4 = new Date(NOW - 4 * 86_400_000).toISOString()

  it('offers to stop checking on an operation the server would dismiss, first and at once', async () => {
    await withOps([
      op({ id: 's1', kind: 'supply', state: 'DELIVERY_UNRESOLVED', canDismiss: true, walletAtoms: '500000000', createdAt: DAYS4 }),
      // Under SLOW_MS: no slow notice would show yet, this one does.
      op({ id: 's2', kind: 'sweep', state: 'EXECUTED', canDismiss: true, leg: undefined })
    ])
    const ns = heldNotices(cashHolding(), NOW)
    expect(ns.map(n => n.key)).toEqual(['stop:s1', 'stop:s2'])
    expect(ns[0]).toMatchObject({ kind: 'warn', title: "Caribou can't tell how this ended" })
    expect(ns[0].text).toMatch(/^Lending \$500\.00 started .+ ago, and Caribou still can't tell where the money ended up\. Check your balances in Earn and in your wallet\.$/)
    expect(ns[0].actions).toEqual([{ kind: 'stop', label: 'Stop checking on it', tokenID: USDC_TOKEN, ticker: 'USDC', opID: 's1' }])
    expect(ns[1].text).toMatch(/^Lending \$100\.00 that wasn't earning started .+ ago, and Caribou still/)
  })

  it('names each kind as its recent line does', async () => {
    await withOps([
      op({ id: 'w', state: 'REFUNDED', canDismiss: true }),
      op({ id: 'o', kind: 'sweep', state: 'REFUNDED', canDismiss: true, leg: { depositAddress: '0xdep' } })
    ])
    const ns = heldNotices(cashHolding(), NOW)
    expect(ns[0].text).toMatch(/^Taking out \$100\.00 started /)
    expect(ns[1].text).toMatch(/^Sending \$100\.00 that wasn't earning started /)
  })

  it('says where the records show the money was sent, in place of not knowing', async () => {
    const supply = (id: string, returnedTo?: LendingOp['returnedTo']) =>
      op({ id, kind: 'supply', state: 'DELIVERY_UNRESOLVED', canDismiss: true, walletAtoms: '500000000', createdAt: DAYS4, returnedTo })
    await withOps([
      supply('am', { party: 'accountManager', account: 'multica.near', amount: '99095812' }),
      supply('ver', { party: 'verifier', account: 'intents.near', amount: '2500000' }),
      supply('none')
    ])
    const ns = heldNotices(cashHolding(), NOW)
    expect(ns.map(n => n.key)).toEqual(['stop:am', 'stop:ver', 'stop:none'])
    expect(ns[0].text).toMatch(/^Lending \$500\.00 started .+ ago\. Caribou's records show 99\.09 USDC of it was sent back to multica\.near, the lending service's account, which RHEA Finance runs\. Caribou can't move money out of that account\. Check your balances in Earn and in your wallet\.$/)
    expect(ns[1].text).toMatch(/^Lending \$500\.00 started .+ ago\. Caribou's records show 2\.50 USDC of it was sent back to intents\.near, the swap service's account\. The swap service may still return it to your wallet\. Check your balances in Earn and in your wallet\.$/)
    expect(ns[1].text).not.toContain('RHEA')
    // No recorded return: today's text.
    expect(ns[2].text).toMatch(/and Caribou still can't tell where the money ended up\. Check your balances in Earn and in your wallet\.$/)
  })

  it('tells apart notices that read the same, by start time and then by reference', async () => {
    const at = (secs: number) => new Date(NOW - 4 * 86_400_000 - secs * 1000).toISOString()
    const supply = (id: string, createdAt: string, walletAtoms = '500000000') =>
      op({ id, kind: 'supply', state: 'DELIVERY_UNRESOLVED', canDismiss: true, walletAtoms, createdAt })
    await withOps([
      supply('aaaaaa11', at(0)),
      supply('bbbbbb22', at(56)),
      supply('cccccc33', at(56)),
      // Another amount reads differently: nothing added.
      supply('dddddd44', at(56), '700000000')
    ])
    const ns = heldNotices(cashHolding(), NOW)
    const stamp = (secs: number) => new Date(Date.parse(at(secs))).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'medium' })
    expect(ns[0].twin).toBe('time')
    expect(ns[0].text).toMatch(new RegExp(`Check your balances in Earn and in your wallet\\. Started ${stamp(0).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\.$`))
    expect(ns[1].twin).toBe('ref')
    expect(ns[1].text.endsWith(`Started ${stamp(56)}, reference bbbbbb.`)).toBe(true)
    expect(ns[2].text.endsWith(`Started ${stamp(56)}, reference cccccc.`)).toBe(true)
    expect(ns[3].twin).toBeUndefined()
    expect(ns[3].text).toMatch(/in your wallet\.$/)
  })

  it('says it can\'t tell whether a take-out or sweep went through, with no button', async () => {
    await withOps([
      op({ id: 'w', state: 'NONCE_CONSUMED_UNATTRIBUTED' }),
      op({ id: 'o', kind: 'sweep', state: 'NONCE_CONSUMED_UNATTRIBUTED', leg: { depositAddress: '0xdep' } }),
      op({ id: 'i', kind: 'sweep', state: 'NONCE_CONSUMED_UNATTRIBUTED', leg: undefined })
    ])
    const ns = heldNotices(cashHolding(), NOW)
    expect(ns.map(n => n.key)).toEqual(['unattributed:w', 'unattributed:o', 'unattributed:i'])
    for (const n of ns) {
      expect(n.title).toBe("Caribou can't tell whether this went through")
      expect(n.actions).toBeUndefined()
    }
    expect(ns[0].text).toMatch(/^Taking out \$100\.00 started .+ ago\. Caribou keeps checking\. Check your balances in Earn and in your wallet before you try again\.$/)
    expect(ns[1].text).toMatch(/^Sending \$100\.00 that wasn't earning started .+ ago\. Caribou keeps checking\. Check your balances in Earn and in your wallet before you try again\.$/)
    // A sweep into the pool has no wallet side.
    expect(ns[2].text).toMatch(/^Lending \$100\.00 that wasn't earning started .+ ago\. Caribou keeps checking\. Check your balance in Earn before you try again\.$/)
  })

  it('puts both before the slow and no-answer notices of the same operation', async () => {
    const late = new Date(NOW - 12 * 60_000).toISOString()
    await withOps([
      op({ id: 'a', state: 'SUBMIT_UNKNOWN', canDismiss: true }),
      op({ id: 'b', kind: 'supply', state: 'DELIVERY_UNRESOLVED', canDismiss: true, createdAt: late }),
      op({ id: 'c', state: 'NONCE_CONSUMED_UNATTRIBUTED', createdAt: late }),
      // Both apply: the offer to stop comes first.
      op({ id: 'd', state: 'NONCE_CONSUMED_UNATTRIBUTED', canDismiss: true })
    ])
    expect(heldNotices(cashHolding(), NOW).map(n => n.key)).toEqual(['stop:a', 'stop:b', 'unattributed:c', 'stop:d'])
  })

  it('offers nothing for an operation dismissed or ended', async () => {
    await withOps([
      op({ id: 'a', state: 'DELIVERY_UNRESOLVED', kind: 'supply', canDismiss: true, outcome: 'dismissed', dismissal: {} }),
      op({ id: 'b', state: 'EXECUTED', kind: 'sweep', canDismiss: true, dismissal: {} }),
      op({ id: 'c', state: 'REFUNDED', canDismiss: true, outcome: 'stranded' }),
      op({ id: 'd', state: 'NONCE_CONSUMED_UNATTRIBUTED', outcome: 'failed' })
    ])
    expect(heldNotices(cashHolding(), NOW)).toEqual([])
  })

  // Every state an operation can be active in, and whether the page says no
  // word of it or what its leg proves once it is over ten minutes old.
  const LATE: [string, string, boolean, string][] = [
    ['supply', 'QUOTED', true, 'leg'],
    ['supply', 'DEPOSIT_SENT', true, 'leg'],
    ['supply', 'PENDING_DEPOSIT', true, 'leg'],
    ['supply', 'KNOWN_DEPOSIT_TX', true, 'leg'],
    ['supply', 'PROCESSING', true, 'leg'],
    ['supply', 'SUCCESS', true, 'leg'],
    ['supply', 'INCOMPLETE_DEPOSIT', true, 'leg'],
    ['supply', 'DELIVERED', true, 'leg'],
    ['supply', 'DELIVERY_UNRESOLVED', true, 'leg'],
    ['supply', 'EXPIRED', true, 'leg'],
    ['withdraw', 'SIGNED', true, 'leg'],
    ['withdraw', 'SUBMITTED', true, 'leg'],
    ['withdraw', 'SUBMIT_UNKNOWN', true, 'noword'],
    ['withdraw', 'EXECUTED', true, 'leg'],
    ['withdraw', 'DELIVERING', true, 'leg'],
    ['withdraw', 'NONCE_CONSUMED_UNATTRIBUTED', true, 'unattributed'],
    ['withdraw', 'REFUNDED', true, 'leg'],
    ['sweep', 'SIGNED', true, 'leg'],
    ['sweep', 'SUBMITTED', true, 'leg'],
    ['sweep', 'SUBMIT_UNKNOWN', true, 'leg'],
    ['sweep', 'EXECUTED', true, 'leg'],
    ['sweep', 'DELIVERING', true, 'leg'],
    ['sweep', 'NONCE_CONSUMED_UNATTRIBUTED', true, 'unattributed'],
    ['sweep', 'REFUNDED', true, 'leg'],
    ['sweep', 'SIGNED', false, 'leg'],
    ['sweep', 'SUBMITTED', false, 'leg'],
    ['sweep', 'SUBMIT_UNKNOWN', false, 'leg'],
    ['sweep', 'EXECUTED', false, 'leg'],
    ['sweep', 'NONCE_CONSUMED_UNATTRIBUTED', false, 'unattributed']
  ]
  const CHECKING = /^It started .+ ago and is taking longer than usual\. Caribou is checking on this\.$/
  const LEADS: Record<string, RegExp> = {
    toEarn: /^Your \$100\.00 on its way to Earn was sent .+ ago\. This usually takes a few minutes\./,
    back: /^Your \$100\.00 on its way back to your wallet was sent .+ ago\. This usually takes a few minutes\./
  }
  // Every status 1Click or the wallet gives a leg, and none.
  const STATUSES = ['QUOTED', 'DEPOSIT_SENT', 'PENDING_DEPOSIT', 'KNOWN_DEPOSIT_TX', 'PROCESSING', 'SUCCESS',
    'INCOMPLETE_DEPOSIT', 'REFUNDED', 'FAILED', 'EXPIRED', 'DEPOSIT_FAILED', undefined]
  // The only pairs of state and leg status that prove the money is under
  // way; with any other status, an inferred one or none, the page checks.
  const SENT: Record<string, string> = {
    'supply PROCESSING PROCESSING': 'toEarn',
    'supply SUCCESS SUCCESS': 'toEarn',
    'supply DELIVERED SUCCESS': 'toEarn',
    'withdraw DELIVERING DEPOSIT_SENT': 'back',
    'withdraw DELIVERING PENDING_DEPOSIT': 'back',
    'withdraw DELIVERING KNOWN_DEPOSIT_TX': 'back',
    'withdraw DELIVERING PROCESSING': 'back',
    'sweep DELIVERING DEPOSIT_SENT': 'back',
    'sweep DELIVERING PENDING_DEPOSIT': 'back',
    'sweep DELIVERING KNOWN_DEPOSIT_TX': 'back',
    'sweep DELIVERING PROCESSING': 'back'
  }

  for (const [kind, state, leg, said] of LATE) {
    it(`says ${said === 'noword' ? 'no word' : said === 'unattributed' ? 'it can\'t tell whether it went through' : 'only what the leg proves'} of a late ${kind} in ${state}${leg ? ', with each leg status' : ' into the pool'}`, async () => {
      const cases = (leg ? STATUSES : [undefined]).flatMap(status => [false, true].map(inferred => ({ status, inferred })))
      await withOps(cases.map(({ status, inferred }, i) => op({
        id: `op${i}`,
        kind,
        state,
        walletAtoms: '100000000',
        leg: leg ? { depositAddress: '0xdep', status, inferred } : undefined,
        createdAt: new Date(NOW - 12 * 60_000).toISOString()
      })))
      const ns = heldNotices(cashHolding(), NOW)
      expect(ns).toHaveLength(cases.length)
      cases.forEach(({ status, inferred }, i) => {
        const found = ns.find(x => x.key.endsWith(`:op${i}`))!
        // The cases are operations that read alike, started together, so
        // each notice ends with its start time and reference (markTwins,
        // tested on its own); the lead is what this table checks.
        const n = { ...found, text: found.text.replace(/ Started [^.]+, reference op\d+\.$/, '') }
        const what = `${kind} ${state} ${status ?? 'none'}${inferred ? ' inferred' : ''}`
        if (said === 'noword' || said === 'unattributed') {
          expect(n.key, what).toBe(`${said}:op${i}`)
          return
        }
        const lead = inferred ? undefined : SENT[`${kind} ${state} ${status}`]
        if (lead === undefined) {
          expect(n.title, what).toBe('Checking on your $100.00')
          expect(n.text, what).toMatch(CHECKING)
          expect(n.text, what).not.toMatch(/was sent|on its way|nothing you need to do|wallet|Earn/)
          return
        }
        expect(n.title, what).toBe('Still on its way')
        expect(n.text, what).toMatch(LEADS[lead])
      })
    })
  }

  const GOING = 'It started 1 minute ago. This usually takes a few minutes, and the figures here update when it finishes.'

  it('says from the start that one is under way, named by its kind, and nothing of one that ended', async () => {
    await withOps([
      op({}),
      op({ id: 'op2', kind: 'supply', state: 'QUOTED', walletAtoms: '100000000' }),
      op({ id: 'op3', kind: 'sweep', state: 'SIGNED', leg: { depositAddress: 'near-op3' } }),
      op({ id: 'op4', kind: 'sweep', state: 'SIGNED', leg: undefined }),
      op({ id: 'op5', outcome: 'done', createdAt: new Date(NOW - 3600_000).toISOString() })
    ])
    const ns = heldNotices(cashHolding(), NOW)
    expect(ns.map(n => [n.key, n.kind, n.opID, n.title, n.text])).toEqual([
      ['going:op1', 'busy', 'op1', 'Taking out $100.00', GOING],
      ['going:op2', 'busy', 'op2', 'Lending $100.00', GOING],
      ['going:op3', 'busy', 'op3', 'Sending $100.00 to your wallet', GOING],
      ['going:op4', 'busy', 'op4', "Lending $100.00 that wasn't earning", GOING]
    ])
  })

  it('names an amount it can\'t tell as some money, and claims nothing was sent', async () => {
    await withOps([op({ amount: undefined, tokenDecimals: undefined })])
    const [n] = heldNotices(cashHolding(), NOW)
    expect(n.title).toBe('Taking out some money')
    expect(n.text).not.toMatch(/was sent|on its way/)
  })

  it('gives the special states precedence, and the slow notice from SLOW_MS', async () => {
    const at = (ms: number) => new Date(NOW - ms).toISOString()
    await withOps([
      op({ id: 'op1', canDismiss: true }),
      op({ id: 'op2', state: 'NONCE_CONSUMED_UNATTRIBUTED' }),
      op({ id: 'op3', state: 'SUBMIT_UNKNOWN' }),
      op({ id: 'op4', createdAt: at(SLOW_MS) }),
      op({ id: 'op5', createdAt: at(SLOW_MS + 1000) })
    ])
    expect(heldNotices(cashHolding(), NOW).map(n => n.key)).toEqual(['stop:op1', 'unattributed:op2', 'noword:op3', 'going:op4', 'slow:op5'])
  })

  it('offers the details of what is under way, never of a warning', async () => {
    const at = (ms: number) => new Date(NOW - ms).toISOString()
    await withOps([
      op({ id: 'op1', canDismiss: true }),
      op({ id: 'op2', state: 'NONCE_CONSUMED_UNATTRIBUTED' }),
      op({ id: 'op3', state: 'SUBMIT_UNKNOWN' }),
      op({ id: 'op4', createdAt: at(SLOW_MS) }),
      op({ id: 'op5', createdAt: at(SLOW_MS + 1000) })
    ])
    const acts = heldNotices(cashHolding(), NOW).map(n => [n.key, ...(n.actions ?? []).map(a => `${a.kind} ${a.label} ${a.opID ?? ''}`)])
    expect(acts).toEqual([
      ['stop:op1', 'stop Stop checking on it op1'],
      ['unattributed:op2'],
      ['noword:op3'],
      ['going:op4', 'details See details op4'],
      ['slow:op5', 'details See details op5']
    ])
  })

  it('tells apart two that read the same', async () => {
    await withOps([op({ id: 'op1' }), op({ id: 'op2', createdAt: new Date(NOW - 75_000).toISOString() })])
    const ns = heldNotices(cashHolding(), NOW)
    expect(ns.map(n => n.twin)).toEqual(['time', 'time'])
    for (const n of ns) expect(n.text).toMatch(new RegExp(`^${GOING.replace(/[.]/g, '\\.')} Started .+\\.$`))
    expect(ns[0].text).not.toBe(ns[1].text)
  })
})

describe('rates that won\'t load', () => {
  it('are noticed for the coins held', async () => {
    replies['/api/rhea/rates'] = ratesWith([{ ...USDT_RATES, nowUnavailable: 'no final block' }, USDC_RATES])
    applyLending([makeMarket('USDC', 0, 0, 0), makeMarket('USDT', 500, 0, 500)])
    await load()
    expect(keys(heldNotices(cashHolding(), NOW))).toEqual(['rates'])
  })

  it('are not noticed for a coin not held', async () => {
    replies['/api/rhea/rates'] = ratesWith([USDT_RATES, { ...USDC_RATES, nowUnavailable: 'no final block' }])
    applyLending([makeMarket('USDC', 0, 0, 0), makeMarket('USDT', 500, 0, 500)])
    await load()
    expect(heldNotices(cashHolding(), NOW)).toEqual([])
  })
})

describe('negative interest', () => {
  it('is a plain amount, without running digits', () => {
    expect(counterDigits(-1.5)).toEqual({ cents: '−$1.50', tail: '', negative: true })
    expect(counterDigits(1.5)).toEqual({ cents: '$1.50', tail: '0000', negative: false })
  })

  it('is marked in the table', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { interestAllPeriods: lendingAmount(-3.2) })])
    await load()
    const row = earnMarketRows(cashHolding(), [])[0]
    expect(row.interest).toBe('−$3.20')
    expect(row.negative).toBe(true)
  })
})

describe('a pending lookup', () => {
  it('is said on the first-time page', async () => {
    applyLookup()
    await load()
    expect(earnHeld(cashHolding())).toBe(false)
    const ns = startNotices()
    expect(keys(ns)).toEqual(['lookup'])
    expect(ns[0].title).toBe('Still looking for lent money')
  })
})

describe('what can go wrong', () => {
  it('gives the live range and the money free', async () => {
    applyNoLending()
    await load()
    const r = risks()
    expect(r.find(p => p.title === 'The rate moves every day')!.text).toBe('Over the past year the monthly average has been anywhere from 1.6% to 9.9%.')
    expect(r.find(p => p.title === 'You may have to wait')!.text).toMatch(/Right now \$1\.7 million is free\.$/)
  })

  it('drops the figures it can\'t read, keeping the sentences', async () => {
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    replies['/api/rhea/markets'] = { ok: false, msg: 'down' }
    applyNoLending()
    await load()
    const r = risks()
    expect(r.find(p => p.title === 'The rate moves every day')!.text).toBe('It follows how much people want to borrow, so it goes up and down.')
    const wait = r.find(p => p.title === 'You may have to wait')!.text
    expect(wait).toBe('When nearly all of the pool is lent out, you can only take out part of your money, or none, until borrowers pay back.')
  })

  it('names the April 2026 exploit with no time it took to reopen beyond what is known', () => {
    const text = risks().find(p => p.title === 'The pool was compromised in April 2026')!.text
    expect(text).toContain('for at least 13 days')
  })
})

describe('the lending account', () => {
  const watch = () => { unwatch = lending.watchAccount() }
  let unwatch = () => {}
  afterEach(() => { unwatch() })
  const settle = async () => { await vi.waitFor(() => expect(true).toBe(true)); await Promise.resolve() }

  it('isn\'t read while the records can\'t be read', async () => {
    applyLending(null)
    watch()
    await settle()
    expect(accountReads()).toBe(0)
    unwatch()
  })

  it('isn\'t read while a lookup is pending, nor when it finds nothing', async () => {
    applyLookup()
    watch()
    await settle()
    applyNoLending()
    await settle()
    expect(accountReads()).toBe(0)
    unwatch()
  })

  it('is read once a lookup finds an account', async () => {
    applyLookup()
    watch()
    await settle()
    expect(accountReads()).toBe(0)
    lent()
    await vi.waitFor(() => expect(accountReads()).toBe(1))
    unwatch()
  })

  it('isn\'t read on a note alone', async () => {
    applyLookup()
    watch()
    lending.engage()
    await settle()
    expect(accountReads()).toBe(0)
    unwatch()
  })

  it('is read at each summary accepted while watched, and not after', async () => {
    lent()
    watch()
    await vi.waitFor(() => expect(lending.admission).not.toBeNull())
    expect(accountReads()).toBe(1)
    lent()
    await vi.waitFor(() => expect(accountReads()).toBe(2))
    unwatch()
    lent()
    await settle()
    expect(accountReads()).toBe(2)
  })

  it('drops what it said, and any answer on its way, when the account changes or goes away', async () => {
    replies['/api/rhea/account'] = closed('window')
    lent()
    await lending.fetchAccount()
    expect(lending.admission).toEqual({ open: false, codes: ['window'] })

    // An answer for the old account arriving after the change is dropped.
    let answer: (v: unknown) => void = () => {}
    vi.mocked(getJSON).mockImplementationOnce(async () => await new Promise(resolve => { answer = resolve }))
    const read = lending.fetchAccount()
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)], { mca: 'other.multica.near' })
    expect(lending.admission).toBeNull()
    answer(closed('gap'))
    await read
    expect(lending.admission).toBeNull()

    replies['/api/rhea/account'] = closed('window')
    await lending.fetchAccount()
    expect(lending.admission).not.toBeNull()
    applyNoLending()
    expect(lending.admission).toBeNull()
  })

  it('keeps what it said through a summary that can\'t be read', async () => {
    replies['/api/rhea/account'] = closed('window')
    lent()
    await lending.fetchAccount()
    applyLending(null)
    expect(lending.admission).toEqual({ open: false, codes: ['window'] })
    expect(lending.accountMCA()).toBeNull()
    expect(TEST_MCA).toBeTruthy()
  })
})

describe('the rate chart', () => {
  it('keeps its grid bounded whatever the figures', () => {
    for (const high of [0, 0.004, 0.0999, 0.35, 0.99, 1e12, Infinity]) {
      const { top, grid } = chartScale([{ key: 'k', label: '', title: '', rate: high <= 1 ? high : null, rateText: '', made: '', note: '' }])
      expect(grid.length).toBeGreaterThan(1)
      expect(grid.length).toBeLessThanOrEqual(6)
      expect(grid[grid.length - 1]).toBeLessThanOrEqual(top + 1e-9)
    }
  })

  it('shows a month above 100% a year as not available', async () => {
    replies['/api/rhea/rates'] = ratesWith([{ ...USDC_RATES, months: [{ month: '2026-01', growth: { rate: 1e9, per1000: 1e12 } }, { month: '2026-02', growth: { rate: 0.05, per1000: 4 } }] }])
    applyNoLending()
    await load()
    const bars = earnCoins().find(c => c.ticker === 'USDC')!.months
    expect(bars[0].rate).toBeNull()
    expect(bars[0].made).toBe('')
    expect(chartScale(bars).grid.length).toBeLessThanOrEqual(6)
    // The range of what can go wrong goes by the same months: one is left,
    // so the general sentence shows.
    expect(risks().find(p => p.title === 'The rate moves every day')!.text).toBe('It follows how much people want to borrow, so it goes up and down.')
  })

  it('gives the range of the months the chart draws only', async () => {
    replies['/api/rhea/rates'] = ratesWith([{
      ...USDC_RATES,
      months: [
        { month: '2026-01', growth: { rate: 1e9 } }, { month: '2026-02', growth: { rate: 0.05 } },
        { month: '2026-03', growth: { unavailable: 'no rows', rate: 0.9 } }, { month: '2026-04', growth: { rate: 0.031 } }
      ]
    }])
    applyNoLending()
    await load()
    expect(risks().find(p => p.title === 'The rate moves every day')!.text).toBe('Over the past year the monthly average has been anywhere from 3.1% to 5.0%.')
  })

  it('says what 1,000 coins made, in coins, a loss included', async () => {
    replies['/api/rhea/rates'] = ratesWith([{
      ...USDC_RATES,
      last365Days: { rate: 0.0575, per1000: 57.66 },
      months: [{ month: '2026-03', growth: { rate: 0.031, per1000: 2.6 } }, { month: '2026-04', growth: { rate: -0.004, per1000: -0.33 } }]
    }])
    applyNoLending()
    await load()
    const c = earnCoins().find(c => c.ticker === 'USDC')!
    expect(c.months.map(m => m.made)).toEqual(['1,000 USDC made 2.60 USDC', '1,000 USDC lost 0.33 USDC'])
    expect(rateChartNote(c)).toMatch(/1,000 USDC lent for the past year would have made about 57 USDC\.$/)
    expect(rateChartNote(c)).not.toContain('$')
  })
})

describe('what is happening now', () => {
  it('ages out without a note', async () => {
    lent()
    await load()
    const h = cashHolding()
    expect(interestCounter(h, NOW + OLD_MS).parts).not.toBeNull()
    expect(makingLine(h, NOW + OLD_MS)).not.toBeNull()
    expect(interestCounter(h, NOW + OLD_MS + 1000).parts).toBeNull()
    expect(makingLine(h, NOW + OLD_MS + 1000)).toBeNull()
    expect(counterNote(interestCounter(h, NOW + OLD_MS + 1000))).toMatch(/^As of the last reading/)
  })

  it('runs each coin from its own reading', async () => {
    const at = (n: number, time: number, status: 'current' | 'old' = 'current') => ({ amount: String(Math.round(n * 1e6)), time: new Date(time).toISOString(), status })
    const read = (ticker: string, n: number, time: number) => makeMarket(ticker, n, 0, n, { lent: at(n, time), value: at(n, time), interestAllPeriods: at(10, time) })
    applyLending([read('USDC', 2000, NOW), read('USDT', 1000, NOW - 600_000)])
    await load()
    const c = interestCounter(cashHolding(), NOW)
    const usdt = 1000 * Math.expm1(Math.log1p(0.0319) / 365) / 86_400_000
    expect(counterValue(c, NOW)! - 20).toBeCloseTo(usdt * 600_000, 9)
  })

  it('counts the interest of a coin taken out completely', async () => {
    applyLending([makeMarket('USDC', 0, 0, 0), makeMarket('USDT', 500, 0, 500, { interestAllPeriods: lendingAmount(10) })])
    await load()
    expect(recordedInterest()).toBeCloseTo(65.17, 6)
    expect(interestCounter(cashHolding(), NOW).base).toBeCloseTo(65.17, 6)
  })

  it('is unknown when one coin\'s recorded interest is', async () => {
    applyLending([makeMarket('USDC', 0, 0, 0, { interestAllPeriods: { status: 'unknown' } }), makeMarket('USDT', 500, 0, 500)])
    await load()
    expect(recordedInterest()).toBeNull()
    expect(interestCounter(cashHolding(), NOW).base).toBeNull()
  })

  it('leaves out a coin that never counted interest', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52), makeMarket('USDT', 0, 0, 0, { interestAllPeriods: { status: 'unknown' }, started: undefined })])
    await load()
    expect(recordedInterest()).toBeCloseTo(55.17, 6)
  })
})

// Two coins in different states: no two things the page says contradict
// each other.
describe('two coins in different states', () => {
  type State = 'ok' | 'paused' | 'nofree' | 'partial' | 'old' | 'unreadable' | 'unlent'
  const STATES: State[] = ['ok', 'paused', 'nofree', 'partial', 'old', 'unreadable', 'unlent']
  const LENT: Record<string, number> = { USDC: 2549.52, USDT: 500 }
  const market = (ticker: string, st: State) => {
    const n = LENT[ticker]
    if (st === 'old') return makeMarket(ticker, n, 0, null, { lent: lendingAmount(n, 'old'), value: lendingAmount(n, 'old') })
    if (st === 'unreadable') return makeMarket(ticker, n, 0, null, { error: 'unreadable' })
    if (st === 'unlent') return makeMarket(ticker, 0, n, n, { startedUnlent: true })
    return makeMarket(ticker, n, 0, n)
  }
  const poolOver = (st: State) => (st === 'paused' ? { canWithdraw: false, canDeposit: false } : {})
  const free = (ticker: string, st: State) => (st === 'nofree' ? 0 : st === 'partial' ? LENT[ticker] / 10 : 1_000_000)

  for (const a of STATES) {
    for (const b of STATES) {
      for (const mode of ['Running', 'Maintenance']) {
        it(`USDC ${a}, USDT ${b}, pool ${mode}`, async () => {
          replies['/api/rhea/markets'] = pools(poolOver(a), mode, free('USDC', a), poolOver(b), free('USDT', b))
          applyLending([market('USDC', a), market('USDT', b)])
          await load()
          const h = cashHolding()
          const ns = heldNotices(h, NOW)
          const all = ns.map(n => `${n.title} ${n.text}`).join(' | ')
          // Never a promise of what this wallet can take out.
          expect(all).not.toMatch(/You can take out|can be taken out right now/)
          // "Isn't affected" only while every pool lets money out and has some free.
          if ([a, b].some(s => s === 'paused' || s === 'nofree')) expect(all).not.toContain("isn't affected")
          // Each notice about a pool names its coin, and only a coin in that state.
          for (const [ticker, st] of [['USDC', a], ['USDT', b]] as [string, State][]) {
            const about = ns.filter(n => n.key.endsWith(`:${ticker === 'USDC' ? USDC_TOKEN : USDT_TOKEN}`))
            const pausedN = about.filter(n => n.key.startsWith('paused:'))
            const freeN = about.filter(n => n.key.startsWith('partial:'))
            expect(pausedN.length).toBe(st === 'paused' ? 1 : 0)
            expect(freeN.length).toBe(st === 'partial' || st === 'nofree' ? 1 : 0)
            for (const n of [...pausedN, ...freeN]) expect(n.title).toContain(ticker)
          }
          // The counter and the making line run together, and only while
          // every coin was read lately and no pool is paused.
          const runs = interestCounter(h, NOW).parts !== null
          expect(makingLine(h, NOW) !== null).toBe(runs)
          const fine = [a, b].every(s => s === 'ok' || s === 'partial' || s === 'nofree' || s === 'unlent') && [a, b].some(s => s !== 'unlent')
          expect(runs).toBe(fine)
          // Earning is claimed only for money lent, and a date only when
          // the start of every coin lent dates its earning.
          const rows = earnMarketRows(h, earnCoins()).map(x => x.ticker)
          for (const [ticker, st] of [['USDC', a], ['USDT', b]] as [string, State][]) expect(rows.includes(ticker)).toBe(st !== 'unlent')
          expect(earningSince(h) !== '').toBe([a, b].some(s => s !== 'unlent'))
          // Unlent money is never called earning, nor said to be lendable.
          for (const n of ns.filter(n => n.key.startsWith('unlent:'))) expect(n.text).toBe("It's in your lending account, but it isn't lent.")
          expect(all).not.toContain('You can lend it')
          // A paused pool's money is never counted as free.
          const wait = risks().find(p => p.title === 'You may have to wait')!.text
          if (a === 'paused' && b === 'paused') expect(wait).toMatch(/Right now none is free\.$/)
        })
      }
    }
  }
})

describe('a found account', () => {
  it('names only the money lent as earning', async () => {
    replies['/api/rhea/account'] = closed('window')
    applyLending([makeMarket('USDC', 200, 300, 500, { found: true })])
    await load()
    expect(foundChecks(cashHolding())!.title).toBe('Found $200.00 earning interest')
  })

  it('has a plain title when nothing is lent', async () => {
    replies['/api/rhea/account'] = closed('window')
    applyLending([makeMarket('USDC', 0, 500, 500, { found: true })])
    await load()
    const n = foundChecks(cashHolding())!
    expect(n.title).toBe('Found money in your lending account')
    expect(n.title).not.toContain('earning')
  })
})

describe('idle cash that isn\'t known in full', () => {
  it('gives the generic example on the first-time page and no idle line beside the money lent', async () => {
    app.user!.assets[usdcEthID].wallet!.balance = undefined as never
    applyNoLending()
    await load()
    const hero = startHero(cashHolding())
    expect(hero.idle).toBeNull()
    expect(hero.amount).toBe(1000)
    lent()
    await load()
    expect(heldIdle(cashHolding())).toBeNull()
  })
})

describe('a pool whose mode can\'t be read', () => {
  it('says nothing of a closure', async () => {
    replies['/api/rhea/markets'] = { ok: true, markets: { contractModeUnavailable: 'unreadable', markets: [pool(USDC_TOKEN, 'USDC', 1_000_000, { canDeposit: false }), pool(USDT_TOKEN, 'USDT', 500_000, { canDeposit: false })] } }
    lent()
    await load()
    const h = cashHolding()
    expect(heldNotices(h, NOW)).toEqual([])
    expect(startNotices()).toEqual([])
    expect(earnCoins().some(c => c.closed)).toBe(false)
    expect(offerRows(h, earnCoins()).some(r => r.closed)).toBe(false)
  })
})

describe('earning claims', () => {
  it('makes none for money that isn\'t lent', async () => {
    applyLending([makeMarket('USDC', 0, 500, 500, { started: T0 })])
    await load()
    const h = cashHolding()
    expect(earnMarketRows(h, earnCoins())).toEqual([])
    expect(earningSince(h)).toBe('')
    const n = heldNotices(h, NOW).find(n => n.key.startsWith('unlent:'))!
    expect(n.text).toBe("It's in your lending account, but it isn't lent.")
  })

  it('gives no date when the first period began with nothing lent, even after a deposit', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { started: T0, startedUnlent: true })])
    await load()
    const h = cashHolding()
    expect(earningSince(h)).toBe('')
    const rows = earnMarketRows(h, earnCoins())
    expect(rows.map(r => r.ticker)).toEqual(['USDC'])
    expect(rows[0].since).toBe('')
    // The start still counts the recorded interest.
    expect(recordedInterest()).toBeCloseTo(55.17, 6)
  })

  it('gives no date beside a coin whose start doesn\'t date its earning', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52), makeMarket('USDT', 500, 0, 500, { started: T0, startedUnlent: true })])
    await load()
    const h = cashHolding()
    expect(earningSince(h)).toBe('')
    expect(earnMarketRows(h, earnCoins()).map(r => r.since)).toEqual(['Since September 17', ''])
  })

  it('dates a first deposit from its period', async () => {
    lent()
    await load()
    expect(earningSince(cashHolding())).toBe('September 17')
  })
})
