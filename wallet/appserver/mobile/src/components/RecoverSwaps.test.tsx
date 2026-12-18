import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { postJSON } from '@caribou/shared/http'
import { englishStrings, loadTestLocale } from '@caribou/shared/testUtils'
import RecoverSwapsSheet from './RecoverSwaps'

vi.mock('@caribou/shared/http', () => ({ postJSON: vi.fn() }))

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

afterEach(() => {
  cleanup()
  vi.mocked(postJSON).mockReset()
})

async function recover (found: number) {
  vi.mocked(postJSON).mockResolvedValue({ ok: true, found })
  render(<RecoverSwapsSheet onClose={vi.fn()} />)
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Recover swaps' })) })
}

describe('mobile RecoverSwaps result', () => {
  it('counts one recovered record', async () => {
    await recover(1)
    expect(screen.getByText('Recovered 1 swap record.')).toBeDefined()
  })

  it('counts several recovered records', async () => {
    await recover(2)
    expect(screen.getByText('Recovered 2 swap records.')).toBeDefined()
  })

  it('says so when none is found', async () => {
    await recover(0)
    expect(screen.getByText('No additional swap records were found.')).toBeDefined()
  })
})
