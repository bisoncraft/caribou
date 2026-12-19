import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen, within } from '@testing-library/react'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { SupportedAsset } from '@caribou/shared/registry'
import { LendingOp, lending } from '@caribou/shared/lending'
import { getJSON, postJSON } from '@caribou/shared/http'
import {
  applyLending, applyLookup, applyNoLending, lendingAmount, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet,
  makeWalletDefinition, resetApp
} from '@caribou/shared/testUtils'
import Portfolio from './Portfolio'
import PortfolioTotals from './PortfolioTotals'
import TopBar from './TopBar'
import Cash from './Cash'
import Asset from './Asset'
import OpRow from './OpRow'
import Send from './Send'

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(async () => ({ ok: true, txs: [] as unknown[], moreAvailable: false })),
  getJSON: vi.fn(async (path: string) => path === '/api/rhea/rates'
    ? {
        ok: true,
        rates: { markets: [{ symbol: 'USDC', tokenID: 'usdc', now: { rate: 0.0945, time: '' }, last30Days: { rate: 0.0889, per1000: 7.04, checked: true } }] }
      }
    : { ok: true, swaps: [], ops: [] })
}))

const ethID = 60
const btcID = 0
const USDC_TOKEN = '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1'
const usdcEthID = 60001
const polID = 966
const usdcPolID = 966001

const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

// The wallet holds 0.1 BTC ($4,000), 1 ETH ($3,000), 1 POL ($0.20), and
// 2,400 USDC on Ethereum and 100 on Polygon, with 2,549.52 USDC lent: USDC's
// complete total is $5,049.52.
function usdc (id: number, symbol: string, net: number, atoms: number): SupportedAsset {
  return makeAsset(id, symbol, {
    name: 'USDC',
    unitInfo: makeUnitInfo('USDC', 1e6),
    assetClass: 'Cash',
    wallet: makeWallet(id, { balance: bal(atoms) }),
    token: { networkID: net, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

function setup () {
  app.user = makeUser([
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC', 1e8), wallet: makeWallet(btcID, { balance: bal(0.1e8) }) }),
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
    makeAsset(polID, 'polygon', { name: 'Polygon', unitInfo: makeUnitInfo('POL', 1e9), wallet: makeWallet(polID, { balance: bal(1e9) }) }),
    usdc(usdcEthID, 'usdc.eth', ethID, 2400e6),
    usdc(usdcPolID, 'usdc.polygon', polID, 100e6)
  ], { [btcID]: 40000, [ethID]: 3000, [polID]: 0.2, [usdcEthID]: 1, [usdcPolID]: 1 })
  app.prepareTickerAssets()
}

const complete = () => applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
// checking withholds USDC's value while a transfer is checked; the lent
// amount is still read.
const checking = () => applyLending([makeMarket('USDC', 2549.52, 0, null, { lent: lendingAmount(2549.52, 'checking') })], { checking: true })

async function show (ui: JSX.Element) {
  let r: ReturnType<typeof render> | undefined
  await act(async () => { r = render(ui) })
  return r as ReturnType<typeof render>
}

const text = () => document.body.textContent ?? ''

beforeAll(async () => {
  await loadLocale('en-US', 'desktop-lending-test', true)
})

beforeEach(() => {
  resetApp()
  app.loadPage = vi.fn() as any
  setup()
})

afterEach(() => {
  cleanup()
})

describe('the earning figure beside the total', () => {
  it('is the lent amount, never the value', async () => {
    // $20 sits in the lending account without being lent: it is in the
    // value, and not earning.
    applyLending([makeMarket('USDC', 2549.52, 20, 2569.52)])
    await show(<PortfolioTotals totals={app.portfolioTotals()} />)
    expect(screen.getByText('$2,549.52 Earning')).toBeInTheDocument()
    expect(text()).not.toContain('$2,569.52 Earning')
  })

  it('is the lent amount known while the value is withheld, never zero', async () => {
    complete()
    checking()
    await show(<PortfolioTotals totals={app.portfolioTotals()} />)
    expect(screen.getByText('$2,549.52 Earning')).toBeInTheDocument()
    expect(text()).not.toContain('$0.00 Earning')
  })

  it('is the last known lent amount while the records can\'t be read', async () => {
    complete()
    applyLending(null)
    await show(<PortfolioTotals totals={app.portfolioTotals()} />)
    expect(screen.getByText('$2,549.52 Earning')).toBeInTheDocument()
  })

  it('is left out when no lent amount is known', async () => {
    applyLending(null)
    await show(<PortfolioTotals totals={app.portfolioTotals()} />)
    expect(text()).not.toContain('Earning')
  })
})

describe('a coin whose lending value is withheld', () => {
  const usdcRow = () => screen.getByText('USDC', { selector: '.asset-name span' }).closest('tr') as HTMLElement

  it('keeps its last complete total, with a note, and its place', async () => {
    complete()
    checking()
    await show(<Portfolio />)
    const row = usdcRow()
    expect(within(row).getByText('$5,049.52')).toBeInTheDocument()
    expect(within(row).getByText('Last full amount')).toBeInTheDocument()
    // The partial sum, wallet plus nothing, is never the total.
    expect(row.textContent).not.toContain('2,500')
    expect(row.textContent).not.toContain('$2,500.00')
    // The parts stay.
    expect(within(row).getByText('2,549.52 earning')).toBeInTheDocument()
    const names = Array.from(document.querySelectorAll('.asset-row .asset-name span:first-child')).map(e => e.textContent)
    expect(names).toEqual(['USDC', 'Bitcoin', 'Ethereum', 'Polygon'])
  })

  it('shows its wallets with a note without a total it had complete', async () => {
    checking()
    await show(<Portfolio />)
    const row = usdcRow()
    expect(within(row).getByText('$2,500.00')).toBeInTheDocument()
    expect(within(row).getByText("Money in Earn isn't fully counted yet")).toBeInTheDocument()
    // Sorted by the known parts, 2,500 + 2,549.52, it stays first.
    const names = Array.from(document.querySelectorAll('.asset-row .asset-name span:first-child')).map(e => e.textContent)
    expect(names[0]).toBe('USDC')
  })

  it('shows its shares on its page while complete', async () => {
    complete()
    await show(<Asset ticker='USDC' />)
    expect(text()).toContain('of portfolio')
    expect(text()).toContain('of total')
  })

  it('shows no shares on its page', async () => {
    complete()
    checking()
    await show(<Asset ticker='USDC' />)
    expect(screen.getByText('$5,049.52')).toBeInTheDocument()
    // Both networks are listed, without a share of the total.
    expect(screen.getByText('NETWORK BALANCES')).toBeInTheDocument()
    expect(screen.getAllByText('Last full amount').length).toBeGreaterThan(0)
    expect(text()).not.toContain('of portfolio')
    expect(text()).not.toContain('of total')
  })
})

describe('Cash while the lending records can\'t be read', () => {
  it('claims nothing about idle money and says it once', async () => {
    await act(async () => { await lending.fetchRates() })
    complete()
    applyLending(null)
    await show(<Cash />)
    expect(text()).not.toContain('This money is making you nothing.')
    expect(screen.queryAllByText('Idle')).toHaveLength(0)
    expect(text().split("can't be read right now").length - 1).toBe(1)
    // The hero shows the last full amount.
    expect(text()).toContain('Last full amount')
  })

  it('shows the idle prompt when lending was never used', async () => {
    await act(async () => { await lending.fetchRates() })
    await show(<Cash />)
    expect(screen.getByText('This money is making you nothing.')).toBeInTheDocument()
    expect(screen.getAllByText('Idle').length).toBeGreaterThan(0)
  })
})

describe('the top bar', () => {
  it('labels the last complete total as such', async () => {
    complete()
    await show(<TopBar />)
    expect(screen.getByText('TOTAL VALUE')).toBeInTheDocument()
    await act(async () => { checking() })
    expect(screen.getByText('LAST FULL AMOUNT')).toBeInTheDocument()
    expect(screen.queryByText('TOTAL VALUE')).toBeNull()
  })
})

describe('a restored wallet', () => {
  // BTC $4,000, ETH $3,000, POL $0.20 and USDC $2,500.
  const walletTotal = '$9,500.20'

  it('shows its total from the pending lookup to the end of a lookup that finds nothing', async () => {
    applyLookup()
    await show(<Portfolio />)
    expect(screen.getByText(walletTotal)).toBeInTheDocument()
    expect(text()).not.toContain('Being updated')
    expect(text()).not.toContain('earning')
    expect(text()).not.toContain('Earning')
    await act(async () => { applyNoLending() })
    expect(screen.getByText(walletTotal)).toBeInTheDocument()
    expect(text()).not.toContain("can't be read")
    expect(text()).not.toContain('Being updated')
    await act(async () => { complete() })
    expect(screen.getByText('$12,049.72')).toBeInTheDocument()
    expect(screen.getByText('$2,549.52 Earning')).toBeInTheDocument()
  })

  it('shows Cash with nothing lent while the lookup is pending', async () => {
    applyLookup()
    await show(<Cash />)
    expect(text()).not.toContain('Lent out')
    expect(text()).not.toContain('Being updated')
    expect(text()).not.toContain("can't be read")
  })
})

describe('lending operation rows', () => {
  const bnbID = 56
  const usdcBnbID = 56001
  const base = { tokenID: USDC_TOKEN, createdAt: '2026-12-10T10:00:00Z' }

  // USDC on BNB Smart Chain has 18 decimals at the swap service and 6 in
  // the wallet; the server serves the wallet's atoms.
  beforeEach(() => {
    app.user = makeUser([
      makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
      makeAsset(bnbID, 'bnb', { name: 'BNB Smart Chain', unitInfo: makeUnitInfo('BNB', 1e9), wallet: makeWallet(bnbID, { balance: bal(1e9) }) }),
      usdc(usdcBnbID, 'usdc.bnb', bnbID, 0)
    ], { [ethID]: 3000, [bnbID]: 600, [usdcBnbID]: 1 })
    app.prepareTickerAssets()
    complete()
  })

  it('shows the amount in the wallet asset, never at the swap service\'s scale', async () => {
    const supply = {
      ...base, id: 'b1', kind: 'supply', state: 'SUPPLIED', outcome: 'done', walletAssetID: usdcBnbID, tokenDecimals: 6, walletAtoms: '2500000000',
      leg: { depositAddress: '0xb1', amountIn: '2500000000000000000000' }
    } as LendingOp
    await show(<OpRow op={supply} />)
    expect(screen.getByText('2,500 USDC')).toBeInTheDocument()
    expect(text()).not.toContain('2,500,000,000')
  })

  it('shows a payout in ETH, and until it is delivered, the market amount in USDC', async () => {
    const payout: LendingOp = {
      ...base, id: 'b2', kind: 'withdraw', state: 'WITHDRAWN', outcome: 'done', walletAssetID: ethID, tokenDecimals: 6,
      amount: '1500000000', walletAtoms: '500000000', interestToken: '4100000', leg: { depositAddress: 'near-b2' }
    }
    const r = await show(<OpRow op={payout} />)
    expect(screen.getByText('+0.50 ETH')).toBeInTheDocument()
    expect(screen.getByText('$4.10 interest, before fees')).toBeInTheDocument()
    r.unmount()
    await show(<OpRow op={{ ...payout, state: 'DELIVERING', outcome: 'active', walletAtoms: undefined }} />)
    expect(screen.getByText('+1,500 USDC')).toBeInTheDocument()
    expect(screen.getByText('Taking out')).toBeInTheDocument()
  })

  it('shows no amount for an operation stored without its decimals', async () => {
    await show(<OpRow op={{ ...base, id: 'b3', kind: 'supply', state: 'SUPPLIED', outcome: 'done', walletAssetID: usdcBnbID, leg: { depositAddress: '0xb3' } }} />)
    expect(screen.getByText('—')).toBeInTheDocument()
  })

  it('reads the outcome the server gives', async () => {
    const r = await show(<OpRow op={{ ...base, id: 'f1', kind: 'withdraw', state: 'FAILED', outcome: 'failed', walletAssetID: ethID }} />)
    expect(screen.getByText("Taking out didn't go through")).toBeInTheDocument()
    r.unmount()
    await show(<OpRow op={{ ...base, id: 'p1', kind: 'supply', state: 'PARTIAL', outcome: 'partial', walletAssetID: usdcBnbID, tokenDecimals: 6, walletAtoms: '2500000000' }} />)
    expect(screen.getByText('Some of it started earning')).toBeInTheDocument()
  })

  it('notes where the records show the money was sent, under the title, with the amount column apart', async () => {
    const dismissed: LendingOp = {
      ...base, id: 'd1', kind: 'supply', state: 'DELIVERY_UNRESOLVED', outcome: 'dismissed', walletAssetID: usdcBnbID, tokenDecimals: 6, walletAtoms: '100000000',
      returnedTo: { party: 'accountManager', account: 'multica.near', amount: '99095812' }
    }
    const text = "Caribou's records show 99.09 USDC of it was sent back to multica.near, the lending service's account, which RHEA Finance runs. Caribou can't move money out of that account."
    const r = await show(<OpRow op={dismissed} />)
    const note = screen.getByText(text)
    expect(note.closest('.activity-main')).not.toBeNull()
    expect(note.closest('.activity-amount')).toBeNull()
    expect(r.container.querySelector('.activity-amount')).not.toBeNull()
    r.unmount()
    await show(<OpRow op={{ ...dismissed, returnedTo: undefined }} />)
    expect(screen.queryByText(/records show/)).toBeNull()
  })
})

describe('the coin page history', () => {
  const supply: LendingOp = {
    id: 's1',
    kind: 'supply',
    state: 'SUPPLIED',
    outcome: 'done',
    tokenID: USDC_TOKEN,
    walletAssetID: usdcEthID,
    tokenDecimals: 6,
    walletAtoms: '100000000',
    createdAt: '2026-12-10T10:00:00Z',
    leg: { depositAddress: '0xdeposit', depositTxID: '0xabc' }
  }
  const tx = (id: string, assetID: number, networkID: number) =>
    ({ id, assetID, networkID, type: 1, amount: 100e6, fees: 0, timestamp: 1765360800, confirmed: true, recipient: '0xdeposit', additionalData: {} })

  it('labels the deposit by its ID, and not another payment to the address or the same ID on another network', async () => {
    complete()
    vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/rhea/ops' ? { ok: true, ops: [supply] } : { ok: true, swaps: [] })
    const txs = [tx('0xABC', usdcEthID, ethID), tx('0xother', usdcEthID, ethID), tx('0xabc', usdcPolID, polID)]
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: true, txs, moreAvailable: false }))
    await show(<Asset ticker='USDC' />)
    await vi.waitFor(() => expect(screen.getAllByText('Started earning')).toHaveLength(1))
  })
})

describe('Send', () => {
  it('offers the wallets\' live balances, not the pair\'s', async () => {
    complete()
    // The wallet spent since the pair was read.
    app.user.assets[usdcEthID].wallet!.balance = bal(1000e6)
    await show(<Send />)
    const row = screen.getByText('USDC', { selector: '.fs14.demi' }).closest('.d-flex') as HTMLElement
    expect(row.textContent).toContain('$1,100.00')
    expect(row.textContent).not.toContain('$2,500.00')
  })
})

describe('a sum that is not complete', () => {
  it('gives no shares or locked percentage while a held coin has no price', async () => {
    delete app.user.fiatRates[btcID]
    app.user.tickerRates = { ...app.user.tickerRates, BTC: 0 }
    complete()
    await show(<Portfolio />)
    expect(text()).not.toContain('% Locked')
    expect(document.querySelectorAll('.asset-row')[0].textContent).not.toMatch(/\d%/)
  })

  it('draws no split bar while a dollar wallet has no balance', async () => {
    app.user.assets[usdcPolID].wallet!.balance = undefined
    complete()
    await show(<Cash />)
    expect(document.querySelector('.cash-split')).toBeNull()
  })

  it('draws the split bar while the sum is complete', async () => {
    complete()
    await show(<Cash />)
    expect(document.querySelector('.cash-split')).not.toBeNull()
  })
})

describe('the coin page earning card', () => {
  it('shows an unknown lent amount as unknown', async () => {
    applyLending([makeMarket('USDC', 0, 0, 2549.52, { lent: lendingAmount(null) })])
    await show(<Asset ticker='USDC' />)
    const card = screen.getByText('EARNING INTEREST').closest('.network-section') as HTMLElement
    expect(within(card).getByText('—')).toBeInTheDocument()
    expect(card.textContent).not.toContain('USDC')
  })
})

describe('an old reading in a total', () => {
  const old = () => {
    const time = new Date(Date.now() - 2 * 3600e3).toISOString()
    const a = { ...lendingAmount(2549.52, 'old'), time }
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { lent: a, value: a })])
  }

  it('says when it was read in the portfolio header', async () => {
    old()
    await show(<PortfolioTotals totals={app.portfolioTotals()} />)
    expect(screen.getByText(/^Lent money last read 2 h.* ago$/)).toBeInTheDocument()
  })

  it('says when it was read in Cash', async () => {
    old()
    await show(<Cash />)
    // The hero says it is the lent money that was read then; the lent row
    // says when it was read.
    expect(screen.getByText(/^Lent money last read 2 h.* ago$/)).toBeInTheDocument()
    expect(screen.getAllByText(/^Last read 2 h.* ago$/).length).toBeGreaterThan(0)
  })
})
