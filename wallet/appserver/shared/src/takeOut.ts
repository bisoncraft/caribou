// Taking money out of the lending pool: the Take out dialog as figures,
// wording and state, with no layout. The desktop dialog renders it. The
// previews, approval, execute and settle are the shared transfer code's
// (transfer.ts); the refusal wording, the payout's stages and its endings
// here serve unlent money sent or lent on as well (unlent.ts).
//
// The amount is what is meant to leave the lent balance, RHEA's fee
// included (a gross amount). "All" asks for the most with every preview;
// what is sent is always the exact amount of the preview on the screen.

import { useEffect, useState } from 'react'
import t, { tvar } from './intl'
import app from './application'
import Doc from './doc'
import { getJSON, postJSON } from './http'
import { CASH_TICKER, LEFTOVER_USD, cashRows, cashUsd, floorCents, formatCash } from './cash'
import {
  ADMIT_GAP, ADMIT_WINDOW, LendingMarket, LendingOp, OpSupply, OpSweep, OpWithdraw, conventional, exactCoins, lending, lentOf, unlentOf
} from './lending'
import {
  CoinFigure, Stage, agoText, coinText, costText, decimalsOf, groupOf, groupedCoins, marketFigure, marketTicker, marketTokenID, networkOf,
  steadyLine, swapCost, timeText, usdOf, usdText, writeLikeText
} from './addMoney'
import { opMoved } from './earnPage'
import { amountText, numberLocales, pointText } from './amount'
import {
  INTO_POOL, LEAST_BY_FEE, LEAST_BY_SWAP, REASON_FEE_CAP, REASON_POOL_FULL, REASON_QUOTE_UNUSABLE, REASON_LEAST_ABOVE_BALANCE, REASON_LEAST_ABOVE_POOL, REASON_NO_ROUTE, REASON_POOL_CLOSED,
  REASON_SUPPLY_ARRIVING, REFUSED_BUSY, REFUSED_FUND_NEAR, REFUSED_NOT_ADMITTED, REFUSED_TOO_SMALL, REFUSED_UNAVAILABLE,
  NO_FIT, RefusalDetails, TO_WALLET, TransferPreview, TransferSpec, capitalized, detailsOf, goneText, opDirection, openTransfer, slideKey, useTransfer
} from './transfer'

export { exactCoins }

// NEAR_ID is NEAR's asset ID, whose wallet units are the smallest amount a
// NEAR wallet sends.
export const NEAR_ID = 397
export const YOCTO_DECIMALS = 24

/*
 * The server's answers
 */

// WithdrawPreview is a withdrawal preview (wallet/core RheaWithdrawPreview).
// Token amounts are in the market token's base units.
export interface WithdrawPreview extends TransferPreview {
  symbol: string
  decimals: number
  destAssetID: number
  amount: string
  maxAmount: string
  gross: string
  maxGross: string
  includesFee?: boolean
  remaining: string
  fee: string
  feeUSD: number
  feeCap: string
  supplied: string
  availableLiquidity: string
  registerMCA: boolean
  atomsOut: number
  minAtomsOut: number
  amountInUSD: string
  amountOutUSD: string
  caribouFee?: { bps: number, amount: string, usd?: string }
  timeEstimate: number
  // lowered is set when the amount asked for was more than can leave now,
  // and the preview is for the most that can; loweredBy says what limited
  // it, LOWERED_BY_BALANCE or LOWERED_BY_POOL.
  lowered?: boolean
  loweredBy?: string
}

// WithdrawResult is what a withdrawal took from the lending account
// (wallet/core RheaWithdrawResult): empty amounts until they are known.
export interface WithdrawResult {
  known: boolean
  released?: string
  fee?: string
  drawnFromUnlent?: string
  remaining?: string
  remainingAt?: string
}

// TakeOutInputs are a withdrawal preview's inputs. amount is the gross
// amount in the market token's base units, or '' for the most.
export interface TakeOutInputs {
  tokenID: string
  destAssetID: number
  amount: string
}

// TakeOutForm is what the user chose, fixed when "Continue" is pressed:
// the market coin with its token and decimals, the destination, and the
// amount typed or "All", a choice of its own. The check step asks for
// previews of these and nothing else.
export interface TakeOutForm {
  market: string
  tokenID: string
  decimals: number
  destAssetID: number
  all: boolean
  amountText: string
}

function formInputs (f: TakeOutForm): TakeOutInputs | null {
  if (f.all) return { tokenID: f.tokenID, destAssetID: f.destAssetID, amount: '' }
  const atoms = atomsText(f.amountText, f.decimals)
  return atoms !== null && /[1-9]/.test(atoms) ? { tokenID: f.tokenID, destAssetID: f.destAssetID, amount: atoms } : null
}

/*
 * Amounts in the market coin
 */

// marketOf is the lending summary's market for a token, or undefined.
export function marketOf (tokenID: string): LendingMarket | undefined {
  return lending.markets().find(m => m.tokenID === tokenID)
}

// heldTokenID is a market coin's token: from the lending summary, which
// holds what is lent, otherwise from the rates or the pool read, or ''.
export function heldTokenID (market: string): string {
  return lending.markets().find(m => m.fiatTicker === market)?.tokenID ?? marketTokenID(market)
}

// marketDecimals is a market token's decimals, from the summary or the pool
// read, or null.
export function marketDecimals (tokenID: string): number | null {
  return marketOf(tokenID)?.decimals ?? lending.pools?.markets.find(m => m.tokenID === tokenID)?.decimals ?? null
}

// tokenFigure is an amount of a market token in coins and dollars, at the
// coin's one price, or null without an amount.
export function tokenFigure (amount: string | undefined, decimals: number, ticker: string): CoinFigure | null {
  const c = conventional(amount, decimals)
  if (c === null) return null
  const rate = app.tickerRate(ticker) ?? 0
  return { coins: c, ticker, precision: decimals, usd: rate > 0 ? c * rate : null, exact: exactCoins(amount ?? '', decimals) || undefined }
}

// What lowered a take-out's amount (wallet/core RheaLoweredBy*).
export const LOWERED_BY_BALANCE = 'balance'
export const LOWERED_BY_POOL = 'pool'

// atomsText reads coins typed in the locale's form as base units, exactly,
// as a string of digits, or null for text that isn't an amount of this many
// decimals. Amounts of 24 decimals stay exact.
export function atomsText (typed: string, decimals: number, locales: string[] = numberLocales): string | null {
  const s = pointText(typed, locales)
  if (s === null) return null
  const m = /^(\d*)(?:\.(\d*))?$/.exec(s)
  if (!m || (m[1] === '' && (m[2] ?? '') === '')) return null
  const frac = m[2] ?? ''
  if (frac.length > decimals) return null
  return ((m[1] || '0') + frac.padEnd(decimals, '0')).replace(/^0+(?=\d)/, '')
}

// typedText is an amount in exact coins, with dollars beside it when the
// coin has a price and they come to a cent or more, as "1.264 USDC (about
// $1.26)".
export function typedText (atoms: string | undefined, decimals: number, ticker: string): string {
  const coins = exactCoins(atoms ?? '', decimals)
  if (!coins) return ''
  const f = tokenFigure(atoms, decimals, ticker)
  return f?.usd != null && f.usd >= 0.01 ? tvar('{{ coins }} {{ ticker }} (about {{ usd }})', { coins, ticker, usd: cashUsd(f.usd) }) : `${coins} ${ticker}`
}

// figureText is a figure's dollars, or its coins without a price.
export function figureText (f: CoinFigure | null): string {
  return f ? usdText(f) || coinText(f) : ''
}

// unlentAfter is the money of a token in the lending account that isn't
// lent, in whole coins, for the end of an operation: only from a summary
// read after the operation ended. When the summary's reading or the
// operation's end has no time, it counts only once the summary was read
// again after the end (reread). Otherwise, and while the operation is
// under way, it is 0.
export function unlentAfter (op: LendingOp | null, tokenID: string, reread: boolean): number {
  if (!op || (op.outcome ?? 'active') === 'active') return 0
  const m = marketOf(tokenID)
  const amount = m ? unlentOf(m) ?? 0 : 0
  if (!m || amount <= 0) return 0
  const at = m.unlent.status === 'unknown' ? NaN : Date.parse(m.unlent.time ?? '')
  const end = Date.parse(op.endedAt ?? '')
  if (!isNaN(at) && !isNaN(end)) return at >= end ? amount : 0
  return reread ? amount : 0
}

// useUnlentAfter reads the summary again once an operation ends, and gives
// unlentAfter's amount for the endings' "Lend it" and "Send it to your
// wallet".
export function useUnlentAfter (op: LendingOp | null, tokenID: string): number {
  const ended = Boolean(op && (op.outcome ?? 'active') !== 'active')
  const id = op?.id ?? ''
  const [reread, setReread] = useState('')
  useEffect(() => {
    if (!ended) return
    let live = true
    lending.refresh().then(() => { if (live) setReread(id) })
    return () => { live = false }
  }, [ended, id])
  return unlentAfter(op, tokenID, ended && reread === id)
}

// unlentNow is the money of a token in the lending account that isn't
// lent, from the last summary, in whole coins, or 0.
export function unlentNow (tokenID: string): number {
  const m = marketOf(tokenID)
  return m ? unlentOf(m) ?? 0 : 0
}

/*
 * Refusals
 */

// admissionText words the codes of a closed admission gate.
export function admissionText (codes: string[]): string {
  if (codes.includes('pending')) return t('Another transfer from your lending account is still under way. Try again once it has finished.')
  if (codes.includes(ADMIT_WINDOW)) return t('Caribou is still running its checks on this lending account. Try again later.')
  if (codes.includes('verifying')) return t('Caribou is still confirming your last transfer. Try again in a few minutes.')
  // Earlier activity this wallet can't confirm holds the account until
  // nothing has changed on it for the signature window.
  if (codes.includes(ADMIT_GAP)) return t("Caribou found earlier activity on this lending account that it can't confirm. Money can be taken out once nothing has changed for about twelve minutes.")
  if (codes.includes('checkpoint')) return t('Caribou is checking earlier requests on this lending account. Try again later.')
  if (codes.includes('clock')) return t("This computer's clock doesn't match the network's. Check the date and time, then try again.")
  return t("Caribou couldn't read your lending account just now. Try again in a few minutes.")
}

// NEARTopUp is the NEAR a lending account needs, rounded up to the smallest
// amount a NEAR wallet sends, and the account to send it to.
export interface NEARTopUp {
  amount: string
  account: string
}

// nearTopUp works out the NEAR to send from a refusal's figures, or null.
export function nearTopUp (d: RefusalDetails | undefined): NEARTopUp | null {
  if (!d?.nearMissing || !d.account || !/^\d+$/.test(d.nearMissing)) return null
  const cf = app.user?.assets[NEAR_ID]?.unitInfo.conventional.conversionFactor ?? 1e8
  const places = decimalsOf(cf)
  const unit = BigInt('1' + '0'.repeat(YOCTO_DECIMALS - places))
  const one = BigInt(1)
  const units = (BigInt(d.nearMissing) + unit - one) / unit
  const s = units.toString().padStart(places + 1, '0')
  const whole = s.slice(0, s.length - places)
  const frac = s.slice(s.length - places).replace(/0+$/, '')
  return { amount: frac ? `${whole}.${frac}` : whole, account: d.account }
}

// AccountProblem is why the check step of a take-out, or of unlent money,
// has no figures: a line, the server's text or a figure below it, and what
// the dialog can offer.
export interface AccountProblem {
  lead: string
  detail: string
  // topUp is the NEAR to send to the lending account, with copy buttons.
  topUp: NEARTopUp | null
  // least is the least amount, in base units, for a take-out to offer.
  least: string
  // other is set when the other way for unlent money may still work.
  other: boolean
}

// ProblemKind is the transfer a refusal is worded for: a take-out, or
// unlent money lent or sent to the wallet.
export type ProblemKind = 'takeout' | 'lend' | 'send'

// accountProblem words a failed preview of a take-out or of unlent money.
// The codes and figures are read, never the text, apart from a server
// error with no code, shown as it is. decimals and ticker name the market
// coin.
export function accountProblem (r: any, decimals: number | null, ticker: string, kind: ProblemKind): AccountProblem {
  const p: AccountProblem = { lead: '', detail: '', topUp: null, least: '', other: false }
  const msg = typeof r?.msg === 'string' ? capitalized(r.msg) : ''
  const d = detailsOf(r)
  const fig = (a: string | undefined) => decimals === null ? '' : typedText(a, decimals, ticker)
  const takeout = kind === 'takeout'
  // leastIs says what the least is, with the reason the server proved, or
  // none.
  const leastIs = (least: string) => {
    switch (d?.leastBy) {
      case LEAST_BY_FEE: return tvar('The least is {{ least }}, so that the fee stays under 2%.', { least })
      case LEAST_BY_SWAP: return tvar("The least is {{ least }}, the swap service's minimum.", { least })
    }
    return tvar('The least is {{ least }}.', { least })
  }
  const leastTakeOut = (amount: string) => {
    switch (d?.leastBy) {
      case LEAST_BY_FEE: return tvar('The least you can take out is {{ amount }}, so that the fee stays under 2%.', { amount })
      case LEAST_BY_SWAP: return tvar("The least you can take out is {{ amount }}, the swap service's minimum.", { amount })
    }
    return tvar('The least you can take out is {{ amount }}.', { amount })
  }
  const leastMoved = (amount: string) => {
    switch (d?.leastBy) {
      case LEAST_BY_FEE: return tvar('The least that can be moved is {{ amount }}, so that the fee stays under 2%.', { amount })
      case LEAST_BY_SWAP: return tvar("The least that can be moved is {{ amount }}, the swap service's minimum.", { amount })
    }
    return tvar('The least that can be moved is {{ amount }}.', { amount })
  }
  switch (typeof r?.code === 'number' ? r.code : 0) {
    case REFUSED_BUSY:
      p.lead = t('Another transfer from your lending account is still under way. Try again once it has finished.')
      return p
    case REFUSED_NOT_ADMITTED:
      p.lead = admissionText(d?.admission ?? [])
      return p
    case REFUSED_TOO_SMALL: {
      const least = fig(d?.leastAmount)
      p.lead = !least ? t('That amount is too small.') : takeout ? leastTakeOut(least) : leastMoved(least)
      p.least = d?.leastAmount ?? ''
      p.other = true
      return p
    }
    case REFUSED_FUND_NEAR:
      // The other way for unlent money may cost less NEAR.
      p.other = kind !== 'takeout'
      p.topUp = nearTopUp(d)
      p.lead = t('Your lending account needs a little NEAR for the fee')
      p.detail = p.topUp
        ? tvar('Send {{ amount }} NEAR to this account, then try again. NEAR you already sent needs to arrive first.', { amount: p.topUp.amount })
        : t('Send a little NEAR to your lending account, then try again. NEAR you already sent needs to arrive first.')
      // A build without a NEAR wallet can't send it, and the line above
      // mustn't read as if it could.
      if (!app.user?.assets[NEAR_ID]) p.detail += ' ' + t("Caribou can't send NEAR. Send it from another NEAR wallet or an exchange.")
      return p
    case REFUSED_UNAVAILABLE:
      p.other = true
      switch (d?.reason) {
        case REASON_FEE_CAP:
          p.lead = t("RHEA's fee is more than $2 right now, the most Caribou accepts. Try again later.")
          return p
        case REASON_NO_ROUTE:
          p.lead = kind === 'lend' ? t("The swap service can't move this coin right now.") : t("The swap service can't pay out to this coin right now. Pick another.")
          return p
        case REASON_SUPPLY_ARRIVING:
          p.lead = t('Money you lent is still arriving in your lending account. Try again once it has.')
          return p
        case REASON_POOL_CLOSED:
          p.lead = kind === 'lend' ? t("The lending pool isn't taking new money right now.") : t("The lending pool isn't letting money out right now.")
          return p
        case REASON_POOL_FULL:
          p.lead = t("The lending pool is full right now and can't take this money.")
          return p
        case REASON_LEAST_ABOVE_BALANCE:
          p.lead = `${takeout ? tvar('Only {{ max }} can be taken out.', { max: fig(d.maxAmount) }) : tvar('Only {{ max }} is in your lending account.', { max: fig(d.maxAmount) })} ${leastIs(fig(d.leastAmount))}`
          return p
        case REASON_LEAST_ABOVE_POOL:
          p.lead = `${tvar('Only {{ max }} can be taken out right now.', { max: fig(d.maxAmount) })} ${leastIs(fig(d.leastAmount))} ${t('More frees up as borrowers pay back.')}`
          return p
        case REASON_QUOTE_UNUSABLE:
          p.lead = t("The swap service's quote can't be used. Try again in a moment, or pick another coin.")
          return p
      }
  }
  p.lead = t("Couldn't work out the figures.")
  p.detail = msg || t('Trying again shortly.')
  return p
}

// accountRefusal says what a refusal of an execute call means. Every
// refusal started nothing.
export function accountRefusal (code: number, d?: RefusalDetails): string {
  switch (code) {
    case REFUSED_BUSY:
    case REFUSED_NOT_ADMITTED:
    case REFUSED_FUND_NEAR:
    case REFUSED_UNAVAILABLE:
    case REFUSED_TOO_SMALL:
      return `${t('Nothing was sent.')} ${code === REFUSED_NOT_ADMITTED ? admissionText(d?.admission ?? []) : t('The figures below say why.')}`
  }
  return t('Something changed since these figures were checked, so nothing was sent. Check the new figures, then confirm again.')
}

/*
 * Where to
 */

// Destination is a wallet coin the swap service can pay out.
export interface Destination {
  assetID: number
  ticker: string
  name: string
  networkName: string
  // group orders the list: the market's own coin, the other dollar coin,
  // then the rest under "Another coin".
  group: 'same' | 'dollar' | 'other'
  // hint says that the network has none of its fee coin, so the money
  // can't be moved on from there without some. It doesn't block.
  hint: string
  usd: number
}

function feeHint (assetID: number): string {
  const a = app.user?.assets[assetID]
  const netID = a?.token?.networkID
  if (netID === undefined) return ''
  const net = app.user?.assets[netID]
  if (!net || (app.wallet(netID)?.balance?.available ?? 0) > 0) return ''
  return tvar('No {{ ticker }} on {{ network }} to move it on from there', { ticker: net.unitInfo.conventional.unit, network: net.name })
}

// destinations lists the wallet coins the swap service pays out, among the
// catalog's asset IDs (payable), for a market coin.
export function destinations (market: string, payable: Set<number>): Destination[] {
  const out: Destination[] = []
  const seen = new Set<number>()
  for (const r of cashRows()) {
    if (!payable.has(r.assetID)) continue
    seen.add(r.assetID)
    out.push({
      assetID: r.assetID, ticker: r.ticker, name: r.name, networkName: r.networkName, group: r.ticker === market ? 'same' : 'dollar',
      hint: feeHint(r.assetID), usd: r.usd ?? 0
    })
  }
  for (const a of Object.values(app.user?.assets ?? {})) {
    if (!a.wallet || seen.has(a.id) || !payable.has(a.id)) continue
    const net = app.user?.assets[a.token?.networkID ?? a.id]
    const rate = app.idRate(a.id) ?? 0
    out.push({
      // The coin's own wallet comes first: ZEC lent goes back to ZEC
      // before any swap into another coin.
      assetID: a.id, ticker: a.unitInfo.conventional.unit, name: a.name, networkName: net?.name ?? '', group: groupOf(a.id) === market ? 'same' : 'other',
      hint: feeHint(a.id), usd: rate * (a.wallet.balance?.available ?? 0) / a.unitInfo.conventional.conversionFactor
    })
  }
  const rank = { same: 0, dollar: 1, other: 2 }
  return out.sort((a, b) => rank[a.group] - rank[b.group] || b.usd - a.usd || a.name.localeCompare(b.name))
}

function networkID (assetID: number): number | undefined {
  const a = app.user?.assets[assetID]
  return a ? a.token?.networkID ?? a.id : undefined
}

// defaultDestination picks where a take-out goes first: the market's coin
// on the network the last supply of this coin came from, otherwise the
// market's coin where the wallet holds the most of it, otherwise the first
// one listed. The network decides, not the coin sent in: money lent from
// USDT on Ethereum comes back as USDC on Ethereum to the USDC market.
export function defaultDestination (market: string, dests: Destination[]): number | null {
  const same = dests.filter(d => d.group === 'same')
  const last = (lending.ops ?? []).filter(op => op.kind === OpSupply && marketTicker(op) === market)
    .sort((a, b) => (Date.parse(b.createdAt) || 0) - (Date.parse(a.createdAt) || 0))[0]
  if (last) {
    const net = networkID(last.walletAssetID)
    const d = same.find(x => net !== undefined && networkID(x.assetID) === net)
    if (d) return d.assetID
  }
  if (same.length) return same.reduce((a, b) => (b.usd > a.usd ? b : a)).assetID
  return dests[0]?.assetID ?? null
}

// payableAssets reads the swap service's catalog: the wallet assets it can
// pay out. A failed read gives null.
export async function payableAssets (): Promise<Set<number> | null> {
  const r = await getJSON('/api/intents/assets')
  if (!r?.ok || !Array.isArray(r.assets)) return null
  return new Set(r.assets.map((a: { assetID: number }) => a.assetID).filter((id: unknown): id is number => typeof id === 'number'))
}

/*
 * The check step's figures
 */

export interface TakeOutFigures {
  // takeOut is what leaves the lent balance, the fee included; keeps what
  // stays lent, as an estimate, or null when it is worth less than one
  // cent at a known price: a leftover doesn't count as lent.
  takeOut: CoinFigure | null
  keeps: CoinFigure | null
  // get and least are what the swap is expected to pay and the least it
  // must, in the coin paid out, and network the network it is paid on, ''
  // for a coin that is its own network.
  get: string
  least: string
  network: string
  fee: CoinFigure | null
  // swapUsd is the swap's cost, what is left after the fee less what it
  // pays out, and totalUsd the fee and that cost, each null when unknown.
  swapUsd: number | null
  totalUsd: number | null
  // caribou is Caribou's fee: "none" only when the quote has no entry for
  // it.
  caribou: string
  time: string
  lowered: boolean
  // loweredWhy says what lowered the amount, when the server said, or ''.
  loweredWhy: string
}

// payoutText formats an amount of a wallet asset: a dollar coin as cash, any
// other coin to its own precision.
export function payoutText (atoms: number | undefined, assetID: number | null): string {
  if (atoms === undefined || assetID === null) return ''
  const a = app.user?.assets[assetID]
  if (!a || !(atoms >= 0)) return ''
  const cf = a.unitInfo.conventional.conversionFactor
  const amount = a.assetClass === 'Cash' ? formatCash(atoms / cf, decimalsOf(cf)) : Doc.formatCoinValue(atoms, a.unitInfo)
  return `${amount} ${a.unitInfo.conventional.unit}`
}

// payoutGet is what a swap is expected to pay, rounded as payoutText does,
// unless rounding would put it below the least it must deliver: then it is
// written exactly, so that "about" never reads less than "at least".
export function payoutGet (atoms: number | undefined, minAtoms: number | undefined, assetID: number | null): string {
  const text = payoutText(atoms, assetID)
  if (!text || atoms === undefined || minAtoms === undefined || assetID === null) return text
  const a = app.user?.assets[assetID]
  if (!a || a.assetClass !== 'Cash') return text
  const cf = a.unitInfo.conventional.conversionFactor
  const coins = atoms / cf
  // formatCash shows cents, rounded down, from a cent up.
  if (coins < 0.01) return text
  const shownAtoms = floorCents(coins, decimalsOf(cf)) * cf / 100
  return shownAtoms < minAtoms ? payoutExact(atoms, assetID) : text
}

// payoutExact is a payout's amount in exact units of the coin paid out,
// with its ticker, or '': the least a swap must deliver is shown in full.
export function payoutExact (atoms: number | undefined, assetID: number | null): string {
  if (atoms === undefined || assetID === null || !(atoms >= 0) || !Number.isSafeInteger(atoms)) return ''
  const a = app.user?.assets[assetID]
  if (!a) return ''
  return `${groupedCoins(exactCoins(String(atoms), decimalsOf(a.unitInfo.conventional.conversionFactor)))} ${a.unitInfo.conventional.unit}`
}

// payoutNetwork is the network a wallet asset is paid on, or '' for a coin
// that is its own network.
export function payoutNetwork (assetID: number | null): string {
  if (assetID === null) return ''
  const netID = app.user?.assets[assetID]?.token?.networkID
  return netID === undefined ? '' : app.user?.assets[netID]?.name ?? ''
}

// payoutCoins is an amount of a wallet asset in whole coins, or null.
function payoutCoins (atoms: number | undefined, assetID: number | null): number | null {
  if (atoms === undefined || assetID === null) return null
  const cf = app.user?.assets[assetID]?.unitInfo.conventional.conversionFactor
  return cf ? atoms / cf : null
}

// marketPrice is the one price of the market coin for a transfer's figures:
// the quote's, from what goes in, when it gives one, otherwise the app's.
export function marketPrice (coinsIn: number | null, inUSD: number | null, market: string): number | null {
  if (coinsIn !== null && coinsIn > 0 && inUSD !== null && inUSD > 0) return inUSD / coinsIn
  const rate = app.tickerRate(market) ?? 0
  return rate > 0 ? rate : null
}

// takeOutFigures works out the check step's figures. The amounts, the fee
// and the swap's cost are valued at one price of the market coin; the
// swap's cost follows swapCost.
export function takeOutFigures (p: WithdrawPreview, market: string): TakeOutFigures {
  const netCoins = conventional(p.amount, p.decimals)
  const inUSD = usdOf(p.amountInUSD)
  const price = marketPrice(netCoins, inUSD, market)
  const fig = (a: string): CoinFigure | null => {
    const c = conventional(a, p.decimals)
    return c === null ? null : { coins: c, ticker: market, precision: p.decimals, usd: price === null ? null : c * price, exact: exactCoins(a, p.decimals) || undefined }
  }
  const takeOut = fig(p.gross)
  const fee = fig(p.fee)
  const sameCoin = groupOf(p.destAssetID) === market
  const swap = netCoins === null
    ? { coins: null, usd: null }
    : swapCost({ inCoins: netCoins, outCoins: sameCoin ? payoutCoins(p.atomsOut, p.destAssetID) : null, sameCoin, price, inUSD, outUSD: usdOf(p.amountOutUSD) })
  const swapUsd = swap.usd
  const totalUsd = swapUsd !== null && fee?.usd != null ? swapUsd + fee.usd : null
  const keeps = fig(p.remaining)
  return {
    takeOut,
    keeps: keeps?.usd != null && keeps.usd < 0.01 ? null : keeps,
    get: payoutGet(p.atomsOut, p.minAtomsOut, p.destAssetID),
    least: payoutExact(p.minAtomsOut, p.destAssetID),
    network: payoutNetwork(p.destAssetID),
    fee,
    swapUsd,
    totalUsd,
    caribou: p.caribouFee ? (usdOf(p.caribouFee.usd) !== null ? costText(usdOf(p.caribouFee.usd)!) : tvar('{{ bps }}%', { bps: String(p.caribouFee.bps / 100) })) : t('none'),
    time: timeText(p.timeEstimate),
    lowered: Boolean(p.lowered),
    loweredWhy: !p.lowered
      ? ''
      : p.loweredBy === LOWERED_BY_POOL
        ? t('The rest of the pool is lent out. More frees up as borrowers pay back.')
        : p.loweredBy === LOWERED_BY_BALANCE ? t("That's all you have lent of this coin.") : ''
  }
}

// unlentCoverText is the check step's sentence for an account that also
// holds unlent money of the coin, or ''.
export function unlentCoverText (tokenID: string): string {
  return unlentNow(tokenID) > 0 ? t("If the pool releases less than this, money in your account that isn't earning may cover some or all of the difference.") : ''
}

/*
 * Money on its way out of the lending account
 */

// AccountEnd is how a withdrawal or a sweep ended.
export type AccountEnd = 'done' | 'partial' | 'notExecuted' | 'stranded' | 'execFailed' | 'failed' | 'unknown' | 'dismissed'

export interface AccountProgress {
  title: string
  stages: Stage[]
  end: AccountEnd | null
  notice: { kind: 'ok' | 'warn' | 'info', title: string, text: string } | null
}

const STATE_NOT_EXECUTED = 'NOT_EXECUTED'
const STATE_EXEC_FAILED = 'EXEC_FAILED'
const STATE_UNATTRIBUTED = 'NONCE_CONSUMED_UNATTRIBUTED'
const STATE_EXECUTED = 'EXECUTED'
const LEG_REFUNDED = 'REFUNDED'
const LEG_FAILED = 'FAILED'

function opFigure (op: LendingOp): string {
  const f = marketFigure(op, op.amount)
  return f ? f.usd || f.coins : ''
}

// nearText formats yoctoNEAR in NEAR, with its dollars from the server
// (usd) when given, otherwise at the app's NEAR price, or ''.
export function nearText (yocto: string | undefined, usd: number | null = null): string {
  const v = conventional(yocto, YOCTO_DECIMALS)
  if (v === null) return ''
  const rate = app.tickerRate('NEAR') ?? 0
  const near = `${formatCash(v, 5)} NEAR`
  const dollars = usd !== null && usd >= 0 ? usd : rate > 0 ? v * rate : null
  return dollars !== null ? `${near} (${costText(dollars)})` : near
}

// accountProgress works out the stages of a withdrawal or a sweep, and how
// it ended (core-design.md, "How a withdrawal ends"). "Asking the pool"
// stays until the table of states (earnPage.ts, opMoved) proves more. An
// end never claims where money is that the records don't show: a request
// not carried out says nothing about the balance, and an end Caribou
// couldn't confirm promises nothing.
export function accountProgress (op: LendingOp, now = Date.now(), result: WithdrawResult | null = null): AccountProgress {
  const intoPool = opDirection(op) === INTO_POOL
  const amount = opFigure(op)
  const outcome = op.outcome ?? 'active'
  const active = outcome === 'active'
  const moved = opMoved(op)
  const done = outcome === 'done' || (intoPool && outcome === 'partial')
  // A sweep to the wallet starts from money in the account, not the pool.
  const first = op.kind === OpSweep ? t('Starting the transfer') : t('Asking the pool')
  // A payout the swap service sends back is coming back to the account:
  // the pool has released it.
  const comingBack = active && !intoPool && op.leg?.status === LEG_REFUNDED && !op.leg.inferred
  const stages: Stage[] = intoPool
    ? [
        // Unlent money being lent proves nothing before it ends: a sweep
        // whose exec is recorded (EXECUTED) still waits for evidence that
        // settles it, and lights no "Earning interest".
        { title: t('Asking the pool'), sub: '', state: done ? 'done' : active ? 'now' : 'wait' },
        { title: t('Earning interest'), sub: '', state: done ? 'done' : 'wait' }
      ]
    : comingBack
      ? [
          { title: first, sub: '', state: 'done' },
          { title: t('Coming back to your lending account'), sub: '', state: 'now' }
        ]
      : [
          { title: first, sub: '', state: done || moved ? 'done' : active ? 'now' : 'wait' },
          { title: t('On its way to your wallet'), sub: moved ? timeSub(op, now) : '', state: done ? 'done' : moved && active ? 'now' : 'wait' },
          { title: t('Paid out to your wallet'), sub: '', state: done ? 'done' : 'wait' }
        ]
  const p: AccountProgress = {
    title: amount
      ? (intoPool ? tvar('Lending {{ amount }}', { amount }) : op.kind === OpSweep ? tvar('Sending {{ amount }} to your wallet', { amount }) : tvar('Taking out {{ amount }}', { amount }))
      : (intoPool ? t('Lending it') : op.kind === OpSweep ? t('Sending it to your wallet') : t('Taking it out')),
    stages,
    end: null,
    notice: null
  }
  if (active) {
    if (comingBack) {
      p.notice = { kind: 'info', title: t('The swap service is sending it back'), text: t('It goes back to your lending account. Caribou is following it.') }
    } else if (op.state === STATE_UNATTRIBUTED || op.leg?.inferred || (intoPool && op.state === STATE_EXECUTED)) {
      p.notice = { kind: 'info', title: t('Caribou is checking on it'), text: '' }
    }
    return p
  }
  p.stages = stages.filter(s => s.state !== 'wait')
  switch (outcome) {
    case 'done': {
      p.end = 'done'
      if (intoPool) {
        const lent = marketFigure(op, op.supplied)
        p.title = lent ? tvar('{{ amount }} started earning interest', { amount: lent.usd || lent.coins }) : t('It started earning interest')
        return p
      }
      const got = op.walletAtoms && /^\d+$/.test(op.walletAtoms) ? payoutText(Number(op.walletAtoms), op.walletAssetID) : ''
      p.title = t('Paid out to your wallet')
      // The swap service's report proves a payment, not what the wallet
      // shows yet.
      const net = payoutNetwork(op.walletAssetID)
      p.notice = !got
        ? null
        : { kind: 'ok', title: '', text: net ? tvar('{{ amount }} was paid out to your wallet on {{ network }}.', { amount: got, network: net }) : tvar('{{ amount }} was paid out to your wallet.', { amount: got }) }
      return p
    }
    case 'partial': {
      if (!intoPool) break
      // Part was lent, the rest refunded into the account: both amounts.
      const lent = marketFigure(op, op.supplied)
      const rest = marketFigure(op, op.stranded)
      p.end = 'partial'
      p.title = lent && amount
        ? tvar('{{ lent }} of {{ amount }} started earning interest', { lent: lent.usd || lent.coins, amount })
        : t('Part of it started earning interest')
      p.notice = {
        kind: 'warn',
        title: '',
        text: rest ? tvar("{{ amount }} stayed in your lending account and didn't start earning.", { amount: rest.usd || rest.coins }) : t("The rest stayed in your lending account and didn't start earning.")
      }
      return p
    }
    case 'stranded': {
      const back = marketFigure(op, op.stranded)
      p.end = 'stranded'
      p.title = back ? tvar('{{ amount }} came back to your lending account', { amount: back.usd || back.coins }) : t('It came back to your lending account')
      p.notice = { kind: 'warn', title: '', text: t("It didn't start earning again.") }
      return p
    }
    case 'dismissed':
      p.end = 'dismissed'
      p.title = t('Caribou stopped checking on this')
      p.notice = { kind: 'warn', title: '', text: t('Caribou stopped before it knew how this ended, so it may still have gone through. Check your balances in Earn and in your wallet before you try again.') }
      return p
  }
  if (op.state === STATE_NOT_EXECUTED) {
    p.end = 'notExecuted'
    p.title = t("This request wasn't carried out")
    p.notice = { kind: 'info', title: '', text: t('Caribou is reading your balances again.') }
    return p
  }
  if (op.state === STATE_EXEC_FAILED) {
    p.end = 'execFailed'
    p.title = t("The pool didn't complete it")
    const proved: string[] = []
    // What moved into the account is the operation's stranded amount; the
    // amount released includes the fee.
    if (op.kind === OpWithdraw && result?.known) {
      const fee = marketFigure(op, result.fee)
      if (fee && fee.value > 0) proved.push(tvar('A fee of {{ amount }} was paid.', { amount: fee.usd || fee.coins }))
    }
    const kept = marketFigure(op, op.stranded)
    if (op.kind === OpWithdraw && kept && kept.value > 0) proved.push(tvar('{{ amount }} moved into your lending account.', { amount: kept.usd || kept.coins }))
    if (op.kind === OpSweep && op.fees) {
      proved.push(tvar('A fee of {{ amount }} was paid.', { amount: nearText(op.fees) }))
    }
    p.notice = { kind: 'warn', title: '', text: proved.length ? proved.join(' ') : t('Check your balance in Earn.') }
    return p
  }
  if (op.leg?.inferred || op.state === STATE_UNATTRIBUTED) {
    p.end = 'unknown'
    p.title = t("Caribou couldn't confirm what happened")
    p.notice = { kind: 'warn', title: '', text: t('Check your balances in Earn and in your wallet.') }
    return p
  }
  if (op.leg?.status === LEG_FAILED) {
    p.end = 'failed'
    p.title = t("The swap service couldn't complete the payout")
    p.notice = { kind: 'warn', title: '', text: t('Check your balances in Earn and in your wallet.') }
    return p
  }
  p.end = 'failed'
  p.title = t("It didn't go through")
  p.notice = { kind: 'warn', title: '', text: t('Check your balances in Earn and in your wallet.') }
  return p
}

function timeSub (op: LendingOp, now: number): string {
  const net = networkOf(op)
  const since = agoText(Date.parse(op.createdAt) || now, now)
  return net ? tvar('To {{ network }}, started {{ ago }}', { network: net, ago: since }) : tvar('Started {{ ago }}', { ago: since })
}

// resultLines are a finished withdrawal's figures: what the pool released,
// the fee once proven, any part money that wasn't lent covered, and what is
// still earning as of a settled reading. A figure that isn't known, or is
// zero, is left out, and so is what is still earning when, at a known
// price, it is a leftover (under LEFTOVER_USD): interest that kept accruing
// until the request ran.
export function resultLines (op: LendingOp, r: WithdrawResult | null, now: number): { label: string, value: string }[] {
  if (!r?.known) return []
  const out: { label: string, value: string }[] = []
  const fig = (a: string | undefined) => {
    const f = marketFigure(op, a)
    return f && f.value > 0 ? f.usd || f.coins : ''
  }
  const released = fig(r.released)
  if (released) out.push({ label: t('The pool released'), value: released })
  const fee = fig(r.fee)
  if (fee) out.push({ label: t("RHEA's fee, included"), value: fee })
  const drawn = marketFigure(op, r.drawnFromUnlent)
  if (drawn && drawn.value > 0) out.push({ label: t("Covered by money that wasn't earning"), value: drawn.usd || drawn.coins })
  const rest = marketFigure(op, r.remaining)
  const rate = app.tickerRate(marketTicker(op)) ?? 0
  const leftover = rest !== null && rate > 0 && rest.value * rate < LEFTOVER_USD
  const left = leftover ? '' : fig(r.remaining)
  if (left && r.remainingAt) out.push({ label: tvar('Still earning, as of {{ ago }}', { ago: agoText(Date.parse(r.remainingAt) || now, now) }), value: left })
  return out
}

/*
 * The dialog
 */

export type TakeOutStep = 'amount' | 'where' | 'check' | 'way'

// RESULT_RETRY_MS is how long a dialog waits before it reads a finished
// withdrawal's figures again.
export const RESULT_RETRY_MS = 15_000

// usablePayout reports whether a quote's least delivery is above zero and
// at most what it expects to deliver.
export function usablePayout (atomsOut: number | undefined, minAtomsOut: number | undefined): boolean {
  return typeof atomsOut === 'number' && typeof minAtomsOut === 'number' && minAtomsOut > 0 && minAtomsOut <= atomsOut
}

const takeOutSpec: TransferSpec<TakeOutInputs, WithdrawPreview, unknown> = {
  kind: OpWithdraw,
  previewPath: '/api/rhea/withdraw/preview',
  executePath: '/api/rhea/withdraw/execute',
  request: inp => ({ tokenID: inp.tokenID, destAssetID: inp.destAssetID, amount: inp.amount, includesFee: true }),
  key: inp => `${inp.tokenID}:${inp.destAssetID}:${inp.amount}`,
  // A preview answers inputs with the same market and destination, for
  // the amount asked or, lowered, for less; for "All", any amount.
  matches: (pv, inp) => pv.tokenID === inp.tokenID && pv.destAssetID === inp.destAssetID && pv.includesFee === true &&
    (inp.amount === '' || pv.gross === inp.amount || (pv.lowered === true && /^\d+$/.test(pv.gross) && BigInt(pv.gross) < BigInt(inp.amount))),
  direction: () => TO_WALLET,
  dest: pv => pv.destAssetID,
  problem: r => r ?? NO_FIT,
  quantity: pv => pv.gross,
  refusal: accountRefusal
}

export interface UseTakeOutOptions {
  // ticker is the market coin, from the Earn page.
  ticker?: string
  // all opens the dialog asking for the most, as "Take out what you can".
  all?: boolean
}

// mostLent is the market coin with the most lent, by dollars where priced,
// or '' with nothing lent: what the Earn page's "Take out" opens with.
export function mostLent (): string {
  let best = ''
  let most = -1
  for (const m of lending.markets()) {
    const lent = lentOf(m) ?? 0
    if (lent <= 0) continue
    const v = lent * (app.tickerRate(m.fiatTicker) ?? 1)
    if (v > most) {
      best = m.fiatTicker
      most = v
    }
  }
  return best
}

// lentMarkets are the market coins with money lent, by ticker.
export function lentMarkets (): string[] {
  const out: string[] = []
  for (const m of lending.markets()) if ((lentOf(m) ?? 0) > 0 && !out.includes(m.fiatTicker)) out.push(m.fiatTicker)
  return out
}

// useTakeOut is the Take out dialog's state and actions. A dialog opened
// while a take-out is open restores the form it was made with
// (TakeOutForm): after its final refusal it is a fresh form with those
// choices, nothing of the old preview deciding the next.
export function useTakeOut (opts: UseTakeOutOptions) {
  const [restored] = useState<TakeOutForm | null>(() => {
    const o = openTransfer()
    if (o?.kind !== OpWithdraw) return null
    const f = o.form as TakeOutForm | undefined
    if (f) return f
    // An open transfer without a form is restored with the amount it
    // sent, never as "All".
    const pv = o.preview as WithdrawPreview
    return { market: o.market, tokenID: pv.tokenID, decimals: pv.decimals, destAssetID: pv.destAssetID, all: false, amountText: amountText(exactCoins(pv.gross, pv.decimals)) }
  })
  const [market, setMarket] = useState(() => restored?.market ?? (opts.ticker || lentMarkets()[0] || CASH_TICKER))
  const [localStep, setStep] = useState<TakeOutStep>(restored ? 'check' : 'amount')
  const [all, setAll] = useState(restored ? restored.all : Boolean(opts.all))
  const [amount, setAmountText] = useState(() => restored?.amountText ?? '')
  const [payable, setPayable] = useState<Set<number> | null>(null)
  const [payableErr, setPayableErr] = useState(false)
  const [dest, setDest] = useState<number | null>(restored ? restored.destAssetID : null)
  // fixed is the form fixed at "Continue", for the check step.
  const [fixed, setFixed] = useState<TakeOutForm | null>(restored)
  const [moved, setMoved] = useState('')
  const [result, setResult] = useState<WithdrawResult | null>(null)
  const [resultReads, setResultReads] = useState(0)

  useEffect(() => {
    let live = true
    payableAssets().then(s => {
      if (!live) return
      if (s === null) setPayableErr(true)
      else setPayable(s)
    })
    return () => { live = false }
  }, [])

  const checking = localStep === 'check' && fixed !== null
  const tokenID = checking ? fixed.tokenID : heldTokenID(market)
  const m = marketOf(tokenID)
  const decimals = checking ? fixed.decimals : marketDecimals(tokenID)
  const dests = payable ? destinations(market, payable) : []
  // Before "Continue", the destination is the one picked, otherwise where
  // defaultDestination says once the catalog is read. Bitcoin's asset ID
  // is 0: it is compared, never tested.
  const chosen = checking ? fixed.destAssetID : dest !== null && dests.some(d => d.assetID === dest) ? dest : defaultDestination(market, dests)
  const destination = dests.find(d => d.assetID === chosen) ?? null
  const atoms = decimals === null ? null : atomsText(amount, decimals)
  // typedCoins is the amount typed in whole coins, for comparing and
  // estimating only.
  const typedCoins = atoms === null || decimals === null ? null : conventional(atoms, decimals)
  const lent = m ? lentOf(m) : null
  const interest = m && m.interestInBalance.status !== 'unknown' ? conventional(m.interestInBalance.amount, m.decimals) : null
  const rate = app.tickerRate(market) ?? 0
  const pool = lending.pool(tokenID)
  const admission = lending.admission

  const inputs = checking ? formInputs(fixed) : null
  const x = useTransfer(takeOutSpec, { market: checking ? fixed.market : market, inputs, checking, form: fixed })
  const step: TakeOutStep = x.way ? 'way' : checking ? 'check' : localStep === 'check' ? 'amount' : localStep
  const pv = x.preview
  const figures = pv && checking ? takeOutFigures(pv, fixed.market) : null
  const problem = x.previewErr === null ? null : accountProblem(x.previewErr, decimals, checking ? fixed.market : market, 'takeout')
  const requirePW = app.appSettings.sendRequiresPassword

  // A fixed choice that is no longer possible sends the dialog back to ask:
  // the destination gone from the catalog, or the coin's token another.
  const gone = checking && !x.frozen && !x.way && ((payable !== null && !dests.some(d => d.assetID === fixed.destAssetID)) ||
    (heldTokenID(fixed.market) !== '' && heldTokenID(fixed.market) !== fixed.tokenID))
  useEffect(() => {
    if (!gone) return
    setFixed(null)
    setDest(null)
    setStep('amount')
    setMoved(goneText(x.answerNote !== ''))
    x.setNote('')
  }, [gone])

  // A finished withdrawal's figures are read once it has ended, then again
  // while the dialog is open, until they are known with a dated reading
  // of what is still earning, and after a failed read.
  // A request that wasn't carried out, or one dismissed, has no result to
  // read: its balances are read again instead.
  const op = x.op
  const ended = op && op.outcome !== 'active' && op.kind === OpWithdraw
  const noResult = Boolean(op && (op.state === STATE_NOT_EXECUTED || op.outcome === 'dismissed'))
  const complete = Boolean(result?.known && result.remainingAt)
  useEffect(() => {
    if (!ended || !op || complete || noResult) return
    let live = true
    const to = setTimeout(() => {
      postJSON('/api/rhea/withdraw/result', { id: op.id }).then(r => {
        if (!live) return
        if (r?.ok && r.result) setResult(r.result as WithdrawResult)
        setResultReads(n => n + 1)
      })
    }, resultReads === 0 ? 0 : RESULT_RETRY_MS)
    return () => { live = false; clearTimeout(to) }
  }, [ended, op?.id, complete, noResult, resultReads])
  useEffect(() => {
    if (!ended || !op || op.state !== STATE_NOT_EXECUTED) return
    lending.fetchAccount()
    lending.reloadOps()
  }, [ended, op?.id, op?.state])

  // writeLike says how to write an amount typed in another form, for a line
  // under the field.
  const writeLike = !all && amount.trim() !== '' && pointText(amount) === null ? writeLikeText() : ''
  // amountProblem says why Continue is off, or ''.
  let amountProblem = ''
  if (lent !== null && lent <= 0) amountProblem = t('Nothing of this coin is lent.')
  else if (pool?.canWithdraw === false) amountProblem = t("The lending pool isn't letting money out right now.")
  else if (admission && !admission.open) amountProblem = admissionText(admission.codes)
  else if (!tokenID || decimals === null) amountProblem = t("Your lending account hasn't been read yet.")
  else if (payableErr) amountProblem = t("The swap service's list of coins couldn't be read. Try again in a moment.")
  else if (writeLike) amountProblem = writeLike
  else if (!all && amount.trim() !== '' && atoms === null) amountProblem = t("That isn't an amount.")
  else if (!all && typedCoins !== null && lent !== null && typedCoins > lent) amountProblem = t("That's more than you have lent.")
  else if (payable && !destination) amountProblem = t('None of your coins can receive it.')
  const canContinue = !amountProblem && tokenID !== '' && decimals !== null && chosen !== null && (all || (atoms !== null && /[1-9]/.test(atoms)))

  const typed = all ? lent : typedCoins
  const keepsEstimate = lent !== null && typed !== null ? Math.max(0, lent - typed) : null

  // The button works only for a preview of the coin and destination shown,
  // with a usable least amount.
  const canTakeOut = !x.frozen && !x.sending && x.fresh && !x.previewErr && Boolean(figures) && figures!.totalUsd !== null &&
    checking && pv!.tokenID === fixed.tokenID && pv!.destAssetID === fixed.destAssetID && usablePayout(pv!.atomsOut, pv!.minAtomsOut) &&
    !pv!.preparing && (!requirePW || x.pw !== '')
  const label = (() => {
    if (x.frozen) return t('Sending...')
    const a = figureText(figures?.takeOut ?? null)
    if (!a) return t('Take out')
    // Another take-out from the last day is listed: this one is another.
    return x.shown.some(o => o.kind === OpWithdraw) ? tvar('Take out another {{ amount }}', { amount: a }) : tvar('Take out {{ amount }}', { amount: a })
  })()
  // slideLabel is the words on the phone's slide, as label is the button's.
  const slideLabel = (() => {
    const a = figureText(figures?.takeOut ?? null)
    if (!a) return t('Slide to take out')
    return x.shown.some(o => o.kind === OpWithdraw) ? tvar('Slide to take out another {{ amount }}', { amount: a }) : tvar('Slide to take out {{ amount }}', { amount: a })
  })()
  // slide is the phone slide's key (slideKey): the fixed inputs, the
  // approval's terms, and what the check step shows.
  const cover = pv ? unlentCoverText(tokenID) : ''
  const slide = slideKey(canTakeOut, OpWithdraw, TO_WALLET, pv && figures && fixed
    ? [
        fixed.market, fixed.tokenID, fixed.decimals, fixed.destAssetID, fixed.all, fixed.amountText, pv.tokenID, pv.decimals, pv.destAssetID, pv.amount,
        pv.gross, pv.includesFee ?? false, pv.fee, pv.atomsOut, pv.minAtomsOut, pv.lowered ?? false, pv.loweredBy ?? '',
        figures.takeOut ? coinText(figures.takeOut) : null, usdText(figures.takeOut), figures.get, figures.least, figures.network, figureText(figures.keeps),
        figures.time, figureText(figures.fee), figures.swapUsd === null ? null : costText(figures.swapUsd), figures.caribou,
        figures.totalUsd === null ? null : costText(figures.totalUsd), figures.loweredWhy, cover, slideLabel
      ]
    : [], x.shown, steadyLine)

  return {
    market: checking ? fixed.market : market,
    markets: lentMarkets(),
    pickMarket: (tk: string) => { if (!x.frozen) { setMarket(tk); setDest(null); setAmountText(''); setAll(false); setMoved('') } },
    step,
    setStep,
    // How much
    amount,
    setAmount: (s: string) => { setAmountText(s); setAll(false); x.setNote(''); setMoved('') },
    all,
    takeAll: () => {
      setAll(true)
      if (m && m.lent.status !== 'unknown' && decimals !== null) setAmountText(amountText(exactCoins(m.lent.amount ?? '', decimals)))
      x.setNote('')
      setMoved('')
    },
    lent: lent === null ? '' : rate > 0 ? cashUsd(lent * rate) : `${formatCash(lent, decimals ?? 2)} ${market}`,
    interest: interest !== null && interest > 0 ? (rate > 0 ? cashUsd(interest * rate) : `${formatCash(interest, decimals ?? 2)} ${market}`) : '',
    keepsEstimate: keepsEstimate === null || (rate > 0 && keepsEstimate * rate < 0.01) ? '' : rate > 0 ? cashUsd(keepsEstimate * rate) : `${formatCash(keepsEstimate, decimals ?? 2)} ${market}`,
    amountProblem,
    writeLike,
    canContinue,
    // Where to
    dests,
    destination,
    loadingDests: payable === null && !payableErr,
    pickDest: (id: number) => { setDest(id); setStep('amount'); setMoved('') },
    // moved says why the dialog came back from the check step, or ''.
    moved,
    toCheck: () => {
      if (!canContinue || decimals === null || chosen === null) return
      x.setNote('')
      setMoved('')
      setFixed({ market, tokenID, decimals, destAssetID: chosen, all, amountText: amount })
      setStep('check')
    },
    // Check
    preview: pv,
    figures,
    problem,
    fresh: x.fresh,
    unlentCover: cover,
    shown: x.shown,
    highlight: x.highlight,
    requirePW,
    pw: x.pw,
    setPW: x.setPW,
    frozen: x.frozen,
    sending: x.sending,
    note: x.note,
    waiting: x.waiting,
    canTakeOut,
    label,
    slideLabel,
    slideKey: slide,
    refreshed: x.refreshed,
    takeOut: () => { if (canTakeOut) x.execute() },
    back: () => { if (!x.frozen) { setFixed(null); setStep('amount'); x.setNote('') } },
    now: x.now,
    // On its way
    op,
    result,
    tokenID
  }
}

export type TakeOut = ReturnType<typeof useTakeOut>
