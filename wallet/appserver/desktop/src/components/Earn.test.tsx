import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { SupportedAsset } from '@caribou/shared/registry'
import { getJSON } from '@caribou/shared/http'
import { lending } from '@caribou/shared/lending'
import { ACCOUNT_POLL_MS, CLOCK_MS, POOL_POLL_MS, RHEA_PRIVACY_URL, RHEA_TERMS_URL } from '@caribou/shared/earnPage'
import {
  applyLending, applyLookup, applyNoLending, lendingAmount, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp
} from '@caribou/shared/testUtils'
import Earn from './Earn'
import Sidebar from './Sidebar'
import PortfolioTotals from './PortfolioTotals'
import Cash from './Cash'
import Asset from './Asset'

const USDC_TOKEN = '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1'
const T0 = '2026-12-16T12:00:00Z'

// replies maps a request path to the answer the mocked server gives.
let replies: Record<string, unknown> = {}

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(async () => ({ ok: true, txs: [] as unknown[], moreAvailable: false })),
  getJSON: vi.fn(async (path: string) => replies[path] ?? { ok: true, swaps: [], ops: [] })
}))

const RATES = {
  ok: true,
  rates: {
    markets: [{
      symbol: 'USDC',
      tokenID: USDC_TOKEN,
      now: { rate: 0.0945, time: T0 },
      last30Days: { rate: 0.0889, per1000: 7.04, checked: true },
      months: [{ month: '2026-11', growth: { rate: 0.0952 } }, { month: '2026-12', partial: true, growth: { rate: 0.0879 } }]
    }]
  }
}

const POOLS = {
  ok: true,
  markets: { contractMode: 'Running', markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN, decimals: 6, availableLiquidity: '1183400000000', canDeposit: true, canWithdraw: true }] }
}

const ethID = 60
const usdcEthID = 60001
const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

function setup () {
  app.user = makeUser([
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
    makeAsset(usdcEthID, 'usdc.eth', {
      name: 'USDC',
      unitInfo: makeUnitInfo('USDC', 1e6),
      assetClass: 'Cash',
      wallet: makeWallet(usdcEthID, { balance: bal(2400e6) }),
      token: { networkID: ethID, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
    } as Partial<SupportedAsset>)
  ], { [ethID]: 3000, [usdcEthID]: 1 })
  app.prepareTickerAssets()
}

async function show (ui: JSX.Element) {
  await act(async () => { render(ui) })
  // Let the reads the page starts settle.
  await act(async () => { await Promise.resolve() })
}

const text = () => document.body.textContent ?? ''
const reads = (path: string) => vi.mocked(getJSON).mock.calls.filter(c => c[0] === path).length

beforeAll(async () => {
  await loadLocale('en-US', 'desktop-earn-test', true)
})

beforeEach(() => {
  vi.mocked(getJSON).mockClear()
  replies = { '/api/rhea/rates': RATES, '/api/rhea/markets': POOLS, '/api/rhea/account': { ok: true, account: { admission: { open: true } } } }
  resetApp()
  app.loadPage = vi.fn() as any
  setup()
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

describe('the Earn page before the first time', () => {
  it('reads public rates and the pool, never the lending account', async () => {
    applyNoLending()
    await show(<Earn />)
    expect(screen.getByRole('heading', { name: 'Earn interest on your idle cash' })).toBeInTheDocument()
    expect(reads('/api/rhea/rates')).toBe(1)
    expect(reads('/api/rhea/markets')).toBe(1)
    expect(reads('/api/rhea/account')).toBe(0)
    expect(screen.getByText('Where you can earn')).toBeInTheDocument()
    expect(screen.getByText('What can go wrong')).toBeInTheDocument()
    // Add money offers dollar balances only.
    expect(screen.getByText('You can lend the USDC and USDT you hold, on any network. Caribou swaps them for the one you pick on the way in.')).toBeInTheDocument()
    expect(screen.queryByText(/most coins/)).toBeNull()
  })

  it('opens Add money for the coin picked', async () => {
    applyNoLending()
    await show(<Earn />)
    // The chart's months are buttons that show their figures; besides them
    // there are the jump to what can go wrong, and the buttons that open Add
    // money.
    const labels = screen.getAllByRole('button').filter(b => !b.classList.contains('earn-bar')).map(b => b.textContent)
    expect(labels).toContain('Start earning')
    expect(labels).toContain("What's the catch?")
    expect(labels.filter(l => l !== 'Start earning' && l !== "What's the catch?" && l !== 'Start' && l !== 'USDC' && l !== 'USDT')).toEqual([])
    const setForm = vi.fn()
    app.setForm = setForm
    fireEvent.click(screen.getByText('Start earning'))
    expect(setForm).toHaveBeenCalledWith({ form: 'addmoney', data: { ticker: expect.any(String) } })
  })

  it('names RHEA Finance and links its terms and privacy policy', async () => {
    applyNoLending()
    await show(<Earn />)
    expect(text()).toContain('The lending pool is run by RHEA Finance')
    expect(screen.getByRole('link', { name: "RHEA Finance's terms" }).getAttribute('href')).toBe(RHEA_TERMS_URL)
    expect(screen.getByRole('link', { name: 'Privacy policy' }).getAttribute('href')).toBe(RHEA_PRIVACY_URL)
    expect(text()).not.toMatch(/agree/i)
  })
})

describe('the Earn page with money lent', () => {
  const lent = () => applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])

  it('opens Add money from the title row and the coin row', async () => {
    lent()
    await show(<Earn />)
    const setForm = vi.fn()
    app.setForm = setForm
    fireEvent.click(screen.getByText('Add money'))
    fireEvent.click(screen.getByText('Add'))
    expect(setForm.mock.calls).toEqual([[{ form: 'addmoney', data: { ticker: 'USDC' } }], [{ form: 'addmoney', data: { ticker: 'USDC' } }]])
  })

  it('shows the interest, the money lent and the rate', async () => {
    // Five minutes after the reading, so that it is current.
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse('2026-12-16T12:05:00Z') })
    lent()
    await show(<Earn />)
    expect(screen.getByRole('heading', { name: 'Earn' })).toBeInTheDocument()
    expect(screen.getAllByText('Interest so far').length).toBeGreaterThan(0)
    expect(screen.getByText("An estimate between readings, at today's rate.")).toBeInTheDocument()
    expect(screen.getByText('Making about $0.63 a day, $18 a month')).toBeInTheDocument()
    expect(screen.getByText("at today's rate").className).toContain('grey')
    expect(text()).toContain('$2,549.52')
    expect(reads('/api/rhea/account')).toBe(1)
  })

  it('keeps the money lent when rates fail', async () => {
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    lent()
    await show(<Earn />)
    expect(text()).toContain('$2,549.52')
    expect(text()).toContain("Can't load today's rate")
    expect(text()).toContain("This doesn't change your balance.")
  })

  it('says earlier activity it cannot confirm holds take-outs, and shows the balance', async () => {
    replies['/api/rhea/account'] = { ok: true, account: { admission: { open: false, reasons: ['an internal reason'], codes: ['gap'] } } }
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
    await show(<Earn />)
    expect(screen.getByText('Checking earlier activity')).toBeInTheDocument()
    expect(text()).toContain("Caribou found earlier activity on this lending account that it can't confirm, possibly from another device using your recovery phrase. Money can be taken out once nothing has changed for about twelve minutes. Your balance is shown as usual.")
    expect(text()).toContain('$2,549.52')
    expect(text()).not.toContain('Being checked')
    expect(text()).not.toContain('an internal reason')
  })

  it('reads a found account about once a minute while its checks are under way', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    replies['/api/rhea/account'] = { ok: true, account: { admission: { open: false, reasons: ['an internal reason'], codes: ['window'] } } }
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { found: true, interestSince: T0, started: T0 })])
    await show(<Earn />)
    expect(screen.getByText('Found $2,549.52 earning interest')).toBeInTheDocument()
    expect(text()).not.toContain('an internal reason')
    expect(reads('/api/rhea/account')).toBe(1)
    await act(async () => { vi.advanceTimersByTime(ACCOUNT_POLL_MS) })
    expect(reads('/api/rhea/account')).toBe(2)

    // Once money can be taken out the card goes and the reads stop.
    replies['/api/rhea/account'] = { ok: true, account: { admission: { open: true, reasons: [], codes: [] } } }
    await act(async () => { vi.advanceTimersByTime(ACCOUNT_POLL_MS) })
    expect(reads('/api/rhea/account')).toBe(3)
    expect(screen.queryByText('Found $2,549.52 earning interest')).toBeNull()
    expect(text()).toContain("Interest from before December 16 can't be shown.")
    await act(async () => { vi.advanceTimersByTime(3 * ACCOUNT_POLL_MS) })
    expect(reads('/api/rhea/account')).toBe(3)
  })
})

describe('the pool', () => {
  it('is read again every five minutes while the page is open, with the rates', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
    await show(<Earn />)
    expect(reads('/api/rhea/markets')).toBe(1)
    expect(reads('/api/rhea/rates')).toBe(1)
    await act(async () => { vi.advanceTimersByTime(POOL_POLL_MS) })
    expect(reads('/api/rhea/markets')).toBe(2)
    expect(reads('/api/rhea/rates')).toBe(2)
    cleanup()
    await act(async () => { vi.advanceTimersByTime(3 * POOL_POLL_MS) })
    expect(reads('/api/rhea/markets')).toBe(2)
  })
})

describe('the page\'s clock', () => {
  const MAKING = 'Making about $0.63 a day, $18 a month'
  const lent = () => applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
  const reducedMotion = (on: boolean) => {
    window.matchMedia = vi.fn((q: string) => ({ matches: on && q.includes('reduce'), media: q, addEventListener () {}, removeEventListener () {} })) as any
  }
  afterEach(() => { reducedMotion(false) })

  // A reading five minutes old, and the page left open.
  async function open () {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'], now: Date.parse('2026-12-16T12:05:00Z') })
    await show(<Earn />)
    expect(text()).toContain(MAKING)
  }

  it('ages a reading out with reduced motion', async () => {
    reducedMotion(true)
    lent()
    await open()
    await act(async () => { vi.advanceTimersByTime(9 * 60_000) })
    expect(text()).toContain(MAKING)
    await act(async () => { vi.advanceTimersByTime(2 * 60_000) })
    expect(text()).not.toContain(MAKING)
    expect(text()).not.toContain("An estimate between readings, at today's rate.")
    expect(text()).toMatch(/As of the last reading, .* ago\./)
  })

  it('ages a reading out when the interest isn\'t known', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { interestAllPeriods: { status: 'unknown' } })])
    await open()
    await act(async () => { vi.advanceTimersByTime(11 * 60_000) })
    expect(text()).not.toContain(MAKING)
  })

  it('checks again when the tab is shown', async () => {
    reducedMotion(true)
    lent()
    await open()
    // A hidden tab may run no timers: the clock jumps without a tick.
    vi.setSystemTime(Date.parse('2026-12-16T12:30:00Z'))
    expect(text()).toContain(MAKING)
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(text()).not.toContain(MAKING)
  })

  it('forgets a pool read once it is old after failed reads', async () => {
    lent()
    await open()
    replies['/api/rhea/markets'] = { ok: false, msg: 'down' }
    await act(async () => { vi.advanceTimersByTime(POOL_POLL_MS) })
    expect(lending.pools).not.toBeNull()
    await act(async () => { vi.advanceTimersByTime(2 * POOL_POLL_MS + CLOCK_MS) })
    expect(lending.pools).toBeNull()
  })
})

describe('the lending account, with the page open', () => {
  it('isn\'t read while the records can\'t be read', async () => {
    applyLending(null)
    await show(<Earn />)
    expect(reads('/api/rhea/account')).toBe(0)
  })

  it('isn\'t read while a lookup is pending, nor when it ends with none', async () => {
    applyLookup()
    await show(<Earn />)
    expect(text()).toContain('Still looking for lent money')
    await act(async () => { applyNoLending() })
    await act(async () => { await Promise.resolve() })
    expect(reads('/api/rhea/account')).toBe(0)
  })

  it('is read once a pending lookup finds an account', async () => {
    applyLookup()
    await show(<Earn />)
    expect(reads('/api/rhea/account')).toBe(0)
    await act(async () => { applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)]) })
    await act(async () => { await Promise.resolve() })
    expect(reads('/api/rhea/account')).toBe(1)
  })
})

describe('the rate chart', () => {
  it('draws a bounded grid whatever a month says', async () => {
    replies['/api/rhea/rates'] = { ok: true, rates: { markets: [{ ...RATES.rates.markets[0], months: [{ month: '2026-10', growth: { rate: 1e12, per1000: 1e15 } }, { month: '2026-11', growth: { rate: 0.0952 } }] }] } }
    applyNoLending()
    await show(<Earn />)
    const lines = document.querySelectorAll('.earn-grid').length
    expect(lines).toBeGreaterThan(1)
    expect(lines).toBeLessThanOrEqual(6)
  })
})

describe('negative interest', () => {
  it('is shown plainly, not in green', async () => {
    // Five minutes after the reading: the counter has run a little.
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse('2026-12-16T12:05:00Z') })
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { interestAllPeriods: lendingAmount(-3.2) })])
    await show(<Earn />)
    const counter = document.querySelector('.cash-numeral') as HTMLElement
    // A plain amount: no running digits after the cents.
    expect(counter.textContent).toMatch(/^−\$3\.\d\d$/)
    expect(counter.className).not.toContain('accent-green')
    const cell = screen.getByText('−$3.20', { selector: 'td' })
    expect(cell.className).not.toContain('accent-green')
  })
})

describe('the way to Earn', () => {
  it('is in the sidebar', async () => {
    render(<Sidebar />)
    fireEvent.click(screen.getByText('Earn'))
    expect(app.loadPage).toHaveBeenCalledWith('earn')
  })

  it('is the earning figure beside the total', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
    await show(<PortfolioTotals totals={app.portfolioTotals()} />)
    fireEvent.click(screen.getByRole('button', { name: /Earning/ }))
    expect(app.loadPage).toHaveBeenCalledWith('earn')
  })

  it('is the earning part of Cash', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
    await show(<Cash />)
    fireEvent.click(screen.getByRole('button', { name: "See what it's making" }))
    expect(app.loadPage).toHaveBeenCalledWith('earn')
  })

  it('is not a lending entry under Recent on Cash, which opens its details', async () => {
    replies['/api/rhea/ops'] = {
      ok: true,
      ops: [{
        id: 'w1', kind: 'withdraw', state: 'WITHDRAWN', outcome: 'done', tokenID: USDC_TOKEN, walletAssetID: ethID, tokenDecimals: 6,
        amount: '100000000', walletAtoms: '99000000', createdAt: '2026-12-10T10:00:00Z', endedAt: '2026-12-10T10:05:00Z', leg: { depositAddress: 'near-w1' }
      }]
    }
    const setForm = vi.fn()
    app.setForm = setForm
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
    await show(<Cash />)
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    const rows = document.querySelectorAll('.activity-row[role="button"]')
    expect(rows).toHaveLength(1)
    fireEvent.click(rows[0])
    expect(app.loadPage).not.toHaveBeenCalledWith('earn')
    expect(setForm).toHaveBeenCalledWith({ form: 'opdetail', data: { opID: 'w1' } })
  })

  it('is the idle card of Cash', async () => {
    applyNoLending()
    await show(<Cash />)
    fireEvent.click(screen.getByRole('button', { name: 'Earn interest' }))
    expect(app.loadPage).toHaveBeenCalledWith('earn')
  })

  it('follows the idle line of a coin', async () => {
    applyNoLending()
    // The line uses only the rates this session has read.
    await act(async () => { await lending.fetchRates() })
    await show(<Asset ticker='USDC' />)
    fireEvent.click(screen.getByRole('button', { name: 'Earn interest' }))
    expect(app.loadPage).toHaveBeenCalledWith('earn')
  })

  it('is the earning row of a coin', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
    await show(<Asset ticker='USDC' />)
    const section = screen.getByText('EARNING INTEREST').parentElement as HTMLElement
    fireEvent.click(section.querySelector('[role="link"]') as HTMLElement)
    expect(app.loadPage).toHaveBeenCalledWith('earn')
  })
})

describe('taking money out from the Earn page', () => {
  it('opens Take out from the title row and the coin row', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
    await show(<Earn />)
    const setForm = vi.fn()
    app.setForm = setForm
    for (const b of screen.getAllByRole('button', { name: 'Take out' })) fireEvent.click(b)
    expect(setForm.mock.calls).toEqual([[{ form: 'takeout', data: { ticker: 'USDC' } }], [{ form: 'takeout', data: { ticker: 'USDC' } }]])
  })

  it('offers to lend or send money that arrived without earning', async () => {
    applyLending([makeMarket('USDC', 2549.52, 25, 2574.52)])
    await show(<Earn />)
    const setForm = vi.fn()
    app.setForm = setForm
    fireEvent.click(screen.getByRole('button', { name: 'Lend it' }))
    fireEvent.click(screen.getByRole('button', { name: 'Send it to your wallet' }))
    const tokenID = setForm.mock.calls[0][0].data.tokenID
    expect(setForm.mock.calls).toEqual([[{ form: 'unlent', data: { tokenID, mode: 'lend' } }], [{ form: 'unlent', data: { tokenID, mode: 'send' } }]])
  })

  it('shows no Take out and no rows for a leftover below one cent', async () => {
    applyLending([makeMarket('USDC', 0.004, 0, 0.004)])
    await show(<Earn />)
    expect(screen.queryByRole('button', { name: 'Take out' })).toBeNull()
    expect(screen.getByRole('heading', { name: 'Earn interest on your idle cash' })).toBeInTheDocument()
  })

  it('shows Cash with a leftover below one cent as with nothing lent', async () => {
    applyLending([makeMarket('USDC', 0.004, 0, 0.004)])
    await show(<Cash />)
    // The idle card, and no split, "since" line or "See what it's making".
    expect(screen.getByRole('button', { name: 'Earn interest' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: "See what it's making" })).toBeNull()
    expect(screen.queryByText('Earning interest')).toBeNull()
    expect(text()).not.toMatch(/since/)
    // No "Lent out" row, and nothing under a cent.
    expect(screen.queryByText('Lent out')).toBeNull()
    expect(text()).not.toContain('less than $0.01')
  })
})

// held is an answer the test gives when it chooses.
function held<T> () {
  let settle: (v: T) => void = () => {}
  const p = new Promise<T>(resolve => { settle = resolve })
  return { p, settle }
}

const loadingStatus = () => screen.getAllByRole('status').filter(s => s.textContent === "Loading today's rates...")

describe('rates still to come', () => {
  it('says so on the first-time page, holds the table\'s place, then shows them', async () => {
    const rates = held<unknown>()
    replies['/api/rhea/rates'] = rates.p
    applyNoLending()
    await show(<Earn />)
    // One status, read once: its spinner is hidden.
    expect(loadingStatus()).toHaveLength(1)
    expect(loadingStatus()[0].querySelector('.spinner-circle')?.getAttribute('aria-hidden')).toBe('true')
    expect(loadingStatus()[0].closest('section')?.className).toContain('earn-hero-loading')
    expect(screen.queryByText('Start earning')).toBeNull()
    expect(screen.queryByRole('slider')).toBeNull()
    expect(screen.queryByText('Where you can earn')).toBeNull()
    expect(document.querySelector('.earn-offers-space')).not.toBeNull()
    expect(screen.getByText('How it works')).toBeInTheDocument()
    expect(text()).not.toContain("What it could make shows once today's rates load.")
    await act(async () => { rates.settle(RATES) })
    expect(screen.queryByText("Loading today's rates...")).toBeNull()
    expect(document.querySelector('.earn-offers-space')).toBeNull()
    expect(screen.getByText('Where you can earn')).toBeInTheDocument()
    expect(screen.getByText('Start earning')).toBeInTheDocument()
  })

  it('shows what it shows today when they fail', async () => {
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    applyNoLending()
    await show(<Earn />)
    expect(screen.queryByText("Loading today's rates...")).toBeNull()
    expect(document.querySelector('.earn-offers-space')).toBeNull()
    expect(text()).toContain("What it could make shows once today's rates load.")
    expect(screen.getByText('Start earning')).toBeInTheDocument()
  })

  it('says so on the held page, beside the figures, and in the rate cells', async () => {
    const rates = held<unknown>()
    replies['/api/rhea/rates'] = rates.p
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
    await show(<Earn />)
    expect(loadingStatus()).toHaveLength(1)
    expect(loadingStatus()[0].className).toContain('earn-rates-loading')
    expect(text()).toContain('$2,549.52')
    const row = screen.getByText('USDC', { selector: '.demi' }).closest('tr')!
    const cells = row.querySelectorAll('td')
    expect(cells[1].querySelector('.spinner-10')).not.toBeNull()
    expect(cells[2].querySelector('.spinner-10')).not.toBeNull()
    expect(cells[1].textContent).toBe('')
    await act(async () => { rates.settle(RATES) })
    expect(screen.queryByText("Loading today's rates...")).toBeNull()
    expect(row.querySelector('.spinner-10')).toBeNull()
    expect(screen.getByText('USDC is paying')).toBeInTheDocument()
  })

  it('shows the dash in the rate cells when they fail', async () => {
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
    await show(<Earn />)
    expect(screen.queryByText("Loading today's rates...")).toBeNull()
    const row = screen.getByText('USDC', { selector: '.demi' }).closest('tr')!
    expect(row.querySelectorAll('td')[1].textContent).toBe('—')
  })
})

describe('figures being checked', () => {
  const checking = () => applyLending([makeMarket('USDC', 2549.52, 0, null, {
    lent: lendingAmount(2549.52, 'checking'), interestAllPeriods: { status: 'unknown' }
  })], { checking: true })

  it('show loading on the held page, in grey, where the figures go', async () => {
    checking()
    await show(<Earn />)
    const note = screen.getByText('Being checked')
    expect(note.className).toContain('grey')
    expect(note.className).not.toContain('warncolor')
    const amount = note.previousElementSibling!
    expect(amount.querySelector('.spinner-20')).not.toBeNull()
    expect(amount.textContent).toBe('')
    const counter = document.querySelector('.cash-numeral.grey')!
    expect(counter.querySelector('.spinner-20')).not.toBeNull()
    expect(counter.textContent).toBe('')
  })

  it('show a spinner before the words on Cash', async () => {
    checking()
    await show(<Cash />)
    const note = screen.getByText('Being checked')
    expect(note.querySelector('.spinner-10')?.getAttribute('aria-hidden')).toBe('true')
  })

  it('come with a notice from the start of a transfer', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse(T0) })
    replies['/api/rhea/ops'] = {
      ok: true,
      ops: [{
        id: 'op1', kind: 'supply', state: 'DEPOSIT_SENT', outcome: 'active', tokenID: USDC_TOKEN, walletAssetID: usdcEthID,
        tokenDecimals: 6, walletAtoms: '30000000', createdAt: new Date(Date.parse(T0) - 120_000).toISOString(), leg: { depositAddress: '0xd' }
      }]
    }
    checking()
    lending.loadOps()
    await show(<Earn />)
    const title = await screen.findByText('Lending $30.00')
    const notice = title.closest('.earn-notice')!
    expect(notice.getAttribute('role')).toBe('status')
    expect(notice.querySelector('.earn-notice-icon .spinner-circle')?.getAttribute('aria-hidden')).toBe('true')
    expect(notice.textContent).toContain('It started 2 minutes ago. This usually takes a few minutes, and the figures here update when it finishes.')
    // Its one button opens the transfer's details.
    const setForm = vi.fn()
    app.setForm = setForm
    fireEvent.click(within(notice as HTMLElement).getByRole('button', { name: 'See details' }))
    expect(setForm.mock.calls).toEqual([[{ form: 'opdetail', data: { opID: 'op1' } }]])
  })
})
