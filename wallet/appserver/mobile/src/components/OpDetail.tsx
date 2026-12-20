import { useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import Doc from '@caribou/shared/doc'
import { useFlash } from '@caribou/shared/hooks'
import { DetailLine, DetailTx, useOpDetail } from '@caribou/shared/opDetail'
import { openTransfer } from '@caribou/shared/transfer'
import { copyText } from '../bridge'
import { useNav } from '../nav'
import { ExternalLink, Icon, NavHeader, Spinner } from './ui'
import { Costs, Line, Notice, Stages, SubLine } from './LendingParts'
import StopSheet from './StopSheet'

// OpDetailScreen is a lending operation's details, the desktop dialog's
// (desktop OpDetail.tsx) laid out for the phone under a fixed header, as
// the swap details are: its title and stages (opDetail), its figures from
// the record, when it started and ended, and its transactions. It only
// reads: it never sends or settles anything. It goes back once the
// operation is no longer among those read.
export default function OpDetailScreen ({ opID }: { opID: string }) {
  const nav = useNav()
  const { detail } = useOpDetail(opID, nav.back)
  // stop is set while the confirmation to stop checking is open.
  const [stop, setStop] = useState(false)
  const askStop = () => {
    // A transfer whose execute call got no answer is settled first, as
    // from Earn (one open confirmation).
    if (openTransfer()) nav.push({ kind: 'addMoney' })
    else setStop(true)
  }
  const foot = (
    <div className='gold-commit'>
      {detail?.canDismiss && <button type='button' className='btn secondary' onClick={askStop}>{t('Stop checking on it')}</button>}
      <button type='button' className='btn secondary' onClick={nav.back}>{t('Close')}</button>
    </div>
  )
  return (
    <div className='frame'>
      <NavHeader title={t('Details')} onBack={nav.back} />
      <div className='scroll'>
        {detail
          ? (
            <div className='body'>
              <h2 className='lend-title'>{detail.title}</h2>
              <Stages stages={detail.stages} />
              {detail.notice && <Notice kind={detail.notice.kind} title={detail.notice.title} text={detail.notice.text} detail={detail.notice.detail} />}
              <div className='kvs mt16'>
                {detail.figures.map(f => <Figure key={f.label} line={f} />)}
                {detail.cost && (
                  <>
                    <Line label={t('What it cost')} strong><span className='demi'>{detail.cost.total || '—'}</span></Line>
                    <Costs>{detail.cost.parts.map(p => <SubLine key={p.label} label={p.label}>{p.value}</SubLine>)}</Costs>
                  </>
                )}
                <Line label={t('Started')}>{detail.started || '—'}</Line>
                {detail.finished && <Line label={t('Finished')}>{detail.finished}</Line>}
              </div>
              {detail.txs.length > 0 && (
                <div className='mt16'>
                  <span className='lbl'>{t('Transactions')}</span>
                  {detail.txs.map(x => <TxLine key={x.label + x.id} tx={x} />)}
                </div>
              )}
            </div>
            )
          : <div className='body center'><Spinner large /></div>}
      </div>
      <div className='foot'>{foot}</div>
      {stop && <StopSheet opID={opID} onClose={() => setStop(false)} />}
    </div>
  )
}

function Figure ({ line }: { line: DetailLine }) {
  return (
    <Line label={line.label}>
      <span className='block mono'>{line.value}</span>
      {line.notes.map(n => <span key={n} className='block fs12 grey'>{n}</span>)}
    </Line>
  )
}

// TxLine is a recorded ID with a button that copies it and, where an
// explorer is known, a link to it.
function TxLine ({ tx }: { tx: DetailTx }) {
  const [copied, flash] = useFlash(1500)
  return (
    <div className='lend-copy'>
      <div className='grow'>
        <span className='block fs12 grey'>{tx.label}</span>
        <span className={`mono fs14 lend-copy-value ${copied ? 'pos' : ''}`}>{Doc.shortenAddress(tx.id)}</span>
        {tx.url && <ExternalLink href={tx.url} className='block fs13 accent'>{t('View in block explorer')}</ExternalLink>}
      </div>
      <button type='button' className='ib' aria-label={copied ? t('Copied!') : tvar('Copy {{ what }}', { what: tx.label })}
        onClick={async () => { if (await copyText(tx.id)) flash() }}>
        <Icon name='copy' />
      </button>
    </div>
  )
}
