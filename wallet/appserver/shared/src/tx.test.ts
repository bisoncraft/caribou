import { afterEach, describe, expect, it } from 'vitest'
import { resetLocale } from './intl'
import { loadTestLocale } from './testUtils'
import { TxType, txTypeLabel } from './tx'

afterEach(() => {
  resetLocale()
})

// The labels in wire order, 0 to 18 (wallet/txdb/types.go TransactionType).
const wireLabels = [
  'Unknown', 'Send', 'Receive', 'Swap', 'Redeem', 'Refund', 'Split', 'Approve Token', 'Acceleration', 'Self Send',
  'Revoke Token Approval', 'Ticket Purchase', 'Ticket Vote', 'Ticket Revocation', 'Send', 'Mix', 'Bridge Initiation',
  'Bridge Completion', 'Deploy Contract'
]

describe('txTypeLabel', () => {
  it('labels every transaction type in wire order', () => {
    expect(Object.values(TxType)).toEqual(wireLabels.map((_, i) => i))
    expect(wireLabels.map((_, i) => txTypeLabel(i))).toEqual(wireLabels)
    expect(txTypeLabel(TxType.SwapOrSend)).toBe('Send')
  })

  it('labels a type it does not know as Unknown', () => {
    for (const txType of [19, 100, -1, 1.5, NaN]) expect(txTypeLabel(txType), String(txType)).toBe('Unknown')
  })

  it('translates the label when called', async () => {
    await loadTestLocale({ Send: 'Senden', Unknown: 'Unbekannt', Mix: '' }, 'de-DE')
    expect(txTypeLabel(TxType.Send)).toBe('Senden')
    expect(txTypeLabel(TxType.SwapOrSend)).toBe('Senden')
    expect(txTypeLabel(99)).toBe('Unbekannt')
    expect(txTypeLabel(TxType.Mix)).toBe('Mix')
  })
})
