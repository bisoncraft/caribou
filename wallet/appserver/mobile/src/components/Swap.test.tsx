import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { getJSON, postJSON } from '@caribou/shared/http'
import { IntentsAsset } from '@caribou/shared/intents'
import { SupportedAsset } from '@caribou/shared/registry'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import Swap from './Swap'

vi.mock('@caribou/shared/http', () => ({ getJSON: vi.fn(), postJSON: vi.fn() }))

const ethID = 60
const btcID = 0
const usdcID = 60003

const catalog: IntentsAsset[] = [
  { assetID: ethID, symbol: 'eth', intentsID: 'eth', decimals: 18, atomDecimals: 9, priceUSD: 3000, walletReady: true },
  { assetID: btcID, symbol: 'btc', intentsID: 'btc', decimals: 8, atomDecimals: 8, priceUSD: 100000, walletReady: true },
  { assetID: usdcID, symbol: 'usdc', intentsID: 'usdc', decimals: 6, atomDecimals: 6, priceUSD: 1, walletReady: true }
]

function balance (available: number) {
  return { available, immature: 0, locked: 0, stamp: '', other: {} }
}

beforeAll(async () => {
  vi.mocked(postJSON).mockImplementation(async () => ({}))
  await loadLocale('en-US', 'mobile-swap-test', true)
})

beforeEach(() => {
  resetApp()
  localStorage.clear()
  app.user = makeUser([
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: balance(0) }) }),
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID, { balance: balance(1e6) }) }),
    makeAsset(usdcID, 'usdc.eth', {
      name: 'USD Coin',
      unitInfo: makeUnitInfo('USDC', 1e6),
      wallet: makeWallet(usdcID, { balance: balance(2500e6) }),
      token: { networkID: ethID, name: 'USD Coin', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
    } as Partial<SupportedAsset>)
  ], { [ethID]: 3000, [btcID]: 100000, [usdcID]: 1 })
  app.prepareTickerAssets()
  vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/intents/assets' ? { ok: true, assets: catalog } : { ok: true, swaps: [] })
  vi.mocked(postJSON).mockImplementation(async (path: string) => {
    if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 140_000 } }
    return { ok: false, msg: 'no quote' }
  })
})

afterEach(() => {
  cleanup()
  resetApp()
})

describe('mobile Swap form', () => {
  it('names the fee coin on a disabled button when a token sale cannot pay the network fee', async () => {
    await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><Swap ticker='USDC' /></WithNav>) })
    await act(async () => { fireEvent.change(screen.getByLabelText('Amount to sell'), { target: { value: '100' } }) })
    const button = screen.getByRole('button', { name: 'Not enough ETH for the network fee' })
    expect(button).toBeDisabled()
  })
})
