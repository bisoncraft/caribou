import { useEffect, useState } from 'react'
import t, { tvar } from './intl'
import app from './application'
import { postJSON } from './http'
import { AddressReceivers, ReceiverKind, traitReceiverLister } from './registry'

// isReceiverLister reports whether the wallet of an asset lists the receivers
// of an address (/api/addressreceivers), as a Zcash wallet does for the
// shielded and transparent receivers of a unified address.
export function isReceiverLister (assetID: number): boolean {
  return ((app.wallet(assetID)?.traits ?? 0) & traitReceiverLister) !== 0
}

// ReceiversResult is the answer of fetchAddressReceivers: the receivers, or
// the wallet's reason for refusing the address.
export interface ReceiversResult {
  receivers?: AddressReceivers
  err?: string
}

// fetchAddressReceivers asks the asset's wallet for the receivers of an
// address. The wallet refuses an address it cannot pay, and its message says
// why; that message is returned in err.
export async function fetchAddressReceivers (assetID: number, addr: string): Promise<ReceiversResult> {
  const r = await postJSON('/api/addressreceivers', { assetID, addr })
  if (!r.ok) return { err: sentence(r.msg || t('This wallet cannot pay this address.')) }
  return { receivers: { receivers: r.receivers ?? [], expiryHeight: r.expiryHeight, expiryTime: r.expiryTime } }
}

// sentence capitalizes the first letter of a wallet's message, which is
// written to be wrapped by other text and starts in lower case.
function sentence (s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1)
}

// addressExpired reports whether an address's expiry has passed, by the
// wallet's chain tip or by the clock. ZIP 316 forbids paying an address once
// the tip is above its expiry height or the time is past its expiry time.
export function addressExpired (ar: AddressReceivers, tip: number, nowSec: number): boolean {
  if (ar.expiryHeight !== undefined && tip > ar.expiryHeight) return true
  if (ar.expiryTime !== undefined && nowSec > ar.expiryTime) return true
  return false
}

// ReceiveOptionKind names a form of the deposit address a receive view
// offers: the unified address itself, or one of its receivers alone.
export type ReceiveOptionKind = 'unified' | ReceiverKind

// ReceiveOption is one form of the deposit address a receive view offers.
export interface ReceiveOption {
  kind: ReceiveOptionKind
  address: string
}

// receiveOptions returns the forms of a deposit address to offer, when the
// address has both a shielded and a transparent receiver: the address itself
// as the unified option, the default, its shielded receiver alone as the
// shielded option, and its transparent receiver alone as the transparent
// option. Any sender that reads a unified address can pay the unified option,
// but one that cannot pay its shielded receiver may pay the transparent one
// instead, publicly, and anyone holding the address can read its transparent
// receiver and watch it on chain. The shielded option is refused by such a
// sender rather than paid publicly. Some senders (many exchanges) pay only a
// transparent address. Any other address offers no choice: an empty list.
export function receiveOptions (depositAddress: string, ar: AddressReceivers): ReceiveOption[] {
  const shielded = ar.receivers.find(r => r.kind === 'shielded')
  const transparent = ar.receivers.find(r => r.kind === 'transparent')
  if (!shielded || !transparent || transparent.address === depositAddress) return []
  return [
    { kind: 'unified', address: depositAddress },
    { kind: 'shielded', address: shielded.address },
    { kind: 'transparent', address: transparent.address }
  ]
}

// useReceiveOptions lists the forms of a deposit address to offer for a
// receiver-lister wallet (receiveOptions), and an empty list for any other
// wallet, for an empty address, and while the receivers are loading. A failed
// lookup also gives an empty list: the deposit address itself is still
// correct to show.
export function useReceiveOptions (assetID: number | null, address: string): ReceiveOption[] {
  const [opts, setOpts] = useState<ReceiveOption[]>([])
  useEffect(() => {
    setOpts([])
    if (assetID === null || address === '' || !isReceiverLister(assetID)) return
    let stale = false
    fetchAddressReceivers(assetID, address).then(r => {
      if (!stale && r.receivers) setOpts(receiveOptions(address, r.receivers))
    })
    return () => { stale = true }
  }, [assetID, address])
  return opts
}

// receiveOptionLabel is the toggle label of a receive option.
export function receiveOptionLabel (kind: ReceiveOptionKind): string {
  switch (kind) {
    case 'unified': return t('Unified')
    case 'shielded': return t('Shielded')
    case 'transparent': return t('Transparent')
  }
}

// receiveOptionNote is the line under the address that says when to use the
// option shown. name is the asset's name.
export function receiveOptionNote (kind: ReceiveOptionKind, name: string): string {
  switch (kind) {
    case 'unified':
      return tvar('Most {{ name }} wallets pay this address privately. An older wallet may pay it publicly instead.', { name })
    case 'shielded':
      return tvar('Payments to this address are private. Some older {{ name }} wallets cannot pay it.', { name })
    case 'transparent':
      return t('Use this address only for a sender that cannot pay your shielded address, such as some exchanges. Payments to it are public on the blockchain.')
  }
}

// recipientLabel names the pool of the address a receive paid, for a receive
// whose recipient has one receiver: the wallet records the receiver that was
// paid, which is not the string of the deposit address handed out.
export function recipientLabel (ar: AddressReceivers): string | null {
  if (ar.receivers.length !== 1) return null
  return ar.receivers[0].kind === 'shielded' ? t('Your shielded address') : t('Your transparent address')
}

// useRecipientLabel is recipientLabel for a transaction's recipient in a
// receiver-lister wallet, null for any other wallet and while loading.
export function useRecipientLabel (assetID: number, recipient: string | undefined, enabled: boolean): string | null {
  const [label, setLabel] = useState<string | null>(null)
  useEffect(() => {
    setLabel(null)
    if (!enabled || !recipient || !isReceiverLister(assetID)) return
    let stale = false
    fetchAddressReceivers(assetID, recipient).then(r => {
      if (!stale && r.receivers) setLabel(recipientLabel(r.receivers))
    })
    return () => { stale = true }
  }, [assetID, recipient, enabled])
  return label
}

// saplingPool is the pool name the Zcash wallet gives a Sapling receiver
// (asset.AddressReceiver.Pool).
const saplingPool = 'Sapling'

// publicPaymentNote warns when a payment from this wallet to the address would
// be public, and is '' otherwise. A payment to a transparent receiver makes
// the amount and the address public. A payment to a Sapling receiver leaves
// the wallet's own pools, which makes its amount public in the transaction's
// Sapling value balance.
export function publicPaymentNote (ar: AddressReceivers): string {
  const r = ar.receivers.find(r => r.preferred)
  if (!r) return ''
  if (r.kind === 'transparent') {
    return t('This is a transparent address. The amount and this address will be public on the blockchain.')
  }
  if (r.pool === saplingPool) {
    return t('This is an older shielded address. The amount of this payment will be public on the blockchain.')
  }
  return ''
}
