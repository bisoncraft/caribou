import t, { tplural, tvar } from '@caribou/shared/intl'
import Doc from '@caribou/shared/doc'
import { PortfolioTotals as PortfolioTotalsData } from '@caribou/shared/registry'

interface PortfolioTotalsProps {
  totals: PortfolioTotalsData
}

export default function PortfolioTotals ({ totals }: PortfolioTotalsProps) {
  const { total, available, locked, numWallets } = totals

  if (numWallets === 0) {
    return (
      <div className="portfolio-totals text-center">
        <div className="fs24 grey">{t('No assets yet')}</div>
        <div className="grey fs13 mt-2">{t('Activate an asset to get started.')}</div>
      </div>
    )
  }

  const lockedPct = (available + locked) > 0
    ? Math.round((locked / (available + locked)) * 100)
    : 0

  return (
    <div className="portfolio-totals text-center">
      <div className="portfolio-totals-heading fs42 demi">{Doc.formatUSD(total)}</div>
      <div className="portfolio-totals-stats d-flex justify-content-center align-items-center">
        <span className="portfolio-stat fs14 grey">{tplural('portfolio_asset_count', numWallets, { n: String(numWallets) })}</span>
        <span className="portfolio-stat-sep mx-2" />
        <span className="portfolio-stat fs14 grey">{tvar('{{ amt }} available', { amt: Doc.formatUSD(available) })}</span>
        <span className="portfolio-stat-sep mx-2" />
        <span className="portfolio-stat fs14 grey">{tvar('{{ pct }}% locked', { pct: String(lockedPct) })}</span>
      </div>
    </div>
  )
}
