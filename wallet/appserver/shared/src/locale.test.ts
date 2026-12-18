import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { getJSON, postJSON } from './http'
import app, { bootDeadlineMS } from './application'
import t, { pluralCategory, resetLocale } from './intl'
import ws from './ws'
import type { User } from './registry'
import { loadTestLocale, makeUser, resetApp } from './testUtils'

vi.mock('./http', () => ({ getJSON: vi.fn(), postJSON: vi.fn() }))

// deferred is a promise settled from outside, to order answers in a test.
function deferred<T> () {
  let settle!: (v: T) => void
  let fail!: (e: any) => void
  const promise = new Promise<T>((resolve, reject) => { settle = resolve; fail = reject })
  return { promise, resolve: settle, reject: fail }
}

// Every value differs from its key, so an installed dictionary can be told
// from a miss, which returns the key.
const dicts: Record<string, Record<string, string>> = {
  'en-US': { Send: 'Send (en)' },
  'de-DE': { Send: 'Senden' },
  'pl-PL': { Send: 'Wyślij' }
}

const langs = ['de-DE', 'en-US', 'pl-PL']

function userState (lang: string, extra: Record<string, any> = {}) {
  return { ok: true, user: null as User | null, inited: true, termsAccepted: true, lang, langs, ...extra }
}

// localeAnswers holds a pending answer per /api/locale request when set;
// otherwise each request is answered at once from dicts.
let localeAnswers: Record<string, ReturnType<typeof deferred<Response>>[]> | null = null
let localeRequests: string[] = []

function respond (dict: any, status = 200) {
  return new Response(JSON.stringify(dict), { status, headers: { 'Content-Type': 'application/json' } })
}

const realFetch = window.fetch

beforeEach(async () => {
  resetApp()
  resetLocale()
  app.lang = undefined as any
  app.langs = undefined as any
  app.authed = false
  app.switching = false
  app.reRender = () => { }
  vi.spyOn(ws, 'connect').mockImplementation(() => { })
  vi.spyOn(ws, 'disconnect').mockImplementation(() => { })
  localeAnswers = null
  localeRequests = []
  window.fetch = vi.fn(async (_addr: any, init: any) => {
    const lang = JSON.parse(init.body)
    localeRequests.push(lang)
    if (localeAnswers) {
      const d = deferred<Response>()
      ;(localeAnswers[lang] ||= []).push(d)
      return d.promise
    }
    return dicts[lang] ? respond(dicts[lang]) : respond({ ok: false, msg: 'no locale' })
  }) as any
  vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/buildinfo' ? { ok: true, revision: 'abcdef0123' } : userState('en-US'))
  vi.mocked(postJSON).mockResolvedValue({ ok: true })
})

afterEach(() => {
  window.fetch = realFetch
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.mocked(getJSON).mockReset()
  vi.mocked(postJSON).mockReset()
})

// installed boots the app into lang so a test starts from an installed
// dictionary.
async function installed (lang: string) {
  await loadTestLocale(dicts[lang], lang)
  app.lang = lang
  app.langs = langs
}

describe('boot', () => {
  it('applies the app state and installs its language together', async () => {
    vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/buildinfo'
      ? { ok: true, revision: 'abcdef0123' }
      : userState('de-DE', { user: makeUser([]) }))
    const state = await app.boot()
    expect(state.lang).toBe('de-DE')
    expect(app.lang).toBe('de-DE')
    expect(app.user).not.toBeNull()
    expect(app.tickerList).toEqual([])
    expect(t('Send')).toBe('Senden')
  })

  const failures: [string, any][] = [
    ['a failed /api/user', { ok: false, errMsg: 'network error' }],
    ['no language', { ...userState('en-US'), lang: undefined }],
    ['a language the server does not list', userState('fr-FR')],
    ['a language without a dictionary', { ...userState('xx'), langs: ['xx'] }]
  ]
  for (const [name, user] of failures) {
    it(`throws and applies nothing on ${name}`, async () => {
      vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/buildinfo' ? { ok: true, revision: '' } : { ...user, user: makeUser([]) })
      await expect(app.boot()).rejects.toThrow()
      expect(app.user).toBeNull()
      expect(app.lang).toBeUndefined()
      expect(t('Send')).toBe('Send')
    })
  }

  it('does not need build info', async () => {
    vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/buildinfo' ? { ok: false, errMsg: 'HTTP 500' } : userState('en-US'))
    await app.boot()
    await Promise.resolve()
    expect(app.commitHash).toBe('')
    expect(app.lang).toBe('en-US')
  })

  it('does not wait for build info that never comes', async () => {
    vi.mocked(getJSON).mockImplementation((addr: string) => addr === '/api/buildinfo' ? new Promise(() => { }) : Promise.resolve(userState('en-US')))
    await app.boot()
    expect(app.lang).toBe('en-US')
  })

  it('gives up at the deadline and ignores a late answer', async () => {
    vi.useFakeTimers()
    const user = deferred<any>()
    vi.mocked(getJSON).mockImplementation((addr: string) => addr === '/api/buildinfo' ? Promise.resolve({ ok: true, revision: '' }) : user.promise)
    const boot = app.boot()
    const failed = expect(boot).rejects.toThrow(/30 seconds/)
    await vi.advanceTimersByTimeAsync(bootDeadlineMS)
    await failed
    // The late answer's language has its own text and plural rules (5 is
    // 'many' in Polish, 'other' in English); neither may be installed.
    user.resolve(userState('pl-PL', { user: makeUser([]) }))
    await vi.runAllTimersAsync()
    expect(localeRequests).toEqual(['pl-PL'])
    expect(app.user).toBeNull()
    expect(app.lang).toBeUndefined()
    expect(t('Send')).toBe('Send')
    expect(pluralCategory(5)).toBe('other')
  })
})

describe('changeLocale', () => {
  it('switches the server setting and the dictionary, re-rendering at start and end', async () => {
    await installed('en-US')
    const renders: boolean[] = []
    app.reRender = () => { renders.push(app.switching) }
    await app.changeLocale('de-DE')
    expect(postJSON).toHaveBeenCalledWith('/api/setlocale', 'de-DE')
    expect(app.lang).toBe('de-DE')
    expect(t('Send')).toBe('Senden')
    expect(app.switching).toBe(false)
    expect(renders).toEqual([true, false])
  })

  it('ignores a switch requested while one runs', async () => {
    await installed('en-US')
    const setlocale = deferred<any>()
    vi.mocked(postJSON).mockReturnValueOnce(setlocale.promise)
    const first = app.changeLocale('de-DE')
    await app.changeLocale('pl-PL')
    setlocale.resolve({ ok: true })
    await first
    expect(postJSON).toHaveBeenCalledTimes(1)
    expect(app.lang).toBe('de-DE')
  })

  it('keeps the installed language when the server rejects the switch', async () => {
    await installed('en-US')
    vi.mocked(postJSON).mockResolvedValueOnce({ ok: false, msg: 'unsupported' })
    await expect(app.changeLocale('de-DE')).rejects.toThrow('unsupported')
    expect(localeRequests).toEqual([])
    expect(app.lang).toBe('en-US')
    expect(t('Send')).toBe('Send (en)')
    expect(app.switching).toBe(false)
  })

  it('keeps the installed language when the dictionary fails', async () => {
    await installed('en-US')
    await expect(app.changeLocale('xx')).rejects.toThrow()
    expect(app.lang).toBe('en-US')
    expect(app.switching).toBe(false)
  })

  it('gives up at the deadline, re-enabling the selectors', async () => {
    await installed('en-US')
    vi.useFakeTimers()
    vi.mocked(postJSON).mockReturnValueOnce(new Promise(() => { }))
    const sw = app.changeLocale('de-DE')
    const failed = expect(sw).rejects.toThrow(/30 seconds/)
    expect(app.switching).toBe(true)
    await vi.advanceTimersByTimeAsync(bootDeadlineMS)
    await failed
    expect(app.switching).toBe(false)
    expect(app.lang).toBe('en-US')
  })

  it('lets a timed-out switch settle during a later one without effect', async () => {
    await installed('en-US')
    vi.useFakeTimers()
    const oldSet = deferred<any>()
    const newSet = deferred<any>()
    vi.mocked(postJSON).mockReturnValueOnce(oldSet.promise).mockReturnValueOnce(newSet.promise)
    const first = app.changeLocale('pl-PL')
    const failed = expect(first).rejects.toThrow(/30 seconds/)
    await vi.advanceTimersByTimeAsync(bootDeadlineMS)
    await failed

    let renders = 0
    app.reRender = () => { renders++ }
    const second = app.changeLocale('de-DE')
    expect(renders).toBe(1)
    // The abandoned switch's server answer and dictionary arrive now.
    oldSet.resolve({ ok: true })
    await vi.advanceTimersByTimeAsync(0)
    expect(localeRequests).toEqual(['pl-PL'])
    expect(app.switching).toBe(true)
    expect(app.lang).toBe('en-US')
    expect(t('Send')).toBe('Send (en)')
    expect(pluralCategory(5)).toBe('other')
    expect(renders).toBe(1)

    newSet.resolve({ ok: true })
    await second
    expect(app.lang).toBe('de-DE')
    expect(t('Send')).toBe('Senden')
    expect(app.switching).toBe(false)
    expect(renders).toBe(2)
  })
})

describe('fetchAppState and the language', () => {
  // flush lets pending background work run.
  const flush = async () => { for (let i = 0; i < 5; i++) await new Promise(resolve => setTimeout(resolve, 0)) }

  it('loads a changed server language in the background', async () => {
    await installed('en-US')
    let renders = 0
    app.reRender = () => { renders++ }
    vi.mocked(getJSON).mockResolvedValue(userState('de-DE'))
    await app.fetchAppState()
    await flush()
    expect(app.lang).toBe('de-DE')
    expect(t('Send')).toBe('Senden')
    expect(renders).toBe(1)
  })

  it('processes the session without waiting for a hung dictionary', async () => {
    await installed('en-US')
    app.authed = true
    const ended = vi.fn()
    app.onSessionEnd = ended
    localeAnswers = {}
    vi.mocked(getJSON).mockResolvedValue(userState('de-DE'))
    await app.fetchAppState()
    expect(ended).toHaveBeenCalledTimes(1)
    expect(app.authed).toBe(false)
    expect(localeRequests).toEqual(['de-DE'])
    expect(app.lang).toBe('en-US')
    expect(app.switching).toBe(false)
  })

  it('keeps the session and the installed language when the reload fails', async () => {
    await installed('en-US')
    vi.spyOn(console, 'error').mockImplementation(() => { })
    vi.mocked(getJSON).mockResolvedValue(userState('xx', { langs: ['xx'], user: makeUser([]) }))
    await app.fetchAppState()
    await flush()
    expect(app.user).not.toBeNull()
    expect(app.lang).toBe('en-US')
  })

  it('does not undo a switch with an answer requested before it', async () => {
    await installed('en-US')
    const user = deferred<any>()
    vi.mocked(getJSON).mockReturnValueOnce(user.promise)
    const refresh = app.fetchAppState()
    await app.changeLocale('de-DE')
    user.resolve(userState('en-US'))
    await refresh
    await flush()
    expect(localeRequests).toEqual(['de-DE'])
    expect(app.lang).toBe('de-DE')
  })

  it('does not undo a switch with a refresh that started during it', async () => {
    await installed('en-US')
    const setlocale = deferred<any>()
    vi.mocked(postJSON).mockReturnValueOnce(setlocale.promise)
    const user = deferred<any>()
    vi.mocked(getJSON).mockReturnValueOnce(user.promise)
    const sw = app.changeLocale('de-DE')
    const refresh = app.fetchAppState()
    setlocale.resolve({ ok: true })
    await sw
    // The server read its setting before the switch reached it.
    user.resolve(userState('en-US'))
    await refresh
    await flush()
    expect(localeRequests).toEqual(['de-DE'])
    expect(app.lang).toBe('de-DE')
  })

  it('discards a background load overtaken by a switch', async () => {
    await installed('en-US')
    localeAnswers = {}
    vi.mocked(getJSON).mockResolvedValueOnce(userState('de-DE'))
    await app.fetchAppState()
    await flush()
    expect(localeRequests).toEqual(['de-DE'])
    const sw = app.changeLocale('pl-PL')
    await flush()
    localeAnswers['pl-PL'][0].resolve(respond(dicts['pl-PL']))
    await sw
    localeAnswers['de-DE'][0].resolve(respond(dicts['de-DE']))
    await flush()
    expect(app.lang).toBe('pl-PL')
    expect(t('Send')).toBe('Wyślij')
  })

  it('lets only the latest of two overlapping refreshes install', async () => {
    await installed('en-US')
    const older = deferred<any>()
    const newer = deferred<any>()
    vi.mocked(getJSON).mockReturnValueOnce(older.promise).mockReturnValueOnce(newer.promise)
    const first = app.fetchAppState()
    const second = app.fetchAppState()
    newer.resolve(userState('en-US'))
    await second
    older.resolve(userState('de-DE'))
    await first
    await flush()
    expect(localeRequests).toEqual([])
    expect(app.lang).toBe('en-US')
  })

  it('discards an in-flight load when a newer refresh needs none', async () => {
    await installed('en-US')
    localeAnswers = {}
    vi.mocked(getJSON).mockResolvedValueOnce(userState('de-DE')).mockResolvedValueOnce(userState('en-US'))
    await app.fetchAppState()
    await flush()
    expect(localeRequests).toEqual(['de-DE'])
    await app.fetchAppState()
    localeAnswers['de-DE'][0].resolve(respond(dicts['de-DE']))
    await flush()
    expect(localeRequests).toEqual(['de-DE'])
    expect(app.lang).toBe('en-US')
    expect(t('Send')).toBe('Send (en)')
  })

  it('keeps the last good state on a failed refresh, so a later logged-out answer ends the session', async () => {
    await installed('en-US')
    vi.mocked(getJSON).mockResolvedValueOnce(userState('en-US', { user: makeUser([]) }))
    await app.fetchAppState()
    const ended = vi.fn()
    app.onSessionEnd = ended
    vi.mocked(ws.disconnect).mockClear()

    vi.mocked(getJSON).mockResolvedValueOnce({ ok: false, errMsg: 'network error' })
    const failed = await app.fetchAppState()
    await flush()
    expect(failed.ok).toBe(false)
    expect(app.user).not.toBeNull()
    expect(app.authed).toBe(true)
    expect(app.langs).toEqual(langs)
    expect(ws.disconnect).not.toHaveBeenCalled()
    expect(localeRequests).toEqual([])
    expect(app.lang).toBe('en-US')

    vi.mocked(getJSON).mockResolvedValueOnce(userState('en-US'))
    await app.fetchAppState()
    expect(ended).toHaveBeenCalledTimes(1)
    expect(app.authed).toBe(false)
    expect(ws.disconnect).toHaveBeenCalledTimes(1)
  })
})
