import { postJSON } from './http'
import t from './intl'
import app from './application'
import { WalletTransaction } from './registry'
import { TickerAsset, isVariantActive, networkID } from './assets'
import { TxType, TxRowItem, variantForTx } from './tx'
import { IntentsSwap, StateExpired, StateDepositFailed, swapIsActive, relateTxToSwaps } from './intents'
import { LendingOp } from './lending'
import { claimingOp, listedOps, opClaimsSwap, opMatchesQuery, opOutcome, opTime, opTouches } from './lendingFeed'

// The Activity feed merges each active ticker's transaction history (served
// per ticker, time-ordered, by /api/txhistoryticker) with the persisted
// cross-chain swap records, newest first. The helpers here are the
// framework-free core shared by the desktop and mobile Activity views.

export type ActivityFilter = 'all' | 'sent' | 'received' | 'swapped'

// The filter pills partition the common types; everything exotic (approvals,
// bridges, tickets, mixes, ...) shows only under All.
const filterTypes: Record<Exclude<ActivityFilter, 'all'>, Set<number>> = {
  sent: new Set<number>([TxType.Send, TxType.SelfSend, TxType.SwapOrSend]),
  received: new Set<number>([TxType.Receive, TxType.Redeem, TxType.Refund]),
  swapped: new Set<number>([TxType.Swap])
}

// Filter labels. Each is a thunk called at render, so a language switch
// changes it.
export const activityFilters: { key: ActivityFilter, label: () => string }[] = [
  { key: 'all', label: () => t('All') },
  { key: 'sent', label: () => t('Sent') },
  { key: 'received', label: () => t('Received') },
  { key: 'swapped', label: () => t('Swapped') }
]

// effectiveTime orders the merged feed; mempool transactions (timestamp 0)
// sort newest. A confirmed transaction with no recorded time sorts oldest:
// placing it at the top would present old activity as new.
function effectiveTime (tx: WalletTransaction): number {
  if (tx.timestamp > 0) return tx.timestamp
  return tx.confirmed ? 0 : Number.MAX_SAFE_INTEGER
}

// swapTime is the ordering timestamp for a swap in the Activity feed, in
// seconds (matching WalletTransaction.timestamp).
export function swapTime (s: IntentsSwap): number {
  return Math.floor(new Date(s.createdAt).getTime() / 1000)
}

// FeedEntry is one row of the merged feed: an on-chain transaction, a
// completed cross-chain swap record, or a lending operation. time carries the
// entry's ordering and bucketing timestamp in seconds.
export interface FeedEntry {
  time: number
  tx?: TxRowItem
  swap?: IntentsSwap
  op?: LendingOp
}

// swapMatchesQuery reports whether a transaction-ID search hits any of the
// swap's identifying strings: its deposit address or any leg's txid.
function swapMatchesQuery (s: IntentsSwap, q: string): boolean {
  const ids = [s.depositAddress, s.depositTxID ?? '', ...(s.destinationTxs ?? []), ...(s.refundTxs ?? [])]
  return ids.some(id => id.toLowerCase().includes(q))
}

export type Section = 'today' | 'yesterday' | 'week' | 'older'

// Section labels. Each is a thunk called at render, so a language switch
// changes it.
export const sections: { key: Section, label: () => string }[] = [
  { key: 'today', label: () => t('Today') },
  { key: 'yesterday', label: () => t('Yesterday') },
  { key: 'week', label: () => t('Earlier this week') },
  { key: 'older', label: () => t('Older') }
]

interface SectionBounds {
  todayStart: number
  yesterdayStart: number
  weekStart: number
}

// sectionBounds computes the local calendar boundaries (today, yesterday,
// and the current Monday-based week) once per bucketing pass.
function sectionBounds (): SectionBounds {
  const now = new Date()
  const dayMS = 86400 * 1000
  const todayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  return {
    todayStart,
    yesterdayStart: todayStart - dayMS,
    weekStart: todayStart - ((now.getDay() + 6) % 7) * dayMS
  }
}

// sectionFor buckets a feed timestamp (seconds) by local calendar time.
// Mempool transactions carry MAX_SAFE_INTEGER (see effectiveTime) and so
// land in today; confirmed ones with no recorded time carry 0 and land in
// older.
function sectionFor (time: number, bounds: SectionBounds): Section {
  const ms = time * 1000
  if (ms >= bounds.todayStart) return 'today'
  if (ms >= bounds.yesterdayStart) return 'yesterday'
  if (ms >= bounds.weekStart) return 'week'
  return 'older'
}

// bucketBySection groups feed entries (already newest first) by section,
// preserving order within each.
export function bucketBySection (entries: FeedEntry[]): Map<Section, FeedEntry[]> {
  const buckets = new Map<Section, FeedEntry[]>()
  const bounds = sectionBounds()
  for (const entry of entries) {
    const key = sectionFor(entry.time, bounds)
    const list = buckets.get(key)
    if (list) list.push(entry)
    else buckets.set(key, [entry])
  }
  return buckets
}

// TxSource is one ticker's loaded history. The ticker endpoint serves a
// ticker group's networks merged and time-ordered from the master txdb's
// ticker index; the feed merges the per-ticker streams client-side. (A wallet
// keeping its own history store rather than the master txdb, only xmr today,
// is not visible to the ticker index and so not to this feed.)
export interface TxSource {
  ta: TickerAsset
  txs: WalletTransaction[]
  more: boolean
}

// activeTickers lists the ticker groups with at least one active network.
function activeTickers (): TickerAsset[] {
  return (app.tickerList ?? []).filter(ta => ta.variants.some(isVariantActive))
}

// fetchSources loads the first batch of every active ticker's history, or of
// the active tickers the filter keeps.
export async function fetchSources (batch: number, filter?: (ta: TickerAsset) => boolean): Promise<Map<string, TxSource>> {
  const next = new Map<string, TxSource>()
  const tickers = filter ? activeTickers().filter(filter) : activeTickers()
  await Promise.all(tickers.map(async ta => {
    const r = await postJSON('/api/txhistoryticker', { ticker: ta.ticker, n: batch, past: true })
    if (!r.ok) return
    next.set(ta.ticker, { ta, txs: r.txs ?? [], more: Boolean(r.moreAvailable) })
  }))
  return next
}

// loadMoreSources fetches the next batch for every source with more history,
// appending in place. isCurrent is checked before each batch is applied, so a
// superseding refetch can discard in-flight batches.
export async function loadMoreSources (sources: Map<string, TxSource>, batch: number, isCurrent: () => boolean): Promise<void> {
  await Promise.all(Array.from(sources.values()).filter(s => s.more).map(async s => {
    const last = s.txs[s.txs.length - 1]
    if (!last) return
    const v = variantForTx(s.ta, last)
    if (!v) return
    const r = await postJSON('/api/txhistoryticker', {
      ticker: s.ta.ticker,
      n: batch,
      refID: last.id,
      refNetwork: networkID(v),
      past: true
    })
    if (!r.ok || !isCurrent()) return
    s.txs = s.txs.concat(r.txs ?? [])
    s.more = Boolean(r.moreAvailable)
  }))
}

// anyMore reports whether any source has unfetched history.
export function anyMore (sources: Map<string, TxSource>): boolean {
  return Array.from(sources.values()).some(s => s.more)
}

// watermark is the completeness boundary of the merged feed: the newest
// oldest-loaded confirmed timestamp among sources with more history
// server-side. Each source's loaded batch reaches back only to its own
// boundary, so the merge is known-complete only for items at or above the
// newest boundary. Below it, a deeper source may still hold unfetched items
// that belong earlier in the feed, and showing loaded items there would
// misorder the feed and shift rows when the gap is later fetched. A source's
// boundary is its oldest timestamp in the batch: rows without one (mempool,
// or confirmed with no recorded time) mark no position in history. A source
// with no timestamped row contributes no confirmed coverage and is skipped
// rather than blanking the whole feed.
function watermark (sources: Map<string, TxSource>): number {
  let wm = 0
  for (const s of Array.from(sources.values())) {
    if (!s.more) continue
    let oldest = 0
    for (const tx of s.txs) {
      if (tx.timestamp > 0 && (oldest === 0 || tx.timestamp < oldest)) oldest = tx.timestamp
    }
    wm = Math.max(wm, oldest)
  }
  return wm
}

// mergeFeed merges the per-ticker streams, the terminal swap records and the
// lending operations, sorts newest first, and applies the watermark, filter,
// and txid query. Active swaps and operations under way are excluded; views
// pin them above the feed. A txid search, which hides the pinned list, finds
// an operation under way here. A transaction or swap that is a leg of a
// lending operation is left out: the operation stands for it. Operations are
// listed under All.
export function mergeFeed (sources: Map<string, TxSource>, swaps: IntentsSwap[], filter: ActivityFilter, query: string,
  lendingOps: LendingOp[] = []): FeedEntry[] {
  const ops = listedOps(lendingOps)
  const entries: FeedEntry[] = []
  for (const s of Array.from(sources.values())) {
    for (const tx of s.txs) {
      const variant = variantForTx(s.ta, tx)
      if (!variant) continue
      if (claimingOp(ops, tx, variant.assetID)) continue
      entries.push({ time: effectiveTime(tx), tx: { tx, ta: s.ta, variant, swapRelation: relateTxToSwaps(swaps, tx) } })
    }
  }
  for (const s of swaps) {
    if (!swapIsActive(s) && !opClaimsSwap(ops, s)) entries.push({ time: swapTime(s), swap: s })
  }
  const searching = query.trim() !== ''
  for (const op of ops) {
    if (searching || opOutcome(op) !== 'active') entries.push({ time: opTime(op), op })
  }
  entries.sort((a, b) => b.time - a.time)
  const q = query.trim().toLowerCase()
  // A transaction-ID search overrides the type filter and the watermark: the
  // searcher wants that transaction, whatever its type or position.
  if (q !== '') {
    return entries.filter(e => e.tx
      ? e.tx.tx.id.toLowerCase().includes(q)
      : e.op ? opMatchesQuery(e.op, q) : swapMatchesQuery(e.swap as IntentsSwap, q))
  }
  const wm = watermark(sources)
  return entries.filter(e => {
    if (e.op) return opTime(e.op) >= wm && filter === 'all'
    if (e.swap) {
      if (swapTime(e.swap) < wm) return false
      return filter === 'all' || filter === 'swapped'
    }
    const tx = (e.tx as TxRowItem).tx
    if (effectiveTime(tx) < wm) return false
    return filter === 'all' || filterTypes[filter].has(tx.type)
  })
}

// pinnedSwaps lists the swaps under way that a view pins above its feed:
// those that aren't the leg of a listed lending operation, which stands for
// it.
export function pinnedSwaps (swaps: IntentsSwap[], lendingOps: LendingOp[] | null | undefined): IntentsSwap[] {
  return swaps.filter(s => swapIsActive(s) && !opClaimsSwap(lendingOps, s))
}

// pinnedOps lists the listed lending operations under way, which views pin
// with the swaps.
export function pinnedOps (lendingOps: LendingOp[] | null | undefined): LendingOp[] {
  return listedOps(lendingOps).filter(o => opOutcome(o) === 'active')
}

// mergeSwaps folds a fetched swap list into the current one. The initial
// fetch races the note feed: a live intentsswap upsert can land while the
// GET is in flight, and a blind replace would revert the record to the
// fetch's stale snapshot. Existing (note-delivered) entries win.
export function mergeSwaps (prev: IntentsSwap[], fetched: IntentsSwap[]): IntentsSwap[] {
  const have = new Set(prev.map(s => s.depositAddress))
  return [...prev, ...fetched.filter(s => !have.has(s.depositAddress))]
}

// upsertSwap places an updated swap record (from an intentsswap note) first.
export function upsertSwap (prev: IntentsSwap[], s: IntentsSwap): IntentsSwap[] {
  return [s, ...prev.filter(x => x.depositAddress !== s.depositAddress)]
}

// classFeed is the newest n entries of the feed that touch the assets the
// predicate selects, for a view of one asset class. sources holds only the
// selected tickers' histories, and swaps is the full swap list. A swap
// touching a selected asset stands for its own legs, so a transaction that
// is a leg of any swap is left out: a purchase reads as one swap and not as a
// bare receive from the service's deposit address. Swaps still running come
// first, as the Activity view pins them. Swaps in which nothing moved (an
// expired quote, a failed deposit) are left out. Each source's batch must
// hold at least n entries for the result to be complete; the watermark of
// mergeFeed drops anything below the deepest complete point.
export function classFeed (sources: Map<string, TxSource>, swaps: IntentsSwap[], selected: (assetID: number) => boolean, n: number,
  lendingOps: LendingOp[] = []): FeedEntry[] {
  const touches = (s: IntentsSwap) => selected(s.originAssetID) || selected(s.destAssetID)
  const active: FeedEntry[] = pinnedSwaps(swaps, lendingOps).filter(touches).map(s => ({ time: swapTime(s), swap: s }))
  // Lending operations still under way are pinned with the swaps.
  for (const op of pinnedOps(lendingOps)) if (opTouches(op, selected)) active.push({ time: opTime(op), op })
  active.sort((a, b) => b.time - a.time)
  const done = mergeFeed(sources, swaps, 'all', '', lendingOps).filter(e => {
    if (e.op) return opOutcome(e.op) !== 'active' && opTouches(e.op, selected)
    if (e.swap) return touches(e.swap) && e.swap.state !== StateExpired && e.swap.state !== StateDepositFailed
    return !e.tx?.swapRelation
  })
  return [...active, ...done].slice(0, n)
}

// MAX_CLASS_FEED_BATCHES bounds the batches loadClassFeed fetches after the
// first, so a history made almost entirely of swap legs cannot keep it
// fetching.
const MAX_CLASS_FEED_BATCHES = 10

// loadClassFeed loads the histories of the tickers the filter keeps, batch by
// batch, until classFeed holds n entries or the histories run out. Swap legs
// fold into their swaps, so one batch per ticker can leave fewer than n.
// isCurrent is checked before each batch is applied, as in loadMoreSources.
export async function loadClassFeed (filter: (ta: TickerAsset) => boolean, selected: (assetID: number) => boolean,
  swaps: IntentsSwap[], n: number, batch: number, isCurrent: () => boolean, ops: LendingOp[] = []): Promise<Map<string, TxSource>> {
  const sources = await fetchSources(batch, filter)
  for (let i = 0; i < MAX_CLASS_FEED_BATCHES && isCurrent() && anyMore(sources) && classFeed(sources, swaps, selected, n, ops).length < n; i++) {
    await loadMoreSources(sources, batch, isCurrent)
  }
  return sources
}
