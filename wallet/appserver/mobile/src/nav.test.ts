import { describe, expect, it } from 'vitest'
import { isFlow } from './nav'

describe('layers', () => {
  it('opens the gold screen with the tab bar and its trades over the whole frame', () => {
    expect(isFlow({ kind: 'gold' })).toBe(false)
    expect(isFlow({ kind: 'goldBuy' })).toBe(true)
    expect(isFlow({ kind: 'goldSell' })).toBe(true)
  })

  it('keeps the other layers as they were', () => {
    expect(isFlow({ kind: 'asset', ticker: 'BTC' })).toBe(false)
    expect(isFlow({ kind: 'network', assetID: 0 })).toBe(false)
    expect(isFlow({ kind: 'receive' })).toBe(true)
    expect(isFlow({ kind: 'send' })).toBe(true)
    expect(isFlow({ kind: 'swap' })).toBe(true)
    expect(isFlow({ kind: 'swapProgress', depositAddress: 'd' })).toBe(true)
  })
})
