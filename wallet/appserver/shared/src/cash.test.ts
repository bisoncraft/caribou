import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'fs'
import { resolve } from 'path'
import app from './application'
import { getJSON } from './http'
import { loadLocale } from './intl'
import { SupportedAsset, WalletState } from './registry'
import { applyLending, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'
import { availableAmount, cashHolding, recordedInterest, cashRows, cashTradeReady, cashUsd, cashUsdApprox, confirmCashWallet, formatCash, isCash, largestCoin, otherCoins, signedUsd } from './cash'
import { cashCard, currentNote, emptyHero, emptyLine, heroAmounts, rowAmounts, rowNotes, shareLine, splitNote, tradeOption, unpricedNote } from './cashView'

// syncingPct reads the shipped English sync note from the locale file.
function syncingPct (): string {
  const src = readFileSync(resolve(__dirname, '../../desktop/locales/en-us.go'), 'utf8')
  const m = /^\t"syncing_pct":\s*\{T:\s*("(?:[^"\\]|\\.)*")\},$/m.exec(src)
  if (!m) throw new Error('syncing_pct not found')
  return JSON.parse(m[1]) as string
}

vi.mock('./http', () => ({
  postJSON: vi.fn(async (path: string) => path === '/api/locale' ? { syncing_pct: syncingPct() } : { ok: true }),
  getJSON: vi.fn(async () => ({ ok: false }))
}))

const ethID = 60
const polID = 966
const btcID = 0
const usdcEthID = 60001
const usdcPolID = 966001
const usdtEthID = 60002
const usdtPolID = 966002

interface Bal {
  available?: number
  locked?: number
  immature?: number
}

// Per-asset wallet: null leaves the asset without a wallet; a Bal sets the
// balance in atoms; wallet overrides the rest of the state.
interface Spec {
  bal?: Bal | null
  wallet?: Partial<WalletState>
}

interface Fixture {
  eth?: Spec
  pol?: Spec
  btc?: Spec
  usdcEth?: Spec
  usdcPol?: Spec
  usdtEth?: Spec
  usdtPol?: Spec
  // rates by asset ID. Missing assets have no rate.
  rates?: Record<number, number>
}

const DEFAULT_RATES = { [ethID]: 3000, [polID]: 0.2, [btcID]: 60000, [usdcEthID]: 0.9998, [usdcPolID]: 0.9998, [usdtEthID]: 1.0004, [usdtPolID]: 1.0004 }

function wallet (id: number, spec: Spec | undefined): WalletState | undefined {
  if (!spec || spec.bal === null || spec.bal === undefined) return undefined
  const { available = 0, locked = 0, immature = 0 } = spec.bal
  return makeWallet(id, { balance: { available, locked, immature, stamp: '', other: {} }, ...spec.wallet })
}

function chain (id: number, symbol: string, unit: string, name: string, cf: number, spec?: Spec): SupportedAsset {
  return makeAsset(id, symbol, { name, unitInfo: makeUnitInfo(unit, cf), wallet: wallet(id, spec) } as Partial<SupportedAsset>)
}

function dollar (id: number, symbol: string, unit: string, name: string, net: number, spec?: Spec): SupportedAsset {
  return makeAsset(id, symbol, {
    name,
    unitInfo: makeUnitInfo(unit, 1e6),
    assetClass: 'Cash',
    wallet: wallet(id, spec),
    token: { networkID: net, name, unitInfo: makeUnitInfo(unit, 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

// setup builds a wallet with Ethereum, Polygon and Bitcoin, and USDC and
// USDT on Ethereum and Polygon (6 decimals). Chains get a funded wallet
// unless the fixture says otherwise.
function setup (fx: Fixture = {}) {
  const funded = { bal: { available: 1e9 } }
  const assets = [
    chain(ethID, 'eth', 'ETH', 'Ethereum', 1e9, fx.eth ?? funded),
    chain(polID, 'polygon', 'POL', 'Polygon', 1e9, fx.pol ?? funded),
    chain(btcID, 'btc', 'BTC', 'Bitcoin', 1e8, fx.btc ?? { bal: { available: 0 } }),
    dollar(usdcEthID, 'usdc.eth', 'USDC', 'USDC', ethID, fx.usdcEth),
    dollar(usdcPolID, 'usdc.polygon', 'USDC', 'USDC', polID, fx.usdcPol),
    dollar(usdtEthID, 'usdt.eth', 'USDT', 'USDT', ethID, fx.usdtEth),
    dollar(usdtPolID, 'usdt.polygon', 'USDT', 'USDT', polID, fx.usdtPol)
  ]
  app.user = makeUser(assets, fx.rates ?? DEFAULT_RATES)
  app.prepareTickerAssets()
}

const usd = (n: number) => ({ bal: { available: n * 1e6 } })

beforeAll(async () => {
  await loadLocale('en-US', 'cash-test', true)
})

beforeEach(() => {
  resetApp()
})

describe('cash holding', () => {
  it('is empty with no cash wallet at all', () => {
    setup()
    const h = cashHolding()
    expect(h.rows).toEqual([])
    expect(h.hasWallet).toBe(false)
    expect(h.hasCash).toBe(false)
    expect(h.share).toBeNull()
    expect(h.largestAvailable).toBeNull()
    expect(cashTradeReady()).toBe(false)
    expect(currentNote(h)).toBe('')
    expect(cashCard()).toEqual({ names: '', usd: '', share: '', note: '', warn: false, missing: '' })
  })

  it('leaves out wallets with a zero balance', () => {
    setup({ usdcEth: usd(0), usdtPol: usd(0) })
    const h = cashHolding()
    expect(h.rows).toEqual([])
    expect(h.hasWallet).toBe(true)
    expect(h.hasCash).toBe(false)
    // An ordinary empty wallet is not a problem.
    expect(currentNote(h)).toBe('')
    expect(cashTradeReady()).toBe(true)
  })

  it('lists one row per network balance, largest value first', () => {
    setup({ usdcEth: usd(2500), usdcPol: usd(1640.25), usdtEth: usd(860.4) })
    const h = cashHolding()
    expect(h.rows.map(r => [r.ticker, r.networkName, r.amount])).toEqual([
      ['USDC', 'Ethereum', 2500], ['USDC', 'Polygon', 1640.25], ['USDT', 'Ethereum', 860.4]
    ])
    expect(h.rows[0].usd).toBeCloseTo(2500 * 0.9998, 6)
    // The rate is the ticker's, not an assumed $1.
    expect(h.usd).toBeCloseTo(4140.25 * 0.9998 + 860.4 * 1.0004, 6)
    expect(heroAmounts(h)).toEqual({ usd: '$5,000.16', coins: [] })
    expect(h.hasCash).toBe(true)
    expect(unpricedNote(h)).toBe('')
  })

  it('gives the share of the portfolio on the portfolio total basis', () => {
    setup({ usdcEth: usd(1000), btc: { bal: { available: 1e6 } } })
    const h = cashHolding()
    const total = app.portfolioTotals().total
    expect(total).toBeCloseTo(3000 + 0.2 + 600 + 999.8, 6)
    expect(h.share).toBeCloseTo(999.8 / total * 100, 9)
    expect(shareLine(h)).toBe('21.7% of your portfolio')
    expect(cashCard()).toEqual({ names: 'USDC', usd: '$999.80', share: '21.7%', note: '', warn: false, missing: '' })
  })

  it('gives no share while another coin in the portfolio has no price', () => {
    // 100 USDC and some bitcoin without a rate: the portfolio total leaves
    // the bitcoin out, so a share would read 100% cash.
    const rates: Record<number, number> = { ...DEFAULT_RATES }
    delete rates[btcID]
    setup({ usdcEth: usd(100), btc: { bal: { available: 1e6 } }, rates })
    expect(app.portfolioTotals().ratesComplete).toBe(false)
    expect(cashHolding().share).toBeNull()
  })

  it('gives no share while a balance in the portfolio is not current', () => {
    setup({ usdcEth: usd(100), btc: { bal: { available: 1e6 }, wallet: { running: false } } })
    expect(cashHolding().share).toBeNull()
    setup({ usdcEth: usd(100), btc: { bal: { available: 1e6 }, wallet: { synced: false, syncProgress: 0.5 } } })
    expect(cashHolding().share).toBeNull()
  })

  it('counts only the priced group when the other has no price', () => {
    const rates: Record<number, number> = { ...DEFAULT_RATES }
    delete rates[usdtEthID]
    delete rates[usdtPolID]
    setup({ usdcEth: usd(100), usdtEth: usd(860.4), usdtPol: usd(40), rates })
    const h = cashHolding()
    expect(h.usd).toBeCloseTo(99.98, 9)
    expect(h.unpriced).toEqual([{ ticker: 'USDT', name: 'USDT', amount: 900.4, precision: 6 }])
    expect(h.share).toBeNull()
    expect(shareLine(h)).toBe('')
    expect(heroAmounts(h)).toEqual({ usd: '$99.98', coins: [] })
    expect(unpricedNote(h)).toBe("There's no price for 900.40 USDT right now, so it isn't counted in the total.")
    // The unpriced rows come after the priced one and carry no dollar value.
    expect(h.rows.map(r => [r.ticker, r.usd === null])).toEqual([['USDC', false], ['USDT', true], ['USDT', true]])
    expect(cashCard()).toEqual({ names: 'USDC · USDT', usd: '', share: '', note: '', warn: false, missing: '' })
  })

  it('shows coin amounts only when neither group has a price', () => {
    setup({ usdcEth: usd(2500), usdtPol: usd(340), rates: { [ethID]: 3000, [polID]: 0.2 } })
    const h = cashHolding()
    expect(h.usd).toBe(0)
    expect(h.share).toBeNull()
    expect(heroAmounts(h)).toEqual({ usd: null, coins: ['2,500 USDC', '340 USDT'] })
    expect(unpricedNote(h)).toBe("Prices for USDC and USDT aren't available right now, so only coin amounts are shown.")
    // Ready rows without a price cannot be compared in dollars, so none is
    // named the largest.
    expect(h.ready.map(r => r.ticker)).toEqual(['USDC', 'USDT'])
    expect(h.largestAvailable).toBeNull()
    expect(splitNote(h)).toBe('Dollars on different networks are separate balances.')
    expect(availableAmount(h.ready[0])).toBe('2,500 USDC')
  })

  it('names no largest balance while a ready row has no price', () => {
    const rates: Record<number, number> = { ...DEFAULT_RATES }
    delete rates[usdtEthID]
    delete rates[usdtPolID]
    setup({ usdcEth: usd(10), usdtPol: usd(1000), rates })
    const h = cashHolding()
    expect(h.largestAvailable).toBeNull()
    expect(splitNote(h)).toBe('Dollars on different networks are separate balances.')
  })

  it('counts locked and pending amounts in the total but not in what can be sent', () => {
    setup({
      usdcEth: { bal: { available: 100e6, locked: 50e6, immature: 25.5e6 } },
      usdcPol: usd(120)
    })
    const h = cashHolding()
    const eth = h.rows.find(r => r.assetID === usdcEthID)!
    expect(eth.amount).toBe(175.5)
    expect(eth.available).toBe(100)
    expect(eth.locked).toBe(50)
    expect(eth.pending).toBe(25.5)
    expect(rowNotes(eth)).toEqual([{ text: '50 locked', warn: false }, { text: '25.50 pending', warn: false }])
    // The Ethereum row is worth more, but Polygon has more ready to send.
    expect(h.rows[0].assetID).toBe(usdcEthID)
    expect(h.largestAvailable?.assetID).toBe(usdcPolID)
    expect(splitNote(h)).toBe('Dollars on different networks are separate balances. The largest available balance is $119.97, USDC on Polygon.')
  })

  it('keeps a syncing wallet, even at zero, and does not offer to send from it', () => {
    setup({
      usdcEth: usd(500),
      usdcPol: usd(0),
      pol: { bal: { available: 1e9 }, wallet: { synced: false, syncProgress: 0.456 } }
    })
    const h = cashHolding()
    expect(h.syncing).toBe(true)
    const pol = h.rows.find(r => r.assetID === usdcPolID)!
    expect(pol.syncPct).toBe(45)
    expect(pol.canSend).toBe(false)
    expect(rowNotes(pol)).toEqual([{ text: 'Syncing: 45%', warn: false }])
    expect(h.largestAvailable?.assetID).toBe(usdcEthID)
  })

  it('reads a syncing wallet with nothing yet as no cash, still syncing', () => {
    setup({ usdcPol: usd(0), pol: { bal: { available: 0 }, wallet: { synced: false, syncProgress: 0.1 } } })
    const h = cashHolding()
    expect(h.hasCash).toBe(false)
    expect(h.syncing).toBe(true)
    expect(h.rows).toHaveLength(1)
    // Neither zero nor "None yet" is claimed while it syncs.
    expect(emptyHero(h, otherCoins())).toEqual({ amount: '—', line: '', muted: true })
    expect(cashCard()).toEqual({ names: '', usd: '', share: '', note: 'Syncing', warn: false, missing: '' })
  })

  it('marks a balance that cannot pay its own network fee', () => {
    setup({ usdcEth: usd(2500), usdtPol: usd(340), eth: { bal: { available: 0 } } })
    const h = cashHolding()
    const eth = h.rows.find(r => r.assetID === usdcEthID)!
    expect(eth.feeTicker).toBe('ETH')
    expect(eth.canSend).toBe(false)
    expect(rowNotes(eth)).toEqual([{ text: 'Needs ETH to send', warn: true }])
    // The line names the largest available balance; whether its fee can be
    // paid is the row's own note.
    expect(h.largestAvailable?.assetID).toBe(usdcEthID)
    expect(splitNote(h)).toBe('Dollars on different networks are separate balances. The largest available balance is $2,499.50, USDC on Ethereum.')
  })

  it('names the largest available balance among current rows only', () => {
    setup({ usdcEth: { bal: { available: 2500e6 }, wallet: { running: false } }, usdcPol: usd(100), usdtPol: usd(40) })
    const h = cashHolding()
    expect(h.largestAvailable?.assetID).toBe(usdcPolID)
    expect(availableAmount(h.largestAvailable!)).toBe('$99.98')
  })

  it('says when nothing can be sent', () => {
    setup({ usdcEth: usd(10), usdcPol: usd(20), eth: { bal: { available: 0 } }, pol: { bal: { available: 0 } } })
    const h = cashHolding()
    expect(h.ready).toEqual([])
    expect(splitNote(h)).toBe('Dollars on different networks are separate balances. None of it is ready to send right now.')
  })

  it('has no split note with one balance', () => {
    setup({ usdcEth: usd(10) })
    expect(splitNote(cashHolding())).toBe('')
  })

  it('gives the last known amount of a wallet that is not running, with its age', () => {
    const stamp = new Date(Date.now() - 3 * 3600 * 1000).toISOString()
    setup({ usdcEth: { bal: { available: 75e6 }, wallet: { running: false } }, usdcPol: usd(5) })
    app.user!.assets[usdcEthID].wallet!.balance.stamp = stamp
    const h = cashHolding()
    const eth = h.rows.find(r => r.assetID === usdcEthID)!
    expect(eth.amount).toBe(75)
    expect(eth.stale).toBe(true)
    expect(eth.canSend).toBe(false)
    expect(rowNotes(eth)[0]).toEqual({ text: 'Not connected. Last known 3 h ago', warn: true })
    // A zero Go time reads as no time.
    app.user!.assets[usdcEthID].wallet!.balance.stamp = '0001-01-01T00:00:00Z'
    expect(rowNotes(cashRows().find(r => r.assetID === usdcEthID)!)[0].text).toBe('Not connected. Last known amount')
    // The total still counts it, but says it is the last known amount, and
    // the share is left out.
    expect(h.stale).toBe(true)
    expect(h.share).toBeNull()
    expect(currentNote(h)).toBe("Some of your dollar wallets aren't connected, so their amounts are the last ones known.")
    expect(cashCard()).toMatchObject({ names: 'USDC', usd: '$79.98', share: '', note: 'Not connected' })
  })

  it('keeps the warning for a wallet that is not connected with a saved zero', () => {
    setup({ usdcEth: { bal: { available: 0 }, wallet: { disabled: true } } })
    const h = cashHolding()
    expect(h.hasCash).toBe(false)
    expect(h.rows).toHaveLength(1)
    expect(currentNote(h)).toBe("A dollar wallet isn't connected, so there may be dollars not shown here.")
    expect(cashCard()).toEqual({ names: '', usd: '', share: '', note: 'Not connected', warn: true, missing: '' })
    // The last known amount was zero, which the hero still shows, with the
    // warning.
    expect(emptyHero(h, otherCoins()).amount).toBe('$0.00')
  })

  it('reads a wallet that has reported no balance as unknown, not zero', () => {
    setup({ usdcEth: usd(100), usdcPol: { bal: {}, wallet: { balance: null as any } } })
    const h = cashHolding()
    const pol = h.rows.find(r => r.assetID === usdcPolID)!
    expect(pol.unknown).toBe(true)
    expect(pol.usd).toBeNull()
    expect(pol.canSend).toBe(false)
    expect(rowAmounts(pol)).toEqual({ main: '—', sub: '' })
    expect(rowNotes(pol)).toEqual([{ text: 'Amount not known yet', warn: true }])
    // Unknown rows come last and are not an unpriced amount.
    expect(h.rows[h.rows.length - 1].assetID).toBe(usdcPolID)
    expect(h.unpriced).toEqual([])
    expect(h.unknown).toBe(true)
    expect(h.share).toBeNull()
    expect(currentNote(h)).toBe("Some of your dollar wallets haven't reported an amount yet, so this may not be complete.")
    expect(cashCard().note).toBe('Not known yet')
  })

  it('claims no zero when the only amount is unknown', () => {
    setup({ usdcEth: { bal: {}, wallet: { balance: null as any } } })
    const h = cashHolding()
    expect(h.hasCash).toBe(false)
    expect(emptyHero(h, otherCoins())).toEqual({ amount: '—', line: '', muted: true })
    expect(cashCard()).toEqual({ names: '', usd: '', share: '', note: 'Not known yet', warn: true, missing: '' })
  })

  it('keeps the known-zero empty state', () => {
    setup({ usdcEth: usd(0) })
    expect(emptyHero(cashHolding(), otherCoins())).toEqual({ amount: '$0.00', line: 'No dollars yet. You do have about $3,000 in coins you could turn into some.', muted: true })
  })

  it('picks the coin with the most held across its networks', () => {
    setup({ usdcEth: usd(60), usdcPol: usd(60), usdtPol: usd(100) })
    expect(largestCoin(cashHolding())).toBe('USDC')
    setup({})
    expect(largestCoin(cashHolding())).toBeNull()
  })

  it('identifies Cash assets', () => {
    setup({ usdcEth: usd(1) })
    expect(isCash(usdcEthID)).toBe(true)
    expect(isCash(ethID)).toBe(false)
    expect(isCash(12345)).toBe(false)
  })
})

describe('confirmCashWallet', () => {
  it('is true at once when USDC has a wallet', async () => {
    setup({ usdcEth: usd(0) })
    vi.mocked(getJSON).mockClear()
    expect(await confirmCashWallet()).toBe(true)
    expect(getJSON).not.toHaveBeenCalled()
  })

  it('takes wallets from a fresh read of the user state', async () => {
    setup({ eth: { bal: null } })
    const fresh = JSON.parse(JSON.stringify(app.user!.assets))
    fresh[ethID].wallet = makeWallet(ethID)
    fresh[usdcEthID].wallet = makeWallet(usdcEthID)
    vi.mocked(getJSON).mockResolvedValueOnce({ ok: true, user: { assets: fresh } })
    expect(await confirmCashWallet()).toBe(true)
    expect(app.wallet(usdcEthID)).toBeDefined()
    expect(app.tickerMap?.USDC?.hasWallets).toBe(true)
  })

  it('takes nothing from a read that outlives its session', async () => {
    setup({ eth: { bal: null } })
    const fresh = JSON.parse(JSON.stringify(app.user!.assets))
    fresh[ethID].wallet = makeWallet(ethID)
    fresh[usdcEthID].wallet = makeWallet(usdcEthID)
    let release: (v: unknown) => void = () => {}
    vi.mocked(getJSON).mockImplementationOnce(() => new Promise(resolve => { release = resolve }))
    const pending = confirmCashWallet()
    // The session ends and another begins while the read is out.
    setup({ eth: { bal: null } })
    const next = app.user!
    release({ ok: true, user: { assets: fresh } })
    expect(await pending).toBe(false)
    expect(next.assets[usdcEthID].wallet).toBeUndefined()
    // An ended session with no user is not an error either.
    vi.mocked(getJSON).mockImplementationOnce(() => new Promise(resolve => { release = resolve }))
    const ended = confirmCashWallet()
    app.user = undefined as any
    release({ ok: false })
    expect(await ended).toBe(false)
  })

  it('reports wallets whose notes arrived during a failed read', async () => {
    setup({ eth: { bal: null } })
    let release: (v: unknown) => void = () => {}
    vi.mocked(getJSON).mockImplementationOnce(() => new Promise(resolve => { release = resolve }))
    const pending = confirmCashWallet()
    app.user!.assets[usdcEthID].wallet = makeWallet(usdcEthID)
    release({ ok: false })
    expect(await pending).toBe(true)
  })

  it('is false when the token wallet still does not exist', async () => {
    setup({})
    const fresh = JSON.parse(JSON.stringify(app.user!.assets))
    vi.mocked(getJSON).mockResolvedValueOnce({ ok: true, user: { assets: fresh } })
    expect(await confirmCashWallet()).toBe(false)
    vi.mocked(getJSON).mockResolvedValueOnce({ ok: false })
    expect(await confirmCashWallet()).toBe(false)
  })
})

describe('formatCash', () => {
  it('shows cents, rounded down, and no decimals for whole amounts', () => {
    expect(formatCash(2500, 6)).toBe('2,500')
    expect(formatCash(860.4, 6)).toBe('860.40')
    expect(formatCash(1640.259999, 6)).toBe('1,640.25')
    expect(formatCash(0.004321, 6)).toBe('0.004321')
    expect(formatCash(0, 6)).toBe('0')
    // From whole atoms: 262,144.04 in floating point is just under it.
    expect(formatCash(262144040000 / 1e6, 6)).toBe('262,144.04')
    expect(formatCash(1.1, 6)).toBe('1.10')
    expect(formatCash(1.1, 18)).toBe('1.10')
  })
})

describe('dollar figures', () => {
  it('never show fractions of a cent', () => {
    expect(cashUsd(0)).toBe('$0.00')
    expect(cashUsd(0.00724)).toBe('less than $0.01')
    expect(cashUsd(9.99e-7)).toBe('less than $0.01')
    expect(cashUsd(0.01)).toBe('$0.01')
    expect(cashUsd(12.349)).toBe('$12.34')
    expect(cashUsdApprox(0.004)).toBe('less than $0.01')
    expect(cashUsdApprox(9.437)).toBe('$9.43')
    // A gain under a cent reads as less than a cent; a loss under a cent
    // reads $0.00, never as a gain.
    expect(signedUsd(0.004)).toBe('less than $0.01')
    expect(signedUsd(-0.004)).toBe('$0.00')
    expect(signedUsd(-9.99e-7)).toBe('$0.00')
    expect(signedUsd(0)).toBe('+$0.00')
    expect(signedUsd(55.17)).toBe('+$55.17')
    expect(signedUsd(-0.12)).toBe('−$0.12')
  })

  it('leave coins under a cent out of the no-cash line', () => {
    expect(emptyLine({ usd: 0.004, names: ['Ethereum'] })).toBe('No dollars yet.')
  })
})

describe('no cash yet', () => {
  it('leaves out balances under the least worth trading on each network', () => {
    // 0.0002 ETH ($0.60) on each of two networks is $1.20 in all, but
    // neither could pay for a trade on its own.
    setup({ eth: { bal: { available: 2e5 } }, pol: { bal: null } })
    const base = 8453
    app.user!.assets[base] = makeAsset(base, 'eth.base', {
      name: 'Ethereum',
      unitInfo: makeUnitInfo('ETH', 1e9),
      tickerGroup: 'ETH',
      wallet: makeWallet(base, { balance: { available: 2e5, locked: 0, immature: 0, stamp: '', other: {} } })
    } as Partial<SupportedAsset>)
    app.user!.fiatRates[base] = 3000
    app.prepareTickerAssets()
    expect(app.tickerMap?.ETH?.variants).toHaveLength(2)
    expect(otherCoins().names).toEqual([])
    // With one of them at $1.20, that one is offered on its own.
    app.user!.assets[base].wallet!.balance.available = 4e5
    expect(otherCoins()).toEqual({ usd: 1.2, names: ['Ethereum'] })
  })

  it('values each balance at its own rate, as the swap form does', () => {
    // The group rate averages $3,000 and $2,000 to $2,500, but the Base
    // balance is valued at its own $2,000: 0.00055 ETH is $1.10, not $1.375.
    setup({ eth: { bal: { available: 0 } }, pol: { bal: null } })
    const base = 8453
    app.user!.assets[base] = makeAsset(base, 'eth.base', {
      name: 'Ethereum',
      unitInfo: makeUnitInfo('ETH', 1e9),
      tickerGroup: 'ETH',
      wallet: makeWallet(base, { balance: { available: 5.5e5, locked: 0, immature: 0, stamp: '', other: {} } })
    } as Partial<SupportedAsset>)
    app.user!.fiatRates[base] = 2000
    app.user!.tickerRates.ETH = 2500
    app.prepareTickerAssets()
    expect(otherCoins().usd).toBeCloseTo(1.1, 9)
    // At $1,500 it is $0.825, under the least worth trading, though the
    // group rate would still put it over.
    app.user!.fiatRates[base] = 1500
    expect(otherCoins().names).toEqual([])
  })

  it('values and names the coins that could be traded for dollars', () => {
    setup({ btc: { bal: { available: 1e6 } } })
    const other = otherCoins()
    // 1 POL is worth 20 cents, under the least worth trading.
    expect(other.names).toEqual(['Ethereum', 'Bitcoin'])
    expect(emptyLine(other)).toBe('No dollars yet. You do have about $3,600 in coins you could turn into some.')
    expect(tradeOption(other)?.text).toBe('Sell some Ethereum, Bitcoin or another coin you hold.')
  })

  it('offers no trade for a stopped wallet, an unpriced coin or a fee balance', () => {
    const rates: Record<number, number> = { ...DEFAULT_RATES }
    delete rates[btcID]
    setup({ eth: { bal: { available: 1e9 }, wallet: { running: false } }, btc: { bal: { available: 1e6 } }, rates })
    const other = otherCoins()
    expect(other.names).toEqual([])
    expect(tradeOption(other)).toBeNull()
  })

  it('offers no trade for gold', () => {
    setup({ eth: { bal: { available: 0 } }, pol: { bal: null } })
    app.user!.assets[999] = makeAsset(999, 'paxg.eth', {
      name: 'PAX Gold',
      unitInfo: makeUnitInfo('PAXG', 1e6),
      assetClass: 'Gold',
      wallet: makeWallet(999, { balance: { available: 2e6, locked: 0, immature: 0, stamp: '', other: {} } })
    } as Partial<SupportedAsset>)
    app.user!.fiatRates[999] = 3000
    app.user!.tickerRates.PAXG = 3000
    app.prepareTickerAssets()
    // Priced and held, so only its class keeps it out.
    expect(app.tickerRate('PAXG')).toBe(3000)
    expect(otherCoins().names).toEqual([])
  })

  it('offers no trade with nothing else held', () => {
    setup({ eth: { bal: { available: 0 } }, pol: { bal: null } })
    const other = otherCoins()
    expect(other.names).toEqual([])
    expect(emptyLine(other)).toBe('No dollars yet.')
    expect(tradeOption(other)).toBeNull()
  })
})

describe('the Cash card', () => {
  // The last full amount is a figure, shown with its note, even when no
  // wallet or lending market holds cash now.
  it('shows the last full amount with no cash held now', () => {
    setup({ usdcEth: usd(100) })
    applyLending([makeMarket('USDC', 0, 0, 0)])
    expect(cashHolding().rule.state).toBe('complete')
    app.user!.assets[usdcEthID].wallet!.balance!.available = 0
    app.prepareTickerAssets()
    applyLending([makeMarket('USDC', 0, 0, 0)], { checking: true })
    const h = cashHolding()
    expect(h.hasCash).toBe(false)
    expect(h.rule.shown).toBeCloseTo(99.98, 6)
    expect(cashCard()).toMatchObject({ usd: '$99.98', note: 'Last full amount', missing: '' })
  })
})

describe('the interest so far', () => {
  // A market that counted interest and has it unknown now, as while an
  // unsettled reading is shown, leaves the aggregate out: never the other
  // markets' figures alone.
  it('is hidden while a market that counted interest has it unknown', () => {
    setup({ usdcEth: usd(0) })
    const unknown = { status: 'unknown' as const }
    applyLending([makeMarket('USDC', 100, 0, 100, { interestAllPeriods: unknown, interestThisPeriod: unknown, interestInBalance: unknown }),
      makeMarket('USDT', 50, 0, 50, { interestAllPeriods: { amount: '0', status: 'current' } })])
    expect(recordedInterest()).toBeNull()
    applyLending([makeMarket('USDC', 100, 0, 100), makeMarket('USDT', 50, 0, 50, { interestAllPeriods: { amount: '0', status: 'current' } })])
    expect(recordedInterest()).toBeCloseTo(55.17 * 0.9998, 6)
  })
})
