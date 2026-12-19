// Adding money to the lending pool: the Add money dialog as figures, wording
// and state, with no layout. The desktop dialog renders it.
//
// The amount step makes no lending request. Its figures come from the
// balances, the public rates and the pool's state, none of which carries a
// wallet address. The first preview, after Continue, is the first request
// that does.
//
// A preview carries an approval, previewID, made by the server for the exact
// figures it shows. Execute sends only that ID and the password. An execute
// answer is an operation, a refusal (the approval is used up and started
// nothing), or anything else, which says nothing about the approval: the
// dialog then asks again with the same ID until an operation or a refusal
// comes back, and offers no new transfer meanwhile. See docs/rhea-lending.md,
// "Approvals and execute answers".

import { useEffect, useState } from 'react'
import t, { tvar } from './intl'
import app from './application'
import Doc from './doc'
import { CASH_TICKER, CashRow, cashRows, cashUsd, cashUsdApprox, formatCash, lendsTicker } from './cash'
import {
  LendingOp, OpSupply, OpSweep, OpWithdraw, conventional, couldMakeMonthly, currentRate, lending, projectionRate
} from './lending'
import { marketTicker, opCoins } from './lendingFeed'
import { formatRate } from './cashView'
import { formatSig, formatUsd } from './gold'
import { SLOW_MS, agoText, marketClosed, opMoved, startProjection } from './earnPage'
import { availableAtoms } from './swap'
import { returnedText } from './refunds'
import { amountExample, amountText, numberLocales, pointText } from './amount'
import {
  INTO_POOL, OpenTransfer, REASON_POOL_CLOSED, REASON_POOL_FULL, REFUSED_BUSY, REFUSED_TOO_SMALL, REFUSED_UNAVAILABLE, RefusalDetails,
  TransferSpec, capitalized, detailsOf, forgetOpen, goneText, openTransfer, slideKey, useTransfer
} from './transfer'

export {
  REFUSED_PREVIEW_AGAIN, REFUSED_TOO_SMALL, REFUSED_BUSY, WRONG_PASSWORD, PREVIEW_REFRESH_MS, PREVIEW_FRESH_MS, RETRY_MS,
  EXECUTE_TIMEOUT_MS, SETTLE_TIMEOUT_MS, PREVIEW_TIMEOUT_MS, FOLLOW_MS, executeAnswer, noAnswerText, settledText, apiErrorText, mergeShown
} from './transfer'
export type { ExecuteAnswer } from './transfer'
export { agoText, marketTicker }

// PAYBACK_NOTE_DAYS is how long interest may take to cover the cost before
// the check step says so.
export const PAYBACK_NOTE_DAYS = 60

const DEPOSIT_FAILED = 'DEPOSIT_FAILED'
const REFUNDED = 'REFUNDED'

/*
 * The server's answers
 */

// SupplyFeeLine is a fee in the market's coin (wallet/core RheaFeeLine).
export interface SupplyFeeLine {
  tokenID: string
  symbol: string
  decimals: number
  amount?: string
  usd: string
  oneTime: boolean
  unavailable?: string
}

// SupplyPreview is the answer to /api/rhea/supply/preview (wallet/core
// RheaSupplyPreview). Market amounts are strings of the market token's base
// units, at decimals.
export interface SupplyPreview {
  sourceAssetID: number
  tokenID: string
  symbol: string
  decimals: number
  atomsIn: number
  amountInUSD: string
  delivered: string
  minDelivered: string
  amountOutUSD: string
  creating: boolean
  belowCreationMinimum?: boolean
  creationFee?: SupplyFeeLine
  creationMinimum?: { amount: string, usd: string }
  minSupplied: string
  // caribouFee is Caribou's part of the swap, in source atoms; absent when
  // the quote has no entry for Caribou.
  caribouFee?: { bps: number, amount: string, usd?: string }
  // networkFee is the wallet's estimate for this deposit; absent when the
  // wallet gave none, which is unknown, not free.
  networkFee?: { assetID: number, amount: number, usd?: string }
  // feeShort is set when the coin that pays the network fee doesn't cover
  // it. The fee shown is then the wallet's estimate without its balance
  // checks.
  feeShort?: boolean
  previewID: string
  ops: LendingOp[]
  preparing: boolean
  timeEstimate: number
}

// SupplyInputs are what a preview is asked for.
export interface SupplyInputs {
  sourceAssetID: number
  tokenID: string
  atoms: number
}

export function sameInputs (a: SupplyInputs | null, b: SupplyInputs | null): boolean {
  return Boolean(a && b && a.sourceAssetID === b.sourceAssetID && a.tokenID === b.tokenID && a.atoms === b.atoms)
}

// refusalText says what a refusal means for the dialog. Every refusal
// started nothing. A pool that isn't taking money is worded from the code
// and its reason, as the check step words it (poolText).
export function refusalText (code: number, details?: RefusalDetails): string {
  switch (code) {
    case REFUSED_TOO_SMALL:
      return t("That's too little to lend, so nothing was sent.")
    case REFUSED_BUSY:
      return t('Another transfer was being prepared, so nothing was sent. Check the figures again in a moment.')
    case REFUSED_UNAVAILABLE:
      switch (details?.reason) {
        case REASON_POOL_CLOSED:
          return t("The lending pool isn't taking new money right now, so nothing was sent.")
        case REASON_POOL_FULL:
          return t("The lending pool is full right now and can't take this money, so nothing was sent.")
      }
  }
  return t('Something changed since these figures were checked, so nothing was sent. Check the new figures, then confirm again.')
}

// poolText words a refusal for a pool that isn't taking money, in the
// words the dialog for money that isn't earning uses, or '' for any other
// refusal.
function poolText (code: number, details?: RefusalDetails): string {
  if (code !== REFUSED_UNAVAILABLE) return ''
  switch (details?.reason) {
    case REASON_POOL_CLOSED:
      return t("The lending pool isn't taking new money right now.")
    case REASON_POOL_FULL:
      return t("The lending pool is full right now and can't take this money.")
  }
  return ''
}

// PreviewProblem is why the check step has no figures: a line, and the
// server's own text below it in small type, or ''.
export interface PreviewProblem {
  lead: string
  detail: string
  // tooSmall is set for an amount below the swap service's minimum.
  tooSmall: boolean
}

// previewProblem words a failed preview. The codes are read, never the
// text: busy while the first transfer opens the lending account, too
// small for the swap service, whose message names its minimum, and a pool
// that isn't taking money. Any other error keeps the server's text, with a
// capital first letter.
export function previewProblem (r: any): PreviewProblem {
  const msg = typeof r?.msg === 'string' ? capitalized(r.msg) : ''
  const code = typeof r?.code === 'number' ? r.code : 0
  switch (code) {
    case REFUSED_BUSY:
      return { lead: t("Your first transfer is still opening your lending account. You can add more once that's done."), detail: '', tooSmall: false }
    case REFUSED_TOO_SMALL:
      return { lead: t("That's less than the swap service takes."), detail: msg, tooSmall: true }
  }
  const pool = poolText(code, detailsOf(r))
  if (pool) return { lead: pool, detail: '', tooSmall: false }
  return { lead: t("Couldn't work out the figures."), detail: msg || t('Trying again shortly.'), tooSmall: false }
}

/*
 * Amounts
 */

// toAtoms converts an amount typed in whole coins, in the locale's form, to
// atoms, exactly, or null for text that isn't an amount, has more decimals
// than the coin, or is beyond the exact range of a number.
export function toAtoms (typed: string, decimals: number, locales: string[] = numberLocales): number | null {
  const s = pointText(typed, locales)
  if (s === null) return null
  const m = /^(\d*)(?:\.(\d*))?$/.exec(s)
  if (!m || (m[1] === '' && (m[2] ?? '') === '')) return null
  const frac = m[2] ?? ''
  if (frac.length > decimals) return null
  const n = Number((m[1] || '0') + frac.padEnd(decimals, '0'))
  return Number.isSafeInteger(n) ? n : null
}

// writeLikeText says how to write an amount, with an example in the
// locale's form.
export function writeLikeText (): string {
  return tvar('Write the amount like {{ example }}.', { example: amountExample() })
}

// plainAmount renders atoms as a plain decimal string for an amount field:
// no grouping, no trailing zeros.
export function plainAmount (atoms: number, decimals: number): string {
  if (atoms <= 0) return ''
  const s = String(atoms).padStart(decimals + 1, '0')
  if (decimals === 0) return s
  const whole = s.slice(0, s.length - decimals)
  const frac = s.slice(s.length - decimals).replace(/0+$/, '')
  return frac ? `${whole}.${frac}` : whole
}

export function decimalsOf (cf: number): number {
  return Math.round(Math.log10(cf))
}

// usdOf parses a dollar figure from the server, or null.
export function usdOf (s: string | undefined): number | null {
  if (s === undefined || s === '') return null
  const v = Number(s)
  return Number.isFinite(v) ? v : null
}

// costText formats a cost. One of zero or less, as a swap that delivers
// more than it takes can be, is "less than $0.01".
export function costText (usd: number): string {
  return usd < 0.01 ? t('less than $0.01') : formatUsd(usd, 'ceil')
}

// rateTicker is the ticker group an asset is priced and grouped by.
export function groupOf (assetID: number): string {
  const a = app.user?.assets[assetID]
  return a ? a.tickerGroup || a.unitInfo.conventional.unit : ''
}

/*
 * The check step's figures
 */

// SwapCostInputs are a swap's two sides: the coins that go in, the coins
// that come out when they are the same coin (else null), the one price of
// that coin, and the quote's two dollar values.
export interface SwapCostInputs {
  inCoins: number
  outCoins: number | null
  sameCoin: boolean
  price: number | null
  inUSD: number | null
  outUSD: number | null
}

// swapCost is a swap's cost, the same rule for adding money, taking it out
// and sending on unlent money. The same coin on both sides: the difference
// in coins, at its one price. Two coins: the difference of the quote's two
// dollar values, which must both be known and above zero. A difference of
// zero or less is kept as it is; a missing value makes the cost unknown.
export function swapCost (o: SwapCostInputs): { coins: number | null, usd: number | null } {
  if (o.sameCoin && o.outCoins !== null) {
    const c = o.inCoins - o.outCoins
    return { coins: c, usd: o.price === null ? null : c * o.price }
  }
  const known = o.inUSD !== null && o.inUSD > 0 && o.outUSD !== null && o.outUSD > 0
  return { coins: null, usd: known ? o.inUSD! - o.outUSD! : null }
}

// CoinFigure is an amount in coins with its dollar value at the one price the
// dialog uses for that coin, or null without one.
export interface CoinFigure {
  coins: number
  ticker: string
  precision: number
  usd: number | null
  // exact is the amount as exact digits (exactCoins), when it was made from
  // base units: coinText shows it in full rather than rounded.
  exact?: string
}

export interface SupplyFigures {
  putIn: CoinFigure
  // startsEarning is about what the swap delivers less the opening cost.
  startsEarning: CoinFigure | null
  // minimum is the least the swap must deliver, before the opening cost.
  minimum: CoinFigure | null
  // swap is the swap's cost: in coins when the coin is the same on both
  // sides (coins set), otherwise from the quote's dollar values.
  swap: { coins: number | null, ticker: string, precision: number, usd: number | null }
  // caribouUsd is Caribou's part of the swap's cost, or null when the quote
  // names none.
  caribouUsd: number | null
  caribouBps: number | null
  // opening is the one-time cost of opening the lending account, or null
  // when this supply opens none.
  opening: CoinFigure | null
  // network is the network fee estimate, or null when it isn't known.
  network: (CoinFigure & { assetID: number, atoms: number }) | null
  // totalUsd is the whole cost, or null while any part of it isn't known.
  totalUsd: number | null
  // belowMinimum is the least a first supply may deliver, when this one
  // delivers less.
  belowMinimum: CoinFigure | null
  // paybackDays is how long interest on what starts earning takes to cover
  // the cost at the 30-day average, or null without one.
  paybackDays: number | null
}

// supplyFigures works out the check step's figures from a preview. Each coin
// has one price: the market coin's is the quote's own, from what it delivers
// and that amount's dollar value; the source coin's is the same when it is
// the same coin, and the quote's dollar value of the input otherwise. Every
// line in the market coin, the opening cost included, uses the market
// coin's price.
export function supplyFigures (p: SupplyPreview, market: string): SupplyFigures {
  const src = app.user?.assets[p.sourceAssetID]
  const srcCF = src?.unitInfo.conventional.conversionFactor ?? 1
  const srcTicker = src?.unitInfo.conventional.unit ?? ''
  const srcPrecision = decimalsOf(srcCF)
  const inCoins = p.atomsIn / srcCF
  const coins = (amount: string | undefined) => conventional(amount, p.decimals)
  const delivered = coins(p.delivered)
  const outUSD = usdOf(p.amountOutUSD)
  const inUSD = usdOf(p.amountInUSD)
  const fallback = app.tickerRate(market) ?? 0
  const sameCoin = groupOf(p.sourceAssetID) === market
  const inPrice = inUSD !== null && inUSD > 0 && inCoins > 0 ? inUSD / inCoins : null
  // The same coin has one price, the input's when the quote gives it: the
  // larger figure, so the least changed by the quote's rounding.
  let marketPrice = delivered && delivered > 0 && outUSD !== null && outUSD > 0 ? outUSD / delivered : fallback > 0 ? fallback : null
  if (sameCoin && inPrice !== null) marketPrice = inPrice
  let srcPrice: number | null
  if (sameCoin) srcPrice = marketPrice
  else if (inPrice !== null) srcPrice = inPrice
  else srcPrice = (app.tickerRate(groupOf(p.sourceAssetID)) ?? 0) > 0 ? app.tickerRate(groupOf(p.sourceAssetID)) : null
  const times = (c: number, price: number | null): number | null => price === null ? null : c * price
  const inMarket = (c: number | null): CoinFigure | null =>
    c === null ? null : { coins: c, ticker: market, precision: p.decimals, usd: times(c, marketPrice) }

  const putIn: CoinFigure = { coins: inCoins, ticker: srcTicker, precision: srcPrecision, usd: times(inCoins, srcPrice) }

  // The swap's cost is counted before the opening cost.
  const swap: SupplyFigures['swap'] = {
    ...swapCost({ inCoins, outCoins: delivered, sameCoin, price: marketPrice, inUSD, outUSD }),
    ticker: market,
    precision: p.decimals
  }

  let opening: CoinFigure | null = null
  let openingKnown = true
  if (p.creating) {
    const fee = p.creationFee
    const c = fee && !fee.unavailable ? conventional(fee.amount, fee.decimals) : null
    if (c === null) openingKnown = false
    else opening = { coins: c, ticker: market, precision: p.decimals, usd: times(c, marketPrice) }
  }

  let network: SupplyFigures['network'] = null
  const nf = p.networkFee
  if (nf) {
    const ui = app.user?.assets[nf.assetID]?.unitInfo
    if (ui) {
      const cf = ui.conventional.conversionFactor
      const c = nf.amount / cf
      const rate = app.idRate(nf.assetID) ?? 0
      const usd = usdOf(nf.usd) ?? (rate > 0 ? c * rate : null)
      network = { coins: c, ticker: ui.conventional.unit, precision: decimalsOf(cf), usd, assetID: nf.assetID, atoms: nf.amount }
    }
  }

  let totalUsd: number | null = null
  if (swap.usd !== null && openingKnown && (opening === null || opening.usd !== null) && network?.usd != null) {
    totalUsd = swap.usd + (opening?.usd ?? 0) + network.usd
  }

  const starts = delivered === null ? null : delivered - (opening?.coins ?? 0)
  const startsEarning = starts === null || !openingKnown ? null : inMarket(starts)
  const minimum = inMarket(coins(p.minDelivered))
  const belowMinimum = p.belowCreationMinimum ? inMarket(coins(p.creationMinimum?.amount)) : null

  const caribouUsd = usdOf(p.caribouFee?.usd)
  return {
    putIn,
    startsEarning,
    minimum,
    swap,
    caribouUsd: p.caribouFee ? caribouUsd : null,
    caribouBps: p.caribouFee ? p.caribouFee.bps : null,
    opening,
    network,
    totalUsd,
    belowMinimum,
    paybackDays: paybackDays(totalUsd, startsEarning?.usd ?? null, projectionRate(market))
  }
}

// paybackDays is how many days of interest on earning dollars at a yearly
// rate cover a cost, or null without a cost, an amount or a rate.
export function paybackDays (cost: number | null, earning: number | null, rate: number | null): number | null {
  if (cost === null || earning === null || rate === null || !(earning > 0) || !(rate > 0)) return null
  if (cost <= 0) return 0
  return cost / (earning * rate / 365)
}

// coinText formats a figure in coins: "2,500.00 USDC".
export function coinText (f: CoinFigure): string {
  return `${f.exact ? groupedCoins(f.exact) : formatCash(f.coins, f.precision)} ${f.ticker}`
}

// groupedCoins writes exact digits (exactCoins) with the language's digit
// grouping and decimal mark, keeping every digit.
export function groupedCoins (exact: string): string {
  const [whole, frac] = exact.split('.')
  if (!/^\d+$/.test(whole ?? '')) return exact
  const lang = app.lang || undefined
  const w = BigInt(whole).toLocaleString(lang)
  if (!frac) return w
  return `${w}${(1.5).toLocaleString(lang).charAt(1)}${frac}`
}

// feeText formats the network fee in its coin.
export function feeText (n: NonNullable<SupplyFigures['network']>): string {
  const ui = app.user?.assets[n.assetID]?.unitInfo
  return ui ? `${Doc.formatCoinValue(n.atoms, ui)} ${n.ticker}` : `${n.coins} ${n.ticker}`
}

// usdText is a figure's dollar value, or ''.
export function usdText (f: CoinFigure | null): string {
  return f?.usd == null ? '' : cashUsd(f.usd)
}

// durationText says how long a number of days is.
export function durationText (days: number): string {
  if (days < 1.5) return t('about a day')
  if (days < 60) return tvar('about {{ n }} days', { n: String(Math.round(days)) })
  return tvar('about {{ n }} months', { n: String(Math.round(days / 30)) })
}

// timeText says how long the swap service expects to take, in seconds.
export function timeText (seconds: number): string {
  if (!(seconds > 0)) return ''
  if (seconds <= 90) return t('about a minute')
  return tvar('about {{ n }} minutes', { n: String(Math.round(seconds / 60)) })
}

// minimumText is the sentence on the swap's minimum, which is before the
// opening cost. When this supply opens the lending account (opening known),
// it says what the minimum leaves lent after that cost, so the minimum isn't
// read against the smaller figure lent above it.
export function minimumText (min: CoinFigure, opening: CoinFigure | null = null): string {
  const lent = opening ? min.coins - opening.coins : null
  if (opening && lent !== null && lent > 0) {
    return tvar("The swap must deliver at least {{ amount }}, which leaves about {{ lent }} lent after the one-time opening cost. If it can't, the swap service should send your money back, less fees.", {
      amount: coinText(min),
      lent: coinText({ coins: lent, ticker: min.ticker, precision: min.precision, usd: null })
    })
  }
  return tvar("The swap must deliver at least {{ amount }}. If it can't, the swap service should send your money back, less fees.", { amount: coinText(min) })
}

// belowMinimumText says that a first supply is too small, with the least
// one may be.
export function belowMinimumText (min: CoinFigure): string {
  return tvar('The first amount lent has to deliver at least {{ amount }}, so that opening the lending account is worth it. Go back and add more.', { amount: coinText(min) })
}

// supplyTexts are the texts the check step shows for a supply's figures.
export function supplyTexts (f: SupplyFigures, p: SupplyPreview, market: string): Array<string | null> {
  const note = paybackNote(f, market)
  return [
    coinText(f.putIn), usdText(f.putIn),
    f.startsEarning ? coinText(f.startsEarning) : null, usdText(f.startsEarning),
    f.minimum ? minimumText(f.minimum, f.opening) : null,
    f.belowMinimum ? belowMinimumText(f.belowMinimum) : null,
    timeText(p.timeEstimate),
    f.totalUsd === null ? null : costText(f.totalUsd),
    f.swap.usd === null ? null : costText(f.swap.usd),
    f.caribouUsd === null ? null : costText(f.caribouUsd),
    f.opening ? usdText(f.opening) || coinText(f.opening) : null,
    f.network ? (f.network.usd === null ? feeText(f.network) : `${feeText(f.network)} · ${costText(f.network.usd)}`) : null,
    f.paybackDays === null ? null : durationText(f.paybackDays),
    note ? `${note.title} ${note.text}` : null
  ]
}

// paybackNote is the notice for a cost interest takes more than
// PAYBACK_NOTE_DAYS to cover, or null.
export function paybackNote (f: SupplyFigures, market: string): { title: string, text: string } | null {
  if (f.paybackDays === null || f.paybackDays <= PAYBACK_NOTE_DAYS || f.totalUsd === null) return null
  const amount = usdText(f.putIn) || coinText(f.putIn)
  const month = f.startsEarning?.usd != null ? couldMakeMonthly(f.startsEarning.usd, market) : null
  const cost = f.totalUsd < 0.01
    ? t('It costs less than $0.01 to get started.')
    : tvar('It costs about {{ cost }} to get started.', { cost: costText(f.totalUsd) })
  return {
    title: tvar('{{ amount }} would take {{ time }} to pay for itself', { amount, time: durationText(f.paybackDays) }),
    text: month === null || !(month >= 0.01) ? cost : `${cost} ${tvar('It would make about {{ month }} a month.', { month: cashUsdApprox(month) })}`
  }
}

/*
 * What is under way or just ended
 */

// opAmount is an operation's amount in dollars, or in coins without a
// price.
export function opAmount (op: LendingOp): string {
  const c = opCoins(op)
  if (!c) return t('some money')
  const rate = app.tickerRate(c.rateTicker) ?? 0
  return rate > 0 ? cashUsd(c.value * rate) : `${formatCash(c.value, c.precision)} ${c.ticker}`
}

// recentLine says what a listed operation did and when: "You lent $494.00 4
// minutes ago". It says no more than is known, by the Earn page's table of
// states (earnPage.ts, opMoved): one under way is "on its way" only where
// that is proven, and "being checked" otherwise. "You lent" is the amount
// that reached the pool; the amount that went in is "You put in".
export function recentLine (op: LendingOp, now: number): string {
  const amount = opAmount(op)
  const ago = agoText(Date.parse(op.createdAt) || now, now)
  const v = { amount, ago }
  if (op.kind === OpWithdraw) return takeOutLine(op, v)
  if (op.kind === OpSweep) return op.leg ? sendOnLine(op, v) : lendOnLine(op, v)
  switch (op.outcome ?? 'active') {
    case 'active':
      if (!opMoved(op)) return tvar('You started lending {{ amount }} {{ ago }}. Caribou is checking on it.', v)
      return tvar('You started lending {{ amount }} {{ ago }}. It is still on its way.', v)
    case 'done': {
      const lent = marketFigure(op, op.supplied)
      return lent ? tvar('You lent {{ amount }} {{ ago }}.', { amount: lent.usd || lent.coins, ago }) : tvar('You put in {{ amount }} {{ ago }}.', v)
    }
    case 'partial': {
      const lent = marketFigure(op, op.supplied)
      return lent
        ? tvar('You put in {{ amount }} {{ ago }}, and {{ lent }} of it started earning.', { ...v, lent: lent.usd || lent.coins })
        : tvar('You put in {{ amount }} {{ ago }}, and part of it started earning.', v)
    }
    case 'stranded':
      return tvar("You put in {{ amount }} {{ ago }}. It arrived but didn't start earning.", v)
    case 'dismissed':
      return tvar('Lending {{ amount }} {{ ago }} was never confirmed, and Caribou stopped checking on it.', v)
    case 'unconfirmed':
      return tvar("Lending {{ amount }} {{ ago }} couldn't be confirmed.", v)
  }
  return tvar("Lending {{ amount }} {{ ago }} didn't go through.", v)
}

// steadyLine is what a listed transfer's row says, with the same age
// always, so that it changes only with what the row says about the
// transfer.
export function steadyLine (op: LendingOp): string {
  return recentLine(op, Date.parse(op.createdAt) || 0)
}

type LineVars = { amount: string, ago: string }

// backLine adds what came back to the lending account to a line: the
// proved refund, never the amount sent.
function backLine (op: LendingOp, v: LineVars, first: string): string {
  const back = marketFigure(op, op.stranded)
  return back
    ? `${first} ${tvar('{{ amount }} came back to your lending account.', { amount: back.usd || back.coins })}`
    : `${first} ${t('Some or all of it came back to your lending account.')}`
}

// takeOutLine words a withdrawal: its source is lent money.
function takeOutLine (op: LendingOp, v: LineVars): string {
  switch (op.outcome ?? 'active') {
    case 'active':
      if (!opMoved(op)) return tvar('You started taking out {{ amount }} {{ ago }}. Caribou is checking on it.', v)
      return tvar('You started taking out {{ amount }} {{ ago }}. It is still on its way.', v)
    case 'done':
      return tvar('You took out {{ amount }} {{ ago }}.', v)
    case 'stranded':
      return backLine(op, v, tvar('You took out {{ amount }} {{ ago }}.', v))
    case 'dismissed':
      return tvar('Taking out {{ amount }} {{ ago }} was never confirmed, and Caribou stopped checking on it.', v)
    case 'unconfirmed':
      return tvar("Taking out {{ amount }} {{ ago }} couldn't be confirmed.", v)
  }
  return tvar("Taking out {{ amount }} {{ ago }} didn't go through.", v)
}

// sendOnLine words a sweep to the wallet: its source is money in the
// lending account that wasn't earning.
function sendOnLine (op: LendingOp, v: LineVars): string {
  switch (op.outcome ?? 'active') {
    case 'active':
      if (!opMoved(op)) return tvar("You started sending {{ amount }} that wasn't earning to your wallet {{ ago }}. Caribou is checking on it.", v)
      return tvar("You started sending {{ amount }} that wasn't earning to your wallet {{ ago }}. It is still on its way.", v)
    case 'done':
      return tvar("You sent {{ amount }} that wasn't earning to your wallet {{ ago }}.", v)
    case 'stranded':
      return backLine(op, v, tvar("You sent {{ amount }} that wasn't earning to your wallet {{ ago }}.", v))
    case 'dismissed':
      return tvar("Sending {{ amount }} that wasn't earning {{ ago }} was never confirmed, and Caribou stopped checking on it.", v)
    case 'unconfirmed':
      return tvar("Sending {{ amount }} that wasn't earning {{ ago }} couldn't be confirmed.", v)
  }
  return tvar("Sending {{ amount }} that wasn't earning {{ ago }} didn't go through.", v)
}

// lendOnLine words a sweep into the pool: its source is money in the
// lending account that wasn't earning.
function lendOnLine (op: LendingOp, v: LineVars): string {
  switch (op.outcome ?? 'active') {
    case 'active':
      return tvar("You started lending {{ amount }} that wasn't earning {{ ago }}. Caribou is checking on it.", v)
    case 'done': {
      const lent = marketFigure(op, op.supplied)
      return tvar("You lent {{ amount }} that wasn't earning {{ ago }}.", lent ? { amount: lent.usd || lent.coins, ago: v.ago } : v)
    }
    case 'partial': {
      const lent = marketFigure(op, op.supplied)
      return lent
        ? tvar("You lent {{ lent }} of {{ amount }} that wasn't earning {{ ago }}. The rest stayed in your lending account.", { ...v, lent: lent.usd || lent.coins })
        : tvar("You lent part of {{ amount }} that wasn't earning {{ ago }}. The rest stayed in your lending account.", v)
    }
    case 'dismissed':
      return tvar("Lending {{ amount }} that wasn't earning {{ ago }} was never confirmed, and Caribou stopped checking on it.", v)
    case 'unconfirmed':
      return tvar("Lending {{ amount }} that wasn't earning {{ ago }} couldn't be confirmed.", v)
  }
  return tvar("Lending {{ amount }} that wasn't earning {{ ago }} didn't go through.", v)
}

// recordedSupply reports whether this wallet has recorded a supply, as far
// as the operations read so far show. Before they are read, it hasn't.
export function recordedSupply (extra: LendingOp[] = []): boolean {
  return [...(lending.ops ?? []), ...extra].some(o => o.kind === OpSupply)
}

/*
 * Money on its way
 */

export type StageState = 'done' | 'now' | 'wait' | 'failed'

export interface Stage {
  title: string
  sub: string
  state: StageState
}

// SupplyEnd is how a supply ended, for the screen after the stages.
export type SupplyEnd = 'done' | 'partial' | 'stranded' | 'refunded' | 'rejected' | 'failed' | 'unknown'

export interface SupplyProgress {
  title: string
  stages: Stage[]
  // checking is set while no deposit transaction is recorded for an
  // operation under way: whether it was sent isn't known yet.
  checking: boolean
  end: SupplyEnd | null
  // notice.detail is the swap service's own text, shown in small type.
  notice: { kind: 'ok' | 'warn' | 'info', title: string, text: string, detail?: string } | null
}

function supplyAmount (op: LendingOp): { coins: string, usd: string } {
  const c = opCoins(op)
  if (!c) return { coins: '', usd: '' }
  const rate = app.tickerRate(c.rateTicker) ?? 0
  return { coins: `${formatCash(c.value, c.precision)} ${c.ticker}`, usd: rate > 0 ? cashUsd(c.value * rate) : '' }
}

// marketFigure is an amount of a supply's market token, in coins and
// dollars, or null when the amount or the coin isn't known. The dollars
// are '' without a price.
export function marketFigure (op: LendingOp, amount: string | undefined): { coins: string, usd: string, value: number } | null {
  if (op.tokenDecimals === undefined) return null
  const v = conventional(amount, op.tokenDecimals)
  const ticker = marketTicker(op)
  if (v === null || !ticker) return null
  const rate = app.tickerRate(ticker) ?? 0
  return { coins: `${formatCash(v, op.tokenDecimals)} ${ticker}`, usd: rate > 0 ? cashUsd(v * rate) : '', value: v }
}

export function networkOf (op: LendingOp): string {
  const a = app.user?.assets[op.walletAssetID]
  return a ? app.user?.assets[a.token?.networkID ?? a.id]?.name ?? '' : ''
}

// supplyProgress works out the stages of a supply on its way and, once it
// has ended, how. The first stage, "Sent to the network", needs a deposit
// transaction ID, which proves only that it was sent; a transaction the
// network rejected replaces it. The others follow the Earn page's table of
// states (earnPage.ts, opMoved): "Moving to the lending pool" is under way
// only where the money is proven to be moving, and done once it is proven
// to have arrived; while it isn't proven, the stage is "Checking on the
// transfer". A deposit sent less than SLOW_MS ago and not yet seen by
// the swap service is waiting for its network to confirm it; otherwise an
// unproven supply is being checked, with the spinner on its first stage
// not done.
// An ended supply is titled with its result, and lists only the stages it
// reached.
export function supplyProgress (op: LendingOp, now = Date.now()): SupplyProgress {
  const p = progressOf(op, now)
  if (p.end && p.notice) {
    p.title = p.notice.title
    p.notice = { ...p.notice, title: '' }
    p.stages = p.stages.filter(s => s.state !== 'wait')
  }
  return p
}

function progressOf (op: LendingOp, now: number): SupplyProgress {
  const amt = supplyAmount(op)
  const named = amt.usd || amt.coins
  const net = networkOf(op)
  const sent = Boolean(op.leg?.depositTxID)
  const outcome = op.outcome ?? 'active'
  const active = outcome === 'active'
  const moved = opMoved(op)
  const arrived = ['done', 'partial', 'stranded'].includes(outcome) || (moved && op.state !== 'PROCESSING')
  const earning = outcome === 'done' || outcome === 'partial'
  const from = amt.coins && net ? tvar('{{ amount }} from {{ network }}', { amount: amt.coins, network: net }) : amt.coins

  const rejected = op.state === DEPOSIT_FAILED
  const first: Stage = rejected
    ? { title: t('The network rejected the transaction'), sub: '', state: 'failed' }
    : { title: t('Sent to the network'), sub: sent ? from : active ? t('Checking whether it was sent') : '', state: sent ? 'done' : active ? 'now' : 'wait' }
  const stages: Stage[] = [
    first,
    { title: t('Moving to the lending pool'), sub: arrived ? '' : t('Usually under a minute'), state: arrived ? 'done' : moved && active ? 'now' : 'wait' },
    { title: t('Earning interest'), sub: earning ? '' : t("Once it's in the pool"), state: earning ? 'done' : arrived && active ? 'now' : 'wait' }
  ]
  const checking = active && !sent
  // Sent, but not proven to be moving or to have arrived: waiting for the
  // network while the deposit is recent, being checked otherwise.
  const unproven = active && sent && !moved && !arrived
  const confirming = unproven && op.state === 'DEPOSIT_SENT' && now - (Date.parse(op.createdAt) || 0) < SLOW_MS
  let title = checking || unproven
    ? (named ? tvar('Checking on your {{ amount }}', { amount: named }) : t('Checking on a request'))
    : t('Putting it to work')
  if (confirming) {
    title = t('Waiting for confirmation')
    stages[0] = { ...stages[0], state: 'now', sub: net ? tvar('Waiting for {{ network }} to confirm it', { network: net }) : t('Waiting for the network to confirm it') }
  } else if (unproven) {
    // Something moves on screen, without claiming the money is moving.
    stages[1] = { title: t('Checking on the transfer'), state: 'now', sub: t('Caribou is checking on it') }
  }
  const p: SupplyProgress = { title, stages, checking, end: null, notice: null }
  // The records can show where some of the money was sent (returnedTo),
  // while the supply stays unresolved or after Caribou stopped checking.
  const returned = returnedText(op, marketTicker(op))
  if (active) {
    if (returned) p.notice = { kind: 'warn', title: '', text: `${returned} ${t('Check your balances in Earn and in your wallet.')}` }
    return p
  }

  switch (outcome) {
    case 'done':
      p.end = 'done'
      return p
    case 'partial': {
      const lent = marketFigure(op, op.supplied)
      const rest = marketFigure(op, op.stranded)
      p.end = 'partial'
      p.notice = {
        kind: 'warn',
        title: t('Some of it started earning'),
        text: lent && rest
          ? tvar("{{ lent }} started earning interest. {{ rest }} arrived in your lending account but didn't start earning.", { lent: lent.usd || lent.coins, rest: rest.usd || rest.coins })
          : t("Part of it started earning interest. The rest arrived in your lending account but didn't start earning.")
      }
      return p
    }
    case 'stranded': {
      const rest = marketFigure(op, op.stranded)
      p.end = 'stranded'
      p.notice = {
        kind: 'warn',
        title: rest ? tvar("{{ amount }} arrived but didn't start earning", { amount: rest.usd || rest.coins }) : t("It arrived but didn't start earning"),
        text: t('It went to your lending account.')
      }
      return p
    }
    case 'dismissed':
    case 'unconfirmed': {
      const ticker = app.user?.assets[op.walletAssetID]?.unitInfo.conventional.unit ?? ''
      const check = ticker && net
        ? tvar('Check your {{ coin }} balance on {{ network }} before you try again.', { coin: ticker, network: net })
        : t('Check your balance before you try again.')
      p.end = 'unknown'
      // Caribou stopped checking on a dismissed supply while it was
      // unresolved: its money may have arrived, so no sign of it is claimed.
      const checkBoth = ticker && net
        ? tvar('Check your {{ coin }} balance on {{ network }} and your balance in Earn before you try again.', { coin: ticker, network: net })
        : t('Check your balances in the wallet and in Earn before you try again.')
      p.notice = outcome === 'dismissed'
        ? { kind: 'info', title: t('Caribou stopped checking on this'), text: `${returned || t('Caribou stopped before it knew how this ended, so it may still have gone through.')} ${checkBoth}` }
        : { kind: 'info', title: t("Lending couldn't be confirmed"), text: `${t('Caribou found no sign of the money arriving.')} ${check}` }
      return p
    }
  }
  if (rejected) {
    p.end = 'rejected'
    p.notice = { kind: 'info', title: t("Lending didn't go through"), text: t('The money stayed in your wallet. Only the network fee may have been spent.') }
    return p
  }
  if (op.state === REFUNDED) {
    const reason = op.leg?.refundReason ?? ''
    const back = net ? tvar('It was sent back to your wallet on {{ network }}, less fees.', { network: net }) : t('It was sent back to your wallet, less fees.')
    p.end = 'refunded'
    p.notice = {
      kind: 'info',
      title: t('Your money was sent back'),
      // The reason is the service's own text, maybe a code, so it stands
      // apart from the sentence.
      text: `${t('Nothing was lent.')} ${back}`,
      detail: reason ? tvar('Reason given by the swap service: {{ reason }}', { reason }) : undefined
    }
    return p
  }
  p.end = 'failed'
  p.notice = sent
    ? { kind: 'warn', title: t("Lending didn't go through"), text: t("The swap service couldn't finish this, and Caribou saw no sign of the money coming back.") }
    : { kind: 'info', title: t("Lending didn't go through"), text: t('Nothing was lent.') }
  return p
}

// earningTitle is the done screen's title: what a supply lent. The amount
// that went in doesn't stand in for an unknown amount lent.
export function earningTitle (op: LendingOp): string {
  const lent = marketFigure(op, op.supplied)
  return lent ? tvar('{{ amount }} is earning interest', { amount: lent.usd || lent.coins }) : t('Your money is earning interest')
}

// earningLine is the sentence under the done screen's title.
export function earningLine (op: LendingOp): string {
  const lent = marketFigure(op, op.supplied)
  const ticker = marketTicker(op)
  const rate = ticker ? app.tickerRate(ticker) ?? 0 : 0
  const month = lent && rate > 0 ? couldMakeMonthly(lent.value * rate, ticker) : null
  if (month === null || !(month >= 0.01)) return t('Watch it add up in Earn.')
  return tvar('About {{ month }} a month at the 30-day average. Watch it add up in Earn.', { month: cashUsdApprox(month) })
}

/*
 * Where the money comes from
 */

// SourceOption is a dollar balance the money can be taken from.
export interface SourceOption {
  row: CashRow
  // swapped is set when the coin isn't the market's, so it is swapped on
  // the way in.
  swapped: boolean
  // why says why the balance can't be used now, or ''.
  why: string
}

export function sourceOptions (market: string): SourceOption[] {
  return cashRows()
    .filter(r => r.available > 0 && !r.unknown)
    .map(r => ({ row: r, swapped: r.ticker !== market, why: sourceWhy(r) }))
    .sort((a, b) => Number(a.swapped) - Number(b.swapped) || (b.row.usd ?? -1) - (a.row.usd ?? -1))
}

function sourceWhy (r: CashRow): string {
  if (r.stale) return t('Not connected')
  if (r.syncPct !== null) return t('Still syncing')
  if (r.feeTicker) return tvar('Needs {{ ticker }} for the network fee', { ticker: r.feeTicker })
  return ''
}

// defaultSource picks the balance to start from: the largest ready one,
// the market's own coin first.
export function defaultSource (market: string): CashRow | null {
  return sourceOptions(market).find(o => o.why === '')?.row ?? null
}

// sourceLine is a balance's line in the picker.
export function sourceLine (o: SourceOption, market: string): string {
  const on = tvar('On {{ network }}', { network: o.row.networkName })
  return o.swapped ? `${on} · ${tvar('swapped to {{ ticker }}', { ticker: market })}` : on
}

// feeShortNotice is the notice for a balance whose network has none of the
// coin that pays its fee, or null.
export function feeShortNotice (r: CashRow): { title: string, text: string } | null {
  if (!r.feeTicker) return null
  return {
    title: tvar('You need a little {{ network }} first', { network: r.networkName }),
    text: tvar('Moving dollars on {{ network }} costs a small fee, paid in {{ ticker }}.', { network: r.networkName, ticker: r.feeTicker })
  }
}

// checkFeeShort is the check step's notice about the network fee, or null:
// for a preview whose fee coin doesn't cover the fee, with the fee to pay;
// for one with no estimate at all, which may mean the same. feeTicker is
// the coin "Get some" buys. The previews go on, so the notice goes once an
// estimate covers the fee.
export function checkFeeShort (p: SupplyPreview): { title: string, text: string, feeTicker: string } | null {
  const nf = p.networkFee
  if (!nf) {
    const src = app.user?.assets[p.sourceAssetID]
    const payer = src ? app.user?.assets[src.token?.networkID ?? src.id] : undefined
    if (!payer) return null
    return {
      title: t("The network fee couldn't be estimated"),
      text: tvar('There may not be enough {{ network }} in this wallet to pay it.', { network: payer.name }),
      feeTicker: payer.unitInfo.conventional.unit
    }
  }
  if (!p.feeShort) return null
  const a = app.user?.assets[nf.assetID]
  if (!a) return null
  const ticker = a.unitInfo.conventional.unit
  const fee = `${formatSig(nf.amount / a.unitInfo.conventional.conversionFactor, 2, 'ceil').text} ${ticker}`
  return {
    title: tvar('You need a little more {{ network }} first', { network: a.name }),
    text: tvar('This transfer needs about {{ fee }} for the network fee.', { fee }),
    feeTicker: ticker
  }
}

// nextIdle is the largest other ready dollar balance, offered once money is
// earning, or null.
export function nextIdle (market: string, exclude: number): { row: CashRow, usd: string, month: string } | null {
  const o = sourceOptions(market).filter(o => o.why === '' && o.row.assetID !== exclude && (o.row.usd ?? 0) > 0)
    .sort((a, b) => (b.row.usd ?? 0) - (a.row.usd ?? 0))[0]
  if (!o) return null
  const usd = o.row.available / o.row.amount * (o.row.usd ?? 0)
  const month = couldMakeMonthly(usd, market)
  return { row: o.row, usd: cashUsd(usd), month: month === null || !(month >= 0.01) ? '' : cashUsdApprox(month) }
}

// marketTokenID is the token ID of a market coin, from the rates or the pool
// read, or ''.
export function marketTokenID (market: string): string {
  return lending.marketRates(market)?.tokenID ?? lending.pools?.markets.find(m => m.symbol === market)?.tokenID ?? ''
}

/*
 * The dialog
 */

// Pending is an open supply (transfer.ts, OpenTransfer).
export type Pending = OpenTransfer<SupplyPreview>

// pendingSupply is the open transfer, whatever its kind.
export function pendingSupply (): OpenTransfer | null {
  return openTransfer()
}

// forgetPending drops the open transfer, as a test does between cases.
export function forgetPending (): void {
  forgetOpen()
}

export type AddStep = 'amount' | 'pick' | 'check' | 'way'

export interface UseAddMoneyOptions {
  // ticker is the market coin, from the Earn page.
  ticker?: string
  sourceAssetID?: number
}

// supplySpec is what a supply gives the shared transfer code.
const supplySpec: TransferSpec<SupplyInputs, SupplyPreview, PreviewProblem> = {
  kind: OpSupply,
  previewPath: '/api/rhea/supply/preview',
  executePath: '/api/rhea/supply/execute',
  request: inp => ({ sourceAssetID: inp.sourceAssetID, tokenID: inp.tokenID, value: inp.atoms }),
  key: inp => `${inp.sourceAssetID}:${inp.tokenID}:${inp.atoms}`,
  matches: (pv, inp) => pv.sourceAssetID === inp.sourceAssetID && pv.tokenID === inp.tokenID && pv.atomsIn === inp.atoms,
  direction: () => INTO_POOL,
  dest: () => null,
  problem: previewProblem,
  refusal: (code, details) => refusalText(code, details)
}

// SupplyForm is what the user chose, fixed when "Continue" is pressed: the
// balance it comes from, the market coin's token and the amount. The
// check step asks for previews of these and nothing else.
export interface SupplyForm {
  sourceAssetID: number
  tokenID: string
  atoms: number
  amountText: string
}

// useAddMoney is the Add money dialog's state and actions.
export function useAddMoney (opts: UseAddMoneyOptions) {
  // An open supply keeps its own market, source and amount, wherever the
  // dialog is opened from: the form it was made with.
  const [adopt] = useState(() => {
    const o = openTransfer()
    return o?.kind === OpSupply ? o as Pending : null
  })
  const [fixed, setFixed] = useState<SupplyForm | null>(() => {
    if (!adopt) return null
    const f = adopt.form as SupplyForm | undefined
    if (f) return f
    const pv = adopt.preview
    const cfa = app.user?.assets[pv.sourceAssetID]?.unitInfo.conventional.conversionFactor ?? 1
    return { sourceAssetID: pv.sourceAssetID, tokenID: pv.tokenID, atoms: pv.atomsIn, amountText: amountText(plainAmount(pv.atomsIn, decimalsOf(cfa))) }
  })
  const [moved, setMoved] = useState('')
  const [market] = useState(() => adopt?.market ?? (opts.ticker || CASH_TICKER))
  const [localStep, setStep] = useState<AddStep>(adopt ? 'check' : 'amount')
  const [sourceID, setSourceID] = useState<number | null>(() =>
    fixed?.sourceAssetID ?? opts.sourceAssetID ?? defaultSource(market)?.assetID ?? null)
  const [amount, setAmount] = useState(() => {
    if (fixed) return fixed.amountText
    const id = opts.sourceAssetID ?? defaultSource(market)?.assetID
    if (id === undefined) return ''
    const cf = app.user?.assets[id]?.unitInfo.conventional.conversionFactor ?? 1
    return amountText(plainAmount(availableAtoms(id), decimalsOf(cf)))
  })
  const [ticked, setTicked] = useState(false)

  const option = sourceOptions(market).find(o => o.row.assetID === sourceID) ?? null
  const row = option?.row ?? null
  const asset = sourceID === null ? undefined : app.user?.assets[sourceID]
  const cf = asset?.unitInfo.conventional.conversionFactor ?? 1
  const decimals = decimalsOf(cf)
  const atoms = toAtoms(amount, decimals)
  const available = sourceID === null ? 0 : availableAtoms(sourceID)
  const tokenID = marketTokenID(market)
  const closed = marketClosed(market)
  // Only cash is lent: no preview or confirmation for another coin, though
  // a supply already open is still shown and settled.
  const lendable = lendsTicker(market)
  const checking = localStep === 'check' && fixed !== null
  const inputs: SupplyInputs | null = checking && lendable ? { sourceAssetID: fixed.sourceAssetID, tokenID: fixed.tokenID, atoms: fixed.atoms } : null
  const requirePW = app.appSettings.sendRequiresPassword

  const x = useTransfer(supplySpec, { market, inputs, checking, form: fixed })
  const step: AddStep = x.way ? 'way' : checking ? 'check' : localStep === 'check' ? 'amount' : localStep

  // A fixed choice that is no longer possible sends the dialog back to ask:
  // the balance no longer offered, or the coin's token another.
  const gone = checking && !x.frozen && !x.way && ((app.user !== undefined && !sourceOptions(market).some(o => o.row.assetID === fixed.sourceAssetID)) ||
    (tokenID !== '' && tokenID !== fixed.tokenID))
  useEffect(() => {
    if (!gone) return
    setFixed(null)
    setStep('amount')
    setMoved(goneText(x.answerNote !== ''))
    x.setNote('')
  }, [gone])
  const current = x.preview
  const figures = current ? supplyFigures(current, market) : null
  const needsConsent = !recordedSupply(x.shown)
  const lentBefore = x.shown.some(o => o.kind === OpSupply)

  // writeLike says how to write an amount typed in another form, for a line
  // under the field.
  const writeLike = amount.trim() !== '' && pointText(amount) === null ? writeLikeText() : ''
  // amountProblem says why Continue is off on the amount step, or ''.
  let amountProblem = ''
  if (!lendable) amountProblem = t("Caribou doesn't lend this coin.")
  else if (!row) amountProblem = t('Pick a balance to take it from.')
  else if (closed) amountProblem = t("The lending pool isn't taking new money right now.")
  else if (!tokenID) amountProblem = t("Today's rates haven't loaded yet.")
  else if (option?.why) amountProblem = option.why
  else if (writeLike) amountProblem = writeLike
  else if (amount.trim() !== '' && atoms === null) amountProblem = t("That isn't an amount.")
  else if (atoms !== null && atoms > available) amountProblem = t("That's more than this balance has.")
  const canContinue = !amountProblem && Boolean(atoms)

  // The amount step's figures.
  const amountUsd = row && atoms ? atoms / cf * ((app.tickerRate(row.ticker) ?? 0)) : 0
  const projection = amountUsd > 0 ? startProjection(amountUsd, market) : null
  const nowRate = currentRate(market)
  const others = sourceOptions(market).filter(o => o.row.assetID !== sourceID && o.why === '')
    .reduce((s, o) => s + (o.row.usd === null || o.row.amount <= 0 ? 0 : o.row.available / o.row.amount * o.row.usd), 0)

  // canLend is whether the check step's button works: a fresh preview of
  // these inputs, a known cost, nothing being prepared, and the consent and
  // password asked for.
  const readyButTick = lendable && !x.frozen && !x.sending && x.fresh && !x.previewErr && Boolean(figures) && figures!.totalUsd !== null &&
    checking && current!.tokenID === fixed.tokenID && current!.sourceAssetID === fixed.sourceAssetID && current!.atomsIn === fixed.atoms &&
    !current!.belowCreationMinimum && !current!.feeShort && !current!.preparing && (!requirePW || x.pw !== '')
  // tickFirst is set when the tick is all that keeps the slide off.
  const tickFirst = readyButTick && needsConsent && !ticked
  const canLend = readyButTick && (!needsConsent || ticked)

  const lendLabel = (() => {
    if (x.frozen) return t('Sending...')
    if (!figures) return t('Lend')
    const a = usdText(figures.putIn) || coinText(figures.putIn)
    return lentBefore ? tvar('Lend another {{ amount }}', { amount: a }) : tvar('Lend {{ amount }}', { amount: a })
  })()
  // slideLabel is the words on the phone's slide, as lendLabel is the
  // button's.
  const slideLabel = (() => {
    if (!figures) return t('Slide to lend')
    const a = usdText(figures.putIn) || coinText(figures.putIn)
    return lentBefore ? tvar('Slide to lend another {{ amount }}', { amount: a }) : tvar('Slide to lend {{ amount }}', { amount: a })
  })()
  // slide is the phone slide's key (slideKey): the fixed inputs, the
  // approval's terms, and what the check step shows.
  const slide = slideKey(canLend, OpSupply, INTO_POOL, current && figures && fixed
    ? [
        fixed.sourceAssetID, fixed.tokenID, fixed.atoms, current.tokenID, current.decimals, current.sourceAssetID, current.atomsIn, current.minDelivered,
        current.creating, current.creationFee?.amount ?? null, current.creationFee?.tokenID ?? null, current.creationFee?.decimals ?? null,
        current.networkFee?.assetID ?? null, current.networkFee?.amount ?? null, current.feeShort ?? false, current.belowCreationMinimum ?? false,
        ...supplyTexts(figures, current, market), nowRate === null ? '' : formatRate(nowRate), needsConsent, ticked, slideLabel
      ]
    : [], x.shown, steadyLine)

  return {
    market,
    step,
    setStep,
    // Amount step
    sourceID,
    option,
    row,
    amount,
    setAmount: (s: string) => { setAmount(s); x.setNote(''); setMoved('') },
    // moved says why the dialog came back from the check step, or ''.
    moved,
    all: () => { if (sourceID !== null) setAmount(amountText(plainAmount(available, decimals))) },
    isAll: atoms !== null && atoms === available && available > 0,
    decimals,
    amountUsd,
    projection,
    nowRate: nowRate === null ? '' : formatRate(nowRate),
    others,
    amountProblem,
    writeLike,
    canContinue,
    pickSource: (id: number) => {
      const cfp = app.user?.assets[id]?.unitInfo.conventional.conversionFactor ?? 1
      setSourceID(id)
      setAmount(amountText(plainAmount(availableAtoms(id), decimalsOf(cfp))))
      setMoved('')
      setStep('amount')
    },
    toCheck: () => {
      if (!canContinue || sourceID === null || !atoms) return
      x.setNote('')
      setMoved('')
      setFixed({ sourceAssetID: sourceID, tokenID, atoms, amountText: amount })
      setStep('check')
    },
    // Check step
    preview: current,
    figures,
    fresh: x.fresh,
    previewErr: x.previewErr,
    shown: x.shown,
    highlight: x.highlight,
    needsConsent,
    ticked,
    setTicked,
    requirePW,
    pw: x.pw,
    setPW: x.setPW,
    frozen: x.frozen,
    sending: x.sending,
    note: x.note,
    waiting: x.waiting,
    canLend,
    tickFirst,
    lendLabel,
    slideLabel,
    slideKey: slide,
    refreshed: x.refreshed,
    lend: () => { if (canLend) x.execute() },
    back: () => { if (!x.frozen) { setFixed(null); setStep('amount'); x.setNote('') } },
    now: x.now,
    // On its way
    op: x.op,
    // startOver opens the amount step with a balance, as "Add that too" and
    // "Try again" do, with everything of the last transfer reset: the next
    // check step asks for a fresh approval.
    startOver: (id: number) => {
      const cfp = app.user?.assets[id]?.unitInfo.conventional.conversionFactor ?? 1
      x.reset()
      setTicked(false)
      setFixed(null)
      setMoved('')
      setSourceID(id)
      setAmount(amountText(plainAmount(availableAtoms(id), decimalsOf(cfp))))
      setStep('amount')
    }
  }
}

export type AddMoney = ReturnType<typeof useAddMoney>
