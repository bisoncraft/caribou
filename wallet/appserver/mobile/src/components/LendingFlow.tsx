import { useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { onAmountPaste, parseAmount } from '@caribou/shared/amount'
import { cashUsd, formatCash } from '@caribou/shared/cash'
import { LendingOp, OpSupply, OpSweep, OpWithdraw } from '@caribou/shared/lending'
import { TransferKind, accountUnreadText, openTransfer } from '@caribou/shared/transfer'
import {
  AddMoney as AddModel, PreviewProblem, SourceOption, belowMinimumText, checkFeeShort, coinText, costText, durationText, earningLine, earningTitle,
  feeShortNotice, feeText, marketTokenID, minimumText, nextIdle, paybackNote, sourceLine, sourceOptions, supplyProgress, timeText, useAddMoney, usdText
} from '@caribou/shared/addMoney'
import { Destination, TakeOut as TakeModel, accountProgress, figureText, resultLines, useTakeOut, useUnlentAfter } from '@caribou/shared/takeOut'
import { Unlent as UnlentModel, UnlentMode, noPayoutText, useUnlent } from '@caribou/shared/unlent'
import { Layer } from '../nav'
import { Icon, Spinner } from './ui'
import { SwapLogo } from './Swap'
import {
  AccountProblemView, Acts, Big, Carries, Checking, Commit, Consent, Costs, EndButton, NoteHead, useSeen, Flow, Line, Notice, Recent, Settling, Stages, SubLine, UnlentButtons,
  useLendingNav
} from './LendingParts'

/*
 * Android hardware back is not wired in the mobile app yet. When it is, it
 * acts in these series as each screen's header control does.
 */

export type LendingLayer = Extract<Layer, { kind: 'addMoney' | 'takeOut' | 'unlent' }>

// LAYER_KIND is the transfer each series makes.
const LAYER_KIND: Record<LendingLayer['kind'], TransferKind> = { addMoney: OpSupply, takeOut: OpWithdraw, unlent: OpSweep }

const openings = new WeakMap<object, number>()
let openingSeq = 0

// openingOf numbers each opening of a series: every push or replace makes
// a new layer. A series is keyed on it, so that one opened again, also for
// the same coin and action, starts fresh.
export function openingOf (l: object): number {
  let n = openings.get(l)
  if (n === undefined) {
    n = ++openingSeq
    openings.set(l, n)
  }
  return n
}

// LendingFlow shows a lending series. While a transfer whose execute call
// got no answer is open, whichever series is asked for, the one of the
// open transfer's kind is shown, so that it is settled and shown as what
// it was before anything else is sent. The choice is made once for each
// opening: once the open transfer is settled none is open, and a choice
// made again would replace what it shows with another series.
export default function LendingFlow ({ layer }: { layer: LendingLayer }) {
  const [kind] = useState(() => openTransfer()?.kind ?? LAYER_KIND[layer.kind])
  const own = LAYER_KIND[layer.kind] === kind
  switch (kind) {
    case OpWithdraw: {
      const l = own && layer.kind === 'takeOut' ? layer : undefined
      return <TakeOutSeries ticker={l?.ticker} all={l?.all} />
    }
    case OpSweep: {
      const l = own && layer.kind === 'unlent' ? layer : undefined
      return <UnlentSeries tokenID={l?.tokenID ?? ''} mode={l?.mode ?? 'lend'} />
    }
  }
  const l = own && layer.kind === 'addMoney' ? layer : undefined
  return <AddMoneySeries ticker={l?.ticker} sourceAssetID={l?.sourceAssetID} />
}

// AmountField is a series' amount entry with its coin and "All".
function AmountField ({ id, value, set, unit, all, allOff }: { id: string, value: string, set: (s: string) => void, unit: string, all: () => void, allOff?: boolean }) {
  return (
    <div className='amt-box mt12'>
      <div className='amt-line'>
        <input id={id} aria-label={t('How much?')} type='text' inputMode='decimal' autoComplete='off' className='amt-input mono' value={value} placeholder='0'
          onChange={e => set(e.target.value)} onPaste={onAmountPaste(set)} />
        <span className='amt-unit'>{unit}</span>
        <button type='button' className='link' disabled={allOff} onClick={all}>{t('All')}</button>
      </div>
    </div>
  )
}

// Alert is a line that says what stands in the way.
function Alert ({ text }: { text: string }) {
  return text ? <p role='alert' className='fs14 warncolor'>{text}</p> : null
}

/*
 * Adding money
 */

function AddMoneySeries ({ ticker, sourceAssetID }: { ticker?: string, sourceAssetID?: number }) {
  const m = useAddMoney({ ticker, sourceAssetID })
  if (m.step === 'pick') return <AddPick m={m} />
  if (m.step === 'check') return <AddCheck m={m} />
  if (m.step === 'way' && m.op) return <AddWay m={m} op={m.op} />
  return <AddAmount m={m} />
}

function SourceRow ({ o, market, selected, onClick, chevron }: { o: SourceOption, market: string, selected?: boolean, onClick: () => void, chevron?: boolean }) {
  const r = o.row
  const usd = r.usd === null || r.amount <= 0 ? '' : cashUsd(r.available / r.amount * r.usd)
  return (
    <button type='button' role={chevron ? undefined : 'radio'} aria-checked={chevron ? undefined : selected} className='row tappable gold-pick' onClick={onClick}>
      <SwapLogo assetID={r.assetID} ticker={r.ticker} className='coin' />
      <div className='grow'>
        <div className='t1'>{r.name}</div>
        <div className='t2'>{sourceLine(o, market)}</div>
        {o.why && <div className='fs12 warncolor'>{o.why}</div>}
      </div>
      {usd && <span className='mono fs14'>{usd}</span>}
      {chevron ? <Icon name='chevron-left' className='chev' /> : selected && <Icon name='check' className='accent' />}
    </button>
  )
}

function AddAmount ({ m }: { m: AddModel }) {
  const go = useLendingNav()
  const options = sourceOptions(m.market)
  if (options.length === 0) {
    return (
      <Flow title={t('Earn interest')} foot={<button type='button' className='btn' onClick={() => go.open({ kind: 'cash' })}>{t('Add cash')}</button>}>
        <Alert text={m.moved} />
        <p className='fs15 grey'>{t('There are no dollars in this wallet to lend yet.')}</p>
      </Flow>
    )
  }
  const short = m.row ? feeShortNotice(m.row) : null
  return (
    <Flow title={t('Earn interest')} step={1}
      foot={<button type='button' className='btn' disabled={!m.canContinue} onClick={m.toCheck}>{t('Continue')}</button>}>
      <p className='fs16 demi'>{t('Take it from')}</p>
      <div className='list mt12'>
        {m.option
          ? <SourceRow o={m.option} market={m.market} chevron onClick={() => m.setStep('pick')} />
          : <button type='button' className='row tappable' onClick={() => m.setStep('pick')}><span className='grow t1'>{t('Pick a balance')}</span><Icon name='chevron-left' className='chev' /></button>}
      </div>
      {short && m.row && (
        <Notice kind='warn' title={short.title} text={short.text}>
          <Acts>
            <button type='button' className='btn secondary earn-act' onClick={() => go.buy(m.row?.feeTicker ?? '')}>{t('Get some')}</button>
            <button type='button' className='btn secondary earn-act' onClick={() => m.setStep('pick')}>{t('Use another balance')}</button>
          </Acts>
        </Notice>
      )}
      <p className='fs16 demi mt20'>{t('How much?')}</p>
      <AmountField id='add-money-amount' value={m.amount} set={m.setAmount} unit={m.row?.ticker ?? ''} all={m.all} allOff={!m.row} />
      {m.writeLike && <p role='alert' className='fs13 warncolor mt4'>{m.writeLike}</p>}
      <p className='fs13 grey mt4'>
        {m.isAll && m.row
          ? tvar('{{ amount }}, all of this balance', { amount: `${formatCash(parseAmount(m.amount) ?? 0, m.decimals)} ${m.row.ticker}` })
          : m.amountUsd >= 0.01 ? `≈ ${cashUsd(m.amountUsd)}` : m.amountUsd > 0 ? cashUsd(m.amountUsd) : ''}
      </p>
      {m.projection && (
        <div className='gold-card mt16'>
          <p className='fs16'>{t('Could make about')} <span className='demi pos'>{tvar('{{ month }} a month', { month: m.projection.month })}</span></p>
          <p className='fs13 grey mt4'>
            {m.nowRate
              ? tvar('At the 30-day average, {{ avg }} a year. Right now it pays {{ now }}.', { avg: m.projection.avg, now: m.nowRate })
              : tvar('At the 30-day average, {{ avg }} a year.', { avg: m.projection.avg })}
          </p>
        </div>
      )}
      {m.others > 0 && <p className='fs13 grey mt16'>{tvar('Each balance moves on its own. The other {{ usd }} stays ready to use.', { usd: cashUsd(m.others) })}</p>}
      <div className='mt16'>
        <Alert text={m.moved} />
        {m.amount !== '' && !short && m.amountProblem !== m.writeLike && <Alert text={m.amountProblem} />}
      </div>
    </Flow>
  )
}

function AddPick ({ m }: { m: AddModel }) {
  const go = useLendingNav()
  return (
    <Flow title={t('Take it from')} onBack={() => m.setStep('amount')}>
      <div role='radiogroup' aria-label={t('Take it from')} className='list'>
        {sourceOptions(m.market).map(o => (
          <SourceRow key={o.row.assetID} o={o} market={m.market} selected={o.row.assetID === m.sourceID} onClick={() => m.pickSource(o.row.assetID)} />
        ))}
      </div>
      <div className='list mt16'>
        <button type='button' className='row tappable' onClick={() => go.buy(m.market)}>
          <div className='grow'>
            <div className='t1'>{t('Another coin')}</div>
            <div className='t2'>{tvar('Sell another coin for {{ ticker }} first', { ticker: m.market })}</div>
          </div>
          <Icon name='chevron-left' className='chev' />
        </button>
      </div>
    </Flow>
  )
}

function Problem ({ problem }: { problem: PreviewProblem }) {
  return (
    <div role='alert'>
      <p className='fs14 warncolor'>{problem.lead}</p>
      {problem.detail && <p className='fs12 grey mt4'>{problem.detail}</p>}
    </div>
  )
}

function AddCheck ({ m }: { m: AddModel }) {
  const go = useLendingNav()
  const seen = useSeen()
  const p = m.preview
  const f = m.figures
  const source = p ? app.user?.assets[p.sourceAssetID] : undefined
  const net = source ? app.user?.assets[source.token?.networkID ?? source.id]?.name ?? '' : ''
  // Below the minimum for a first time, only the figures and the way to
  // add more are shown; without figures, only why.
  const below = Boolean(f?.belowMinimum) && !m.frozen
  const failed = (!p || !f) && Boolean(m.previewErr) && !m.frozen
  // A fee coin that falls short shows the fee and how to get some, in
  // place of the consent, password and slide.
  const short = p && f && !below && !m.frozen ? checkFeeShort(p) : null
  const note = f && !below ? paybackNote(f, m.market) : null
  const ends = below || failed || Boolean(short)
  const close = <button type='button' className='btn secondary' onClick={go.close}>{t('Close')}</button>
  const foot = ends
    ? <>{(below || (failed && m.previewErr?.tooSmall)) && <button type='button' className='btn' onClick={m.back}>{t('Add more')}</button>}{close}</>
    : m.waiting ? <Settling /> : undefined
  // The password and the slide come with the first figures, never before.
  const commit = !ends && !m.waiting && p && f && (
    <Commit
      status={<>
        <Alert text={m.note} />
        {p && f && !m.frozen && m.previewErr && <Problem problem={m.previewErr} />}
        {p?.preparing && !m.frozen && <p role='status' className='fs13 grey'>{t('Another transfer is being prepared. The slide works again once it is done.')}</p>}
      </>}
      noted={Boolean(m.note || m.previewErr)} tickFirst={m.tickFirst}
      quiet={!p || !f || m.frozen || Boolean(m.previewErr)}
      requirePW={m.requirePW} pw={m.pw} setPW={m.setPW} sending={m.sending} fresh={m.fresh} refreshed={m.refreshed}
      slide={m.slideLabel} slideKey={m.slideKey} canGo={m.canLend} go={m.lend} />
  )
  return (
    <Flow title={t('Earn interest')} step={2} onBack={m.frozen ? undefined : m.back} busy={m.sending && !m.waiting} foot={foot} commit={commit}>
      {!commit && <NoteHead text={m.note} />}
      {!p || !f
        ? (m.previewErr ? <Problem problem={m.previewErr} /> : <Checking />)
        : (
          <>
            <div className='gold-card'>
              <Big label={t('You put in')} value={coinText(f.putIn)} sub={[usdText(f.putIn), net ? tvar('From {{ network }}', { network: net }) : ''].filter(Boolean).join(' · ')} />
              <Big label={t('Principal after costs')} value={f.startsEarning ? tvar('about {{ amount }}', { amount: coinText(f.startsEarning) }) : '—'} green={Boolean(f.startsEarning)}
                sub={f.startsEarning ? usdText(f.startsEarning) : ''}>
                {f.minimum && <p className='fs13 grey mt4'>{minimumText(f.minimum, f.opening)}</p>}
              </Big>
            </div>
            {f.belowMinimum && <Notice kind='warn' title={t('Too little for a first time')} text={belowMinimumText(f.belowMinimum)} />}
            <div className='kvs mt12'>
              {m.nowRate && <Line label={t('Rate now')}>{m.nowRate} {t('a year, changes daily')}</Line>}
              {timeText(p.timeEstimate) && <Line label={t('Time')}>{timeText(p.timeEstimate)}</Line>}
              <Line label={t('What it costs')} strong><span className='demi'>{f.totalUsd === null ? t('Not known yet') : costText(f.totalUsd)}</span></Line>
              <Costs>
                <SubLine label={t('The swap')}>{f.swap.usd === null ? '—' : costText(f.swap.usd)}</SubLine>
                {f.caribouUsd !== null && <p className='fs12 grey lend-sub-note'>{tvar("Includes Caribou's part, {{ usd }}", { usd: costText(f.caribouUsd) })}</p>}
                {f.opening && <SubLine label={t('Opening your lending account, one time')}>{usdText(f.opening) || coinText(f.opening)}</SubLine>}
                {f.network
                  ? <SubLine label={tvar('{{ network }} network fee, about', { network: net || f.network.ticker })}>{f.network.usd === null ? feeText(f.network) : `${feeText(f.network)} · ${costText(f.network.usd)}`}</SubLine>
                  : <SubLine label={t('Network fee')}>{t("Couldn't be estimated")}</SubLine>}
              </Costs>
              {f.paybackDays !== null && <Line label={t('Interest covers that in')}>{durationText(f.paybackDays)}</Line>}
            </div>
            {note && (
              <Notice kind='info' title={note.title} text={note.text}>
                {!m.frozen && <Acts><button type='button' className='btn secondary earn-act' onClick={m.back}>{t('Add more')}</button></Acts>}
              </Notice>
            )}
          </>
          )}
      {short && (
        <Notice kind='warn' title={short.title} text={short.text}>
          <Acts>
            <button type='button' className='btn secondary earn-act' onClick={() => go.buy(short.feeTicker)}>{t('Get some')}</button>
            <button type='button' className='btn secondary earn-act' onClick={() => m.setStep('pick')}>{t('Use another balance')}</button>
          </Acts>
        </Notice>
      )}
      {/* Until the first figures, "Checking the figures..." stands alone. */}
      {!ends && p && f && (
        <>
          {!m.waiting && <Consent needs={m.needsConsent} ticked={m.ticked} setTicked={m.setTicked} frozen={m.frozen} />}
          <Recent shown={m.shown} highlight={m.highlight} now={m.now} seen={seen} />
        </>
      )}
    </Flow>
  )
}

function AddWay ({ m, op }: { m: AddModel, op: LendingOp }) {
  const p = supplyProgress(op, m.now)
  // Money that arrived without being lent can be lent or sent on, while
  // the account holds some, by a summary read after the supply ended.
  const tokenID = marketTokenID(m.market)
  const after = useUnlentAfter(op, tokenID)
  if (p.end === 'done') return <AddDone m={m} op={op} />
  const unlent = p.end === 'partial' || p.end === 'stranded' ? after : 0
  const foot = (
    <>
      {p.end === 'refunded' && <button type='button' className='btn' onClick={() => m.startOver(op.walletAssetID)}>{t('Try again')}</button>}
      <UnlentButtons tokenID={tokenID} amount={unlent} />
      <EndButton ended={p.end !== null} alone={p.end !== 'refunded' && !(unlent > 0)} />
    </>
  )
  return (
    <Flow title={t('Earn interest')} heading={p.title} foot={foot}>
      <Stages stages={p.stages} />
      {p.checking && <p className='fs14 mt16'>{t("Caribou is checking whether it was sent. Please don't send it again.")}</p>}
      {p.notice && <Notice kind={p.notice.kind} title={p.notice.title} text={p.notice.text} detail={p.notice.detail} />}
      {!p.end && <Carries />}
    </Flow>
  )
}

function AddDone ({ m, op }: { m: AddModel, op: LendingOp }) {
  const next = nextIdle(m.market, op.walletAssetID)
  return (
    <Flow title={t('Earning interest')} foot={<EndButton ended alone />}>
      <div className='lend-done'>
        <span className='lend-disc' aria-hidden='true'><Icon name='check' /></span>
        <p className='fs17 demi mt16'>{earningTitle(op)}</p>
        <p className='fs14 grey mt4'>{earningLine(op)}</p>
      </div>
      {next && (
        <div className='gold-card mt24'>
          <div className='lend-next'>
            <SwapLogo assetID={next.row.assetID} ticker={next.row.ticker} className='coin' />
            <div className='grow'>
              <p className='fs16 demi'>{tvar('{{ usd }} is idle on {{ network }}', { usd: next.usd, network: next.row.networkName })}</p>
              {next.month && <p className='fs13 grey'>{tvar('It could make about {{ month }} a month', { month: next.month })}</p>}
            </div>
          </div>
          <button type='button' className='btn secondary mt12' onClick={() => m.startOver(next.row.assetID)}>{t('Add that too')}</button>
        </div>
      )}
    </Flow>
  )
}

/*
 * Taking it out
 */

function TakeOutSeries ({ ticker, all }: { ticker?: string, all?: boolean }) {
  const m = useTakeOut({ ticker, all })
  if (m.step === 'where') return <TakeWhere m={m} />
  if (m.step === 'check') return <TakeCheck m={m} />
  if (m.step === 'way' && m.op) return <TakeWay m={m} op={m.op} />
  return <TakeAmount m={m} />
}

function DestRow ({ d, selected, onClick, chevron }: { d: Destination, selected?: boolean, onClick: () => void, chevron?: boolean }) {
  return (
    <button type='button' role={chevron ? undefined : 'radio'} aria-checked={chevron ? undefined : selected} className='row tappable gold-pick' onClick={onClick}>
      <SwapLogo assetID={d.assetID} ticker={d.ticker} className='coin' />
      <div className='grow'>
        <div className='t1'>{d.name}</div>
        <div className='t2'>{d.networkName ? tvar('{{ ticker }} on {{ network }}', { ticker: d.ticker, network: d.networkName }) : d.ticker}</div>
        {d.hint && <div className='fs12 warncolor'>{d.hint}</div>}
      </div>
      {chevron ? <Icon name='chevron-left' className='chev' /> : selected && <Icon name='check' className='accent' />}
    </button>
  )
}

// Dests are the destinations to pick from: the market's own coin and the
// other dollar coin first, the rest under "Another coin".
function Dests ({ dests, picked, pick }: { dests: Destination[], picked: number | undefined, pick: (id: number) => void }) {
  const first = dests.filter(d => d.group !== 'other')
  const others = dests.filter(d => d.group === 'other')
  return (
    <div role='radiogroup' aria-label={t('Where to')}>
      {first.length > 0 && <div className='list'>{first.map(d => <DestRow key={d.assetID} d={d} selected={d.assetID === picked} onClick={() => pick(d.assetID)} />)}</div>}
      {others.length > 0 && <p className='lbl mt20'>{t('Another coin')}</p>}
      {others.length > 0 && <div className='list mt4'>{others.map(d => <DestRow key={d.assetID} d={d} selected={d.assetID === picked} onClick={() => pick(d.assetID)} />)}</div>}
    </div>
  )
}

function TakeAmount ({ m }: { m: TakeModel }) {
  return (
    <Flow title={t('Take out')} step={1}
      foot={<button type='button' className='btn' disabled={!m.canContinue} onClick={m.toCheck}>{t('Continue')}</button>}>
      {m.markets.length > 1 && (
        <div role='radiogroup' aria-label={t('Coin')} className='pills earn-pills'>
          {m.markets.map(tk => (
            <button key={tk} type='button' role='radio' aria-checked={tk === m.market} className={tk === m.market ? 'fp on' : 'fp'} onClick={() => m.pickMarket(tk)}>{tk}</button>
          ))}
        </div>
      )}
      <div className='gold-card kvs'>
        <Line label={t('Lent')}><span className='mono demi'>{m.lent || '—'}</span></Line>
        {m.interest && <SubLine label={t('Of which interest')}><span className='mono'>{m.interest}</span></SubLine>}
      </div>
      <p className='fs16 demi mt20'>{t('How much?')}</p>
      <AmountField id='take-out-amount' value={m.amount} set={m.setAmount} unit={m.market} all={m.takeAll} />
      {m.writeLike && <p role='alert' className='fs13 warncolor mt4'>{m.writeLike}</p>}
      <p className='fs13 grey mt4'>
        {m.all ? t('All of it, as much as the pool lets out') : m.keepsEstimate ? tvar('About {{ amount }} keeps earning', { amount: m.keepsEstimate }) : ''}
      </p>
      <p className='fs16 demi mt20'>{t('Where to')}</p>
      {m.loadingDests
        ? <p className='gold-status fs14 grey mt12'><Spinner small />{t('Loading...')}</p>
        : m.destination && <div className='list mt12'><DestRow d={m.destination} chevron onClick={() => m.setStep('where')} /></div>}
      <div className='mt16'>
        <Alert text={m.moved} />
        {(m.amount !== '' || m.all) && m.amountProblem !== m.writeLike && <Alert text={m.amountProblem} />}
      </div>
    </Flow>
  )
}

function TakeWhere ({ m }: { m: TakeModel }) {
  return (
    <Flow title={t('Where to')} onBack={() => m.setStep('amount')}>
      <Dests dests={m.dests} picked={m.destination?.assetID} pick={m.pickDest} />
    </Flow>
  )
}

function TakeCheck ({ m }: { m: TakeModel }) {
  const go = useLendingNav()
  const seen = useSeen()
  const p = m.preview
  const f = m.figures
  const failed = (!p || !f) && Boolean(m.problem) && !m.frozen
  const foot = failed
    ? (
      <>
        {m.problem?.least && <button type='button' className='btn' onClick={m.back}>{t('Change the amount')}</button>}
        <button type='button' className='btn secondary' onClick={go.close}>{t('Close')}</button>
      </>
      )
    : m.waiting ? <Settling /> : undefined
  // The password and the slide come with the first figures, never before.
  const commit = !failed && !m.waiting && p && f && (
    <Commit
      status={<>
        <Alert text={m.note} />
        {p && f && !m.frozen && m.problem && <AccountProblemView problem={m.problem} />}
        {p?.preparing && !m.frozen && <p role='status' className='fs13 grey'>{t('Another transfer is being prepared. The slide works again once it is done.')}</p>}
      </>}
      noted={Boolean(m.note || m.problem)}
      quiet={!p || !f || m.frozen || Boolean(m.problem)}
      requirePW={m.requirePW} pw={m.pw} setPW={m.setPW} sending={m.sending} fresh={m.fresh} refreshed={m.refreshed}
      slide={m.slideLabel} slideKey={m.slideKey} canGo={m.canTakeOut} go={m.takeOut} />
  )
  return (
    <Flow title={t('Take out')} step={2} onBack={m.frozen ? undefined : m.back} busy={m.sending && !m.waiting} foot={foot} commit={commit}>
      {!commit && <NoteHead text={m.note} />}
      {!p || !f
        ? (m.problem ? <AccountProblemView problem={m.problem} /> : <Checking />)
        : (
          <>
            {f.lowered && <Notice kind='info' title={tvar('Only {{ amount }} can be taken out right now', { amount: figureText(f.takeOut) })} text={f.loweredWhy} />}
            <div className='gold-card mt16'>
              <Big label={t('You take out')} value={f.takeOut ? coinText(f.takeOut) : '—'} sub={f.takeOut ? usdText(f.takeOut) : ''} />
              <Big label={t('You get about')} green={Boolean(f.get)} value={!f.get ? '—' : f.network ? tvar('{{ amount }} on {{ network }}', { amount: f.get, network: f.network }) : f.get}>
                {f.least && <p className='fs13 grey mt4'>{tvar("The swap must deliver at least {{ amount }}. If it can't, the swap service should send it back to your lending account, where it won't be earning.", { amount: f.least })}</p>}
              </Big>
            </div>
            <div className='kvs mt12'>
              {f.keeps && <Line label={t('Keeps earning about')}>{figureText(f.keeps)}</Line>}
              {f.time && <Line label={t('Time')}>{f.time}</Line>}
              <Line label={t('What it costs')} strong><span className='demi'>{f.totalUsd === null ? t('Not known yet') : costText(f.totalUsd)}</span></Line>
              <Costs>
                <SubLine label={t("RHEA's fee")}>{figureText(f.fee) || '—'}</SubLine>
                <SubLine label={t('The swap')}>{f.swapUsd === null ? '—' : costText(f.swapUsd)}</SubLine>
                <SubLine label={t("Caribou's fee")}>{f.caribou}</SubLine>
              </Costs>
            </div>
            {m.unlentCover && <p className='fs13 grey mt16'>{m.unlentCover}</p>}
          </>
          )}
      {!failed && p && f && <Recent shown={m.shown} highlight={m.highlight} now={m.now} seen={seen} />}
    </Flow>
  )
}

function TakeWay ({ m, op }: { m: TakeModel, op: LendingOp }) {
  const p = accountProgress(op, m.now, m.result)
  // A proven fee, and a part covered by money that wasn't lent, are shown
  // for every end in which the pool acted.
  const lines = p.end && p.end !== 'notExecuted' && p.end !== 'dismissed' ? resultLines(op, m.result, m.now) : []
  // Lend it and Send it are offered only for money that isn't earning and
  // is in the account, by a summary read after the operation ended.
  const unlent = useUnlentAfter(op, m.tokenID)
  const foot = (
    <>
      <UnlentButtons tokenID={m.tokenID} amount={unlent} />
      <EndButton ended={p.end !== null} alone={!(unlent > 0)} />
    </>
  )
  return (
    <Flow title={t('Take out')} heading={p.title} foot={foot}>
      <Stages stages={p.stages} />
      {p.notice && <Notice kind={p.notice.kind} title={p.notice.title} text={p.notice.text} />}
      {lines.length > 0 && <div className='kvs mt16'>{lines.map(l => <Line key={l.label} label={l.label}>{l.value}</Line>)}</div>}
      {!p.end && <Carries />}
    </Flow>
  )
}

/*
 * Money that isn't earning
 */

function UnlentSeries ({ tokenID, mode }: { tokenID: string, mode: UnlentMode }) {
  const m = useUnlent({ tokenID, mode })
  if (m.step === 'way' && m.op) return <UnlentWay m={m} op={m.op} />
  if (m.step === 'where') return <UnlentWhere m={m} />
  return <UnlentCheck m={m} />
}

function UnlentWhere ({ m }: { m: UnlentModel }) {
  return (
    <Flow title={t('Where to')} step={1}
      foot={m.canLend ? <button type='button' className='btn secondary' onClick={m.switchMode}>{t('Lend it instead')}</button> : undefined}>
      <p className='fs14 grey'>
        {m.noDests
          ? tvar("{{ amount }} is in your lending account but isn't earning.", { amount: figureText(m.amount) })
          : tvar("{{ amount }} is in your lending account but isn't earning. Pick the coin to get.", { amount: figureText(m.amount) })}
      </p>
      <div className='mt16'>
        {m.noDests && <Notice kind='warn' title='' text={noPayoutText()} />}
        <Alert text={m.moved} />
        {m.loadingDests && <p className='gold-status fs14 grey'><Spinner small />{t('Loading...')}</p>}
        {m.destsFailed && <Alert text={t("The swap service's list of coins couldn't be read. Try again in a moment.")} />}
      </div>
      <div className='mt12'><Dests dests={m.dests} picked={m.destination?.assetID} pick={m.pickDest} /></div>
    </Flow>
  )
}

function UnlentCheck ({ m }: { m: UnlentModel }) {
  const go = useLendingNav()
  const seen = useSeen()
  const p = m.preview
  const f = m.figures
  // An account that can't be read ends the step as a problem does.
  const failed = (((!p || !f) && Boolean(m.problem)) || m.unread) && !m.frozen
  // Lending is offered as the other way only for a coin Caribou lends.
  const other = m.mode === 'lend'
    ? { label: t('Send it to your wallet instead'), onClick: m.switchMode }
    : m.canLend ? { label: t('Lend it instead'), onClick: m.switchMode } : undefined
  const foot = failed
    ? (
      <>
        {!m.unread && m.problem?.other && other && <button type='button' className='btn' onClick={other.onClick}>{other.label}</button>}
        <button type='button' className='btn secondary' onClick={go.close}>{t('Close')}</button>
      </>
      )
    : m.waiting ? <Settling /> : undefined
  // The password and the slide come with the first figures, never before.
  const commit = !failed && !m.waiting && p && f && (
    <Commit
      key={m.mode}
      status={<>
        <Alert text={m.note} />
        {p && f && !m.frozen && m.problem && <AccountProblemView problem={m.problem} other={other} />}
        {p?.preparing && !m.frozen && <p role='status' className='fs13 grey'>{t('Another transfer is being prepared. The slide works again once it is done.')}</p>}
      </>}
      noted={Boolean(m.note || m.problem)} tickFirst={m.tickFirst}
      quiet={!p || !f || m.frozen || Boolean(m.problem)}
      requirePW={m.requirePW} pw={m.pw} setPW={m.setPW} sending={m.sending} fresh={m.fresh} refreshed={m.refreshed}
      slide={m.slideLabel} slideKey={m.slideKey} canGo={m.canGo} go={m.go} />
  )
  return (
    <Flow title={m.mode === 'lend' ? t('Lend it') : t('Send it to your wallet')} step={m.mode === 'send' ? 2 : undefined}
      onBack={m.mode === 'send' && !m.frozen ? m.toWhere : undefined} busy={m.sending && !m.waiting} foot={foot} commit={commit}>
      {!commit && <NoteHead text={m.note} />}
      <div className='gold-card'>
        <Big label={t("Isn't earning")} value={m.amount ? coinText(m.amount) : '—'} sub={m.amount ? usdText(m.amount) : ''} />
      </div>
      {!p || !f
        ? <div className='mt16'>{m.unread ? <Notice kind='warn' title='' text={accountUnreadText()} /> : m.problem ? <AccountProblemView problem={m.problem} /> : <Checking />}</div>
        : (
          <div className='kvs mt12'>
            {m.mode === 'lend' && f.rate && <Line label={t('Rate now')}>{f.rate} {t('a year, changes daily')}</Line>}
            {m.mode === 'send' && <Line label={t('You get about')}>{!f.get ? '—' : f.network ? tvar('{{ amount }} on {{ network }}', { amount: f.get, network: f.network }) : f.get}</Line>}
            {m.mode === 'send' && f.least && <p className='fs13 grey lend-sub-note'>{tvar('The swap must deliver at least {{ amount }}.', { amount: f.least })}</p>}
            {f.time && m.mode === 'send' && <Line label={t('Time')}>{f.time}</Line>}
            <Line label={t('What it costs')} strong><span className='demi'>{f.totalUsd === null ? t('Not known yet') : costText(f.totalUsd)}</span></Line>
            <Costs>
              <SubLine label={t("RHEA's fee, paid in NEAR from your lending account")}>{f.fee || '—'}</SubLine>
              {m.mode === 'send' && <SubLine label={t('The swap')}>{f.swapUsd === null ? '—' : costText(f.swapUsd)}</SubLine>}
              {m.mode === 'send' && <SubLine label={t("Caribou's fee")}>{f.caribou}</SubLine>}
            </Costs>
          </div>
          )}
      {!failed && p && f && (
        <>
          {/* A problem that offers the other way holds its button. */}
          {!m.waiting && !m.frozen && other && !(p && f && m.problem?.other) && <button type='button' className='btn quiet mt12' onClick={other.onClick}>{other.label}</button>}
          {!m.waiting && m.mode === 'lend' && <Consent needs={m.needsConsent} ticked={m.ticked} setTicked={m.setTicked} frozen={m.frozen} />}
          <Recent shown={m.shown} highlight={m.highlight} now={m.now} seen={seen} />
        </>
      )}
    </Flow>
  )
}

function UnlentWay ({ m, op }: { m: UnlentModel, op: LendingOp }) {
  const p = accountProgress(op, m.now)
  const unlent = useUnlentAfter(op, m.tokenID)
  const foot = (
    <>
      <UnlentButtons tokenID={m.tokenID} amount={unlent} />
      <EndButton ended={p.end !== null} alone={!(unlent > 0)} />
    </>
  )
  return (
    <Flow title={m.mode === 'lend' ? t('Lend it') : t('Send it to your wallet')} heading={p.title} foot={foot}>
      <Stages stages={p.stages} />
      {p.notice && <Notice kind={p.notice.kind} title={p.notice.title} text={p.notice.text} />}
      {!p.end && <Carries />}
    </Flow>
  )
}
