import { beforeAll, describe, expect, it } from 'vitest'
import { balanceWarningText, balanceWarningTransparentStale, balanceWarningTransparentUnrecorded } from './balancewarning'
import { englishStrings, loadTestLocale } from './testUtils'

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

describe('balanceWarningText', () => {
  it('keys the text on the code and names the asset', () => {
    const stale = balanceWarningText({ code: balanceWarningTransparentStale, detail: '' }, 'ZEC')
    const unrecorded = balanceWarningText({ code: balanceWarningTransparentUnrecorded, detail: '' }, 'ZEC')
    expect(stale).toContain('ZEC balance may be out of date')
    expect(unrecorded).toContain('missing from your balance')
    expect(stale).not.toBe(unrecorded)
  })

  it('gives a generic sentence for a code it does not know', () => {
    expect(balanceWarningText({ code: 'somethingNew', detail: 'x' }, 'ZEC')).toBe('Your ZEC balance may be missing some funds.')
  })
})
