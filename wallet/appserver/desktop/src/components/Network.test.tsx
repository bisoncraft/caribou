import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { postJSON } from '@caribou/shared/http'
import { traitRestorer } from '@caribou/shared/registry'
import { makeAsset, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import Network from './Network'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))
vi.mock('@caribou/shared/assets', async (importOriginal) => {
  const mod = await importOriginal<typeof import('@caribou/shared/assets')>()
  return {
    ...mod,
    networkBySymbol: (symbol: string) => symbol === 'eth'
      ? { name: 'Ethereum', ticker: 'ETH', nativeAssetID: 60, supportedAssets: [] }
      : { name: 'Zcash', ticker: 'ZEC', nativeAssetID: 133, supportedAssets: [] }
  }
})

const zecID = 133
const phrase = 'abandon ability able about above absent absorb abstract absurd abuse access accident'

const ethID = 60

function setUp (traits: number, assetID = zecID, symbol = 'zec') {
  app.user = makeUser([makeAsset(assetID, symbol, { name: symbol === 'zec' ? 'Zcash' : symbol, wallet: makeWallet(assetID, { traits }) })])
  app.prepareTickerAssets()
}

beforeEach(() => {
  resetApp()
  vi.mocked(postJSON).mockImplementation(async (path: string) => {
    switch (path) {
      case '/api/feestate': return { ok: false }
      case '/api/restorewalletinfo':
        return {
          ok: true,
          restorationinfo: [{ target: 'Other Zcash wallets', seed: phrase, seedName: 'Seed phrase (24 words)', instructions: 'Use birthday 3,000,000.' }]
        }
    }
    return { ok: false }
  })
})

afterEach(() => {
  cleanup()
  vi.mocked(postJSON).mockReset()
})

describe('Network restore section', () => {
  it('shows the restore details after the password, and drops them on Hide', async () => {
    setUp(traitRestorer)
    render(<Network symbol="zec" />)
    fireEvent.click(screen.getByRole('button', { name: 'Show' }))
    fireEvent.change(screen.getByDisplayValue(''), { target: { value: 'pw' } })
    fireEvent.click(screen.getByRole('button', { name: 'Show restore details' }))

    expect(await screen.findByText(phrase)).toBeInTheDocument()
    expect(screen.getByText('Other Zcash wallets')).toBeInTheDocument()
    expect(screen.getByText('Use birthday 3,000,000.')).toBeInTheDocument()
    expect(postJSON).toHaveBeenCalledWith('/api/restorewalletinfo', { assetID: zecID, pass: 'pw' })

    fireEvent.click(screen.getByRole('button', { name: 'Hide' }))
    expect(screen.queryByText(phrase)).toBeNull()
  })

  it('is absent for a wallet that is not a restorer', () => {
    setUp(0)
    render(<Network symbol="zec" />)
    expect(screen.queryByText('RESTORE IN ANOTHER WALLET')).toBeNull()
  })

  it('is absent for a restorer other than Zcash', () => {
    setUp(traitRestorer, ethID, 'eth')
    render(<Network symbol="eth" />)
    expect(screen.queryByText('RESTORE IN ANOTHER WALLET')).toBeNull()
  })
})
