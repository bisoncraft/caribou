import { useState } from 'react'
import t from '@caribou/shared/intl'
import { lending } from '@caribou/shared/lending'
import { opLine, outcomeText, stopText, stopTitle, useStopChecking } from '@caribou/shared/stopChecking'
import Spinner from './Spinner'
import { Big, Dialog, close } from './TransferParts'

// StopChecking is the confirmation that stops Caribou checking on an
// operation that stays unresolved. It moves no money, so it asks for no
// password. It can be closed at any time: a call under way carries on, so
// once "Stop checking" is pressed, "Keep checking" gives way to "Close". An
// answer that confirms the dismissal closes it at once.
export default function StopChecking ({ opID }: { opID: string }) {
  // The operation as it was when the confirmation opened.
  const [op] = useState(() => lending.ops?.find(o => o.id === opID) ?? null)
  const { phase, confirm, twin, returned } = useStopChecking(op, close)
  const pending = phase.kind === 'pending'
  if (!op) {
    return (
      <Dialog title={stopTitle()}>
        <Big ghost onClick={close}>{t('Close')}</Big>
      </Dialog>
    )
  }
  const line = opLine(op, twin)
  const out = phase.kind === 'done' ? outcomeText(phase.outcome, Date.now()) : null
  return (
    <Dialog title={stopTitle()}>
      <div className="border br5 p-3 mt-3">
        <div className="demi fs16">{line.what}</div>
        {line.detail && <div className="grey fs13 mt-1">{line.detail}</div>}
      </div>
      {returned && <p className="fs14 mt-3 mb-0">{returned}</p>}
      {out
        ? (
          <>
            <p role="alert" className="warncolor fs14 mt-3 mb-0">{out.lead}</p>
            {out.detail && <p className={`grey mt-2 mb-0 ${out.small ? 'fs12' : 'fs14'}`}>{out.detail}</p>}
            <Big ghost onClick={close}>{t('Close')}</Big>
          </>
          )
        : (
          <>
            <p className="fs14 mt-3 mb-0">{stopText()}</p>
            {pending && <p className="grey fs13 mt-2 mb-0">{t("Closing this won't cancel the request.")}</p>}
            <Big disabled={pending} onClick={confirm}>
              {pending
                ? <span className="d-inline-flex align-items-center"><Spinner className="me-2" />{t('Stop checking')}</span>
                : t('Stop checking')}
            </Big>
            <Big ghost onClick={close}>{pending ? t('Close') : t('Keep checking')}</Big>
          </>
          )}
    </Dialog>
  )
}
