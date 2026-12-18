import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { cleanup, render } from '@testing-library/react'
import app from '@caribou/shared/application'
import { makeAsset, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import Portfolio from './Portfolio'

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
