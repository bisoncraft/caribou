import { useEffect, useRef, useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { useForceUpdate } from '@caribou/shared/hooks'
import { CoreNote } from '@caribou/shared/registry'
import Spinner from './Spinner'
import TxRow from './TxRow'
import SwapRow from './SwapRow'
import RetryLine from './RetryLine'
import { IntentsSwap, swapIsActive } from '@caribou/shared/intents'
import {
  ActivityFeed, ActivityFilter, FEED_REFRESH_ROWS, SwapList, activityFilters, sections, bucketBySection, feedEntries, feedTypes, walletSetKey
} from '@caribou/shared/activity'
import { watchHistory } from '@caribou/shared/refresh'

// Rows each request for more asks for. A search asks for FEED_REFRESH_ROWS,
// the server's most, to scan the history in fewer requests.
const FEED_ROWS = 25
// Rows shown per display page.
const PAGE_ROWS = 10
// Bound on the requests one press of Next makes: a filter can leave whole
// pages without a row to show.
const MAX_LOADS = 10

export default function Activity () {
  const redraw = useForceUpdate()
  const [paging, setPaging] = useState(false)
  const [filter, setFilter] = useState<ActivityFilter>('all')
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(0)
  const feedRef = useRef<ActivityFeed | null>(null)
  const swapsRef = useRef<SwapList | null>(null)
  // The deposit address of the swap served by the hovered row, so every
  // row belonging to that swap can light up together.
  const [hoverSwap, setHoverSwap] = useState('')

  const types = feedTypes(filter, query)
  const typesRef = useRef(types)
  typesRef.current = types
  const filterRef = useRef(filter)
  filterRef.current = filter
  const queryRef = useRef(query)
  queryRef.current = query
  const searching = query.trim() !== ''
  // pageGenRef counts starts over and changes of the search text. A press of
  // Next that began before one does not move the new list's page.
  const pageGenRef = useRef(0)
  // fillLoadsRef counts the loads made to fill the page shown, up to
  // MAX_LOADS. A new page, a start over or a press of Next clears it.
  const fillLoadsRef = useRef(0)

  // The note handler is registered before the first request, so a store
  // after that request reaches this view as a note.
  useEffect(() => {
    const feed = feedRef.current = new ActivityFeed({ pageRows: FEED_ROWS, onChange: redraw })
    const swapList = swapsRef.current = new SwapList(redraw)
    const stop = watchHistory({
      refresh: () => feed.queue.refresh(),
      socketOpened: () => { swapList.fetch() },
      walletSet: walletSetKey,
      walletSetChanged: () => {
        pageGenRef.current++
        fillLoadsRef.current = 0
        setPage(0)
        feed.startOver(typesRef.current)
      },
      note: (n: CoreNote) => {
        if (n.type !== 'intentsswap') return
        const s = (n as CoreNote & { swap: IntentsSwap }).swap
        if (s) swapList.upsert(s)
      }
    })
    swapList.fetch()
    return () => {
      stop()
      feed.queue.close()
      swapList.close()
    }
  }, [])

  // A search reads pages of the server's most rows. Set before a start over,
  // so its first request uses it.
  useEffect(() => {
    if (feedRef.current) feedRef.current.pageRows = searching ? FEED_REFRESH_ROWS : FEED_ROWS
  }, [searching])

  // A change of the types requested starts over: a new filter, or a search
  // that turns the filter off.
  const typesKey = JSON.stringify(types)
  useEffect(() => {
    feedRef.current?.startOver(typesRef.current)
  }, [typesKey])

  // A change of the search text keeps the loaded feed but returns to the
  // first page and voids a press of Next still loading.
  useEffect(() => {
    pageGenRef.current++
    fillLoadsRef.current = 0
    setPage(0)
  }, [typesKey, query])

  const feed = feedRef.current
  const swapList = swapsRef.current
  const swaps = swapList?.swaps ?? []
  // computeEntries reads the current filter, search and swaps, so a press of
  // Next decides on what is shown when its loads end.
  const computeEntries = () => feed ? feedEntries(feed, swapsRef.current?.swaps ?? [], filterRef.current, queryRef.current) : []

  // nextPage advances the pager, loading more first when the loaded rows
  // cannot fill the next page.
  const nextPage = async () => {
    if (!feed) return
    // A page not yet full fills before the pager moves past it.
    if (pageItems.length < PAGE_ROWS) {
      fillLoadsRef.current = 0
      redraw()
      return
    }
    const gen = pageGenRef.current
    const needed = (curPage + 1) * PAGE_ROWS
    setPaging(true)
    try {
      for (let i = 0; i < MAX_LOADS && computeEntries().length <= needed && feed.more; i++) {
        await feed.queue.load()
        if (gen !== pageGenRef.current || feed.queue.failed === 'load') return
      }
    } finally {
      setPaging(false)
    }
    if (gen === pageGenRef.current && computeEntries().length > needed) {
      fillLoadsRef.current = 0
      setPage(curPage + 1)
    }
  }

  const entries = computeEntries()
  const failed = feed?.queue.failed ?? null
  const swapsFailed = Boolean(swapList?.failed)
  const loading = !feed?.loaded && !failed
  // The empty text needs both lists: without the swaps it is not known.
  const knownEmpty = Boolean(feed?.loaded && swapList?.loaded && !feed.more)
  const retry = () => {
    if (swapList?.failed) swapList.fetch()
    if (feed?.queue.failed) feed.queue.retry()
  }
  // Clamp against shrinkage (refreshes) rather than tracking resets in every
  // state setter.
  const maxPage = Math.max(0, Math.ceil(entries.length / PAGE_ROWS) - 1)
  const curPage = Math.min(page, maxPage)
  const pageItems = entries.slice(curPage * PAGE_ROWS, (curPage + 1) * PAGE_ROWS)
  const hasNext = entries.length > (curPage + 1) * PAGE_ROWS || Boolean(feed?.more)
  const loadingMore = paging || Boolean(feed?.queue.loading)
  const nothingYet = filter === 'all' && query.trim() === '' && swaps.length === 0

  // A page left short by a filter loads more until it is full, the feed ends,
  // a request fails or MAX_LOADS loads were made.
  useEffect(() => {
    if (!feed || !feed.loaded || failed || feed.queue.loading || feed.queue.refreshing || paging) return
    if (pageItems.length >= PAGE_ROWS || !feed.more || fillLoadsRef.current >= MAX_LOADS) return
    fillLoadsRef.current++
    feed.queue.load()
  })

  const buckets = bucketBySection(pageItems)

  // Active swaps pin above the date-bucketed feed whenever their pill is
  // selected; a txid search hides them like everything else it misses.
  const showActive = query.trim() === '' && (filter === 'all' || filter === 'swapped')
  const activeSwaps = showActive ? swaps.filter(swapIsActive) : []

  return (
    <div className="fill-abs overflow-y-auto">
      <div className="view-inner mx-auto w-100">
        <div className="d-flex align-items-center justify-content-between pb-2">
          <div className="d-flex align-items-center form-input-bg br5 activity-search">
            <span className="ico-search fs14 p-2" />
            <input
              type="text"
              value={query}
              placeholder={t('Search transaction ID')}
              onChange={e => { setQuery(e.target.value); setPage(0) }}
            />
          </div>
          <div className="d-flex align-items-center">
            {activityFilters.map(f => (
              <button
                key={f.key}
                type="button"
                className={`filter-pill fs13 grey ms-2 ${filter === f.key ? 'selected' : ''}`}
                onClick={() => { setFilter(f.key); setPage(0) }}
              >
                {t(f.label)}
              </button>
            ))}
          </div>
        </div>

        {loading && <div className="flex-center py-5"><Spinner size={24} /></div>}

        {(failed || swapsFailed) && <RetryLine onRetry={retry} />}

        {!loading && !failed && knownEmpty && entries.length === 0 && activeSwaps.length === 0 && (
          <div className="text-center grey py-5">
            <span className="ico-bell fs28 d-block mb-3" />
            {nothingYet ? t('No transactions yet.') : t('No transactions found.')}
          </div>
        )}

        {!loading && activeSwaps.length > 0 && (
          <div>
            <div className="section-label fs11 grey demi pt-3 pb-2">{t('In progress')}</div>
            {activeSwaps.map(s => (
              <SwapRow
                key={s.depositAddress} swap={s} onSwapHover={setHoverSwap}
                swapHighlight={hoverSwap !== '' && s.depositAddress === hoverSwap}
              />
            ))}
          </div>
        )}

        {!loading && sections.map(({ key, label }) => {
          const list = buckets.get(key)
          if (!list) return null
          return (
            <div key={key}>
              <div className="section-label fs11 grey demi pt-3 pb-2">{t(label)}</div>
              {list.map(entry => entry.tx
                ? (
                  <TxRow
                    key={`${entry.tx.variant.assetID}:${entry.tx.tx.id}`} item={entry.tx} onSwapHover={setHoverSwap}
                    swapHighlight={hoverSwap !== '' && entry.tx.swapRelation?.swap.depositAddress === hoverSwap}
                  />
                  )
                : (
                  <SwapRow
                    key={(entry.swap as IntentsSwap).depositAddress} swap={entry.swap as IntentsSwap} onSwapHover={setHoverSwap}
                    swapHighlight={hoverSwap !== '' && (entry.swap as IntentsSwap).depositAddress === hoverSwap}
                  />
                  ))}
            </div>
          )
        })}

        {/* Swap-record recovery entry point. Lives under the Swapped filter,
            which is where a post-seed-restore user looks for missing swaps. */}
        {!loading && filter === 'swapped' && (
          <div className="flex-center pt-3">
            <button type="button" className="small grey"
              onClick={() => app.setForm({ form: 'recoverswaps', data: {} })}>
              {t('Recover swaps')}
            </button>
          </div>
        )}

        {!loading && (curPage > 0 || hasNext) && (
          <div className="flex-center pt-3">
            <button type="button" className="pager-btn icon-32 p-0 flex-center" aria-label={t('Previous page')}
              onClick={() => setPage(curPage - 1)} disabled={curPage === 0 || loadingMore}>
              <span className="ico-chevron-left fs12" />
            </button>
            <span className="grey fs13 mx-3">{tvar('Page {{ n }}', { n: String(curPage + 1) })}</span>
            <button type="button" className="pager-btn icon-32 p-0 flex-center" aria-label={t('Next page')}
              onClick={nextPage} disabled={!hasNext || loadingMore}>
              {loadingMore ? <Spinner size={12} /> : <span className="ico-chevron-left fs12 mirror-x" />}
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
