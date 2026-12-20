// The Cash view's sections as figures and wording, with no layout: the
// holding, its rows, the notes about them, the recent activity, the no-cash
// state and the ways to add cash. The desktop view and the mobile screen
// render these.

import { useEffect } from 'react'
import t, { tvar } from './intl'
import app from './application'
import Doc from './doc'
import { ActivateLabels } from './assets'
import { CoreNote } from './registry'
import { useCoreSubscriptions, useForceUpdate } from './hooks'
import { FeedEntry } from './activity'
import { useClassFeed } from './classFeed'
import { IntentsSwap, StateSuccess, stateLabel, swapIsActive } from './intents'
import { txAmountSign, txShowsAmount, txStatus, txTitle } from './tx'
import { formatShare } from './gold'
import { shortDate } from './goldView'
import {
  CASH_TICKER, CashHolding, CashMarket, CashRow, CashTransit, OtherCoins, UnpricedAmount, cashHolding, cashUsd, formatCash, isCash,
  isCashTicker, availableAmount, leftoverOnly, otherCoins, recordedInterest, signedUsd, cashUsdApprox
} from './cash'
import { couldMakeMonthly, fetchLendingRates } from './lending'
import { opView } from './lendingFeed'
import { lentKnown, listNames, missingNote, withheldNote } from './totals'

// ACTIVITY_ROWS is the length of the recent list. Each Cash ticker's history
// is fetched in batches of ACTIVITY_BATCH, more than the rows shown, since the
// legs of a swap fold into the swap's row.
export const ACTIVITY_ROWS = 5
const ACTIVITY_BATCH = 10

/*
 * The holding
 */

export interface CashScreen {
  holding: CashHolding
  // other is what else the wallet holds, for the no-cash state.
  other: OtherCoins
}

// useCashScreen redraws on balance, rate, wallet and sync changes and works
// out the holding. A balance note reaches onBalance, so the note feed handles
// the others only. A new lending pair or new rates reach onBalance too.
// Opening the view fetches the public lending rates, which carry no wallet
// address, so that it can say what idle cash could make.
export function useCashScreen (): CashScreen {
  const redraw = useForceUpdate()
  useEffect(() => { fetchLendingRates() }, [])
  useCoreSubscriptions({
    onBalance: redraw,
    onRate: redraw,
    onNote: (n: CoreNote) => {
      switch (n.type) {
        case 'walletstate':
        case 'walletconfig':
        case 'walletsync':
          redraw()
      }
    }
  }, [redraw])
  return { holding: cashHolding(), other: otherCoins() }
}

// cashIntro is the line under the view's title.
export function cashIntro (hasCash: boolean): string {
  return hasCash
    ? t('US dollars you hold as USDC and USDT. Each coin is meant to always be worth $1.')
    : t('US dollars held as USDC and USDT. Each coin is meant to always be worth $1.')
}

// heroAmounts is the holding as the hero shows it: the dollar total when any
// of it is priced, else the coin amounts of each group. While lending is in
// use or a restore lookup is pending, it follows the rule (totals.ts): while
// the lending side is withheld, the last complete holding, and while
// something is left out, the known part; or neither when there is none,
// and heroNote says why.
export function heroAmounts (h: CashHolding): { usd: string | null, coins: string[] } {
  if (h.rule.state !== 'complete') return { usd: h.rule.shown === null ? null : cashUsd(h.rule.shown), coins: [] }
  const priced = h.rows.some(r => r.usd !== null && r.amount > 0) || (h.lending?.valueUsd ?? 0) > 0
  if (priced || h.unpriced.length === 0) return { usd: cashUsd(h.usd), coins: [] }
  return { usd: null, coins: h.unpriced.map(u => `${formatCash(u.amount, u.precision)} ${u.ticker}`) }
}

// shareLine states the holding's share of the portfolio, or '' without one.
export function shareLine (h: CashHolding): string {
  return h.share === null ? '' : tvar('{{ pct }} of your portfolio', { pct: formatShare(h.share) })
}

// unpricedNote explains dollar figures left out for want of a rate, or ''
// when every group held is priced. With some groups priced, the others are
// named with their amounts, which the total leaves out.
export function unpricedNote (h: CashHolding): string {
  // While the rule applies, the hero's note names what isn't counted.
  if (h.unpriced.length === 0 || h.rule.applies) return ''
  const priced = h.rows.some(r => r.usd !== null && r.amount > 0)
  if (!priced) {
    return tvar("Prices for {{ names }} aren't available right now, so only coin amounts are shown.", { names: listNames(h.unpriced.map(u => u.name)) })
  }
  const amounts = h.unpriced.map((u: UnpricedAmount) => `${formatCash(u.amount, u.precision)} ${u.ticker}`)
  return tvar("There's no price for {{ amounts }} right now, so it isn't counted in the total.", { amounts: listNames(amounts) })
}

// heroNote says why the holding shown isn't the current sum, or is ''. It
// stands in place of the number when there is no figure, which lending
// never causes. A holding that leaves something out says which; one that
// counts a lending reading marked old says when the lent money was read;
// the last full amount, shown while the lent money is checked or can't be
// read, says so, and why while it is being checked (lendingNote gives the
// other reason).
export function heroNote (h: CashHolding): string {
  if (h.rule.state === 'partial') return missingNote(h.rule)
  if (!h.lending) return ''
  // While the records can't be read, the lending note below says so once.
  if (!h.complete) return h.rule.withheld === 'error' ? t('Last full amount') : withheldNote(h.rule)
  const old = h.lending.markets.reduce((at: number | null, m) => m.status === 'old' && m.time !== null ? Math.min(at ?? m.time, m.time) : at, null)
  return old === null ? '' : tvar('Lent money last read {{ age }} ago', { age: Doc.timeSince(old) })
}

export const syncingNote = (): string => t('Some of your dollar wallets are still syncing, so the amounts may not be complete yet.')

// currentNote qualifies the holding when part of it is not current: a wallet
// that is not connected shows its last known amount, and one that has
// reported nothing is left out. '' when every amount is current. It applies
// with or without cash shown, since a wallet left out may hold some.
export function currentNote (h: CashHolding): string {
  // While the rule applies, the hero's note says that a balance isn't known.
  const unknown = h.unknown && !h.rule.applies
  if (h.stale && unknown) return t("Some of your dollar wallets aren't connected or haven't reported an amount, so this may not be complete or current.")
  if (h.stale) {
    return h.hasCash
      ? t("Some of your dollar wallets aren't connected, so their amounts are the last ones known.")
      : t("A dollar wallet isn't connected, so there may be dollars not shown here.")
  }
  if (unknown) return t("Some of your dollar wallets haven't reported an amount yet, so this may not be complete.")
  return ''
}

// splitNote explains that balances on different networks are separate and
// names the largest available balance, or is '' with a single row. The
// largest is named only when every current row is priced, so that it
// compares dollars. It is the balance before any network fee, which the
// send form works out.
export function splitNote (h: CashHolding): string {
  if (h.rows.length < 2) return ''
  const first = t('Dollars on different networks are separate balances.')
  if (h.ready.length === 0) return `${first} ${t('None of it is ready to send right now.')}`
  const r = h.largestAvailable
  if (!r) return first
  const where = r.networkName ? tvar('{{ ticker }} on {{ network }}', { ticker: r.ticker, network: r.networkName }) : r.ticker
  return `${first} ${tvar('The largest available balance is {{ amount }}, {{ where }}.', { amount: availableAmount(r), where })}`
}

/*
 * Lending
 */

// formatRate formats a yearly rate as a percent to one decimal, rounded
// down: "10.2%".
export function formatRate (rate: number): string {
  const tenths = Math.floor(rate * 1000 + 1e-9) / 10
  return `${tenths.toLocaleString(app.lang || undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 })}%`
}

// monthly formats what money could make in a month: "$27", "$9.43".
function monthly (usd: number): string {
  return cashUsdApprox(usd)
}

// CashSplit is the hero's split of the holding between the money ready to
// use and the money earning interest.
export interface CashSplit {
  ready: string
  earning: string
  // readyPct and earningPct size the bar, or are null while the holding
  // isn't complete or a part has no price, when no bar is shown.
  readyPct: number | null
  earningPct: number | null
  // interestSince is the current counting period's interest with its start
  // ("+$55.17 since September 17"), interestSoFar every period's ("+$55.17
  // so far"). Either is '' when not known.
  interestSince: string
  interestSoFar: string
  // unlent says what sits in the lending account without being lent, or is
  // ''.
  unlent: string
}

// sumUsd adds dollar figures, or returns null when any is null.
function sumUsd (vs: Array<number | null>): number | null {
  let s = 0
  for (const v of vs) {
    if (v === null) return null
    s += v
  }
  return s
}

// cashSplit is the split, or null when nothing is lent, all that is lent is
// a leftover (leftoverOnly), or the holding leaves something out: a sum
// missing a part is not divided.
export function cashSplit (h: CashHolding): CashSplit | null {
  const l = h.lending
  if (!l || l.markets.length === 0 || h.rule.state === 'partial' || leftoverOnly(h)) return null
  const lent = sumUsd(l.markets.map(m => m.lentUsd))
  const ready = h.readyUsd
  const whole = lent === null ? 0 : ready + lent
  const barred = h.rule.shares && lent !== null && whole > 0
  const earningPct = barred ? Math.round((lent as number) / whole * 100) : null
  // Interest since a date is given only when every market held has its
  // period started on the same day; otherwise the interest recorded so far,
  // as Earn counts it, markets taken out included.
  const since = new Set(l.markets.map(m => m.interestSince === null ? '' : new Date(m.interestSince).toDateString()))
  const thisUsd = sumUsd(l.markets.map(m => m.interestThisUsd))
  const allUsd = recordedInterest()
  const first = l.markets[0].interestSince
  return {
    ready: cashUsd(ready),
    earning: lent === null ? '—' : cashUsd(lent),
    readyPct: earningPct === null ? null : 100 - earningPct,
    earningPct,
    interestSince: thisUsd !== null && since.size === 1 && first !== null
      ? tvar('{{ usd }} since {{ date }}', { usd: signedUsd(thisUsd), date: longDate(first) })
      : allUsd !== null ? tvar('{{ usd }} so far', { usd: signedUsd(allUsd) }) : '',
    interestSoFar: allUsd !== null ? tvar('{{ usd }} so far', { usd: signedUsd(allUsd) }) : '',
    unlent: l.unlentUsd > 0
      ? tvar("{{ usd }} is in your lending account and isn't lent.", { usd: cashUsd(l.unlentUsd) })
      : ''
  }
}

// longDate formats a day as "September 17".
function longDate (ms: number): string {
  return new Date(ms).toLocaleDateString(app.lang || undefined, { month: 'long', day: 'numeric' })
}

// idleMonthly is about what the ready money could make in a month lent out,
// or null without a checked 30-day figure, with nothing ready, or while what
// is lent isn't known (lentKnown), as for a coin's idle sentence.
export function idleMonthly (h: CashHolding): string | null {
  if (!lentKnown()) return null
  const m = couldMakeMonthly(h.readyUsd, CASH_TICKER)
  // A month's worth under one cent says nothing worth reading.
  return m === null || !(m >= 0.01) ? null : monthly(m)
}

// idleLine is the sentence beside the ready money while some is lent, or ''
// without a projection. The phone leads with the money making nothing.
export function idleLine (h: CashHolding, lead = false): string {
  const m = idleMonthly(h)
  if (m === null) return ''
  return lead
    ? tvar('Your ready cash is making nothing. Lent out, it could make about {{ usd }} a month.', { usd: m })
    : tvar('Lent out, this could make about {{ usd }} a month.', { usd: m })
}

// idleSentence says what an idle amount could make in a month, or ''
// when that is under one cent.
export function idleSentence (usd: string, month: number): string {
  if (!(month >= 0.01)) return ''
  return tvar('This {{ usd }} is idle. It could make about {{ month }} a month.', { usd, month: monthly(month) })
}

// nothingLent reports that the cash is known to make nothing: lending was
// never used, or its figures are complete and nothing is lent or on its way,
// or all that is lent is a leftover (leftoverOnly). While they are being
// checked or can't be read, or a restore's lookup is still looking for lent
// money, that isn't known.
export function nothingLent (h: CashHolding): boolean {
  if (!lentKnown()) return false
  const l = h.lending
  return !l || (l.markets.length === 0 && l.transit.length === 0) || leftoverOnly(h)
}

// IdleCard is the prompt shown while nothing is lent: what the cash could
// make in a month. amount is set large and per after it.
export interface IdleCard {
  head: string
  amount: string
  per: string
  line: string
}

export function idleCard (h: CashHolding): IdleCard | null {
  if (!nothingLent(h)) return null
  const m = idleMonthly(h)
  if (m === null) return null
  return {
    head: t('This money is making you nothing.'),
    amount: m,
    per: t('a month'),
    line: t('is about what it could make if you lent it out, going by the last 30 days.')
  }
}

// lendingNote says what the lending figures need said: that the records
// can't be read while the hero counts the last known value, which its note
// dates. '' otherwise.
export function lendingNote (h: CashHolding): string {
  const l = h.lending
  if (!l || l.state !== 'error') return ''
  return t("Your lent money can't be read right now.")
}

// transitNote says that money on its way is left out of the holding, or is
// ''.
export function transitNote (h: CashHolding): string {
  const l = h.lending
  if (!l || l.transit.length === 0) return ''
  return l.transitUsd !== null && l.transitUsd > 0
    ? tvar("{{ usd }} on its way between your wallet and Earn isn't counted until it arrives.", { usd: cashUsd(l.transitUsd) })
    : t("Money on its way between your wallet and Earn isn't counted until it arrives.")
}

// EarnRow is a row of the dollars table for a lending market or for money on
// its way. state is the second column, and stateEarning marks the rate.
export interface EarnRow {
  key: string
  ticker: string
  assetID: number | null
  name: string
  sub: string
  state: string
  stateEarning: boolean
  main: string
  detail: string
  // detailGain marks a detail that is interest, shown as a gain.
  detailGain: boolean
  notes: RowNote[]
  // stateBusy marks a state that is being checked: drawn with a spinner
  // before the words.
  stateBusy?: boolean
}

// marketNotes says how current a market's figures are.
function marketNotes (m: CashMarket): RowNote[] {
  if (m.error && m.time !== null) return [{ text: tvar("Can't be read right now. Last read {{ age }} ago", { age: Doc.timeSince(m.time) }), warn: true }]
  if (m.status === 'old' && m.time !== null) return [{ text: tvar('Last read {{ age }} ago', { age: Doc.timeSince(m.time) }), warn: true }]
  if (m.status === 'checking') return [{ text: t('Being checked'), warn: false, busy: true }]
  if (m.status === 'unknown') return [{ text: t('Not read yet'), warn: true }]
  return []
}

// earnRows lists the lent money, the money in the lending account that isn't
// lent, and the money on its way, as rows of the dollars table. A leftover
// (leftoverOnly) has no row: with it, nothing else is in the account or on
// its way.
export function earnRows (h: CashHolding): EarnRow[] {
  const l = h.lending
  if (!l || leftoverOnly(h)) return []
  const rows: EarnRow[] = []
  for (const m of l.markets) {
    const notes = marketNotes(m)
    if (m.lent === null && (m.status === 'unknown' || m.status === 'checking')) {
      // An amount not read yet: the row names the lending account and says
      // the amount isn't known, never that anything is lent or earning.
      rows.push({
        key: `lent:${m.ticker}`,
        ticker: m.ticker,
        assetID: null,
        name: m.name,
        sub: t('Lending account'),
        state: m.status === 'checking' ? t('Being checked') : t('Not read yet'),
        stateBusy: m.status === 'checking',
        stateEarning: false,
        main: '—',
        detail: '',
        detailGain: false,
        notes: []
      })
    } else if ((m.lent ?? 0) > 0 || m.status === 'unknown') {
      rows.push({
        key: `lent:${m.ticker}`,
        ticker: m.ticker,
        assetID: null,
        name: m.name,
        sub: t('Lent out'),
        state: m.rate !== null ? tvar('Earning {{ rate }}', { rate: formatRate(m.rate) }) : t('Earning'),
        stateEarning: true,
        // Without a price, the row shows the coin amount, as a wallet row does.
        main: m.lentUsd !== null ? cashUsd(m.lentUsd) : m.lent !== null ? `${formatCash(m.lent, m.precision)} ${m.ticker}` : '—',
        detail: m.lentUsd === null && m.lent !== null
          ? t('No price')
          : m.interestAllUsd !== null ? tvar('{{ usd }} interest', { usd: signedUsd(m.interestAllUsd) }) : '',
        detailGain: m.lentUsd !== null && m.interestAllUsd !== null,
        notes
      })
    }
    if ((m.unlent ?? 0) > 0) {
      rows.push({
        key: `unlent:${m.ticker}`,
        ticker: m.ticker,
        assetID: null,
        name: m.name,
        sub: t('In your lending account'),
        state: t('Not lent'),
        stateEarning: false,
        detailGain: false,
        main: m.unlentUsd !== null ? cashUsd(m.unlentUsd) : `${formatCash(m.unlent ?? 0, m.precision)} ${m.ticker}`,
        detail: m.unlentUsd !== null ? `${formatCash(m.unlent ?? 0, m.precision)} ${m.ticker}` : t('No price'),
        notes
      })
    }
  }
  for (const x of l.transit) rows.push(transitRow(x))
  return rows
}

function transitRow (x: CashTransit): EarnRow {
  const coins = x.amount === null ? '—' : `${formatCash(x.amount, x.precision)} ${x.ticker}`
  return {
    key: `transit:${x.key}`,
    ticker: x.ticker,
    assetID: x.assetID,
    name: x.ticker,
    sub: x.toEarn ? t('On its way to Earn') : t('On its way to your wallet'),
    state: x.checking ? t('Being checked') : t('Not counted yet'),
    stateBusy: x.checking,
    stateEarning: false,
    detailGain: false,
    main: x.usd !== null ? cashUsd(x.usd) : coins,
    detail: x.usd !== null ? coins : '',
    notes: []
  }
}

// rowState is a wallet row's state when nothing needs saying about it: idle
// while nothing is known to be lent and it could earn (a checked 30-day
// figure is in), as the prompt above says; ready to use while lending is in
// use otherwise, whether or not its figures can be read.
export function rowState (r: CashRow, h: CashHolding): string {
  if (!r.canSend) return ''
  if (nothingLent(h)) return idleMonthly(h) !== null ? t('Idle') : ''
  return t('Ready to use')
}

/*
 * Rows
 */

// rowNetwork is a row's second line: the network the balance is on.
export function rowNetwork (r: CashRow): string {
  return r.networkName ? tvar('On {{ network }}', { network: r.networkName }) : r.ticker
}

// rowCoins is a row's amount in coins with the ticker.
export function rowCoins (r: CashRow): string {
  return `${formatCash(r.amount, r.precision)} ${r.ticker}`
}

// rowAmounts is a row's amount column: the dollar value over the coins, the
// coins over "No price" without a rate, or a dash for an amount not known.
export function rowAmounts (r: CashRow): { main: string, sub: string } {
  if (r.unknown) return { main: '—', sub: '' }
  if (r.usd === null) return { main: rowCoins(r), sub: t('No price') }
  return { main: cashUsd(r.usd), sub: rowCoins(r) }
}

// RowNote is a short state of a row. warn marks a state that stops a send.
export interface RowNote {
  text: string
  warn: boolean
  // busy marks figures being checked: drawn with a spinner before the words.
  busy?: boolean
}

// rowNotes lists what a row's amount needs said: a wallet still syncing or
// not running, a network fee it cannot pay, and the parts locked or pending.
export function rowNotes (r: CashRow): RowNote[] {
  const notes: RowNote[] = []
  if (r.unknown && !r.stale) notes.push({ text: t('Amount not known yet'), warn: true })
  if (r.stale) {
    notes.push({
      text: r.unknown
        ? t('Not connected. Amount not known')
        : r.staleSince !== null
          ? tvar('Not connected. Last known {{ age }} ago', { age: Doc.timeSince(r.staleSince) })
          : t('Not connected. Last known amount'),
      warn: true
    })
  }
  if (r.syncPct !== null) notes.push({ text: tvar('syncing_pct', { pct: String(r.syncPct) }), warn: false })
  if (r.feeTicker) notes.push({ text: tvar('Needs {{ ticker }} to send', { ticker: r.feeTicker }), warn: true })
  if (r.locked > 0) notes.push({ text: tvar('{{ amount }} locked', { amount: formatCash(r.locked, r.precision) }), warn: false })
  if (r.pending > 0) notes.push({ text: tvar('{{ amount }} pending', { amount: formatCash(r.pending, r.precision) }), warn: false })
  return notes
}

/*
 * The Portfolio card
 */

// CashCard is the compact entry to the Cash view on the phone's Portfolio:
// the names of the groups held, the holding's value and its share. With no
// cash, names is '' and the card reads as empty.
export interface CashCard {
  names: string
  // usd is the total, or '' with no cash or with part of it unpriced.
  usd: string
  share: string
  // note says that part of the holding is not current ("Not connected",
  // "Not known yet", or "Syncing" with nothing held yet), or is ''. It takes
  // the share's place, and with no cash the place of "None yet". warn marks
  // the first two.
  note: string
  warn: boolean
  // missing says what the total leaves out, or is ''. It is too long for
  // the share's place, so it takes the names' place, and note is ''.
  missing: string
}

// cardNote is the Cash card's note: why the holding can't be read, what it
// leaves out, or what part of it isn't current; '' when nothing needs saying.
function cardNote (h: CashHolding, unreadable: boolean): string {
  if (unreadable) return t("Can't be read right now")
  if (h.stale) return t('Not connected')
  if (h.unknown) return t('Not known yet')
  if (!h.complete) return t('Last full amount')
  return !h.hasCash && h.syncing ? t('Syncing') : ''
}

export function cashCard (): CashCard {
  const h = cashHolding()
  const unreadable = h.lending?.state === 'error'
  const warn = h.stale || h.unknown || unreadable
  const missing = h.rule.state === 'partial' ? missingNote(h.rule) : ''
  const note = missing ? '' : cardNote(h, unreadable)
  // Without cash, the card has no figure, unless it shows the last full
  // amount or lending is why the holding is partial: lending never leaves a
  // note alone.
  if (!h.hasCash) {
    const usd = (h.rule.byLending || h.rule.state === 'withheld') && h.rule.shown !== null ? cashUsd(h.rule.shown) : ''
    return { names: '', usd, share: '', note, warn, missing }
  }
  const names: string[] = []
  for (const r of h.rows) if (r.amount > 0 && !names.includes(r.name)) names.push(r.name)
  // A leftover (leftoverOnly) names no coin.
  if (!leftoverOnly(h)) for (const m of h.lending?.markets ?? []) if (!names.includes(m.name)) names.push(m.name)
  // The card shows the holding as the rule gives it, never a sum that knows
  // nothing; without the rule, none with part of it unpriced.
  const usd = h.rule.applies
    ? (h.rule.shown === null ? '' : cashUsd(h.rule.shown))
    : h.unpriced.length === 0 ? cashUsd(h.usd) : ''
  return {
    names: names.join(' · '),
    usd,
    share: h.share === null ? '' : formatShare(h.share),
    note,
    warn,
    missing
  }
}

/*
 * Recent activity
 */

// CashFeedRow is one recent row. entry opens it, which each platform does its
// own way.
export interface CashFeedRow {
  key: string
  title: string
  sub: string
  // amount is the amount moved with its sign and ticker, or '' without one.
  amount: string
  incoming: boolean
  // usd is the amount's dollar value, or '' without one or without a rate.
  // A trade between two dollar coins puts the amount received here instead,
  // with its sign and ticker.
  usd: string
  // failed marks a transaction that was mined but rejected: nothing moved
  // but its fee. The row shows it before sub, as the activity list does.
  failed: boolean
  // note is a lending operation's note (OpView.note), or ''.
  note: string
  entry: FeedEntry
}

// moved formats an amount of a Cash asset with its sign, and its dollar
// value.
function moved (assetID: number, atoms: number, sign: string): { amount: string, usd: string } {
  const a = app.user?.assets[assetID]
  if (!a) return { amount: '', usd: '' }
  const ticker = a.unitInfo.conventional.unit
  const cf = a.unitInfo.conventional.conversionFactor
  const v = atoms / cf
  const rate = app.tickerRate(a.tickerGroup || ticker) ?? 0
  return {
    amount: `${sign}${formatCash(v, Math.round(Math.log10(cf)))} ${ticker}`,
    usd: rate > 0 ? cashUsd(v * rate) : ''
  }
}

function feedRow (entry: FeedEntry): CashFeedRow {
  if (entry.op) {
    const v = opView(entry.op)
    // The amount is formatted as this list formats its transactions, in the
    // coin opView reads it in.
    const amount = v.coins ? `${v.incoming ? '+' : ''}${formatCash(v.coins.value, v.coins.precision)} ${v.coins.ticker}` : ''
    return {
      key: `op:${entry.op.id}`,
      title: v.title,
      sub: [v.sub, v.interest].filter(Boolean).join(' · '),
      amount,
      usd: v.usd,
      incoming: v.incoming,
      failed: false,
      note: v.note,
      entry
    }
  }
  if (entry.tx) {
    const { tx, variant } = entry.tx
    const net = variant.token ? app.user?.assets[variant.token.networkID]?.name : app.user?.assets[variant.assetID]?.name
    // A rejected transaction was mined but had no effect, so it shows as
    // failed with no amount, as the activity list shows it.
    const failed = tx.rejected === true
    const when = tx.confirmed ? shortDate(tx.timestamp) : txStatus(tx)
    const sign = txAmountSign(tx.type)
    const m = txShowsAmount(tx.type) && !failed ? moved(variant.assetID, tx.amount, sign) : { amount: '', usd: '' }
    return {
      key: `tx:${tx.id}`,
      title: txTitle(tx, variant.ticker),
      sub: net ? `${net} · ${when}` : when,
      ...m,
      incoming: sign === '+' && !failed,
      failed,
      note: '',
      entry
    }
  }
  const s = entry.swap as IntentsSwap
  const unit = (id: number, fallback: string) => app.user?.assets[id]?.unitInfo.conventional.unit ?? fallback
  const active = swapIsActive(s)
  const done = s.state === StateSuccess
  const sub = done ? shortDate(entry.time) : stateLabel(s.state)
  const base = { key: `swap:${s.depositAddress}`, sub, failed: false, note: '', entry }
  // A trade between two dollar coins is neither getting nor spending
  // dollars, so it names both coins and shows both amounts.
  if (isCash(s.originAssetID) && isCash(s.destAssetID)) {
    const from = unit(s.originAssetID, s.originAsset)
    const to = unit(s.destAssetID, s.destAsset)
    const paid = done || active ? moved(s.originAssetID, s.atomsIn, '−').amount : ''
    const got = done || active ? moved(s.destAssetID, s.atomsOut, active ? '+~' : '+').amount : ''
    return {
      ...base,
      title: done ? tvar('Traded {{ a }} for {{ b }}', { a: from, b: to }) : tvar('Trading {{ a }} for {{ b }}', { a: from, b: to }),
      amount: paid,
      usd: got,
      incoming: false
    }
  }
  const buying = isCash(s.destAssetID)
  const other = buying ? unit(s.originAssetID, s.originAsset) : unit(s.destAssetID, s.destAsset)
  let m = { amount: '', usd: '' }
  if (done || active) m = buying ? moved(s.destAssetID, s.atomsOut, active ? '+~' : '+') : moved(s.originAssetID, s.atomsIn, '−')
  return {
    ...base,
    title: done
      ? (buying ? tvar('Traded {{ ticker }} for dollars', { ticker: other }) : tvar('Traded dollars for {{ ticker }}', { ticker: other }))
      : (buying ? t('Getting dollars') : t('Trading dollars')),
    ...m,
    incoming: buying
  }
}

// useCashFeed lists the newest Cash transactions and swaps.
export function useCashFeed (): CashFeedRow[] {
  return useClassFeed(isCashTicker, isCash, ACTIVITY_ROWS, ACTIVITY_BATCH).map(feedRow)
}

/*
 * No cash yet, and adding cash
 */

// EmptyHero is the no-cash hero. amount is null when the line stands alone;
// muted marks a zero or a dash.
export interface EmptyHero {
  amount: string | null
  line: string
  muted: boolean
}

// emptyHero is the no-cash hero. While lent money may be part of the holding
// and the total isn't complete (a restore's lookup pending, records that
// can't be read), it is the total the rule gives, or its note alone: the
// holding is not known to be zero. Otherwise it is $0.00 and the empty line
// when every Cash amount is known, or a dash and no line while one has not
// been reported or is still syncing.
export function emptyHero (h: CashHolding, other: OtherCoins): EmptyHero {
  if (h.rule.applies && h.rule.state !== 'complete') {
    return { amount: h.rule.shown === null ? null : cashUsd(h.rule.shown), line: heroNote(h), muted: false }
  }
  if (h.unknown || h.syncing) return { amount: '—', line: '', muted: true }
  return { amount: cashUsd(0), line: emptyLine(other), muted: true }
}

// emptyLine is the no-cash hero's line, with the value of the coins that
// could be traded for dollars when there are any.
export function emptyLine (other: OtherCoins): string {
  if (!(other.usd >= 0.01)) return t('No dollars yet.')
  return tvar('No dollars yet. You do have about {{ usd }} in coins you could turn into some.', { usd: cashUsdApprox(other.usd) })
}

// AddOption is one way to add cash.
export interface AddOption {
  title: string
  text: string
}

// tradeOption offers a trade for dollars, naming the coins held, or is null
// when nothing else is held.
export function tradeOption (other: OtherCoins): AddOption | null {
  const [a, b] = other.names
  if (!a) return null
  return {
    title: t('Trade a coin for dollars'),
    text: b
      ? tvar('Sell some {{ a }}, {{ b }} or another coin you hold.', { a, b })
      : tvar('Sell some {{ a }}.', { a })
  }
}

export function receiveOption (): AddOption {
  return { title: t('Have dollars sent to you'), text: t('Get an address to give to an exchange or a friend.') }
}

// cashActivateLabels words the setup of the dollar coin a trade delivers,
// or that a request for dollars asks for, when it has no wallet yet.
export function cashActivateLabels (purpose: 'trade' | 'receive'): ActivateLabels {
  const token = app.tickerMap?.[CASH_TICKER]?.name ?? CASH_TICKER
  return {
    note: purpose === 'trade'
      ? tvar('{{ token }} needs to be added to this wallet before a trade can deliver dollars to it.', { token })
      : tvar('{{ token }} needs to be added to this wallet before it can give you an address to receive dollars.', { token }),
    cancel: t('Cancel'),
    confirm: tvar('Add {{ token }}', { token })
  }
}

// goodFor lists what dollars are good for, for the no-cash state.
export function goodFor (): AddOption[] {
  return [
    { title: t('Sit out the swings'), text: t('Coins jump around. These are meant to hold at a dollar while you decide what to do next.') },
    { title: t('Send money any day'), text: t('It usually arrives within minutes, at night and on weekends too.') }
  ]
}

// About these dollars: who issues them, and that they can slip.
// On BNB Smart Chain both coins are Binance-Peg tokens, issued by Binance
// against the originals (wallet/asset/bnb/params.go).
export const aboutIssuers = (): string => t('USDC is issued by Circle and USDT by Tether. On BNB Smart Chain, both are versions issued by Binance. Each company says it holds a dollar, or something worth a dollar, for every coin.')
export const aboutSlipLead = (): string => t('They can slip.')
export const aboutSlip = (): string => t('In March 2023 USDC fell to about 88 cents for a weekend before it recovered. Caribou shows the market price, not an assumed $1.')
