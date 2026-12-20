import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { getJSON, postJSON } from './http'
import { loadLocale } from './intl'
import { LendingOp, OPS_READ_TIMEOUT_MS, OPS_RETRY_MS, lending } from './lending'
import { opNotices } from './earnPage'
import { DISMISS_TIMEOUT_MS, dismissAnswer, dismissRow, outcomeText, stopChecking, useStopChecking } from './stopChecking'
import { resetApp } from './testUtils'

// Each read of the operations takes the next answer from opsAnswers, or
// failing that the answer in opsReply. An answer that is a promise lets a
// test hold the read open.
let opsAnswers: unknown[] = []
let opsReply: unknown = { ok: false, msg: 'not served' }
let dismissReply: () => unknown = () => ({ ok: false, msg: 'not served' })

vi.mock('./http', () => ({
  postJSON: vi.fn(async (path: string) => path === '/api/rhea/ops/dismiss' ? dismissReply() : { ok: false, msg: 'not served' }),
  getJSON: vi.fn(async (path: string) => {
    if (path === '/api/rhea/ops') return opsAnswers.length > 0 ? opsAnswers.shift() : opsReply
    return { ok: false, msg: 'not served' }
  })
}))

const T0 = '2026-12-16T12:00:00Z'
const NOW = Date.parse(T0)

const op = (over: Partial<LendingOp> = {}): LendingOp => ({
  id: 'op1', kind: 'supply', state: 'DELIVERY_UNRESOLVED', outcome: 'active', canDismiss: true, tokenID: 'usdc', walletAssetID: 60001,
  createdAt: new Date(NOW - 4 * 86_400_000).toISOString(), ...over
})
const list = (...ops: LendingOp[]) => ({ ok: true, ops })
const dismissedOp = (over: Partial<LendingOp> = {}) => op({ outcome: 'dismissed', canDismiss: false, dismissal: { at: T0 }, ...over })
const confirmed = (id = 'op1') => ({ ok: true, op: dismissedOp({ id }) })
const refused = { ok: false, msg: 'no proof that this supply cannot open an account' }
const lost = { ok: false, errMsg: 'HTTP 502' }

const dismissCalls = () => vi.mocked(postJSON).mock.calls.filter(c => c[0] === '/api/rhea/ops/dismiss').length
const opsReads = () => vi.mocked(getJSON).mock.calls.filter(c => c[0] === '/api/rhea/ops').length

// held returns a promise and the function that settles it.
function held<T> (): { p: Promise<T>, settle: (v: T) => void } {
  let settle!: (v: T) => void
  const p = new Promise<T>(resolve => { settle = resolve })
  return { p, settle }
}

// start loads the list the screen shows before the call.
async function start (...ops: LendingOp[]) {
  opsAnswers = [list(...ops)]
  lending.inUse = true
  lending.loadOps()
  await vi.waitFor(() => expect(lending.ops).not.toBeNull())
}

beforeAll(async () => {
  await loadLocale('en-US', 'stop-checking-test', true)
})

beforeEach(() => {
  vi.mocked(getJSON).mockClear()
  vi.mocked(postJSON).mockClear()
  opsAnswers = []
  opsReply = { ok: false, msg: 'not served' }
  dismissReply = () => ({ ok: false, msg: 'not served' })
  resetApp()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('the dismiss answer', () => {
  it('counts only a dismissal of the operation asked about, or a refusal with a message', () => {
    expect(dismissAnswer(confirmed(), 'op1')).toEqual({ kind: 'dismissed' })
    expect(dismissAnswer(confirmed('op2'), 'op1')).toEqual({ kind: 'noAnswer' })
    expect(dismissAnswer({ ok: true, op: op() }, 'op1')).toEqual({ kind: 'noAnswer' })
    expect(dismissAnswer({ ok: true }, 'op1')).toEqual({ kind: 'noAnswer' })
    expect(dismissAnswer(refused, 'op1')).toEqual({ kind: 'refused', msg: refused.msg })
    expect(dismissAnswer({ ok: false, msg: '' }, 'op1')).toEqual({ kind: 'noAnswer' })
    expect(dismissAnswer(lost, 'op1')).toEqual({ kind: 'noAnswer' })
    expect(dismissAnswer(undefined, 'op1')).toEqual({ kind: 'noAnswer' })
  })

  it('decides the row from the answer and the fresh list together', () => {
    const settled = op({ outcome: 'done', state: 'SUPPLIED' })
    expect(dismissRow({ kind: 'dismissed' }, undefined).row).toBe('closed')
    expect(dismissRow({ kind: 'dismissed' }, op()).row).toBe('closed')
    expect(dismissRow({ kind: 'refused', msg: 'x' }, dismissedOp()).row).toBe('closed')
    expect(dismissRow({ kind: 'noAnswer' }, dismissedOp()).row).toBe('closed')
    expect(dismissRow({ kind: 'refused', msg: 'x' }, settled)).toEqual({ row: 'settled', msg: '', op: settled })
    expect(dismissRow({ kind: 'noAnswer' }, settled).row).toBe('settled')
    expect(dismissRow({ kind: 'refused', msg: 'x' }, op())).toEqual({ row: 'refused', msg: 'x', op: null })
    expect(dismissRow({ kind: 'refused', msg: 'x' }, undefined).row).toBe('refused')
    expect(dismissRow({ kind: 'noAnswer' }, op()).row).toBe('noAnswer')
    expect(dismissRow({ kind: 'noAnswer' }, undefined).row).toBe('noAnswer')
  })
})

describe('stopping the checks', () => {
  it('closes on a confirmed dismissal, and the fresh list keeps it dismissed', async () => {
    await start(op())
    dismissReply = () => confirmed()
    opsAnswers = [list(dismissedOp())]
    const o = await stopChecking('op1')
    expect(o.row).toBe('closed')
    expect(dismissCalls()).toBe(1)
    expect(lending.ops?.[0].outcome).toBe('dismissed')
    expect(opNotices(NOW)).toEqual([])
  })

  it('closes on a confirmed dismissal with no fresh list, remembers it, and reads again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await start(op())
    dismissReply = () => confirmed()
    // The read after the call fails, and so does the first retry.
    opsAnswers = [{ ok: false, msg: 'down' }, { ok: false, msg: 'down' }]
    const o = await stopChecking('op1')
    expect(o.row).toBe('closed')
    expect(lending.ops?.[0]).toMatchObject({ outcome: 'dismissed', canDismiss: false })
    expect(opNotices(NOW)).toEqual([])
    const reads = opsReads()
    await vi.advanceTimersByTimeAsync(OPS_RETRY_MS)
    expect(opsReads()).toBe(reads + 1)
    expect(lending.ops?.[0].outcome).toBe('dismissed')
    // The next retry brings the server's list, which ends the memory.
    opsAnswers = [list(dismissedOp({ endedAt: T0 }))]
    await vi.advanceTimersByTimeAsync(OPS_RETRY_MS)
    expect(opsReads()).toBe(reads + 2)
    expect(lending.ops?.[0]).toMatchObject({ outcome: 'dismissed', endedAt: T0 })
    await vi.advanceTimersByTimeAsync(OPS_RETRY_MS * 3)
    expect(opsReads()).toBe(reads + 2)
  })

  it('closes when a refusal or no answer is followed by a fresh list that holds it dismissed', async () => {
    for (const reply of [refused, lost]) {
      resetApp()
      await start(op())
      dismissReply = () => reply
      opsAnswers = [list(dismissedOp())]
      expect((await stopChecking('op1')).row).toBe('closed')
    }
  })

  it('stays with the recent line when the fresh list holds it ended another way', async () => {
    for (const reply of [refused, lost]) {
      resetApp()
      await start(op())
      dismissReply = () => reply
      opsAnswers = [list(op({ outcome: 'done', state: 'SUPPLIED', canDismiss: false }))]
      const o = await stopChecking('op1')
      expect(o.row).toBe('settled')
      expect(o.op?.outcome).toBe('done')
      expect(outcomeText(o, NOW).lead).toBe('This transfer settled while this was open.')
    }
  })

  it('stays with the server\'s message after a refusal, the list fresh and active or not fresh', async () => {
    for (const fresh of [list(op()), { ok: false, msg: 'down' }]) {
      resetApp()
      await start(op())
      dismissReply = () => refused
      opsAnswers = [fresh]
      const o = await stopChecking('op1')
      expect(o).toEqual({ row: 'refused', msg: refused.msg, op: null })
      expect(outcomeText(o, NOW)).toEqual({ lead: "Caribou couldn't stop checking on this transfer.", detail: refused.msg, small: true })
      // Nothing is remembered: the button stays.
      expect(lending.ops?.[0].canDismiss).toBe(true)
    }
  })

  it('stays unsure after no answer, the list fresh and active or not fresh', async () => {
    for (const fresh of [list(op()), { ok: false, msg: 'down' }]) {
      resetApp()
      await start(op())
      dismissReply = () => lost
      opsAnswers = [fresh]
      const o = await stopChecking('op1')
      expect(o.row).toBe('noAnswer')
      expect(outcomeText(o, NOW).lead).toBe("Caribou couldn't confirm whether it stopped checking. Look at this transfer in Earn in a moment.")
    }
  })

  it('never lets a list from before the call bring the button back after a confirmed dismissal', async () => {
    await start(op())
    // A read issued before the call, still on its way.
    const stale = held<unknown>()
    opsAnswers = [stale.p, { ok: false, msg: 'down' }]
    lending.reloadOps()
    dismissReply = () => confirmed()
    expect((await stopChecking('op1')).row).toBe('closed')
    stale.settle(list(op()))
    await vi.waitFor(() => expect(opsAnswers).toHaveLength(0))
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(lending.ops?.[0]).toMatchObject({ outcome: 'dismissed', canDismiss: false })
    expect(opNotices(NOW)).toEqual([])
  })

  it('sends one call for a second press while the first is under way', async () => {
    await start(op())
    const answer = held<unknown>()
    dismissReply = () => answer.p
    opsAnswers = [list(dismissedOp())]
    const a = stopChecking('op1')
    const b = stopChecking('op1')
    answer.settle(confirmed())
    expect(await a).toEqual(await b)
    expect(dismissCalls()).toBe(1)
    // Pressed again on an operation already dismissed: the same success.
    dismissReply = () => confirmed()
    opsAnswers = [list(dismissedOp())]
    expect((await stopChecking('op1')).row).toBe('closed')
  })

  it('ends without an answer in time, and without a list in time', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await start(op())
    dismissReply = () => new Promise(() => {})
    opsAnswers = [new Promise(() => {})]
    const o = stopChecking('op1')
    await vi.advanceTimersByTimeAsync(DISMISS_TIMEOUT_MS + OPS_READ_TIMEOUT_MS)
    expect((await o).row).toBe('noAnswer')
  })
})

describe('a fresh read', () => {
  it('counts a list another read applied while its own read is still out', async () => {
    await start(op())
    const own = held<unknown>()
    dismissReply = () => lost
    opsAnswers = [own.p, list(dismissedOp())]
    const reads = opsReads()
    const o = stopChecking('op1')
    await vi.waitFor(() => expect(opsReads()).toBe(reads + 1))
    // A lending note reads the list again; that read answers first.
    lending.reloadOps()
    expect((await o).row).toBe('closed')
    // The own read, still out, can no longer decide anything: it is dropped
    // from the pending reads when the later list applies.
    expect((lending as unknown as { opsPending: Set<number> }).opsPending.size).toBe(0)
    own.settle(list(op()))
  })

  it('lets a later settled list overrule a refusal while its own read is out', async () => {
    await start(op())
    const own = held<unknown>()
    dismissReply = () => refused
    opsAnswers = [own.p, list(op({ outcome: 'done', state: 'SUPPLIED' }))]
    const reads = opsReads()
    const o = stopChecking('op1')
    await vi.waitFor(() => expect(opsReads()).toBe(reads + 1))
    lending.reloadOps()
    expect((await o).row).toBe('settled')
    own.settle(list(op()))
  })

  it('never counts a list it can\'t use, and keeps the old one', async () => {
    await start(op())
    opsAnswers = [{ ok: true, ops: { not: 'a list' } }]
    expect(await lending.freshOps()).toBe(false)
    expect(lending.ops?.[0]).toMatchObject({ id: 'op1', outcome: 'active' })
    opsAnswers = [list(dismissedOp())]
    expect(await lending.freshOps()).toBe(true)
  })

  it('ends false at once when its read fails and no later read is out', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await start(op())
    opsAnswers = [{ ok: false, msg: 'down' }]
    const f = lending.freshOps()
    await vi.advanceTimersByTimeAsync(10)
    expect(await f).toBe(false)
  })

  it('lets a read that never answers go at the timeout, after a last look', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await start(op())
    opsAnswers = [new Promise(() => {})]
    const f = lending.freshOps()
    await vi.advanceTimersByTimeAsync(OPS_READ_TIMEOUT_MS)
    expect(await f).toBe(false)
    expect((lending as unknown as { opsPending: Set<number> }).opsPending.size).toBe(0)
  })
})

describe('a session that ends', () => {
  it('makes no read of the ended session fresh, and drops its list', async () => {
    await start(op())
    const own = held<unknown>()
    opsAnswers = [own.p]
    const f = lending.freshOps()
    lending.reset()
    expect(await f).toBe(false)
    own.settle(list(dismissedOp()))
    await Promise.resolve()
    expect(lending.ops).toBeNull()
  })

  it('drops a dismissal confirmed after it ended, and arms no retry', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await start(op())
    const answer = held<unknown>()
    dismissReply = () => answer.p
    const o = stopChecking('op1')
    await vi.waitFor(() => expect(dismissCalls()).toBe(1))
    lending.reset()
    answer.settle(confirmed())
    expect((await o).row).toBe('noAnswer')
    const reads = opsReads()
    await vi.advanceTimersByTimeAsync(OPS_RETRY_MS * 4)
    expect(opsReads()).toBe(reads)
    // A stop in the new session starts its own call.
    await start(op())
    dismissReply = () => confirmed()
    expect((await stopChecking('op1')).row).toBe('closed')
    expect(dismissCalls()).toBe(2)
  })

  it('pauses the retry while lending isn\'t in use', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await start(op())
    dismissReply = () => confirmed()
    opsReply = { ok: false, msg: 'down' }
    expect((await stopChecking('op1')).row).toBe('closed')
    lending.inUse = false
    const reads = opsReads()
    await vi.advanceTimersByTimeAsync(OPS_RETRY_MS * 4)
    expect(opsReads()).toBe(reads)
  })

  it('restarts the retry when a view engages lending again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    await start(op())
    lending.inUse = false
    lending.markDismissed('op1')
    opsReply = { ok: false, msg: 'down' }
    const reads = opsReads()
    // engage's own read fails; the retry reads again after OPS_RETRY_MS.
    lending.engage()
    await vi.advanceTimersByTimeAsync(10)
    expect(opsReads()).toBe(reads + 1)
    await vi.advanceTimersByTimeAsync(OPS_RETRY_MS)
    expect(opsReads()).toBe(reads + 2)
  })
})

describe('the confirmation', () => {
  it('sends nothing until it is confirmed, and one call however often it is', async () => {
    await start(op())
    const answer = held<unknown>()
    dismissReply = () => answer.p
    opsAnswers = [list(dismissedOp())]
    const onClosed = vi.fn()
    const { result } = renderHook(() => useStopChecking(lending.ops![0], onClosed))
    expect(result.current.phase).toEqual({ kind: 'confirm' })
    expect(dismissCalls()).toBe(0)
    act(() => result.current.confirm())
    act(() => result.current.confirm())
    expect(result.current.phase).toEqual({ kind: 'pending' })
    await act(async () => { answer.settle(confirmed()) })
    await vi.waitFor(() => expect(onClosed).toHaveBeenCalledTimes(1))
    expect(dismissCalls()).toBe(1)
  })

  it('keeps the outcome when closed during the call, and joins the call when opened again', async () => {
    await start(op())
    const answer = held<unknown>()
    dismissReply = () => answer.p
    opsAnswers = [list(op())]
    const first = renderHook(() => useStopChecking(lending.ops![0], () => {}))
    act(() => first.result.current.confirm())
    first.unmount()
    const again = renderHook(() => useStopChecking(lending.ops![0], () => {}))
    expect(again.result.current.phase).toEqual({ kind: 'pending' })
    await act(async () => { answer.settle(refused) })
    await vi.waitFor(() => expect(again.result.current.phase.kind).toBe('done'))
    expect(again.result.current.phase).toEqual({ kind: 'done', outcome: { row: 'refused', msg: refused.msg, op: null } })
    expect(dismissCalls()).toBe(1)
  })

  it('remembers a dismissal confirmed after it was closed', async () => {
    await start(op())
    const answer = held<unknown>()
    dismissReply = () => answer.p
    opsAnswers = [{ ok: false, msg: 'down' }]
    const h = renderHook(() => useStopChecking(lending.ops![0], () => {}))
    act(() => h.result.current.confirm())
    h.unmount()
    await act(async () => { answer.settle(confirmed()) })
    await vi.waitFor(() => expect(lending.ops?.[0].outcome).toBe('dismissed'))
    expect(opNotices(NOW)).toEqual([])
  })
})
