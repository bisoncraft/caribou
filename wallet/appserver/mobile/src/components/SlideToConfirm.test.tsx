import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { SlideToConfirm } from './ui'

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
