import app from './application'
import ws from './ws'
import { CoreNote } from './registry'
import { TickerAsset, networkID } from './assets'

// The history views (Activity, Gold and an asset's page) keep a loaded list
// current with the helpers here. RefreshQueue runs one read at a time, and
// watchHistory says when a read is due. Neither depends on React.

// Timers is the clock the queue waits on, replaceable in tests.
export interface Timers {
  set: (f: () => void, ms: number) => unknown
  clear: (handle: unknown) => void
}

const realTimers: Timers = {
  set: (f, ms) => setTimeout(f, ms),
  clear: handle => clearTimeout(handle as ReturnType<typeof setTimeout>)
}

// REFRESH_PAUSE_MS is the wait, from the end of a refresh, before the refresh
// asked for while it ran. It matches the server's spacing of history notes.
export const REFRESH_PAUSE_MS = 1000

// A QueueTask reads and applies one step: a refresh or a load of more rows.
// It reads the list's state when it starts, not when it was asked for, and
// applies nothing once isCurrent reports false. It resolves false when a
// request failed, leaving the list as it was.
export type QueueTask = (isCurrent: () => boolean) => Promise<boolean>

export type FailedStep = 'refresh' | 'load' | null

// RefreshQueue runs a list's refreshes and loads one at a time. Neither
// cancels the other: each waits for the running one to end.
//
// A refresh asked for while one runs is not started over. A long sync sends a
// note every second, and restarting on each could keep any refresh from
// finishing. The request is kept instead, and one more refresh runs after a
// pause measured from the end of the running one, so a change above the part
// already read is not lost.
//
// A failed step keeps the list and sets failed. Nothing runs again by itself:
// retry runs the failed step, and the next request of either kind runs as
// usual. A failed refresh outranks a failed load and stays until a refresh
// succeeds or the queue is reset: until then a change above the rows read may
// be missing, so loads are released without a request, and a retry reads
// from the top first.
//
// reset discards the work in progress, for a new filter or wallet set. A task
// still running then sees isCurrent report false and applies nothing.
export class RefreshQueue {
  refreshing = false
  loading = false
  failed: FailedStep = null

  private refreshTask: QueueTask
  private loadTask: QueueTask
  private onChange: () => void
  private pause: number
  private timers: Timers
  private gen = 0
  private busy = false
  private closed = false
  private refreshWanted = false
  private pauseHandle: unknown = null
  private loadWaiters: (() => void)[] | null = null

  constructor (tasks: { refresh: QueueTask, load: QueueTask }, onChange: () => void, opts: { pause?: number, timers?: Timers } = {}) {
    this.refreshTask = tasks.refresh
    this.loadTask = tasks.load
    this.onChange = onChange
    this.pause = opts.pause ?? REFRESH_PAUSE_MS
    this.timers = opts.timers ?? realTimers
  }

  // refresh asks for a refresh.
  refresh (): void {
    if (this.closed) return
    this.refreshWanted = true
    this.pump()
  }

  // load asks for more rows. Requests made before the load starts share it.
  // The promise resolves when that load has ended or was discarded.
  load (): Promise<void> {
    if (this.closed) return Promise.resolve()
    return new Promise(resolve => {
      if (this.loadWaiters) this.loadWaiters.push(resolve)
      else this.loadWaiters = [resolve]
      this.pump()
    })
  }

  // retry runs the step that failed. failed stays set until it succeeds.
  retry (): void {
    if (this.failed === 'load') this.load()
    else this.refresh()
  }

  // reset discards the work in progress and all requests not yet started.
  reset (): void {
    this.gen++
    this.busy = false
    this.refreshing = false
    this.loading = false
    this.failed = null
    this.refreshWanted = false
    this.clearPause()
    this.releaseLoads()
  }

  // close resets the queue and refuses further requests.
  close (): void {
    this.reset()
    this.closed = true
  }

  // pending reports whether a refresh is waiting to run.
  pending (): boolean {
    return this.refreshWanted
  }

  private clearPause () {
    if (this.pauseHandle !== null) this.timers.clear(this.pauseHandle)
    this.pauseHandle = null
  }

  private releaseLoads () {
    const waiters = this.loadWaiters ?? []
    this.loadWaiters = null
    for (const w of waiters) w()
  }

  private pump () {
    if (this.busy || this.closed) return
    if (this.loadWaiters) {
      const waiters = this.loadWaiters
      this.loadWaiters = null
      if (this.failed === 'refresh') {
        for (const w of waiters) w()
      } else {
        this.run('load', waiters)
        return
      }
    }
    if (this.refreshWanted && this.pauseHandle === null) {
      this.refreshWanted = false
      this.run('refresh', [])
    }
  }

  private async run (step: 'refresh' | 'load', waiters: (() => void)[]) {
    const gen = this.gen
    const isCurrent = () => gen === this.gen && !this.closed
    this.busy = true
    if (step === 'refresh') this.refreshing = true
    else this.loading = true
    this.onChange()
    let ok = false
    try {
      ok = await (step === 'refresh' ? this.refreshTask : this.loadTask)(isCurrent)
    } catch (err) {
      console.error(`history ${step} error:`, err)
    }
    for (const w of waiters) w()
    if (!isCurrent()) return
    this.busy = false
    this.refreshing = false
    this.loading = false
    if (!ok) {
      this.failed = step
      // A failed refresh does not repeat by itself.
      if (step === 'refresh') this.refreshWanted = false
    } else if (this.failed === step) {
      this.failed = null
    }
    if (ok && step === 'refresh' && this.refreshWanted) {
      this.pauseHandle = this.timers.set(() => {
        this.pauseHandle = null
        this.pump()
      }, this.pause)
    }
    this.onChange()
    this.pump()
  }
}

// xmrAssetID is Monero's asset ID.
const xmrAssetID = 128

// followsHistoryNotes reports whether a ticker's history is kept in the
// master transaction database, which the history notes report on. Monero
// keeps its own, so its page is left out of every refresh trigger, and keeps
// reading on its own wallet's transaction notes. Reading its history while it
// syncs is not safe, so refreshing it for other wallets' changes would repeat
// an unsafe read every second.
export function followsHistoryNotes (ta: TickerAsset): boolean {
  return !ta.variants.some(v => v.assetID === xmrAssetID)
}

// historyNetworks lists the networks whose history notes concern a ticker's
// page. A token's history is stored under its parent chain, so a token page
// also follows other changes on that chain.
export function historyNetworks (ta: TickerAsset): number[] {
  return Array.from(new Set(ta.variants.map(networkID)))
}

// HistoryChangedNote reports the networks whose stored history changed.
export interface HistoryChangedNote extends CoreNote {
  networks: number[]
}

// WatchEnv is what watchHistory listens to, replaceable in tests.
export interface WatchEnv {
  registerNoteFeed: (f: (n: CoreNote) => void) => string
  unregisterNoteFeed: (k: string) => void
  socketOpen: () => boolean
  onSocketOpen: (f: () => void) => () => void
  doc: Document
}

const realEnv = (): WatchEnv => ({
  registerNoteFeed: f => app.registerNoteFeed(f),
  unregisterNoteFeed: k => app.unregisterNoteFeed(k),
  socketOpen: () => ws.isOpen(),
  onSocketOpen: f => ws.onOpen(f),
  doc: document
})

export interface HistoryWatch {
  // refresh is called when the list should be read again.
  refresh: () => void
  // networks, when given, limits the notes followed to those listing one of
  // these networks. Without it, every history note is followed.
  networks?: number[]
  // socketOpened is called once, with refresh, on the first opening of the
  // socket after the watch began, when the socket was not open then.
  socketOpened?: () => void
  // walletSet and walletSetChanged start the list over when the set of
  // wallets changes. Removing a wallet stores nothing, so no history note
  // reports it. walletSet is compared after every note.
  walletSet?: () => string
  walletSetChanged?: () => void
  // note receives every note, for a view's other updates.
  note?: (n: CoreNote) => void
}

// watchHistory calls w.refresh when the list may have changed: on a history
// note, on the first opening of the socket, and when a hidden page becomes
// visible again. A note handler registered before the first request misses
// no store. A store that lands before the socket is up sends a note no one
// receives, which the opening covers; a view that starts with the socket
// already open needs no such cover. A visible page covers a note dropped
// while hidden. A reconnect needs nothing here: the application reloads the
// whole page then. It returns the function that stops watching.
export function watchHistory (w: HistoryWatch, env: WatchEnv = realEnv()): () => void {
  const follows = (n: HistoryChangedNote) => {
    if (!w.networks) return true
    const nets = new Set(n.networks ?? [])
    return w.networks.some(id => nets.has(id))
  }
  let walletSet = w.walletSet?.()
  const noteK = env.registerNoteFeed((n: CoreNote) => {
    if (w.walletSet) {
      const next = w.walletSet()
      if (next !== walletSet) {
        walletSet = next
        w.walletSetChanged?.()
      }
    }
    if (n.type === 'history' && follows(n as HistoryChangedNote)) w.refresh()
    w.note?.(n)
  })
  let stopOpen: (() => void) | null = null
  if (!env.socketOpen()) {
    stopOpen = env.onSocketOpen(() => {
      stopOpen?.()
      stopOpen = null
      w.socketOpened?.()
      w.refresh()
    })
  }
  const visible = () => {
    // visibilitychange also fires when the page is hidden.
    if (env.doc.visibilityState === 'visible') w.refresh()
  }
  env.doc.addEventListener('visibilitychange', visible)
  return () => {
    env.unregisterNoteFeed(noteK)
    stopOpen?.()
    env.doc.removeEventListener('visibilitychange', visible)
  }
}
