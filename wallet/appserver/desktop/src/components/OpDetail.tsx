import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import Doc from '@caribou/shared/doc'
import { useFlash } from '@caribou/shared/hooks'
import { DetailLine, DetailTx, useOpDetail } from '@caribou/shared/opDetail'
import Spinner from './Spinner'
import { Big, Dialog, Line, Notice, Stages, SubLine, close } from './TransferParts'

// OpDetail is a lending operation's details: its title and stages
// (opDetail), its figures from the record, when it started and ended, and
// its transactions. It only reads: it never sends or settles anything. It
// closes once the operation is no longer among those read.
export default function OpDetail ({ opID }: { opID: string }) {
  const { detail } = useOpDetail(opID, close)
  if (!detail) {
    return (
      <form className="modal earn-dialog p-4 flex-center" onSubmit={e => e.preventDefault()}>
        <Spinner size={20} />
      </form>
    )
  }
  return (
    <Dialog title={detail.title}>
      <Stages stages={detail.stages} />
      {detail.notice && <Notice kind={detail.notice.kind} title={detail.notice.title} text={detail.notice.text} detail={detail.notice.detail} />}
      <div className="mt-3">
        {detail.figures.map(f => <Figure key={f.label} line={f} />)}
        {detail.cost && (
          <>
            <Line label={t('What it cost')} strong><span className="demi">{detail.cost.total || '—'}</span></Line>
            <div className="py-2 ps-3 border-bottom">
              {detail.cost.parts.map(p => <SubLine key={p.label} label={p.label}>{p.value}</SubLine>)}
            </div>
          </>
        )}
        <Line label={t('Started')}>{detail.started || '—'}</Line>
        {detail.finished && <Line label={t('Finished')}>{detail.finished}</Line>}
      </div>
      {detail.txs.length > 0 && (
        <div className="mt-4">
          <div className="section-label fs11 grey demi">{t('Transactions')}</div>
          {detail.txs.map(x => <TxLine key={x.label + x.id} tx={x} />)}
        </div>
      )}
      {detail.canDismiss && <Big ghost onClick={() => app.setForm({ form: 'stopchecking', data: { opID } })}>{t('Stop checking on it')}</Big>}
      <Big ghost onClick={close}>{t('Close')}</Big>
    </Dialog>
  )
}

function Figure ({ line }: { line: DetailLine }) {
  return (
    <Line label={line.label}>
      <span className="d-block mono">{line.value}</span>
      {line.notes.map(n => <span key={n} className="d-block grey fs12">{n}</span>)}
    </Line>
  )
}

// TxLine is a recorded ID with a button that copies it and, where an
// explorer is known, a link to it.
function TxLine ({ tx }: { tx: DetailTx }) {
  const [copied, flash] = useFlash(1500)
  const copy = async () => {
    await navigator.clipboard.writeText(tx.id)
    flash()
  }
  return (
    <div className="d-flex align-items-center justify-content-between border-top py-2">
      <span className="me-3">
        <span className="d-block fs12 grey">{tx.label}</span>
        <span className={`d-block mono fs14 ${copied ? 'accent-green' : ''}`} title={tx.id}>{Doc.shortenAddress(tx.id)}</span>
        {tx.url && <a href={tx.url} target="_blank" rel="noopener noreferrer" className="d-block fs12">{t('View in block explorer')}</a>}
      </span>
      <button type="button" className="icon-btn d-inline-flex align-items-center justify-content-center p-0 border-0 ico-copy fs14"
        aria-label={copied ? t('Copied!') : tvar('Copy {{ what }}', { what: tx.label })} onClick={copy} />
    </div>
  )
}
