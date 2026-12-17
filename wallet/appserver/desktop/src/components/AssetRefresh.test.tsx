import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import ws from '@caribou/shared/ws'
import { CoreNote, WalletTransaction } from '@caribou/shared/registry'
import { TxType } from '@caribou/shared/tx'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { getJSON, postJSON } from '@caribou/shared/http'
import Asset from './Asset'

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(),
  getJSON: vi.fn(async () => ({ ok: true, swaps: [], assets: [] }))
}))

const btcID = 0
const ethID = 60
const usdcID = 60001
const xmrID = 128

function tx (id: string, assetID: number, networkID: number, timestamp: number): WalletTransaction {
  return {
    type: TxType.Receive,
    id,
    amount: 1e8,
    fees: 0,
    timestamp,
    blockNumber: 1,
    networkID,
    assetID,
    additionalData: {},
    isUserOp: false,
    userOpTxID: '',
    confirmed: true,
    rejected: false
  }
}

// histories serves each asset's rows newest first, keyed by asset ID for
// /api/txhistory and by ticker for /api/txhistoryticker. A request with a
// refID returns a page that begins with that row.
const histories: Record<string, WalletTransaction[]> = {}

function serve (path: string, body: any) {
  if (path !== '/api/txhistory' && path !== '/api/txhistoryticker') return { ok: true }
  const rows = histories[path === '/api/txhistory' ? String(body.assetID) : body.ticker] ?? []
  const start = body.refID ? rows.findIndex(t => t.id === body.refID) : 0
  return { ok: true, txs: rows.slice(start, start + body.n), moreAvailable: start + body.n < rows.length }
}

const historyCalls = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/txhistory' || c[0] === '/api/txhistoryticker')

const note = (n: Record<string, unknown>) => act(async () => { app.notify(n as unknown as CoreNote) })
const openSocket = () => act(async () => { for (const f of Array.from(ws.openListeners)) f() })
const becomeVisible = () => act(async () => { document.dispatchEvent(new Event('visibilitychange')) })

async function show (ticker: string) {
  let r: ReturnType<typeof render> | undefined
  await act(async () => { r = render(<Asset ticker={ticker} />) })
  return r as ReturnType<typeof render>
}

beforeEach(() => {
  resetApp()
  for (const k of Object.keys(histories)) delete histories[k]
  vi.mocked(postJSON).mockReset()
  vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => serve(path, body))
  app.user = makeUser([
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID) }),
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID) }),
    makeAsset(usdcID, 'usdc.eth', {
      name: 'USDC',
      unitInfo: makeUnitInfo('USDC', 1e6),
      wallet: makeWallet(usdcID),
      token: { networkID: ethID, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
    }),
    makeAsset(xmrID, 'xmr', { name: 'Monero', unitInfo: makeUnitInfo('XMR', 1e12), wallet: makeWallet(xmrID) })
  ])
  app.prepareTickerAssets()
})

afterEach(() => {
  cleanup()
  resetApp()
})

describe('Asset page refresh', () => {
  it('reads a store that landed before the socket was up when it opens', async () => {
    histories[btcID] = [tx('old', btcID, btcID, 100)]
    await show('BTC')
    expect(historyCalls().length).toBe(1)
    histories[btcID] = [tx('early', btcID, btcID, 200), ...histories[btcID]]
    await openSocket()
    expect(historyCalls().length).toBe(2)
    expect(screen.getAllByText(/Received BTC/).length).toBe(2)
  })

  it('reads again for a note that lists its network, and not for another network', async () => {
    histories[btcID] = [tx('a', btcID, btcID, 100)]
    await show('BTC')
    await note({ type: 'history', networks: [ethID] })
    expect(historyCalls().length).toBe(1)
    await note({ type: 'history', networks: [ethID, btcID] })
    expect(historyCalls().length).toBe(2)
    // The wallet's own transaction note no longer reads it.
    await note({ type: 'walletnote', payload: { route: 'transaction', assetID: btcID, transaction: tx('n', btcID, btcID, 300), new: true } })
    expect(historyCalls().length).toBe(2)
  })

  it('reads a token page again for a note on its parent chain', async () => {
    histories[usdcID] = [tx('u', usdcID, ethID, 100)]
    await show('USDC')
    expect(historyCalls().length).toBe(1)
    await note({ type: 'history', networks: [btcID] })
    expect(historyCalls().length).toBe(1)
    await note({ type: 'history', networks: [ethID] })
    expect(historyCalls().length).toBe(2)
  })

  it('leaves the Monero page out of the notes, the socket opening and a visible page', async () => {
    histories[xmrID] = [tx('x', xmrID, xmrID, 100)]
    await show('XMR')
    expect(historyCalls().length).toBe(1)
    await note({ type: 'history', networks: [btcID] })
    await note({ type: 'history', networks: [xmrID] })
    await openSocket()
    await becomeVisible()
    expect(historyCalls().length).toBe(1)
    // It keeps reading on its own wallet's transaction notes.
    await note({ type: 'walletnote', payload: { route: 'transaction', assetID: xmrID, transaction: tx('n', xmrID, xmrID, 300), new: true } })
    expect(historyCalls().length).toBe(2)
  })

  it('keeps the depth already loaded when it reads again', async () => {
    histories[btcID] = Array.from({ length: 60 }, (_, i) => tx(`t${i}`, btcID, btcID, 1000 - i))
    await show('BTC')
    // The first batch holds 25 rows, five display pages. The sixth page needs
    // the second batch.
    for (let i = 0; i < 5; i++) {
      await act(async () => { fireEvent.click(screen.getByLabelText('Next page')) })
    }
    expect(screen.getByText('Page 6')).toBeTruthy()
    await note({ type: 'history', networks: [btcID] })
    const last = historyCalls()[historyCalls().length - 1]
    expect(last[1]).toMatchObject({ assetID: btcID, n: 49 })
    expect(last[1].refID).toBeUndefined()
    expect(screen.getByText('Page 6')).toBeTruthy()
  })

  it('discards a read still running when the asset changes', async () => {
    histories[btcID] = [tx('b', btcID, btcID, 100)]
    histories[ethID] = [tx('e', ethID, ethID, 100)]
    // Each request waits for its own release; the BTC answer lands last.
    const waiting: Record<number, () => void> = {}
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
      if (path === '/api/txhistory') await new Promise<void>(resolve => { waiting[body.assetID] = resolve })
      return serve(path, body)
    })
    const r = await show('BTC')
    await act(async () => { r.rerender(<Asset ticker="ETH" />) })
    await act(async () => { waiting[ethID]() })
    await act(async () => { waiting[btcID]() })
    // Any later render shows what the page holds.
    await act(async () => { r.rerender(<Asset ticker="ETH" />) })
    expect(screen.queryByText(/Received BTC/)).toBeNull()
    expect(screen.getAllByText(/Received ETH/).length).toBe(1)
  })

  it('keeps the rows after a failed read and reads again on Retry', async () => {
    histories[btcID] = [tx('a', btcID, btcID, 100)]
    await show('BTC')
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: false }))
    await note({ type: 'history', networks: [btcID] })
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    expect(screen.getAllByText(/Received BTC/).length).toBe(1)
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => serve(path, body))
    histories[btcID] = [tx('b', btcID, btcID, 200), ...histories[btcID]]
    await act(async () => { fireEvent.click(screen.getByText('Retry')) })
    expect(screen.queryByText('Could not update the list.')).toBeNull()
    expect(screen.getAllByText(/Received BTC/).length).toBe(2)
  })
})

const polygonID = 966
const polygonUSDCID = 966001

// addPolygonUSDC adds USDC on Polygon, which makes USDC a multi-network
// ticker, with a wallet when withWallet is set.
function addPolygonUSDC (withWallet: boolean) {
  const user = app.user
  if (!user) throw new Error('no user')
  user.assets[polygonID] = makeAsset(polygonID, 'polygon', { name: 'Polygon', unitInfo: makeUnitInfo('POL', 1e9) })
  user.assets[polygonUSDCID] = makeAsset(polygonUSDCID, 'usdc.polygon', {
    name: 'USDC',
    unitInfo: makeUnitInfo('USDC', 1e6),
    wallet: withWallet ? makeWallet(polygonUSDCID) : undefined,
    token: { networkID: polygonID, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  })
  app.prepareTickerAssets()
  expect(app.tickerMap.USDC.variants.length).toBe(2)
}

// walletState sends the wallet state note core sends when a wallet starts,
// stops or changes, with the given state.
const walletState = (assetID: number, overrides: Record<string, unknown>) =>
  note({ type: 'walletstate', wallet: makeWallet(assetID, overrides) })

describe('Asset page with a history it cannot read', () => {
  it('asks for nothing and shows no transactions without a wallet', async () => {
    delete app.user?.assets[btcID].wallet
    await show('BTC')
    expect(historyCalls().length).toBe(0)
    expect(screen.getByText('No transactions yet.')).toBeTruthy()
    expect(screen.queryByText('Could not update the list.')).toBeNull()
  })

  for (const [ticker, assetID] of [['BTC', btcID], ['XMR', xmrID]] as const) {
    it(`loads ${ticker} once when its wallet starts running, and not on notes that change nothing`, async () => {
      histories[assetID] = [tx('a', assetID, assetID, 100)]
      if (app.user) app.user.assets[assetID].wallet = makeWallet(assetID, { running: false })
      await show(ticker)
      expect(historyCalls().length).toBe(0)
      expect(screen.getByText('No transactions yet.')).toBeTruthy()
      await walletState(assetID, { running: false })
      expect(historyCalls().length).toBe(0)
      await walletState(assetID, { running: true })
      expect(historyCalls().length).toBe(1)
      expect(screen.getAllByText(new RegExp(`Received ${ticker}`)).length).toBe(1)
      for (let i = 0; i < 3; i++) await walletState(assetID, { running: true, syncProgress: 1 })
      expect(historyCalls().length).toBe(1)
    })
  }

  it('asks for nothing from a disabled wallet', async () => {
    if (app.user) app.user.assets[btcID].wallet = makeWallet(btcID, { running: false, disabled: true })
    await show('BTC')
    await note({ type: 'history', networks: [btcID] })
    expect(historyCalls().length).toBe(0)
    expect(screen.getByText('No transactions yet.')).toBeTruthy()
    expect(screen.queryByText('Could not update the list.')).toBeNull()
  })

  it('keeps the rows when the wallet stops, and reads nothing when it starts with nothing missed', async () => {
    histories[btcID] = [tx('a', btcID, btcID, 100)]
    await show('BTC')
    expect(historyCalls().length).toBe(1)
    await walletState(btcID, { running: false })
    expect(screen.getAllByText(/Received BTC/).length).toBe(1)
    expect(screen.queryByText('Could not update the list.')).toBeNull()
    await walletState(btcID, { running: true })
    expect(historyCalls().length).toBe(1)
  })

  it('reads once when the wallet starts again after a refresh it missed', async () => {
    histories[btcID] = [tx('a', btcID, btcID, 100)]
    await show('BTC')
    await walletState(btcID, { running: false })
    histories[btcID] = [tx('b', btcID, btcID, 200), ...histories[btcID]]
    await note({ type: 'history', networks: [btcID] })
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(historyCalls().length).toBe(1)
    expect(screen.getAllByText(/Received BTC/).length).toBe(1)
    expect(screen.queryByText('Could not update the list.')).toBeNull()
    await walletState(btcID, { running: true })
    expect(historyCalls().length).toBe(2)
    expect(screen.getAllByText(/Received BTC/).length).toBe(2)
    await walletState(btcID, { running: true, syncProgress: 1 })
    expect(historyCalls().length).toBe(2)
    // The missed refresh is done: another restart reads nothing.
    await walletState(btcID, { running: false })
    await walletState(btcID, { running: true })
    expect(historyCalls().length).toBe(2)
  })

  it('reads once when the wallet restarts during its first read', async () => {
    vi.useFakeTimers()
    try {
      histories[btcID] = [tx('a', btcID, btcID, 100)]
      if (app.user) app.user.assets[btcID].wallet = makeWallet(btcID, { running: false })
      const held: (() => void)[] = []
      vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
        if (path === '/api/txhistory') await new Promise<void>(resolve => { held.push(resolve) })
        return serve(path, body)
      })
      await show('BTC')
      await walletState(btcID, { running: true })
      expect(historyCalls().length).toBe(1)
      await walletState(btcID, { running: false })
      await walletState(btcID, { running: true })
      for (const release of held.splice(0)) await act(async () => { release() })
      await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
      expect(historyCalls().length).toBe(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps a failed refresh through one skipped while the wallet is stopped', async () => {
    histories[btcID] = [tx('a', btcID, btcID, 100)]
    await show('BTC')
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: false }))
    await note({ type: 'history', networks: [btcID] })
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    await walletState(btcID, { running: false })
    await note({ type: 'history', networks: [btcID] })
    expect(historyCalls().length).toBe(2)
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => serve(path, body))
    histories[btcID] = [tx('b', btcID, btcID, 200), ...histories[btcID]]
    await walletState(btcID, { running: true })
    expect(historyCalls().length).toBe(3)
    expect(screen.queryByText('Could not update the list.')).toBeNull()
    expect(screen.getAllByText(/Received BTC/).length).toBe(2)
  })

  it('reads a multi-network ticker with a stopped wallet', async () => {
    // USDC on a second network makes it a multi-network ticker, read from the
    // transaction database without its wallets.
    addPolygonUSDC(false)
    const user = app.user
    if (!user) throw new Error('no user')
    user.assets[usdcID].wallet = makeWallet(usdcID, { running: false })
    histories.USDC = [tx('u', usdcID, ethID, 100)]
    await show('USDC')
    expect(historyCalls().map(c => c[0])).toEqual(['/api/txhistoryticker'])
  })

  it('shows the retry line for a failed request with a running wallet', async () => {
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: false }))
    await show('BTC')
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
  })
})

describe('Asset page paging', () => {
  it('ends a press of Next when the wallet set changes under it', async () => {
    addPolygonUSDC(true)
    histories.USDC = Array.from({ length: 60 }, (_, i) => tx(`u${i}`, usdcID, ethID, 1000 - i))
    // Loads, which carry a refID, wait for a release; reads from the top
    // answer at once.
    const held: (() => void)[] = []
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
      if (body.refID) await new Promise<void>(resolve => { held.push(resolve) })
      return serve(path, body)
    })
    const loads = () => historyCalls().filter(c => (c[1] as any).refID).length
    await show('USDC')
    for (let i = 0; i < 5; i++) {
      await act(async () => { fireEvent.click(screen.getByLabelText('Next page')) })
    }
    expect(screen.getByText('Page 5')).toBeTruthy()
    expect(loads()).toBe(1)
    // The Polygon wallet goes away while the sixth page loads.
    delete app.user?.assets[polygonUSDCID].wallet
    await walletState(usdcID, {})
    for (const release of held.splice(0)) await act(async () => { release() })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    expect(loads()).toBe(1)
    expect(screen.getByText('Page 1')).toBeTruthy()
  })
})

describe('retrying a failed swap request', () => {
  const swapCalls = () => vi.mocked(getJSON).mock.calls.filter(c => c[0] === '/api/intents/swaps').length
  let swapsOK = true

  beforeEach(() => {
    swapsOK = true
    histories[btcID] = [tx('b', btcID, btcID, 100)]
    histories[xmrID] = [tx('x', xmrID, xmrID, 100)]
    vi.mocked(getJSON).mockReset()
    vi.mocked(getJSON).mockImplementation(async (path: string) => path === '/api/intents/swaps' && !swapsOK
      ? { ok: false, msg: 'read error' }
      : { ok: true, swaps: [], assets: [] })
  })

  afterEach(() => {
    vi.mocked(getJSON).mockImplementation(async () => ({ ok: true, swaps: [], assets: [] }))
  })

  for (const [ticker, assetID] of [['BTC', btcID], ['XMR', xmrID]] as const) {
    it(`shows Retry for ${ticker} and fetches only the swaps again`, async () => {
      swapsOK = false
      await show(ticker)
      expect(historyCalls().length).toBe(1)
      expect(screen.getByText('Could not update the list.')).toBeTruthy()
      expect(screen.getAllByText(new RegExp(`Received ${ticker}`)).length).toBe(1)
      swapsOK = true
      await act(async () => { fireEvent.click(screen.getByText('Retry')) })
      expect(swapCalls()).toBe(2)
      expect(historyCalls().length).toBe(1)
      expect(historyCalls().every(c => (c[1] as any).assetID === assetID)).toBe(true)
      expect(screen.queryByText('Could not update the list.')).toBeNull()
    })
  }

  it('retries a failed history alone without fetching the swaps', async () => {
    await show('BTC')
    vi.mocked(postJSON).mockImplementation(async () => ({ ok: false }))
    await note({ type: 'history', networks: [btcID] })
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => serve(path, body))
    await act(async () => { fireEvent.click(screen.getByText('Retry')) })
    expect(historyCalls().length).toBe(3)
    expect(swapCalls()).toBe(1)
    expect(screen.queryByText('Could not update the list.')).toBeNull()
  })
})
