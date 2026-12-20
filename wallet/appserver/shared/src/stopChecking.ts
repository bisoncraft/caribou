// Stopping the checks on an operation that stays unresolved
// (core-design.md, "Operations that stay unresolved"). The dismiss call moves
// no money. Its answer and a fresh read of the operations decide what the
// confirmation shows afterwards; a list kept from before the call decides
// nothing.

import { useCallback, useEffect, useRef, useState } from 'react'
import t, { tvar } from './intl'
import app from './application'
import { LendingOp, OpSweep, OpWithdraw, lending } from './lending'
import { opTicker } from './lendingFeed'
import { marketTicker, networkOf, opAmount, recentLine } from './addMoney'
import { postWithin } from './transfer'
import { returnedText } from './refunds'
import { Twin, opRef, startStamp, twinOf } from './earnPage'

// DISMISS_TIMEOUT_MS bounds the dismiss call: one that takes longer has no
// answer.
export const DISMISS_TIMEOUT_MS = 30_000

// DismissCall is what the dismiss call answered: a dismissal of the
// operation asked about, a refusal with the server's message, or no answer
// that counts (a lost connection, an HTTP error, no answer in time, or a
// body of another shape).
export type DismissCall =
  | { kind: 'dismissed' }
  | { kind: 'refused', msg: string }
  | { kind: 'noAnswer' }

// dismissAnswer reads a dismiss answer. Only its shape is read: ok with the
// operation's own id and a dismissal, or ok false with a message.
export function dismissAnswer (r: any, id: string): DismissCall {
  if (r?.ok === true && r.op?.id === id && r.op.dismissal) return { kind: 'dismissed' }
  if (r?.ok === false && typeof r.msg === 'string' && r.msg !== '') return { kind: 'refused', msg: r.msg }
  return { kind: 'noAnswer' }
}

// DismissRow is what the confirmation does after the call: closes, or stays
// with what happened.
export type DismissRow = 'closed' | 'settled' | 'refused' | 'noAnswer'

export interface DismissOutcome {
  row: DismissRow
  // msg is the server's message of a refusal.
  msg: string
  // op is the operation as the fresh list holds it, for a transfer that
  // ended another way.
  op: LendingOp | null
}

// dismissRow decides the confirmation's row from the call's answer and the
// operation as a fresh list holds it (undefined without a fresh list, or
// when the list doesn't hold it).
export function dismissRow (call: DismissCall, fresh: LendingOp | undefined): DismissOutcome {
  const out = (row: DismissRow, msg = '', op: LendingOp | null = null): DismissOutcome => ({ row, msg, op })
  // The answer alone confirms a dismissal.
  if (call.kind === 'dismissed') return out('closed')
  if (fresh && (fresh.outcome === 'dismissed' || fresh.dismissal)) return out('closed')
  if (fresh && fresh.outcome && fresh.outcome !== 'active') return out('settled', '', fresh)
  if (call.kind === 'refused') return out('refused', call.msg)
  return out('noAnswer')
}

// calls and flows are the dismiss calls and the stops under way, by session
// and operation, so that a second press sends no second call and a
// confirmation opened again joins the one under way. Work started in a
// session that has ended joins nothing in the next.
const calls = new Map<string, Promise<DismissCall>>()
const flows = new Map<string, Promise<DismissOutcome>>()
const callKey = (id: string): string => `${lending.sessionID}:${id}`

// dismissOp posts the dismiss call once per operation at a time. A
// confirmed dismissal is remembered by the store (markDismissed) until a
// fresh list arrives, unless the session ended meanwhile.
export function dismissOp (id: string): Promise<DismissCall> {
  const key = callKey(id)
  const under = calls.get(key)
  if (under) return under
  const session = lending.sessionID
  const p = postWithin('/api/rhea/ops/dismiss', { id }, DISMISS_TIMEOUT_MS)
    .then(r => dismissAnswer(r, id), () => ({ kind: 'noAnswer' }) as DismissCall)
    .then(call => {
      if (call.kind === 'dismissed') lending.markDismissed(id, session)
      return call
    })
    .finally(() => calls.delete(key))
  calls.set(key, p)
  return p
}

// stopChecking makes the call. An answer that confirms the dismissal closes
// at once, and the store reads on in the background; any other answer is
// followed by a read of the summary and the operations, and the row is
// decided from the call and the fresh list. Every step ends, in an answer or
// a failure. A session that ends meanwhile leaves no answer that counts.
export function stopChecking (id: string): Promise<DismissOutcome> {
  const key = callKey(id)
  const under = flows.get(key)
  if (under) return under
  const session = lending.sessionID
  const p = (async (): Promise<DismissOutcome> => {
    const call = await dismissOp(id)
    if (session !== lending.sessionID) return dismissRow({ kind: 'noAnswer' }, undefined)
    lending.refresh()
    if (call.kind === 'dismissed') {
      lending.freshOps().catch(() => {})
      return dismissRow(call, undefined)
    }
    const fresh = await lending.freshOps()
    if (session !== lending.sessionID) return dismissRow({ kind: 'noAnswer' }, undefined)
    return dismissRow(call, fresh ? lending.ops?.find(o => o.id === id) : undefined)
  })().finally(() => flows.delete(key))
  flows.set(key, p)
  return p
}

// stopping reports whether a stop of the operation is under way in this
// session.
export function stopping (id: string): boolean {
  return flows.has(callKey(id))
}

// opLine is an operation as the confirmation names it: what it was and its
// amount, then its coin and network and when it started, to the second, so
// that two transfers of the same amount can be told apart. When its notice
// adds a reference (twin 'ref'), so does the line.
export function opLine (op: LendingOp, twin?: Twin): { what: string, detail: string } {
  const amount = opAmount(op)
  const what = op.kind === OpWithdraw
    ? tvar('Taking out {{ amount }}', { amount })
    : op.kind === OpSweep
      ? (op.leg ? tvar("Sending {{ amount }} that wasn't earning", { amount }) : tvar("Lending {{ amount }} that wasn't earning", { amount }))
      : tvar('Lending {{ amount }}', { amount })
  // A sweep into the pool has no wallet side: its coin is the market's.
  const coin = op.kind === OpSweep && !op.leg ? opTicker(op) : app.user?.assets[op.walletAssetID]?.unitInfo.conventional.unit ?? opTicker(op)
  const net = op.kind === OpSweep && !op.leg ? '' : networkOf(op)
  const where = coin && net ? tvar('{{ ticker }} on {{ network }}', { ticker: coin, network: net }) : coin
  const time = startStamp(op)
  const started = time ? tvar('started {{ time }}', { time }) : ''
  const ref = twin === 'ref' ? tvar('reference {{ ref }}', { ref: opRef(op) }) : ''
  return { what, detail: [where, started, ref].filter(Boolean).join(' · ') }
}

// returnedLine is where the records show some of an operation's money was
// sent (returnedTo), read from the operation as the store holds it now, or
// '' when the store holds no such record.
export function returnedLine (id: string): string {
  const op = lending.ops?.find(o => o.id === id)
  return op ? returnedText(op, marketTicker(op)) : ''
}

// StopText is the confirmation's wording.
export function stopTitle (): string {
  return t('Stop checking on this transfer?')
}

export function stopText (): string {
  return t('This moves no money. Caribou stops checking on this transfer for good, even if more information arrives later. It may still go through. The amount will no longer show as on its way. Check Earn and your wallet before you try again.')
}

// outcomeText is what the confirmation says for a row that keeps it open:
// a line, and below it the settled transfer's recent line, or the server's
// message in small print (small).
export function outcomeText (o: DismissOutcome, now: number): { lead: string, detail: string, small: boolean } {
  switch (o.row) {
    case 'settled':
      return { lead: t('This transfer settled while this was open.'), detail: o.op ? recentLine(o.op, now) : '', small: false }
    case 'refused':
      return { lead: t("Caribou couldn't stop checking on this transfer."), detail: o.msg, small: true }
    case 'noAnswer':
      return { lead: t("Caribou couldn't confirm whether it stopped checking. Look at this transfer in Earn in a moment."), detail: '', small: false }
  }
  return { lead: '', detail: '', small: false }
}

// StopPhase is where a confirmation stands: asking, waiting for the call
// and the read, or what came of them.
export type StopPhase = { kind: 'confirm' } | { kind: 'pending' } | { kind: 'done', outcome: DismissOutcome }

// useStopChecking drives a confirmation for the operation opID. op is the
// operation as it was when the confirmation opened. onClosed is called once
// the row closes the confirmation. Closing it while the call is under way
// loses nothing: the call and the read carry on, a confirmed dismissal is
// remembered by the store, and a confirmation opened again joins them.
export function useStopChecking (op: LendingOp | null, onClosed: () => void) {
  const [phase, setPhase] = useState<StopPhase>({ kind: 'confirm' })
  const id = op?.id ?? ''
  const live = useRef(id)
  const closed = useRef(onClosed)
  closed.current = onClosed
  // The store's changes redraw the confirmation: the line on where the
  // money was sent follows the operation as the store holds it now.
  const [, redraw] = useState(0)
  useEffect(() => {
    const k = lending.subscribe(() => redraw(n => n + 1))
    return () => lending.unsubscribe(k)
  }, [])
  // twin is what the operation's notice adds to tell it apart, kept once
  // seen: the notice goes when the operation ends.
  const twinSeen = useRef<Twin | undefined>(undefined)
  const now = twinOf(id, Date.now())
  if (now === 'ref' || (now === 'time' && !twinSeen.current)) twinSeen.current = now

  const follow = useCallback((p: Promise<DismissOutcome>, forID: string) => {
    setPhase({ kind: 'pending' })
    p.then(outcome => {
      if (live.current !== forID) return
      if (outcome.row === 'closed') closed.current()
      else setPhase({ kind: 'done', outcome })
    })
  }, [])

  useEffect(() => {
    live.current = id
    if (id && stopping(id)) follow(stopChecking(id), id)
    else setPhase({ kind: 'confirm' })
    return () => { live.current = '' }
  }, [id, follow])

  // confirm presses "Stop checking": one call, however often it is pressed.
  const confirm = useCallback(() => {
    if (!id || phase.kind !== 'confirm') return
    follow(stopChecking(id), id)
  }, [id, phase.kind, follow])

  return { phase, confirm, twin: twinSeen.current, returned: id ? returnedLine(id) : '' }
}
