import { useEffect, useState } from 'react'
import app from './application'
import t, { tplural, tvar } from './intl'
import Doc from './doc'
import { UnitInfo } from './registry'
import State from './state'
import { postJSON } from './http'
import { TickerAsset } from './assets'
import {
  DEFAULT_WEIGHT_UNIT, GOLD_BUY_TICKER, GoldContent, GoldHolding, GoldPosition, WeightUnit, WeightUnitID,
  defaultMode, goalName, goldContent, goldHolding, leafView, rungName, solidView, usdFromGrams, weightUnit
} from './gold'
import { IntentsAsset, IntentsSwap, StateExpired, StateFailed, StateQuoted, StateRefunded, StateSuccess, StateDepositFailed } from './intents'
import { availableAtoms, balanceUSD, cannotPayFee, feeAssetID } from './swap'

/*
 * The holding
 */

export function isGoldTicker (ta: TickerAsset): boolean {
  return ta.assetClass === 'Gold'
}

export function isGoldAsset (assetID: number): boolean {
  return app.user?.assets[assetID]?.assetClass === 'Gold'
}

// goldPositions lists one position per network variant of each Gold ticker.
export function goldPositions (): GoldPosition[] {
  const out: GoldPosition[] = []
  for (const ta of (app.tickerList ?? []).filter(isGoldTicker)) {
    const usdRate = app.tickerRate(ta.ticker) ?? 0
    for (const v of ta.variants) {
      const { available, locked, immature } = v.bal
      out.push({ ticker: ta.ticker, atomic: available + locked + immature, cFactor: v.cFactor, usdRate })
    }
  }
  return out
}

// heldGold is the holding over the Gold tickers with a balance, so a Gold
// ticker with no balance and no rate does not hide the dollar figures.
export function heldGold (): GoldHolding {
  return goldHolding(goldPositions().filter(p => p.atomic > 0))
}

// buyRate is the dollar rate of the token a purchase delivers, or 0.
export function buyRate (): number {
  return app.tickerRate(GOLD_BUY_TICKER) ?? 0
}

// usdForGrams prices grams of gold through the purchase token, or returns 0
// when that token has no rate.
export function usdForGrams (grams: number): number {
  const content = goldContent(GOLD_BUY_TICKER)
  const rate = buyRate()
  return content && rate > 0 ? usdFromGrams(grams, rate, content) : 0
}

// readStored is a stored gold preference, or null when nothing is stored or
// the stored text does not parse.
export function readStored (k: string): unknown {
  try {
    return State.fetchLocal(k)
  } catch {
    return null
  }
}

// writeStored stores a gold preference. A failed write (storage full or
// blocked) is dropped: the choice holds for this visit and is not
// remembered.
export function writeStored (k: string, v: unknown): void {
  try {
    State.storeLocal(k, v)
  } catch {
    // Not remembered.
  }
}

// useGoldUnit is the chosen weight unit, stored beside the theme. A stored
// value that is not a unit reads as the default unit.
export function useGoldUnit (): [WeightUnit, (id: WeightUnitID) => void] {
  const [id, setID] = useState<WeightUnitID>(() => {
    const stored = readStored(State.goldUnitLK)
    return weightUnit(typeof stored === 'string' ? stored : DEFAULT_WEIGHT_UNIT).id
  })
  const choose = (next: WeightUnitID) => {
    setID(next)
    writeStored(State.goldUnitLK, next)
  }
  return [weightUnit(id), choose]
}

/*
 * The token gold trades through
 */

// GoldToken is the wallet variant gold is bought and sold through: the
// purchase ticker on Ethereum.
export interface GoldToken {
  assetID: number
  cFactor: number
  decimals: number
  content: GoldContent
  // networkID is the parent chain, which pays the token's network fees.
  networkID: number
}

export function goldTradeToken (): GoldToken | null {
  const ta = app.tickerMap?.[GOLD_BUY_TICKER]
  const content = goldContent(GOLD_BUY_TICKER)
  const v = ta?.variants.find(v => v.token)
  if (!v?.token || !content) return null
  return { assetID: v.assetID, cFactor: v.cFactor, decimals: Math.round(Math.log10(v.cFactor)), content, networkID: v.token.networkID }
}

// goldTokenReady reports whether the token's wallet exists, so a purchase
// can deliver to it. Without it, Buy gold runs the activation dialog first.
export function goldTokenReady (): boolean {
  const tok = goldTradeToken()
  return Boolean(tok && app.wallet(tok.assetID))
}

/*
 * Fees
 */

// useSendFee is a wallet's standard send fee in the fee asset's atoms (the
// parent chain's for a token), fetched once per asset, or null until it
// arrives or when the wallet cannot estimate one. A zero rate is the
// wallet's report of no estimate.
export function useSendFee (assetID: number | null): number | null {
  const [fee, setFee] = useState<{ assetID: number, atoms: number } | null>(null)
  useEffect(() => {
    if (assetID === null || !app.wallet(assetID)) return
    let stale = false
    postJSON('/api/feestate', { assetID }).then(r => {
      if (!stale && r.ok && r.feeState?.rate > 0) setFee({ assetID, atoms: r.feeState.send ?? 0 })
    })
    return () => { stale = true }
  }, [assetID])
  return fee && fee.assetID === assetID ? fee.atoms : null
}

// feeUSD prices a fee in the fee asset's atoms, or returns 0 without a rate.
export function feeUSD (assetID: number, atoms: number): number {
  const fid = feeAssetID(assetID)
  const fa = app.user?.assets[fid]
  const rate = app.idRate(fid) ?? 0
  return fa && rate > 0 ? atoms / fa.unitInfo.conventional.conversionFactor * rate : 0
}

/*
 * Buying
 */

// GOAL_FEE_SHARE is the most a quick amount's estimated fees may be of the
// purchase, and FEE_SHARE_SHOWN the share above which the check step
// states the fees as a share.
export const GOAL_FEE_SHARE = 0.05
export const FEE_SHARE_SHOWN = 0.02

// MAX_GOALS bounds the goals goalQuickAmount looks through.
const MAX_GOALS = 40

export interface GoalAmount {
  // name is the goal as an object, e.g. "a king-size bed".
  name: string
  // grams is the purchase that reaches it.
  grams: number
  usd: number
}

// goalQuickAmount is the game's quick amount: the first goal past the
// holding whose purchase keeps the estimated fees under GOAL_FEE_SHARE of
// it. Goals follow the holding's comparison: leaf rungs below the solid
// switch, solid counts above it. It is null without a price, without a fee
// estimate (feeUsd null), or when no goal within MAX_GOALS qualifies.
export function goalQuickAmount (heldGrams: number, usdPerGram: number, feeUsd: number | null): GoalAmount | null {
  if (!(usdPerGram > 0) || feeUsd === null) return null
  let g = heldGrams
  for (let i = 0; i < MAX_GOALS; i++) {
    let name: string
    let toGo: number
    if (defaultMode(g) === 'leaf') {
      const next = leafView(g).next
      if (!next) return null
      name = next.kind === 'rung' ? rungName(next.rung) : goalName(next)
      toGo = next.toGoGrams
    } else {
      const next = solidView(g).next
      name = goalName(next)
      toGo = next.toGoGrams
    }
    if (!(toGo > 0)) return null
    const grams = g + toGo - heldGrams
    const usd = grams * usdPerGram
    if (feeUsd <= GOAL_FEE_SHARE * usd) return { name, grams, usd }
    // Step just past the goal, so the next view reports the goal after it.
    g += toGo * (1 + 1e-9) + 1e-12
  }
  return null
}

export type PayStatus = 'ok' | 'short' | 'gas'

export interface PayOption {
  asset: IntentsAsset
  usd: number
  status: PayStatus
  // feeTicker names the coin a 'gas' option lacks, e.g. "ETH".
  feeTicker: string
}

// payOptions lists the wallet's assets with a route to gold and a balance,
// largest value first. needUsd is the purchase at fiat rates, and
// allowanceBps the slippage allowance a purchase by weight may pay on top.
// A token whose parent chain has no coin for the deposit's network fee is
// 'gas'; an asset worth less than the purchase is 'short'.
export function payOptions (assets: IntentsAsset[], goldAssetID: number, needUsd: number, allowanceBps: number): PayOption[] {
  const need = needUsd * (1 + allowanceBps / 10000)
  return assets
    .filter(a => a.walletReady && a.assetID !== goldAssetID && !isGoldAsset(a.assetID) && availableAtoms(a.assetID) > 0)
    .map(a => {
      const usd = balanceUSD(a)
      const fid = feeAssetID(a.assetID)
      const feeTicker = app.user?.assets[fid]?.unitInfo.conventional.unit ?? ''
      let status: PayStatus = 'ok'
      if (fid !== a.assetID && cannotPayFee(a.assetID, null)) status = 'gas'
      else if (usd < need) status = 'short'
      return { asset: a, usd, status, feeTicker }
    })
    .sort((a, b) => b.usd - a.usd)
}

/*
 * Selling
 */

// paidInOptions splits the assets a sale can pay out in: the ready wallets,
// largest value first, and the rest of the catalog for "Something else",
// by symbol.
export function paidInOptions (assets: IntentsAsset[], goldAssetID: number): { ready: IntentsAsset[], other: IntentsAsset[] } {
  const usable = assets.filter(a => a.assetID !== goldAssetID && !isGoldAsset(a.assetID))
  return {
    ready: usable.filter(a => a.walletReady).sort((a, b) => balanceUSD(b) - balanceUSD(a)),
    other: usable.filter(a => !a.walletReady).sort((a, b) => a.symbol.localeCompare(b.symbol))
  }
}

// otherFunds reports whether the wallet holds anything besides gold and the
// chain coin it lacks, which a swap into that coin could spend.
export function otherFunds (assets: IntentsAsset[], feeAsset: number): boolean {
  return assets.some(a => a.walletReady && a.assetID !== feeAsset && !isGoldAsset(a.assetID) && availableAtoms(a.assetID) > 0)
}

/*
 * Progress
 */

// TradeStage is where a gold swap stands: the payment not yet sent, the
// payment sent and swapping, and arrived. The other outcomes are the
// terminal states that are not arrival.
export type TradeStage = 'sending' | 'swapping' | 'arrived' | 'refunded' | 'failed' | 'expired'

export function tradeStage (s: IntentsSwap): TradeStage {
  switch (s.state) {
    case StateSuccess: return 'arrived'
    case StateRefunded: return 'refunded'
    case StateFailed:
    case StateDepositFailed: return 'failed'
    case StateExpired: return 'expired'
    case StateQuoted: return 'sending'
  }
  return s.depositTxID ? 'swapping' : 'sending'
}

// feeShare is the fees and spread of a trade as a share of what is paid:
// the dollars paid, less the dollars received at fiat rates, plus the
// network fee, over the dollars paid. It is 0 without a price.
export function feeShare (payUsd: number, getUsd: number, networkFeeUsd: number): number {
  if (!(payUsd > 0) || !(getUsd > 0)) return 0
  return Math.max(0, (payUsd - getUsd + networkFeeUsd) / payUsd)
}

/*
 * Entry
 */

// parseAmount reads a typed amount, with a comma or a point for decimals,
// as a non-negative number, or 0 when it is not one.
export function parseAmount (text: string): number {
  const v = Number(text.replace(',', '.'))
  return Number.isFinite(v) && v > 0 ? v : 0
}

// AMOUNT_PATTERN is what an amount field accepts while typing.
export const AMOUNT_PATTERN = /^\d*[.,]?\d*$/

// plainWeight is a weight in a unit as plain input text, four significant
// figures rounded in the given direction, without grouping: the value an
// amount field takes from a quick amount.
export function plainWeight (grams: number, unit: WeightUnit, rounding: 'floor' | 'ceil'): string {
  const x = grams / unit.grams
  if (!(x > 0)) return ''
  const digits = Math.max(0, 3 - Math.floor(Math.log10(x)))
  const f = Math.pow(10, digits)
  const scaled = rounding === 'ceil' ? Math.ceil(x * f - 1e-9) : Math.floor(x * f + 1e-9)
  return (scaled / f).toFixed(digits)
}

// aboutTime states a swap's estimated time in plain words: "under a
// minute", "about 2 minutes", "about an hour".
export function aboutTime (seconds: number): string {
  if (seconds < 45) return t('gold_trade_under_minute')
  const minutes = Math.round(seconds / 60)
  if (minutes < 90) return tplural('gold_trade_minutes', Math.max(1, minutes), { n: String(Math.max(1, minutes)) })
  const hours = Math.round(minutes / 60)
  return tplural('gold_trade_hours', hours, { n: String(hours) })
}

/*
 * Amounts
 */

// isCash reports whether an asset is of the Cash class (stablecoins), whose
// amounts the gold dialogs show to the cent.
export function isCash (assetID: number): boolean {
  return app.user?.assets[assetID]?.assetClass === 'Cash'
}

// tradeAmount formats an amount of the asset a trade pays or receives, with
// its ticker. Cash shows two decimals, rounded up for what is paid and down
// for what is received, so every figure in a series agrees; other assets
// show their exact amount. Requests keep the exact atoms.
export function tradeAmount (atoms: number, assetID: number, ticker: string, rounding: 'ceil' | 'floor', ui?: UnitInfo): string {
  const unitInfo = ui ?? app.user?.assets[assetID]?.unitInfo
  if (!unitInfo) return `${atoms} ${ticker}`
  if (!isCash(assetID)) return `${Doc.formatCoinValue(atoms, unitInfo)} ${ticker}`
  const cf = unitInfo.conventional.conversionFactor
  const cents = rounding === 'ceil' ? Math.ceil(atoms * 100 / cf - 1e-9) : Math.floor(atoms * 100 / cf + 1e-9)
  const text = (cents / 100).toLocaleString(app.lang || undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  return `${text} ${ticker}`
}

// PRICING_ALLOWANCE_BPS is the margin a purchase by weight adds, beyond the
// slippage allowance and the service fee, when deciding whether an asset can
// cover it, since the sized payment is priced by quote and not by fiat rate.
export const PRICING_ALLOWANCE_BPS = 50

/*
 * Service refusals
 */

// MINIMUM_REFUSAL matches the swap service's refusal of an amount below its
// minimum ("Amount is too low for bridge, try at least …").
const MINIMUM_REFUSAL = /amount is too low/i

// refusalText words a quote error for the holder. The service's minimum
// refusal gets a plain line; any other text passes through, so a changed
// service message reads as before.
export function refusalText (err: string): string {
  if (MINIMUM_REFUSAL.test(err)) return t("That's less than the smallest amount the swap service takes. Try a larger amount.")
  return tvar("The swap service can't do this one right now: {{ reason }}", { reason: err })
}
