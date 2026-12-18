import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import ws from '@caribou/shared/ws'
import { resetLocale } from '@caribou/shared/intl'
import { resetApp } from '@caribou/shared/testUtils'
import { App } from './App'

// The setup wizard is real here: once it has finished, a failed state refresh
// must not hand it back to the user.
vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))
vi.mock('./components/MainFrame', () => ({ default: () => <div>main frame</div> }))

const realFetch = window.fetch

beforeEach(() => {
  resetApp()
  resetLocale()
  app.lang = undefined as any
  window.history.replaceState(null, '', '/')
  vi.spyOn(ws, 'connect').mockImplementation(() => {})
  vi.spyOn(ws, 'disconnect').mockImplementation(() => {})
  window.fetch = vi.fn(async () => new Response('{"Send":"Send (en)"}', { status: 200 })) as any
  vi.mocked(postJSON).mockResolvedValue({ ok: true, mnemonic: '' })
})

afterEach(() => {
  window.fetch = realFetch
  cleanup()
  vi.restoreAllMocks()
  vi.mocked(getJSON).mockReset()
  vi.mocked(postJSON).mockReset()
})

describe('App setup', () => {
  it('shows the failure screen, not the wizard, when the refresh after a restore fails', async () => {
    let user: any = { ok: true, inited: false, termsAccepted: true, user: null, lang: 'en-US', langs: ['en-US'] }
    vi.mocked(getJSON).mockImplementation(async (addr: string) => addr === '/api/user' ? user : { ok: true, revision: '' })
    render(<App />)

    fireEvent.click(await screen.findByRole('button', { name: 'Yes' }))
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'abandon '.repeat(11) + 'about' } })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Recover' })) })

    const [pw, pw2] = screen.getAllByPlaceholderText(/password/i)
    fireEvent.change(pw, { target: { value: 'hunter2hunter2' } })
    fireEvent.change(pw2, { target: { value: 'hunter2hunter2' } })
    user = { ok: false, errMsg: 'HTTP 500' }
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Submit' })) })

    const retry = screen.getByRole('button', { name: 'Retry' })
    expect(vi.mocked(postJSON).mock.calls.filter(([addr]) => addr === '/api/init')).toHaveLength(1)
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(screen.queryAllByPlaceholderText(/password/i)).toHaveLength(0)

    const realLocation = window.location
    const reload = vi.fn()
    Object.defineProperty(window, 'location', { configurable: true, value: { ...realLocation, reload } })
    try {
      fireEvent.click(retry)
      expect(reload).toHaveBeenCalledTimes(1)
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: realLocation })
    }
  })
})
