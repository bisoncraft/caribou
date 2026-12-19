// The rule for totals that lent money can be part of (shared/src/totals.ts),
// as each desktop screen shows it: for every state, the figure, the note and
// whether any percentage is given, on the Portfolio, a coin's page, Cash and
// the top bar.
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { SupportedAsset } from '@caribou/shared/registry'
import {
  applyLending, applyLookup, applyNoLending, lendingAmount, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet,
  makeWalletDefinition, resetApp
} from '@caribou/shared/testUtils'
import { cashHolding } from '@caribou/shared/cash'
import { lending } from '@caribou/shared/lending'
import Portfolio from './Portfolio'
import TopBar from './TopBar'
import Cash from './Cash'
import Asset from './Asset'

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
const usdcEthID = 60001
const polID = 966
const usdcPolID = 966001

const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

function usdc (id: number, symbol: string, net: number, atoms: number): SupportedAsset {
  return makeAsset(id, symbol, {
    name: 'USDC',
    unitInfo: makeUnitInfo('USDC', 1e6),
    assetClass: 'Cash',
    wallet: makeWallet(id, { balance: bal(atoms) }),
    token: { networkID: net, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

// The wallet holds 0.1 BTC ($4,000), 1 ETH ($3,000), 1 POL ($0.20), and
// 2,400 USDC on Ethereum and 100 on Polygon ($9,500.20 in wallets); with
// 2,549.52 USDC lent, the portfolio is $12,049.72 and USDC $5,049.52. Empty,
// every wallet holds nothing, and the portfolio is what is lent.
function setup (empty = false) {
  const n = (atoms: number) => empty ? 0 : atoms
  app.user = makeUser([
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC', 1e8), wallet: makeWallet(btcID, { balance: bal(n(0.1e8)) }) }),
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(n(1e9)) }) }),
    makeAsset(polID, 'polygon', { name: 'Polygon', unitInfo: makeUnitInfo('POL', 1e9), wallet: makeWallet(polID, { balance: bal(n(1e9)) }) }),
    usdc(usdcEthID, 'usdc.eth', ethID, n(2400e6)),
    usdc(usdcPolID, 'usdc.polygon', polID, n(100e6))
  ], { [btcID]: 40000, [ethID]: 3000, [polID]: 0.2, [usdcEthID]: 1, [usdcPolID]: 1 })
  app.prepareTickerAssets()
  // The session has the rates, as once Cash has read them; set without
  // telling the store's listeners, so no total is kept on the way.
  lending.rates = [{ symbol: 'USDC', tokenID: 'usdc', now: { rate: 0.0945, time: '' }, last30Days: { rate: 0.0889, per1000: 7.04, checked: true } }] as typeof lending.rates
}

const complete = () => applyLending([makeMarket('USDC', 2549.52, 0, 2549.52)])
const checking = () => applyLending([makeMarket('USDC', 2549.52, 0, null, { lent: lendingAmount(2549.52, 'checking') })], { checking: true })
// sourceUnread is the pair after a supply ended whose source wallet's
// balance hasn't been read since: the reading counts the money lent, and the
// wallet may still count it too.
const sourceUnread = () => applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, { sourceUnread: true })], { checking: true })
const ERR = "Money in Earn can't be read right now, so this is the last full amount."

function unprice (ticker: string, ids: number[]) {
  for (const id of ids) delete app.user!.fiatRates[id]
  app.user!.tickerRates = { ...app.user!.tickerRates, [ticker]: 0 }
}

// Want is what a screen shows of a total: the figure (null: the note stands
// alone), the note ('' for none), whether percentages are given, and whether
// it calls money idle.
interface Want { total: string | null, note: string, pct: boolean, idle?: boolean }

interface Case {
  name: string
  // empty runs the case with every wallet empty.
  empty?: boolean
  apply: () => void
  portfolio: Want
  // coin is USDC's page; network says whether its networks get a share,
  // and dash whether a network shows a dash for its balance.
  coin: Want & { network?: boolean, dash?: boolean }
  // split says whether the split bar between ready and lent money shows,
  // and parts whether the figures of the two parts do. noCash says the
  // screen is the one with no cash, with the ways to add some.
  cash: Want & { split?: boolean, parts?: boolean, noCash?: boolean }
  bar: { value: string, label: string }
}

const filled: Case[] = [
  {
    name: 'complete',
    apply: complete,
    portfolio: { total: '$12,049.72', note: '', pct: true },
    coin: { total: '$5,049.52', note: '', pct: true, network: true, idle: true },
    cash: { total: '$5,049.52', note: '', pct: true, split: true, parts: true, idle: true },
    bar: { value: '$12,050 USD', label: 'TOTAL VALUE' }
  },
  {
    name: 'being checked, with an earlier total',
    apply: () => { complete(); checking() },
    portfolio: { total: '$12,049.72', note: 'Lent money is being checked, so this is the last full amount.', pct: false },
    coin: { total: '$5,049.52', note: 'Last full amount', pct: false, network: false },
    cash: { total: '$5,049.52', note: 'Lent money is being checked, so this is the last full amount.', pct: false, parts: true },
    bar: { value: '$12,050 USD', label: 'LAST FULL AMOUNT' }
  },
  {
    name: 'being checked, without an earlier total',
    apply: checking,
    // The wallets are counted, and the lent money not yet read is not.
    portfolio: { total: '$9,500.20', note: "Money in Earn isn't fully counted yet", pct: false },
    coin: { total: '$2,500.00', note: "Money in Earn isn't fully counted yet", pct: false, network: false },
    // A partial sum is never split, so the parts don't show.
    cash: { total: '$2,500.00', note: "Money in Earn isn't fully counted yet", pct: false },
    bar: { value: '$9,500 USD', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'an ended supply whose wallet is not read again, without an earlier total',
    apply: sourceUnread,
    // The wallets may still hold the money now lent: the lent side is left
    // out, never counted twice.
    portfolio: { total: '$9,500.20', note: "Money in Earn isn't fully counted yet", pct: false },
    coin: { total: '$2,500.00', note: "Money in Earn isn't fully counted yet", pct: false, network: false },
    cash: { total: '$2,500.00', note: "Money in Earn isn't fully counted yet", pct: false },
    bar: { value: '$9,500 USD', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'an ended supply whose wallet is not read again, with an earlier total',
    apply: () => { complete(); sourceUnread() },
    portfolio: { total: '$12,049.72', note: 'Lent money is being checked, so this is the last full amount.', pct: false },
    coin: { total: '$5,049.52', note: 'Last full amount', pct: false, network: false },
    cash: { total: '$5,049.52', note: 'Lent money is being checked, so this is the last full amount.', pct: false, parts: true },
    bar: { value: '$12,050 USD', label: 'LAST FULL AMOUNT' }
  },
  {
    name: 'unreadable',
    apply: () => { complete(); applyLending(null) },
    // The last full total: the wallets now and a position read earlier
    // may overlap.
    portfolio: { total: '$12,049.72', note: ERR, pct: false },
    coin: { total: '$5,049.52', note: 'Last full amount', pct: false, network: false },
    cash: { total: '$5,049.52', note: 'Last full amount', pct: false },
    bar: { value: '$12,050 USD', label: 'LAST FULL AMOUNT' }
  },
  {
    name: 'unreadable, read before without a full total',
    apply: () => { sourceUnread(); applyLending(null) },
    // The wallets alone: the position read earlier isn't added to them.
    portfolio: { total: '$9,500.20', note: "Money in Earn isn't counted right now", pct: false },
    coin: { total: '$2,500.00', note: "Money in Earn isn't counted right now", pct: false, network: false },
    cash: { total: '$2,500.00', note: "Money in Earn isn't counted right now", pct: false },
    bar: { value: '$9,500 USD', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'a restore lookup pending',
    apply: () => applyLookup(),
    portfolio: { total: '$9,500.20', note: 'Still looking for lent money', pct: false },
    coin: { total: '$2,500.00', note: 'Still looking for lent money', pct: false, network: false },
    cash: { total: '$2,500.00', note: 'Still looking for lent money', pct: false },
    bar: { value: '$9,500 USD', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'a restore lookup that found nothing',
    apply: () => { applyLookup(); applyNoLending() },
    portfolio: { total: '$9,500.20', note: '', pct: true },
    coin: { total: '$2,500.00', note: '', pct: true, network: true, idle: true },
    cash: { total: '$2,500.00', note: '', pct: true, idle: true },
    bar: { value: '$9,500 USD', label: 'TOTAL VALUE' }
  },
  {
    name: 'no price for a lent coin',
    apply: () => { unprice('USDC', [usdcEthID, usdcPolID]); complete() },
    portfolio: { total: '$7,000.20', note: 'USDC not counted: no price right now', pct: false },
    // A coin's own total is in coins; without a price it has no share.
    coin: { total: '5,049.52 USDC', note: '', pct: false, network: true },
    // Nothing in Cash is priced: the note stands alone, never $0.00.
    cash: { total: null, note: 'USDC not counted: no price right now', pct: false },
    bar: { value: '$7,000 USD', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'no price for another coin',
    apply: () => { unprice('ETH', [ethID]); complete() },
    portfolio: { total: '$9,049.72', note: 'Ethereum not counted: no price right now', pct: false },
    coin: { total: '$5,049.52', note: '', pct: false, network: true, idle: true },
    // Cash holds every coin it counts: its own total is complete and split,
    // with no share of the portfolio.
    cash: { total: '$5,049.52', note: '', pct: false, split: true, parts: true, idle: true },
    bar: { value: '$9,050 USD', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'a balance missing',
    apply: () => { app.user!.assets[usdcPolID].wallet!.balance = undefined; complete() },
    portfolio: { total: '$11,949.72', note: "Some balances aren't known yet", pct: false },
    // What is lent is known: the money in the wallets is idle.
    coin: { total: '$4,949.52', note: "Some balances aren't known yet", pct: false, network: false, dash: true, idle: true },
    cash: { total: '$4,949.52', note: "Some balances aren't known yet", pct: false },
    bar: { value: '$11,950 USD', label: 'NOT EVERYTHING COUNTED' }
  }
]

const lent = '$2,549.52'
const empty: Case[] = [
  {
    name: 'complete',
    apply: complete,
    portfolio: { total: lent, note: '', pct: true },
    coin: { total: lent, note: '', pct: true },
    cash: { total: lent, note: '', pct: true, split: true },
    bar: { value: '$2,550 USD', label: 'TOTAL VALUE' }
  },
  {
    name: 'being checked, with an earlier total',
    apply: () => { complete(); checking() },
    portfolio: { total: lent, note: 'Lent money is being checked, so this is the last full amount.', pct: false },
    coin: { total: lent, note: 'Last full amount', pct: false },
    cash: { total: lent, note: 'Lent money is being checked, so this is the last full amount.', pct: false },
    bar: { value: '$2,550 USD', label: 'LAST FULL AMOUNT' }
  },
  {
    name: 'being checked, without an earlier total',
    apply: checking,
    portfolio: { total: '$0.00', note: "Money in Earn isn't fully counted yet", pct: false },
    coin: { total: '$0.00', note: "Money in Earn isn't fully counted yet", pct: false },
    cash: { total: '$0.00', note: "Money in Earn isn't fully counted yet", pct: false },
    // As on master, the bar shows a dash for a zero total.
    bar: { value: '—', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'an ended supply whose wallet is not read again, without an earlier total',
    apply: sourceUnread,
    portfolio: { total: '$0.00', note: "Money in Earn isn't fully counted yet", pct: false },
    coin: { total: '$0.00', note: "Money in Earn isn't fully counted yet", pct: false },
    cash: { total: '$0.00', note: "Money in Earn isn't fully counted yet", pct: false },
    bar: { value: '—', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'unreadable',
    apply: () => { complete(); applyLending(null) },
    portfolio: { total: lent, note: ERR, pct: false },
    coin: { total: lent, note: 'Last full amount', pct: false },
    cash: { total: lent, note: 'Last full amount', pct: false },
    bar: { value: '$2,550 USD', label: 'LAST FULL AMOUNT' }
  },
  {
    name: 'unreadable, never read',
    apply: () => applyLending(null),
    portfolio: { total: '$0.00', note: "Money in Earn isn't counted right now", pct: false },
    // With no summary ever read, the coin's total is its wallets'.
    coin: { total: '$0.00', note: '', pct: false },
    cash: { total: '$0.00', note: "Money in Earn isn't counted right now", pct: false, noCash: true },
    bar: { value: '—', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'a restore lookup pending',
    apply: () => applyLookup(),
    portfolio: { total: '$0.00', note: 'Still looking for lent money', pct: false },
    coin: { total: '$0.00', note: 'Still looking for lent money', pct: false },
    cash: { total: '$0.00', note: 'Still looking for lent money', pct: false, noCash: true },
    bar: { value: '—', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'a restore lookup that found nothing',
    apply: () => { applyLookup(); applyNoLending() },
    portfolio: { total: '$0.00', note: '', pct: false },
    coin: { total: '$0.00', note: '', pct: false },
    cash: { total: '$0.00', note: 'No dollars yet.', pct: false, noCash: true },
    // As on master, the bar shows a dash for a zero total.
    bar: { value: '—', label: 'TOTAL VALUE' }
  },
  {
    name: 'no price for a lent coin',
    apply: () => { unprice('USDC', [usdcEthID, usdcPolID]); complete() },
    portfolio: { total: null, note: 'USDC not counted: no price right now', pct: false },
    coin: { total: '2,549.52 USDC', note: '', pct: false },
    cash: { total: null, note: 'USDC not counted: no price right now', pct: false },
    bar: { value: '—', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'no price for another coin',
    // Ethereum holds nothing: nothing is left out. Cash gives no share of
    // the portfolio while a coin with a wallet has no price (ratesComplete).
    apply: () => { unprice('ETH', [ethID]); complete() },
    portfolio: { total: lent, note: '', pct: true },
    coin: { total: lent, note: '', pct: true },
    cash: { total: lent, note: '', pct: false, split: true },
    bar: { value: '$2,550 USD', label: 'TOTAL VALUE' }
  },
  {
    name: 'a balance missing',
    apply: () => { app.user!.assets[usdcPolID].wallet!.balance = undefined; complete() },
    portfolio: { total: lent, note: "Some balances aren't known yet", pct: false },
    coin: { total: lent, note: "Some balances aren't known yet", pct: false, dash: true },
    cash: { total: lent, note: "Some balances aren't known yet", pct: false },
    bar: { value: '$2,550 USD', label: 'NOT EVERYTHING COUNTED' }
  },
  {
    name: 'a known zero',
    apply: () => {},
    portfolio: { total: '$0.00', note: '', pct: false },
    coin: { total: '$0.00', note: '', pct: false },
    cash: { total: '$0.00', note: 'No dollars yet.', pct: false, noCash: true },
    // As on master, the bar shows a dash for a zero total.
    bar: { value: '—', label: 'TOTAL VALUE' }
  }
]

const cases: Case[] = [...filled, ...empty.map(c => ({ ...c, name: `with empty wallets, ${c.name}`, empty: true }))]

async function show (ui: JSX.Element) {
  await act(async () => { render(ui) })
}

const pctRe = /\d%/
// idleRe matches each sentence that calls money idle: a coin's, and Cash's
// idle card and the line beside its ready money.
const idleRe = /is idle\.|making you nothing|could make about/
const idle = () => idleRe.test(document.body.textContent ?? '')

beforeAll(async () => {
  await loadLocale('en-US', 'desktop-totals-test', true)
})

beforeEach(() => {
  resetApp()
  app.loadPage = vi.fn() as any
})

afterEach(() => {
  cleanup()
})

describe.each(cases)('a total, $name', (c) => {
  beforeEach(() => setup(c.empty))

  it('on the Portfolio', async () => {
    c.apply()
    await show(<Portfolio />)
    const header = document.querySelector('.portfolio-totals') as HTMLElement
    const heading = header.querySelector('.portfolio-totals-heading')?.textContent
    expect(heading).toBe(c.portfolio.total ?? c.portfolio.note)
    if (c.portfolio.total !== null) expect(header.textContent).toContain(c.portfolio.note)
    expect(idle()).toBe(Boolean(c.portfolio.idle))
    const rows = Array.from(document.querySelectorAll('tr.asset-row')).map(r => r.textContent ?? '')
    expect(rows.some(r => pctRe.test(r))).toBe(c.portfolio.pct)
    // "Locked" is a share of the money in wallets, so empty wallets have none.
    expect(header.textContent?.includes('Locked')).toBe(c.portfolio.pct && !c.empty)
  })

  it("on the coin's page", async () => {
    c.apply()
    await show(<Asset ticker='USDC' />)
    const card = document.querySelector('.asset-card') as HTMLElement
    expect(card.textContent).toContain(c.coin.total ?? c.coin.note)
    if (c.coin.note) expect(card.textContent).toContain(c.coin.note)
    expect(card.textContent?.includes('of portfolio')).toBe(c.coin.pct)
    const networks = Array.from(document.querySelectorAll('.network-asset-row')).map(r => r.textContent ?? '')
    if (c.coin.network !== undefined) expect(networks.some(r => r.includes('of total'))).toBe(c.coin.network)
    expect(networks.some(r => r.includes('—'))).toBe(Boolean(c.coin.dash))
    expect(idle()).toBe(Boolean(c.coin.idle))
  })

  it('in Cash', async () => {
    c.apply()
    await show(<Cash />)
    const hero = screen.getByRole('region', { name: c.cash.noCash ? 'Getting cash' : 'Cash held' })
    const text = hero.querySelector(c.cash.noCash ? '.cash-col' : '.cash-half')?.textContent ?? ''
    if (c.cash.total !== null) expect(text).toContain(c.cash.noCash ? c.cash.total : `${c.cash.total}in cash`)
    else expect(text).not.toMatch(/\$\d/)
    expect(text).toContain(c.cash.note)
    if (!c.cash.noCash || c.cash.note !== 'No dollars yet.') expect(text).not.toContain('No dollars yet')
    expect(text.includes('of your portfolio')).toBe(c.cash.pct)
    expect(Boolean(hero.querySelector('.cash-split'))).toBe(Boolean(c.cash.split))
    if (c.cash.parts !== undefined || !c.empty) expect(hero.textContent?.includes('Earning interest')).toBe(Boolean(c.cash.parts))
    // The screen with no cash keeps the ways to add some.
    if (c.cash.noCash) expect(screen.getByText('Have dollars sent to you')).toBeInTheDocument()
    expect(idle()).toBe(Boolean(c.cash.idle))
  })

  it('in the top bar', async () => {
    c.apply()
    await show(<TopBar />)
    expect(document.querySelector('.topbar-total-value')?.textContent).toBe(c.bar.value)
    expect(document.querySelector('.topbar-total-label')?.textContent).toBe(c.bar.label)
    expect(idle()).toBe(false)
  })
})

describe('a restore lookup pending in Cash', () => {
  it('shows no lending rows, no idle label and no idle card', async () => {
    setup()
    applyLookup()
    await show(<Cash />)
    const text = document.body.textContent ?? ''
    expect(text).not.toContain('Lent out')
    expect(text).not.toContain('Idle')
    expect(text).not.toContain('This money is making you nothing.')
  })
})

describe('a lent coin without a price', () => {
  it('shows its amount and "No price" on its rows', async () => {
    setup()
    unprice('USDC', [usdcEthID, usdcPolID])
    complete()
    await show(<Portfolio />)
    const row = Array.from(document.querySelectorAll('tr.asset-row')).find(r => r.textContent?.includes('USDC')) as HTMLElement
    expect(row.textContent).toContain('No price')
    expect(row.textContent).toContain('5,049.52')
    expect(row.textContent).not.toContain('$0.00')
    cleanup()
    await show(<Cash />)
    const lent = Array.from(document.querySelectorAll('tr')).find(r => r.textContent?.includes('Lent out')) as HTMLElement
    expect(lent.textContent).toContain('2,549.52 USDC')
    expect(lent.textContent).toContain('No price')
  })
})

describe('a complete Cash holding', () => {
  it('is kept when a pair completes it, whether or not Cash is open', () => {
    setup()
    complete()
    expect(cashHolding().rule.state).toBe('complete')
    checking()
    expect(cashHolding().lastComplete?.usd).toBeCloseTo(5049.52, 6)
  })
})

// Every lending state, with and without money in the wallets: none leaves
// the Portfolio total, a coin's row or page, or Cash as a note alone, and
// none says "Being updated". The figure may be the last full amount, or
// leave lent money out, with a note that says which.
describe('every lending state shows a figure', () => {
  const unknownInterest = { status: 'unknown' as const }
  const states: Array<{ name: string, apply: () => void, portfolio?: string }> = [
    { name: 'complete', apply: complete, portfolio: '$12,049.72' },
    {
      // As after a restore, before the window ends: the reading counts in
      // full, and its interest isn't known.
      name: 'a restore during the window',
      apply: () => applyLending([makeMarket('USDC', 2549.52, 0, 2549.52, {
        interestAllPeriods: unknownInterest, interestThisPeriod: unknownInterest, interestInBalance: unknownInterest, interestSince: undefined
      })]),
      portfolio: '$12,049.72'
    },
    { name: 'being checked, with an earlier total', apply: () => { complete(); checking() }, portfolio: '$12,049.72' },
    { name: 'being checked, without an earlier total', apply: checking, portfolio: '$9,500.20' },
    { name: 'incomplete, with an earlier total', apply: () => { complete(); applyLending([makeMarket('USDC', 2549.52, 0, null)]) }, portfolio: '$12,049.72' },
    { name: 'incomplete, without an earlier total', apply: () => applyLending([makeMarket('USDC', 2549.52, 0, null)]), portfolio: '$9,500.20' },
    { name: 'unreadable, read before', apply: () => { complete(); applyLending(null) }, portfolio: '$12,049.72' },
    { name: 'unreadable, read before without a full total', apply: () => { sourceUnread(); applyLending(null) }, portfolio: '$9,500.20' },
    { name: 'unreadable, never read', apply: () => applyLending(null), portfolio: '$9,500.20' },
    { name: 'an ended supply whose wallet is not read again', apply: sourceUnread, portfolio: '$9,500.20' },
    { name: 'a restore lookup pending', apply: () => applyLookup(), portfolio: '$9,500.20' },
    { name: 'a restore lookup that found nothing', apply: () => { applyLookup(); applyNoLending() }, portfolio: '$9,500.20' }
  ]
  const dollars = /\$\d[\d,]*\.\d\d/
  for (const empty of [false, true]) {
    describe.each(states)(empty ? 'with empty wallets, $name' : '$name', (st) => {
      beforeEach(() => setup(empty))

      it('on the Portfolio, its total and the coin row', async () => {
        st.apply()
        await show(<Portfolio />)
        const heading = document.querySelector('.portfolio-totals-heading')?.textContent ?? ''
        expect(heading).toMatch(dollars)
        if (!empty && st.portfolio) expect(heading).toBe(st.portfolio)
        const row = Array.from(document.querySelectorAll('tr.asset-row')).find(r => r.textContent?.includes('USDC'))
        if (row) expect(row.textContent).toMatch(dollars)
        expect(document.body.textContent).not.toMatch(/being updated/i)
      })

      it("on the coin's page", async () => {
        st.apply()
        await show(<Asset ticker='USDC' />)
        expect(document.querySelector('.asset-card')?.textContent ?? '').toMatch(dollars)
        expect(document.body.textContent).not.toMatch(/being updated/i)
      })

      it('in Cash', async () => {
        st.apply()
        await show(<Cash />)
        const hero = screen.queryByRole('region', { name: 'Cash held' }) ?? screen.getByRole('region', { name: 'Getting cash' })
        expect(hero.textContent ?? '').toMatch(dollars)
        expect(document.body.textContent).not.toMatch(/being updated/i)
      })

      it('in the top bar', async () => {
        st.apply()
        await show(<TopBar />)
        // As on master, the bar shows a dash for a zero total, never a note
        // in its place.
        expect(document.querySelector('.topbar-total-value')?.textContent).toMatch(empty ? /^—$|^\$/ : /^\$/)
        expect(document.body.textContent).not.toMatch(/being updated/i)
      })
    })
  }
})
