// The Gold view's sections as figures and wording, with no layout: the
// holding, the comparison, the observations, the holdings, the gold activity,
// the no-gold state and its calculator. The desktop view and the mobile
// screen render these.

import { useEffect, useRef, useState } from 'react'
import t, { tvar } from './intl'
import app from './application'
import State from './state'
import { CoreNote } from './registry'
import { isVariantActive } from './assets'
import { FeedEntry, SwapList, TxSource, classFeed, loadClassFeed } from './activity'
import { IntentsSwap, StateSuccess, stateLabel, swapIsActive } from './intents'
import { RefreshQueue, watchHistory } from './refresh'
import { txAmountSign, txShowsAmount, txStatus, txTitle } from './tx'
import {
  GOLD_BUY_TICKER, GoldHolding, GoldHoldingRow, GoldViewMode, Headline, Measure, ObservationLine, WeightUnit, defaultMode,
  formatArea, formatProgress, formatUsd, formatUsdApprox, formatWeight, formatWeightColumn, formatWeightNum, goalName,
  goldContent, goldHolding, goldSellable, gramsFromAtomic, gramsFromUsd, kindFine, kindShort, leafCaption, leafFine,
  leafTally, leafView, observationLine, observationPages, observationSetKey, observations, rungOnceLine, rungShort,
  solidCaption, solidHeadline, solidKinds, solidView, unitName, usdFromGrams, weightUnit
} from './gold'
import { GoldScene, leafNextScene, leafScene, solidNextScene, solidScene } from './goldArt'
import { buyRate, goldPositions, goldTradeToken, isGoldAsset, isGoldTicker, parseAmount, readStored, usdForGrams, useSendFee, writeStored } from './goldTrade'
import { cannotPayFee } from './swap'

// Areas are metric until the ladder gets locale variants.
export const MEASURE: Measure = 'metric'

// ACTIVITY_ROWS is the length of the gold activity list. Each Gold ticker's
// history is fetched in batches of ACTIVITY_BATCH, more than the rows shown,
// since the legs of a swap fold into the swap's row.
export const ACTIVITY_ROWS = 5
const ACTIVITY_BATCH = 10

// The calculator's quick amounts, in dollars.
export const CALC_PRESETS = [20, 100, 1000, 25000]

export function capitalize (s: string): string {
  return s.charAt(0).toLocaleUpperCase(app.lang) + s.slice(1)
}

/*
 * The holding
 */

// TickerRow is a holding's rows summed by ticker, keeping the finest atomic
// step for rounding.
export interface TickerRow {
  ticker: string
  grams: number
  usd: number
  usdRate: number
  stepGrams: number
  row: GoldHoldingRow
}

export function tickerRows (h: GoldHolding): TickerRow[] {
  const byTicker = new Map<string, TickerRow>()
  for (const r of h.rows) {
    if (!r.content) continue
    const step = r.content.gramsPerToken / r.cFactor
    const prev = byTicker.get(r.ticker)
    if (prev) {
      prev.grams += r.grams
      prev.usd += r.usd
      prev.stepGrams = Math.min(prev.stepGrams, step)
      continue
    }
    byTicker.set(r.ticker, { ticker: r.ticker, grams: r.grams, usd: r.usd, usdRate: r.usdRate, stepGrams: step, row: r })
  }
  return Array.from(byTicker.values()).sort((a, b) => b.grams - a.grams)
}

// GoldScreen is the view's top level: the holding and what can be done with
// it.
export interface GoldScreen {
  holding: GoldHolding
  hasGold: boolean
  priced: boolean
  rows: TickerRow[]
  canSell: boolean
  // share is the holding's percent of the portfolio, or null without prices.
  share: number | null
  // noFeeAsset is set while gold can be sold and the wallet has no coin for
  // a sale's network fee.
  noFeeAsset: boolean
}

// useGoldScreen redraws on balance, rate and wallet changes and works out
// the holding.
export function useGoldScreen (): GoldScreen {
  const [, setTick] = useState(0)
  useEffect(() => {
    const redraw = () => setTick(n => n + 1)
    const balK = app.registerBalanceUpdater(redraw)
    const rateK = app.registerFiatRateUpdater(redraw)
    const noteK = app.registerNoteFeed((n: CoreNote) => {
      if (n.type === 'walletstate' || n.type === 'walletconfig') redraw()
    })
    return () => {
      app.unregisterBalanceUpdater(balK)
      app.unregisterFiatRateUpdater(rateK)
      app.unregisterNoteFeed(noteK)
    }
  }, [])
  // Only held tickers count toward the holding, so a Gold ticker with no
  // balance and no rate does not hide the dollar figures.
  const holding = goldHolding(goldPositions().filter(p => p.atomic > 0))
  const priced = holding.unpriced.length === 0
  const rows = tickerRows(holding)
  const canSell = rows.some(r => goldSellable(r.ticker) && r.grams > 0)
  const portfolio = app.portfolioTotals().total
  // A sale sends an Ethereum token, so it needs ETH for the network fee. The
  // notice matters only while some gold can be sold, and compares the ETH
  // balance with the token's fee estimate once it arrives.
  const token = goldTradeToken()
  const sendFee = useSendFee(canSell && token ? token.assetID : null)
  return {
    holding,
    hasGold: holding.grams > 0,
    priced,
    rows,
    canSell,
    share: priced && portfolio > 0 ? holding.usd / portfolio * 100 : null,
    noFeeAsset: canSell && token !== null && cannotPayFee(token.assetID, sendFee)
  }
}

// GoldCard is a compact entry to the gold view: with gold, the holding's
// weight in the unit, its value and the names of the tokens held. With none
// it carries nothing, and the entry reads as an empty holding rather than a
// quote.
export interface GoldCard {
  // weight is the holding, or '' with no gold.
  weight: string
  // usd is the holding's value, or '' with no gold or no price for some of
  // it.
  usd: string
  // names lists the names of the Gold tokens held, largest first.
  names: string
}

export function goldCard (unit: WeightUnit): GoldCard {
  const holding = goldHolding(goldPositions().filter(p => p.atomic > 0))
  if (holding.grams <= 0) return { weight: '', usd: '', names: '' }
  return {
    weight: formatWeight(holding.grams, unit, 'floor', holding.stepGrams),
    usd: holding.unpriced.length === 0 ? formatUsd(holding.usd, 'floor') : '',
    names: tickerRows(holding).map(r => app.tickerMap?.[r.ticker]?.name ?? r.ticker).join(' · ')
  }
}

export const sellNote = (): string => t("PAX Gold can't be sold here yet, but it can be sent to another wallet or exchange to sell there.")
export const unpricedNote = (): string => t('The gold price is not available right now, so only weights are shown.')
export const noFeeNote = (): string => t('Selling gold takes a little ETH for the network fee, and this wallet has none yet.')

/*
 * Rungs and drawings
 */

// useCrossedRung is the gold leaf rung the holding newly reached on this
// visit, or null. The highest rung reached is stored, and when nothing is
// stored the current rung is stored without a mark, so a first visit does
// not celebrate a rung reached long ago.
export function useCrossedRung (grams: number): number | null {
  const [crossed, setCrossed] = useState<number | null>(null)
  const reached = leafView(grams).reached
  useEffect(() => {
    const stored = readStored(State.goldRungLK)
    if (typeof stored !== 'number') {
      writeStored(State.goldRungLK, reached)
      return
    }
    if (reached > stored) {
      writeStored(State.goldRungLK, reached)
      setCrossed(reached)
    }
  }, [reached])
  return crossed
}

// HoldingArt is a holding drawn in its default comparison, with form naming
// that comparison. A newly reached rung is marked "New": beside the caption
// when the caption names it (newOnCaption), else on its own line with the
// rung's once line (newLine).
export interface HoldingArt {
  form: string
  scene: GoldScene
  newLine: string | null
  newOnCaption: boolean
  caption: string | null
}

// holdingArt draws a holding of grams. onceHeadline is set where a headline
// already gives the rung's once line, which then leaves out a caption that
// would repeat it and the separate mark.
export function holdingArt (grams: number, rung: number | null, onceHeadline = false): HoldingArt {
  const leaf = defaultMode(grams) === 'leaf'
  const lv = leafView(grams)
  const sv = solidView(grams)
  const namesRung = rung !== null && leaf && rung === lv.ref
  const newOnCaption = namesRung && !onceHeadline
  return {
    form: leaf ? t('Beaten into gold leaf') : t('In solid gold'),
    scene: leaf ? leafScene(lv) : solidScene(sv),
    newLine: rung !== null && !newOnCaption && !onceHeadline ? rungOnceLine(rung) : null,
    newOnCaption,
    caption: namesRung && onceHeadline ? null : leaf ? leafCaption(lv) : solidCaption(sv)
  }
}

/*
 * The comparison
 */

export interface ComparisonChip {
  key: string
  label: string
  reached: boolean
  pressed: boolean
}

// Comparison is the primary comparison: its label, headline, drawing,
// caption, the next goal, and the chips that change what is compared.
export interface Comparison {
  mode: GoldViewMode
  label: string
  headline: Headline
  scene: GoldScene
  caption: string
  fine: string
  newLine: string | null
  newOnCaption: boolean
  next: { name: string, pct: number, scene: GoldScene, toGo: string, toGoNote: string, progressLabel: string } | null
  tally: string
  chips: ComparisonChip[]
  setMode: (m: GoldViewMode) => void
  pickChip: (c: ComparisonChip) => void
}

export function useComparison (grams: number, unit: WeightUnit, priced: boolean): Comparison {
  const [modePick, setModePick] = useState<GoldViewMode | null>(null)
  const [refPick, setRefPick] = useState<number | null>(null)
  const [kindPick, setKindPick] = useState<number | null>(null)
  const crossed = useCrossedRung(grams)
  const mode = modePick ?? defaultMode(grams)
  const lv = leafView(grams, refPick)
  const sv = solidView(grams, kindPick)
  // A crossed rung that is the leaf reference is already named by the
  // caption, so the mark sits beside it; otherwise the mark carries the
  // rung's once line.
  const newOnCaption = crossed !== null && mode === 'leaf' && crossed === lv.ref
  const newLine = crossed !== null && !newOnCaption ? rungOnceLine(crossed) : null
  const toGo = (g: number) => ({
    toGo: formatWeight(g, unit, 'ceil'),
    toGoNote: priced && buyRate() > 0 ? tvar('to go, about {{ usd }}', { usd: formatUsdApprox(usdForGrams(g), 'ceil') }) : t('to go')
  })
  const nextOf = (n: { pct: number, toGoGrams: number }, name: string, scene: GoldScene | null) => scene
    ? { name: capitalize(name), pct: n.pct, scene, ...toGo(n.toGoGrams), progressLabel: tvar('gold_leaf_under', { pct: formatProgress(n.pct), goal: name }) }
    : null

  if (mode === 'leaf') {
    return {
      mode,
      label: t('Beaten into gold leaf'),
      headline: { num: formatArea(lv.areaM2, MEASURE), label: '' },
      scene: leafScene(lv),
      caption: leafCaption(lv),
      fine: leafFine(lv),
      newLine,
      newOnCaption,
      next: lv.next ? nextOf(lv.next, goalName(lv.next), leafNextScene(lv)) : null,
      tally: leafTally(lv),
      chips: lv.steps.map(s => ({ key: `r${s.rung}`, label: rungShort(s.rung), reached: s.reached, pressed: s.isRef })),
      setMode: setModePick,
      pickChip: c => {
        const step = lv.steps.find(s => `r${s.rung}` === c.key)
        if (step) setRefPick(step.isRef && refPick !== null ? null : step.rung)
      }
    }
  }
  return {
    mode,
    label: t('In solid gold'),
    headline: solidHeadline(sv),
    scene: solidScene(sv),
    caption: solidCaption(sv),
    fine: kindFine(sv.kindIndex),
    newLine,
    newOnCaption: false,
    next: nextOf(sv.next, goalName(sv.next), solidNextScene(sv)),
    tally: t('Count it in'),
    chips: solidKinds.map((k, i) => ({ key: `k${i}`, label: kindShort(i), reached: false, pressed: i === sv.kindIndex })),
    setMode: setModePick,
    pickChip: c => {
      const i = Number(c.key.slice(1))
      setKindPick(i === sv.kindIndex && kindPick !== null ? null : i)
    }
  }
}

/*
 * Observations
 */

// ObservationPage is the observations shown, three at a time. The page holds
// while the eligible set does, so a balance update does not reshuffle it.
export interface ObservationPage {
  lines: ObservationLine[]
  page: number
  pages: number
  turn: () => void
  pageLabel: string
}

export function useObservationPage (grams: number): ObservationPage {
  const list = observations(grams)
  const key = observationSetKey(list)
  const [paging, setPaging] = useState({ key, page: 0 })
  const pages = observationPages(list)
  const page = paging.key === key ? paging.page % pages.length : 0
  return {
    lines: pages[page].map(o => observationLine(o, MEASURE)),
    page,
    pages: pages.length,
    turn: () => setPaging({ key, page: (page + 1) % pages.length }),
    pageLabel: tvar('{{ page }} of {{ pages }}', { page: String(page + 1), pages: String(pages.length) })
  }
}

/*
 * Gold activity
 */

// shortDate is a feed date: month and day, with the year when it is not the
// current one.
export function shortDate (sec: number): string {
  const d = new Date(sec * 1000)
  const opts: Intl.DateTimeFormatOptions = { month: 'short', day: 'numeric' }
  if (d.getFullYear() !== new Date().getFullYear()) opts.year = 'numeric'
  return d.toLocaleDateString(app.lang || undefined, opts)
}

// GoldAmount is an amount of a Gold asset: its weight, the sign or
// approximation mark written before it, and its dollar value ('' without a
// rate).
export interface GoldAmount {
  grams: number
  stepGrams: number
  prefix: string
  usd: string
}

export function goldAmount (assetID: number, atoms: number, prefix: string): GoldAmount | undefined {
  const a = app.user?.assets[assetID]
  if (!a) return undefined
  const ticker = a.unitInfo.conventional.unit
  const content = goldContent(ticker)
  if (!content) return undefined
  const cFactor = a.unitInfo.conventional.conversionFactor
  const rate = app.tickerRate(ticker) ?? 0
  return {
    grams: gramsFromAtomic(atoms, cFactor, content),
    stepGrams: content.gramsPerToken / cFactor,
    prefix,
    usd: rate > 0 ? formatUsd(atoms / cFactor * rate, 'floor') : ''
  }
}

// GoldFeedRow is one gold activity row. entry opens it, which each platform
// does its own way.
export interface GoldFeedRow {
  key: string
  title: string
  sub: string
  amount?: GoldAmount
  // weight is the amount as shown, sign included, or '' without one.
  weight: string
  entry: FeedEntry
}

function feedRow (entry: FeedEntry): Omit<GoldFeedRow, 'weight'> {
  if (entry.tx) {
    const { tx, variant } = entry.tx
    return {
      key: `tx:${tx.id}`,
      title: txTitle(tx, variant.ticker),
      sub: tx.confirmed ? shortDate(tx.timestamp) : txStatus(tx),
      amount: txShowsAmount(tx.type) && !tx.rejected ? goldAmount(variant.assetID, tx.amount, txAmountSign(tx.type)) : undefined,
      entry
    }
  }
  const s = entry.swap as IntentsSwap
  const buying = isGoldAsset(s.destAssetID)
  const other = app.user?.assets[buying ? s.originAssetID : s.destAssetID]?.unitInfo.conventional.unit ?? (buying ? s.originAsset : s.destAsset)
  const active = swapIsActive(s)
  const done = s.state === StateSuccess
  let amount: GoldAmount | undefined
  if (done || active) {
    amount = buying
      ? goldAmount(s.destAssetID, s.atomsOut, active ? '+~' : '+')
      : goldAmount(s.originAssetID, s.atomsIn, '−')
  }
  return {
    key: `swap:${s.depositAddress}`,
    title: done
      ? (buying ? tvar('Bought gold with {{ ticker }}', { ticker: other }) : tvar('Sold gold for {{ ticker }}', { ticker: other }))
      : (buying ? t('Buying gold') : t('Selling gold')),
    sub: done ? shortDate(entry.time) : stateLabel(s.state),
    amount,
    entry
  }
}

// GoldFeed is the gold activity list. failed is set when the last read of the
// history or of the swaps failed, which keeps the rows already shown; retry
// reads them again.
export interface GoldFeed {
  rows: GoldFeedRow[]
  failed: boolean
  retry: () => void
}

// goldWalletSet identifies the gold tokens with a wallet, which the list
// covers.
function goldWalletSet (): string {
  const ids: number[] = []
  for (const ta of (app.tickerList ?? []).filter(isGoldTicker)) {
    for (const v of ta.variants) if (isVariantActive(v)) ids.push(v.assetID)
  }
  return ids.sort((a, b) => a - b).join(',')
}

// useGoldFeed lists the newest gold transactions and swaps, weighed in the
// unit with one number of decimals so the column lines up. It reads them
// again on a history note, on the first opening of the socket, on a swap note
// and when the page becomes visible, one read at a time (see RefreshQueue). A
// change of the gold wallets starts it over.
export function useGoldFeed (unit: WeightUnit): GoldFeed {
  const [, setTick] = useState(0)
  const sourcesRef = useRef<Map<string, TxSource>>(new Map())
  const swapsRef = useRef<SwapList | null>(null)
  const queueRef = useRef<RefreshQueue | null>(null)

  useEffect(() => {
    const redraw = () => setTick(n => n + 1)
    const swapList = swapsRef.current = new SwapList(redraw)
    // The swap list is read before the histories when a read of it was asked
    // for and not yet applied: the first, and one for each opening of the
    // socket. A read applies the number asked for when it began, so an
    // opening during it asks for another, and a failed or discarded read
    // leaves the list due.
    let swapReadsAsked = 1
    let swapReadsApplied = 0
    const queue = queueRef.current = new RefreshQueue({
      // The folding of swap legs reads the swap list, so a read takes the
      // swaps first when they are due, then the histories, which load until
      // five rows survive the folding.
      refresh: async isCurrent => {
        if (swapReadsApplied !== swapReadsAsked) {
          const asked = swapReadsAsked
          const ok = await swapList.fetch()
          if (!isCurrent()) return true
          if (!ok) return false
          swapReadsApplied = asked
        }
        const next = await loadClassFeed(isGoldTicker, isGoldAsset, swapList.swaps, ACTIVITY_ROWS, ACTIVITY_BATCH, isCurrent)
        if (!next) return false
        if (isCurrent()) sourcesRef.current = next
        return true
      },
      load: async () => true
    }, redraw)
    const stop = watchHistory({
      refresh: () => queue.refresh(),
      socketOpened: () => { swapReadsAsked++ },
      walletSet: goldWalletSet,
      walletSetChanged: () => {
        queue.reset()
        sourcesRef.current = new Map()
        queue.refresh()
        redraw()
      },
      note: (n: CoreNote) => {
        if (n.type !== 'intentsswap') return
        const s = (n as CoreNote & { swap: IntentsSwap }).swap
        if (!s) return
        swapList.upsert(s)
        // Rows folded into a swap leave room that a read refills.
        queue.refresh()
      }
    })
    queue.refresh()
    // Unmounting retires the read in progress, so its remaining history
    // batches are not fetched.
    return () => {
      stop()
      queue.close()
      swapList.close()
    }
  }, [])

  // Without a swap list, a transaction may be a leg of a swap it cannot be
  // folded into, so no rows show until one has loaded.
  const swapList = swapsRef.current
  const rows = swapList?.loaded ? classFeed(sourcesRef.current, swapList.swaps, isGoldAsset, ACTIVITY_ROWS).map(feedRow) : []
  const weighed = rows.filter(r => r.amount)
  const weights = formatWeightColumn(weighed.map(r => r.amount as GoldAmount), unit, 'floor')
  const weightOf = new Map(weighed.map((r, i) => [r, weights[i]]))
  return {
    rows: rows.map(r => ({ ...r, weight: r.amount ? `${r.amount.prefix}${weightOf.get(r) ?? ''}` : '' })),
    failed: Boolean(queueRef.current?.failed) || Boolean(swapList?.failed),
    retry: () => queueRef.current?.retry()
  }
}

/*
 * No gold yet
 */

// GoldPrices is today's price of the purchase token, per troy ounce and per
// gram, or null without a rate.
export interface GoldPrices {
  token: string
  perOunce: string
  perGram: string
}

export function goldPrices (): GoldPrices | null {
  const content = goldContent(GOLD_BUY_TICKER)
  const rate = buyRate()
  if (!content || rate <= 0) return null
  return {
    token: app.tickerMap?.[GOLD_BUY_TICKER]?.name ?? GOLD_BUY_TICKER,
    perOunce: formatUsd(usdFromGrams(weightUnit('ozt').grams, rate, content), 'nearest'),
    perGram: formatUsd(usdFromGrams(1, rate, content), 'nearest')
  }
}

export const emptyIntro = (): string => t('Gold in Caribou is PAX Gold or Tether Gold, held on Ethereum. Each token stands for one troy ounce of gold that its issuer keeps in a vault, and any fraction of an ounce can be bought.')
export const emptyFeeNote = (): string => t('Gold is kept on Ethereum, so selling it later takes a little ETH for the network fee.')

// calcUsd reads the calculator's dollar amount as the trade dialogs read an
// amount, with a comma or a point for decimals, or 0.
export function calcUsd (usdText: string): number {
  return parseAmount(usdText)
}

// calcGrams is the weight a dollar amount typed into the calculator buys at
// today's price, or 0.
export function calcGrams (usdText: string): number {
  const content = goldContent(GOLD_BUY_TICKER)
  const rate = buyRate()
  const usd = calcUsd(usdText)
  return content && rate > 0 && usd > 0 ? gramsFromUsd(usd, rate, content) : 0
}

// CalcResult is what the calculator's weight would be: the weight in the
// unit and in the other primary unit, the default comparison and the first
// page of observations.
export interface CalcResult {
  num: string
  unitLabel: string
  alt: string
  label: string
  headline: Headline
  caption: string
  next: string
  scene: GoldScene
  fine: string
  lines: ObservationLine[]
}

export function calcResult (grams: number, unit: WeightUnit): CalcResult {
  const leaf = defaultMode(grams) === 'leaf'
  const lv = leafView(grams)
  const sv = solidView(grams)
  const n = formatWeightNum(grams, unit, 'floor')
  const alt = weightUnit(unit.id === 'g' ? 'ozt' : 'g')
  const altN = formatWeightNum(grams, alt, 'floor')
  const goal = leaf ? lv.next : sv.next
  return {
    num: n.text,
    unitLabel: unitName(unit, n),
    alt: `${altN.text} ${unitName(alt, altN)}`,
    label: leaf ? t('Beaten into gold leaf') : t('In solid gold'),
    headline: leaf ? { num: formatArea(lv.areaM2, MEASURE), label: '' } : solidHeadline(sv),
    caption: leaf ? leafCaption(lv) : solidCaption(sv),
    next: goal ? tvar('Next: {{ goal }}, {{ pct }} there.', { goal: goalName(goal), pct: formatProgress(goal.pct) }) : '',
    scene: leaf ? leafScene(lv) : solidScene(sv),
    fine: leaf ? leafFine(lv) : kindFine(sv.kindIndex),
    lines: (observationPages(observations(grams))[0] ?? []).map(o => observationLine(o, MEASURE))
  }
}
