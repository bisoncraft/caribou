import { useState } from 'react'
import t from '@caribou/shared/intl'
import { lending } from '@caribou/shared/lending'
import { opLine, outcomeText, stopText, stopTitle, useStopChecking } from '@caribou/shared/stopChecking'
import { Sheet, Spinner } from './ui'

// StopSheet is the confirmation that stops Caribou checking on an operation
// that stays unresolved. It moves no money, so it asks for no password and
// has no slide. It can be closed at any time: a call under way carries on,
// so once "Stop checking" is pressed, "Keep checking" gives way to "Close".
// An answer that confirms the dismissal closes it at once.
export default function StopSheet ({ opID, onClose }: { opID: string, onClose: () => void }) {
  // The operation as it was when the confirmation opened.
  const [op] = useState(() => lending.ops?.find(o => o.id === opID) ?? null)
  const { phase, confirm, twin, returned } = useStopChecking(op, onClose)
  const pending = phase.kind === 'pending'
  const out = phase.kind === 'done' ? outcomeText(phase.outcome, Date.now()) : null
  const foot = out || !op
    ? <button type='button' className='btn secondary' onClick={onClose}>{t('Close')}</button>
    : (
      <>
        <button type='button' className='btn' disabled={pending} onClick={confirm}>
          {pending && <Spinner small />}{t('Stop checking')}
        </button>
        <button type='button' className='btn secondary' onClick={onClose}>{pending ? t('Close') : t('Keep checking')}</button>
      </>
      )
  const line = op ? opLine(op, twin) : null
  return (
    <Sheet title={stopTitle()} onClose={onClose} foot={foot}>
      {line && (
        <div className='stop-op'>
          <div className='fs15 demi'>{line.what}</div>
          {line.detail && <div className='fs13 grey mt4'>{line.detail}</div>}
        </div>
      )}
      {returned && <p className='fs14 mt12'>{returned}</p>}
      {out
        ? (
          <>
            <p role='alert' className='warncolor fs14 mt12'>{out.lead}</p>
            {out.detail && <p className={`grey mt8 ${out.small ? 'fs12' : 'fs14'}`}>{out.detail}</p>}
          </>
          )
        : op && (
          <>
            <p className='fs14 mt12'>{stopText()}</p>
            {pending && <p className='fs13 grey mt8'>{t("Closing this won't cancel the request.")}</p>}
          </>
        )}
    </Sheet>
  )
}
