import type { ClipboardEvent } from 'react'

// Amount text: reading what is typed into an amount field and writing what a
// fill puts there, in the locale's form. This is the first part of the
// module planned for every amount field; only the lending fields use it so
// far. Grouping characters aren't accepted yet.

// numberLocales is the one locale list for numbers, displayed and typed:
// the browser's languages without "c", or en-US where there is no browser.
// Tests replace its entries to stand in for another locale.
export const numberLocales: string[] = typeof navigator === 'undefined'
  ? ['en-US']
  : navigator.languages.filter((locale: string) => locale !== 'c')

export interface AmountFormat {
  // decimal is the locale's decimal character as written with the digits
  // a field accepts, 0 to 9. For a locale with digits of its own, such as
  // ar-EG or fa-IR, that is a point, not U+066B. Reading the locale's own
  // digits is left to the plan for every amount field.
  decimal: string
}

const formats = new Map<string, AmountFormat>()

// amountFormat is how the locale writes an amount with Latin digits, from
// Intl, cached by the locale Intl resolves the list to.
export function amountFormat (locales: string[] = numberLocales): AmountFormat {
  const nf = new Intl.NumberFormat(locales.length ? locales : undefined, { numberingSystem: 'latn' })
  const key = nf.resolvedOptions().locale
  let f = formats.get(key)
  if (!f) {
    const decimal = nf.formatToParts(1.5).find(p => p.type === 'decimal')?.value ?? '.'
    f = { decimal }
    formats.set(key, f)
  }
  return f
}

// An amount field takes every edit as it is, letters included: a refused
// edit would leave the amount before it in place, still valid. pointText
// decides whether the text is an amount.

// pastedAmount is the field's text after a paste of text over the
// selection from start to end, when the text holds a line break, or null
// to let the field paste it. A one-line field drops line breaks, joining
// "12" and "50" into 1250; each run of them becomes a space instead, which
// trims away at the end and makes the text invalid inside.
export function pastedAmount (value: string, start: number, end: number, text: string): string | null {
  if (!/[\r\n]/.test(text)) return null
  return value.slice(0, start) + text.replace(/[\r\n]+/g, ' ') + value.slice(end)
}

// onAmountPaste is an amount field's paste handler, setting the field's
// text through set.
export function onAmountPaste (set: (text: string) => void) {
  return (e: ClipboardEvent<HTMLInputElement>) => {
    const el = e.currentTarget
    const next = pastedAmount(el.value, el.selectionStart ?? el.value.length, el.selectionEnd ?? el.value.length, e.clipboardData.getData('text'))
    if (next === null) return
    e.preventDefault()
    set(next)
  }
}

// pointText is the typed text with a point for its decimal character, or
// null when it isn't digits with at most one decimal character, the
// locale's. Surrounding spaces are ignored. Text without a digit is null.
export function pointText (text: string, locales: string[] = numberLocales): string | null {
  const { decimal } = amountFormat(locales)
  const s = text.trim()
  const i = s.indexOf(decimal)
  const whole = i < 0 ? s : s.slice(0, i)
  const frac = i < 0 ? '' : s.slice(i + decimal.length)
  if (!/^\d*$/.test(whole) || !/^\d*$/.test(frac) || whole + frac === '') return null
  return i < 0 ? whole : `${whole}.${frac}`
}

// parseAmount is the value of the typed text, 0 for empty text, or null
// when the text isn't an amount. It is for showing and comparing: base
// units are read exactly from pointText.
export function parseAmount (text: string, locales: string[] = numberLocales): number | null {
  if (text.trim() === '') return 0
  const p = pointText(text, locales)
  return p === null ? null : Number(p)
}

// amountText writes plain digits with an optional point, as the exact
// helpers make them, in the locale's form, for a field.
export function amountText (plain: string, locales: string[] = numberLocales): string {
  return plain.replace('.', amountFormat(locales).decimal)
}

// amountExample is an amount written in the locale's form, for a line
// that says how to write one.
export function amountExample (locales: string[] = numberLocales): string {
  return amountText('1250.50', locales)
}
