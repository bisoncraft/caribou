import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import ws from '@caribou/shared/ws'
import { CoreNote, WalletTransaction } from '@caribou/shared/registry'
import { TxType } from '@caribou/shared/tx'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import { getJSON, postJSON } from '@caribou/shared/http'
import { fakeNav, WithNav } from '../navTestUtils'
import AssetScreen from './AssetScreen'

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(),
  getJSON: vi.fn(async () => ({ ok: true, swaps: [], assets: [] }))
}))

const btcID = 0
const ethID = 60
const xmrID = 128

function tx (id: string, assetID: number, timestamp: number): WalletTransaction {
  return {
    type: TxType.Receive,
    id,
    amount: 1e8,
    fees: 0,
    timestamp,
    blockNumber: 1,
    networkID: assetID,
    assetID,
    additionalData: {},
    isUserOp: false,
    userOpTxID: '',
    confirmed: true,
    rejected: false
  }
}

const histories: Record<number, WalletTransaction[]> = {}
let fail = false

const historyCalls = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/txhistory')
const note = (n: Record<string, unknown>) => act(async () => { app.notify(n as unknown as CoreNote) })

async function show (ticker: string) {
  await act(async () => { render(<WithNav nav={fakeNav(vi.fn)}><AssetScreen ticker={ticker} /></WithNav>) })
}

beforeEach(() => {
  resetApp()
  fail = false
  histories[btcID] = [tx('b1', btcID, 100)]
  histories[xmrID] = [tx('x1', xmrID, 100)]
  vi.mocked(postJSON).mockReset()
  vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
    if (path !== '/api/txhistory') return { ok: true }
    if (fail) return { ok: false }
    return { ok: true, txs: (histories[body.assetID] ?? []).slice(0, body.n), moreAvailable: false }
  })
  app.user = makeUser([
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID) }),
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID) }),
    makeAsset(xmrID, 'xmr', { name: 'Monero', unitInfo: makeUnitInfo('XMR', 1e12), wallet: makeWallet(xmrID) })
  ])
  app.prepareTickerAssets()
})

afterEach(() => {
  cleanup()
  resetApp()
})

describe('mobile asset screen refresh', () => {
  it('reads again for a note that lists its network, and on the first opening of the socket', async () => {
    await show('BTC')
    expect(historyCalls().length).toBe(1)
    await note({ type: 'history', networks: [ethID] })
    expect(historyCalls().length).toBe(1)
    histories[btcID] = [tx('b2', btcID, 200), ...histories[btcID]]
    await note({ type: 'history', networks: [btcID] })
    expect(historyCalls().length).toBe(2)
    expect(screen.getAllByText(/Received BTC/).length).toBe(2)
    await act(async () => { for (const f of Array.from(ws.openListeners)) f() })
    expect(historyCalls().length).toBe(3)
  })

  it('leaves the Monero screen out of the notes, the socket opening and a visible page', async () => {
    await show('XMR')
    await note({ type: 'history', networks: [btcID, xmrID] })
    await act(async () => { for (const f of Array.from(ws.openListeners)) f() })
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(historyCalls().length).toBe(1)
    await note({ type: 'walletnote', payload: { route: 'transaction', assetID: xmrID, transaction: tx('x2', xmrID, 200), new: true } })
    expect(historyCalls().length).toBe(2)
  })

  it('keeps the rows after a failed read and reads again on Retry', async () => {
    await show('BTC')
    fail = true
    await note({ type: 'history', networks: [btcID] })
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    expect(screen.getAllByText(/Received BTC/).length).toBe(1)
    fail = false
    await act(async () => { fireEvent.click(screen.getByText('Retry')) })
    expect(screen.queryByText('Could not update the list.')).toBeNull()
  })
})

// walletState sends the wallet state note core sends when a wallet starts,
// stops or changes, with the given state.
const walletState = (assetID: number, overrides: Record<string, unknown>) =>
  note({ type: 'walletstate', wallet: makeWallet(assetID, overrides) })

describe('mobile asset screen with a history it cannot read', () => {
  it('asks for nothing and shows no transactions without a wallet', async () => {
    delete app.user?.assets[btcID].wallet
    await show('BTC')
    expect(historyCalls().length).toBe(0)
    expect(screen.getByText('No transactions yet.')).toBeTruthy()
    expect(screen.queryByText('Could not update the list.')).toBeNull()
  })

  for (const [ticker, assetID] of [['BTC', btcID], ['XMR', xmrID]] as const) {
    it(`loads ${ticker} once when its wallet starts running, and not on notes that change nothing`, async () => {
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
    // One row, b1, from beforeEach.
    await show('BTC')
    expect(historyCalls().length).toBe(1)
    await walletState(btcID, { running: false })
    expect(screen.getAllByText(/Received BTC/).length).toBe(1)
    expect(screen.queryByText('Could not update the list.')).toBeNull()
    await walletState(btcID, { running: true })
    expect(historyCalls().length).toBe(1)
  })

  it('reads once when the wallet starts again after a refresh it missed', async () => {
    // One row, b1, from beforeEach.
    await show('BTC')
    await walletState(btcID, { running: false })
    histories[btcID] = [tx('b2', btcID, 200), ...histories[btcID]]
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
      if (app.user) app.user.assets[btcID].wallet = makeWallet(btcID, { running: false })
      const held: (() => void)[] = []
      vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
        if (path !== '/api/txhistory') return { ok: true }
        await new Promise<void>(resolve => { held.push(resolve) })
        return { ok: true, txs: (histories[body.assetID] ?? []).slice(0, body.n), moreAvailable: false }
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
    // One row, b1, from beforeEach.
    await show('BTC')
    fail = true
    await note({ type: 'history', networks: [btcID] })
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    await walletState(btcID, { running: false })
    await note({ type: 'history', networks: [btcID] })
    expect(historyCalls().length).toBe(2)
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    fail = false
    histories[btcID] = [tx('b2', btcID, 200), ...histories[btcID]]
    await walletState(btcID, { running: true })
    expect(historyCalls().length).toBe(3)
    expect(screen.queryByText('Could not update the list.')).toBeNull()
    expect(screen.getAllByText(/Received BTC/).length).toBe(2)
  })

  it('shows the retry line for a failed request with a running wallet', async () => {
    fail = true
    await show('BTC')
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
  })
})

describe('retrying a failed swap request', () => {
  const swapCalls = () => vi.mocked(getJSON).mock.calls.filter(c => c[0] === '/api/intents/swaps').length
  let swapsOK = true

  beforeEach(() => {
    swapsOK = true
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
    fail = true
    await note({ type: 'history', networks: [btcID] })
    expect(screen.getByText('Could not update the list.')).toBeTruthy()
    fail = false
    await act(async () => { fireEvent.click(screen.getByText('Retry')) })
    expect(historyCalls().length).toBe(3)
    expect(swapCalls()).toBe(1)
    expect(screen.queryByText('Could not update the list.')).toBeNull()
  })
})
