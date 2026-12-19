import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { SupportedAsset } from '@caribou/shared/registry'
import { LendingOp, lending } from '@caribou/shared/lending'
import {
  applyLending, applyLookup, applyNoLending, lendingAmount, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet,
  makeWalletDefinition, resetApp
} from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import Portfolio from './Portfolio'
import AssetScreen from './AssetScreen'
import Cash from './Cash'
import Send from './Send'
import { OpRow } from './TxRow'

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
  await act(async () => { r = render(<WithNav nav={fakeNav(vi.fn)}>{ui}</WithNav>) })
  return r as ReturnType<typeof render>
}

beforeAll(async () => {
  await loadLocale('en-US', 'mobile-lending-test', true)
})

beforeEach(() => {
  resetApp()
  setup()
})

afterEach(() => {
  cleanup()
})

describe('a coin whose lending value is withheld', () => {
  const usdcRow = () => screen.getAllByRole('button').find(b => b.querySelector('.t1')?.textContent?.startsWith('USDC')) as HTMLElement

  it('keeps its last complete total in the Portfolio, with a note, and its place', async () => {
    complete()
    checking()
    await show(<Portfolio />)
    const row = usdcRow()
    expect(row.textContent).toContain('$5,049.52')
    expect(row.textContent).not.toContain('$2,500.00')
    // The note takes the price line's place on the left: under the figure
    // it would push the price line onto two.
    expect(row.querySelector('.grow .t2')?.textContent).toBe('Last full amount')
    expect(row.querySelector('.num')?.textContent).toBe('$5,049.525,049.52 USDC')
    const rows = Array.from(document.querySelectorAll('.row.tappable .name-line .ellipsis')).map(e => e.textContent)
    expect(rows.slice(0, 3)).toEqual(['USDC', 'Bitcoin', 'Ethereum'])
  })

  it('shows its wallets with a note in the Portfolio without an earlier total, and keeps its place', async () => {
    checking()
    await show(<Portfolio />)
    const row = usdcRow()
    expect(row.querySelector('.grow .t2')?.textContent).toBe("Money in Earn isn't fully counted yet")
    expect(row.querySelector('.num')?.textContent).toContain('$2,500.00')
    // Sorted by the known parts, 2,500 + 2,549.52, it stays first.
    const rows = Array.from(document.querySelectorAll('.row.tappable .name-line .ellipsis')).map(e => e.textContent)
    expect(rows[0]).toBe('USDC')
  })

  it('shows its shares on its screen while complete', async () => {
    complete()
    await show(<AssetScreen ticker='USDC' />)
    expect(document.body.textContent).toContain('of portfolio')
    expect(document.body.textContent).toContain('of total')
  })

  it('shows no shares on its screen while withheld', async () => {
    complete()
    checking()
    await show(<AssetScreen ticker='USDC' />)
    expect(screen.getByText('$5,049.52')).toBeInTheDocument()
    expect(screen.getAllByText('Last full amount').length).toBeGreaterThan(0)
    expect(document.body.textContent).not.toContain('of portfolio')
    expect(document.body.textContent).not.toContain('of total')
  })
})

describe('Cash while the lending records can\'t be read', () => {
  it('claims nothing about idle money, says it once, and as a sentence', async () => {
    // The records can't be read from the start: no full amount was known.
    applyLending(null)
    await act(async () => { await lending.fetchRates() })
    await show(<Cash />)
    const body = document.body.textContent ?? ''
    expect(body).not.toContain('This money is making you nothing.')
    expect(body).not.toContain('Idle')
    expect(body.split("can't be read right now").length - 1).toBe(1)
    // The wallets are shown, and the note says the lent money isn't counted.
    expect(screen.getByRole('region', { name: 'Cash held' }).textContent).toMatch(/\$\d/)
    expect(body).toContain("Money in Earn isn't counted right now")
  })

  it('shows the idle prompt when lending was never used', async () => {
    await act(async () => { await lending.fetchRates() })
    await show(<Cash />)
    expect(screen.getByText('This money is making you nothing.')).toBeInTheDocument()
  })
})

const text = () => document.body.textContent ?? ''
const earnCardText = () => screen.getByText('Earn').closest('button')?.textContent

describe('a restored wallet', () => {
  it('shows its total from the pending lookup to the end of a lookup that finds nothing', async () => {
    applyLookup()
    await show(<Portfolio />)
    expect(screen.getByText('$9,500.20')).toBeInTheDocument()
    expect(text()).not.toContain('Being updated')
    // With nothing found yet, the Earn card says only what Earn is.
    expect(earnCardText()).toBe('EarnInterest on your idle cash')
    await act(async () => { applyNoLending() })
    expect(screen.getByText('$9,500.20')).toBeInTheDocument()
    expect(text()).not.toContain("can't be read")
    await act(async () => { complete() })
    expect(screen.getByText('$12,049.72')).toBeInTheDocument()
  })
})

describe('the Earn card', () => {
  it('shows the lent amount, never the value', async () => {
    applyLending([makeMarket('USDC', 2549.52, 20, 2569.52)])
    await show(<Portfolio />)
    expect(screen.getByText('$2,549.52')).toBeInTheDocument()
    expect(text()).not.toContain('$2,569.52')
  })

  it('says when an old reading was read', async () => {
    const time = new Date(Date.now() - 2 * 3600e3).toISOString()
    const a = { ...lendingAmount(2549.52, 'old'), time }
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { lent: a, value: a })])
    await show(<Portfolio />)
    // Beside the total it is the lent money that was read then; the card
    // holds only lent money.
    expect(screen.getByText(/^Lent money last read 2 h.* ago$/)).toBeInTheDocument()
    expect(screen.getByText(/^Last read 2 h.* ago$/)).toBeInTheDocument()
  })
})

describe('a sum that is not complete', () => {
  it('gives no locked percentage while a held coin has no price', async () => {
    app.user.assets[usdcEthID].wallet!.balance = { ...bal(2400e6), locked: 100e6 }
    delete app.user.fiatRates[btcID]
    app.user.tickerRates = { ...app.user.tickerRates, BTC: 0 }
    complete()
    await show(<Portfolio />)
    expect(text()).not.toContain('% locked')
  })

  it('gives the locked percentage while the sum is complete', async () => {
    app.user.assets[usdcEthID].wallet!.balance = { ...bal(2400e6), locked: 100e6 }
    complete()
    await show(<Portfolio />)
    expect(text()).toContain('% locked')
  })
})

describe('the coin screen earning card', () => {
  it('shows an unknown lent amount as unknown', async () => {
    applyLending([makeMarket('USDC', 0, 0, 2549.52, { lent: lendingAmount(null) })])
    await show(<AssetScreen ticker='USDC' />)
    const card = screen.getByText('Earning interest').nextElementSibling as HTMLElement
    expect(card.textContent).toContain('—')
    expect(card.textContent).not.toContain('USDC')
  })
})

describe('Send', () => {
  it('shows the wallet\'s live balance, not the pair\'s', async () => {
    complete()
    app.user.assets[usdcEthID].wallet!.balance = bal(1000e6)
    await show(<Send ticker='USDC' assetID={usdcEthID} />)
    expect(text()).toContain('1,000')
    expect(text()).not.toContain('2,400')
  })
})

describe('lending operation rows', () => {
  const op: LendingOp = {
    id: 'w1',
    kind: 'withdraw',
    state: 'WITHDRAWN',
    outcome: 'done',
    tokenID: USDC_TOKEN,
    walletAssetID: ethID,
    tokenDecimals: 6,
    amount: '1500000000',
    walletAtoms: '500000000',
    interestToken: '4100000',
    createdAt: '2026-12-10T10:00:00Z',
    leg: { depositAddress: 'near-w1' }
  }

  it('shows a payout in ETH with the interest before fees', async () => {
    complete()
    await show(<OpRow op={op} />)
    expect(screen.getByText('+0.50 ETH')).toBeInTheDocument()
    expect(screen.getByText('$4.10 interest, before fees')).toBeInTheDocument()
  })

  it('reads a failed withdrawal as failed', async () => {
    complete()
    await show(<OpRow op={{ ...op, state: 'FAILED', outcome: 'failed' }} />)
    expect(screen.getByText("Taking out didn't go through")).toBeInTheDocument()
  })

  it('notes where the records show the money was sent, under the title, with the amount column apart', async () => {
    complete()
    const dismissed: LendingOp = {
      ...op, id: 'd1', kind: 'supply', state: 'DELIVERY_UNRESOLVED', outcome: 'dismissed', walletAssetID: usdcEthID, walletAtoms: '100000000',
      returnedTo: { party: 'verifier', account: 'intents.near', amount: '2500000' }
    }
    const text = "Caribou's records show 2.50 USDC of it was sent back to intents.near, the swap service's account. The swap service may still return it to your wallet."
    const r = await show(<OpRow op={dismissed} />)
    const note = screen.getByText(text)
    expect(note.closest('.grow')).not.toBeNull()
    expect(note.closest('.num')).toBeNull()
    r.unmount()
    await show(<OpRow op={{ ...dismissed, returnedTo: undefined }} />)
    expect(screen.queryByText(/records show/)).toBeNull()
  })
})
