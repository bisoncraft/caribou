import { ReactNode, useEffect, useRef, useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { IntentsSwap } from '@caribou/shared/intents'
import { FormData } from '@caribou/shared/registry'
import { CASH_TICKER, CashHolding, CashRow, OtherCoins, cashTradeReady, confirmCashWallet, otherCoins } from '@caribou/shared/cash'
import {
  AddOption, CashFeedRow, CashSplit, EarnRow, aboutIssuers, aboutSlip, aboutSlipLead, cashActivateLabels, cashIntro, cashSplit,
  currentNote, earnRows, emptyHero, goodFor, heroAmounts, heroNote, idleCard, idleLine, lendingNote, receiveOption, rowAmounts,
  rowNetwork, rowNotes, rowState, shareLine, splitNote, syncingNote, tradeOption, transitNote, unpricedNote, useCashFeed, useCashScreen
} from '@caribou/shared/cashView'
import AssetLogo from './AssetLogo'
import CoinLogo from '@caribou/shared/components/CoinLogo'
import Spinner from './Spinner'
import { openOpDetail } from './OpRow'

/*
 * Openers
 */

export function openAddCash (): void {
  app.setForm({ form: 'addcash', data: {} })
}

// CashNext is what a dollar-coin setup leads on to: a trade for dollars or
// a request for them.
export type CashNext = 'trade' | 'receive'

function nextForm (next: CashNext): FormData {
  return next === 'trade'
    ? { form: 'swap', data: { ticker: CASH_TICKER, tickerSide: 'buy' } }
    : { form: 'receive', data: { ticker: CASH_TICKER } }
}

// openCashNext opens the swap form with the dollar coin on the receiving
// side, or Receive for it. Without a wallet for the coin it is set up first:
// the swap form cannot deliver to a coin without one, and Receive offers
// only networks with one. The setup returns to the Add cash dialog, which
// checks that the wallet exists before going on.
function openCashNext (next: CashNext): void {
  if (cashTradeReady()) {
    app.setForm(nextForm(next))
    return
  }
  app.setForm({
    form: 'activateasset',
    data: { ticker: CASH_TICKER, returnTo: { form: 'addcash', data: { then: next } }, labels: cashActivateLabels(next) }
  })
}

export const openCashTrade = (): void => openCashNext('trade')
export const openCashReceive = (): void => openCashNext('receive')

function openReceive (ticker: string, assetID: number): void {
  app.setForm({ form: 'receive', data: { ticker, assetID } })
}

// openSend opens the send form for a ticker, on one network when assetID is
// given.
function openSend (ticker: string, assetID?: number): void {
  app.setForm({ form: 'send', data: { ticker, assetID } })
}

/*
 * The view
 */

export default function Cash () {
  const { holding, other } = useCashScreen()
  return (
    <div className="overflow-y-auto fill-abs">
      <div className="view-inner mx-auto w-100">
        {holding.hasCash
          ? <CashHeld holding={holding} />
          : <CashEmpty holding={holding} other={other} />}
      </div>
    </div>
  )
}

function CashHeld ({ holding }: { holding: CashHolding }) {
  const hero = heroAmounts(holding)
  const note = heroNote(holding)
  const split = cashSplit(holding)
  const idle = split ? null : idleCard(holding)
  const lendNote = lendingNote(holding)
  const transit = transitNote(holding)
  const earn = earnRows(holding)
  const share = shareLine(holding)
  const unpriced = unpricedNote(holding)
  const networks = splitNote(holding)
  const current = currentNote(holding)
  const send = holding.ready[0]
  return (
    <>
      <header className="d-flex align-items-end justify-content-between cash-wrap">
        <div className="cash-intro">
          <h1 className="fs28 demi m-0">{t('Cash')}</h1>
          <p className="grey fs16 mt-2 mb-0">{cashIntro(true)}</p>
        </div>
        <div className="d-flex align-items-center">
          <button type="button" className="demi px-4 py-2" onClick={openAddCash}>{t('Add cash')}</button>
          <button type="button" className="demi px-4 py-2 ms-2" disabled={!send} onClick={() => { if (send) openSend(send.ticker) }}>{t('Send')}</button>
        </div>
      </header>

      <section aria-label={t('Cash held')} className="cash-card p-4 mt-4">
        <div className="d-flex cash-wrap">
          <div className="cash-half">
            <div className="section-label fs11 grey demi">{t('You have')}</div>
            {hero.usd !== null
              ? (
                <div className="d-flex align-items-baseline cash-wrap mt-1">
                  <span className="cash-numeral mono fs50 demi">{hero.usd}</span>
                  <span className="fs16 grey">{t('in cash')}</span>
                </div>
                )
              : hero.coins.length > 0
                ? hero.coins.map(c => <div key={c} className="cash-numeral mono fs28 demi mt-1">{c}</div>)
                : <div className="fs24 grey mt-1">{note}</div>}
            {hero.usd !== null && note && <div className="grey fs14 mt-1">{note}</div>}
            {share && <div className="grey mt-1">{share}</div>}
          </div>
          {idle && (
            <div className="cash-idle p-4">
              <div className="fs16 demi">{idle.head}</div>
              <div className="d-flex align-items-baseline mt-1">
                <span className="mono fs42 demi accent-green me-2">{idle.amount}</span>
                <span className="fs18 demi">{idle.per}</span>
              </div>
              <p className="grey mt-1 mb-0">{idle.line}</p>
              <button type="button" className="feature demi px-4 py-2 mt-3" onClick={() => app.loadPage('earn')}>{t('Earn interest')}</button>
            </div>
          )}
        </div>
        {split && <Split split={split} idle={idleLine(holding)} />}
        {lendNote && <p className="warncolor fs14 mt-3 mb-0">{lendNote}</p>}
        {transit && <p className="grey fs14 mt-3 mb-0">{transit}</p>}
        {current && <p className="warncolor fs14 mt-3 mb-0">{current}</p>}
        {unpriced && <p className="warncolor fs14 mt-3 mb-0">{unpriced}</p>}
        {holding.syncing && <p className="grey fs14 mt-2 mb-0">{syncingNote()}</p>}
      </section>

      <section aria-label={t('Your dollars')} className="mt-5">
        <table className="asset-table w-100">
          <thead>
            <tr className="asset-table-header">
              <th className="asset-th-asset section-label cash-th-name">{t('Your dollars')}</th>
              <th className="asset-th-asset" aria-label={t('State')} />
              <th className="asset-th-num section-label">{t('Amount')}</th>
              <th className="asset-row-actions" aria-label={t('Actions')} />
            </tr>
          </thead>
          <tbody>
            {earn.map(r => <LendingRow key={r.key} r={r} />)}
            {holding.rows.map(r => <Row key={r.assetID} r={r} state={rowState(r, holding)} />)}
          </tbody>
        </table>
        {networks && <p className="grey fs13 mt-3 mx-2 mb-0">{networks}</p>}
      </section>

      <Recent />
      <About />
    </>
  )
}

// Split is the hero's division of the cash into the money ready to use and
// the money earning interest. The earning part leads to the Earn view; the
// dialogs that put money to work come later.
function Split ({ split, idle }: { split: CashSplit, idle: string }) {
  return (
    <>
      {split.readyPct !== null && split.earningPct !== null && (
        <div role="img" className="cash-split d-flex mt-4 fs12 demi"
          aria-label={tvar('{{ ready }}% ready to use, {{ earning }}% earning', { ready: String(split.readyPct), earning: String(split.earningPct) })}>
          <div className="cash-split-ready d-flex align-items-center px-2 me-1" style={{ flex: `${split.readyPct} 1 0` }}>{split.readyPct}%</div>
          <div className="cash-split-earning d-flex align-items-center px-2" style={{ flex: `${split.earningPct} 1 0` }}>{split.earningPct}%</div>
        </div>
      )}
      <div className="d-flex cash-wrap mt-3">
        <SplitPart swatch="" label={t('Ready to use')} amount={split.ready}>
          {idle && <div className="grey mt-1">{idle}</div>}
        </SplitPart>
        <SplitPart swatch="earning" label={t('Earning interest')} amount={split.earning}>
          {split.interestSince && <div className="grey mt-1"><span className="accent-green demi">{split.interestSince}</span></div>}
          <button type="button" className="demi px-3 py-1 mt-3" onClick={() => app.loadPage('earn')}>{t("See what it's making")}</button>
        </SplitPart>
      </div>
      {split.unlent && <p className="grey fs14 mt-3 mb-0">{split.unlent}</p>}
    </>
  )
}

function SplitPart ({ swatch, label, amount, children }: { swatch: string, label: string, amount: string, children: ReactNode }) {
  return (
    <div className="cash-half">
      <div className="d-flex align-items-center grey">
        <span className={`cash-swatch me-2 ${swatch}`} aria-hidden="true" />{label}
      </div>
      <div className="mono fs26 demi mt-1">{amount}</div>
      {children}
    </div>
  )
}

// LendingRow is a row for lent money, money in the lending account, or money
// on its way. Taking money out is part of the Earn dialogs, which come later.
function LendingRow ({ r }: { r: EarnRow }) {
  return (
    <tr className="asset-row">
      <td className="asset-row-asset">
        <div className="d-flex align-items-center">
          {r.assetID !== null
            ? <AssetLogo assetID={r.assetID} ticker={r.ticker} className="icon-32" />
            : <CoinLogo ticker={r.ticker} className="icon-32" />}
          <div className="ms-2">
            <div className="demi">{r.name}</div>
            <div className="grey fs12">{r.sub}</div>
          </div>
        </div>
      </td>
      <td>
        <div className={r.stateEarning ? 'fs14 demi accent-green' : 'fs12 grey'}>{r.stateBusy && <Spinner size={10} quiet className="me-1" />}{r.state}</div>
        {r.notes.map(n => <div key={n.text} className={`fs12 ${n.warn ? 'warncolor' : 'grey'}`}>{n.busy && <Spinner size={10} quiet className="me-1" />}{n.text}</div>)}
      </td>
      <td className="asset-row-num">
        <div className="mono">{r.main}</div>
        {r.detail && <div className={r.detailGain ? 'accent-green fs12' : 'grey fs12'}>{r.detail}</div>}
      </td>
      <td className="asset-row-actions" />
    </tr>
  )
}

function Row ({ r, state }: { r: CashRow, state: string }) {
  const amounts = rowAmounts(r)
  const notes = rowNotes(r)
  return (
    <tr className="asset-row pointer hoverbg" onClick={() => app.loadPage(`asset/${r.ticker}`)}>
      <td className="asset-row-asset">
        <div className="d-flex align-items-center">
          <AssetLogo assetID={r.assetID} ticker={r.ticker} className="icon-32" />
          <div className="ms-2">
            <div className="demi">{r.name}</div>
            <div className="grey fs12">{rowNetwork(r)}</div>
          </div>
        </div>
      </td>
      <td>
        {notes.length === 0 && state && <div className="fs12 grey">{state}</div>}
        {notes.map(n => <div key={n.text} className={`fs12 ${n.warn ? 'warncolor' : 'grey'}`}>{n.text}</div>)}
      </td>
      <td className="asset-row-num">
        <div className="mono">{amounts.main}</div>
        {amounts.sub && <div className="grey fs12">{amounts.sub}</div>}
      </td>
      <td className="asset-row-actions text-right">
        <button
          type="button"
          className="icon-btn d-inline-flex align-items-center justify-content-center p-0 border-0 ico-download fs16"
          aria-label={t('Receive')}
          onClick={e => { e.stopPropagation(); openReceive(r.ticker, r.assetID) }}
        />
        <button
          type="button"
          className="icon-btn d-inline-flex align-items-center justify-content-center p-0 border-0 ico-upload fs16 ms-1"
          aria-label={t('Send')}
          disabled={!r.canSend}
          onClick={e => { e.stopPropagation(); openSend(r.ticker, r.assetID) }}
        />
      </td>
    </tr>
  )
}

// openFeedRow opens a recent row's detail.
function openFeedRow (r: CashFeedRow): void {
  if (r.entry.op) {
    openOpDetail(r.entry.op.id)
    return
  }
  if (r.entry.tx) {
    app.setForm({ form: 'txdetail', data: { assetID: r.entry.tx.variant.assetID, tx: r.entry.tx.tx } })
    return
  }
  app.setForm({ form: 'swap', data: { depositAddress: (r.entry.swap as IntentsSwap).depositAddress } })
}

// Recent lists the newest Cash transactions and swaps.
function Recent () {
  const rows = useCashFeed()
  if (rows.length === 0) return null
  return (
    <section aria-label={t('Recent')} className="mt-5">
      <div className="d-flex align-items-center justify-content-between border-bottom pb-2 mb-3">
        <h2 className="section-label fs11 grey demi m-0">{t('Recent')}</h2>
        <button type="button" className="noborder accent-text fs14 p-0" onClick={() => app.loadPage('activity')}>{t('See all')}</button>
      </div>
      {rows.map(r => (
        <div key={r.key} className="activity-row d-flex align-items-center justify-content-between pointer mb-2" role="button" tabIndex={0}
          onClick={() => openFeedRow(r)} onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); openFeedRow(r) } }}>
          <div className="activity-main me-3">
            <div className="fs14 demi">{r.title}</div>
            <div className="fs12 grey">{r.failed && <span className="errcolor">{t('failed')} · </span>}{r.sub}</div>
            {r.note && <div className="fs12 grey mt-1">{r.note}</div>}
          </div>
          <div className="text-right mono activity-amount">
            <div className="fs14">{r.amount || '—'}</div>
            {r.usd && <div className="fs12 grey">{r.usd}</div>}
          </div>
        </div>
      ))}
    </section>
  )
}

function About () {
  return (
    <section aria-label={t('About these dollars')} className="mt-5">
      <h2 className="section-label fs11 grey demi border-bottom pb-2 mb-3">{t('About these dollars')}</h2>
      <div className="d-flex cash-wrap grey fs14">
        <p className="cash-about m-0">{aboutIssuers()}</p>
        <p className="cash-about m-0"><span className="demi cash-strong">{aboutSlipLead()}</span> {aboutSlip()}</p>
      </div>
    </section>
  )
}

// CashEmpty is the view with no cash: the empty holding, the ways to get
// some, what dollars are good for, and what they are.
function CashEmpty ({ holding, other }: { holding: CashHolding, other: OtherCoins }) {
  const current = currentNote(holding)
  const hero = emptyHero(holding, other)
  return (
    <>
      <h1 className="fs28 demi m-0">{t('Cash')}</h1>
      <p className="grey fs16 mt-2 mb-0">{cashIntro(false)}</p>
      <section aria-label={t('Getting cash')} className="cash-card d-flex align-items-center cash-wrap cash-columns p-4 mt-4">
        <div className="cash-col">
          <div className="section-label fs11 grey demi">{t('You have')}</div>
          {hero.amount !== null
            ? <div className={`cash-numeral mono fs50 demi mt-1 ${hero.muted ? 'grey' : ''}`}>{hero.amount}</div>
            : <div className="fs24 grey mt-1">{hero.line}</div>}
          {hero.amount !== null && hero.line && <p className="grey fs16 cash-empty-line mt-2 mb-0">{hero.line}</p>}
          {current && <p className="warncolor fs14 mt-2 mb-0">{current}</p>}
          {holding.syncing && <p className="grey fs14 mt-2 mb-0">{syncingNote()}</p>}
        </div>
        <div className="cash-col">
          <AddOptions other={other} />
        </div>
      </section>
      <section aria-label={t("What it's good for")} className="mt-5">
        <h2 className="section-label fs11 grey demi border-bottom pb-2 mb-3">{t("What it's good for")}</h2>
        <div className="d-flex cash-wrap fs14">
          {goodFor().map(g => (
            <div key={g.title} className="cash-use">
              <div className="fs16 demi">{g.title}</div>
              <div className="grey">{g.text}</div>
            </div>
          ))}
        </div>
      </section>
      <About />
    </>
  )
}

// AddOptions lists the ways to add cash: a trade, when something else is
// held, and a deposit.
function AddOptions ({ other }: { other: OtherCoins }) {
  const trade = tradeOption(other)
  return (
    <>
      {trade && <OptionButton icon="ico-swap" option={trade} onClick={openCashTrade} />}
      <OptionButton icon="ico-qrcode" option={receiveOption()} onClick={openCashReceive} className={trade ? 'mt-2' : ''} />
    </>
  )
}

function OptionButton ({ icon, option, onClick, className = '' }: { icon: string, option: AddOption, onClick: () => void, className?: string }) {
  return (
    <button type="button" className={`cash-option d-flex align-items-center w-100 text-left p-3 ${className}`} onClick={onClick}>
      <span className="cash-disc icon-40 flex-center me-3"><span className={`${icon} fs16`} /></span>
      <span className="flex-grow-1">
        <span className="d-block fs16 demi">{option.title}</span>
        <span className="d-block fs13 grey">{option.text}</span>
      </span>
      <span className="ico-chevron-left mirror-x fs12 grey ms-2" />
    </button>
  )
}

// AddCash is the Add cash dialog: a trade for dollars, or a deposit. A
// dollar-coin setup returns here with then set, and the dialog checks that
// the coin has a wallet before going on to the trade or Receive; when it has
// none, it says so and offers to check again.
export function AddCash ({ then }: { then?: CashNext }) {
  const [checking, setChecking] = useState(Boolean(then))
  const [failed, setFailed] = useState(false)
  // gen numbers the checks. Closing the dialog unmounts it, which retires the
  // check in flight, as a new attempt does, so a late reply opens nothing.
  const gen = useRef(0)
  const check = async (next: CashNext) => {
    const g = ++gen.current
    setChecking(true)
    setFailed(false)
    const ok = await confirmCashWallet()
    if (g !== gen.current) return
    if (ok) {
      app.setForm(nextForm(next))
      return
    }
    setChecking(false)
    setFailed(true)
  }
  useEffect(() => {
    if (then) check(then)
    return () => { gen.current++ }
  }, [])
  const token = app.tickerMap?.[CASH_TICKER]?.name ?? CASH_TICKER
  return (
    <form className="modal cash-dialog" onSubmit={e => e.preventDefault()}>
      <h2 className="fs24 demi m-0 px-4 pt-4">{t('Add cash')}</h2>
      <div className="p-4">
        {checking && (
          <div className="d-flex align-items-center grey">
            <Spinner className="me-2" />{tvar('Finishing the {{ token }} setup...', { token })}
          </div>
        )}
        {failed && then && (
          <div role="alert" className="mb-3">
            <p className="errcolor fs14 mt-0 mb-2">
              {tvar("{{ token }} isn't ready in this wallet yet. Check again in a moment, or restart Caribou if it stays this way.", { token })}
            </p>
            <button type="button" className="demi px-4 py-2" onClick={() => check(then)}>{t('Check again')}</button>
          </div>
        )}
        {!checking && <AddOptions other={otherCoins()} />}
      </div>
    </form>
  )
}
