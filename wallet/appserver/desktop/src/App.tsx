import { useEffect, useReducer, useState } from 'react'
import app from '@caribou/shared/application'
import UnlockForm from './components/UnlockForm'
import MainFrame from './components/MainFrame'
import InitWizard from './components/InitWizard'
import TermsScreen from './components/TermsScreen'
import Loading from './components/Loading'
import BootFailure from './components/BootFailure'
import { reportActivity } from './activity'
import {
  AppState,
  PageData
} from '@caribou/shared/registry'

// Disable form submissions (we handle them ourselves) at a global level.
document.addEventListener('submit', e => e.preventDefault())

export const App = () => {
  const [, reRender] = useReducer(x => x + 1, 0)
  const [appState, setAppState] = useState<AppState | null>(null)
  const [pageData, setPageData] = useState<PageData | null>(null)
  // failed shows BootFailure: startup failed, or the state refresh after a
  // completed step did.
  const [failed, setFailed] = useState(false)

  // resetAppState shows the server's current state after a completed step:
  // the terms accepted, the wallet unlocked or set up. If the request fails,
  // the step's screen cannot be shown again, since its work is done (setup
  // has already cleared its seed, and a second /api/init would be refused),
  // so the failure screen shows instead. Its Retry reloads the page, and
  // startup picks the screen from the server's state.
  const resetAppState = async () => {
    const r = await app.fetchAppState()
    if (r.ok) setAppState(r)
    else setFailed(true)
  }

  // start leaves the loading state only with a valid app state and an
  // installed dictionary; any failure shows BootFailure instead.
  const start = async () => {
    try {
      const state = await app.boot()
      app.onSessionEnd = setAppState
      await app.start(setPageData, reRender)
      setAppState(state)
      if (!app.user && !pageData) app.loadPage('') // reset URL
    } catch (e) {
      console.error('startup failed:', e)
      setFailed(true)
    }
  }

  useEffect(() => { start() }, [])
  useEffect(reportActivity, [])

  if (failed) return <BootFailure />
  if (appState === null) return <Loading />

  // A fresh install accepts before the wizard. An existing wallet is asked
  // after it unlocks, and again whenever the terms version changes.
  if (appState.user) {
    if (!appState.termsAccepted) return <TermsScreen onAccepted={resetAppState} />
    return <MainFrame pd={pageData} />
  } else if (appState.inited) {
    return <UnlockForm setUnlocked={() => { resetAppState(); app.loadPage('portfolio') }} />
  } else if (!appState.termsAccepted) {
    return <TermsScreen onAccepted={resetAppState} />
  } else return <InitWizard setInited={() => { resetAppState(); app.loadPage('portfolio') }} />
}
