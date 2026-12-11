import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { getJSON, postJSON } from '@caribou/shared/http'
import { WalletTransaction, traitReceiverLister } from '@caribou/shared/registry'
import { TxType } from '@caribou/shared/tx'
import { makeAsset, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import TxDetail from './TxDetail'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

const zecID = 133

function makeTx (overrides: Partial<WalletTransaction>): WalletTransaction {
  return {
    type: TxType.Send,
    id: 'txid',
    amount: 1000,
    fees: 0,
    assetID: zecID,
    networkID: zecID,
    blockNumber: 1,
    timestamp: 0,
    confirmed: true,
    additionalData: {},
    ...overrides
  } as unknown as WalletTransaction
}

beforeEach(() => {
  resetApp()
  app.user = makeUser([makeAsset(zecID, 'ZEC', { name: 'Zcash', wallet: makeWallet(zecID, { traits: traitReceiverLister }) })])
  app.prepareTickerAssets()
  vi.mocked(getJSON).mockResolvedValue({ ok: true, swaps: [] })
})

afterEach(() => {
  cleanup()
  vi.mocked(postJSON).mockReset()
  vi.mocked(getJSON).mockReset()
})

describe('TxDetail', () => {
  it('names the pool a receive paid instead of the receiver string', async () => {
    vi.mocked(postJSON).mockResolvedValue({
      ok: true,
      receivers: [{ kind: 'shielded', pool: 'Ironwood', address: 'u1orchard', preferred: true }]
    })
    render(<TxDetail assetID={zecID} tx={makeTx({ type: TxType.Receive, recipient: 'u1orchard' })} />)
    expect(await screen.findByText('Your shielded address')).toBeInTheDocument()
    expect(screen.getByText('Received at')).toBeInTheDocument()
    expect(screen.queryByText('u1orchard')).toBeNull()
    expect(postJSON).toHaveBeenCalledWith('/api/addressreceivers', { assetID: zecID, addr: 'u1orchard' })
  })

  it('keeps the recipient of a send as it is', () => {
    render(<TxDetail assetID={zecID} tx={makeTx({ recipient: 't1recipient', fees: 10000 })} />)
    expect(screen.getByText('t1recipient')).toBeInTheDocument()
    expect(postJSON).not.toHaveBeenCalled()
  })

  it('shows the memo and an unknown fee', () => {
    render(<TxDetail assetID={zecID} tx={makeTx({ additionalData: { memo: 'thanks for lunch', feeUnknown: 'true' } })} />)
    expect(screen.getByText('thanks for lunch')).toBeInTheDocument()
    expect(screen.getByText('Unknown')).toBeInTheDocument()
  })
})
