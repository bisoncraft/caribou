import { Fragment, MouseEvent, MutableRefObject, ReactNode, useEffect, useId, useRef, useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import { useFlash } from '@caribou/shared/hooks'
import { LendingOp } from '@caribou/shared/lending'
import { lendsToken } from '@caribou/shared/cash'
import { consentParts } from '@caribou/shared/earnPage'
import { Stage, recentLine } from '@caribou/shared/addMoney'
import { newestShown, noAnswerText, refreshedText, tickFirstText } from '@caribou/shared/transfer'
import { AccountProblem } from '@caribou/shared/takeOut'
import WarnGlyph from '@caribou/shared/components/WarnGlyph'
import { copyText } from '../bridge'
import { Layer, useNav } from '../nav'
import { Check, ExternalLink, Icon, NavHeader, PasswordField, Segments, SlideToConfirm, Spinner } from './ui'
import { StageItem } from './SwapProgress'

// The parts the phone's lending series share: adding money, taking it out,
// and lending or sending on money that isn't earning (LendingFlow.tsx).
// They are the desktop dialogs' parts (desktop TransferParts.tsx) laid out
// for the phone.

// useLendingNav is where a series' buttons lead. A series is opened from
// Earn, so closing it goes back there. Another series
// or a trade replaces it, as a desktop dialog replaces another.
export function useLendingNav () {
  const nav = useNav()
  return {
    close: nav.back,
    open: (l: Layer) => nav.replace(l),
    openUnlent: (tokenID: string, mode: 'lend' | 'send') => nav.replace({ kind: 'unlent', tokenID, mode }),
    buy: (ticker: string) => nav.replace({ kind: 'swap', ticker, tickerSide: 'buy' })
  }
}

interface FlowProps {
  title: string
  // heading is a result's title, which may be long: it wraps above the
  // body, under the series' name in the header.
  heading?: string
  // step and total number the series' steps; the result screens leave
  // them out.
  step?: number
  total?: number
  // onBack returns to the step before; without it the header closes the
  // series. Once something was sent there is no way back, only closing,
  // and while a call is out not even that.
  onBack?: () => void
  busy?: boolean
  children: ReactNode
  // commit is a check step's password and slide, at the end of the
  // scrolling column; when the column is shorter than the screen it sits
  // at the bottom.
  commit?: ReactNode
  // foot holds buttons and at most one short line, pinned below the body.
  foot?: ReactNode
}

// Flow is a lending screen: the header, the step bar, the scrolling body
// and the pinned foot. A check step's body is one column ending with the
// password and the slide, so that nothing above them can go unseen.
export function Flow ({ title, heading, step, total = 2, onBack, busy, children, commit, foot }: FlowProps) {
  const nav = useNav()
  return (
    <div className='frame'>
      <NavHeader title={title} onBack={busy ? undefined : onBack ?? nav.back} close={!onBack} />
      {step !== undefined && (
        <div className='gold-steps'>
          <Segments n={step} of={total} label={tvar('Step {{ n }} of {{ total }}', { n: String(step), total: String(total) })} />
        </div>
      )}
      <div className='scroll'>
        <div className={commit ? 'body body-col lend-column' : 'body'}>
          {heading && <h2 className='lend-title'>{heading}</h2>}
          {children}
          {commit && <div className='gold-commit lend-commit'>{commit}</div>}
        </div>
      </div>
      {foot && <div className='foot'><div className='gold-commit'>{foot}</div></div>}
    </div>
  )
}

export function Notice ({ kind, title, text, detail, children }: { kind: 'ok' | 'warn' | 'info', title: string, text?: string, detail?: string, children?: ReactNode }) {
  return (
    <div role={kind === 'warn' ? 'alert' : 'status'} className='earn-notice mt16'>
      <div className='earn-notice-head'>
        <span className={`earn-notice-icon ${kind === 'warn' ? 'warncolor' : kind === 'ok' ? 'pos' : 'grey'}`}>
          {kind === 'warn' ? <WarnGlyph /> : <Icon name={kind === 'ok' ? 'check' : 'info'} />}
        </span>
        <div className='grow'>
          {title && <div className='fs15 demi'>{title}</div>}
          {text && <p className={`fs14 grey ${title ? 'mt4' : ''}`}>{text}</p>}
          {detail && <p className='fs12 grey mt4'>{detail}</p>}
          {children}
        </div>
      </div>
    </div>
  )
}

// Acts are a notice's or a problem's buttons, stacked.
export function Acts ({ children }: { children: ReactNode }) {
  return <div className='earn-notice-acts'>{children}</div>
}

export function Line ({ label, children, strong }: { label: string, children: ReactNode, strong?: boolean }) {
  return (
    <div className='kv'>
      <span className={strong ? 'demi lend-strong' : ''}>{label}</span>
      <span className='gold-val'>{children}</span>
    </div>
  )
}

// Costs are the parts of "What it costs", under its line.
export function Costs ({ children }: { children: ReactNode }) {
  return <div className='lend-costs'>{children}</div>
}

export function SubLine ({ label, children }: { label: string, children: ReactNode }) {
  return (
    <div className='lend-sub'>
      <span>{label}</span>
      <span className='gold-val'>{children}</span>
    </div>
  )
}

// Big is a figure under its label, as the check steps' first lines.
export function Big ({ label, value, sub, green, children }: { label: string, value: string, sub?: string, green?: boolean, children?: ReactNode }) {
  return (
    <div className='mt16'>
      <span className='lbl'>{label}</span>
      <div className={`gold-big mt4 ${value === '—' ? '' : 'mono'} ${green ? 'pos' : ''}`}>{value}</div>
      {sub && <div className='fs13 grey'>{sub}</div>}
      {children}
    </div>
  )
}

export function Checking () {
  return <p role='status' className='gold-status fs14 grey mt16'><Spinner small />{t('Checking the figures...')}</p>
}

const STAGE_STATE = { done: 'done', now: 'current', wait: 'waiting', failed: 'failed' } as const

// Stages are a transfer's stages, as the gold trades show theirs.
export function Stages ({ stages }: { stages: Stage[] }) {
  return (
    <ol className='swap-steps gold-stages' aria-label={t('Progress')}>
      {stages.map((s, i) => {
        const state = STAGE_STATE[s.state]
        return <StageItem key={s.title} label={s.title} sub={s.sub || undefined} state={state} first={i === 0} barDone={state === 'done' || state === 'current'} />
      })}
    </ol>
  )
}

// useSeen keeps the transfers a check step has listed (Recent). It lives in
// the step, not the list, which leaves while new figures are fetched after
// a refusal: one that turned up meanwhile is still an arrival.
export function useSeen () {
  return useRef<Set<string> | null>(null)
}

// Recent lists the transfers a preview showed: under way, or of the same
// direction in the last day.
// The three newest are listed, then how many more there are. It is shown
// from the first figures on; an entry that arrives after them is scrolled
// into view.
export function Recent ({ shown, highlight, now, seen }: { shown: LendingOp[], highlight: string[], now: number, seen: MutableRefObject<Set<string> | null> }) {
  const ref = useRef<HTMLDivElement>(null)
  const ids = shown.map(o => o.id).join(' ')
  useEffect(() => {
    const before = seen.current
    const fresh = before !== null && shown.some(o => !before.has(o.id))
    const all = before ?? new Set<string>()
    for (const o of shown) all.add(o.id)
    seen.current = all
    if (fresh) showArrival(ref.current)
  }, [ids])
  if (shown.length === 0) return null
  const { rows, more } = newestShown(shown)
  return (
    <div ref={ref} className='mt16'>
      <span className='lbl'>{t('Already under way or just done')}</span>
      <ul className='lend-recent mt4'>
        {rows.map(o => <li key={o.id} className={`fs13 ${highlight.includes(o.id) ? 'lend-recent-new demi' : ''}`}>{recentLine(o, now)}</li>)}
      </ul>
      {more > 0 && <p className='fs13 grey mt4'>{tvar('and {{ n }} more', { n: String(more) })}</p>}
    </div>
  )
}

// Consent is the tick for a first lend, when one is asked for: one
// sentence with RHEA Finance's terms and privacy policy linked inline. The
// sentence names the checkbox and ticks it when tapped, except on a link,
// which opens its page and leaves the tick as it is. The links sit beside
// the checkbox's button, never inside it.
export function Consent ({ needs, ticked, setTicked, frozen }: { needs: boolean, ticked: boolean, setTicked: (b: boolean) => void, frozen: boolean }) {
  const textID = useId()
  if (!needs) return null
  const toggle = (e: MouseEvent<HTMLSpanElement>) => {
    if (frozen || (e.target as Element).closest('a')) return
    setTicked(!ticked)
  }
  return (
    <div className={`lend-consent check-row mt16${frozen ? ' off' : ''}`}>
      <button type='button' role='checkbox' aria-checked={ticked} aria-labelledby={textID} disabled={frozen} onClick={() => setTicked(!ticked)}>
        <Check on={ticked} />
      </button>
      <span id={textID} onClick={toggle}>
        {consentParts().map((p, i) => p.href
          ? <ExternalLink key={i} href={p.href} className='link'>{p.text}</ExternalLink>
          : <Fragment key={i}>{p.text}</Fragment>)}
      </span>
    </div>
  )
}

// showInView scrolls an element into view, as little as needed.
function showInView (el: Element | null) {
  el?.scrollIntoView?.({ block: 'nearest' })
}

// focusTimer is the pending scroll to the slide after the password was
// focused (Commit). One series is on screen at a time.
let focusTimer: ReturnType<typeof setTimeout> | undefined

// NoteHead is the note of the last answer at the head of a check step's
// body, when the step has no slide to hold it (Commit): no figures yet, or
// figures with a problem that ends the step. What the last attempt came to
// is never out of sight; it is scrolled to when it appears.
export function NoteHead ({ text }: { text: string }) {
  const ref = useRef<HTMLParagraphElement>(null)
  useEffect(() => { if (text) showArrival(ref.current) }, [text])
  return text ? <p ref={ref} role='alert' className='fs14 warncolor mb12'>{text}</p> : null
}

// showArrival scrolls to something that arrived while the step is open: a
// note, a problem, a listed transfer. The view stays there: a pending
// scroll to the slide is cancelled.
function showArrival (el: Element | null) {
  clearTimeout(focusTimer)
  focusTimer = undefined
  showInView(el)
}

// Settling is the foot while a lost call is settled. Closing leaves the
// transfer open: the next lending series opened settles it.
export function Settling () {
  const go = useLendingNav()
  return (
    <>
      <p role='status' className='gold-status fs14 warncolor'><Spinner small />{noAnswerText()}</p>
      <button type='button' className='btn secondary' onClick={go.close}>{t('Close')}</button>
    </>
  )
}

interface CommitProps {
  // status is what the check step has to say above the password: a note,
  // a problem, or why the slide is off. noted is set when it holds a note
  // or a problem, which then explains a dropped drag.
  status: ReactNode
  noted: boolean
  // tickFirst is set when the tick is all that keeps the slide off.
  tickFirst?: boolean
  requirePW: boolean
  pw: string
  setPW: (s: string) => void
  sending: boolean
  // fresh is whether the figures are new enough to send; refreshed whether
  // the last release found them too old.
  fresh: boolean
  refreshed: boolean
  quiet: boolean
  slide: string
  slideKey: string
  canGo: boolean
  go: () => void
  // hold is told when the slide is pressed and let go (SlideToConfirm
  // onHold).
  hold?: (on: boolean) => void
}

// Commit is the end of a check step's column: what stands in the way, the
// password and the slide. A note or a problem that arrives while the step
// is open is scrolled into view, and focusing the password brings the
// slide into view with it, above an open keyboard. While the figures are
// too old, "Updating the figures..." is shown and the slide is off. After a
// release that found them too old, or a drag dropped because the figures
// changed under it, the figures shown are new and are to be checked again,
// unless a note or a problem already says why; the line goes at the next
// release. quiet leaves both out for a step with something else to say. A
// change of inputs leaves the check step, or for money that isn't earning
// changes the mode, by which Commit is keyed; either starts it afresh.
export function Commit ({ status, noted, tickFirst, requirePW, pw, setPW, sending, fresh, refreshed, quiet, slide, slideKey, canGo, go, hold }: CommitProps) {
  const [dropped, setDropped] = useState(false)
  const statusRef = useRef<HTMLDivElement>(null)
  const slideRef = useRef<HTMLDivElement>(null)
  const said = useRef<string | null>(null)
  useEffect(() => {
    const text = statusRef.current?.textContent ?? ''
    // A note or a problem already there when the slide comes, as after a
    // refusal, is scrolled to as well: the column grew under it while the
    // new figures were fetched. A fresh step's first figures bring none, so
    // nothing moves then; a line on its own, such as another transfer being
    // prepared, is no arrival.
    if (text !== '' && text !== said.current && (said.current !== null || noted)) showArrival(statusRef.current)
    said.current = text
  })
  useEffect(() => () => { clearTimeout(focusTimer); focusTimer = undefined }, [])
  // The keyboard takes its room after the focus: the slide is brought into
  // view again once it has.
  const focused = () => {
    showInView(slideRef.current)
    clearTimeout(focusTimer)
    focusTimer = setTimeout(() => { focusTimer = undefined; showInView(slideRef.current) }, KEYBOARD_MS)
  }
  return (
    <>
      <div ref={statusRef} className='lend-status'>
        {status}
        {!quiet && !noted && fresh && (refreshed || dropped) && <p role='alert' className='fs14 warncolor'>{refreshedText()}</p>}
      </div>
      {!quiet && !fresh && <p role='status' className='gold-status fs13 grey'><Spinner small />{t('Updating the figures...')}</p>}
      {requirePW && <div onFocus={focused}><PasswordField id='lend-pw' value={pw} onChange={setPW} placeholder={t('App password')} disabled={sending} /></div>}
      {tickFirst && <p role='status' className='fs13 grey'>{tickFirstText()}</p>}
      <div ref={slideRef}>
        <SlideToConfirm label={slide} busyLabel={t('Sending...')} onCommit={() => { setDropped(false); go() }} disabled={!canGo} busy={sending}
          resetKey={slideKey} onDrop={() => setDropped(true)} onHold={hold} />
      </div>
    </>
  )
}

const KEYBOARD_MS = 350

// CopyRow is a figure with a button that copies it.
function CopyRow ({ label, value, shown }: { label: string, value: string, shown?: string }) {
  const [copied, flash] = useFlash(1500)
  return (
    <div className='lend-copy'>
      <div className='grow'>
        <span className='lbl'>{label}</span>
        <span className={`mono fs14 lend-copy-value ${copied ? 'pos' : ''}`}>{shown ?? value}</span>
      </div>
      <button type='button' className='ib' aria-label={copied ? t('Copied') : tvar('Copy {{ what }}', { what: label })}
        onClick={async () => { if (await copyText(value)) flash() }}>
        <Icon name='copy' />
      </button>
    </div>
  )
}

// AccountProblemView says why a take-out or unlent money has no figures,
// with the NEAR to send, and the other way when it may work.
export function AccountProblemView ({ problem, other }: { problem: AccountProblem, other?: { label: string, onClick: () => void } }) {
  if (problem.topUp) {
    return (
      <Notice kind='warn' title={problem.lead} text={problem.detail}>
        <div className='mt12'>
          <CopyRow label={t('NEAR to send')} value={problem.topUp.amount} shown={`${problem.topUp.amount} NEAR`} />
          <CopyRow label={t('Your lending account')} value={problem.topUp.account} />
        </div>
      </Notice>
    )
  }
  return (
    <div role='alert'>
      <p className='fs14 warncolor'>{problem.lead}</p>
      {problem.detail && <p className='fs12 grey mt4'>{problem.detail}</p>}
      {other && problem.other && <button type='button' className='btn secondary earn-act mt12' onClick={other.onClick}>{other.label}</button>}
    </div>
  )
}

// UnlentButtons offer to lend or send on a coin's money that isn't earning,
// shown only while the account holds some now. Lending is offered only for
// a coin Caribou lends.
export function UnlentButtons ({ tokenID, amount }: { tokenID: string, amount: number }) {
  const go = useLendingNav()
  if (!(amount > 0)) return null
  return (
    <>
      {lendsToken(tokenID) && <button type='button' className='btn' onClick={() => go.openUnlent(tokenID, 'lend')}>{t('Lend it')}</button>}
      <button type='button' className={lendsToken(tokenID) ? 'btn secondary' : 'btn'} onClick={() => go.openUnlent(tokenID, 'send')}>{t('Send it to your wallet')}</button>
    </>
  )
}

// EndButton closes a series' last screen: "Done" once the transfer has
// ended, "Close" while it is under way. Either goes back to Earn. It is the
// main button when nothing is offered above it.
export function EndButton ({ ended, alone }: { ended: boolean, alone: boolean }) {
  const go = useLendingNav()
  return <button type='button' className={alone && ended ? 'btn' : 'btn secondary'} onClick={go.close}>{ended ? t('Done') : t('Close')}</button>
}

// Carries says that a transfer under way carries on without the screen.
export function Carries () {
  return <p className='fs13 grey mt16'>{t('takeout_close_safe')}</p>
}
