// Lending in the portfolio: the pair of wallet balances and lending summary
// that totals are worked out from, the lending operations, and the public
// rates. Layout lives in the desktop and mobile components; wording for the
// Cash view lives in cashView.
//
// A wallet that has never used lending makes no lending request: nothing here
// asks the server for anything until the user state carries a lending pair or
// a lending note arrives. Rates are fetched only by fetchLendingRates, which
// the Cash view calls when it opens.

import { getJSON } from './http'
import { WalletBalance } from './registry'

/*
 * Served shapes (wallet/core/rhea-summary.go, rhea-rates.go and db/rhea.go)
 */

// LendingAmountStatus is how current a lending amount is: from a recent
// settled reading, from an older one, held while an operation is open, or
// never read.
export type LendingAmountStatus = 'current' | 'old' | 'checking' | 'unknown'

// LendingAmount is one lending figure in the market token's base units, with
// the time of the reading it comes from.
export interface LendingAmount {
  amount?: string
  time?: string
  status: LendingAmountStatus
}

// LendingTransit is money on its way between a wallet and the lending
// account, shown on its own row and left out of every total. amount is a
// supply's in its wallet asset's atoms (unit 'wallet'), or a withdrawal's or
// sweep's in whole coins of the market (unit 'coins'), as the server
// converts it with the operation's own decimals; '' when the server can't
// tell its scale. No market decimals are ever applied to it.
export interface LendingTransit {
  opID: string
  kind: string
  assetID: number
  amount: string
  unit: 'wallet' | 'coins'
  checking?: boolean
  createdAt: string
}

export interface LendingMarket {
  symbol: string
  tokenID: string
  fiatTicker: string
  decimals: number
  lent: LendingAmount
  unlent: LendingAmount
  collateral: LendingAmount
  debt: LendingAmount
  // value is what the market adds to the total. It is never the sum of lent
  // and unlent, which are each kept at zero or above on their own.
  value: LendingAmount
  interestAllPeriods: LendingAmount
  interestThisPeriod: LendingAmount
  interestInBalance: LendingAmount
  started?: string
  interestSince?: string
  // found is set when the position's first counting period found money
  // already in it and no supply recorded in this wallet created the
  // account: after a restore, or for an account opened elsewhere with the
  // same key. Interest from before then isn't known.
  found?: boolean
  // startedUnlent is set when the first counting period began at a reading
  // that found nothing lent: started is then when the position was first
  // tracked, and when it began earning isn't known.
  startedUnlent?: boolean
  transit?: LendingTransit[]
  // sourceUnread is set while a supply into the market has ended and its
  // source wallet's balance hasn't been read since: the wallet may still
  // count the money the market's value counts.
  sourceUnread?: boolean
  error?: string
}

// LendingLookup is a restored wallet's search for its lending account,
// while it is pending: not yet tried, or unable to finish ('unavailable'),
// or having found more than one account ('multiple').
export interface LendingLookup {
  pending?: boolean
  status?: string
}

export interface LendingSummary {
  revision: number
  mca?: string
  lookup?: LendingLookup
  markets: LendingMarket[]
  unlisted?: string[]
  incomplete?: string[]
  checking?: boolean
}

// LendingPair is every wallet's balance and the lending summary, read
// together. Totals are worked out from a pair only.
export interface LendingPair {
  balances: Record<number, WalletBalance>
  lending: LendingSummary | null
  lendingError?: string
}

export interface LendingLeg {
  depositAddress: string
  // status is 1Click's last status for the leg, and inferred marks one
  // the wallet inferred from a deadline, not one 1Click reported.
  status?: string
  inferred?: boolean
  // refundReason is 1Click's reason for a refund, when it gave one.
  // sendError is why the deposit send failed after the supply was stored;
  // the deposit may still have gone out. unconfirmed marks a supply that
  // ended with no deposit seen, which is not proof nothing was sent.
  refundReason?: string
  sendError?: string
  unconfirmed?: boolean
  depositTxID?: string
  destTxIDs?: string[]
  refundTxIDs?: string[]
}

// LendingOp is a stored lending operation, as much of it as the activity
// lists use. outcome, walletAtoms, interestToken and direction are worked out by the
// server for display (wallet/core/rhea-display.go): the outcome, the leg's
// wallet-side amount in the wallet asset's atoms, and a withdrawal's
// recorded interest in the market token's base units. amount is in the
// market token's base units, at tokenDecimals. The leg's own amounts are in
// the swap service's units and are never shown.
export interface LendingOp {
  id: string
  kind: string
  state: string
  tokenID: string
  walletAssetID: number
  amount?: string
  tokenDecimals?: number
  outcome?: string
  walletAtoms?: string
  interestToken?: string
  // direction is 'intoPool' (a supply, or unlent money lent) or 'toWallet'
  // (a withdrawal, or unlent money sent), worked out by the server too.
  direction?: string
  // A supply's amounts in the market token's base units: what the swap
  // delivered to the lending account (delivered), what reached the pool
  // (supplied) and what arrived but wasn't lent (stranded).
  delivered?: string
  supplied?: string
  stranded?: string
  // fees is proved from receipts: a supply's is what the account manager
  // took, the cost of opening the account, in the market token's base
  // units; a withdrawal's is the relayer fee in the market token's base
  // units, a sweep's in yoctoNEAR. drawnFromAccount is
  // the part of a withdrawal that came from money in the account that
  // wasn't lent.
  fees?: string
  drawnFromAccount?: string
  // execMovement is a sweep's exec as its final receipts show it, once
  // attributed: everything of the token that left the lending account
  // (out) and what came back in the same exec (returned), in the market
  // token's base units.
  execMovement?: { out: string, returned: string }
  creation?: boolean
  // previewID is the approval the operation was made under.
  previewID?: string
  leg?: LendingLeg
  // relayer is the signed request to the pool; txHash is its NEAR
  // transaction once submitted.
  relayer?: { txHash?: string }
  dismissal?: unknown
  // canDismiss is set by the server when nothing in the record stands in
  // the way of a dismissal: an attempt is offered, not promised.
  canDismiss?: boolean
  // returnedTo is set by the server for a supply with final evidence whose
  // records show a return to the lending service's account manager or the
  // swap service's verifier, the amount in the market token's base units.
  // It reports the recorded hop, not who holds the money now.
  returnedTo?: LendingReturn
  endedAt?: string
  createdAt: string
}

export interface LendingReturn {
  party: 'accountManager' | 'verifier' | string
  account: string
  amount: string
}

// FreshWait is a fresh read under way: the number of its own read, its
// session, and how it ends.
interface FreshWait {
  seq: number
  session: number
  end: (fresh: boolean) => void
  timer: ReturnType<typeof setTimeout>
}

// OPS_RETRY_MS is how long after a failed read of the operations it is
// tried again while a confirmed dismissal waits for a fresh list.
export const OPS_RETRY_MS = 15_000

// OPS_READ_TIMEOUT_MS bounds a read of the operations that a dialog waits
// on: one that takes longer is not fresh.
export const OPS_READ_TIMEOUT_MS = 30_000

// LendingAdmission is whether money can be taken out of the lending account
// now, with a code for each reason it can't (Go's RheaAdmit* codes).
export interface LendingAdmission {
  open: boolean
  codes: string[]
}

// ADMIT_WINDOW and ADMIT_GAP are the reasons a found account is held for
// its checks: an earlier signature may still be admitted, after a restore,
// and earlier activity this wallet can't confirm waits for the account to
// stay unchanged for the signature window.
export const ADMIT_WINDOW = 'window'
export const ADMIT_GAP = 'gap'

// POOLS_KEEP_MS is how long a pool read stays known after failed reads,
// the age at which a reading is old.
export const POOLS_KEEP_MS = 15 * 60_000

export const OpSupply = 'supply'
export const OpWithdraw = 'withdraw'
export const OpSweep = 'sweep'

export interface LendingRateWindow {
  start?: string
  end?: string
  rate?: number
  per1000?: number
  checked: boolean
  unchecked?: string
  unavailable?: string
}

// LendingRateMonth is the growth over a calendar month (UTC), 'YYYY-MM'.
// partial marks the current month, measured to the newest row.
export interface LendingRateMonth {
  month: string
  partial?: boolean
  growth: LendingRateWindow
}

export interface LendingMarketRates {
  symbol: string
  tokenID: string
  now?: { rate: number, time: string }
  nowUnavailable?: string
  historyUnavailable?: string
  last30Days?: LendingRateWindow
  last365Days?: LendingRateWindow
  // months are RHEA's figures, for display only.
  months?: LendingRateMonth[]
}

// LendingPool is a lending market as the pool stands at one final block
// (wallet/core/rhea.go RheaMarket), as much of it as the views use.
// Amounts are in the token's base units. unavailable overrides every flag
// and amount: the market couldn't be read.
export interface LendingPool {
  symbol: string
  tokenID: string
  decimals: number
  availableLiquidity: string
  canDeposit: boolean
  canWithdraw: boolean
  unavailable?: string
}

// LendingPools is the market list at one final block. contractMode is
// 'Running' while the pool takes new money; empty, with the reason in
// contractModeUnavailable, when it couldn't be read.
export interface LendingPools {
  contractMode?: string
  contractModeUnavailable?: string
  markets: LendingPool[]
}

/*
 * The store
 */

// LendingState is how the lending side of the total stands. 'none': lending
// isn't used: never, or a restore's lookup found no account, or nothing is
// lent, on its way or unaccounted for. 'lookup': a restored wallet is still
// looking for its lending account, or can't reach the servers to; whether
// anything is lent isn't known. 'complete': nothing the server says the
// total needs is missing. 'checking': no pair has been read yet, or the
// order of a transfer and a balance read is being established.
// 'incomplete': the server lists why the lending part of the total is
// incomplete. 'error': the lending records couldn't be read.
export type LendingState = 'none' | 'lookup' | 'complete' | 'checking' | 'incomplete' | 'error'

// KnownTotal is the last complete portfolio total and when it was worked out.
export interface KnownTotal {
  usd: number
  at: number
}

type Listener = () => void

// Lending holds the latest pair, the summary last read without an error, the
// operations and the rates of this session. Responses are applied in the
// order their requests were issued, whichever arrives first, a summary older
// than the last one read without an error is dropped, and the answer to a
// request of an earlier session is dropped.
export class Lending {
  // inUse is set once the user state carries a lending pair or a lending
  // note arrives. Until then nothing is asked of the server.
  inUse = false
  pair: LendingPair | null = null
  // known is the last summary served without an error, and knownAt when it
  // arrived (ms), for "last known" figures while the records can't be read.
  known: LendingSummary | null = null
  knownAt = 0
  lastComplete: KnownTotal | null = null
  // lastCash is the last complete Cash holding.
  lastCash: KnownTotal | null = null
  // lastCoinTotals is each ticker group's last complete total in whole
  // coins, kept while its lending value is withheld or can't be read.
  lastCoinTotals: Record<string, number> = {}
  rates: LendingMarketRates[] | null = null
  ratesError = ''

  // ratesPending reports whether the public rates are still to come: none
  // read and no failed read. It holds before the first read is asked for,
  // so a page's first paint can already show them loading.
  get ratesPending (): boolean {
    return this.rates === null && this.ratesError === ''
  }

  // pools is the pool's state from this session's last good read, which
  // carries no wallet address, and poolsAt when it was read (ms). A failed
  // read keeps it until expirePools finds it older than POOLS_KEEP_MS.
  pools: LendingPools | null = null
  poolsAt: number | null = null
  poolsError = ''
  // admission is whether money can be taken out now and, if not, the codes
  // of the reasons, from the last lending account read that succeeded; null
  // before one has. A failed read keeps it. It is dropped, with any read on
  // its way, when the account the pair names changes or goes away.
  admission: LendingAdmission | null = null
  // account is the lending account the admission belongs to.
  private account: string | null = null
  // accountGen numbers the account, so that a read for an earlier one is
  // dropped.
  private accountGen = 0
  // accountWatchers counts the views that want the account read whenever a
  // summary naming it is accepted.
  private accountWatchers = 0
  private poolsLoading: Promise<void> | null = null
  private accountLoading: Promise<void> | null = null
  private opList: LendingOp[] = []
  private opsLoaded = false
  private opsWanted = false
  private opsIssued = 0
  private opsApplied = 0
  // dismissedAt holds the operations a dismiss call confirmed, each with the
  // number of the last list read issued before the confirmation. Until a list
  // issued after it is applied, the operation reads as dismissed, so that a
  // list from before the call can't bring back its notice or its button.
  private dismissedAt = new Map<string, number>()
  private opsRetry: ReturnType<typeof setTimeout> | null = null
  private issued = 0
  private applied = 0
  // noted is the number of the last pair request issued before the latest
  // lending note. An answer to a request issued no later than that was asked
  // before the note.
  private noted = 0
  private session = 0
  private inFlight = false
  private again = false
  // refreshing is the pair read under way, which ends once no call asked
  // for another read meanwhile.
  private refreshing: Promise<void> | null = null
  private ratesLoading: Promise<void> | null = null
  private listeners: Record<string, Listener> = {}
  private nextKey = 0

  // reset forgets everything and starts a new session, as when the session
  // ends: the answers to requests issued before it are dropped. Listeners
  // are told, so totals kept outside the store are cleared as well.
  reset (): void {
    this.session++
    this.inUse = false
    this.pair = null
    this.known = null
    this.knownAt = 0
    this.lastComplete = null
    this.lastCash = null
    this.lastCoinTotals = {}
    this.opList = []
    this.opsLoaded = false
    this.opsWanted = false
    this.opsApplied = this.opsIssued
    this.dismissedAt.clear()
    if (this.opsRetry) clearTimeout(this.opsRetry)
    this.opsRetry = null
    // Reads under way belong to the session that ends: none of them makes a
    // read of the new session fresh.
    this.opsPending.clear()
    this.settleFresh()
    this.rates = null
    this.ratesError = ''
    this.ratesLoading = null
    this.pools = null
    this.poolsAt = null
    this.poolsError = ''
    this.poolsLoading = null
    this.admission = null
    this.account = null
    this.accountGen++
    this.accountLoading = null
    this.applied = this.issued
    this.noted = 0
    this.inFlight = false
    this.again = false
    this.refreshing = null
    this.emit()
  }

  // issue numbers a request that returns a pair.
  issue (): number {
    return ++this.issued
  }

  // accept applies the pair a request returned. It is every change of state
  // an answer makes; a lending note's is engage's, and the end of a session's
  // is reset's.
  //
  // An answer is dropped when a later request's answer was already applied,
  // when it is of an earlier session, or when its summary is older than the
  // last one read without an error, an error in between included. A pair
  // with a summary or an error means lending is in use. An absent pair (the
  // user state of a wallet that never used lending), or one with neither (as
  // for a restored wallet whose lookup found no account), means it isn't:
  // the pair is dropped, and nothing more is asked of the server until a
  // lending note. Such an answer to a request issued before the latest note
  // is out of date, since the note says lending is in use: it is dropped, and
  // lending stays in use until the read the note started comes back.
  //
  // Listeners are told unless publish is false, as when the user state the
  // pair came with is not yet in place: the caller then calls emit once it
  // is. accept reports whether the answer was applied.
  accept (seq: number, pf: LendingPair | null | undefined, publish = true): boolean {
    if (seq <= this.applied) return false
    if (pf?.lending && this.known && pf.lending.revision < this.known.revision) return false
    const used = Boolean(pf?.lending || pf?.lendingError)
    if (!used && seq <= this.noted) return false
    this.applied = seq
    const wasInUse = this.inUse
    this.inUse = used
    this.pair = pf && used ? { balances: pf.balances ?? {}, lending: pf.lending ?? null, lendingError: pf.lendingError } : null
    if (pf?.lending && !pf.lendingError) {
      this.known = pf.lending
      this.knownAt = Date.now()
    }
    // A view that asked for the operations before lending was in use gets
    // them now.
    if (this.inUse && !wasInUse) {
      this.reloadOps()
      this.retryOps()
    }
    // An error says nothing of the account; any other pair says which it is.
    if (!this.pair?.lendingError) {
      const mca = this.accountMCA()
      if (mca !== this.account) {
        this.account = mca
        this.admission = null
        this.accountGen++
        this.accountLoading = null
      }
      if (mca && this.accountWatchers > 0) this.fetchAccount()
    }
    if (publish) this.emit()
    return true
  }

  // accountMCA is the lending account the latest pair names: the account of
  // a summary read without an error, while no lookup is pending, or null.
  // In use alone isn't enough: it also covers records that can't be read and
  // a pending lookup.
  accountMCA (): string | null {
    const s = this.pair && !this.pair.lendingError ? this.pair.lending : null
    if (!s?.mca || lookupPending(s)) return null
    return s.mca
  }

  // watchAccount reads the lending account now and each time a summary that
  // names it is accepted, until the returned function is called.
  watchAccount (): () => void {
    this.accountWatchers++
    this.fetchAccount()
    let done = false
    return () => {
      if (done) return
      done = true
      this.accountWatchers--
    }
  }

  // refresh reads a new pair when lending is in use. Calls while a read is
  // in flight are folded into one more read after it. The promise ends
  // once a read issued after the call has been answered, or the session
  // ended.
  refresh (): Promise<void> {
    if (!this.inUse) return Promise.resolve()
    if (this.inFlight && this.refreshing) {
      this.again = true
      return this.refreshing
    }
    this.inFlight = true
    const session = this.session
    const run = async () => {
      try {
        do {
          this.again = false
          const seq = this.issue()
          const r = await getJSON('/api/rhea/portfolio')
          if (session !== this.session) return
          if (r?.ok) this.accept(seq, r.portfolio as LendingPair)
        } while (this.again && this.inUse)
      } finally {
        if (session === this.session) {
          this.inFlight = false
          this.refreshing = null
        }
      }
    }
    this.refreshing = run()
    return this.refreshing
  }

  // engage marks lending as in use after a lending note, and reads the pair
  // and, if a view asked for them, the operations again. A note's own operation
  // is not merged: a list read after it holds it.
  engage (): void {
    this.noted = this.issued
    this.inUse = true
    this.refresh()
    this.reloadOps()
    // A confirmed dismissal marked while lending wasn't in use goes on
    // waiting for a fresh list, as accept does on the same change.
    this.retryOps()
  }

  // resume reads what notes may have changed while the app was in the
  // background.
  resume (): void {
    this.refresh()
    this.reloadOps()
  }

  // balance is an asset's wallet balance from the pair, so that every figure
  // of a total comes from one read. It is undefined when the pair holds none
  // for the asset.
  balance (assetID: number): WalletBalance | undefined {
    return this.pair ? this.pair.balances[assetID] : undefined
  }

  // pairInUse reports whether totals are worked out from the pair: lending is
  // used and a pair has been read.
  pairInUse (): boolean {
    return this.pair !== null && this.state() !== 'none'
  }

  // markets lists the markets of the pair's summary: none while lending
  // isn't used or a restore's lookup is pending, and while the records
  // can't be read (see known).
  markets (): LendingMarket[] {
    const state = this.state()
    if (state === 'none' || state === 'lookup') return []
    return this.pair?.lending?.markets ?? []
  }

  // unlisted names the assets outside the list of lending coins that the
  // lending account holds.
  unlisted (): string[] {
    const state = this.state()
    if (state === 'none' || state === 'lookup') return []
    return this.pair?.lending?.unlisted ?? []
  }

  // state is how the lending side of the total stands. Whether a value is
  // missing from the total is the server's to say: it lists a reason in
  // incomplete whenever a value that matters is unknown.
  state (): LendingState {
    if (!this.inUse) return 'none'
    if (!this.pair) return 'checking'
    if (this.pair.lendingError) return 'error'
    const s = this.pair.lending
    if (!s) return 'none'
    if (lookupPending(s)) return 'lookup'
    if (summaryHoldsNothing(s)) return 'none'
    if (s.checking) return 'checking'
    if ((s.incomplete?.length ?? 0) > 0) return 'incomplete'
    return 'complete'
  }

  // ops lists the stored operations, or null before they are loaded. An
  // operation whose dismissal was confirmed after the list was asked for
  // reads as dismissed (markDismissed).
  get ops (): LendingOp[] | null {
    if (!this.opsLoaded) return null
    if (this.dismissedAt.size === 0) return this.opList
    return this.opList.map(op => this.dismissedAt.has(op.id) && op.outcome === 'active'
      ? { ...op, outcome: 'dismissed', dismissal: op.dismissal ?? true, canDismiss: false }
      : op)
  }

  // sessionID numbers the session, so that work started in one can tell
  // that it ended (reset).
  get sessionID (): number {
    return this.session
  }

  // markDismissed records that the server confirmed a dismissal of the
  // operation, so that it reads as dismissed until a list read issued after
  // now is applied. Until then the list is read again every OPS_RETRY_MS.
  // A confirmation from an earlier session is dropped.
  markDismissed (id: string, session = this.session): void {
    if (session !== this.session) return
    this.dismissedAt.set(id, this.opsIssued)
    this.emit()
    this.retryOps()
  }

  // retryOps reads the operations again after OPS_RETRY_MS while a confirmed
  // dismissal waits for a fresh list. It pauses while lending isn't in use
  // and goes on once it is again (accept).
  private retryOps (): void {
    if (this.opsRetry || this.dismissedAt.size === 0 || !this.inUse) return
    const session = this.session
    this.opsRetry = setTimeout(() => {
      this.opsRetry = null
      if (session !== this.session || this.dismissedAt.size === 0 || !this.inUse) return
      this.readOps()
      this.retryOps()
    }, OPS_RETRY_MS)
  }

  // freshOps reads the operations now and reports whether a list issued no
  // earlier than this read was applied within OPS_READ_TIMEOUT_MS: a list
  // fresher than anything asked for before the call. Any such list counts,
  // whichever read brought it, while this read is still out too. It ends
  // false once no read at or after its own is out and none was applied, at
  // the timeout (after one last look), or when the session ends. It follows
  // the ordering of readOps and never applies a list itself.
  freshOps (): Promise<boolean> {
    if (!this.inUse) return Promise.resolve(false)
    const session = this.session
    const seq = this.readOps()
    return new Promise<boolean>(resolve => {
      const w: FreshWait = {
        seq,
        session,
        end: (fresh: boolean) => {
          clearTimeout(w.timer)
          this.freshWaits.delete(w)
          resolve(fresh)
        },
        timer: setTimeout(() => {
          // A read that never answers is not waited on again.
          this.opsPending.delete(seq)
          w.end(session === this.session && this.opsApplied >= seq)
        }, OPS_READ_TIMEOUT_MS)
      }
      this.freshWaits.add(w)
    })
  }

  // settleFresh ends the fresh reads that a list applied, a read answered
  // or a reset has decided.
  private settleFresh (): void {
    for (const w of Array.from(this.freshWaits)) {
      if (w.session !== this.session) w.end(false)
      else if (this.opsApplied >= w.seq) w.end(true)
      else if (!Array.from(this.opsPending).some(n => n >= w.seq)) w.end(false)
    }
  }

  // loadOps asks for the operations, as a view that lists them does when it
  // opens. They are read now while lending is in use, otherwise as soon as
  // it is. Lending notes and resuming the app read them again afterwards
  // (reloadOps), so a first read that failed is tried again.
  loadOps (): void {
    if (this.opsWanted) return
    this.opsWanted = true
    if (this.inUse) this.readOps()
  }

  // reloadOps reads the operations again if a view asked for them and
  // lending is in use.
  reloadOps (): void {
    if (this.opsWanted && this.inUse) this.readOps()
  }

  // readOps reads the operations list and returns the read's number.
  // Lists are applied in the order their requests were issued, and one of an
  // earlier session is dropped. A list issued after a confirmed dismissal
  // ends what markDismissed holds.
  private readOps (): number {
    const seq = ++this.opsIssued
    const session = this.session
    this.opsPending.add(seq)
    getJSON('/api/rhea/ops').then(r => {
      if (session !== this.session || seq <= this.opsApplied || !r?.ok) return
      // Only a usable list is applied: the number advances with it.
      const ops: unknown = r.ops ?? []
      if (!Array.isArray(ops)) return
      this.opList = (ops as LendingOp[]).filter(o => o?.id)
      this.opsApplied = seq
      // A read issued no later than this one can no longer decide a fresh
      // read, answered or not.
      for (const n of Array.from(this.opsPending)) if (n <= seq) this.opsPending.delete(n)
      this.opsLoaded = true
      for (const [id, mark] of Array.from(this.dismissedAt)) if (seq > mark) this.dismissedAt.delete(id)
      this.emit()
    }).catch(() => {}).finally(() => {
      if (session !== this.session) return
      this.opsPending.delete(seq)
      this.settleFresh()
    })
    return seq
  }

  // opsPending holds the numbers of this session's list reads under way. A
  // read a fresh read stopped waiting for is dropped from it.
  private opsPending = new Set<number>()
  // freshWaits are the fresh reads under way (freshOps).
  private freshWaits = new Set<FreshWait>()

  // subscribe registers a listener for new pairs, operations and rates.
  subscribe (f: Listener): string {
    const k = String(++this.nextKey)
    this.listeners[k] = f
    return k
  }

  unsubscribe (k: string): void {
    delete this.listeners[k]
  }

  emit (): void {
    for (const f of Object.values(this.listeners)) f()
  }

  // fetchRates reads the public rates, as the Cash view does when it opens.
  // The request carries token IDs only, no wallet address.
  // A failed read drops the rates held, so no projection uses them.
  fetchRates (): Promise<void> {
    if (this.ratesLoading) return this.ratesLoading
    const session = this.session
    const p: Promise<void> = getJSON('/api/rhea/rates').then(r => {
      if (session !== this.session) return
      if (r?.ok) {
        this.rates = (r.rates?.markets ?? []) as LendingMarketRates[]
        this.ratesError = ''
      } else {
        this.rates = null
        this.ratesError = typeof r?.msg === 'string' ? r.msg : 'rates unavailable'
      }
      this.emit()
    }).finally(() => { if (this.ratesLoading === p) this.ratesLoading = null })
    this.ratesLoading = p
    return p
  }

  // fetchPools reads the pool's state at a final block: whether it lets
  // money in and out, and how much is free. The request carries no wallet
  // address. A failed read keeps the last good one, as a failed reading
  // does: expirePools drops it once it is old, and the pool is then
  // unknown, which is never taken as paused.
  fetchPools (): Promise<void> {
    if (this.poolsLoading) return this.poolsLoading
    const session = this.session
    const p: Promise<void> = getJSON('/api/rhea/markets').then(r => {
      if (session !== this.session) return
      if (r?.ok && r.markets) {
        this.pools = r.markets as LendingPools
        this.poolsAt = Date.now()
        this.poolsError = ''
      } else {
        this.poolsError = typeof r?.msg === 'string' ? r.msg : 'markets unavailable'
      }
      this.emit()
    }).finally(() => { if (this.poolsLoading === p) this.poolsLoading = null })
    this.poolsLoading = p
    return p
  }

  // fetchAccount reads the lending account for whether money can be taken
  // out now. The read names the wallet's lending account, so it is made only
  // while an accepted summary without an error names one (accountMCA). A
  // failed read leaves admission as it was; an answer for another account,
  // or one that arrives after the account changed, is dropped.
  fetchAccount (): Promise<void> {
    const mca = this.accountMCA()
    if (!mca) return Promise.resolve()
    if (this.accountLoading) return this.accountLoading
    const session = this.session
    const gen = this.accountGen
    const p: Promise<void> = getJSON('/api/rhea/account').then(r => {
      if (session !== this.session || gen !== this.accountGen) return
      if (typeof r?.account?.mca === 'string' && r.account.mca !== mca) return
      const a = r?.ok ? r.account?.admission : undefined
      if (typeof a?.open !== 'boolean') return
      const codes = Array.isArray(a.codes) ? a.codes.filter((c: unknown): c is string => typeof c === 'string') : []
      this.admission = { open: a.open, codes }
      this.emit()
    }).finally(() => { if (this.accountLoading === p) this.accountLoading = null })
    this.accountLoading = p
    return p
  }

  // expirePools drops a pool state read more than POOLS_KEEP_MS before a
  // time, so that the pool is unknown.
  expirePools (now: number) {
    if (this.pools === null || this.poolsAt === null || now - this.poolsAt <= POOLS_KEEP_MS) return
    this.pools = null
    this.poolsAt = null
    this.emit()
  }

  // pool is a market's state at the last pool read, or undefined.
  pool (tokenID: string): LendingPool | undefined {
    return this.pools?.markets.find(m => m.tokenID === tokenID && !m.unavailable)
  }

  // marketRates is a fiat ticker's rates from this session, or undefined.
  marketRates (ticker: string): LendingMarketRates | undefined {
    return this.rates?.find(r => r.symbol === ticker)
  }
}

export const lending = new Lending()

/*
 * Amounts
 */

// conventional converts a market amount in token base units to whole coins,
// or returns null without one.
export function conventional (amount: string | undefined, decimals: number): number | null {
  if (amount === undefined || amount === '') return null
  const n = Number(amount)
  if (!Number.isFinite(n)) return null
  return n / 10 ** decimals
}

// valueOf is a market's value in whole coins, or null when it is withheld or
// was never read.
export function valueOf (m: LendingMarket): number | null {
  if (m.value.status === 'unknown') return null
  return conventional(m.value.amount, m.decimals)
}

// countedValue is what a market adds to a total that may leave part of it
// out, in whole coins: its value, or nothing while the value is unknown or
// a wallet may still count the same money (sourceUnread).
export function countedValue (m: LendingMarket): number {
  return m.sourceUnread === true ? 0 : valueOf(m) ?? 0
}

// lentOf and unlentOf are a market's lent amount and the amount in the
// lending account that isn't lent, in whole coins, or null when not known.
// exactCoins writes an amount in base units as whole coins, exactly, with
// no trailing zeros: what must be typed to ask for it. Amounts of 24
// decimals stay exact.
export function exactCoins (atoms: string, decimals: number): string {
  if (!/^\d+$/.test(atoms)) return ''
  const digits = atoms.replace(/^0+(?=\d)/, '').padStart(decimals + 1, '0')
  const whole = digits.slice(0, digits.length - decimals)
  const frac = digits.slice(digits.length - decimals).replace(/0+$/, '')
  return frac ? `${whole}.${frac}` : whole
}

export function lentOf (m: LendingMarket): number | null {
  if (m.lent.status === 'unknown') return null
  return conventional(m.lent.amount, m.decimals)
}

export function unlentOf (m: LendingMarket): number | null {
  if (m.unlent.status === 'unknown') return null
  return conventional(m.unlent.amount, m.decimals)
}

// lookupPending reports whether a summary is a restored wallet's that is
// still looking for its lending account, or can't reach the servers to, and
// holds nothing else: whether anything is lent isn't known. A lookup that
// found more than one account is listed as incomplete instead.
export function lookupPending (s: LendingSummary): boolean {
  return Boolean(s.lookup?.pending) && summaryHoldsNothing(s)
}

// summaryHoldsNothing reports whether a summary has nothing lent: no lending
// account, no money on its way and nothing the server lists as missing.
export function summaryHoldsNothing (s: LendingSummary): boolean {
  return !s.mca && !s.checking && (s.incomplete?.length ?? 0) === 0 && s.markets.every(m => (m.transit?.length ?? 0) === 0)
}

// marketsFor lists the markets that belong to a ticker group.
export function marketsFor (ticker: string): LendingMarket[] {
  return lending.markets().filter(m => m.fiatTicker === ticker)
}

// marketHeld reports whether a market holds or moves anything: a value or
// either part above zero, or money on its way, or a value missing while the
// server lists the total as incomplete. A value the server doesn't need is
// not money held.
export function marketHeld (m: LendingMarket): boolean {
  return (valueOf(m) ?? 0) > 0 || (lentOf(m) ?? 0) > 0 || (unlentOf(m) ?? 0) > 0 || (m.transit?.length ?? 0) > 0 ||
    (m.value.status === 'unknown' && lending.state() !== 'complete')
}

// oldReadingAt is the time of the oldest reading marked old among the
// markets whose value a total counts, or null when none is old.
export function oldReadingAt (markets: LendingMarket[]): number | null {
  let at: number | null = null
  for (const m of markets) {
    if (m.value.status !== 'old' || valueOf(m) === null || !marketHeld(m)) continue
    const ms = amountTime(m.value)
    if (ms !== null) at = at === null ? ms : Math.min(at, ms)
  }
  return at
}

// amountTime is a lending amount's time in ms, or null.
export function amountTime (a: LendingAmount): number | null {
  if (!a.time) return null
  const ms = Date.parse(a.time)
  return Number.isFinite(ms) && ms > 0 ? ms : null
}

/*
 * What idle money could make
 */

// projectionRate is the rate a projection for a coin uses: the 30-day figure
// measured on chain, and only when it is checked. Cash projects every idle
// dollar at USDC's rate, and an asset view at its own coin's. null without a
// checked figure, and the projection is then left out. This is the one place
// that chooses the rate.
export function projectionRate (ticker: string): number | null {
  const w = lending.marketRates(ticker)?.last30Days
  if (!w || !w.checked || w.unavailable || typeof w.rate !== 'number' || !Number.isFinite(w.rate)) return null
  return w.rate
}

// MONTH_DAYS is the length of the month a projection is given for.
const MONTH_DAYS = 30

// couldMakeMonthly is about what usd dollars could make in a month lent at
// the coin's projection rate, compounded over 30 days, or null without a
// checked rate or with nothing to lend. It is a figure for a sentence, never
// for a balance.
export function couldMakeMonthly (usd: number, ticker: string): number | null {
  return couldMakeOver(usd, ticker, MONTH_DAYS)
}

// couldMakeOver is about what usd dollars could make over a number of days
// at the coin's projection rate, compounded, or null as couldMakeMonthly.
export function couldMakeOver (usd: number, ticker: string, days: number): number | null {
  const rate = projectionRate(ticker)
  if (rate === null || !(usd > 0) || rate <= 0 || !(days > 0)) return null
  const m = usd * Math.expm1(days / 365 * Math.log1p(rate))
  return Number.isFinite(m) && m > 0 ? m : null
}

// currentRate is a coin's current yearly rate from this session's rates, or
// null when this session has none or the server says it is unavailable.
export function currentRate (ticker: string): number | null {
  const r = lending.marketRates(ticker)
  if (!r || r.nowUnavailable) return null
  return r.now && Number.isFinite(r.now.rate) ? r.now.rate : null
}

// fetchLendingRates reads the public rates.
export function fetchLendingRates (): Promise<void> {
  return lending.fetchRates()
}
