import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import State from '@caribou/shared/state'
import { getJSON, postJSON } from '@caribou/shared/http'
import { ApprovalStatus, CoreNote, SupportedAsset, TrustlineState } from '@caribou/shared/registry'
import { IntentsAsset, IntentsPreview, IntentsSwap } from '@caribou/shared/intents'
import { buyAtoms, formatUsd, goldContent } from '@caribou/shared/gold'
import { englishStrings, loadTestLocale, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { BuyGold, SellGold, openBuyGold } from './GoldTrade'
import { modalBusy } from './modalBusy'

const english = englishStrings()

vi.mock('@caribou/shared/http', () => ({ getJSON: vi.fn(), postJSON: vi.fn() }))

const ethID = 60
const btcID = 0
const usdcID = 60003
const xautID = 60001
const paxgID = 60002
const ltcID = 2
const xrpID = 144
const rlusdID = 144002
const XAUT_RATE = 3648.43

const catalog: IntentsAsset[] = [
  { assetID: ethID, symbol: 'eth', intentsID: 'eth', decimals: 18, atomDecimals: 9, priceUSD: 3000, walletReady: true },
  { assetID: btcID, symbol: 'btc', intentsID: 'btc', decimals: 8, atomDecimals: 8, priceUSD: 100000, walletReady: true },
  { assetID: usdcID, symbol: 'usdc', intentsID: 'usdc', decimals: 6, atomDecimals: 6, priceUSD: 1, walletReady: true },
  { assetID: xautID, symbol: 'xaut', intentsID: 'xaut', decimals: 6, atomDecimals: 6, priceUSD: XAUT_RATE, walletReady: true },
  { assetID: paxgID, symbol: 'paxg', intentsID: 'paxg', decimals: 18, atomDecimals: 9, priceUSD: 3651.2, walletReady: true },
  { assetID: ltcID, symbol: 'ltc', intentsID: 'ltc', decimals: 8, atomDecimals: 8, priceUSD: 100, walletReady: false }
]

// xrpCatalog adds XRP and RLUSD, a token on the XRP Ledger that needs a trust
// line before it can be received.
const xrpCatalog: IntentsAsset[] = [
  ...catalog,
  { assetID: xrpID, symbol: 'xrp', intentsID: 'xrp', decimals: 6, atomDecimals: 6, priceUSD: 2, walletReady: true },
  { assetID: rlusdID, symbol: 'rlusd', intentsID: 'rlusd', decimals: 6, atomDecimals: 6, priceUSD: 1, walletReady: true }
]

function balance (available: number) {
  return { available, immature: 0, locked: 0, stamp: '', other: {} }
}

function ethToken (id: number, symbol: string, unit: string, name: string, cFactor: number, atoms: number | null, assetClass = 'Coins'): SupportedAsset {
  return makeAsset(id, symbol, {
    name,
    unitInfo: makeUnitInfo(unit, cFactor),
    assetClass,
    wallet: atoms === null ? undefined : makeWallet(id, { balance: balance(atoms) }),
    token: { networkID: ethID, name, unitInfo: makeUnitInfo(unit, cFactor), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

interface Fixture {
  xaut?: number | null
  // xautLocked is Tether Gold held but not yet spendable.
  xautLocked?: number
  paxg?: number
  eth?: number | null
  usdc?: number
  btc?: number
  // ltcSupported adds a catalog asset the wallet does not run.
  ltcSupported?: boolean
  // trustline adds an XRP wallet and an RLUSD wallet in this trust-line
  // state.
  trustline?: TrustlineState
}

let previewBodies: any[] = []
let executeBodies: any[] = []
let establishBodies: any[] = []
// previewReply builds the preview response for a request body.
let previewReply: (body: any) => any = sizedReply
// executeGate, when set, holds execute responses until it resolves.
let executeGate: Promise<void> | null = null

function sizedReply (body: any) {
  if (body.targetMinAtomsOut) {
    const target = body.targetMinAtomsOut
    return {
      ok: true,
      preview: preview({ atomsIn: 107_390_000, atomsOut: Math.ceil(target * 1.008), minAtomsOut: target, sized: true, sizedAtomsIn: 107_390_000 })
    }
  }
  if (body.originAssetID === xautID) return { ok: true, preview: preview({ atomsIn: body.value, atomsOut: 234_010_000, minAtomsOut: 231_670_000 }) }
  return { ok: true, preview: preview({ atomsIn: body.value, atomsOut: 29_400, minAtomsOut: 29_100 }) }
}

function preview (p: Partial<IntentsPreview>): IntentsPreview {
  return { atomsIn: 0, atomsOut: 0, minAtomsOut: 0, minAtomsIn: 0, amountInUSD: '', amountOutUSD: '', timeEstimate: 120, appFees: [], refundFee: '', withdrawFee: '', ...p }
}

function swapRecord (over: Partial<IntentsSwap>): IntentsSwap {
  return {
    depositAddress: 'dep-1', state: 'DEPOSIT_SENT', originAssetID: usdcID, destAssetID: xautID, originAsset: 'usdc', destAsset: 'xaut',
    atomsIn: 107_390_000, amountIn: '107.39', amountOut: '0.0294', atomsOut: 29_400, recipient: '', refundTo: '', deadline: '',
    timeEstimate: 120, createdAt: '', updatedAt: '2026-12-04T00:00:00Z', ...over
  }
}

function setup ({ xaut = 214000, xautLocked = 0, paxg = 0, eth = 1e8, usdc = 500e6, btc = 1e6, ltcSupported = false, trustline }: Fixture = {}) {
  const assets = [
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: eth === null ? undefined : makeWallet(ethID, { balance: balance(eth) }) }),
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID, { balance: balance(btc) }) }),
    ethToken(usdcID, 'usdc.eth', 'USDC', 'USD Coin', 1e6, usdc, 'Cash'),
    ethToken(xautID, 'xaut.eth', 'XAUT', 'Tether Gold', 1e6, xaut, 'Gold'),
    ethToken(paxgID, 'paxg.eth', 'PAXG', 'PAX Gold', 1e9, paxg, 'Gold')
  ]
  if (ltcSupported) assets.push(makeAsset(ltcID, 'ltc', { name: 'Litecoin', unitInfo: makeUnitInfo('LTC') }))
  if (trustline) {
    const xrpUI = makeUnitInfo('XRP', 1e6)
    assets.push(
      makeAsset(xrpID, 'xrp', { name: 'XRP', unitInfo: xrpUI, wallet: makeWallet(xrpID, { balance: balance(5e6) }) }),
      makeAsset(rlusdID, 'rlusd.xrp', {
        name: 'Ripple USD',
        unitInfo: makeUnitInfo('RLUSD', 1e6),
        wallet: makeWallet(rlusdID, { balance: balance(0), trustline }),
        token: { networkID: xrpID, name: 'Ripple USD', unitInfo: makeUnitInfo('RLUSD', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
      } as Partial<SupportedAsset>)
    )
    vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/intents/assets' ? { ok: true, assets: xrpCatalog } : { ok: true, swaps: [] })
  }
  const xautWallet = assets.find(a => a.id === xautID)?.wallet
  if (xautWallet) xautWallet.balance.locked = xautLocked
  app.user = makeUser(assets, { [ethID]: 3000, [btcID]: 100000, [usdcID]: 1, [xautID]: XAUT_RATE, [paxgID]: 3651.2 })
  app.prepareTickerAssets()
}

// settle runs the preview debounce and lets responses apply.
async function settle () {
  await act(async () => { await vi.advanceTimersByTimeAsync(400) })
}

async function show (el: JSX.Element) {
  const r = render(el)
  await settle()
  return r
}

function type (label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } })
}

function click (name: string | RegExp) {
  fireEvent.click(screen.getByRole('button', { name }))
}

function sendNote (swap: IntentsSwap) {
  act(() => {
    for (const r of Object.values(app.noteReceivers)) r({ type: 'intentsswap', swap } as unknown as CoreNote)
  })
}

const xautContent = () => goldContent('XAUT')!

// unlistGold serves a swap catalog without Tether Gold.
function unlistGold () {
  vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/intents/assets' ? { ok: true, assets: catalog.filter(a => a.assetID !== xautID) } : { ok: true, swaps: [] })
}

// failCatalog fails the swap catalog fetch, as getJSON reports a network
// or server error; listCatalog serves it again.
function failCatalog () {
  vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/intents/assets' ? { ok: false, errMsg: 'dial tcp: connection refused' } : { ok: true, swaps: [] })
}

function listCatalog () {
  vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/intents/assets' ? { ok: true, assets: catalog } : { ok: true, swaps: [] })
}

beforeAll(async () => {
  await loadTestLocale(english)
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
})

beforeEach(() => {
  vi.useFakeTimers()
  localStorage.clear()
  resetApp()
  State.storeLocal(State.goldUnitLK, 'g')
  previewBodies = []
  executeBodies = []
  establishBodies = []
  previewReply = sizedReply
  executeGate = null
  vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/intents/assets' ? { ok: true, assets: catalog } : { ok: true, swaps: [] })
  vi.mocked(postJSON).mockImplementation(async (path: string, body?: any) => {
    switch (path) {
      // About $0.50 for a bitcoin send and $0.42 in ETH for the rest.
      case '/api/feestate': return { ok: true, feeState: { rate: 10, send: body.assetID === btcID ? 500 : 140_000 } }
      case '/api/intents/preview':
        previewBodies.push(body)
        return previewReply(body)
      case '/api/establishtrustline':
        establishBodies.push(body)
        return { ok: true }
      case '/api/intents/execute':
        executeBodies.push(body)
        if (executeGate) await executeGate
        return { ok: true, swap: swapRecord({ originAssetID: body.originAssetID, destAssetID: body.destAssetID, atomsIn: body.value }) }
    }
    return { ok: false }
  })
  vi.spyOn(app, 'setForm').mockImplementation(() => {})
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
  resetApp()
})

// toBuyProgress buys 0.913 g with USDC and returns on the progress screen.
async function toBuyProgress () {
  await show(<BuyGold />)
  type('grams', '0.913')
  click('Continue')
  fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
  click('Continue')
  await settle()
  fireEvent.click(screen.getByRole('button', { name: /^Buy .* of gold$/ }))
  await settle()
}

// toSellProgress sells half the Tether Gold for USDC and returns on the
// progress screen.
async function toSellProgress () {
  await show(<SellGold />)
  click('50%')
  click('Continue')
  fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
  click('Continue')
  await settle()
  fireEvent.click(screen.getByRole('button', { name: /^Sell .* of gold$/ }))
  await settle()
}

// The ways a swap ends without delivering, as the core records them, with
// the outcome line for a payment in this ticker and whether the swap needs
// attention.
const failures: Array<[string, Partial<IntentsSwap>, (ticker: string) => string, boolean]> = [
  ['refunded', { state: 'REFUNDED' }, tk => `The swap couldn't finish, so the ${tk} came back to this wallet.`, false],
  ['rejected on-chain', { state: 'DEPOSIT_FAILED' }, tk => `The network turned the payment down, so the ${tk} never left this wallet. Only the network fee was spent.`, false],
  ['never seen by the service', { state: 'FAILED', inferred: true, inferredFrom: 'PENDING_DEPOSIT' } as Partial<IntentsSwap>,
    tk => `This swap needs attention. The swap service didn't finish it or send the ${tk} back. Its details show the deposit address and transaction to check.`, true],
  ['incomplete and not refunded', { state: 'FAILED', inferred: true, inferredFrom: 'INCOMPLETE_DEPOSIT' } as Partial<IntentsSwap>,
    tk => `This swap needs attention. The swap service didn't finish it or send the ${tk} back. Its details show the deposit address and transaction to check.`, true]
]

describe('A swap that ends without delivering', () => {
  for (const [series, run, ticker, over] of [
    ['Buy', toBuyProgress, 'USDC', {}],
    ['Sell', toSellProgress, 'gold', { originAssetID: xautID, destAssetID: usdcID, originAsset: 'xaut', destAsset: 'usdc', atomsIn: 75_000 }]
  ] as const) {
    for (const [name, state, line, attention] of failures) {
      it(`${series}: words a swap ${name} by what the core reports`, async () => {
        setup({ xaut: 150_000 })
        await run()
        sendNote(swapRecord({ ...over, ...state, depositTxID: 'tx', updatedAt: '2026-12-04T00:01:00Z' }))
        expect(screen.getByRole('alert')).toHaveTextContent(line(ticker))
        // A rejected payment is named as not sent; the rest were sent.
        const first = series === 'Buy' ? /^107\.39 USDC (not )?sent$/ : /^2\.332 g of gold (not )?sent$/
        expect(screen.getByText(first).textContent!.includes('not sent')).toBe(state.state === 'DEPOSIT_FAILED')
        const details = screen.queryByRole('button', { name: 'Swap details' })
        if (!attention) {
          expect(details).toBeNull()
          return
        }
        fireEvent.click(details!)
        expect(app.setForm).toHaveBeenCalledWith({ form: 'swap', data: { depositAddress: 'dep-1' } })
      })
    }
  }
})

describe('Buy gold', () => {
  it('stops at the first step when the swap catalog lacks Tether Gold', async () => {
    setup()
    unlistGold()
    render(<BuyGold />)
    // Before the catalog arrives the series starts as usual.
    expect(screen.getByText('How much?')).toBeInTheDocument()
    await settle()
    expect(screen.getByText('Gold trading is not available in this wallet right now.')).toBeInTheDocument()
    expect(screen.queryByText('How much?')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Continue' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    click('Close')
    expect(app.setForm).toHaveBeenCalledWith({ form: '', data: {} })
  })

  it('offers a retry when the swap catalog fails to load, and recovers', async () => {
    setup()
    failCatalog()
    await show(<BuyGold />)
    expect(screen.getByText('Gold trading is not available in this wallet right now.')).toBeInTheDocument()
    expect(screen.queryByText(/connection refused/)).toBeNull()
    expect(screen.queryByText('How much?')).toBeNull()
    listCatalog()
    click('Retry')
    await settle()
    expect(screen.queryByText('Gold trading is not available in this wallet right now.')).toBeNull()
    type('grams', '0.913')
    await settle()
    expect(previewBodies.at(-1)).toMatchObject({ originAssetID: btcID, destAssetID: xautID })
    click('Continue')
    expect(screen.getByRole('radio', { name: /USD Coin/ })).toBeInTheDocument()
  })

  it('runs the activation dialog first without a Tether Gold wallet, then returns', () => {
    setup({ xaut: null })
    openBuyGold()
    expect(app.setForm).toHaveBeenCalledWith({
      form: 'activateasset',
      data: {
        ticker: 'XAUT',
        returnTo: { form: 'buygold', data: {} },
        labels: { note: 'Tether Gold needs to be added to this wallet before it can be bought.', cancel: 'Cancel', confirm: 'Add Tether Gold' }
      }
    })
    vi.mocked(app.setForm).mockClear()
    setup()
    openBuyGold()
    expect(app.setForm).toHaveBeenCalledWith({ form: 'buygold', data: {} })
  })

  it('says the activation also sets up Ethereum when it has no wallet', () => {
    setup({ xaut: null, eth: null })
    openBuyGold()
    expect(vi.mocked(app.setForm).mock.calls[0][0].data.labels.note)
      .toBe('Tether Gold needs to be added to this wallet before it can be bought. This also sets up Ethereum, which Tether Gold runs on.')
  })

  it('shows the holding before the amount', async () => {
    setup()
    await show(<BuyGold />)
    expect(screen.getByText('You hold').nextSibling).toHaveTextContent(/^6\.656 g \$\d/)
  })

  it('says none yet with no gold held', async () => {
    setup({ xaut: 0 })
    await show(<BuyGold />)
    expect(screen.getByText('You hold').nextSibling).toHaveTextContent('None yet')
  })

  it('sizes a weight entry and shows the holding after it', async () => {
    setup()
    await show(<BuyGold />)
    expect(screen.getByText('Step 1 of 3')).toBeInTheDocument()
    type('grams', '0.913')
    await settle()
    const target = buyAtoms(0.913, 1e6, xautContent())
    expect(previewBodies.at(-1)).toMatchObject({ originAssetID: btcID, destAssetID: xautID, targetMinAtomsOut: target, slippageBps: 100 })
    expect(screen.getByText("Then you'd hold").nextSibling).toHaveTextContent(/^7\.56/)
    expect(screen.getByText('Beaten into gold leaf')).toBeInTheDocument()
    // $107.09, rounded up as costs are.
    expect(screen.getByText('about $108')).toBeInTheDocument()
    expect(screen.getByText('Gold today: $117.30 per gram')).toBeInTheDocument()
  })

  it('names the holding as solid gold once it passes the switch', async () => {
    setup({ xaut: 1e6 })
    await show(<BuyGold />)
    type('grams', '1')
    await settle()
    expect(screen.getByText("Then you'd hold").nextSibling).toHaveTextContent(/^32\.10/)
    expect(screen.getByText('In solid gold')).toBeInTheDocument()
    expect(screen.queryByText('Beaten into gold leaf')).toBeNull()
  })

  it('offers the goal first, then dollar amounts', async () => {
    setup()
    await show(<BuyGold />)
    const chips = screen.getAllByRole('button', { pressed: false }).filter(b => b.className.includes('filter-pill'))
    expect(chips.map(c => c.textContent)).toEqual(['Enough for a king-size bed · about $108', '$25', '$100', '$500'])
    fireEvent.click(chips[0])
    expect(screen.getByLabelText('grams')).toHaveValue('0.9133')
    expect(chips[0]).toHaveAttribute('aria-pressed', 'true')
  })

  it('lists what can pay, largest first, with the reasons others cannot', async () => {
    // USDC has no ETH for its fee; BTC holds $1,000.
    setup({ eth: 0, usdc: 500e6 })
    await show(<BuyGold />)
    type('grams', '10')
    click('Continue')
    const rows = screen.getAllByRole('radio')
    expect(rows.map(r => r.textContent)).toEqual([
      expect.stringMatching(/^Bitcoin.*Not enough\$1,000\.00$/),
      expect.stringMatching(/^USD Coin.*Not enough ETH to cover the network fee\.\$500\.00$/)
    ])
    expect(rows.every(r => (r as HTMLButtonElement).disabled)).toBe(true)
    expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled()
  })

  it('counts the slippage, fee and pricing allowance only for a weight entry', async () => {
    // 8.40 g is about $985.3: under BTC's $1,000 with the 1% slippage
    // allowance alone, over it with the 0.5% pricing allowance as well.
    setup()
    await show(<BuyGold />)
    type('grams', '8.40')
    click('Continue')
    expect(screen.getByRole('radio', { name: /Bitcoin/ })).toBeDisabled()
    click('Back')
    click('Enter dollars instead')
    type('Dollars', '986')
    click('Continue')
    expect(screen.getByRole('radio', { name: /Bitcoin/ })).toBeEnabled()
  })

  it('points to Receive with nothing to pay with', async () => {
    setup({ eth: 0, usdc: 0, btc: 0 })
    await show(<BuyGold />)
    type('grams', '1')
    click('Continue')
    expect(screen.getByText("There's nothing in this wallet to pay with yet. Receive some Bitcoin, Ether or USD Coin first.")).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Continue' })).toBeNull()
    click('Receive')
    expect(app.setForm).toHaveBeenCalledWith({ form: 'receive', data: {} })
    click('Close')
    expect(app.setForm).toHaveBeenCalledWith({ form: '', data: {} })
  })

  it('checks a sized purchase with the minimum as the headline and buys it', async () => {
    setup()
    await show(<BuyGold />)
    type('grams', '0.913')
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    click('Continue')
    await settle()
    const target = buyAtoms(0.913, 1e6, xautContent())
    expect(screen.getByText('Step 3 of 3')).toBeInTheDocument()
    expect(screen.getByText('107.39 USDC')).toBeInTheDocument()
    expect(screen.getByText(`0.0${String(target).slice(0, 5)} XAUT · Tether Gold`)).toBeInTheDocument()
    expect(screen.getByText('At least 0.9130 g of gold')).toBeInTheDocument()
    expect(screen.getByText(/^likely about 0\.92/)).toBeInTheDocument()
    expect(screen.getByRole('img', { name: "The least this swap can deliver. If it can't deliver at least this, the payment comes back to this wallet." })).toBeInTheDocument()
    expect(screen.queryByText("Least you'd get")).toBeNull()
    expect(screen.getByText('During the swap')).toBeInTheDocument()
    expect(screen.getByText('The swap service holds the payment')).toBeInTheDocument()
    const buy = screen.getByRole('button', { name: /^Buy .* of gold$/ })
    expect(buy.textContent).toBe('Buy 0.9130 g of gold')
    expect(buy).toBeEnabled()
    fireEvent.click(buy)
    await settle()
    expect(executeBodies).toEqual([expect.objectContaining({ originAssetID: usdcID, destAssetID: xautID, value: 107_390_000, exactOutput: false, minAtomsOut: target, targetMinAtomsOut: target })])

    expect(screen.getByText('Buying gold')).toBeInTheDocument()
    expect(screen.getByText('107.39 USDC sent')).toBeInTheDocument()
    expect(screen.getByText("You can close this. The gold still arrives. If the swap can't finish, the swap service sends the USDC back.")).toBeInTheDocument()
    sendNote(swapRecord({ state: 'SUCCESS', depositTxID: 'tx', updatedAt: '2026-12-04T00:01:00Z' }))
    expect(screen.getByText('Gold bought')).toBeInTheDocument()
    expect(screen.getByText(/^You bought .* for 107\.39 USDC$/)).toBeInTheDocument()
    expect(screen.getByText('Your gold now')).toBeInTheDocument()
    expect(screen.getByText('Beaten into gold leaf')).toBeInTheDocument()
  })

  it('states the fees as a share of a purchase that costs more than the gold is worth', async () => {
    setup()
    // About $108 of gold for 120 USDC.
    previewReply = body => {
      const r = sizedReply(body)
      if (body.targetMinAtomsOut) r.preview = { ...r.preview, atomsIn: 120_000_000, sizedAtomsIn: 120_000_000 }
      return r
    }
    await show(<BuyGold />)
    type('grams', '0.913')
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    click('Continue')
    await settle()
    expect(screen.getByText('120.00 USDC')).toBeDefined()
    expect(screen.getByText('Fees and pricing take about 10% of this purchase.')).toBeDefined()
    expect(screen.queryByText(/of this sale\.$/)).toBeNull()
  })

  it('prices the holding after a purchase per token, with PAX Gold held', async () => {
    setup({ paxg: 64_000_000 })
    await show(<BuyGold />)
    type('grams', '0.913')
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    click('Continue')
    await settle()
    fireEvent.click(screen.getByRole('button', { name: /^Buy .* of gold$/ }))
    await settle()
    sendNote(swapRecord({ state: 'SUCCESS', depositTxID: 'tx', updatedAt: '2026-12-04T00:01:00Z' }))
    // The holding before (0.214 XAUT and 0.064 PAXG, each at its own rate)
    // plus the 0.0294 XAUT bought, at the XAUT rate.
    const usd = formatUsd(0.214 * XAUT_RATE + 0.064 * 3651.2 + 0.0294 * XAUT_RATE, 'floor')
    expect(screen.getByText(text => text.startsWith('You hold ') && text.endsWith(` · ${usd}`))).toBeInTheDocument()
  })

  it('shows a stablecoin payment to the cent, rounded up, everywhere it appears', async () => {
    setup()
    previewReply = body => ({ ok: true, preview: preview({ atomsIn: 107_390_001, atomsOut: body.targetMinAtomsOut + 200, minAtomsOut: body.targetMinAtomsOut, sized: true, sizedAtomsIn: 107_390_001 }) })
    await show(<BuyGold />)
    type('grams', '0.913')
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    // The balance is received money, rounded down.
    expect(screen.getByRole('radio', { name: /USD Coin/ })).toHaveTextContent('500.00 USDC')
    click('Continue')
    await settle()
    expect(screen.getByText('107.40 USDC')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^Buy / }))
    await settle()
    // The request keeps the exact atoms.
    expect(executeBodies[0].value).toBe(107_390_001)
    expect(screen.getByText('107.40 USDC sent')).toBeInTheDocument()
  })

  it('shows the sized payment, the one sent, on the check step', async () => {
    setup()
    previewReply = body => ({ ok: true, preview: preview({ atomsIn: 107_000_000, atomsOut: body.targetMinAtomsOut + 200, minAtomsOut: body.targetMinAtomsOut, sized: true, sizedAtomsIn: 107_390_000 }) })
    await show(<BuyGold />)
    type('grams', '0.913')
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    click('Continue')
    await settle()
    expect(screen.getByText('107.39 USDC')).toBeInTheDocument()
    expect(screen.queryByText('107.00 USDC')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /^Buy / }))
    await settle()
    expect(executeBodies[0].value).toBe(107_390_000)
  })

  it('pays a dollar entry as exact input, named by its dollars', async () => {
    setup()
    await show(<BuyGold />)
    click('$100')
    await settle()
    expect(previewBodies.at(-1)).toMatchObject({ originAssetID: btcID, destAssetID: xautID, value: 100_000, exactOutput: false })
    expect(previewBodies.at(-1).targetMinAtomsOut).toBeUndefined()
    click('Continue')
    click('Continue')
    await settle()
    expect(screen.getByRole('button', { name: 'Pay $100 for gold' })).toBeInTheDocument()
  })

  it('says plainly when a purchase could not be sized or was turned down', async () => {
    setup()
    previewReply = body => ({ ok: true, preview: preview({ atomsIn: 107_400_000, atomsOut: body.targetMinAtomsOut - 10, minAtomsOut: body.targetMinAtomsOut - 50, sized: true, sizedAtomsIn: 107_400_000, sizingFailed: true }) })
    await show(<BuyGold />)
    type('grams', '0.913')
    click('Continue')
    click('Continue')
    await settle()
    expect(screen.getByText('Working out a price for this amount…')).toBeInTheDocument()
    // An unsized quote is not an offer, so its amounts stay off the screen.
    expect(screen.queryByText(/^At least/)).toBeNull()
    expect(screen.getByRole('button', { name: /^Buy / })).toBeDisabled()

    // A second unsized quote for the same entry is an alert.
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(screen.getByRole('alert')).toHaveTextContent("The swap service can't price this amount right now. Try a different amount.")

    // A new entry starts the count again.
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    type('grams', '0.9')
    click('Continue')
    click('Continue')
    await settle()
    expect(screen.getByText('Working out a price for this amount…')).toBeInTheDocument()

    previewReply = () => ({ ok: false, msg: 'route unavailable' })
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(screen.getByText("The swap service can't do this one right now: route unavailable")).toBeInTheDocument()
  })

  it('words the minimum-amount refusal plainly on the How much step', async () => {
    setup()
    previewReply = () => ({ ok: false, msg: 'HTTP status 400 from /v0/quote: {"message":"Amount is too low for bridge, try at least 1264000"}' })
    await show(<BuyGold />)
    type('grams', '0.001')
    await settle()
    expect(screen.getByRole('alert')).toHaveTextContent("That's less than the smallest amount the swap service takes. Try a larger amount.")
    expect(screen.getByRole('button', { name: 'Continue' })).toBeEnabled()
  })

  it('marks a rung the purchase reaches for the first time', async () => {
    setup()
    // A door is reached; the Gold view stored it.
    await show(<BuyGold />)
    State.storeLocal(State.goldRungLK, 9)
    type('grams', '100')
    expect(screen.getByText('New')).toBeInTheDocument()
    type('grams', '0.01')
    expect(screen.queryByText('New')).toBeNull()
  })

  it('holds the dialog open while the swap is committed', async () => {
    setup()
    let release: () => void = () => {}
    executeGate = new Promise(resolve => { release = resolve })
    await show(<BuyGold />)
    type('grams', '0.913')
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    click('Continue')
    await settle()
    fireEvent.click(screen.getByRole('button', { name: /^Buy / }))
    await act(async () => { await Promise.resolve() })
    expect(modalBusy()).toBe(true)
    await act(async () => { release() })
    expect(executeBodies).toHaveLength(1)
    expect(screen.getByText('Buying gold')).toBeInTheDocument()
    expect(modalBusy()).toBe(false)
  })
})

describe('Sell gold', () => {
  it('stops at the first step when the swap catalog lacks Tether Gold', async () => {
    setup()
    unlistGold()
    await show(<SellGold />)
    expect(screen.getByText('Gold trading is not available in this wallet right now.')).toBeInTheDocument()
    expect(screen.queryByText('How much?')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Continue' })).toBeNull()
  })

  it('offers a retry when the swap catalog fails to load, and recovers', async () => {
    setup()
    failCatalog()
    await show(<SellGold />)
    expect(screen.getByText('Gold trading is not available in this wallet right now.')).toBeInTheDocument()
    expect(screen.queryByText('How much?')).toBeNull()
    listCatalog()
    click('Retry')
    await settle()
    expect(screen.queryByText('Gold trading is not available in this wallet right now.')).toBeNull()
    expect(screen.getByText('How much?')).toBeInTheDocument()
  })

  it('offers a swap into ETH when there is none for the fee', async () => {
    setup({ eth: 0 })
    await show(<SellGold />)
    expect(screen.getByText('Selling gold takes a little ETH for the network fee, and this wallet has none yet.')).toBeInTheDocument()
    expect(screen.getByText('Swap a little of something else in this wallet for ETH first.')).toBeInTheDocument()
    click('Get ETH')
    expect(app.setForm).toHaveBeenCalledWith({ form: 'swap', data: { ticker: 'ETH' } })
    click('Close')
    expect(app.setForm).toHaveBeenCalledWith({ form: '', data: {} })
  })

  it('points to Receive when the wallet holds only gold', async () => {
    setup({ eth: 0, usdc: 0, btc: 0 })
    await show(<SellGold />)
    expect(screen.getByText("This wallet holds only gold, so there's nothing to swap for ETH. Receive a little ETH first.")).toBeInTheDocument()
    click('Receive')
    expect(app.setForm).toHaveBeenCalledWith({ form: 'receive', data: { ticker: 'ETH' } })
  })

  it('compares the ETH balance with the fee estimate', async () => {
    // 100,000 gwei is less than the 140,000 the estimate asks for.
    setup({ eth: 100_000 })
    await show(<SellGold />)
    expect(screen.getByText('Selling gold takes a little ETH for the network fee, and this wallet has none yet.')).toBeInTheDocument()
  })

  it('sells 25%, 50%, 75% or all of the Tether Gold, and says what PAX Gold is left', async () => {
    setup({ xaut: 150_001, paxg: 64_000_000 })
    await show(<SellGold />)
    expect(screen.getByText('You hold').nextSibling).toHaveTextContent(/^6\.65\d+ g \$\d/)
    expect(screen.getByText(/^You can sell 4\.665 g · \$547\.2/)).toBeInTheDocument()
    expect(screen.getByText("The other 1.990 g is PAX Gold, which can't be sold here yet.")).toBeInTheDocument()
    expect(screen.getAllByRole('button', { pressed: false }).map(b => b.textContent)).toEqual(['25%', '50%', '75%', 'All'])
    // Each part rounds down; All is exactly the balance.
    for (const [name, atoms] of [['25%', 37_500], ['50%', 75_000], ['75%', 112_500], ['All', 150_001]] as Array<[string, number]>) {
      click(name)
      await settle()
      expect(previewBodies.at(-1)).toMatchObject({ originAssetID: xautID, value: atoms, exactOutput: false })
    }
  })

  it('says the rest is not ready when part of the Tether Gold is locked', async () => {
    setup({ xaut: 128_000, xautLocked: 86_000 })
    await show(<SellGold />)
    expect(screen.getByText('You hold').nextSibling).toHaveTextContent(/^6\.656 g \$\d/)
    const sellable = screen.getByText(/^You can sell 3\.981 g/)
    expect(screen.getByText("The rest isn't ready to sell yet.")).toBeInTheDocument()
    expect(screen.queryByText(/PAX Gold/)).toBeNull()
    // The sellable amount comes before the amount it is a base for.
    expect(sellable.compareDocumentPosition(screen.getByText('How much?')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('names both reasons when PAX Gold is held and Tether Gold is locked', async () => {
    setup({ xaut: 128_000, xautLocked: 86_000, paxg: 64_000_000 })
    await show(<SellGold />)
    expect(screen.getByText(/^You can sell 3\.981 g/)).toBeInTheDocument()
    expect(screen.getByText("The other 1.990 g is PAX Gold, which can't be sold here yet.")).toBeInTheDocument()
    expect(screen.getByText("The rest isn't ready to sell yet.")).toBeInTheDocument()
  })

  it('leaves out the sellable line when all of the holding can be sold', async () => {
    setup({ xaut: 150_000 })
    await show(<SellGold />)
    expect(screen.getByText('You hold').nextSibling).toHaveTextContent(/^4\.665 g \$\d/)
    expect(screen.queryByText(/^You can sell/)).toBeNull()
    expect(screen.queryByText(/PAX Gold/)).toBeNull()
  })

  it('refuses more than the balance', async () => {
    setup({ xaut: 150_000 })
    await show(<SellGold />)
    type('grams', '5')
    expect(screen.getByText("That's more than you have to sell.")).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled()
  })

  it('words the holding left on the done screen as step 1 did, with PAX Gold held', async () => {
    setup({ xaut: 150_001, paxg: 64_000_000 })
    await show(<SellGold />)
    click('75%')
    await settle()
    // "3.157 g $370.49": each token at its own rate, less the sale at the XAUT rate.
    const after = screen.getByText("Then you'd hold").nextSibling!.textContent!
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    click('Continue')
    await settle()
    fireEvent.click(screen.getByRole('button', { name: /^Sell .* of gold$/ }))
    await settle()
    sendNote(swapRecord({ originAssetID: xautID, destAssetID: usdcID, originAsset: 'xaut', destAsset: 'usdc', atomsIn: 112_500, atomsOut: 410_000_000, state: 'SUCCESS', depositTxID: 'tx', updatedAt: '2026-12-04T00:01:00Z' }))
    expect(screen.getByText('Gold sold')).toBeInTheDocument()
    expect(screen.getByText(`You hold ${after.replace(' $', ' · $')}`)).toBeInTheDocument()
  })

  it('reads the holding at confirm, before the balance drops for the sale', async () => {
    setup({ xaut: 150_000 })
    await show(<SellGold />)
    click('50%')
    await settle()
    const after = screen.getByText("Then you'd hold").nextSibling!.textContent!
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    click('Continue')
    await settle()
    let release = () => {}
    executeGate = new Promise(resolve => { release = resolve })
    fireEvent.click(screen.getByRole('button', { name: /^Sell .* of gold$/ }))
    // The core updates the balance once the payment is broadcast, before
    // the execute response.
    act(() => { app.wallet(xautID)!.balance.available -= 75_000 })
    release()
    await settle()
    sendNote(swapRecord({ originAssetID: xautID, destAssetID: usdcID, originAsset: 'xaut', destAsset: 'usdc', atomsIn: 75_000, atomsOut: 234_010_000, state: 'SUCCESS', depositTxID: 'tx', updatedAt: '2026-12-04T00:01:00Z' }))
    expect(screen.getByText(`You hold ${after.replace(' $', ' · $')}`)).toBeInTheDocument()
  })

  for (const [typed, atoms] of [['10', 321_508], ['2', 64_302], ['0.5', 16_076]] as const) {
    it(`sells a typed ${typed} g as typed`, async () => {
      setup({ xaut: 1_000_000 })
      await show(<SellGold />)
      type('grams', typed)
      click('Continue')
      fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
      click('Continue')
      await settle()
      const sell = screen.getByRole('button', { name: /^Sell .* of gold$/ })
      // Shown to the token's precision, rounded down, it reads as typed.
      expect(sell.textContent).toMatch(new RegExp(`^Sell ${typed.includes('.') ? `${typed.replace('.', '\\.')}0*` : `${typed}(\\.0+)?`} g of gold$`))
      fireEvent.click(sell)
      await settle()
      expect(executeBodies[0].value).toBe(atoms)
    })
  }

  it('pays out in a ready wallet and checks the sale', async () => {
    setup({ xaut: 150_000 })
    await show(<SellGold />)
    click('50%')
    click('Continue')
    expect(screen.getAllByRole('radio').map(r => r.textContent?.replace(/about.*/, ''))).toEqual(['Bitcoin', 'USD Coin on Ethereum', 'Ethereum'])
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    click('Continue')
    await settle()
    // The guaranteed minimum is the headline; Cash shows to the cent.
    expect(screen.getByText('At least 231.67 USDC')).toBeInTheDocument()
    expect(screen.getByText('likely about 234.01 USDC')).toBeInTheDocument()
    expect(screen.getByText(/^about \$0\.42, paid in ETH$/)).toBeInTheDocument()
    expect(screen.getByText('0.075 XAUT · Tether Gold')).toBeInTheDocument()
    // The sale and purchase lines take the same argument; this is the sale's.
    expect(screen.getByText('Fees and pricing take about 15% of this sale.')).toBeDefined()
    expect(screen.queryByText(/of this purchase\.$/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /^Sell .* of gold$/ }))
    await settle()
    expect(executeBodies).toEqual([expect.objectContaining({ originAssetID: xautID, destAssetID: usdcID, value: 75_000, minAtomsOut: 231_670_000 })])
    expect(screen.getByText('Selling gold')).toBeInTheDocument()
    sendNote(swapRecord({ originAssetID: xautID, destAssetID: usdcID, atomsIn: 75_000, atomsOut: 234_010_000, state: 'REFUNDED', depositTxID: 'tx', updatedAt: '2026-12-04T00:01:00Z' }))
    expect(screen.getByRole('alert')).toHaveTextContent("The swap couldn't finish, so the gold came back to this wallet.")
  })

  it('activates another asset and comes back to the series', async () => {
    setup({ xaut: 150_000, ltcSupported: true })
    await show(<SellGold />)
    click('50%')
    click('Continue')
    click('Something else')
    click(/Litecoin/)
    expect(app.setForm).toHaveBeenCalledWith({
      form: 'activateasset',
      data: {
        ticker: 'LTC',
        returnTo: { form: 'sellgold', data: { resume: { atoms: 75_000, getAssetID: ltcID } } },
        labels: { note: "Litecoin needs to be added to this wallet first. You'll come right back.", cancel: 'Cancel', confirm: 'Add Litecoin' }
      }
    })
  })

  it('resumes on the paid-in step with the activated asset chosen', async () => {
    setup({ xaut: 150_000 })
    await show(<SellGold resume={{ atoms: 75_000, getAssetID: usdcID }} />)
    expect(screen.getByText('Step 2 of 3')).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /USD Coin/ })).toHaveAttribute('aria-checked', 'true')
    click('Continue')
    await settle()
    expect(previewBodies.at(-1)).toMatchObject({ originAssetID: xautID, destAssetID: usdcID, value: 75_000 })
  })

  it('opens a trust line for an XRP Ledger payout, then checks the same sale', async () => {
    setup({ xaut: 150_000, trustline: { status: ApprovalStatus.NotApproved, reserve: 2e5, shortfall: 0 } })
    await show(<SellGold />)
    click('50%')
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /Ripple USD/ }))
    click('Continue')
    // The gate step stands between the payout choice and Check.
    expect(screen.getByText('Step 2 of 3')).toBeInTheDocument()
    expect(screen.getByText(/requires a trust line/)).toBeInTheDocument()
    await act(async () => { click('Establish trust line') })
    expect(establishBodies).toEqual([{ assetID: rlusdID, pass: '' }])
    expect(screen.queryByText('Step 3 of 3')).toBeNull()

    // The wallet announces the line pending, then approved.
    const announce = (status: ApprovalStatus) => act(() => {
      app.user!.assets[rlusdID].wallet!.trustline = { status, reserve: 2e5, shortfall: 0 }
      for (const r of Object.values(app.noteReceivers)) r({ type: 'walletnote', payload: { route: 'trustline', assetID: rlusdID } } as unknown as CoreNote)
    })
    announce(ApprovalStatus.Pending)
    expect(screen.getByText('Establishing trust line...')).toBeInTheDocument()
    announce(ApprovalStatus.Approved)
    await settle()

    expect(screen.getByText('Step 3 of 3')).toBeInTheDocument()
    expect(screen.getByText('You sell').nextSibling).toHaveTextContent('2.332 g of gold')
    expect(previewBodies.at(-1)).toMatchObject({ originAssetID: xautID, destAssetID: rlusdID, value: 75_000, exactOutput: false })
    expect(screen.getByRole('button', { name: /^Sell 2\.332 g of gold$/ })).toBeInTheDocument()
  })

  it('sends a payout short of the trust-line reserve to Receive for XRP', async () => {
    setup({ xaut: 150_000, trustline: { status: ApprovalStatus.NotApproved, reserve: 2e5, shortfall: 1_200_000 } })
    await show(<SellGold />)
    click('50%')
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /Ripple USD/ }))
    click('Continue')
    expect(screen.getByText(/needs at least 1\.20 more XRP/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Establish trust line' })).toBeNull()
    // The shortfall button leaves the series for Receive, as it does from
    // Receive itself; the sale is not resumed afterwards.
    click('Receive XRP')
    expect(app.setForm).toHaveBeenCalledWith({ form: 'receive', data: { ticker: 'XRP' } })
    // Back returns to the payout choice with the token still chosen.
    vi.mocked(app.setForm).mockClear()
    click('Back')
    expect(screen.getByRole('radio', { name: /Ripple USD/ })).toHaveAttribute('aria-checked', 'true')
  })
})
