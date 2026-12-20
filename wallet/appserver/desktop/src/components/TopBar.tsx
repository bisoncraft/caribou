import { useEffect, useState } from 'react'
import t from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import Doc from '@caribou/shared/doc'
import { PortfolioTotals } from '@caribou/shared/registry'
import { totalLabel, totalView } from '@caribou/shared/earnView'

export default function TopBar () {
  const [totals, setTotals] = useState<PortfolioTotals>(app.portfolioTotals())

  useEffect(() => {
    const balK = app.registerBalanceUpdater(() => setTotals(app.portfolioTotals()))
    const rateK = app.registerFiatRateUpdater(() => setTotals(app.portfolioTotals()))
    return () => {
      app.unregisterBalanceUpdater(balK)
      app.unregisterFiatRateUpdater(rateK)
    }
  }, [])

  // While the lending side isn't complete, the bar shows the last complete
  // total, or a dash, and its label says it is being updated.
  const view = totalView(totals)
  const totalDisplay = view.usd !== null && view.usd > 0 ? `$${Doc.formatFourSigFigs(view.usd, 2)} USD` : '—'

  return (
    <div className="topbar d-flex justify-content-between align-items-stretch">
      <div className="d-flex align-items-center">
        <img className="logo-full small pointer m-3" alt="Caribou"
          onClick={() => app.loadPage('portfolio')} />
      </div>

      <div className="topbar-right d-flex align-items-center justify-content-end flex-grow-1">
        {(totals.numWallets > 0 || totals.hasLending) && (
          <div className="topbar-total d-flex flex-column align-items-end me-4 pointer hoverbg br5"
            onClick={() => app.loadPage('portfolio')}>
            <span className="topbar-total-value">{totalDisplay}</span>
            <span className="topbar-total-label">{totalLabel(totals)}</span>
          </div>
        )}

        <button type="button" className="topbar-action-btn flex-center flex-column noborder"
          onClick={() => app.setForm({ form: 'receive', data: {} })}>
          <span className="ico-qrcode fs24" />
          <span className="topbar-action-label">{t('RECEIVE')}</span>
        </button>

        <button type="button" className="topbar-action-btn flex-center flex-column noborder"
          onClick={() => app.setForm({ form: 'send', data: {} })}>
          <span className="ico-send fs24" />
          <span className="topbar-action-label">{t('SEND')}</span>
        </button>

        <button type="button" className="topbar-action-btn flex-center flex-column noborder"
          onClick={() => app.setForm({ form: 'swap', data: {} })}>
          <span className="ico-swap fs24" />
          <span className="topbar-action-label">{t('SWAP')}</span>
        </button>

        <button type="button" className="topbar-action-btn flex-center flex-column noborder"
          onClick={() => app.loadPage('settings')}>
          <span className="ico-gear fs24" />
          <span className="topbar-action-label">{t('SETTINGS')}</span>
        </button>
      </div>
    </div>
  )
}
