import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import app from '@caribou/shared/application'
import { postJSON } from '@caribou/shared/http'
import { SupportedAsset } from '@caribou/shared/registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import AddAssetsSheet from './AddAssetsSheet'

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(async () => ({ ok: true })),
  getJSON: vi.fn(async () => ({ ok: true }))
}))

const ethID = 60
const polID = 966

function network (id: number, symbol: string, name: string, unit: string, priority: boolean): SupportedAsset {
  return makeAsset(id, symbol, {
    name,
    unitInfo: makeUnitInfo(unit, 1e9),
    info: { availablewallets: [makeWalletDefinition({ type: 'rpc' })], network: { priority } }
  } as Partial<SupportedAsset>)
}

function usdc (id: number, symbol: string, networkID: number): SupportedAsset {
  return makeAsset(id, symbol, {
    name: 'USD Coin',
    unitInfo: makeUnitInfo('USDC', 1e6),
    token: { networkID, name: 'USD Coin', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

beforeEach(() => {
  resetApp()
  app.user = makeUser([
    network(ethID, 'eth', 'Ethereum', 'ETH', true),
    network(polID, 'polygon', 'Polygon', 'POL', false),
    usdc(60002, 'usdc.eth', ethID),
    usdc(966001, 'usdc.polygon', polID)
  ], {})
  app.prepareTickerAssets()
})

afterEach(() => {
  cleanup()
})

describe('AddAssetsSheet focused on one asset', () => {
  it('asks which networks to set up when there is more than one, with the priority network picked', async () => {
    const onActivated = vi.fn()
    render(<AddAssetsSheet onClose={vi.fn()} focus={{ ticker: 'USDC', onActivated }} />)
    const sheet = screen.getByRole('dialog')
    expect(within(sheet).getByText('Which networks would you like to activate?')).toBeInTheDocument()
    expect(within(sheet).getByRole('checkbox', { name: /Ethereum/ })).toHaveAttribute('aria-checked', 'true')
    expect(within(sheet).getByRole('checkbox', { name: /Polygon/ })).toHaveAttribute('aria-checked', 'false')
    await act(async () => { fireEvent.click(within(sheet).getByRole('button', { name: 'Activate USD Coin' })) })
    expect(postJSON).toHaveBeenCalledWith('/api/newwallet', { assetID: ethID, walletType: 'rpc', config: {} })
    expect(postJSON).not.toHaveBeenCalledWith('/api/newwallet', expect.objectContaining({ assetID: polID }))
    expect(onActivated).toHaveBeenCalledOnce()
  })

  it('uses the caller labels', () => {
    render(<AddAssetsSheet onClose={vi.fn()} focus={{ ticker: 'USDC', labels: { note: 'A note.', cancel: 'Not now', confirm: 'Add it' }, onActivated: vi.fn() }} />)
    const sheet = screen.getByRole('dialog')
    expect(within(sheet).getByText('A note.')).toBeInTheDocument()
    expect(within(sheet).getByRole('button', { name: 'Not now' })).toBeInTheDocument()
    expect(within(sheet).getByRole('button', { name: 'Add it' })).toBeInTheDocument()
  })
})

describe('AddAssetsSheet network picker', () => {
  // The button counts the networks selected: Ethereum, the priority network,
  // starts selected.
  it('counts the networks selected on the activate button', () => {
    render(<AddAssetsSheet onClose={vi.fn()} />)
    const sheet = screen.getByRole('dialog')
    fireEvent.click(within(sheet).getByText('USD Coin'))
    expect(within(sheet).getByRole('button', { name: 'Activate on 1 network' })).toBeDefined()
    fireEvent.click(within(sheet).getByRole('checkbox', { name: /Polygon/ }))
    expect(within(sheet).getByRole('button', { name: 'Activate on 2 networks' })).toBeDefined()
    fireEvent.click(within(sheet).getByRole('checkbox', { name: /Polygon/ }))
    fireEvent.click(within(sheet).getByRole('checkbox', { name: /Ethereum/ }))
    const none = within(sheet).getByRole('button', { name: 'Activate on 0 networks' })
    expect(none.hasAttribute('disabled')).toBe(true)
  })
})
