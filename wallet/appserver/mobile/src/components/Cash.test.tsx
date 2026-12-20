import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { getJSON, postJSON } from '@caribou/shared/http'
import { SupportedAsset, WalletState } from '@caribou/shared/registry'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import Cash from './Cash'
import Portfolio, { CashCard } from './Portfolio'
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
const usdtPolID = 966002

interface Fixture {
  // Atoms (6 decimals); undefined leaves the dollar coin without a wallet.
  usdcEth?: number
  usdtPol?: number
  eth?: number
  priced?: 'all' | 'usdc' | 'none'
  polWallet?: Partial<WalletState>
  usdcEthWallet?: Partial<WalletState>
  // btc gives Bitcoin a wallet with this many atoms. noEth leaves Ethereum,
  // the only network USDC is on here, without a wallet; btcOnly leaves
  // Polygon without one as well.
  btc?: number
  noEth?: boolean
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

function chain (id: number, symbol: string, unit: string, name: string, atoms: number | null, w: Partial<WalletState> = {}): SupportedAsset {
  return makeAsset(id, symbol, {
    name,
    unitInfo: makeUnitInfo(unit, 1e9),
    wallet: atoms === null ? undefined : makeWallet(id, { balance: { available: atoms, immature: 0, locked: 0, stamp: '', other: {} }, ...w }),
    info: { availablewallets: [makeWalletDefinition({ type: 'rpc' })], network: { priority: true } }
  } as Partial<SupportedAsset>)
}

function setApp ({ usdcEth, usdtPol, eth = 1e9, priced = 'all', polWallet, usdcEthWallet, btc, noEth, btcOnly }: Fixture) {
  const assets = [
    chain(ethID, 'eth', 'ETH', 'Ethereum', btcOnly || noEth ? null : eth),
    chain(polID, 'polygon', 'POL', 'Polygon', btcOnly ? null : 1e9, polWallet),
    chain(btcID, 'btc', 'BTC', 'Bitcoin', btc ?? null),
    dollar(usdcEthID, 'usdc.eth', 'USDC', 'USDC', ethID, usdcEth, usdcEthWallet),
    dollar(usdtPolID, 'usdt.polygon', 'USDT', 'USDT', polID, usdtPol)
  ]
  const rates: Record<number, number> = { [ethID]: 3000, [polID]: 0.2, [btcID]: 60000 }
  if (priced !== 'none') rates[usdcEthID] = 1
  if (priced === 'all') rates[usdtPolID] = 1
  app.user = makeUser(assets, rates)
  app.prepareTickerAssets()
}

async function setup (fx: Fixture) {
  setApp(fx)
  const nav = fakeNav(vi.fn)
  let r: ReturnType<typeof render> | undefined
  await act(async () => { r = render(<WithNav nav={nav}><Cash /></WithNav>) })
  return { nav, ...(r as ReturnType<typeof render>) }
}

beforeAll(async () => {
  await loadLocale('en-US', 'cash-mobile-test', true)
})

beforeEach(() => {
  resetApp()
})

afterEach(() => {
  cleanup()
  vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/locale' ? { syncing_pct: 'Syncing: {{ pct }}%' } : noHistory)
  vi.mocked(getJSON).mockImplementation(async () => ({ ok: true, swaps: [] }))
})

// freshUser is what /api/user returns after the setup: Ethereum has its
// wallet, and USDC on Ethereum has one only when withToken is set.
function freshUser (withToken: boolean) {
  const assets = JSON.parse(JSON.stringify(app.user!.assets))
  const empty = { available: 0, immature: 0, locked: 0, stamp: '', other: {} }
  assets[ethID].wallet = makeWallet(ethID, { balance: empty })
  if (withToken) assets[usdcEthID].wallet = makeWallet(usdcEthID, { balance: empty })
  return { assets }
}

function userReply (withToken: boolean) {
  vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/user' ? { ok: true, user: freshUser(withToken) } : { ok: true, swaps: [] })
}

// confirmSetup confirms the USDC setup sheet, which asks core for the
// network's wallet. Its reply carries no wallets and no notes follow, so the
// screen reads the user state: tokenFirst says whether the token's wallet is
// in the first read or only in a second one.
async function confirmSetup (nav: ReturnType<typeof fakeNav>, tokenFirst: boolean) {
  const sheet = screen.getByRole('dialog', { name: 'Activate USDC' })
  expect(within(sheet).getByText('USDC needs to be added to this wallet before it can give you an address to receive dollars.')).toBeInTheDocument()
  vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/newwallet' ? { ok: true } : path === '/api/depositaddress' ? { ok: true, address: '0xabc' } : noHistory)
  userReply(tokenFirst)
  await act(async () => { fireEvent.click(within(sheet).getByRole('button', { name: 'Add USDC' })) })
  expect(vi.mocked(postJSON).mock.calls.some(c => c[0] === '/api/newwallet' && (c[1] as any).assetID === ethID)).toBe(true)
  if (!tokenFirst) {
    expect(nav.push).not.toHaveBeenCalled()
    expect(screen.getByRole('alert')).toHaveTextContent("USDC isn't ready in this wallet yet. Check again in a moment, or restart Caribou if it stays this way.")
    userReply(true)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Check again' })) })
  }
  expect(nav.push).toHaveBeenLastCalledWith({ kind: 'receive', ticker: 'USDC' })
  cleanup()
  await act(async () => { render(<WithNav nav={nav}><Receive ticker='USDC' /></WithNav>) })
  expect(screen.getByText('on the Ethereum network')).toBeInTheDocument()
  expect(screen.getByText('0xabc')).toBeInTheDocument()
}

describe('lending requests', () => {
  const rhea = (calls: unknown[][]) => calls.map(c => c[0] as string).filter(p => p.startsWith('/api/rhea'))

  it('opening Cash asks lending for its public rates only', async () => {
    vi.mocked(getJSON).mockClear()
    vi.mocked(postJSON).mockClear()
    await setup({ usdcEth: 2500e6 })
    // The rates request carries no wallet address or any other parameter.
    expect(rhea(vi.mocked(getJSON).mock.calls)).toEqual(['/api/rhea/rates'])
    expect(rhea(vi.mocked(postJSON).mock.calls)).toEqual([])
  })

  it('Portfolio asks nothing of lending for a wallet that never used it', async () => {
    setApp({ usdcEth: 2500e6 })
    vi.mocked(getJSON).mockClear()
    vi.mocked(postJSON).mockClear()
    await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><Portfolio /></WithNav>) })
    expect(screen.getAllByText('USDC').length).toBeGreaterThan(0)
    expect(rhea(vi.mocked(getJSON).mock.calls)).toEqual([])
    expect(rhea(vi.mocked(postJSON).mock.calls)).toEqual([])
  })
})

describe('Cash screen', () => {
  it('shows the empty state and opens a swap for USDC on the receiving side', async () => {
    const { nav } = await setup({ usdcEth: 0 })
    const hero = screen.getByRole('region', { name: 'Getting cash' })
    expect(within(hero).getByText('$0.00')).toBeInTheDocument()
    expect(within(hero).getByText('No dollars yet. You do have about $3,000 in coins you could turn into some.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Trade a coin for dollars/ }))
    expect(nav.push).toHaveBeenCalledWith({ kind: 'swap', ticker: 'USDC', tickerSide: 'buy' })
  })

  it('sets up USDC first when it has no wallet', async () => {
    const { nav } = await setup({})
    fireEvent.click(screen.getByRole('button', { name: /Trade a coin for dollars/ }))
    expect(nav.push).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog', { name: 'Activate USDC' })).toBeInTheDocument()
    expect(screen.getByText('USDC needs to be added to this wallet before a trade can deliver dollars to it.')).toBeInTheDocument()
  })

  it('opens Receive for USDC when it has a wallet', async () => {
    const { nav } = await setup({ usdcEth: 0 })
    fireEvent.click(screen.getByRole('button', { name: /Have dollars sent to you/ }))
    expect(nav.push).toHaveBeenCalledWith({ kind: 'receive', ticker: 'USDC' })
  })

  it('sets up USDC before receiving with only bitcoin', async () => {
    const { nav } = await setup({ btc: 1e6, btcOnly: true })
    fireEvent.click(screen.getByRole('button', { name: /Have dollars sent to you/ }))
    expect(nav.push).not.toHaveBeenCalled()
    await confirmSetup(nav, false)
  })

  it('opens nothing when the check is dismissed before its reply', async () => {
    const { nav } = await setup({ btc: 1e6, btcOnly: true })
    fireEvent.click(screen.getByRole('button', { name: /Have dollars sent to you/ }))
    vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/newwallet' ? { ok: true } : noHistory)
    let release: (v: unknown) => void = () => {}
    vi.mocked(getJSON).mockImplementation((path: string) => path === '/api/user'
      ? new Promise(resolve => { release = resolve })
      : Promise.resolve({ ok: true, swaps: [] }))
    await act(async () => { fireEvent.click(within(screen.getByRole('dialog', { name: 'Activate USDC' })).getByRole('button', { name: 'Add USDC' })) })
    expect(screen.getByText('Finishing the USDC setup...')).toBeInTheDocument()
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Activate USDC' })).getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    await act(async () => { release({ ok: true, user: freshUser(true) }) })
    expect(nav.push).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('shows the USDC address once its wallet notes arrive, on the same Receive', async () => {
    setApp({ btc: 1e6, btcOnly: true })
    vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/depositaddress' ? { ok: true, address: '0xabc' } : noHistory)
    const nav = fakeNav(vi.fn)
    await act(async () => { render(<WithNav nav={nav}><Receive ticker='USDC' /></WithNav>) })
    expect(screen.getByText('Choose the network to receive on.')).toBeInTheDocument()
    expect(screen.queryByText('0xabc')).toBeNull()
    const empty = { available: 0, immature: 0, locked: 0, stamp: '', other: {} }
    await act(async () => {
      app.notify({ type: 'walletstate', wallet: makeWallet(ethID, { balance: empty }) } as any)
      app.notify({ type: 'walletstate', wallet: makeWallet(usdcEthID, { balance: empty }) } as any)
    })
    expect(screen.getByText('on the Ethereum network')).toBeInTheDocument()
    expect(screen.getByText('0xabc')).toBeInTheDocument()
  })

  it('sets up USDC before receiving with only USDT', async () => {
    const { nav } = await setup({ usdtPol: 340e6, noEth: true })
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Actions' })).getByRole('button', { name: 'Add' }))
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Add cash' })).getByRole('button', { name: /Have dollars sent to you/ }))
    expect(nav.push).not.toHaveBeenCalled()
    await confirmSetup(nav, true)
  })

  it('shows the holding with its share and a row per network', async () => {
    await setup({ usdcEth: 2500e6, usdtPol: 340e6 })
    const hero = screen.getByRole('region', { name: 'Cash held' })
    expect(within(hero).getByText('$2,840.00')).toBeInTheDocument()
    expect(within(hero).getByText('in cash, 48.6% of your portfolio')).toBeInTheDocument()
    const list = screen.getByRole('region', { name: 'Your dollars' })
    const rows = within(list).getAllByRole('button')
    expect(rows.map(r => r.textContent)).toEqual(['USDCOn Ethereum$2,500.002,500 USDC', 'USDTOn Polygon$340.00340 USDT'])
    expect(within(list).getByText('Dollars on different networks are separate balances. The largest available balance is $2,500.00, USDC on Ethereum.')).toBeInTheDocument()
  })

  it('says when an amount is the last known one, and leaves out the share', async () => {
    await setup({ usdcEth: 2500e6, usdtPol: 340e6, usdcEthWallet: { running: false } })
    const hero = screen.getByRole('region', { name: 'Cash held' })
    expect(within(hero).getByText('$2,840.00')).toBeInTheDocument()
    expect(within(hero).getByText('in cash')).toBeInTheDocument()
    expect(screen.getByText("Some of your dollar wallets aren't connected, so their amounts are the last ones known.")).toBeInTheDocument()
    expect(screen.getByText('Not connected. Last known amount')).toBeInTheDocument()
  })

  it('claims no zero while the only dollar wallet has reported no amount', async () => {
    await setup({ usdcEth: 0, usdcEthWallet: { balance: null as any } })
    const hero = screen.getByRole('region', { name: 'Getting cash' })
    expect(within(hero).getByText('—')).toBeInTheDocument()
    expect(within(hero).queryByText('$0.00')).toBeNull()
    expect(within(hero).queryByText(/No dollars yet/)).toBeNull()
    expect(screen.getByText("Some of your dollar wallets haven't reported an amount yet, so this may not be complete.")).toBeInTheDocument()
  })

  it('warns in the empty state when a wallet is not connected', async () => {
    await setup({ usdcEth: 0, usdcEthWallet: { disabled: true } })
    expect(screen.getByText("A dollar wallet isn't connected, so there may be dollars not shown here.")).toBeInTheDocument()
  })

  it('opens Send for the largest balance, Swap and the Add cash sheet', async () => {
    const { nav } = await setup({ usdcEth: 2500e6, usdtPol: 340e6, eth: 0, btc: 1e6 })
    const actions = screen.getByRole('navigation', { name: 'Actions' })
    fireEvent.click(within(actions).getByRole('button', { name: 'Send' }))
    // USDC on Ethereum cannot pay its fee, so USDT is the largest.
    expect(nav.push).toHaveBeenLastCalledWith({ kind: 'send', ticker: 'USDT' })
    // Swap opens on the most valuable dollar coin held.
    fireEvent.click(within(actions).getByRole('button', { name: 'Swap' }))
    expect(nav.push).toHaveBeenLastCalledWith({ kind: 'swap', ticker: 'USDC' })
    fireEvent.click(within(actions).getByRole('button', { name: 'Add' }))
    const sheet = screen.getByRole('dialog', { name: 'Add cash' })
    fireEvent.click(within(sheet).getByRole('button', { name: /Trade a coin for dollars/ }))
    expect(nav.push).toHaveBeenLastCalledWith({ kind: 'swap', ticker: 'USDC', tickerSide: 'buy' })
    expect(screen.queryByRole('dialog', { name: 'Add cash' })).toBeNull()
  })

  it('opens Swap on USDT when that is the only dollar coin held', async () => {
    const { nav } = await setup({ usdcEth: 0, usdtPol: 340e6 })
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Actions' })).getByRole('button', { name: 'Swap' }))
    expect(nav.push).toHaveBeenLastCalledWith({ kind: 'swap', ticker: 'USDT' })
  })

  it('marks a balance that cannot pay its network fee', async () => {
    await setup({ usdcEth: 2500e6, eth: 0 })
    expect(screen.getByText('Needs ETH to send')).toBeInTheDocument()
    expect(within(screen.getByRole('navigation', { name: 'Actions' })).getByRole('button', { name: 'Send' })).toBeDisabled()
  })

  it('leaves an unpriced group out of the total and says so', async () => {
    await setup({ usdcEth: 100e6, usdtPol: 340e6, priced: 'usdc' })
    const hero = screen.getByRole('region', { name: 'Cash held' })
    expect(within(hero).getByText('$100.00')).toBeInTheDocument()
    expect(within(hero).getByText('in cash')).toBeInTheDocument()
    expect(screen.getByText("There's no price for 340 USDT right now, so it isn't counted in the total.")).toBeInTheDocument()
    expect(screen.getByText('No price')).toBeInTheDocument()
  })

  it('shows coin amounts with no price for either group', async () => {
    await setup({ usdcEth: 100e6, usdtPol: 340e6, priced: 'none' })
    const hero = screen.getByRole('region', { name: 'Cash held' })
    expect(within(hero).queryByText(/\$/)).toBeNull()
    expect(within(hero).getByText('100 USDC')).toBeInTheDocument()
  })

  it('says when a wallet is still syncing', async () => {
    await setup({ usdcEth: 100e6, usdtPol: 0, polWallet: { synced: false, syncProgress: 0.3 } })
    expect(screen.getByText('Some of your dollar wallets are still syncing, so the amounts may not be complete yet.')).toBeInTheDocument()
    expect(screen.getByText('Syncing: 30%')).toBeInTheDocument()
  })

  it('lists recent transactions and opens the Activity tab from See all', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string, body?: any) => {
      if (path === '/api/locale') return {}
      if (path === '/api/txhistoryticker' && body.ticker === 'USDC') {
        return { ok: true, txs: [{ id: 'a1', assetID: usdcEthID, type: 2, amount: 1500e6, fees: 0, timestamp: 1700000000, confirmed: true }], moreAvailable: false }
      }
      return noHistory
    })
    const { nav } = await setup({ usdcEth: 1500e6 })
    const recent = screen.getByRole('region', { name: 'Recent' })
    expect(within(recent).getByText('+1,500 USDC')).toBeInTheDocument()
    fireEvent.click(within(recent).getByRole('button', { name: 'See all' }))
    expect(nav.setTab).toHaveBeenCalledWith('activity')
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
    expect(within(recent).getByText('failed ·')).toHaveClass('err')
    expect(within(recent).queryByText(/120 USDC/)).toBeNull()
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
    const out = within(recent).getByText('−1,000 USDC')
    // Neither side is shown as money coming in.
    expect(out).not.toHaveClass('pos')
    expect(within(recent).getByText('+995 USDT')).toBeInTheDocument()
  })
})

describe('Portfolio Cash card', () => {
  function card (fx: Fixture) {
    setApp(fx)
    const nav = fakeNav(vi.fn)
    render(<WithNav nav={nav}><CashCard /></WithNav>)
    return { nav, row: screen.getByRole('button') }
  }

  it('shows the coins held, the value and the share, and opens the cash screen', () => {
    const { nav, row } = card({ usdcEth: 2500e6, usdtPol: 340e6 })
    expect(row).toHaveTextContent(/^CashUSDC · USDT\$2,840\.0048\.6%$/)
    fireEvent.click(row)
    expect(nav.push).toHaveBeenCalledWith({ kind: 'cash' })
  })

  it('reads None yet with no cash', () => {
    const { row } = card({ usdcEth: 0 })
    expect(row).toHaveTextContent(/^CashNone yet$/)
  })

  it('warns when a dollar wallet is not connected, with or without cash', () => {
    const { row } = card({ usdcEth: 2500e6, usdcEthWallet: { running: false } })
    expect(row).toHaveTextContent(/^CashUSDC\$2,500\.00Not connected$/)
    expect(within(row).getByText('Not connected')).toHaveClass('warncolor')
    cleanup()
    const empty = card({ usdcEth: 0, usdcEthWallet: { running: false } })
    expect(empty.row).toHaveTextContent(/^CashNot connected$/)
  })

  it('reads Syncing, not None yet, while its only dollar wallet syncs', () => {
    const { row } = card({ usdtPol: 0, polWallet: { synced: false, syncProgress: 0.4 } })
    expect(row).toHaveTextContent(/^CashSyncing$/)
  })

  it('leaves out the value when part of the cash has no price', () => {
    const { row } = card({ usdcEth: 100e6, usdtPol: 340e6, priced: 'usdc' })
    expect(row).toHaveTextContent(/^CashUSDC · USDT$/)
  })
})
