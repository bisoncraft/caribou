// The details of one lending operation, opened from its Activity row or a
// notice on the Earn page. The view is read-only: it never calls execute or
// settle and never touches the open transfer (transfer.ts). It reads the
// operation from lending.ops by ID, so it follows the operation as it moves.

import { useEffect, useState } from 'react'
import t, { tvar } from './intl'
import app from './application'
import Doc from './doc'
import { postJSON } from './http'
import { cashUsd, formatCash } from './cash'
import { explorerTxURL } from './coinexplorers'
import { WalletTransaction } from './registry'
import { LendingOp, OpSupply, OpSweep, OpWithdraw, conventional, lending } from './lending'
import { marketTicker, opCoins, opOutcome, opView, outcomeTitle } from './lendingFeed'
import { Stage, costText, groupOf, marketFigure, networkOf, supplyProgress } from './addMoney'
import { NEAR_ID, RESULT_RETRY_MS, WithdrawResult, YOCTO_DECIMALS, accountProgress, nearText } from './takeOut'
import { fetchWalletTx } from './swap'
import { CLOCK_MS } from './earnPage'
import { FOLLOW_MS } from './transfer'
import { useForceUpdate } from './hooks'

// DetailLine is a figure: its label, the value, and lines under the value,
// such as its dollars or its network.
export interface DetailLine {
  label: string
  value: string
  notes: string[]
}

// DetailCost is what an operation cost: the parts known, and the total, ''
// unless every part is known with its dollars. Nothing is estimated: a part
// whose figure isn't recorded is left out, and the total with it.
export interface DetailCost {
  total: string
  parts: DetailLine[]
}

// DetailTx is a recorded transaction ID, or the swap's deposit address
// (address set), with a block-explorer link where one is known.
export interface DetailTx {
  label: string
  id: string
  url: string | null
  address?: boolean
}

export interface OpDetail {
  // title is the one the transfer dialogs give the operation while it is
  // under way, and its row's, past tense, once it has ended.
  title: string
  stages: Stage[]
  notice: { kind: 'ok' | 'warn' | 'info', title: string, text: string, detail?: string } | null
  figures: DetailLine[]
  // cost is null when no part of it is known.
  cost: DetailCost | null
  // started and finished are the date and time to the second, finished ''
  // while the operation is under way or when its end isn't recorded.
  started: string
  finished: string
  txs: DetailTx[]
  canDismiss: boolean
}

// stamp formats a time as a date and a time to the second, in the user's
// language and time zone, or '' when it isn't a time.
export function stamp (ms: number): string {
  if (!Number.isFinite(ms)) return ''
  return new Date(ms).toLocaleString(app.lang || undefined, { dateStyle: 'medium', timeStyle: 'medium' })
}

// walletFigure is the wallet-side amount (walletAtoms), formatted as the
// market amounts beside it, with its dollars, or null without one.
function walletFigure (op: LendingOp): { coins: string, usd: string, value: number } | null {
  const c = opCoins(op)
  if (!c || op.walletAtoms === undefined) return null
  const rate = app.tickerRate(c.rateTicker) ?? 0
  return {
    coins: `${formatCash(c.value, c.precision)} ${c.ticker}`,
    usd: rate > 0 ? cashUsd(c.value * rate) : '',
    value: c.value
  }
}

// marketLine is a line for an amount of the market token above zero, or
// null.
function marketLine (op: LendingOp, label: string, amount: string | undefined, notes: string[] = []): DetailLine | null {
  const f = marketFigure(op, amount)
  if (!f || !(f.value > 0)) return null
  return { label, value: f.coins, notes: [f.usd, ...notes].filter(Boolean) }
}

// sameCoin reports whether the wallet asset is the market's coin, as USDC
// on another network: then the swap's cost is the difference in coins.
function sameCoin (op: LendingOp): boolean {
  const m = marketTicker(op)
  return m !== '' && groupOf(op.walletAssetID) === m
}

// Part is a part of the cost: its line, its dollars, or null when the line
// shows coins without a price; a part not known at all is { line: null }.
interface Part {
  line: DetailLine | null
  usd: number | null
}

// swapPart is the swap's cost from the record: with the same coin on both
// sides, what went in less what came out, at the coin's price. Between two
// coins the record holds no proven dollar figures, so the part isn't known.
function swapPart (op: LendingOp, inCoins: number | null, outCoins: number | null): Part {
  if (!sameCoin(op) || inCoins === null || outCoins === null || op.tokenDecimals === undefined) return { line: null, usd: null }
  // Both sides are exact at the token's decimals: so is the difference,
  // which floating point would leave a hair over and costText round up.
  const scale = 10 ** op.tokenDecimals
  const coins = Math.round((inCoins - outCoins) * scale) / scale
  const ticker = marketTicker(op)
  const rate = app.tickerRate(ticker) ?? 0
  const usd = rate > 0 ? coins * rate : null
  const value = usd !== null ? costText(usd) : `${formatCash(coins, op.tokenDecimals)} ${ticker}`
  return { line: { label: t('The swap'), value, notes: [] }, usd }
}

// marketPart is a part paid in the market token.
function marketPart (op: LendingOp, label: string, amount: string | undefined): Part {
  const f = marketFigure(op, amount)
  if (!f) return { line: null, usd: null }
  const rate = app.tickerRate(marketTicker(op)) ?? 0
  const usd = rate > 0 ? f.value * rate : null
  return { line: { label, value: usd !== null ? costText(usd) : f.coins, notes: [] }, usd }
}

// networkPart is the deposit's network fee, from the wallet's own record of
// the deposit, paid in the network's own coin.
function networkPart (op: LendingOp, tx: WalletTransaction | null | undefined): Part {
  const a = app.user?.assets[op.walletAssetID]
  if (!tx || !a) return { line: null, usd: null }
  const feeID = a.token ? a.token.networkID : a.id
  const fa = app.user?.assets[feeID]
  if (!fa) return { line: null, usd: null }
  const ui = fa.unitInfo
  const coins = `${Doc.formatCoinValue(tx.fees, ui)} ${ui.conventional.unit}`
  const rate = app.idRate(feeID) ?? 0
  const usd = rate > 0 ? tx.fees / ui.conventional.conversionFactor * rate : null
  return { line: { label: t('Network fee'), value: usd !== null ? `${coins} · ${costText(usd)}` : coins, notes: [] }, usd }
}

// nearPart is RHEA's fee for a sweep, paid in NEAR from the lending account.
function nearPart (op: LendingOp): Part {
  const v = conventional(op.fees, YOCTO_DECIMALS)
  if (v === null) return { line: null, usd: null }
  const rate = app.tickerRate('NEAR') ?? 0
  return { line: { label: t("RHEA's fee"), value: nearText(op.fees), notes: [] }, usd: rate > 0 ? v * rate : null }
}

// costOf gathers the parts: null when none is known; the total only when
// every part is known in dollars.
function costOf (parts: Part[]): DetailCost | null {
  const known = parts.filter(p => p.line !== null)
  if (known.length === 0) return null
  const all = known.length === parts.length && known.every(p => p.usd !== null)
  const sum = known.reduce((s, p) => s + (p.usd ?? 0), 0)
  return { total: all ? costText(sum) : '', parts: known.map(p => p.line as DetailLine) }
}

function supplyFigures (op: LendingOp, depositTx: WalletTransaction | null | undefined): { figures: DetailLine[], cost: DetailCost | null } {
  const figures: DetailLine[] = []
  const net = networkOf(op)
  // What went in is claimed only once the deposit is recorded as sent.
  const put = op.leg?.depositTxID ? walletFigure(op) : null
  if (put) {
    figures.push({
      label: t('You put in'),
      value: put.coins,
      notes: [put.usd, net ? tvar('From {{ network }}', { network: net }) : ''].filter(Boolean)
    })
  }
  const lent = marketLine(op, t('Lent'), op.supplied)
  if (lent) figures.push(lent)
  const stranded = marketLine(op, t("Didn't start earning"), op.stranded)
  if (stranded) figures.push(stranded)
  const delivered = op.tokenDecimals === undefined ? null : conventional(op.delivered, op.tokenDecimals)
  const parts: Part[] = [swapPart(op, put ? put.value : null, delivered)]
  // The opening cost is what the account manager took, as the receipts
  // show (fees), never the figure previewed.
  if (op.creation) parts.push(marketPart(op, t('Opening your lending account, one time'), op.fees))
  if (op.leg?.depositTxID) parts.push(networkPart(op, depositTx))
  return { figures, cost: costOf(parts) }
}

// sweptOut is what a sweep's exec took out of the lending account, in the
// market token's base units, as its final receipts show it: what left less
// what came back in the same exec. Null before the exec is attributed, or
// when nothing stayed out.
function sweptOut (op: LendingOp): string | null {
  const m = op.execMovement
  if (!m || !/^\d+$/.test(m.out) || !/^\d+$/.test(m.returned)) return null
  const net = BigInt(m.out) - BigInt(m.returned)
  return net > BigInt(0) ? net.toString() : null
}

function accountFigures (op: LendingOp, result: WithdrawResult | null): { figures: DetailLine[], cost: DetailCost | null } {
  const figures: DetailLine[] = []
  const intoPool = op.direction === 'intoPool'
  if (intoPool) {
    // Money that wasn't earning, lent: only an ended sweep claims it lent.
    if (op.outcome === 'done') {
      const lent = marketLine(op, t('Lent'), op.amount)
      if (lent) figures.push(lent)
    }
    return { figures, cost: costOf([nearPart(op)]) }
  }
  if (op.kind === OpWithdraw) {
    // The pool's own figures, read once the withdrawal ended. RHEA's fee is
    // a part of the cost instead, and what is still earning is the latest
    // reading of the account, which later operations change, not a fact of
    // this one: neither is a line here.
    if (result?.known) {
      const released = marketLine(op, t('The pool released'), result.released)
      if (released) figures.push(released)
      const drawn = marketLine(op, t("Covered by money that wasn't earning"), result.drawnFromUnlent)
      if (drawn) figures.push(drawn)
    }
  } else {
    const out = sweptOut(op)
    const line = out !== null
      ? marketLine(op, t('Taken out of Earn'), out)
      : op.state === 'NOT_EXECUTED' ? null : marketLine(op, t('Asked to take out'), op.amount)
    if (line) figures.push(line)
  }
  const paid = walletFigure(op)
  const net = networkOf(op)
  if (paid) {
    figures.push({
      label: t('Paid to your wallet'),
      value: paid.coins,
      notes: [paid.usd, net ? tvar('To {{ network }}', { network: net }) : '', opView(op).interest].filter(Boolean)
    })
  }
  const amount = op.tokenDecimals === undefined ? null : conventional(op.amount, op.tokenDecimals)
  const fee = op.kind === OpSweep ? nearPart(op) : marketPart(op, t("RHEA's fee"), op.fees)
  return { figures, cost: costOf([fee, swapPart(op, amount, paid ? paid.value : null)]) }
}

// opTxs lists the operation's recorded transactions: the deposit from the
// wallet, the payout to it, any refund, the pool request on NEAR, and the
// swap's deposit address, which has no link, as in the swap's own details.
export function opTxs (op: LendingOp): DetailTx[] {
  const out: DetailTx[] = []
  const leg = op.leg
  const tx = (label: string, id: string, assetID: number) => out.push({ label, id, url: explorerTxURL(assetID, id) })
  if (op.kind === OpSupply) {
    if (leg?.depositTxID) tx(t('Sent from your wallet'), leg.depositTxID, op.walletAssetID)
    for (const id of leg?.refundTxIDs ?? []) tx(t('Sent back to your wallet'), id, op.walletAssetID)
  } else {
    for (const id of leg?.destTxIDs ?? []) tx(t('Paid to your wallet'), id, op.walletAssetID)
    // A payout's refund goes back to the lending account, on NEAR.
    for (const id of leg?.refundTxIDs ?? []) tx(t('Sent back to your lending account'), id, NEAR_ID)
  }
  if (op.relayer?.txHash) tx(t('The pool request, on NEAR'), op.relayer.txHash, NEAR_ID)
  if (leg?.depositAddress) out.push({ label: t('Swap deposit address'), id: leg.depositAddress, url: null, address: true })
  return out
}

// opDetail works out the view. depositTx is the wallet's record of a
// supply's deposit: undefined while it is read, null without one. result
// is a withdrawal's figures from the pool, or null.
export function opDetail (op: LendingOp, now: number, depositTx: WalletTransaction | null | undefined, result: WithdrawResult | null): OpDetail {
  let title: string
  let end: string | null
  let stages: Stage[]
  let notice: OpDetail['notice']
  let fig: { figures: DetailLine[], cost: DetailCost | null }
  if (op.kind === OpSupply) {
    const p = supplyProgress(op, now)
    title = p.title
    end = p.end
    stages = p.stages
    notice = p.notice
    fig = supplyFigures(op, depositTx)
  } else {
    const p = accountProgress(op, now, result)
    title = p.title
    end = p.end
    stages = p.stages
    notice = p.notice
    fig = accountFigures(op, result)
  }
  const ended = (op.outcome ?? 'active') !== 'active'
  if (ended) {
    // The details can be opened long after an operation ended, so their
    // title is the row's, in the past tense: lending for a supply and for
    // money lent from the account, taking out for money sent to the wallet.
    // The dialog's own end title, past tense too, heads the notice where it
    // says more than that.
    const head = end === 'done' ? '' : title
    title = outcomeTitle(opOutcome(op), op.kind === OpSupply || op.direction === 'intoPool')
    if (notice && !notice.title && head && head !== title) notice = { ...notice, title: head }
    // A request not carried out: the dialog says the balances are being
    // read again, which holds only while it is open.
    if (notice && end === 'notExecuted') notice = { ...notice, text: '' }
  }
  return {
    title,
    stages,
    notice,
    figures: fig.figures,
    cost: fig.cost,
    started: stamp(Date.parse(op.createdAt)),
    finished: ended && op.endedAt ? stamp(Date.parse(op.endedAt)) : '',
    txs: opTxs(op),
    canDismiss: op.canDismiss === true
  }
}

// openedOp is the operation with the ID, null while the operations haven't
// been read, or undefined when they have and it isn't among them. It is
// looked up by its ID alone: the Earn page's notices also open a sweep into
// the pool, which isn't wallet activity, and a supply that fails before any
// money left the wallet leaves the activity lists but keeps its ending
// here.
export function openedOp (id: string): LendingOp | null | undefined {
  if (lending.ops === null) return null
  return lending.ops.find(op => op.id === id)
}

// useOpDetail follows an operation for its details view. The operations are
// read again now and then while it is under way, and the view's clock ticks
// every CLOCK_MS. gone is called once the operations are read and the
// operation's ID isn't among them.
export function useOpDetail (opID: string, gone: () => void): { op: LendingOp | null, detail: OpDetail | null } {
  const redraw = useForceUpdate()
  const [now, setNow] = useState(Date.now)
  const [depositTx, setDepositTx] = useState<WalletTransaction | null | undefined>(undefined)
  const [result, setResult] = useState<WithdrawResult | null>(null)
  const [reads, setReads] = useState(0)
  useEffect(() => {
    lending.loadOps()
    const k = lending.subscribe(redraw)
    const id = setInterval(() => setNow(Date.now()), CLOCK_MS)
    return () => {
      lending.unsubscribe(k)
      clearInterval(id)
    }
  }, [redraw])
  const found = openedOp(opID)
  const op = found ?? null
  const active = (op?.outcome ?? 'active') === 'active'
  useEffect(() => {
    if (found === undefined) gone()
  }, [found === undefined])
  useEffect(() => {
    if (!op || !active) return
    const id = setInterval(() => lending.reloadOps(), FOLLOW_MS)
    return () => clearInterval(id)
  }, [op !== null, active])
  // The deposit's network fee is read from the wallet's record of it.
  const depositID = op?.kind === OpSupply ? op.leg?.depositTxID ?? '' : ''
  useEffect(() => {
    if (!depositID || !op) return
    let live = true
    setDepositTx(undefined)
    fetchWalletTx(op.walletAssetID, depositID).then(tx => { if (live) setDepositTx(tx) }, () => { if (live) setDepositTx(null) })
    return () => { live = false }
  }, [depositID])
  // A withdrawal's figures from the pool, as its dialog reads them: once it
  // ended, and again until they are known. A request not carried out, or
  // one dismissed, has none.
  const wantResult = Boolean(op && op.kind === OpWithdraw && !active && op.state !== 'NOT_EXECUTED' && op.outcome !== 'dismissed')
  const known = result?.known === true
  useEffect(() => {
    if (!wantResult || known || !op) return
    let live = true
    const to = setTimeout(() => {
      postJSON('/api/rhea/withdraw/result', { id: op.id }).then(r => {
        if (!live) return
        if (r?.ok && r.result) setResult(r.result as WithdrawResult)
        setReads(n => n + 1)
      })
    }, reads === 0 ? 0 : RESULT_RETRY_MS)
    return () => { live = false; clearTimeout(to) }
  }, [wantResult, known, reads])
  return { op, detail: op ? opDetail(op, now, depositTx, result) : null }
}
