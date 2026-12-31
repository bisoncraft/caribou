import { getJSON, postJSON } from './http'
import {
  AppState,
  AppSettings,
  User,
  PageData,
  UnitInfo,
  PortfolioTotals,
  FormData,
  CoreNote,
  LogMessage,
  BalanceNote,
  WalletNote,
  TransactionNote,
  WalletConfigNote,
  WalletSyncNote,
  RateNote,
  TipChangeNote,
  TrustlineNote,
  BalanceWarningNote
} from './registry'
import { TickerAsset, normalizedTicker } from './assets'
import { countedValue, lending, marketHeld } from './lending'
import { coinRule, heldUnpriced, lendingWithheld, totalRule } from './totals'
import Doc from './doc'
import State from './state'
import ws from './ws'
import { installLocale, loadLocale } from './intl'

// bootDeadlineMS bounds startup and a language switch. No hang of the
// requests involved is known; the bound exists because the loading screen and
// a disabled language selector have no other way out.
export const bootDeadlineMS = 30_000

// bootFailureText is the failure screen's copy. It is fixed English because the
// screen can show before any dictionary is installed.
export const bootFailureText = { message: 'Could not load Caribou.', retry: 'Retry' }

// withDeadline settles with p, or rejects once ms have passed. It does not
// cancel p; the caller applies p's result only after it wins. Startup races
// reads alone. changeLocale is the exception: it races the /api/setlocale
// POST, which a timeout does not stop, so the server's language can still
// change after the switch has failed, even after a later switch. A POST that
// succeeds before the dictionary load fails also leaves the server's language
// changed while the old dictionary stays installed, until a refresh that sees
// the new language, or another switch, installs a matching dictionary.
function withDeadline<T> (p: Promise<T>, ms: number): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  const deadline = new Promise<never>((_resolve, reject) => {
    timer = setTimeout(() => reject(new Error(`no answer within ${ms / 1000} seconds`)), ms)
  })
  return Promise.race([p, deadline]).finally(() => clearTimeout(timer))
}

export class Application {
  user: User | null
  // commitHash is the build's VCS revision, or '' when the server does not
  // report one (release builds have none). It is only logged.
  commitHash = ''
  langs: string[]
  // lang is the language of the installed dictionary. It changes only when a
  // dictionary is installed.
  lang: string
  // switching is true while a user-initiated language switch runs; the
  // language selectors are disabled meanwhile. switchEpoch counts switches
  // and refreshSeq counts /api/user refreshes, so a refresh can tell whether
  // a switch or a newer refresh has started since it did.
  switching = false
  switchEpoch = 0
  refreshSeq = 0
  // appVersion is the user-facing app version (e.g. "0.1.0"), or '' from a
  // server that predates reporting it.
  appVersion = ''
  inited: boolean
  authed: boolean
  appSettings: AppSettings
  // onSessionEnd is called with the new state when the server has ended the
  // session, so the shell can show its unlock screen.
  onSessionEnd: (r: AppState) => void
  pageLoaded: (d: PageData) => void
  reRender: () => void
  pageData: PageData
  tickerList: TickerAsset[]
  tickerMap: Record<string, TickerAsset>
  balanceUpdaters: Record<string, (() => void)>
  fiatRateUpdaters: Record<string, (() => void)>
  setForm: (form: FormData) => void
  noteReceivers: Record<string, (n: CoreNote) => void>
  loggers: Record<string, boolean>
  recorders: Record<string, LogMessage[]>

  constructor () {
    this.user = null
    this.appSettings = { sendRequiresPassword: false, autoLockMinutes: 0 }
    this.pageData = { pageParts: [''], pageRoot: '', data: {}, query: new URLSearchParams() }
    this.balanceUpdaters = {}
    this.fiatRateUpdaters = {}
    this.noteReceivers = {}
    this.setForm = () => { }
    this.onSessionEnd = () => { }
    this.reRender = () => { }

    // Loggers can be enabled by setting a truthy value to the loggerID using
    // enableLogger. Settings are stored across sessions. See docstring for the
    // log method for more info.
    this.loggers = State.fetchLocal(State.loggersLK) || {}
    window.enableLogger = (loggerID, state) => {
      if (state) this.loggers[loggerID] = true
      else delete this.loggers[loggerID]
      State.storeLocal(State.loggersLK, this.loggers)
      return `${loggerID} logger ${state ? 'enabled' : 'disabled'}`
    }
    // Enable logging from anywhere.
    window.log = (loggerID, ...a) => { this.log(loggerID, ...a) }

    // Recorders can record log messages, and then save them to file on request.
    const recorderKeys = State.fetchLocal(State.recordersLK) || []
    this.recorders = {}
    for (const loggerID of recorderKeys) {
      console.log('recording', loggerID)
      this.recorders[loggerID] = []
    }
    window.recordLogger = (loggerID, on) => {
      if (on) this.recorders[loggerID] = []
      else delete this.recorders[loggerID]
      State.storeLocal(State.recordersLK, Object.keys(this.recorders))
      return `${loggerID} recorder ${on ? 'enabled' : 'disabled'}`
    }
    window.dumpLogger = loggerID => {
      const record = this.recorders[loggerID]
      if (!record) return `no recorder for logger ${loggerID}`
      const a = document.createElement('a')
      a.href = `data:application/octet-stream;base64,${window.btoa(JSON.stringify(record, null, 4))}`
      a.download = `${loggerID}.json`
      document.body.appendChild(a)
      a.click()
      setTimeout(() => {
        document.body.removeChild(a)
      }, 0)
    }

    window.user = () => this.user

    // A new lending pair changes balances and totals together, so every view
    // that redraws on balances redraws on it. A complete total is kept
    // whether or not a screen shows it then (portfolioTotals keeps the
    // portfolio's and the coins', and the Cash view module the holding's).
    lending.subscribe(() => {
      if (this.user) this.portfolioTotals()
      Object.values(this.balanceUpdaters).forEach(u => u())
    })
  }

  /*
   * boot loads what the shells need before leaving their loading state: a
   * valid app state whose language is one the server offers, and that
   * language's dictionary. Both are fetched and checked before anything is
   * applied, within bootDeadlineMS, and then applied together; it throws if
   * either fails. Build info is requested alongside but neither waited for
   * nor required.
   */
  async boot (): Promise<AppState> {
    this.fetchBuildInfo()
    const lendingSeq = lending.issue()
    const { state, dict } = await withDeadline(stageBoot(), bootDeadlineMS)
    this.applyAppState(state, lendingSeq)
    installLocale(dict)
    this.lang = state.lang
    return state
  }

  /*
   * start registers the app's routes and handlers and loads the first page.
   * It runs once, after boot, so the socket opens with its routes in place.
   */
  async start (pageLoaded: (d: PageData) => void, reRender: () => void) {
    this.pageLoaded = pageLoaded
    this.reRender = reRender

    // The socket itself is opened by syncSocket once a session exists; the
    // route registration survives disconnects, so it is only done here.
    ws.registerRoute('notify', (note: CoreNote) => this.notify(note))
    // The server ends sessions on its own (Lock, autolock, a failed biometric
    // Unlock) and drops the socket with it. Nothing else would notice: without
    // this the retry loop re-attempts the upgrade forever, collecting 401s.
    // Refetching the session state converges syncSocket to disconnect() when
    // the session is really gone, and is a no-op on a transient drop.
    ws.registerRoute('close', () => this.fetchAppState())
    // A resumed app reads a new lending pair, since notes may have been
    // missed while it was in the background.
    Doc.bind(document, 'visibilitychange', () => {
      if (document.visibilityState === 'visible') lending.resume()
    })

    // Handle back navigation from the browser.
    Doc.bind(window, 'popstate', (e: PopStateEvent) => {
      const page = e.state?.page
      if (!page && page !== '') return
      this.loadPage(page, e.state.data, true)
    })

    this.syncSocket()

    const page = pageFromURL()
    const lastState = window.history.state
    if (lastState?.page === page) { // probably a refresh
      this.loadPage(page, lastState.data, true)
    } else this.loadPage(page)
  }

  // loadPage is synchronous so that a failure, such as pushState throwing,
  // reaches the caller; app.start's caller turns one into the failure screen.
  loadPage (page: string, data?: any, skipPush?: boolean) {
    const url = new URL(`/${page}`, window.location.origin)
    if (!skipPush) {
      window.history.pushState({ page: page, data: data }, '', url.toString())
    }
    document.title = data?.title || 'Caribou'
    this.storePageData({ pageParts: page.split('/'), pageRoot: pageRoot(page), data: data, query: url.searchParams })
  }

  storePageData (pd: PageData) {
    this.pageData = pd
    this.pageLoaded(pd)
  }

  async fetchBuildInfo () {
    const resp = await getJSON('/api/buildinfo')
    if (!resp.ok) return
    this.commitHash = typeof resp.revision === 'string' ? resp.revision : ''
    this.appVersion = resp.version ?? ''
    // Release builds carry no commit, so the revision is often empty.
    const parts = ['Caribou']
    if (this.appVersion) parts.push(this.appVersion)
    if (this.commitHash) parts.push(`(${this.commitHash.substring(0, 8)})`)
    console.log(parts.join(' '))
  }

  /*
   * fetchAppState refreshes the session state from the server. The session is
   * processed first and in full. If the server's language differs from the
   * installed one, its dictionary is then loaded in the background, not
   * awaited, so a slow load cannot delay the session's handling.
   *
   * A failed request says nothing of the session: it is returned as is, and
   * the last good state and the socket are left alone, so a later answer
   * without a user still counts as the session ending. Callers must check
   * ok before using the answer.
   */
  async fetchAppState (): Promise<AppState> {
    const seq = ++this.refreshSeq
    const switchingAtStart = this.switching
    const epoch = this.switchEpoch
    // The user state carries the lending pair, so its request takes its
    // place in the order of pair reads.
    const lendingSeq = lending.issue()
    const r = await getJSON('/api/user')
    if (!r.ok) return r
    const sessionEnded = this.authed && !r.user
    this.applyAppState(r, lendingSeq)
    this.syncSocket()
    if (sessionEnded) this.onSessionEnd(r)
    if (typeof r.lang === 'string' && r.lang !== this.lang) {
      // A refresh that began during a switch may hold the language from before
      // it, and one overtaken by a switch or a newer refresh is stale. A switch
      // running now either began before this refresh or changed the epoch.
      const current = () => !switchingAtStart && epoch === this.switchEpoch && seq === this.refreshSeq
      this.reloadLocale(r.lang, current)
    }
    return r
  }

  // applyAppState takes an /api/user answer's session state. The language is
  // not part of it: lang changes only when its dictionary is installed.
  // lendingSeq is the lending read order lending.issue() gave the request.
  applyAppState (r: AppState, lendingSeq: number) {
    const needsTickers = r.user && !this.user
    // The pair is published only once the user and the coins it is read
    // against are in place: listeners work totals out from them.
    const accepted = r.user ? lending.accept(lendingSeq, r.user.lending, false) : false
    this.user = r.user
    // A session that ended takes its lending figures with it. The user is
    // gone first, so nothing is kept from it on the way.
    if (!r.user) lending.reset()
    this.inited = r.inited
    this.authed = Boolean(r.user)
    this.langs = r.langs
    if (r.appSettings) this.appSettings = r.appSettings
    this.appVersion = r.appVersion ?? ''
    if (needsTickers) this.prepareTickerAssets()
    this.recordCompleteTotals()
    if (accepted) lending.emit()
  }

  // reloadLocale loads lang's dictionary and installs it if current() still
  // holds both before the load and after it. A failure leaves the installed
  // dictionary in place for the next refresh to retry.
  async reloadLocale (lang: string, current: () => boolean) {
    if (!current()) return
    let dict: Record<string, string>
    try {
      dict = await loadLocale(lang)
    } catch (e) {
      console.error(`loading the ${lang} dictionary failed:`, e)
      return
    }
    if (!current()) return
    installLocale(dict)
    this.lang = lang
    this.reRender()
  }

  /*
   * syncSocket brings the notification socket in line with the session state.
   * The server serves /ws only to an authenticated session, so connecting
   * before login just burns retries — and a retry landing after login would
   * count as a reconnect and reload the page out from under the user.
   */
  syncSocket () {
    if (this.authed) ws.connect(getSocketURI(), () => window.location.reload())
    else ws.disconnect()
  }

  /*
   * changePassword changes the app password and returns the server's response.
   * The server ends every session and drops its sockets before this one's new
   * cookies arrive, so refetching the state in between would read as a logout.
   * The socket is closed first so its close handler can't do that, and it is
   * reopened once the response is in.
   */
  async changePassword (appPW: string, newAppPW: string): Promise<any> {
    ws.disconnect()
    const r = await postJSON('/api/changeapppass', { appPW, newAppPW })
    await this.fetchAppState()
    return r
  }

  /*
   * changeLocale switches the app language: the server's setting, then the
   * dictionary. One switch runs at a time and a call made during one is
   * ignored. It throws if the server rejects the language or the dictionary
   * cannot be loaded within bootDeadlineMS, leaving the installed language in
   * place.
   *
   * The server may already hold the new language when the dictionary fails to
   * arrive, and would open the next launch in it. A failed switch therefore
   * refetches the state, which loads the server's language if it differs from
   * the installed one.
   */
  async changeLocale (lang: string) {
    if (this.switching) return
    this.switching = true
    this.switchEpoch++
    this.reRender()
    let failed = true
    try {
      const dict = await withDeadline((async () => {
        const r = await postJSON('/api/setlocale', lang)
        if (!r.ok) throw new Error(r.msg || r.errMsg || `language ${lang} rejected`)
        return loadLocale(lang)
      })(), bootDeadlineMS)
      installLocale(dict)
      this.lang = lang
      failed = false
    } finally {
      this.switching = false
      this.reRender()
      // After switching is cleared, so the refresh may load a dictionary.
      if (failed) this.fetchAppState().catch(e => console.error('refreshing the state after a failed switch:', e))
    }
  }

  async fetchUser (): Promise<User | null> {
    const r = await this.fetchAppState()
    return r.user
  }

  registerNoteFeed (receivers: (n: CoreNote) => void): string {
    const k = randomKey()
    this.noteReceivers[k] = receivers
    return k
  }

  unregisterNoteFeed (k: string) {
    delete this.noteReceivers[k]
  }

  prepareTickerAssets () {
    const tickerList: TickerAsset[] = []
    const tickerMap: Record<string, TickerAsset> = {}
    for (const a of Object.values(this.user.assets)) {
      const normedTicker = normalizedTicker(a)
      let ta = tickerMap[normedTicker]
      if (ta) {
        ta.addVariant(a)
        continue
      }
      ta = new TickerAsset(a)
      tickerList.push(ta)
      tickerMap[normedTicker] = ta
    }
    this.tickerList = tickerList
    this.tickerMap = tickerMap
  }

  // portfolioTotals returns a breakdown of the portfolio value in USD.
  // Only ticker groups with a known fiat rate are included in the totals.
  // ratesComplete is false if any group holding a wallet is missing a rate.
  //
  // Totals are priced per ticker group with the group's rate, the same basis
  // the portfolio rows use (TickerAsset.xcRate). Pricing the header per asset
  // with user.fiatRates while the rows price per group would let the rows, the
  // header, and the portfolio-% column disagree with each other.
  //
  // Once lending is in use, the balances and the lending summary come from
  // one pair (see lending.ts), so the header, the rows, the shares and the
  // Cash view read the same figures. The lending part is each market's value,
  // never its lent and unlent parts added up. Money on its way between a
  // wallet and the lending account is in neither part. How the total is
  // shown, and whether it is kept, follows the rule in totals.ts.
  // recordCompleteTotals keeps each coin's total while it is complete, for
  // showing while a later one is withheld.
  recordCompleteTotals (): void {
    if (!this.user) return
    // Every coin whose total is complete is kept, lent or not, so a coin
    // whose lent money was taken out never shows its earlier total again.
    for (const ta of this.tickerList ?? []) {
      if (coinRule(ta).store) lending.lastCoinTotals[ta.ticker] = ta.total
    }
  }

  portfolioTotals (): PortfolioTotals {
    let available = 0
    let locked = 0
    let immature = 0
    let earning = 0
    let numWallets = 0
    let ratesComplete = true

    const lendingState = lending.state()
    this.recordCompleteTotals()
    if (!this.user) {
      return {
        total: 0, available: 0, locked: 0, immature: 0, earning: 0, numWallets: 0, ratesComplete: false,
        lendingState, hasLending: false, rule: { applies: true, state: 'withheld', shown: null, withheld: 'checking', missing: [], byLending: false, shares: false, store: false }
      }
    }

    let balancesMissing = false

    for (const ta of this.tickerList ?? []) {
      // numWallets counts wallets, not groups: a group spanning several
      // networks holds one wallet per variant.
      for (const v of ta.variants) if (this.wallet(v.assetID)) numWallets++
      if (!ta.hasWallets && !ta.hasLending) continue
      if (ta.hasWallets && !ta.balancesKnown) balancesMissing = true
      const fiatRate = this.tickerRate(ta.ticker)
      if (!fiatRate) {
        ratesComplete = false
        continue
      }
      // avail, locked and immature are already conventional units summed across
      // the group's variants. Immature counts toward the total but not toward
      // available, matching TickerAsset.total, which the portfolio rows price:
      // were it excluded here, a row's value and the header it sums into would
      // disagree for any wallet holding immature funds.
      available += ta.avail * fiatRate
      locked += ta.locked * fiatRate
      immature += ta.immature * fiatRate
      earning += ta.lendingValue * fiatRate
      // TODO: immature is counted in `total` but not surfaced on its own
      // anywhere in desktop. Immature is funds the wallet owns but that are not
      // yet spendable pending confirmations, e.g. coinbase outputs or
      // transaction change, so a user watching the "Available" stat sees the
      // funds vanish until they mature even though the total still holds them.
      //
      // This is most visible on XMR: Monero spends whole outputs, so every send
      // returns the remainder as a change output that is locked for 10
      // confirmations (CRYPTONOTE_DEFAULT_TX_SPENDABLE_AGE). Send from a single
      // large output and almost the entire balance drops to immature for ~10
      // blocks, then reappears. Coinbase outputs lock for 60 blocks. The XMR
      // wallet reports this correctly as Balance.Immature (see
      // wallet/asset/xmr/xmr.go Balance: Immature = total - unlocked); the gap
      // is purely on the display side.
      //
      // Remaining fix is presentational: show a distinct "Maturing"/"Immature"
      // line in PortfolioTotals and in the per-wallet balance view, reading
      // PortfolioTotals.immature, so users see the funds are still theirs and
      // simply pending. Keep it out of `available` (it is not spendable).
    }

    // A market priced in a ticker this build has no group for (a coin with
    // no wallet here, such as NEAR) counts at the ticker's rate when one is
    // served. Without a rate it is named as not counted, and the total is
    // partial: no later read changes that, so it is never withheld.
    const uncounted: string[] = []
    const withheld = lendingWithheld()
    // While the records can't be read, no market is counted, as each
    // group's lendingValue counts none, and one a wallet may also count
    // (sourceUnread) is left out under the note being checked gives.
    for (const m of lending.markets()) {
      if (!marketHeld(m) || this.tickerMap?.[m.fiatTicker] || m.sourceUnread === true) continue
      const rate = this.tickerRate(m.fiatTicker) ?? 0
      if (rate > 0 && m.value.status !== 'unknown') earning += countedValue(m) * rate
      else if (!uncounted.includes(m.fiatTicker)) uncounted.push(m.fiatTicker)
    }
    const total = available + locked + immature + earning
    const rule = totalRule({
      applies: lendingState !== 'none',
      withheld,
      uncounted,
      last: lending.lastComplete?.usd ?? null,
      lookup: lendingState === 'lookup',
      unpriced: heldUnpriced((this.tickerList ?? []).filter(ta => ta.hasWallets || ta.hasLending)),
      balancesMissing,
      known: total
    })
    if (rule.store) lending.lastComplete = { usd: total, at: Date.now() }
    return {
      total,
      available,
      locked,
      immature,
      earning,
      numWallets,
      ratesComplete,
      lendingState,
      hasLending: lendingState !== 'none',
      rule
    }
  }

  // portfolioShare is usd's percent of the portfolio total, or null while the
  // total gives no shares (totals.ts) or is zero. Every percentage of the
  // portfolio goes through it, so none is shown against a partial sum.
  portfolioShare (usd: number, totals?: PortfolioTotals): number | null {
    const t = totals ?? this.portfolioTotals()
    if (!t.rule.shares || !(t.total > 0)) return null
    return usd / t.total * 100
  }

  asset (assetID: number) {
    return this.user.assets[assetID]
  }

  unitInfo (assetID: number): UnitInfo {
    return this.user.assets[assetID].unitInfo
  }

  idRate (assetID: number) {
    return this.user.fiatRates[assetID]
  }

  tickerRate (ticker: string) {
    return this.user.tickerRates[ticker]
  }

  wallet (assetID: number) {
    return this.user.assets[assetID]?.wallet
  }

  registerBalanceUpdater (updater: () => void): string {
    const key = randomKey()
    this.balanceUpdaters[key] = updater
    return key
  }

  unregisterBalanceUpdater (key: string) {
    delete this.balanceUpdaters[key]
  }

  registerFiatRateUpdater (updater: () => void): string {
    const key = randomKey()
    this.fiatRateUpdaters[key] = updater
    return key
  }

  unregisterFiatRateUpdater (key: string) {
    delete this.fiatRateUpdaters[key]
  }

  registerFormSetter (setForm: (form: FormData) => void) {
    this.setForm = setForm
  }

  unregisterFormSetter () {
    this.setForm = () => { }
  }

  /*
 * log prints to the console if a logger has been enabled. Loggers are created
 * implicitly by passing a loggerID to log. i.e. you don't create a logger,
 * you just log to it. Loggers are enabled by invoking a global function,
 * enableLogger(loggerID, onOffBoolean), from the browser's js console. Your
 * choices are stored across sessions. Some common and useful loggers are
 * listed below, but this list is not meant to be comprehensive.
 *
 * LoggerID   Description
 * --------   -----------
 * notes      Notifications of all levels.
 * ws.........Websocket connection status changes.
 */
  log (loggerID: string, ...msg: any) {
    if (this.loggers[loggerID]) console.log(`${nowString()}[${loggerID}]:`, ...msg)
    if (this.recorders[loggerID]) {
      this.recorders[loggerID].push({
        time: nowString(),
        msg: msg
      })
    }
  }

  /*
 * notify is the top-level handler for notifications received from the client.
 * Notifications are propagated to the loadedPage.
 */
  notify (note: CoreNote) {
    // Handle type-specific updates.
    this.log('notes', 'notify', note)
    if (this.user) {
      try {
        this.updateUser(note)
      } catch (error) {
        console.error('updateUser error:', error.message ? error.message : error)
        console.log(note)
        console.log(error.stack)
      }
    }
    // Inform the view.
    for (const f of Object.values(this.noteReceivers)) {
      try {
        f(note)
      } catch (error) {
        console.error('note feeder error:', error.message ? error.message : error)
        console.log(note)
        console.log(error.stack)
      }
    }
  }

  updateUser (note: CoreNote) {
    const { user } = this
    switch (note.type) {
      case 'balance': {
        const n: BalanceNote = note as BalanceNote
        const asset = user.assets[n.assetID]
        if (!asset) {
          console.error(`balance note for unknown asset ${n.assetID}`)
          break
        }
        asset.wallet.balance = n.balance
        Object.values(this.balanceUpdaters).forEach(u => u())
        lending.refresh()
        break
      }
      case 'walletstate':
      case 'walletconfig': {
        const wallet = (note as WalletConfigNote)?.wallet
        if (!wallet) return
        const asset = user.assets[wallet.assetID]
        if (!asset) {
          console.error(`${note.type} note for unknown asset ${wallet.assetID}`)
          break
        }
        asset.wallet = wallet
        // Refresh every ticker that contains this asset as a variant OR as a
        // token's parent network — creating ETH unlocks every ERC-20 ticker.
        for (const ta of this.tickerList ?? []) {
          if (ta.variantLookup[wallet.assetID] ||
              ta.variants.some(v => v.token?.networkID === wallet.assetID)) {
            ta.updateHasWallets()
          }
        }
        lending.refresh()
        break
      }
      case 'walletsync': {
        const n = note as WalletSyncNote
        const w = this.wallet(n.assetID)
        if (w) {
          w.syncStatus = n.syncStatus
          w.synced = w.syncStatus.synced
          w.syncProgress = n.syncProgress
        }
        break
      }
      case 'rheaop':
        lending.engage()
        break
      case 'rheasummary':
        lending.engage()
        break
      case 'fiatrateupdate': {
        const rn = note as RateNote
        this.user.fiatRates = rn.fiatRates
        this.user.tickerRates = rn.tickerRates
        Object.values(this.fiatRateUpdaters).forEach(u => u())
        break
      }
      case 'walletnote': {
        const n = note as WalletNote
        switch (n.payload.route) {
          case 'transaction': {
            const txNote = n.payload as TransactionNote
            this.handleTransactionNote(n.payload.assetID, txNote)
            break
          }
          case 'actionRequired': {
            // TODO: implement required actions
            break
          }
          case 'actionResolved': {
            // TODO: implement
            break
          }
          case 'tipChange': {
            const note = n.payload as TipChangeNote
            const w = user.assets[note.assetID]?.wallet
            if (w) w.syncStatus.blocks = note.tip
            break
          }
          case 'trustline': {
            const note = n.payload as TrustlineNote
            const w = user.assets[note.assetID]?.wallet
            if (w) w.trustline = note.payload
            break
          }
          case 'balanceWarning': {
            const note = n.payload as BalanceWarningNote
            const w = user.assets[note.assetID]?.wallet
            if (!w) break
            if (note.payload) w.balanceWarning = note.payload
            else delete w.balanceWarning
            break
          }
        }
        break
      }
    }
  }

  handleTransactionNote (assetID: number, note: TransactionNote) {
    const w = this.wallet(assetID)
    if (!w) return
    const tx = note.transaction
    if (tx.confirmed) {
      const pendingID = tx.additionalData?.pendingID
      if (pendingID) delete w.pendingTxs[pendingID]
      delete w.pendingTxs[tx.id]
    } else w.pendingTxs[tx.id] = tx
  }
}

function randomKey (): string {
  return Math.random().toString(36).substring(2, 18)
}

/*
 * stageBoot fetches and checks the startup state without applying any of it:
 * an ok /api/user answer whose language is a string the server lists, and
 * that language's dictionary. It has no side effects, so it can race a
 * deadline whose loser keeps running.
 */
async function stageBoot (): Promise<{ state: AppState, dict: Record<string, string> }> {
  const state = await getJSON('/api/user')
  if (!state.ok) throw new Error(`app state request failed: ${state.errMsg || state.msg || 'unknown error'}`)
  if (typeof state.lang !== 'string' || !Array.isArray(state.langs) || !state.langs.includes(state.lang)) {
    throw new Error(`app state has no supported language: ${JSON.stringify(state.lang)}`)
  }
  const dict = await loadLocale(state.lang)
  return { state, dict }
}

function pageFromURL (): string {
  // Remove leading and trailing slashes
  return window.location.pathname.replace(/^\/|\/$/g, '')
}

/*
 * pageRoot maps a page path to the view that renders it. The empty page — a
 * visit to the bare origin, or a URL reset — is the portfolio. Defining the
 * default route here, at the one point every navigation flows through, keeps
 * each entry path (fresh authed visit, unlock, init) from needing its own
 * redirect.
 */
function pageRoot (page: string): string {
  return page.split('/')[0] || 'portfolio'
}

/* nowString creates a string formatted like HH:MM:SS.xxx */
function nowString (): string {
  const stamp = new Date()
  const h = stamp.getHours().toString().padStart(2, '0')
  const m = stamp.getMinutes().toString().padStart(2, '0')
  const s = stamp.getSeconds().toString().padStart(2, '0')
  const ms = stamp.getMilliseconds().toString().padStart(3, '0')
  return `${h}:${m}:${s}.${ms}`
}

/* getSocketURI returns the websocket URI for the client. */
function getSocketURI (): string {
  const protocol = (window.location.protocol === 'https:') ? 'wss' : 'ws'
  return `${protocol}://${window.location.host}/ws`
}

const app = new Application()

export default app
