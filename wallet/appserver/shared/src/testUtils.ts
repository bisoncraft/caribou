// testUtils provides fixture builders and app-singleton reset helpers shared
// by application.test.ts and the desktop/mobile component test suites. It is
// deliberately not re-exported from index.ts so it never ends up in a
// production bundle.
import { readFileSync } from 'fs'
import { resolve } from 'path'
import type { SupportedAsset, User, UnitInfo, WalletState, SyncStatus, WalletDefinition } from './registry'
import app from './application'
import { installLocale, loadLocale } from './intl'
import { LendingMarket, LendingSummary, LendingAmount, lending } from './lending'

export function makeUnitInfo (unit: string, conversionFactor = 1e8): UnitInfo {
  return {
    atomicUnit: 'atoms',
    conventional: { unit, conversionFactor },
    denominations: [{ unit, conversionFactor }],
    feeRateDenom: unit
  }
}

export function makeWalletDefinition (overrides: Partial<WalletDefinition> = {}): WalletDefinition {
  return {
    seeded: true,
    type: '',
    tab: '',
    description: '',
    configpath: '',
    configopts: [],
    noauth: false,
    guidelink: '',
    ...overrides
  }
}

export function makeSyncStatus (overrides: Partial<SyncStatus> = {}): SyncStatus {
  return { synced: true, targetHeight: 0, startingBlocks: 0, blocks: 0, txs: 0, ...overrides }
}

export function makeWallet (assetID: number, overrides: Partial<WalletState> = {}): WalletState {
  return {
    symbol: '',
    assetID,
    version: 0,
    type: '',
    class: '',
    traits: 0,
    open: true,
    running: true,
    disabled: false,
    balance: { available: 0, immature: 0, locked: 0, stamp: '', other: {} },
    address: '',
    encrypted: false,
    peerCount: 0,
    synced: true,
    syncProgress: 1,
    syncStatus: makeSyncStatus(),
    pendingTxs: {},
    ...overrides
  }
}

// makeAsset builds a minimal SupportedAsset. Pass `wallet` in overrides to
// mark the asset active (has a created wallet); omit it for an inactive
// asset — matches how the real API response distinguishes the two.
export function makeAsset (id: number, symbol: string, overrides: Partial<SupportedAsset> = {}): SupportedAsset {
  const base = {
    id,
    symbol,
    name: symbol,
    unitInfo: makeUnitInfo(symbol),
    assetClass: 'Coins'
  }
  return { ...base, ...overrides } as unknown as SupportedAsset
}

export function makeUser (assets: SupportedAsset[], fiatRates: Record<number, number> = {}): User {
  const assetMap: Record<number, SupportedAsset> = {}
  for (const a of assets) assetMap[a.id] = a
  // Mirror core.tickerConversions: collapse per-asset fiat rates to one rate per
  // ticker group by averaging the group's variants, so a fixture with fiatRates
  // also exposes the matching tickerRates that TickerAsset.xcRate reads.
  const sums: Record<string, { sum: number, n: number }> = {}
  for (const [id, rate] of Object.entries(fiatRates)) {
    const a = assetMap[Number(id)]
    if (!a) continue
    const group = a.tickerGroup || a.unitInfo.conventional.unit
    const acc = sums[group] ?? (sums[group] = { sum: 0, n: 0 })
    acc.sum += rate
    acc.n++
  }
  const tickerRates: Record<string, number> = {}
  for (const [group, { sum, n }] of Object.entries(sums)) tickerRates[group] = sum / n
  return { inited: true, seedgentime: 0, assets: assetMap, fiatRates, tickerRates, net: 0 }
}

// loadTestLocale installs dict as the dictionary for lang through the real
// loadLocale and installLocale, answering their one /api/locale request from
// a stubbed window.fetch. It leaves app.lang alone. resetApp does not clear the
// dictionary, so a suite can install it once in beforeAll.
export async function loadTestLocale (dict: Record<string, string>, lang = 'en-US') {
  const realFetch = window.fetch
  window.fetch = async () => new Response(JSON.stringify(dict), { status: 200, headers: { 'Content-Type': 'application/json' } })
  try {
    installLocale(await loadLocale(lang))
  } finally {
    window.fetch = realFetch
  }
}

// resetApp restores the shared Application singleton to a clean baseline.
// app is a module-level singleton (one instance for the whole process), so
// state set by one test leaks into the next unless explicitly cleared.
export function resetApp () {
  app.user = null
  app.tickerList = []
  app.tickerMap = {}
  app.balanceUpdaters = {}
  app.fiatRateUpdaters = {}
  app.noteReceivers = {}
  app.setForm = () => { }
  app.appSettings = { sendRequiresPassword: false, autoLockMinutes: 0 }
  app.pageData = { pageParts: [''], pageRoot: '', data: {}, query: new URLSearchParams() }
  lending.reset()
}

// englishStrings returns the English UI dictionary (locales/en-US.json) as
// the server serves it, so tests check the shipped wording. A sentence key's
// value is "", meaning its text is the key; t() reads it that way. The Go
// tests decode the file strictly, so a malformed file or a duplicate key fails
// there.
export function englishStrings (): Record<string, string> {
  return JSON.parse(readFileSync(resolve(__dirname, '../../locales/en-US.json'), 'utf8'))
}

// goldEnglishStrings returns the gold_ entries of the English dictionary.
export function goldEnglishStrings (): Record<string, string> {
  return Object.fromEntries(Object.entries(englishStrings()).filter(([k]) => k.startsWith('gold_')))
}

// Lending fixtures. Token IDs are RHEA's; any string serves in tests.
const LENDING_TOKENS: Record<string, string> = {
  USDC: '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1',
  USDT: 'usdt.tether-token.near'
}

// lendingAmount is a market amount of n whole coins (6 decimals), or an
// unknown one for null.
export function lendingAmount (n: number | null, status: LendingAmount['status'] = 'current'): LendingAmount {
  if (n === null) return { status: 'unknown' }
  return { amount: String(Math.round(n * 1e6)), time: '2026-12-16T12:00:00Z', status }
}

// makeMarket builds a 6-decimal market of a fiat ticker with $55.17 interest
// since September 17, when its first counting period started, as the
// server always sends both. value null withholds it.
export function makeMarket (ticker: string, lent: number, unlent: number, value: number | null, over: Partial<LendingMarket> = {}): LendingMarket {
  return {
    symbol: ticker,
    tokenID: LENDING_TOKENS[ticker] ?? ticker,
    fiatTicker: ticker,
    decimals: 6,
    lent: lendingAmount(lent),
    unlent: lendingAmount(unlent),
    collateral: lendingAmount(0),
    debt: lendingAmount(0),
    value: lendingAmount(value),
    interestAllPeriods: lendingAmount(55.17),
    interestThisPeriod: lendingAmount(55.17),
    interestInBalance: lendingAmount(55.17),
    interestSince: '2026-09-17T10:00:00Z',
    started: '2026-09-17T10:00:00Z',
    ...over
  }
}

let lendingRevision = 0

// TEST_MCA is the lending account the summaries of applyLending name.
export const TEST_MCA = 'rhea000001.multica.near'

// applyLending gives the lending store a pair as core serves it: the wallet
// balances of app.user with the summary, or with an error and no summary
// when summary is null. The summary names a lending account and, as core
// does, lists a reason for each market whose value is withheld; over
// replaces either.
export function applyLending (markets: LendingMarket[] | null, over: Partial<LendingSummary> = {}) {
  const balances: Record<number, NonNullable<WalletState['balance']>> = {}
  for (const a of Object.values(app.user?.assets ?? {})) if (a.wallet?.balance) balances[a.id] = { ...a.wallet.balance }
  const withheld = (markets ?? []).filter(m => m.value.status === 'unknown').map(m => `the ${m.symbol} lending value is withheld`)
  const lendingSummary = markets === null
    ? null
    : { revision: ++lendingRevision, mca: TEST_MCA, markets, ...(withheld.length > 0 ? { incomplete: withheld } : {}), ...over }
  lending.accept(lending.issue(), { balances, lending: lendingSummary, lendingError: markets === null ? 'lending records unreadable' : undefined })
}

// applyLookup gives the lending store the pair core serves while a restored
// wallet's lending lookup is pending: no account, every value unknown, and
// nothing listed as incomplete.
export function applyLookup (tickers: string[] = ['USDC', 'USDT']) {
  const unknown = { status: 'unknown' as const }
  const markets = tickers.map(t => makeMarket(t, 0, 0, null, {
    decimals: 0,
    lent: unknown,
    unlent: unknown,
    collateral: unknown,
    debt: unknown,
    interestAllPeriods: unknown,
    interestThisPeriod: unknown,
    interestInBalance: unknown,
    interestSince: undefined
  }))
  applyLending(markets, { mca: undefined, incomplete: undefined, lookup: { pending: true, status: 'pending' } })
}

// applyNoLending gives the lending store the pair core serves once a
// restored wallet's lookup found no lending account: wallet balances and no
// summary, without an error.
export function applyNoLending () {
  const balances: Record<number, NonNullable<WalletState['balance']>> = {}
  for (const a of Object.values(app.user?.assets ?? {})) if (a.wallet?.balance) balances[a.id] = { ...a.wallet.balance }
  lending.accept(lending.issue(), { balances, lending: null })
}
