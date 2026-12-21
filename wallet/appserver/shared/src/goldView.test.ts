import { beforeAll, describe, expect, it } from 'vitest'
import { goldEnglishStrings, loadTestLocale } from './testUtils'
import { SOLID_SWITCH_GRAMS } from './gold'
import { holdingArt } from './goldView'

beforeAll(async () => {
  await loadTestLocale(goldEnglishStrings())
})

describe('holdingArt', () => {
  it('names the comparison it draws', () => {
    const leaf = holdingArt(7.56, null)
    expect(leaf.form).toBe('Beaten into gold leaf')
    expect(leaf.scene.mode).toBe('leaf')
    const solid = holdingArt(SOLID_SWITCH_GRAMS * 3, null)
    expect(solid.form).toBe('In solid gold')
    expect(solid.scene.mode).toBe('solid')
  })
})
