// Lending operations in the activity lists: what each one reads as, and
// which wallet transactions and reconstructed swaps belong to it, so that
// none of them is listed a second time. Only a listed operation claims
// anything. A transaction belongs to an operation when it is of the
// operation's exact wallet asset and plays a role in it: a supply's deposit,
// by the deposit's ID or, while there is none, by paying the deposit
// address, and the refund of a supply or the payout of a withdrawal or sweep,
// by their IDs. A swap belongs to it when it has the operation's deposit
// address and pays from (a supply) or to (a withdrawal or sweep) the
// operation's wallet asset. IDs and addresses are compared exactly, and
// without regard to case only when both are 0x-prefixed hex.

import t, { tvar } from './intl'
import app from './application'
import Doc from './doc'
import { cashUsd } from './cash'
import { IntentsSwap } from './intents'
import { WalletTransaction } from './registry'
import { LendingOp, OpSupply, OpSweep, OpWithdraw, conventional, lending } from './lending'
import { returnedText } from './refunds'
import { previewSymbol } from './transfer'

// OpOutcome is how an operation reads, from the outcome the server serves
// (wallet/db/rhea.go, RheaOp.DisplayOutcome): under way, done, partly done
// (a supply of which only some started earning), failed, or unknown. An
// operation stranded in the lending account reads as failed. One dismissed
// before its outcome was known reads as unknown: it may or may not have gone
// through.
export type OpOutcome = 'active' | 'done' | 'partial' | 'failed' | 'unknown'

// feedOps lists the operations the activity lists can show: supplies,
// withdrawals, and sweeps that pay out to a wallet. A sweep into the pool is
// a move inside the lending account, not wallet activity.
export function feedOps (ops: LendingOp[] | null | undefined): LendingOp[] {
  return (ops ?? []).filter(o => o.kind === OpSupply || o.kind === OpWithdraw || (o.kind === OpSweep && Boolean(o.leg)))
}

// listedOps lists the operations the activity lists show.
export function listedOps (ops: LendingOp[] | null | undefined): LendingOp[] {
  return feedOps(ops).filter(opShown)
}

export function opOutcome (op: LendingOp): OpOutcome {
  switch (op.outcome) {
    case 'done':
    case 'partial':
      return op.outcome
    case undefined:
    case 'active':
      return 'active'
    case 'dismissed':
    case 'unconfirmed':
      return 'unknown'
  }
  return 'failed'
}

// opTime is an operation's time in seconds, as feed entries are ordered.
export function opTime (op: LendingOp): number {
  return Math.floor((Date.parse(op.createdAt) || 0) / 1000)
}

const isHex = (s: string) => /^0x/i.test(s)

// sameID compares transaction IDs or addresses: exactly, or without regard
// to case when both are 0x-prefixed hex.
export function sameID (a: string | undefined, b: string | undefined): boolean {
  if (!a || !b) return false
  return isHex(a) && isHex(b) ? a.toLowerCase() === b.toLowerCase() : a === b
}

// opClaimsTx reports whether a wallet transaction of the exact asset assetID
// is a leg of the operation.
export function opClaimsTx (op: LendingOp, tx: WalletTransaction, assetID: number): boolean {
  const leg = op.leg
  if (!leg || assetID !== op.walletAssetID || !tx.id) return false
  if (op.kind === OpSupply) {
    if (leg.depositTxID ? sameID(leg.depositTxID, tx.id) : sameID(tx.recipient, leg.depositAddress)) return true
    return (leg.refundTxIDs ?? []).some(x => sameID(x, tx.id))
  }
  return (leg.destTxIDs ?? []).some(x => sameID(x, tx.id))
}

// claimingOp is the listed operation a transaction belongs to, if any.
export function claimingOp (ops: LendingOp[] | null | undefined, tx: WalletTransaction, assetID: number): LendingOp | undefined {
  return listedOps(ops).find(op => opClaimsTx(op, tx, assetID))
}

// opClaimsSwap reports whether a reconstructed swap is the leg of a listed
// operation.
export function opClaimsSwap (ops: LendingOp[] | null | undefined, s: IntentsSwap): boolean {
  return listedOps(ops).some(op => {
    if (!sameID(op.leg?.depositAddress, s.depositAddress)) return false
    return (op.kind === OpSupply ? s.originAssetID : s.destAssetID) === op.walletAssetID
  })
}

// opTicker is the fiat ticker of an operation's market, from the summary
// held or the last known one, or ''.
export function opTicker (op: LendingOp): string {
  const markets = lending.pair?.lending?.markets ?? lending.known?.markets ?? []
  return markets.find(m => m.tokenID === op.tokenID)?.fiatTicker ?? ''
}

// marketTicker is the market coin of an operation, found by its token ID in
// the rates, the pools, the markets known or the previews seen, or '' when
// none of them has it.
export function marketTicker (op: LendingOp): string {
  const id = op.tokenID
  if (!id) return ''
  return lending.rates?.find(r => r.tokenID === id)?.symbol ??
    lending.pools?.markets.find(m => m.tokenID === id)?.symbol ??
    (opTicker(op) || previewSymbol(id))
}

// OpCoins is an operation's amount as a quantity of a coin: the wallet
// asset's, or the market's coin until a payout is delivered.
export interface OpCoins {
  value: number
  precision: number
  ticker: string
  // rateTicker is the ticker the amount is priced at.
  rateTicker: string
}

// OpView is an operation as a row reads: a title, the network and date, the
// amount with its dollar value, and the interest a withdrawal took out.
export interface OpView {
  title: string
  sub: string
  amount: string
  usd: string
  interest: string
  incoming: boolean
  outcome: OpOutcome
  // ticker is the wallet asset's, for the row's logo.
  ticker: string
  // atoms is the amount in the wallet asset's atoms as served, or null.
  atoms: number | null
  coins: OpCoins | null
  // note says where the records show some of the money was sent, whenever
  // the server stamps it (returnedTo), active or dismissed; '' otherwise.
  // The row keeps it after the checks stop, when the notice is gone.
  note: string
}

// atomsOf parses an amount in base units, or null without one. Amounts
// beyond the exact range of a number are refused, never rounded.
function atomsOf (s: string | undefined): number | null {
  if (s === undefined || !/^\d+$/.test(s)) return null
  const n = Number(s)
  return Number.isSafeInteger(n) ? n : null
}

// opCoins is the amount an operation moved: what a supply sent, or what a
// payout delivered, in the wallet asset (served in its atoms); until a
// payout is delivered, the market amount in the market's coin. null when
// the scale isn't known: an operation stored without its decimals shows no
// amount.
export function opCoins (op: LendingOp): OpCoins | null {
  const a = app.user?.assets[op.walletAssetID]
  const atoms = atomsOf(op.walletAtoms)
  if (atoms !== null && a) {
    const ticker = a.unitInfo.conventional.unit
    const cf = a.unitInfo.conventional.conversionFactor
    return { value: atoms / cf, precision: Math.round(Math.log10(cf)), ticker, rateTicker: a.tickerGroup || ticker }
  }
  if (op.kind === OpSupply || op.tokenDecimals === undefined) return null
  const ticker = opTicker(op)
  const v = conventional(op.amount, op.tokenDecimals)
  if (v === null || !ticker) return null
  return { value: v, precision: op.tokenDecimals, ticker, rateTicker: ticker }
}

// opInterest is the interest a withdrawal took out, in whole coins of its
// market, or null when its split isn't recorded or its scale isn't known.
function opInterest (op: LendingOp): number | null {
  if (op.tokenDecimals === undefined) return null
  return conventional(op.interestToken, op.tokenDecimals)
}

function shortDay (ms: number): string {
  return new Date(ms).toLocaleDateString(app.lang || undefined, { month: 'short', day: 'numeric' })
}

// outcomeTitle is how a row titles an operation by its outcome, worded as
// lending (lend) or as taking out. Ended, it is past tense.
export function outcomeTitle (outcome: OpOutcome, lend: boolean): string {
  if (outcome === 'failed') return lend ? t("Lending didn't go through") : t("Taking out didn't go through")
  if (outcome === 'unknown') return lend ? t("Lending couldn't be confirmed") : t("Taking out couldn't be confirmed")
  if (lend) return outcome === 'active' ? t('Putting money to work') : outcome === 'partial' ? t('Some of it started earning') : t('Started earning')
  return outcome === 'active' ? t('Taking out') : t('Took out')
}

export function opView (op: LendingOp): OpView {
  const outcome = opOutcome(op)
  const supply = op.kind === OpSupply
  const a = app.user?.assets[op.walletAssetID]
  const net = a ? app.user?.assets[a.token?.networkID ?? a.id]?.name ?? '' : ''
  // An active supply the records show was sent back in part isn't on its
  // way to the pool: it is being checked on, and says when it started.
  const checking = supply && outcome === 'active' && !!op.returnedTo
  const title = checking ? t('Checking on this transfer') : outcomeTitle(outcome, supply)
  const where = net ? (supply ? tvar('From {{ network }}', { network: net }) : tvar('To {{ network }}', { network: net })) : ''
  const when = outcome === 'active' && !checking ? t('On its way') : shortDay(Date.parse(op.createdAt))
  // Neither a failed operation nor one whose outcome isn't known claims an
  // amount moved.
  const coins = outcome === 'failed' || outcome === 'unknown' ? null : opCoins(op)
  const atoms = coins && a ? atomsOf(op.walletAtoms) : null
  let amount = ''
  let usd = ''
  if (coins) {
    const sign = supply ? '' : '+'
    // Formatted as the activity list formats the transactions beside it.
    const shown = atoms !== null && a ? Doc.formatCoinValue(atoms, a.unitInfo) : Doc.formatConventionalValue(coins.value, coins.precision)
    amount = `${sign}${shown} ${coins.ticker}`
    const rate = app.tickerRate(coins.rateTicker) ?? 0
    // No dollar figure of a lending operation shows fractions of a cent.
    if (rate > 0) usd = cashUsd(coins.value * rate)
  }
  // The interest is part of what left the pool, before the fees taken from
  // it, so the payout can be smaller than it. A sweep's payout has none.
  let interest = ''
  if (op.kind === OpWithdraw && outcome === 'done') {
    const i = opInterest(op)
    const mt = opTicker(op)
    const rate = mt ? app.tickerRate(mt) ?? 0 : 0
    if (i !== null && i > 0 && rate > 0) {
      interest = tvar('{{ usd }} interest, before fees', { usd: cashUsd(i * rate) })
    }
  }
  return {
    title,
    sub: [where, when].filter(Boolean).join(' · '),
    amount,
    usd,
    interest,
    incoming: !supply && outcome !== 'failed' && outcome !== 'unknown',
    outcome,
    ticker: a?.unitInfo.conventional.unit ?? opTicker(op),
    atoms,
    coins,
    note: op.returnedTo ? returnedText(op, marketTicker(op)) : ''
  }
}

// opShown reports whether an operation is listed: not one that failed before
// any money left the wallet.
export function opShown (op: LendingOp): boolean {
  return !(op.kind === OpSupply && opOutcome(op) === 'failed' && !op.leg?.depositTxID)
}

// opMatchesQuery reports whether a transaction-ID search hits the operation's
// deposit address or one of its transactions.
export function opMatchesQuery (op: LendingOp, q: string): boolean {
  const leg = op.leg
  if (!leg) return false
  return [leg.depositAddress, leg.depositTxID ?? '', ...(leg.destTxIDs ?? []), ...(leg.refundTxIDs ?? [])].some(id => id.toLowerCase().includes(q))
}

// opTouches reports whether an operation touches the assets a view selects:
// its wallet asset, or any asset of its market's ticker group.
export function opTouches (op: LendingOp, selected: (assetID: number) => boolean): boolean {
  if (selected(op.walletAssetID)) return true
  const ta = app.tickerMap?.[opTicker(op)]
  return Boolean(ta?.variants.some(v => selected(v.assetID)))
}

// lendingItem marks a transaction of an asset history with the lending
// operation it is a leg of, if any, in place of the reconstructed swap that
// the operation's leg would otherwise relate it to.
export function lendingItem<T extends { tx: WalletTransaction, variant: { assetID: number }, swapRelation?: unknown }> (item: T, ops: LendingOp[] | null): T & { lendingOp?: LendingOp } {
  const op = claimingOp(ops, item.tx, item.variant.assetID)
  return op ? { ...item, swapRelation: undefined, lendingOp: op } : item
}

// lendingTitle is a history row's title: the operation's when the transaction is
// a leg of one.
export function lendingTitle (op: LendingOp | undefined): string | null {
  return op ? opView(op).title : null
}
