import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { lending } from '@caribou/shared/lending'
import { RHEA_PRIVACY_URL, RHEA_TERMS_URL } from '@caribou/shared/earnPage'
import { SupportedAsset } from '@caribou/shared/registry'
import { forgetPending, pendingSupply } from '@caribou/shared/addMoney'
import { numberLocales } from '@caribou/shared/amount'
import { applyNoLending, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import AddMoney from './AddMoney'

let replies: Record<string, unknown> = {}

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(),
  getJSON: vi.fn(async (path: string) => replies[path] ?? { ok: false, msg: 'not served' })
}))

const USDC_TOKEN = 'usdc.token'
const ethID = 60
const usdcEthID = 60001
const T0 = '2026-12-16T12:00:00Z'
const NOW = Date.parse(T0)
const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

const PREVIEW = {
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
  ops: [{
    id: 'earlier',
    kind: 'supply',
    state: 'SUPPLIED',
    outcome: 'done',
    tokenID: USDC_TOKEN,
    walletAssetID: usdcEthID,
    walletAtoms: '500000000',
    tokenDecimals: 6,
    supplied: '494000000',
    createdAt: new Date(NOW - 4 * 60_000).toISOString()
  }],
  preparing: false,
  timeEstimate: 60
}

beforeAll(async () => {
  vi.mocked(postJSON).mockResolvedValueOnce({})
  await loadLocale('en-US', 'add-money-dialog-test', true)
})

beforeEach(async () => {
  vi.useFakeTimers({ now: NOW, shouldAdvanceTime: true })
  resetApp()
  forgetPending()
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
  replies = {
    '/api/rhea/rates': { ok: true, rates: { markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN, now: { rate: 0.0945, time: T0 }, last30Days: { start: T0, end: T0, rate: 0.0889, per1000: 7, checked: true } }] } },
    '/api/rhea/markets': { ok: true, markets: { contractMode: 'Running', markets: [{ symbol: 'USDC', tokenID: USDC_TOKEN, decimals: 6, availableLiquidity: '1000000000', canDeposit: true, canWithdraw: true }] } }
  }
  applyNoLending()
  await lending.fetchRates()
  await lending.fetchPools()
  vi.mocked(postJSON).mockImplementation(async (path: string) => {
    if (path === '/api/rhea/supply/preview') return { ok: true, preview: PREVIEW }
    return { ok: false, refused: true, code: 40, msg: 'preview again' }
  })
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.mocked(postJSON).mockReset()
  forgetPending()
})

describe('the Add money dialog', () => {
  it('shows the check step figures, what was already lent, and the consent', async () => {
    render(<AddMoney ticker="USDC" />)
    expect(screen.getByText('Take it from')).toBeTruthy()
    expect(screen.getByText('2,400 USDC, all of this balance')).toBeTruthy()
    expect(vi.mocked(postJSON).mock.calls.filter(c => String(c[0]).startsWith('/api/rhea'))).toEqual([])

    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    expect(screen.getByText('2,400 USDC')).toBeTruthy()
    expect(screen.getByText('Principal after costs')).toBeTruthy()
    expect(screen.queryByText('Starts earning')).toBeNull()
    expect(screen.getByText('about 2,394.70 USDC')).toBeTruthy()
    // This supply opens the lending account: the minimum is tied to what it
    // leaves lent after the opening cost.
    expect(screen.getByText("The swap must deliver at least 2,380 USDC, which leaves about 2,379.70 USDC lent after the one-time opening cost. If it can't, the swap service should send your money back, less fees.")).toBeTruthy()
    // $5 for the swap, $0.30 to open the account and $0.15 of network fee.
    expect(screen.getByText('$5.45')).toBeTruthy()
    expect(screen.getByText("Includes Caribou's part, $4.80")).toBeTruthy()
    expect(screen.getByText('You lent $494.00 4 minutes ago.')).toBeTruthy()

    // A supply already listed is recorded, so no consent is asked, and the
    // button says another one. RHEA's terms are linked only from the
    // consent, so none is shown.
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByRole('link', { name: 'terms' })).toBeNull()
    const lend = screen.getByText('Lend another $2,400.00').closest('button')!
    expect(lend.disabled).toBe(false)
  })

  it('gives the plain minimum for a supply that opens no account', async () => {
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: true, preview: { ...PREVIEW, creating: false, creationFee: undefined } }))
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    expect(screen.getByText('Principal after costs')).toBeTruthy()
    expect(screen.getByText("The swap must deliver at least 2,380 USDC. If it can't, the swap service should send your money back, less fees.")).toBeTruthy()
  })

  it('asks for consent while no supply is recorded', async () => {
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: true, preview: { ...PREVIEW, ops: [] } }))
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    const lend = screen.getByText('Lend $2,400.00').closest('button')!
    expect(lend.disabled).toBe(true)
    const box = screen.getByRole('checkbox', { name: "I have read RHEA Finance's terms and privacy policy and I understand the risks" }) as HTMLInputElement
    // Each link opens its page in a new window, and leaves the tick alone.
    const terms = screen.getByRole('link', { name: 'terms' })
    const privacy = screen.getByRole('link', { name: 'privacy policy' })
    expect([terms.getAttribute('href'), terms.getAttribute('target'), terms.getAttribute('rel')]).toEqual([RHEA_TERMS_URL, '_blank', 'noopener noreferrer'])
    expect([privacy.getAttribute('href'), privacy.getAttribute('target'), privacy.getAttribute('rel')]).toEqual([RHEA_PRIVACY_URL, '_blank', 'noopener noreferrer'])
    fireEvent.click(terms)
    fireEvent.click(privacy)
    expect(box.checked).toBe(false)
    expect(lend.disabled).toBe(true)
    // The words tick it, and so does the box.
    fireEvent.click(screen.getByText(/I have read RHEA Finance's/))
    expect(box.checked).toBe(true)
    expect(lend.disabled).toBe(false)
    fireEvent.click(terms)
    expect(box.checked).toBe(true)
    fireEvent.click(box)
    expect(box.checked).toBe(false)
  })

  it('shows only the figures and the way to add more below the minimum', async () => {
    app.appSettings.sendRequiresPassword = true
    vi.mocked(postJSON).mockImplementation(async () => ({
      ok: true,
      preview: { ...PREVIEW, ops: [], belowCreationMinimum: true, creationMinimum: { amount: '5000000000', usd: '5000.00' } }
    }))
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    expect(screen.getByText('Too little for a first time')).toBeTruthy()
    expect(screen.getByText('2,400 USDC')).toBeTruthy()
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByText('App password')).toBeNull()
    expect(screen.queryByText(/^Lend/)).toBeNull()
    await act(async () => { fireEvent.click(screen.getByText('Add more')) })
    expect(screen.getByText('Take it from')).toBeTruthy()
  })

  it('leads a failed preview with its meaning, the server text in small type', async () => {
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: false, msg: 'quote service unreachable' }))
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    expect(screen.getByRole('alert').textContent).toBe("Couldn't work out the figures.Quote service unreachable")
    expect(screen.getByText('Quote service unreachable').className).toContain('fs12')
    // Without figures, no consent, password or button to lend is shown.
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByText(/^Lend/)).toBeNull()
    expect(screen.queryByText('Add more')).toBeNull()
    expect(screen.getByText('Close')).toBeTruthy()
  })

  it('shows the fee and how to get the fee coin when it falls short', async () => {
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: true, preview: { ...PREVIEW, ops: [], networkFee: { assetID: ethID, amount: 109_373, usd: '0.33' }, feeShort: true } }))
    const setForm = vi.spyOn(app, 'setForm')
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    expect(screen.getByText('You need a little more Ethereum first')).toBeTruthy()
    expect(screen.getByText('This transfer needs about 0.00011 ETH for the network fee.')).toBeTruthy()
    expect(screen.getByText('0.000109373 ETH · $0.33')).toBeTruthy()
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByText(/^Lend/)).toBeNull()
    fireEvent.click(screen.getByText('Get some'))
    expect(setForm).toHaveBeenCalledWith({ form: 'swap', data: { ticker: 'ETH', tickerSide: 'buy' } })
  })

  it('says the fee couldn\'t be estimated, until a preview has an estimate', async () => {
    let n = 0
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: true, preview: { ...PREVIEW, ops: [], ...(n++ === 0 ? { networkFee: undefined } : {}) } }))
    const setForm = vi.spyOn(app, 'setForm')
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    expect(screen.getByText("The network fee couldn't be estimated")).toBeTruthy()
    expect(screen.getByText('There may not be enough Ethereum in this wallet to pay it.')).toBeTruthy()
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByText(/^Lend/)).toBeNull()
    fireEvent.click(screen.getByText('Get some'))
    expect(setForm).toHaveBeenCalledWith({ form: 'swap', data: { ticker: 'ETH', tickerSide: 'buy' } })
    // The next preview has an estimate, and the notice goes.
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(screen.queryByText("The network fee couldn't be estimated")).toBeNull()
    expect(screen.getByText('Lend $2,400.00')).toBeTruthy()
  })

  it('offers to add more below the swap service minimum', async () => {
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: false, msg: 'The swap service takes at least 1.5 USDC.', code: 41 }))
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    expect(screen.getByRole('alert').textContent).toBe("That's less than the swap service takes.The swap service takes at least 1.5 USDC.")
    await act(async () => { fireEvent.click(screen.getByText('Add more')) })
    expect(screen.getByText('Take it from')).toBeTruthy()
  })

  it('shows only a spinner and the wait while a lost call is settled', async () => {
    app.appSettings.sendRequiresPassword = true
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/rhea/supply/preview') return { ok: true, preview: PREVIEW }
      return { ok: false, errMsg: 'network error' }
    })
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'secret' } })
    await act(async () => { fireEvent.click(screen.getByText('Lend another $2,400.00')) })
    expect(screen.getByText("There was no answer from Caribou. It's checking whether your transfer started. Please wait.")).toBeTruthy()
    expect(screen.queryByLabelText('App password')).toBeNull()
    expect(screen.queryByText(/^Lend/)).toBeNull()
    expect(screen.queryByText('Sending...')).toBeNull()
    expect(screen.queryByText("RHEA Finance's terms")).toBeNull()
    // Close leaves the transfer open, to be settled when opened again.
    const setForm = vi.spyOn(app, 'setForm')
    fireEvent.click(screen.getByText('Close'))
    expect(setForm).toHaveBeenCalledWith({ form: '', data: {} })
    expect(pendingSupply()?.previewID).toBe('pv1')
  })

  it('opens fresh figures after "Try again" on a refund', async () => {
    const refunded = { ...PREVIEW.ops[0], id: 'refunded', previewID: 'pv1', state: 'REFUNDED', outcome: 'failed', supplied: undefined, createdAt: new Date(NOW).toISOString(), leg: { depositAddress: 'a', depositTxID: '0x1' } }
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/rhea/supply/preview') return { ok: true, preview: PREVIEW }
      return { ok: true, op: refunded }
    })
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    await act(async () => { fireEvent.click(screen.getByText('Lend another $2,400.00')) })
    expect(screen.getByText('Your money was sent back')).toBeTruthy()
    await act(async () => { fireEvent.click(screen.getByText('Try again')) })
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(screen.getByText('about 2,394.70 USDC')).toBeTruthy()
    expect(screen.getByText('Lend another $2,400.00')).toBeTruthy()
    const previews = vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/supply/preview')
    expect(previews.length).toBe(2)
  })

  it('says a refusal sent nothing and checks the figures again', async () => {
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    await act(async () => { fireEvent.click(screen.getByText('Lend another $2,400.00')) })
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(screen.getByRole('alert').textContent).toContain('nothing was sent')
    const previews = vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/supply/preview')
    expect(previews.length).toBe(2)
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
const lendButton = () => screen.queryByText(/^Lend (another )?\$/)?.closest('button') ?? null

describe('what the last attempt came to', () => {
  // After a refused release, the next previews come in turn: pending, a
  // failed fetch, valid figures, then figures that end the step. The note
  // says through each that nothing was sent, and heads the body when there
  // is no button.
  it('keeps a refusal\'s note on screen in every state', async () => {
    let answer: (v: unknown) => void = () => {}
    queue({
      '/api/rhea/supply/preview': [
        { ok: true, preview: PREVIEW },
        () => new Promise(resolve => { answer = resolve }),
        { ok: true, preview: { ...PREVIEW, previewID: 'pv3' } },
        { ok: true, preview: { ...PREVIEW, previewID: 'pv4', networkFee: { assetID: ethID, amount: 109_373, usd: '0.33' }, feeShort: true } },
        { ok: true, preview: { ...PREVIEW, previewID: 'pv5', belowCreationMinimum: true, creationMinimum: { amount: '5000000000', usd: '5000.00' } } }
      ],
      '/api/rhea/supply/execute': [{ ok: false, refused: true, code: 40, msg: 'preview again' }]
    })
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    await act(async () => { fireEvent.click(lendButton()!) })
    await tick()
    const seen = (state: string) => expect(screen.queryByText(/nothing was sent/), state).not.toBeNull()
    const heads = () => Boolean(screen.getByText(/nothing was sent/).compareDocumentPosition(screen.getByText('What it costs')) & Node.DOCUMENT_POSITION_FOLLOWING)
    seen('pending')
    expect(screen.getByText('Checking the figures...')).toBeTruthy()
    await act(async () => { answer({ ok: false, code: 0, msg: 'the pool is busy' }) })
    await tick()
    seen('failed fetch')
    expect(lendButton()).toBeNull()
    await tick(10_000)
    seen('valid')
    expect(lendButton()).not.toBeNull()
    expect(heads()).toBe(false)
    await tick(10_000)
    seen('the fee coin short')
    expect(lendButton()).toBeNull()
    expect(heads()).toBe(true)
    await tick(10_000)
    seen('below the first-time minimum')
    expect(lendButton()).toBeNull()
    expect(heads()).toBe(true)
  })

  it('says "Nothing was sent." first when a refusal is followed by the balance going away', async () => {
    queue({
      '/api/rhea/supply/preview': [{ ok: true, preview: PREVIEW }],
      '/api/rhea/supply/execute': [{ ok: false, refused: true, code: 40, msg: 'preview again' }]
    })
    render(<AddMoney ticker="USDC" />)
    await act(async () => { fireEvent.click(screen.getByText('Continue')) })
    await act(async () => { fireEvent.click(lendButton()!) })
    await tick()
    expect(screen.getByText(/nothing was sent/)).toBeTruthy()
    await act(async () => { app.notify({ type: 'walletstate', wallet: makeWallet(usdcEthID, { balance: bal(0) }) } as any) })
    await tick(1_000)
    expect(screen.getByText("Nothing was sent. Something you chose can't be used any more. Check the choices, then continue.")).toBeTruthy()
    expect(screen.queryByText(/so nothing was sent/)).toBeNull()
  })
})

describe('the amount as typed', () => {
  const was = [...numberLocales]
  const inLocale = (l: string) => { numberLocales.splice(0, numberLocales.length, l) }
  afterEach(() => { numberLocales.splice(0, numberLocales.length, ...was) })
  const field = () => screen.getByLabelText('How much?') as HTMLInputElement
  const cont = () => screen.getByText('Continue').closest('button')!
  const previews = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/supply/preview').map(c => c[1])

  it('reads "12,50" typed in de-DE one character at a time as exactly 12.5', async () => {
    inLocale('de-DE')
    render(<AddMoney ticker="USDC" />)
    for (const v of ['', '1', '12', '12,', '12,5', '12,50']) fireEvent.change(field(), { target: { value: v } })
    expect(field().value).toBe('12,50')
    await act(async () => { fireEvent.click(cont()) })
    expect(previews()).toEqual([{ sourceAssetID: usdcEthID, tokenID: USDC_TOKEN, value: 12_500_000 }])
  })

  it('keeps "12,50" in en-US as typed, with Continue off and how to write it', () => {
    render(<AddMoney ticker="USDC" />)
    fireEvent.change(field(), { target: { value: '12,50' } })
    expect(field().value).toBe('12,50')
    expect(cont().disabled).toBe(true)
    expect(screen.getByText('Write the amount like 1250.50.')).toBeTruthy()
  })

  it('shows "1,5" pasted over the amount, never the amount before', () => {
    render(<AddMoney ticker="USDC" />)
    expect(field().value).toBe('2400')
    fireEvent.change(field(), { target: { value: '1,5' } })
    expect(field().value).toBe('1,5')
    expect(cont().disabled).toBe(true)
  })

  it.each([['12.50 USDC'], ['1e-2']])('shows "%s" put over All as it is, with Continue off and All unset', (put) => {
    render(<AddMoney ticker="USDC" />)
    fireEvent.click(screen.getByRole('button', { name: 'All' }))
    expect(screen.getByText('2,400 USDC, all of this balance')).toBeTruthy()
    fireEvent.change(field(), { target: { value: put } })
    expect(field().value).toBe(put)
    expect(cont().disabled).toBe(true)
    expect(screen.queryByText('2,400 USDC, all of this balance')).toBeNull()
    expect(screen.getByText('Write the amount like 1250.50.')).toBeTruthy()
  })

  it('pastes lines as one line with a space: "12\\n50" is not an amount, "1250\\n" is 1250', async () => {
    render(<AddMoney ticker="USDC" />)
    const paste = (data: string) => {
      field().setSelectionRange(0, field().value.length)
      fireEvent.paste(field(), { clipboardData: { getData: () => data } })
    }
    paste('12\n50')
    expect(field().value).toBe('12 50')
    expect(cont().disabled).toBe(true)
    expect(screen.getByText('Write the amount like 1250.50.')).toBeTruthy()
    paste('1250\n')
    expect(field().value).toBe('1250 ')
    await act(async () => { fireEvent.click(cont()) })
    expect(previews()).toEqual([{ sourceAssetID: usdcEthID, tokenID: USDC_TOKEN, value: 1250e6 }])
  })

  it('refuses "1.250" in de-DE rather than reading 1250 or 1.25', () => {
    inLocale('de-DE')
    render(<AddMoney ticker="USDC" />)
    fireEvent.change(field(), { target: { value: '1.250' } })
    expect(field().value).toBe('1.250')
    expect(cont().disabled).toBe(true)
    expect(screen.getByText('Write the amount like 1250,50.')).toBeTruthy()
  })

  it('writes All in de-DE, and it reads back to the same atoms', async () => {
    inLocale('de-DE')
    app.user!.assets[usdcEthID].wallet!.balance.available = 2400.5e6
    render(<AddMoney ticker="USDC" />)
    fireEvent.change(field(), { target: { value: '7' } })
    fireEvent.click(screen.getByRole('button', { name: 'All' }))
    expect(field().value).toBe('2400,5')
    await act(async () => { fireEvent.click(cont()) })
    expect(previews()).toEqual([{ sourceAssetID: usdcEthID, tokenID: USDC_TOKEN, value: 2400.5e6 }])
  })
})
