// A transfer with the lending account: lending, taking out, and lending or
// sending on money that arrived without being lent. Each is a preview, an
// approval made by the server for the exact figures it shows (previewID),
// an execute call that sends only that ID and the password, and, when an
// answer is lost, settle calls until the final one comes. The three differ
// only in their inputs, figures and wording, which their own hooks give
// (addMoney.ts, takeOut.ts, unlent.ts).
//
// An execute answer is an operation, a refusal (the approval is used up and
// started nothing), or anything else, which says nothing about the
// approval. The app keeps one open transfer, whatever its kind: a call that
// was sent and got neither an operation nor a refusal. Every transfer
// dialog opened while one is open settles it first and shows it as what it
// was, and none offers a new transfer meanwhile, so that a lost take-out is
// never followed by sending the same money another way. See
// docs/rhea-lending.md, "Approvals and execute answers".

import { useCallback, useEffect, useRef, useState } from 'react'
import t from './intl'
import app from './application'
import { postJSON } from './http'
import { LendingOp, OpSupply, OpSweep, OpWithdraw, lending } from './lending'

// The codes of an execute refusal (wallet/core/errors.go RheaPreviewAgainCode
// and those after it). Previews carry them too, apart from the first.
export const REFUSED_PREVIEW_AGAIN = 40
export const REFUSED_TOO_SMALL = 41
export const REFUSED_BUSY = 42
// WRONG_PASSWORD marks an execute answer to an incorrect password
// (RheaWrongPasswordCode). It is not a refusal.
export const WRONG_PASSWORD = 43
export const REFUSED_NOT_ADMITTED = 44
export const REFUSED_FUND_NEAR = 45
export const REFUSED_UNAVAILABLE = 46

// PREVIEW_REFRESH_MS spaces the previews while the check step is shown, and
// PREVIEW_FRESH_MS is how old a preview may be for its button to work.
export const PREVIEW_REFRESH_MS = 10_000
export const PREVIEW_FRESH_MS = 30_000
// RETRY_MS spaces the repeats of an execute call that got no answer.
export const RETRY_MS = 3_000
// EXECUTE_TIMEOUT_MS and SETTLE_TIMEOUT_MS bound an execute call and a
// settle call: one that takes longer counts as lost. PREVIEW_TIMEOUT_MS
// bounds a preview, so that the next one can start.
export const EXECUTE_TIMEOUT_MS = 90_000
export const SETTLE_TIMEOUT_MS = 30_000
export const PREVIEW_TIMEOUT_MS = 30_000
// FOLLOW_MS spaces the reads of the operations while money is on its way.
export const FOLLOW_MS = 10_000

/*
 * The server's answers
 */

// RefusalDetails are a refusal's figures (wallet/core RheaErrorDetails).
// Amounts are in the market token's base units, NEAR in yoctoNEAR.
export interface RefusalDetails {
  admission?: string[]
  reason?: string
  leastAmount?: string
  maxAmount?: string
  // leastBy is what set leastAmount: LEAST_BY_FEE, LEAST_BY_SWAP, or none.
  leastBy?: string
  nearMissing?: string
  account?: string
}

// The reasons of REFUSED_UNAVAILABLE (wallet/core RheaFeeAboveCap and the
// rest).
export const REASON_FEE_CAP = 'feeCap'
export const REASON_NO_ROUTE = 'noRoute'
export const REASON_SUPPLY_ARRIVING = 'supplyArriving'
export const REASON_POOL_CLOSED = 'poolClosed'
export const REASON_POOL_FULL = 'poolFull'
export const REASON_LEAST_ABOVE_BALANCE = 'leastAboveBalance'
export const REASON_LEAST_ABOVE_POOL = 'leastAbovePool'
export const REASON_QUOTE_UNUSABLE = 'quoteUnusable'

// What set a least amount (wallet/core RheaLeastByFee, RheaLeastBySwap).
export const LEAST_BY_FEE = 'fee'
export const LEAST_BY_SWAP = 'swap'

// detailsOf reads a refusal's figures from an answer, keeping only strings.
export function detailsOf (r: any): RefusalDetails | undefined {
  const d = r?.details
  if (!d || typeof d !== 'object') return undefined
  const out: RefusalDetails = {}
  if (Array.isArray(d.admission)) out.admission = d.admission.filter((c: unknown): c is string => typeof c === 'string')
  for (const k of ['reason', 'leastAmount', 'maxAmount', 'leastBy', 'nearMissing', 'account'] as const) {
    if (typeof d[k] === 'string') out[k] = d[k]
  }
  return out
}

// ExecuteAnswer is an execute or settle answer as a dialog acts on it.
// Only the answer's shape is read, never its text. An answer counts only
// if its shape fits: an operation with the previewID asked about, a marked
// refusal, or an error of the API (ok false, with a message). Anything
// else is lost: a lost connection, an HTTP error, no answer in time, a body
// that isn't JSON or one of another shape.
export type ExecuteAnswer =
  | { kind: 'op', op: LendingOp }
  | { kind: 'refused', code: number, msg: string, details?: RefusalDetails }
  | { kind: 'error', msg: string, code: number }
  | { kind: 'lost' }

export function executeAnswer (r: any, previewID: string): ExecuteAnswer {
  if (r?.ok === true && typeof r.op?.id === 'string' && r.op.id !== '' && r.op.previewID === previewID) return { kind: 'op', op: r.op }
  const msg = typeof r?.msg === 'string' ? r.msg : ''
  const code = typeof r?.code === 'number' ? r.code : 0
  if (r?.ok === false && r.refused === true) {
    const details = detailsOf(r)
    return details ? { kind: 'refused', code, msg, details } : { kind: 'refused', code, msg }
  }
  if (r?.ok === false && msg !== '') return { kind: 'error', msg, code }
  return { kind: 'lost' }
}

// postWithin posts as postJSON does, and answers as a lost connection does
// once ms pass without an answer.
export async function postWithin (addr: string, data: any, ms: number): Promise<any> {
  let to: ReturnType<typeof setTimeout> | undefined
  const late = new Promise(resolve => { to = setTimeout(() => resolve({ ok: false, errMsg: 'no answer in time' }), ms) })
  try {
    return await Promise.race([postJSON(addr, data), late])
  } finally {
    clearTimeout(to)
  }
}

// noAnswerText says that an execute call went without a usable answer.
// Whether anything was sent isn't known yet, so the dialog asks to settle
// it, which never starts anything.
// NO_FIT stands for a preview that didn't come, or didn't fit the inputs
// asked for: a problem, never null, so that an earlier preview's button
// stays off until a fitting one arrives.
export const NO_FIT = { ok: false, msg: '' }

export function noAnswerText (): string {
  return t('transfer_no_answer')
}

// settledText says that a call whose answer was lost was settled without
// starting.
export function settledText (): string {
  return t('transfer_not_started')
}

// capitalized starts a server message with a capital letter.
export function capitalized (msg: string): string {
  return msg.charAt(0).toUpperCase() + msg.slice(1)
}

// sentence makes a server message a sentence: a capital first letter and a
// full stop.
function sentence (msg: string): string {
  const s = capitalized(msg)
  return /[.!?]$/.test(s) ? s : `${s}.`
}

// apiErrorText says what an error of the API means for an execute call:
// the call stored and sent nothing.
export function apiErrorText (a: { msg: string, code: number }): string {
  if (a.code === WRONG_PASSWORD) return t("That password isn't right.")
  return `${a.msg ? `${sentence(a.msg)} ` : ''}${t('Nothing was sent.')}`
}

// mergeShown adds a preview's operations to those already shown. An
// operation shown once stays, with its latest record, until the dialog
// closes. added lists the operations new to the list.
export function mergeShown (shown: LendingOp[], incoming: LendingOp[]): { shown: LendingOp[], added: string[] } {
  const byID = new Map(shown.map(o => [o.id, o]))
  const added: string[] = []
  for (const op of incoming) {
    if (!op?.id) continue
    if (!byID.has(op.id)) added.push(op.id)
    byID.set(op.id, op)
  }
  const out = Array.from(byID.values()).sort((a, b) => (Date.parse(b.createdAt) || 0) - (Date.parse(a.createdAt) || 0))
  return { shown: out, added }
}

// SLIDE_OFF is the slide key while the slide isn't allowed.
export const SLIDE_OFF = 'off'

// GROWTH_BOUND is the largest rise that counts as a balance growing on its
// own since the password was last cleared, as a share of the amount then:
// one part in ten thousand. Interest at any realistic rate adds about one
// part in a hundred million over a PREVIEW_REFRESH_MS, so the bound covers
// hours of it, while money arriving in between (a supply landing, here or
// from another device) goes past it and is a change.
const GROWTH_BOUND = BigInt(10_000)

// grewLittle reports whether next, a base-unit amount, is at or above prev
// and above base by no more than base / GROWTH_BOUND: it never fell since
// the last preview, and all it rose since base is within the bound.
export function grewLittle (base: string, prev: string, next: string): boolean {
  if (![base, prev, next].every(a => /^\d+$/.test(a))) return false
  const b = BigInt(base)
  const n = BigInt(next)
  return n >= BigInt(prev) && n >= b && n - b <= b / GROWTH_BOUND
}

// slideKey names what a phone slide confirms: the approval's exact terms
// (base units, not rounded text, since two bounds can round to the same
// line), what the check step shows and decides on, and the transfers it
// lists. A drag is dropped when the key changes. The preview is asked
// again every PREVIEW_REFRESH_MS, so the key leaves out what changes with
// every preview (the previewID, ages, poll times) and the password: a
// renewal with the same terms keeps the key. While the slide isn't allowed
// the key is SLIDE_OFF, so that a drag held across such a moment is
// dropped even when the terms come back the same. Every listed transfer
// adds what it is and where it stands; the rows shown (newestShown) add
// their amounts and what the row says without its age (line), which a
// repriced amount changes. A row behind "and N more" changes nothing on
// screen, so its amounts are left out.
export function slideKey (allowed: boolean, kind: TransferKind, direction: Direction, terms: unknown[], shown: LendingOp[],
  line: (o: LendingOp) => string): string {
  if (!allowed) return SLIDE_OFF
  const rows = new Set(newestShown(shown).rows.map(o => o.id))
  const ops = shown.map(o => [o.id, o.state, o.outcome ?? null, o.leg?.status ?? null, o.leg?.unconfirmed ?? null, o.leg?.inferred ?? null,
    ...(rows.has(o.id) ? [o.amount ?? null, o.walletAtoms ?? null, o.supplied ?? null, o.stranded ?? null, o.fees ?? null, line(o)] : [])])
  return JSON.stringify([kind, direction, terms, ops])
}

// RECENT_SHOWN is how many of the listed transfers a check step shows.
export const RECENT_SHOWN = 3

// newestShown is the listed transfers a check step shows, the newest
// first, and how many more are listed.
export function newestShown (ops: LendingOp[]): { rows: LendingOp[], more: number } {
  const newest = [...ops].sort((a, b) => (Date.parse(b.createdAt) || 0) - (Date.parse(a.createdAt) || 0))
  return { rows: newest.slice(0, RECENT_SHOWN), more: Math.max(0, newest.length - RECENT_SHOWN) }
}

// accountUnreadText says that the lending account's summary can't be read,
// so what it holds isn't known; the summary is read again with every
// refresh of the portfolio.
export function accountUnreadText (): string {
  return t('transfer_account_unread')
}

// goneText says that a choice fixed for the check step can't be used any
// more, for the first step a series returns to by itself. A note of the
// last answer goes with the check step, so the line says first what it
// said: a refusal, a settled call and an error each sent nothing.
export function goneText (answered: boolean): string {
  const gone = t('transfer_choice_stale')
  return answered ? `${t('Nothing was sent.')} ${gone}` : gone
}

// NoteKind is the kind of answer a check step's note came from: a
// password the server didn't take, or another answer.
type NoteKind = '' | 'password' | 'other'

// tickFirstText says that the tick is all that keeps the slide off.
export function tickFirstText (): string {
  return t('Tick the box above first.')
}

// refreshedText says that a release found the figures too old: new ones
// were asked for, and nothing was sent.
export function refreshedText (): string {
  return t('transfer_figures_updated')
}

/*
 * Directions
 */

// Direction is where a transfer moves money: into the pool (a supply, or
// unlent money lent) or to the wallet (a withdrawal, or unlent money sent).
// A check step lists the recent transfers of its own direction.
export type Direction = 'intoPool' | 'toWallet'
export const INTO_POOL: Direction = 'intoPool'
export const TO_WALLET: Direction = 'toWallet'

// opDirection is an operation's direction: the server's, or, without one,
// from its kind. A sweep to a wallet has a swap leg; one into supply has
// none.
export function opDirection (op: LendingOp): Direction {
  if (op.direction === INTO_POOL || op.direction === TO_WALLET) return op.direction
  return op.kind === OpSupply || (op.kind === OpSweep && !op.leg) ? INTO_POOL : TO_WALLET
}

/*
 * The open transfer
 */

export type TransferKind = typeof OpSupply | typeof OpWithdraw | typeof OpSweep

// OpenTransfer is the one transfer whose execute call was sent and got
// neither an operation nor a refusal. It is kept for the session, outside
// any view, so that a transfer dialog opened again settles the same
// previewID, with the same coin, amount and figures, and offers no new
// transfer. lost is set once a call for it went without a usable answer:
// from then on only settle calls are sent, which never start anything,
// until an operation or a refusal comes back. While it isn't set, an error
// of the API means that nothing is open, and the transfer is dropped.
export interface OpenTransfer<P = any> {
  kind: TransferKind
  direction: Direction
  previewID: string
  preview: P
  // market is the market coin, as USDC.
  market: string
  // dest is the wallet asset a transfer to the wallet pays, or null for
  // one into the pool. Bitcoin's asset ID is 0: it is never tested for
  // being falsy.
  dest: number | null
  // inputs are the exact inputs of the preview sent, and form what the
  // dialog had fixed for them (TransferOptions.form): a dialog opened again
  // restores those, never anything worked out from the preview.
  inputs: unknown
  form?: unknown
  lost: boolean
}

let open: OpenTransfer | null = null

export function openTransfer (): OpenTransfer | null {
  return open
}

// forgetOpen drops the open transfer, as a test does between cases.
export function forgetOpen (): void {
  open = null
}

// previewSymbols are the market coins of the previews seen this session, by
// token ID, for naming an operation's coin when the rates and pools have
// none.
const previewSymbols = new Map<string, string>()

export function previewSymbol (tokenID: string): string {
  if (open?.preview?.tokenID === tokenID && typeof open.preview.symbol === 'string' && open.preview.symbol) return open.preview.symbol
  return previewSymbols.get(tokenID) ?? ''
}

/*
 * The hook
 */

// TransferPreview is what every preview carries.
export interface TransferPreview {
  previewID: string
  tokenID: string
  symbol?: string
  ops?: LendingOp[]
  preparing?: boolean
}

// TransferSpec is what one kind of transfer gives the shared code.
export interface TransferSpec<I, P extends TransferPreview, E> {
  kind: TransferKind
  previewPath: string
  executePath: string
  // request is a preview request's body for inputs.
  request: (inp: I) => Record<string, unknown>
  // key names inputs: two with the same key are the same inputs.
  key: (inp: I) => string
  // matches reports whether a preview answers inputs: a preview echoing
  // other inputs is dropped.
  matches: (pv: P, inp: I) => boolean
  direction: (pv: P) => Direction
  dest: (pv: P) => number | null
  // problem words a failed preview, r being the answer, or null for a
  // preview of other inputs than asked.
  problem: (r: any) => E
  // quantity is what a preview would move, when it may differ from what
  // was asked for (a lowered take-out, a whole balance swept): a refresh
  // for the same inputs that moves another quantity clears the password.
  quantity?: (pv: P) => string
  // grows reports whether inputs ask for a quantity that rises on its own
  // between previews, as "All" of a balance that earns interest does: a
  // refresh that moves a little more than the last one, and in all a little
  // more than when the password was last cleared (grewLittle), is then no
  // change. One that moves less, or much more, is.
  grows?: (inp: I) => boolean
  // refusal words a refusal of an execute call that had an answer.
  refusal: (code: number, details?: RefusalDetails) => string
}

export interface TransferOptions<I> {
  market: string
  inputs: I | null
  // checking is set while the check step is shown: previews are asked for
  // then, until the button is pressed.
  checking: boolean
  // form is what the dialog fixed for these inputs, kept with the open
  // transfer once the button is pressed.
  form?: unknown
}

// useTransfer is a transfer dialog's previews, approval, execute and settle.
// A dialog opened while a transfer of its kind is open takes it over
// (adopted): it settles it and shows it, frozen, with its figures. The
// dialog that opens is chosen by the open transfer's kind (transferForm).
export function useTransfer<I, P extends TransferPreview, E> (spec: TransferSpec<I, P, E>, o: TransferOptions<I>) {
  const [adopted] = useState<OpenTransfer<P> | null>(() => (open?.kind === spec.kind ? open : null))
  const [, setTick] = useState(0)
  const rerender = useCallback(() => setTick(x => x + 1), [])
  const [preview, setPreview] = useState<P | null>(adopted?.preview ?? null)
  // previewAt is when the shown preview was asked for: its age counts from
  // the request.
  const [previewAt, setPreviewAt] = useState(0)
  const [previewFor, setPreviewFor] = useState('')
  // previewErr is the problem of the last preview asked for, and errFor
  // the inputs it answered, as previewFor is the preview's.
  const [previewErr, setPreviewErr] = useState<E | null>(null)
  const [errFor, setErrFor] = useState('')
  const [shown, setShown] = useState<LendingOp[]>(adopted?.preview.ops ?? [])
  const [highlight, setHighlight] = useState<string[]>([])
  const [frozen, setFrozen] = useState(Boolean(adopted))
  const [pw, setPW] = useState('')
  const [sending, setSending] = useState(false)
  // note is what the last answer had to say, and noteKind which kind of
  // answer it was. A password the server didn't take goes when another is
  // typed. Every note outlasts a changed amount, whose line follows it: it
  // still says what the last attempt came to.
  const [note, setNoteText] = useState('')
  const noteKind = useRef<NoteKind>('')
  const setNote = useCallback((text: string, kind: NoteKind = text ? 'other' : '') => { setNoteText(text); noteKind.current = kind }, [])
  // refreshed is set when execute found the preview too old and asked for a
  // new one instead of sending.
  const [refreshed, setRefreshed] = useState(false)
  // changed is set when a refreshed preview for the same inputs moves
  // another amount than the one the typed password confirmed.
  const [changed, setChanged] = useState(false)
  // lastFit is the inputs and quantity of the last preview, and base the
  // quantity when the password was last cleared, or of the first preview
  // of these inputs: an "All" that grows is measured from it (grows).
  const lastFit = useRef<{ key: string, quantity: string, base: string } | null>(null)
  // clearPW clears the password, and the quantity a rise is measured from
  // becomes that of the preview shown.
  const clearPW = useCallback(() => {
    setPW('')
    if (lastFit.current) lastFit.current.base = lastFit.current.quantity
  }, [])
  // waiting is set while a lost call is being settled.
  const [waiting, setWaiting] = useState(() => {
    if (adopted) adopted.lost = true
    return Boolean(adopted)
  })
  // asked counts the answers the settle calls got, so each one schedules
  // the next.
  const [asked, setAsked] = useState(0)
  // callGen identifies the execute or settle call whose answer counts: one
  // that arrives after a later call started, or after the operation was
  // found in the list, is ignored.
  const callGen = useRef(0)
  const [opID, setOpID] = useState('')
  const [answeredOp, setAnsweredOp] = useState<LendingOp | null>(null)
  const [now, setNow] = useState(Date.now())
  // again is bumped to ask for a new preview at once, as after a refusal.
  const [again, setAgain] = useState(0)
  const previewGen = useRef(0)
  const mounted = useRef(true)
  const hadPreview = useRef(Boolean(adopted))
  const shownRef = useRef<LendingOp[]>(adopted?.preview.ops ?? [])
  const specRef = useRef(spec)
  specRef.current = spec
  const optsRef = useRef(o)
  optsRef.current = o
  const way = opID !== ''

  useEffect(() => {
    mounted.current = true
    lending.loadOps()
    if (!lending.rates) lending.fetchRates()
    if (!lending.pools) lending.fetchPools()
    const k = lending.subscribe(rerender)
    return () => {
      mounted.current = false
      previewGen.current++
      lending.unsubscribe(k)
    }
  }, [])

  // holding is set while a phone slide is pressed (hold). An answer that
  // arrives then is parked, the latest one only, and shown at the release,
  // unless a later request started since or a transfer is open by then: the
  // release confirms the figures on screen for the whole drag.
  const holding = useRef(false)
  const parked = useRef<{ g: number, inp: I, r: any, askedAt: number } | null>(null)

  // fetchPreview asks for a preview of inputs. An answer to an earlier
  // request, or one that arrives once the button was pressed or while a
  // transfer is open, is dropped, and so is one for other inputs than
  // asked.
  const fetchPreview = useCallback(async (inp: I) => {
    const g = ++previewGen.current
    const askedAt = Date.now()
    const r = await postWithin(specRef.current.previewPath, specRef.current.request(inp), PREVIEW_TIMEOUT_MS)
    if (g !== previewGen.current || !mounted.current || open) return
    if (holding.current) {
      parked.current = { g, inp, r, askedAt }
      return
    }
    showPreview(inp, r, askedAt)
  }, [])

  // showPreview shows the answer r to a preview request for inp.
  const showPreview = useCallback((inp: I, r: any, askedAt: number) => {
    const s = specRef.current
    const pv = r?.ok ? r.preview as P | undefined : undefined
    if (!pv?.previewID) {
      setPreviewErr(s.problem(r))
      setErrFor(s.key(inp))
      return
    }
    if (!s.matches(pv, inp)) {
      setPreviewErr(s.problem(null))
      setErrFor(s.key(inp))
      return
    }
    if (pv.symbol) previewSymbols.set(pv.tokenID, pv.symbol)
    const q = s.quantity?.(pv)
    const k = s.key(inp)
    if (q !== undefined) {
      const last = lastFit.current
      if (last?.key !== k) {
        lastFit.current = { key: k, quantity: q, base: q }
      } else if (last.quantity !== q && !(s.grows?.(inp) && grewLittle(last.base, last.quantity, q))) {
        setPW('')
        setChanged(true)
        lastFit.current = { key: k, quantity: q, base: q }
      } else {
        last.quantity = q
      }
    }
    setPreviewErr(null)
    setPreview(pv)
    setPreviewAt(askedAt)
    setPreviewFor(s.key(inp))
    const m = mergeShown(shownRef.current, pv.ops ?? [])
    shownRef.current = m.shown
    setShown(m.shown)
    if (m.added.length && hadPreview.current) {
      setHighlight(h => [...h, ...m.added])
      clearPW()
    }
    hadPreview.current = true
  }, [])

  // The check step's previews: one now, then each PREVIEW_REFRESH_MS after
  // the last one answered or timed out, until the button is pressed. None
  // is asked for while a transfer of another kind is open: that one is
  // settled first, by its own dialog.
  const inputsKey = o.inputs ? spec.key(o.inputs) : ''
  // Any change of inputs clears a typed password: it confirmed others. A
  // preview and its problem belong to the visit that asked for them: a
  // return to the same inputs, also by Back and within PREVIEW_FRESH_MS,
  // starts with no figures and needs a new preview before anything can be
  // confirmed. A problem met on the way never hides behind an older
  // preview of the inputs returned to. A frozen transfer keeps its preview.
  const lastKey = useRef(inputsKey)
  useEffect(() => {
    if (lastKey.current === inputsKey) return
    lastKey.current = inputsKey
    setChanged(false)
    setRefreshed(false)
    if (frozen) return
    clearPW()
    setPreview(null)
    setPreviewFor('')
    setPreviewAt(0)
    setPreviewErr(null)
    setErrFor('')
  }, [inputsKey])
  useEffect(() => {
    if (!o.checking || way || frozen || !o.inputs) return
    const inputs = o.inputs
    let stopped = false
    let to: ReturnType<typeof setTimeout> | undefined
    const next = async () => {
      if (!open) await fetchPreview(inputs)
      if (!stopped) to = setTimeout(next, PREVIEW_REFRESH_MS)
    }
    next()
    return () => { stopped = true; clearTimeout(to); previewGen.current++; parked.current = null }
  }, [o.checking, way, frozen, inputsKey, again])

  // A clock for the preview's age and the stages' wording, read again when
  // the page is shown.
  const clock = o.checking || way
  useEffect(() => {
    if (!clock) return
    const tick = () => setNow(Date.now())
    const iv = setInterval(tick, 1000)
    document.addEventListener('visibilitychange', tick)
    return () => { clearInterval(iv); document.removeEventListener('visibilitychange', tick) }
  }, [clock])

  // answer acts on the answer to a call for pnd. An answer from a dialog
  // that has closed, or to a call since superseded, is ignored: the
  // dialog opened again settles the same previewID.
  const answer = useCallback((pnd: OpenTransfer, a: ExecuteAnswer, g: number) => {
    if (!mounted.current || g !== callGen.current || open !== pnd) return
    setSending(false)
    switch (a.kind) {
      case 'op':
        open = null
        setWaiting(false)
        setPW('')
        setAnsweredOp(a.op)
        setOpID(a.op.id)
        lending.reloadOps()
        return
      case 'refused':
        open = null
        setWaiting(false)
        clearPW()
        setNote(pnd.lost ? settledText() : specRef.current.refusal(a.code, a.details))
        setPreview(null)
        setPreviewFor('')
        setFrozen(false)
        setAgain(x => x + 1)
        return
      case 'lost':
        // From now on only settle calls are sent, and nothing typed is.
        pnd.lost = true
        setPW('')
        setWaiting(true)
        setAsked(x => x + 1)
        return
      case 'error':
        if (pnd.lost) {
          setAsked(x => x + 1)
          return
        }
        // Nothing is open: the error shows, and new figures come.
        open = null
        setWaiting(false)
        if (a.code === WRONG_PASSWORD) clearPW()
        setNote(apiErrorText(a), a.code === WRONG_PASSWORD ? 'password' : 'other')
        setFrozen(false)
    }
  }, [])

  // execute sends the previewed transfer, once. A preview older than
  // PREVIEW_FRESH_MS at the click, counted from its request, isn't sent: a
  // new one is asked for. Nothing is sent while any transfer is open.
  const execute = useCallback(async (pv: P) => {
    if (open) return
    // Pressing the button answers a changed amount.
    setChanged(false)
    if (Date.now() - previewAt > PREVIEW_FRESH_MS) {
      setNow(Date.now())
      setRefreshed(true)
      setAgain(x => x + 1)
      return
    }
    setRefreshed(false)
    const s = specRef.current
    const pnd: OpenTransfer<P> = open = {
      kind: s.kind,
      direction: s.direction(pv),
      previewID: pv.previewID,
      preview: pv,
      market: o.market,
      dest: s.dest(pv),
      inputs: optsRef.current.inputs,
      form: optsRef.current.form,
      lost: false
    }
    setFrozen(true)
    previewGen.current++
    setSending(true)
    setNote('')
    const g = ++callGen.current
    const r = await postWithin(s.executePath, { previewID: pnd.previewID, pass: pw }, EXECUTE_TIMEOUT_MS)
    answer(pnd, executeAnswer(r, pnd.previewID), g)
  }, [previewAt, pw, o.market])

  // settle asks for the final answer of the open transfer's lost call. It
  // never starts anything and sends no password.
  const settle = useCallback(async () => {
    const pnd = open
    if (!pnd || pnd.kind !== specRef.current.kind) return
    setSending(true)
    const g = ++callGen.current
    const r = await postWithin(specRef.current.executePath, { previewID: pnd.previewID, settle: true }, SETTLE_TIMEOUT_MS)
    answer(pnd, executeAnswer(r, pnd.previewID), g)
  }, [])

  // A lost call is settled on its own: at once when the dialog opens with
  // it, then RETRY_MS after each answer, until an operation or a refusal
  // comes back.
  useEffect(() => {
    if (!waiting || sending || !open) return
    const to = setTimeout(() => { settle() }, asked === 0 ? 0 : RETRY_MS)
    return () => clearTimeout(to)
  }, [waiting, asked, sending, settle])

  // The operation stored for the open transfer, once the operations list
  // shows it, settles it as an answer would, even while a call is out: that
  // call's answer is then ignored.
  const mine = open?.kind === spec.kind ? open : null
  const pendingOp = mine ? (lending.ops ?? []).find(op => op.previewID === mine.previewID) : undefined
  useEffect(() => {
    if (!pendingOp || !open) return
    open = null
    callGen.current++
    setSending(false)
    setWaiting(false)
    setPW('')
    setOpID(pendingOp.id)
  }, [pendingOp?.id])

  // While money is on its way, the operations are read again now and then,
  // besides the reads that lending notes start.
  useEffect(() => {
    if (!way) return
    const iv = setInterval(() => lending.reloadOps(), FOLLOW_MS)
    return () => clearInterval(iv)
  }, [way])

  const op = opID ? (lending.ops ?? []).find(x => x.id === opID) ?? (answeredOp?.id === opID ? answeredOp : null) : null

  // The figures are those of the inputs shown, or of the transfer sent:
  // when the inputs change, the old ones go.
  const current = frozen || (o.inputs !== null && previewFor !== '' && previewFor === spec.key(o.inputs)) ? preview : null
  // So do the problems: one of other inputs never stands in for these.
  const currentErr = o.inputs !== null && errFor === spec.key(o.inputs) ? previewErr : null
  const fresh = Boolean(current && now - previewAt <= PREVIEW_FRESH_MS)

  return {
    // adopted is the open transfer this dialog took over, or null.
    adopted,
    preview: current,
    previewErr: currentErr,
    fresh,
    shown,
    highlight,
    frozen,
    sending,
    note: [note, !changed ? '' : app.appSettings.sendRequiresPassword ? t('transfer_amount_changed_password') : t('transfer_amount_changed')].filter(Boolean).join(' '),
    setNote,
    // answerNote is the note of the last answer alone, without the line of a
    // changed amount: a refusal's, a settled call's or an error's. Each
    // means that nothing was sent (goneText).
    answerNote: note,
    // refreshed is set when the last confirmation found the figures too old
    // and sent nothing (refreshedText).
    refreshed,
    waiting,
    pw,
    // Typing a password again answers a changed amount, and a password the
    // server didn't take. Emptying the field is a clear like any other
    // (clearPW): a rise is measured from there.
    setPW: (v: string) => {
      if (!v) {
        clearPW()
        return
      }
      setPW(v)
      setChanged(false)
      if (noteKind.current === 'password') setNote('')
    },
    now,
    way,
    op,
    // hold is told when a phone slide is pressed and let go: while it is
    // pressed, a preview that arrives waits for the release (holding).
    hold: (on: boolean) => {
      holding.current = on
      if (on) return
      const p = parked.current
      parked.current = null
      if (p && p.g === previewGen.current && mounted.current && !open) showPreview(p.inp, p.r, p.askedAt)
    },
    // execute sends the shown preview, when there is one.
    // Only the current visit's preview is sent: current needs previewFor,
    // which every change of inputs drops, to match the inputs shown.
    execute: () => { if (current) execute(current) },
    // reset forgets everything of the last transfer: the next check step
    // asks for a fresh approval.
    reset: () => {
      callGen.current++
      setFrozen(false)
      setSending(false)
      setWaiting(false)
      setAsked(0)
      setNote('')
      setRefreshed(false)
      setPW('')
      setChanged(false)
      lastFit.current = null
      setPreviewErr(null)
      setPreviewAt(0)
      setAgain(x => x + 1)
      setOpID('')
      setAnsweredOp(null)
      setPreview(null)
      setPreviewFor('')
      setShown([])
      shownRef.current = []
      setHighlight([])
      hadPreview.current = false
    }
  }
}

export type Transfer = ReturnType<typeof useTransfer>
