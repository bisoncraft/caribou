// One rule for every total that lent money can be part of: the portfolio's,
// a coin's and Cash's. Every screen that shows one of these totals, its
// shares or its split reads them from here.
//
// A wallet that has never used lending, with no restore lookup pending,
// keeps the totals it always had. Such a total is still kept as the last
// complete one when every balance and price is known, as is one with nothing
// lent, so that a later check never shows a total from before money was
// taken out. Once lending is in use or a lookup is pending, a total is in
// one of three states:
//
//   - complete: the sum is shown and kept as the last complete total, and
//     shares are given of it.
//   - withheld: the lending side of the total is being checked, is
//     incomplete or can't be read, and there is a last complete total: it
//     is shown, with a note.
//   - partial: something is left out of the sum: lending figures being
//     checked with no last complete total (a market whose value may also be
//     counted in a wallet is left out), lending records that can't be read
//     (the wallets are counted alone, as a position read earlier may overlap
//     newer balances), a restore lookup that hasn't finished, a coin held
//     without a price (lent money included), or a wallet without a balance.
//     The sum of what is known is shown with a note that says which. It is
//     never kept, and no shares, split, "Locked" or per-network percentages
//     are given of it.
//
// No lending state leaves a total as a note alone: one that only wallet
// balances or prices leave unknown may be.

import t, { tvar } from './intl'
import app from './application'
import { TickerAsset } from './assets'
import { lending } from './lending'

export type TotalState = 'complete' | 'withheld' | 'partial'

// Withheld is why the lending side of a total is withheld: it is being
// checked or is incomplete ('checking'), or can't be read ('error').
export type Withheld = 'checking' | 'error'

// TotalFacts is what a total's state is worked out from.
export interface TotalFacts {
  // applies reports whether lending is in use or a restore lookup is
  // pending. Without either, the total is as it always was.
  applies: boolean
  withheld: Withheld | null
  // last is the last complete total, or null.
  last: number | null
  // lookup reports whether a pending restore lookup may find lent money
  // that belongs in the total.
  lookup: boolean
  // unpriced names the coins in the total held without a price.
  unpriced: string[]
  // uncounted names the coins in the lending account that this build has
  // no wallet or price for, which the total leaves out for good.
  uncounted?: string[]
  // balancesMissing reports whether a wallet in the total has no balance.
  balancesMissing: boolean
  // known is the sum of what is known: while the lending records can't be
  // read, the wallets' alone.
  known: number
}

// TotalRule is how a total is shown.
export interface TotalRule {
  // applies reports whether the rule's three states apply, as for TotalFacts.
  applies: boolean
  state: TotalState
  // shown is the figure shown: the sum when complete, the last complete
  // total while withheld, the known sum when partial; null when there is
  // none to show and a note stands alone.
  shown: number | null
  withheld: Withheld | null
  // missing says what a partial sum leaves out, one sentence each.
  missing: string[]
  // byLending reports whether lending is a reason the sum is partial: the
  // sum is then shown, zero included, and never leaves its note alone.
  byLending: boolean
  // shares reports whether shares of the total, its split, "Locked" and
  // per-network percentages are given.
  shares: boolean
  // store reports whether the sum is kept as the last complete total.
  store: boolean
}

export function totalRule (f: TotalFacts): TotalRule {
  if (!f.applies) {
    const store = !f.balancesMissing && f.unpriced.length === 0
    return { applies: false, state: 'complete', shown: f.known, withheld: null, missing: [], byLending: false, shares: true, store }
  }
  if (f.withheld !== null && f.last !== null) {
    return { applies: true, state: 'withheld', shown: f.last, withheld: f.withheld, missing: [], byLending: false, shares: false, store: false }
  }
  const missing: string[] = []
  if (f.withheld === 'error') missing.push(t("Money in Earn isn't counted right now"))
  if (f.withheld === 'checking') missing.push(t("Money in Earn isn't fully counted yet"))
  if (f.lookup) missing.push(t('Still looking for lent money'))
  if (f.unpriced.length > 0) missing.push(tvar('{{ names }} not counted: no price right now', { names: listNames(f.unpriced) }))
  const uncounted = f.uncounted ?? []
  if (uncounted.length === 1) missing.push(tvar("{{ names }} in your lending account isn't counted", { names: uncounted[0] }))
  if (uncounted.length > 1) missing.push(tvar("{{ names }} in your lending account aren't counted", { names: listNames(uncounted) }))
  if (f.balancesMissing) missing.push(t("Some balances aren't known yet"))
  if (missing.length === 0) return { applies: true, state: 'complete', shown: f.known, withheld: null, missing, byLending: false, shares: true, store: true }
  // A sum that knows nothing is no figure, and the note stands alone,
  // unless lending is why it is partial: the known sum is then shown, zero
  // included.
  const byLending = f.withheld !== null || f.lookup
  return {
    applies: true,
    state: 'partial',
    shown: f.known > 0 || byLending ? f.known : null,
    withheld: f.withheld,
    missing,
    byLending,
    shares: false,
    store: false
  }
}

// missingNote is a partial total's note, or ''.
export function missingNote (r: TotalRule): string {
  return r.missing.join(' · ')
}

// withheldNote says why the last full amount is shown: the lent money is
// being checked, or can't be read.
export function withheldNote (r: TotalRule): string {
  return r.withheld === 'error'
    ? t("Money in Earn can't be read right now, so this is the last full amount.")
    : t('Lent money is being checked, so this is the last full amount.')
}

// listNames joins names as a list: "USDC and USDT", "A, B and C".
export function listNames (names: string[]): string {
  if (names.length < 2) return names[0] ?? ''
  return tvar('{{ a }} and {{ b }}', { a: names.slice(0, -1).join(', '), b: names[names.length - 1] })
}

// lendingApplies reports whether lending is in use or a restore lookup is
// pending, so that totals follow the rule.
export function lendingApplies (): boolean {
  return lending.state() !== 'none'
}

// lendingWithheld is why the lending side is withheld, or null.
export function lendingWithheld (): Withheld | null {
  switch (lending.state()) {
    case 'checking':
    case 'incomplete':
      return 'checking'
    case 'error':
      return 'error'
  }
  return null
}

// lentKnown reports whether what is lent is known: lending was never used,
// or its figures are complete. While they are being checked or can't be
// read, or a restore's lookup is still looking for lent money, it isn't, and
// no money is called idle: Cash's idle card and a coin's idle sentence both
// go by it.
export function lentKnown (): boolean {
  const state = lending.state()
  return state === 'none' || state === 'complete'
}

// lookupTouches reports whether a pending restore lookup may find lent money
// of a ticker group: the summary serves a market for it.
export function lookupTouches (ticker: string): boolean {
  if (lending.state() !== 'lookup') return false
  return (lending.pair?.lending?.markets ?? []).some(m => m.fiatTicker === ticker)
}

// coinRule is a ticker group's total in whole coins. A coin's own total is
// counted in coins, so its price doesn't matter to it.
export function coinRule (ta: TickerAsset): TotalRule {
  const state = lending.state()
  const withheld = ta.hasLending ? lendingWithheld() : null
  return totalRule({
    applies: state !== 'none',
    withheld,
    last: lending.lastCoinTotals[ta.ticker] ?? null,
    lookup: lookupTouches(ta.ticker),
    unpriced: [],
    balancesMissing: ta.hasWallets && !ta.balancesKnown,
    known: ta.total
  })
}

// unpricedValue is what a row shows for the value of a coin without a
// price: "No price" while the rule applies, as the note beside the total
// names the coin, and a dash otherwise.
export function unpricedValue (): string {
  return lendingApplies() ? t('No price') : '—'
}

// heldUnpriced names the ticker groups among tas held without a price:
// something in a wallet or lent.
export function heldUnpriced (tas: TickerAsset[]): string[] {
  return tas.filter(ta => !(app.tickerRate(ta.ticker) ?? 0) && (ta.walletTotal > 0 || ta.lendingValue > 0)).map(ta => ta.name)
}
