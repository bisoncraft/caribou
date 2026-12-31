import app from '@caribou/shared/application'
import { LendingOp } from '@caribou/shared/lending'
import { opView } from '@caribou/shared/lendingFeed'
import AssetLogo from './AssetLogo'
import Spinner from './Spinner'

// openOpDetail opens a lending operation's details (OpDetail.tsx).
export const openOpDetail = (opID: string) => app.setForm({ form: 'opdetail', data: { opID } })

// OpRow is a lending operation's row in the Activity feed: putting money to
// work or taking it out, its network and date, the amount and, for a
// withdrawal, the interest in it. A note on where the records show money
// was sent wraps under the title while the amount stays put. Like the other
// rows it is a button: it opens the operation's details.
export default function OpRow ({ op }: { op: LendingOp }) {
  const v = opView(op)
  const open = () => openOpDetail(op.id)
  return (
    <div
      className={`activity-row d-flex align-items-center pointer mb-2 ${v.outcome === 'active' ? 'activity-row-unconfirmed' : ''}`}
      role="button"
      tabIndex={0}
      onClick={open}
      onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); open() } }}
    >
      <AssetLogo assetID={op.walletAssetID} ticker={v.ticker} className="icon-32 me-3" />
      <div className="flex-grow-1 activity-main me-3">
        <div className="fs14 demi">{v.title}</div>
        <div className="grey fs12 d-flex align-items-center">
          {v.outcome === 'active' && <Spinner size={10} className="me-1" />}
          <span>{v.sub}</span>
        </div>
        {v.interest && <div className="accent-green fs12">{v.interest}</div>}
        {v.note && <div className="grey fs12 mt-1">{v.note}</div>}
      </div>
      <div className="text-right activity-amount">
        <div className={`fs14 mono ${v.incoming ? 'tx-amt-pos' : ''}`}>{v.amount || '—'}</div>
        {v.usd && <div className="grey fs12 mono">{v.usd}</div>}
      </div>
    </div>
  )
}
