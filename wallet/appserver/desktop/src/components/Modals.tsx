import { MouseEvent, useEffect, useRef } from 'react'
import Receive from './Receive'
import Send from './Send'
import Swap from './Swap'
import RecoverSwaps from './RecoverSwaps'
import ActivateAsset from './ActivateAsset'
import ActivateNetwork from './ActivateNetwork'
import TxDetail from './TxDetail'
import { BuyGold, SellGold } from './GoldTrade'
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
      case 'send': return <Send ticker={fd.data?.ticker} />
      case 'swap': return <Swap depositAddress={fd.data?.depositAddress} ticker={fd.data?.ticker} />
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
