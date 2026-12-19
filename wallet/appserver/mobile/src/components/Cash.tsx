import { ReactElement, useEffect, useRef, useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { IntentsSwap } from '@caribou/shared/intents'
import { WalletTransaction } from '@caribou/shared/registry'
import { CASH_TICKER, CashHolding, CashRow, OtherCoins, cashTradeReady, confirmCashWallet, largestCoin } from '@caribou/shared/cash'
import {
  AddOption, CashFeedRow, CashSplit, EarnRow, aboutIssuers, aboutSlip, aboutSlipLead, cashActivateLabels, cashIntro, cashSplit,
  currentNote, earnRows, emptyHero, goodFor, heroAmounts, heroNote, idleCard, idleLine, lendingNote, receiveOption, rowAmounts,
  rowNetwork, rowNotes, rowState, shareLine, splitNote, syncingNote, tradeOption, transitNote, unpricedNote, useCashFeed, useCashScreen
} from '@caribou/shared/cashView'
import CoinLogo from '@caribou/shared/components/CoinLogo'
import { useNav } from '../nav'
import { Icon, NavHeader, Sheet, Spinner } from './ui'
import AddAssetsSheet from './AddAssetsSheet'
import { SwapLogo } from './Swap'
import { TxDetailSheet } from './TxRow'

interface CashActions {
  // trade opens a swap with the dollar coin on the receiving side.
  trade: () => void
  // receive opens Receive for the dollar coin.
  receive: () => void
  // sheet is the activation either one may need first, to be rendered by
  // the caller.
  sheet: ReactElement | null
}

type Purpose = 'trade' | 'receive'

// useCashActions opens a trade for dollars or a request for them, setting up
// the dollar coin's wallet first when there is none: the swap form cannot
// deliver to a coin without one, and Receive offers only networks with one.
// After the setup it checks that the coin really has a wallet
// (confirmCashWallet) before going on, and says so when it has none.
function useCashActions (): CashActions {
  const nav = useNav()
  const [activating, setActivating] = useState<Purpose | null>(null)
  const [checking, setChecking] = useState<{ purpose: Purpose, failed: boolean } | null>(null)
  // gen numbers the checks. Closing the sheet, leaving the screen and a new
  // attempt each retire the check in flight, so a late reply neither opens
  // anything nor reopens the sheet.
  const gen = useRef(0)
  useEffect(() => () => { gen.current++ }, [])
  const closeCheck = () => {
    gen.current++
    setChecking(null)
  }
  const open = (purpose: Purpose) => {
    if (purpose === 'trade') nav.push({ kind: 'swap', ticker: CASH_TICKER, tickerSide: 'buy' })
    else nav.push({ kind: 'receive', ticker: CASH_TICKER })
  }
  const start = (purpose: Purpose) => {
    if (cashTradeReady()) open(purpose)
    else setActivating(purpose)
  }
  const check = async (purpose: Purpose) => {
    const g = ++gen.current
    setChecking({ purpose, failed: false })
    const ok = await confirmCashWallet()
    if (g !== gen.current) return
    if (ok) {
      setChecking(null)
      open(purpose)
      return
    }
    setChecking({ purpose, failed: true })
  }
  const token = app.tickerMap?.[CASH_TICKER]?.name ?? CASH_TICKER
  let sheet: ReactElement | null = null
  if (activating) {
    sheet = (
      <AddAssetsSheet
        onClose={() => setActivating(null)}
        focus={{
          ticker: CASH_TICKER,
          labels: cashActivateLabels(activating),
          onActivated: () => {
            setActivating(null)
            check(activating)
          }
        }}
      />
    )
  } else if (checking) {
    const foot = checking.failed
      ? (
        <div className='btn-row'>
          <button type='button' className='btn secondary' onClick={closeCheck}>{t('Cancel')}</button>
          <button type='button' className='btn' onClick={() => check(checking.purpose)}>{t('Check again')}</button>
        </div>
        )
      : undefined
    sheet = (
      <Sheet title={tvar('Activate {{ name }}', { name: token })} onClose={closeCheck} foot={foot}>
        {checking.failed
          ? <p role='alert' className='err fs14'>{tvar("{{ token }} isn't ready in this wallet yet. Check again in a moment, or restart Caribou if it stays this way.", { token })}</p>
          : <p className='grey fs14'><Spinner small />{tvar('Finishing the {{ token }} setup...', { token })}</p>}
      </Sheet>
    )
  }
  return { trade: () => start('trade'), receive: () => start('receive'), sheet }
}

// Cash is the cash screen, opened from the Portfolio tab's Cash card: the
// dollars held and where, or with none the ways to get some.
export default function Cash () {
  const nav = useNav()
  const { holding, other } = useCashScreen()
  return (
    <div className='frame'>
      <NavHeader title={t('Cash')} onBack={nav.back} />
      <div className='scroll'>
        <div className='body'>
          {holding.hasCash
            ? <CashHeld holding={holding} other={other} />
            : <CashEmpty holding={holding} other={other} />}
        </div>
      </div>
    </div>
  )
}

function CashHeld ({ holding, other }: { holding: CashHolding, other: OtherCoins }) {
  const nav = useNav()
  const [adding, setAdding] = useState(false)
  const actions = useCashActions()
  const hero = heroAmounts(holding)
  const note = heroNote(holding)
  const share = shareLine(holding)
  const unpriced = unpricedNote(holding)
  const networks = splitNote(holding)
  const current = currentNote(holding)
  const split = cashSplit(holding)
  const idle = split ? null : idleCard(holding)
  const lendNote = lendingNote(holding)
  const transit = transitNote(holding)
  const earn = earnRows(holding)
  const send = holding.ready[0]
  // Swap opens on the dollar coin with the most held across its networks.
  const swapTicker = largestCoin(holding) ?? CASH_TICKER
  return (
    <>
      <section className='hero' aria-label={t('Cash held')}>
        <span className='lbl'>{t('You have')}</span>
        {hero.usd !== null
          ? <div className='hero-val mono'>{hero.usd}</div>
          : hero.coins.length > 0
            ? hero.coins.map(c => <div key={c} className='cash-coins mono'>{c}</div>)
            : <p className='fs16 grey mt8'>{note}</p>}
        {(hero.usd !== null || hero.coins.length > 0) && <div className='hero-sub'>{share ? `${t('in cash')}, ${share}` : t('in cash')}</div>}
        {hero.usd !== null && note && <div className='hero-sub'>{note}</div>}
      </section>
      {lendNote && <p className='warncolor fs14 cash-note'>{lendNote}</p>}
      {current && <p className='warn fs14 cash-note'>{current}</p>}
      {unpriced && <p className='warn fs14 cash-note'>{unpriced}</p>}
      {holding.syncing && <p className='grey fs14 cash-note'>{syncingNote()}</p>}

      <nav className='actions mt8' aria-label={t('Actions')}>
        <button type='button' className='act' onClick={() => setAdding(true)}>
          <span className='disc'><Icon name='add' /></span>{t('Add')}
        </button>
        <button type='button' className='act' disabled={!send} onClick={() => { if (send) nav.push({ kind: 'send', ticker: send.ticker }) }}>
          <span className='disc'><Icon name='send' /></span>{t('Send')}
        </button>
        <button type='button' className='act' onClick={() => nav.push({ kind: 'swap', ticker: swapTicker })}>
          <span className='disc'><Icon name='swap' /></span>{t('Swap')}
        </button>
      </nav>

      {split && <Split split={split} idle={idleLine(holding, true)} />}
      {idle && (
        <section className='cash-panel mt24' aria-label={t('What it could make')}>
          <div className='fs16 demi'>{idle.head}</div>
          <div className='cash-month'>
            <span className='mono pos'>{idle.amount}</span>
            <span className='fs17 demi'>{idle.per}</span>
          </div>
          <p className='fs14 grey'>{idle.line}</p>
          <button type='button' className='btn mt16' onClick={() => nav.push({ kind: 'earn' })}>{t('Earn interest')}</button>
        </section>
      )}
      {transit && <p className='grey fs14 cash-note'>{transit}</p>}

      <section aria-label={t('Your dollars')}>
        <h2 className='lbl sec'>{t('Your dollars')}</h2>
        <div className='list'>
          {earn.map(r => <LendingRow key={r.key} r={r} />)}
          {holding.rows.map(r => <Row key={r.assetID} r={r} state={rowState(r, holding)} />)}
        </div>
        {networks && <p className='fs13 grey cash-note'>{networks}</p>}
      </section>

      <Recent />
      <About />
      {adding && <AddCashSheet other={other} actions={actions} onClose={() => setAdding(false)} />}
      {actions.sheet}
    </>
  )
}

// Split is the panel dividing the cash into the money ready to use and the
// money earning interest, with the way to the Earn screen.
function Split ({ split, idle }: { split: CashSplit, idle: string }) {
  const nav = useNav()
  return (
    <section className='cash-panel mt24' aria-label={t('Ready and earning')}>
      {split.readyPct !== null && split.earningPct !== null && (
        <div role='img' className='cash-split'
          aria-label={tvar('{{ ready }}% ready to use, {{ earning }}% earning', { ready: String(split.readyPct), earning: String(split.earningPct) })}>
          <div className='ready' style={{ flex: `${split.readyPct} 1 0` }}>{split.readyPct}%</div>
          <div className='earning' style={{ flex: `${split.earningPct} 1 0` }}>{split.earningPct}%</div>
        </div>
      )}
      <div className='cash-parts'>
        <div>
          <div className='fs13 grey cash-key'><span className='cash-swatch' aria-hidden='true' />{t('Ready to use')}</div>
          <div className='cash-part mono'>{split.ready}</div>
        </div>
        <div>
          <div className='fs13 grey cash-key'><span className='cash-swatch earning' aria-hidden='true' />{t('Earning interest')}</div>
          <div className='cash-part mono'>{split.earning}</div>
          {split.interestSoFar && <div className='fs13 pos'>{split.interestSoFar}</div>}
        </div>
      </div>
      {split.unlent && <p className='fs14 grey mt12'>{split.unlent}</p>}
      {idle && <p className='fs14 grey cash-idle'>{idle}</p>}
      <button type='button' className='btn secondary mt16' onClick={() => nav.push({ kind: 'earn' })}>{t("See what it's making")}</button>
    </section>
  )
}

// LendingRow is a row for lent money, money in the lending account, or money
// on its way. It opens the Earn screen.
function LendingRow ({ r }: { r: EarnRow }) {
  const nav = useNav()
  const warn = r.notes.some(n => n.warn)
  return (
    <button type='button' className='row tappable' onClick={() => nav.push({ kind: 'earn' })}>
      {r.assetID !== null
        ? <SwapLogo assetID={r.assetID} ticker={r.ticker} className='coin' />
        : <CoinLogo ticker={r.ticker} alt='' className='coin' />}
      <div className='grow'>
        <div className='t1 ellipsis'>{r.name}</div>
        <div className='t2'>{r.sub} · <span className={r.stateEarning ? 'pos' : ''}>{r.stateBusy && <Spinner small className='me4' />}{r.state}</span></div>
        {r.notes.length > 0 && (
          <div className={`t2 ${warn ? 'warncolor' : ''}`}>
            {r.notes.map((n, i) => <span key={n.text}>{i > 0 && ' · '}{n.busy && <Spinner small className='me4' />}{n.text}</span>)}
          </div>
        )}
      </div>
      <div className='num'>
        <div className='t1 mono'>{r.main}</div>
        {r.detail && <div className={`t2 mono ${r.detailGain ? 'pos' : ''}`}>{r.detail}</div>}
      </div>
      <Icon name='chevron-left' className='chev' />
    </button>
  )
}

function Row ({ r, state }: { r: CashRow, state: string }) {
  const nav = useNav()
  const amounts = rowAmounts(r)
  const notes = rowNotes(r)
  const warn = notes.some(n => n.warn)
  return (
    <button type='button' className='row tappable' onClick={() => nav.push({ kind: 'asset', ticker: r.ticker })}>
      <SwapLogo assetID={r.assetID} ticker={r.ticker} className='coin' />
      <div className='grow'>
        <div className='t1 ellipsis'>{r.name}</div>
        {/* A note says more than the state, so it takes the state's place, as
            on the desktop. */}
        <div className='t2'>{state && notes.length === 0 ? `${rowNetwork(r)} · ${state}` : rowNetwork(r)}</div>
        {notes.length > 0 && <div className={`t2 ${warn ? 'warncolor' : ''}`}>{notes.map(n => n.text).join(' · ')}</div>}
      </div>
      <div className='num'>
        <div className='t1 mono'>{amounts.main}</div>
        {amounts.sub && <div className='t2 mono'>{amounts.sub}</div>}
      </div>
    </button>
  )
}

// Recent lists the newest Cash transactions, swaps and lending operations. A
// transaction opens its detail sheet, a swap its progress screen and a
// lending operation the Earn screen.
function Recent () {
  const nav = useNav()
  const rows = useCashFeed()
  const [detail, setDetail] = useState<{ assetID: number, tx: WalletTransaction } | null>(null)
  if (rows.length === 0) return null
  const open = (r: CashFeedRow) => {
    if (r.entry.op) nav.push({ kind: 'opDetail', opID: r.entry.op.id })
    else if (r.entry.tx) setDetail({ assetID: r.entry.tx.variant.assetID, tx: r.entry.tx.tx })
    else nav.push({ kind: 'swapProgress', depositAddress: (r.entry.swap as IntentsSwap).depositAddress })
  }
  return (
    <section aria-label={t('Recent')}>
      <div className='sec-row'>
        <h2 className='lbl'>{t('Recent')}</h2>
        <button type='button' className='link' onClick={() => nav.setTab('activity')}>{t('See all')}</button>
      </div>
      <div className='list'>
        {rows.map(r => (
          <button key={r.key} type='button' className='row tappable' onClick={() => open(r)}>
            <div className='grow'>
              <div className='t1'>{r.title}</div>
              <div className='t2'>{r.failed && <span className='err'>{t('failed')} · </span>}{r.sub}</div>
              {r.note && <div className='t2'>{r.note}</div>}
            </div>
            <div className='num'>
              <div className={`t1 mono ${r.incoming ? 'pos' : ''}`}>{r.amount || '—'}</div>
              {r.usd && <div className='t2 mono'>{r.usd}</div>}
            </div>
          </button>
        ))}
      </div>
      {detail && <TxDetailSheet assetID={detail.assetID} tx={detail.tx} onClose={() => setDetail(null)} />}
    </section>
  )
}

function About () {
  return (
    <section aria-label={t('About these dollars')}>
      <h2 className='lbl sec'>{t('About these dollars')}</h2>
      <div className='cash-about fs14'>
        <p className='grey'>{aboutIssuers()}</p>
        <p className='mt12'><span className='demi'>{aboutSlipLead()}</span> <span className='grey'>{aboutSlip()}</span></p>
      </div>
    </section>
  )
}

// CashEmpty is the screen with no cash: the empty holding, the ways to get
// some, what dollars are good for, and what they are.
function CashEmpty ({ holding, other }: { holding: CashHolding, other: OtherCoins }) {
  const actions = useCashActions()
  const current = currentNote(holding)
  const hero = emptyHero(holding, other)
  return (
    <>
      <p className='fs14 grey'>{cashIntro(false)}</p>
      <section className='hero' aria-label={t('Getting cash')}>
        <span className='lbl'>{t('You have')}</span>
        {hero.amount !== null
          ? <div className={hero.muted ? 'hero-val mono grey' : 'hero-val mono'}>{hero.amount}</div>
          : <p className='fs16 grey mt8'>{hero.line}</p>}
        {hero.amount !== null && hero.line && <div className='hero-sub'>{hero.line}</div>}
      </section>
      {current && <p className='warn fs14 cash-note'>{current}</p>}
      {holding.syncing && <p className='grey fs14 cash-note'>{syncingNote()}</p>}
      <AddOptions other={other} actions={actions} />
      {actions.sheet}
      <section aria-label={t("What it's good for")}>
        <h2 className='lbl sec'>{t("What it's good for")}</h2>
        <div className='cash-about'>
          {goodFor().map((g, i) => (
            <div key={g.title} className={i > 0 ? 'mt12' : ''}>
              <div className='fs15 demi'>{g.title}</div>
              <div className='fs14 grey'>{g.text}</div>
            </div>
          ))}
        </div>
      </section>
      <About />
    </>
  )
}

interface AddOptionsProps {
  other: OtherCoins
  // actions start either option (useCashActions).
  actions: CashActions
  // onPick runs before either option opens, so a sheet holding the options
  // closes first.
  onPick?: () => void
}

// AddOptions lists the ways to add cash: a trade, when something else is
// held, and a deposit.
function AddOptions ({ other, actions, onPick }: AddOptionsProps) {
  const option = tradeOption(other)
  return (
    <div className='list'>
      {option && <OptionRow icon='swap' option={option} onClick={() => { onPick?.(); actions.trade() }} />}
      <OptionRow icon='qrcode' option={receiveOption()} onClick={() => { onPick?.(); actions.receive() }} />
    </div>
  )
}

function OptionRow ({ icon, option, onClick }: { icon: string, option: AddOption, onClick: () => void }) {
  return (
    <button type='button' className='row tappable' onClick={onClick}>
      <span className='cash-disc' aria-hidden='true'><Icon name={icon} /></span>
      <div className='grow'>
        <div className='t1'>{option.title}</div>
        <div className='t2'>{option.text}</div>
      </div>
      <Icon name='chevron-left' className='chev' />
    </button>
  )
}

// AddCashSheet offers the ways to add cash from the held screen. Picking one
// closes the sheet, and an activation either needs opens from the screen.
function AddCashSheet ({ other, actions, onClose }: { other: OtherCoins, actions: CashActions, onClose: () => void }) {
  return (
    <Sheet title={t('Add cash')} onClose={onClose}>
      <AddOptions other={other} actions={actions} onPick={onClose} />
    </Sheet>
  )
}
