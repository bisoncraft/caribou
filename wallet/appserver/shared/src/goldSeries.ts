// The Buy gold and Sell gold series: their state, the figures each step
// shows and the wording, with no layout. The desktop dialogs and the mobile
// flows render these.

import { useEffect, useRef, useState } from 'react'
import t, { tvar } from './intl'
import app from './application'
import Doc from './doc'
import State from './state'
import { UnitInfo } from './registry'
import { ActivateLabels, AssetVariant, normalizedTicker } from './assets'
import { IntentsAsset, IntentsSwap, StateDepositFailed, StateRefunded, assetName, assetTicker } from './intents'
import { cannotPayFee, gasShortText, plainAtoms, unitInfoFor, usdRate } from './swap'
import { useSwapForm } from './useSwapForm'
import { useSwapRecord } from './useSwapProgress'
import { trustlineGate } from './trustline'
import {
  GOLD_BUY_TICKER, GoldHolding, WeightUnit, atomicStepGrams, balanceFraction, BalanceFraction, buyAtoms, defaultMode, formatInt,
  formatDollars, formatHeldWeight, formatPercent, formatProgress, formatUsd, formatUsdApprox, formatWeight, goalName, gramsFromAtomic, gramsFromUsd, leafView,
  sellAtoms, solidView, unitName, usdPerUnit
} from './gold'
import {
  FEE_SHARE_SHOWN, PRICING_ALLOWANCE_BPS, aboutTime, GoldToken, PayOption, TradeStage, buyRate,
  feeShare, feeUSD, goalQuickAmount, goldTradeToken, heldGold, otherFunds, paidInOptions, parseAmount,
  payOptions, plainWeight, readStored, refusalText, tradeAmount, tradeStage, useGoldUnit, useSendFee, writeStored
} from './goldTrade'
import { isCash } from './cash'

export type Form = ReturnType<typeof useSwapForm>

// DASH stands for a value not known yet.
export const DASH = '—'

// The Buy gold dollar quick amounts.
export const BUY_PRESETS = [25, 100, 500]

// The Sell gold quick amounts, in the order shown.
export const SALE_PARTS: BalanceFraction[] = ['quarter', 'half', 'threeQuarters', 'all']

// salePartLabel names a quick sale amount: a percentage, or "All".
export function salePartLabel (part: BalanceFraction): string {
  switch (part) {
    case 'quarter': return formatPercent(25)
    case 'half': return formatPercent(50)
    case 'threeQuarters': return formatPercent(75)
    case 'all': return t('All')
  }
}

// leastTip explains the guaranteed amount on the check screens.
export const leastTip = (): string => t("The least this swap can deliver. If it can't deliver at least this, the payment comes back to this wallet.")

// goldActivateLabels words the activation of the purchase token. A token on
// a network without a wallet sets up the network as well, and says so.
export function goldActivateLabels (): ActivateLabels {
  const token = app.tickerMap?.[GOLD_BUY_TICKER]?.name ?? GOLD_BUY_TICKER
  const netID = goldTradeToken()?.networkID
  const net = netID !== undefined ? app.user?.assets[netID] : undefined
  const network = net?.name ?? 'Ethereum'
  return {
    note: net?.wallet
      ? tvar('{{ token }} needs to be added to this wallet before it can be bought.', { token })
      : tvar('{{ token }} needs to be added to this wallet before it can be bought. This also sets up {{ network }}, which {{ token }} runs on.', { token, network }),
    cancel: t('Cancel'),
    confirm: tvar('Add {{ token }}', { token })
  }
}

/*
 * Formatting
 */

// weightText formats grams in the chosen unit, rounded down to the token's
// atomic step.
export function weightText (grams: number, unit: WeightUnit, tok: GoldToken, rounding: 'floor' | 'ceil' | 'nearest' = 'floor'): string {
  return formatWeight(grams, unit, rounding, atomicStepGrams(tok.cFactor, tok.content))
}

// heldText formats a holding, before or after a trade, as the Gold view's
// headline does, rounded down to the token's atomic step.
export function heldText (grams: number, unit: WeightUnit, tok: GoldToken): string {
  return formatHeldWeight(grams, unit, atomicStepGrams(tok.cFactor, tok.content))
}

export function gramsOf (atoms: number, tok: GoldToken): number {
  return gramsFromAtomic(atoms, tok.cFactor, tok.content)
}

// tokenLine names the token once, with its exact amount: "0.029361 XAUT ·
// Tether Gold".
export function tokenLine (atoms: number, tok: GoldToken): string {
  const ta = app.tickerMap?.[GOLD_BUY_TICKER]
  const ui = app.user?.assets[tok.assetID]?.unitInfo
  const amount = ui ? Doc.formatCoinValue(atoms, ui) : String(atoms)
  return `${amount} ${GOLD_BUY_TICKER} · ${ta?.name ?? GOLD_BUY_TICKER}`
}

export function perUnit (unit: WeightUnit): string {
  return unitName(unit, formatInt(1))
}

export function dollars (v: number): string {
  return formatDollars(v)
}

// likelyAmount is the amount a sale is likely to pay: Cash to the cent,
// rounded down, and other assets to four significant figures.
export function likelyAmount (atoms: number, assetID: number, ticker: string, conv: number, ui?: UnitInfo): string {
  return isCash(assetID) ? tradeAmount(atoms, assetID, ticker, 'floor', ui) : `${Doc.formatFourSigFigs(conv)} ${ticker}`
}

// getAbout is the approximate amount of an asset a sale worth usd pays.
export function getAbout (a: IntentsAsset, usd: number): string {
  const rate = usdRate(a)
  const approx = usd > 0 && rate > 0 ? usd / rate : 0
  if (approx <= 0) return ''
  const ticker = assetTicker(a)
  const text = isCash(a.assetID)
    ? tradeAmount(Math.floor(approx * Math.pow(10, a.atomDecimals)), a.assetID, ticker, 'floor', unitInfoFor(a))
    : `${Doc.formatFourSigFigs(approx)} ${ticker}`
  return tvar('about {{ amount }}', { amount: text })
}

/*
 * Holding
 */

// HoldLine is the holding as the first step of a trade shows it: the weight
// across the Gold tickers held, and its dollar value, or '' when a ticker
// held has no rate.
export interface HoldLine {
  weight: string
  usd: string
}

// holdLine is the holding before a trade, or null when nothing is held.
export function holdLine (h: GoldHolding, unit: WeightUnit): HoldLine | null {
  if (!(h.grams > 0)) return null
  return {
    weight: formatHeldWeight(h.grams, unit, h.stepGrams),
    usd: h.unpriced.length === 0 && h.usd > 0 ? formatUsd(h.usd, 'floor') : ''
  }
}

/*
 * Rungs
 */

// newRung is the gold leaf rung a holding of afterGrams reaches that no
// earlier holding reached, or null. The highest rung reached is stored by the
// Gold view; the holding before the trade counts too.
export function newRung (beforeGrams: number, afterGrams: number): number | null {
  const stored = readStored(State.goldRungLK)
  const before = Math.max(typeof stored === 'number' ? stored : -1, leafView(beforeGrams).reached)
  const after = leafView(afterGrams).reached
  return after > before ? after : null
}

// storeRungReached records the rung a holding reaches, so the Gold view does
// not mark again a rung celebrated by a purchase.
export function storeRungReached (grams: number): void {
  const reached = leafView(grams).reached
  const stored = readStored(State.goldRungLK)
  if (typeof stored !== 'number' || reached > stored) writeStored(State.goldRungLK, reached)
}

/*
 * Form status
 */

// statusLine is the check screen's plain wording for a form that cannot
// confirm yet, or null for one that can. The return type makes a status
// without a case fail the type check. A form with a side unset ('select')
// has a gold token missing from the swap catalog, as the pay and paid-in
// steps offer only listed assets. unsizedAgain marks a purchase by weight
// that the service failed to price twice running for the same entry, which
// a fresh quote is unlikely to fix.
export function statusLine (f: Form, payTicker: string, unsizedAgain = false): { text: string, alert: boolean } | null {
  switch (f.formStatus) {
    case 'select': return { text: t('Gold trading is not available in this wallet right now.'), alert: true }
    case 'amount': return { text: t('Enter an amount'), alert: false }
    case 'balance': return { text: tvar('Not enough {{ ticker }} to cover this and the network fee.', { ticker: payTicker }), alert: true }
    case 'gas': return { text: gasText(f), alert: true }
    case 'retry': return { text: refusalText(f.previewErr), alert: true }
    case 'quoting': return { text: t('Getting a price…'), alert: false }
    case 'unsized':
      return unsizedAgain
        ? { text: t("The swap service can't price this amount right now. Try a different amount."), alert: true }
        : { text: t('Working out a price for this amount…'), alert: false }
    case 'fee': return { text: f.depositFeeErr || t('Working out the network fee…'), alert: Boolean(f.depositFeeErr) }
    case 'ready': return null
  }
}

// CatalogGate is why the swap catalog leaves gold nothing to trade: it
// loaded without the gold token ('unlisted') or failed to load ('error').
export type CatalogGate = 'unlisted' | 'error' | null

// catalogGate reads the swap catalog for the gold token. A catalog still
// loading gates nothing.
export function catalogGate (f: Form, tok: GoldToken): CatalogGate {
  if (f.assets === null) return f.assetsErr ? 'error' : null
  return f.assets.some(a => a.assetID === tok.assetID) ? null : 'unlisted'
}

export function gasText (f: Form): string {
  return gasShortText(f.depositFeeAssetID)
}

// networkFeeText is the deposit fee in dollars, or in the fee coin without
// a rate.
export function networkFeeText (f: Form): string {
  if (f.depositFee === null || f.sellID === null) return DASH
  const usd = feeUSD(f.sellID, f.depositFee)
  return usd > 0 ? tvar('about {{ usd }}', { usd: formatUsd(usd, 'ceil') }) : (f.depositFeeText || DASH)
}

/*
 * Progress
 */

export type StageState = 'done' | 'current' | 'waiting' | 'failed'

// ProgressModel is a sent series: the three stages, the line under them and
// whether the swap ended without delivering.
export interface ProgressModel {
  stage: TradeStage
  ended: boolean
  states: [StageState, StageState, StageState]
  labels: [string, string, string]
  eta: string
  // line is the reassurance while the swap runs, or the outcome once it
  // ended without delivering.
  line: string
  // attention marks an ended swap whose payment is neither delivered nor
  // known to be back, so the screen leads to the swap's details.
  attention: boolean
}

function progressModel (swap: IntentsSwap, labels: [string, string, string], note: string, ticker: string | null): ProgressModel {
  const stage = tradeStage(swap)
  const depositSent = Boolean(swap.depositTxID)
  const ended = stage === 'refunded' || stage === 'failed' || stage === 'expired'
  // A rejected payment never left, so its stage reads as failed.
  const notSent = rejected(swap)
  const sent: StageState = notSent ? 'failed' : depositSent || stage === 'swapping' ? 'done' : ended ? 'failed' : 'current'
  const swapping: StageState = stage === 'swapping' ? 'current' : ended && depositSent && !notSent ? 'failed' : stage === 'arrived' ? 'done' : 'waiting'
  const outcome = swapOutcome(swap, ticker)
  return {
    stage,
    ended,
    states: [sent, swapping, stage === 'arrived' ? 'done' : 'waiting'],
    labels,
    eta: stage === 'swapping' && swap.timeEstimate > 0 ? aboutTime(swap.timeEstimate) : '',
    line: ended ? outcome.text : note,
    attention: ended && outcome.attention
  }
}

// swapOutcome words a swap that ended without delivering, promising only
// what the core reports: a refund, a payment the network rejected, a price
// that ran out before anything was sent, or else a swap that needs
// attention because the service neither finished it nor sent the payment
// back.
// The payment is named by its ticker, or as gold for a sale (ticker null),
// each with its own strings so a translation can word gold as a noun.
export function swapOutcome (swap: IntentsSwap, ticker: string | null): { text: string, attention: boolean } {
  if (swap.state === StateRefunded) {
    const text = ticker === null
      ? t("The swap couldn't finish, so the gold came back to this wallet.")
      : tvar("The swap couldn't finish, so the {{ ticker }} came back to this wallet.", { ticker })
    return { text, attention: false }
  }
  if (swap.state === StateDepositFailed) {
    const text = ticker === null
      ? t('The network turned the payment down, so the gold never left this wallet. Only the network fee was spent.')
      : tvar('The network turned the payment down, so the {{ ticker }} never left this wallet. Only the network fee was spent.', { ticker })
    return { text, attention: false }
  }
  if (tradeStage(swap) === 'expired' && !swap.depositTxID) return { text: t('The quote expired before the deposit was sent. No funds moved.'), attention: false }
  const text = ticker === null
    ? t("This swap needs attention. The swap service didn't finish it or send the gold back. Its details show the deposit address and transaction to check.")
    : tvar("This swap needs attention. The swap service didn't finish it or send the {{ ticker }} back. Its details show the deposit address and transaction to check.", { ticker })
  return { text, attention: true }
}

// rejected reports a swap whose payment the network turned down, so the
// first stage names the payment as not sent.
function rejected (swap: IntentsSwap): boolean {
  return swap.state === StateDepositFailed
}

// paidText is what a purchase paid, as the sent and result screens name it.
export function paidText (swap: IntentsSwap): string {
  const pay = app.user?.assets[swap.originAssetID]
  const ticker = pay?.unitInfo.conventional.unit ?? swap.originAsset
  return pay ? tradeAmount(swap.atomsIn, swap.originAssetID, ticker, 'ceil') : `${swap.amountIn} ${ticker}`
}

export function buyProgress (swap: IntentsSwap): ProgressModel {
  const pay = app.user?.assets[swap.originAssetID]
  const payTicker = pay?.unitInfo.conventional.unit ?? swap.originAsset
  return progressModel(swap,
    [
      tvar(rejected(swap) ? '{{ amount }} not sent' : '{{ amount }} sent', { amount: paidText(swap) }),
      t('Swapping it for gold'),
      t('Gold arrives in this wallet')
    ],
    tvar("You can close this. The gold still arrives. If the swap can't finish, the swap service sends the {{ ticker }} back.", { ticker: payTicker }),
    payTicker)
}

export function sellProgress (swap: IntentsSwap, tok: GoldToken, unit: WeightUnit): ProgressModel {
  const get = app.user?.assets[swap.destAssetID]
  const getTicker = get?.unitInfo.conventional.unit ?? swap.destAsset
  return progressModel(swap,
    [
      tvar(rejected(swap) ? '{{ weight }} of gold not sent' : '{{ weight }} of gold sent', { weight: weightText(gramsOf(swap.atomsIn, tok), unit, tok) }),
      tvar('Swapping it for {{ ticker }}', { ticker: getTicker }),
      tvar('{{ ticker }} arrives in this wallet', { ticker: getTicker })
    ],
    tvar("You can close this. The {{ ticker }} still arrives. If the swap can't finish, the swap service sends the gold back.", { ticker: getTicker }),
    null)
}

/*
 * Results
 */

// HeldBefore is the holding when a swap was sent. A result screen adds the
// trade to it or takes the trade from it, since the balances may not have
// updated when the swap arrives. usd prices each token at its own rate, as
// the first step's lines do, and priced is false when a token held then had
// no rate.
export interface HeldBefore {
  grams: number
  usd: number
  stepGrams: number
  priced: boolean
}

export const NOTHING_HELD: HeldBefore = { grams: 0, usd: 0, stepGrams: 0, priced: true }

export function heldBefore (h: GoldHolding): HeldBefore {
  return { grams: h.grams, usd: h.usd, stepGrams: h.stepGrams, priced: h.unpriced.length === 0 }
}

// BuyResult is the purchase's result screen.
export interface BuyResult {
  rung: number | null
  after: number
  bought: string
  hold: string
  next: string
}

// useBuyResult works out the result once, celebrating a rung no earlier
// holding reached and recording it. The gold bought is priced at the
// purchase token's rate, as the first step prices a purchase.
export function useBuyResult (swap: IntentsSwap, tok: GoldToken, unit: WeightUnit, before: HeldBefore): BuyResult {
  const got = gramsOf(swap.atomsOut, tok)
  const after = before.grams + got
  const [rung] = useState(() => newRung(before.grams, after))
  useEffect(() => { storeRungReached(after) }, [])
  const rate = buyRate()
  const usd = rate > 0 && before.priced ? before.usd + got / tok.content.gramsPerToken * rate : 0
  const next = defaultMode(after) === 'leaf' ? leafView(after).next : solidView(after).next
  return {
    rung,
    after,
    bought: tvar('You bought {{ weight }} for {{ amount }}', { weight: weightText(got, unit, tok), amount: paidText(swap) }),
    hold: usd > 0
      ? tvar('You hold {{ weight }} · {{ usd }}', { weight: heldText(after, unit, tok), usd: formatUsd(usd, 'floor') })
      : tvar('You hold {{ weight }}', { weight: heldText(after, unit, tok) }),
    next: next ? tvar('Next: {{ goal }}, {{ pct }} there.', { goal: goalName(next), pct: formatProgress(next.pct) }) : ''
  }
}

// SellResult is the sale's result screen.
export interface SellResult {
  got: string
  sold: string
  hold: string
}

// sellResult is the sale's result screen. The holding left is worded as the
// first step's "Then you'd hold" line words it: the weight at the holding's
// step, and the dollars before the sale less the gold sold at the sale
// token's rate.
export function sellResult (swap: IntentsSwap, tok: GoldToken, unit: WeightUnit, before: HeldBefore): SellResult {
  const get = app.user?.assets[swap.destAssetID]
  const getTicker = get?.unitInfo.conventional.unit ?? swap.destAsset
  const soldGrams = gramsOf(swap.atomsIn, tok)
  const after = Math.max(0, before.grams - soldGrams)
  const weight = formatHeldWeight(after, unit, before.stepGrams)
  const rate = buyRate()
  return {
    got: tvar('You got {{ amount }}', { amount: get ? tradeAmount(swap.atomsOut, swap.destAssetID, getTicker, 'floor') : `${swap.amountOut} ${getTicker}` }),
    sold: tvar('You sold {{ weight }} of gold', { weight: weightText(soldGrams, unit, tok) }),
    hold: rate > 0 && before.priced
      ? tvar('You hold {{ weight }} · {{ usd }}', { weight, usd: formatUsd(Math.max(0, before.usd - soldGrams / tok.content.gramsPerToken * rate), 'floor') })
      : tvar('You hold {{ weight }}', { weight })
  }
}

/*
 * Buy gold
 */

export type BuyStep = 'amount' | 'pay' | 'check' | 'progress'

// safeBuyAtoms is the purchase's target in atoms, or 0 for a weight too
// large to count in atoms.
export function safeBuyAtoms (grams: number, tok: GoldToken): number {
  try {
    return buyAtoms(grams, tok.cFactor, tok.content)
  } catch {
    return 0
  }
}

// BuyCheck is the check step's figures. Amounts are null while the quote is
// not an offer: none yet, or one that could not be sized.
export interface BuyCheck {
  pay: string | null
  payUsd: string
  least: string | null
  likely: string | null
  token: string | null
  price: string
  time: string
  networkFee: string
  serviceFee: number
  // share is the fees-and-pricing line, or '' below the threshold.
  share: string
  payTicker: string
  // confirm names what is fixed: the weight for a weight entry, the dollars
  // for a dollar entry. slide is the same for a slider.
  confirm: string
  slide: string
  // figure keys the payment and minimum shown, changing when a refresh
  // changes either, so a confirm control can drop a gesture begun on the
  // figures before.
  figure: string
}

// useBuySeries holds the Buy gold series: the entry, the payment chosen, the
// quote and the sent swap.
export function useBuySeries (tok: GoldToken) {
  const [unit] = useGoldUnit()
  const [step, setStep] = useState<BuyStep>('amount')
  const [dollarsMode, setDollarsMode] = useState(false)
  const [text, setText] = useState('')
  // The holding when the swap was sent, for the result.
  const before = useRef<HeldBefore>(NOTHING_HELD)
  const { swap, setSwap } = useSwapRecord()

  const rate = buyRate()
  const amount = parseAmount(text)
  const grams = dollarsMode ? gramsFromUsd(amount, rate, tok.content) : amount * unit.grams
  const target = dollarsMode ? undefined : amount > 0 ? safeBuyAtoms(grams, tok) : 0
  const usd = dollarsMode ? amount : rate > 0 ? grams / tok.content.gramsPerToken * rate : 0

  const f = useSwapForm({
    liveView: step === 'check' ? 'review' : step === 'progress' ? null : 'form',
    pin: { side: 'buy', assetID: tok.assetID },
    targetMinAtomsOut: target,
    onExecuted: (s: IntentsSwap) => {
      setSwap(s)
      setStep('progress')
    }
  })

  // confirm records the holding as the swap is confirmed, then sends it. The
  // core updates the token balance once the payment is broadcast, which can
  // land before the execute response, so the holding is read first.
  const confirm = () => {
    if (!f.canExecute) return
    before.current = heldBefore(heldGold())
    f.execute()
  }

  // unsizedCount counts the quotes in a row that failed to size for the
  // current entry: the payment, the target and the slippage.
  const [unsizedCount, setUnsizedCount] = useState(0)
  useEffect(() => { setUnsizedCount(0) }, [f.sellID, target, f.slippageBps])
  useEffect(() => {
    if (f.preview) setUnsizedCount(n => f.sizingFailed ? n + 1 : 0)
  }, [f.preview])

  // A dollar entry is the payment's dollar value, quoted as exact input.
  const { setEntry } = f
  useEffect(() => {
    if (dollarsMode) setEntry('sell', 'usd', text)
  }, [dollarsMode, text])

  const holding = heldGold()
  const held = holding.grams
  // A purchase by weight pays whatever the sized quote asks, so an asset must
  // cover the slippage allowance, the service fee and a pricing margin too.
  const allowance = dollarsMode ? 0 : f.slippageBps + f.feeBps + PRICING_ALLOWANCE_BPS
  const options: PayOption[] = payOptions(f.assets ?? [], tok.assetID, usd, allowance)
  const chosen = options.find(o => o.asset.assetID === f.sellID)

  // Step 1.
  const feeUsd = f.depositFee !== null && f.sellID !== null ? feeUSD(f.sellID, f.depositFee) : null
  const goal = rate > 0 ? goalQuickAmount(held, rate / tok.content.gramsPerToken, feeUsd) : null
  const goalText = goal ? plainWeight(goal.grams, unit, 'ceil') : ''
  const goalLabel = goal ? tvar('Enough for {{ goal }} · about {{ usd }}', { goal: goal.name, usd: formatUsdApprox(goal.usd, 'ceil') }) : ''
  const goalPicked = goal !== null && !dollarsMode && text === goalText
  const approx = amount > 0 && rate > 0
    ? dollarsMode
      ? tvar('about {{ weight }}', { weight: weightText(grams, unit, tok) })
      : tvar('about {{ usd }}', { usd: formatUsdApprox(usd, 'ceil') })
    : ''
  const price = rate > 0 ? tvar('Gold today: {{ price }} per {{ unit }}', { price: formatUsd(usdPerUnit(rate, tok.content, unit), 'nearest'), unit: perUnit(unit) }) : ''
  const retry = f.formStatus === 'retry' && amount > 0 ? refusalText(f.previewErr) : ''
  const toggleMode = () => {
    setText('')
    setDollarsMode(!dollarsMode)
  }
  const pickGoal = () => {
    setDollarsMode(false)
    setText(goalText)
  }
  const pickPreset = (p: number) => {
    setDollarsMode(true)
    setText(String(p))
  }
  // toPay lands on a payment that can cover the purchase when there is one.
  const toPay = () => {
    const pick = options.find(o => o.status === 'ok')
    if (pick && chosen?.status !== 'ok') f.pick('sell', pick.asset)
    setStep('pay')
  }

  // Step 2.
  const amountLine = rate > 0
    ? tvar('{{ weight }} of gold, about {{ usd }}', { weight: weightText(grams, unit, tok), usd: formatUsdApprox(usd, 'ceil') })
    : tvar('{{ weight }} of gold', { weight: weightText(grams, unit, tok) })
  const canCheck = chosen?.status === 'ok' && !f.gasShort

  // Step 3. A quote that could not be sized is not an offer, so its amounts
  // stay off the screen.
  const p = f.sizingFailed ? null : f.preview
  const payTicker = f.sellAsset ? assetTicker(f.sellAsset) : ''
  const payUI = f.sellAsset ? unitInfoFor(f.sellAsset) : undefined
  const minGrams = p ? gramsOf(p.minAtomsOut, tok) : 0
  const likelyGrams = p ? gramsOf(p.atomsOut, tok) : 0
  // A sized purchase sends the sized payment, so that is the one shown.
  const payAtoms = p ? (f.targetMode ? f.sizedAtomsIn : p.atomsIn) : 0
  const payConv = p && f.sellAsset ? payAtoms / Math.pow(10, f.sellAsset.atomDecimals) : 0
  const payUsd = payConv * (f.sellAsset ? usdRate(f.sellAsset) : 0)
  const networkUsd = f.depositFee !== null && f.sellID !== null ? feeUSD(f.sellID, f.depositFee) : 0
  const share = p ? feeShare(payUsd, likelyGrams / tok.content.gramsPerToken * rate, networkUsd) : 0
  const fixedWeight = weightText(gramsOf(target ?? 0, tok), unit, tok)
  const check: BuyCheck = {
    pay: p && payUI && f.sellID !== null ? tradeAmount(payAtoms, f.sellID, payTicker, 'ceil', payUI) : null,
    payUsd: payUsd > 0 ? formatUsd(payUsd, 'ceil') : '',
    least: p ? tvar('{{ weight }} of gold', { weight: weightText(minGrams, unit, tok) }) : null,
    likely: p && p.atomsOut > p.minAtomsOut ? weightText(likelyGrams, unit, tok) : null,
    token: p ? tokenLine(p.minAtomsOut, tok) : null,
    price: p && likelyGrams > 0 && payUI ? tvar('{{ price }} {{ ticker }} per {{ unit }}', { price: Doc.formatFourSigFigs(payConv / likelyGrams * unit.grams), ticker: payTicker, unit: perUnit(unit) }) : DASH,
    time: p ? aboutTime(p.timeEstimate) : DASH,
    networkFee: networkFeeText(f),
    serviceFee: f.feeBps,
    share: share > FEE_SHARE_SHOWN && f.formStatus === 'ready' ? tvar('Fees and pricing take about {{ pct }} of this purchase.', { pct: formatPercent(share * 100) }) : '',
    payTicker,
    confirm: dollarsMode ? tvar('Pay {{ usd }} for gold', { usd: dollars(amount) }) : tvar('Buy {{ weight }} of gold', { weight: fixedWeight }),
    slide: dollarsMode ? tvar('Slide to pay {{ usd }}', { usd: dollars(amount) }) : tvar('Slide to buy {{ weight }}', { weight: fixedWeight }),
    figure: p ? `${payAtoms}:${p.minAtomsOut}` : ''
  }

  return {
    unit, step, setStep, dollarsMode, text, setText, amount, grams, usd, rate, f, held, options, chosen,
    swap, heldBefore: before.current, confirm, holdLine: holdLine(holding, unit), unsizedAgain: unsizedCount >= 2,
    goal, goalText, goalLabel, goalPicked, approx, price, retry, toggleMode, pickGoal, pickPreset, toPay,
    amountLine, canCheck, check, gate: catalogGate(f, tok)
  }
}

/*
 * Sell gold
 */

// SellResume carries a sale back from an activation: the sale amount in
// atoms and the asset to be paid in.
export interface SellResume {
  atoms: number
  getAssetID: number
}

export type SellStep = 'amount' | 'paid' | 'other' | 'trust' | 'check' | 'progress'

export function tokenTotalAtoms (tok: GoldToken): number {
  const b = app.wallet(tok.assetID)?.balance
  return b ? b.available + b.locked + b.immature : 0
}

// safeSaleAtoms is a typed sale weight in atoms: held to the balance within
// an atom of it, and above the balance beyond it so the weight can be
// refused, or 0 for a weight too large to count.
export function safeSaleAtoms (grams: number, tok: GoldToken, balance: number): number {
  try {
    return sellAtoms(grams, tok.cFactor, tok.content, balance)
  } catch {
    return 0
  }
}

// activatable reports whether an asset the wallet does not run yet can be
// added through activation.
export function activatable (a: IntentsAsset): boolean {
  const sa = app.user?.assets[a.assetID]
  return Boolean(sa && app.tickerMap?.[normalizedTicker(sa)])
}

// trustVariant is the variant of a token that needs a trust line before it
// can be received, or null.
export function trustVariant (assetID: number): AssetVariant | null {
  const sa = app.user?.assets[assetID]
  if (!sa?.token) return null
  const v = app.tickerMap?.[normalizedTicker(sa)]?.variantLookup[assetID]
  return v && trustlineGate(v) ? v : null
}

// sellActivateLabels words the activation of an asset to take for gold,
// which returns to the sale once the asset is set up.
export function sellActivateLabels (a: IntentsAsset): ActivateLabels {
  const name = app.tickerMap?.[activationTicker(a)]?.name ?? assetName(a)
  return {
    note: tvar("{{ name }} needs to be added to this wallet first. You'll come right back.", { name }),
    cancel: t('Cancel'),
    confirm: tvar('Add {{ name }}', { name })
  }
}

// activationTicker is the ticker the activation of an asset opens with.
export function activationTicker (a: IntentsAsset): string {
  const sa = app.user?.assets[a.assetID]
  return sa ? normalizedTicker(sa) : assetTicker(a)
}

// SellCheck is the check step's figures.
export interface SellCheck {
  sell: string
  token: string
  least: string | null
  likely: string | null
  price: string
  time: string
  networkFee: string
  serviceFee: number
  after: string
  share: string
  confirm: string
  slide: string
  // figure keys the sale and minimum shown, as BuyCheck's does.
  figure: string
}

// NoFeeCoin is the first step's replacement when the wallet has no coin for a
// sale's network fee.
export interface NoFeeCoin {
  coin: string
  ticker: string
  canSwap: boolean
}

// useSellSeries holds the Sell gold series. resume returns it from an
// activation with the amount and the asset to be paid in.
export function useSellSeries (tok: GoldToken, resume?: SellResume) {
  const [unit] = useGoldUnit()
  const [step, setStep] = useState<SellStep>(resume ? 'paid' : 'amount')
  const [dollarsMode, setDollarsMode] = useState(false)
  const [text, setText] = useState('')
  // part is a quick amount picked, which sets the atoms directly; typing
  // clears it.
  const [part, setPart] = useState<BalanceFraction | null>(null)
  const [resumeAtoms, setResumeAtoms] = useState<number | null>(resume?.atoms ?? null)
  // pending is an asset to take the paid side once its wallet reads ready.
  const [pending, setPending] = useState<number | null>(resume?.getAssetID ?? null)
  const before = useRef<HeldBefore>(NOTHING_HELD)
  const { swap, setSwap } = useSwapRecord()
  const sendFee = useSendFee(tok.assetID)

  const rate = buyRate()
  const balance = app.wallet(tok.assetID)?.balance.available ?? 0
  const amount = parseAmount(text)
  const typedGrams = dollarsMode ? gramsFromUsd(amount, rate, tok.content) : amount * unit.grams
  const typedAtoms = typedGrams > 0 ? safeSaleAtoms(typedGrams, tok, balance) : 0
  const atoms = resumeAtoms ?? (part ? balanceFraction(balance, part) : typedAtoms)
  const over = atoms > balance
  const grams = gramsOf(atoms, tok)

  const f = useSwapForm({
    liveView: step === 'check' ? 'review' : step === 'progress' ? null : 'form',
    pin: { side: 'sell', assetID: tok.assetID },
    onExecuted: (s: IntentsSwap) => {
      setSwap(s)
      setStep('progress')
    }
  })

  // confirm records the holding as the swap is confirmed, then sends it. The
  // core updates the token balance once the payment is broadcast, which can
  // land before the execute response, so the holding is read first.
  const confirm = () => {
    if (!f.canExecute) return
    before.current = heldBefore(heldGold())
    f.execute()
  }

  const { setEntry, sellAsset, pick, assetMap } = f
  const decimals = sellAsset?.atomDecimals ?? tok.decimals
  useEffect(() => {
    setEntry('sell', 'asset', over ? '' : plainAtoms(atoms, decimals))
  }, [atoms, over, decimals])

  // An activated asset takes the paid side once the catalog has it ready.
  useEffect(() => {
    if (pending === null) return
    const a = assetMap.get(pending)
    if (!a?.walletReady) return
    setPending(null)
    pick('buy', a)
  }, [assetMap, pending])

  // resumeWith returns to the paid step after an activation that did not
  // leave the series, with the activated asset to be picked.
  const resumeWith = (assetID: number) => {
    setResumeAtoms(atoms)
    setPending(assetID)
    setStep('paid')
    f.reloadAssets()
  }

  const holding = heldGold()
  const getTicker = f.buyAsset ? assetTicker(f.buyAsset) : ''
  const saleUsd = rate > 0 ? grams / tok.content.gramsPerToken * rate : 0

  // A sale sends an Ethereum token, so it needs ETH for the network fee.
  let noFeeCoin: NoFeeCoin | null = null
  if (cannotPayFee(tok.assetID, sendFee)) {
    const net = app.user?.assets[tok.networkID]
    const coin = net?.unitInfo.conventional.unit ?? 'ETH'
    noFeeCoin = { coin, ticker: net ? normalizedTicker(net) : coin, canSwap: f.assets !== null && otherFunds(f.assets, tok.networkID) }
  }

  // Step 1.
  const sellable = gramsOf(balance, tok)
  // The rest of the holding is PAX Gold, which has no route yet. This holds
  // while the Gold class has two tokens, each with one network variant.
  const paxg = Math.max(0, holding.grams - gramsOf(tokenTotalAtoms(tok), tok))
  const afterGrams = Math.max(0, holding.grams - grams)
  const choose = (p: BalanceFraction) => {
    setResumeAtoms(null)
    setPart(p)
    setText('')
  }
  const type = (v: string) => {
    setResumeAtoms(null)
    setPart(null)
    setText(v)
  }
  const toggleMode = () => {
    setDollarsMode(!dollarsMode)
    type('')
  }
  const approx = atoms > 0
    ? dollarsMode
      ? tvar('about {{ weight }}', { weight: weightText(grams, unit, tok) })
      : rate > 0 ? tvar('about {{ usd }}', { usd: formatUsdApprox(saleUsd, 'nearest') }) : ''
    : ''
  // A quick amount shows its weight in the field.
  const shown = part || resumeAtoms !== null ? (dollarsMode ? (saleUsd > 0 ? saleUsd.toFixed(2) : '') : plainWeight(grams, unit, 'floor')) : text
  // The sellable amount says something the holding line does not only when
  // part of the holding cannot be sold: PAX Gold, or tokens not yet spendable.
  // A note under it names each reason that applies.
  const notReady = balance < tokenTotalAtoms(tok)
  const unsellable = paxg > 0 || notReady
  const canSell = !unsellable
    ? ''
    : rate > 0
      ? tvar('You can sell {{ weight }} · {{ usd }}', { weight: weightText(sellable, unit, tok), usd: formatUsd(sellable / tok.content.gramsPerToken * rate, 'floor') })
      : tvar('You can sell {{ weight }}', { weight: weightText(sellable, unit, tok) })
  const paxgNote = paxg > 0 ? tvar("The other {{ weight }} is PAX Gold, which can't be sold here yet.", { weight: formatWeight(paxg, unit, 'floor') }) : ''
  const notReadyNote = notReady ? t("The rest isn't ready to sell yet.") : ''
  const overLine = over ? t("That's more than you have to sell.") : ''
  const afterLine = atoms > 0 && !over
    ? {
        weight: formatHeldWeight(afterGrams, unit, holding.stepGrams),
        usd: rate > 0 && holding.unpriced.length === 0 ? formatUsd(Math.max(0, holding.usd - saleUsd), 'floor') : ''
      }
    : null
  const retry = f.formStatus === 'retry' && atoms > 0 && !over ? refusalText(f.previewErr) : ''
  const canContinue = atoms > 0 && !over

  // Step 2.
  const opts = paidInOptions(f.assets ?? [], tok.assetID)
  const others = opts.other.filter(activatable)
  const gateVariant = f.buyAsset ? trustVariant(f.buyAsset.assetID) : null
  const chosen = opts.ready.find(a => a.assetID === f.buyID)
  const amountLine = saleUsd > 0
    ? tvar('{{ weight }} of gold, about {{ usd }}', { weight: weightText(grams, unit, tok), usd: formatUsdApprox(saleUsd, 'nearest') })
    : tvar('{{ weight }} of gold', { weight: weightText(grams, unit, tok) })
  const toCheck = () => setStep(gateVariant ? 'trust' : 'check')

  // Step 3.
  const p = f.preview
  const getUI = f.buyAsset ? unitInfoFor(f.buyAsset) : undefined
  const outConv = p && f.buyAsset ? p.atomsOut / Math.pow(10, f.buyAsset.atomDecimals) : 0
  const getRate = f.buyAsset ? usdRate(f.buyAsset) : 0
  const networkUsd = f.depositFee !== null ? feeUSD(tok.assetID, f.depositFee) : 0
  const share = p ? feeShare(saleUsd, outConv * getRate, networkUsd) : 0
  const feeCoin = app.user?.assets[tok.networkID]?.unitInfo.conventional.unit ?? ''
  const weight = weightText(grams, unit, tok)
  const check: SellCheck = {
    sell: tvar('{{ weight }} of gold', { weight }),
    token: tokenLine(atoms, tok),
    least: p && f.buyID !== null ? tradeAmount(p.minAtomsOut, f.buyID, getTicker, 'floor', getUI) : null,
    likely: p && f.buyID !== null && p.atomsOut > p.minAtomsOut ? likelyAmount(p.atomsOut, f.buyID, getTicker, outConv, getUI) : null,
    price: p && grams > 0 ? tvar('{{ price }} {{ ticker }} per {{ unit }}', { price: Doc.formatFourSigFigs(outConv / grams * unit.grams), ticker: getTicker, unit: perUnit(unit) }) : DASH,
    time: p ? aboutTime(p.timeEstimate) : DASH,
    networkFee: f.depositFee !== null && networkUsd > 0
      ? tvar('about {{ usd }}, paid in {{ ticker }}', { usd: formatUsd(networkUsd, 'ceil'), ticker: feeCoin })
      : networkFeeText(f),
    serviceFee: f.feeBps,
    after: formatHeldWeight(afterGrams, unit, holding.stepGrams),
    share: share > FEE_SHARE_SHOWN && f.formStatus === 'ready' ? tvar('Fees and pricing take about {{ pct }} of this sale.', { pct: formatPercent(share * 100) }) : '',
    confirm: tvar('Sell {{ weight }} of gold', { weight }),
    slide: tvar('Slide to sell {{ weight }}', { weight }),
    figure: p ? `${f.sellAtoms}:${p.minAtomsOut}` : ''
  }

  return {
    unit, step, setStep, dollarsMode, part, atoms, grams, over, rate, f, swap, heldBefore: before.current, confirm,
    noFeeCoin, choose, type, toggleMode, approx, shown, holdLine: holdLine(holding, unit), canSell, paxgNote, notReadyNote, overLine,
    afterLine, retry, canContinue,
    opts, others, gateVariant, chosen, amountLine, saleUsd, toCheck, resumeWith, check, gate: catalogGate(f, tok)
  }
}
