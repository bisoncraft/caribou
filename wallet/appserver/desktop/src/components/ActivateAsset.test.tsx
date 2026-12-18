import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { postJSON } from '@caribou/shared/http'
import { SupportedAsset } from '@caribou/shared/registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import ActivateAsset from './ActivateAsset'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(async () => ({ ok: true })), getJSON: vi.fn() }))

const ltcID = 2

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

beforeEach(() => {
  resetApp()
  app.user = makeUser([
    makeAsset(ltcID, 'ltc', {
      name: 'Litecoin',
      unitInfo: makeUnitInfo('LTC'),
      info: { availablewallets: [makeWalletDefinition({ type: 'SPV' })] }
    } as Partial<SupportedAsset>)
  ])
  app.prepareTickerAssets()
  vi.spyOn(app, 'setForm').mockImplementation(() => {})
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  resetApp()
})

async function activate () {
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Activate Now' })) })
}

describe('ActivateAsset', () => {
  it('closes after activating when nothing waits for it', async () => {
    render(<ActivateAsset ticker="LTC" />)
    await activate()
    expect(postJSON).toHaveBeenCalledWith('/api/newwallet', expect.objectContaining({ assetID: ltcID, walletType: 'SPV' }))
    expect(app.setForm).toHaveBeenCalledWith({ form: '', data: {} })
  })

  it('returns to the form that asked for the activation', async () => {
    const back = { form: 'sellgold', data: { resume: { atoms: 1, getAssetID: ltcID } } }
    render(<ActivateAsset ticker="LTC" returnTo={back} />)
    await activate()
    expect(app.setForm).toHaveBeenCalledWith(back)
  })

  it('still closes on cancel with a form to return to', () => {
    render(<ActivateAsset ticker="LTC" returnTo={{ form: 'buygold', data: {} }} />)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(app.setForm).toHaveBeenCalledWith({ form: '', data: {} })
  })

  it('words its buttons and description when the caller names its purpose', async () => {
    const labels = { note: 'Litecoin needs to be added first.', cancel: 'Cancel', confirm: 'Add Litecoin' }
    render(<ActivateAsset ticker="LTC" returnTo={{ form: 'buygold', data: {} }} labels={labels} />)
    expect(screen.getByText('Litecoin needs to be added first.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Cancel' })).toHaveTextContent('Cancel')
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Add Litecoin' })) })
    expect(app.setForm).toHaveBeenCalledWith({ form: 'buygold', data: {} })
  })

  it('keeps its icon buttons for other callers', () => {
    render(<ActivateAsset ticker="LTC" />)
    expect(screen.getByRole('button', { name: 'Activate Now' })).toHaveTextContent('')
    expect(screen.queryByRole('button', { name: /^Add / })).toBeNull()
  })

  it('says activation is not supported for an asset with no wallet type', () => {
    app.user = makeUser([makeAsset(ltcID, 'ltc', { name: 'Litecoin', unitInfo: makeUnitInfo('LTC'), info: { availablewallets: [] } } as unknown as Partial<SupportedAsset>)])
    app.prepareTickerAssets()
    render(<ActivateAsset ticker="LTC" />)
    expect(screen.getByText('Activation for this asset is not yet supported.')).toBeDefined()
    expect(screen.queryByText('Activation for this network is not yet supported.')).toBeNull()
  })
})
