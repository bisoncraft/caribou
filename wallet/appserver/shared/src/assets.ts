import {
  AssetClass,
  UnitInfo,
  SupportedAsset,
  WalletInfo
} from './registry'
import app from './application'
import t from './intl'
import { LendingMarket, countedValue, lending, lentOf, marketHeld, marketsFor, unlentOf, valueOf } from './lending'
import { TotalRule, coinRule, missingNote } from './totals'

// AssetVariant is one (asset, network) deployment — e.g. USDC-on-Ethereum.
// A TickerAsset groups all variants sharing a normalized ticker.
export class AssetVariant {
  assetID: number
  symbol: string
  ui: UnitInfo
  ticker: string
  token?: {
    networkMade: boolean
    networkID: number
    feeUI: UnitInfo
  }

  constructor (a: SupportedAsset) {
    const { id: assetID, symbol, token, unitInfo: ui, unitInfo: { conventional: { unit: ticker } } } = a
    this.assetID = assetID
    this.ticker = ticker
    this.symbol = symbol
    this.ui = ui
    if (token) {
      this.token = {
        networkID: token.networkID,
        feeUI: app.unitInfo(token.networkID),
        networkMade: Boolean(app.user.assets[token.networkID]?.wallet)
      }
    }
  }

  // cFactor is the variant's conventional conversion factor (atomic units per
  // whole unit).
  get cFactor () {
    return this.ui.conventional.conversionFactor
  }

  // bal is the wallet's own live balance, for what can be spent: pickers,
  // Max and fee checks. It is zero when the wallet has reported none.
  get bal () {
    return app.user?.assets[this.assetID]?.wallet?.balance ?? { available: 0, locked: 0, immature: 0 }
  }

  // pairBal is the balance totals are worked out from: from the lending pair
  // once lending is in use, so that every figure of a total comes from one
  // read (see lending.ts), and the wallet's own otherwise. Totals and the
  // rows that add up to them use it, never what can be spent. It is zero
  // when none is known; see walletBalance for whether one is.
  get pairBal () {
    return walletBalance(this.assetID) ?? { available: 0, locked: 0, immature: 0 }
  }

  // balanceKnown reports whether the variant's wallet has a balance for
  // totals, or has no wallet. A row without one shows a dash, never zero.
  get balanceKnown (): boolean {
    return !app.wallet(this.assetID) || walletBalance(this.assetID) !== undefined
  }

  updateTokenNetworkMade () {
    if (!this.token) return false
    this.token.networkMade = Boolean(app.user.assets[this.token.networkID].wallet)
  }
}

export class TickerAsset {
  ticker: string // normalized e.g. WETH -> ETH
  name: string
  // assetClass is the class of the first variant. The backend gives every
  // member of a ticker group the same class.
  assetClass: AssetClass
  hasWallets: boolean
  variants: AssetVariant[]
  variantLookup: Record<number, AssetVariant>
  isMultiNet: boolean
  hasTokens: boolean

  constructor (a: SupportedAsset) {
    this.ticker = normalizedTicker(a)
    this.name = a.name
    this.assetClass = a.assetClass
    this.variants = []
    this.variantLookup = {}
    this.addVariant(a)
  }

  addVariant (a: SupportedAsset) {
    const { wallet: w, token } = a
    if (a.assetClass !== this.assetClass) {
      console.error(`asset ${a.symbol} has class ${a.assetClass}, but its ticker group ${this.ticker} has class ${this.assetClass}`)
    }
    this.hasTokens = this.hasTokens || Boolean(token)
    const v = new AssetVariant(a)
    this.hasWallets = this.hasWallets || Boolean(w) || Boolean(v.token?.networkMade)
    this.variants.push(v)
    this.variantLookup[a.id] = v
    this.variants.sort((a: AssetVariant, b: AssetVariant) => {
      if (a.token && !b.token) return 1
      if (!a.token && b.token) return -1
      // Variants of an all-token group share a conventional ticker, so tie-break
      // on assetID for a stable, deterministic ordering across app restarts (the
      // variants render as the per-network balance breakdown).
      const byTicker = a.ticker.localeCompare(b.ticker)
      return byTicker !== 0 ? byTicker : a.assetID - b.assetID
    })
    this.isMultiNet = this.variants.length > 1
  }

  walletInfo (): WalletInfo | undefined {
    for (const { assetID } of this.variants) {
      const { info } = app.asset(assetID)
      if (info) return info
    }
  }

  updateHasWallets () {
    for (const v of this.variants) {
      v.updateTokenNetworkMade()
      const { assetID, token } = v
      if (app.wallet(assetID) || token?.networkMade) {
        this.hasWallets = true
        return
      }
    }
  }

  /*
   * blockchainWallet returns the assetID and wallet for the blockchain for
   * which this ticker is a native asset, if it exists.
   */
  blockchainWallet () {
    for (const { assetID } of this.variants) {
      const { wallet, token } = app.asset(assetID)
      if (!token) return { assetID, wallet }
    }
  }

  // avail, locked, immature, and total report the group's balance as conventional
  // (whole-unit) numbers, summed across network variants, from the balances
  // totals are worked out from (AssetVariant.pairBal). Each variant is divided
  // by its own conversion factor before summing, so the result is directly
  // displayable and priceable (multiply by xcRate for fiat) and stays correct
  // regardless of whether variants share a conversion factor.
  get avail () {
    return this.variants.reduce((sum: number, v: AssetVariant) => sum + v.pairBal.available / v.cFactor, 0)
  }

  // spendable is what the group's wallets can spend now, from their own live
  // balances (AssetVariant.bal), in whole coins. Send offers it.
  get spendable () {
    return this.variants.reduce((sum: number, v: AssetVariant) => sum + v.bal.available / v.cFactor, 0)
  }

  get immature () {
    return this.variants.reduce((sum: number, v: AssetVariant) => sum + v.pairBal.immature / v.cFactor, 0)
  }

  get locked () {
    return this.variants.reduce((sum: number, v: AssetVariant) => sum + v.pairBal.locked / v.cFactor, 0)
  }

  // total includes the value of the group's lending markets, which avail
  // never does. Money on its way between a wallet and the lending account is
  // in neither. While the lending value is withheld or can't be read, total
  // is only the known part: screens show shownTotal.
  get total () {
    return this.walletTotal + this.lendingValue
  }

  // walletTotal is what the group's wallets hold, spendable or not.
  get walletTotal () {
    return this.variants.reduce((sum: number, v: AssetVariant) => {
      const { available, locked, immature } = v.pairBal
      return sum + (available + locked + immature) / v.cFactor
    }, 0)
  }

  // rule is how the group's total is shown (totals.ts).
  get rule (): TotalRule {
    return coinRule(this)
  }

  // totalComplete reports whether the group's total is complete, so that
  // shares of it and of the portfolio may be given.
  get totalComplete (): boolean {
    return this.rule.state === 'complete'
  }

  // balancesKnown reports whether every wallet of the group has a balance
  // to count.
  get balancesKnown (): boolean {
    return this.variants.every(v => v.balanceKnown)
  }

  // shownTotal is the total a screen shows, in whole coins, as the rule
  // gives it: the total when complete, the last complete total while the
  // lending side is withheld, the known part when something is left out; or
  // null when there is none and a note stands in its place (coinTotalNote).
  get shownTotal (): number | null {
    return this.rule.shown
  }

  // sortTotal orders the group among the others without moving it while its
  // total is incomplete: the shown total, or with none, or while lending
  // leaves part of it out, the known parts added up. It is used only for
  // sorting.
  get sortTotal (): number {
    const shown = this.shownTotal
    if (shown !== null && !this.rule.byLending) return shown
    return this.walletTotal + this.knownLendingMarkets.reduce((sum, m) => {
      const v = valueOf(m)
      return sum + (v !== null ? v : (lentOf(m) ?? 0) + (unlentOf(m) ?? 0))
    }, 0)
  }

  // lendingMarkets lists the lending markets joined to the group by their
  // fiat ticker.
  get lendingMarkets (): LendingMarket[] {
    return marketsFor(this.ticker)
  }

  // lendingValue is what the group's lending markets add to its total, in
  // whole coins: each market's value (countedValue), never its parts added
  // up. A value that is withheld, was never read, or may also be counted in
  // a wallet counts nothing here, and the total is then incomplete. While
  // the lending records can't be read, nothing is counted: a position read
  // earlier may overlap the balances now.
  get lendingValue (): number {
    return this.lendingMarkets.reduce((sum, m) => sum + countedValue(m), 0)
  }

  // lent is the group's lent amount in whole coins, or null when a held
  // market's is not known; unlent is what sits in the lending account
  // without being lent.
  get lent (): number | null {
    let sum = 0
    for (const m of this.lendingMarkets.filter(marketHeld)) {
      const v = lentOf(m)
      if (v === null) return null
      sum += v
    }
    return sum
  }

  get unlent (): number {
    return this.lendingMarkets.reduce((sum, m) => sum + (unlentOf(m) ?? 0), 0)
  }

  // knownLendingMarkets lists the group's markets from the pair, or while the
  // lending records can't be read, from the last summary read.
  get knownLendingMarkets (): LendingMarket[] {
    if (lending.state() !== 'error') return this.lendingMarkets
    return (lending.known?.markets ?? []).filter(m => m.fiatTicker === this.ticker)
  }

  // hasLending reports whether the group has money lent, in the lending
  // account or on its way, so that it is shown without a wallet. While the
  // records can't be read, the last summary read decides.
  get hasLending (): boolean {
    return lending.inUse && this.knownLendingMarkets.some(marketHeld)
  }

  // precision is the number of fractional digits needed to render the group's
  // conventional balances losslessly: the maximum across variants, since a
  // variant with a larger conversion factor can contribute a quantity the
  // others cannot represent. Pair it with Doc.formatConventionalValue.
  get precision () {
    return this.variants.reduce((max: number, v: AssetVariant) => Math.max(max, Math.round(Math.log10(v.cFactor))), 0)
  }

  get xcRate () {
    return app.tickerRate(this.ticker)
  }
}

// walletBalance is an asset's balance for totals: the lending pair's while
// lending is used, the wallet's own otherwise, or undefined when none has
// been reported.
export function walletBalance (assetID: number) {
  if (lending.pairInUse()) return lending.balance(assetID)
  return app.user?.assets[assetID]?.wallet?.balance
}

export function normalizedTicker (a: SupportedAsset): string {
  return a.tickerGroup || a.unitInfo.conventional.unit
}

/*
 * compareByFiatValue orders TickerAssets by descending fiat value — the
 * portfolio table's row order. Assets without a known rate count as zero;
 * ties keep their original relative order (Array.prototype.sort is stable).
 */
export function compareByFiatValue (a: TickerAsset, b: TickerAsset): number {
  return b.sortTotal * (b.xcRate ?? 0) - a.sortTotal * (a.xcRate ?? 0)
}

// coinTotalNote says why a group's total isn't shown as it stands: what
// the sum leaves out or counts as of an older reading, or that it is the
// last full amount while the lending value is checked. '' when the total is
// complete.
export function coinTotalNote (ta: TickerAsset): string {
  const r = ta.rule
  if (r.state === 'partial') return missingNote(r)
  return r.state === 'withheld' ? t('Last full amount') : ''
}

// networkID is the asset whose wallet settles a variant: the parent network for
// tokens, the asset itself for natives. Token activation, deposit addresses and
// fee assets all resolve through it.
export function networkID (v: AssetVariant): number {
  return v.token ? v.token.networkID : v.assetID
}

// networkAsset is the SupportedAsset for a variant's settlement network, or
// undefined when user state is not loaded.
export function networkAsset (v: AssetVariant) {
  return app.user?.assets[networkID(v)]
}

// isVariantActive reports whether the variant's own wallet exists, which is
// what receiving to it or sending from it requires. Token wallets are created
// alongside their network wallet, so for a token this normally coincides with
// the network wallet existing; a token whose own wallet is missing (a creation
// that failed and is self-healed at the next start) must not pass as active,
// since nothing can serve its deposit address or trust-line state.
export function isVariantActive (v: AssetVariant): boolean {
  return Boolean(app.user?.assets[v.assetID]?.wallet)
}

// NetworkAssetRef identifies one asset that settles on a network, carrying just
// enough to render a logo and label.
export interface NetworkAssetRef {
  assetID: number
  ticker: string
}

// NetworkSummary describes one settlement network — a native blockchain asset —
// and the assets that settle on it. supportedAssets lists the native asset
// first, followed by its tokens sorted by ticker; assetCount is its length.
export interface NetworkSummary {
  nativeAssetID: number
  name: string
  ticker: string
  // symbol is the native asset's bip symbol (e.g. "polygon", "hype"), used as
  // the URL path for the network view.
  symbol: string
  assetCount: number
  activated: boolean
  supportedAssets: NetworkAssetRef[]
}

// summarizeNetwork builds the NetworkSummary for one native asset, collecting
// the tokens that settle on it from the full asset map. supportedAssets lists
// the native asset first, then its tokens sorted by ticker.
function summarizeNetwork (a: SupportedAsset, assets: Record<number, SupportedAsset>): NetworkSummary {
  const tokens: NetworkAssetRef[] = []
  for (const t of Object.values(assets)) {
    if (t.token?.networkID === a.id) tokens.push({ assetID: t.id, ticker: t.unitInfo.conventional.unit })
  }
  tokens.sort((x, y) => x.ticker.localeCompare(y.ticker))
  const supportedAssets = [{ assetID: a.id, ticker: a.unitInfo.conventional.unit }, ...tokens]
  return {
    nativeAssetID: a.id,
    name: a.name,
    ticker: a.unitInfo.conventional.unit,
    symbol: a.symbol,
    assetCount: supportedAssets.length,
    activated: Boolean(a.wallet),
    supportedAssets
  }
}

// networkList enumerates the settlement networks. A network corresponds to a
// native asset (one without a token); tokens are grouped under their parent
// network rather than listed as networks of their own. The list is sorted
// alphabetically by name for a stable ordering across renders.
export function networkList (): NetworkSummary[] {
  const assets = app.user?.assets ?? {}
  const networks = Object.values(assets).filter(a => !a.token).map(a => summarizeNetwork(a, assets))
  networks.sort((x, y) => x.name.localeCompare(y.name))
  return networks
}

// networkSummary returns the summary for a single network by its native asset
// ID, or undefined when the ID is not a known native asset.
export function networkSummary (nativeAssetID: number): NetworkSummary | undefined {
  const assets = app.user?.assets ?? {}
  const a = assets[nativeAssetID]
  return a && !a.token ? summarizeNetwork(a, assets) : undefined
}

// networkBySymbol returns the summary for a network by its native asset's bip
// symbol (e.g. "polygon", "hype"), or undefined when no such network exists.
export function networkBySymbol (symbol: string): NetworkSummary | undefined {
  const assets = app.user?.assets ?? {}
  const a = Object.values(assets).find(x => !x.token && x.symbol === symbol)
  return a ? summarizeNetwork(a, assets) : undefined
}

// ActivateLabels words an asset activation for a caller that names its
// purpose: one line of description and the two buttons.
export interface ActivateLabels {
  note: string
  cancel: string
  confirm: string
}
