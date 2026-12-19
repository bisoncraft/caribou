// The Earn page as figures and wording, with no layout: the page before
// money is first lent and the page with money lent, their notices, the rate
// chart and the sections about how lending works and what can go wrong. The
// desktop view renders these.
//
// The page before the first time reads public figures only: the rates and
// the pool's state, neither of which carries a wallet address. The lending
// account is read only while lending is in use.

import { useEffect, useState } from 'react'
import t, { tparts, tvar } from './intl'
import app from './application'
import Doc from './doc'
import { CoreNote } from './registry'
import { useCoreSubscriptions, useForceUpdate } from './hooks'
import {
  CASH_TICKER, CashHolding, CashMarket, LEFTOVER_USD, cashHolding, cashUsd, formatCash, hasAmount, holdsOtherCoins, isCashMarket, isCashTicker,
  leftoverOnly, readyValue, recordedInterest, signedUsd, cashUsdApprox, underCent
} from './cash'
import {
  ADMIT_GAP, ADMIT_WINDOW, LendingMarketRates, LendingOp, LendingPool, LendingRateMonth, OpSupply, OpSweep, OpWithdraw,
  couldMakeMonthly, couldMakeOver, currentRate, exactCoins, lending, projectionRate
} from './lending'
import { opCoins, opTicker } from './lendingFeed'
import { returnedText } from './refunds'
import { formatRate, idleMonthly } from './cashView'
import { lentKnown } from './totals'

// leftoverOnly lives with the holding (cash.ts), where Cash can use it too.
export { LEFTOVER_USD, leftoverOnly }

// RHEA's legal documents, linked where the page names who runs the pool.
export const RHEA_TERMS_URL = 'https://guide.rhea.finance/docs/rhea-finance-terms-of-services'
export const RHEA_PRIVACY_URL = 'https://guide.rhea.finance/docs/rhea-finance-privacy-policy'

// ConsentPart is a piece of the consent sentence: text, or a link's text
// with the page it opens.
export interface ConsentPart {
  text: string
  href?: string
}

// consentParts is a first lend's consent, one sentence with RHEA Finance's
// terms and privacy policy linked inline.
export function consentParts (): ConsentPart[] {
  const links: Record<string, string> = { terms: RHEA_TERMS_URL, privacy: RHEA_PRIVACY_URL }
  return tparts("I have read RHEA Finance's <terms>terms</terms> and <privacy>privacy policy</privacy> and I understand the risks")
    .map(p => ({ text: p.text, href: p.tag !== undefined ? links[p.tag] : undefined }))
}

// ACCOUNT_POLL_MS spaces reads of the lending account while money can't
// be taken out: a found account's checks, or an operation being verified,
// end with chain time.
export const ACCOUNT_POLL_MS = 60_000
// POOL_POLL_MS is how often the pool and the rates are read again while the
// page is open.
export const POOL_POLL_MS = 300_000

// SLOW_MS is how long an operation runs before it is taking longer than
// usual.
export const SLOW_MS = 10 * 60_000

// CLOCK_MS is how often the page's clock ticks.
export const CLOCK_MS = 30_000

// STATE_SUBMIT_UNKNOWN is a withdrawal whose submission has no answer.
const STATE_SUBMIT_UNKNOWN = 'SUBMIT_UNKNOWN'
const STATE_UNATTRIBUTED = 'NONCE_CONSUMED_UNATTRIBUTED'

// CONTRACT_RUNNING is the pool's mode while it takes new money.
const CONTRACT_RUNNING = 'Running'

/*
 * The screen
 */

export interface EarnScreen {
  holding: CashHolding
  now: number
}

// useEarnScreen redraws on balance, rate, lending and wallet changes and
// works out the holding. Opening the page reads the public rates and the
// pool's state, and the operations while lending is in use. The lending
// account is read while an accepted summary names one: when the page
// opens, at each summary accepted, and about once a minute while a found
// account's checks are under way. The pool and the rates are read again
// every five minutes.
export function useEarnScreen (): EarnScreen {
  const redraw = useForceUpdate()
  const [now, setNow] = useState(Date.now)
  // The page's clock: every age on the page is judged by it. It ticks every
  // CLOCK_MS while the page is open and when its tab is shown again.
  useEffect(() => {
    const tick = () => {
      const at = Date.now()
      lending.expirePools(at)
      setNow(at)
    }
    const shown = () => { if (document.visibilityState === 'visible') tick() }
    tick()
    const id = setInterval(tick, CLOCK_MS)
    document.addEventListener('visibilitychange', shown)
    return () => {
      clearInterval(id)
      document.removeEventListener('visibilitychange', shown)
    }
  }, [])
  useEffect(() => {
    lending.fetchRates()
    lending.fetchPools()
    lending.loadOps()
    const unwatch = lending.watchAccount()
    const k = lending.subscribe(redraw)
    const id = setInterval(() => {
      lending.fetchPools()
      lending.fetchRates()
    }, POOL_POLL_MS)
    return () => {
      unwatch()
      lending.unsubscribe(k)
      clearInterval(id)
    }
  }, [redraw])
  useCoreSubscriptions({
    onBalance: redraw,
    onRate: redraw,
    onNote: (n: CoreNote) => {
      switch (n.type) {
        case 'rheasummary':
        case 'walletstate':
        case 'walletconfig':
        case 'walletsync':
          redraw()
      }
    }
  }, [redraw])
  const holding = cashHolding()
  // While money can't be taken out, for a found account's checks or after
  // an ordinary operation, the account is read again now and then.
  const closed = foundChecks(holding) !== null || lending.admission?.open === false
  useEffect(() => {
    if (!closed) return
    const id = setInterval(() => { lending.fetchAccount() }, ACCOUNT_POLL_MS)
    return () => clearInterval(id)
  }, [closed])
  return { holding, now }
}

/*
 * Which page
 */

// earnHeld reports whether the page is the one with money lent: something
// lent, in the lending account or on its way, an operation under way, or
// lending figures being checked or that can't be read, which may hide lent
// money. A restore's lookup still looking shows the first-time page.
export function earnHeld (h: CashHolding): boolean {
  const l = h.lending
  if (!l) return false
  if ((l.markets.length > 0 && !leftoverOnly(h)) || l.transit.length > 0) return true
  // Other listed coins in the account keep the page: they can only be
  // taken out or sent from here.
  if (otherCoins().length > 0) return true
  if (l.state === 'checking' || l.state === 'incomplete' || l.state === 'error') return true
  return (lending.ops ?? []).some(op => op.outcome === 'active')
}

/*
 * Rates
 */

// EarnCoin is a dollar coin that can be lent, with its rates.
export interface EarnCoin {
  ticker: string
  name: string
  // now is the current yearly rate; avg the last 30 days', checked or
  // RHEA's own figure (avgChecked false).
  now: string
  avg: string
  avgChecked: boolean
  // year is what 1,000 coins lent for the past year would have made, in
  // coins, or null.
  year: number | null
  months: MonthBar[]
  // closed is set when the pool isn't taking new money for this coin.
  closed: boolean
}

// MonthBar is one month of the rate chart, from RHEA's figures. rate is
// null for a month without a usable figure, one above MAX_MONTH_RATE
// included.
export interface MonthBar {
  key: string
  label: string
  title: string
  rate: number | null
  rateText: string
  made: string
  note: string
}

// MONTH_NOTES marks the months the April 2026 exploit touched.
function monthNote (key: string): string {
  switch (key) {
    case '2026-04': return t('Paused after an exploit on April 16')
    case '2026-05': return t('No interest until May 13')
  }
  return ''
}

function monthDate (key: string): Date | null {
  const m = /^(\d{4})-(\d{2})$/.exec(key)
  return m ? new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, 1)) : null
}

// longDate formats a day as "September 17".
export function longDate (ms: number): string {
  return new Date(ms).toLocaleDateString(app.lang || undefined, { month: 'long', day: 'numeric' })
}

// MAX_MONTH_RATE is the highest monthly rate the chart shows. A figure above
// it is taken as an error in the history and shown as not available.
const MAX_MONTH_RATE = 1

// coinAmount formats a coin amount with two decimals.
function coinAmount (n: number): string {
  return new Intl.NumberFormat(app.lang || undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(n)
}

// coinApprox formats an approximate coin amount: whole coins from 10 up,
// else two decimals, rounded toward zero.
function coinApprox (n: number): string {
  const a = Math.abs(n)
  if (a >= 10) return new Intl.NumberFormat(app.lang || undefined, { maximumFractionDigits: 0 }).format(Math.floor(a))
  return coinAmount(Math.floor(a * 100) / 100)
}

function monthBar (m: LendingRateMonth, coin: string): MonthBar {
  const d = monthDate(m.month)
  const lang = app.lang || undefined
  const label = d ? d.toLocaleDateString(lang, { month: 'short', timeZone: 'UTC' }) : m.month
  const name = d ? d.toLocaleDateString(lang, { month: 'short', year: 'numeric', timeZone: 'UTC' }) : m.month
  const g = m.growth
  const usable = !g.unavailable && typeof g.rate === 'number' && Number.isFinite(g.rate) && g.rate <= MAX_MONTH_RATE
  const rate = usable ? g.rate! : null
  const rateText = rate === null ? '' : formatRate(rate)
  // Amounts are in coins: the history holds no dollar prices.
  const per = usable && typeof g.per1000 === 'number' && Number.isFinite(g.per1000) ? g.per1000 : null
  const made = per === null
    ? ''
    : per < 0
      ? tvar('1,000 {{ coin }} lost {{ amount }} {{ coin }}', { coin, amount: coinAmount(-per) })
      : tvar('1,000 {{ coin }} made {{ amount }} {{ coin }}', { coin, amount: coinAmount(per) })
  let note = monthNote(m.month)
  const end = g.end ? Date.parse(g.end) : NaN
  if (m.partial && Number.isFinite(end)) note = tvar('So far, to {{ date }}', { date: longDate(end) })
  return { key: m.month, label, title: rateText ? `${name} · ${rateText}` : name, rate, rateText, made, note }
}

// coinRates lists the dollar coins with rates from this session, USDC first.
export function earnCoins (): EarnCoin[] {
  const out: EarnCoin[] = []
  for (const r of lending.rates ?? []) {
    const ta = app.tickerMap?.[r.symbol]
    if (!ta || !isCashTicker(ta)) continue
    out.push(earnCoin(r, ta.name))
  }
  return out.sort((a, b) => (a.ticker === CASH_TICKER ? -1 : b.ticker === CASH_TICKER ? 1 : a.ticker.localeCompare(b.ticker)))
}

function earnCoin (r: LendingMarketRates, name: string): EarnCoin {
  const now = currentRate(r.symbol)
  const w = r.last30Days
  const avg = w && !w.unavailable && typeof w.rate === 'number' && Number.isFinite(w.rate) ? w.rate : null
  const y = r.last365Days
  const year = y && !y.unavailable && typeof y.per1000 === 'number' && Number.isFinite(y.per1000) ? y.per1000 : null
  const pool = poolFor(r.symbol)
  return {
    ticker: r.symbol,
    name,
    now: now === null ? '' : formatRate(now),
    avg: avg === null ? '' : formatRate(avg),
    avgChecked: Boolean(w?.checked),
    year,
    months: (r.months ?? []).map(m => monthBar(m, r.symbol)),
    closed: depositsClosed(pool)
  }
}

// rateChartNote is the line under the rate chart.
export function rateChartNote (c: EarnCoin): string {
  const lead = tvar("Average rate each month on {{ coin }}, from RHEA's figures. It follows how much people want to borrow, so it goes up and down.", { coin: c.name })
  if (c.year === null) return lead
  const year = c.year < 0
    ? tvar('1,000 {{ coin }} lent for the past year would have lost about {{ amount }} {{ coin }}.', { coin: c.ticker, amount: coinApprox(c.year) })
    : tvar('1,000 {{ coin }} lent for the past year would have made about {{ amount }} {{ coin }}.', { coin: c.ticker, amount: coinApprox(c.year) })
  return `${lead} ${year}`
}

// ChartScale is the rate chart's height and its grid lines, as yearly
// rates.
export interface ChartScale {
  top: number
  grid: number[]
}

// MAX_GRID_LINES bounds the chart's grid lines above zero, whatever the
// figures.
const MAX_GRID_LINES = 5
const GRID_STEPS = [0.01, 0.02, 0.025, 0.05, 0.1, 0.2, 0.25, 0.5]

// chartScale picks the chart's grid: the smallest step that keeps the lines
// above zero to MAX_GRID_LINES, with room above the highest bar for its
// label. The bars never exceed MAX_MONTH_RATE.
export function chartScale (months: MonthBar[]): ChartScale {
  const high = Math.min(MAX_MONTH_RATE, Math.max(0, ...months.map(m => m.rate ?? 0)))
  const top = Math.max(0.1, high * 1.15)
  const step = GRID_STEPS.find(s => Math.floor(top / s + 1e-9) <= MAX_GRID_LINES) ?? top / MAX_GRID_LINES
  const grid: number[] = []
  for (let i = 0; i <= MAX_GRID_LINES && i * step <= top + 1e-9; i++) grid.push(i * step)
  return { top, grid }
}

// avgNote says that a 30-day average is RHEA's own figure, or is ''.
export function avgNote (coins: EarnCoin[]): string {
  return coins.some(c => c.avg && !c.avgChecked)
    ? t("A 30-day average is RHEA's own figure until Caribou has measured it.")
    : ''
}

/*
 * The pool
 */

function poolFor (ticker: string): LendingPool | undefined {
  return lending.pools?.markets.find(m => m.symbol === ticker && !m.unavailable)
}

// contractClosed reports whether the pool is read and not taking new
// money. A mode that couldn't be read says nothing.
function contractClosed (): boolean {
  if (!lending.pools || lending.pools.contractModeUnavailable) return false
  const mode = lending.pools.contractMode
  return Boolean(mode) && mode !== CONTRACT_RUNNING
}

// depositsClosed reports whether the pool is read and isn't taking new money
// for a coin. While the pool's mode can't be read, the server marks every
// coin as not taking money, which says nothing of a closure.
function depositsClosed (pool: LendingPool | undefined): boolean {
  if (!lending.pools || lending.pools.contractModeUnavailable) return false
  return Boolean(pool && !pool.canDeposit) || contractClosed()
}

// marketClosed reports whether the pool is read and isn't taking new money
// for a coin.
export function marketClosed (ticker: string): boolean {
  return depositsClosed(poolFor(ticker))
}

function poolFree (p: LendingPool): number | null {
  if (!/^\d+$/.test(p.availableLiquidity)) return null
  const v = Number(p.availableLiquidity) / 10 ** p.decimals
  return Number.isFinite(v) ? v : null
}

// freeUsd is the money free in the dollar pools, or null when a pool or its
// price isn't known. A pool that isn't letting money out has none free.
export function freeUsd (): number | null {
  let sum = 0
  let any = false
  for (const p of lending.pools?.markets ?? []) {
    const ta = app.tickerMap?.[p.symbol]
    if (!ta || !isCashTicker(ta)) continue
    if (p.unavailable) return null
    if (!p.canWithdraw) {
      any = true
      continue
    }
    const v = poolFree(p)
    const rate = app.tickerRate(p.symbol) ?? 0
    if (v === null || !(rate > 0)) return null
    sum += v * rate
    any = true
  }
  return any ? sum : null
}

// bigUsd formats a large sum in words: "$1.7 million".
function bigUsd (usd: number): string {
  if (usd < 1e6) return cashUsdApprox(usd)
  const n = new Intl.NumberFormat(app.lang || undefined, { notation: 'compact', compactDisplay: 'long', maximumFractionDigits: 1 })
  return `$${n.format(Math.floor(usd / 1e5) * 1e5)}`
}

/*
 * The page before the first time
 */

// StartHero is what the first-time hero says idle cash could make.
export interface StartHero {
  // idle is the idle cash in dollars, or null when it isn't known: lending
  // figures being checked, or nothing priced.
  idle: number | null
  // min and max bound the slider; amount is where it starts.
  min: number
  max: number
  amount: number
}

const SLIDER_MIN = 100
const SLIDER_DEFAULT = 1000
const SLIDER_MAX = 10_000

// idleKnown reports whether the idle cash is known in full: the lent money
// is known, and no balance is missing, out of date, syncing or without a
// price. Otherwise "all your idle cash" would be a part of it.
function idleKnown (h: CashHolding): boolean {
  return lentKnown() && !h.unknown && !h.stale && !h.syncing && h.unpriced.length === 0
}

export function startHero (h: CashHolding): StartHero {
  const idle = idleKnown(h) && h.readyUsd > 0 ? h.readyUsd : null
  if (idle === null) return { idle, min: SLIDER_MIN, max: SLIDER_MAX, amount: SLIDER_DEFAULT }
  return { idle, min: Math.min(SLIDER_MIN, idle), max: idle, amount: idle }
}

// StartProjection is what an amount could make lent as one coin, or null
// without a measured 30-day rate.
export interface StartProjection {
  month: string
  year: string
  avg: string
}

export function startProjection (usd: number, ticker: string): StartProjection | null {
  const rate = projectionRate(ticker)
  const month = couldMakeMonthly(usd, ticker)
  const year = couldMakeOver(usd, ticker, 365)
  // "Could make about" a figure under one cent says nothing worth reading.
  if (rate === null || month === null || year === null || !(month >= 0.01)) return null
  return { month: cashUsdApprox(month), year: cashUsdApprox(year), avg: formatRate(rate) }
}

// noProjection says why the first-time hero has no projection: rates that
// haven't loaded, or no measured 30-day rate.
export function noProjection (): string {
  return lending.rates
    ? t("What it could make shows once Caribou has measured the last 30 days' rate.")
    : t("What it could make shows once today's rates load.")
}

// startLine is the sentence under the projection.
export function startLine (p: StartProjection, coin: string): string {
  return tvar("About {{ year }} a year in {{ coin }}, if rates hold at their 30-day average of {{ avg }}. They won't hold exactly.", { year: p.year, coin, avg: p.avg })
}

// OfferRow is a coin in the table of where money can earn.
export interface OfferRow {
  ticker: string
  name: string
  now: string
  avg: string
  idle: string
  couldMake: string
  closed: boolean
}

// tickerIdle is a dollar coin's money ready in the wallets, as Cash's
// readyUsd counts it, or null when idle money isn't known.
function tickerIdle (h: CashHolding, ticker: string): number | null {
  if (!lentKnown()) return null
  const rows = h.rows.filter(r => r.ticker === ticker)
  if (rows.some(r => r.unknown || (r.amount > 0 && r.usd === null))) return null
  return rows.reduce((s, r) => s + (r.stale || r.syncPct !== null ? 0 : Math.max(0, readyValue(r))), 0)
}

export function offerRows (h: CashHolding, coins: EarnCoin[]): OfferRow[] {
  return coins.map(c => {
    const usd = tickerIdle(h, c.ticker)
    const m = usd === null ? null : couldMakeMonthly(usd, c.ticker)
    return {
      ticker: c.ticker,
      name: c.name,
      now: c.now || '—',
      avg: c.avg || '—',
      idle: usd === null ? '—' : cashUsd(usd),
      couldMake: m === null ? '—' : tvar('{{ usd }} a month', { usd: cashUsdApprox(m) }),
      closed: c.closed
    }
  })
}

/*
 * The page with money lent
 */

// InterestCounter is the running interest. base is the interest this wallet
// has recorded across the dollar markets, held or not, or null when one is
// unknown or unpriced; at is the time of the oldest reading of the money
// held. parts holds each lent market's reading time and how fast it grows
// at its coin's rate today, or is null when the counter doesn't run (see
// nowValid).
export interface InterestCounter {
  base: number | null
  at: number | null
  parts: { at: number, perMs: number }[] | null
  // busy is set when there is no figure because the lending figures are
  // being checked: the page shows it loading in place of "—".
  busy?: boolean
}

const DAY_MS = 86_400_000
// OLD_MS is the age at which a reading is old, as the server marks it.
export const OLD_MS = 15 * 60_000

function heldMarkets (h: CashHolding): CashMarket[] {
  return h.lending?.markets ?? []
}

export function interestCounter (h: CashHolding, now: number): InterestCounter {
  const base = recordedInterest()
  if (base === null) return { base: null, at: null, parts: null, busy: h.lending?.state === 'checking' }
  let at: number | null = null
  for (const m of heldMarkets(h)) if (m.time !== null) at = at === null ? m.time : Math.min(at, m.time)
  if (!nowValid(h, now)) return { base, at, parts: null }
  const parts = heldMarkets(h)
    .filter(m => (m.lent ?? 0) > 0)
    .map(m => ({ at: m.time!, perMs: growthOf(m, 1) / DAY_MS }))
  return { base, at, parts: parts.some(p => p.perMs > 0) ? parts : null }
}

// paused reports whether a pool of the money lent isn't letting money out.
function paused (h: CashHolding): boolean {
  return heldMarkets(h).some(m => withdrawalsClosed(m))
}

// nowValid reports whether what is happening now can be told at a time: the
// lending figures are complete, every market held was read without an error
// less than OLD_MS before, every lent amount is known with a price and a
// rate today, and the pool of every coin lent is known and letting money
// out. The counter and the making line both go by it.
export function nowValid (h: CashHolding, now: number): boolean {
  if (lending.state() !== 'complete') return false
  const ms = heldMarkets(h)
  if (ms.length === 0 || paused(h)) return false
  for (const m of ms) {
    if (m.status !== 'current' || m.error || m.time === null || now - m.time > OLD_MS) return false
    if (m.lent === null) return false
    if (m.lent > 0 && (m.lentUsd === null || m.rate === null || !(m.rate > -1) || lending.pool(m.tokenID)?.canWithdraw !== true)) return false
  }
  return true
}

// growthOf is what a market's lent money makes over a number of days at its
// coin's rate today, compounded. nowValid must hold.
function growthOf (m: CashMarket, days: number): number {
  return m.lentUsd! * Math.expm1(days / 365 * Math.log1p(m.rate!))
}

// counterValue is the counter's figure at a time: each lent market runs
// from its own reading.
export function counterValue (c: InterestCounter, now: number): number | null {
  if (c.base === null) return null
  if (c.parts === null) return c.base
  return c.parts.reduce((v, p) => v + p.perMs * Math.max(0, now - p.at), c.base)
}

// counterDigits splits a figure into cents and the four digits after them.
// A negative figure is a plain amount with no running digits.
export function counterDigits (usd: number): { cents: string, tail: string, negative: boolean } {
  if (usd < 0) return { cents: signedUsd(usd), tail: '', negative: true }
  const micro = Math.floor(usd * 1e6)
  const tail = String(micro % 10_000).padStart(4, '0')
  return { cents: cashUsd(Math.floor(micro / 10_000) / 100), tail, negative: false }
}

// counterNote labels the counter: an estimate while it runs, or the time of
// the reading it stands at.
export function counterNote (c: InterestCounter): string {
  if (c.base === null) return ''
  if (c.parts !== null) return t("An estimate between readings, at today's rate.")
  return c.at === null ? '' : tvar('As of the last reading, {{ age }} ago.', { age: Doc.timeSince(c.at) })
}

// makingLine says about what the lent money makes a day and a month at
// today's rates, with the note that says so, or null whenever the counter
// can't run (nowValid).
export function makingLine (h: CashHolding, now: number): { line: string, note: string } | null {
  if (!nowValid(h, now)) return null
  const lent = heldMarkets(h).filter(m => (m.lent ?? 0) > 0)
  const day = lent.reduce((s, m) => s + growthOf(m, 1), 0)
  const month = lent.reduce((s, m) => s + growthOf(m, 30), 0)
  // Under a cent a month says nothing worth reading.
  if (!(day > 0) || !(month >= 0.01) || !Number.isFinite(month)) return null
  return {
    line: underCent(day)
      ? tvar('Making about {{ month }} a month', { month: cashUsdApprox(month) })
      : tvar('Making about {{ day }} a day, {{ month }} a month', { day: cashUsd(day), month: cashUsdApprox(month) }),
    note: t("at today's rate")
  }
}

// lentFigure is the money in Earn with its interest, as the rule for totals
// allows: the markets' value when the lending figures are complete and
// priced, else the last known value or none, with a note. label names it as
// lent out, or as in Earn while part of it isn't lent. The figure counts
// cash only: with other coins in the account it says so, and with no cash
// held there it is left out (shown false).
export function lentFigure (h: CashHolding): { label: string, amount: string, note: string, shown: boolean, busy: boolean } {
  const other = otherCoins().length > 0
  const someUnlent = heldMarkets(h).some(m => (m.unlent ?? 0) > 0)
  const label = other
    ? (someUnlent ? t('Cash in Earn, interest included') : t('Cash lent out, interest included'))
    : (someUnlent ? t('In Earn, interest included') : t('Lent out, interest included'))
  const shown = !other || heldMarkets(h).some(m => m.lent === null || (m.lent ?? 0) > 0 || (m.unlent ?? 0) > 0)
  const f = lentAmount(h)
  return { label, ...f, shown }
}

// interestTitle names the interest counter, which counts cash only: as
// cash when other coins are in the lending account.
export function interestTitle (): string {
  return holdsOtherCoins() ? t('Interest so far on cash') : t('Interest so far')
}

// lentAmount is the lent figure and its note. busy marks the figures being
// put in order after a transfer (the 'checking' state only), which the page
// shows as loading rather than as a warning.
function lentAmount (h: CashHolding): { amount: string, note: string, busy: boolean } {
  const l = h.lending
  if (!l) return { amount: '—', note: '', busy: false }
  if (l.state === 'error') {
    return l.known
      ? { amount: cashUsd(l.known.usd), note: tvar("Can't be read right now. Last read {{ age }} ago", { age: Doc.timeSince(l.known.at) }), busy: false }
      : { amount: '—', note: t("Your lent money can't be read right now."), busy: false }
  }
  if (!l.priced) return { amount: '—', note: tvar('No price for {{ coins }} right now', { coins: l.unpriced.join(', ') }), busy: false }
  // The amount from the newest readings when the figures are complete or
  // every market held has a value, dated when one is old. Only where a
  // market's value hasn't been read is it being checked.
  if (l.state === 'complete' || (l.markets.length > 0 && l.markets.every(m => m.value !== null))) {
    const old = l.markets.reduce((at: number | null, m) => m.status === 'old' && m.time !== null ? Math.min(at ?? m.time, m.time) : at, null)
    return { amount: cashUsd(l.valueUsd), note: old === null ? '' : tvar('Last read {{ age }} ago', { age: Doc.timeSince(old) }), busy: false }
  }
  return { amount: '—', note: t('Being checked'), busy: l.state === 'checking' }
}

// mayEarn reports whether a market may have money lent: some, or an amount
// not known.
function mayEarn (m: CashMarket): boolean {
  return m.lent === null || m.lent > 0
}

// OtherCoin is a listed coin that isn't cash with money in the lending
// account, as after a restore: it can be taken out or sent to the wallet,
// never lent from here. Amounts are exact, in whole coins.
export interface OtherCoin {
  tokenID: string
  ticker: string
  lent: string
  unlent: string
}

// otherCoins lists the listed coins that aren't cash with money lent or
// not lent in the lending account.
export function otherCoins (): OtherCoin[] {
  const out: OtherCoin[] = []
  for (const m of lending.markets()) {
    if (isCashMarket(m)) continue
    const lent = m.lent.status !== 'unknown' && hasAmount(m.lent.amount) ? exactCoins(m.lent.amount ?? '', m.decimals) : ''
    const unlent = m.unlent.status !== 'unknown' && hasAmount(m.unlent.amount) ? exactCoins(m.unlent.amount ?? '', m.decimals) : ''
    if (lent || unlent) out.push({ tokenID: m.tokenID, ticker: m.fiatTicker, lent, unlent })
  }
  return out
}

// earningSince is the day the first counting period of the money lent
// began, or '' with nothing lent or when a coin lent began its first period
// with nothing lent, which doesn't date the earning.
export function earningSince (h: CashHolding): string {
  const ms = heldMarkets(h).filter(mayEarn)
  if (ms.some(m => m.startedUnlent)) return ''
  let at: number | null = null
  for (const m of ms) if (m.started !== null) at = at === null ? m.started : Math.min(at, m.started)
  return at === null ? '' : longDate(at)
}

// foundLine says that interest from before a found account's first period
// can't be shown, or is ''.
export function foundLine (h: CashHolding): string {
  let at: number | null = null
  for (const m of heldMarkets(h)) {
    if (!m.found) continue
    const since = m.started ?? m.interestSince
    if (since !== null) at = at === null ? since : Math.min(at, since)
  }
  return at === null ? '' : tvar("Interest from before {{ date }} can't be shown.", { date: longDate(at) })
}

// mainCoin is the coin the held page's chart follows: the one with the most
// lent, or USDC.
export function mainCoin (h: CashHolding, coins: EarnCoin[]): EarnCoin | null {
  let best: CashMarket | null = null
  for (const m of heldMarkets(h)) if (!best || (m.valueUsd ?? 0) > (best.valueUsd ?? 0)) best = m
  return coins.find(c => c.ticker === best?.ticker) ?? coins[0] ?? null
}

// EarnMarketRow is a row of the table of money earning.
export interface EarnMarketRow {
  key: string
  ticker: string
  name: string
  since: string
  now: string
  avg: string
  interest: string
  // negative is set when the interest so far is below zero.
  negative: boolean
  usd: string
  coins: string
  // ratesPending is set while the public rates haven't loaded: the rate
  // cells show them loading in place of "—".
  ratesPending: boolean
}

// earnMarketRows lists the coins that may be earning: a coin with nothing
// lent has no row.
export function earnMarketRows (h: CashHolding, coins: EarnCoin[]): EarnMarketRow[] {
  if (leftoverOnly(h)) return []
  return heldMarkets(h).filter(mayEarn).map(m => {
    const c = coins.find(x => x.ticker === m.ticker)
    // The money earning: what is lent, never what sits in the lending
    // account unlent.
    const amount = m.lent
    const usd = m.lentUsd
    return {
      key: m.tokenID,
      ticker: m.ticker,
      name: m.name,
      since: m.started !== null && !m.startedUnlent ? tvar('Since {{ date }}', { date: longDate(m.started) }) : '',
      now: c?.now || '—',
      avg: c?.avg || '—',
      interest: m.interestAllUsd === null ? '—' : signedUsd(m.interestAllUsd),
      negative: (m.interestAllUsd ?? 0) < 0,
      usd: usd === null ? '—' : cashUsd(usd),
      coins: amount === null ? '' : `${formatCash(amount, m.precision)} ${m.ticker}`,
      ratesPending: !c && lending.ratesPending
    }
  })
}

// HeldIdle is the cash still idle beside the money lent.
export interface HeldIdle {
  lead: string
  line: string
}

// heldIdle is left out while the pool takes no new money or isn't letting
// money out.
export function heldIdle (h: CashHolding): HeldIdle | null {
  if (!idleKnown(h) || paused(h)) return null
  const cash = poolFor(CASH_TICKER)
  if (depositsClosed(cash) || (cash && !cash.canWithdraw)) return null
  const m = idleMonthly(h)
  if (m === null || !(h.readyUsd > 0)) return null
  return {
    lead: tvar('{{ usd }} in cash is still idle.', { usd: cashUsd(h.readyUsd) }),
    line: tvar('Lent out, it could add about {{ usd }} a month.', { usd: m })
  }
}

/*
 * Notices
 */

// NoticeKind is how a notice is drawn: busy is a transfer under way, drawn
// with a spinner.
export type NoticeKind = 'warn' | 'info' | 'ok' | 'busy'

export interface EarnNotice {
  key: string
  kind: NoticeKind
  title: string
  text: string
  // opID is the operation a notice is about, and twin what it adds so that
  // it can't be mistaken for another operation's that reads the same: its
  // start time to the second ('time'), and a reference too when the times
  // match ('ref'). The confirmation adds the same.
  opID?: string
  twin?: Twin
  // actions are the notice's buttons.
  actions?: NoticeAction[]
}

// NoticeAction is a notice's button: lend or send on money that isn't
// earning, take out what the pool lets out, or open an operation's details.
export interface NoticeAction {
  // stop opens the confirmation that stops the checks on opID; details
  // opens the operation's details view (opDetail.ts).
  kind: 'lend' | 'send' | 'takeout' | 'stop' | 'details'
  label: string
  tokenID: string
  ticker: string
  // all opens a take-out asking for the most.
  all?: boolean
  opID?: string
}

function withdrawalsClosed (m: CashMarket): boolean {
  const p = lending.pool(m.tokenID)
  return Boolean(p && !p.canWithdraw)
}

function marketUsd (m: CashMarket): string {
  const usd = m.valueUsd ?? m.lentUsd
  if (usd !== null) return cashUsd(usd)
  const v = m.value ?? m.lent
  return v === null ? '' : `${formatCash(v, m.precision)} ${m.ticker}`
}

// foundChecks is the notice for an account held for its checks before a
// take-out, or null. It shows only while the last lending account read
// that succeeded gives the signature window or a nonce gap as a reason; the reasons that follow an ordinary withdrawal don't bring it
// back. Before the first answer there is none, and a failed read keeps what
// the last one said.
//
// During the window, it is the found account's notice: for an account found
// with money in it, or one this wallet made no supply to (as after a
// restore), never for one this wallet just opened. After it, what can hold
// the account is earlier activity this wallet can't confirm, which may be
// another device's with the same recovery phrase: nothing can be taken out
// until nothing has changed on the account for about twelve minutes. The
// balance shows meanwhile.
export function foundChecks (h: CashHolding): EarnNotice | null {
  const a = lending.admission
  if (!a || a.open) return null
  const window = a.codes.includes(ADMIT_WINDOW)
  if (!window && !a.codes.includes(ADMIT_GAP)) return null
  if (!window) {
    return {
      key: 'gap',
      kind: 'info',
      title: t('Checking earlier activity'),
      text: t("Caribou found earlier activity on this lending account that it can't confirm, possibly from another device using your recovery phrase. Money can be taken out once nothing has changed for about twelve minutes. Your balance is shown as usual.")
    }
  }
  const found = heldMarkets(h).filter(m => m.found)
  const restored = found.length > 0 || (lending.ops !== null && !lending.ops.some(op => op.kind === OpSupply))
  if (!restored) return null
  // Only money lent is earning; money in the account that isn't lent, or
  // an amount not known, gets the plain title.
  let usd = 0
  let priced = true
  let lent = false
  for (const m of found) {
    if (!((m.lent ?? 0) > 0)) continue
    lent = true
    if (m.lentUsd === null) priced = false
    else usd += m.lentUsd
  }
  const parts = [t("It's tied to your recovery phrase."), t('Caribou checks its earlier activity before money can be taken out, which takes about twelve minutes after a restore.')]
  const before = foundLine(h)
  if (before) parts.push(before)
  return {
    key: 'found',
    kind: 'ok',
    title: found.length === 0
      ? t('Found your lending account')
      : !lent
          ? t('Found money in your lending account')
          : priced ? tvar('Found {{ usd }} earning interest', { usd: cashUsd(usd) }) : t('Found money earning interest'),
    text: parts.join(' ')
  }
}

// heldNotices lists what the page with money lent needs said: a found
// account's checks, a pool that isn't letting money out or in, part of the
// pool lent out, rates that won't load, money that arrived without
// earning, and operations without an answer or taking longer than usual.
export function heldNotices (h: CashHolding, now: number): EarnNotice[] {
  const out: EarnNotice[] = []
  const found = foundChecks(h)
  if (found) out.push(found)
  for (const m of heldMarkets(h)) {
    const usd = marketUsd(m)
    if (withdrawalsClosed(m)) {
      out.push({
        key: `paused:${m.tokenID}`,
        kind: 'warn',
        title: tvar('Nobody can take {{ coin }} out right now', { coin: m.ticker }),
        text: usd
          ? tvar("The lending pool isn't letting money out. Your {{ usd }} is still recorded as yours.", { usd })
          : t("The lending pool isn't letting money out. Your money is still recorded as yours.")
      })
      continue
    }
    const p = lending.pool(m.tokenID)
    const free = p ? poolFree(p) : null
    // The pool's free money, never what this wallet can take out: only a
    // withdrawal preview knows that.
    if (free !== null && m.lent !== null && m.lent > 0 && free < m.lent) {
      out.push(free > 0 ? partlyFree(m, free) : noneFree(m))
    }
  }
  const closed = depositsClosedNotice()
  if (closed) out.push(closed)
  const rates = ratesNotice(heldMarkets(h).filter(m => (m.lent ?? 0) > 0 || (m.unlent ?? 0) > 0).map(m => m.ticker))
  if (rates) out.push(rates)
  for (const m of heldMarkets(h)) {
    if (!((m.unlent ?? 0) > 0)) continue
    const amount = m.unlentUsd !== null ? cashUsd(m.unlentUsd) : `${formatCash(m.unlent!, m.precision)} ${m.ticker}`
    out.push({
      key: `unlent:${m.tokenID}`,
      kind: 'warn',
      title: tvar("{{ amount }} arrived but didn't start earning", { amount }),
      text: t("It's in your lending account, but it isn't lent."),
      actions: [
        { kind: 'lend', label: t('Lend it'), tokenID: m.tokenID, ticker: m.ticker },
        { kind: 'send', label: t('Send it to your wallet'), tokenID: m.tokenID, ticker: m.ticker }
      ]
    })
  }
  for (const c of otherCoins()) {
    const actions: NoticeAction[] = []
    if (c.lent) actions.push({ kind: 'takeout', label: t('Take out'), tokenID: c.tokenID, ticker: c.ticker })
    if (c.unlent) actions.push({ kind: 'send', label: t('Send it to your wallet'), tokenID: c.tokenID, ticker: c.ticker })
    out.push({
      key: `other:${c.tokenID}`,
      kind: 'info',
      title: c.lent && c.unlent
        ? tvar('{{ lent }} {{ ticker }} lent and {{ unlent }} {{ ticker }} not earning in your lending account', { lent: c.lent, unlent: c.unlent, ticker: c.ticker })
        : c.lent
          ? tvar('{{ amount }} {{ ticker }} lent in your lending account', { amount: c.lent, ticker: c.ticker })
          : tvar("{{ amount }} {{ ticker }} in your lending account that isn't earning", { amount: c.unlent, ticker: c.ticker }),
      text: t("Caribou doesn't lend this coin. It can be taken out or sent to your wallet."),
      actions
    })
  }
  out.push(...opNotices(now))
  return out
}

function partlyFree (m: CashMarket, free: number): EarnNotice {
  const rate = app.tickerRate(m.ticker) ?? 0
  return {
    key: `partial:${m.tokenID}`,
    kind: 'info',
    title: rate > 0
      ? underCent(free * rate)
        ? tvar('Less than $0.01 in {{ coin }} is free in the pool right now', { coin: m.ticker })
        : tvar('Only about {{ amount }} in {{ coin }} is free in the pool right now', { amount: cashUsd(free * rate), coin: m.ticker })
      : tvar('Only about {{ amount }} is free in the pool right now', { amount: `${formatCash(free, m.precision)} ${m.ticker}` }),
    text: t('The rest of the pool is lent out. More frees up as borrowers pay back. Until then your money keeps earning, and usually at a higher rate.'),
    // The button names no amount: only a withdrawal preview knows what
    // can be taken out, and it asks for the most.
    actions: [{ kind: 'takeout', label: t('Take out what you can'), tokenID: m.tokenID, ticker: m.ticker, all: true }]
  }
}

function noneFree (m: CashMarket): EarnNotice {
  return {
    key: `partial:${m.tokenID}`,
    kind: 'info',
    title: tvar('No {{ coin }} is free in the pool right now', { coin: m.ticker }),
    text: t('All of the pool is lent out. More frees up as borrowers pay back. Until then your money keeps earning, and usually at a higher rate.')
  }
}

// earnedSoFar is the line under the first-time page's heading once money
// lent here was all taken out: the interest recorded so far, when it is
// known and comes to a cent or more, or ''.
export function earnedSoFar (): string {
  const usd = recordedInterest()
  return usd !== null && usd >= 0.01 ? tvar("You've earned {{ usd }} in interest here so far.", { usd: cashUsd(usd) }) : ''
}

// startNotices lists what the first-time page needs said.
export function startNotices (): EarnNotice[] {
  const out: EarnNotice[] = []
  if (lending.state() === 'lookup') {
    out.push({
      key: 'lookup',
      kind: 'info',
      title: t('Still looking for lent money'),
      text: t('After a restore, Caribou looks for money this wallet lent before. If it finds some, it shows here.')
    })
  }
  const closed = depositsClosedNotice()
  if (closed) out.push(closed)
  const rates = ratesNotice(null)
  if (rates) out.push(rates)
  return out
}

// depositsClosedNotice says that the pool isn't taking new money, or is
// null. That taking money out isn't affected is said only when every dollar
// pool was read and lets money out.
function depositsClosedNotice (): EarnNotice | null {
  if (!contractClosed()) return null
  const parts = [t("The lending pool isn't taking new money.")]
  if (dollarPoolsOut()) parts.push(t("Taking money out isn't affected."))
  return { key: 'closed', kind: 'info', title: t('No new money can be lent right now'), text: parts.join(' ') }
}

// dollarPoolsOut reports whether every dollar pool was read, lets money out
// and has some free.
function dollarPoolsOut (): boolean {
  let any = false
  for (const p of lending.pools?.markets ?? []) {
    const ta = app.tickerMap?.[p.symbol]
    if (!ta || !isCashTicker(ta)) continue
    if (p.unavailable || !p.canWithdraw || !((poolFree(p) ?? 0) > 0)) return false
    any = true
  }
  return any
}

// ratesNotice says that today's rate can't be loaded, with the last one
// read when there is one, or is null. held lists the coins with money in
// Earn, whose rates it looks at, and the notice then adds that the balance
// isn't affected; null looks at USDC, for the first-time page.
function ratesNotice (held: string[] | null): EarnNotice | null {
  let last: { rate: number, time: number } | null = null
  if (lending.rates) {
    const tickers = held && held.length > 0 ? held : [CASH_TICKER]
    let missing = false
    for (const ticker of tickers) {
      const r = lending.marketRates(ticker)
      if (r && !r.nowUnavailable) continue
      missing = true
      const at = r?.now ? Date.parse(r.now.time) : NaN
      if (!last && r?.now && Number.isFinite(r.now.rate) && Number.isFinite(at)) last = { rate: r.now.rate, time: at }
    }
    if (!missing) return null
  } else if (!lending.ratesError) {
    return null
  }
  const parts: string[] = []
  if (held) parts.push(t("This doesn't change your balance."))
  if (last) parts.push(tvar('Last known: {{ rate }}, {{ age }} ago.', { rate: formatRate(last.rate), age: Doc.timeSince(last.time) }))
  return { key: 'rates', kind: 'info', title: t("Can't load today's rate"), text: parts.join(' ') }
}

function opUsd (op: LendingOp): string {
  const c = opCoins(op)
  if (!c) return ''
  const rate = app.tickerRate(c.rateTicker) ?? 0
  return rate > 0 ? cashUsd(c.value * rate) : `${formatCash(c.value, c.precision)} ${c.ticker}`
}

// What an active operation over SLOW_MS old is called, by its kind, its
// state and its 1Click leg's status. "Was sent" is said only where both
// prove the money is under way. An operation state alone doesn't: core
// holds a supply in DELIVERED for receipt checks after 1Click reported
// FAILED or REFUNDED, or after a deadline made it EXPIRED, and keeps a
// withdrawal or paying sweep in DELIVERING through any leg status but
// SUCCESS, FAILED and REFUNDED, EXPIRED and INCOMPLETE_DEPOSIT among them.
// A relayer taking a request (SUBMITTED) proves nothing moved, and a sweep
// in EXECUTED is the case where nothing reached the deposit address. A
// withdrawal never enters EXECUTED. A status the wallet inferred from a
// deadline proves nothing.
//
//   kind                     state       leg status                       notice
//   withdrawal               SUBMIT_UNKNOWN  any                          no word (any age)
//   supply                   PROCESSING  PROCESSING                       on its way to Earn
//   supply                   SUCCESS,    SUCCESS                          on its way to Earn
//                            DELIVERED
//   withdrawal, paying sweep DELIVERING  DEPOSIT_SENT, PENDING_DEPOSIT,   on its way back to the wallet
//                                        KNOWN_DEPOSIT_TX, PROCESSING
//   any                      any other, or any other status, or none      checking
export const SUPPLY_SENT: Record<string, string[]> = {
  PROCESSING: ['PROCESSING'],
  SUCCESS: ['SUCCESS'],
  DELIVERED: ['SUCCESS']
}
export const PAYOUT_SENT: Record<string, string[]> = {
  DELIVERING: ['DEPOSIT_SENT', 'PENDING_DEPOSIT', 'KNOWN_DEPOSIT_TX', 'PROCESSING']
}

// opMoved reports whether an operation's state and its leg's status prove
// its money is under way.
export function opMoved (op: LendingOp): boolean {
  const status = op.leg?.status
  if (!status || op.leg?.inferred) return false
  if (op.kind === OpSupply) return SUPPLY_SENT[op.state]?.includes(status) ?? false
  if (op.kind === OpWithdraw || op.kind === OpSweep) return PAYOUT_SENT[op.state]?.includes(status) ?? false
  return false
}

// opNotices lists a withdrawal whose submission has no answer, and an
// operation taking longer than usual (see the table above). Notices that
// would read the same are told apart (markTwins).
export function opNotices (now: number): EarnNotice[] {
  return markTwins(rawOpNotices(now))
}

export type Twin = 'time' | 'ref'

// startStamp is an operation's start time to the second, as the notices and
// the confirmation give it, or '' without one.
export function startStamp (op: LendingOp): string {
  const at = Date.parse(op.createdAt)
  if (Number.isNaN(at)) return ''
  return new Date(at).toLocaleString(app.lang || undefined, { dateStyle: 'medium', timeStyle: 'medium' })
}

// opRef is a short reference to an operation, from its id.
export function opRef (op: LendingOp): string {
  return op.id.slice(0, 6)
}

// markTwins tells apart operation notices that read the same (the same
// kind, amount and age text): each adds its start time to the second, and
// when those match too, a reference from its operation's id. Two transfers
// of the same amount started close together otherwise give one notice text
// twice, and stopping the checks on one is permanent.
function markTwins (ns: EarnNotice[]): EarnNotice[] {
  const ops = new Map((lending.ops ?? []).map(o => [o.id, o]))
  const groups = new Map<string, EarnNotice[]>()
  for (const n of ns) {
    if (!n.opID) continue
    const k = `${n.title}\u0000${n.text}`
    groups.set(k, [...(groups.get(k) ?? []), n])
  }
  for (const g of Array.from(groups.values())) {
    if (g.length < 2) continue
    const stamps = g.map(n => startStamp(ops.get(n.opID!)!))
    g.forEach((n, i) => {
      const op = ops.get(n.opID!)!
      const time = stamps[i]
      n.twin = !time || stamps.filter(s => s === time).length > 1 ? 'ref' : 'time'
      n.text += ' ' + (n.twin === 'ref'
        ? (time ? tvar('Started {{ time }}, reference {{ ref }}.', { time, ref: opRef(op) }) : tvar('Reference {{ ref }}.', { ref: opRef(op) }))
        : tvar('Started {{ time }}.', { time }))
    })
  }
  return ns
}

// twinOf is what an operation's notice adds to tell it apart, if anything.
export function twinOf (id: string, now: number): Twin | undefined {
  return opNotices(now).find(n => n.opID === id)?.twin
}

function rawOpNotices (now: number): EarnNotice[] {
  const out: EarnNotice[] = []
  for (const op of lending.ops ?? []) {
    if (op.outcome !== 'active' || op.dismissal) continue
    // An operation the server would let a person stop checking on, and one
    // whose nonce was used by a request no one can name, come first, without
    // waiting for SLOW_MS (core-design.md, "Operations that stay
    // unresolved").
    if (op.canDismiss) {
      out.push({
        key: `stop:${op.id}`,
        opID: op.id,
        kind: 'warn',
        title: t("Caribou can't tell how this ended"),
        text: `${unresolvedLead(op, now)} ${t('Check your balances in Earn and in your wallet.')}`,
        actions: [{ kind: 'stop', label: t('Stop checking on it'), tokenID: op.tokenID, ticker: opTicker(op), opID: op.id }]
      })
      continue
    }
    if (op.state === STATE_UNATTRIBUTED) {
      // A sweep into supply has no wallet side.
      const intoPool = op.kind === OpSweep && !op.leg
      out.push({
        key: `unattributed:${op.id}`,
        opID: op.id,
        kind: 'warn',
        title: t("Caribou can't tell whether this went through"),
        text: `${unattributedLead(op, now)} ${intoPool
          ? t('Check your balance in Earn before you try again.')
          : t('Check your balances in Earn and in your wallet before you try again.')}`
      })
      continue
    }
    if (op.kind === OpWithdraw && op.state === STATE_SUBMIT_UNKNOWN) {
      const usd = opUsd(op)
      out.push({
        key: `noword:${op.id}`,
        opID: op.id,
        kind: 'warn',
        title: usd ? tvar('Checking on your {{ amount }}', { amount: usd }) : t('Checking on your take-out'),
        text: t("The request was sent but there is no answer yet. Please don't send it again. Caribou is checking and will show the result here.")
      })
      continue
    }
    const created = Date.parse(op.createdAt)
    if (!(now - created > SLOW_MS)) {
      // Under way and not yet slow: said from the start, with no claim that
      // money was sent (opMoved isn't asked).
      if (Number.isFinite(created)) out.push(goingNotice(op, now))
      continue
    }
    const amount = opUsd(op)
    const age = Doc.timeSince(created)
    if (!opMoved(op)) {
      out.push({
        key: `slow:${op.id}`,
        opID: op.id,
        kind: 'info',
        title: amount ? tvar('Checking on your {{ amount }}', { amount }) : t('Checking on a request'),
        text: tvar('It started {{ age }} ago and is taking longer than usual. Caribou is checking on this.', { age }),
        actions: [detailsAction(op)]
      })
      continue
    }
    out.push({
      key: `slow:${op.id}`,
      opID: op.id,
      kind: 'info',
      title: t('Still on its way'),
      text: `${slowLead(op, amount, age)} ${t("This usually takes a few minutes. Caribou keeps following it, and there's nothing you need to do.")}`,
      actions: [detailsAction(op)]
    })
  }
  return out
}

// goingNotice is an operation under way that is younger than SLOW_MS.
function goingNotice (op: LendingOp, now: number): EarnNotice {
  const v = opStartVars(op, now)
  let title: string
  if (op.kind === OpWithdraw) title = tvar('Taking out {{ amount }}', v)
  else if (op.kind === OpSweep) title = op.leg ? tvar('Sending {{ amount }} to your wallet', v) : tvar("Lending {{ amount }} that wasn't earning", v)
  else title = tvar('Lending {{ amount }}', v)
  return {
    key: `going:${op.id}`,
    opID: op.id,
    kind: 'busy',
    title,
    text: tvar('It started {{ ago }}. This usually takes a few minutes, and the figures here update when it finishes.', v),
    actions: [detailsAction(op)]
  }
}

// detailsAction opens an operation's details view.
function detailsAction (op: LendingOp): NoticeAction {
  return { kind: 'details', label: t('See details'), tokenID: op.tokenID, ticker: opTicker(op), opID: op.id }
}

// agoText is how long ago a time was: "4 minutes ago".
export function agoText (ms: number, now: number): string {
  const secs = Math.max(0, Math.round((now - ms) / 1000))
  const rtf = new Intl.RelativeTimeFormat(app.lang || undefined, { numeric: 'auto' })
  if (secs < 3600) return rtf.format(-Math.max(1, Math.floor(secs / 60)), 'minute')
  if (secs < 86400) return rtf.format(-Math.floor(secs / 3600), 'hour')
  return rtf.format(-Math.floor(secs / 86400), 'day')
}

// opStartVars are an operation's amount and how long ago it started, as the
// recent lines say them, for the notices of an operation that stays
// unresolved.
function opStartVars (op: LendingOp, now: number): { amount: string, ago: string } {
  return { amount: opUsd(op) || t('some money'), ago: agoText(Date.parse(op.createdAt) || now, now) }
}

// unresolvedLead says which operation Caribou can't tell the end of, named
// as the recent lines name it. When the records show where some of the
// money was sent (returnedTo), it says so in place of not knowing where the
// money ended up.
function unresolvedLead (op: LendingOp, now: number): string {
  const v = opStartVars(op, now)
  const returned = returnedText(op, opTicker(op))
  if (returned) return `${startedLead(op, v)} ${returned}`
  if (op.kind === OpWithdraw) return tvar("Taking out {{ amount }} started {{ ago }}, and Caribou still can't tell where the money ended up.", v)
  if (op.kind === OpSweep) {
    return op.leg
      ? tvar("Sending {{ amount }} that wasn't earning started {{ ago }}, and Caribou still can't tell where the money ended up.", v)
      : tvar("Lending {{ amount }} that wasn't earning started {{ ago }}, and Caribou still can't tell where the money ended up.", v)
  }
  return tvar("Lending {{ amount }} started {{ ago }}, and Caribou still can't tell where the money ended up.", v)
}

// startedLead names an operation and when it started, as the recent lines
// name it.
function startedLead (op: LendingOp, v: { amount: string, ago: string }): string {
  if (op.kind === OpWithdraw) return tvar('Taking out {{ amount }} started {{ ago }}.', v)
  if (op.kind === OpSweep) {
    return op.leg
      ? tvar("Sending {{ amount }} that wasn't earning started {{ ago }}.", v)
      : tvar("Lending {{ amount }} that wasn't earning started {{ ago }}.", v)
  }
  return tvar('Lending {{ amount }} started {{ ago }}.', v)
}

// unattributedLead says which withdrawal or sweep Caribou can't tell went
// through, named as the recent lines name it.
function unattributedLead (op: LendingOp, now: number): string {
  const v = opStartVars(op, now)
  if (op.kind === OpSweep) {
    return op.leg
      ? tvar("Sending {{ amount }} that wasn't earning started {{ ago }}. Caribou keeps checking.", v)
      : tvar("Lending {{ amount }} that wasn't earning started {{ ago }}. Caribou keeps checking.", v)
  }
  return tvar('Taking out {{ amount }} started {{ ago }}. Caribou keeps checking.', v)
}

// slowLead names the money of an operation taking longer than usual, where
// it is going and how long ago it was sent. opMoved must hold.
function slowLead (op: LendingOp, amount: string, age: string): string {
  if (op.kind === OpSupply) {
    return amount
      ? tvar('Your {{ amount }} on its way to Earn was sent {{ age }} ago.', { amount, age })
      : tvar('Your money on its way to Earn was sent {{ age }} ago.', { age })
  }
  return amount
    ? tvar('Your {{ amount }} on its way back to your wallet was sent {{ age }} ago.', { amount, age })
    : tvar('Your money on its way back to your wallet was sent {{ age }} ago.', { age })
}

/*
 * How it works, what can go wrong, who runs it
 */

export interface Point {
  title: string
  text: string
}

export function howItWorks (): Point[] {
  return [
    { title: t('You lend your dollars'), text: t('Caribou moves them out of your wallet and into a shared pool.') },
    { title: t('Other people borrow them'), text: t('First they have to put up coins worth more than they borrow.') },
    { title: t('You collect the interest'), text: t('It adds up all day long. Take it out along with your money, or leave it in to earn more.') }
  ]
}

// rateRange is the lowest and highest monthly rate on USDC among the months
// the rate chart draws, or null with fewer than two.
function rateRange (): { low: number, high: number } | null {
  const r = lending.marketRates(CASH_TICKER)
  const rates = (r?.months ?? []).map(m => monthBar(m, r!.symbol).rate).filter((x): x is number => x !== null)
  if (rates.length < 2) return null
  return { low: Math.min(...rates), high: Math.max(...rates) }
}

export function risks (): Point[] {
  const range = rateRange()
  const free = freeUsd()
  const wait = t('When nearly all of the pool is lent out, you can only take out part of your money, or none, until borrowers pay back.')
  return [
    { title: t("It isn't a bank account"), text: t('There is no deposit insurance. If the money is lost, no government pays you back.') },
    {
      title: t('The pool was compromised in April 2026'),
      text: t('An exploit took about $18.4 million. Nobody could put money in or take it out for at least 13 days, and interest stopped until mid-May. The company behind it says it has made everyone whole.')
    },
    {
      title: t('It depends on RHEA Finance'),
      text: t("The people who run the pool can change how it works, possibly without warning. Taking money out also goes through their service. If it's down, Caribou can't take your money out until it's back.")
    },
    {
      title: t('The rate moves every day'),
      text: range
        ? tvar('Over the past year the monthly average has been anywhere from {{ low }} to {{ high }}.', { low: formatRate(range.low), high: formatRate(range.high) })
        : t('It follows how much people want to borrow, so it goes up and down.')
    },
    { title: t('Your balance can go down'), text: t("It isn't only the rate that moves. Lenders' balances fell by about 0.2% on April 30, 2026.") },
    {
      title: t('You may have to wait'),
      text: free === null ? wait : `${wait} ${free > 0 ? tvar('Right now {{ usd }} is free.', { usd: bigUsd(free) }) : t('Right now none is free.')}`
    }
  ]
}

// whoRunsIt is the paragraph on who runs the pool and what it costs. The
// links to RHEA's terms and privacy policy follow it.
export function whoRunsIt (): string {
  return [
    t("The lending pool is run by RHEA Finance on the NEAR network. Your money sits in a lending account that answers to your wallet's key."),
    t("Putting money in costs a swap fee, and part of it goes to Caribou. You'll see the whole cost before you confirm. Caribou takes nothing when you take money out.")
  ].join(' ')
}
