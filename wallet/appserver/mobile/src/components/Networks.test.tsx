import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { SupportedAsset } from '@caribou/shared/registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { WithNav, fakeNav } from '../navTestUtils'
import Networks from './Networks'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

const ltcID = 2
const ethID = 60
const polID = 966

const token = (id: number, networkID: number) => makeAsset(id, `usdc.${networkID}`, {
  unitInfo: makeUnitInfo('USDC'),
  token: { networkID, name: 'USD Coin', unitInfo: makeUnitInfo('USDC'), contractAddress: '', definition: makeWalletDefinition() }
} as Partial<SupportedAsset>)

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

describe('mobile Networks', () => {
  // Litecoin supports one asset and Ethereum two, both not yet activated;
  // Polygon is active and supports two, shown after its sync status.
  it('counts the assets each network supports', () => {
    app.user = makeUser([
      makeAsset(ltcID, 'ltc', { name: 'Litecoin', unitInfo: makeUnitInfo('LTC') }),
      makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH') }),
      makeAsset(polID, 'polygon', { name: 'Polygon', unitInfo: makeUnitInfo('POL'), wallet: makeWallet(polID) }),
      token(60001, ethID),
      token(966001, polID)
    ])
    render(<WithNav nav={fakeNav(vi.fn)}><Networks /></WithNav>)
    expect(screen.getByText('1 asset')).toBeDefined()
    expect(screen.getByText('2 assets')).toBeDefined()
    expect(screen.getByText('Polygon').parentElement?.querySelector('.t2')?.textContent).toBe('Synced · 2 assets')
  })

  // networks_asset_count and portfolio_asset_count share their English text,
  // so a dictionary that tells them apart shows which one the rows read.
  it('reads its own count, not the portfolio total\'s', async () => {
    await loadTestLocale({
      ...englishStrings(),
      portfolio_asset_count_one: 'portfolio {{ n }}',
      portfolio_asset_count_other: 'portfolio {{ n }}s',
      networks_asset_count_one: 'network {{ n }}',
      networks_asset_count_other: 'network {{ n }}s'
    })
    try {
      app.user = makeUser([
        makeAsset(ltcID, 'ltc', { name: 'Litecoin', unitInfo: makeUnitInfo('LTC') }),
        makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH') }),
        token(60001, ethID)
      ])
      render(<WithNav nav={fakeNav(vi.fn)}><Networks /></WithNav>)
      expect(screen.getByText('network 1')).toBeDefined()
      expect(screen.getByText('network 2s')).toBeDefined()
    } finally {
      await loadTestLocale(englishStrings())
    }
  })
})
