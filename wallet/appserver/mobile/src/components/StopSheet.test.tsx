import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { LendingOp, LendingSummary, lending } from '@caribou/shared/lending'
import { SupportedAsset } from '@caribou/shared/registry'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import StopSheet from './StopSheet'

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
  await loadLocale('en-US', 'stop-checking-phone-test', true)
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

afterEach(() => cleanup())

async function press (reply: unknown, fresh: unknown, onClose = vi.fn()) {
  dismissReply = () => reply
  opsAnswers = [fresh]
  render(<StopSheet opID='op1' onClose={onClose} />)
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Stop checking' })) })
  return onClose
}

describe('the phone sheet to stop checking', () => {
  it('names the operation and asks, with no password and no slide', () => {
    render(<StopSheet opID='op1' onClose={() => {}} />)
    expect(screen.getByRole('dialog', { name: 'Stop checking on this transfer?' })).toBeInTheDocument()
    expect(screen.getByText('Lending $500.00')).toBeInTheDocument()
    expect(screen.getByText(/^USDC on Ethereum · started /)).toBeInTheDocument()
    expect(document.querySelector('input[type=password]')).toBeNull()
    expect(document.querySelector('.slide')).toBeNull()
  })

  it('says under the operation where the records show the money was sent, as the store holds it now', async () => {
    await showOps(op({ tokenDecimals: 6, returnedTo: AM_RETURN }))
    const closer = vi.fn()
    render(<StopSheet opID='op1' onClose={closer} />)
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
    const closer = vi.fn()
    render(<StopSheet opID='op1aaaa' onClose={closer} />)
    expect(screen.getByText(/^USDC on Ethereum · started \w{3} \d+, \d{4}, \d+:\d\d:\d\d [AP]M · reference op1aaa$/)).toBeInTheDocument()
  })

  it('offers "Keep checking" only before the press: while the call is out it reads "Close", and closing sends nothing more', async () => {
    const answer = held<unknown>()
    dismissReply = () => answer.p
    const closer = vi.fn()
    render(<StopSheet opID='op1' onClose={closer} />)
    fireEvent.click(screen.getByRole('button', { name: 'Stop checking' }))
    expect(screen.queryByRole('button', { name: 'Keep checking' })).toBeNull()
    expect(screen.getByText("Closing this won't cancel the request.")).toBeInTheDocument()
    // The sheet's corner button has the same name: this is the foot's.
    fireEvent.click(screen.getAllByRole('button', { name: 'Close' }).find(b => b.classList.contains('secondary'))!)
    expect(closer.mock.calls.length).toBe(1)
    expect(dismissCalls()).toBe(1)
    await act(async () => { answer.settle(refused) })
  })

  it('closes at once on a confirmed dismissal, without waiting for the fresh read', async () => {
    const read = held<unknown>()
    dismissReply = () => confirmed
    opsAnswers = [read.p]
    const closer = vi.fn()
    render(<StopSheet opID='op1' onClose={closer} />)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Stop checking' })) })
    await vi.waitFor(() => expect(closer.mock.calls.length).toBe(1))
    await act(async () => { read.settle(list(op())) })
  })

  it('sends nothing on "Keep checking"', () => {
    const onClose = vi.fn()
    render(<StopSheet opID='op1' onClose={onClose} />)
    fireEvent.click(screen.getByRole('button', { name: 'Keep checking' }))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(dismissCalls()).toBe(0)
  })

  it('closes on a confirmed dismissal', async () => {
    const onClose = await press(confirmed, { ok: false, msg: 'down' })
    await vi.waitFor(() => expect(onClose).toHaveBeenCalledTimes(1))
  })

  it('stays when the transfer settled while it was open', async () => {
    await press(lost, list(op({ outcome: 'done', state: 'SUPPLIED', canDismiss: false, supplied: '494000000', tokenDecimals: 6 })))
    await screen.findByText('This transfer settled while this was open.')
    expect(screen.queryByRole('button', { name: 'Stop checking' })).toBeNull()
    expect(screen.getAllByRole('button', { name: 'Close' }).length).toBeGreaterThan(0)
  })

  it('stays with the server\'s message in small print after a refusal', async () => {
    await press(refused, list(op()))
    await screen.findByText("Caribou couldn't stop checking on this transfer.")
    expect(screen.getByText(refused.msg).className).toContain('fs12')
  })

  it('stays unsure after no answer', async () => {
    await press(lost, { ok: false, msg: 'down' })
    await screen.findByText("Caribou couldn't confirm whether it stopped checking. Look at this transfer in Earn in a moment.")
  })

  it('keeps the outcome when closed during the call', async () => {
    const answer = held<unknown>()
    dismissReply = () => answer.p
    opsAnswers = [{ ok: false, msg: 'down' }]
    const first = render(<StopSheet opID='op1' onClose={() => {}} />)
    fireEvent.click(screen.getByRole('button', { name: 'Stop checking' }))
    first.unmount()
    await act(async () => { answer.settle(confirmed) })
    await vi.waitFor(() => expect(lending.ops?.[0].outcome).toBe('dismissed'))
    expect(dismissCalls()).toBe(1)
  })
})
