import { act, useLayoutEffect, useRef } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import { CoreNote } from '@caribou/shared/registry'
import { postJSON } from '@caribou/shared/http'
import MainFrame from './MainFrame'

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(),
  getJSON: vi.fn(async () => ({ ok: true, swaps: [], assets: [] }))
}))

const pd = { pageParts: ['portfolio'], pageRoot: 'portfolio', data: {}, query: new URLSearchParams() }

beforeEach(() => {
  resetApp()
})

afterEach(() => {
  cleanup()
})

describe('MainFrame form-setter registration', () => {
  it('routes app.setForm() calls to the Modals overlay while mounted, and unregisters on unmount', () => {
    const { unmount } = render(<MainFrame pd={pd} />)

    act(() => {
      app.setForm({ form: 'unknown-form', data: {} })
    })
    expect(screen.getByText('Unknown form: unknown-form')).toBeDefined()

    unmount()

    // After unmount, app.setForm falls back to a no-op — must not throw or
    // resurrect a torn-down component's state setter.
    expect(() => app.setForm({ form: 'anything', data: {} })).not.toThrow()
  })
})

describe('MainFrame asset pages', () => {
  // Switcher shows an asset page and, when the ticker changes, sends a
  // history note for Bitcoin from a layout effect: after the new page has
  // rendered and before the old page's effects are cleaned up.
  function Switcher ({ ticker }: { ticker: string }) {
    const first = useRef(true)
    useLayoutEffect(() => {
      if (first.current) {
        first.current = false
        return
      }
      app.notify({ type: 'history', networks: [0] } as unknown as CoreNote)
    }, [ticker])
    return <MainFrame pd={{ pageParts: ['asset', ticker], pageRoot: 'asset', data: {}, query: new URLSearchParams() }} />
  }

  it('reads the Monero history once when the page changes from Bitcoin', async () => {
    app.user = makeUser([
      makeAsset(0, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(0) }),
      makeAsset(128, 'xmr', { name: 'Monero', unitInfo: makeUnitInfo('XMR', 1e12), wallet: makeWallet(128) })
    ])
    app.prepareTickerAssets()
    // Bitcoin reads answer; Monero reads never do, so every one started is
    // still running.
    vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => {
      if (path !== '/api/txhistory') return { ok: true }
      if (body.assetID === 128) return new Promise(() => {})
      return { ok: true, txs: [], moreAvailable: false }
    })
    let r: ReturnType<typeof render> | undefined
    await act(async () => { r = render(<Switcher ticker='BTC' />) })
    await act(async () => { r?.rerender(<Switcher ticker='XMR' />) })
    const xmrReads = vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/txhistory' && (c[1] as any).assetID === 128)
    expect(xmrReads.length).toBe(1)
  })
})
