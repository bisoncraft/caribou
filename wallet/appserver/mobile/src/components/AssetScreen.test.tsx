import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import { ApprovalStatus, TrustlineState } from '@caribou/shared/registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { WithNav, fakeNav } from '../navTestUtils'
import AssetScreen from './AssetScreen'

vi.mock('@caribou/shared/http', () => ({ getJSON: vi.fn(), postJSON: vi.fn() }))

// USDC on XRP: the token wallet carries a trust-line state, which the asset
// screen reports in a callout.
const xrpID = 144
const usdcXrpID = 144001
const xrpUI = makeUnitInfo('XRP', 1e6)

function setUpXrp (trustline: TrustlineState) {
  app.user = makeUser([
    makeAsset(xrpID, 'XRP', { name: 'XRP', unitInfo: xrpUI, wallet: makeWallet(xrpID) }),
    makeAsset(usdcXrpID, 'USDC', {
      name: 'USD Coin',
      unitInfo: makeUnitInfo('USDC', 1e6),
      wallet: makeWallet(usdcXrpID, { trustline }),
      token: { networkID: xrpID, name: 'XRP', unitInfo: xrpUI, contractAddress: '', definition: makeWalletDefinition() }
    })
  ])
  app.prepareTickerAssets()
}

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

beforeEach(() => {
  resetApp()
  vi.mocked(getJSON).mockResolvedValue({ ok: false })
  vi.mocked(postJSON).mockResolvedValue({ ok: false })
})

afterEach(() => {
  cleanup()
  resetApp()
})

async function open () {
  await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><AssetScreen ticker='USDC' /></WithNav>) })
}

describe('mobile AssetScreen trust-line callout', () => {
  it('says a missing trust line blocks deposits', async () => {
    setUpXrp({ status: ApprovalStatus.NotApproved, reserve: 2e5, shortfall: 0 })
    await open()
    expect(screen.getByText('USDC on XRP cannot receive deposits until a trust line is established.')).toBeDefined()
    expect(screen.queryByText(/is being established/)).toBeNull()
  })

  it('says a pending trust line is being established', async () => {
    setUpXrp({ status: ApprovalStatus.Pending, reserve: 2e5, shortfall: 0 })
    await open()
    expect(screen.getByText('The USDC trust line on XRP is being established.')).toBeDefined()
    expect(screen.queryByText(/cannot receive deposits/)).toBeNull()
  })
})
