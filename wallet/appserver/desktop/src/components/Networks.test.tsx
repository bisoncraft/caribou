import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { SupportedAsset } from '@caribou/shared/registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import Networks from './Networks'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

const ltcID = 2
const ethID = 60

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

describe('Networks card', () => {
  it('counts the assets each network supports', () => {
    app.user = makeUser([
      makeAsset(ltcID, 'ltc', { name: 'Litecoin', unitInfo: makeUnitInfo('LTC') }),
      makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH') }),
      makeAsset(60001, 'usdc.eth', {
        unitInfo: makeUnitInfo('USDC'),
        token: { networkID: ethID, name: 'USD Coin', unitInfo: makeUnitInfo('USDC'), contractAddress: '', definition: makeWalletDefinition() }
      } as Partial<SupportedAsset>)
    ])
    render(<Networks />)
    expect(screen.getByText('Supports 1 asset')).toBeDefined()
    expect(screen.getByText('Supports 2 assets')).toBeDefined()
  })
})
