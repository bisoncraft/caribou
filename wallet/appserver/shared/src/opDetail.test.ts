import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import app from './application'
import { loadLocale } from './intl'
import { SupportedAsset, WalletTransaction } from './registry'
import { getJSON, postJSON } from './http'
import { LendingOp, lending } from './lending'
import { WithdrawResult } from './takeOut'
import { opDetail, opTxs, stamp, useOpDetail } from './opDetail'
import { applyLending, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from './testUtils'

let replies: Record<string, unknown> = {}

vi.mock('./http', () => ({
  postJSON: vi.fn(async () => ({ ok: false })),
  getJSON: vi.fn(async (path: string) => replies[path] ?? { ok: false, msg: 'not served' })
}))

const USDC_TOKEN = '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1'
const btcID = 0
const ethID = 60
const nearID = 397
const usdcEthID = 60001
const usdtEthID = 60002
const T0 = '2026-12-16T12:00:00Z'
const NOW = Date.parse(T0)
const ENDED = '2026-12-16T11:58:07Z'

const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

function dollar (id: number, symbol: string, ticker: string): SupportedAsset {
  return makeAsset(id, symbol, {
    name: ticker,
    unitInfo: makeUnitInfo(ticker, 1e6),
    assetClass: 'Cash',
    wallet: makeWallet(id, { balance: bal(0) }),
    token: { networkID: ethID, name: ticker, unitInfo: makeUnitInfo(ticker, 1e6), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

// USDC and USDT on Ethereum at $1, ETH at $3,000, BTC at $100,000 and NEAR
// at $2, with 100 USDC lent.
function setup () {
  app.user = makeUser([
    makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC', 1e8) }),
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
    makeAsset(nearID, 'near', { name: 'NEAR', unitInfo: makeUnitInfo('NEAR', 1e24) }),
    dollar(usdcEthID, 'usdc.eth', 'USDC'),
    dollar(usdtEthID, 'usdt.eth', 'USDT')
  ], { [btcID]: 100000, [ethID]: 3000, [nearID]: 2, [usdcEthID]: 1, [usdtEthID]: 1 })
  app.prepareTickerAssets()
  applyLending([makeMarket('USDC', 100, 0, 100)])
}

// supply is a first supply of 100 USDC from Ethereum: the swap delivered
// 99.7 USDC, the account manager took 0.2 USDC to open the account, and
// 99.5 USDC was lent.
function supply (over: Partial<LendingOp> = {}): LendingOp {
  return {
    id: 's1',
    kind: 'supply',
    state: 'SUPPLIED',
    outcome: 'done',
    direction: 'intoPool',
    tokenID: USDC_TOKEN,
    walletAssetID: usdcEthID,
    tokenDecimals: 6,
    walletAtoms: '100000000',
    creation: true,
    delivered: '99700000',
    fees: '200000',
    supplied: '99500000',
    leg: { depositAddress: '0xdeposit', depositTxID: '0xdeptx' },
    createdAt: '2026-12-16T11:50:00Z',
    endedAt: ENDED,
    ...over
  }
}

// withdrawal takes out 500 USDC to Ethereum: RHEA's fee is 0.01 USDC, the
// swap is sent 499.99 USDC and pays 499 USDC, and 1.50 USDC of it was
// interest.
function withdrawal (over: Partial<LendingOp> = {}): LendingOp {
  return {
    id: 'w1',
    kind: 'withdraw',
    state: 'WITHDRAWN',
    outcome: 'done',
    direction: 'toWallet',
    tokenID: USDC_TOKEN,
    walletAssetID: usdcEthID,
    tokenDecimals: 6,
    amount: '499990000',
    fees: '10000',
    walletAtoms: '499000000',
    interestToken: '1500000',
    leg: { depositAddress: 'near-w1', status: 'SUCCESS', destTxIDs: ['0xpayout'] },
    relayer: { txHash: 'NearHash1' },
    createdAt: '2026-12-16T11:50:00Z',
    endedAt: ENDED,
    ...over
  }
}

// RESULT is the pool's figures for it, with 0.004 USDC still lent as of a
// later reading.
const RESULT: WithdrawResult = { known: true, released: '500000000', fee: '10000', remaining: '4000', remainingAt: T0 }

// The deposit's network fee: 0.0001 ETH.
const DEPOSIT_TX = { id: '0xdeptx', fees: 100000 } as unknown as WalletTransaction

const lines = (ls: Array<{ label: string, value: string, notes?: string[] }>) => ls.map(l => [l.label, l.value, ...(l.notes ?? [])])

beforeAll(async () => {
  await loadLocale('en-US', 'op-detail-test', true)
})

beforeEach(() => {
  replies = {}
  vi.mocked(getJSON).mockClear()
  vi.mocked(postJSON).mockClear()
  resetApp()
  lending.reset()
  setup()
})

describe('the figures of a supply', () => {
  it('lists what went in, what was lent and every cost of a finished supply', () => {
    const d = opDetail(supply(), NOW, DEPOSIT_TX, null)
    expect(d.title).toBe('Started earning')
    expect(d.notice).toBeNull()
    expect(lines(d.figures)).toEqual([
      ['You put in', '100 USDC', '$100.00', 'From Ethereum'],
      ['Lent', '99.50 USDC', '$99.50']
    ])
    expect(lines(d.cost?.parts ?? [])).toEqual([
      ['The swap', '$0.30'],
      ['Opening your lending account, one time', '$0.20'],
      ['Network fee', '0.0001 ETH · $0.30']
    ])
    expect(d.cost?.total).toBe('$0.80')
    expect(d.started).toBe(stamp(Date.parse('2026-12-16T11:50:00Z')))
    expect(d.finished).toBe(stamp(Date.parse(ENDED)))
  })

  it("says what didn't start earning of a partial supply", () => {
    const d = opDetail(supply({ state: 'PARTIAL', outcome: 'partial', supplied: '60000000', stranded: '39500000' }), NOW, DEPOSIT_TX, null)
    expect(lines(d.figures)).toEqual([
      ['You put in', '100 USDC', '$100.00', 'From Ethereum'],
      ['Lent', '60 USDC', '$60.00'],
      ["Didn't start earning", '39.50 USDC', '$39.50']
    ])
    expect(d.cost?.total).toBe('$0.80')
  })

  it('leaves out what the record doesn’t hold yet for a supply under way, and the total with it', () => {
    const op = supply({ state: 'DELIVERING', outcome: 'active', delivered: undefined, fees: undefined, supplied: undefined, endedAt: undefined })
    const d = opDetail(op, NOW, DEPOSIT_TX, null)
    expect(d.title).toBe('Checking on your $100.00')
    expect(d.stages.length).toBeGreaterThan(0)
    expect(lines(d.figures)).toEqual([['You put in', '100 USDC', '$100.00', 'From Ethereum']])
    expect(lines(d.cost?.parts ?? [])).toEqual([['Network fee', '0.0001 ETH · $0.30']])
    expect(d.cost?.total).toBe('')
    expect(d.finished).toBe('')
  })

  it('claims nothing put in before the deposit is recorded', () => {
    const op = supply({ state: 'PENDING', outcome: 'active', leg: { depositAddress: '0xdeposit' }, delivered: undefined, fees: undefined, supplied: undefined })
    const d = opDetail(op, NOW, undefined, null)
    expect(d.figures).toEqual([])
    expect(d.cost).toBeNull()
  })

  it('shows no total while a part is unknown', () => {
    // The wallet has no record of the deposit: its fee isn't known.
    const d = opDetail(supply(), NOW, null, null)
    expect(lines(d.cost?.parts ?? []).map(l => l[0])).toEqual(['The swap', 'Opening your lending account, one time'])
    expect(d.cost?.total).toBe('')
    // The opening cost not yet recorded: left out, and the total with it.
    const e = opDetail(supply({ fees: undefined }), NOW, DEPOSIT_TX, null)
    expect(lines(e.cost?.parts ?? []).map(l => l[0])).toEqual(['The swap', 'Network fee'])
    expect(e.cost?.total).toBe('')
  })

  it('works out no swap cost between two coins', () => {
    // USDT put in, USDC lent: the record holds no proven dollar figures.
    const d = opDetail(supply({ walletAssetID: usdtEthID }), NOW, DEPOSIT_TX, null)
    expect(lines(d.cost?.parts ?? []).map(l => l[0])).toEqual(['Opening your lending account, one time', 'Network fee'])
    expect(d.cost?.total).toBe('')
  })

  it('adds no opening cost for a supply to an open account', () => {
    const d = opDetail(supply({ creation: false, fees: '0', supplied: '99700000' }), NOW, DEPOSIT_TX, null)
    expect(lines(d.cost?.parts ?? [])).toEqual([['The swap', '$0.30'], ['Network fee', '0.0001 ETH · $0.30']])
    expect(d.cost?.total).toBe('$0.60')
  })

  it('claims no amount lent for a failed supply', () => {
    const d = opDetail(supply({ state: 'REFUNDED', outcome: 'failed', delivered: undefined, fees: undefined, supplied: undefined }), NOW, DEPOSIT_TX, null)
    expect(d.figures.map(f => f.label)).toEqual(['You put in'])
    expect(d.cost?.total).toBe('')
  })
})

describe('the figures of a take-out', () => {
  it("lists the pool's figures, the payout and its costs once finished", () => {
    const d = opDetail(withdrawal(), NOW, undefined, RESULT)
    // What still earns is the account's latest reading, not a fact of this
    // operation: no line, whatever its size.
    expect(lines(d.figures)).toEqual([
      ['The pool released', '500 USDC', '$500.00'],
      ['Paid to your wallet', '499 USDC', '$499.00', 'To Ethereum', '$1.50 interest, before fees']
    ])
    // RHEA's fee is a cost, not one of the pool's figures.
    expect(lines(d.cost?.parts ?? [])).toEqual([["RHEA's fee", '$0.01'], ['The swap', '$0.99']])
    expect(d.cost?.total).toBe('$1.00')
  })

  it("lists the part money that wasn't earning covered, and never what still earns", () => {
    const d = opDetail(withdrawal(), NOW, undefined, { ...RESULT, drawnFromUnlent: '3000000', remaining: '500000000' })
    expect(lines(d.figures).map(l => l[0])).toEqual(['The pool released', "Covered by money that wasn't earning", 'Paid to your wallet'])
    expect(lines(d.figures)[1]).toEqual(["Covered by money that wasn't earning", '3 USDC', '$3.00'])
  })

  it('leaves out what is not known while it is under way', () => {
    const op = withdrawal({ state: 'SUBMITTED', outcome: 'active', fees: undefined, walletAtoms: undefined, interestToken: undefined, endedAt: undefined })
    const d = opDetail(op, NOW, undefined, null)
    expect(d.figures).toEqual([])
    expect(d.cost).toBeNull()
    expect(d.finished).toBe('')
  })

  it('shows no total without the payout', () => {
    const d = opDetail(withdrawal({ walletAtoms: undefined }), NOW, undefined, RESULT)
    expect(lines(d.cost?.parts ?? [])).toEqual([["RHEA's fee", '$0.01']])
    expect(d.cost?.total).toBe('')
  })

  it('pays a sweep’s fee in NEAR', () => {
    // 25 USDC not earning sent to Bitcoin: 0.003 NEAR, and the swap between
    // two coins has no proven cost.
    const op = withdrawal({
      kind: 'sweep', amount: '25000000', fees: '3000000000000000000000', walletAssetID: btcID, walletAtoms: '24900', interestToken: undefined,
      execMovement: { out: '25000000', returned: '0' }
    })
    const d = opDetail(op, NOW, undefined, null)
    expect(lines(d.figures)).toEqual([
      ['Taken out of Earn', '25 USDC', '$25.00'],
      ['Paid to your wallet', '0.000249 BTC', '$24.90', 'To Bitcoin']
    ])
    expect(lines(d.cost?.parts ?? [])).toEqual([["RHEA's fee", '0.003 NEAR (less than $0.01)']])
    expect(d.cost?.total).toBe('')
  })

  // Only the exec's recorded movement shows that money left the account:
  // before it, or when nothing left, the amount is the one asked for, and a
  // request that wasn't carried out names none.
  it('says a sweep took money out only once its exec moved it', () => {
    const sweep = (over: Partial<LendingOp>) => lines(opDetail(withdrawal({
      kind: 'sweep', amount: '25000000', fees: undefined, walletAssetID: btcID, walletAtoms: undefined, interestToken: undefined, ...over
    }), NOW, undefined, null).figures)
    expect(sweep({ state: 'SIGNED', outcome: 'active' })).toEqual([['Asked to take out', '25 USDC', '$25.00']])
    expect(sweep({ state: 'NOT_EXECUTED', outcome: 'failed' })).toEqual([])
    expect(sweep({ state: 'EXEC_FAILED', outcome: 'failed', execMovement: { out: '0', returned: '0' } })).toEqual([['Asked to take out', '25 USDC', '$25.00']])
    expect(sweep({ state: 'EXEC_FAILED', outcome: 'failed', execMovement: { out: '25000000', returned: '25000000' } })).toEqual([['Asked to take out', '25 USDC', '$25.00']])
    expect(sweep({ state: 'DELIVERING', outcome: 'active', execMovement: { out: '25000000', returned: '5000000' } })).toEqual([['Taken out of Earn', '20 USDC', '$20.00']])
  })

  it('lends unlent money with its NEAR fee', () => {
    const op = withdrawal({ kind: 'sweep', direction: 'intoPool', state: 'EXECUTED', amount: '25000000', fees: '3000000000000000000000', leg: undefined, walletAtoms: undefined })
    const d = opDetail(op, NOW, undefined, null)
    expect(lines(d.figures)).toEqual([['Lent', '25 USDC', '$25.00']])
    expect(d.cost?.total).toBe('less than $0.01')
  })
})

describe('the title of an ended operation', () => {
  // states lists a view's title, then its notice's title and text.
  const states = (d: ReturnType<typeof opDetail>) => [d.title, d.notice?.title ?? null, d.notice?.text ?? null]
  const PRESENT = /\bis earning|isn't earning|It's in your|is reading/

  it('is the row\'s, past tense, for a supply, with the end the dialog gave over its notice', () => {
    const ended = (over: Partial<LendingOp>) => states(opDetail(supply(over), NOW, DEPOSIT_TX, null))
    expect(ended({})).toEqual(['Started earning', null, null])
    expect(ended({ state: 'PARTIAL', outcome: 'partial', supplied: '60000000', stranded: '39500000' })).toEqual([
      'Some of it started earning', '', "$60.00 started earning interest. $39.50 arrived in your lending account but didn't start earning."
    ])
    expect(ended({ state: 'STRANDED', outcome: 'stranded', supplied: undefined, stranded: '99500000' })).toEqual([
      "Lending didn't go through", "$99.50 arrived but didn't start earning", 'It went to your lending account.'
    ])
    expect(ended({ state: 'REFUNDED', outcome: 'failed', delivered: undefined, supplied: undefined })).toEqual([
      "Lending didn't go through", 'Your money was sent back', 'Nothing was lent. It was sent back to your wallet on Ethereum, less fees.'
    ])
    expect(ended({ state: 'DELIVERY_FAILED', outcome: 'failed', delivered: undefined, supplied: undefined })).toEqual([
      "Lending didn't go through", '', "The swap service couldn't finish this, and Caribou saw no sign of the money coming back."
    ])
  })

  it('is the supply\'s for money lent from the account', () => {
    const lend = (over: Partial<LendingOp>) => withdrawal({ kind: 'sweep', direction: 'intoPool', amount: '25000000', leg: undefined, walletAtoms: undefined, interestToken: undefined, ...over })
    expect(states(opDetail(lend({ state: 'EXECUTED', supplied: '25000000' }), NOW, undefined, null))).toEqual(['Started earning', null, null])
    expect(states(opDetail(lend({ state: 'PARTIAL', outcome: 'partial', supplied: '22000000', stranded: '3000000' }), NOW, undefined, null))).toEqual([
      'Some of it started earning', '$22.00 of $25.00 started earning interest', "$3.00 stayed in your lending account and didn't start earning."
    ])
  })

  it('is the row\'s for money sent to the wallet', () => {
    const done = opDetail(withdrawal(), NOW, undefined, RESULT)
    expect(done.title).toBe('Took out')
    expect(done.notice).toMatchObject({ kind: 'ok', title: '' })
    const back = opDetail(withdrawal({ state: 'STRANDED', outcome: 'stranded', stranded: '499990000', walletAtoms: undefined }), NOW, undefined, null)
    expect(states(back)).toEqual(["Taking out didn't go through", '$499.99 came back to your lending account', "It didn't start earning again."])
    // A request not carried out keeps no sentence that holds only while the
    // dialog is open.
    const not = opDetail(withdrawal({ state: 'NOT_EXECUTED', outcome: 'failed', walletAtoms: undefined, fees: undefined }), NOW, undefined, null)
    expect(states(not)).toEqual(["Taking out didn't go through", "This request wasn't carried out", ''])
  })

  it('is the dialog\'s while it is under way', () => {
    expect(opDetail(withdrawal({ state: 'SUBMITTED', outcome: 'active' }), NOW, undefined, null).title).toBe('Taking out $499.99')
  })

  it('states nothing in the present once ended', () => {
    const ops = [
      supply({ state: 'PARTIAL', outcome: 'partial', supplied: '60000000', stranded: '39500000' }),
      supply({ state: 'STRANDED', outcome: 'stranded', stranded: '99500000' }),
      withdrawal({ kind: 'sweep', direction: 'intoPool', state: 'PARTIAL', outcome: 'partial', amount: '25000000', supplied: '22000000', stranded: '3000000', leg: undefined }),
      withdrawal({ kind: 'sweep', direction: 'intoPool', state: 'EXECUTED', amount: '25000000', supplied: '25000000', leg: undefined }),
      withdrawal({ state: 'STRANDED', outcome: 'stranded', stranded: '499990000' }),
      withdrawal({ state: 'NOT_EXECUTED', outcome: 'failed' })
    ]
    for (const o of ops) {
      const d = opDetail(o, NOW, DEPOSIT_TX, null)
      expect(`${d.title} ${d.notice?.title ?? ''} ${d.notice?.text ?? ''}`).not.toMatch(PRESENT)
    }
  })
})

describe('the transactions of an operation', () => {
  it("lists a supply's deposit, refund and deposit address", () => {
    const txs = opTxs(supply({ leg: { depositAddress: '0xdeposit', depositTxID: '0xdeptx', refundTxIDs: ['0xrefund'] } }))
    expect(txs).toEqual([
      { label: 'Sent from your wallet', id: '0xdeptx', url: 'https://etherscan.io/tx/0xdeptx' },
      { label: 'Sent back to your wallet', id: '0xrefund', url: 'https://etherscan.io/tx/0xrefund' },
      { label: 'Swap deposit address', id: '0xdeposit', url: null, address: true }
    ])
  })

  it("lists a take-out's payout, refund and pool request on NEAR", () => {
    const txs = opTxs(withdrawal({ leg: { depositAddress: 'near-w1', destTxIDs: ['0xpayout'], refundTxIDs: ['NearRefund'] } }))
    expect(txs).toEqual([
      { label: 'Paid to your wallet', id: '0xpayout', url: 'https://etherscan.io/tx/0xpayout' },
      { label: 'Sent back to your lending account', id: 'NearRefund', url: 'https://nearblocks.io/txns/NearRefund' },
      { label: 'The pool request, on NEAR', id: 'NearHash1', url: 'https://nearblocks.io/txns/NearHash1' },
      { label: 'Swap deposit address', id: 'near-w1', url: null, address: true }
    ])
  })

  it('lists nothing not recorded', () => {
    expect(opTxs(withdrawal({ leg: undefined, relayer: undefined }))).toEqual([])
  })
})

describe('following an operation', () => {
  async function serve (ops: LendingOp[]) {
    replies['/api/rhea/ops'] = { ok: true, ops }
    lending.loadOps()
    await vi.waitFor(() => expect(lending.ops).toHaveLength(ops.length))
  }

  it('reads the operation from the list, and closes once it is gone', async () => {
    await serve([withdrawal()])
    const gone = vi.fn()
    const { result } = renderHook(() => useOpDetail('w1', gone))
    expect(result.current.op?.id).toBe('w1')
    expect(gone).not.toHaveBeenCalled()
    replies['/api/rhea/ops'] = { ok: true, ops: [] }
    await act(async () => { lending.reloadOps() })
    await vi.waitFor(() => expect(gone).toHaveBeenCalledTimes(1))
  })

  it('follows a sweep into the pool, which the activity lists leave out', async () => {
    const lend = withdrawal({ id: 'p1', kind: 'sweep', direction: 'intoPool', state: 'SUBMITTED', outcome: 'active', leg: undefined, walletAtoms: undefined })
    await serve([lend])
    const gone = vi.fn()
    const { result } = renderHook(() => useOpDetail('p1', gone))
    expect(result.current.op?.id).toBe('p1')
    expect(gone).not.toHaveBeenCalled()
  })

  it('keeps a supply that failed before any money left the wallet, with its ending', async () => {
    const never = supply({ id: 'f1', state: 'FAILED', outcome: 'failed', leg: { depositAddress: '0xdeposit' }, delivered: undefined, fees: undefined, supplied: undefined })
    await serve([never])
    const gone = vi.fn()
    const { result } = renderHook(() => useOpDetail('f1', gone))
    expect(gone).not.toHaveBeenCalled()
    expect(result.current.detail?.title).toBe("Lending didn't go through")
    expect(result.current.detail?.notice?.text).toBe('Nothing was lent.')
  })

  it("reads a finished take-out's result and a supply's deposit, and sends nothing", async () => {
    vi.mocked(postJSON).mockImplementation(async (path: string) => {
      if (path === '/api/rhea/withdraw/result') return { ok: true, result: RESULT }
      if (path === '/api/wallettx') return { ok: true, tx: DEPOSIT_TX }
      return { ok: false }
    })
    await serve([withdrawal(), supply()])
    const w = renderHook(() => useOpDetail('w1', () => {}))
    await vi.waitFor(() => expect(w.result.current.detail?.figures[0]?.label).toBe('The pool released'))
    const s = renderHook(() => useOpDetail('s1', () => {}))
    await vi.waitFor(() => expect(s.result.current.detail?.cost?.total).toBe('$0.80'))
    expect(vi.mocked(postJSON).mock.calls.map(c => c[0]).sort()).toEqual(['/api/rhea/withdraw/result', '/api/wallettx'])
  })
})
