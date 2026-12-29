import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import { RHEA_PRIVACY_URL, RHEA_TERMS_URL } from '@caribou/shared/earnPage'
import app from '@caribou/shared/application'
import { lending } from '@caribou/shared/lending'
import { SupportedAsset } from '@caribou/shared/registry'
import { PREVIEW_REFRESH_MS, forgetOpen, openTransfer } from '@caribou/shared/transfer'
import { numberLocales } from '@caribou/shared/amount'
import { atomsText } from '@caribou/shared/takeOut'
import { applyLending, englishStrings, loadTestLocale, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import Modals from './Modals'
import { UnlentButtons } from './TransferParts'

let replies: Record<string, unknown> = {}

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
  ops: [],
  preparing: false
}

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
  ops: [] as unknown[],
  preparing: false
}

beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

beforeEach(async () => {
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
  applyLending([makeMarket('USDC', 1000, 25, 1025)])
  await lending.fetchRates()
  await lending.fetchPools()
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.mocked(postJSON).mockReset()
  vi.mocked(getJSON).mockClear()
  forgetOpen()
  resetApp()
})

async function show (form: string, data: Record<string, unknown>) {
  await act(async () => { render(<Modals fd={{ form, data }} />) })
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
}

async function toCheck () {
  fireEvent.change(screen.getByLabelText('How much?'), { target: { value: '500' } })
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Continue' })) })
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
}

describe('the Take out dialog', () => {
  it('shows what leaves, what arrives, what keeps earning and what it costs', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/rhea/withdraw/preview' ? { ok: true, preview: WITHDRAWAL } : { ok: false })
    await show('takeout', { ticker: 'USDC' })
    await toCheck()
    const text = document.body.textContent ?? ''
    expect(text).toContain('You take out500 USDC$500.00')
    expect(text).toContain('You get about499 USDC')
    expect(text).toContain('Keeps earning about$500.00')
    expect(text).toContain("Caribou's feenone")
    // The account also holds 25 USDC that isn't lent.
    expect(text).toContain("money in your account that isn't earning may cover some or all of the difference.")
    expect(screen.getByRole('button', { name: 'Take out $500.00' })).not.toBeDisabled()
    expect(text).not.toMatch(/I have read RHEA Finance's/)
  })

  it('asks for the missing NEAR with the account, each with a copy button, and opens no Send', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/rhea/withdraw/preview'
      ? { ok: false, code: 45, msg: 'needs NEAR', details: { nearMissing: '500000000000000000003', account: 'abc.multica.near' } }
      : { ok: false })
    const setForm = vi.fn()
    app.setForm = setForm
    await show('takeout', { ticker: 'USDC' })
    await toCheck()
    expect(screen.getByText('Your lending account needs a little NEAR for the fee')).toBeInTheDocument()
    expect(screen.getByText("Send 0.00050001 NEAR to this account, then try again. NEAR you already sent needs to arrive first. Caribou can't send NEAR. Send it from another NEAR wallet or an exchange.")).toBeInTheDocument()
    const writes: string[] = []
    Object.assign(navigator, { clipboard: { writeText: async (s: string) => { writes.push(s) } } })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Copy NEAR to send' })) })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Copy Your lending account' })) })
    expect(writes).toEqual(['0.00050001', 'abc.multica.near'])
    expect(setForm).not.toHaveBeenCalledWith(expect.objectContaining({ form: 'send' }))
  })

  it('shows a lost take-out when Send it is pressed, settles it, then offers to lend or send what is unlent', async () => {
    let settled = false
    vi.mocked(postJSON).mockImplementation(async (path: string, body: unknown) => {
      if (path === '/api/rhea/withdraw/preview') return { ok: true, preview: WITHDRAWAL }
      if (path === '/api/rhea/withdraw/execute') {
        if (!(body as { settle?: boolean }).settle || !settled) return { ok: false, errMsg: 'network error' }
        return {
          ok: true,
          op: { id: 'w', kind: 'withdraw', state: 'STRANDED', outcome: 'stranded', stranded: '499000000', tokenID: USDC_TOKEN, walletAssetID: usdcEthID, tokenDecimals: 6, amount: '500000000', previewID: 'w1', createdAt: T0 }
        }
      }
      return { ok: false }
    })
    await show('takeout', { ticker: 'USDC' })
    await toCheck()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Take out $500.00' })) })
    expect(openTransfer()?.kind).toBe('withdraw')
    cleanup()
    // Send it opens the Take out dialog, which settles the take-out.
    await show('unlent', { tokenID: USDC_TOKEN, mode: 'send' })
    expect(screen.getByRole('heading', { name: 'Take out' })).toBeInTheDocument()
    expect(vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/sweep/preview')).toEqual([])
    settled = true
    await act(async () => { await vi.advanceTimersByTimeAsync(3_000) })
    expect(screen.getByRole('heading', { name: '$499.00 came back to your lending account' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Lend it' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Send it to your wallet' })).toBeInTheDocument()
  })

  it('keeps the series chosen for an opening through renders after the settle', async () => {
    let settled = false
    vi.mocked(postJSON).mockImplementation(async (path: string, body: unknown) => {
      if (path === '/api/rhea/withdraw/preview') return { ok: true, preview: WITHDRAWAL }
      if (path === '/api/rhea/withdraw/execute') {
        if (!(body as { settle?: boolean }).settle || !settled) return { ok: false, errMsg: 'network error' }
        return {
          ok: true,
          op: { id: 'w', kind: 'withdraw', state: 'STRANDED', outcome: 'stranded', stranded: '499000000', tokenID: USDC_TOKEN, walletAssetID: usdcEthID, tokenDecimals: 6, amount: '500000000', previewID: 'w1', createdAt: T0 }
        }
      }
      return { ok: false }
    })
    await show('takeout', { ticker: 'USDC' })
    await toCheck()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Take out $500.00' })) })
    cleanup()
    // Add money is asked for while the take-out is open: the take-out is
    // shown and settled, and a render of the parent after each answer
    // keeps it.
    const fd = { form: 'addmoney', data: { ticker: 'USDC' } }
    let r: ReturnType<typeof render> | undefined
    await act(async () => { r = render(<Modals fd={fd} />) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(screen.getByRole('heading', { name: 'Take out' })).toBeInTheDocument()
    await act(async () => { r!.rerender(<Modals fd={fd} />) })
    expect(screen.getByRole('heading', { name: 'Take out' })).toBeInTheDocument()
    settled = true
    await act(async () => { await vi.advanceTimersByTimeAsync(3_000) })
    expect(openTransfer()).toBeNull()
    await act(async () => { r!.rerender(<Modals fd={fd} />) })
    expect(screen.getByRole('heading', { name: '$499.00 came back to your lending account' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Add money' })).toBeNull()
    expect(vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/supply/preview')).toEqual([])
  })

  it('opens a lending dialog fresh every time, also for the same coin', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/rhea/sweep/preview'
      ? { ok: false, code: 46, msg: 'no route', details: { reason: 'noRoute' } }
      : { ok: false })
    let r: ReturnType<typeof render> | undefined
    await act(async () => { r = render(<Modals fd={{ form: 'unlent', data: { tokenID: USDC_TOKEN, mode: 'send' } }} />) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(screen.getByText("The swap service can't pay out to this coin right now. Pick another.")).toBeInTheDocument()
    // "Lend it instead" is pressed elsewhere: a new opening, a fresh dialog.
    await act(async () => { r!.rerender(<Modals fd={{ form: 'unlent', data: { tokenID: USDC_TOKEN, mode: 'lend' } }} />) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(screen.getByRole('heading', { name: 'Lend it' })).toBeInTheDocument()
    expect(screen.queryByText("The swap service can't pay out to this coin right now. Pick another.")).toBeNull()
  })
  it('offers no lending for a coin Caribou doesn\'t lend', async () => {
    applyLending([makeMarket('USDC', 1000, 25, 1025), makeMarket('NEAR', 0, 12, 12, { tokenID: 'wrap.near', fiatTicker: 'NEAR' })])
    vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/rhea/sweep/preview'
      ? { ok: false, code: 46, msg: 'no route', details: { reason: 'noRoute' } }
      : { ok: false })
    // Opened to lend, it asks where to send it, with no "Lend it instead".
    await show('unlent', { tokenID: 'wrap.near', mode: 'lend' })
    expect(screen.queryByRole('button', { name: 'Lend it instead' })).toBeNull()
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(screen.getByText("The swap service can't pay out to this coin right now. Pick another.")).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Lend it instead' })).toBeNull()
    expect(vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/sweep/preview').every(c => (c[1] as { destAssetID: unknown }).destAssetID !== null)).toBe(true)
  })

  it('ends an operation with Lend it only for a coin Caribou lends', () => {
    applyLending([makeMarket('USDC', 1000, 25, 1025), makeMarket('NEAR', 0, 12, 12, { tokenID: 'wrap.near', fiatTicker: 'NEAR' })])
    render(<UnlentButtons tokenID="wrap.near" amount={12} />)
    expect(screen.queryByRole('button', { name: 'Lend it' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Send it to your wallet' })).toBeInTheDocument()
    cleanup()
    render(<UnlentButtons tokenID={USDC_TOKEN} amount={25} />)
    expect(screen.getByRole('button', { name: 'Lend it' })).toBeInTheDocument()
  })
})

// queue answers each path with its list in turn, keeping the last; a
// function is called with the body.
function queue (q: Record<string, unknown[]>) {
  vi.mocked(postJSON).mockImplementation(async (path: string, body: unknown) => {
    const l = q[path]
    if (!l || l.length === 0) return { ok: false }
    const a = l.length > 1 ? l.shift() : l[0]
    return typeof a === 'function' ? await a(body) : await a
  })
}

const tick = async (ms = 0) => { await act(async () => { await vi.advanceTimersByTimeAsync(ms) }) }
const goButton = () => screen.getAllByRole('button').find(b => /^(Take out|Send) .*\$/.test(b.textContent ?? ''))

describe('taking out All', () => {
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
  const pw = () => screen.getByLabelText('App password') as HTMLInputElement

  it('keeps the password typed while All grows, and clears it when All falls', async () => {
    app.appSettings.sendRequiresPassword = true
    queue({ '/api/rhea/withdraw/preview': [{ ok: true, preview: allOf(0, 'w1') }, { ok: true, preview: allOf(16, 'w2') }, { ok: true, preview: allOf(8, 'w3') }] })
    await show('takeout', { ticker: 'USDC' })
    fireEvent.click(screen.getByRole('button', { name: 'All' }))
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Continue' })) })
    await tick()
    fireEvent.change(pw(), { target: { value: 'sec' } })
    await tick(PREVIEW_REFRESH_MS)
    expect(vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/withdraw/preview')).toHaveLength(2)
    expect(pw().value).toBe('sec')
    expect(screen.queryByText('The amount changed. Check it, then type your password again.')).toBeNull()
    // Typing goes on where it was.
    fireEvent.change(pw(), { target: { value: 'secret' } })
    expect(pw().value).toBe('secret')
    await tick(PREVIEW_REFRESH_MS)
    expect(pw().value).toBe('')
    expect(screen.getByText('The amount changed. Check it, then type your password again.')).toBeInTheDocument()
  })

  it('clears the password when All rises past one part in ten thousand in steps that each stay within it', async () => {
    app.appSettings.sendRequiresPassword = true
    queue({ '/api/rhea/withdraw/preview': [{ ok: true, preview: allOf(0, 'w1') }, { ok: true, preview: allOf(90000, 'w2') }, { ok: true, preview: allOf(180000, 'w3') }] })
    await show('takeout', { ticker: 'USDC' })
    fireEvent.click(screen.getByRole('button', { name: 'All' }))
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Continue' })) })
    await tick()
    fireEvent.change(pw(), { target: { value: 'secret' } })
    await tick(PREVIEW_REFRESH_MS)
    expect(pw().value).toBe('secret')
    await tick(PREVIEW_REFRESH_MS)
    expect(pw().value).toBe('')
    expect(screen.getByText('The amount changed. Check it, then type your password again.')).toBeInTheDocument()
  })
})

describe('what the last attempt came to', () => {
  // After a refused release, the next previews come in turn: pending, a
  // failed fetch, then valid figures. The note says through each that
  // nothing was sent.
  it.each([
    ['taking out', 'withdraw', WITHDRAWAL as unknown, async () => {
      await show('takeout', { ticker: 'USDC' })
      await toCheck()
    }],
    ['sending money that isn\'t earning', 'sweep', SWEEP as unknown, async () => {
      await show('unlent', { tokenID: USDC_TOKEN, mode: 'send' })
      await act(async () => { fireEvent.click(screen.getByRole('radio', { name: /Bitcoin/ })) })
      await tick()
    }]
  ])('keeps a refusal\'s note on screen in every state while %s', async (_name, kind, preview, open) => {
    let answer: (v: unknown) => void = () => {}
    queue({
      [`/api/rhea/${kind}/preview`]: [
        { ok: true, preview },
        () => new Promise(resolve => { answer = resolve }),
        { ok: true, preview: { ...(preview as object), previewID: 'pv3' } }
      ],
      [`/api/rhea/${kind}/execute`]: [{ ok: false, refused: true, code: 40, msg: 'preview again' }]
    })
    await open()
    await act(async () => { fireEvent.click(goButton()!) })
    await tick()
    const seen = (state: string) => expect(screen.queryByText(/nothing was sent/), state).not.toBeNull()
    seen('pending')
    expect(screen.getByText('Checking the figures...')).toBeInTheDocument()
    await act(async () => { answer({ ok: false, code: 0, msg: 'the pool is busy' }) })
    await tick()
    seen('failed fetch')
    expect(goButton()).toBeUndefined()
    await tick(10_000)
    seen('valid')
    expect(goButton()).toBeDefined()
  })

  it('says "Nothing was sent." first when a settled refusal returns the take-out to its first step', async () => {
    let settled = false
    queue({
      '/api/rhea/withdraw/preview': [{ ok: true, preview: WITHDRAWAL }],
      '/api/rhea/withdraw/execute': [async (b: { settle?: boolean }) => b.settle && settled ? { ok: false, refused: true, code: 40, msg: 'ended' } : { ok: false, errMsg: 'network error' }]
    })
    await show('takeout', { ticker: 'USDC' })
    await toCheck()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Take out $500.00' })) })
    cleanup()
    // Reopened, the payout list no longer has the coin chosen.
    replies['/api/intents/assets'] = { ok: true, assets: [{ assetID: btcID }] }
    await show('takeout', { ticker: 'USDC' })
    settled = true
    await tick(3_000)
    expect(openTransfer()).toBeNull()
    expect(screen.getByLabelText('How much?')).toBeInTheDocument()
    expect(screen.getByText("Nothing was sent. Something you chose can't be used any more. Check the choices, then continue.")).toBeInTheDocument()
  })

  it('puts the unreadable account before an earlier problem', async () => {
    queue({ '/api/rhea/sweep/preview': [{ ok: true, preview: { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } }, { ok: false, code: 45, msg: 'needs NEAR', details: { nearMissing: '500000000000000000003', account: 'abc.multica.near' } }] })
    await show('unlent', { tokenID: USDC_TOKEN, mode: 'lend' })
    await tick(10_000)
    expect(screen.getAllByText(/abc\.multica\.near/).length).toBeGreaterThan(0)
    await act(async () => { applyLending(null) })
    await tick()
    expect(screen.getByText("Your lending account can't be read right now. Caribou keeps trying.")).toBeInTheDocument()
    expect(screen.queryByText(/abc\.multica\.near/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Send it to your wallet instead' })).toBeNull()
  })

  it('asks for the tick with RHEA\'s terms linked in it, and a link leaves the tick alone', async () => {
    queue({ '/api/rhea/sweep/preview': [{ ok: true, preview: { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } }] })
    await show('unlent', { tokenID: USDC_TOKEN, mode: 'lend' })
    const lend = screen.getByRole('button', { name: 'Lend $25.00' })
    const box = screen.getByRole('checkbox', { name: "I have read RHEA Finance's terms and privacy policy and I understand the risks" }) as HTMLInputElement
    expect(screen.getByRole('link', { name: 'terms' }).getAttribute('href')).toBe(RHEA_TERMS_URL)
    expect(screen.getByRole('link', { name: 'privacy policy' }).getAttribute('href')).toBe(RHEA_PRIVACY_URL)
    expect(document.body.textContent).not.toContain('The lending pool is run by RHEA Finance.')
    fireEvent.click(screen.getByRole('link', { name: 'privacy policy' }))
    expect(box.checked).toBe(false)
    expect(lend).toBeDisabled()
    fireEvent.click(screen.getByText(/I have read RHEA Finance's/))
    expect(box.checked).toBe(true)
    expect(lend).not.toBeDisabled()
  })

  it('says the lending account can\'t be read, rather than checking with nothing asked, and offers no lend', async () => {
    queue({ '/api/rhea/sweep/preview': [{ ok: true, preview: { ...SWEEP, toSupply: true, destAssetID: null, atomsOut: undefined, minAtomsOut: undefined } }] })
    await show('unlent', { tokenID: USDC_TOKEN, mode: 'lend' })
    expect(screen.getByRole('button', { name: 'Lend $25.00' })).toBeInTheDocument()
    await act(async () => { applyLending(null) })
    await tick(30_000)
    expect(vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/sweep/preview')).toHaveLength(1)
    expect(screen.getByText("Your lending account can't be read right now. Caribou keeps trying.")).toBeInTheDocument()
    expect(screen.queryByText('Checking the figures...')).toBeNull()
    expect(screen.queryByRole('button', { name: /^Lend / })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Send it to your wallet instead' })).toBeNull()
  })
})

describe('a take-out preview belongs to the visit that asked for it', () => {
  const amountTo = async (v: string) => {
    fireEvent.change(screen.getByLabelText('How much?'), { target: { value: v } })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Continue' })) })
    await tick()
  }
  const back = async () => { await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Back' })) }) }
  const button = () => screen.queryByRole('button', { name: 'Take out $500.00' }) as HTMLButtonElement | null
  const sentIDs = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/withdraw/execute').map(c => (c[1] as { previewID: string }).previewID)
  // previewsOf answers $500 with A1, then each next preview of $500 in
  // turn; $100 fails. A2 is held until released.
  const previewsOf = (next: Array<'fail' | 'A2'>) => {
    let release = () => {}
    let n = 0
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
      if (path === '/api/rhea/withdraw/execute') return { ok: false, refused: true, code: 40, msg: 'preview again' }
      if (path !== '/api/rhea/withdraw/preview') return { ok: false }
      if (body.amount !== '500000000') return { ok: false, code: 46, msg: 'no route', details: { reason: 'noRoute' } }
      const k = n++
      if (k === 0) return { ok: true, preview: { ...WITHDRAWAL, previewID: 'A1' } }
      if (next[k - 1] === 'fail') return { ok: false, code: 0, msg: 'the pool is busy' }
      return await new Promise(resolve => { release = () => resolve({ ok: true, preview: { ...WITHDRAWAL, previewID: 'A2' } }) })
    })
    return { release: async () => { await act(async () => { release() }); await tick() } }
  }

  it('needs a new preview of $500 after its renewal and $100 fail', async () => {
    const a2 = previewsOf(['fail', 'A2'])
    await show('takeout', { ticker: 'USDC' })
    await amountTo('500')
    expect(button()!.disabled).toBe(false)
    await tick(10_000)
    expect(button()!.disabled).toBe(true)
    await back()
    await amountTo('100')
    await back()
    await amountTo('500')
    expect(screen.getByText('Checking the figures...')).toBeInTheDocument()
    const b = button()
    expect(b === null || b.disabled).toBe(true)
    if (b) await act(async () => { fireEvent.click(b) })
    expect(sentIDs()).toEqual([])
    await a2.release()
    await act(async () => { fireEvent.click(button()!) })
    expect(sentIDs()).toEqual(['A2'])
  })

  it('starts again from "Checking the figures..." on a return to $500 by Back', async () => {
    const a2 = previewsOf(['A2'])
    await show('takeout', { ticker: 'USDC' })
    await amountTo('500')
    await back()
    await amountTo('500')
    expect(screen.getByText('Checking the figures...')).toBeInTheDocument()
    const b = button()
    expect(b === null || b.disabled).toBe(true)
    if (b) await act(async () => { fireEvent.click(b) })
    expect(sentIDs()).toEqual([])
    await a2.release()
    await act(async () => { fireEvent.click(button()!) })
    expect(sentIDs()).toEqual(['A2'])
  })
})

describe('the take-out amount as typed', () => {
  const was = [...numberLocales]
  const inLocale = (l: string) => { numberLocales.splice(0, numberLocales.length, l) }
  afterEach(() => { numberLocales.splice(0, numberLocales.length, ...was) })
  const field = () => screen.getByLabelText('How much?') as HTMLInputElement
  const cont = () => screen.getByRole('button', { name: 'Continue' }) as HTMLButtonElement
  const previews = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/withdraw/preview').map(c => (c[1] as { amount: string }).amount)
  beforeEach(() => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/rhea/withdraw/preview' ? { ok: true, preview: WITHDRAWAL } : { ok: false })
  })

  it('reads "12,50" typed in de-DE one character at a time as exactly 12.5', async () => {
    inLocale('de-DE')
    await show('takeout', { ticker: 'USDC' })
    for (const v of ['1', '12', '12,', '12,5', '12,50']) fireEvent.change(field(), { target: { value: v } })
    expect(field().value).toBe('12,50')
    await act(async () => { fireEvent.click(cont()) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(previews()).toEqual(['12500000'])
  })

  it('keeps "12,50" in en-US as typed, with Continue off and how to write it', async () => {
    await show('takeout', { ticker: 'USDC' })
    fireEvent.change(field(), { target: { value: '12,50' } })
    expect(field().value).toBe('12,50')
    expect(cont()).toBeDisabled()
    expect(screen.getByText('Write the amount like 1250.50.')).toBeTruthy()
  })

  it('shows "1,5" pasted over the amount, never the amount before', async () => {
    await show('takeout', { ticker: 'USDC' })
    fireEvent.change(field(), { target: { value: '2400' } })
    fireEvent.change(field(), { target: { value: '1,5' } })
    expect(field().value).toBe('1,5')
    expect(cont()).toBeDisabled()
  })

  it.each([['12.50 USDC'], ['1e-2']])('shows "%s" put over All as it is, with Continue off and All unset', async (put) => {
    await show('takeout', { ticker: 'USDC' })
    fireEvent.click(screen.getByRole('button', { name: 'All' }))
    expect(screen.getByText('All of it, as much as the pool lets out')).toBeTruthy()
    fireEvent.change(field(), { target: { value: put } })
    expect(field().value).toBe(put)
    expect(cont()).toBeDisabled()
    expect(screen.queryByText('All of it, as much as the pool lets out')).toBeNull()
    expect(screen.getByText('Write the amount like 1250.50.')).toBeTruthy()
  })

  it('pastes lines as one line with a space: "12\\n50" is not an amount, "250\\n" is 250', async () => {
    await show('takeout', { ticker: 'USDC' })
    const paste = (data: string) => {
      field().setSelectionRange(0, field().value.length)
      fireEvent.paste(field(), { clipboardData: { getData: () => data } })
    }
    paste('12\n50')
    expect(field().value).toBe('12 50')
    expect(cont()).toBeDisabled()
    expect(screen.getByText('Write the amount like 1250.50.')).toBeTruthy()
    paste('250\n')
    expect(field().value).toBe('250 ')
    await act(async () => { fireEvent.click(cont()) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(previews()).toEqual(['250000000'])
  })

  it('refuses "1.250" in de-DE rather than reading 1250 or 1.25', async () => {
    inLocale('de-DE')
    await show('takeout', { ticker: 'USDC' })
    fireEvent.change(field(), { target: { value: '1.250' } })
    expect(field().value).toBe('1.250')
    expect(cont()).toBeDisabled()
    expect(screen.getByText('Write the amount like 1250,50.')).toBeTruthy()
  })

  it('writes All in de-DE in its form, and what is lent reads back to the same atoms', async () => {
    inLocale('de-DE')
    applyLending([makeMarket('USDC', 1000.5, 25, 1025.5)])
    await show('takeout', { ticker: 'USDC' })
    fireEvent.click(screen.getByRole('button', { name: 'All' }))
    expect(field().value).toBe('1000,5')
    expect(atomsText(field().value, 6)).toBe('1000500000')
    // All asks for all of it.
    await act(async () => { fireEvent.click(cont()) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(previews()).toEqual([''])
  })
})
