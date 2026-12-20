import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { SupportedAsset } from '@caribou/shared/registry'
import { getJSON, postJSON } from '@caribou/shared/http'
import { RHEA_PRIVACY_URL, RHEA_TERMS_URL } from '@caribou/shared/earnPage'
import { lending } from '@caribou/shared/lending'
import {
  applyLending, applyLookup, lendingAmount, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp
} from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import { Layer } from '../nav'
import Earn, { counterSize } from './Earn'
import Cash from './Cash'
import Portfolio from './Portfolio'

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

// pools is the pool reply with free whole USDC in the pool.
const pools = (free = 1183400, over: Record<string, unknown> = {}) => ({
  ok: true,
  markets: {
    contractMode: 'Running',
    markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN, decimals: 6, availableLiquidity: String(free * 1e6), canDeposit: true, canWithdraw: true, ...over }]
  }
})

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

let nav: ReturnType<typeof fakeNav>

async function show (ui: JSX.Element) {
  await act(async () => { render(<WithNav nav={nav}>{ui}</WithNav>) })
  // Let the reads the screen starts settle.
  await act(async () => { await Promise.resolve() })
}

const text = () => document.body.textContent ?? ''
const reads = (path: string) => vi.mocked(getJSON).mock.calls.filter(c => c[0] === path).length
const lent = (unlent = 0) => applyLending([makeMarket('USDC', 2549.52, unlent, 2549.52 + unlent)])

// notice is the notice with the title given.
const notice = (title: string | RegExp) => screen.getByText(title).closest('.earn-notice') as HTMLElement

// opens clicks a button and checks that it opens the layer given, and
// nothing else.
function opens (button: HTMLElement, layer: Layer) {
  vi.mocked(nav.push).mockClear()
  fireEvent.click(button)
  expect(vi.mocked(nav.push).mock.calls).toEqual([[layer]])
}

beforeAll(async () => {
  await loadLocale('en-US', 'mobile-earn-test', true)
})

beforeEach(() => {
  vi.mocked(getJSON).mockClear()
  vi.mocked(postJSON).mockClear()
  replies = { '/api/rhea/rates': RATES, '/api/rhea/markets': pools(), '/api/rhea/account': { ok: true, account: { admission: { open: true } } } }
  resetApp()
  setup()
  nav = fakeNav(vi.fn)
  app.setForm = vi.fn() as any
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  // No button of the screen moves money or opens a desktop form.
  expect(app.setForm).not.toHaveBeenCalled()
  expect(vi.mocked(postJSON).mock.calls.filter(c => String(c[0]).startsWith('/api/rhea'))).toEqual([])
})

describe('the Earn screen before the first time', () => {
  it('reads public rates and the pool, never the lending account', async () => {
    await show(<Earn />)
    expect(screen.getByRole('heading', { name: 'Earn interest on your idle cash' })).toBeInTheDocument()
    expect(reads('/api/rhea/rates')).toBe(1)
    expect(reads('/api/rhea/markets')).toBe(1)
    expect(reads('/api/rhea/account')).toBe(0)
  })

  it('says what the idle cash could make, and lists where it can earn', async () => {
    await show(<Earn />)
    expect(screen.getByText('Your idle cash could make')).toBeInTheDocument()
    expect(screen.getByRole('slider').getAttribute('id')).toBe('earn-amount')
    expect(screen.getByText('If you lend')).toBeInTheDocument()
    expect(screen.getByText('USDC is paying')).toBeInTheDocument()
    const offers = screen.getByRole('region', { name: 'Where you can earn' })
    expect(within(offers).getByText('Lent to borrowers')).toBeInTheDocument()
    expect(within(offers).getByText('Rate now')).toBeInTheDocument()
    expect(within(offers).getByText('You have idle')).toBeInTheDocument()
    expect(within(offers).getByText('Could make')).toBeInTheDocument()
  })

  it('opens adding money for the coin from Start earning and from a coin\'s Start', async () => {
    await show(<Earn />)
    opens(screen.getByRole('button', { name: 'Start earning' }), { kind: 'addMoney', ticker: 'USDC' })
    opens(screen.getByRole('button', { name: 'Start' }), { kind: 'addMoney', ticker: 'USDC' })
  })

  it('names RHEA Finance and links its terms and privacy policy', async () => {
    await show(<Earn />)
    expect(screen.getByRole('link', { name: "RHEA Finance's terms" }).getAttribute('href')).toBe(RHEA_TERMS_URL)
    expect(screen.getByRole('link', { name: 'Privacy policy' }).getAttribute('href')).toBe(RHEA_PRIVACY_URL)
  })

  it('says it is still looking for lent money after a restore', async () => {
    applyLookup()
    await show(<Earn />)
    expect(notice('Still looking for lent money').getAttribute('role')).toBe('status')
  })

  it('says when no new money can be lent, and disables Start', async () => {
    replies['/api/rhea/markets'] = { ...pools(), markets: { ...pools().markets, contractMode: 'Paused' } }
    await show(<Earn />)
    expect(notice('No new money can be lent right now')).toBeInTheDocument()
    expect(screen.getByText('Not taking new money right now')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Start' })).toHaveProperty('disabled', true)
    expect(screen.getByRole('button', { name: 'Start earning' })).toHaveProperty('disabled', true)
  })

  it('says when today\'s rate can\'t be loaded', async () => {
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    await show(<Earn />)
    expect(notice("Can't load today's rate")).toBeInTheDocument()
  })
})

describe('the Earn screen with money lent', () => {
  it('shows the interest, the money lent and the rate', async () => {
    // Five minutes after the reading, so that it is current.
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse('2026-12-16T12:05:00Z') })
    lent()
    await show(<Earn />)
    expect(screen.getAllByText('Interest so far').length).toBeGreaterThan(0)
    expect(screen.getByText("An estimate between readings, at today's rate.")).toBeInTheDocument()
    expect(screen.getByText('Making about $0.63 a day, $18 a month')).toBeInTheDocument()
    expect(screen.getByText('Lent out, interest included')).toBeInTheDocument()
    expect(text()).toContain('$2,549.52')
    expect(screen.getByRole('region', { name: 'The rate this year' })).toBeInTheDocument()
    expect(reads('/api/rhea/account')).toBe(1)
  })

  it('opens adding money and taking out for the coin from Add money, Take out and a coin row\'s buttons', async () => {
    lent()
    await show(<Earn />)
    opens(screen.getByRole('button', { name: 'Add money' }), { kind: 'addMoney', ticker: 'USDC' })
    const takeOuts = screen.getAllByRole('button', { name: 'Take out' })
    expect(takeOuts).toHaveLength(2)
    for (const b of takeOuts) opens(b, { kind: 'takeOut', ticker: 'USDC' })
    opens(screen.getByRole('button', { name: 'Add' }), { kind: 'addMoney', ticker: 'USDC' })
    opens(screen.getByRole('button', { name: 'Put it to work' }), { kind: 'addMoney', ticker: 'USDC' })
  })

  it('keeps Add money and Take out side by side', async () => {
    lent()
    await show(<Earn />)
    const add = screen.getByRole('button', { name: 'Add money' })
    expect(add.parentElement?.className).toBe('btn-row')
    expect(add.parentElement?.lastElementChild?.textContent).toBe('Take out')
  })

  it('shows no Take out and no rows for a leftover below one cent', async () => {
    applyLending([makeMarket('USDC', 0.004, 0, 0.004)])
    await show(<Earn />)
    expect(screen.queryByRole('button', { name: 'Take out' })).toBeNull()
    expect(screen.getByRole('heading', { name: 'Earn interest on your idle cash' })).toBeInTheDocument()
  })

  it('offers no Take out while nothing is lent', async () => {
    applyLending([makeMarket('USDC', 0, 25, 25)])
    await show(<Earn />)
    expect(screen.getByRole('button', { name: 'Add money' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Take out' })).toBeNull()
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

  it('says once that interest from before a found account\'s start can\'t be shown', async () => {
    const found = () => applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { found: true, interestSince: T0, started: T0 })])
    const line = "Interest from before December 16 can't be shown."
    replies['/api/rhea/account'] = { ok: true, account: { admission: { open: false, reasons: [], codes: ['window'] } } }
    found()
    await show(<Earn />)
    // While its checks are under way the found notice says it, the counter
    // doesn't.
    expect(notice('Found $2,549.52 earning interest').textContent).toContain(line)
    expect(text().split(line).length - 1).toBe(1)
    cleanup()
    replies['/api/rhea/account'] = { ok: true, account: { admission: { open: true, reasons: [], codes: [] } } }
    found()
    await show(<Earn />)
    expect(screen.getByText(line).className).toBe('hero-sub earn-balance')
  })

  it('opens the sections of Good to know in place', async () => {
    lent()
    await show(<Earn />)
    const good = screen.getByRole('region', { name: 'Good to know' })
    expect(within(good).getAllByRole('group')).toHaveLength(3)
    expect(within(good).getByText('What can go wrong')).toBeInTheDocument()
  })
})

describe('the counter', () => {
  it('keeps 48 px while it fits, and shrinks by its length', () => {
    // Glyphs are 0.48 em with the letter spacing; running digits half that.
    expect(counterSize('$22,513.02', '7302')).toBe('min(48px, calc((100vw - var(--gutter) * 2 - 40px) / 5.76))')
    expect(counterSize('$1,234,567.89', '')).toBe('min(48px, calc((100vw - var(--gutter) * 2 - 40px) / 6.24))')
  })

  it('runs its size from the figure shown', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse('2026-12-16T12:05:00Z') })
    lent()
    await show(<Earn />)
    const counter = document.querySelector('.earn-counter') as HTMLElement
    const tail = counter.querySelector('.earn-tail')?.textContent ?? ''
    const cents = (counter.textContent ?? '').slice(0, -tail.length || undefined)
    expect(tail.length).toBeGreaterThan(0)
    expect(counter.style.fontSize).toBe(counterSize(cents, tail))
  })
})

describe('a notice with buttons', () => {
  // buttons are a notice's buttons, stacked full width at the thumb's size.
  const buttons = (n: HTMLElement) => {
    const bs = within(n).getAllByRole('button')
    for (const b of bs) expect(b.className).toBe('btn secondary earn-act')
    expect(bs[0].parentElement?.className).toBe('earn-notice-acts')
    return bs
  }

  it('offers to lend or send money that arrived without earning', async () => {
    lent(25)
    await show(<Earn />)
    const n = notice("$25.00 arrived but didn't start earning")
    expect(n.getAttribute('role')).toBe('alert')
    const bs = buttons(n)
    expect(bs.map(b => b.textContent)).toEqual(['Lend it', 'Send it to your wallet'])
    opens(bs[0], { kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' })
    opens(bs[1], { kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
  })

  it('offers to take out or send a coin Caribou doesn\'t lend', async () => {
    applyLending([
      makeMarket('USDC', 2549.52, 0, 2549.52),
      makeMarket('NEAR', 12, 3, 15, { fiatTicker: 'NEAR' })
    ])
    await show(<Earn />)
    const n = notice('12 NEAR lent and 3 NEAR not earning in your lending account')
    expect(within(n).getByText("Caribou doesn't lend this coin. It can be taken out or sent to your wallet.")).toBeInTheDocument()
    const bs = buttons(n)
    expect(bs.map(b => b.textContent)).toEqual(['Take out', 'Send it to your wallet'])
    opens(bs[0], { kind: 'takeOut', ticker: 'NEAR', all: undefined })
    opens(bs[1], { kind: 'unlent', tokenID: 'NEAR', mode: 'send' })
    // The figures say they count cash only.
    expect(screen.getByText('Cash lent out, interest included')).toBeInTheDocument()
    expect(screen.getAllByText('Interest so far on cash').length).toBeGreaterThan(0)
  })

  it('offers to take out what the pool lets out when part of it is free', async () => {
    replies['/api/rhea/markets'] = pools(100)
    lent()
    await show(<Earn />)
    const n = notice('Only about $100.00 in USDC is free in the pool right now')
    const bs = buttons(n)
    expect(bs.map(b => b.textContent)).toEqual(['Take out what you can'])
    opens(bs[0], { kind: 'takeOut', ticker: 'USDC', all: true })
  })
})

describe('a notice without buttons', () => {
  it('says when nobody can take a coin out', async () => {
    replies['/api/rhea/markets'] = pools(1183400, { canWithdraw: false })
    lent()
    await show(<Earn />)
    const n = notice('Nobody can take USDC out right now')
    expect(n.getAttribute('role')).toBe('alert')
    expect(within(n).queryByRole('button')).toBeNull()
  })

  it('says when none of the pool is free', async () => {
    replies['/api/rhea/markets'] = pools(0)
    lent()
    await show(<Earn />)
    expect(within(notice('No USDC is free in the pool right now')).queryByRole('button')).toBeNull()
  })
})

describe('the interest so far', () => {
  // $100 lent in USDC with $5 of interest, and USDT taken out in full with
  // $25 recorded.
  const both = () => applyLending([
    makeMarket('USDC', 100, 0, 100, { interestAllPeriods: lendingAmount(5), interestThisPeriod: lendingAmount(5) }),
    makeMarket('USDT', 0, 0, 0, { interestAllPeriods: lendingAmount(25), interestThisPeriod: lendingAmount(0), interestInBalance: lendingAmount(0) })
  ])

  it('is $30.00 on the Portfolio card, on Cash and on Earn', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse('2026-12-16T12:05:00Z') })
    app.user.assets[60002] = makeAsset(60002, 'usdt.eth', {
      name: 'USDT',
      unitInfo: makeUnitInfo('USDT', 1e6),
      assetClass: 'Cash',
      token: { networkID: ethID, name: 'USDT', unitInfo: makeUnitInfo('USDT', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
    } as Partial<SupportedAsset>)
    app.user.fiatRates[60002] = 1
    app.user.tickerRates = { ...app.user.tickerRates, USDT: 1 }
    app.prepareTickerAssets()
    both()
    await show(<Portfolio />)
    expect(screen.getByText('Earn').closest('button')?.textContent).toContain('+$30.00interest')
    cleanup()
    await show(<Cash />)
    expect(text()).toContain('+$30.00 so far')
    cleanup()
    await show(<Earn />)
    expect((document.querySelector('.earn-counter') as HTMLElement).textContent).toMatch(/^\$30\.00/)
  })
})

describe('the Earn card with a coin that isn\'t cash', () => {
  it('says the interest is on cash', async () => {
    applyLending([makeMarket('USDC', 2549.52, 0, 2549.52), makeMarket('NEAR', 12, 0, 12, { fiatTicker: 'NEAR' })])
    await show(<Portfolio />)
    const card = screen.getByText('Earn').closest('button') as HTMLElement
    expect(within(card).getByText('interest on cash')).toBeInTheDocument()
  })
})

describe('the Earn card with nothing lent', () => {
  it('says what isn\'t earning, with no rate, and opens Earn', async () => {
    await act(async () => { await lending.fetchRates() })
    applyLending([makeMarket('USDC', 0, 25, 25)])
    await show(<Portfolio />)
    const card = screen.getByText('Earn').closest('button') as HTMLElement
    expect(within(card).getByText('$25.00 not earning')).toBeInTheDocument()
    expect(card.textContent).not.toContain('%')
    fireEvent.click(card)
    expect(nav.push.mock.calls).toEqual([[{ kind: 'earn' }]])
  })
})

describe('the way to Earn', () => {
  it('is the Earn card of Portfolio before lending is in use, with no figure', async () => {
    await show(<Portfolio />)
    const card = screen.getByText('Interest on your idle cash').closest('button') as HTMLElement
    expect(card.textContent).toBe('EarnInterest on your idle cash')
    fireEvent.click(card)
    expect(nav.push.mock.calls).toEqual([[{ kind: 'earn' }]])
    // The Portfolio reads no rates for it.
    expect(reads('/api/rhea/rates')).toBe(0)
  })

  it('is the Earn card of Portfolio with money lent', async () => {
    lent()
    await show(<Portfolio />)
    fireEvent.click(screen.getByText('Earn').closest('button') as HTMLElement)
    expect(nav.push.mock.calls).toEqual([[{ kind: 'earn' }]])
  })

  it('is the idle card of Cash when nothing is lent', async () => {
    await show(<Cash />)
    fireEvent.click(screen.getByRole('button', { name: 'Earn interest' }))
    expect(nav.push.mock.calls).toEqual([[{ kind: 'earn' }]])
  })

  it('is not a lending entry under Recent on Cash, which opens its details', async () => {
    replies['/api/rhea/ops'] = {
      ok: true,
      ops: [{
        id: 'w1', kind: 'withdraw', state: 'WITHDRAWN', outcome: 'done', tokenID: USDC_TOKEN, walletAssetID: ethID, tokenDecimals: 6,
        amount: '100000000', walletAtoms: '99000000', createdAt: '2026-12-10T10:00:00Z', endedAt: '2026-12-10T10:05:00Z', leg: { depositAddress: 'near-w1' }
      }]
    }
    lent()
    await show(<Cash />)
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    const recent = screen.getByRole('region', { name: 'Recent' })
    const rows = within(recent).getAllByRole('button').filter(b => b.className.includes('row'))
    expect(rows).toHaveLength(1)
    fireEvent.click(rows[0])
    expect(nav.push.mock.calls).toEqual([[{ kind: 'opDetail', opID: 'w1' }]])
  })

  it('is the split of Cash and its lending row with money lent', async () => {
    lent()
    await show(<Cash />)
    fireEvent.click(screen.getByRole('button', { name: "See what it's making" }))
    const row = screen.getAllByText('USDC').map(e => e.closest('button')).find(b => b?.className === 'row tappable' && b.textContent?.includes('Earning'))
    expect(row).toBeTruthy()
    fireEvent.click(row as HTMLElement)
    expect(nav.push.mock.calls).toEqual([[{ kind: 'earn' }], [{ kind: 'earn' }]])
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
  it('says so on the first-time screen, holds the rate panel\'s and the offers\' place, then shows them', async () => {
    const rates = held<unknown>()
    replies['/api/rhea/rates'] = rates.p
    await show(<Earn />)
    // One status, read once: the phone's spinner is always hidden.
    expect(loadingStatus()).toHaveLength(1)
    expect(loadingStatus()[0].querySelector('.spin')?.getAttribute('aria-hidden')).toBe('true')
    expect(loadingStatus()[0].closest('section')?.className).toContain('earn-hero-loading')
    expect(screen.queryByText('Start earning')).toBeNull()
    expect(screen.queryByRole('slider')).toBeNull()
    expect(screen.queryByText('Where you can earn')).toBeNull()
    expect(document.querySelector('.earn-offers-space')).not.toBeNull()
    expect(screen.getByText('How it works')).toBeInTheDocument()
    await act(async () => { rates.settle(RATES) })
    expect(screen.queryByText("Loading today's rates...")).toBeNull()
    expect(document.querySelector('.earn-offers-space')).toBeNull()
    expect(screen.getByText('Where you can earn')).toBeInTheDocument()
    expect(screen.getByText('Start earning')).toBeInTheDocument()
  })

  it('shows what it shows today when they fail', async () => {
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    await show(<Earn />)
    expect(screen.queryByText("Loading today's rates...")).toBeNull()
    expect(document.querySelector('.earn-offers-space')).toBeNull()
    expect(text()).toContain("What it could make shows once today's rates load.")
  })

  it('says so on the held screen, under its heading, and in the rate cells', async () => {
    const rates = held<unknown>()
    replies['/api/rhea/rates'] = rates.p
    lent()
    await show(<Earn />)
    expect(loadingStatus()).toHaveLength(1)
    expect(loadingStatus()[0].className).toContain('earn-rates-loading')
    expect(loadingStatus()[0].closest('section')?.getAttribute('aria-label')).toBe('The rate this year')
    const cells = document.querySelectorAll('.earn-cells dd')
    expect(cells[0].querySelector('.spin.sm')).not.toBeNull()
    expect(cells[1].querySelector('.spin.sm')).not.toBeNull()
    expect(cells[0].textContent).toBe('')
    await act(async () => { rates.settle(RATES) })
    expect(screen.queryByText("Loading today's rates...")).toBeNull()
    expect(document.querySelector('.earn-cells .spin')).toBeNull()
    expect(screen.getByText('USDC is paying')).toBeInTheDocument()
  })

  it('leaves the rate panel out and shows the dash when they fail', async () => {
    replies['/api/rhea/rates'] = { ok: false, msg: 'down' }
    lent()
    await show(<Earn />)
    expect(screen.queryByText('The rate this year')).toBeNull()
    expect(document.querySelectorAll('.earn-cells dd')[0].textContent).toBe('—')
  })
})

describe('figures being checked', () => {
  const checking = () => applyLending([makeMarket('USDC', 2549.52, 0, null, {
    lent: lendingAmount(2549.52, 'checking'), interestAllPeriods: { status: 'unknown' }
  })], { checking: true })

  it('show loading on the held screen, in grey, where the figures go', async () => {
    checking()
    await show(<Earn />)
    const note = screen.getByText('Being checked')
    expect(note.className).toContain('grey')
    expect(note.className).not.toContain('warncolor')
    const amount = document.querySelector('.earn-figure')!
    expect(amount.querySelector('.spin')).not.toBeNull()
    expect(amount.textContent).toBe('')
    const counter = document.querySelector('.earn-counter')!
    expect(counter.querySelector('.spin.lg')).not.toBeNull()
    expect(counter.textContent).toBe('')
  })

  it('show a spinner before the words on Cash', async () => {
    checking()
    await show(<Cash />)
    const note = screen.getByText('Being checked')
    expect(note.querySelector('.spin.sm.me4')).not.toBeNull()
  })

  it('come with a notice from the start of a transfer', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse(T0) })
    replies['/api/rhea/ops'] = {
      ok: true,
      ops: [{
        id: 'op1', kind: 'withdraw', state: 'SIGNED', outcome: 'active', tokenID: USDC_TOKEN, walletAssetID: usdcEthID,
        amount: '30000000', tokenDecimals: 6, createdAt: new Date(Date.parse(T0) - 120_000).toISOString(), leg: { depositAddress: 'near-op1' }
      }]
    }
    checking()
    lending.loadOps()
    await show(<Earn />)
    await screen.findByText('Taking out $30.00')
    const n = notice('Taking out $30.00')
    expect(n.getAttribute('role')).toBe('status')
    expect(n.querySelector('.earn-notice-icon .spin')).not.toBeNull()
    expect(n.textContent).toContain('It started 2 minutes ago. This usually takes a few minutes, and the figures here update when it finishes.')
    // Its one button opens the transfer's details.
    opens(within(n).getByRole('button', { name: 'See details' }), { kind: 'opDetail', opID: 'op1' })
  })
})

describe('a leftover below one cent', () => {
  it('shows on Cash as nothing lent', async () => {
    applyLending([makeMarket('USDC', 0.004, 0, 0.004)])
    await show(<Cash />)
    // The idle card, and no split, "so far" line or "See what it's making".
    expect(screen.getByRole('button', { name: 'Earn interest' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: "See what it's making" })).toBeNull()
    expect(document.querySelector('.cash-split')).toBeNull()
    expect(text()).not.toMatch(/so far/)
    // No "Lent out" row, and nothing under a cent.
    expect(screen.queryByText('Lent out')).toBeNull()
    expect(text()).not.toContain('less than $0.01')
  })
})
