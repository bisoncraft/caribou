// The earning figures outside the Cash view: the phone's Earn card on the
// Portfolio and the earning card of an asset view. Neither fetches rates: a
// rate is shown only when this session already has it, and otherwise the
// amount alone.

import t, { tvar } from './intl'
import app from './application'
import Doc from './doc'
import { TickerAsset } from './assets'
import { PortfolioTotals } from './registry'
import { cashHolding, cashUsd, holdsOtherCoins, leftoverOnly, recordedInterest, signedUsd, transitCoins } from './cash'
import { formatRate, idleSentence } from './cashView'
import { lentKnown, missingNote, withheldNote } from './totals'
import { LendingAmount, LendingMarket, amountTime, conventional, couldMakeMonthly, currentRate, lending, lentOf, marketHeld, oldReadingAt } from './lending'

// usdOf is an amount's dollar value: null when the amount isn't known, or
// when it isn't zero and has no price. A known zero is $0 with or without a
// price, so it never hides the other side's figure.
function usdOf (a: LendingAmount, decimals: number, rate: number): number | null {
  if (a.status === 'unknown') return null
  const v = conventional(a.amount, decimals)
  if (v === null) return null
  if (v === 0) return 0
  return rate > 0 ? v * rate : null
}

// EarnCard is the Portfolio's entry for lent money: the amount lent, the
// rate when there is one market and this session has its rate, and the
// interest recorded so far (recordedInterest). With nothing lent it gives
// the money in the account that isn't earning, without a rate. null when
// lending was never used, or nothing is lent and nothing is in the account
// but money on its way. note replaces the figures while the records can't be
// read. age says when a reading the figures come from was taken, when one is
// marked old, or is ''. unlent is the money in the account that isn't lent,
// beside a lent amount, when both come to a cent or more, so that the card
// adds up to what the portfolio total counts.
export interface EarnCard {
  amount: string
  unlent: string
  rate: string
  interest: string
  // interestLabel names the interest: on cash when the account also holds
  // coins that aren't cash, as Earn's counter says.
  interestLabel: string
  note: string
  age: string
}

// lastRead says when the oldest reading marked old among markets was taken,
// or is '' when none is old. Beside a total that holds more than lent
// money, it says that it is the lent money that was read then.
export function lastRead (markets: LendingMarket[], ofTotal = false): string {
  const at = oldReadingAt(markets)
  if (at === null) return ''
  const age = Doc.timeSince(at)
  return ofTotal ? tvar('Lent money last read {{ age }} ago', { age }) : tvar('Last read {{ age }} ago', { age })
}

export function earnCard (): EarnCard | null {
  const state = lending.state()
  if (state === 'none') return null
  if (state === 'error') {
    const k = lending.known
    const lent = k ? sumLent(k.markets) : null
    if (lent === null || lent <= 0) return { amount: '', unlent: '', rate: '', interest: '', interestLabel: '', note: t("Can't be read right now"), age: '' }
    return {
      amount: cashUsd(lent),
      unlent: '',
      rate: '',
      interest: '',
      interestLabel: '',
      note: tvar("Can't be read right now. Last known {{ age }} ago", { age: Doc.timeSince(lending.knownAt) }),
      age: ''
    }
  }
  const held = lending.markets().filter(marketHeld)
  const lent = sumLent(held)
  if (held.length === 0) return null
  // The interest so far is Earn's: every dollar market's, held or not.
  const interest = recordedInterest()
  const interestLabel = holdsOtherCoins() ? t('interest on cash') : t('interest')
  // Nothing lent: no rate. Money in the account that isn't lent is said
  // to be not earning; with only money on its way, or money not lent that
  // can't be priced, the card has no figure.
  if (nothingLent(held)) {
    const unlent = sumUnlent(held)
    if (unlent === null || unlent < 0.01) return null
    return {
      amount: tvar('{{ usd }} not earning', { usd: cashUsd(unlent) }),
      unlent: '',
      rate: '',
      interest: interest === null ? '' : signedUsd(interest),
      interestLabel,
      note: '',
      age: lastRead(held)
    }
  }
  // A rate goes only beside a known lent amount above zero.
  const rate = held.length === 1 && lent !== null && lent >= 0.01 ? currentRate(held[0].fiatTicker) : null
  // Something is lent here (nothingLent), so a known amount not lent is
  // named even when the lent amount alone can't be priced.
  const unlent = notEarning(held)
  return {
    amount: lent === null ? '—' : cashUsd(lent),
    unlent: unlent !== null ? tvar('{{ usd }} not earning', { usd: cashUsd(unlent) }) : '',
    rate: rate === null ? '' : tvar('at {{ rate }}', { rate: formatRate(rate) }),
    interest: interest === null ? '' : signedUsd(interest),
    interestLabel,
    note: '',
    age: lastRead(held)
  }
}

// nothingLent reports whether the markets have nothing lent: every lent
// amount is known, the priced ones add up to under a cent, and the ones with
// no price are zero coins. Amounts under a cent in several markets are
// tested together, as the money not lent is.
function nothingLent (markets: LendingMarket[]): boolean {
  let usd = 0
  for (const m of markets) {
    const coins = lentOf(m)
    if (coins === null) return false
    const v = usdOf(m.lent, m.decimals, app.tickerRate(m.fiatTicker) ?? 0)
    if (v === null) {
      if (coins > 0) return false
    } else {
      usd += v
    }
  }
  return usd < 0.01
}

// sumUnlent is the dollar value of the money in the lending account that
// isn't lent, or null when an amount is not known, or isn't zero and has no
// rate.
function sumUnlent (markets: LendingMarket[]): number | null {
  let s = 0
  for (const m of markets) {
    const v = usdOf(m.unlent, m.decimals, app.tickerRate(m.fiatTicker) ?? 0)
    if (v === null) return null
    s += v
  }
  return s
}

// earningUsd is the earning figure beside the portfolio total: the lent
// amount, never the value, which can hold money in the lending account that
// isn't lent; while the records can't be read, the lent amount of the last
// summary read. null when no amount is known: the figure is then left out,
// never shown as zero.
export function earningUsd (totals: PortfolioTotals): number | null {
  if (!totals.hasLending) return null
  // A leftover (leftoverOnly) isn't earning anything worth a figure.
  if (totals.lendingState !== 'error' && leftoverOnly(cashHolding())) return null
  const markets = totals.lendingState === 'error' ? (lending.known?.markets ?? []) : lending.markets()
  const held = markets.filter(marketHeld)
  if (held.length === 0) return null
  const lent = sumLent(held)
  return lent !== null && lent > 0 ? lent : null
}

// notEarningUsd is the money in the lending account that isn't lent, for
// the figures beside the portfolio total: the total counts it, and the
// earning figure doesn't (earningUsd). null under one cent, when it isn't
// known, or when the records can't be read.
export function notEarningUsd (totals: PortfolioTotals): number | null {
  if (!totals.hasLending || totals.lendingState === 'error') return null
  return notEarning(lending.markets().filter(marketHeld))
}

// notEarning is the dollar value of the money not lent, or null under one
// cent or when an amount can't be priced.
function notEarning (held: LendingMarket[]): number | null {
  const v = sumUnlent(held)
  return v !== null && v >= 0.01 ? v : null
}

// sumLent is the dollar value of the lent amounts, or null when one is not
// known, or isn't zero and has no rate.
function sumLent (markets: Array<{ fiatTicker: string, decimals: number, lent: LendingAmount }>): number | null {
  let s = 0
  for (const m of markets) {
    const rate = app.tickerRate(m.fiatTicker) ?? 0
    const v = usdOf(m.lent, m.decimals, rate)
    if (v === null) return null
    s += v
  }
  return s
}

// AssetEarning is an asset view's earning card: the rate line, the interest
// since the counting period began, and the lent amount in coins and dollars.
export interface AssetEarning {
  title: string
  interest: string
  coins: string
  usd: string
  note: string
}

export function assetEarning (ta: TickerAsset): AssetEarning | null {
  const markets = ta.lendingMarkets.filter(marketHeld)
  if (markets.length === 0) return null
  // A leftover (leftoverOnly) has no card: the coin reads as nothing lent.
  if (leftoverOnly(cashHolding())) return null
  const fiat = ta.xcRate ?? 0
  let coins: number | null = 0
  let since: number | null = null
  let interest: number | null = 0
  for (const m of markets) {
    const lent = lentOf(m)
    coins = lent === null || coins === null ? null : coins + lent
    const v = usdOf(m.interestThisPeriod, m.decimals, fiat)
    interest = v === null || interest === null ? null : interest + v
    const s = m.interestSince ? Date.parse(m.interestSince) : NaN
    if (Number.isFinite(s)) since = since === null ? s : Math.max(since, s)
  }
  const rate = currentRate(ta.ticker)
  const old = markets.map(m => m.lent.status === 'old' ? amountTime(m.lent) : null).find(x => x !== null) ?? null
  // Lent amounts not read yet, with none known above zero, don't say that
  // anything is lent: the card names the lending account instead.
  const unread = coins === null && !markets.some(m => (lentOf(m) ?? 0) > 0)
  return {
    title: unread ? t('Lending account') : rate === null ? t('Lent out') : tvar('Lent out at {{ rate }} a year', { rate: formatRate(rate) }),
    interest: interest !== null && since !== null
      ? tvar('{{ usd }} since {{ date }}', { usd: signedUsd(interest), date: new Date(since).toLocaleDateString(app.lang || undefined, { month: 'long', day: 'numeric' }) })
      : '',
    // An unknown lent amount is shown as unknown, never as zero.
    coins: coins === null ? '—' : `${Doc.formatConventionalValue(coins, ta.precision)} ${ta.ticker}`,
    usd: coins !== null && fiat > 0 ? cashUsd(coins * fiat) : '',
    note: old !== null ? tvar('Last read {{ age }} ago', { age: Doc.timeSince(old) }) : unread ? t('Not read yet') : ''
  }
}

// assetIdleLine is the sentence under an asset's network balances: what its
// spendable balance could make lent out, from the rates this session already
// has. '' without a checked figure, and while what is lent isn't known
// (lentKnown), as for Cash's idle card.
export function assetIdleLine (ta: TickerAsset): string {
  if (!lentKnown()) return ''
  const fiat = ta.xcRate ?? 0
  const usd = ta.avail * fiat
  const m = couldMakeMonthly(usd, ta.ticker)
  if (m === null) return ''
  return idleSentence(cashUsd(usd), m)
}

// TotalView is the portfolio total as the header shows it, as the rule
// gives it (totals.ts): while the lending side is being checked or
// incomplete, the last complete total, and while something is left out or
// counted as of an older reading, the known part with a note that says
// which; usd is null when there is none and note stands in its place,
// which lending never causes. A total that counts a reading marked old says
// when the lent money was read. transit says what money on its way the
// total leaves out.
export interface TotalView {
  usd: number | null
  note: string
  transit: string
}

export function totalView (totals: PortfolioTotals): TotalView {
  const transit = transitLine()
  const r = totals.rule
  if (r.state === 'partial') return { usd: r.shown, note: missingNote(r), transit }
  if (r.state === 'complete') return { usd: r.shown, note: totals.hasLending ? lastRead(lending.markets(), true) : '', transit }
  return { usd: r.shown, note: withheldNote(r), transit }
}

// totalLabel is the small label under the total in the top bar: what the
// figure is, or why it may be out of date or leave something out. The
// header under the bar says what.
export function totalLabel (totals: PortfolioTotals): string {
  const r = totals.rule
  if (r.state === 'complete') return t('TOTAL VALUE')
  if (r.state === 'withheld') return t('LAST FULL AMOUNT')
  return t('NOT EVERYTHING COUNTED')
}

// transitLine says what money on its way between a wallet and the lending
// account the total leaves out, or is ''.
function transitLine (): string {
  let usd: number | null = 0
  let any = false
  for (const m of lending.markets()) {
    for (const x of m.transit ?? []) {
      any = true
      const c = transitCoins(m, x)
      usd = usd === null || c.usd === null ? null : usd + c.usd
    }
  }
  if (!any) return ''
  return usd !== null && usd > 0
    ? tvar('The total leaves out {{ usd }} on its way to or from Earn.', { usd: cashUsd(usd) })
    : t('The total leaves out money on its way to or from Earn.')
}
