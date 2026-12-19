import { describe, expect, it } from 'vitest'
import { LendingOp, OpSupply, OpWithdraw } from './lending'
import { INTO_POOL, SLIDE_OFF, TO_WALLET, newestShown, slideKey } from './transfer'

const op = (over: Partial<LendingOp>): LendingOp => ({
  id: 'w', kind: OpWithdraw, state: 'EXECUTED', outcome: 'active', tokenID: 'usdc', walletAssetID: 0, tokenDecimals: 6, createdAt: '2026-12-16T12:00:00Z', ...over
})

describe('slideKey', () => {
  const line = (o: LendingOp) => o.amount ?? ''

  it('is off while the slide is not allowed', () => {
    expect(slideKey(false, OpSupply, INTO_POOL, [1], [], line)).toBe(SLIDE_OFF)
  })

  it('changes with whether a listed leg was inferred, and with what its row says', () => {
    const leg = { depositAddress: 'd', status: 'SUCCESS' }
    const key = (o: LendingOp) => slideKey(true, OpWithdraw, TO_WALLET, [1], [o], line)
    const base = key(op({ leg }))
    expect(key(op({ leg }))).toBe(base)
    expect(key(op({ leg: { ...leg, inferred: true } }))).not.toBe(base)
    expect(key(op({ leg, amount: '1' }))).not.toBe(base)
    expect(slideKey(true, OpWithdraw, TO_WALLET, [1], [op({ leg })], () => 'repriced')).not.toBe(base)
  })

  it('leaves out the amounts and line of a row behind "and N more", but not where it stands', () => {
    const at = (m: number) => new Date(Date.parse('2026-12-16T12:00:00Z') - m * 60_000).toISOString()
    const rows = (hidden: Partial<LendingOp>) => [1, 2, 3].map(i => op({ id: `n${i}`, createdAt: at(i) })).concat(op({ id: 'old', createdAt: at(9), ...hidden }))
    const key = (hidden: Partial<LendingOp>, l = line) => slideKey(true, OpWithdraw, TO_WALLET, [1], rows(hidden), l)
    const base = key({})
    expect(key({ amount: '7' })).toBe(base)
    expect(slideKey(true, OpWithdraw, TO_WALLET, [1], rows({}), o => o.id === 'old' ? 'repriced' : line(o))).toBe(base)
    expect(key({ state: 'WITHDRAWN' })).not.toBe(base)
    expect(key({ leg: { depositAddress: 'd', inferred: true } })).not.toBe(base)
  })
})

describe('newestShown', () => {
  it('shows the three newest, newest first, and counts the rest', () => {
    const ops = ['2026-12-16T10:00:00Z', '2026-12-16T12:00:00Z', '2026-12-16T09:00:00Z', '2026-12-16T11:00:00Z'].map((createdAt, i) => op({ id: `o${i}`, createdAt }))
    const { rows, more } = newestShown(ops)
    expect(rows.map(o => o.id)).toEqual(['o1', 'o3', 'o0'])
    expect(more).toBe(1)
    expect(newestShown(ops.slice(0, 2)).more).toBe(0)
  })
})
