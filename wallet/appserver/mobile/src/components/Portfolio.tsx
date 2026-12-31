import { useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import Doc from '@caribou/shared/doc'
import { useForceUpdate, useCoreSubscriptions } from '@caribou/shared/hooks'
import { TickerAsset, coinTotalNote, compareByFiatValue, isVariantActive } from '@caribou/shared/assets'
import CoinLogo from '@caribou/shared/components/CoinLogo'
import GoldGlyph from '@caribou/shared/components/GoldGlyph'
import CashGlyph from '@caribou/shared/components/CashGlyph'
import { useGoldUnit } from '@caribou/shared/goldTrade'
import { goldCard } from '@caribou/shared/goldView'
import { cashCard } from '@caribou/shared/cashView'
import { earnCard, totalView } from '@caribou/shared/earnView'
import { unpricedValue } from '@caribou/shared/totals'
import { useNav } from '../nav'
import { Icon, Spinner } from './ui'
import AddAssetsSheet from './AddAssetsSheet'

// syncProgress returns the sync fraction (0-1) of a ticker's primary wallet
// while it is syncing, or null once it is synced or has no wallet. The
// primary is the native (non-token) variant when there is one.
export function syncProgress (ta: TickerAsset): number | null {
  const primary = ta.variants.find(v => !v.token) ?? ta.variants[0]
  const w = primary ? app.user?.assets[primary.assetID]?.wallet : undefined
  if (!w || w.synced) return null
  return w.syncProgress ?? 0
}

// AssetActions is the row of round Receive / Send / Swap buttons.
export function AssetActions ({ ticker, swapDisabled }: { ticker?: string, swapDisabled?: boolean }) {
  const nav = useNav()
  return (
    <nav className='actions' aria-label={t('Actions')}>
      <button type='button' className='act' onClick={() => nav.push({ kind: 'receive', ticker })}>
        <span className='disc'><Icon name='qrcode' /></span>{t('Receive')}
      </button>
      <button type='button' className='act' onClick={() => nav.push({ kind: 'send', ticker })}>
        <span className='disc'><Icon name='send' /></span>{t('Send')}
      </button>
      <button type='button' className='act' disabled={swapDisabled} onClick={() => nav.push({ kind: 'swap', ticker })}>
        <span className='disc'><Icon name='swap' /></span>{t('Swap')}
      </button>
    </nav>
  )
}

function AssetListRow ({ ta }: { ta: TickerAsset }) {
  const nav = useNav()
  const rate = ta.xcRate ?? 0
  const sync = syncProgress(ta)
  const nets = ta.variants.filter(isVariantActive).length
  // While the coin's total isn't complete, the row shows the figure the rule
  // gives, or none, with a note in place of the price line: there is no room
  // for it under the figure.
  const shown = ta.shownTotal
  const note = coinTotalNote(ta)
  const sub = [rate > 0 ? Doc.formatUSD(rate) : '']
  if (nets > 1) sub.push(tvar('{{ n }} networks', { n: String(nets) }))
  return (
    <button type='button' className='row tappable' onClick={() => nav.push({ kind: 'asset', ticker: ta.ticker })}>
      <CoinLogo ticker={ta.ticker} alt='' className='coin' />
      <div className='grow'>
        <div className='t1 name-line'>
          <span className='ellipsis'>{ta.name}</span>
          {sync !== null && <Spinner gold small />}
        </div>
        {sync !== null
          ? <div className='t2 gold demi fs12'>{tvar('syncing_pct', { pct: String(Math.round(sync * 100)) })}</div>
          : <div className='t2'>{note || sub.filter(Boolean).join(' · ') || ta.ticker}</div>}
      </div>
      {shown !== null && (
        <div className='num'>
          <div className='t1'>{rate > 0 ? Doc.formatUSD(shown * rate) : unpricedValue()}</div>
          <div className='t2 mono'>{`${Doc.formatConventionalValue(shown, ta.precision)} ${ta.ticker}`}</div>
        </div>
      )}
    </button>
  )
}

// CashCard opens the cash screen: with cash, the names of the dollar coins
// held, their value and their share of the portfolio; with none, a plain
// "None yet" that opens the no-cash screen. A dollar wallet that is not
// connected, or has reported no amount, replaces the share (or "None yet")
// with a warning, and one still syncing with nothing held yet replaces
// "None yet" with "Syncing".
export function CashCard () {
  const nav = useNav()
  const c = cashCard()
  return (
    <button type='button' className='row tappable' onClick={() => nav.push({ kind: 'cash' })}>
      <span className='cash-disc' aria-hidden='true'><CashGlyph /></span>
      <div className='grow'>
        <div className='t1'>{t('Cash')}</div>
        {c.missing
          ? <div className='t2 warncolor'>{c.missing}</div>
          : <div className='t2 ellipsis'>{c.names || (c.note ? '' : t('None yet'))}</div>}
      </div>
      {(c.usd || c.note) && (
        <div className='num'>
          {c.usd && <div className='t1 mono'>{c.usd}</div>}
          {c.note
            ? <div className={c.warn ? 't2 warncolor' : 't2'}>{c.note}</div>
            : c.share && <div className='t2 mono'>{c.share}</div>}
        </div>
      )}
      <Icon name='chevron-left' className='chev' />
    </button>
  )
}

// EarnCard opens the Earn screen. With lending in use it shows the lent
// money: the amount, the rate when this session has read it, and the
// interest so far. Before that it shows only what Earn is, with no figure:
// the Portfolio fetches no rates. It is listed with Cash and Gold whenever
// the portfolio lists anything: an empty portfolio has nothing to lend.
export function EarnCard () {
  const nav = useNav()
  const c = earnCard()
  if (!c) {
    return (
      <button type='button' className='row tappable' onClick={() => nav.push({ kind: 'earn' })}>
        <span className='earn-disc' aria-hidden='true'><Icon name='arrow-up-right' /></span>
        <div className='grow'>
          <div className='t1'>{t('Earn')}</div>
          <div className='t2 ellipsis'>{t('Interest on your idle cash')}</div>
        </div>
        <Icon name='chevron-left' className='chev' />
      </button>
    )
  }
  return (
    <button type='button' className='row tappable' onClick={() => nav.push({ kind: 'earn' })}>
      <span className='earn-disc' aria-hidden='true'><Icon name='arrow-up-right' /></span>
      <div className='grow'>
        <div className='t1'>{t('Earn')}</div>
        <div className={c.note ? 't2 warncolor ellipsis' : 't2 ellipsis'}>
          {c.note || [c.amount, c.rate].filter(Boolean).join(' ')}
        </div>
        {!c.note && c.unlent && <div className='t2 ellipsis'>{c.unlent}</div>}
        {c.age && <div className='t2 ellipsis'>{c.age}</div>}
      </div>
      {c.interest && (
        <div className='num'>
          <div className='t1 mono pos'>{c.interest}</div>
          <div className='t2'>{c.interestLabel}</div>
        </div>
      )}
      {!c.interest && c.note && c.amount && (
        <div className='num'><div className='t1 mono'>{c.amount}</div></div>
      )}
      <Icon name='chevron-left' className='chev' />
    </button>
  )
}

// GoldCard opens the gold screen: with gold, the names of the tokens held,
// the weight in the chosen unit and its value, or the weight alone without a
// price; with none, a plain "None yet" that opens the no-gold screen.
export function GoldCard () {
  const nav = useNav()
  const [unit] = useGoldUnit()
  const c = goldCard(unit)
  return (
    <button type='button' className='row tappable' onClick={() => nav.push({ kind: 'gold' })}>
      <span className='gold-badge' aria-hidden='true'><GoldGlyph filled /></span>
      <div className='grow'>
        <div className='t1'>{t('Gold')}</div>
        <div className='t2 ellipsis'>{c.names || t('None yet')}</div>
      </div>
      {c.weight && (
        <div className='num'>
          <div className='t1 mono metal'>{c.weight}</div>
          {c.usd && <div className='t2 mono'>{c.usd}</div>}
        </div>
      )}
      <Icon name='chevron-left' className='chev' />
    </button>
  )
}

// Portfolio is the home tab: total value, the Receive / Send / Swap actions,
// the Cash and Gold cards, and the list of held assets sorted by fiat value.
export default function Portfolio () {
  const redraw = useForceUpdate()
  const [adding, setAdding] = useState(false)

  useCoreSubscriptions({
    onBalance: redraw,
    onRate: redraw,
    onNote: (n) => {
      switch (n.type) {
        case 'walletstate':
        case 'walletconfig':
        case 'walletsync':
        case 'balance':
          redraw()
      }
    }
  }, [redraw])

  const totals = app.portfolioTotals()
  // A group with money lent but no wallet still has a row.
  const walletAssets = (app.tickerList ?? []).filter(ta => ta.hasWallets || ta.hasLending).sort(compareByFiatValue)
  const view = totalView(totals)
  // No share is given of a total that isn't complete.
  const lockedPct = totals.rule.shares && totals.available + totals.locked > 0
    ? Math.round(totals.locked / (totals.available + totals.locked) * 100)
    : 0

  return (
    <div className='scroll'>
      <header className='home-head'>
        <span className='mark' role='img' aria-label='Caribou' />
      </header>

      {totals.numWallets === 0 && !totals.hasLending
        ? (
          <section className='hero'>
            <div className='hero-empty'>{t('No assets yet')}</div>
            <div className='hero-sub'>{t('Activate an asset to get started.')}</div>
            <button type='button' className='btn mt24' onClick={() => setAdding(true)}>
              <Icon name='add' />{t('Add assets')}
            </button>
          </section>
          )
        : (
          <>
            <section className='hero' aria-label={t('Total value')}>
              <span className='lbl'>{t('Total value')}</span>
              {view.usd !== null
                ? <div className='hero-val'>{Doc.formatUSD(view.usd)}</div>
                : <div className='hero-note'>{view.note}</div>}
              {view.usd !== null && view.note && <div className='hero-sub'>{view.note}</div>}
              <div className='hero-sub'>
                {tvar('{{ amt }} available', { amt: Doc.formatUSD(totals.available) })}
                {lockedPct > 0 && <> · {tvar('{{ pct }}% locked', { pct: String(lockedPct) })}</>}
              </div>
              {view.transit && <div className='hero-sub'>{view.transit}</div>}
            </section>
            <AssetActions />
            <section aria-label={t('Cash and gold')} className='pt24'>
              <div className='list gutter'>
                <CashCard />
                <EarnCard />
                <GoldCard />
              </div>
            </section>
            <div className='sec-row home-sec'>
              <h2 className='lbl'>{t('Assets')}</h2>
              <button type='button' className='link add-link' onClick={() => setAdding(true)}>
                <Icon name='add' />{t('Add assets')}
              </button>
            </div>
            <div className='list gutter'>
              {walletAssets.map(ta => <AssetListRow key={ta.ticker} ta={ta} />)}
            </div>
            <div className='pt24' />
          </>
          )}

      {adding && <AddAssetsSheet onClose={() => setAdding(false)} />}
    </div>
  )
}
