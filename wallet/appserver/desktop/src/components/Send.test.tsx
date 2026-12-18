import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { SupportedAsset } from '@caribou/shared/registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import Send from './Send'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(async () => ({ ok: false })), getJSON: vi.fn() }))

const ethID = 60
const polID = 966

const funded = (id: number) => makeWallet(id, { balance: { available: 1e6, immature: 0, locked: 0, stamp: '', other: {} } })

function usdc (id: number, networkID: number): SupportedAsset {
  return makeAsset(id, 'usdc', {
    name: 'USD Coin',
    unitInfo: makeUnitInfo('USDC', 1e6),
    wallet: funded(id),
    token: { networkID, name: 'USD Coin', unitInfo: makeUnitInfo('USDC', 1e6), contractAddress: '', definition: makeWalletDefinition() }
  } as Partial<SupportedAsset>)
}

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

beforeEach(() => {
  resetApp()
})

afterEach(() => {
  cleanup()
  resetApp()
})

describe('Send asset picker', () => {
  // ETH is funded on its one network, USDC on two; the Polygon wallet has no
  // balance, so POL is not listed.
  it('counts the funded networks of each asset', () => {
    app.user = makeUser([
      makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH'), wallet: funded(ethID) }),
      makeAsset(polID, 'polygon', { name: 'Polygon', unitInfo: makeUnitInfo('POL'), wallet: makeWallet(polID) }),
      usdc(60001, ethID),
      usdc(966001, polID)
    ])
    app.prepareTickerAssets()
    render(<Send />)
    expect(screen.getByText('1 network')).toBeDefined()
    expect(screen.getByText('2 networks')).toBeDefined()
  })
})
