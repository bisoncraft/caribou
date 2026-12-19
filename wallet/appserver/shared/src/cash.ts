// The Cash holding: the dollars held as stablecoins (assets of the Cash
// class), one row per network balance, with the figures the Cash view and the
// Portfolio card show. Layout lives in the desktop and mobile components.

import app from './application'
import t from './intl'
import { getJSON } from './http'
import { TickerAsset, isVariantActive, networkID, walletBalance } from './assets'
import {
  KnownTotal, LendingAmount, LendingAmountStatus, LendingMarket, LendingState, LendingTransit, amountTime, conventional, currentRate,
  countedValue, lending, lentOf, marketHeld, unlentOf, valueOf
} from './lending'
import { formatUsd, formatUsdApprox } from './gold'
import { MIN_TRADE_USD, appBalanceUSD, cannotPayFee } from './swap'
import { TotalRule, lendingApplies, lookupTouches, totalRule } from './totals'

// CASH_TICKER is the dollar coin a trade for dollars delivers and a request
// for dollars asks for.
export const CASH_TICKER = 'USDC'

export function isCashTicker (ta: TickerAsset): boolean {
  return ta.assetClass === 'Cash'
}

// isCashMarket reports whether a lending market's coin is cash. Caribou
// lends cash only: every way into lending asks lendsToken. Settling and
// showing an operation that already exists doesn't.
export function isCashMarket (m: LendingMarket): boolean {
  return lendsTicker(m.fiatTicker)
}

// lendsToken reports whether Caribou lends the coin of a token in the
// lending account.
export function lendsToken (tokenID: string): boolean {
  const m = lending.markets().find(x => x.tokenID === tokenID)
  return Boolean(m && isCashMarket(m))
}

// lendsTicker reports whether Caribou lends a market coin, by its ticker
// group: it needs no lending summary, as before a first supply.
export function lendsTicker (ticker: string): boolean {
  const ta = app.tickerMap?.[ticker]
  return Boolean(ta && isCashTicker(ta))
}

// hasAmount reports whether an amount in base units is above zero, read
// as digits so that 24-decimal amounts stay exact.
export function hasAmount (atoms: string | undefined): boolean {
  return /[1-9]/.test(atoms ?? '')
}

// holdsOtherCoins reports whether the lending account holds money, lent or
// not, in a coin that isn't cash. Figures that count cash only say so then.
export function holdsOtherCoins (): boolean {
  return lending.markets().some(m => !isCashMarket(m) &&
    ((m.lent.status !== 'unknown' && hasAmount(m.lent.amount)) || (m.unlent.status !== 'unknown' && hasAmount(m.unlent.amount))))
}

// recordedInterest is the interest recorded across the dollar markets, held
// now or not, in dollars, or null when one that has counted interest has it
// unknown or without a price. A market that never counted interest adds
// nothing. It is the one "interest so far": Earn's counter, its Portfolio
// card and Cash's split all give it.
export function recordedInterest (): number | null {
  let sum = 0
  let any = false
  for (const m of lending.markets()) {
    if (!isCashMarket(m) || !m.started) continue
    if (m.interestAllPeriods.status === 'unknown') return null
    const v = conventional(m.interestAllPeriods.amount, m.decimals)
    const rate = app.tickerRate(m.fiatTicker) ?? 0
    if (v === null || !(rate > 0)) return null
    sum += v * rate
    any = true
  }
  return any ? sum : null
}

// isCash reports whether an asset is of the Cash class (stablecoins), whose
// amounts are shown to the cent.
export function isCash (assetID: number): boolean {
  return app.user?.assets[assetID]?.assetClass === 'Cash'
}

// CashRow is one network balance of a Cash ticker group. Amounts are in whole
// coins.
export interface CashRow {
  ticker: string
  // name is the ticker group's name, e.g. "USDC".
  name: string
  assetID: number
  // networkName is the network the balance is on, e.g. "Ethereum".
  networkName: string
  // precision is the number of decimals the asset's atoms carry.
  precision: number
  // amount is the whole balance, or 0 when unknown is set.
  amount: number
  // unknown is set while the wallet has reported no balance at all, so the
  // amount is not known, not zero.
  unknown: boolean
  // available is the spendable part. locked and pending (immature) count in
  // amount but cannot be spent yet.
  available: number
  locked: number
  pending: number
  // usd is the row's dollar value at its ticker group's rate, or null without
  // a rate or without a known amount. A dollar coin is not assumed to be
  // worth $1.
  usd: number | null
  // syncPct is the network wallet's sync progress in percent while it syncs,
  // else null.
  syncPct: number | null
  // stale is set while the wallet is not running, so the amount is the last
  // one it reported. staleSince is when that was (ms), or null when the
  // wallet gave no time.
  stale: boolean
  staleSince: number | null
  // feeTicker names the coin a token's network fee is paid in when the wallet
  // has none of it, so the balance cannot be sent; '' otherwise.
  feeTicker: string
  // canSend reports whether the available part is ready to send: something
  // is available, the wallet runs and is synced, and a token's network has
  // some of its fee coin. Whether that covers the fee of a given send is
  // only known once the send form estimates it.
  canSend: boolean
}

// UnpricedAmount is a Cash ticker group held without a rate: its whole
// amount in coins.
export interface UnpricedAmount {
  ticker: string
  name: string
  amount: number
  precision: number
}

// CashHolding is every Cash row with a balance, or still being read, and the
// figures over them.
export interface CashHolding {
  rows: CashRow[]
  // hasCash reports whether any row holds an amount.
  hasCash: boolean
  // hasWallet reports whether any Cash asset has a wallet.
  hasWallet: boolean
  // syncing reports whether any Cash wallet is still syncing, so its amount
  // may not be complete.
  syncing: boolean
  // stale reports whether any Cash wallet is not connected, so its amount is
  // the last one it reported. unknown reports whether any has reported no
  // amount at all. Either can hold with no cash shown.
  stale: boolean
  unknown: boolean
  // usd is the value of the priced rows and of the Cash lending markets: the
  // whole holding. walletUsd is the rows' part, and readyUsd the part of it
  // the wallets can spend now.
  usd: number
  walletUsd: number
  readyUsd: number
  // unpriced lists the groups held without a rate, which usd leaves out.
  unpriced: UnpricedAmount[]
  // share is the holding's percent of the portfolio, or null unless every
  // held coin in the portfolio is priced, every balance is current and the
  // totals are complete.
  share: number | null
  // rule is how the holding is shown (totals.ts): complete, withheld while
  // the lending side is being checked, incomplete or unreadable, or partial
  // while something is left out. Only a complete holding is kept, split or
  // given a share.
  rule: TotalRule
  // complete is false while the lending side is withheld: usd is then a
  // partial sum and is not shown as the holding. lastComplete is the last
  // holding that was complete, if any, while it is withheld.
  complete: boolean
  lastComplete: KnownTotal | null
  // lending is the Cash lending markets, null when lending was never used.
  lending: CashLending | null
  // ready lists the rows ready to send, by available dollar value, with
  // rows without a price last.
  ready: CashRow[]
  // largestAvailable is the current row (connected, synced, amount known)
  // with the largest available dollar value, when every current row with
  // something available is priced, so that "largest" compares dollars; else
  // null. Whether its network fee can be paid is not part of it.
  largestAvailable: CashRow | null
}

function precisionOf (cFactor: number): number {
  return Math.round(Math.log10(cFactor))
}

// balanceTime reads a balance stamp (an RFC 3339 time), or returns null for
// an empty or zero time.
function balanceTime (stamp: string | undefined): number | null {
  if (!stamp) return null
  const ms = Date.parse(stamp)
  return Number.isFinite(ms) && ms > 0 ? ms : null
}

// cashRows lists one row per network balance of every Cash ticker group: each
// variant with a wallet that holds an amount, is syncing, is not running or
// has reported no balance. A connected wallet with nothing in it is left out.
// Rows are ordered by dollar value, then by amount for rows without a price,
// with unknown amounts last.
export function cashRows (): CashRow[] {
  const rows: CashRow[] = []
  for (const ta of (app.tickerList ?? []).filter(isCashTicker)) {
    const rate = app.tickerRate(ta.ticker) ?? 0
    for (const v of ta.variants) {
      if (!isVariantActive(v)) continue
      const w = app.wallet(v.assetID)
      if (!w) continue
      const nid = networkID(v)
      const nw = app.wallet(nid) ?? w
      // A wallet that has reported no balance reads as zero through
      // v.pairBal, which is not the same as holding nothing. The row adds up
      // to the Cash total, so it reads the pair; whether it can be sent reads
      // the wallet's own live balance.
      const bal = walletBalance(v.assetID)
      const unknown = !bal
      const { available, locked, immature } = v.pairBal
      const spendable = v.bal.available
      const cf = v.cFactor
      const amount = (available + locked + immature) / cf
      const syncPct = nw.synced ? null : Math.floor((nw.syncProgress ?? 0) * 100)
      const stale = !w.running || w.disabled || !nw.running || nw.disabled
      if (amount <= 0 && syncPct === null && !stale && !unknown) continue
      const short = spendable > 0 && Boolean(v.token) && cannotPayFee(v.assetID, null)
      rows.push({
        ticker: ta.ticker,
        name: ta.name,
        assetID: v.assetID,
        networkName: app.user?.assets[nid]?.name ?? '',
        precision: precisionOf(cf),
        amount,
        unknown,
        available: available / cf,
        locked: locked / cf,
        pending: immature / cf,
        usd: rate > 0 && !unknown ? amount * rate : null,
        syncPct,
        stale,
        staleSince: stale ? balanceTime(bal?.stamp) : null,
        feeTicker: short ? app.user?.assets[nid]?.unitInfo.conventional.unit ?? '' : '',
        canSend: spendable > 0 && syncPct === null && !stale && !short
      })
    }
  }
  return rows.sort((a, b) => Number(a.unknown) - Number(b.unknown) || (b.usd ?? -1) - (a.usd ?? -1) || b.amount - a.amount)
}

// portfolioCurrent reports whether every wallet in the portfolio is
// connected, synced and has reported a balance, so that a share of the
// portfolio total compares current amounts.
function portfolioCurrent (): boolean {
  for (const ta of app.tickerList ?? []) {
    for (const v of ta.variants) {
      const w = app.wallet(v.assetID)
      if (!w) continue
      const nw = app.wallet(networkID(v)) ?? w
      if (!walletBalance(v.assetID) || !w.running || w.disabled || !nw.running || nw.disabled || !nw.synced) return false
    }
  }
  return true
}

// readyValue is a ready row's available dollar value, or -1 without a price.
export function readyValue (r: CashRow): number {
  return r.usd === null || r.amount <= 0 ? -1 : r.available / r.amount * r.usd
}

// A new lending pair may complete the holding: it is worked out then, so
// that it is kept whether or not a screen shows it.
lending.subscribe(() => { if (app.user) cashHolding() })

// cashHolding works out the holding from the current balances and rates.
export function cashHolding (): CashHolding {
  const rows = cashRows()
  const tickers = (app.tickerList ?? []).filter(isCashTicker)
  const unpriced: UnpricedAmount[] = []
  for (const ta of tickers) {
    const held = rows.filter(r => r.ticker === ta.ticker && r.usd === null && r.amount > 0)
    if (held.length === 0) continue
    unpriced.push({
      ticker: ta.ticker,
      name: ta.name,
      amount: held.reduce((s, r) => s + r.amount, 0),
      precision: Math.max(...held.map(r => r.precision))
    })
  }
  const walletUsd = rows.reduce((s, r) => s + (r.usd ?? 0), 0)
  const readyUsd = rows.reduce((s, r) => s + (r.unknown || r.stale || r.syncPct !== null ? 0 : Math.max(0, readyValue(r))), 0)
  const lend = cashLending()
  const usd = walletUsd + (lend?.valueUsd ?? 0)
  const syncing = rows.some(r => r.syncPct !== null)
  const stale = rows.some(r => r.stale)
  const unknown = rows.some(r => r.unknown)
  // The share is the holding over portfolioTotals().total, which prices each
  // ticker group with its rate and leaves out groups without one. It is given
  // only while every held group in the portfolio has a rate, so the two cover
  // the same coins, and while every balance in it is current.
  const totals = app.portfolioTotals()
  const withheld = lend && !lend.complete ? (lend.state === 'error' ? 'error' : 'checking') : null
  const rule = totalRule({
    applies: lendingApplies(),
    withheld,
    last: lending.lastCash?.usd ?? null,
    lookup: tickers.some(ta => lookupTouches(ta.ticker)),
    unpriced: Array.from(new Set([...unpriced.map(u => u.name), ...(lend?.unpriced ?? [])])),
    balancesMissing: unknown,
    // While the records can't be read, the wallets count alone: no
    // lending market is in the pair.
    known: walletUsd + (lend?.countedUsd ?? 0)
  })
  if (rule.store) lending.lastCash = { usd, at: Date.now() }
  const shareable = totals.ratesComplete && unpriced.length === 0 && !syncing && !stale && !unknown && rule.shares &&
    usd > 0 && portfolioCurrent()
  const share = shareable ? app.portfolioShare(usd, totals) : null
  const byAvailable = (a: CashRow, b: CashRow) => readyValue(b) - readyValue(a) || b.available - a.available
  const ready = rows.filter(r => r.canSend).sort(byAvailable)
  const current = rows.filter(r => r.available > 0 && !r.stale && !r.unknown && r.syncPct === null).sort(byAvailable)
  return {
    rows,
    hasCash: rows.some(r => r.amount > 0) || (lend !== null && (lend.markets.length > 0 || lend.transit.length > 0 || lend.known !== null)),
    hasWallet: tickers.some(ta => ta.variants.some(isVariantActive)),
    syncing,
    stale,
    unknown,
    usd,
    walletUsd,
    readyUsd,
    unpriced,
    share,
    rule,
    complete: rule.state !== 'withheld',
    lastComplete: rule.state === 'withheld' ? lending.lastCash : null,
    lending: lend,
    ready,
    largestAvailable: current.length > 0 && current.every(r => r.usd !== null) ? current[0] : null
  }
}

/*
 * Lending
 */

// CashMarket is a Cash lending market with something in it. Amounts are in
// whole coins and dollars; a dollar figure is null without a rate or an
// amount.
export interface CashMarket {
  ticker: string
  tokenID: string
  name: string
  precision: number
  lent: number | null
  lentUsd: number | null
  unlent: number | null
  unlentUsd: number | null
  // rate is the current yearly rate, when this session has read the rates.
  rate: number | null
  // interestAll is the interest of every counting period; interestThis the
  // current period's, earned since interestSince (ms).
  interestAllUsd: number | null
  interestThisUsd: number | null
  interestSince: number | null
  // started is when the first counting period began (ms), and found marks
  // a position found with money already in it (LendingMarket.found).
  // startedUnlent marks a first period that began with nothing lent, whose
  // start doesn't date the earning (LendingMarket.startedUnlent).
  started: number | null
  found: boolean
  startedUnlent: boolean
  // value is the market's value in whole coins and valueUsd in dollars,
  // null when withheld, never read, or without a price.
  value: number | null
  valueUsd: number | null
  // status and time describe the reading the amounts come from.
  status: LendingAmountStatus
  time: number | null
  // error is why the latest read of the position failed, if it did.
  error: string
}

// CashTransit is money on its way between a wallet and the lending account,
// left out of the holding. toEarn is set for money going in.
export interface CashTransit {
  key: string
  assetID: number
  ticker: string
  // amount is null when the server couldn't tell its scale.
  amount: number | null
  precision: number
  usd: number | null
  toEarn: boolean
  // checking is set for a supply whose send isn't recorded, as a restart can
  // leave one.
  checking: boolean
}

// CashLending is the lending part of the Cash holding. While a restore's
// lookup is pending it holds nothing, and whether anything is lent isn't
// known.
export interface CashLending {
  state: LendingState
  // complete reports whether the lending part can be added to the holding,
  // and priced whether every market held has a rate; unpriced names those
  // without one.
  complete: boolean
  priced: boolean
  unpriced: string[]
  markets: CashMarket[]
  transit: CashTransit[]
  // valueUsd is the markets' value, never their parts added up; lentUsd and
  // unlentUsd are the parts. Each leaves out a market without a rate.
  // countedUsd is the value a total that may leave part of it out counts:
  // valueUsd less the markets a wallet may also count (countedValue).
  valueUsd: number
  countedUsd: number
  lentUsd: number
  unlentUsd: number
  // transitUsd is the value of the money on its way, or null when part of
  // it has no rate.
  transitUsd: number | null
  // known is the last known lending value while the records can't be read,
  // with the time of its reading, or null. Earn shows it; no total counts
  // it.
  known: KnownTotal | null
}

function amountUsd (a: LendingAmount, decimals: number, rate: number): number | null {
  if (a.status === 'unknown' || !(rate > 0)) return null
  const v = conventional(a.amount, decimals)
  return v === null ? null : v * rate
}

function cashMarket (m: LendingMarket): CashMarket {
  const ta = app.tickerMap?.[m.fiatTicker]
  const rate = app.tickerRate(m.fiatTicker) ?? 0
  const lent = lentOf(m)
  const unlent = unlentOf(m)
  const value = valueOf(m)
  return {
    ticker: m.fiatTicker,
    tokenID: m.tokenID,
    name: ta?.name ?? m.symbol,
    precision: m.decimals,
    lent,
    lentUsd: lent !== null && rate > 0 ? lent * rate : null,
    unlent,
    unlentUsd: unlent !== null && rate > 0 ? unlent * rate : null,
    rate: currentRate(m.fiatTicker),
    interestAllUsd: amountUsd(m.interestAllPeriods, m.decimals, rate),
    interestThisUsd: amountUsd(m.interestThisPeriod, m.decimals, rate),
    interestSince: m.interestSince ? Date.parse(m.interestSince) || null : null,
    started: m.started ? Date.parse(m.started) || null : null,
    found: Boolean(m.found),
    startedUnlent: Boolean(m.startedUnlent),
    value,
    valueUsd: value !== null && rate > 0 ? value * rate : null,
    // A value withheld while a transfer is checked, or with its parts read,
    // is being checked; only a value never read is unknown.
    status: m.value.status === 'unknown' && (m.lent.status !== 'unknown' || m.unlent.status !== 'unknown' || lending.pair?.lending?.checking)
      ? 'checking'
      : m.value.status,
    time: amountTime(m.value),
    error: m.error ?? ''
  }
}

// TransitCoins is money on its way as a quantity of a coin: amount is in
// whole coins, or null when the server couldn't tell its scale, and usd its
// value, or null without one.
export interface TransitCoins {
  ticker: string
  amount: number | null
  precision: number
  usd: number | null
}

// transitCoins reads a transit row's amount as the server converted it: a
// supply's in its wallet asset's atoms, anything else in whole coins of the
// market. The market's own decimals, which a missing reading leaves at
// zero, are never applied.
export function transitCoins (m: LendingMarket, x: LendingTransit): TransitCoins {
  const group = app.tickerMap?.[m.fiatTicker]
  if (x.unit === 'coins') {
    const amount = /^\d+(\.\d+)?$/.test(x.amount) ? Number(x.amount) : null
    const rate = app.tickerRate(m.fiatTicker) ?? 0
    return { ticker: m.fiatTicker, amount, precision: group?.precision ?? 6, usd: amount !== null && rate > 0 ? amount * rate : null }
  }
  const a = x.unit === 'wallet' ? app.user?.assets[x.assetID] : undefined
  if (!a) return { ticker: m.fiatTicker, amount: null, precision: group?.precision ?? 6, usd: null }
  const ticker = a.unitInfo.conventional.unit
  const cf = a.unitInfo.conventional.conversionFactor
  const atoms = /^\d+$/.test(x.amount) ? Number(x.amount) : null
  const amount = atoms === null || !Number.isSafeInteger(atoms) ? null : atoms / cf
  const rate = app.tickerRate(a.tickerGroup || ticker) ?? 0
  return { ticker, amount, precision: Math.round(Math.log10(cf)), usd: amount !== null && rate > 0 ? amount * rate : null }
}

function cashTransit (m: LendingMarket, x: LendingTransit): CashTransit {
  const c = transitCoins(m, x)
  return {
    key: x.opID,
    assetID: x.assetID,
    ticker: c.ticker,
    amount: c.amount,
    precision: c.precision,
    usd: c.usd,
    toEarn: x.kind === 'supply',
    checking: Boolean(x.checking)
  }
}

// cashLending works out the Cash lending markets from the pair, or null when
// lending was never used.
export function cashLending (): CashLending | null {
  const state = lending.state()
  if (state === 'none') return null
  const markets: CashMarket[] = []
  const transit: CashTransit[] = []
  let valueUsd = 0
  let countedUsd = 0
  let lentUsd = 0
  let unlentUsd = 0
  let transitUsd: number | null = 0
  const unpriced: string[] = []
  for (const m of lending.markets()) {
    const ta = app.tickerMap?.[m.fiatTicker]
    if (!ta || !isCashTicker(ta)) continue
    for (const x of m.transit ?? []) {
      const row = cashTransit(m, x)
      transit.push(row)
      transitUsd = row.usd === null || transitUsd === null ? null : transitUsd + row.usd
    }
    if (!marketHeld(m) || (valueOf(m) === 0 && (lentOf(m) ?? 0) === 0 && (unlentOf(m) ?? 0) === 0)) continue
    const row = cashMarket(m)
    markets.push(row)
    const rate = app.tickerRate(m.fiatTicker) ?? 0
    const v = valueOf(m)
    if (v !== null && rate > 0) valueUsd += v * rate
    if (rate > 0) countedUsd += countedValue(m) * rate
    if (!(rate > 0) && !unpriced.includes(row.name)) unpriced.push(row.name)
    lentUsd += row.lentUsd ?? 0
    unlentUsd += row.unlentUsd ?? 0
  }
  return {
    state,
    complete: state === 'complete' || state === 'lookup',
    priced: unpriced.length === 0,
    unpriced,
    markets,
    transit,
    valueUsd,
    countedUsd,
    lentUsd,
    unlentUsd,
    transitUsd,
    known: state === 'error' ? knownCashValue() : null
  }
}

// knownCashValue is the Cash lending value of the last summary read without
// an error, priced now, with the time of its oldest reading.
function knownCashValue (): KnownTotal | null {
  const s = lending.known
  if (!s) return null
  let usd = 0
  let at = 0
  let held = 0
  for (const m of s.markets) {
    const ta = app.tickerMap?.[m.fiatTicker]
    if (!ta || !isCashTicker(ta) || !marketHeld(m)) continue
    held++
    const v = valueOf(m)
    const rate = app.tickerRate(m.fiatTicker) ?? 0
    if (v === null || !(rate > 0)) return null
    usd += v * rate
    const t = amountTime(m.value) ?? lending.knownAt
    at = at === 0 ? t : Math.min(at, t)
  }
  return held > 0 ? { usd, at: at || lending.knownAt } : null
}

// cashTradeReady reports whether a wallet exists for the dollar coin a trade
// delivers and a request for dollars asks for. Without one, either sets it up
// first. Whether that wallet is connected is for the swap form to check.
export function cashTradeReady (): boolean {
  return Boolean(app.tickerMap?.[CASH_TICKER]?.variants.some(isVariantActive))
}

// confirmCashWallet checks, after a setup, that the dollar coin really has a
// wallet. The setup's reply carries no wallets, they arrive in notes that may
// come later, and a token's own wallet can fail to be created while its
// network's succeeds, which is only logged. When no variant has a wallet yet,
// the user state is read again and the wallets of the coin's variants and
// their networks are taken from it. It reports whether a variant now has a
// wallet. A session that ends or changes during the read gets nothing from
// it, and a failed read still reports wallets whose notes arrived meanwhile.
export async function confirmCashWallet (): Promise<boolean> {
  if (cashTradeReady()) return true
  const ta = app.tickerMap?.[CASH_TICKER]
  const user = app.user
  if (!ta || !user) return false
  const r = await getJSON('/api/user')
  if (app.user !== user) return false
  const fresh = r?.user?.assets as Record<number, { wallet?: unknown }> | undefined
  if (!fresh) return cashTradeReady()
  const ids = new Set<number>()
  for (const v of ta.variants) {
    ids.add(v.assetID)
    ids.add(networkID(v))
  }
  for (const id of Array.from(ids)) {
    const a = user.assets[id]
    const w = fresh[id]?.wallet
    if (a && !a.wallet && w) a.wallet = w as typeof a.wallet
  }
  for (const t of app.tickerList ?? []) {
    if (t.variants.some(v => ids.has(v.assetID) || (v.token && ids.has(v.token.networkID)))) t.updateHasWallets()
  }
  return cashTradeReady()
}

/*
 * Amounts
 */

// formatCash formats an amount of a dollar coin to the cent, rounded down,
// with no decimals for a whole number: "2,500", "860.40". An amount under a
// cent is shown in full.
export function formatCash (amount: number, precision: number): string {
  const lang = app.lang || undefined
  if (amount > 0 && amount < 0.01) {
    return amount.toLocaleString(lang, { maximumFractionDigits: precision })
  }
  const cents = floorCents(amount, precision)
  const whole = cents % 100 === 0
  return (cents / 100).toLocaleString(lang, { minimumFractionDigits: whole ? 0 : 2, maximumFractionDigits: 2 })
}

// floorCents rounds an amount down to whole cents. It works from the whole
// atoms the amount was made from, since amount * 100 in floating point can
// land just under a whole cent (262,144.04 as 26,214,403.99…). An amount too
// large to hold its atoms exactly falls back to a relative tolerance.
export function floorCents (amount: number, precision: number): number {
  const atoms = Math.round(amount * 10 ** precision)
  if (!Number.isSafeInteger(atoms)) return Math.floor(amount * 100 * (1 + Number.EPSILON * 4))
  if (precision <= 2) return atoms * 10 ** (2 - precision)
  const per = 10 ** (precision - 2)
  return (atoms - atoms % per) / per
}

// cashUsd formats a dollar value, rounded down to the cent. No dollar
// figure on the cash and lending screens shows fractions of a cent: an
// amount above zero but under one cent reads "less than $0.01". The
// interest counter alone shows digits past the cent, beside this figure
// (counterDigits).
export function cashUsd (usd: number): string {
  return usd > 0 && usd < 0.01 ? t('less than $0.01') : formatUsd(usd, 'floor')
}

// cashUsdApprox formats about what money makes over a time, rounded down:
// "$27", "$9.43", or "less than $0.01" under one cent. A line that says
// "about" leaves out a figure under one cent (underCent) and isn't shown.
export function cashUsdApprox (usd: number): string {
  return usd > 0 && usd < 0.01 ? t('less than $0.01') : formatUsdApprox(usd, 'floor')
}

// underCent reports a dollar amount above zero but under one cent, which no
// screen shows as a figure.
export function underCent (usd: number): boolean {
  return usd > 0 && usd < 0.01
}

// signedUsd formats interest with its sign: "+$55.17", "−$0.12". A gain
// under one cent reads "less than $0.01"; a loss under one cent reads
// "$0.00", since "less than $0.01" reads as a gain.
export function signedUsd (usd: number): string {
  if (usd > 0 && usd < 0.01) return t('less than $0.01')
  if (usd < 0 && usd > -0.01) return cashUsd(0)
  return usd < 0 ? `−${cashUsd(-usd)}` : `+${cashUsd(usd)}`
}

// largestCoin is the ticker of the dollar coin with the most held, summed
// over its networks: by dollar value, or by amount when none of it is
// priced. null with nothing held.
export function largestCoin (h: CashHolding): string | null {
  const totals = new Map<string, { usd: number, amount: number }>()
  for (const r of h.rows) {
    if (r.amount <= 0) continue
    const s = totals.get(r.ticker) ?? { usd: 0, amount: 0 }
    s.usd += r.usd ?? 0
    s.amount += r.amount
    totals.set(r.ticker, s)
  }
  let best: string | null = null
  let top = { usd: -1, amount: -1 }
  for (const [ticker, s] of Array.from(totals)) {
    if (s.usd > top.usd || (s.usd === top.usd && s.amount > top.amount)) {
      best = ticker
      top = s
    }
  }
  return best
}

// availableAmount is a row's available dollar value, or its available amount
// in coins without a rate.
export function availableAmount (r: CashRow): string {
  if (r.usd === null || r.amount <= 0) return `${formatCash(r.available, r.precision)} ${r.ticker}`
  return cashUsd(r.available / r.amount * r.usd)
}

/*
 * Other holdings
 */

// OtherCoins is what the wallet holds outside Cash that could be traded for
// dollars: its value, and the names of the holdings, most valuable first.
export interface OtherCoins {
  usd: number
  names: string[]
}

// tradeableUsd is the available value of a ticker group's variants that
// could each pay for a trade: wallets that run, tokens whose network has some
// of its fee coin, and balances worth at least MIN_TRADE_USD on their own.
// Each is valued with appBalanceUSD, as the swap form values the paying
// side, so a balance without a rate counts for nothing.
function tradeableUsd (ta: TickerAsset): number {
  let usd = 0
  for (const v of ta.variants) {
    const w = app.wallet(v.assetID)
    if (!w || !w.running || w.disabled || v.bal.available <= 0) continue
    if (v.token && cannotPayFee(v.assetID, null)) continue
    const value = appBalanceUSD(v.assetID)
    if (value >= MIN_TRADE_USD) usd += value
  }
  return usd
}

// otherCoins sums the holdings that a trade for dollars could be paid with:
// ticker groups outside Cash and Gold (gold has its own Sell), in wallets
// that run, each network's balance worth at least MIN_TRADE_USD at its own
// rate. A balance kept for network fees, or one without a price, is not
// offered.
export function otherCoins (): OtherCoins {
  const held = (app.tickerList ?? [])
    .filter(ta => !isCashTicker(ta) && ta.assetClass !== 'Gold')
    .map(ta => ({ ta, usd: tradeableUsd(ta) }))
    .filter(h => h.usd > 0)
    .sort((a, b) => b.usd - a.usd)
  return {
    usd: held.reduce((s, h) => s + h.usd, 0),
    names: held.map(h => h.ta.name)
  }
}

// LEFTOVER_USD is the value below which what stays lent after everything
// was taken out is a leftover.
export const LEFTOVER_USD = 0.01

// leftoverOnly reports whether all that is lent is a leftover: the lent
// coins together are worth less than one cent, with known prices and
// current readings, nothing else is in the lending account and nothing is
// on its way. Taking everything out leaves one: the request is signed for
// the balance the preview read, and the interest earned until it runs
// stays lent. A leftover doesn't count as lent for choosing Earn's page,
// for its rows, or for Cash and the Portfolio deciding that something is
// lent; totals, recorded interest, consent and taking money out don't
// change.
//
// The leftover grows with the balance and the time between the preview and
// the request (about $0.013 a minute on $100,000 at 7% a year), so a large
// take-out can leave more than LEFTOVER_USD, which then reads as lent.
export function leftoverOnly (h: CashHolding): boolean {
  const l = h.lending
  if (!l || !l.complete || l.state !== 'complete' || l.transit.length > 0 || l.markets.length === 0) return false
  if ((lending.ops ?? []).some(op => op.outcome === 'active')) return false
  // Anything else in the account, a listed coin that isn't cash, lent or
  // not, or an unlisted one, isn't a leftover.
  if (lending.unlisted().length > 0) return false
  for (const m of lending.markets()) {
    if (isCashMarket(m)) continue
    if ([m.lent, m.unlent, m.collateral, m.debt].some(a => a.status !== 'current' || hasAmount(a.amount))) return false
  }
  let usd = 0
  for (const m of l.markets) {
    if (m.status !== 'current' || m.lent === null || m.lentUsd === null || m.unlent === null || m.unlent > 0) return false
    const lm = lending.markets().find(x => x.tokenID === m.tokenID)
    if (!lm || lm.collateral.status !== 'current' || lm.debt.status !== 'current' || Number(lm.collateral.amount ?? 0) > 0 || Number(lm.debt.amount ?? 0) > 0) return false
    usd += m.lentUsd
  }
  return usd < LEFTOVER_USD
}
