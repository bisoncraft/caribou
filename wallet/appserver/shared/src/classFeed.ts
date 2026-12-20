// useClassFeed is the recent activity of one asset class, as the Gold and
// Cash views list it: the newest transactions and swaps that touch the class,
// kept current by transaction and swap notes.

import { useEffect, useRef, useState } from 'react'
import { useForceUpdate } from './hooks'
import app from './application'
import { TickerAsset } from './assets'
import { CoreNote, WalletNote } from './registry'
import { FeedEntry, TxSource, classFeed, loadClassFeed, mergeSwaps, upsertSwap } from './activity'
import { IntentsSwap, fetchSwaps } from './intents'
import { lending } from './lending'

// useClassFeed lists the newest n entries for the tickers the filter keeps
// and the assets selected keeps, fetching each ticker's history in batches of
// batch. The predicates must not change between renders.
export function useClassFeed (filter: (ta: TickerAsset) => boolean, selected: (assetID: number) => boolean, n: number, batch: number): FeedEntry[] {
  const [sources, setSources] = useState<Map<string, TxSource>>(new Map())
  const [swaps, setSwaps] = useState<IntentsSwap[]>([])
  const swapsRef = useRef<IntentsSwap[]>([])
  swapsRef.current = swaps
  const gen = useRef(0)
  const redraw = useForceUpdate()

  useEffect(() => {
    // Histories load until n rows survive the folding of swap legs, which
    // needs the swap list first.
    const load = async (known: IntentsSwap[]) => {
      const g = ++gen.current
      const next = await loadClassFeed(filter, selected, known, n, batch, () => g === gen.current, lending.ops ?? [])
      if (g === gen.current) setSources(next)
    }
    let live = true
    // Lending operations are read only once lending is in use; their notes
    // and loads arrive through the lending store.
    lending.loadOps()
    const lendK = lending.subscribe(redraw)
    fetchSwaps().then(fetched => {
      if (!live) return
      const merged = mergeSwaps(swapsRef.current, fetched)
      setSwaps(merged)
      load(merged)
    })
    // Transaction notes arrive in bursts, so a trailing debounce folds a
    // burst into one refetch, as the Activity view does.
    let debounce = 0
    const noteK = app.registerNoteFeed((note: CoreNote) => {
      if (note.type === 'intentsswap') {
        const s = (note as CoreNote & { swap: IntentsSwap }).swap
        if (s) setSwaps(prev => upsertSwap(prev, s))
        return
      }
      if (note.type !== 'walletnote') return
      if ((note as WalletNote).payload?.route !== 'transaction') return
      window.clearTimeout(debounce)
      debounce = window.setTimeout(() => { load(swapsRef.current) }, 300)
    })
    // Unmounting retires the load in progress, so its remaining history
    // batches are not fetched.
    return () => {
      live = false
      gen.current++
      window.clearTimeout(debounce)
      app.unregisterNoteFeed(noteK)
      lending.unsubscribe(lendK)
    }
  }, [])

  return classFeed(sources, swaps, selected, n, lending.ops ?? [])
}
