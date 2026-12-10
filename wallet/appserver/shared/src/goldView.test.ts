import { beforeAll, describe, expect, it, vi } from 'vitest'
import { goldEnglishStrings } from './testUtils'
import { loadLocale } from './intl'
import { SOLID_SWITCH_GRAMS } from './gold'
import { holdingArt } from './goldView'

vi.mock('./http', () => ({
  postJSON: vi.fn(async () => goldEnglishStrings())
}))

beforeAll(async () => {
  await loadLocale('en-US', 'gold-view-test', true)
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
