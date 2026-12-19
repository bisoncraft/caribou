// Money that arrived in the lending account without being lent: "Lend it"
// and "Send it to your wallet", as figures, wording and state, with no
// layout. Both move the whole amount (a sweep), with the check step only;
// sending asks for the coin and network first. The fee is paid in NEAR from
// the lending account and shown apart from the amount; sending adds the
// swap's cost. The previews, approval, execute and settle are the shared
// transfer code's (transfer.ts).

import { useEffect, useState } from 'react'
import t, { tvar } from './intl'
import app from './application'
import { OpSweep, conventional, currentRate, exactCoins, lending } from './lending'
import { formatRate } from './cashView'
import { lendsToken } from './cash'
import { CoinFigure, costText, groupOf, recordedSupply, steadyLine, swapCost, timeText, usdOf } from './addMoney'
import {
  Destination, accountProblem, accountRefusal, defaultDestination, destinations, figureText, marketDecimals, marketOf, marketPrice, nearText, payableAssets, payoutExact, payoutGet, payoutNetwork, usablePayout,
  tokenFigure
} from './takeOut'
import { INTO_POOL, NO_FIT, TO_WALLET, TransferPreview, TransferSpec, goneText, opDirection, openTransfer, slideKey, useTransfer } from './transfer'

// SweepPreview is a sweep preview (wallet/core RheaSweepPreview). Token
// amounts are in the market token's base units, NEAR in yoctoNEAR.
export interface SweepPreview extends TransferPreview {
  symbol: string
  decimals: number
  toSupply: boolean
  // destAssetID is the wallet asset paid, or null for a sweep into
  // supply. Bitcoin's is 0: it is compared, never tested.
  destAssetID: number | null
  balance: string
  amount: string
  fee: string
  feeInToken: string
  nearAvailable: string
  feeUSD?: string
  amountInUSD?: string
  amountOutUSD?: string
  caribouFee?: { bps: number, amount: string, usd?: string }
  atomsOut?: number
  minAtomsOut?: number
  timeEstimate?: number
}

// SweepInputs are a sweep preview's inputs: the market token, and the
// wallet asset to pay or null to lend it. The amount is always all of it.
export interface SweepInputs {
  tokenID: string
  dest: number | null
}

export type UnlentMode = 'lend' | 'send'

const sweepSpec: TransferSpec<SweepInputs, SweepPreview, unknown> = {
  kind: OpSweep,
  previewPath: '/api/rhea/sweep/preview',
  executePath: '/api/rhea/sweep/execute',
  // The destination is always sent, null to lend.
  request: inp => ({ tokenID: inp.tokenID, destAssetID: inp.dest, amount: '' }),
  key: inp => `${inp.tokenID}:${inp.dest === null ? 'lend' : String(inp.dest)}`,
  matches: (pv, inp) => pv.tokenID === inp.tokenID &&
    (inp.dest === null ? pv.toSupply === true : pv.toSupply === false && pv.destAssetID === inp.dest),
  direction: pv => (pv.toSupply ? INTO_POOL : TO_WALLET),
  dest: pv => (pv.toSupply ? null : pv.destAssetID),
  problem: r => r ?? NO_FIT,
  quantity: pv => pv.amount,
  refusal: accountRefusal
}

// UnlentFigures are the check step's figures.
export interface UnlentFigures {
  amount: CoinFigure | null
  // fee is RHEA's fee in NEAR, with its dollars.
  fee: string
  // rate is the yearly rate lent money earns now, for lending it.
  rate: string
  // get and least are what the swap is expected to pay and the least it
  // must, swapUsd its cost, for sending it.
  get: string
  least: string
  // network is the network it is paid on, '' for a coin that is its own
  // network.
  network: string
  swapUsd: number | null
  // totalUsd is the fee, and for sending the swap's cost, in dollars, or
  // null when a part isn't known.
  totalUsd: number | null
  caribou: string
  time: string
}

// unlentFigures works out the check step's figures. The amount and a swap's
// cost are valued at one price of the market coin; the swap's cost follows
// swapCost.
export function unlentFigures (p: SweepPreview, ticker: string): UnlentFigures {
  const inUSD = usdOf(p.amountInUSD)
  const rate = currentRate(ticker)
  const feeUsd = usdOf(p.feeUSD)
  const coins = conventional(p.amount, p.decimals)
  const price = marketPrice(coins, inUSD, ticker)
  const sameCoin = p.destAssetID !== null && groupOf(p.destAssetID) === ticker
  const outCF = p.destAssetID === null ? undefined : app.user?.assets[p.destAssetID]?.unitInfo.conventional.conversionFactor
  const outCoins = sameCoin && p.atomsOut !== undefined && outCF ? p.atomsOut / outCF : null
  const swapUsd = p.toSupply || coins === null
    ? null
    : swapCost({ inCoins: coins, outCoins, sameCoin, price, inUSD, outUSD: usdOf(p.amountOutUSD) }).usd
  return {
    amount: coins === null ? null : { coins, ticker, precision: p.decimals, usd: price === null ? null : coins * price, exact: exactCoins(p.amount, p.decimals) || undefined },
    fee: nearText(p.fee, feeUsd),
    rate: rate === null ? '' : formatRate(rate),
    get: payoutGet(p.atomsOut, p.minAtomsOut, p.destAssetID),
    least: payoutExact(p.minAtomsOut, p.destAssetID),
    network: payoutNetwork(p.destAssetID),
    swapUsd,
    totalUsd: feeUsd === null ? null : p.toSupply ? feeUsd : swapUsd === null ? null : feeUsd + swapUsd,
    caribou: p.caribouFee ? tvar('{{ bps }}%', { bps: String(p.caribouFee.bps / 100) }) : t('none'),
    time: timeText(p.timeEstimate ?? 0)
  }
}

export interface UseUnlentOptions {
  tokenID: string
  mode: UnlentMode
}

export type UnlentStep = 'where' | 'check' | 'way'

// noPayoutText says that no wallet in the app can receive the money, and
// how to set one up.
export function noPayoutText (): string {
  return t('No wallet in Caribou can receive this money yet. Set up a wallet for a coin such as Bitcoin or USDC in Portfolio, then come back here.')
}

// useUnlent is the dialog for money that isn't earning. A sweep left open
// is shown as what it was, whichever button opened the dialog. Switching
// between lending and sending drops the figures of the other: a late
// answer for it is never shown.
export function useUnlent (opts: UseUnlentOptions) {
  const [adopt] = useState(() => {
    const o = openTransfer()
    return o?.kind === OpSweep ? o : null
  })
  const [tokenID] = useState(() => adopt?.preview.tokenID ?? opts.tokenID)
  // Only cash is lent. A sweep into the pool already open is still shown
  // and settled, whatever its coin.
  const canLend = lendsToken(tokenID)
  const [mode, setMode] = useState<UnlentMode>(() => adopt ? (adopt.direction === INTO_POOL ? 'lend' : 'send') : opts.mode === 'lend' && canLend ? 'lend' : 'send')
  const [localStep, setStep] = useState<UnlentStep>(() => adopt ? 'check' : opts.mode === 'lend' && canLend ? 'check' : 'where')
  const [dest, setDest] = useState<number | null>(adopt ? adopt.dest : null)
  const [payable, setPayable] = useState<Set<number> | null>(null)
  const [payableErr, setPayableErr] = useState(false)
  const [ticked, setTicked] = useState(false)

  const ticker = adopt?.preview.symbol ?? marketOf(tokenID)?.fiatTicker ?? ''
  const decimals = adopt?.preview.decimals ?? marketDecimals(tokenID)
  useEffect(() => {
    let live = true
    payableAssets().then(s => {
      if (!live) return
      if (s === null) setPayableErr(true)
      else setPayable(s)
    })
    return () => { live = false }
  }, [])
  const dests: Destination[] = payable ? destinations(ticker, payable) : []
  // The where step offers defaultDestination first; the check step sends
  // only to the destination picked, which nothing else moves.
  const suggested = dest !== null && dests.some(d => d.assetID === dest) ? dest : defaultDestination(ticker, dests)
  const checking = localStep === 'check' && (mode === 'lend' || dest !== null)

  const inputs: SweepInputs | null = !tokenID || !checking || (mode === 'lend' && !canLend) ? null : { tokenID, dest: mode === 'lend' ? null : dest }
  const x = useTransfer(sweepSpec, { market: ticker, inputs, checking })
  // A lend waits on the lending account while it can't be read. A transfer
  // open is settled without it: the step ends on unread only when not
  // frozen, and an open transfer's figures fill the body meanwhile.
  const unread = mode === 'lend' && !canLend && lending.state() === 'error'
  const step: UnlentStep = x.way ? 'way' : checking ? 'check' : 'where'

  // A destination picked that the catalog no longer lists sends the dialog
  // back to ask.
  const gone = checking && mode === 'send' && !x.frozen && !x.way && payable !== null && !dests.some(d => d.assetID === dest)
  const [moved, setMoved] = useState('')
  useEffect(() => {
    if (!gone) return
    setDest(null)
    setStep('where')
    setMoved(goneText(x.answerNote !== ''))
    x.setNote('')
  }, [gone])
  const pv = x.preview
  const figures = pv ? unlentFigures(pv, ticker) : null
  const problem = x.previewErr === null ? null : accountProblem(x.previewErr, decimals, ticker, mode)
  const needsConsent = mode === 'lend' && !recordedSupply(x.shown)
  const requirePW = app.appSettings.sendRequiresPassword
  // Before a preview, the amount held, as the summary's exact base units.
  const held = marketOf(tokenID)?.unlent
  const amount = figures?.amount ?? (held && held.status !== 'unknown' ? tokenFigure(held.amount, decimals ?? 0, ticker) : null)

  // The button works only for a preview of this coin and of the
  // destination picked, with a usable least amount when sending.
  const readyButTick = !x.frozen && !x.sending && x.fresh && !x.previewErr && Boolean(pv) && !pv!.preparing && (mode !== 'lend' || canLend) &&
    pv!.tokenID === tokenID && (mode === 'lend' ? pv!.toSupply : pv!.destAssetID === dest && usablePayout(pv!.atomsOut, pv!.minAtomsOut)) &&
    figures!.totalUsd !== null && (!requirePW || x.pw !== '')
  // tickFirst is set when the tick is all that keeps the slide off.
  const tickFirst = readyButTick && needsConsent && !ticked
  const canGo = readyButTick && (!needsConsent || ticked)
  const label = (() => {
    if (x.frozen) return t('Sending...')
    const a = figureText(amount)
    // Another transfer the same way from the last day is listed: this one
    // is another.
    const another = x.shown.some(o => o.kind === OpSweep && opDirection(o) === (mode === 'lend' ? INTO_POOL : TO_WALLET))
    if (mode === 'lend') return !a ? t('Lend it') : another ? tvar('Lend another {{ amount }}', { amount: a }) : tvar('Lend {{ amount }}', { amount: a })
    return !a ? t('Send it to your wallet') : another ? tvar('Send another {{ amount }} to your wallet', { amount: a }) : tvar('Send {{ amount }} to your wallet', { amount: a })
  })()
  // slideLabel is the words on the phone's slide, as label is the button's.
  const slideLabel = (() => {
    const a = figureText(amount)
    const another = x.shown.some(o => o.kind === OpSweep && opDirection(o) === (mode === 'lend' ? INTO_POOL : TO_WALLET))
    if (mode === 'lend') return !a ? t('Slide to lend') : another ? tvar('Slide to lend another {{ amount }}', { amount: a }) : tvar('Slide to lend {{ amount }}', { amount: a })
    return !a ? t('Slide to send') : another ? tvar('Slide to send another {{ amount }}', { amount: a }) : tvar('Slide to send {{ amount }}', { amount: a })
  })()
  // slide is the phone slide's key (slideKey): the inputs, the approval's
  // terms, and what the check step shows. JSON keeps a null destination
  // apart from asset 0.
  const slide = slideKey(canGo, OpSweep, mode === 'lend' ? INTO_POOL : TO_WALLET, pv && figures
    ? [
        mode, tokenID, decimals, mode === 'lend' ? null : dest, pv.tokenID, pv.decimals, pv.toSupply, pv.destAssetID, pv.amount, pv.fee,
        pv.atomsOut ?? null, pv.minAtomsOut ?? null, figureText(figures.amount), figures.fee, figures.rate, figures.get, figures.least, figures.network,
        figures.swapUsd === null ? null : costText(figures.swapUsd), figures.totalUsd === null ? null : costText(figures.totalUsd), figures.caribou,
        figures.time, needsConsent, ticked, slideLabel
      ]
    : [], x.shown, steadyLine)

  return {
    tokenID,
    ticker,
    mode,
    canLend,
    step,
    // Where to, for sending
    dests,
    destination: dests.find(d => d.assetID === (checking ? dest : suggested)) ?? null,
    suggested,
    moved,
    loadingDests: payable === null && !payableErr,
    destsFailed: payableErr,
    // noDests is set when the list of coins was read and no wallet in the
    // app can be paid.
    noDests: payable !== null && dests.length === 0,
    // unread is set while a lend waits on a lending account that can't be
    // read: nothing is asked for or offered, and an earlier problem no
    // longer applies. A send needs no summary.
    unread,
    pickDest: (id: number) => { if (!x.frozen) { setDest(id); setMoved(''); setStep('check') } },
    // Back to where clears the note, as Back does in the other series.
    toWhere: () => { if (!x.frozen) { setStep('where'); x.setNote('') } },
    // switchMode offers the other way: its figures are asked for afresh.
    switchMode: () => {
      if (x.frozen) return
      const next: UnlentMode = mode === 'lend' ? 'send' : 'lend'
      if (next === 'lend' && !canLend) return
      x.reset()
      setTicked(false)
      setMode(next)
      setStep(next === 'lend' ? 'check' : 'where')
    },
    // Check
    amount,
    preview: pv,
    figures,
    problem,
    fresh: x.fresh,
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
    canGo,
    tickFirst,
    label,
    slideLabel,
    slideKey: slide,
    refreshed: x.refreshed,
    go: () => { if (canGo) x.execute() },
    now: x.now,
    // On its way
    op: x.op
  }
}

export type Unlent = ReturnType<typeof useUnlent>
