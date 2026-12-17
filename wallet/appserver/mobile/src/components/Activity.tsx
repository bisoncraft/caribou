import { useEffect, useRef, useState } from 'react'
import t from '@caribou/shared/intl'
import { useForceUpdate } from '@caribou/shared/hooks'
import { CoreNote } from '@caribou/shared/registry'
import { TxRowItem } from '@caribou/shared/tx'
import { IntentsSwap, swapIsActive } from '@caribou/shared/intents'
import {
  ActivityFeed, ActivityFilter, FEED_REFRESH_ROWS, SwapList, activityFilters, sections, bucketBySection, feedEntries, feedTypes, walletSetKey
} from '@caribou/shared/activity'
import { watchHistory } from '@caribou/shared/refresh'
import { Icon, RetryLine, Spinner } from './ui'
import { TxRow, SwapRow, TxDetailSheet } from './TxRow'
import RecoverSwapsSheet from './RecoverSwaps'

// Rows each request for more asks for: more than a phone screen holds, so the
// first page fills it and the end of the list is below the fold. A search
// asks for FEED_REFRESH_ROWS, the server's most, to scan the history in fewer
// requests.
const FEED_ROWS = 25

// Activity is the transaction feed: the history of every asset with a wallet,
// newest first, with cross-chain swap records among it, filterable by type and
// searchable by transaction ID. In-flight swaps pin above the feed. More
// history loads as the end of the list scrolls into view.
export default function Activity () {
  const redraw = useForceUpdate()
  const [filter, setFilter] = useState<ActivityFilter>('all')
  const [query, setQuery] = useState('')
  const [detail, setDetail] = useState<TxRowItem | null>(null)
  const [recovering, setRecovering] = useState(false)
  const feedRef = useRef<ActivityFeed | null>(null)
  const swapsRef = useRef<SwapList | null>(null)
  const sentinelRef = useRef<HTMLDivElement | null>(null)

  const types = feedTypes(filter, query)
  const typesRef = useRef(types)
  typesRef.current = types

  // The note handler is registered before the first request, so a store
  // after that request reaches this view as a note.
  useEffect(() => {
    const feed = feedRef.current = new ActivityFeed({ pageRows: FEED_ROWS, onChange: redraw })
    const swapList = swapsRef.current = new SwapList(redraw)
    const stop = watchHistory({
      refresh: () => feed.queue.refresh(),
      socketOpened: () => { swapList.fetch() },
      walletSet: walletSetKey,
      walletSetChanged: () => feed.startOver(typesRef.current),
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
  const searching = query.trim() !== ''
  useEffect(() => {
    if (feedRef.current) feedRef.current.pageRows = searching ? FEED_REFRESH_ROWS : FEED_ROWS
  }, [searching])

  // A change of the types requested starts over: a new filter, or a search
  // that turns the filter off. A change of the search text alone does not.
  const typesKey = JSON.stringify(types)
  useEffect(() => { feedRef.current?.startOver(typesRef.current) }, [typesKey])

  const feed = feedRef.current
  const swapList = swapsRef.current
  const swaps = swapList?.swaps ?? []
  const entries = feed ? feedEntries(feed, swaps, filter, query) : []
  const failed = feed?.queue.failed ?? null
  const swapsFailed = Boolean(swapList?.failed)
  const loading = !feed?.loaded && !failed
  const loadingMore = Boolean(feed?.queue.loading)
  // A failed request stops the automatic loading until a retry.
  const hasMore = Boolean(feed?.loaded && feed.more) && !failed
  // The empty text needs both lists: without the swaps it is not known.
  const knownEmpty = Boolean(feed?.loaded && swapList?.loaded && !feed.more)
  const retry = () => {
    if (swapList?.failed) swapList.fetch()
    if (feed?.queue.failed) feed.queue.retry()
  }

  // Load more when the sentinel below the last row is in view. The observer
  // asks for nothing while a load runs or has failed; it is made again when
  // that load ends and after each page, so a sentinel still in view after a
  // page with few rows to show asks for the next.
  useEffect(() => {
    const el = sentinelRef.current
    if (!el || !hasMore || !feed || loadingMore) return
    const io = new IntersectionObserver(obs => {
      if (feed.queue.loading || feed.queue.failed) return
      if (obs.some(e => e.isIntersecting)) feed.queue.load()
    }, { rootMargin: '200px' })
    io.observe(el)
    return () => io.disconnect()
  }, [hasMore, loadingMore, failed, feed?.cursor, filter, query])

  const buckets = bucketBySection(entries)
  const showActive = query.trim() === '' && (filter === 'all' || filter === 'swapped')
  const activeSwaps = showActive ? swaps.filter(swapIsActive) : []
  const nothingYet = filter === 'all' && query.trim() === '' && swaps.length === 0

  return (
    <div className='scroll'>
      <div className='page'>
        <h1 className='page-title mb14'>{t('Activity')}</h1>
        <label className='field search'>
          <Icon name='search' />
          <input
            type='search'
            placeholder={t('Search transaction ID')}
            aria-label={t('Search transaction ID')}
            value={query}
            onChange={e => setQuery(e.target.value)}
            autoCapitalize='off'
            autoCorrect='off'
            spellCheck={false}
          />
        </label>
        <div className='pills' role='group' aria-label={t('Filter')}>
          {activityFilters.map(f => (
            <button
              key={f.key}
              type='button'
              className={filter === f.key ? 'fp on' : 'fp'}
              aria-pressed={filter === f.key}
              onClick={() => setFilter(f.key)}
            >
              {t(f.label)}
            </button>
          ))}
        </div>

        {loading && <div className='empty'><Spinner large /></div>}

        {(failed || swapsFailed) && <RetryLine onRetry={retry} />}

        {!loading && !failed && knownEmpty && entries.length === 0 && activeSwaps.length === 0 && (
          <div className='empty'>
            <Icon name='bell' className='empty-ico' />
            <div className='mt12'>{nothingYet ? t('No transactions yet.') : t('No transactions found.')}</div>
          </div>
        )}

        {!loading && activeSwaps.length > 0 && (
          <>
            <h2 className='lbl sec-sm'>{t('In progress')}</h2>
            <div className='stack'>{activeSwaps.map(s => <SwapRow key={s.depositAddress} swap={s} />)}</div>
          </>
        )}

        {!loading && sections.map(({ key, label }) => {
          const list = buckets.get(key)
          if (!list) return null
          return (
            <div key={key}>
              <h2 className='lbl sec-sm'>{t(label)}</h2>
              <div className='stack'>
                {list.map(entry => entry.tx
                  ? <TxRow key={`${entry.tx.variant.assetID}:${entry.tx.tx.id}`} item={entry.tx} onOpen={setDetail} showNetwork />
                  : <SwapRow key={(entry.swap as IntentsSwap).depositAddress} swap={entry.swap as IntentsSwap} />)}
              </div>
            </div>
          )
        })}

        {/* Swap-record recovery lives under the Swapped filter, which is
            where a user looks for swaps missing after a seed restore. */}
        {!loading && filter === 'swapped' && !hasMore && (
          <div className='center pt16'>
            <button type='button' className='btn quiet inline' onClick={() => setRecovering(true)}>{t('Recover swaps')}</button>
          </div>
        )}

        {!loading && hasMore && (
          <div ref={sentinelRef} className='empty'>{loadingMore && <Spinner />}</div>
        )}
      </div>

      {detail && <TxDetailSheet assetID={detail.variant.assetID} tx={detail.tx} onClose={() => setDetail(null)} />}
      {recovering && <RecoverSwapsSheet onClose={() => setRecovering(false)} />}
    </div>
  )
}
