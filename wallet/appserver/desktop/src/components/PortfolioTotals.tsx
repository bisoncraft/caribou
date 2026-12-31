import t, { tplural, tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import Doc from '@caribou/shared/doc'
import { PortfolioTotals as PortfolioTotalsData } from '@caribou/shared/registry'
import { earningUsd, notEarningUsd, totalView } from '@caribou/shared/earnView'

interface PortfolioTotalsProps {
  totals: PortfolioTotalsData
}

export default function PortfolioTotals ({ totals }: PortfolioTotalsProps) {
  const { available, locked, numWallets, hasLending, rule } = totals

  // Lent money counts as a holding even without a wallet.
  if (numWallets === 0 && !hasLending) {
    return (
      <div className="portfolio-totals text-center">
        <div className="fs24 grey">{t('No assets yet')}</div>
        <div className="grey fs13 mt-2">{t('Activate an asset to get started.')}</div>
      </div>
    )
  }

  const view = totalView(totals)
  // The earning figure is the lent amount, never the value; with none known
  // it is left out rather than shown as zero.
  const earning = hasLending ? earningUsd(totals) : null
  // Money in the lending account that isn't lent is in the total but not in
  // the earning figure, so it gets its own.
  const notEarning = hasLending ? notEarningUsd(totals) : null
  // No share is given of a total that isn't complete.
  const lockedPct = rule.shares && (available + locked) > 0
    ? Math.round((locked / (available + locked)) * 100)
    : null

  // The earning stat opens the Earn view.
  return (
    <div className="portfolio-totals text-center">
      {view.usd !== null
        ? <div className="portfolio-totals-heading fs42 demi">{Doc.formatUSD(view.usd)}</div>
        : <div className="portfolio-totals-heading fs24 grey">{view.note}</div>}
      {view.usd !== null && view.note && <div className="grey fs13 mt-1">{view.note}</div>}
      <div className="portfolio-totals-stats d-flex justify-content-center align-items-center">
        {numWallets > 0 && (
          <>
            <span className="portfolio-stat fs14 grey">{tplural('portfolio_asset_count', numWallets, { n: String(numWallets) })}</span>
            <span className="portfolio-stat-sep mx-2" />
          </>
        )}
        <span className="portfolio-stat fs14 grey">{tvar('{{ amt }} available', { amt: Doc.formatUSD(available) })}</span>
        {earning !== null && (
          <>
            <span className="portfolio-stat-sep mx-2" />
            <button type="button" className="portfolio-stat noborder p-0 fs14 demi accent-green" onClick={() => app.loadPage('earn')}>
              {tvar('{{ amt }} Earning', { amt: Doc.formatUSD(earning) })}
            </button>
          </>
        )}
        {notEarning !== null && (
          <>
            <span className="portfolio-stat-sep mx-2" />
            <button type="button" className="portfolio-stat noborder p-0 fs14 grey" onClick={() => app.loadPage('earn')}>
              {tvar('{{ amt }} Not earning', { amt: Doc.formatUSD(notEarning) })}
            </button>
          </>
        )}
        {lockedPct !== null && (
          <>
            <span className="portfolio-stat-sep mx-2" />
            <span className="portfolio-stat fs14 grey">{tvar('{{ pct }}% locked', { pct: String(lockedPct) })}</span>
          </>
        )}
      </div>
      {view.transit && <div className="grey fs13 mt-2">{view.transit}</div>}
    </div>
  )
}
