import t, { tvar } from '@caribou/shared/intl'
import { onAmountPaste } from '@caribou/shared/amount'
import { LendingOp } from '@caribou/shared/lending'
import { coinText, costText, usdText } from '@caribou/shared/addMoney'
import { TakeOut as Model, accountProgress, figureText, resultLines, useTakeOut, useUnlentAfter, Destination } from '@caribou/shared/takeOut'
import AssetLogo from './AssetLogo'
import Spinner from './Spinner'
import { useModalBusy } from './modalBusy'
import {
  AccountProblemView, Big, Checking, Dialog, Line, Notice, Password, Recent, Settling, Stages, SubLine, UnlentButtons, Updating, close, toEarn
} from './TransferParts'

// TakeOut is the Take out dialog: how much and where to, the check with its
// figures, and the money on its way. ticker is the market coin picked on
// the Earn page; all asks for the most the pool lets out.
export default function TakeOut ({ ticker, all }: { ticker?: string, all?: boolean }) {
  const m = useTakeOut({ ticker, all })
  useModalBusy(m.sending)
  if (m.step === 'where') return <Where m={m} />
  if (m.step === 'check') return <Check m={m} />
  if (m.step === 'way' && m.op) return <Way m={m} op={m.op} />
  return <Amount m={m} />
}

/*
 * How much
 */

function DestRow ({ d, selected, onClick, chevron }: { d: Destination, selected?: boolean, onClick: () => void, chevron?: boolean }) {
  return (
    <button type="button" role={chevron ? undefined : 'radio'} aria-checked={chevron ? undefined : selected}
      className={`gold-pick-row w-100 d-flex align-items-center text-left px-3 py-2 mb-2 ${selected ? 'selected' : ''}`} onClick={onClick}>
      <AssetLogo assetID={d.assetID} ticker={d.ticker} className="icon-32 me-3" />
      <span className="flex-grow-1">
        <span className="d-block demi fs14">{d.name}</span>
        <span className="d-block fs12 grey">{d.networkName ? tvar('{{ ticker }} on {{ network }}', { ticker: d.ticker, network: d.networkName }) : d.ticker}</span>
        {d.hint && <span className="d-block fs12 warncolor">{d.hint}</span>}
      </span>
      {chevron && <span className="ico-arrow-down fs12 grey ms-2" aria-hidden="true" />}
    </button>
  )
}

function Amount ({ m }: { m: Model }) {
  return (
    <Dialog title={t('Take out')} step={1}>
      {m.markets.length > 1 && (
        <div role="radiogroup" aria-label={t('Coin')} className="d-flex mt-3">
          {m.markets.map(tk => (
            <button key={tk} type="button" role="radio" aria-checked={tk === m.market}
              className={`gold-pick-row demi fs14 px-3 py-1 me-2 ${tk === m.market ? 'selected' : ''}`} onClick={() => m.pickMarket(tk)}>
              {tk}
            </button>
          ))}
        </div>
      )}
      <div className="cash-card p-3 mt-3">
        <div className="d-flex justify-content-between fs14">
          <span className="grey">{t('Lent')}</span>
          <span className="mono demi">{m.lent || '—'}</span>
        </div>
        {m.interest && (
          <div className="d-flex justify-content-between fs13 grey mt-1">
            <span>{t('Of which interest')}</span>
            <span className="mono">{m.interest}</span>
          </div>
        )}
      </div>
      <label htmlFor="take-out-amount" className="d-block fs16 demi mt-3">{t('How much?')}</label>
      <div className="gold-amount-field d-flex align-items-baseline fs28 px-3 py-2 mt-2">
        <input id="take-out-amount" type="text" inputMode="decimal" autoComplete="off" autoFocus
          className="gold-amount-input mono demi p-0 flex-grow-1" value={m.amount}
          onChange={e => m.setAmount(e.target.value)} onPaste={onAmountPaste(m.setAmount)} />
        <span className="fs16 demi grey ms-2">{m.market}</span>
        <button type="button" className="demi fs13 px-3 py-1 ms-2" onClick={m.takeAll}>{t('All')}</button>
      </div>
      {m.writeLike && <p role="alert" className="warncolor fs13 mt-1 mb-0">{m.writeLike}</p>}
      <div className="fs13 grey mt-1">
        {m.all ? t('All of it, as much as the pool lets out') : m.keepsEstimate ? tvar('About {{ amount }} keeps earning', { amount: m.keepsEstimate }) : ''}
      </div>
      <p className="fs16 demi mt-3 mb-2">{t('Where to')}</p>
      {m.loadingDests
        ? <div className="d-flex align-items-center grey"><Spinner className="me-2" />{t('Loading...')}</div>
        : m.destination
          ? <DestRow d={m.destination} selected chevron onClick={() => m.setStep('where')} />
          : null}
      {m.moved && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.moved}</p>}
      {m.amountProblem && m.amountProblem !== m.writeLike && (m.amount !== '' || m.all) && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.amountProblem}</p>}
      <Big disabled={!m.canContinue} onClick={m.toCheck}>{t('Continue')}</Big>
    </Dialog>
  )
}

/*
 * Where to
 */

function Where ({ m }: { m: Model }) {
  const first = m.dests.filter(d => d.group !== 'other')
  const others = m.dests.filter(d => d.group === 'other')
  return (
    <Dialog title={t('Where to')} onBack={() => m.setStep('amount')}>
      <div role="radiogroup" aria-label={t('Where to')} className="mt-3">
        {first.map(d => <DestRow key={d.assetID} d={d} selected={d.assetID === m.destination?.assetID} onClick={() => m.pickDest(d.assetID)} />)}
        {others.length > 0 && <div className="section-label fs11 grey demi mt-3 mb-2">{t('Another coin')}</div>}
        {others.map(d => <DestRow key={d.assetID} d={d} selected={d.assetID === m.destination?.assetID} onClick={() => m.pickDest(d.assetID)} />)}
      </div>
    </Dialog>
  )
}

/*
 * Check
 */

function Check ({ m }: { m: Model }) {
  const p = m.preview
  const f = m.figures
  const failed = (!p || !f) && Boolean(m.problem) && !m.frozen
  return (
    <Dialog title={t('Take out')} step={2} onBack={m.frozen ? undefined : m.back}>
      {/* With no button, the note of the last answer heads the body. */}
      {failed && m.note && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.note}</p>}
      {!p || !f
        ? (m.problem ? <AccountProblemView problem={m.problem} /> : <Checking />)
        : (
          <>
            {f.lowered && (
              <Notice kind="info" title={tvar('Only {{ amount }} can be taken out right now', { amount: figureText(f.takeOut) })}
                text={f.loweredWhy} />
            )}
            <div className="mt-3">
              <div className="section-label fs11 grey demi">{t('You take out')}</div>
              <div className="mono fs24 demi mt-1">{f.takeOut ? coinText(f.takeOut) : '—'}</div>
              {f.takeOut && usdText(f.takeOut) && <div className="fs13 grey">{usdText(f.takeOut)}</div>}
            </div>
            <div className="mt-3">
              <div className="section-label fs11 grey demi">{t('You get about')}</div>
              <div className="mono fs24 demi accent-green mt-1">{!f.get ? '—' : f.network ? tvar('{{ amount }} on {{ network }}', { amount: f.get, network: f.network }) : f.get}</div>
              {f.least && <div className="fs13 grey mt-1">{tvar("The swap must deliver at least {{ amount }}. If it can't, the swap service should send it back to your lending account, where it won't be earning.", { amount: f.least })}</div>}
            </div>
            <div className="mt-3">
              {f.keeps && <Line label={t('Keeps earning about')}>{figureText(f.keeps)}</Line>}
              {f.time && <Line label={t('Time')}>{f.time}</Line>}
              <Line label={t('What it costs')} strong>
                <span className="demi">{f.totalUsd === null ? t('Not known yet') : costText(f.totalUsd)}</span>
              </Line>
              <div className="py-2 ps-3 border-bottom">
                <SubLine label={t("RHEA's fee")}>{figureText(f.fee) || '—'}</SubLine>
                <SubLine label={t('The swap')}>{f.swapUsd === null ? '—' : costText(f.swapUsd)}</SubLine>
                <SubLine label={t("Caribou's fee")}>{f.caribou}</SubLine>
              </div>
            </div>
            {m.unlentCover && <p className="fs13 grey mt-3 mb-0">{m.unlentCover}</p>}
          </>
          )}
      {failed && m.problem?.least && <Big onClick={m.back}>{t('Change the amount')}</Big>}
      {failed && <Big ghost onClick={close}>{t('Close')}</Big>}
      {!failed && (
        <>
          <Recent shown={m.shown} highlight={m.highlight} now={m.now} />
          {p?.preparing && !m.frozen && <p role="status" className="grey fs13 mt-3 mb-0">{t('Another transfer is being prepared. The button works again once it is done.')}</p>}
          {m.waiting
            ? <Settling />
            : (
              <>
                {m.requirePW && <Password id="take-out-pw" value={m.pw} onChange={m.setPW} disabled={m.sending} />}
                {m.note && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.note}</p>}
                {p && f && !m.frozen && m.problem && <AccountProblemView problem={m.problem} />}
                {p && f && !m.frozen && !m.problem && !m.fresh && <Updating />}
                <Big disabled={!m.canTakeOut} onClick={m.takeOut}>
                  {m.sending ? <span className="d-inline-flex align-items-center"><Spinner className="me-2" />{m.label}</span> : m.label}
                </Big>
              </>
              )}
        </>
      )}
    </Dialog>
  )
}

/*
 * On its way
 */

function Way ({ m, op }: { m: Model, op: LendingOp }) {
  const p = accountProgress(op, m.now, m.result)
  // A proven fee, and a part covered by money that wasn't lent, are shown
  // for every end in which the pool acted.
  const lines = p.end && p.end !== 'notExecuted' && p.end !== 'dismissed' ? resultLines(op, m.result, m.now) : []
  // Lend it and Send it are offered only for money that isn't earning and
  // is in the account, by a summary read after the operation ended.
  const unlent = useUnlentAfter(op, m.tokenID)
  return (
    <Dialog title={p.title}>
      <Stages stages={p.stages} />
      {p.notice && <Notice kind={p.notice.kind} title={p.notice.title} text={p.notice.text} />}
      {lines.length > 0 && (
        <div className="mt-3">
          {lines.map(l => <Line key={l.label} label={l.label}>{l.value}</Line>)}
        </div>
      )}
      {!p.end && <p className="fs13 grey mt-3 mb-0">{t('You can close this. It carries on by itself, and Activity keeps track.')}</p>}
      <UnlentButtons tokenID={m.tokenID} amount={unlent} />
      {p.end && <Big ghost={unlent > 0} onClick={toEarn}>{t('See it in Earn')}</Big>}
      <Big ghost onClick={close}>{t('Close')}</Big>
    </Dialog>
  )
}
