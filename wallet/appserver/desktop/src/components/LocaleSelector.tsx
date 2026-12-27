import { useState } from 'react'
import app from '@caribou/shared/application'
import t from '@caribou/shared/intl'

// LocaleSelector shows the installed language and switches it, offering the
// languages the server has a dictionary for. It is disabled while a switch
// runs; app.changeLocale re-renders the app when the switch starts and ends,
// so the selection always reads the installed language. A failed switch shows
// a short error under the menu until the next switch starts.
export default function LocaleSelector () {
  const disabled = app.switching
  const [failed, setFailed] = useState(false)
  // The server's list is sorted by tag; the menu is sorted by name.
  const langs = [...(app.langs ?? [])].sort((a, b) => languageName(a).localeCompare(languageName(b)))

  const changeLanguage = async (newLang: string) => {
    setFailed(false)
    try {
      await app.changeLocale(newLang)
    } catch (e) {
      console.error(`switching to ${newLang} failed:`, e)
      setFailed(true)
    }
  }

  return (
    <>
    <div className="form-input-bg flex-center form-input-bg p-2 pointer hoverbg"
      onClick={(e) => {
        const select = e.currentTarget.querySelector('select')
        if (disabled || e.target === select) return
        select.showPicker()
      }}>
      <select className="pointer" onChange={(e) => changeLanguage(e.target.value)} value={app.lang} disabled={disabled}>
        {langs.map((key) => (
          <option key={key} value={key}>
            {localeData[key] ? `${localeData[key].flag} ${localeData[key].name}` : key}
          </option>
        ))}
      </select>
      <span className="ico-arrowdown fs8" />
    </div>
    {failed && <div className="errcolor fs12 pt-1" role="alert">{t('Could not change the language.')}</div>}
    </>
  )
}

interface LangData {
  name: string
  flag: string
}

// localeData names each language in its own language, with a flag. A tag the
// table lacks is shown as the tag.
export const localeData: Record<string, LangData> = {
  'en-US': {
    name: 'English',
    flag: '🇺🇸' // Not 🇬🇧. MURICA!
  },
  'pt-BR': {
    name: 'Português',
    flag: '🇧🇷'
  },
  'zh-CN': {
    name: '中文',
    flag: '🇨🇳'
  },
  'pl-PL': {
    name: 'Polski',
    flag: '🇵🇱'
  },
  'de-DE': {
    name: 'Deutsch',
    flag: '🇩🇪'
  },
  'ar': {
    name: 'العربية',
    flag: '🇪🇬' // Egypt I guess
  }
}

const languageName = (tag: string) => localeData[tag]?.name ?? tag
