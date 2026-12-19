// Every order of a short list of events, for the lending store: the user
// state's answers (at start, on a socket close, on lock and unlock), pair and
// operations answers, lending notes, lock and unlock, while the server goes
// from a restore's lookup to an account found, from a lookup to none found,
// from lending never used to in use, and from a lookup to none found to in
// use.
//
// Each request is answered with the server's state when it was sent, and the
// answers arrive in every order the test can make, between and after the
// other events. Once every answer has arrived, the store must hold what the
// server last said, and no pair or operations request may have been sent
// while lending wasn't in use. Whether a request may be sent is worked out
// by the simulated client from the answers and notes it has delivered, not
// read from the store.
//
// Orders that lead to a state already explored are not played again: the
// rest of the walk from that state is the same. The number of orders is
// still counted, through the states they pass.
import { beforeAll, describe, expect, it, vi } from 'vitest'
import app from './application'
import { getJSON } from './http'
import { loadLocale } from './intl'
import { CoreNote, LendingPair, SupportedAsset } from './registry'
import { LendingOp, LendingSummary, lending } from './lending'
import { makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'

vi.mock('./http', () => ({
  postJSON: vi.fn(async () => ({ ok: true })),
  getJSON: vi.fn(async () => ({ ok: false }))
}))

vi.mock('./ws', () => ({
  default: { connect: vi.fn(), disconnect: vi.fn(), registerRoute: vi.fn() }
}))

const usdcEthID = 60001
const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

function user () {
  const usdc = makeAsset(usdcEthID, 'usdc.eth', {
    name: 'USDC',
    unitInfo: makeUnitInfo('USDC', 1e6),
    assetClass: 'Cash',
    wallet: makeWallet(usdcEthID, { balance: bal(100e6) }),
    token: { networkID: 60, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
  const eth = makeAsset(60, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(60, { balance: bal(1e9) }) })
  return makeUser([eth, usdc], { 60: 3000, [usdcEthID]: 1 })
}

// The server's lending side in each phase: a summary (in use), or none (a
// lending part absent from the user state, and a pair with neither summary
// nor error).
const unknown = { status: 'unknown' as const }
const lookup = (): LendingSummary => ({
  revision: 1,
  lookup: { pending: true, status: 'pending' },
  markets: [makeMarket('USDC', 0, 0, null, { decimals: 0, lent: unknown, unlent: unknown, collateral: unknown, debt: unknown, interestAllPeriods: unknown, interestThisPeriod: unknown, interestInBalance: unknown, interestSince: undefined })]
})
const account = (revision: number): LendingSummary => ({ revision, mca: 'mca.near', markets: [makeMarket('USDC', 50, 0, 50)] })
const op: LendingOp = { id: 'op1', kind: 'supply', state: 'SUPPLIED', outcome: 'done', tokenID: 'usdc', walletAssetID: usdcEthID, createdAt: '2026-12-16T10:00:00Z', leg: { depositAddress: '0x1' } }

interface Phase { summary: LendingSummary | null, ops: LendingOp[] }
// The events besides answers. change moves the server to its next phase,
// and the next note tells of it. lock and unlock end and start the session.
// refetch reads the user state again, as the app does when its socket
// closes.
type Step = 'change' | 'note' | 'lock' | 'unlock' | 'refetch'

interface Scenario { name: string, phases: Phase[], steps: Step[] }

const scenarios: Scenario[] = [
  { name: 'from a lookup to an account found', phases: [{ summary: lookup(), ops: [] }, { summary: account(2), ops: [] }], steps: ['change', 'note', 'lock', 'unlock', 'refetch'] },
  { name: 'from a lookup to none found', phases: [{ summary: lookup(), ops: [] }, { summary: null, ops: [] }], steps: ['change', 'note', 'lock', 'unlock', 'refetch'] },
  { name: 'from never used to in use', phases: [{ summary: null, ops: [] }, { summary: account(1), ops: [op] }], steps: ['change', 'note', 'lock', 'unlock', 'refetch'] },
  {
    name: 'from a lookup to none found to in use',
    phases: [{ summary: lookup(), ops: [] }, { summary: null, ops: [] }, { summary: account(2), ops: [op] }],
    steps: ['change', 'note', 'change', 'note']
  }
]

// nextSteps lists the steps that may come next: the k-th note follows the
// k-th change and unlock follows lock. A socket close reads the user state
// only within a session, so refetch is never between lock and unlock.
function nextSteps (all: Step[], done: Step[]): Step[] {
  const left = [...all]
  for (const s of done) left.splice(left.indexOf(s), 1)
  const count = (x: Step, in_: Step[]) => in_.filter(y => y === x).length
  return [...new Set(left)].filter(s => {
    if (s === 'note' && count('note', done) >= count('change', done)) return false
    if (s === 'unlock' && !done.includes('lock')) return false
    if (s === 'refetch' && done.includes('lock') && !done.includes('unlock')) return false
    return true
  })
}

// A pending request's tag is the part of its answer that differs between
// phases, which stands for the answer in the state's key.
interface Pending { id: number, path: string, tag: string, answer: unknown, resolve: (v: unknown) => void }

// Use is the client's own account of whether lending is in use, from what
// it has been told within the session: the answer to the latest request
// that has arrived (by when it was sent), and the latest note. A note means
// lending is in use, and an answer to a request sent before it can't say
// otherwise.
interface Use { floor: number, latest: { id: number, used: boolean } | null, noted: number | null }

// World runs one order of events against the real store and application,
// with the server and the network simulated.
class World {
  phase = 0
  locked = false
  pending: Pending[] = []
  nextID = 0
  done: Step[] = []
  use: Use = { floor: 0, latest: null, noted: null }
  // strays lists the pair and operations requests sent while lending wasn't
  // in use.
  strays: string[] = []
  // base holds the store's counters at the start, which carry over from
  // earlier plays: the state's key counts from them.
  base: Record<string, number>

  constructor (readonly scenario: Scenario) {
    resetApp()
    this.base = counters()
    vi.mocked(getJSON).mockImplementation((path: string) => this.request(path))
  }

  inUse (): boolean {
    const { latest, noted } = this.use
    if (noted !== null && (!latest || latest.id <= noted)) return true
    return Boolean(latest?.used)
  }

  // heard records an arrived answer in the client's account of use. An
  // answer without a session ends it, and what was sent before is of the
  // old one.
  heard (p: Pending) {
    const a = p.answer as { ok: boolean, user?: { lending?: LendingPair }, portfolio?: LendingPair }
    if (p.path === '/api/user' && a.ok && !a.user) {
      this.use = { floor: this.nextID, latest: null, noted: null }
      return
    }
    if (p.id <= this.use.floor || !a.ok) return
    let used: boolean
    if (p.path === '/api/user') used = Boolean(a.user?.lending?.lending)
    else if (p.path === '/api/rhea/portfolio') used = Boolean(a.portfolio?.lending)
    else return
    if (!this.use.latest || p.id > this.use.latest.id) this.use.latest = { id: p.id, used }
  }

  // key describes everything the rest of a play depends on: the server, the
  // steps taken, the requests in flight with their answers, the client's
  // account of use, and the store and session. Counters are taken from the
  // start of the play, and times are left out.
  key (): string {
    const c = counters()
    const rel = Object.fromEntries(Object.entries(c).map(([k, v]) => [k, Math.max(0, v - this.base[k])]))
    const store = lending as unknown as Record<string, unknown>
    return JSON.stringify([
      this.phase, this.locked, [...this.done].sort(), this.strays.length, this.use,
      this.pending.map(p => [p.id, p.path, p.tag]),
      rel, store.inUse, store.pair, store.known, store.opList, store.opsLoaded, store.opsWanted, store.inFlight, store.again,
      Boolean(app.user), app.authed
    ])
  }

  get server (): Phase {
    return this.scenario.phases[this.phase]
  }

  pairNow (): LendingPair {
    return { balances: { [usdcEthID]: bal(100e6), 60: bal(1e9) }, lending: this.server.summary }
  }

  request (path: string): Promise<unknown> {
    let answer: unknown
    switch (path) {
      case '/api/user': {
        if (this.locked) {
          answer = { ok: true, inited: true, lang: app.lang, langs: [] }
          break
        }
        const u = { ...user(), ...(this.server.summary ? { lending: this.pairNow() } : {}) }
        answer = { ok: true, inited: true, lang: app.lang, langs: [], user: u }
        break
      }
      case '/api/rhea/portfolio':
        if (!this.inUse()) this.strays.push(path)
        answer = this.locked ? { ok: false } : { ok: true, portfolio: this.pairNow() }
        break
      case '/api/rhea/ops':
        if (!this.inUse()) this.strays.push(path)
        answer = this.locked ? { ok: false } : { ok: true, ops: this.server.summary ? this.server.ops : [] }
        break
      default:
        return Promise.resolve({ ok: false })
    }
    const tag = this.locked ? 'locked' : JSON.stringify(path === '/api/rhea/ops' ? (answer as { ops: LendingOp[] }).ops.map(o => o.id) : this.server.summary)
    return new Promise(resolve => this.pending.push({ id: ++this.nextID, path, tag, answer, resolve }))
  }

  // answerable lists the requests whose answers may arrive next. The user
  // state's answers arrive in the order they were asked: the session itself
  // is the shell's, and only the lending part of the answer is the store's.
  answerable (): Pending[] {
    const firstUser = this.pending.find(p => p.path === '/api/user')
    return this.pending.filter(p => p.path !== '/api/user' || p === firstUser)
  }

  async answer (id: number) {
    const i = this.pending.findIndex(p => p.id === id)
    const [p] = this.pending.splice(i, 1)
    this.heard(p)
    p.resolve(p.answer)
    await settle()
  }

  // ready reports whether a step can happen now. The socket that carries
  // notes connects once the app has a session, so a note waits for one,
  // unless the server's session is locked and the note is lost. The unlock
  // screen shows once the lock's answer is in, so unlock waits for it.
  ready (s: Step): boolean {
    switch (s) {
      case 'note':
        return this.locked || Boolean(app.user)
      case 'refetch':
        return !this.locked && Boolean(app.user)
      case 'unlock':
        return !this.pending.some(p => p.path === '/api/user')
    }
    return true
  }

  async step (s: Step) {
    this.done.push(s)
    switch (s) {
      case 'change':
        this.phase++
        break
      case 'note':
        // The socket is closed while the session is locked: the note is lost.
        if (!this.locked) {
          this.use.noted = this.nextID
          app.notify({ type: 'rheasummary', revision: 0 } as unknown as CoreNote)
        }
        break
      case 'lock':
        this.locked = true
        app.fetchAppState()
        break
      case 'refetch':
        app.fetchAppState()
        break
      case 'unlock':
        this.locked = false
        app.fetchAppState()
        // The views come back with the session; the operations view asks
        // for its list again.
        lending.loadOps()
        break
    }
    await settle()
  }
}

// counters reads the store's request and session counters.
function counters (): Record<string, number> {
  const store = lending as unknown as Record<string, number>
  return { issued: store.issued, applied: store.applied, noted: store.noted, opsIssued: store.opsIssued, opsApplied: store.opsApplied, session: store.session }
}

async function settle () {
  for (let i = 0; i < 30; i++) await Promise.resolve()
}

// run plays one order: the app starts and an operations view opens, then
// each choice is either a step or the answer to a pending request (by its
// number). It returns the world and the choices open at the end.
async function run (scenario: Scenario, choices: string[]): Promise<{ w: World, open: string[] }> {
  const w = new World(scenario)
  app.fetchAppState()
  lending.loadOps()
  await settle()
  for (const c of choices) {
    if (c in stepNames) await w.step(c as Step)
    else await w.answer(Number(c))
  }
  const open = w.answerable().map(p => String(p.id))
  for (const s of nextSteps(scenario.steps, w.done)) if (w.ready(s)) open.unshift(s)
  return { w, open }
}

const stepNames: Record<Step, true> = { change: true, note: true, lock: true, unlock: true, refetch: true }

beforeAll(async () => {
  await loadLocale('en-US', 'lending-order-test', true)
})

describe.each(scenarios)('every order of events, $name', (scenario) => {
  it('ends with what the server last said, and asks nothing while lending is unused', async () => {
    const last = scenario.phases[scenario.phases.length - 1]
    const expected = last.summary
    // orders holds, for each state explored, the number of orders that
    // lead from it to the end.
    const orders = new Map<string, number>()
    let ends = 0
    // Depth-first over every sequence of choices, each replayed from the
    // start, past states already explored.
    const walk = async (choices: string[]): Promise<number> => {
      const { w, open } = await run(scenario, choices)
      const key = w.key()
      const seen = orders.get(key)
      if (seen !== undefined) return seen
      let n = 0
      if (open.length > 0) {
        for (const c of open) n += await walk([...choices, c])
      } else {
        n = 1
        ends++
        const where = choices.join(',')
        expect(w.strays, where).toEqual([])
        expect(w.done.length, where).toBe(scenario.steps.length)
        expect(app.user, where).toBeTruthy()
        if (expected) {
          expect(lending.inUse, where).toBe(true)
          expect(lending.pair?.lending?.revision, where).toBe(expected.revision)
          expect(lending.state(), where).toBe('complete')
          expect(lending.ops?.map(o => o.id), where).toEqual(last.ops.map(o => o.id))
        } else {
          expect(lending.inUse, where).toBe(false)
          expect(lending.pair, where).toBeNull()
          expect(lending.state(), where).toBe('none')
        }
        expect(w.inUse(), where).toBe(Boolean(expected))
      }
      orders.set(key, n)
      return n
    }
    const total = await walk([])
    expect(total).toBeGreaterThan(1000)
    expect(orders.size).toBeGreaterThan(100)
    expect(ends).toBeGreaterThan(0)
  }, 60000)
})
