import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import Portfolio from './Portfolio'

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(async () => ({ ok: true, txs: [] as unknown[], moreAvailable: false })),
  getJSON: vi.fn(async () => ({ ok: true, swaps: [] }))
}))

beforeEach(() => {
  resetApp()
})

afterEach(() => {
  cleanup()
})

describe('Portfolio effect cleanup', () => {
  it('unregisters its balance/fiat-rate/note-feed subscriptions on unmount', () => {
    const { unmount } = render(<Portfolio />)

    expect(Object.keys(app.balanceUpdaters)).toHaveLength(1)
    expect(Object.keys(app.fiatRateUpdaters)).toHaveLength(1)
    expect(Object.keys(app.noteReceivers)).toHaveLength(1)

    unmount()

    expect(Object.keys(app.balanceUpdaters)).toHaveLength(0)
    expect(Object.keys(app.fiatRateUpdaters)).toHaveLength(0)
    expect(Object.keys(app.noteReceivers)).toHaveLength(0)
  })
})

describe('Portfolio table header', () => {
  it('labels the columns in order', () => {
    const dcrID = 42
    app.user = makeUser([makeAsset(dcrID, 'DCR', { wallet: makeWallet(dcrID) })], { [dcrID]: 20 })
    app.prepareTickerAssets()
    render(<Portfolio />)
    const cells = Array.from(document.querySelectorAll('.portfolio-tables .asset-table-header th'))
    expect(cells.map(c => c.textContent)).toEqual(['Assets', 'Value', 'Balance', 'Price', 'Portfolio %', ''])
  })
})

describe('Portfolio requests', () => {
  it('a wallet that never used lending asks nothing of lending', async () => {
    const bal = { available: 2500e6, locked: 0, immature: 0, stamp: '', other: {} }
    app.user = makeUser([
      makeAsset(60, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60, { balance: { ...bal, available: 1e9 } }) }),
      makeAsset(60001, 'usdc.eth', { name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), assetClass: 'Cash', wallet: makeWallet(60001, { balance: bal }) })
    ], { 60: 3000, 60001: 1 })
    app.prepareTickerAssets()
    vi.mocked(getJSON).mockClear()
    vi.mocked(postJSON).mockClear()
    await act(async () => { render(<Portfolio />) })
    const rhea = (calls: unknown[][]) => calls.map(c => c[0] as string).filter(p => p.startsWith('/api/rhea'))
    expect(rhea(vi.mocked(getJSON).mock.calls)).toEqual([])
    expect(rhea(vi.mocked(postJSON).mock.calls)).toEqual([])
  })
})
