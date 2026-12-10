import { act, createElement } from 'react'
import { createRoot, Root } from 'react-dom/client'
import GoldLeaf from './GoldLeaf'
import { GoldScene } from '../goldArt'

// noopContext stands in for a 2D context: every method does nothing and
// every gradient accepts color stops.
function noopContext (): CanvasRenderingContext2D {
  return new Proxy({}, {
    get: (_t, name: string) => () => name.startsWith('create') ? { addColorStop: () => {} } : undefined,
    set: () => true
  }) as unknown as CanvasRenderingContext2D
}

describe('GoldLeaf', () => {
  let el: HTMLDivElement
  let root: Root
  const render = (scene: GoldScene, width: number) => act(() => root.render(createElement(GoldLeaf, { scene, width, height: 220 })))

  beforeEach(() => {
    el = document.createElement('div')
    document.body.appendChild(el)
    root = createRoot(el)
  })

  afterEach(() => {
    act(() => root.unmount())
    el.remove()
    vi.restoreAllMocks()
  })

  it('renders a hidden canvas at its size when no 2d context is available', () => {
    render({ mode: 'leaf', rung: 9, ratio: 2.1 }, 400)
    const cv = el.querySelector('canvas')!
    expect(cv.getAttribute('aria-hidden')).toBe('true')
    expect(cv.style.width).toBe('400px')
    expect(cv.style.maxWidth).toBe('100%')
  })

  it('glints when the scene changes, not when the size does', () => {
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(() => noopContext() as unknown as null)
    const raf = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const door: GoldScene = { mode: 'gild', rung: 9, ratio: 0.5 }
    render(door, 400)
    expect(raf).toHaveBeenCalledTimes(1)
    render(door, 300)
    render({ ...door }, 320)
    expect(raf).toHaveBeenCalledTimes(1)
    render({ mode: 'gild', rung: 9, ratio: 0.6 }, 320)
    expect(raf).toHaveBeenCalledTimes(2)
  })
})
