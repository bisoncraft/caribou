import { describe, expect, it } from 'vitest'
import { MinAppPasswordLength, passwordTooShort } from './password'

describe('passwordTooShort', () => {
  it('matches the server minimum of eight characters', () => {
    expect(MinAppPasswordLength).toBe(8)
    expect(passwordTooShort('1234567')).toBe(true)
    expect(passwordTooShort('12345678')).toBe(false)
  })

  it('counts characters, not UTF-16 units', () => {
    // Seven characters outside the BMP are 14 UTF-16 units but still too short.
    const astral = '😀'.repeat(7)
    expect(astral.length).toBe(14)
    expect(passwordTooShort(astral)).toBe(true)
    expect(passwordTooShort('😀'.repeat(8))).toBe(false)
    // Two-byte UTF-8 characters count once each, as the server counts them.
    expect(passwordTooShort('é'.repeat(7))).toBe(true)
  })
})
