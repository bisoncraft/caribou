import State from './state'
import { postJSON } from './http'
import { PageElement } from './registry'

let translations: Record<string, string> = {}

// pluralLocale is the locale whose plural rules tplural applies.
let pluralLocale = 'en-US'

// translate
export default function t (slug: string): string {
  const s = translations[slug]
  if (!s && recordMissingTranslations && missingTranslations.indexOf(slug) === -1) {
    console.log(`missing translation: '${slug}'\n`)
    missingTranslations.push(slug)
  }
  return s || slug
}

export function tvar (slug: string, args: Record<string, string>): string {
  return stringTemplateParser(t(slug), args)
}

export function tdom (slug: string, args: Record<string, string>): PageElement {
  return textToDOM(tvar(slug, args))
}

// TPart is a piece of a sentence translated by tparts: plain text, or the
// text of a link, named by its tag.
export interface TPart {
  text: string
  tag?: string
}

// tparts translates a sentence whose links are marked inline, as in
// "Read the <terms>terms</terms> first", and returns its pieces in order.
// The marks stay in the string, so a translation moves the links with the
// words around them and the sentence is translated whole. A mark that isn't
// closed is left as text.
export function tparts (slug: string): TPart[] {
  const s = t(slug)
  const parts: TPart[] = []
  const re = /<([a-z]+)>(.*?)<\/\1>/g
  let last = 0
  for (let m = re.exec(s); m !== null; m = re.exec(s)) {
    if (m.index > last) parts.push({ text: s.slice(last, m.index) })
    parts.push({ text: m[2], tag: m[1] })
    last = m.index + m[0].length
  }
  if (last < s.length) parts.push({ text: s.slice(last) })
  return parts
}

/*
 * tplural translates a string whose wording depends on a count. The slug is
 * suffixed with the count's plural category in the active locale (_zero,
 * _one, _two, _few, _many or _other) and falls back to the _other form when
 * the locale's form is not translated. n is the count as displayed and
 * fractionDigits the number of decimals it is displayed with, since plural
 * rules can differ between "1" and "1.0".
 */
export function tplural (slug: string, n: number, args: Record<string, string> = {}, fractionDigits = 0): string {
  const key = `${slug}_${pluralCategory(n, fractionDigits)}`
  // The probe reads the map directly: t() returns the slug on a miss and
  // records it as missing, which is wrong for a form that falls back.
  const found = Object.prototype.hasOwnProperty.call(translations, key)
  return stringTemplateParser(t(found ? key : `${slug}_other`), args)
}

const pluralRulesCache: Record<string, Intl.PluralRules> = {}

/* pluralCategory is the plural category of n in the active locale. */
export function pluralCategory (n: number, fractionDigits = 0): string {
  const k = `${pluralLocale}-${fractionDigits}`
  let rules = pluralRulesCache[k]
  if (!rules) {
    rules = new Intl.PluralRules(pluralLocale, { minimumFractionDigits: fractionDigits, maximumFractionDigits: fractionDigits })
    pluralRulesCache[k] = rules
  }
  return rules.select(n)
}

function setPluralLocale (lang: string) {
  try {
    pluralLocale = Intl.PluralRules.supportedLocalesOf(lang)[0] ?? 'en-US'
  } catch {
    pluralLocale = 'en-US'
  }
}

export async function loadLocale (lang: string, commitHash: string, skipCache: boolean) {
  setPluralLocale(lang)
  if (!skipCache) {
    const specs = State.fetchLocal(State.localeSpecsKey)
    if (specs && specs.lang === lang && specs.commitHash === commitHash) {
      translations = State.fetchLocal(State.localeKey)
      return
    }
  }

  translations = await postJSON('/api/locale', lang)
  State.storeLocal(State.localeSpecsKey, { lang, commitHash })
  State.storeLocal(State.localeKey, translations)
}

window.clearLocale = () => {
  State.removeLocal(State.localeSpecsKey)
  State.removeLocal(State.localeKey)
}

/* prep will format the message to the current locale. */
export function prep (k: string, args?: Record<string, string>) {
  const text = translations[k]
  if (!text) return ''
  return stringTemplateParser(text, args || {})
}

/*
 * stringTemplateParser is a template string matcher, where expression is any
 * text. It switches what is inside double brackets (e.g. 'buy {{ asset }}')
 * for the value described into args. args is an object with keys
 * equal to the placeholder keys. (e.g. {"asset": "dcr"}).
 * So that will be switched for: 'asset dcr'.
 */
function stringTemplateParser (expression: string, args: Record<string, string>) {
  // templateMatcher matches any text which:
  // is some {{ text }} between two brackets, and a space between them.
  // It is global, therefore it will change all occurrences found.
  // text can be anything, but brackets '{}' and space '\s'
  const templateMatcher = /{{\s?([^{}\s]*)\s?}}/g
  return expression.replace(templateMatcher, (_, value) => args[value])
}

const domParser = new DOMParser()

function textToDOM (s: string) {
  const doc = domParser.parseFromString(s, 'text/html')
  return doc.body
}

const missingTranslations: string[] = []
let recordMissingTranslations: boolean = State.fetchLocal(State.recordMissingTranslationsLK) || false

window.recordMissingTranslations = (enable?: boolean) => {
  enable = enable === undefined ? true : enable
  recordMissingTranslations = enable
  State.storeLocal(State.recordMissingTranslationsLK, enable)
}
window.dumpMissingTranslations = () => {
  const formattedData = JSON.stringify(missingTranslations, null, 2)
  const blob = new Blob([formattedData], { type: 'application/json' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = 'missing-translations.json'
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  URL.revokeObjectURL(url)
}
