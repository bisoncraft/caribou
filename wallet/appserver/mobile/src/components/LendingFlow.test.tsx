import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import { RHEA_PRIVACY_URL, RHEA_TERMS_URL } from '@caribou/shared/earnPage'
import app from '@caribou/shared/application'
import { LendingOp, lending } from '@caribou/shared/lending'
import { SupportedAsset } from '@caribou/shared/registry'
import { forgetOpen, openTransfer } from '@caribou/shared/transfer'
import { supplyProgress } from '@caribou/shared/addMoney'
import { accountProgress, atomsText } from '@caribou/shared/takeOut'
import { numberLocales } from '@caribou/shared/amount'
import { applyLending, applyNoLending, englishStrings, loadTestLocale, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import { isFlow } from '../nav'
import LendingFlow, { LendingLayer } from './LendingFlow'
import { UnlentButtons } from './LendingParts'

// The phone's lending series, mounted as the app mounts them, against a
// mocked server. Each test lists the POSTs a series makes.

let replies: Record<string, unknown> = {}
// posts maps a POST path to its answers, the last one repeating; a
// function answers from the body.
let posts: Record<string, unknown[]> = {}

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(),
  getJSON: vi.fn(async (path: string) => replies[path] ?? { ok: false, msg: 'not served' })
}))

const USDC_TOKEN = '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1'
const btcID = 0
const ethID = 60
const usdcEthID = 60001
const T0 = '2026-12-16T12:00:00Z'
const NOW = Date.parse(T0)
const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

// The slide's track is 360 px wide in these tests: 300 px of travel.
const TRAVEL = 300
const widthDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth')

const SUPPLY = {
  sourceAssetID: usdcEthID,
  tokenID: USDC_TOKEN,
  symbol: 'USDC',
  decimals: 6,
  atomsIn: 2400e6,
  amountInUSD: '2400.00',
  delivered: '2395000000',
  minDelivered: '2380000000',
  amountOutUSD: '2395.00',
  creating: true,
  creationFee: { tokenID: USDC_TOKEN, symbol: 'USDC', decimals: 6, amount: '300000', usd: '0.30', oneTime: true },
  minSupplied: '2379700000',
  caribouFee: { bps: 20, amount: '4800000', usd: '4.8000' },
  networkFee: { assetID: ethID, amount: 50_000, usd: '0.15' },
  previewID: 'pv1',
  ops: [] as LendingOp[],
  preparing: false,
  timeEstimate: 60
}

const WITHDRAWAL = {
  tokenID: USDC_TOKEN,
  symbol: 'USDC',
  decimals: 6,
  destAssetID: usdcEthID,
  amount: '499990000',
  maxAmount: '999990000',
  gross: '500000000',
  maxGross: '1000000000',
  includesFee: true,
  remaining: '500000000',
  fee: '10000',
  feeUSD: 0.01,
  feeCap: '2000000',
  supplied: '1000000000',
  availableLiquidity: '1000000000000',
  registerMCA: false,
  atomsOut: 499e6,
  minAtomsOut: 496e6,
  amountInUSD: '499.99',
  amountOutUSD: '499.00',
  timeEstimate: 60,
  previewID: 'w1',
  ops: [] as LendingOp[],
  preparing: false
}

// LOWERED is WITHDRAWAL renewed for less, as the pool lets out.
const LOWERED = { ...WITHDRAWAL, previewID: 'w2', gross: '400000000', amount: '399990000', lowered: true }

const SWEEP = {
  tokenID: USDC_TOKEN,
  symbol: 'USDC',
  decimals: 6,
  toSupply: false,
  destAssetID: btcID as number | null,
  balance: '25000000',
  amount: '25000000',
  fee: '3000000000000000000000',
  feeInToken: '6000',
  nearAvailable: '100000000000000000000000',
  feeUSD: '0.006',
  amountInUSD: '25.00',
  amountOutUSD: '24.90',
  atomsOut: 24900,
  minAtomsOut: 24700,
  timeEstimate: 600,
  previewID: 's1',
  ops: [] as LendingOp[],
  preparing: false
}

const op = (over: Partial<LendingOp>): LendingOp => ({
  id: 'op1', kind: 'supply', state: 'SUPPLIED', outcome: 'done', tokenID: USDC_TOKEN, walletAssetID: usdcEthID, tokenDecimals: 6, createdAt: T0, ...over
})

beforeAll(async () => {
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 360 })
  HTMLElement.prototype.setPointerCapture = () => {}
  await loadTestLocale(englishStrings())
})

afterAll(() => {
  if (widthDesc) Object.defineProperty(HTMLElement.prototype, 'clientWidth', widthDesc)
  delete (Element.prototype as Partial<Element>).scrollIntoView
})

// scrolled lists the elements scrolled into view, newest last. jsdom has no
// scrolling of its own.
let scrolled: Element[] = []
Element.prototype.scrollIntoView = function (this: Element) { scrolled.push(this) }

let nav: ReturnType<typeof fakeNav>

beforeEach(async () => {
  scrolled = []
  vi.useFakeTimers({ now: NOW, shouldAdvanceTime: true })
  resetApp()
  forgetOpen()
  app.user = makeUser([
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC', 1e8), wallet: makeWallet(btcID, { balance: bal(1e6) }) }),
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
    makeAsset(usdcEthID, 'usdc.eth', {
      name: 'USDC',
      unitInfo: makeUnitInfo('USDC', 1e6),
      assetClass: 'Cash',
      wallet: makeWallet(usdcEthID, { balance: bal(2400e6) }),
      token: { networkID: ethID, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
    } as Partial<SupportedAsset>)
  ], { [btcID]: 100000, [ethID]: 3000, [usdcEthID]: 1 })
  app.prepareTickerAssets()
  replies = {
    '/api/rhea/rates': { ok: true, rates: { markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN, now: { rate: 0.0945, time: T0 }, last30Days: { start: T0, end: T0, rate: 0.0889, per1000: 7, checked: true } }] } },
    '/api/rhea/markets': { ok: true, markets: { contractMode: 'Running', markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN, decimals: 6, availableLiquidity: '1000000000000', canDeposit: true, canWithdraw: true }] } },
    '/api/intents/assets': { ok: true, assets: [{ assetID: usdcEthID }, { assetID: btcID }] }
  }
  posts = {}
  vi.mocked(postJSON).mockImplementation(async (path: string, body: unknown) => {
    const q = posts[path]
    if (!q || q.length === 0) return { ok: false }
    const a = q.length > 1 ? q.shift() : q[0]
    return typeof a === 'function' ? await a(body) : await a
  })
  applyNoLending()
  await lending.fetchRates()
  await lending.fetchPools()
  nav = fakeNav(vi.fn)
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.mocked(postJSON).mockReset()
  vi.mocked(getJSON).mockClear()
  forgetOpen()
  resetApp()
})

// mount opens a series as the app does. rerender renders its parent again,
// with the same opening.
async function mount (layer: LendingLayer) {
  const ui = () => <WithNav nav={nav}><LendingFlow layer={layer} /></WithNav>
  let r: ReturnType<typeof render> | undefined
  await act(async () => { r = render(ui()) })
  await flush()
  return { rerender: async () => { await act(async () => { r!.rerender(ui()) }) } }
}

async function flush (ms = 0) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms) })
}

const rheaPosts = () => vi.mocked(postJSON).mock.calls.filter(c => String(c[0]).startsWith('/api/rhea')).map(c => c[0])
const text = () => document.body.textContent ?? ''
const slider = () => screen.getByRole('slider')
const off = () => slider().getAttribute('aria-disabled') === 'true'

async function click (name: string | RegExp) {
  await act(async () => { fireEvent.click(screen.getByRole('button', { name })) })
  await flush()
}

// slide drags the thumb past the threshold and lets go.
async function slide () {
  const th = slider()
  fireEvent.pointerDown(th, { clientX: 0, pointerId: 1 })
  fireEvent.pointerMove(th, { clientX: 0.9 * TRAVEL, pointerId: 1 })
  await act(async () => { fireEvent.pointerUp(th, { clientX: 0.9 * TRAVEL, pointerId: 1 }) })
  await flush()
}

// hold drags the thumb past the threshold and keeps it there; let lets go.
function hold () {
  const th = slider()
  fireEvent.pointerDown(th, { clientX: 0, pointerId: 1 })
  fireEvent.pointerMove(th, { clientX: 0.9 * TRAVEL, pointerId: 1 })
  return async (at = 0.9) => {
    await act(async () => { fireEvent.pointerUp(th, { clientX: at * TRAVEL, pointerId: 1 }) })
    await flush()
  }
}

// inOrder is whether the elements come in this order in the document.
function inOrder (...els: Element[]): boolean {
  return els.every((el, i) => i === 0 || Boolean(els[i - 1].compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING))
}

const executes = (path: string) => vi.mocked(postJSON).mock.calls.filter(c => c[0] === path).map(c => c[1])

describe('the lending layers', () => {
  it('take the whole frame', () => {
    expect(isFlow({ kind: 'addMoney', ticker: 'USDC' })).toBe(true)
    expect(isFlow({ kind: 'takeOut', ticker: 'USDC', all: true })).toBe(true)
    expect(isFlow({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })).toBe(true)
  })
})

describe('adding money on the phone', () => {
  it('goes from the amount to the check, asks for the tick, lends with one execute and ends on the earning screen', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    posts['/api/rhea/supply/execute'] = [{ ok: true, op: op({ id: 'new', previewID: 'pv1', walletAtoms: '2400000000', supplied: '2394700000' }) }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    expect(screen.getByRole('heading', { name: 'Earn interest' })).toBeInTheDocument()
    expect((screen.getByLabelText('How much?') as HTMLInputElement).value).toBe('2400')
    expect(rheaPosts()).toEqual([])
    await click('Continue')
    expect(text()).toContain('You put in2,400 USDC')
    expect(text()).toContain('Principal after costsabout 2,394.70 USDC')
    expect(text()).not.toContain('Starts earning')
    expect(text()).toContain("The swap must deliver at least 2,380 USDC, which leaves about 2,379.70 USDC lent after the one-time opening cost. If it can't, the swap service should send your money back, less fees.")
    expect(screen.getByRole('link', { name: 'terms' }).getAttribute('href')).toBe(RHEA_TERMS_URL)
    expect(screen.getByRole('link', { name: 'privacy policy' }).getAttribute('href')).toBe(RHEA_PRIVACY_URL)
    expect(screen.getByRole('checkbox', { name: "I have read RHEA Finance's terms and privacy policy and I understand the risks" })).toBeInTheDocument()
    expect(text()).not.toContain('The lending pool is run by RHEA Finance.')
    expect(slider().getAttribute('aria-label')).toBe('Slide to lend $2,400.00')
    // The slide is off until the tick, and says so. Nothing is pinned: the
    // column runs from the figures through the tick to the slide.
    expect(off()).toBe(true)
    expect(screen.getByText('Tick the box above first.')).toBeInTheDocument()
    expect(document.querySelector('.foot')).toBeNull()
    expect(inOrder(screen.getByText('You put in'), screen.getByRole('checkbox'), screen.getByRole('link', { name: 'terms' }), slider())).toBe(true)
    // A link opens its page and leaves the tick alone; the words tick it.
    await act(async () => { fireEvent.click(screen.getByRole('link', { name: 'terms' })) })
    await act(async () => { fireEvent.click(screen.getByRole('link', { name: 'privacy policy' })) })
    expect(screen.getByRole('checkbox').getAttribute('aria-checked')).toBe('false')
    expect(off()).toBe(true)
    await act(async () => { fireEvent.click(screen.getByText(/I have read RHEA Finance's/)) })
    expect(screen.getByRole('checkbox').getAttribute('aria-checked')).toBe('true')
    await act(async () => { fireEvent.click(screen.getByRole('link', { name: 'terms' })) })
    expect(screen.getByRole('checkbox').getAttribute('aria-checked')).toBe('true')
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    expect(off()).toBe(true)
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    expect(off()).toBe(false)
    await slide()
    expect(executes('/api/rhea/supply/execute')).toEqual([{ previewID: 'pv1', pass: '' }])
    expect(screen.getByRole('heading', { name: 'Earning interest' })).toBeInTheDocument()
    expect(rheaPosts()).toEqual(['/api/rhea/supply/preview', '/api/rhea/supply/execute'])
    // Once sent there is no way back to the amount.
    expect(screen.queryByRole('button', { name: 'Back' })).toBeNull()
    await click('Done')
    expect(nav.back).toHaveBeenCalledTimes(1)
  })

  it('picks the balance as a step, and offers another coin as a trade', async () => {
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click(/^USDC/)
    expect(screen.getByRole('heading', { name: 'Take it from' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /USDC/ }).getAttribute('aria-checked')).toBe('true')
    await click(/Another coin/)
    expect(nav.replace).toHaveBeenCalledWith({ kind: 'swap', ticker: 'USDC', tickerSide: 'buy' })
    expect(rheaPosts()).toEqual([])
  })

  it('unfixes the inputs on the way back from the check', async () => {
    posts['/api/rhea/supply/preview'] = [async (b: { value: number }) => ({ ok: true, preview: { ...SUPPLY, atomsIn: b.value } })]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await click('Back')
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '1000' } })
    await click('Continue')
    expect(executes('/api/rhea/supply/preview').map(b => (b as { value: number }).value)).toEqual([2400e6, 1000e6])
  })

  it('lists the transfers already under way or just done', async () => {
    const earlier = op({ id: 'earlier', walletAtoms: '500000000', supplied: '494000000', createdAt: new Date(NOW - 4 * 60_000).toISOString() })
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: { ...SUPPLY, ops: [earlier] } }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    expect(screen.getByText('Already under way or just done')).toBeInTheDocument()
    // A lend is recorded: no tick is asked for, and this is another.
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(slider().getAttribute('aria-label')).toBe('Slide to lend another $2,400.00')
    expect(off()).toBe(false)
  })

  it('shows the figures and the way to add more below the minimum, with no slide', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: { ...SUPPLY, belowCreationMinimum: true, creationMinimum: { amount: '5000000000', usd: '5000.00' } } }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    expect(screen.getByText('Too little for a first time')).toBeInTheDocument()
    expect(screen.queryByRole('slider')).toBeNull()
    expect(screen.getAllByRole('button', { name: 'Add more' }).length).toBeGreaterThan(0)
  })

  it('shows the fee coin falling short and how to get some, with no slide', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: { ...SUPPLY, feeShort: true } }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    expect(screen.queryByRole('slider')).toBeNull()
    await click('Get some')
    expect(nav.replace).toHaveBeenCalledWith({ kind: 'swap', ticker: 'ETH', tickerSide: 'buy' })
  })

  it('leads a failed preview with its meaning, and closes', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: false, code: 41, msg: 'amount too small: minimum 10 USDC' }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    expect(screen.getByRole('alert').textContent).toContain('minimum 10 USDC')
    expect(screen.queryByRole('slider')).toBeNull()
    await click('Close')
    expect(nav.back).toHaveBeenCalled()
  })

  it('keeps the slide off while another transfer is being prepared', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: { ...SUPPLY, preparing: true } }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    expect(screen.getByText('Another transfer is being prepared. The slide works again once it is done.')).toBeInTheDocument()
    expect(off()).toBe(true)
  })

  it('doesn\'t lend a coin that isn\'t cash', async () => {
    await mount({ kind: 'addMoney', ticker: 'NEAR' })
    expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled()
    expect(rheaPosts()).toEqual([])
  })
})

describe('the slide', () => {
  async function toCheck () {
    app.appSettings.sendRequiresPassword = true
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
  }

  it('is off without the password, and on with it', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    await toCheck()
    expect(off()).toBe(true)
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    expect(off()).toBe(false)
  })

  it('keeps a drag through a renewal with the same terms, and sends the current approval', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }, { ok: true, preview: { ...SUPPLY, previewID: 'pv2' } }]
    posts['/api/rhea/supply/execute'] = [{ ok: false, refused: true, code: 40, msg: 'again' }]
    await toCheck()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    const release = hold()
    await flush(10_000)
    expect(executes('/api/rhea/supply/preview')).toHaveLength(2)
    await release()
    expect(executes('/api/rhea/supply/execute')).toEqual([{ previewID: 'pv2', pass: 'secret' }])
  })

  it('says the figures were updated when a drag is dropped, and goes at the next release', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: { ...SUPPLY, minDelivered: '2380000001' } }, { ok: true, preview: { ...SUPPLY, minDelivered: '2380000002', previewID: 'pv2' } }]
    posts['/api/rhea/supply/execute'] = [{ ok: false, refused: true, code: 40, msg: 'again' }]
    await toCheck()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    const release = hold()
    await flush(10_000)
    expect(screen.getByText('The figures were updated. Check them and slide again.')).toBeInTheDocument()
    await release()
    expect(screen.getByText('The figures were updated. Check them and slide again.')).toBeInTheDocument()
    await slide()
    expect(executes('/api/rhea/supply/execute')).toEqual([{ previewID: 'pv2', pass: 'secret' }])
    expect(screen.queryByText('The figures were updated. Check them and slide again.')).toBeNull()
  })

  it('says nothing when a renewal with the same terms keeps the drag', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }, { ok: true, preview: { ...SUPPLY, previewID: 'pv2' } }]
    await toCheck()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    hold()
    await flush(10_000)
    expect(screen.queryByText('The figures were updated. Check them and slide again.')).toBeNull()
  })

  it('drops a drag when a bound changes under it, though its line reads the same', async () => {
    // 2,380.000001 and 2,380.000002 USDC both show as 2,380 USDC.
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: { ...SUPPLY, minDelivered: '2380000001' } }, { ok: true, preview: { ...SUPPLY, minDelivered: '2380000002', previewID: 'pv2' } }]
    await toCheck()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    const release = hold()
    await flush(10_000)
    await release()
    expect(executes('/api/rhea/supply/execute')).toEqual([])
    expect(Number(slider().getAttribute('aria-valuenow'))).toBe(0)
  })

  it('drops a drag when a listed transfer is repriced, though the terms are the same', async () => {
    const earlier = op({ id: 'earlier', state: 'PENDING', outcome: 'active', walletAssetID: btcID, walletAtoms: '1000000', createdAt: new Date(NOW - 4 * 60_000).toISOString() })
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: { ...SUPPLY, ops: [earlier] } }, { ok: true, preview: { ...SUPPLY, ops: [earlier], previewID: 'pv2' } }]
    app.appSettings.sendRequiresPassword = true
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    // A supply listed is recorded, so there is no tick.
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(text()).toContain('You started lending $1,000.00')
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    const release = hold()
    app.user!.tickerRates.BTC = 120000
    await flush(10_000)
    expect(text()).toContain('You started lending $1,200.00')
    await release()
    expect(executes('/api/rhea/supply/execute')).toEqual([])
  })

  it('keeps a drag when a transfer behind "and 1 more" is repriced', async () => {
    const at = (min: number) => new Date(NOW - min * 60_000).toISOString()
    const newer = [1, 2, 3].map(i => op({ id: `n${i}`, state: 'PENDING', outcome: 'active', walletAtoms: `${i}000000`, createdAt: at(i) }))
    const older = op({ id: 'btc', state: 'PENDING', outcome: 'active', walletAssetID: btcID, walletAtoms: '1000000', createdAt: at(30) })
    const preview = { ...SUPPLY, ops: [...newer, older] }
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview }, { ok: true, preview: { ...preview, previewID: 'pv2' } }]
    posts['/api/rhea/supply/execute'] = [{ ok: true, op: op({ id: 'new', previewID: 'pv2', walletAtoms: '2400000000' }) }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    expect(screen.getByText('and 1 more')).toBeInTheDocument()
    expect(text()).not.toContain('$1,000.00')
    const release = hold()
    app.user!.tickerRates.BTC = 120000
    await flush(10_000)
    await release()
    expect(executes('/api/rhea/supply/execute')).toEqual([{ previewID: 'pv2', pass: '' }])
  })

  it('drops a drag held across a failed refresh, though the terms come back the same', async () => {
    posts['/api/rhea/supply/preview'] = [
      { ok: true, preview: SUPPLY },
      { ok: false, code: 46, msg: 'unavailable', details: { reason: 'noRoute' } },
      { ok: true, preview: { ...SUPPLY, previewID: 'pv3' } }
    ]
    await toCheck()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    const release = hold()
    await flush(10_000)
    expect(off()).toBe(true)
    await flush(10_000)
    expect(off()).toBe(false)
    await release()
    expect(executes('/api/rhea/supply/execute')).toEqual([])
  })

  it('turns off with "Updating the figures..." when the clock finds them old first', async () => {
    let answer: (v: unknown) => void = () => {}
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }, () => new Promise(resolve => { answer = resolve })]
    await toCheck()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    const release = hold()
    await flush(31_000)
    expect(screen.getByText('Updating the figures...')).toBeInTheDocument()
    expect(off()).toBe(true)
    await release()
    expect(executes('/api/rhea/supply/execute')).toEqual([])
    await act(async () => { answer({ ok: true, preview: { ...SUPPLY, previewID: 'pv2' } }) })
    await flush()
    expect(off()).toBe(false)
  })

  it('sends nothing and says the figures were updated when the release finds them old first', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }, { ok: true, preview: { ...SUPPLY, previewID: 'pv2' } }]
    await toCheck()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    const release = hold()
    // The time moves on before the 1 s clock has read it.
    vi.setSystemTime(NOW + 31_000)
    await release()
    expect(executes('/api/rhea/supply/execute')).toEqual([])
    expect(executes('/api/rhea/supply/preview')).toHaveLength(2)
    expect(screen.getByText('The figures were updated. Check them and slide again.')).toBeInTheDocument()
    expect(Number(slider().getAttribute('aria-valuenow'))).toBe(0)
  })
})

describe('taking out on the phone', () => {
  beforeEach(() => {
    applyLending([makeMarket('USDC', 1000, 25, 1025)])
  })

  it('goes from the amount and the destination to the check, and takes out with one execute', async () => {
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
    posts['/api/rhea/withdraw/execute'] = [{ ok: true, op: op({ id: 'w', kind: 'withdraw', state: 'EXECUTED', outcome: 'active', amount: '500000000', previewID: 'w1' }) }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    expect(screen.getByRole('heading', { name: 'Take out' })).toBeInTheDocument()
    expect(text()).toContain('Lent$1,000.00')
    // Picking where to is a step.
    await click(/USDC on Ethereum/)
    expect(screen.getByRole('heading', { name: 'Where to' })).toBeInTheDocument()
    expect(screen.getByText('Another coin')).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /USDC on Ethereum/ }).getAttribute('aria-checked')).toBe('true')
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /USDC on Ethereum/ })) })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    expect(text()).toContain('You take out500 USDC$500.00')
    expect(text()).toContain('Keeps earning about$500.00')
    expect(slider().getAttribute('aria-label')).toBe('Slide to take out $500.00')
    await slide()
    expect(executes('/api/rhea/withdraw/execute')).toEqual([{ previewID: 'w1', pass: '' }])
    expect(text()).toContain('You can close this. It carries on by itself, and Activity keeps track.')
    expect(rheaPosts()).toEqual(['/api/rhea/withdraw/preview', '/api/rhea/withdraw/execute'])
  })

  it('asks for all when opened for all', async () => {
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
    await mount({ kind: 'takeOut', ticker: 'USDC', all: true })
    expect(screen.getByText('All of it, as much as the pool lets out')).toBeInTheDocument()
    await click('Continue')
    expect((executes('/api/rhea/withdraw/preview')[0] as { amount: string }).amount).toBe('')
  })

  it('clears the password with a note when the amount moved changes', async () => {
    app.appSettings.sendRequiresPassword = true
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }, { ok: true, preview: LOWERED }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    await flush(10_000)
    expect((screen.getByLabelText('App password') as HTMLInputElement).value).toBe('')
    expect(screen.getByText('The amount changed. Check it, then type your password again.')).toBeInTheDocument()
    expect(off()).toBe(true)
  })

  // "All" is the whole supplied balance, which interest raises a few base
  // units between previews, and the quote's deliveries with it.
  const allOf = (n: number, previewID: string) => ({
    ...WITHDRAWAL,
    previewID,
    gross: String(1000000000 + n),
    amount: String(999990000 + n),
    atomsOut: 999e6 + n,
    minAtomsOut: 996e6 + n,
    amountInUSD: '999.99'
  })

  // toCheck opens the check step, for "All" or for 500 USDC, with the
  // password typed.
  async function toCheck (all: boolean) {
    app.appSettings.sendRequiresPassword = true
    await mount({ kind: 'takeOut', ticker: 'USDC', all })
    if (!all) fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
  }
  const pw = () => (screen.getByLabelText('App password') as HTMLInputElement).value
  const CHANGED = 'The amount changed. Check it, then type your password again.'

  it('keeps the password while "All" grows, and a drag begun after it sends the newest figures', async () => {
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: allOf(0, 'w1') }, { ok: true, preview: allOf(16, 'w2') }]
    await toCheck(true)
    await flush(10_000)
    expect(executes('/api/rhea/withdraw/preview')).toHaveLength(2)
    expect(pw()).toBe('secret')
    expect(screen.queryByText(CHANGED)).toBeNull()
    await slide()
    expect(executes('/api/rhea/withdraw/execute')).toEqual([{ previewID: 'w2', pass: 'secret' }])
  })

  describe('a drag', () => {
    it('sends the figures it began on, whatever arrives during it', async () => {
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }, { ok: true, preview: LOWERED }]
      await toCheck(false)
      const release = hold()
      await flush(10_000)
      expect(executes('/api/rhea/withdraw/preview')).toHaveLength(2)
      expect(text()).toContain('You take out500 USDC')
      expect(pw()).toBe('secret')
      await release()
      expect(executes('/api/rhea/withdraw/execute')).toEqual([{ previewID: 'w1', pass: 'secret' }])
    })

    it('that is let go short shows what arrived during it, and the password goes', async () => {
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }, { ok: true, preview: LOWERED }]
      await toCheck(false)
      const release = hold()
      await flush(10_000)
      expect(screen.queryByText(CHANGED)).toBeNull()
      await release(0.5)
      expect(text()).toContain('You take out400 USDC')
      expect(pw()).toBe('')
      expect(screen.getByText(CHANGED)).toBeInTheDocument()
      expect(Number(slider().getAttribute('aria-valuenow'))).toBe(0)
      expect(executes('/api/rhea/withdraw/execute')).toEqual([])
    })

    it.each([
      ['cancelled', 'pointerCancel'],
      ['whose capture is lost', 'lostPointerCapture']
    ] as const)('%s shows what arrived during it, sends nothing, and the figures keep coming', async (_name, end) => {
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }, { ok: true, preview: LOWERED },
        { ok: true, preview: { ...WITHDRAWAL, previewID: 'w3', gross: '300000000', amount: '299990000', lowered: true } }]
      await toCheck(false)
      hold()
      await flush(10_000)
      expect(text()).toContain('You take out500 USDC')
      await act(async () => { fireEvent[end](slider(), { pointerId: 1 }) })
      expect(text()).toContain('You take out400 USDC')
      expect(pw()).toBe('')
      expect(screen.getByText(CHANGED)).toBeInTheDocument()
      expect(Number(slider().getAttribute('aria-valuenow'))).toBe(0)
      await flush(10_000)
      expect(executes('/api/rhea/withdraw/preview')).toHaveLength(3)
      expect(text()).toContain('You take out300 USDC')
      expect(executes('/api/rhea/withdraw/execute')).toEqual([])
    })

    it('holds back an answer to a request already out when it began', async () => {
      let answer: (v: unknown) => void = () => {}
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }, async () => await new Promise(resolve => { answer = resolve })]
      await toCheck(false)
      await flush(10_000)
      expect(executes('/api/rhea/withdraw/preview')).toHaveLength(2)
      const release = hold()
      await act(async () => { answer({ ok: true, preview: LOWERED }) })
      await flush()
      expect(text()).toContain('You take out500 USDC')
      await release()
      expect(executes('/api/rhea/withdraw/execute')).toEqual([{ previewID: 'w1', pass: 'secret' }])
    })

    // w2 delivers more than w1, and w3 the same as w1 again.
    it('begun on a grown "All" sends it, though the next figures fall back', async () => {
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: allOf(0, 'w1') }, { ok: true, preview: allOf(16, 'w2') }, { ok: true, preview: allOf(0, 'w3') }]
      await toCheck(true)
      await flush(10_000)
      const release = hold()
      await flush(10_000)
      expect(executes('/api/rhea/withdraw/preview')).toHaveLength(3)
      await release()
      expect(executes('/api/rhea/withdraw/execute')).toEqual([{ previewID: 'w2', pass: 'secret' }])
    })

    it('that is let go short after "All" falls back shows the fall, and the password goes', async () => {
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: allOf(0, 'w1') }, { ok: true, preview: allOf(16, 'w2') }, { ok: true, preview: allOf(0, 'w3') }]
      await toCheck(true)
      await flush(10_000)
      const release = hold()
      await flush(10_000)
      await release(0.5)
      expect(pw()).toBe('')
      expect(screen.getByText(CHANGED)).toBeInTheDocument()
      await slide()
      expect(executes('/api/rhea/withdraw/execute')).toEqual([])
    })

    // The warning that unlent money may cover a shortfall comes from the
    // lending account, not from the preview.
    it.each([
      ['with the same figures', false],
      ['with new figures arriving too', true]
    ])('is dropped when the money not earning changes under it, %s', async (_name, renewed) => {
      applyLending([makeMarket('USDC', 1000, 0, 1000)])
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: allOf(0, 'w1') }, { ok: true, preview: allOf(16, 'w2') }]
      await toCheck(true)
      expect(screen.queryByText(/If the pool releases less/)).toBeNull()
      const release = hold()
      if (renewed) await flush(10_000)
      await act(async () => { applyLending([makeMarket('USDC', 1000, 200, 1200)]) })
      expect(screen.getByText(/If the pool releases less/)).toBeInTheDocument()
      await release()
      expect(executes('/api/rhea/withdraw/execute')).toEqual([])
      expect(screen.getByText('The figures were updated. Check them and slide again.')).toBeInTheDocument()
    })

    it('sends what it began on when figures arriving during it keep more earning and price the coin lower', async () => {
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL },
        { ok: true, preview: { ...WITHDRAWAL, previewID: 'w2', remaining: '1000000000', amountOutUSD: '375.00', atomsOut: 375e6, minAtomsOut: 372e6 } }]
      await toCheck(false)
      expect(text()).toContain('Keeps earning about$500.00')
      const release = hold()
      await flush(10_000)
      expect(executes('/api/rhea/withdraw/preview')).toHaveLength(2)
      expect(text()).toContain('Keeps earning about$500.00')
      await release()
      expect(executes('/api/rhea/withdraw/execute')).toEqual([{ previewID: 'w1', pass: 'secret' }])
    })

    it('held past the time figures stay good sends nothing and asks for new ones', async () => {
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }, { ok: true, preview: { ...WITHDRAWAL, previewID: 'w2' } }]
      await toCheck(false)
      const release = hold()
      await flush(31_000)
      await release()
      expect(executes('/api/rhea/withdraw/execute')).toEqual([])
      expect(screen.getByText('The figures were updated. Check them and slide again.')).toBeInTheDocument()
    })

    it('whose figures the server finds too old says so, and nothing was sent', async () => {
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
      posts['/api/rhea/withdraw/execute'] = [{ ok: false, refused: true, code: 40, msg: 'this preview is more than 1m0s old; preview again' }]
      await toCheck(false)
      await slide()
      expect(screen.getByText('Something changed since these figures were checked, so nothing was sent. Check the new figures, then confirm again.')).toBeInTheDocument()
    })
  })

  it('drops a password note when another password is typed, and a later change of amount says so alone', async () => {
    app.appSettings.sendRequiresPassword = true
    let lowered = false
    posts['/api/rhea/withdraw/preview'] = [async () => ({ ok: true, preview: lowered ? { ...WITHDRAWAL, previewID: 'w9', gross: '499000000', amount: '498990000', lowered: true } : WITHDRAWAL })]
    posts['/api/rhea/withdraw/execute'] = [{ ok: false, code: 43, msg: 'wrong password' }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'wrong' } })
    await slide()
    await flush()
    expect(screen.getByText("That password isn't right.")).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    expect(screen.queryByText("That password isn't right.")).toBeNull()
    lowered = true
    await flush(10_000)
    expect((screen.getByLabelText('App password') as HTMLInputElement).value).toBe('')
    expect(screen.getByRole('alert').textContent).toBe('The amount changed. Check it, then type your password again.')
  })

  it('keeps an error\'s note beside a changed take-out, then leads the return with "Nothing was sent."', async () => {
    applyLending([makeMarket('USDC', 1000, 25, 1025)])
    let lowered = false
    posts['/api/rhea/withdraw/preview'] = [async () => ({ ok: true, preview: lowered ? { ...WITHDRAWAL, previewID: 'w9', gross: '499000000', amount: '498990000', lowered: true } : WITHDRAWAL })]
    posts['/api/rhea/withdraw/execute'] = [{ ok: false, code: 1, msg: 'withdraw error: read setting failed' }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    await slide()
    await flush()
    lowered = true
    await flush(10_000)
    expect(screen.getByText('Withdraw error: read setting failed. Nothing was sent. The amount changed. Check it before you confirm.')).toBeInTheDocument()
    // The coin's token is another now: the dialog returns by itself.
    await act(async () => { applyLending([makeMarket('USDC', 1000, 25, 1025, { tokenID: 'usdc.other' })]) })
    await flush(1_000)
    expect(screen.getByText("Nothing was sent. Something you chose can't be used any more. Check the choices, then continue.")).toBeInTheDocument()
  })

  it('leaves a refusal\'s note behind on Back, and the next coin\'s figures stand alone', async () => {
    posts['/api/rhea/sweep/preview'] = [async (b: { destAssetID: number }) => ({ ok: true, preview: { ...SWEEP, previewID: `s${b.destAssetID}`, destAssetID: b.destAssetID } })]
    posts['/api/rhea/sweep/execute'] = [{ ok: false, refused: true, code: 40, msg: 'preview again' }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    await slide()
    await flush()
    expect(screen.getByText(/nothing was sent/)).toBeInTheDocument()
    await click('Back')
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /USDC/ })) })
    await flush()
    expect(screen.getByRole('slider')).toBeInTheDocument()
    expect(screen.queryByText(/nothing was sent/)).toBeNull()
  })

  it('never shows the last coin\'s problem while the next coin\'s figures load', async () => {
    let answer: (v: unknown) => void = () => {}
    posts['/api/rhea/sweep/preview'] = [async (b: { destAssetID: number }) => b.destAssetID === btcID ? { ok: false, code: 46, msg: 'no route', details: { reason: 'noRoute' } } : await new Promise(resolve => { answer = resolve })]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    const noRoute = "The swap service can't pay out to this coin right now. Pick another."
    expect(screen.getByText(noRoute)).toBeInTheDocument()
    await click('Back')
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /USDC/ })) })
    await flush()
    expect(screen.queryByText(noRoute)).toBeNull()
    expect(text()).toContain('Checking the figures...')
    await act(async () => { answer({ ok: true, preview: { ...SWEEP, previewID: 's2', destAssetID: usdcEthID } }) })
    await flush()
    expect(screen.getByRole('slider')).toBeInTheDocument()
  })

  it('says figures for another coin couldn\'t be worked out, rather than checking on', async () => {
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: { ...SWEEP, destAssetID: usdcEthID } }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    expect(text()).toContain("Couldn't work out the figures.")
    expect(text()).not.toContain('Checking the figures...')
    expect(screen.queryByRole('slider')).toBeNull()
  })

  it('keeps an error\'s note beside a changed sweep', async () => {
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: SWEEP }, { ok: true, preview: { ...SWEEP, previewID: 's9', amount: '24000000', balance: '24000000' } }]
    posts['/api/rhea/sweep/execute'] = [{ ok: false, code: 1, msg: 'sweep error: read setting failed' }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    await slide()
    await flush()
    await flush(10_000)
    expect(screen.getByText('Sweep error: read setting failed. Nothing was sent. The amount changed. Check it before you confirm.')).toBeInTheDocument()
  })

  it('keeps a password note that was never answered beside a changed amount', async () => {
    app.appSettings.sendRequiresPassword = true
    let lowered = false
    posts['/api/rhea/withdraw/preview'] = [async () => ({ ok: true, preview: lowered ? { ...WITHDRAWAL, previewID: 'w9', gross: '499000000', amount: '498990000', lowered: true } : WITHDRAWAL })]
    posts['/api/rhea/withdraw/execute'] = [{ ok: false, code: 43, msg: 'wrong password' }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'wrong' } })
    await slide()
    await flush()
    lowered = true
    await flush(10_000)
    expect(screen.getByText("That password isn't right. The amount changed. Check it, then type your password again.")).toBeInTheDocument()
  })

  it('keeps a refusal\'s note beside a changed amount', async () => {
    let lowered = false
    posts['/api/rhea/withdraw/preview'] = [async () => ({ ok: true, preview: lowered ? { ...WITHDRAWAL, previewID: 'w9', gross: '499000000', amount: '498990000', lowered: true } : WITHDRAWAL })]
    posts['/api/rhea/withdraw/execute'] = [{ ok: false, refused: true, code: 40, msg: 'preview again' }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    await slide()
    await flush()
    const refusal = screen.getByRole('alert').textContent ?? ''
    expect(refusal).toMatch(/nothing was sent/)
    lowered = true
    await flush(10_000)
    expect(screen.getByRole('alert').textContent).toBe(`${refusal} The amount changed. Check it before you confirm.`)
  })

  it('shows the dropped-drag line once a password note is answered', async () => {
    app.appSettings.sendRequiresPassword = true
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
    posts['/api/rhea/withdraw/execute'] = [{ ok: false, code: 43, msg: 'wrong password' }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'wrong' } })
    await slide()
    await flush()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    hold()
    // The money not earning is gone, and with it the line that it may cover
    // a shortfall.
    await act(async () => { applyLending([makeMarket('USDC', 1000, 0, 1000)]) })
    expect(screen.getByText('The figures were updated. Check them and slide again.')).toBeInTheDocument()
  })

  it('says the amount changed without a password, once a drag is let go short', async () => {
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }, { ok: true, preview: LOWERED }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    const release = hold()
    await flush(10_000)
    expect(screen.queryByText('The amount changed. Check it before you confirm.')).toBeNull()
    await release(0.5)
    expect(screen.getByText('The amount changed. Check it before you confirm.')).toBeInTheDocument()
    expect(Number(slider().getAttribute('aria-valuenow'))).toBe(0)
    expect(executes('/api/rhea/withdraw/execute')).toEqual([])
  })

  it('sends the approved fee a drag began on, though one a base unit higher arrived during it', async () => {
    // A fee of 0.010000 and of 0.010001 USDC both show as $0.01.
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }, { ok: true, preview: { ...WITHDRAWAL, previewID: 'w2', fee: '10001' } }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    const release = hold()
    await flush(10_000)
    expect(executes('/api/rhea/withdraw/preview')).toHaveLength(2)
    await release()
    expect(executes('/api/rhea/withdraw/execute')).toEqual([{ previewID: 'w1', pass: '' }])
  })

  it('asks for the missing NEAR with the account, each with a copy button', async () => {
    posts['/api/rhea/withdraw/preview'] = [{ ok: false, code: 45, msg: 'needs NEAR', details: { nearMissing: '500000000000000000003', account: 'abc.multica.near' } }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    expect(screen.getByText('Your lending account needs a little NEAR for the fee')).toBeInTheDocument()
    const writes: string[] = []
    Object.assign(navigator, { clipboard: { writeText: async (s: string) => { writes.push(s) } } })
    await click('Copy NEAR to send')
    await click('Copy Your lending account')
    expect(writes).toEqual(['0.00050001', 'abc.multica.near'])
    expect(screen.queryByRole('slider')).toBeNull()
  })

  it('offers to lend or send what came back after it ended, and opens that series', async () => {
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
    posts['/api/rhea/withdraw/execute'] = [{ ok: true, op: op({ id: 'w', kind: 'withdraw', state: 'STRANDED', outcome: 'stranded', stranded: '499000000', amount: '500000000', previewID: 'w1' }) }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    await slide()
    await flush()
    expect(screen.getByRole('heading', { name: '$499.00 came back to your lending account' })).toBeInTheDocument()
    await click('Lend it')
    expect(nav.replace).toHaveBeenLastCalledWith({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' })
    await click('Send it to your wallet')
    expect(nav.replace).toHaveBeenLastCalledWith({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
  })
})

describe('money that isn\'t earning on the phone', () => {
  beforeEach(() => {
    applyLending([makeMarket('USDC', 1000, 25, 1025)])
  })

  it('picks where to send it as a step, then sends it with one execute', async () => {
    posts['/api/rhea/sweep/preview'] = [async (b: { destAssetID: number | null }) => ({ ok: true, preview: { ...SWEEP, destAssetID: b.destAssetID } })]
    posts['/api/rhea/sweep/execute'] = [{ ok: true, op: op({ id: 'sw', kind: 'sweep', state: 'EXECUTED', outcome: 'active', amount: '25000000', previewID: 's1', leg: { depositAddress: 'd' } }) }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    expect(screen.getByRole('heading', { name: 'Where to' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Lend it instead' })).toBeInTheDocument()
    expect(rheaPosts()).toEqual([])
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    expect(screen.getByRole('heading', { name: 'Send it to your wallet' })).toBeInTheDocument()
    expect(slider().getAttribute('aria-label')).toBe('Slide to send $25.00')
    await slide()
    expect(executes('/api/rhea/sweep/execute')).toEqual([{ previewID: 's1', pass: '' }])
    expect(rheaPosts()).toEqual(['/api/rhea/sweep/preview', '/api/rhea/sweep/execute'])
  })

  it('says no wallet can receive it, and how to set one up, when the list of coins is empty', async () => {
    replies['/api/intents/assets'] = { ok: true, assets: [] }
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    expect(text()).toContain('No wallet in Caribou can receive this money yet. Set up a wallet for a coin such as Bitcoin or USDC in Portfolio, then come back here.')
    expect(text()).not.toContain('Pick the coin to get.')
    expect(screen.queryAllByRole('radio')).toEqual([])
  })

  it('says why the slide is off while another transfer is being prepared', async () => {
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: { ...SWEEP, preparing: true } }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    expect(off()).toBe(true)
    expect(screen.getByText('Another transfer is being prepared. The slide works again once it is done.')).toBeInTheDocument()
  })

  it('says the lending account can\'t be read, rather than checking with nothing asked, and offers no lend', async () => {
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' })
    expect(screen.getByRole('slider')).toBeInTheDocument()
    await act(async () => { applyLending(null) })
    await flush(30_000)
    expect(executes('/api/rhea/sweep/preview')).toHaveLength(1)
    expect(screen.getByText("Your lending account can't be read right now. Caribou keeps trying.")).toBeInTheDocument()
    expect(text()).not.toContain('Checking the figures...')
    expect(screen.queryByRole('slider')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Send it to your wallet instead' })).toBeNull()
    // The header's close and the foot's.
    expect(screen.getAllByRole('button', { name: 'Close' })).toHaveLength(2)
  })

  it('says the account can\'t be read once a lost lend reopened while it can\'t be read is settled', async () => {
    let settled = false
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } }]
    posts['/api/rhea/sweep/execute'] = [async (b: { settle?: boolean }) => b.settle && settled ? { ok: false, refused: true, code: 40, msg: 'ended' } : { ok: false, errMsg: 'network error' }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' })
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    await slide()
    cleanup()
    applyLending(null)
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' })
    // While it is settled, it waits without the account.
    expect(screen.getByText("There was no answer from Caribou. It's checking whether your transfer started. Please wait.")).toBeInTheDocument()
    expect(screen.queryByText("Your lending account can't be read right now. Caribou keeps trying.")).toBeNull()
    settled = true
    await flush(3_000)
    expect(openTransfer()).toBeNull()
    expect(screen.getByText(/nothing was sent/)).toBeInTheDocument()
    expect(screen.getByText("Your lending account can't be read right now. Caribou keeps trying.")).toBeInTheDocument()
    expect(text()).not.toContain('Checking the figures...')
  })

  it('puts the unreadable account before an earlier problem', async () => {
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } }, { ok: false, code: 45, msg: 'needs NEAR', details: { nearMissing: '500000000000000000003', account: 'abc.multica.near' } }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' })
    await flush(10_000)
    expect(text()).toContain('abc.multica.near')
    await act(async () => { applyLending(null) })
    await flush()
    expect(screen.getByText("Your lending account can't be read right now. Caribou keeps trying.")).toBeInTheDocument()
    expect(text()).not.toContain('abc.multica.near')
    expect(screen.queryByRole('button', { name: 'Send it to your wallet instead' })).toBeNull()
  })

  it('lets a send ask for its figures while the lending account can\'t be read', async () => {
    applyLending(null)
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: SWEEP }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    expect(screen.getByRole('slider')).toBeInTheDocument()
    expect(screen.queryByText("Your lending account can't be read right now. Caribou keeps trying.")).toBeNull()
  })

  it('lets a take-out ask for its figures while the lending account can\'t be read', async () => {
    applyLending(null)
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    expect(executes('/api/rhea/withdraw/preview')).toHaveLength(1)
    expect(screen.getByRole('slider')).toBeInTheDocument()
  })

  it('lends it after the tick, with RHEA\'s terms linked in it', async () => {
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } }]
    posts['/api/rhea/sweep/execute'] = [{ ok: true, op: op({ id: 'sw', kind: 'sweep', state: 'SUPPLIED', outcome: 'active', amount: '25000000', previewID: 's1' }) }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' })
    expect(screen.getByRole('heading', { name: 'Lend it' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'terms' }).getAttribute('href')).toBe(RHEA_TERMS_URL)
    expect(text()).not.toContain('The lending pool is run by RHEA Finance.')
    expect(slider().getAttribute('aria-label')).toBe('Slide to lend $25.00')
    expect(off()).toBe(true)
    expect(screen.getByText('Tick the box above first.')).toBeInTheDocument()
    expect(screen.getByRole('checkbox').closest('.scroll')).not.toBeNull()
    // The other way is a quiet button in the body.
    const other = screen.getByRole('button', { name: 'Send it to your wallet instead' })
    expect(other.className).toContain('quiet')
    expect(other.closest('.scroll')).not.toBeNull()
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    await slide()
    expect(executes('/api/rhea/sweep/execute')).toEqual([{ previewID: 's1', pass: '' }])
    expect((executes('/api/rhea/sweep/preview')[0] as { destAssetID: unknown }).destAssetID).toBeNull()
  })

  it('drops a drag when the approved fee changes by one base unit, though its line reads the same', async () => {
    // Fees one yoctoNEAR apart read the same.
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: SWEEP }, { ok: true, preview: { ...SWEEP, previewID: 's2', fee: '3000000000000000000001' } },
      { ok: true, preview: { ...SWEEP, previewID: 's3', toSupply: true, destAssetID: null } }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    const release = hold()
    await flush(10_000)
    await release()
    expect(executes('/api/rhea/sweep/execute')).toEqual([])
    // The line says why; lending instead is other figures, and it goes.
    expect(screen.getByText('The figures were updated. Check them and slide again.')).toBeInTheDocument()
    await click('Lend it instead')
    await flush()
    expect(slider().getAttribute('aria-label')).toMatch(/^Slide to lend/)
    expect(screen.queryByText('The figures were updated. Check them and slide again.')).toBeNull()
  })

  it('ends with Lend it only for a coin Caribou lends', async () => {
    applyLending([makeMarket('USDC', 1000, 25, 1025), makeMarket('NEAR', 0, 12, 12, { tokenID: 'wrap.near', fiatTicker: 'NEAR' })])
    render(<WithNav nav={nav}><UnlentButtons tokenID='wrap.near' amount={12} /></WithNav>)
    expect(screen.queryByRole('button', { name: 'Lend it' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Send it to your wallet' })).toBeInTheDocument()
    cleanup()
    render(<WithNav nav={nav}><UnlentButtons tokenID={USDC_TOKEN} amount={25} /></WithNav>)
    expect(screen.getByRole('button', { name: 'Lend it' })).toBeInTheDocument()
  })

  it('offers no lending for a coin Caribou doesn\'t lend', async () => {
    applyLending([makeMarket('USDC', 1000, 25, 1025), makeMarket('NEAR', 0, 12, 12, { tokenID: 'wrap.near', fiatTicker: 'NEAR' })])
    await mount({ kind: 'unlent', tokenID: 'wrap.near', mode: 'lend' })
    expect(screen.getByRole('heading', { name: 'Where to' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Lend it instead' })).toBeNull()
    expect(executes('/api/rhea/sweep/preview')).toEqual([])
  })
})

describe('an open confirmation', () => {
  it('waits while a lost call is settled, and closing leaves it open', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    posts['/api/rhea/supply/execute'] = [{ ok: false, errMsg: 'network error' }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    await slide()
    expect(screen.getByText("There was no answer from Caribou. It's checking whether your transfer started. Please wait.")).toBeInTheDocument()
    expect(screen.queryByRole('slider')).toBeNull()
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Back' })).toBeNull()
    // The header's close and the foot's both close it.
    const closes = screen.getAllByRole('button', { name: 'Close' })
    expect(closes).toHaveLength(2)
    await act(async () => { fireEvent.click(closes[1]) })
    expect(nav.back).toHaveBeenCalled()
    expect(openTransfer()?.previewID).toBe('pv1')
  })

  it('says "Nothing was sent." first when a settled refusal returns the take-out to its first step', async () => {
    applyLending([makeMarket('USDC', 1000, 25, 1025)])
    let settled = false
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
    posts['/api/rhea/withdraw/execute'] = [async (b: { settle?: boolean }) => b.settle && settled ? { ok: false, refused: true, code: 40, msg: 'ended' } : { ok: false, errMsg: 'network error' }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    await slide()
    cleanup()
    // Reopened, the payout list no longer has the coin chosen.
    replies['/api/intents/assets'] = { ok: true, assets: [{ assetID: btcID }] }
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    settled = true
    await flush(3_000)
    expect(openTransfer()).toBeNull()
    expect(screen.getByLabelText('How much?')).toBeInTheDocument()
    expect(screen.getByText("Nothing was sent. Something you chose can't be used any more. Check the choices, then continue.")).toBeInTheDocument()
    expect(screen.queryByText(/didn't start/)).toBeNull()
    // The settled note went with the line: the next check step is clean.
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: { ...WITHDRAWAL, previewID: 'w2', destAssetID: btcID } }]
    await click('Continue')
    expect(screen.getByRole('slider')).toBeInTheDocument()
    expect(screen.queryByText(/nothing was sent/i)).toBeNull()
  })

  it('says "Nothing was sent." first when a settled refusal returns the sweep to its first step, and the next check step is clean', async () => {
    let settled = false
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: SWEEP }]
    posts['/api/rhea/sweep/execute'] = [async (b: { settle?: boolean }) => b.settle && settled ? { ok: false, refused: true, code: 40, msg: 'ended' } : { ok: false, errMsg: 'network error' }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    await slide()
    cleanup()
    // Reopened, the payout list no longer has Bitcoin.
    replies['/api/intents/assets'] = { ok: true, assets: [{ assetID: usdcEthID }] }
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    settled = true
    await flush(3_000)
    expect(openTransfer()).toBeNull()
    expect(screen.getByText("Nothing was sent. Something you chose can't be used any more. Check the choices, then continue.")).toBeInTheDocument()
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: { ...SWEEP, previewID: 's2', destAssetID: usdcEthID } }]
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /USDC/ })) })
    await flush()
    expect(screen.getByRole('slider')).toBeInTheDocument()
    expect(screen.queryByText(/nothing was sent/i)).toBeNull()
  })

  it('says "Nothing was sent." first when a refusal is followed by the balance going away', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    posts['/api/rhea/supply/execute'] = [{ ok: false, refused: true, code: 40, msg: 'preview again' }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    await slide()
    await flush()
    expect(screen.getByText(/nothing was sent/)).toBeInTheDocument()
    await act(async () => { app.notify({ type: 'walletstate', wallet: makeWallet(usdcEthID, { balance: bal(0) }) } as any) })
    await flush(1_000)
    expect(screen.getByText("Nothing was sent. Something you chose can't be used any more. Check the choices, then continue.")).toBeInTheDocument()
    expect(screen.queryByText(/so nothing was sent/)).toBeNull()
  })

  it('says only what moved when no answer came before the balance went away', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await act(async () => { app.notify({ type: 'walletstate', wallet: makeWallet(usdcEthID, { balance: bal(0) }) } as any) })
    await flush(1_000)
    expect(screen.getByText("Something you chose can't be used any more. Check the choices, then continue.")).toBeInTheDocument()
    expect(screen.queryByText(/Nothing was sent/)).toBeNull()
  })

  it('shows the series of its kind, whichever is opened, settles it, and keeps it through renders', async () => {
    applyLending([makeMarket('USDC', 1000, 25, 1025)])
    let settled = false
    const stranded = op({ id: 'w', kind: 'withdraw', state: 'STRANDED', outcome: 'stranded', stranded: '499000000', amount: '500000000', previewID: 'w1' })
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
    posts['/api/rhea/withdraw/execute'] = [async (b: { settle?: boolean }) => b.settle && settled ? { ok: true, op: stranded } : { ok: false, errMsg: 'network error' }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    await slide()
    expect(openTransfer()?.kind).toBe('withdraw')
    cleanup()
    // Add money is opened: the take-out is shown and settled.
    const view = await mount({ kind: 'addMoney', ticker: 'USDC' })
    expect(screen.getByRole('heading', { name: 'Take out' })).toBeInTheDocument()
    await view.rerender()
    expect(screen.getByRole('heading', { name: 'Take out' })).toBeInTheDocument()
    settled = true
    await flush(3_000)
    expect(openTransfer()).toBeNull()
    await view.rerender()
    expect(screen.getByRole('heading', { name: '$499.00 came back to your lending account' })).toBeInTheDocument()
    expect(executes('/api/rhea/supply/preview')).toEqual([])
    expect(executes('/api/rhea/withdraw/execute').every(b => (b as { settle?: boolean }).settle || (b as { pass?: string }).pass === '')).toBe(true)
  })
})

describe('the ends', () => {
  // end lends through to the execute answer given and returns the screen.
  async function supplyEnd (o: LendingOp) {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    posts['/api/rhea/supply/execute'] = [{ ok: true, op: o }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    await slide()
  }

  const buttons = () => screen.getAllByRole('button').map(b => b.textContent || b.getAttribute('aria-label'))

  it('ends a supply that started earning on its own screen', async () => {
    await supplyEnd(op({ previewID: 'pv1', walletAtoms: '2400000000', supplied: '2394700000' }))
    expect(screen.getByRole('heading', { name: 'Earning interest' })).toBeInTheDocument()
    expect(buttons()).toEqual(['Close', 'Done'])
  })

  for (const [name, o, after] of [
    ['partial', op({ previewID: 'pv1', state: 'SUPPLIED', outcome: 'partial', walletAtoms: '2400000000', supplied: '1000000000', stranded: '1394700000', leg: { depositAddress: 'd' } }), ['Close', 'Done']],
    ['stranded', op({ previewID: 'pv1', state: 'STRANDED', outcome: 'stranded', walletAtoms: '2400000000', stranded: '2394700000', leg: { depositAddress: 'd' } }), ['Close', 'Done']],
    ['refunded', op({ previewID: 'pv1', state: 'REFUNDED', outcome: 'failed', walletAtoms: '2400000000', leg: { depositAddress: 'd', depositTxID: '0x1' } }), ['Close', 'Try again', 'Done']],
    ['rejected', op({ previewID: 'pv1', state: 'DEPOSIT_FAILED', outcome: 'failed', walletAtoms: '2400000000' }), ['Close', 'Done']],
    ['failed', op({ previewID: 'pv1', state: 'FAILED', outcome: 'failed', walletAtoms: '2400000000', leg: { depositAddress: 'd', depositTxID: '0x1' } }), ['Close', 'Done']],
    ['dismissed', op({ previewID: 'pv1', state: 'DISMISSED', outcome: 'dismissed', walletAtoms: '2400000000' }), ['Close', 'Done']],
    ['unconfirmed', op({ previewID: 'pv1', state: 'FAILED', outcome: 'unconfirmed', walletAtoms: '2400000000' }), ['Close', 'Done']]
  ] as Array<[string, LendingOp, string[]]>) {
    it(`ends a supply that ${name === 'partial' || name === 'stranded' ? 'was' : 'ended'} ${name} with its title and buttons`, async () => {
      await supplyEnd(o)
      expect(screen.getByRole('heading', { name: supplyProgress(o, Date.now()).title })).toBeInTheDocument()
      expect(buttons()).toEqual(after)
    })
  }

  it('says a supply carries on while it is under way', async () => {
    const o = op({ previewID: 'pv1', state: 'DEPOSIT_SENT', outcome: 'active', walletAtoms: '2400000000', leg: { depositAddress: 'd', depositTxID: '0x1' } })
    await supplyEnd(o)
    expect(screen.getByRole('heading', { name: supplyProgress(o, Date.now()).title })).toBeInTheDocument()
    expect(text()).toContain('You can close this. It carries on by itself, and Activity keeps track.')
    // While it is under way the one closing button is Close.
    expect(buttons()).toEqual(['Close', 'Close'])
  })

  async function withdrawEnd (o: LendingOp) {
    applyLending([makeMarket('USDC', 1000, 0, 1000)])
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
    posts['/api/rhea/withdraw/execute'] = [{ ok: true, op: o }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    await slide()
    await flush()
  }

  const w = (over: Partial<LendingOp>) => op({ id: 'w', kind: 'withdraw', amount: '500000000', previewID: 'w1', ...over })
  for (const [name, o] of [
    ['done', w({ state: 'DONE', outcome: 'done', walletAtoms: '499000000', leg: { depositAddress: 'd' } })],
    ['partial', w({ state: 'PARTIAL', outcome: 'partial', walletAtoms: '200000000', stranded: '299000000', leg: { depositAddress: 'd' } })],
    ['stranded', w({ state: 'STRANDED', outcome: 'stranded', stranded: '499000000' })],
    ['dismissed', w({ state: 'DISMISSED', outcome: 'dismissed' })],
    ['not executed', w({ state: 'NOT_EXECUTED', outcome: 'failed' })],
    ['failed to execute', w({ state: 'EXEC_FAILED', outcome: 'failed' })],
    ['unattributed', w({ state: 'NONCE_CONSUMED_UNATTRIBUTED', outcome: 'failed' })],
    ['failed', w({ state: 'FAILED', outcome: 'failed', leg: { depositAddress: 'd' } })]
  ] as Array<[string, LendingOp]>) {
    it(`ends a take-out that ended ${name} with its title and one Done`, async () => {
      await withdrawEnd(o)
      const p = accountProgress(o, Date.now(), null)
      expect(screen.getByRole('heading', { name: p.title })).toBeInTheDocument()
      if (p.notice?.text) expect(text()).toContain(p.notice.text)
      expect(p.end).not.toBeNull()
      expect(buttons()).toEqual(['Close', 'Done'])
      await click('Done')
      expect(nav.back).toHaveBeenCalledTimes(1)
    })
  }

  it('ends a sweep with its title and the buttons of its end', async () => {
    applyLending([makeMarket('USDC', 1000, 25, 1025)])
    const o = op({ id: 'sw', kind: 'sweep', state: 'DONE', outcome: 'done', amount: '25000000', walletAtoms: '24900', previewID: 's1', leg: { depositAddress: 'd' } })
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: SWEEP }]
    posts['/api/rhea/sweep/execute'] = [{ ok: true, op: o }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    await slide()
    await flush()
    expect(screen.getByRole('heading', { name: accountProgress(o, Date.now()).title })).toBeInTheDocument()
    expect(buttons()).toEqual(['Close', 'Lend it', 'Send it to your wallet', 'Done'])
    await click('Done')
    expect(nav.back).toHaveBeenCalled()
  })
})

describe('typed amounts on the phone', () => {
  const was = [...numberLocales]
  const inLocale = (l: string) => { numberLocales.splice(0, numberLocales.length, l) }
  afterEach(() => { numberLocales.splice(0, numberLocales.length, ...was) })
  const field = () => screen.getByLabelText('How much?') as HTMLInputElement
  const cont = () => screen.getByRole('button', { name: 'Continue' }) as HTMLButtonElement
  const sent = (path: string) => vi.mocked(postJSON).mock.calls.filter(c => c[0] === path).map(c => c[1])
  const typeIn = (...vs: string[]) => { for (const v of vs) fireEvent.change(field(), { target: { value: v } }) }

  describe.each([
    ['adding money', { kind: 'addMoney', ticker: 'USDC' } as LendingLayer, '/api/rhea/supply/preview', (atoms: number) => ({ sourceAssetID: usdcEthID, tokenID: USDC_TOKEN, value: atoms })],
    ['taking out', { kind: 'takeOut', ticker: 'USDC' } as LendingLayer, '/api/rhea/withdraw/preview', (atoms: number) => expect.objectContaining({ amount: String(atoms) })]
  ])('%s', (_name, layer, path, body) => {
    beforeEach(() => {
      applyLending([makeMarket('USDC', 1000, 25, 1025)])
      posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
      posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }]
    })

    it('reads "12,50" typed in de-DE one character at a time as exactly 12.5', async () => {
      inLocale('de-DE')
      await mount(layer)
      typeIn('', '1', '12', '12,', '12,5', '12,50')
      expect(field().value).toBe('12,50')
      await click('Continue')
      expect(sent(path)).toEqual([body(12_500_000)])
    })

    it('keeps "12,50" in en-US as typed, with Continue off and how to write it', async () => {
      await mount(layer)
      typeIn('12,50')
      expect(field().value).toBe('12,50')
      expect(cont()).toBeDisabled()
      expect(screen.getByText('Write the amount like 1250.50.')).toBeInTheDocument()
    })

    it('shows "1,5" pasted over "2400", never the amount before', async () => {
      await mount(layer)
      typeIn('2400', '1,5')
      expect(field().value).toBe('1,5')
      expect(cont()).toBeDisabled()
    })

    it.each([['12.50 USDC'], ['1e-2']])('shows "%s" put over All as it is, with Continue off and All unset', async (put) => {
      await mount(layer)
      await click('All')
      expect(text()).toMatch(/all of this balance|All of it, as much as the pool lets out/)
      typeIn(put)
      expect(field().value).toBe(put)
      expect(cont()).toBeDisabled()
      expect(text()).not.toMatch(/all of this balance|All of it, as much as the pool lets out/)
      expect(screen.getByText('Write the amount like 1250.50.')).toBeInTheDocument()
    })

    it('pastes lines as one line with a space: "12\\n50" is not an amount, "250\\n" is 250', async () => {
      await mount(layer)
      const paste = (data: string) => {
        field().setSelectionRange(0, field().value.length)
        fireEvent.paste(field(), { clipboardData: { getData: () => data } })
      }
      paste('12\n50')
      expect(field().value).toBe('12 50')
      expect(cont()).toBeDisabled()
      expect(screen.getByText('Write the amount like 1250.50.')).toBeInTheDocument()
      paste('250\n')
      expect(field().value).toBe('250 ')
      await click('Continue')
      expect(sent(path)).toEqual([body(250_000_000)])
    })

    it('refuses "1.250" in de-DE rather than reading 1250 or 1.25', async () => {
      inLocale('de-DE')
      await mount(layer)
      typeIn('1.250')
      expect(field().value).toBe('1.250')
      expect(cont()).toBeDisabled()
      expect(screen.getByText('Write the amount like 1250,50.')).toBeInTheDocument()
      expect(sent(path)).toEqual([])
    })
  })

  it('writes All for adding money in de-DE, and it reads back to the same atoms', async () => {
    inLocale('de-DE')
    app.user!.assets[usdcEthID].wallet!.balance.available = 2400.5e6
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    typeIn('7')
    await click('All')
    expect(field().value).toBe('2400,5')
    await click('Continue')
    expect(sent('/api/rhea/supply/preview')).toEqual([{ sourceAssetID: usdcEthID, tokenID: USDC_TOKEN, value: 2400.5e6 }])
  })

  it.each([['ar-EG'], ['fa-IR']])('in %s takes "1.5", writes All with a point and gives the example with one', async (l) => {
    inLocale(l)
    app.user!.assets[usdcEthID].wallet!.balance.available = 2400.5e6
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    expect(field().value).toBe('2400.5')
    typeIn('1,5')
    expect(screen.getByText('Write the amount like 1250.50.')).toBeInTheDocument()
    typeIn('1.5')
    await click('Continue')
    expect(sent('/api/rhea/supply/preview')).toEqual([{ sourceAssetID: usdcEthID, tokenID: USDC_TOKEN, value: 1_500_000 }])
  })

  it('writes All for taking out in de-DE in its form, reading back to what is lent', async () => {
    inLocale('de-DE')
    applyLending([makeMarket('USDC', 1000.5, 25, 1025.5)])
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    await click('All')
    expect(field().value).toBe('1000,5')
    expect(atomsText(field().value, 6)).toBe('1000500000')
  })
})

describe('the check step as one column', () => {
  beforeEach(() => {
    applyLending([makeMarket('USDC', 1000, 25, 1025)])
  })

  it('shows a top-up that arrives at a renewal in the column, above the slide, and scrolls to it', async () => {
    posts['/api/rhea/withdraw/preview'] = [{ ok: true, preview: WITHDRAWAL }, { ok: false, code: 45, msg: 'needs NEAR', details: { nearMissing: '500000000000000000003', account: 'abc.multica.near' } }]
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
    expect(off()).toBe(false)
    expect(document.querySelector('.foot')).toBeNull()
    await flush(10_000)
    const lead = screen.getByText('Your lending account needs a little NEAR for the fee')
    expect(lead.closest('.scroll')).not.toBeNull()
    expect(document.querySelector('.foot')).toBeNull()
    expect(screen.getByRole('button', { name: 'Copy NEAR to send' })).toBeInTheDocument()
    expect(inOrder(screen.getByText('You take out'), lead, slider())).toBe(true)
    expect(off()).toBe(true)
    expect(scrolled.some(el => el.contains(lead))).toBe(true)
  })

  it('shows a problem with its button that arrives at a renewal in the column, and the button works', async () => {
    posts['/api/rhea/sweep/preview'] = [
      { ok: true, preview: SWEEP },
      { ok: false, code: 46, msg: 'fee cap', details: { reason: 'feeCap' } },
      { ok: true, preview: { ...SWEEP, previewID: 's3', toSupply: true, destAssetID: null } }
    ]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
    expect(off()).toBe(false)
    await flush(10_000)
    const lead = screen.getByText("RHEA's fee is more than $2 right now, the most Caribou accepts. Try again later.")
    expect(lead.closest('.scroll')).not.toBeNull()
    expect(inOrder(lead, slider())).toBe(true)
    expect(scrolled.some(el => el.contains(lead))).toBe(true)
    // The problem's own button lends instead; the quiet one gives way to it.
    expect(screen.getAllByRole('button', { name: 'Lend it instead' })).toHaveLength(1)
    expect(inOrder(lead, screen.getByRole('button', { name: 'Lend it instead' }))).toBe(true)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Lend it instead' })) })
    await flush()
    expect(screen.getByRole('heading', { name: 'Lend it' })).toBeInTheDocument()
  })

  it('scrolls to a transfer that appears in the list at a renewal, and lists the three newest', async () => {
    const at = (min: number) => new Date(NOW - min * 60_000).toISOString()
    const older = [1, 2, 3, 4].map(i => op({ id: `o${i}`, state: 'PENDING', outcome: 'active', walletAtoms: `${i}000000`, createdAt: at(10 + i) }))
    const fresh = op({ id: 'new', state: 'PENDING', outcome: 'active', walletAtoms: '9000000', createdAt: at(1) })
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: { ...SUPPLY, ops: older } }, { ok: true, preview: { ...SUPPLY, previewID: 'pv2', ops: [...older, fresh] } }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    expect(screen.getAllByRole('listitem').map(li => li.textContent)).toEqual([
      'You started lending $1.00 11 minutes ago. Caribou is checking on it.',
      'You started lending $2.00 12 minutes ago. Caribou is checking on it.',
      'You started lending $3.00 13 minutes ago. Caribou is checking on it.'
    ])
    expect(screen.getByText('and 1 more')).toBeInTheDocument()
    expect(scrolled).toEqual([])
    await flush(10_000)
    const entry = screen.getByText('You started lending $9.00 1 minute ago. Caribou is checking on it.')
    expect(screen.getByText('and 2 more')).toBeInTheDocument()
    expect(scrolled.some(el => el.contains(entry))).toBe(true)
    expect(inOrder(entry, slider())).toBe(true)
  })

  it('says to tick the box only when the tick is all that is missing', async () => {
    app.appSettings.sendRequiresPassword = true
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    const line = () => screen.queryByText('Tick the box above first.')
    expect(line()).toBeNull()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    expect(line()).toBeInTheDocument()
    expect(inOrder(screen.getByLabelText('App password'), line()!, slider())).toBe(true)
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    expect(line()).toBeNull()
    expect(off()).toBe(false)
  })

  it('says to tick the box for money that isn\'t earning only when the tick is all that is missing', async () => {
    app.appSettings.sendRequiresPassword = true
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' })
    expect(screen.queryByText('Tick the box above first.')).toBeNull()
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    expect(screen.getByText('Tick the box above first.')).toBeInTheDocument()
  })

  it.each([
    ['adding money', { kind: 'addMoney', ticker: 'USDC' } as LendingLayer, '/api/rhea/supply/preview', SUPPLY as unknown],
    ['taking out', { kind: 'takeOut', ticker: 'USDC' } as LendingLayer, '/api/rhea/withdraw/preview', WITHDRAWAL as unknown],
    ['lending money that isn\'t earning', { kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' } as LendingLayer, '/api/rhea/sweep/preview',
      { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } as unknown]
  ])('shows no password or slide while %s waits for its first figures', async (_name, layer, path, preview) => {
    app.appSettings.sendRequiresPassword = true
    let answer: (v: unknown) => void = () => {}
    posts[path] = [() => new Promise(resolve => { answer = resolve })]
    await mount(layer)
    if (layer.kind === 'takeOut') fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    if (layer.kind !== 'unlent') await click('Continue')
    expect(screen.queryByLabelText('App password')).toBeNull()
    expect(screen.queryByRole('slider')).toBeNull()
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByRole('link', { name: 'terms' })).toBeNull()
    expect(text()).toContain('Checking')
    posts[path] = [{ ok: true, preview }]
    await act(async () => { answer({ ok: true, preview }) })
    await flush()
    expect(screen.getByLabelText('App password')).toBeInTheDocument()
    expect(slider()).toBeInTheDocument()
  })

  it('keeps a refusal\'s note in sight while new figures are fetched, and scrolls to it when they come', async () => {
    let answer: (v: unknown) => void = () => {}
    const meanwhile = op({ id: 'meanwhile', state: 'PENDING', outcome: 'active', walletAtoms: '7000000', createdAt: new Date(NOW - 30_000).toISOString() })
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }, () => new Promise(resolve => { answer = resolve })]
    posts['/api/rhea/supply/execute'] = [{ ok: false, refused: true, code: 40, msg: 'preview again' }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
    expect(scrolled).toEqual([])
    await slide()
    await flush()
    const note = () => screen.getByText(/nothing was sent/)
    expect(note()).toBeInTheDocument()
    expect(text()).toContain('Checking the figures...')
    expect(screen.queryByRole('slider')).toBeNull()
    await act(async () => { answer({ ok: true, preview: { ...SUPPLY, previewID: 'pv2', ops: [meanwhile] } }) })
    await flush()
    // The transfer that turned up meanwhile is an arrival, and the view ends
    // at the note, directly below it.
    expect(scrolled.some(el => el.contains(screen.getByText(/You started lending \$7.00/)))).toBe(true)
    expect(scrolled[scrolled.length - 1].contains(note())).toBe(true)
    expect(inOrder(note(), slider())).toBe(true)
  })

  // After a refused release, the next previews come in turn: pending, a
  // failed fetch, valid figures, then figures that end the step. The note
  // says through each that nothing was sent.
  const openTake = async () => {
    await mount({ kind: 'takeOut', ticker: 'USDC' })
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
    await click('Continue')
  }
  const openSweep = async () => {
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await flush()
  }
  const openAdd = async () => {
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await act(async () => { fireEvent.click(screen.getByRole('checkbox')) })
  }
  it.each([
    ['adding money', 'supply', SUPPLY as any, openAdd, [
      ['the fee coin short', { ...SUPPLY, previewID: 'pv4', feeShort: true }],
      ['below the first-time minimum', { ...SUPPLY, previewID: 'pv5', belowCreationMinimum: true, creationMinimum: { amount: '5000000000', usd: '5000.00' } }]
    ]],
    ['taking out', 'withdraw', WITHDRAWAL as any, openTake, []],
    ['sending money that isn\'t earning', 'sweep', SWEEP as any, openSweep, []]
  ])('keeps a refusal\'s note on screen in every state while %s', async (_name, kind, preview, open, ends) => {
    let answer: (v: unknown) => void = () => {}
    posts[`/api/rhea/${kind}/preview`] = [
      { ok: true, preview },
      () => new Promise(resolve => { answer = resolve }),
      { ok: false, code: 0, msg: 'the pool is busy' },
      { ok: true, preview: { ...preview, previewID: 'pv3' } },
      ...(ends as Array<[string, unknown]>).map(([, pv]) => ({ ok: true, preview: pv }))
    ]
    posts[`/api/rhea/${kind}/execute`] = [{ ok: false, refused: true, code: 40, msg: 'preview again' }]
    await open()
    await slide()
    await flush()
    const note = () => screen.getByText(/nothing was sent/)
    const seen = (state: string) => expect(screen.queryByText(/nothing was sent/), state).not.toBeNull()
    seen('pending')
    expect(text()).toContain('Checking the figures...')
    expect(scrolled[scrolled.length - 1].contains(note())).toBe(true)
    await act(async () => { answer({ ok: false, code: 0, msg: 'the pool is busy' }) })
    await flush()
    seen('failed fetch')
    expect(screen.queryByRole('slider')).toBeNull()
    await flush(10_000)
    await flush(10_000)
    seen('valid')
    expect(screen.getByRole('slider')).toBeInTheDocument()
    for (const [i, [state]] of (ends as Array<[string, unknown]>).entries()) {
      scrolled.length = 0
      await flush(10_000)
      seen(state)
      expect(screen.queryByRole('slider')).toBeNull()
      // The note heads the body, above the figures. Coming from the slide,
      // it is scrolled to; from another ending it was already there.
      expect(inOrder(note(), screen.getByText('What it costs'))).toBe(true)
      expect(scrolled.some(el => el.contains(note()))).toBe(i === 0)
    }
  })

  it('scrolls nowhere when a fresh step\'s first figures come', async () => {
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: { ...SUPPLY, preparing: true } }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    expect(screen.getByText('Another transfer is being prepared. The slide works again once it is done.')).toBeInTheDocument()
    expect(scrolled).toEqual([])
  })

  it('leaves the view at a transfer that arrives while the keyboard comes up', async () => {
    app.appSettings.sendRequiresPassword = true
    const earlier = op({ id: 'earlier', state: 'PENDING', outcome: 'active', walletAtoms: '500000000', createdAt: new Date(NOW - 60_000).toISOString() })
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }, { ok: true, preview: { ...SUPPLY, previewID: 'pv2', ops: [earlier] } }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    await flush(9_900)
    await act(async () => { fireEvent.focus(screen.getByLabelText('App password')) })
    await flush(200)
    const entry = screen.getByText(/You started lending \$500.00/)
    expect(scrolled[scrolled.length - 1].contains(entry)).toBe(true)
    await flush(400)
    expect(scrolled[scrolled.length - 1].contains(entry)).toBe(true)
  })

  it('brings the slide into view when the password is focused, and again once the keyboard is up', async () => {
    app.appSettings.sendRequiresPassword = true
    posts['/api/rhea/supply/preview'] = [{ ok: true, preview: SUPPLY }]
    await mount({ kind: 'addMoney', ticker: 'USDC' })
    await click('Continue')
    scrolled = []
    await act(async () => { fireEvent.focus(screen.getByLabelText('App password')) })
    expect(scrolled.filter(el => el.contains(slider()))).toHaveLength(1)
    await flush(400)
    expect(scrolled.filter(el => el.contains(slider()))).toHaveLength(2)
  })
})

describe('a preview belongs to the visit that asked for it', () => {
  const field = () => screen.getByLabelText('How much?') as HTMLInputElement
  const typeIn = (v: string) => fireEvent.change(field(), { target: { value: v } })
  const tick = async () => {
    const box = screen.queryByRole('checkbox') as HTMLInputElement | null
    if (box && !box.checked) await act(async () => { fireEvent.click(box) })
  }
  const pick = async (name: RegExp) => {
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name })) })
    await flush()
  }
  type Series = {
    kind: string
    preview: object
    isA: (b: any) => boolean
    open: () => Promise<void>
    toB: () => Promise<void>
    toA: () => Promise<void>
  }
  const series: Array<[string, Series]> = [
    ['taking out', {
      kind: 'withdraw',
      preview: WITHDRAWAL,
      isA: b => b.amount === '500000000',
      open: async () => { await mount({ kind: 'takeOut', ticker: 'USDC' }); typeIn('500'); await click('Continue') },
      toB: async () => { await click('Back'); typeIn('100'); await click('Continue') },
      toA: async () => { await click('Back'); typeIn('500'); await click('Continue') }
    }],
    ['adding money', {
      kind: 'supply',
      preview: SUPPLY,
      isA: b => Number(b.value) === 2400e6,
      open: async () => { await mount({ kind: 'addMoney', ticker: 'USDC' }); await click('Continue'); await tick() },
      toB: async () => { await click('Back'); typeIn('100'); await click('Continue') },
      toA: async () => { await click('Back'); typeIn('2400'); await click('Continue'); await tick() }
    }],
    ['sending money that isn\'t earning', {
      kind: 'sweep',
      preview: SWEEP,
      isA: b => b.destAssetID === btcID,
      open: async () => { await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'send' }); await pick(/Bitcoin/) },
      toB: async () => { await click('Back'); await pick(/USDC/) },
      toA: async () => { await click('Back'); await pick(/Bitcoin/); await tick() }
    }]
  ]
  // previewsOf answers A with A1, then each of A's next previews in turn;
  // any other inputs fail. A2 is held until released.
  const previewsOf = (s: Series, next: Array<'fail' | 'A2'>) => {
    let release = () => {}
    let n = 0
    posts[`/api/rhea/${s.kind}/preview`] = [async (b: unknown) => {
      if (!s.isA(b)) return { ok: false, code: 46, msg: 'no route', details: { reason: 'noRoute' } }
      const k = n++
      if (k === 0) return { ok: true, preview: { ...s.preview, previewID: 'A1' } }
      if (next[k - 1] === 'fail') return { ok: false, code: 0, msg: 'the pool is busy' }
      return await new Promise(resolve => { release = () => resolve({ ok: true, preview: { ...s.preview, previewID: 'A2' } }) })
    }]
    posts[`/api/rhea/${s.kind}/execute`] = [{ ok: false, refused: true, code: 40, msg: 'preview again' }]
    return { release: async () => { await act(async () => { release() }); await flush() } }
  }
  const sentIDs = (s: Series) => executes(`/api/rhea/${s.kind}/execute`).map(b => (b as { previewID: string }).previewID)

  it.each(series)('needs a new preview of A after A\'s renewal and B fail, while %s', async (_name, s) => {
    const a2 = previewsOf(s, ['fail', 'A2'])
    await s.open()
    expect(screen.getByRole('slider')).toBeInTheDocument()
    await flush(10_000)
    expect(off()).toBe(true)
    await s.toB()
    await s.toA()
    // A1 is under 30 s old, but A's last word was a failure: nothing is
    // offered until A2.
    expect(text()).toContain('Checking the figures...')
    expect(screen.queryByRole('slider')).toBeNull()
    expect(sentIDs(s)).toEqual([])
    await a2.release()
    await slide()
    expect(sentIDs(s)).toEqual(['A2'])
  })

  it.each(series)('starts again from "Checking the figures..." on a return to A by Back, while %s', async (_name, s) => {
    const a2 = previewsOf(s, ['A2'])
    await s.open()
    expect(screen.getByRole('slider')).toBeInTheDocument()
    await s.toA()
    expect(text()).toContain('Checking the figures...')
    expect(screen.queryByRole('slider')).toBeNull()
    await a2.release()
    await slide()
    expect(sentIDs(s)).toEqual(['A2'])
  })

  it('keeps a lost lend\'s figures when its inputs go while it is settled', async () => {
    applyLending([makeMarket('USDC', 0, 25, 25)])
    posts['/api/rhea/sweep/preview'] = [{ ok: true, preview: { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } }]
    posts['/api/rhea/sweep/execute'] = [{ ok: false, errMsg: 'network error' }]
    await mount({ kind: 'unlent', tokenID: USDC_TOKEN, mode: 'lend' })
    await tick()
    await slide()
    // The lending account can't be read: the lend's inputs go, but the
    // transfer is frozen and keeps the preview it sent.
    await act(async () => { applyLending(null) })
    await flush()
    expect(screen.getByText("There was no answer from Caribou. It's checking whether your transfer started. Please wait.")).toBeInTheDocument()
    expect(text()).toContain('What it costs')
    expect(openTransfer()?.previewID).toBe('s1')
  })
})
