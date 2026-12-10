// State is a set of static methods for working with the user state. It has
// utilities for setting and retrieving cookies and storing user configuration
// to localStorage.
export default class State {
  // Cookie keys.
  static darkModeLK = 'darkMode'
  // Local storage keys.
  static loggersLK = 'loggers'
  static recordersLK = 'recorders'
  static themeLK = 'theme'
  static sidebarCollapsedLK = 'sidebarCollapsed'
  // The gold view's chosen weight unit, and the highest gold leaf rung the
  // holding has reached, which marks a newly crossed rung once.
  static goldUnitLK = 'goldUnit'
  static goldRungLK = 'goldRung'
  static localeSpecsKey = 'localeSpecsLK'
  static localeKey = 'localeLK'
  static recordMissingTranslationsLK = 'recordMissingTranslationsLK'

  static setCookie (cname: string, cvalue: string) {
    const d = new Date()
    // Set cookie to expire in ten years.
    d.setTime(d.getTime() + (86400 * 365 * 10 * 1000))
    const expires = 'expires=' + d.toUTCString()
    document.cookie = cname + '=' + cvalue + ';' + expires + ';path=/'
  }

  /*
   * getCookie returns the value at the specified cookie name, otherwise null.
   */
  static getCookie (cname: string) {
    for (const cstr of document.cookie.split(';')) {
      const [k, v] = cstr.split('=')
      if (k.trim() === cname) return v
    }
    return null
  }

  /*
   * removeCookie tells the browser to stop using cookie. It's not enough to simply
   * erase cookie value because browser will still send it to the server (with empty
   * value), and that's not what server expects.
   */
  static removeCookie (cKey: string) {
    document.cookie = `${cKey}=;expires=Thu, 01 Jan 1970 00:00:01 GMT;`
  }

  /*
   * isDark returns true if the dark-mode cookie is currently set to '1' = true.
   */
  static isDark (): boolean {
    return State.fetchLocal(State.darkModeLK) === '1'
  }

  /* storeLocal puts the key-value pair into Window.localStorage. */
  static storeLocal (k: string, v: any) {
    window.localStorage.setItem(k, JSON.stringify(v))
  }

  /*
  * fetchLocal the value associated with the key in Window.localStorage, or
  * null if the no value exists for the key.
  */
  static fetchLocal (k: string) {
    const v = window.localStorage.getItem(k)
    if (v !== null) {
      return JSON.parse(v)
    }
    return null
  }

  /* removeLocal removes the key-value pair from Window.localStorage. */
  static removeLocal (k: string) {
    window.localStorage.removeItem(k)
  }
}
