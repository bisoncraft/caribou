import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import app from './application'
import { makeAsset, makeUnitInfo, makeUser, resetApp } from './testUtils'

describe('TickerAsset.assetClass', () => {
  const usdcEthID = 60001
  const usdcPolyID = 966001

  beforeEach(() => {
    resetApp()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  function usdc (id: number, assetClass: 'Cash' | 'Coins') {
    return makeAsset(id, `usdc.${id}`, { tickerGroup: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), assetClass })
  }

  it('takes the class of its variants', () => {
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    app.user = makeUser([
      makeAsset(4031, 'paxg.eth', { tickerGroup: 'PAXG', assetClass: 'Gold' }),
      usdc(usdcEthID, 'Cash'),
      usdc(usdcPolyID, 'Cash')
    ])
    app.prepareTickerAssets()

    expect(app.tickerMap.PAXG.assetClass).toBe('Gold')
    expect(app.tickerMap.USDC.assetClass).toBe('Cash')
    expect(app.tickerList.filter(ta => ta.assetClass === 'Gold').map(ta => ta.ticker)).toEqual(['PAXG'])
    expect(errSpy).not.toHaveBeenCalled()
  })

  it('logs a variant whose class differs from its group\'s', () => {
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    app.user = makeUser([usdc(usdcEthID, 'Cash'), usdc(usdcPolyID, 'Coins')])
    app.prepareTickerAssets()

    expect(errSpy).toHaveBeenCalledTimes(1)
    expect(errSpy.mock.calls[0][0]).toContain('USDC')
  })
})
