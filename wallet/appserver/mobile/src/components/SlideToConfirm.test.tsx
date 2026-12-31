import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { SlideToConfirm, releaseCommits } from './ui'

// jsdom does no layout. The track reports a fixed width, giving the thumb
// 300px of travel (360 - 52 thumb - 2 * 4 inset); the commit threshold is
// 85% of that, 255px.
const TRACK = 360
const TRAVEL = 300

const widthDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth')

beforeAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => TRACK })
  HTMLElement.prototype.setPointerCapture = () => {}
  // Older jsdom builds lack PointerEvent; a MouseEvent carries clientX.
  if (typeof window.PointerEvent === 'undefined') {
    class PointerEventShim extends MouseEvent {
      pointerId: number
      constructor (type: string, init: PointerEventInit = {}) {
        super(type, init)
        this.pointerId = init.pointerId ?? 1
      }
    }
    window.PointerEvent = PointerEventShim as unknown as typeof PointerEvent
  }
})

afterAll(() => {
  if (widthDesc) Object.defineProperty(HTMLElement.prototype, 'clientWidth', widthDesc)
})

afterEach(() => { cleanup() })

function renderSlider (props: { disabled?: boolean, busy?: boolean, onCommit?: () => void | Promise<void> } = {}) {
  const onCommit = vi.fn(props.onCommit ?? (() => {}))
  const utils = render(
    <SlideToConfirm label='Slide to send' busyLabel='Sending...' onCommit={onCommit} disabled={props.disabled} busy={props.busy} />
  )
  return { ...utils, onCommit, thumb: screen.getByRole('slider') }
}

function drag (thumb: HTMLElement, dx: number) {
  fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 1 })
  fireEvent.pointerMove(thumb, { clientX: dx, pointerId: 1 })
  fireEvent.pointerUp(thumb, { clientX: dx, pointerId: 1 })
}

const pos = (thumb: HTMLElement) => Number(thumb.getAttribute('aria-valuenow'))

// settle lets a commit's onCommit promise resolve and its reset apply.
async function settle () {
  await act(async () => { await Promise.resolve() })
}

describe('SlideToConfirm', () => {
  it('drops a drag when the figures it confirms change', () => {
    const onCommit = vi.fn()
    const view = (figure: string) => <SlideToConfirm label='Slide to send' busyLabel='Sending...' onCommit={onCommit} resetKey={figure} />
    const { rerender } = render(view('3000000:1000'))
    const thumb = screen.getByRole('slider')
    fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 1 })
    fireEvent.pointerMove(thumb, { clientX: 0.9 * TRAVEL, pointerId: 1 })
    // A refresh raises the payment under the thumb.
    rerender(view('3100000:1000'))
    expect(pos(thumb)).toBe(0)
    fireEvent.pointerMove(thumb, { clientX: TRAVEL, pointerId: 1 })
    fireEvent.pointerUp(thumb, { clientX: TRAVEL, pointerId: 1 })
    expect(onCommit).not.toHaveBeenCalled()
    // A new slide on the figures shown commits.
    drag(thumb, 0.9 * TRAVEL)
    expect(onCommit).toHaveBeenCalledTimes(1)
  })

  it('refuses a release whose drag began on other figures', () => {
    // The reset effect normally drops such a drag first; the release checks
    // the key itself for one handled before the effect runs.
    expect(releaseCommits('3000000:1000', '3100000:1000', 0.9 * TRAVEL, TRAVEL, false)).toBe(false)
    expect(releaseCommits('3000000:1000', '3000000:1000', 0.9 * TRAVEL, TRAVEL, false)).toBe(true)
    expect(releaseCommits(undefined, undefined, 0.9 * TRAVEL, TRAVEL, false)).toBe(true)
    expect(releaseCommits('3000000:1000', '3000000:1000', 0.8 * TRAVEL, TRAVEL, false)).toBe(false)
    expect(releaseCommits('3000000:1000', '3000000:1000', TRAVEL, TRAVEL, true)).toBe(false)
  })

  it('keeps a drag through a render with the same figures', () => {
    const onCommit = vi.fn()
    const view = (label: string) => <SlideToConfirm label={label} busyLabel='Sending...' onCommit={onCommit} resetKey='3000000:1000' />
    const { rerender } = render(view('Slide to send'))
    const thumb = screen.getByRole('slider')
    fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 1 })
    fireEvent.pointerMove(thumb, { clientX: 0.9 * TRAVEL, pointerId: 1 })
    rerender(view('Slide to send now'))
    fireEvent.pointerUp(thumb, { clientX: 0.9 * TRAVEL, pointerId: 1 })
    expect(onCommit).toHaveBeenCalledTimes(1)
  })

  it('follows the finger that started the drag', async () => {
    const { thumb, onCommit } = renderSlider()
    fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 1 })
    fireEvent.pointerMove(thumb, { clientX: 130, pointerId: 1 })
    // A second finger lands on the thumb; the first moves on; the second
    // lifts while the first is still down.
    fireEvent.pointerDown(thumb, { clientX: 130, pointerId: 2 })
    fireEvent.pointerMove(thumb, { clientX: 284, pointerId: 1 })
    fireEvent.pointerUp(thumb, { clientX: 130, pointerId: 2 })
    expect(onCommit).not.toHaveBeenCalled()
    // The second finger's moves don't move the thumb either.
    fireEvent.pointerMove(thumb, { clientX: 0, pointerId: 2 })
    expect(pos(thumb)).toBe(95)
    // The first finger's lift past the threshold commits.
    fireEvent.pointerUp(thumb, { clientX: 284, pointerId: 1 })
    expect(onCommit).toHaveBeenCalledTimes(1)
    await settle()
  })

  it('decides by the position of the lift, not of the last move', () => {
    const { thumb, onCommit } = renderSlider()
    fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 1 })
    fireEvent.pointerMove(thumb, { clientX: 270, pointerId: 1 })
    fireEvent.pointerUp(thumb, { clientX: 75, pointerId: 1 })
    expect(onCommit).not.toHaveBeenCalled()
    expect(pos(thumb)).toBe(0)
  })

  it('ends a drag without committing when the capture is lost', () => {
    const { thumb, onCommit } = renderSlider()
    fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 1 })
    fireEvent.pointerMove(thumb, { clientX: 0.9 * TRAVEL, pointerId: 1 })
    fireEvent.lostPointerCapture(thumb, { pointerId: 1 })
    expect(pos(thumb)).toBe(0)
    fireEvent.pointerUp(thumb, { clientX: 0.9 * TRAVEL, pointerId: 1 })
    expect(onCommit).not.toHaveBeenCalled()
  })

  it("keeps a drag when another finger's pointer is cancelled, and ends it on its own", async () => {
    const { thumb, onCommit } = renderSlider()
    fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 1 })
    fireEvent.pointerMove(thumb, { clientX: 0.5 * TRAVEL, pointerId: 1 })
    fireEvent.pointerCancel(thumb, { pointerId: 2 })
    fireEvent.pointerMove(thumb, { clientX: 0.9 * TRAVEL, pointerId: 1 })
    fireEvent.pointerUp(thumb, { clientX: 0.9 * TRAVEL, pointerId: 1 })
    expect(onCommit).toHaveBeenCalledTimes(1)
    await settle()
    fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 3 })
    fireEvent.pointerMove(thumb, { clientX: 0.9 * TRAVEL, pointerId: 3 })
    fireEvent.pointerCancel(thumb, { pointerId: 3 })
    expect(pos(thumb)).toBe(0)
  })

  it('drops a drag held while the key is off, though the figures come back the same', () => {
    const onCommit = vi.fn()
    const view = (key: string) => <SlideToConfirm label='Slide to send' busyLabel='Sending...' onCommit={onCommit} disabled={key === 'off'} resetKey={key} />
    const { rerender } = render(view('a'))
    const thumb = screen.getByRole('slider')
    fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 1 })
    fireEvent.pointerMove(thumb, { clientX: 0.9 * TRAVEL, pointerId: 1 })
    rerender(view('off'))
    rerender(view('a'))
    fireEvent.pointerUp(thumb, { clientX: 0.9 * TRAVEL, pointerId: 1 })
    expect(onCommit).not.toHaveBeenCalled()
    expect(pos(thumb)).toBe(0)
  })

  it('reports a drag dropped by a change of key, and only then', () => {
    const onDrop = vi.fn()
    const view = (key: string) => <SlideToConfirm label='Slide to send' busyLabel='Sending...' onCommit={vi.fn()} resetKey={key} onDrop={onDrop} />
    const { rerender } = render(view('a'))
    const thumb = screen.getByRole('slider')
    // No drag held: a change of key says nothing.
    rerender(view('b'))
    expect(onDrop).not.toHaveBeenCalled()
    fireEvent.pointerDown(thumb, { clientX: 0, pointerId: 1 })
    fireEvent.pointerMove(thumb, { clientX: 0.5 * TRAVEL, pointerId: 1 })
    rerender(view('b'))
    expect(onDrop).not.toHaveBeenCalled()
    rerender(view('c'))
    expect(onDrop).toHaveBeenCalledTimes(1)
  })

  it('springs back without committing below the threshold', () => {
    const { thumb, onCommit } = renderSlider()
    drag(thumb, 0.8 * TRAVEL)
    expect(onCommit).not.toHaveBeenCalled()
    expect(pos(thumb)).toBe(0)
  })

  it('commits once past the threshold', async () => {
    const { thumb, onCommit } = renderSlider()
    drag(thumb, 0.9 * TRAVEL)
    expect(onCommit).toHaveBeenCalledTimes(1)
    await settle()
  })

  it('treats a tap as a nudge, not a commit', () => {
    vi.useFakeTimers()
    try {
      const { thumb, onCommit } = renderSlider()
      fireEvent.pointerDown(thumb, { clientX: 10, pointerId: 1 })
      fireEvent.pointerUp(thumb, { clientX: 10, pointerId: 1 })
      expect(onCommit).not.toHaveBeenCalled()
      act(() => { vi.advanceTimersByTime(200) })
      expect(pos(thumb)).toBe(0)
    } finally {
      vi.useRealTimers()
    }
  })

  it('commits from the keyboard only at the end of travel', async () => {
    const { thumb, onCommit } = renderSlider()
    fireEvent.keyDown(thumb, { key: 'ArrowRight' })
    fireEvent.keyDown(thumb, { key: 'ArrowRight' })
    fireEvent.keyDown(thumb, { key: 'ArrowRight' })
    expect(pos(thumb)).toBe(75)
    expect(onCommit).not.toHaveBeenCalled()
    fireEvent.keyDown(thumb, { key: 'Home' })
    expect(pos(thumb)).toBe(0)
    fireEvent.keyDown(thumb, { key: 'End' })
    expect(onCommit).toHaveBeenCalledTimes(1)
    await settle()
  })

  it('ignores drags and keys while disabled or busy', () => {
    for (const props of [{ disabled: true }, { busy: true }]) {
      const { thumb, onCommit } = renderSlider(props)
      drag(thumb, TRAVEL)
      fireEvent.keyDown(thumb, { key: 'End' })
      expect(onCommit).not.toHaveBeenCalled()
      cleanup()
    }
  })

  // An attempt that returns without starting work never toggles busy or
  // disabled, so the thumb resets when onCommit settles.
  it('returns to the start when a commit does no work', async () => {
    const { thumb, onCommit } = renderSlider({ onCommit: async () => {} })
    fireEvent.keyDown(thumb, { key: 'End' })
    expect(onCommit).toHaveBeenCalledTimes(1)
    expect(pos(thumb)).toBe(100)
    await settle()
    expect(pos(thumb)).toBe(0)
  })
})
