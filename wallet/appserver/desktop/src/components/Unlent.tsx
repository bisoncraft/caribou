import t, { tvar } from '@caribou/shared/intl'
import { LendingOp } from '@caribou/shared/lending'
import LendConsent from './LendConsent'
import { coinText, costText, usdText } from '@caribou/shared/addMoney'
import { accountProgress, figureText, useUnlentAfter } from '@caribou/shared/takeOut'
import { accountUnreadText } from '@caribou/shared/transfer'
import { Unlent as Model, UnlentMode, noPayoutText, useUnlent } from '@caribou/shared/unlent'
import AssetLogo from './AssetLogo'
import Spinner from './Spinner'
import { useModalBusy } from './modalBusy'
import {
  AccountProblemView, Big, Checking, Dialog, Line, Notice, Password, Recent, Settling, Stages, SubLine, UnlentButtons, Updating, close, toEarn
} from './TransferParts'

// Unlent is the dialog for money in the lending account that isn't earning:
// lending it, or sending it to the wallet. Both move all of it.
export default function Unlent ({ tokenID, mode }: { tokenID: string, mode: UnlentMode }) {
  const m = useUnlent({ tokenID, mode })
  useModalBusy(m.sending)
  if (m.step === 'way' && m.op) return <Way m={m} op={m.op} />
  if (m.step === 'where') return <Where m={m} />
  return <Check m={m} />
}

function title (m: Model): string {
  return m.mode === 'lend' ? t('Lend it') : t('Send it to your wallet')
}

function Where ({ m }: { m: Model }) {
  return (
    <Dialog title={t('Where to')} step={1} onBack={undefined}>
      <p className="grey fs14 mt-3 mb-0">
        {m.noDests
          ? tvar("{{ amount }} is in your lending account but isn't earning.", { amount: figureText(m.amount) })
          : tvar("{{ amount }} is in your lending account but isn't earning. Pick the coin to get.", { amount: figureText(m.amount) })}
      </p>
      {m.noDests && <p role="alert" className="warncolor fs14 mt-3 mb-0">{noPayoutText()}</p>}
      {m.moved && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.moved}</p>}
      {m.loadingDests && <div className="d-flex align-items-center grey mt-3"><Spinner className="me-2" />{t('Loading...')}</div>}
      {m.destsFailed && <p role="alert" className="warncolor fs14 mt-3 mb-0">{t("The swap service's list of coins couldn't be read. Try again in a moment.")}</p>}
      <div role="radiogroup" aria-label={t('Where to')} className="mt-3">
        {m.dests.map(d => (
          <button key={d.assetID} type="button" role="radio" aria-checked={d.assetID === m.destination?.assetID}
            className={`gold-pick-row w-100 d-flex align-items-center text-left px-3 py-2 mb-2 ${d.assetID === m.destination?.assetID ? 'selected' : ''}`}
            onClick={() => m.pickDest(d.assetID)}>
            <AssetLogo assetID={d.assetID} ticker={d.ticker} className="icon-32 me-3" />
            <span className="flex-grow-1">
              <span className="d-block demi fs14">{d.name}</span>
              <span className="d-block fs12 grey">{d.networkName ? tvar('{{ ticker }} on {{ network }}', { ticker: d.ticker, network: d.networkName }) : d.ticker}</span>
              {d.hint && <span className="d-block fs12 warncolor">{d.hint}</span>}
            </span>
          </button>
        ))}
      </div>
      {m.canLend && <button type="button" className="demi fs13 px-3 py-1 mt-2" onClick={m.switchMode}>{t('Lend it instead')}</button>}
    </Dialog>
  )
}

function Check ({ m }: { m: Model }) {
  const p = m.preview
  const f = m.figures
  // An account that can't be read ends the step as a problem does.
  const failed = (((!p || !f) && Boolean(m.problem)) || m.unread) && !m.frozen
  // Lending is offered as the other way only for a coin Caribou lends.
  const other = m.mode === 'lend'
    ? { label: t('Send it to your wallet instead'), onClick: m.switchMode }
    : m.canLend ? { label: t('Lend it instead'), onClick: m.switchMode } : undefined
  return (
    <Dialog title={title(m)} step={m.mode === 'send' ? 2 : undefined} onBack={m.mode === 'send' && !m.frozen ? m.toWhere : undefined}>
      {/* With no button, the note of the last answer heads the body. */}
      {failed && m.note && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.note}</p>}
      <div className="mt-3">
        <div className="section-label fs11 grey demi">{t("Isn't earning")}</div>
        <div className="mono fs24 demi mt-1">{m.amount ? coinText(m.amount) : '—'}</div>
        {m.amount && usdText(m.amount) && <div className="fs13 grey">{usdText(m.amount)}</div>}
      </div>
      {!p || !f
        ? (m.unread ? <p role="alert" className="warncolor fs14 mt-3 mb-0">{accountUnreadText()}</p> : m.problem ? <AccountProblemView problem={m.problem} /> : <Checking />)
        : (
          <div className="mt-3">
            {m.mode === 'lend' && f.rate && <Line label={t('Rate now')}>{f.rate} {t('a year, changes daily')}</Line>}
            {m.mode === 'send' && <Line label={t('You get about')}>{!f.get ? '—' : f.network ? tvar('{{ amount }} on {{ network }}', { amount: f.get, network: f.network }) : f.get}</Line>}
            {m.mode === 'send' && f.least && <div className="fs13 grey py-1">{tvar('The swap must deliver at least {{ amount }}.', { amount: f.least })}</div>}
            {f.time && m.mode === 'send' && <Line label={t('Time')}>{f.time}</Line>}
            <Line label={t('What it costs')} strong><span className="demi">{f.totalUsd === null ? t('Not known yet') : costText(f.totalUsd)}</span></Line>
            <div className="py-2 ps-3 border-bottom">
              <SubLine label={t("RHEA's fee, paid in NEAR from your lending account")}>{f.fee || '—'}</SubLine>
              {m.mode === 'send' && <SubLine label={t('The swap')}>{f.swapUsd === null ? '—' : costText(f.swapUsd)}</SubLine>}
              {m.mode === 'send' && <SubLine label={t("Caribou's fee")}>{f.caribou}</SubLine>}
            </div>
          </div>
          )}
      {failed && !m.unread && m.problem?.other && other && <Big onClick={other.onClick}>{other.label}</Big>}
      {failed && <Big ghost onClick={close}>{t('Close')}</Big>}
      {!failed && (
        <>
          <Recent shown={m.shown} highlight={m.highlight} now={m.now} />
          {m.waiting
            ? <Settling />
            : (
              <>
                {m.needsConsent && <LendConsent ticked={m.ticked} setTicked={m.setTicked} disabled={m.frozen} />}
                {m.requirePW && <Password id="unlent-pw" value={m.pw} onChange={m.setPW} disabled={m.sending} />}
                {m.note && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.note}</p>}
                {p && f && !m.frozen && m.problem && <AccountProblemView problem={m.problem} other={other} />}
                {p?.preparing && !m.frozen && <p role="status" className="grey fs13 mt-3 mb-0">{t('Another transfer is being prepared. The button works again once it is done.')}</p>}
                {p && f && !m.frozen && !m.problem && !m.fresh && <Updating />}
                <Big disabled={!m.canGo} onClick={m.go}>
                  {m.sending ? <span className="d-inline-flex align-items-center"><Spinner className="me-2" />{m.label}</span> : m.label}
                </Big>
                {!m.frozen && other && <Big ghost onClick={other.onClick}>{other.label}</Big>}
              </>
              )}
        </>
      )}
    </Dialog>
  )
}

function Way ({ m, op }: { m: Model, op: LendingOp }) {
  const p = accountProgress(op, m.now)
  const unlent = useUnlentAfter(op, m.tokenID)
  return (
    <Dialog title={p.title}>
      <Stages stages={p.stages} />
      {p.notice && <Notice kind={p.notice.kind} title={p.notice.title} text={p.notice.text} />}
      {!p.end && <p className="fs13 grey mt-3 mb-0">{t('You can close this. It carries on by itself, and Activity keeps track.')}</p>}
      <UnlentButtons tokenID={m.tokenID} amount={unlent} />
      {p.end && <Big ghost={unlent > 0} onClick={toEarn}>{t('See it in Earn')}</Big>}
      <Big ghost onClick={close}>{t('Close')}</Big>
    </Dialog>
  )
}
