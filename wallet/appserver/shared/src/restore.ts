import { useState } from 'react'
import t from './intl'
import app from './application'
import { postJSON } from './http'
import { WalletRestoration, traitRestorer } from './registry'

// restoreSymbols are the assets whose network page offers the restore section.
// Other restorers stay off it: ETH's restoration is the account's raw private
// key, which the section's recovery-phrase copy does not describe.
const restoreSymbols = new Set(['zec'])

// isRestorer reports whether the network page of an asset offers the
// password-gated restore section: its wallet describes how to restore itself
// in other wallet software (/api/restorewalletinfo) and the asset is one of
// restoreSymbols.
export function isRestorer (assetID: number): boolean {
  if (!restoreSymbols.has(app.asset(assetID)?.symbol ?? '')) return false
  return ((app.wallet(assetID)?.traits ?? 0) & traitRestorer) !== 0
}

// useRestorationInfo is the state behind a password-gated "restore in another
// wallet" section: the password field, the request, and the restoration
// entries it returns. clear drops the entries, and with them the seed, from
// state.
export function useRestorationInfo (assetID: number) {
  const [pw, setPW] = useState('')
  const [err, setErr] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [info, setInfo] = useState<WalletRestoration[] | null>(null)

  const reveal = async () => {
    if (submitting || pw === '') return
    setErr('')
    setSubmitting(true)
    const r = await postJSON('/api/restorewalletinfo', { assetID, pass: pw })
    setSubmitting(false)
    if (r.ok && r.restorationinfo?.length) {
      setInfo(r.restorationinfo)
      setPW('')
      return
    }
    setErr(r.errMsg || r.msg || t('Could not get the restore details.'))
  }

  const changePW = (s: string) => {
    setPW(s)
    if (err) setErr('')
  }

  const clear = () => {
    setInfo(null)
    setPW('')
    setErr('')
  }

  return { pw, setPW: changePW, err, submitting, info, reveal, clear }
}
