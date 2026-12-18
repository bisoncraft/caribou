import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { ChangeEvent } from 'react'
import app from './application'
import { postJSON } from './http'
import { englishStrings, loadTestLocale, makeAsset, makeSyncStatus, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'
import { SupportedAsset, traitReceiverLister } from './registry'
import { useSendForm } from './useSendForm'

vi.mock('./http', () => ({ postJSON: vi.fn() }))

function typed (v: string) {
  return { target: { value: v } } as ChangeEvent<HTMLInputElement>
}

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

beforeEach(() => {
  vi.useFakeTimers()
  resetApp()
  app.user = makeUser([
    makeAsset(0, 'btc', {
      unitInfo: makeUnitInfo('BTC'),
      wallet: makeWallet(0, { balance: { available: 5e7, immature: 0, locked: 0, stamp: '', other: {} } })
    })
  ])
  app.prepareTickerAssets()
})

afterEach(() => {
  vi.useRealTimers()
  vi.mocked(postJSON).mockReset()
  resetApp()
})

describe('useSendForm submit', () => {
  // The sending state only takes effect on the next render, so two commits
  // landing in the same tick must still post one send.
  it('posts once for two synchronous submits', async () => {
    let release: (v: unknown) => void = () => {}
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      switch (path) {
        case '/api/validateaddress': return { ok: true }
        case '/api/txfee': return { ok: true, validaddress: true, txfee: 1000, feeRate: 10 }
        case '/api/send': return new Promise(resolve => { release = resolve })
      }
      return { ok: false }
    })
    const onSent = vi.fn()
    const { result } = renderHook(() => useSendForm({ ticker: 'BTC', onSent }))
    expect(result.current.variant?.assetID).toBe(0)

    act(() => result.current.setAddress('bcrt1qexample'))
    await act(async () => { vi.advanceTimersByTime(350) })
    act(() => result.current.amountChanged(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    expect(result.current.canSubmit).toBe(true)

    await act(async () => {
      result.current.submit()
      result.current.submit()
    })
    const sends = vi.mocked(postJSON).mock.calls.filter(([path]) => path === '/api/send')
    expect(sends).toHaveLength(1)

    await act(async () => { release({ ok: true }) })
    expect(onSent).toHaveBeenCalledTimes(1)
  })
})

describe('useSendForm address receivers', () => {
  const zecID = 133

  beforeEach(() => {
    app.user = makeUser([
      makeAsset(zecID, 'zec', {
        unitInfo: makeUnitInfo('ZEC'),
        wallet: makeWallet(zecID, {
          traits: traitReceiverLister,
          syncStatus: makeSyncStatus({ blocks: 200 }),
          balance: { available: 5e7, immature: 0, locked: 0, stamp: '', other: {} }
        })
      })
    ])
    app.prepareTickerAssets()
  })

  async function enterAddress (result: { current: ReturnType<typeof useSendForm> }, addr: string) {
    act(() => result.current.setAddress(addr))
    await act(async () => { vi.advanceTimersByTime(350) })
  }

  it('shows the wallet reason for a refused address', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      switch (path) {
        case '/api/validateaddress': return { ok: false }
        case '/api/addressreceivers': return { ok: false, msg: 'not an address this wallet pays: a TEX address' }
      }
      return { ok: false }
    })
    const { result } = renderHook(() => useSendForm({ ticker: 'ZEC', onSent: vi.fn() }))
    await enterAddress(result, 'tex1abc')
    expect(result.current.addrValid).toBe(false)
    expect(result.current.addrReason).toBe('Not an address this wallet pays: a TEX address')
    expect(result.current.recipientNote).toBe('')
    expect(result.current.receiversPending).toBe(false)
  })

  it('says an address with receivers past its expiry has expired', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      switch (path) {
        case '/api/validateaddress': return { ok: false }
        case '/api/addressreceivers':
          return { ok: true, receivers: [{ kind: 'shielded', pool: 'Ironwood', address: 'u1o', preferred: true }], expiryHeight: 150 }
      }
      return { ok: false }
    })
    const { result } = renderHook(() => useSendForm({ ticker: 'ZEC', onSent: vi.fn() }))
    await enterAddress(result, 'u1expiring')
    expect(result.current.addrReason).toBe('This address has expired. Ask the recipient for a new one.')
  })

  it('notes a public payment to a transparent or Sapling receiver, and clears the note when the address changes', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
      switch (path) {
        case '/api/validateaddress': return { ok: true }
        case '/api/addressreceivers':
          switch (body.addr) {
            case 't1abc': return { ok: true, receivers: [{ kind: 'transparent', pool: 'Transparent', address: 't1abc', preferred: true }] }
            case 'zs1abc': return { ok: true, receivers: [{ kind: 'shielded', pool: 'Sapling', address: 'zs1abc', preferred: true }] }
          }
          return { ok: true, receivers: [{ kind: 'shielded', pool: 'Ironwood', address: 'u1o', preferred: true }] }
      }
      return { ok: false }
    })
    const { result } = renderHook(() => useSendForm({ ticker: 'ZEC', onSent: vi.fn() }))
    await enterAddress(result, 't1abc')
    expect(result.current.addrValid).toBe(true)
    expect(result.current.recipientNote).toBe('This is a transparent address. The amount and this address will be public on the blockchain.')
    expect(result.current.addrReason).toBe('')

    await enterAddress(result, 'zs1abc')
    expect(result.current.recipientNote).toBe('This is an older shielded address. The amount of this payment will be public on the blockchain.')

    await enterAddress(result, 'u1shielded')
    expect(result.current.recipientNote).toBe('')
  })

  it('holds the send until the receivers of the address are known', async () => {
    let answer: (v: unknown) => void = () => {}
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      switch (path) {
        case '/api/validateaddress': return { ok: true }
        case '/api/addressreceivers':
          return await new Promise(resolve => { answer = resolve })
        case '/api/txfee': return { ok: true, validaddress: true, txfee: 10, feeRate: 1 }
      }
      return { ok: false }
    })
    const { result } = renderHook(() => useSendForm({ ticker: 'ZEC', onSent: vi.fn() }))
    act(() => result.current.setAddress('t1abc'))
    expect(result.current.receiversPending).toBe(true)
    await act(async () => { vi.advanceTimersByTime(350) })
    act(() => result.current.amountChanged(typed('0.1')))
    await act(async () => { vi.advanceTimersByTime(350) })
    expect(result.current.addrValid).toBe(true)
    expect(result.current.feeKnown).toBe(true)
    expect(result.current.receiversPending).toBe(true)
    expect(result.current.canSubmit).toBe(false)

    await act(async () => { answer({ ok: true, receivers: [{ kind: 'transparent', pool: 'Transparent', address: 't1abc', preferred: true }] }) })
    expect(result.current.receiversPending).toBe(false)
    expect(result.current.recipientNote).not.toBe('')
    expect(result.current.canSubmit).toBe(true)
  })

  it('does not ask a wallet that does not list receivers', async () => {
    app.user!.assets[zecID].wallet.traits = 0
    vi.mocked(postJSON).mockResolvedValue({ ok: false })
    const { result } = renderHook(() => useSendForm({ ticker: 'ZEC', onSent: vi.fn() }))
    await enterAddress(result, 'whatever')
    expect(result.current.addrValid).toBe(false)
    expect(result.current.addrReason).toBe('')
    expect(vi.mocked(postJSON).mock.calls.some(([path]) => path === '/api/addressreceivers')).toBe(false)
  })
})

// A token's network fee is paid in its network's coin, so a failed estimate
// for a token says that coin cannot cover the fee alone, not a swap and its
// fee.
describe('useSendForm fee estimate', () => {
  const ethID = 60
  const usdcID = 60003

  beforeEach(() => {
    app.user = makeUser([
      makeAsset(ethID, 'eth', { unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID) }),
      makeAsset(usdcID, 'usdc.eth', {
        unitInfo: makeUnitInfo('USDC', 1e6),
        wallet: makeWallet(usdcID, { balance: { available: 500e6, immature: 0, locked: 0, stamp: '', other: {} } }),
        token: { networkID: ethID, name: 'USD Coin', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
      } as Partial<SupportedAsset>)
    ])
    app.prepareTickerAssets()
  })

  it('says the network coin cannot cover the fee of a token send', async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      switch (path) {
        case '/api/validateaddress': return { ok: true }
        case '/api/txfee': return { ok: false, msg: 'insufficient funds for gas' }
      }
      return { ok: false }
    })
    const { result } = renderHook(() => useSendForm({ ticker: 'USDC', onSent: vi.fn() }))
    expect(result.current.variant?.assetID).toBe(usdcID)
    act(() => result.current.setAddress('0xrecipient'))
    await act(async () => { vi.advanceTimersByTime(350) })
    act(() => result.current.amountChanged(typed('10')))
    await act(async () => { vi.advanceTimersByTime(350) })
    expect(result.current.feeErr).toBe('Not enough ETH to cover the network fee.')
  })
})
