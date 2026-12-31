import State from './state'

// translations has no prototype, so a key such as 'constructor' is looked up
// in the dictionary alone and never resolves to an inherited member.
let translations: Record<string, string> = Object.create(null)

/*
 * t translates slug. A dictionary value of "" means the text is the key
 * itself, as for every English sentence key, so the key is returned for an
 * empty value as for an absent one. Only an absent key is recorded as
 * missing.
 */
export default function t (slug: string): string {
  const present = Object.prototype.hasOwnProperty.call(translations, slug)
  if (!present && recordMissingTranslations && missingTranslations.indexOf(slug) === -1) {
    console.log(`missing translation: '${slug}'\n`)
    missingTranslations.push(slug)
  }
  return translations[slug] || slug
}

export function tvar (slug: string, args: Record<string, string>): string {
  return stringTemplateParser(t(slug), args)
}

// LinkPart is a piece of a translated sentence split by linkParts: plain
// text, or the text of a link, named by its tag.
export interface LinkPart {
  text: string
  tag?: string
}

// linkParts splits translated text whose links are marked inline, as in
// "Read the <terms>terms</terms> first", into its pieces in order. The marks
// stay in the dictionary entry, so a translation moves the links with the
// words around them and the sentence is translated whole. A mark that isn't
// closed is left as text. It takes the text t() returned, so the key stays a
// literal at the call site.
export function linkParts (s: string): LinkPart[] {
  const parts: LinkPart[] = []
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
 * tplural translates a string whose wording depends on a count: slug_one or
 * slug_other, chosen by English plural rules in every language. The server
 * sends a language only the keys English has, English has only _one and
 * _other forms, and no language file holds another plural form, so the
 * active language's own rules could only pick an English form by the wrong
 * rule or name a form that cannot exist: Chinese has a single category, so a
 * one-minute gold trade would read "about 1 minutes". A slug with no _one
 * form falls back to _other. n is the count as displayed and fractionDigits
 * the number of decimals it is displayed with, since "1.0" takes _other.
 */
export function tplural (slug: string, n: number, args: Record<string, string> = {}, fractionDigits = 0): string {
  const key = `${slug}_${pluralCategory(n, fractionDigits)}`
  // The probe reads the map directly: t() returns the slug on a miss and
  // records it as missing, which is wrong for a form that falls back.
  const found = Object.prototype.hasOwnProperty.call(translations, key)
  return stringTemplateParser(t(found ? key : `${slug}_other`), args)
}

const pluralRulesCache: Record<number, Intl.PluralRules> = {}

/* pluralCategory is the English plural category of n, "one" or "other". */
function pluralCategory (n: number, fractionDigits: number): string {
  let rules = pluralRulesCache[fractionDigits]
  if (!rules) {
    rules = new Intl.PluralRules('en-US', { minimumFractionDigits: fractionDigits, maximumFractionDigits: fractionDigits })
    pluralRulesCache[fractionDigits] = rules
  }
  return rules.select(n)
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
 * installLocale makes dict the dictionary t() reads. It changes only here, so
 * a failed or abandoned load leaves the installed dictionary as it was.
 */
export function installLocale (dict: Record<string, string>) {
  translations = Object.assign(Object.create(null), dict)
}

/* resetLocale clears the installed dictionary, for tests. */
export function resetLocale () {
  translations = Object.create(null)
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
