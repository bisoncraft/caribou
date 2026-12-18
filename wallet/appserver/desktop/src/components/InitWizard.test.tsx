import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { postJSON } from '@caribou/shared/http'
import { resetLocale } from '@caribou/shared/intl'
import { englishStrings, loadTestLocale } from '@caribou/shared/testUtils'
import InitWizard from './InitWizard'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn() }))

afterEach(() => {
  cleanup()
  vi.mocked(postJSON).mockReset()
})

describe('InitWizard', () => {
  it('submits /api/init once even on a rapid double submit of the password form', async () => {
    let resolveFn: (v: any) => void
    vi.mocked(postJSON).mockReturnValue(new Promise(resolve => { resolveFn = resolve }))
    const setInited = vi.fn()
    render(<InitWizard setInited={setInited} />)

    // Skip the seed-restore prompt ("No" -> fresh wallet), landing on the
    // password form.
    fireEvent.click(screen.getByRole('button', { name: 'No' }))

    const [pw, pw2] = screen.getAllByPlaceholderText(/password/i)
    fireEvent.change(pw, { target: { value: 'hunter2hunter2' } })
    fireEvent.change(pw2, { target: { value: 'hunter2hunter2' } })

    const form = screen.getByRole('button', { name: /submit/i }).closest('form')!
    fireEvent.submit(form)
    fireEvent.submit(form)

    expect(postJSON).toHaveBeenCalledTimes(1)

    // A fresh (non-restore) wallet shows the seed backup screen before
    // finishing, so setInited() isn't called until the user acks it there.
    resolveFn!({ ok: true, mnemonic: 'abandon abandon abandon' })
    await screen.findByText(/written down my seed/i)
    expect(setInited).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: /written down my seed/i }))
    expect(setInited).toHaveBeenCalledOnce()
  })
})

describe('InitWizard seed entry', () => {
  // The wording assertions read the shipped English dictionary.
  beforeAll(async () => {
    await loadTestLocale(englishStrings())
  })

  afterAll(() => {
    resetLocale()
  })

  // At 0 the count is in the page but transparent, holding the line's height.
  it('counts the words typed', () => {
    const { container } = render(<InitWizard setInited={vi.fn()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Yes' }))
    const seed = container.querySelector('textarea')!
    expect(screen.getByText('0 words').className).toContain('o-0')
    fireEvent.change(seed, { target: { value: 'abandon' } })
    expect(screen.getByText('1 word')).toBeDefined()
    fireEvent.change(seed, { target: { value: 'abandon ability' } })
    expect(screen.getByText('2 words').className).not.toContain('o-0')
  })
})
