// gold.ts is the model behind the gold view: gold content per token, weight
// units, number formatting, the gold leaf ladder, the solid gold counts, the
// observation catalog and the captions built from them. It holds no React and
// touches no DOM, so the desktop view, the mobile screen and the tests share
// it. Captions are composed from the gold_ strings in the locale files.
//
// Atomic amounts
//
// Token amounts are integer atomic units held in JavaScript numbers, which
// represent every integer up to Number.MAX_SAFE_INTEGER (2^53 − 1) exactly:
// 9.0e6 PAXG at 1e9 atoms per token, far beyond any wallet. Functions that
// take or return atoms check Number.isSafeInteger and throw otherwise.
// Atoms never pass through a weight on the way to other atoms: atoms convert
// to grams for display only, and grams return to atoms only through buyAtoms
// (ceil) or sellAtoms (ceil, held to the balance). Fractions of a balance are
// computed in atoms (balanceFraction).
//
// Rounding
//
// Every figure rounds in a stated direction:
//   - Holdings, sellable amounts and minimum received round down ('floor'),
//     so the wallet never shows more than a sale can deliver.
//   - Payments, costs and amounts still needed round up ('ceil'), so a
//     figure is never short of what is charged or required.
//   - Comparisons (leaf areas, coverage ratios, observation counts, thread
//     lengths, atom counts) are approximations by a stated convention: they
//     round to nearest and drop trailing zeros (formatApprox), so a thread
//     reads 82 m, not 82.0 m. Bands and rungs are chosen from the unrounded
//     ratio.
//   - Weights and money keep their fixed significant figures, trailing zeros
//     included (0.2140 oz t), since those zeros state the precision of an
//     amount held or owed. A holding's weight (formatHeldNum) is the
//     exception: from 100 units up it keeps two decimals, so a large
//     holding does not hide a meaningful amount.
//   - Progress percentages round down, read "less than 1%" for any amount
//     short of 1%, and stop at 99% (progressPercent, formatProgress).

import t, { tplural, tvar } from './intl'

// GRAMS_PER_TROY_OUNCE is exact by definition.
export const GRAMS_PER_TROY_OUNCE = 31.1034768

// LEAF_M2_PER_GRAM is the area one gram of gold covers as leaf 0.1 µm thick:
// 1 / (19.32 g/cm³ × 0.1 µm).
export const LEAF_M2_PER_GRAM = 1 / (19.32e6 * 1e-7)

// ATOMS_PER_GRAM is Avogadro's number over gold's atomic mass.
export const ATOMS_PER_GRAM = 6.02214076e23 / 196.96657

// THREAD_GRAMS_PER_KM is the mass of a kilometer of gold drawn to a
// fourteenth of a hair's width.
export const THREAD_GRAMS_PER_KM = 0.3793473

// SOLID_SWITCH_GRAMS is the holding from which the primary comparison counts
// solid gold objects instead of an area of leaf: ten 3 g rings. It is a mass,
// so it does not move with the price.
export const SOLID_SWITCH_GRAMS = 30

// COMPARE_EPSILON absorbs floating-point error at the edges of comparisons
// (bands, rungs, solid kinds, observation windows, percentages), so a value
// computed to sit exactly on an edge is treated as on it. It is relative
// slack far coarser than float error, and must not be used for amounts: at
// 1e-9 relative it would forgive about one atom per PAXG token.
const COMPARE_EPSILON = 1e-9

// ulpTolerance is the slack for directed rounding of amounts: sixteen units
// in the last place of x. It covers the float error of a conversion chain
// (atoms to grams to a display unit, or back) and nothing more, so a value
// even one atom past an exact multiple still rounds in its direction.
function ulpTolerance (x: number): number {
  return 16 * Number.EPSILON * Math.max(1, Math.abs(x))
}

function clamp (v: number, lo: number, hi: number): number {
  return Math.min(hi, Math.max(lo, v))
}

/*
 * Gold content per token
 */

// GoldContent is the fine gold one whole token holds, per its issuer.
export interface GoldContent {
  gramsPerToken: number
  issuer: string
}

// goldContents is keyed by normalized ticker. AssetClass says a ticker is
// gold; only this table says how much gold a token holds. A Gold ticker
// missing here is shown in token units and left out of weight totals, since
// assuming one ounce would misstate a gram-denominated token 31-fold.
const goldContents: Record<string, GoldContent> = {
  PAXG: { gramsPerToken: GRAMS_PER_TROY_OUNCE, issuer: 'Paxos' },
  XAUT: { gramsPerToken: GRAMS_PER_TROY_OUNCE, issuer: 'Tether' }
}

export function goldContent (ticker: string): GoldContent | undefined {
  return goldContents[ticker]
}

// GOLD_BUY_TICKER is the token a purchase delivers, the only Gold ticker with
// a swap route on 2026-11-28. Prices quoted before a purchase use its rate.
export const GOLD_BUY_TICKER = 'XAUT'

// goldSellable reports whether a Gold ticker can be sold in the wallet. PAXG
// has no swap route yet.
export function goldSellable (ticker: string): boolean {
  return ticker === 'XAUT'
}

// usdFromGrams is the value of grams of fine gold through one token at that
// token's rate.
export function usdFromGrams (grams: number, tokenUsdRate: number, content: GoldContent): number {
  return grams / content.gramsPerToken * tokenUsdRate
}

// gramsFromUsd is the fine gold a dollar amount buys through one token at
// that token's rate, before slippage and fees.
export function gramsFromUsd (usd: number, tokenUsdRate: number, content: GoldContent): number {
  return tokenUsdRate > 0 ? usd / tokenUsdRate * content.gramsPerToken : 0
}

function checkAtoms (atoms: number, what: string): void {
  if (!Number.isSafeInteger(atoms) || atoms < 0) throw new Error(`${what} ${atoms} is not a safe non-negative integer`)
}

// gramsFromAtomic converts an atomic token amount to grams of fine gold, for
// display. cFactor is the token's conventional conversion factor.
export function gramsFromAtomic (atomic: number, cFactor: number, content: GoldContent): number {
  return atomic / cFactor * content.gramsPerToken
}

// atomicStepGrams is the weight of one atomic unit of the token.
export function atomicStepGrams (cFactor: number, content: GoldContent): number {
  return content.gramsPerToken / cFactor
}

function exactAtoms (grams: number, cFactor: number, content: GoldContent): number {
  return grams / content.gramsPerToken * cFactor
}

// buyAtoms converts a purchase's target weight to atoms, rounding up so the
// purchase delivers at least the weight. A result within ulpTolerance of an
// integer is that integer, so a weight taken from an atomic amount converts
// back to the same amount and not one more.
export function buyAtoms (grams: number, cFactor: number, content: GoldContent): number {
  const exact = exactAtoms(grams, cFactor, content)
  const atoms = Math.max(0, Math.ceil(exact - ulpTolerance(exact)))
  checkAtoms(atoms, 'purchase amount')
  return atoms
}

// sellAtoms converts a typed sale weight to atoms, rounding up as payments
// do, so the weight shown back, rounded down, reads as typed. A weight within
// an atom of the balance takes the balance. A weight beyond it keeps its
// rounded-up atoms, above the balance, for the caller to refuse. A result
// within ulpTolerance of an integer is that integer, as in buyAtoms.
export function sellAtoms (grams: number, cFactor: number, content: GoldContent, balance: number): number {
  checkAtoms(balance, 'balance')
  const exact = exactAtoms(grams, cFactor, content)
  const tol = ulpTolerance(exact)
  const up = Math.max(0, Math.ceil(exact - tol))
  const down = Math.max(0, Math.floor(exact + tol))
  const atoms = down <= balance ? Math.min(up, balance) : up
  checkAtoms(atoms, 'sale amount')
  return atoms
}

export type BalanceFraction = 'quarter' | 'half' | 'threeQuarters' | 'all'

// balanceFraction is a quick sale amount in atoms of the sellable token's
// balance, rounded down. 'all' is exactly the balance. Three quarters is the
// balance less a quarter rounded up, which equals three quarters rounded down
// without the product 3 × balance, which can pass the largest safe integer.
export function balanceFraction (balance: number, part: BalanceFraction): number {
  checkAtoms(balance, 'balance')
  switch (part) {
    case 'quarter': return Math.floor(balance / 4)
    case 'half': return Math.floor(balance / 2)
    case 'threeQuarters': return balance - Math.ceil(balance / 4)
    case 'all': return balance
  }
}

// GoldPosition is one token's balance, in the form the holding total needs.
export interface GoldPosition {
  ticker: string
  atomic: number
  cFactor: number
  // usdRate is the fiat rate for one whole token, or 0 when unknown.
  usdRate: number
}

export interface GoldHoldingRow extends GoldPosition {
  // content is undefined for a Gold ticker missing from the content table.
  content?: GoldContent
  grams: number
  usd: number
}

export interface GoldHolding {
  rows: GoldHoldingRow[]
  // grams is the fine gold across the tokens with known content.
  grams: number
  usd: number
  // stepGrams is the finest atomic step among the positions with known
  // content. The total is an exact multiple of it.
  stepGrams: number
  // unknown lists Gold tickers with no entry in the content table.
  unknown: string[]
  // unpriced lists tickers with no fiat rate. usd leaves them out, so a
  // holding with any unpriced ticker has no complete fiat value.
  unpriced: string[]
}

// goldHolding totals the positions for display. Each value uses its own
// token's rate: the tokens trade at slightly different prices.
export function goldHolding (positions: GoldPosition[]): GoldHolding {
  const h: GoldHolding = { rows: [], grams: 0, usd: 0, stepGrams: 0, unknown: [], unpriced: [] }
  for (const p of positions) {
    checkAtoms(p.atomic, `${p.ticker} balance`)
    const content = goldContent(p.ticker)
    if (!(p.usdRate > 0)) h.unpriced.push(p.ticker)
    const usd = p.usdRate > 0 ? p.atomic / p.cFactor * p.usdRate : 0
    h.usd += usd
    if (!content) {
      console.error(`gold ticker ${p.ticker} has no gold content entry`)
      h.unknown.push(p.ticker)
      h.rows.push({ ...p, grams: 0, usd })
      continue
    }
    const grams = gramsFromAtomic(p.atomic, p.cFactor, content)
    h.grams += grams
    const step = atomicStepGrams(p.cFactor, content)
    if (!h.stepGrams || step < h.stepGrams) h.stepGrams = step
    h.rows.push({ ...p, content, grams, usd })
  }
  return h
}

// usdPerUnit is the price of one weight unit of gold through one token.
export function usdPerUnit (tokenUsdRate: number, content: GoldContent, unit: WeightUnit): number {
  return tokenUsdRate / content.gramsPerToken * unit.grams
}

/*
 * Weight units
 */

export type WeightUnitID = 'ozt' | 'g' | 'kg' | 'lb' | 'ozav' | 'lbt' | 'dwt' | 'gr' | 'ct' | 'tola' | 'tael' | 'baht' | 'don' | 'mithqal' | 'atoms'

export interface WeightUnit {
  id: WeightUnitID
  grams: number
  // primary units are shown as chips; the rest sit behind "More units".
  primary: boolean
}

const GRAMS_PER_GRAIN = 0.06479891

export const weightUnits: WeightUnit[] = [
  { id: 'ozt', grams: GRAMS_PER_TROY_OUNCE, primary: true },
  { id: 'g', grams: 1, primary: true },
  { id: 'kg', grams: 1000, primary: true },
  { id: 'lb', grams: 453.59237, primary: true },
  { id: 'ozav', grams: 28.349523125, primary: false },
  { id: 'lbt', grams: 12 * GRAMS_PER_TROY_OUNCE, primary: false },
  { id: 'dwt', grams: GRAMS_PER_TROY_OUNCE / 20, primary: false },
  { id: 'gr', grams: GRAMS_PER_GRAIN, primary: false },
  { id: 'ct', grams: 0.2, primary: false },
  { id: 'tola', grams: 180 * GRAMS_PER_GRAIN, primary: false },
  { id: 'tael', grams: 37.429, primary: false },
  { id: 'baht', grams: 15.244, primary: false },
  { id: 'don', grams: 3.75, primary: false },
  { id: 'mithqal', grams: 4.25, primary: false },
  { id: 'atoms', grams: 1 / ATOMS_PER_GRAM, primary: false }
]

export const DEFAULT_WEIGHT_UNIT: WeightUnitID = 'ozt'

export function weightUnit (id: string): WeightUnit {
  return weightUnits.find(u => u.id === id) ?? weightUnits[0]
}

// chipUnits are the primary units, followed by the chosen unit when it is
// not one of them.
export function chipUnits (chosen: WeightUnitID): WeightUnit[] {
  return weightUnits.filter(u => u.primary || u.id === chosen)
}

/*
 * Number formatting
 *
 * Numbers are formatted with Intl for the browser's locales, filtered as in
 * doc.ts. Each formatter takes an optional locales argument for tests.
 */

export type Rounding = 'floor' | 'ceil' | 'nearest'

type Locales = string | string[] | undefined

const defaultLocales: string[] = typeof navigator === 'undefined'
  ? ['en-US']
  : navigator.languages.filter((locale: string) => locale !== 'c')

// Num is a formatted number with what plural selection needs: the value as
// rounded and the number of decimals shown.
export interface Num {
  text: string
  value: number
  decimals: number
}

const superscripts: Record<string, string> = {
  '-': '⁻', '0': '⁰', '1': '¹', '2': '²', '3': '³', '4': '⁴', '5': '⁵', '6': '⁶', '7': '⁷', '8': '⁸', '9': '⁹'
}

function superscript (n: number): string {
  return String(n).split('').map(c => superscripts[c]).join('')
}

const formatters: Record<string, Intl.NumberFormat> = {}

function numberFormat (locales: Locales, opts: Intl.NumberFormatOptions): Intl.NumberFormat {
  const k = JSON.stringify([locales ?? null, opts])
  let f = formatters[k]
  if (!f) {
    f = new Intl.NumberFormat(locales ?? defaultLocales, opts)
    formatters[k] = f
  }
  return f
}

function fractionLength (f: Intl.NumberFormat, v: number): number {
  return f.formatToParts(v).find(p => p.type === 'fraction')?.value.length ?? 0
}

function num (f: Intl.NumberFormat, v: number): Num {
  return { text: f.format(v), value: v, decimals: fractionLength(f, v) }
}

// roundTo rounds v to a multiple of 10^-decimals in the given direction. A
// directed rounding forgives ulpTolerance, so a float a hair below an exact
// multiple does not floor to the multiple below.
function roundTo (v: number, decimals: number, rounding: Rounding): number {
  const scale = Math.pow(10, decimals)
  const q = v * scale
  const tol = ulpTolerance(q)
  let k: number
  switch (rounding) {
    case 'floor': k = Math.floor(q + tol); break
    case 'ceil': k = Math.ceil(q - tol); break
    default: k = Math.round(q)
  }
  // Ceiling a zero subtracts the tolerance first and yields -0, which Intl
  // writes as "-0".
  if (k === 0) return 0
  return decimals >= 0 ? k / scale : k * Math.pow(10, -decimals)
}

// SCI_MIN_EXP and SCI_MAX_EXP bound the readable range. A number whose
// decimal exponent falls outside [SCI_MIN_EXP, SCI_MAX_EXP) is written in
// scientific notation with three significant figures.
const SCI_MIN_EXP = -5
const SCI_MAX_EXP = 12

// formatSig formats a non-negative amount to sigFigs significant figures,
// rounded in the given direction, trailing zeros included. With a step, the
// value is known to be a multiple of step, so trailing zeros finer than the
// step's leading digit are dropped instead of claiming precision the amount
// does not have: ten atomic units of XAUT read 0.000010 oz t, not 0.00001000
// oz t. Nonzero digits are never removed.
export function formatSig (n: number, sigFigs: number, rounding: Rounding, step?: number, locales?: Locales): Num {
  return sigFormat(n, sigFigs, rounding, step, false, locales)
}

// formatApprox formats a comparison to sigFigs significant figures, rounded
// to nearest, with trailing zeros dropped.
export function formatApprox (n: number, sigFigs: number, locales?: Locales): Num {
  return sigFormat(n, sigFigs, 'nearest', undefined, true, locales)
}

// sigRound rounds n to sigFigs significant figures in the given direction.
function sigRound (n: number, sigFigs: number, rounding: Rounding): number {
  return roundTo(n, sigFigs - 1 - Math.floor(Math.log10(Math.abs(n))), rounding)
}

function sigFormat (n: number, sigFigs: number, rounding: Rounding, step: number | undefined, trim: boolean, locales: Locales): Num {
  if (!n || !Number.isFinite(n)) return num(numberFormat(locales, {}), 0)
  // The notation follows the rounded value, so 9.9996e-6 rounded to
  // 0.00001000 is written in full and 999,999,999,999.9 rounded to 1e12 is
  // written in scientific notation.
  let exp = Math.floor(Math.log10(Math.abs(sigRound(n, sigFigs, rounding))))
  if (exp >= SCI_MAX_EXP || exp < SCI_MIN_EXP) {
    exp = Math.floor(Math.log10(Math.abs(n)))
    let m = roundTo(n / Math.pow(10, exp), 2, rounding)
    if (Math.abs(m) >= 10) {
      m = roundTo(m / 10, 2, rounding)
      exp += 1
    }
    let minDec = trim ? 0 : 2
    if (step) minDec = clamp(-Math.floor(Math.log10(step / Math.pow(10, exp)) + COMPARE_EPSILON), 0, 2)
    const f = numberFormat(locales, { minimumFractionDigits: minDec, maximumFractionDigits: 2 })
    return { text: `${f.format(m)} × 10${superscript(exp)}`, value: m * Math.pow(10, exp), decimals: fractionLength(f, m) }
  }
  const r = sigRound(n, sigFigs, rounding)
  const sigDec = Math.max(0, sigFigs - 1 - exp)
  let minDec = trim ? 0 : sigDec
  if (step) minDec = clamp(-Math.floor(Math.log10(step) + COMPARE_EPSILON), 0, sigDec)
  return num(numberFormat(locales, { minimumFractionDigits: minDec, maximumFractionDigits: sigDec }), r)
}

// formatInt formats a whole number with locale grouping.
export function formatInt (n: number, locales?: Locales): Num {
  return num(numberFormat(locales, { maximumFractionDigits: 0 }), n)
}

// formatWeightNum formats a weight in grams in the given unit: four
// significant figures, rounded as stated, trimmed to the atomic step when one
// is given.
export function formatWeightNum (grams: number, unit: WeightUnit, rounding: Rounding, stepGrams?: number, locales?: Locales): Num {
  return formatSig(grams / unit.grams, 4, rounding, stepGrams ? stepGrams / unit.grams : undefined, locales)
}

// formatHeldNum formats a holding's weight in the given unit, rounded down:
// four significant figures, and from 100 units enough to keep two decimals,
// so a large holding does not hide a meaningful amount (123.456 oz t reads
// 123.45, not 123.4). Trimmed to the atomic step when one is given.
export function formatHeldNum (grams: number, unit: WeightUnit, stepGrams?: number, locales?: Locales): Num {
  const v = grams / unit.grams
  const exp = v > 0 ? Math.floor(Math.log10(v)) : 0
  return formatSig(v, Math.max(4, exp + 3), 'floor', stepGrams ? stepGrams / unit.grams : undefined, locales)
}

// formatCount formats a count of objects or how many times over a rung is
// covered, to nearest: one decimal under ten, dropped when it is zero
// ("2 chocolate coins"); whole numbers from ten; three significant figures
// from a thousand.
export function formatCount (c: number, locales?: Locales): Num {
  if (c >= 1000) return formatApprox(c, 3, locales)
  if (c >= 10) return formatInt(Math.round(c), locales)
  return num(numberFormat(locales, { maximumFractionDigits: 1 }), Math.round(c * 10) / 10)
}

// formatPercent formats a percentage, e.g. 87 as "87%", to fractionDigits
// decimals.
export function formatPercent (pct: number, locales?: Locales, fractionDigits = 0): string {
  return numberFormat(locales, { style: 'percent', minimumFractionDigits: fractionDigits, maximumFractionDigits: fractionDigits }).format(pct / 100)
}

// formatUsd formats dollars to the cent, or to three significant figures
// below a cent, as for the price of a grain or an atom, rounded as stated.
export function formatUsd (v: number, rounding: Rounding, locales?: Locales): string {
  const currency = (opts: Intl.NumberFormatOptions) => numberFormat(locales, { style: 'currency', currency: 'USD', ...opts })
  if (!v || Math.abs(v) >= 0.01) {
    return currency({ minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(roundTo(v, 2, rounding))
  }
  // The branch follows the rounded value, so 0.009999 rounded up reads $0.01.
  const r = sigRound(v, 3, rounding)
  if (Math.abs(r) >= 0.01) {
    return currency({ minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(roundTo(v, 2, rounding))
  }
  const exp = Math.floor(Math.log10(Math.abs(r)))
  if (exp < SCI_MIN_EXP) {
    const symbol = currency({ maximumFractionDigits: 0 }).formatToParts(1).find(p => p.type === 'currency')?.value ?? '$'
    return symbol + formatSig(v, 3, rounding, undefined, locales).text
  }
  const dec = 2 - exp
  return currency({ minimumFractionDigits: dec, maximumFractionDigits: dec }).format(r)
}

// formatDollars formats dollars to the nearest cent, dropping the cents when
// they are zero: "$100", "$12.50". An amount under a cent keeps formatUsd's
// form.
export function formatDollars (v: number, locales?: Locales): string {
  const cents = roundTo(v, 2, 'nearest')
  if ((v !== 0 && Math.abs(cents) < 0.01) || Math.round(cents) !== cents) return formatUsd(v, 'nearest', locales)
  return numberFormat(locales, { style: 'currency', currency: 'USD', minimumFractionDigits: 0, maximumFractionDigits: 0 }).format(cents)
}

// formatUsdApprox formats an approximate dollar figure, such as a cost worked
// out from fiat rates, rounded as stated: to the cent below $10 ("$2.36"),
// to the dollar below $100 ("$15"), and to three significant figures from
// there ("$108", "$88,700"). The band follows the rounded value, so $9.996
// rounded up reads $10. Below a cent it reads as formatUsd does.
export function formatUsdApprox (v: number, rounding: Rounding, locales?: Locales): string {
  if (!v || !Number.isFinite(v)) return formatUsd(0, rounding, locales)
  const cents = roundTo(v, 2, rounding)
  if (Math.abs(cents) < 10) return formatUsd(v, rounding, locales)
  const currency = numberFormat(locales, { style: 'currency', currency: 'USD', minimumFractionDigits: 0, maximumFractionDigits: 0 })
  const whole = roundTo(v, 0, rounding)
  if (Math.abs(whole) < 100) return currency.format(whole)
  // Three significant figures of a value just under $100 keep a decimal, so
  // the rounded dollar stands in for it there.
  const r = sigRound(v, 3, rounding)
  return currency.format(Math.abs(r) < 100 ? whole : r)
}

export type Measure = 'metric' | 'imperial'

export type AreaUnitID = 'cm2' | 'm2' | 'km2' | 'in2' | 'ft2' | 'acre'

const SQ_FT_PER_M2 = 10.7639104
const SQ_FT_PER_ACRE = 43560

// QuantityUnit is one unit a comparison can be written in: the factor from
// the base unit, and the rounded value from which the next unit takes over.
interface QuantityUnit<U extends string> {
  unit: U
  perBase: number
  upTo: number
  sigFigs: number
}

// pickUnit chooses the unit by the rounded value, so a value that rounds up
// to the next unit's threshold is written in the next unit: 0.09999 m² reads
// 0.1 m², not 1,000 cm².
function pickUnit<U extends string> (base: number, units: QuantityUnit<U>[], locales: Locales): { unit: U, n: Num } {
  for (const u of units) {
    const n = formatApprox(base * u.perBase, u.sigFigs, locales)
    if (n.value < u.upTo) return { unit: u.unit, n }
  }
  const last = units[units.length - 1]
  return { unit: last.unit, n: formatApprox(base * last.perBase, last.sigFigs, locales) }
}

const metricAreas: QuantityUnit<AreaUnitID>[] = [
  { unit: 'cm2', perBase: 1e4, upTo: 1000, sigFigs: 3 },
  { unit: 'm2', perBase: 1, upTo: 1e5, sigFigs: 3 },
  { unit: 'km2', perBase: 1e-6, upTo: Infinity, sigFigs: 3 }
]

const imperialAreas: QuantityUnit<AreaUnitID>[] = [
  { unit: 'in2', perBase: SQ_FT_PER_M2 * 144, upTo: 144, sigFigs: 3 },
  { unit: 'ft2', perBase: SQ_FT_PER_M2, upTo: SQ_FT_PER_ACRE, sigFigs: 3 },
  { unit: 'acre', perBase: SQ_FT_PER_M2 / SQ_FT_PER_ACRE, upTo: Infinity, sigFigs: 3 }
]

// formatArea formats an area in square meters to three significant figures,
// as a comparison, in the unit that keeps the number readable: cm² below 0.1 m²,
// km² from 100,000 m², or square inches, square feet and acres.
export function formatArea (m2: number, measure: Measure, locales?: Locales): string {
  const { unit, n } = pickUnit(m2, measure === 'imperial' ? imperialAreas : metricAreas, locales)
  // Acres is the one unit spelled as a word, so it takes a plural form.
  if (unit === 'acre') return tplural('gold_area_acre', n.value, { n: n.text }, n.decimals)
  return tvar(`gold_area_${unit}`, { n: n.text })
}

const lengths: QuantityUnit<'cm' | 'm' | 'km'>[] = [
  { unit: 'cm', perBase: 100, upTo: 100, sigFigs: 2 },
  { unit: 'm', perBase: 1, upTo: 1000, sigFigs: 3 },
  { unit: 'km', perBase: 1e-3, upTo: Infinity, sigFigs: 3 }
]

// formatLength formats a length in meters, as a comparison: centimeters to two
// significant figures below a meter, else three significant figures in
// meters or kilometers.
export function formatLength (m: number, locales?: Locales): string {
  const { unit, n } = pickUnit(m, lengths, locales)
  return tvar(`gold_length_${unit}`, { n: n.text })
}

// formatWeight formats a weight with the unit's symbol, e.g. "0.2140 oz t".
export function formatWeight (grams: number, unit: WeightUnit, rounding: Rounding, stepGrams?: number, locales?: Locales): string {
  return tvar('gold_weight', { n: formatWeightNum(grams, unit, rounding, stepGrams, locales).text, unit: unitSymbol(unit) })
}

// formatHeldWeight formats a holding's weight with the unit's symbol, to
// formatHeldNum's digits.
export function formatHeldWeight (grams: number, unit: WeightUnit, stepGrams?: number, locales?: Locales): string {
  return tvar('gold_weight', { n: formatHeldNum(grams, unit, stepGrams, locales).text, unit: unitSymbol(unit) })
}

// formatWeightColumn formats the weights of one column (a table, a list) to
// the same number of decimals, the most any of them takes at four
// significant figures, so that their decimal points line up. Each weight
// still rounds as stated, and a weight that takes fewer decimals alone gains
// its own further digits, not padding. A column with a weight in scientific
// notation keeps each weight's own form.
export function formatWeightColumn (weights: Array<{ grams: number, stepGrams?: number }>, unit: WeightUnit, rounding: Rounding, locales?: Locales): string[] {
  const nums = weights.map(w => formatWeightNum(w.grams, unit, rounding, w.stepGrams, locales))
  const symbol = unitSymbol(unit)
  if (nums.some(n => n.text.includes('×'))) return nums.map(n => tvar('gold_weight', { n: n.text, unit: symbol }))
  const dec = Math.max(0, ...nums.map(n => n.decimals))
  const f = numberFormat(locales, { minimumFractionDigits: dec, maximumFractionDigits: dec })
  return weights.map(w => tvar('gold_weight', { n: f.format(roundTo(w.grams / unit.grams, dec, rounding)), unit: symbol }))
}

/*
 * Unit names
 */

// unitName is the unit's name for a displayed number, e.g. "troy ounces".
export function unitName (unit: WeightUnit, n: Num): string {
  return tplural(`gold_unit_${unit.id}`, n.value, {}, n.decimals)
}

// unitPluralName is the unit's plural name, as on a chip.
export function unitPluralName (unit: WeightUnit): string {
  return tplural(`gold_unit_${unit.id}`, 2)
}

export function unitSymbol (unit: WeightUnit): string {
  return t(`gold_unit_${unit.id}_symbol`)
}

export function unitRemark (unit: WeightUnit): string {
  return t(`gold_unit_${unit.id}_remark`)
}

/*
 * Gold leaf and the ladder
 */

export type RungID = 'fingernail' | 'stamp' | 'chocolate_coin' | 'bank_card' | 'postcard' | 'paper' |
  'album' | 'pillowcase' | 'surfboard' | 'door' | 'king_bed' | 'parking' | 'studio' | 'billboard' |
  'cinema' | 'tennis' | 'basketball' | 'pool' | 'football' | 'city_block' | 'vatican' | 'central_park'

// Rung is one thing to gild, with its sides in meters. The chocolate coin's
// area counts the foil for both faces of a 38 mm coin. The artwork for each
// rung lives with the drawing component.
export interface Rung {
  id: RungID
  w: number
  h: number
}

export const rungs: Rung[] = [
  { id: 'fingernail', w: 0.010, h: 0.012 },
  { id: 'stamp', w: 0.022, h: 0.025 },
  { id: 'chocolate_coin', w: 0.0476, h: 0.0476 },
  { id: 'bank_card', w: 0.0856, h: 0.05398 },
  { id: 'postcard', w: 0.148, h: 0.105 },
  { id: 'paper', w: 0.210, h: 0.297 },
  { id: 'album', w: 0.314, h: 0.314 },
  { id: 'pillowcase', w: 0.76, h: 0.51 },
  { id: 'surfboard', w: 0.5, h: 1.9 },
  { id: 'door', w: 0.81, h: 2.03 },
  { id: 'king_bed', w: 1.93, h: 2.03 },
  { id: 'parking', w: 2.5, h: 5.0 },
  { id: 'studio', w: 6.1, h: 6.1 },
  { id: 'billboard', w: 14.6, h: 4.27 },
  { id: 'cinema', w: 20, h: 8.4 },
  { id: 'tennis', w: 23.77, h: 10.97 },
  { id: 'basketball', w: 28, h: 15 },
  { id: 'pool', w: 50, h: 25 },
  { id: 'football', w: 105, h: 68 },
  { id: 'city_block', w: 274, h: 80 },
  { id: 'vatican', w: 700, h: 700 },
  { id: 'central_park', w: 4000, h: 853 }
]

export function rungArea (r: Rung): number {
  return r.w * r.h
}

// rungGrams is the gold needed to gild the rung once.
export function rungGrams (r: Rung): number {
  return rungArea(r) / LEAF_M2_PER_GRAM
}

export function leafArea (grams: number): number {
  return grams * LEAF_M2_PER_GRAM
}

// Band says how the caption reads for a coverage ratio: short of the rung,
// covering it once, once and then some, or several times.
export type Band = 'under' | 'once' | 'thenSome' | 'several'

export const BAND_THEN_SOME = 1.1
export const BAND_SEVERAL = 1.5

export function band (ratio: number): Band {
  const r = ratio + COMPARE_EPSILON
  if (r >= BAND_SEVERAL) return 'several'
  if (r >= BAND_THEN_SOME) return 'thenSome'
  if (r >= 1) return 'once'
  return 'under'
}

// underPercent is the percentage shown short of a goal, rounded down to a
// whole percent. Below 1% it is the unrounded percentage, which
// formatProgress words as "less than 1%", since "0% of the way" would deny
// a holding that exists; no gold reads 0%.
export function underPercent (fraction: number): number {
  if (!(fraction > 0)) return 0
  const pct = Math.floor(fraction * 100 + COMPARE_EPSILON)
  return pct >= 1 ? pct : fraction * 100
}

// progressPercent is the progress toward a goal not yet reached, as
// underPercent rounds it. It stops at 99% so a bar is never shown full for a
// goal still ahead.
export function progressPercent (fraction: number): number {
  return Math.min(underPercent(fraction), 99)
}

// lessThanParts splits the "less than {{ pct }}" wording around its figure,
// so the figure can be set apart from the words, in whatever order the
// language puts them. A template without the placeholder stays whole in
// before.
function lessThanParts (num: string): { before: string, num: string, after: string } {
  const parts = t('less than {{ pct }}').split(/{{\s?pct\s?}}/)
  if (parts.length !== 2) return { before: tvar('less than {{ pct }}', { pct: num }), num: '', after: '' }
  return { before: parts[0].trim(), num, after: parts[1].trim() }
}

// formatShare formats a share of a total, such as the portfolio, to one
// decimal. A share that rounds to 0.0% but is not zero reads "less than
// 0.1%".
export function formatShare (pct: number, locales?: Locales): string {
  if (pct > 0 && pct < 0.05) return tvar('less than {{ pct }}', { pct: formatPercent(0.1, locales, 1) })
  return formatPercent(pct, locales, 1)
}

// formatProgress words a percentage from underPercent or progressPercent:
// "less than 1%" for any amount short of 1%, else the whole percentage.
export function formatProgress (pct: number, locales?: Locales): string {
  if (pct > 0 && pct < 1) return tvar('less than {{ pct }}', { pct: formatPercent(1, locales) })
  return formatPercent(pct, locales)
}

// RingsGoal is the leaf view's next goal just below the switch to solid gold:
// ten rings, in place of a leaf rung that lies beyond the switch.
export interface RingsGoal {
  kind: 'rings'
  pct: number
  toGoGrams: number
  // rings is the holding counted in 3 g rings, for the drawing's slots.
  rings: number
  slots: number
}

export interface RungGoal {
  kind: 'rung'
  rung: number
  pct: number
  toGoGrams: number
  // ratio is the gilded fraction of the next rung, for its drawing.
  ratio: number
}

export interface LadderStep {
  rung: number
  reached: boolean
  isRef: boolean
}

export interface LeafView {
  grams: number
  areaM2: number
  // reached is the index of the largest rung the leaf covers, or -1.
  reached: number
  // ref is the rung the holding is measured against.
  ref: number
  ratio: number
  band: Band
  // pct is the percentage shown in the 'under' band.
  pct: number
  next: RungGoal | RingsGoal | null
  // tally is how many rungs are reached, of rungs.length.
  tally: number
  // steps are six rungs around the holding's place on the ladder.
  steps: LadderStep[]
}

const LADDER_STEPS_SHOWN = 6

// leafView measures grams of gold as leaf against the ladder. refPick is a
// rung index chosen by the holder; without one the reference is the largest
// rung covered, or the first rung when none is.
export function leafView (grams: number, refPick?: number | null): LeafView {
  const areaM2 = leafArea(grams)
  let reached = -1
  rungs.forEach((r, i) => { if (areaM2 + COMPARE_EPSILON * rungArea(r) >= rungArea(r)) reached = i })
  const auto = refPick === undefined || refPick === null
  const ref = auto ? Math.max(reached, 0) : clamp(refPick, 0, rungs.length - 1)
  const ratio = areaM2 / rungArea(rungs[ref])
  let next: RungGoal | RingsGoal | null = null
  if (reached + 1 < rungs.length) {
    const nr = rungs[reached + 1]
    if (auto && grams < SOLID_SWITCH_GRAMS && rungGrams(nr) > SOLID_SWITCH_GRAMS) {
      next = {
        kind: 'rings',
        pct: progressPercent(grams / SOLID_SWITCH_GRAMS),
        toGoGrams: SOLID_SWITCH_GRAMS - grams,
        rings: grams / solidKinds[0].grams,
        slots: SOLID_SWITCH_GRAMS / solidKinds[0].grams
      }
    } else {
      const nextRatio = areaM2 / rungArea(nr)
      next = {
        kind: 'rung',
        rung: reached + 1,
        pct: progressPercent(nextRatio),
        toGoGrams: rungGrams(nr) - grams,
        ratio: nextRatio
      }
    }
  }
  const lo = Math.max(0, Math.min(reached - 3, rungs.length - LADDER_STEPS_SHOWN))
  const steps: LadderStep[] = []
  for (let i = lo; i < lo + LADDER_STEPS_SHOWN; i++) steps.push({ rung: i, reached: i <= reached, isRef: i === ref })
  const b = band(ratio)
  return {
    grams,
    areaM2,
    reached,
    ref,
    ratio,
    band: b,
    pct: b === 'under' ? underPercent(ratio) : 100,
    next,
    tally: reached + 1,
    steps
  }
}

export function rungShort (i: number): string {
  return t(`gold_rung_${rungs[i].id}_short`)
}

// rungName names the rung as an object, e.g. "a door".
export function rungName (i: number): string {
  return t(`gold_rung_${rungs[i].id}_name`)
}

// rungGoal names the rung as a prize, e.g. "a golden door".
export function rungGoal (i: number): string {
  return t(`gold_rung_${rungs[i].id}_goal`)
}

// rungOnceLine is the rung's line for covering it once, e.g. "A golden
// door.", which also marks a rung newly reached.
export function rungOnceLine (i: number): string {
  return tvar('gold_leaf_once', { line: t(`gold_rung_${rungs[i].id}_once`) })
}

// leafCaption is the caption for the leaf view's ratio to its reference.
export function leafCaption (lv: LeafView, locales?: Locales): string {
  const id = rungs[lv.ref].id
  switch (lv.band) {
    case 'under':
      return tvar('gold_leaf_under', { pct: formatProgress(lv.pct, locales), goal: rungGoal(lv.ref) })
    case 'once':
      return rungOnceLine(lv.ref)
    case 'thenSome':
      return tvar('gold_leaf_then_some', { line: t(`gold_rung_${id}_once`) })
    case 'several': {
      const n = formatCount(lv.ratio, locales)
      return tplural(`gold_rung_${id}_several`, n.value, { n: n.text }, n.decimals)
    }
  }
}

// leafFine is the fine print under the leaf drawing.
export function leafFine (lv: LeafView): string {
  return tvar('gold_leaf_fine', { name: rungName(lv.ref) })
}

// leafTally is the count of rungs reached, e.g. "10 of 22 gilded".
export function leafTally (lv: LeafView, locales?: Locales): string {
  return tvar('gold_leaf_tally', { n: formatInt(lv.tally, locales).text, total: formatInt(rungs.length, locales).text })
}

/*
 * Solid gold
 */

export type SolidKindID = 'ring' | 'coin' | 'bar' | 'vault'

// SolidKind is a solid gold object a holding is counted in. upTo is the
// holding in grams at which the next kind takes over. family matches the
// observation family that repeats the kind, which the solid view drops.
export interface SolidKind {
  id: SolidKindID
  grams: number
  upTo: number
  family: ObservationFamily
}

export const solidKinds: SolidKind[] = [
  { id: 'ring', grams: 3, upTo: 5 * GRAMS_PER_TROY_OUNCE, family: 'ring' },
  { id: 'coin', grams: GRAMS_PER_TROY_OUNCE, upTo: 1000, family: 'coin' },
  { id: 'bar', grams: 1000, upTo: 400 * GRAMS_PER_TROY_OUNCE, family: 'bar' },
  { id: 'vault', grams: 400 * GRAMS_PER_TROY_OUNCE, upTo: Infinity, family: 'bar' }
]

// SolidCaption is the line under the count: the first object not yet
// reached, a count with its own line, the leftover toward the next one, or
// nothing left over.
export type SolidCaption =
  | { kind: 'first' }
  | { kind: 'special', id: 'ring_10' | 'ring_20' | 'coin_12' }
  | { kind: 'leftover', pct: number }
  | { kind: 'exact' }

export interface SolidGoal {
  kind: SolidKindID
  // count is the number of objects in the goal: one more of the same kind, or
  // the next kind's first count.
  count: number
  pct: number
  toGoGrams: number
  // art is the drawing of the goal: the holding counted in the goal's kind,
  // in slots objects.
  art: { kind: SolidKindID, count: number, slots: number }
}

export interface SolidView {
  // kindIndex indexes solidKinds.
  kindIndex: number
  kind: SolidKind
  // count is the holding counted in the kind, fractional.
  count: number
  // whole is the whole count shown as the headline. Solid things are counted
  // whole, rounding down.
  whole: number
  // pct is the headline percentage when whole is 0.
  pct: number
  caption: SolidCaption
  // slots is the number of objects drawn on the tray, including a partly
  // filled one for the leftover.
  slots: number
  next: SolidGoal
}

// solidKindFor is the kind a holding is counted in by default.
export function solidKindFor (grams: number): number {
  return solidKinds.findIndex(k => grams + COMPARE_EPSILON < k.upTo)
}

// solidView counts grams of gold in whole solid objects. kindPick is a kind
// index chosen by the holder; without one the kind follows the holding.
export function solidView (grams: number, kindPick?: number | null): SolidView {
  const auto = kindPick === undefined || kindPick === null
  const kindIndex = auto ? solidKindFor(grams) : clamp(kindPick, 0, solidKinds.length - 1)
  const kind = solidKinds[kindIndex]
  const count = grams / kind.grams
  const whole = Math.floor(count + COMPARE_EPSILON)
  const frac = Math.max(0, count - whole)
  const leftoverPct = Math.floor(frac * 100 + COMPARE_EPSILON)
  let caption: SolidCaption
  if (whole === 0) caption = { kind: 'first' }
  else if (kind.id === 'ring' && whole === 10) caption = { kind: 'special', id: 'ring_10' }
  else if (kind.id === 'ring' && whole === 20) caption = { kind: 'special', id: 'ring_20' }
  else if (kind.id === 'coin' && whole === 12) caption = { kind: 'special', id: 'coin_12' }
  else if (leftoverPct >= 1) caption = { kind: 'leftover', pct: leftoverPct }
  else caption = { kind: 'exact' }

  // The next goal is one more of the same kind, unless the next kind's first
  // count comes sooner. Progress runs from the last whole object of the
  // goal's kind, the one the drawing fills from.
  let targetGrams = (whole + 1) * kind.grams
  let fromGrams = whole * kind.grams
  let next: Omit<SolidGoal, 'pct' | 'toGoGrams'> = {
    kind: kind.id,
    count: whole + 1,
    art: { kind: kind.id, count: frac, slots: 1 }
  }
  if (auto && targetGrams > kind.upTo + COMPARE_EPSILON && kindIndex + 1 < solidKinds.length) {
    const nk = solidKinds[kindIndex + 1]
    const first = Math.ceil(kind.upTo / nk.grams - COMPARE_EPSILON)
    targetGrams = first * nk.grams
    next = { kind: nk.id, count: first, art: { kind: nk.id, count: grams / nk.grams, slots: first } }
    fromGrams = Math.floor(grams / nk.grams + COMPARE_EPSILON) * nk.grams
  }
  return {
    kindIndex,
    kind,
    count,
    whole,
    pct: whole === 0 ? underPercent(count) : 100,
    caption,
    slots: whole === 0 ? 1 : (frac > 0.005 ? whole + 1 : whole),
    next: {
      ...next,
      pct: progressPercent((grams - fromGrams) / (targetGrams - fromGrams)),
      toGoGrams: targetGrams - grams
    }
  }
}

export type GoldViewMode = 'leaf' | 'solid'

// defaultMode is the primary comparison for a holding: leaf below the
// switch, solid gold from it.
export function defaultMode (grams: number): GoldViewMode {
  return grams + COMPARE_EPSILON >= SOLID_SWITCH_GRAMS ? 'solid' : 'leaf'
}

export function kindShort (i: number): string {
  return t(`gold_kind_${solidKinds[i].id}_short`)
}

export function kindFine (i: number): string {
  return t(`gold_kind_${solidKinds[i].id}_fine`)
}

// Headline is a comparison's figure and its label. before holds words that
// lead the figure ("less than"), set in the label's face rather than the
// figure's.
export interface Headline {
  before?: string
  num: string
  label: string
}

// solidHeadline is the count and its label, e.g. "28" and "gold rings", or
// "40%" and "of a gold ring" short of the first. Short of 1%, the words of
// "less than 1%" are kept apart from "1%".
export function solidHeadline (sv: SolidView, locales?: Locales): Headline {
  if (sv.whole === 0) {
    const label = t(`gold_kind_${sv.kind.id}_of`)
    if (sv.pct > 0 && sv.pct < 1) {
      const p = lessThanParts(formatPercent(1, locales))
      return { before: p.before, num: p.num, label: [p.after, label].filter(Boolean).join(' ') }
    }
    return { num: formatProgress(sv.pct, locales), label }
  }
  return { num: formatInt(sv.whole, locales).text, label: tplural(`gold_kind_${sv.kind.id}_label`, sv.whole) }
}

export function solidCaption (sv: SolidView, locales?: Locales): string {
  switch (sv.caption.kind) {
    case 'first': return t('gold_solid_first')
    case 'special': return t(`gold_solid_${sv.caption.id}`)
    case 'leftover': return tvar('gold_solid_leftover', { pct: formatPercent(sv.caption.pct, locales) })
    case 'exact': return t('gold_solid_exact')
  }
}

// goalName names a next goal: a rung's prize, ten rings, or a count of a
// solid kind ("a gold bar", "29 gold rings").
export function goalName (g: RungGoal | RingsGoal | SolidGoal, locales?: Locales): string {
  if ('rung' in g) return rungGoal(g.rung)
  if (g.kind === 'rings') return t('gold_goal_rings_10')
  return tplural(`gold_kind_${g.kind}_goal`, g.count, { n: formatInt(g.count, locales).text })
}

/*
 * Observations
 */

export type ObservationFamily = 'chain' | 'ring' | 'tooth' | 'tech' | 'medal' | 'coin' | 'watch' | 'bar' |
  'trophy' | 'relic' | 'wire' | 'atoms' | 'leaf'

export type CatalogObservationID = 'necklace_link' | 'ring' | 'necklace' | 'tooth' | 'smartphone' | 'medal' |
  'doubloon' | 'coin' | 'watch' | 'bar' | 'oscar' | 'world_cup' | 'mask'

// CatalogEntry is an object a holding is counted against, shown while the
// count lies inside [lo, hi]. A times entry compares the holding with the
// object's weight ("3.6 times the weight of an Oscar"). At a displayed count
// of exactly 1 it reads without the number, from its own _single string.
export interface CatalogEntry {
  id: CatalogObservationID
  family: ObservationFamily
  grams: number
  lo: number
  hi: number
  times?: boolean
}

// observationCatalog is in editorial order, necklace and ring first.
export const observationCatalog: CatalogEntry[] = [
  { id: 'necklace_link', family: 'chain', grams: 0.025, lo: 1, hi: 200 },
  { id: 'ring', family: 'ring', grams: 3, lo: 1, hi: 40 },
  { id: 'necklace', family: 'chain', grams: 4.5, lo: 1, hi: 100 },
  { id: 'tooth', family: 'tooth', grams: 2, lo: 1, hi: 32 },
  { id: 'smartphone', family: 'tech', grams: 0.034, lo: 1, hi: 300 },
  { id: 'medal', family: 'medal', grams: 6, lo: 1, hi: 200 },
  { id: 'doubloon', family: 'coin', grams: 6.2, lo: 1, hi: 500 },
  { id: 'coin', family: 'coin', grams: GRAMS_PER_TROY_OUNCE, lo: 1, hi: 300 },
  { id: 'watch', family: 'watch', grams: 100, lo: 1, hi: 50 },
  { id: 'bar', family: 'bar', grams: 1000, lo: 0.25, hi: 400 },
  { id: 'oscar', family: 'trophy', grams: 3850, lo: 1, hi: 100, times: true },
  { id: 'world_cup', family: 'trophy', grams: 6175, lo: 1, hi: 100, times: true },
  { id: 'mask', family: 'relic', grams: 10230, lo: 1, hi: Infinity, times: true }
]

// MIN_OBSERVATIONS is the count below which atoms are added.
const MIN_OBSERVATIONS = 3

export type Observation =
  // count is the holding counted in the entry's object. Below one it reads
  // as a percentage of the object.
  | { id: CatalogObservationID, family: ObservationFamily, count: number }
  | { id: 'thread', family: 'wire', meters: number }
  | { id: 'atoms', family: 'atoms', count: number }
  // leaf leads the observations in the solid view.
  | { id: 'leaf', family: 'leaf', leaf: LeafView }

// observations lists what the holding amounts to, in catalog order, followed
// by the gold thread, then atoms when fewer than three others apply. In the
// solid view the leaf comparison leads and the entries of the solid kind's
// family drop out, since the headline already counts them.
export function observations (grams: number, mode: GoldViewMode = defaultMode(grams), solidKindPick?: number | null, leafRefPick?: number | null): Observation[] {
  const out: Observation[] = []
  for (const e of observationCatalog) {
    const count = grams / e.grams
    if (count + COMPARE_EPSILON < e.lo || count - COMPARE_EPSILON > e.hi) continue
    out.push({ id: e.id, family: e.family, count })
  }
  out.push({ id: 'thread', family: 'wire', meters: grams / THREAD_GRAMS_PER_KM * 1000 })
  if (out.length < MIN_OBSERVATIONS) out.push({ id: 'atoms', family: 'atoms', count: grams * ATOMS_PER_GRAM })
  if (mode === 'leaf') return out
  const kind = solidView(grams, solidKindPick).kind
  const solidOut: Observation[] = [{ id: 'leaf', family: 'leaf', leaf: leafView(grams, leafRefPick) }]
  for (const o of out) if (o.family !== kind.family) solidOut.push(o)
  return solidOut
}

// ObservationLine is an observation as shown: the number, its label and the
// footnote stating the assumption. num is empty when the label reads alone,
// as a times entry does at a count of one ("The weight of an Oscar
// statuette").
export interface ObservationLine {
  num: string
  label: string
  note: string
}

export function observationLine (o: Observation, measure: Measure, locales?: Locales): ObservationLine {
  switch (o.id) {
    case 'thread':
      return { num: formatLength(o.meters, locales), label: t('gold_obs_thread'), note: t('gold_obs_thread_note') }
    case 'atoms':
      return { num: formatApprox(o.count, 3, locales).text, label: t('gold_obs_atoms'), note: t('gold_obs_atoms_note') }
    case 'leaf':
      return { num: formatArea(o.leaf.areaM2, measure, locales), label: t('gold_obs_leaf'), note: leafCaption(o.leaf, locales) }
  }
  const note = t(`gold_obs_${o.id}_note`)
  if (o.count + COMPARE_EPSILON < 1) {
    // Less than one object never reads as 100% of it.
    return { num: formatPercent(Math.min(99, Math.round(o.count * 100)), locales), label: t(`gold_obs_${o.id}_of`), note }
  }
  const n = formatCount(o.count, locales)
  // The decision is on the value shown, not the plural category: 'one'
  // covers 1.5 in Portuguese and 21 in Russian.
  const entry = observationCatalog.find(e => e.id === o.id)
  if (entry?.times && n.value === 1 && n.decimals === 0) return { num: '', label: t(`gold_obs_${o.id}_single`), note }
  return { num: n.text, label: tplural(`gold_obs_${o.id}`, n.value, {}, n.decimals), note }
}

export const OBSERVATIONS_PER_PAGE = 3

// observationPages splits the list into pages of three in order, taking the
// first entry of each family not yet on the page, then filling a short page
// from what is left.
export function observationPages<T extends { family: string }> (list: T[]): T[][] {
  const rest = list.slice()
  const pages: T[][] = []
  while (rest.length) {
    const page: T[] = []
    const families = new Set<string>()
    for (let i = 0; i < rest.length && page.length < OBSERVATIONS_PER_PAGE;) {
      if (families.has(rest[i].family)) {
        i++
        continue
      }
      families.add(rest[i].family)
      page.push(rest.splice(i, 1)[0])
    }
    while (page.length < OBSERVATIONS_PER_PAGE && rest.length) page.push(rest.shift() as T)
    pages.push(page)
  }
  return pages
}

// observationSetKey identifies the eligible set. The page shown changes when
// the key changes, and not when a balance update leaves it the same.
export function observationSetKey (list: { id: string }[]): string {
  return list.map(o => o.id).join(',')
}
