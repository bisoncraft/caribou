import { beforeAll, describe, expect, it, vi } from 'vitest'
import { goldEnglishStrings } from './testUtils'
import { loadLocale } from './intl'
import {
  GRAMS_PER_TROY_OUNCE,
  SOLID_SWITCH_GRAMS,
  atomicStepGrams,
  balanceFraction,
  band,
  buyAtoms,
  chipUnits,
  defaultMode,
  formatArea,
  formatCount,
  formatHeldNum,
  formatLength,
  formatPercent,
  formatProgress,
  formatShare,
  formatSig,
  formatApprox,
  formatUsd,
  formatUsdApprox,
  formatWeightColumn,
  formatWeight,
  formatWeightNum,
  goalName,
  goldContent,
  goldHolding,
  goldSellable,
  gramsFromAtomic,
  gramsFromUsd,
  usdFromGrams,
  GOLD_BUY_TICKER,
  leafCaption,
  leafTally,
  leafView,
  observationCatalog,
  observationLine,
  observationPages,
  observationSetKey,
  observations,
  progressPercent,
  rungGrams,
  rungs,
  sellAtoms,
  solidCaption,
  solidHeadline,
  solidKindFor,
  solidKinds,
  solidView,
  underPercent,
  unitName,
  usdPerUnit,
  weightUnit,
  weightUnits
} from './gold'

const english = goldEnglishStrings()

vi.mock('./http', () => ({
  postJSON: vi.fn(async () => english)
}))

beforeAll(async () => {
  await loadLocale('en-US', 'gold-test', true)
})

const OZ = GRAMS_PER_TROY_OUNCE
const XAUT = goldContent('XAUT')!
const PAXG = goldContent('PAXG')!
const XAUT_FACTOR = 1e6
const PAXG_FACTOR = 1e9
const ozt = weightUnit('ozt')
const gram = weightUnit('g')
const kg = weightUnit('kg')

// emittableSlugs lists every gold_ slug gold.ts and goldTrade.ts can pass to
// t, tvar or tplural, in each plural form English uses.
function emittableSlugs (): string[] {
  const s = [
    'gold_weight',
    'gold_leaf_under', 'gold_leaf_once', 'gold_leaf_then_some', 'gold_leaf_tally', 'gold_leaf_fine',
    'gold_goal_rings_10',
    'gold_solid_first', 'gold_solid_ring_10', 'gold_solid_ring_20', 'gold_solid_coin_12', 'gold_solid_leftover', 'gold_solid_exact',
    'gold_obs_thread', 'gold_obs_thread_note', 'gold_obs_atoms', 'gold_obs_atoms_note', 'gold_obs_leaf',
    'gold_trade_under_minute', 'gold_trade_minutes_one', 'gold_trade_minutes_other', 'gold_trade_hours_one', 'gold_trade_hours_other'
  ]
  for (const u of ['cm2', 'm2', 'km2', 'in2', 'ft2', 'acre_one', 'acre_other']) s.push(`gold_area_${u}`)
  for (const u of ['cm', 'm', 'km']) s.push(`gold_length_${u}`)
  for (const u of weightUnits) {
    for (const k of ['one', 'other', 'symbol', 'remark']) s.push(`gold_unit_${u.id}_${k}`)
  }
  // A rung's several-times line is shown from 1.5 times over, where English
  // uses only the other form.
  for (const r of rungs) {
    for (const k of ['short', 'name', 'goal', 'once', 'several_other']) s.push(`gold_rung_${r.id}_${k}`)
  }
  for (const k of solidKinds) {
    for (const f of ['short', 'label_one', 'label_other', 'goal_one', 'goal_other', 'of', 'fine']) s.push(`gold_kind_${k.id}_${f}`)
  }
  // A times entry reads its displayed count of exactly 1 from _single, so
  // English reaches no _one form for it.
  for (const o of observationCatalog) {
    for (const f of o.times ? ['single', 'other', 'note'] : ['one', 'other', 'note']) s.push(`gold_obs_${o.id}_${f}`)
    if (o.lo < 1) s.push(`gold_obs_${o.id}_of`)
  }
  return s
}

describe('gold locale strings', () => {
  it('has an English string for every slug gold.ts and goldTrade.ts can emit, and no others', () => {
    const want = emittableSlugs()
    expect(want.filter(slug => !(slug in english))).toEqual([])
    expect(Object.keys(english).filter(slug => !want.includes(slug))).toEqual([])
  })

  it('substitutes every placeholder a template uses', () => {
    expect(leafTally(leafView(0.214 * OZ))).toBe('10 of 22 gilded')
    expect(formatWeight(OZ, ozt, 'floor')).toBe('1.000 oz t')
  })
})

describe('conversions', () => {
  it('converts between dollars and grams at a token rate', () => {
    expect(usdFromGrams(OZ, 3648.43, XAUT)).toBeCloseTo(3648.43, 9)
    expect(usdFromGrams(1, 3648.43, XAUT)).toBeCloseTo(117.30, 2)
    expect(gramsFromUsd(3648.43, 3648.43, XAUT)).toBeCloseTo(OZ, 12)
    expect(gramsFromUsd(100, 0, XAUT)).toBe(0)
  })

  it('names XAUT as the purchase token and the only sellable one', () => {
    expect(GOLD_BUY_TICKER).toBe('XAUT')
    expect(goldContent(GOLD_BUY_TICKER)).toBeDefined()
    expect(goldSellable('XAUT')).toBe(true)
    expect(goldSellable('PAXG')).toBe(false)
  })

  it('converts atoms to grams for display', () => {
    expect(gramsFromAtomic(1, XAUT_FACTOR, XAUT)).toBeCloseTo(31.1034768e-6, 15)
    expect(gramsFromAtomic(1e9, PAXG_FACTOR, PAXG)).toBe(OZ)
    expect(atomicStepGrams(XAUT_FACTOR, XAUT)).toBeCloseTo(31.1034768e-6, 15)
  })

  it('rounds a purchase up to whole atoms, without adding one to an exact amount', () => {
    expect(buyAtoms(gramsFromAtomic(214000, XAUT_FACTOR, XAUT), XAUT_FACTOR, XAUT)).toBe(214000)
    expect(buyAtoms(gramsFromAtomic(123456789, PAXG_FACTOR, PAXG), PAXG_FACTOR, PAXG)).toBe(123456789)
    expect(buyAtoms(1, XAUT_FACTOR, XAUT)).toBe(32151) // 32150.7466 atoms
    expect(buyAtoms(0, XAUT_FACTOR, XAUT)).toBe(0)
  })

  it('rounds a purchase up even a few atoms past a whole token', () => {
    expect(buyAtoms(311.0347683, PAXG_FACTOR, PAXG)).toBe(10000000010) // 10,000,000,009.65
    expect(buyAtoms(31.10347683, PAXG_FACTOR, PAXG)).toBe(1000000001) // 1,000,000,000.96
    expect(buyAtoms(gramsFromAtomic(1e12, PAXG_FACTOR, PAXG), PAXG_FACTOR, PAXG)).toBe(1e12)
  })

  it('round-trips atoms through grams at both factors', () => {
    // A fixed-seed linear congruential generator keeps the run repeatable.
    let seed = 12345
    const next = () => {
      seed = (seed * 1103515245 + 12345) % 2147483648
      return seed / 2147483648
    }
    for (const [factor, content] of [[XAUT_FACTOR, XAUT], [PAXG_FACTOR, PAXG]] as const) {
      for (let i = 0; i < 5000; i++) {
        const atoms = Math.floor(Math.pow(10, next() * 13))
        const g = gramsFromAtomic(atoms, factor, content)
        expect(buyAtoms(g, factor, content)).toBe(atoms)
        expect(sellAtoms(g, factor, content, Number.MAX_SAFE_INTEGER)).toBe(atoms)
      }
    }
  })

  it('rounds a typed sale up, held to the balance within an atom of it', () => {
    expect(sellAtoms(1, XAUT_FACTOR, XAUT, 1e6)).toBe(32151) // 32150.75
    expect(sellAtoms(0.9999, XAUT_FACTOR, XAUT, 1e6)).toBe(32148) // 32147.53
    expect(sellAtoms(0.99998, XAUT_FACTOR, XAUT, 1e6)).toBe(32151) // 32150.10
    // Within an atom of the balance: the balance.
    expect(sellAtoms(0.99998, XAUT_FACTOR, XAUT, 32150)).toBe(32150)
    expect(sellAtoms(gramsFromAtomic(300000, XAUT_FACTOR, XAUT), XAUT_FACTOR, XAUT, 300000)).toBe(300000)
    // Beyond the balance: above it, for the caller to refuse.
    expect(sellAtoms(10, XAUT_FACTOR, XAUT, 300000)).toBe(321508)
  })

  it('reads a typed sale weight back as typed', () => {
    for (const g of [10, 2, 0.5, 50]) {
      const atoms = sellAtoms(g, XAUT_FACTOR, XAUT, Number.MAX_SAFE_INTEGER)
      expect(formatWeight(gramsFromAtomic(atoms, XAUT_FACTOR, XAUT), weightUnit('g'), 'floor', atomicStepGrams(XAUT_FACTOR, XAUT)))
        .toBe(formatWeight(g, weightUnit('g'), 'floor', atomicStepGrams(XAUT_FACTOR, XAUT)))
    }
  })

  it('takes quick sale amounts from the balance in atoms, rounding down', () => {
    expect(balanceFraction(1001, 'quarter')).toBe(250)
    expect(balanceFraction(1001, 'half')).toBe(500)
    expect(balanceFraction(1001, 'threeQuarters')).toBe(750) // 750.75
    expect(balanceFraction(1003, 'threeQuarters')).toBe(752) // 752.25
    expect(balanceFraction(4, 'threeQuarters')).toBe(3)
    expect(balanceFraction(1, 'threeQuarters')).toBe(0)
    expect(balanceFraction(1001, 'all')).toBe(1001)
    expect(balanceFraction(Number.MAX_SAFE_INTEGER, 'all')).toBe(Number.MAX_SAFE_INTEGER)
    // 3 × the largest safe integer is not exact as a double; the result is.
    expect(balanceFraction(Number.MAX_SAFE_INTEGER, 'threeQuarters')).toBe(6755399441055743)
  })

  it('never takes more than the balance for a quick sale amount', () => {
    for (let b = 0; b <= 64; b++) {
      for (const part of ['quarter', 'half', 'threeQuarters', 'all'] as const) {
        expect(balanceFraction(b, part)).toBeLessThanOrEqual(b)
      }
    }
  })

  it('refuses atom amounts that are not safe integers', () => {
    expect(() => balanceFraction(1.5, 'all')).toThrow()
    expect(() => balanceFraction(2 ** 53, 'half')).toThrow()
    expect(() => sellAtoms(1, XAUT_FACTOR, XAUT, -1)).toThrow()
    expect(() => buyAtoms(1e12, PAXG_FACTOR, PAXG)).toThrow() // 3.2e19 atoms
  })

  it('totals positions, leaving out a ticker with no gold content', () => {
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    const h = goldHolding([
      { ticker: 'XAUT', atomic: 700000, cFactor: XAUT_FACTOR, usdRate: 3648.43 },
      { ticker: 'PAXG', atomic: 300000000, cFactor: PAXG_FACTOR, usdRate: 3651.2 },
      { ticker: 'GOLDG', atomic: 5, cFactor: 1, usdRate: 100 }
    ])
    expect(h.grams).toBeCloseTo(OZ, 9)
    expect(h.usd).toBeCloseTo(0.7 * 3648.43 + 0.3 * 3651.2 + 500, 6)
    expect(h.stepGrams).toBeCloseTo(OZ / 1e9, 15)
    expect(h.unknown).toEqual(['GOLDG'])
    expect(h.unpriced).toEqual([])
    expect(errSpy).toHaveBeenCalledTimes(1)
    errSpy.mockRestore()
  })

  it('names the tickers with no fiat rate', () => {
    const h = goldHolding([
      { ticker: 'XAUT', atomic: 700000, cFactor: XAUT_FACTOR, usdRate: 0 },
      { ticker: 'PAXG', atomic: 300000000, cFactor: PAXG_FACTOR, usdRate: 3651.2 }
    ])
    expect(h.unpriced).toEqual(['XAUT'])
    expect(h.usd).toBeCloseTo(0.3 * 3651.2, 6)
    expect(h.grams).toBeCloseTo(OZ, 9)
  })

  it('prices a weight unit through a token', () => {
    expect(usdPerUnit(3110.34768, XAUT, gram)).toBeCloseTo(100, 9)
    expect(formatUsd(usdPerUnit(3648.43, XAUT, weightUnit('atoms')), 'ceil')).toBe('$3.84 × 10⁻²⁰')
  })

  it('lists the primary units as chips, plus a chosen other unit', () => {
    expect(chipUnits('g').map(u => u.id)).toEqual(['ozt', 'g', 'kg', 'lb'])
    expect(chipUnits('tola').map(u => u.id)).toEqual(['ozt', 'g', 'kg', 'lb', 'tola'])
  })
})

describe('formatting', () => {
  it('formats approximate dollars to three significant figures from $100', () => {
    expect(formatUsdApprox(107.13, 'ceil')).toBe('$108')
    expect(formatUsdApprox(88662.3, 'ceil')).toBe('$88,700')
    expect(formatUsdApprox(100, 'ceil')).toBe('$100')
    expect(formatUsdApprox(100, 'floor')).toBe('$100')
    expect(formatUsdApprox(0, 'ceil')).toBe('$0.00')
  })

  it('formats approximate dollars to the dollar from $10 and to the cent below', () => {
    expect(formatUsdApprox(14.2, 'ceil')).toBe('$15')
    expect(formatUsdApprox(14.2, 'nearest')).toBe('$14')
    expect(formatUsdApprox(0.117, 'nearest')).toBe('$0.12')
    expect(formatUsdApprox(2.351, 'ceil')).toBe('$2.36')
    expect(formatUsdApprox(0.004567, 'ceil')).toBe('$0.00457')
  })

  it('takes the band from the rounded value', () => {
    expect(formatUsdApprox(9.996, 'nearest')).toBe('$10')
    expect(formatUsdApprox(9.996, 'ceil')).toBe('$10')
    expect(formatUsdApprox(9.996, 'floor')).toBe('$9.99')
    expect(formatUsdApprox(99.5, 'ceil')).toBe('$100')
    expect(formatUsdApprox(99.5, 'nearest')).toBe('$100')
    expect(formatUsdApprox(99.5, 'floor')).toBe('$99')
    expect(formatUsdApprox(99.2, 'ceil')).toBe('$100')
  })

  it('formats a column of weights to one number of decimals', () => {
    const step = OZ / XAUT_FACTOR
    expect(formatWeightColumn([{ grams: 0.15 * OZ, stepGrams: step }, { grams: 0.064 * OZ, stepGrams: step }], ozt, 'floor'))
      .toEqual(['0.15000 oz t', '0.06400 oz t'])
    // Extra digits are the weight's own, still rounded down.
    expect(formatWeightColumn([{ grams: 0.150037 * OZ }, { grams: 0.0123 * OZ }], ozt, 'floor'))
      .toEqual(['0.15003 oz t', '0.01230 oz t'])
    expect(formatWeightColumn([{ grams: 40 * OZ }], ozt, 'floor')).toEqual(['40.00 oz t'])
    expect(formatWeightColumn([], ozt, 'floor')).toEqual([])
    const atoms = weightUnit('atoms')
    expect(formatWeightColumn([{ grams: 1 }, { grams: 2 }], atoms, 'floor')[0]).toContain('× 10')
  })

  const xaut = (atoms: number) => gramsFromAtomic(atoms, XAUT_FACTOR, XAUT)
  const paxg = (atoms: number) => gramsFromAtomic(atoms, PAXG_FACTOR, PAXG)
  const xautStep = atomicStepGrams(XAUT_FACTOR, XAUT)
  const paxgStep = atomicStepGrams(PAXG_FACTOR, PAXG)

  it('shows XAUT amounts no finer than its atomic unit', () => {
    expect(formatWeight(xaut(10), ozt, 'floor', xautStep)).toBe('0.000010 oz t')
    expect(formatWeight(xaut(1), ozt, 'floor', xautStep)).toBe('1 × 10⁻⁶ oz t')
    expect(formatWeight(xaut(1), gram, 'floor', xautStep)).toBe('0.0000311 g')
    expect(formatWeight(xaut(214000), ozt, 'floor', xautStep)).toBe('0.2140 oz t')
    expect(formatWeight(xaut(1e6), ozt, 'floor', xautStep)).toBe('1.000 oz t')
  })

  it('shows PAXG amounts no finer than its atomic unit', () => {
    expect(formatWeight(paxg(1), ozt, 'floor', paxgStep)).toBe('1 × 10⁻⁹ oz t')
    expect(formatWeight(paxg(1), gram, 'floor', paxgStep)).toBe('3.11 × 10⁻⁸ g')
    // PAXG resolves 1e-9 oz t, so these zeros are significant.
    expect(formatWeight(paxg(10000), ozt, 'floor', paxgStep)).toBe('0.00001000 oz t')
    expect(formatWeight(paxg(123456789), ozt, 'floor', paxgStep)).toBe('0.1234 oz t')
  })

  it('rounds holdings down and amounts owed up', () => {
    expect(formatWeightNum(4.66551, gram, 'floor').text).toBe('4.665')
    expect(formatWeightNum(4.66551, gram, 'ceil').text).toBe('4.666')
    expect(formatWeightNum(4.66551, gram, 'nearest').text).toBe('4.666')
    // An exact figure stays exact both ways despite float error.
    expect(formatWeightNum(xaut(214000), ozt, 'floor').text).toBe('0.2140')
    expect(formatWeightNum(xaut(214000), ozt, 'ceil').text).toBe('0.2140')
    expect(formatUsd(208.381, 'floor')).toBe('$208.38')
    expect(formatUsd(208.381, 'ceil')).toBe('$208.39')
    expect(formatUsd(0, 'ceil')).toBe('$0.00')
    expect(formatWeight(0, ozt, 'ceil')).toBe('0 oz t')
    expect(formatUsd(0.0012345, 'ceil')).toBe('$0.00124')
    expect(formatUsd(0.0012345, 'floor')).toBe('$0.00123')
  })

  it('never floors a holding up to the next figure', () => {
    const paxg = (atoms: number) => gramsFromAtomic(atoms, PAXG_FACTOR, PAXG)
    expect(formatWeightNum(paxg(999999999), ozt, 'floor').text).toBe('0.9999')
    expect(formatWeightNum(paxg(9999999999), ozt, 'floor').text).toBe('9.999')
    expect(formatWeightNum(paxg(1e9), ozt, 'floor').text).toBe('1.000')
  })

  it('keeps two decimals of a large holding', () => {
    expect(formatHeldNum(123.456789 * GRAMS_PER_TROY_OUNCE, ozt).text).toBe('123.45')
    expect(formatHeldNum(4.66551, gram).text).toBe('4.665')
    expect(formatHeldNum(xaut(214000), ozt).text).toBe('0.2140')
  })

  it('formats a share of the portfolio to one decimal', () => {
    expect(formatPercent(12.345, 'en-US', 1)).toBe('12.3%')
    expect(formatPercent(12.345, 'de-DE', 1)).toBe('12,3\u00a0%')
    expect(formatShare(12.345, 'en-US')).toBe('12.3%')
    // A share that rounds to 0.0% but is not zero.
    expect(formatShare(0.0004, 'en-US')).toBe('less than 0.1%')
    expect(formatShare(0.049, 'en-US')).toBe('less than 0.1%')
    expect(formatShare(0.05, 'en-US')).toBe('0.1%')
    expect(formatShare(0, 'en-US')).toBe('0.0%')
  })

  it('chooses the notation, unit or branch after rounding', () => {
    expect(formatSig(9.9996e-6, 4, 'nearest').text).toBe('0.00001000')
    expect(formatArea(0.09999, 'metric')).toBe('0.1 m²')
    expect(formatArea(99999.9, 'metric')).toBe('0.1 km²')
    expect(formatArea(0.9999 / 10.7639104, 'imperial')).toBe('1 sq ft')
    expect(formatUsd(0.009999, 'ceil')).toBe('$0.01')
    expect(formatUsd(0.009999, 'floor')).toBe('$0.00999')
    expect(formatLength(0.9996)).toBe('1 m')
    expect(formatLength(999.6)).toBe('1 km')
  })

  it('uses scientific notation outside the readable range', () => {
    expect(formatSig(9.5095e16, 3, 'nearest').text).toBe('9.51 × 10¹⁶')
    expect(formatSig(999999999999.9, 4, 'nearest').text).toBe('1.00 × 10¹²')
    expect(formatSig(1.234e12, 4, 'floor').text).toBe('1.23 × 10¹²')
    expect(formatSig(0.00001234, 4, 'floor').text).toBe('0.00001234')
    expect(formatSig(0.000001234, 4, 'floor').text).toBe('1.23 × 10⁻⁶')
    expect(formatSig(9.996e-7, 3, 'ceil').text).toBe('1.00 × 10⁻⁶')
  })

  it('drops trailing zeros from comparisons but not from amounts', () => {
    expect(formatApprox(82.0, 3).text).toBe('82')
    expect(formatApprox(1.00004e17, 3).text).toBe('1 × 10¹⁷')
    expect(formatApprox(1.5e17, 3).text).toBe('1.5 × 10¹⁷')
    expect(formatApprox(0.1204, 3).text).toBe('0.12')
    expect(formatSig(82.0, 3, 'nearest').text).toBe('82.0')
    expect(formatWeight(0.214 * OZ, ozt, 'floor')).toBe('0.2140 oz t')
  })

  it('selects the unit name by the number shown', () => {
    expect(unitName(ozt, formatWeightNum(OZ, ozt, 'floor'))).toBe('troy ounces') // "1.000"
    expect(unitName(gram, { text: '1', value: 1, decimals: 0 })).toBe('gram')
    expect(unitName(weightUnit('baht'), { text: '2', value: 2, decimals: 0 })).toBe('baht')
  })

  it('formats counts and times over', () => {
    expect(formatCount(2.04).text).toBe('2')
    expect(formatCount(2.22).text).toBe('2.2')
    expect(formatCount(24.88).text).toBe('25')
    expect(formatCount(2506.3).text).toBe('2,510')
    expect(formatCount(10.6).text).toBe('11')
  })

  it('formats areas in metric and imperial units', () => {
    expect(formatArea(0.0999, 'metric')).toBe('999 cm²')
    expect(formatArea(0.1, 'metric')).toBe('0.1 m²')
    expect(formatArea(99940, 'metric')).toBe('99,900 m²')
    expect(formatArea(1e5, 'metric')).toBe('0.1 km²')
    expect(formatArea(4047, 'imperial')).toBe('1 acre')
    expect(formatArea(0.05, 'imperial')).toBe('77.5 sq in')
    expect(formatArea(3.45, 'imperial')).toBe('37.1 sq ft')
    expect(formatArea(7244, 'imperial')).toBe('1.79 acres')
  })
})

describe('observation windows', () => {
  const ids = (g: number) => observations(g, 'leaf').map(o => o.id)

  it('shows an entry from the low end of its window to the high end', () => {
    expect(ids(2.999)).not.toContain('ring')
    expect(ids(3)).toContain('ring')
    expect(ids(120)).toContain('ring')
    expect(ids(120.001)).not.toContain('ring')
    expect(ids(249.9)).not.toContain('bar')
    expect(ids(250)).toContain('bar')
    expect(ids(1e9)).toContain('mask')
  })

  it('reads a count below one as a percentage of the object', () => {
    const bar = observations(250, 'leaf').find(o => o.id === 'bar')!
    expect(observationLine(bar, 'metric')).toEqual({ num: '25%', label: 'of a gold bar', note: 'One kilo each: smaller than a phone.' })
  })

  it('never reads less than one object as 100% of it', () => {
    const bar = observations(997, 'leaf').find(o => o.id === 'bar')!
    expect(observationLine(bar, 'metric').num).toBe('99%')
  })

  it('reads a weight comparison of one without the number', () => {
    const oscar = observations(3900, 'leaf').find(o => o.id === 'oscar')!
    expect(observationLine(oscar, 'metric')).toMatchObject({ num: '', label: 'The weight of an Oscar statuette' })
    const oscars = observations(5000, 'leaf').find(o => o.id === 'oscar')!
    expect(observationLine(oscars, 'metric')).toMatchObject({ num: '1.3', label: 'times the weight of an Oscar' })
  })

  it('keeps the number for a count Portuguese puts in the plural category one', async () => {
    // pt-BR selects 'one' for 1.5, which is not a count of one.
    await loadLocale('pt-BR', 'gold-test', true)
    try {
      const oscars = observations(1.5 * 3850, 'leaf').find(o => o.id === 'oscar')!
      expect(observationLine(oscars, 'metric')).toMatchObject({ num: '1.5', label: 'times the weight of an Oscar' })
      const oscar = observations(3900, 'leaf').find(o => o.id === 'oscar')!
      expect(observationLine(oscar, 'metric')).toMatchObject({ num: '', label: 'The weight of an Oscar statuette' })
    } finally {
      await loadLocale('en-US', 'gold-test', true)
    }
  })

  it('labels a count of one in the singular', () => {
    const ring = observations(3.1, 'leaf').find(o => o.id === 'ring')!
    expect(observationLine(ring, 'metric').label).toBe('gold ring')
    const rings = observations(3.4, 'leaf').find(o => o.id === 'ring')!
    expect(observationLine(rings, 'metric')).toMatchObject({ num: '1.1', label: 'gold rings' })
  })

  it('adds atoms only when fewer than three others apply', () => {
    expect(ids(0.0311)).toContain('atoms')
    expect(ids(0.622)).not.toContain('atoms')
  })

  it('leads with the leaf in the solid view and drops the kind\'s family', () => {
    const solid = observations(85.2, 'solid')
    expect(solid[0].id).toBe('leaf')
    expect(solid.map(o => o.family)).not.toContain('ring')
    expect(observations(85.2, 'leaf').map(o => o.family)).toContain('ring')
  })
})

describe('observation pages', () => {
  const o = (id: string, family: string) => ({ id, family })

  it('puts three on a page and avoids two from one family where the list allows', () => {
    const list = [o('a', 'chain'), o('b', 'chain'), o('c', 'coin'), o('d', 'coin'), o('e', 'tech'), o('f', 'wire'), o('g', 'chain')]
    expect(observationPages(list).map(p => p.map(x => x.id))).toEqual([['a', 'c', 'e'], ['b', 'd', 'f'], ['g']])
  })

  it('fills a page from one family when nothing else is left', () => {
    const list = [o('a', 'coin'), o('b', 'coin'), o('c', 'coin'), o('d', 'tech')]
    expect(observationPages(list).map(p => p.map(x => x.id))).toEqual([['a', 'd', 'b'], ['c']])
  })

  it('keys the eligible set by its entries, not their counts', () => {
    expect(observationSetKey(observations(6.6, 'leaf'))).toBe(observationSetKey(observations(6.7, 'leaf')))
    expect(observationSetKey(observations(2.9, 'leaf'))).not.toBe(observationSetKey(observations(3.1, 'leaf')))
  })
})

describe('rung bands', () => {
  const door = rungs.findIndex(r => r.id === 'door')
  const at = (ratio: number) => leafView(ratio * rungGrams(rungs[door]), door)

  it('switches band at 1.0, 1.1 and 1.5 times over', () => {
    expect(band(0.999)).toBe('under')
    expect(at(1).band).toBe('once')
    expect(at(1.0999).band).toBe('once')
    expect(at(1.1).band).toBe('thenSome')
    expect(at(1.4999).band).toBe('thenSome')
    expect(at(1.5).band).toBe('several')
  })

  it('words each band for the rung', () => {
    expect(leafCaption(at(0.873))).toBe('87% of the way to a golden door.')
    expect(leafCaption(at(1))).toBe('A golden door.')
    expect(leafCaption(at(1.1))).toBe('A golden door, and then some.')
    expect(leafCaption(at(1.5))).toBe('A golden door, 1.5 times over.')
    expect(leafCaption(at(2.02))).toBe('A golden door, 2 times over.')
    expect(leafCaption(at(0.001))).toBe('less than 1% of the way to a golden door.')
  })

  it('counts a rung reached at exactly its area', () => {
    expect(leafView(rungGrams(rungs[door])).reached).toBe(door)
    expect(leafView(rungGrams(rungs[door]) * 0.9999).reached).toBe(door - 1)
  })

  it('reads no gold as 0% and a fraction of a percent as less than 1%', () => {
    expect(underPercent(0)).toBe(0)
    expect(underPercent(-0.5)).toBe(0)
    expect(formatProgress(underPercent(1e-12))).toBe('less than 1%')
    expect(formatProgress(progressPercent(1e-12))).toBe('less than 1%')
    expect(formatProgress(underPercent(0.0101))).toBe('1%')
    expect(formatProgress(0)).toBe('0%')
    expect(leafView(0).pct).toBe(0)
    expect(leafCaption(leafView(0))).toBe('0% of the way to one gilded fingernail.')
    expect(solidView(0).pct).toBe(0)
  })

  it('never shows progress toward a goal as complete', () => {
    expect(progressPercent(0.99999)).toBe(99)
    expect(progressPercent(0)).toBe(0)
  })
})

describe('solid gold', () => {
  it('switches the primary comparison at 30 g', () => {
    expect(defaultMode(SOLID_SWITCH_GRAMS - 0.001)).toBe('leaf')
    expect(defaultMode(SOLID_SWITCH_GRAMS)).toBe('solid')
  })

  it('makes ten rings the next goal just below the switch', () => {
    const lv = leafView(24.5)
    expect(lv.next).toMatchObject({ kind: 'rings', pct: 81 })
    expect(goalName(lv.next!)).toBe('a gold ring for every finger')
    // A rung picked by the holder keeps the ladder's own next rung.
    expect(leafView(24.5, 3).next?.kind).toBe('rung')
  })

  it('counts in the kind that fits the holding', () => {
    expect(solidKindFor(30)).toBe(0)
    expect(solidKindFor(5 * OZ - 0.001)).toBe(0)
    expect(solidKindFor(5 * OZ)).toBe(1)
    expect(solidKindFor(999.999)).toBe(1)
    expect(solidKindFor(1000)).toBe(2)
    expect(solidKindFor(400 * OZ - 0.001)).toBe(2)
    expect(solidKindFor(400 * OZ)).toBe(3)
  })

  it('takes the next kind\'s first count as the goal when it comes sooner', () => {
    expect(goalName(solidView(153).next)).toBe('5 gold coins') // 51 rings
    expect(goalName(solidView(150).next)).toBe('51 gold rings')
    expect(goalName(solidView(32 * OZ).next)).toBe('a gold bar')
    expect(goalName(solidView(12000).next)).toBe('a vault bar') // 12 gold bars
    expect(goalName(solidView(30000).next)).toBe('3 vault bars')
  })

  it('has its own line for a few counts', () => {
    expect(solidCaption(solidView(30))).toBe('A gold ring for every finger.')
    expect(solidCaption(solidView(60))).toBe('A gold ring for every finger and toe.')
    expect(solidCaption(solidView(12 * OZ))).toBe('A gold coin for every month of the year.')
    expect(solidCaption(solidView(33))).toBe('With nothing left over.')
  })

  it('measures progress toward the next kind as the drawing fills it', () => {
    // 999 g is 0.999 of a bar, drawn 99.9% full.
    expect(solidView(999).next).toMatchObject({ kind: 'bar', count: 1, pct: 99 })
    // 154 g is drawn as 4.95 of 5 coins, the fifth 95% full.
    const sv = solidView(154)
    expect(sv.next).toMatchObject({ kind: 'coin', count: 5, pct: 95 })
    expect(sv.next.art.count).toBeCloseTo(4.951, 3)
  })

  it('sets the words of "less than 1%" apart from the figure', () => {
    // 0.01 g is 0.3% of a 3 g ring.
    expect(solidHeadline(solidView(0.01))).toEqual({ before: 'less than', num: '1%', label: 'of a gold ring' })
    expect(solidHeadline(solidView(1.5))).toEqual({ num: '50%', label: 'of a gold ring' })
  })

  it('reads a percentage of the first object when the holder picks a larger kind', () => {
    const sv = solidView(85.2, 2)
    expect(solidHeadline(sv)).toEqual({ num: '8%', label: 'of a gold bar' })
    expect(solidCaption(sv)).toBe('On the way to the first.')
  })
})

// The plan's table "What a holder sees first", row by row: the primary
// comparison, the next goal, and the first page of observations.
describe('what a holder sees first', () => {
  interface Row {
    oz: number
    primary: string[]
    next: [string, number]
    obs: string[]
  }
  const rows: Row[] = [
    {
      oz: 0.000001,
      primary: ['0.161 cm²', '13% of the way to one gilded fingernail.'],
      next: ['one gilded fingernail', 13],
      obs: ['8.2 cm of gold thread, finer than a hair', '9.51 × 10¹⁶ atoms of gold']
    },
    {
      oz: 0.001,
      primary: ['161 cm²', 'Wish you were here, on a gold-leaf postcard.'],
      next: ['a sheet of paper turned to gold', 25],
      obs: ['1.2 links of a gold necklace', '82 m of gold thread, finer than a hair', '9.51 × 10¹⁹ atoms of gold']
    },
    {
      oz: 0.02,
      primary: ['0.322 m²', 'A gold record, 3.3 times over.'],
      next: ['a golden pillow', 83],
      obs: ['25 links of a gold necklace', "18 smartphones' worth of gold", '1.64 km of gold thread, finer than a hair']
    },
    {
      oz: 0.214,
      primary: ['3.45 m²', 'A golden door, 2.1 times over.'],
      next: ['a king-size bed made up in gold', 87],
      obs: ['2.2 gold rings', '1.5 gold necklaces', '3.3 gold teeth']
    },
    {
      oz: 0.9,
      primary: ['14.5 m²', 'A parking space, paved with gold, and then some.'],
      next: ['a gold ring for every finger', 93],
      obs: ['9.3 gold rings', '6.2 gold necklaces', '14 gold teeth']
    },
    {
      oz: 2.74,
      primary: ['28 gold rings', 'And 40% of the next one.'],
      next: ['29 gold rings', 40],
      obs: ['44.1 m² of gold leaf', '19 gold necklaces', "14 Olympic gold medals' worth of plating"]
    },
    {
      oz: 40,
      primary: ['1 gold bar', 'And 24% of the next one.'],
      next: ['2 gold bars', 24],
      obs: ['644 m² of gold leaf', '201 pirate doubloons', '12 solid gold watches']
    },
    {
      oz: 450,
      primary: ['1 vault bar', 'And 12% of the next one.'],
      next: ['2 vault bars', 12],
      obs: ['7,240 m² of gold leaf', '3.6 times the weight of an Oscar', "1.4 times the weight of Tutankhamun's gold mask"]
    }
  ]

  for (const row of rows) {
    it(`${row.oz} oz t`, () => {
      const g = row.oz * OZ
      let primary: string[]
      let next
      if (defaultMode(g) === 'solid') {
        const sv = solidView(g)
        const h = solidHeadline(sv)
        primary = [`${h.num} ${h.label}`, solidCaption(sv)]
        next = sv.next
      } else {
        const lv = leafView(g)
        primary = [formatArea(lv.areaM2, 'metric'), leafCaption(lv)]
        next = lv.next!
      }
      expect(primary).toEqual(row.primary)
      expect([goalName(next), next.pct]).toEqual(row.next)
      const page = observationPages(observations(g))[0].map(o => {
        const l = observationLine(o, 'metric')
        return `${l.num} ${l.label}`
      })
      expect(page).toEqual(row.obs)
    })
  }

  it('gives the leaf line as the note of the solid view\'s leaf observation', () => {
    const notes = (oz: number) => observationLine(observations(oz * OZ)[0], 'metric').note
    expect(notes(2.74)).toBe('A studio apartment, wall to wall in gold, and then some.')
    expect(notes(40)).toBe('1.5 basketball courts, floored in gold.')
    expect(notes(450)).toBe('A football pitch, carpeted in gold.')
  })

  it('states the weight still needed rounded up', () => {
    // The $10,000 example in the plan: 2.74 oz t, 1.776 g short of 29 rings.
    const sv = solidView(2.74 * OZ)
    expect(formatWeight(sv.next.toGoGrams, ozt, 'ceil')).toBe('0.05712 oz t') // 0.0571149
    expect(formatWeight(sv.next.toGoGrams, kg, 'ceil')).toBe('0.001777 kg')
  })
})
