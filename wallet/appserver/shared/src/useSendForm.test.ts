import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { ChangeEvent } from 'react'
import app from './application'
import { postJSON } from './http'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from './testUtils'
import { useSendForm } from './useSendForm'

vi.mock('./http', () => ({ postJSON: vi.fn() }))

function typed (v: string) {
  return { target: { value: v } } as ChangeEvent<HTMLInputElement>
}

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
