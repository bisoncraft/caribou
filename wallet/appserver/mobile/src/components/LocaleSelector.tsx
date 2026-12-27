import { useState } from 'react'
import t from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { Icon } from './ui'

// Each language is named in its own language, so a user who picked the wrong
// one can still find theirs. These mirror the desktop LocaleSelector.
export const autonyms: Record<string, string> = {
  'en-US': 'English',
  'pt-BR': 'Português',
  'zh-CN': '中文',
  'pl-PL': 'Polski',
  'de-DE': 'Deutsch',
  'ar': 'العربية'
}

export const languageName = (code: string) => autonyms[code] ?? code

// useLocale returns the installed language, the server's languages sorted by
// display name, a setter that switches the app language, whether a switch is
// running, during which the selector is disabled, and whether the last switch
// failed. app.changeLocale re-renders the app when a switch starts and ends,
// so the selection always reads the installed language.
export function useLocale (): [string, string[], (lang: string) => Promise<void>, boolean, boolean] {
  const [failed, setFailed] = useState(false)
  // The server builds the list from a map, so its order differs per launch.
  const sorted = [...(app.langs ?? [])].sort((a, b) => languageName(a).localeCompare(languageName(b)))
  const change = async (newLang: string) => {
    setFailed(false)
    try {
      await app.changeLocale(newLang)
    } catch (e) {
      console.error(`switching to ${newLang} failed:`, e)
      setFailed(true)
    }
  }
  return [app.lang, sorted, change, app.switching, failed]
}

// LocaleSelector is the language pill shown on first-run screens: the current
// language's name over an invisible native select, so the platform's own
// picker opens on tap. It renders nothing until the app state has loaded the
// language list. A failed switch shows a short error beside the pill until the
// next switch starts.
export default function LocaleSelector () {
  const [lang, langs, change, switching, failed] = useLocale()
  if (langs.length === 0) return null
  return (
    <>
      {failed && <span className='lang-err' role='alert'>{t('Could not change the language.')}</span>}
      <label className={switching ? 'lang-pill disabled' : 'lang-pill'}>
        {languageName(lang)}
        <Icon name='chevron-left' className='lang-pill-chev' />
        <select value={lang} aria-label={t('Language')} disabled={switching} onChange={e => change(e.target.value)}>
          {langs.map(l => <option key={l} value={l}>{languageName(l)}</option>)}
        </select>
      </label>
    </>
  )
}
