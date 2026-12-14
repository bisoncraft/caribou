import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { ReactElement } from 'react'
import app from '@caribou/shared/application'
import State from '@caribou/shared/state'
import { loadLocale } from '@caribou/shared/intl'
import { getJSON, postJSON } from '@caribou/shared/http'
import { CoreNote, SupportedAsset } from '@caribou/shared/registry'
import { IntentsAsset, IntentsPreview, IntentsSwap } from '@caribou/shared/intents'
import { buyAtoms, goldContent } from '@caribou/shared/gold'
import { goldEnglishStrings, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import { BuyGold, SellGold } from './GoldTrade'

const english = goldEnglishStrings()

vi.mock('@caribou/shared/http', () => ({ getJSON: vi.fn(), postJSON: vi.fn() }))

const ethID = 60
const btcID = 0
const usdcID = 60003
const xautID = 60001
const paxgID = 60002
const ltcID = 2
const XAUT_RATE = 3648.43

// The commit slider measures its track; jsdom does no layout.
const widthDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth')

let catalog: IntentsAsset[] = []
// catalogFails fails the swap catalog fetch, as getJSON reports a network or
// server error.
let catalogFails = false

function makeCatalog (): IntentsAsset[] {
  return [
    { assetID: ethID, symbol: 'eth', intentsID: 'eth', decimals: 18, atomDecimals: 9, priceUSD: 3000, walletReady: true },
    { assetID: btcID, symbol: 'btc', intentsID: 'btc', decimals: 8, atomDecimals: 8, priceUSD: 100000, walletReady: true },
    { assetID: usdcID, symbol: 'usdc', intentsID: 'usdc', decimals: 6, atomDecimals: 6, priceUSD: 1, walletReady: true },
    { assetID: xautID, symbol: 'xaut', intentsID: 'xaut', decimals: 6, atomDecimals: 6, priceUSD: XAUT_RATE, walletReady: true },
    { assetID: paxgID, symbol: 'paxg', intentsID: 'paxg', decimals: 18, atomDecimals: 9, priceUSD: 3651.2, walletReady: true },
    { assetID: ltcID, symbol: 'ltc', intentsID: 'ltc', decimals: 8, atomDecimals: 8, priceUSD: 100, walletReady: false }
  ]
}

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
  eth?: number
  usdc?: number
  btc?: number
  ltcSupported?: boolean
}

let previewBodies: any[] = []
let executeBodies: any[] = []
let newWalletBodies: any[] = []
let executeGate: Promise<void> | null = null

function preview (p: Partial<IntentsPreview>): IntentsPreview {
  return { atomsIn: 0, atomsOut: 0, minAtomsOut: 0, minAtomsIn: 0, amountInUSD: '', amountOutUSD: '', timeEstimate: 120, appFees: [], refundFee: '', withdrawFee: '', ...p }
}

function previewReply (body: any) {
  if (body.targetMinAtomsOut) {
    const target = body.targetMinAtomsOut
    return { ok: true, preview: preview({ atomsIn: 107_390_000, atomsOut: Math.ceil(target * 1.008), minAtomsOut: target, sized: true, sizedAtomsIn: 107_390_000 }) }
  }
  if (body.originAssetID === xautID) return { ok: true, preview: preview({ atomsIn: body.value, atomsOut: 234_010_000, minAtomsOut: 231_670_000 }) }
  return { ok: true, preview: preview({ atomsIn: body.value, atomsOut: 29_400, minAtomsOut: 29_100 }) }
}

function swapRecord (over: Partial<IntentsSwap>): IntentsSwap {
  return {
    depositAddress: 'dep-1', state: 'DEPOSIT_SENT', originAssetID: usdcID, destAssetID: xautID, originAsset: 'usdc', destAsset: 'xaut',
    atomsIn: 107_390_000, amountIn: '107.39', amountOut: '0.0294', atomsOut: 29_400, recipient: '', refundTo: '', deadline: '',
    timeEstimate: 120, createdAt: '', updatedAt: '2026-12-04T00:00:00Z', ...over
  }
}

function setup ({ xaut = 214000, xautLocked = 0, paxg = 0, eth = 1e8, usdc = 500e6, btc = 1e6, ltcSupported = false }: Fixture = {}) {
  const assets = [
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: balance(eth) }) }),
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID, { balance: balance(btc) }) }),
    ethToken(usdcID, 'usdc.eth', 'USDC', 'USD Coin', 1e6, usdc, 'Cash'),
    ethToken(xautID, 'xaut.eth', 'XAUT', 'Tether Gold', 1e6, xaut, 'Gold'),
    ethToken(paxgID, 'paxg.eth', 'PAXG', 'PAX Gold', 1e9, paxg, 'Gold')
  ]
  if (ltcSupported) {
    assets.push(makeAsset(ltcID, 'ltc', {
      name: 'Litecoin',
      unitInfo: makeUnitInfo('LTC'),
      info: { availablewallets: [makeWalletDefinition({ type: 'SPV' })] }
    } as Partial<SupportedAsset>))
  }
  const xautWallet = assets.find(a => a.id === xautID)?.wallet
  if (xautWallet) xautWallet.balance.locked = xautLocked
  app.user = makeUser(assets, { [ethID]: 3000, [btcID]: 100000, [usdcID]: 1, [xautID]: XAUT_RATE, [paxgID]: 3651.2 })
  app.prepareTickerAssets()
}

async function settle () {
  await act(async () => { await vi.advanceTimersByTimeAsync(400) })
}

async function show (el: ReactElement) {
  const nav = fakeNav(vi.fn)
  render(<WithNav nav={nav}>{el}</WithNav>)
  await settle()
  return nav
}

function type (label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } })
}

function click (name: string | RegExp) {
  fireEvent.click(screen.getByRole('button', { name }))
}

// slide commits the check step's slider from the keyboard.
async function slide () {
  fireEvent.keyDown(screen.getByRole('slider'), { key: 'End' })
  await settle()
}

function sendNote (swap: IntentsSwap) {
  act(() => {
    for (const r of Object.values(app.noteReceivers)) r({ type: 'intentsswap', swap } as unknown as CoreNote)
  })
}

async function toBuyCheck () {
  type('grams', '0.913')
  click('Continue')
  fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
  click('Continue')
  await settle()
}

beforeAll(async () => {
  vi.mocked(postJSON).mockImplementation(async () => english)
  await loadLocale('en-US', 'gold-trade-mobile-test', true)
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 360 })
})

afterAll(() => {
  if (widthDesc) Object.defineProperty(HTMLElement.prototype, 'clientWidth', widthDesc)
})

beforeEach(() => {
  vi.useFakeTimers()
  localStorage.clear()
  resetApp()
  State.storeLocal(State.goldUnitLK, 'g')
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
  catalog = makeCatalog()
  previewBodies = []
  executeBodies = []
  newWalletBodies = []
  executeGate = null
  catalogFails = false
  vi.mocked(getJSON).mockImplementation(async (path: string) => {
    if (path !== '/api/intents/assets') return { ok: true, swaps: [] }
    return catalogFails ? { ok: false, errMsg: 'dial tcp: connection refused' } : { ok: true, assets: catalog }
  })
  vi.mocked(postJSON).mockImplementation(async (path: string, body?: any) => {
    switch (path) {
      case '/api/feestate': return { ok: true, feeState: { rate: 10, send: body.assetID === btcID ? 500 : 140_000 } }
      case '/api/intents/preview':
        previewBodies.push(body)
        return previewReply(body)
      case '/api/newwallet':
        newWalletBodies.push(body)
        return { ok: true }
      case '/api/intents/execute':
        executeBodies.push(body)
        if (executeGate) await executeGate
        return { ok: true, swap: swapRecord({ originAssetID: body.originAssetID, destAssetID: body.destAssetID, atomsIn: body.value }) }
    }
    return { ok: false }
  })
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
  resetApp()
})

describe('mobile Buy gold', () => {
  it('stops at the first step when the swap catalog lacks Tether Gold', async () => {
    setup()
    catalog = catalog.filter(a => a.assetID !== xautID)
    await show(<BuyGold />)
    expect(screen.getByText('Gold trading is not available in this wallet right now.')).toBeInTheDocument()
    expect(screen.queryByText('How much?')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Continue' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('offers a retry when the swap catalog fails to load, and recovers', async () => {
    setup()
    catalogFails = true
    await show(<BuyGold />)
    expect(screen.getByText('Gold trading is not available in this wallet right now.')).toBeInTheDocument()
    expect(screen.queryByText(/connection refused/)).toBeNull()
    expect(screen.queryByText('How much?')).toBeNull()
    catalogFails = false
    click('Retry')
    await settle()
    expect(screen.queryByText('Gold trading is not available in this wallet right now.')).toBeNull()
    type('grams', '0.913')
    await settle()
    expect(previewBodies.at(-1)).toMatchObject({ originAssetID: btcID, destAssetID: xautID })
    click('Continue')
    expect(screen.getByRole('radio', { name: /USD Coin/ })).toBeInTheDocument()
  })

  it('numbers its steps, closes from the first and goes back from later ones', async () => {
    setup()
    const nav = await show(<BuyGold />)
    expect(screen.getByRole('progressbar', { name: 'Step 1 of 3' })).toHaveAttribute('aria-valuenow', '1')
    type('grams', '0.913')
    click('Continue')
    expect(screen.getByRole('progressbar', { name: 'Step 2 of 3' })).toBeInTheDocument()
    click('Back')
    expect(screen.getByRole('progressbar', { name: 'Step 1 of 3' })).toBeInTheDocument()
    expect(nav.back).not.toHaveBeenCalled()
    click('Close')
    expect(nav.back).toHaveBeenCalledTimes(1)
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
    type('grams', '0.913')
    await settle()
    const target = buyAtoms(0.913, 1e6, goldContent('XAUT')!)
    expect(previewBodies.at(-1)).toMatchObject({ originAssetID: btcID, destAssetID: xautID, targetMinAtomsOut: target, slippageBps: 100 })
    expect(screen.getByText("Then you'd hold").nextSibling).toHaveTextContent(/^7\.56/)
    expect(screen.getByText('Beaten into gold leaf')).toBeInTheDocument()
    // $107.09, rounded up as costs are.
    expect(screen.getByText('about $108')).toBeInTheDocument()
    expect(screen.getByText('Gold today: $117.30 per gram')).toBeInTheDocument()
  })

  it('offers the goal first, then dollar amounts', async () => {
    setup()
    await show(<BuyGold />)
    const chips = Array.from(document.querySelectorAll<HTMLButtonElement>('.gold-pills .fp'))
    expect(chips.map(c => c.textContent)).toEqual(['Enough for a king-size bed · about $108', '$25', '$100', '$500'])
    fireEvent.click(chips[0])
    expect(screen.getByLabelText('grams')).toHaveValue('0.9133')
    expect(chips[0]).toHaveAttribute('aria-pressed', 'true')
  })

  it('lists what can pay with the reasons others cannot', async () => {
    setup({ eth: 0, usdc: 500e6 })
    await show(<BuyGold />)
    type('grams', '10')
    click('Continue')
    const rows = screen.getAllByRole('radio')
    expect(rows.map(r => r.textContent)).toEqual([
      expect.stringMatching(/^Bitcoin.*Not enough\$1,000\.00$/),
      expect.stringMatching(/^USD Coin.*Not enough ETH for the network fee\$500\.00$/)
    ])
    expect(rows.every(r => (r as HTMLButtonElement).disabled)).toBe(true)
    expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled()
  })

  it('points to Receive with nothing to pay with', async () => {
    setup({ eth: 0, usdc: 0, btc: 0 })
    const nav = await show(<BuyGold />)
    type('grams', '1')
    click('Continue')
    expect(screen.getByText("There's nothing in this wallet to pay with yet. Receive some Bitcoin, Ether or USD Coin first.")).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Continue' })).toBeNull()
    click('Receive')
    expect(nav.replace).toHaveBeenCalledWith({ kind: 'receive' })
  })

  it('commits a weight purchase with the slider and follows it to the result', async () => {
    setup()
    const nav = await show(<BuyGold />)
    await toBuyCheck()
    const target = buyAtoms(0.913, 1e6, goldContent('XAUT')!)
    expect(screen.getByText('107.39 USDC')).toBeInTheDocument()
    expect(screen.getByText('At least 0.9130 g of gold')).toBeInTheDocument()
    expect(screen.getByRole('slider', { name: 'Slide to buy 0.9130 g' })).toBeInTheDocument()
    await slide()
    expect(executeBodies).toEqual([expect.objectContaining({ originAssetID: usdcID, destAssetID: xautID, value: 107_390_000, minAtomsOut: target, targetMinAtomsOut: target })])
    expect(screen.getByText('Buying gold')).toBeInTheDocument()
    expect(screen.getByText('107.39 USDC sent')).toBeInTheDocument()
    expect(screen.getByText("You can close this. The gold still arrives. If the swap can't finish, the swap service sends the USDC back.")).toBeInTheDocument()
    sendNote(swapRecord({ state: 'SUCCESS', depositTxID: 'tx', updatedAt: '2026-12-04T00:01:00Z' }))
    expect(screen.getByText('Gold bought')).toBeInTheDocument()
    expect(screen.getByText(/^You bought .* for 107\.39 USDC$/)).toBeInTheDocument()
    expect(screen.getByText('Your gold now')).toBeInTheDocument()
    expect(screen.getByText('Beaten into gold leaf')).toBeInTheDocument()
    click('Done')
    expect(nav.back).toHaveBeenCalledTimes(1)
  })

  it('names a dollar entry by its dollars on the slider', async () => {
    setup()
    await show(<BuyGold />)
    click('$100')
    click('Continue')
    click('Continue')
    await settle()
    expect(screen.getByRole('slider', { name: 'Slide to pay $100' })).toBeInTheDocument()
  })

  it('explains the guaranteed amount and the custody on a tap', async () => {
    setup()
    await show(<BuyGold />)
    await toBuyCheck()
    const tip = "The least this swap can deliver. If it can't deliver at least this, the payment comes back to this wallet."
    expect(screen.queryByText(tip)).toBeNull()
    click(/^At least 0\.9130 g of gold/)
    expect(screen.getByText(tip)).toBeInTheDocument()
    click(/The swap service holds the payment/)
    expect(screen.getByRole('button', { name: /The swap service holds the payment/ })).toHaveAttribute('aria-expanded', 'true')
  })

  it('withholds the header control while the swap is sent', async () => {
    setup()
    let release: () => void = () => {}
    executeGate = new Promise(resolve => { release = resolve })
    await show(<BuyGold />)
    await toBuyCheck()
    fireEvent.keyDown(screen.getByRole('slider'), { key: 'End' })
    await act(async () => { await Promise.resolve() })
    expect(screen.queryByRole('button', { name: 'Back' })).toBeNull()
    await act(async () => { release() })
    expect(executeBodies).toHaveLength(1)
    expect(screen.getByText('Buying gold')).toBeInTheDocument()
  })
})

describe('mobile Sell gold', () => {
  it('stops at the first step when the swap catalog lacks Tether Gold', async () => {
    setup()
    catalog = catalog.filter(a => a.assetID !== xautID)
    await show(<SellGold />)
    expect(screen.getByText('Gold trading is not available in this wallet right now.')).toBeInTheDocument()
    expect(screen.queryByText('How much?')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Continue' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('offers a retry when the swap catalog fails to load, and recovers', async () => {
    setup()
    catalogFails = true
    await show(<SellGold />)
    expect(screen.getByText('Gold trading is not available in this wallet right now.')).toBeInTheDocument()
    expect(screen.queryByText(/connection refused/)).toBeNull()
    expect(screen.queryByText('How much?')).toBeNull()
    catalogFails = false
    click('Retry')
    await settle()
    expect(screen.queryByText('Gold trading is not available in this wallet right now.')).toBeNull()
    expect(screen.getByText('How much?')).toBeInTheDocument()
  })

  it('offers a swap into ETH when there is none for the fee', async () => {
    setup({ eth: 0 })
    const nav = await show(<SellGold />)
    expect(screen.getByText('Selling gold takes a little ETH for the network fee, and this wallet has none yet.')).toBeInTheDocument()
    click('Get ETH')
    expect(nav.replace).toHaveBeenCalledWith({ kind: 'swap', ticker: 'ETH' })
  })

  it('points to Receive when the wallet holds only gold', async () => {
    setup({ eth: 0, usdc: 0, btc: 0 })
    const nav = await show(<SellGold />)
    click('Receive')
    expect(nav.replace).toHaveBeenCalledWith({ kind: 'receive', ticker: 'ETH' })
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

  it('commits a sale with the slider and reports a refund', async () => {
    setup({ xaut: 150_000 })
    await show(<SellGold />)
    click('50%')
    click('Continue')
    fireEvent.click(screen.getByRole('radio', { name: /USD Coin/ }))
    click('Continue')
    await settle()
    expect(screen.getByText('At least 231.67 USDC')).toBeInTheDocument()
    expect(screen.getByRole('slider', { name: 'Slide to sell 2.332 g' })).toBeInTheDocument()
    await slide()
    expect(executeBodies).toEqual([expect.objectContaining({ originAssetID: xautID, destAssetID: usdcID, value: 75_000, minAtomsOut: 231_670_000 })])
    expect(screen.getByText('Selling gold')).toBeInTheDocument()
    sendNote(swapRecord({ originAssetID: xautID, destAssetID: usdcID, atomsIn: 75_000, atomsOut: 234_010_000, state: 'REFUNDED', depositTxID: 'tx', updatedAt: '2026-12-04T00:01:00Z' }))
    expect(screen.getByRole('alert')).toHaveTextContent("The swap couldn't finish, so the gold came back to this wallet.")
  })

  it('activates another asset in place and comes back with it chosen', async () => {
    setup({ xaut: 150_000, ltcSupported: true })
    await show(<SellGold />)
    click('50%')
    click('Continue')
    click('Something else')
    click(/Litecoin/)
    expect(screen.getByRole('dialog')).toHaveTextContent("Litecoin needs to be added to this wallet first. You'll come right back.")
    // Core adds the wallet; the reloaded catalog shows it ready.
    catalog = catalog.map(a => a.assetID === ltcID ? { ...a, walletReady: true } : a)
    vi.mocked(postJSON).mockImplementationOnce(async (path: string, body?: any) => {
      newWalletBodies.push(body)
      app.user!.assets[ltcID].wallet = makeWallet(ltcID, { balance: balance(0) })
      app.prepareTickerAssets()
      return { ok: path === '/api/newwallet' }
    })
    await act(async () => { click('Add Litecoin') })
    await settle()
    expect(newWalletBodies).toEqual([expect.objectContaining({ assetID: ltcID, walletType: 'SPV' })])
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByRole('progressbar', { name: 'Step 2 of 3' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Litecoin/ })).toHaveAttribute('aria-checked', 'true')
    // The amount picked before the activation is the one quoted.
    click('Continue')
    await settle()
    expect(previewBodies.at(-1)).toMatchObject({ originAssetID: xautID, destAssetID: ltcID, value: 75_000 })
  })
})
