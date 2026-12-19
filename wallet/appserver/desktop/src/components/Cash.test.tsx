import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { getJSON, postJSON } from '@caribou/shared/http'
import { SupportedAsset, WalletState } from '@caribou/shared/registry'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import Cash, { AddCash } from './Cash'
import Receive from './Receive'

const noHistory = { ok: true, txs: [] as unknown[], moreAvailable: false }

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(async (path: string) => path === '/api/locale' ? { syncing_pct: 'Syncing: {{ pct }}%' } : { ok: true, txs: [] as unknown[], moreAvailable: false }),
  getJSON: vi.fn(async () => ({ ok: true, swaps: [] }))
}))

const ethID = 60
const polID = 966
const btcID = 0
const usdcEthID = 60001
const usdcPolID = 966001
const usdtPolID = 966002

interface Fixture {
  // Atoms per asset (6 decimals for the dollar coins). undefined leaves the
  // dollar coin without a wallet.
  usdcEth?: number
  usdcPol?: number
  usdtPol?: number
  eth?: number
  btc?: number
  priced?: 'all' | 'usdc' | 'none'
  polWallet?: Partial<WalletState>
  usdcEthWallet?: Partial<WalletState>
  // btcOnly leaves Ethereum and Polygon without wallets as well.
  btcOnly?: boolean
}

function dollar (id: number, symbol: string, unit: string, name: string, net: number, atoms?: number, w: Partial<WalletState> = {}): SupportedAsset {
  return makeAsset(id, symbol, {
    name,
    unitInfo: makeUnitInfo(unit, 1e6),
    assetClass: 'Cash',
    wallet: atoms === undefined ? undefined : makeWallet(id, { balance: { available: atoms, immature: 0, locked: 0, stamp: '', other: {} }, ...w }),
    token: { networkID: net, name, unitInfo: makeUnitInfo(unit, 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

function chain (id: number, symbol: string, unit: string, name: string, cf: number, atoms: number | null, w: Partial<WalletState> = {}): SupportedAsset {
  return makeAsset(id, symbol, {
    name,
    unitInfo: makeUnitInfo(unit, cf),
    wallet: atoms === null ? undefined : makeWallet(id, { balance: { available: atoms, immature: 0, locked: 0, stamp: '', other: {} }, ...w })
  } as Partial<SupportedAsset>)
}

function setApp ({ usdcEth, usdcPol, usdtPol, eth = 1e9, btc = 0, priced = 'all', polWallet, usdcEthWallet, btcOnly }: Fixture) {
  const assets = [
    chain(ethID, 'eth', 'ETH', 'Ethereum', 1e9, btcOnly ? null : eth),
    chain(polID, 'polygon', 'POL', 'Polygon', 1e9, btcOnly ? null : 1e9, polWallet),
    chain(btcID, 'btc', 'BTC', 'Bitcoin', 1e8, btc),
    dollar(usdcEthID, 'usdc.eth', 'USDC', 'USDC', ethID, usdcEth, usdcEthWallet),
    dollar(usdcPolID, 'usdc.polygon', 'USDC', 'USDC', polID, usdcPol),
    dollar(usdtPolID, 'usdt.polygon', 'USDT', 'USDT', polID, usdtPol)
  ]
  const rates: Record<number, number> = { [ethID]: 3000, [polID]: 0.2, [btcID]: 60000 }
  if (priced !== 'none') Object.assign(rates, { [usdcEthID]: 1, [usdcPolID]: 1 })
  if (priced === 'all') rates[usdtPolID] = 1
  app.user = makeUser(assets, rates)
  app.prepareTickerAssets()
}

async function setup (fx: Fixture) {
  setApp(fx)
  let r: ReturnType<typeof render> | undefined
  await act(async () => { r = render(<Cash />) })
  return r as ReturnType<typeof render>
}

let setForm: ReturnType<typeof vi.fn>

beforeAll(async () => {
  await loadLocale('en-US', 'cash-view-test', true)
})

beforeEach(() => {
  resetApp()
  setForm = vi.fn()
  app.setForm = setForm
  app.loadPage = vi.fn() as any
})

afterEach(() => {
  cleanup()
  vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/locale' ? { syncing_pct: 'Syncing: {{ pct }}%' } : noHistory)
  vi.mocked(getJSON).mockImplementation(async () => ({ ok: true, swaps: [] }))
})

// expectUsdcNetworkStep checks that Receive opened on USDC's networks with
// Ethereum ready to use.
function expectUsdcNetworkStep () {
  expect(screen.getByText('USDC')).toBeInTheDocument()
  expect(screen.getByText('Choose the network to receive on.')).toBeInTheDocument()
  expect(screen.queryByText('Select asset to receive')).toBeNull()
  expect(screen.getByText('Ethereum')).toBeInTheDocument()
}

// freshUser is what /api/user returns after the setup: Ethereum has its
// wallet, and USDC on Ethereum has one only when withToken is set.
function freshUser (withToken: boolean) {
  const assets = JSON.parse(JSON.stringify(app.user!.assets))
  const empty = { available: 0, immature: 0, locked: 0, stamp: '', other: {} }
  assets[ethID].wallet = makeWallet(ethID, { balance: empty })
  if (withToken) assets[usdcEthID].wallet = makeWallet(usdcEthID, { balance: empty })
  return { assets }
}

// activateUsdc gives USDC on Ethereum a wallet, and Ethereum one when it has
// none, as a finished activation does.
function activateUsdc () {
  const empty = { available: 0, immature: 0, locked: 0, stamp: '', other: {} }
  const eth = app.user!.assets[ethID]
  if (!eth.wallet) eth.wallet = makeWallet(ethID, { balance: empty })
  app.user!.assets[usdcEthID].wallet = makeWallet(usdcEthID, { balance: empty })
  app.prepareTickerAssets()
}

describe('lending requests', () => {
  it('opening Cash asks lending for its public rates only', async () => {
    vi.mocked(getJSON).mockClear()
    vi.mocked(postJSON).mockClear()
    await setup({ usdcEth: 2500e6 })
    const paths = vi.mocked(getJSON).mock.calls.map(c => c[0] as string).filter(p => p.startsWith('/api/rhea'))
    // The rates request carries no wallet address or any other parameter.
    expect(paths).toEqual(['/api/rhea/rates'])
    expect(vi.mocked(postJSON).mock.calls.some(c => (c[0] as string).startsWith('/api/rhea'))).toBe(false)
  })
})

describe('Cash view', () => {
  it('shows the empty state with no cash wallet, naming the coins held', async () => {
    await setup({ btc: 1e6 })
    expect(screen.getByText('$0.00')).toBeInTheDocument()
    expect(screen.getByText('No dollars yet. You do have about $3,600 in coins you could turn into some.')).toBeInTheDocument()
    expect(screen.getByText('Sell some Ethereum, Bitcoin or another coin you hold.')).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'Your dollars' })).toBeNull()
    expect(screen.getByRole('region', { name: "What it's good for" })).toBeInTheDocument()
  })

  it('sets up USDC before a trade when it has no wallet, then opens the swap on the receiving side', async () => {
    await setup({})
    fireEvent.click(screen.getByRole('button', { name: /Trade a coin for dollars/ }))
    const call = setForm.mock.calls[0][0]
    expect(call.form).toBe('activateasset')
    expect(call.data.ticker).toBe('USDC')
    // The setup returns to the Add cash dialog, which checks the wallet
    // before going on.
    expect(call.data.returnTo).toEqual({ form: 'addcash', data: { then: 'trade' } })
    expect(call.data.labels.confirm).toBe('Add USDC')
    expect(call.data.labels.note).toBe('USDC needs to be added to this wallet before a trade can deliver dollars to it.')
    cleanup()
    activateUsdc()
    await act(async () => { render(<AddCash then='trade' />) })
    expect(setForm).toHaveBeenLastCalledWith({ form: 'swap', data: { ticker: 'USDC', tickerSide: 'buy' } })
  })

  it('opens the swap directly when USDC has a wallet', async () => {
    await setup({ usdcEth: 0 })
    fireEvent.click(screen.getByRole('button', { name: /Trade a coin for dollars/ }))
    expect(setForm).toHaveBeenCalledWith({ form: 'swap', data: { ticker: 'USDC', tickerSide: 'buy' } })
  })

  it('opens Receive for USDC when it has a wallet', async () => {
    await setup({ usdcEth: 0, btc: 1e6 })
    fireEvent.click(screen.getByRole('button', { name: /Have dollars sent to you/ }))
    expect(setForm).toHaveBeenCalledWith({ form: 'receive', data: { ticker: 'USDC' } })
  })

  it('sets up USDC before receiving with only bitcoin, after which Receive offers its network', async () => {
    await setup({ btc: 1e6, btcOnly: true })
    fireEvent.click(screen.getByRole('button', { name: /Have dollars sent to you/ }))
    const call = setForm.mock.calls[0][0]
    expect(call.form).toBe('activateasset')
    expect(call.data.ticker).toBe('USDC')
    expect(call.data.labels.note).toBe('USDC needs to be added to this wallet before it can give you an address to receive dollars.')
    expect(call.data.returnTo).toEqual({ form: 'addcash', data: { then: 'receive' } })
    cleanup()
    // The setup reported success, but the token's wallet was not created:
    // the dialog says so and offers to check again.
    vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/user' ? { ok: true, user: freshUser(false) } : { ok: true, swaps: [] })
    await act(async () => { render(<AddCash then='receive' />) })
    expect(screen.getByRole('alert')).toHaveTextContent("USDC isn't ready in this wallet yet. Check again in a moment, or restart Caribou if it stays this way.")
    expect(setForm).toHaveBeenCalledTimes(1)
    // On a second check the wallets are there, read from the user state
    // before their notes arrive, and Receive opens.
    vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/user' ? { ok: true, user: freshUser(true) } : { ok: true, swaps: [] })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Check again' })) })
    expect(setForm).toHaveBeenLastCalledWith({ form: 'receive', data: { ticker: 'USDC' } })
    cleanup()
    render(<Receive ticker='USDC' />)
    expectUsdcNetworkStep()
  })

  it('shows the USDC networks once their wallet notes arrive, on the same Receive', async () => {
    setApp({ btc: 1e6, btcOnly: true })
    render(<Receive ticker='USDC' />)
    // No USDC wallet yet: only the assets that have one.
    expect(screen.getByText('Select asset to receive')).toBeInTheDocument()
    expect(screen.queryByText('USDC')).toBeNull()
    const empty = { available: 0, immature: 0, locked: 0, stamp: '', other: {} }
    act(() => {
      app.notify({ type: 'walletstate', wallet: makeWallet(ethID, { balance: empty }) } as any)
      app.notify({ type: 'walletstate', wallet: makeWallet(usdcEthID, { balance: empty }) } as any)
    })
    expectUsdcNetworkStep()
  })

  it('shows the holding, its share and a row per network', async () => {
    await setup({ usdcEth: 2500e6, usdcPol: 1640.25e6, usdtPol: 340e6 })
    const card = screen.getByRole('region', { name: 'Cash held' })
    expect(within(card).getByText('$4,480.25')).toBeInTheDocument()
    expect(within(card).getByText('59.9% of your portfolio')).toBeInTheDocument()
    const rows = screen.getAllByRole('row').slice(1)
    expect(rows.map(r => within(r).getAllByRole('cell')[0].textContent)).toEqual(['USDCOn Ethereum', 'USDCOn Polygon', 'USDTOn Polygon'])
    expect(rows.map(r => within(r).getAllByRole('cell')[2].textContent)).toEqual(['$2,500.002,500 USDC', '$1,640.251,640.25 USDC', '$340.00340 USDT'])
    expect(screen.getByText('Dollars on different networks are separate balances. The largest available balance is $2,500.00, USDC on Ethereum.')).toBeInTheDocument()
  })

  it('says when an amount is the last known one, and leaves out the share', async () => {
    await setup({ usdcEth: 2500e6, usdtPol: 340e6, usdcEthWallet: { disabled: true } })
    const card = screen.getByRole('region', { name: 'Cash held' })
    expect(within(card).getByText('$2,840.00')).toBeInTheDocument()
    expect(within(card).queryByText(/of your portfolio/)).toBeNull()
    expect(within(card).getByText("Some of your dollar wallets aren't connected, so their amounts are the last ones known.")).toBeInTheDocument()
    const rows = screen.getAllByRole('row').slice(1)
    expect(within(rows[0]).getByText('Not connected. Last known amount')).toBeInTheDocument()
  })

  it('claims no zero while the only dollar wallet has reported no amount', async () => {
    await setup({ usdcEth: 0, usdcEthWallet: { balance: null as any } })
    const hero = screen.getByRole('region', { name: 'Getting cash' })
    expect(within(hero).getByText('—')).toBeInTheDocument()
    expect(within(hero).queryByText('$0.00')).toBeNull()
    expect(within(hero).queryByText(/No dollars yet/)).toBeNull()
    expect(within(hero).getByText("Some of your dollar wallets haven't reported an amount yet, so this may not be complete.")).toBeInTheDocument()
  })

  it('warns in the empty state when a wallet is not connected', async () => {
    await setup({ usdcEth: 0, usdcEthWallet: { running: false } })
    expect(screen.getByText('$0.00')).toBeInTheDocument()
    expect(screen.getByText("A dollar wallet isn't connected, so there may be dollars not shown here.")).toBeInTheDocument()
  })

  it('shows a wallet that has reported no amount as unknown', async () => {
    await setup({ usdcEth: 100e6, usdcPol: 0 })
    app.user!.assets[usdcPolID].wallet!.balance = null as any
    cleanup()
    await act(async () => { render(<Cash />) })
    const rows = screen.getAllByRole('row').slice(1)
    expect(within(rows[1]).getAllByRole('cell')[2].textContent).toBe('—')
    expect(within(rows[1]).getByText('Amount not known yet')).toBeInTheDocument()
    expect(screen.getByText("Some of your dollar wallets haven't reported an amount yet, so this may not be complete.")).toBeInTheDocument()
  })

  it('opens Receive and Send for a row and the largest balance', async () => {
    await setup({ usdcEth: 2500e6, usdtPol: 340e6 })
    const rows = screen.getAllByRole('row').slice(1)
    fireEvent.click(within(rows[1]).getByRole('button', { name: 'Receive' }))
    expect(setForm).toHaveBeenLastCalledWith({ form: 'receive', data: { ticker: 'USDT', assetID: usdtPolID } })
    // A row's Send keeps the row's network.
    fireEvent.click(within(rows[1]).getByRole('button', { name: 'Send' }))
    expect(setForm).toHaveBeenLastCalledWith({ form: 'send', data: { ticker: 'USDT', assetID: usdtPolID } })
    const header = screen.getAllByRole('button', { name: 'Send' })[0]
    fireEvent.click(header)
    expect(setForm).toHaveBeenLastCalledWith({ form: 'send', data: { ticker: 'USDC' } })
    expect(app.loadPage).not.toHaveBeenCalled()
  })

  it('marks a balance that cannot pay its network fee and does not offer to send it', async () => {
    await setup({ usdcEth: 2500e6, usdtPol: 340e6, eth: 0 })
    const rows = screen.getAllByRole('row').slice(1)
    expect(within(rows[0]).getByText('Needs ETH to send')).toBeInTheDocument()
    expect(within(rows[0]).getByRole('button', { name: 'Send' })).toBeDisabled()
    // The line names the largest available balance; the row says its fee
    // can't be paid.
    expect(screen.getByText('Dollars on different networks are separate balances. The largest available balance is $2,500.00, USDC on Ethereum.')).toBeInTheDocument()
  })

  it('disables Send with nothing to send', async () => {
    await setup({ usdcEth: 2500e6, eth: 0 })
    expect(screen.getAllByRole('button', { name: 'Send' })[0]).toBeDisabled()
  })

  it('leaves an unpriced group out of the total and says so', async () => {
    await setup({ usdcEth: 100e6, usdtPol: 340e6, priced: 'usdc' })
    const card = screen.getByRole('region', { name: 'Cash held' })
    expect(within(card).getByText('$100.00')).toBeInTheDocument()
    expect(within(card).queryByText(/of your portfolio/)).toBeNull()
    expect(within(card).getByText("There's no price for 340 USDT right now, so it isn't counted in the total.")).toBeInTheDocument()
    const rows = screen.getAllByRole('row').slice(1)
    expect(within(rows[1]).getAllByRole('cell')[2].textContent).toBe('340 USDTNo price')
  })

  it('shows coin amounts with no price for either group', async () => {
    await setup({ usdcEth: 100e6, usdtPol: 340e6, priced: 'none' })
    const card = screen.getByRole('region', { name: 'Cash held' })
    expect(within(card).queryByText(/\$/)).toBeNull()
    expect(within(card).getByText('100 USDC')).toBeInTheDocument()
    expect(within(card).getByText('340 USDT')).toBeInTheDocument()
  })

  it('says when a wallet is still syncing', async () => {
    await setup({ usdcEth: 100e6, usdcPol: 0, polWallet: { synced: false, syncProgress: 0.3 } })
    expect(screen.getByText('Some of your dollar wallets are still syncing, so the amounts may not be complete yet.')).toBeInTheDocument()
    expect(screen.getByText('Syncing: 30%')).toBeInTheDocument()
  })

  it('lists recent transactions with their dollar value', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string, body?: any) => {
      if (path === '/api/locale') return {}
      if (path === '/api/txhistoryticker' && body.ticker === 'USDC') {
        return { ok: true, txs: [{ id: 'a1', assetID: usdcEthID, type: 2, amount: 1500e6, fees: 0, timestamp: 1700000000, confirmed: true }], moreAvailable: false }
      }
      return noHistory
    })
    await setup({ usdcEth: 1500e6 })
    const recent = screen.getByRole('region', { name: 'Recent' })
    expect(within(recent).getByText('Received USDC')).toBeInTheDocument()
    expect(within(recent).getByText('+1,500 USDC')).toBeInTheDocument()
    expect(within(recent).getByText('$1,500.00')).toBeInTheDocument()
    expect(within(recent).getByText(/^Ethereum · /)).toBeInTheDocument()
  })

  it('marks a mined but rejected transfer as failed, with no amount', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string, body?: any) => {
      if (path === '/api/locale') return {}
      if (path === '/api/txhistoryticker' && body.ticker === 'USDC') {
        return { ok: true, txs: [{ id: 'r1', assetID: usdcEthID, type: 1, amount: 120e6, fees: 0, timestamp: 1700000000, confirmed: true, rejected: true }], moreAvailable: false }
      }
      return noHistory
    })
    await setup({ usdcEth: 1500e6 })
    const recent = screen.getByRole('region', { name: 'Recent' })
    expect(within(recent).getByText('failed ·')).toHaveClass('errcolor')
    expect(within(recent).queryByText(/120 USDC/)).toBeNull()
    expect(within(recent).getByText('—')).toBeInTheDocument()
  })

  it('shows both sides of a trade between two dollar coins', async () => {
    vi.mocked(getJSON).mockImplementation(async () => ({
      ok: true,
      swaps: [{
        depositAddress: 'dep-1', state: 'SUCCESS', originAssetID: usdcEthID, destAssetID: usdtPolID, originAsset: 'usdc', destAsset: 'usdt',
        atomsIn: 1000e6, atomsOut: 995e6, amountIn: '1000', amountOut: '995', recipient: '', refundTo: '', deadline: '', timeEstimate: 0,
        createdAt: '2023-11-14T22:13:20Z', updatedAt: '2023-11-14T22:15:00Z'
      }]
    }))
    await setup({ usdcEth: 1500e6, usdtPol: 995e6 })
    const recent = screen.getByRole('region', { name: 'Recent' })
    expect(within(recent).getByText('Traded USDC for USDT')).toBeInTheDocument()
    expect(within(recent).getByText('−1,000 USDC')).toBeInTheDocument()
    expect(within(recent).getByText('+995 USDT')).toBeInTheDocument()
  })
})

describe('Add cash dialog', () => {
  it('offers a trade and a deposit', async () => {
    setApp({ usdcEth: 100e6 })
    render(<AddCash />)
    expect(screen.getByRole('heading', { name: 'Add cash' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Trade a coin for dollars/ })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Have dollars sent to you/ }))
    expect(setForm).toHaveBeenCalledWith({ form: 'receive', data: { ticker: 'USDC' } })
  })

  it('sets up USDC before receiving with only USDT, after which Receive offers its network', async () => {
    setApp({ usdtPol: 340e6 })
    render(<AddCash />)
    fireEvent.click(screen.getByRole('button', { name: /Have dollars sent to you/ }))
    const call = setForm.mock.calls[0][0]
    expect(call.form).toBe('activateasset')
    expect(call.data.returnTo).toEqual({ form: 'addcash', data: { then: 'receive' } })
    cleanup()
    // The notes have arrived by the time the dialog checks, so it goes on
    // without reading the user state.
    activateUsdc()
    vi.mocked(getJSON).mockClear()
    await act(async () => { render(<AddCash then='receive' />) })
    expect(getJSON).not.toHaveBeenCalledWith('/api/user')
    expect(setForm).toHaveBeenLastCalledWith({ form: 'receive', data: { ticker: 'USDC' } })
    cleanup()
    render(<Receive ticker='USDC' />)
    expectUsdcNetworkStep()
  })

  it('opens nothing when the dialog closes while the check is out', async () => {
    setApp({ btc: 1e6, btcOnly: true })
    let release: (v: unknown) => void = () => {}
    vi.mocked(getJSON).mockImplementation((path: string) => path === '/api/user'
      ? new Promise(resolve => { release = resolve })
      : Promise.resolve({ ok: true, swaps: [] }))
    await act(async () => { render(<AddCash then='receive' />) })
    expect(screen.getByText('Finishing the USDC setup...')).toBeInTheDocument()
    // Closing the dialog unmounts it.
    cleanup()
    await act(async () => { release({ ok: true, user: freshUser(true) }) })
    expect(setForm).not.toHaveBeenCalled()
  })

  it('offers only a deposit with nothing else to trade', async () => {
    setApp({ usdcEth: 100e6, eth: 0 })
    app.user!.assets[polID].wallet!.balance.available = 0
    render(<AddCash />)
    expect(screen.queryByRole('button', { name: /Trade a coin for dollars/ })).toBeNull()
    expect(screen.getByRole('button', { name: /Have dollars sent to you/ })).toBeInTheDocument()
  })
})
