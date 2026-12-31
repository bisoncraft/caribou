import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { loadTestLocale, resetApp } from '@caribou/shared/testUtils'
import { resetLocale } from '@caribou/shared/intl'
import Sidebar from './Sidebar'

beforeEach(() => {
  resetApp()
})

afterEach(() => {
  cleanup()
  document.body.classList.remove('sidebar-collapsed')
  document.body.style.removeProperty('--sidebar-width')
  window.localStorage.removeItem('sidebarCollapsed')
})

describe('Sidebar', () => {
  it('collapses and expands, persisting the choice', () => {
    render(<Sidebar />)
    const toggle = screen.getByRole('button', { name: /collapse/i })
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    expect(document.body.classList.contains('sidebar-collapsed')).toBe(false)

    fireEvent.click(toggle)
    expect(document.body.classList.contains('sidebar-collapsed')).toBe(true)
    expect(JSON.parse(window.localStorage.getItem('sidebarCollapsed')!)).toBe(true)
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(toggle.getAttribute('aria-label')).toBe('Expand')

    fireEvent.click(toggle)
    expect(document.body.classList.contains('sidebar-collapsed')).toBe(false)
    expect(JSON.parse(window.localStorage.getItem('sidebarCollapsed')!)).toBe(false)
    expect(toggle.getAttribute('aria-label')).toBe('Collapse')
    // The expanded width is content-measured and applied as an inline var.
    expect(document.body.style.getPropertyValue('--sidebar-width')).toMatch(/px$/)
  })

  it('labels the page buttons, as a title only while collapsed, reading the labels at render', async () => {
    const pages = ['Portfolio', 'Cash', 'Gold', 'Earn', 'Activity', 'Networks']
    const buttons = () => Array.from(document.querySelectorAll('.sidebar-btn')).slice(0, pages.length)
    const spans = () => buttons().map(b => b.querySelector('.sidebar-label')!.textContent)
    const titles = () => buttons().map(b => b.getAttribute('title'))

    const { rerender } = render(<Sidebar />)
    expect(spans()).toEqual(pages)
    expect(titles()).toEqual(pages.map(() => null))

    fireEvent.click(screen.getByRole('button', { name: /collapse/i }))
    expect(titles()).toEqual(pages)

    await loadTestLocale({ Portfolio: 'Portfel', Cash: 'Gotówka', Gold: 'Złoto', Earn: 'Zarabiaj', Activity: 'Aktywność', Networks: 'Sieci' }, 'pl-PL')
    try {
      rerender(<Sidebar />)
      const polish = ['Portfel', 'Gotówka', 'Złoto', 'Zarabiaj', 'Aktywność', 'Sieci']
      expect(spans()).toEqual(polish)
      expect(titles()).toEqual(polish)
    } finally {
      resetLocale()
    }
  })

  it('restores the persisted collapsed state on mount', () => {
    window.localStorage.setItem('sidebarCollapsed', 'true')
    render(<Sidebar />)
    const toggle = screen.getByRole('button', { name: /expand/i })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
  })
})
