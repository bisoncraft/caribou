import State from './state'
import { PageElement } from './registry'

// translations has no prototype, so a key such as 'constructor' is looked up
// in the dictionary alone and never resolves to an inherited member.
let translations: Record<string, string> = Object.create(null)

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

/*
 * loadLocale fetches the UI dictionary for lang and returns it without
 * installing it. It rejects unless the server answers HTTP 200 with a JSON
 * object holding at least one member and only string values. The server's
 * error body ({"ok": false, "msg": ...}) fails that check because ok is a
 * boolean. The request goes through window.fetch rather than requestJSON,
 * which would add an ok member to the answer.
 */
export async function loadLocale (lang: string): Promise<Record<string, string>> {
  const resp = await window.fetch('/api/locale', {
    method: 'POST',
    headers: new window.Headers({ 'content-type': 'application/json' }),
    body: JSON.stringify(lang)
  })
  if (resp.status !== 200) throw new Error(`locale request failed: HTTP ${resp.status}`)
  const dict = await resp.json()
  if (dict === null || typeof dict !== 'object' || Array.isArray(dict)) throw new Error('locale answer is not an object')
  const entries = Object.entries(dict)
  if (entries.length === 0) throw new Error('locale answer is empty')
  for (const [k, v] of entries) {
    if (typeof v !== 'string') throw new Error(`locale answer has a non-string value for ${JSON.stringify(k)}`)
  }
  return dict
}

/*
 * installLocale makes dict the dictionary t() reads and lang the locale whose
 * plural rules tplural applies. The two change together, and only here, so a
 * failed or abandoned load leaves both as they were.
 */
export function installLocale (lang: string, dict: Record<string, string>) {
  translations = Object.assign(Object.create(null), dict)
  setPluralLocale(lang)
}

/* resetLocale clears the installed dictionary, for tests. */
export function resetLocale () {
  translations = Object.create(null)
  pluralLocale = 'en-US'
}

// Earlier builds kept the dictionary in localStorage under these keys, keyed
// by a commit hash that release builds do not have, so a stored dictionary
// could outlive an upgrade. The dictionary now lives in memory only; the
// stored copies are removed.
for (const k of ['localeLK', 'localeSpecsLK']) {
  try {
    window.localStorage.removeItem(k)
  } catch { /* storage unavailable: nothing to remove */ }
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
let recordMissingTranslations = false
try {
  recordMissingTranslations = State.fetchLocal(State.recordMissingTranslationsLK) || false
} catch { /* storage unavailable or the flag unreadable: not recording */ }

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
