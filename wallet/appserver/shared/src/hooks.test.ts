import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { postJSON } from './http'
import { alertRepeatMS, alertSpanMS, useAlertWallets, useFlash } from './hooks'

vi.mock('./http', () => ({ postJSON: vi.fn(async () => ({ ok: true })) }))

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
  vi.mocked(postJSON).mockClear()
})

describe('useFlash', () => {
  it('turns on, then resets after the duration', () => {
    const { result } = renderHook(() => useFlash(1500))
    expect(result.current[0]).toBe(false)

    act(() => result.current[1]())
    expect(result.current[0]).toBe(true)

    act(() => { vi.advanceTimersByTime(1500) })
    expect(result.current[0]).toBe(false)
  })

  it('restarts the window on a re-flash', () => {
    const { result } = renderHook(() => useFlash(1500))
    act(() => result.current[1]())
    act(() => { vi.advanceTimersByTime(1000) })
    act(() => result.current[1]())
    act(() => { vi.advanceTimersByTime(1000) })
    expect(result.current[0]).toBe(true)
    act(() => { vi.advanceTimersByTime(500) })
    expect(result.current[0]).toBe(false)
  })

  it('clears immediately and cancels the pending reset', () => {
    const { result } = renderHook(() => useFlash(1500))
    act(() => result.current[1]())
    act(() => result.current[2]())
    expect(result.current[0]).toBe(false)
    // No stray timer left behind.
    expect(vi.getTimerCount()).toBe(0)
  })

  it('cancels the pending reset on unmount', () => {
    const { result, unmount } = renderHook(() => useFlash(1500))
    act(() => result.current[1]())
    unmount()
    expect(vi.getTimerCount()).toBe(0)
  })
})

describe('useAlertWallets', () => {
  // alerted lists the asset IDs alerted so far, in order.
  const alerted = () => vi.mocked(postJSON).mock.calls.map(([addr, data]) => {
    expect(addr).toBe('/api/alertwallet')
    return (data as { assetID: number }).assetID
  })

  it('alerts every asset when the view opens, then at the repeat interval', () => {
    renderHook(() => useAlertWallets([60, 966]))
    expect(alerted()).toEqual([60, 966])
    act(() => { vi.advanceTimersByTime(alertRepeatMS - 1) })
    expect(alerted()).toHaveLength(2)
    act(() => { vi.advanceTimersByTime(1) })
    expect(alerted()).toEqual([60, 966, 60, 966])
  })

  it('stops alerting once the span has passed since the view opened', () => {
    renderHook(() => useAlertWallets([60]))
    act(() => { vi.advanceTimersByTime(alertSpanMS) })
    // The alert when the view opens, plus one per repeat that falls strictly
    // inside the span. The repeat at the span's end stops instead.
    const sent = 1 + Math.ceil(alertSpanMS / alertRepeatMS) - 1
    expect(sent).toBe(15)
    expect(alerted()).toHaveLength(sent)
    expect(vi.getTimerCount()).toBe(0)
    act(() => { vi.advanceTimersByTime(4 * alertSpanMS) })
    expect(alerted()).toHaveLength(sent)
  })

  it('starts over when the set of assets changes', () => {
    const { rerender } = renderHook(({ ids }) => useAlertWallets(ids), { initialProps: { ids: [60] } })
    act(() => { vi.advanceTimersByTime(alertSpanMS) })
    vi.mocked(postJSON).mockClear()
    rerender({ ids: [966] })
    expect(alerted()).toEqual([966])
    act(() => { vi.advanceTimersByTime(alertRepeatMS) })
    expect(alerted()).toEqual([966, 966])
  })

  it('does not alert again for the same assets in a new array', () => {
    const { rerender } = renderHook(({ ids }) => useAlertWallets(ids), { initialProps: { ids: [60] } })
    rerender({ ids: [60] })
    expect(alerted()).toEqual([60])
  })

  it('sends nothing without assets', () => {
    renderHook(() => useAlertWallets([]))
    act(() => { vi.advanceTimersByTime(alertRepeatMS) })
    expect(alerted()).toEqual([])
    expect(vi.getTimerCount()).toBe(0)
  })

  it('stops on unmount', () => {
    const { unmount } = renderHook(() => useAlertWallets([60]))
    unmount()
    expect(vi.getTimerCount()).toBe(0)
  })
})
