import { beforeAll, describe, expect, it, vi } from 'vitest'
import { goldEnglishStrings } from './testUtils'
import { loadLocale } from './intl'
import { Form, SALE_PARTS, catalogGate, holdLine, salePartLabel, statusLine } from './goldSeries'
import { GoldHolding, weightUnit } from './gold'
import { GoldToken } from './goldTrade'
import { IntentsAsset } from './intents'

vi.mock('./http', () => ({
  postJSON: vi.fn(async () => goldEnglishStrings())
}))

beforeAll(async () => {
  await loadLocale('en-US', 'gold-series-test', true)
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
