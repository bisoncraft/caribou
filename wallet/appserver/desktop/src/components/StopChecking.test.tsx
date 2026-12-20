import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { LendingOp, LendingSummary, lending } from '@caribou/shared/lending'
import { SupportedAsset } from '@caribou/shared/registry'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import StopChecking from './StopChecking'

// Each read of the operations takes the next answer from opsAnswers. An
// answer that is a promise holds the read open.
let opsAnswers: unknown[] = []
let dismissReply: () => unknown = () => ({ ok: false, msg: 'not served' })

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(async (path: string) => path === '/api/rhea/ops/dismiss' ? dismissReply() : { ok: false, msg: 'not served' }),
  getJSON: vi.fn(async (path: string) => path === '/api/rhea/ops' && opsAnswers.length > 0 ? opsAnswers.shift() : { ok: false, msg: 'not served' })
}))

const ethID = 60
const usdcEthID = 60001
const T0 = '2026-12-16T12:00:00Z'
const NOW = Date.parse(T0)
const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

const op = (over: Partial<LendingOp> = {}): LendingOp => ({
  id: 'op1', kind: 'supply', state: 'DELIVERY_UNRESOLVED', outcome: 'active', canDismiss: true, tokenID: 'usdc', walletAssetID: usdcEthID,
  walletAtoms: '500000000', createdAt: new Date(NOW - 4 * 86_400_000).toISOString(), ...over
})
const list = (...ops: LendingOp[]) => ({ ok: true, ops })
const confirmed = { ok: true, op: op({ outcome: 'dismissed', canDismiss: false, dismissal: { at: T0 } }) }
const refused = { ok: false, msg: 'no proof that this supply cannot open an account' }
const lost = { ok: false, errMsg: 'HTTP 502' }
const dismissCalls = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/ops/dismiss').length

// The returns the server can record for a supply (returnedTo).
const AM_RETURN = { party: 'accountManager', account: 'multica.near', amount: '99095812' }
const VER_RETURN = { party: 'verifier', account: 'intents.near', amount: '2500000' }
const AM_TEXT = "Caribou's records show 99.09 USDC of it was sent back to multica.near, the lending service's account, which RHEA Finance runs. Caribou can't move money out of that account."
const VER_TEXT = "Caribou's records show 2.50 USDC of it was sent back to intents.near, the swap service's account. The swap service may still return it to your wallet."

// showOps makes the operations the list the store holds, read fresh, with
// the market known, so the confirmation opens on them.
async function showOps (...ops: LendingOp[]) {
  opsAnswers = [list(...ops)]
  lending.known = { markets: [{ tokenID: 'usdc', fiatTicker: 'USDC' }] } as unknown as LendingSummary
  await act(async () => { await lending.freshOps() })
}

function held<T> (): { p: Promise<T>, settle: (v: T) => void } {
  let settle!: (v: T) => void
  const p = new Promise<T>(resolve => { settle = resolve })
  return { p, settle }
}

beforeAll(async () => {
  await loadLocale('en-US', 'stop-checking-desktop-test', true)
})

beforeEach(async () => {
  vi.mocked(getJSON).mockClear()
  vi.mocked(postJSON).mockClear()
  resetApp()
  app.user = makeUser([
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
    makeAsset(usdcEthID, 'usdc.eth', {
      name: 'USDC',
      unitInfo: makeUnitInfo('USDC', 1e6),
      assetClass: 'Cash',
      wallet: makeWallet(usdcEthID, { balance: bal(0) }),
      token: { networkID: ethID, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
    } as Partial<SupportedAsset>)
  ], { [ethID]: 3000, [usdcEthID]: 1 })
  app.prepareTickerAssets()
  opsAnswers = [list(op())]
  lending.inUse = true
  lending.loadOps()
  await vi.waitFor(() => expect(lending.ops).not.toBeNull())
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

const closes = () => vi.mocked(app.setForm).mock.calls.filter(c => c[0].form === '').length

beforeEach(() => {
  app.setForm = vi.fn()
})

// press clicks "Stop checking" and lets the call and the read end.
async function press (reply: unknown, fresh: unknown) {
  dismissReply = () => reply
  opsAnswers = [fresh]
  render(<StopChecking opID='op1' />)
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Stop checking' })) })
}

describe('the desktop confirmation to stop checking', () => {
  it('names the operation and asks, with no password', () => {
    render(<StopChecking opID='op1' />)
    expect(screen.getByText('Stop checking on this transfer?')).toBeInTheDocument()
    expect(screen.getByText('Lending $500.00')).toBeInTheDocument()
    expect(screen.getByText(/^USDC on Ethereum · started /)).toBeInTheDocument()
    expect(screen.getByText(/^This moves no money\. Caribou stops checking on this transfer for good/)).toBeInTheDocument()
    expect(document.querySelector('input[type=password]')).toBeNull()
  })

  it('says under the operation where the records show the money was sent, as the store holds it now', async () => {
    await showOps(op({ tokenDecimals: 6, returnedTo: AM_RETURN }))
    // The desktop closes through app.setForm.
    render(<StopChecking opID='op1' />)
    expect(screen.getByText(AM_TEXT)).toBeInTheDocument()
    // The record changes while it is open: the line follows it.
    await showOps(op({ tokenDecimals: 6, returnedTo: VER_RETURN }))
    expect(screen.getByText(VER_TEXT)).toBeInTheDocument()
    expect(screen.queryByText(/RHEA Finance/)).toBeNull()
    await showOps(op({ tokenDecimals: 6 }))
    expect(screen.queryByText(/records show/)).toBeNull()
    expect(screen.getByText(/^This moves no money\./)).toBeInTheDocument()
  })

  it('gives the start time to the second, and a reference when two transfers read the same', async () => {
    await showOps(op({ id: 'op1aaaa' }), op({ id: 'op2bbbb' }))
    // The desktop closes through app.setForm.
    render(<StopChecking opID='op1aaaa' />)
    expect(screen.getByText(/^USDC on Ethereum · started \w{3} \d+, \d{4}, \d+:\d\d:\d\d [AP]M · reference op1aaa$/)).toBeInTheDocument()
  })

  it('offers "Keep checking" only before the press: while the call is out it reads "Close", and closing sends nothing more', async () => {
    const answer = held<unknown>()
    dismissReply = () => answer.p
    // The desktop closes through app.setForm.
    render(<StopChecking opID='op1' />)
    fireEvent.click(screen.getByRole('button', { name: 'Stop checking' }))
    expect(screen.queryByRole('button', { name: 'Keep checking' })).toBeNull()
    expect(screen.getByText("Closing this won't cancel the request.")).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(closes()).toBe(1)
    expect(dismissCalls()).toBe(1)
    await act(async () => { answer.settle(refused) })
  })

  it('closes at once on a confirmed dismissal, without waiting for the fresh read', async () => {
    const read = held<unknown>()
    dismissReply = () => confirmed
    opsAnswers = [read.p]
    // The desktop closes through app.setForm.
    render(<StopChecking opID='op1' />)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Stop checking' })) })
    await vi.waitFor(() => expect(closes()).toBe(1))
    await act(async () => { read.settle(list(op())) })
  })

  it('sends nothing on "Keep checking"', () => {
    render(<StopChecking opID='op1' />)
    fireEvent.click(screen.getByRole('button', { name: 'Keep checking' }))
    expect(closes()).toBe(1)
    expect(dismissCalls()).toBe(0)
  })

  it('closes on a confirmed dismissal', async () => {
    await press(confirmed, { ok: false, msg: 'down' })
    await vi.waitFor(() => expect(closes()).toBe(1))
    expect(dismissCalls()).toBe(1)
  })

  it('stays when the transfer settled while it was open', async () => {
    // The card says how long ago the transfer started, so the clock is held.
    vi.useFakeTimers({ toFake: ['Date'], now: NOW })
    await press(refused, list(op({ outcome: 'done', state: 'SUPPLIED', canDismiss: false, supplied: '494000000', tokenDecimals: 6 })))
    await screen.findByText('This transfer settled while this was open.')
    expect(screen.getByText(/^You (lent|put in) \$\d+\.\d\d 4 days ago\.$/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Stop checking' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(closes()).toBe(1)
  })

  it('stays with the server\'s message in small print after a refusal', async () => {
    await press(refused, list(op()))
    await screen.findByText("Caribou couldn't stop checking on this transfer.")
    expect(screen.getByText(refused.msg).className).toContain('fs12')
    expect(screen.getByRole('button', { name: 'Close' })).toBeInTheDocument()
    expect(screen.queryByText(/still being checked|try again later/)).toBeNull()
  })

  it('stays unsure after no answer', async () => {
    await press(lost, list(op()))
    await screen.findByText("Caribou couldn't confirm whether it stopped checking. Look at this transfer in Earn in a moment.")
    expect(screen.getByRole('button', { name: 'Close' })).toBeInTheDocument()
  })

  it('sends one call for two presses, and keeps the outcome when closed during the call', async () => {
    const answer = held<unknown>()
    dismissReply = () => answer.p
    opsAnswers = [list(op())]
    const first = render(<StopChecking opID='op1' />)
    const go = screen.getByRole('button', { name: 'Stop checking' })
    fireEvent.click(go)
    fireEvent.click(go)
    expect((go as HTMLButtonElement).disabled).toBe(true)
    first.unmount()
    render(<StopChecking opID='op1' />)
    // Opened again, it joins the call under way.
    expect((screen.getByRole('button', { name: /Stop checking$/ }) as HTMLButtonElement).disabled).toBe(true)
    await act(async () => { answer.settle(refused) })
    await screen.findByText("Caribou couldn't stop checking on this transfer.")
    expect(dismissCalls()).toBe(1)
  })
})
