import { postJSON } from './http'
import app from './application'
import { WalletTransaction } from './registry'
import { TickerAsset, isVariantActive } from './assets'
import { TxType, TxRowItem, appendTxPage, txKey, variantForTx } from './tx'
import { IntentsSwap, StateExpired, StateDepositFailed, swapIsActive, relateTxToSwaps, tryFetchSwaps } from './intents'
import { QueueTask, RefreshQueue, Timers } from './refresh'

// The Activity feed is the history of every asset with a wallet, newest first,
// read a page at a time from /api/txfeed, with the finished cross-chain swaps
// placed among it. The Gold view keeps a per-ticker merge of its own tickers'
// histories (see classFeed). The helpers here are the framework-free core
// shared by the desktop and mobile views.

export type ActivityFilter = 'all' | 'sent' | 'received' | 'swapped'

// The filter pills partition the common types; everything exotic (approvals,
// bridges, tickets, mixes, ...) shows only under All.
const filterTypes: Record<Exclude<ActivityFilter, 'all'>, number[]> = {
  sent: [TxType.Send, TxType.SelfSend, TxType.SwapOrSend],
  received: [TxType.Receive, TxType.Redeem, TxType.Refund],
  swapped: [TxType.Swap]
}

// feedTypes is the list of types the feed requests: none, meaning all types,
// for All and during a transaction ID search, which turns the filter off.
export function feedTypes (filter: ActivityFilter, query: string): number[] | null {
  if (filter === 'all' || query.trim() !== '') return null
  return filterTypes[filter]
}

// English filter labels, translated at render.
export const activityFilters: { key: ActivityFilter, label: string }[] = [
  { key: 'all', label: 'All' },
  { key: 'sent', label: 'Sent' },
  { key: 'received', label: 'Received' },
  { key: 'swapped', label: 'Swapped' }
]

// effectiveTime orders the Gold view's merged feed; mempool transactions
// (timestamp 0) sort newest.
function effectiveTime (tx: WalletTransaction): number {
  return tx.timestamp === 0 ? Number.MAX_SAFE_INTEGER : tx.timestamp
}

// swapTime is the ordering timestamp for a swap in the Activity feed, in
// seconds (matching WalletTransaction.timestamp).
export function swapTime (s: IntentsSwap): number {
  return Math.floor(new Date(s.createdAt).getTime() / 1000)
}

// FeedEntry is one row of a feed: an on-chain transaction or a completed
// cross-chain swap record. time carries the entry's ordering and bucketing
// timestamp in seconds.
export interface FeedEntry {
  time: number
  tx?: TxRowItem
  swap?: IntentsSwap
}

// swapMatchesQuery reports whether a transaction-ID search hits any of the
// swap's identifying strings: its deposit address or any leg's txid.
function swapMatchesQuery (s: IntentsSwap, q: string): boolean {
  const ids = [s.depositAddress, s.depositTxID ?? '', ...(s.destinationTxs ?? []), ...(s.refundTxs ?? [])]
  return ids.some(id => id.toLowerCase().includes(q))
}

export type Section = 'today' | 'yesterday' | 'week' | 'older'

// English section labels, translated at render.
export const sections: { key: Section, label: string }[] = [
  { key: 'today', label: 'Today' },
  { key: 'yesterday', label: 'Yesterday' },
  { key: 'week', label: 'Earlier this week' },
  { key: 'older', label: 'Older' }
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

// TxSource is one ticker's loaded history, for the Gold view. The ticker
// endpoint serves a ticker group's networks merged and time-ordered from the
// master txdb's ticker index; classFeed merges the per-ticker streams.
export interface TxSource {
  ta: TickerAsset
  txs: WalletTransaction[]
  more: boolean
}

// activeTickers lists the ticker groups with at least one active network.
function activeTickers (): TickerAsset[] {
  return (app.tickerList ?? []).filter(ta => ta.variants.some(isVariantActive))
}

// fetchSources loads the first batch of the history of each active ticker the
// filter keeps. It returns null when any request fails.
export async function fetchSources (batch: number, filter: (ta: TickerAsset) => boolean): Promise<Map<string, TxSource> | null> {
  const next = new Map<string, TxSource>()
  let failed = false
  await Promise.all(activeTickers().filter(filter).map(async ta => {
    const r = await postJSON('/api/txhistoryticker', { ticker: ta.ticker, n: batch, past: true })
    if (!r.ok) {
      failed = true
      return
    }
    next.set(ta.ticker, { ta, txs: r.txs ?? [], more: Boolean(r.moreAvailable) })
  }))
  return failed ? null : next
}

// loadMoreSources fetches the next batch for every source with more history,
// appending in place without repeating rows already loaded. isCurrent is
// checked before each batch is applied, so a superseding refetch can discard
// in-flight batches. It reports whether any source made progress: gained rows,
// or ended on a different row, which moves the next request's cursor even when
// the row count is unchanged. It returns null when any request fails.
export async function loadMoreSources (sources: Map<string, TxSource>, batch: number, isCurrent: () => boolean): Promise<boolean | null> {
  let progressed = false
  let failed = false
  await Promise.all(Array.from(sources.values()).filter(s => s.more).map(async s => {
    const last = s.txs[s.txs.length - 1]
    if (!last) return
    const r = await postJSON('/api/txhistoryticker', {
      ticker: s.ta.ticker,
      n: batch,
      refID: last.id,
      refNetwork: last.networkID,
      past: true
    })
    if (!r.ok) {
      failed = true
      return
    }
    if (!isCurrent()) return
    const before = s.txs.length
    s.txs = appendTxPage(s.txs, r.txs ?? [])
    s.more = Boolean(r.moreAvailable)
    const end = s.txs[s.txs.length - 1]
    if (s.txs.length > before || (end && txKey(end) !== txKey(last))) progressed = true
  }))
  return failed ? null : progressed
}

// anyMore reports whether any source has unfetched history.
function anyMore (sources: Map<string, TxSource>): boolean {
  return Array.from(sources.values()).some(s => s.more)
}

// watermark is the completeness boundary of the merged feed: the newest
// oldest-loaded confirmed timestamp among sources with more history
// server-side. Each source's loaded batch reaches back only to its own
// boundary, so the merge is known-complete only for items at or above the
// newest boundary. Below it, a deeper source may still hold unfetched items
// that belong earlier in the feed, and showing loaded items there would
// misorder the feed and shift rows when the gap is later fetched. A source
// whose entire loaded batch is mempool (oldest has no timestamp) contributes
// no confirmed coverage and is skipped rather than blanking the whole feed.
function watermark (sources: Map<string, TxSource>): number {
  let wm = 0
  for (const s of Array.from(sources.values())) {
    if (!s.more || s.txs.length === 0) continue
    const oldest = s.txs[s.txs.length - 1]
    if (oldest.timestamp === 0) continue
    wm = Math.max(wm, oldest.timestamp)
  }
  return wm
}

// mergeFeed merges the per-ticker streams and the terminal swap records,
// sorts newest first, and drops what lies below the watermark. Active swaps
// are excluded; views pin them above the feed.
function mergeFeed (sources: Map<string, TxSource>, swaps: IntentsSwap[]): FeedEntry[] {
  const entries: FeedEntry[] = []
  for (const s of Array.from(sources.values())) {
    for (const tx of s.txs) {
      const variant = variantForTx(s.ta, tx)
      if (!variant) continue
      entries.push({ time: effectiveTime(tx), tx: { tx, ta: s.ta, variant, swapRelation: relateTxToSwaps(swaps, tx) } })
    }
  }
  for (const s of swaps) {
    if (!swapIsActive(s)) entries.push({ time: swapTime(s), swap: s })
  }
  entries.sort((a, b) => b.time - a.time)
  const wm = watermark(sources)
  return entries.filter(e => {
    if (e.swap) return swapTime(e.swap) >= wm
    const tx = (e.tx as TxRowItem).tx
    return tx.timestamp === 0 || tx.timestamp >= wm
  })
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
export function classFeed (sources: Map<string, TxSource>, swaps: IntentsSwap[], selected: (assetID: number) => boolean, n: number): FeedEntry[] {
  const touches = (s: IntentsSwap) => selected(s.originAssetID) || selected(s.destAssetID)
  const active: FeedEntry[] = swaps.filter(s => swapIsActive(s) && touches(s)).map(s => ({ time: swapTime(s), swap: s }))
  active.sort((a, b) => b.time - a.time)
  const done = mergeFeed(sources, swaps).filter(e => {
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
// It returns null when any request fails.
export async function loadClassFeed (filter: (ta: TickerAsset) => boolean, selected: (assetID: number) => boolean,
  swaps: IntentsSwap[], n: number, batch: number, isCurrent: () => boolean): Promise<Map<string, TxSource> | null> {
  const sources = await fetchSources(batch, filter)
  if (!sources) return null
  for (let i = 0; i < MAX_CLASS_FEED_BATCHES && isCurrent() && anyMore(sources) && classFeed(sources, swaps, selected, n).length < n; i++) {
    if (await loadMoreSources(sources, batch, isCurrent) === null) return null
  }
  return sources
}

// FeedTx is a transaction in the Activity feed with the time the server
// orders it by: its timestamp, or without one its last known time.
export interface FeedTx extends WalletTransaction {
  time: number
}

// FeedPage is one page of the Activity feed. cursor resumes the feed after the
// page, and cursorTime is the time at the cursor: every transaction not yet
// read is at or below it.
export interface FeedPage {
  txs: FeedTx[]
  cursor: string
  cursorTime: number
  more: boolean
}

export interface FeedRequest {
  n: number
  types: number[] | null
  cursor: string
}

// FEED_REFRESH_ROWS is the most rows the server returns in one page, which a
// refresh asks for to read back to its target in few requests, and a search
// asks for to scan the history in few requests.
export const FEED_REFRESH_ROWS = 100

// fetchFeedPage requests one page of the feed, or returns null when the
// request fails.
export async function fetchFeedPage (req: FeedRequest): Promise<FeedPage | null> {
  const body: Record<string, unknown> = { n: req.n, cursor: req.cursor }
  if (req.types) body.types = req.types
  const r = await postJSON('/api/txfeed', body)
  if (!r.ok) return null
  return { txs: r.txs ?? [], cursor: r.cursor ?? '', cursorTime: r.cursorTime ?? 0, more: Boolean(r.more) }
}

// ActivityFeed holds the loaded pages of the Activity feed and keeps them
// current through a RefreshQueue.
//
// Loading more requests the page after the cursor and moves the target, which
// is where the reader's own paging stopped. A refresh requests pages from the
// top until it meets the target, passes the target's time or finds no more
// rows, and then replaces the rows, the cursor, its time and the more flag
// together. Updating rows in place is not enough: a pending row usually moves
// up when it is mined, and can pass from below the cursor to above it, where
// paging never returns it. A refresh can read past the target but never moves
// it, or each refresh would read one page more than the last. Only a load
// sets the target. Until the reader loads more there is none, and a refresh
// reads one page of pageRows, as the first page did. The depth is not
// capped, so rows do not vanish while someone reads them.
//
// loaded is set once a page has been applied since the last start over. A
// later failed refresh keeps it and the rows it holds.
export class ActivityFeed {
  rows: FeedTx[] = []
  cursor = ''
  cursorTime = 0
  more = false
  // loaded is set once a page has been applied since the last start over.
  loaded = false
  queue: RefreshQueue
  // pageRows is the rows a page asks for. A view may change it; each request
  // reads it when it starts.
  pageRows: number
  private types: number[] | null = null
  private target: { cursor: string, time: number } | null = null
  private fetchPage: (req: FeedRequest) => Promise<FeedPage | null>
  private onChange: () => void

  constructor (opts: { pageRows: number, onChange: () => void, fetchPage?: (req: FeedRequest) => Promise<FeedPage | null>, pause?: number, timers?: Timers }) {
    this.pageRows = opts.pageRows
    this.onChange = opts.onChange
    this.fetchPage = opts.fetchPage ?? fetchFeedPage
    this.queue = new RefreshQueue({ refresh: this.refreshTask, load: this.loadTask }, opts.onChange, { pause: opts.pause, timers: opts.timers })
  }

  // startOver drops the loaded rows and the work in progress, and reads the
  // first page of the feed for types: null for all types. It follows a change
  // of filter or of the wallet set.
  startOver (types: number[] | null): void {
    this.queue.reset()
    this.types = types
    this.rows = []
    this.cursor = ''
    this.cursorTime = 0
    this.more = false
    this.loaded = false
    this.target = null
    this.queue.refresh()
    this.onChange()
  }

  private refreshTask: QueueTask = async isCurrent => {
    const target = this.target
    const types = this.types
    let rows: FeedTx[] = []
    let page: FeedPage = { txs: [], cursor: '', cursorTime: 0, more: false }
    for (;;) {
      const p = await this.fetchPage({ n: target ? FEED_REFRESH_ROWS : this.pageRows, types, cursor: page.cursor })
      if (!p) return false
      if (!isCurrent()) return true
      rows = appendTxPage(rows, p.txs)
      page = p
      if (!target || !p.more || p.cursor === target.cursor || p.cursorTime < target.time) break
    }
    this.rows = rows
    this.cursor = page.cursor
    this.cursorTime = page.cursorTime
    this.more = page.more
    this.loaded = true
    return true
  }

  private loadTask: QueueTask = async isCurrent => {
    if (!this.loaded || !this.more) return true
    const p = await this.fetchPage({ n: this.pageRows, types: this.types, cursor: this.cursor })
    if (!p) return false
    if (!isCurrent()) return true
    this.rows = appendTxPage(this.rows, p.txs)
    this.cursor = p.cursor
    this.cursorTime = p.cursorTime
    this.more = p.more
    this.target = { cursor: p.cursor, time: p.cursorTime }
    return true
  }
}

// tickersByAsset maps each asset ID to its ticker group.
function tickersByAsset (): Map<number, TickerAsset> {
  const m = new Map<number, TickerAsset>()
  for (const ta of app.tickerList ?? []) {
    for (const v of ta.variants) m.set(v.assetID, ta)
  }
  return m
}

// feedEntries lists the Activity feed as shown: the loaded transactions in
// server order, with the finished swaps placed among them, filtered by a
// transaction ID search. A transaction whose asset the user interface does
// not know is not shown; it still counted for paging, since the cursor comes
// from the server. A finished swap is shown when its time is later than the
// time at the cursor, or when no more rows exist: at an equal time, a
// transaction on the next page could still belong above it. Transactions come
// before swaps at the same time. A search does not move that boundary. Swaps
// show under All and Swapped, and during a search, and only once a page has
// loaded: before that the boundary is unknown. Active swaps are left out;
// views pin them above the feed.
export function feedEntries (feed: { rows: FeedTx[], cursorTime: number, more: boolean, loaded: boolean }, swaps: IntentsSwap[], filter: ActivityFilter, query: string): FeedEntry[] {
  const q = query.trim().toLowerCase()
  const tickers = tickersByAsset()
  const txs: FeedEntry[] = []
  for (const tx of feed.rows) {
    const ta = tickers.get(tx.assetID)
    const variant = ta ? variantForTx(ta, tx) : undefined
    if (!ta || !variant) continue
    if (q !== '' && !tx.id.toLowerCase().includes(q)) continue
    txs.push({ time: tx.time, tx: { tx, ta, variant, swapRelation: relateTxToSwaps(swaps, tx) } })
  }
  const showSwaps = feed.loaded && (q !== '' || filter === 'all' || filter === 'swapped')
  const done = showSwaps
    ? swaps.filter(s => !swapIsActive(s) && (!feed.more || swapTime(s) > feed.cursorTime) && (q === '' || swapMatchesQuery(s, q)))
      .map(s => ({ time: swapTime(s), swap: s }))
      .sort((a, b) => b.time - a.time)
    : []
  const entries: FeedEntry[] = []
  let i = 0
  for (const e of txs) {
    while (i < done.length && done[i].time > e.time) entries.push(done[i++])
    entries.push(e)
  }
  while (i < done.length) entries.push(done[i++])
  return entries
}

// walletSetKey identifies the set of assets with a wallet, which is the set
// the feed covers.
export function walletSetKey (): string {
  const ids: number[] = []
  for (const ta of app.tickerList ?? []) {
    for (const v of ta.variants) if (isVariantActive(v)) ids.push(v.assetID)
  }
  return ids.sort((a, b) => a - b).join(',')
}

// SwapList holds the cross-chain swap records for a view. A fetched list
// replaces the held one, except for the swaps a note updated after the
// request began: the note's record is newer than the fetch's snapshot. A
// failed request is not an empty list: the last good list stays, and failed
// is set until a request succeeds. loaded is set once any request has.
export class SwapList {
  swaps: IntentsSwap[] = []
  loaded = false
  failed = false
  private gen = 0
  private noted = new Map<string, IntentsSwap>()
  private closed = false
  private onChange: () => void
  private fetcher: () => Promise<IntentsSwap[] | null>

  constructor (onChange: () => void, fetcher: () => Promise<IntentsSwap[] | null> = tryFetchSwaps) {
    this.onChange = onChange
    this.fetcher = fetcher
  }

  // fetch requests the list. An older request still running is discarded.
  // It resolves true once the list is applied, and false when the request
  // failed or was discarded.
  async fetch (): Promise<boolean> {
    const gen = ++this.gen
    this.noted = new Map()
    const fetched = await this.fetcher()
    if (gen !== this.gen || this.closed) return false
    if (fetched === null) {
      this.failed = true
      this.onChange()
      return false
    }
    const noted = this.noted
    this.swaps = [...Array.from(noted.values()), ...fetched.filter(s => !noted.has(s.depositAddress))]
    this.loaded = true
    this.failed = false
    this.onChange()
    return true
  }

  // upsert applies the record an intentsswap note carries.
  upsert (s: IntentsSwap): void {
    this.noted.set(s.depositAddress, s)
    this.swaps = upsertSwap(this.swaps, s)
    this.onChange()
  }

  close (): void {
    this.closed = true
  }
}
