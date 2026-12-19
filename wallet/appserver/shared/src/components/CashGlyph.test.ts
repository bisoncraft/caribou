import { afterEach, describe, expect, it } from 'vitest'
import { createElement } from 'react'
import { cleanup, render } from '@testing-library/react'
import CashGlyph from './CashGlyph'

describe('CashGlyph', () => {
  afterEach(cleanup)

  it('draws an outlined banknote at the icon-font stroke weight', () => {
    const { container } = render(createElement(CashGlyph, { className: 'd-block' }))
    const svg = container.querySelector('svg')!
    expect(svg.getAttribute('viewBox')).toBe('0 0 32 32')
    expect(svg.getAttribute('fill')).toBe('none')
    expect(svg.getAttribute('stroke-width')).toBe('2')
    expect(svg.getAttribute('class')).toBe('d-block')
    expect(svg.getAttribute('aria-hidden')).toBe('true')
    expect(svg.querySelectorAll('rect').length).toBe(1)
    expect(svg.querySelectorAll('circle').length).toBe(1)
  })
})
