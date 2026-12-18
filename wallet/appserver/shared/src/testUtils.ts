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

// goldEnglishStrings reads the gold_ entries from the English locale file
// (desktop/locales/en-us.go), so tests check the shipped wording. Each entry
// must be one line of the form
//
//   "gold_slug": {T: "text"},
//
// A gold_ line of any other form throws rather than being skipped, and so
// does a string escape that Go and JSON do not share: the quoted Go string is
// decoded with JSON.parse. src replaces the file's content in tests of the
// parser itself.
export function goldEnglishStrings (src = readFileSync(resolve(__dirname, '../../desktop/locales/en-us.go'), 'utf8')): Record<string, string> {
  const entry = /^\t("gold_[a-z0-9_]+"):\s*\{T:\s*("(?:[^"\\]|\\.)*")\},$/
  const out: Record<string, string> = {}
  for (const line of src.split('\n')) {
    if (!line.trimStart().startsWith('"gold_')) continue
    const m = entry.exec(line)
    if (!m) throw new Error(`malformed gold_ locale entry: ${line}`)
    const escape = /\\(.)/g
    let e: RegExpExecArray | null
    while ((e = escape.exec(m[2])) !== null) {
      if (!'"\\/bfnrtu'.includes(e[1])) throw new Error(`escape \\${e[1]} not shared by Go and JSON: ${line}`)
    }
    const slug = JSON.parse(m[1]) as string
    if (slug in out) throw new Error(`duplicate gold_ locale entry: ${slug}`)
    out[slug] = JSON.parse(m[2]) as string
  }
  return out
}
