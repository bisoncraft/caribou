import app from '@caribou/shared/application'

// LocaleSelector shows the installed language and switches it. It is disabled
// while a switch runs; app.changeLocale re-renders the app when the switch
// starts and ends, so the selection always reads the installed language.
export default function LocaleSelector () {
  const disabled = app.switching

  const changeLanguage = async (newLang: string) => {
    try {
      await app.changeLocale(newLang)
    } catch (e) {
      console.error(`switching to ${newLang} failed:`, e)
    }
  }

  return (
    <div className="form-input-bg flex-center form-input-bg p-2 pointer hoverbg"
      onClick={(e) => {
        const select = e.currentTarget.querySelector('select')
        if (disabled || e.target === select) return
        select.showPicker()
      }}>
      <select className="pointer" onChange={(e) => changeLanguage(e.target.value)} value={app.lang} disabled={disabled}>
        {Object.keys(localeData).map((key) => (
          <option key={key} value={key}>
            {localeData[key].flag} {localeData[key].name}
          </option>
        ))}
      </select>
      <span className="ico-arrowdown fs8" />
    </div>

  )
}

interface LangData {
  name: string
  flag: string
}

const localeData: Record<string, LangData> = {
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
