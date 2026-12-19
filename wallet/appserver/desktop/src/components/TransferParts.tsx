import { ReactNode } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { useFlash } from '@caribou/shared/hooks'
import { LendingOp } from '@caribou/shared/lending'
import { lendsToken } from '@caribou/shared/cash'
import { Stage as StageModel, recentLine } from '@caribou/shared/addMoney'
import { noAnswerText } from '@caribou/shared/transfer'
import { AccountProblem } from '@caribou/shared/takeOut'
import WarnGlyph from '@caribou/shared/components/WarnGlyph'
import PasswordInput from './PasswordInput'
import Spinner from './Spinner'

// The parts the lending dialogs share: Add money (AddMoney.tsx), Take out
// (TakeOut.tsx), and lending or sending on unlent money (Unlent.tsx).

export const close = () => app.setForm({ form: '', data: {} })
export const toEarn = () => { close(); app.loadPage('earn') }

// openUnlent opens the dialog for a coin's money that isn't earning, to
// lend it or to send it to the wallet.
export const openUnlent = (tokenID: string, mode: 'lend' | 'send') => app.setForm({ form: 'unlent', data: { tokenID, mode } })

interface DialogProps {
  title: string
  step?: number
  total?: number
  onBack?: () => void
  children: ReactNode
}

export function Dialog ({ title, step, total = 2, onBack, children }: DialogProps) {
  return (
    <form className="modal earn-dialog" onSubmit={e => e.preventDefault()}>
      <div className="px-4 pt-4">
        {step !== undefined && (
          <div className="section-label fs11 grey demi mb-1">{tvar('Step {{ n }} of {{ total }}', { n: String(step), total: String(total) })}</div>
        )}
        <div className="d-flex align-items-center">
          {onBack && (
            <button type="button" aria-label={t('Back')} className="gold-icon-button p-0 me-2" onClick={onBack}>
              <span className="ico-arrow-left fs16" />
            </button>
          )}
          <h2 className="fs24 demi m-0">{title}</h2>
        </div>
      </div>
      <div className="px-4 pb-4">{children}</div>
    </form>
  )
}

export function Notice ({ kind, title, text, detail, children }: { kind: 'ok' | 'warn' | 'info', title: string, text?: string, detail?: string, children?: ReactNode }) {
  return (
    <div role={kind === 'warn' ? 'alert' : 'status'} className="earn-notice d-flex p-3 mt-3">
      <span className={`earn-notice-icon fs18 me-3 ${kind === 'warn' ? 'warncolor' : kind === 'ok' ? 'accent-green' : 'grey'}`}>
        {kind === 'warn' ? <WarnGlyph className="d-block" /> : <span className={kind === 'ok' ? 'ico-check' : 'ico-info'} aria-hidden="true" />}
      </span>
      <div className="flex-grow-1">
        {title && <div className="fs16 demi">{title}</div>}
        {text && <p className={`grey mb-0 ${title ? 'mt-1' : 'mt-0'}`}>{text}</p>}
        {detail && <p className="grey fs12 mt-1 mb-0">{detail}</p>}
        {children}
      </div>
    </div>
  )
}

export function Big ({ children, disabled, onClick, ghost }: { children: ReactNode, disabled?: boolean, onClick: () => void, ghost?: boolean }) {
  return (
    <div className="flex-stretch-column mt-4">
      <button type={ghost ? 'button' : 'submit'} className={`${ghost ? '' : 'feature '}demi py-2`} disabled={disabled} onClick={onClick}>{children}</button>
    </div>
  )
}

export function Line ({ label, children, strong }: { label: string, children: ReactNode, strong?: boolean }) {
  return (
    <div className="d-flex justify-content-between align-items-baseline py-2 border-bottom fs14">
      <span className={`gold-line-label ${strong ? 'demi' : 'grey'}`}>{label}</span>
      <span className="gold-line-value text-right ms-3">{children}</span>
    </div>
  )
}

export function SubLine ({ label, children }: { label: string, children: ReactNode }) {
  return (
    <div className="d-flex justify-content-between fs13 grey">
      <span className="me-3">{label}</span>
      <span className="text-right">{children}</span>
    </div>
  )
}

export function Checking () {
  return <div className="d-flex align-items-center grey mt-3"><Spinner className="me-2" />{t('Checking the figures...')}</div>
}

export function Stage ({ s }: { s: StageModel }) {
  const cls = s.state === 'now' ? 'current' : s.state === 'wait' ? 'waiting' : s.state
  return (
    <li className="d-flex align-items-center py-2">
      <span className={`gold-stage earn-stage icon-24 flex-center me-3 ${cls}`} aria-hidden="true">
        {s.state === 'done' && (
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round">
            <path d="M5 12.5l4.5 4.5L19 7.5" />
          </svg>
        )}
        {s.state === 'now' && <Spinner size={16} />}
        {s.state === 'failed' && <span className="ico-close fs12" />}
      </span>
      <span>
        <span className={`d-block fs16 ${s.state === 'wait' ? 'grey' : 'demi'}`}>{s.title}</span>
        {s.sub && <span className="d-block fs13 grey">{s.sub}</span>}
      </span>
    </li>
  )
}

export function Stages ({ stages }: { stages: StageModel[] }) {
  return (
    <ol className="gold-stages mt-3 mb-0 p-0">
      {stages.map(s => <Stage key={s.title} s={s} />)}
    </ol>
  )
}

// Recent lists the transfers a preview showed: under way, or of the same
// direction in the last day.
export function Recent ({ shown, highlight, now }: { shown: LendingOp[], highlight: string[], now: number }) {
  if (shown.length === 0) return null
  return (
    <div className="mt-3">
      <div className="section-label fs11 grey demi mb-1">{t('Already under way or just done')}</div>
      <ul className="earn-recent p-0 m-0">
        {shown.map(o => (
          <li key={o.id} className={`fs13 px-2 py-1 ${highlight.includes(o.id) ? 'earn-recent-new demi' : ''}`}>{recentLine(o, now)}</li>
        ))}
      </ul>
    </div>
  )
}

// Settling is the wait while a lost call is settled. Closing leaves the
// transfer open: a lending dialog opened again settles it.
export function Settling () {
  return (
    <>
      <p role="status" className="warncolor fs14 mt-3 mb-0 d-flex align-items-start"><Spinner size={14} className="me-2 mt-1" />{noAnswerText()}</p>
      <Big ghost onClick={close}>{t('Close')}</Big>
    </>
  )
}

export function Password ({ id, value, onChange, disabled }: { id: string, value: string, onChange: (s: string) => void, disabled: boolean }) {
  return (
    <div className="mt-3">
      <label htmlFor={id} className="fs12 grey">{t('App password')}</label>
      <PasswordInput id={id} value={value} onChange={e => onChange(e.target.value)} disabled={disabled} />
    </div>
  )
}

export function Updating () {
  return <p role="status" className="grey fs13 mt-3 mb-0 d-flex align-items-center"><Spinner size={12} className="me-2" />{t('Updating the figures...')}</p>
}

// CopyRow is a figure with a button that copies it.
function CopyRow ({ label, value, shown }: { label: string, value: string, shown?: string }) {
  const [copied, flash] = useFlash(1500)
  const copy = async () => {
    await navigator.clipboard.writeText(value)
    flash()
  }
  return (
    <div className="d-flex align-items-center justify-content-between border-top py-2">
      <span className="me-3">
        <span className="d-block fs12 grey">{label}</span>
        <span className={`d-block mono fs14 earn-copy-value ${copied ? 'accent-green' : ''}`}>{shown ?? value}</span>
      </span>
      <button type="button" className="icon-btn d-inline-flex align-items-center justify-content-center p-0 border-0 ico-copy fs14"
        aria-label={copied ? t('Copied!') : tvar('Copy {{ what }}', { what: label })} onClick={copy} />
    </div>
  )
}

// AccountProblemView says why a take-out or unlent money has no figures,
// with the NEAR to send, and the other way when it may work.
export function AccountProblemView ({ problem, other }: { problem: AccountProblem, other?: { label: string, onClick: () => void } }) {
  if (problem.topUp) {
    return (
      <Notice kind="warn" title={problem.lead} text={problem.detail}>
        <div className="mt-2">
          <CopyRow label={t('NEAR to send')} value={problem.topUp.amount} shown={`${problem.topUp.amount} NEAR`} />
          <CopyRow label={t('Your lending account')} value={problem.topUp.account} />
        </div>
      </Notice>
    )
  }
  return (
    <div role="alert" className="mt-3">
      <div className="warncolor fs14">{problem.lead}</div>
      {problem.detail && <div className="grey fs12 mt-1">{problem.detail}</div>}
      {other && problem.other && <button type="button" className="demi fs13 px-3 py-1 mt-2" onClick={other.onClick}>{other.label}</button>}
    </div>
  )
}

// UnlentButtons offer to lend or send on a coin's money that isn't earning,
// shown only while the account holds some now.
export function UnlentButtons ({ tokenID, amount }: { tokenID: string, amount: number }) {
  if (!(amount > 0)) return null
  return (
    <div className="d-flex mt-4">
      {lendsToken(tokenID) && <button type="button" className="feature demi flex-grow-1 py-2 me-2" onClick={() => openUnlent(tokenID, 'lend')}>{t('Lend it')}</button>}
      <button type="button" className="demi flex-grow-1 py-2" onClick={() => openUnlent(tokenID, 'send')}>{t('Send it to your wallet')}</button>
    </div>
  )
}
