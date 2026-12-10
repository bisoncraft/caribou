import { afterEach, describe, expect, it } from 'vitest'
import { createElement } from 'react'
import { cleanup, render } from '@testing-library/react'
import GoldGlyph from './GoldGlyph'

describe('GoldGlyph', () => {
  afterEach(cleanup)

  it('draws three outlined bars by default, at the icon-font stroke weight', () => {
    const { container } = render(createElement(GoldGlyph, { className: 'd-block' }))
    const svg = container.querySelector('svg')!
    expect(svg.getAttribute('viewBox')).toBe('0 0 32 32')
    expect(svg.getAttribute('fill')).toBe('none')
    expect(svg.getAttribute('stroke-width')).toBe('2')
    expect(svg.getAttribute('class')).toBe('d-block')
    expect(svg.getAttribute('aria-hidden')).toBe('true')
    expect(svg.querySelectorAll('path').length).toBe(3)
  })

  it('draws three solid bars in the filled form', () => {
    const { container } = render(createElement(GoldGlyph, { filled: true }))
    const svg = container.querySelector('svg')!
    expect(svg.getAttribute('viewBox')).toBe('0 0 32 32')
    expect(svg.getAttribute('fill')).toBe('currentColor')
    expect(svg.querySelectorAll('path').length).toBe(3)
  })
})
