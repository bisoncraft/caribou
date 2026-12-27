import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { loadTestLocale, resetApp } from '@caribou/shared/testUtils'
import { resetLocale } from '@caribou/shared/intl'
import { mergeFeed } from '@caribou/shared/activity'
import Activity from './Activity'

// The feed is stubbed to one row in each of the four sections, so every
// section heading renders, and each stub row carries its section's key.
// mergeFeed is wrapped to show which filter a button selects.
vi.mock('@caribou/shared/activity', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@caribou/shared/activity')>()
  return {
    ...actual,
    fetchSources: vi.fn(async () => new Map()),
    mergeFeed: vi.fn(actual.mergeFeed),
    bucketBySection: vi.fn(() => new Map(actual.sections.map(s => [s.key, [{ time: 0, tx: { variant: { assetID: 0 }, tx: { id: s.key } } }]])))
  }
})
vi.mock('@caribou/shared/intents', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@caribou/shared/intents')>()),
  fetchSwaps: vi.fn(async () => [])
}))
vi.mock('./TxRow', () => ({ default: ({ item }: { item: { tx: { id: string } } }) => <div data-stub-row={item.tx.id} /> }))
vi.mock('./SwapRow', () => ({ default: (): null => null }))

beforeEach(() => {
  resetApp()
})

afterEach(() => {
  cleanup()
  resetLocale()
})

// filterKeys maps each filter button's label to the filter it selects.
const filterKeys = () => {
  const keys: Record<string, string> = {}
  for (const b of Array.from(document.querySelectorAll('button.filter-pill'))) {
    fireEvent.click(b)
    const calls = vi.mocked(mergeFeed).mock.calls
    keys[b.textContent ?? ''] = calls[calls.length - 1][2]
  }
  return keys
}

// sectionKeys maps each section heading to the section of the row under it.
const sectionKeys = () => {
  const keys: Record<string, string> = {}
  let heading = ''
  for (const el of Array.from(document.querySelectorAll('.section-label, [data-stub-row]'))) {
    const row = el.getAttribute('data-stub-row')
    if (row === null) heading = el.textContent ?? ''
    else keys[heading] = row
  }
  return keys
}

describe('Activity labels', () => {
  it('labels each filter and section, reading the labels at render', async () => {
    const { rerender } = render(<Activity />)
    expect(await screen.findByText('Today')).toBeTruthy()
    expect(filterKeys()).toEqual({ 'All': 'all', 'Sent': 'sent', 'Received': 'received', 'Swapped': 'swapped' })
    expect(sectionKeys()).toEqual({ 'Today': 'today', 'Yesterday': 'yesterday', 'Earlier this week': 'week', 'Older': 'older' })

    // A language switch changes the labels on the next render.
    await loadTestLocale({ 'All': 'Alle', 'Sent': 'Gesendet', 'Received': 'Empfangen', 'Swapped': 'Getauscht', 'Today': 'Heute', 'Yesterday': 'Gestern', 'Earlier this week': 'Früher diese Woche', 'Older': 'Älter' }, 'de-DE')
    rerender(<Activity />)
    expect(filterKeys()).toEqual({ 'Alle': 'all', 'Gesendet': 'sent', 'Empfangen': 'received', 'Getauscht': 'swapped' })
    expect(sectionKeys()).toEqual({ 'Heute': 'today', 'Gestern': 'yesterday', 'Früher diese Woche': 'week', 'Älter': 'older' })
  })
})
