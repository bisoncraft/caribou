import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { getJSON, postJSON } from '@caribou/shared/http'
import { IntentsAsset, IntentsSwap } from '@caribou/shared/intents'
import { SupportedAsset } from '@caribou/shared/registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import Swap from './Swap'
import SwapProgressScreen from './SwapProgress'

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

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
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
    const button = screen.getByRole('button', { name: 'Not enough ETH to cover the network fee.' })
    expect(button).toBeDisabled()
  })
})

// The bound row's tip: a sale quoted by its input guards the minimum
// delivered, a purchase quoted by its output the maximum sent.
describe('mobile Swap bound row tip', () => {
  async function openTip (label: string) {
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: label })) })
  }

  it('explains the minimum received on a sale', async () => {
    await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><Swap ticker='BTC' /></WithNav>) })
    await act(async () => { fireEvent.change(screen.getByLabelText('Amount to sell'), { target: { value: '0.001' } }) })
    expect(screen.queryByRole('button', { name: 'Maximum sent' })).toBeNull()
    await openTip('Minimum received')
    expect(screen.getByText('The swap is rejected before any funds move if it would deliver less than this.')).toBeDefined()
  })

  it('explains the maximum sent on a purchase', async () => {
    await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><Swap ticker='BTC' /></WithNav>) })
    await act(async () => { fireEvent.change(screen.getByLabelText('Amount to buy'), { target: { value: '0.3' } }) })
    expect(screen.queryByRole('button', { name: 'Minimum received' })).toBeNull()
    await openTip('Maximum sent')
    expect(screen.getByText('The swap is rejected before any funds move if it would cost more than this.')).toBeDefined()
  })
})

// A purchase quoted by its output can need more than the balance once the
// review's quote refreshes. The review then names the swap and its fee, which
// the send form's fee-only shortfall does not.
describe('mobile Swap review shortfall', () => {
  let atomsIn = 1e5

  beforeEach(() => {
    atomsIn = 1e5
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/feestate') return { ok: true, feeState: { rate: 10, send: 140_000 } }
      if (path === '/api/intents/preview') {
        return {
          ok: true,
          preview: { atomsIn, atomsOut: 3e8, minAtomsOut: 3e8 - 1000, minAtomsIn: 0, amountInUSD: '', amountOutUSD: '', timeEstimate: 120, appFees: [], refundFee: '', withdrawFee: '' }
        }
      }
      return { ok: false, msg: 'no quote' }
    })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('says the balance cannot cover this swap and its network fee', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><Swap ticker='BTC' /></WithNav>) })
    await act(async () => { fireEvent.change(screen.getByLabelText('Amount to buy'), { target: { value: '0.3' } }) })
    const button = await screen.findByRole('button', { name: 'Review swap' }, { timeout: 3000 })
    await act(async () => { fireEvent.click(button) })
    expect(screen.queryByText('Not enough BTC to cover this swap and its network fee.')).toBeNull()
    atomsIn = 2e6
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(screen.getByText('Not enough BTC to cover this swap and its network fee.').getAttribute('role')).toBe('alert')
    expect(screen.queryByText('Not enough BTC to cover the network fee.')).toBeNull()
  })
})

// A refund and a deposit rejected on-chain both end a swap without delivery,
// but tell the holder different things about where the funds are.
describe('mobile swap details outcome', () => {
  const refunded = 'The deposit was refunded to the origin wallet.'
  const rejected = 'The deposit transaction was rejected on-chain. The deposited funds never left the wallet, though the network fee was spent.'

  function record (state: string): IntentsSwap {
    return {
      depositAddress: 'dep-1', state, originAssetID: btcID, destAssetID: usdcID, originAsset: 'btc', destAsset: 'usdc',
      atomsIn: 1e5, atomsOut: 100e6, amountIn: '0.001', amountOut: '100', recipient: 'recipient-addr', refundTo: '',
      deadline: '', timeEstimate: 120, createdAt: '', updatedAt: ''
    } as unknown as IntentsSwap
  }

  async function show (state: string) {
    vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/intents/swaps' ? { ok: true, swaps: [record(state)] } : { ok: true, assets: catalog })
    await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><SwapProgressScreen depositAddress='dep-1' /></WithNav>) })
  }

  it('says a refunded deposit went back to the origin wallet', async () => {
    await show('REFUNDED')
    expect(screen.getByText(refunded)).toBeDefined()
    expect(screen.queryByText(rejected)).toBeNull()
  })

  it('says a rejected deposit never left the wallet', async () => {
    await show('DEPOSIT_FAILED')
    expect(screen.getByText(rejected)).toBeDefined()
    expect(screen.queryByText(refunded)).toBeNull()
  })
})
