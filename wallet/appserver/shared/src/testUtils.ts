// testUtils provides fixture builders and app-singleton reset helpers shared
// by application.test.ts and the desktop/mobile component test suites. It is
// deliberately not re-exported from index.ts so it never ends up in a
// production bundle.
import { readFileSync } from 'fs'
import { resolve } from 'path'
import type { SupportedAsset, User, UnitInfo, WalletState, SyncStatus, WalletDefinition } from './registry'
import app from './application'
import { installLocale, loadLocale } from './intl'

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
    installLocale(lang, await loadLocale(lang))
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
