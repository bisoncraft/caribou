import { observationCatalog, rungs, solidKinds, weightUnits } from './gold'

// GoldFamily is a gold_ key built from a template literal in gold.ts: the
// helper it is passed to, the template exactly as written (backticks
// included), and every dictionary key the call can reach, in each plural form
// English uses. The coverage test (intlCoverage.test.ts) accepts a template
// key only when its helper and text match a family here, and counts the
// family's keys as requested.
export interface GoldFamily {
  fn: 't' | 'tvar' | 'tplural'
  pattern: string
  keys: string[]
}

const forms = (base: string, ...fs: string[]) => fs.map(f => `${base}_${f}`)

export function goldFamilies (): GoldFamily[] {
  const unitIDs = weightUnits.map(u => u.id)
  const rungIDs = rungs.map(r => r.id)
  const kindIDs = solidKinds.map(k => k.id)
  const family = (fn: GoldFamily['fn'], pattern: string, keys: string[]): GoldFamily => ({ fn, pattern, keys })
  // Each pattern is a template literal's source text, held as a plain string.
  /* eslint-disable no-template-curly-in-string */
  return [
    // Acres take a plural form and are a literal tplural call.
    family('tvar', '`gold_area_${unit}`', ['cm2', 'm2', 'km2', 'in2', 'ft2'].map(u => `gold_area_${u}`)),
    family('tvar', '`gold_length_${unit}`', ['cm', 'm', 'km'].map(u => `gold_length_${u}`)),
    family('tplural', '`gold_unit_${unit.id}`', unitIDs.flatMap(id => forms(`gold_unit_${id}`, 'one', 'other'))),
    family('t', '`gold_unit_${unit.id}_symbol`', unitIDs.map(id => `gold_unit_${id}_symbol`)),
    family('t', '`gold_unit_${unit.id}_remark`', unitIDs.map(id => `gold_unit_${id}_remark`)),
    family('t', '`gold_rung_${rungs[i].id}_short`', rungIDs.map(id => `gold_rung_${id}_short`)),
    family('t', '`gold_rung_${rungs[i].id}_name`', rungIDs.map(id => `gold_rung_${id}_name`)),
    family('t', '`gold_rung_${rungs[i].id}_goal`', rungIDs.map(id => `gold_rung_${id}_goal`)),
    family('t', '`gold_rung_${rungs[i].id}_once`', rungIDs.map(id => `gold_rung_${id}_once`)),
    family('t', '`gold_rung_${id}_once`', rungIDs.map(id => `gold_rung_${id}_once`)),
    // A rung's several-times line is shown from 1.5 times over, where English
    // uses only the other form.
    family('tplural', '`gold_rung_${id}_several`', rungIDs.map(id => `gold_rung_${id}_several_other`)),
    family('t', '`gold_kind_${solidKinds[i].id}_short`', kindIDs.map(id => `gold_kind_${id}_short`)),
    family('t', '`gold_kind_${solidKinds[i].id}_fine`', kindIDs.map(id => `gold_kind_${id}_fine`)),
    family('t', '`gold_kind_${sv.kind.id}_of`', kindIDs.map(id => `gold_kind_${id}_of`)),
    family('tplural', '`gold_kind_${sv.kind.id}_label`', kindIDs.flatMap(id => forms(`gold_kind_${id}_label`, 'one', 'other'))),
    family('tplural', '`gold_kind_${g.kind}_goal`', kindIDs.flatMap(id => forms(`gold_kind_${id}_goal`, 'one', 'other'))),
    family('t', '`gold_solid_${sv.caption.id}`', ['ring_10', 'ring_20', 'coin_12'].map(id => `gold_solid_${id}`)),
    family('t', '`gold_obs_${o.id}_note`', observationCatalog.map(o => `gold_obs_${o.id}_note`)),
    family('t', '`gold_obs_${o.id}_of`', observationCatalog.filter(o => o.lo < 1).map(o => `gold_obs_${o.id}_of`)),
    // A times entry reads its displayed count of exactly 1 from _single, so
    // English reaches no _one form for it.
    family('t', '`gold_obs_${o.id}_single`', observationCatalog.filter(o => o.times).map(o => `gold_obs_${o.id}_single`)),
    family('tplural', '`gold_obs_${o.id}`', observationCatalog.flatMap(o => o.times ? [`gold_obs_${o.id}_other`] : forms(`gold_obs_${o.id}`, 'one', 'other')))
  ]
  /* eslint-enable no-template-curly-in-string */
}

// goldLiteralKeys are the gold_ keys gold.ts and goldTrade.ts pass as
// literals, a tplural key in each form English uses.
const goldLiteralKeys = [
  'gold_weight',
  'gold_area_acre_one', 'gold_area_acre_other',
  'gold_leaf_under', 'gold_leaf_once', 'gold_leaf_then_some', 'gold_leaf_tally', 'gold_leaf_fine',
  'gold_goal_rings_10',
  'gold_solid_first', 'gold_solid_leftover', 'gold_solid_exact',
  'gold_obs_thread', 'gold_obs_thread_note', 'gold_obs_atoms', 'gold_obs_atoms_note', 'gold_obs_leaf',
  'gold_trade_under_minute', 'gold_trade_minutes_one', 'gold_trade_minutes_other', 'gold_trade_hours_one', 'gold_trade_hours_other'
]

// emittableSlugs lists every gold_ key gold.ts and goldTrade.ts can pass to
// t, tvar or tplural, in each plural form English uses, each once.
export function emittableSlugs (): string[] {
  return Array.from(new Set([...goldLiteralKeys, ...goldFamilies().flatMap(f => f.keys)]))
}
