import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { traitRestorer } from '@caribou/shared/registry'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import NetworkScreen from './NetworkScreen'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(async () => ({ ok: false })), getJSON: vi.fn() }))

const zecID = 133

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

beforeEach(() => {
  resetApp()
  app.user = makeUser([makeAsset(zecID, 'zec', { name: 'Zcash', unitInfo: makeUnitInfo('ZEC'), wallet: makeWallet(zecID, { traits: traitRestorer }) })])
})

afterEach(() => {
  cleanup()
  resetApp()
})

describe('NetworkScreen restore row', () => {
  // The row and the sheet it opens both take the ticker, with different
  // sentences.
  it('describes the restore row briefly, and the sheet in full', async () => {
    await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><NetworkScreen assetID={zecID} /></WithNav>) })
    const full = 'Shows the recovery phrase of this ZEC wallet and how to open it in other wallet software. Anyone who sees the phrase can take your ZEC.'
    expect(screen.queryByText(full)).toBeNull()
    fireEvent.click(screen.getByText('The recovery phrase and steps for other ZEC wallets'))
    expect(screen.getByText(full)).toBeDefined()
  })
})
