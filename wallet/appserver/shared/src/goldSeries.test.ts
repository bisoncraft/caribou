import { afterEach, beforeAll, describe, expect, it } from 'vitest'
import app from './application'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, resetApp } from './testUtils'
import { Form, SALE_PARTS, catalogGate, holdLine, salePartLabel, statusLine } from './goldSeries'
import { GoldHolding, weightUnit } from './gold'
import { GoldToken } from './goldTrade'
import { IntentsAsset } from './intents'

beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

const form = (formStatus: Form['formStatus']) => ({ formStatus }) as unknown as Form

describe('statusLine', () => {
  it('says gold trading is unavailable for a form with a side unset', () => {
    expect(statusLine(form('select'), 'USDC')).toEqual({ text: 'Gold trading is not available in this wallet right now.', alert: true })
  })

  it('asks for an amount before there is one to quote', () => {
    expect(statusLine(form('amount'), 'USDC')).toEqual({ text: 'Enter an amount', alert: false })
  })

  it('says nothing for a form ready to confirm', () => {
    expect(statusLine(form('ready'), 'USDC')).toBeNull()
  })

  // Both shortfalls take a ticker; the payment's covers the amount and the
  // fee, the fee coin's only the fee.
  describe('shortfalls', () => {
    afterEach(() => resetApp())

    it('says the payment cannot cover the amount and the network fee', () => {
      expect(statusLine(form('balance'), 'USDC')).toEqual({ text: 'Not enough USDC to cover this and the network fee.', alert: true })
    })

    it('says the fee coin cannot cover the network fee', () => {
      app.user = makeUser([makeAsset(60, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9) })])
      const f = { formStatus: 'gas', depositFeeAssetID: 60 } as unknown as Form
      expect(statusLine(f, 'USDC')).toEqual({ text: 'Not enough ETH to cover the network fee.', alert: true })
    })
  })
})

describe('catalogGate', () => {
  const tok = { assetID: 60001 } as GoldToken
  const listed = (ids: number[]) => ids.map(assetID => ({ assetID }) as IntentsAsset)
  const gate = (assets: IntentsAsset[] | null, assetsErr = '') => catalogGate({ assets, assetsErr } as unknown as Form, tok)

  it('gates nothing while the catalog loads', () => {
    expect(gate(null)).toBeNull()
  })

  it('reports a catalog that failed to load', () => {
    expect(gate(null, 'connection refused')).toBe('error')
  })

  it('reports a catalog without the gold token', () => {
    expect(gate(listed([0, 60]))).toBe('unlisted')
    expect(gate(listed([0, 60001]))).toBeNull()
  })
})

describe('holdLine', () => {
  const grams = weightUnit('g')
  const holding = (over: Partial<GoldHolding>): GoldHolding => ({ rows: [], grams: 0, usd: 0, stepGrams: 0, unknown: [], unpriced: [], ...over })

  it('shows the weight held, rounded down, and its dollars', () => {
    expect(holdLine(holding({ grams: 6.6567, usd: 780.129, stepGrams: 0.001 }), grams)).toEqual({ weight: '6.656 g', usd: '$780.12' })
  })

  it('shows the weight alone when a ticker held has no rate', () => {
    expect(holdLine(holding({ grams: 6.6567, usd: 0, stepGrams: 0.001, unpriced: ['XAUT'] }), grams)).toEqual({ weight: '6.656 g', usd: '' })
  })

  it('is null with nothing held', () => {
    expect(holdLine(holding({}), grams)).toBeNull()
  })

  it('keeps two decimals of a large holding, as the Gold view does', () => {
    const ozt = weightUnit('ozt')
    const g = 123.456789 * ozt.grams
    expect(holdLine(holding({ grams: g, usd: 0, stepGrams: 0.000031, unpriced: ['XAUT'] }), ozt)?.weight).toBe('123.45 oz t')
    expect(holdLine(holding({ grams: 1234.5678, usd: 0, stepGrams: 0.001, unpriced: ['XAUT'] }), grams)?.weight).toBe('1,234.56 g')
  })
})

describe('salePartLabel', () => {
  it('names the quick sale amounts in order', () => {
    expect(SALE_PARTS.map(salePartLabel)).toEqual(['25%', '50%', '75%', 'All'])
  })
})
