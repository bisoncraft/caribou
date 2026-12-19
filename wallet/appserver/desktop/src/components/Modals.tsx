import { MouseEvent, useEffect, useRef, useState } from 'react'
import Receive from './Receive'
import Send from './Send'
import Swap from './Swap'
import RecoverSwaps from './RecoverSwaps'
import ActivateAsset from './ActivateAsset'
import ActivateNetwork from './ActivateNetwork'
import TxDetail from './TxDetail'
import { BuyGold, SellGold } from './GoldTrade'
import { AddCash } from './Cash'
import AddMoney from './AddMoney'
import TakeOut from './TakeOut'
import Unlent from './Unlent'
import StopChecking from './StopChecking'
import OpDetail from './OpDetail'
import { openTransfer } from '@caribou/shared/transfer'
import { OpSupply, OpSweep, OpWithdraw } from '@caribou/shared/lending'
import { FormData } from '@caribou/shared/registry'
import app from '@caribou/shared/application'
import { modalBusy } from './modalBusy'

interface ModalsParams {
  fd: FormData
}

export default function Modals ({ fd }: ModalsParams) {
  // Only close when a full click both starts and ends on the backdrop. The
  // click event fires on the common ancestor of the mousedown and mouseup
  // targets, so a drag that starts inside the form (e.g. selecting text in an
  // input) and releases on the backdrop would otherwise close the modal. We
  // record whether the press began on the backdrop and require that too.
  const downOnBackground = useRef(false)

  const onBackgroundMouseDown = (e: MouseEvent) => {
    downOnBackground.current = e.target === e.currentTarget
  }

  const onBackgroundClick = (e: MouseEvent) => {
    const shouldClose = downOnBackground.current && e.target === e.currentTarget
    downOnBackground.current = false
    if (shouldClose && !modalBusy()) app.setForm({ form: '', data: {} })
  }

  // Escape dismisses the open dialog, matching the backdrop click. Bound only
  // while a form is open so the listener isn't a permanent global. Both paths
  // defer to modalBusy so a dialog that disables its Cancel mid-operation
  // can't be dismissed around the guard.
  useEffect(() => {
    if (!fd.form) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !modalBusy()) app.setForm({ form: '', data: {} })
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [fd.form])

  const renderContent = () => {
    switch (fd.form) {
      // Keyed on the target so re-targeting an open Receive (e.g. the
      // trust-line gate's "Receive XRP") remounts it: Receive derives its
      // initial selection from these props on mount only.
      case 'receive': return <Receive key={`${fd.data?.ticker ?? ''}:${fd.data?.assetID ?? ''}`} ticker={fd.data?.ticker} assetID={fd.data?.assetID} />
      case 'send': return <Send ticker={fd.data?.ticker} assetID={fd.data?.assetID} />
      case 'swap': return <Swap depositAddress={fd.data?.depositAddress} ticker={fd.data?.ticker} tickerSide={fd.data?.tickerSide} />
      case 'addcash': return <AddCash then={fd.data?.then} />
      case 'addmoney':
      case 'takeout':
      case 'unlent':
        return <LendingDialog key={openingOf(fd)} fd={fd} />
      case 'stopchecking': return <StopDialog key={openingOf(fd)} fd={fd} />
      // A lending operation's details only read, so no open transfer stands
      // in their way.
      case 'opdetail': return <OpDetail key={fd.data?.opID ?? ''} opID={fd.data?.opID ?? ''} />
      case 'recoverswaps': return <RecoverSwaps />
      case 'activateasset': return <ActivateAsset ticker={fd.data.ticker} returnTo={fd.data.returnTo} labels={fd.data.labels} />
      case 'buygold': return <BuyGold />
      case 'sellgold': return <SellGold resume={fd.data?.resume} />
      case 'activatenetwork': return <ActivateNetwork assetID={fd.data.assetID} />
      case 'txdetail': return <TxDetail assetID={fd.data.assetID} tx={fd.data.tx} />
      default: return (<div className="flex-center">Unknown form: {fd.form}</div>)
    }
  }

  return (
    <div className={`fill-abs d-flex py-3 modals ${fd.form ? '' : 'd-none'}`}
      onMouseDown={onBackgroundMouseDown}
      onClick={onBackgroundClick}>
      {fd.form && renderContent()}
    </div>
  )
}

// openingOf numbers each opening of a dialog: every app.setForm call gives
// a new FormData. A lending dialog is keyed on it, so that one opened again,
// also for the same coin and action, starts fresh.
const openings = new WeakMap<FormData, number>()
let openingSeq = 0
function openingOf (fd: FormData): number {
  let n = openings.get(fd)
  if (n === undefined) {
    n = ++openingSeq
    openings.set(fd, n)
  }
  return n
}

// FORM_KIND is the transfer each lending dialog makes.
const FORM_KIND: Record<string, string> = { addmoney: OpSupply, takeout: OpWithdraw, unlent: OpSweep }

// StopDialog renders the confirmation that stops the checks on an
// operation. Like every lending dialog, while a transfer whose execute call
// got no answer is open, that transfer's dialog is shown instead, so that it
// is settled first (one open confirmation). The choice is made once for
// each opening.
function StopDialog ({ fd }: { fd: FormData }) {
  const [held] = useState(() => openTransfer() !== null)
  if (held) return <LendingDialog fd={fd} />
  return <StopChecking opID={fd.data?.opID ?? ''} />
}

// LendingDialog renders a lending dialog. While a transfer whose execute
// call got no answer is open, whichever lending dialog is asked for, the
// one of the open transfer's kind is shown, so that it is settled and
// shown as what it was before anything else is sent. The choice is made
// once for each opening: once the open transfer is settled none is open,
// and a choice made again would replace what it shows with another dialog.
function LendingDialog ({ fd }: { fd: FormData }) {
  const [kind] = useState(() => openTransfer()?.kind ?? FORM_KIND[fd.form])
  const own = FORM_KIND[fd.form] === kind
  const d = own ? fd.data : undefined
  switch (kind) {
    case OpWithdraw: return <TakeOut ticker={d?.ticker} all={d?.all} />
    case OpSweep: return <Unlent tokenID={d?.tokenID ?? ''} mode={d?.mode ?? 'lend'} />
  }
  return <AddMoney ticker={d?.ticker} sourceAssetID={d?.sourceAssetID} />
}
