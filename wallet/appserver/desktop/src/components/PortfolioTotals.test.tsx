import { afterEach, beforeAll, describe, expect, it } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { englishStrings, loadTestLocale } from '@caribou/shared/testUtils'
import { PortfolioTotals as PortfolioTotalsData } from '@caribou/shared/registry'
import { totalRule } from '@caribou/shared/totals'
import PortfolioTotals from './PortfolioTotals'

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

afterEach(() => {
  cleanup()
})

const totals = (numWallets: number): PortfolioTotalsData => ({
  total: 100,
  available: 100,
  locked: 0,
  immature: 0,
  earning: 0,
  numWallets,
  ratesComplete: true,
  lendingState: 'none',
  hasLending: false,
  rule: totalRule({ applies: false, withheld: null, last: null, lookup: false, unpriced: [], balancesMissing: false, known: 100 })
})

describe('PortfolioTotals', () => {
  it('counts the assets held', () => {
    render(<PortfolioTotals totals={totals(1)} />)
    expect(screen.getByText('1 asset')).toBeDefined()
    cleanup()
    render(<PortfolioTotals totals={totals(2)} />)
    expect(screen.getByText('2 assets')).toBeDefined()
  })

  // With no wallets the totals give way to a prompt, so no count shows.
  it('shows no count with no wallets', () => {
    render(<PortfolioTotals totals={totals(0)} />)
    expect(screen.getByText('No assets yet')).toBeDefined()
    expect(screen.queryByText('0 assets')).toBeNull()
  })

  // portfolio_asset_count and networks_asset_count share their English text,
  // so a dictionary that tells them apart shows which one the totals read.
  it('reads its own count, not the network screen\'s', async () => {
    await loadTestLocale({
      ...englishStrings(),
      portfolio_asset_count_one: 'portfolio {{ n }}',
      portfolio_asset_count_other: 'portfolio {{ n }}s',
      networks_asset_count_one: 'network {{ n }}',
      networks_asset_count_other: 'network {{ n }}s'
    })
    try {
      render(<PortfolioTotals totals={totals(1)} />)
      expect(screen.getByText('portfolio 1')).toBeDefined()
      cleanup()
      render(<PortfolioTotals totals={totals(2)} />)
      expect(screen.getByText('portfolio 2s')).toBeDefined()
    } finally {
      await loadTestLocale(englishStrings())
    }
  })
})
