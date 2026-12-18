import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { getJSON, postJSON } from '@caribou/shared/http'
import app from '@caribou/shared/application'
import { englishStrings, loadTestLocale, resetApp } from '@caribou/shared/testUtils'
import { resetLocale } from '@caribou/shared/intl'
import Settings from './Settings'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

beforeEach(() => {
  resetApp()
})

afterEach(() => {
  cleanup()
  vi.mocked(postJSON).mockReset()
  vi.mocked(getJSON).mockReset()
})

describe('Settings > SeedRow', () => {
  it('exports the seed once even on a rapid double submit', async () => {
    let resolveFn: (v: any) => void
    vi.mocked(postJSON).mockReturnValue(new Promise(resolve => { resolveFn = resolve }))
    render(<Settings />)

    // The password form is collapsed until the row button expands it. Once
    // open, the row button reads Cancel, so the reveal-seed name uniquely
    // matches the form's submit button.
    fireEvent.click(screen.getByRole('button', { name: /reveal seed/i }))
    fireEvent.change(screen.getByPlaceholderText('Password'), { target: { value: 'hunter2' } })
    const form = screen.getByRole('button', { name: /reveal seed/i }).closest('form')!
    fireEvent.submit(form)
    fireEvent.submit(form)

    expect(postJSON).toHaveBeenCalledTimes(1)

    resolveFn!({ ok: true, seed: 'abandon abandon abandon' })
    await screen.findByText('abandon abandon abandon')
  })
})

describe('Settings > ThemeRow', () => {
  afterEach(() => {
    delete document.body.dataset.theme
    window.localStorage.removeItem('theme')
    document.querySelector('link[rel="icon"]')?.remove()
  })

  it('applies and persists a picked theme', () => {
    const fav = document.createElement('link')
    fav.rel = 'icon'
    fav.href = '/img/favicon-brown.png?v=abc123'
    document.head.appendChild(fav)

    render(<Settings />)
    const cool = screen.getByRole('button', { name: /cool/i })
    expect(cool.getAttribute('aria-pressed')).toBe('false')

    fireEvent.click(cool)
    expect(document.body.dataset.theme).toBe('cool')
    expect(JSON.parse(window.localStorage.getItem('theme')!)).toBe('cool')
    expect(cool.getAttribute('aria-pressed')).toBe('true')
    expect(fav.href).toContain('/img/favicon-blue.png?v=abc123')

    fireEvent.click(screen.getByRole('button', { name: /warm/i }))
    expect(fav.href).toContain('/img/favicon-brown.png?v=abc123')
  })

  it('labels each theme, reading the label at render', async () => {
    const { rerender } = render(<Settings />)
    const labels = () => Array.from(document.querySelectorAll('.theme-swatch')).map(b => [b.getAttribute('data-theme'), b.textContent])
    expect(labels()).toEqual([['warm', 'Warm'], ['cool', 'Cool'], ['light', 'Light']])
    await loadTestLocale({ Warm: 'Warmton', Cool: 'Kühl', Light: 'Hell' }, 'de-DE')
    try {
      rerender(<Settings />)
      expect(labels()).toEqual([['warm', 'Warmton'], ['cool', 'Kühl'], ['light', 'Hell']])
    } finally {
      resetLocale()
    }
  })

  it('falls back to warm for an unknown stored theme', () => {
    window.localStorage.setItem('theme', JSON.stringify('neon'))
    render(<Settings />)
    expect(screen.getByRole('button', { name: /warm/i }).getAttribute('aria-pressed')).toBe('true')
  })
})

describe('Settings > SendPasswordRow', () => {
  it('reverts the optimistic toggle when the save request fails', async () => {
    app.appSettings.sendRequiresPassword = false
    vi.mocked(postJSON).mockResolvedValue({ ok: false, errMsg: 'save failed' })
    render(<Settings />)

    const toggle = screen.getByLabelText(/require password to send/i) as HTMLInputElement
    expect(toggle.checked).toBe(false)

    fireEvent.click(toggle)
    await waitFor(() => expect(toggle.checked).toBe(false))
    expect(await screen.findByText('save failed')).toBeDefined()
    expect(app.appSettings.sendRequiresPassword).toBe(false)
  })

  it('asks for the password to turn it off and stays on until accepted', async () => {
    app.appSettings.sendRequiresPassword = true
    vi.mocked(postJSON).mockResolvedValueOnce({ ok: false, errMsg: 'wrong password' }).mockResolvedValueOnce({ ok: true })
    render(<Settings />)

    const toggle = screen.getByLabelText(/require password to send/i) as HTMLInputElement
    fireEvent.click(toggle)
    expect(postJSON).not.toHaveBeenCalled()
    expect(toggle.checked).toBe(true)

    const enter = (pw: string) => {
      const input = screen.getByPlaceholderText('Current password')
      fireEvent.change(input, { target: { value: pw } })
      fireEvent.submit(input.closest('form')!)
    }
    enter('wrong')
    expect(await screen.findByText('wrong password')).toBeDefined()
    expect(toggle.checked).toBe(true)
    expect(app.appSettings.sendRequiresPassword).toBe(true)

    // The password field renders until the change is accepted.
    expect(screen.getByPlaceholderText('Current password')).toBeTruthy()
    enter('hunter22')
    await waitFor(() => expect(toggle.checked).toBe(false))
    expect(postJSON).toHaveBeenLastCalledWith('/api/setsendrequirespassword', { require: false, pass: 'hunter22' })
    expect(app.appSettings.sendRequiresPassword).toBe(false)
    expect(screen.queryByPlaceholderText('Current password')).toBeNull()
  })
})

describe('Settings > PasswordRow', () => {
  it('rejects mismatched new passwords without calling the API', async () => {
    render(<Settings />)

    fireEvent.click(screen.getByRole('button', { name: 'Change' }))
    fireEvent.change(screen.getByPlaceholderText('Current password'), { target: { value: 'hunter2' } })
    fireEvent.change(screen.getByPlaceholderText('New password'), { target: { value: 'hunter33' } })
    fireEvent.change(screen.getByPlaceholderText('New password again'), { target: { value: 'hunter44' } })
    fireEvent.submit(screen.getByRole('button', { name: /change password/i }).closest('form')!)

    expect(await screen.findByText('Passwords do not match.')).toBeDefined()
    expect(postJSON).not.toHaveBeenCalled()
  })

  it('collapses the form and reports success on a completed change', async () => {
    vi.mocked(postJSON).mockResolvedValue({ ok: true })
    // The refresh after the change answers with the installed language, so
    // no dictionary load starts.
    app.lang = 'en-US'
    vi.mocked(getJSON).mockResolvedValue({ ok: true, user: null, inited: true, lang: 'en-US', langs: ['en-US'] })
    render(<Settings />)

    fireEvent.click(screen.getByRole('button', { name: 'Change' }))
    fireEvent.change(screen.getByPlaceholderText('Current password'), { target: { value: 'hunter2' } })
    fireEvent.change(screen.getByPlaceholderText('New password'), { target: { value: 'hunter33' } })
    fireEvent.change(screen.getByPlaceholderText('New password again'), { target: { value: 'hunter33' } })
    // The form renders until the change completes.
    expect(screen.getByPlaceholderText('Current password')).toBeTruthy()
    fireEvent.submit(screen.getByRole('button', { name: /change password/i }).closest('form')!)

    expect(await screen.findByText('Password changed.')).toBeDefined()
    expect(postJSON).toHaveBeenCalledWith('/api/changeapppass', { appPW: 'hunter2', newAppPW: 'hunter33' })
    expect(screen.queryByPlaceholderText('Current password')).toBeNull()
  })

  it('refuses a new password shorter than eight characters', () => {
    render(<Settings />)

    fireEvent.click(screen.getByRole('button', { name: 'Change' }))
    fireEvent.change(screen.getByPlaceholderText('Current password'), { target: { value: 'hunter2' } })
    fireEvent.change(screen.getByPlaceholderText('New password'), { target: { value: 'short12' } })
    fireEvent.change(screen.getByPlaceholderText('New password again'), { target: { value: 'short12' } })

    expect(screen.getByText('password_min_length')).toBeDefined()
    const button = screen.getByRole('button', { name: /change password/i }) as HTMLButtonElement
    expect(button.disabled).toBe(true)
    fireEvent.submit(button.closest('form')!)
    expect(postJSON).not.toHaveBeenCalled()
  })
})

describe('Settings > AutoLockRow', () => {
  it('saves the picked time and reverts when the save fails', async () => {
    vi.mocked(postJSON).mockResolvedValueOnce({ ok: true }).mockResolvedValueOnce({ ok: false, errMsg: 'save failed' })
    render(<Settings />)

    const select = screen.getByLabelText('Auto-lock') as HTMLSelectElement
    expect(select.value).toBe('0')
    fireEvent.change(select, { target: { value: '30' } })
    await waitFor(() => expect(app.appSettings.autoLockMinutes).toBe(30))
    expect(postJSON).toHaveBeenLastCalledWith('/api/setautolock', { minutes: 30 })

    fireEvent.change(select, { target: { value: '0' } })
    expect(await screen.findByText('save failed')).toBeDefined()
    expect(select.value).toBe('30')
    expect(app.appSettings.autoLockMinutes).toBe(30)
  })
})

describe('Settings > AutoLockRow wording', () => {
  // The wording assertions read the shipped English dictionary.
  beforeAll(async () => {
    await loadTestLocale(englishStrings())
  })

  afterAll(() => {
    resetLocale()
  })

  // optionTexts lists the auto-lock choices as shown.
  const optionTexts = () => Array.from((screen.getByLabelText('Auto-lock') as HTMLSelectElement).options).map(o => o.textContent)

  // A time set through the API joins the preset list, so 1 and 2 minutes can
  // show; 0 is Never.
  it('words a time of 1 minute and of 2 minutes', () => {
    app.appSettings.autoLockMinutes = 1
    render(<Settings />)
    expect(optionTexts()).toEqual(['Never', '15 minutes', '30 minutes', '60 minutes', '1 minute'])
    cleanup()
    app.appSettings.autoLockMinutes = 2
    render(<Settings />)
    expect(optionTexts()).toEqual(['Never', '15 minutes', '30 minutes', '60 minutes', '2 minutes'])
  })
})
