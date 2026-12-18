import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import { englishStrings, loadTestLocale, resetApp } from '@caribou/shared/testUtils'
import Settings from './Settings'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

beforeEach(() => {
  resetApp()
})

afterEach(() => {
  cleanup()
  vi.mocked(postJSON).mockReset()
})

const toggle = () => screen.getByRole('switch', { name: /require password to send/i })

describe('Settings > SendPasswordRow', () => {
  it('asks for the password to turn it off and stays on until accepted', async () => {
    app.appSettings.sendRequiresPassword = true
    vi.mocked(postJSON).mockResolvedValueOnce({ ok: false, errMsg: 'wrong password' }).mockResolvedValueOnce({ ok: true })
    render(<Settings />)

    fireEvent.click(toggle())
    expect(postJSON).not.toHaveBeenCalled()
    expect(toggle().getAttribute('aria-checked')).toBe('true')

    const enter = (pw: string) => {
      fireEvent.change(screen.getByLabelText('Current password'), { target: { value: pw } })
      fireEvent.click(screen.getByRole('button', { name: 'Turn off' }))
    }
    enter('wrong')
    expect(await screen.findByText('wrong password')).toBeDefined()
    expect(toggle().getAttribute('aria-checked')).toBe('true')

    enter('hunter22')
    await waitFor(() => expect(toggle().getAttribute('aria-checked')).toBe('false'))
    expect(postJSON).toHaveBeenLastCalledWith('/api/setsendrequirespassword', { require: false, pass: 'hunter22' })
    expect(app.appSettings.sendRequiresPassword).toBe(false)
    expect(screen.queryByLabelText('Current password')).toBeNull()
  })
})

// The two lock rows both take no arguments: the gate asks again on return,
// eviction clears the keys from memory.
describe('Settings > lock rows', () => {
  beforeAll(async () => {
    await loadTestLocale(englishStrings())
  })

  beforeEach(() => {
    window.caribou = {
      biometricAvailable: () => false,
      canGate: () => true,
      biometricEnrolled: () => false,
      enrollBiometrics: vi.fn(),
      disableBiometrics: vi.fn(),
      getLockConfig: () => JSON.stringify({ gateMin: 10, evictMin: 60 }),
      setLockConfig: vi.fn()
    }
  })

  afterEach(() => {
    delete window.caribou
  })

  // rowDesc is the description under the setting row with this title.
  const rowDesc = (title: string) => screen.getByText(title, { selector: '.st' }).parentElement?.querySelector('.sd')?.textContent

  it('describes the gate and the key eviction each under its own row', () => {
    render(<Settings />)
    expect(rowDesc('Lock after')).toBe('Ask for biometrics or the device passcode on return.')
    expect(rowDesc('Evict keys after')).toBe('Clears keys from memory. Unlocking then needs biometrics or your password.')
  })

  // The eviction choices in whole hours read 1 hour and 2 hours; 0 is Never.
  it('words the key eviction times', () => {
    render(<Settings />)
    const select = screen.getByLabelText('Evict keys after') as HTMLSelectElement
    expect(Array.from(select.options).map(o => o.textContent)).toEqual(['30 min', '1 hour', '2 hours', 'Never'])
  })
})
