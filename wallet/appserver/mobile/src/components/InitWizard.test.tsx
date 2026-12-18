import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { postJSON } from '@caribou/shared/http'
import { englishStrings, loadTestLocale, resetApp } from '@caribou/shared/testUtils'
import InitWizard from './InitWizard'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn(), getJSON: vi.fn() }))

const mnemonic = Array.from({ length: 15 }, (_, i) => `word${i + 1}`).join(' ')

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

beforeEach(() => {
  resetApp()
  vi.mocked(postJSON).mockImplementation(async (path: string) => path === '/api/init' ? { ok: true, mnemonic } : { ok: false })
})

afterEach(() => {
  cleanup()
  vi.mocked(postJSON).mockReset()
})

describe('InitWizard seed backup', () => {
  // The explanation and the checkbox both take the word count; the checkbox
  // is the holder's statement that the words are written down.
  it('explains the backup above the words and confirms it in the checkbox', async () => {
    render(<InitWizard setInited={vi.fn()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Create a new wallet' }))
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'hunter22hunter22' } })
    fireEvent.change(screen.getByLabelText('Confirm password'), { target: { value: 'hunter22hunter22' } })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Continue' })) })
    expect(screen.getByText('Write down your seed')).toBeDefined()
    expect(screen.getByText('These 15 words restore your wallet if this device is lost. Write them on paper, in order.').tagName).toBe('P')
    const check = screen.getByRole('checkbox', { name: 'I have written down all 15 words in order.' })
    expect(check.getAttribute('aria-checked')).toBe('false')
  })
})

describe('InitWizard seed entry', () => {
  // No count shows until a word is typed.
  it('counts the words typed', () => {
    render(<InitWizard setInited={vi.fn()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Restore from seed' }))
    const seed = screen.getByLabelText('Recovery seed')
    expect(screen.queryByText(/^0 words?$/)).toBeNull()
    fireEvent.change(seed, { target: { value: 'abandon' } })
    expect(screen.getByText('1 word')).toBeDefined()
    fireEvent.change(seed, { target: { value: 'abandon ability' } })
    expect(screen.getByText('2 words')).toBeDefined()
  })
})
