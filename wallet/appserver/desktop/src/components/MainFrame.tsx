import { useState, useEffect } from 'react'
import app from '@caribou/shared/application'
import TopBar from './TopBar'
import Sidebar from './Sidebar'
import Portfolio from './Portfolio'
import Settings from './Settings'
import Activity from './Activity'
import Gold from './Gold'
import Cash from './Cash'
import Earn from './Earn'
import Networks from './Networks'
import Network from './Network'
import Asset from './Asset'
import Modals from './Modals'
import { PageData, FormData } from '@caribou/shared/registry'

interface MainFrameParams {
  pd: PageData
}

export default function MainFrame ({ pd }: MainFrameParams) {
  const [formData, setFormData] = useState<FormData>({ form: '', data: {} })

  useEffect(() => {
    app.registerFormSetter(setFormData)
    return () => app.unregisterFormSetter()
  }, [])

  const renderContent = () => {
    switch (pd.pageRoot) {
      case 'portfolio': return <Portfolio />
      case 'settings': return <Settings />
      case 'cash': return <Cash />
      case 'gold': return <Gold />
      case 'earn': return <Earn />
      case 'activity': return <Activity />
      case 'networks':
        return pd.pageParts[1]
          ? <Network symbol={pd.pageParts[1]} />
          : <Networks />
      case 'asset':
        return pd.pageParts[1]
          ? <Asset ticker={pd.pageParts[1]} />
          : (<div className="flex-center">Unknown page: {pd.pageRoot}</div>)
      default: return (<div className="flex-center">Unknown page: {pd.pageRoot}</div>)
    }
  }
  return (
    <div className="d-flex flex-column h-100">
      <TopBar />
      <div className="d-flex flex-grow-1 align-items-stretch">
        <Sidebar />
        <div className="flex-grow-1 position-relative fade-in">{renderContent()}</div>
      </div>
      <Modals fd={formData} />
    </div>
  )
}
