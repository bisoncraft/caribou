import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { SupportedAsset } from '@caribou/shared/registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import ActivateNetwork from './ActivateNetwork'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(async () => ({ ok: true })), getJSON: vi.fn() }))

const ltcID = 2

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

describe('ActivateNetwork', () => {
  it('says activation is not supported for a network with no wallet type', () => {
    app.user = makeUser([makeAsset(ltcID, 'ltc', { name: 'Litecoin', unitInfo: makeUnitInfo('LTC'), info: { availablewallets: [] } } as unknown as Partial<SupportedAsset>)])
    render(<ActivateNetwork assetID={ltcID} />)
    expect(screen.getByText('Activation for this network is not yet supported.')).toBeDefined()
    expect(screen.queryByText('Activation for this asset is not yet supported.')).toBeNull()
  })

  it('asks before creating the network wallet', () => {
    app.user = makeUser([makeAsset(ltcID, 'ltc', { name: 'Litecoin', unitInfo: makeUnitInfo('LTC'), info: { availablewallets: [makeWalletDefinition()] } } as unknown as Partial<SupportedAsset>)])
    render(<ActivateNetwork assetID={ltcID} />)
    expect(screen.getByText('Activate the Litecoin network to create its wallet?')).toBeDefined()
  })
})
