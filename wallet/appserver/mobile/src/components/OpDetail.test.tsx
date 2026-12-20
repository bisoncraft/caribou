import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { loadLocale } from '@caribou/shared/intl'
import { SupportedAsset } from '@caribou/shared/registry'
import { postJSON } from '@caribou/shared/http'
import { LendingOp, lending } from '@caribou/shared/lending'
import { applyLending, makeAsset, makeMarket, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import { isFlow } from '../nav'
import OpDetailScreen from './OpDetail'
import { OpRow } from './TxRow'

const USDC_TOKEN = '17208628f84f5d6ad33f0da3bbbeb27ffcb398eac501a31bd6ad2011e36133a1'
const ethID = 60
const usdcEthID = 60001

let replies: Record<string, unknown> = {}

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(async () => ({ ok: false })),
  getJSON: vi.fn(async (path: string) => replies[path] ?? { ok: false })
}))

const bal = (available: number) => ({ available, locked: 0, immature: 0, stamp: '', other: {} })

function setup () {
  app.user = makeUser([
    makeAsset(ethID, 'eth', { name: 'Ethereum', unitInfo: makeUnitInfo('ETH', 1e9), wallet: makeWallet(ethID, { balance: bal(1e9) }) }),
    makeAsset(usdcEthID, 'usdc.eth', {
      name: 'USDC',
      unitInfo: makeUnitInfo('USDC', 1e6),
      assetClass: 'Cash',
      wallet: makeWallet(usdcEthID, { balance: bal(0) }),
      token: { networkID: ethID, name: 'USDC', unitInfo: makeUnitInfo('USDC', 1e6), definition: makeWalletDefinition(), contractAddress: '' }
    } as Partial<SupportedAsset>)
  ], { [ethID]: 3000, [usdcEthID]: 1 })
  app.prepareTickerAssets()
  applyLending([makeMarket('USDC', 100, 0, 100)])
}

// supply is a finished first supply of 100 USDC from Ethereum: the swap
// delivered 99.7 USDC and 0.2 USDC opened the account.
const supply: LendingOp = {
  id: 's1', kind: 'supply', state: 'SUPPLIED', outcome: 'done', direction: 'intoPool', tokenID: USDC_TOKEN, walletAssetID: usdcEthID,
  tokenDecimals: 6, walletAtoms: '100000000', creation: true, delivered: '99700000', fees: '200000', supplied: '99500000',
  leg: { depositAddress: '0xdeposit', depositTxID: '0xdeptx' }, createdAt: '2026-12-16T11:50:00Z', endedAt: '2026-12-16T11:58:07Z'
}

// withdrawal is a finished take-out of 500 USDC to Ethereum.
const withdrawal: LendingOp = {
  id: 'w1', kind: 'withdraw', state: 'WITHDRAWN', outcome: 'done', direction: 'toWallet', tokenID: USDC_TOKEN, walletAssetID: usdcEthID,
  tokenDecimals: 6, amount: '499990000', fees: '10000', walletAtoms: '499000000', interestToken: '1500000',
  leg: { depositAddress: 'near-w1', destTxIDs: ['0xpayout'] }, relayer: { txHash: 'NearHash1' },
  createdAt: '2026-12-16T11:50:00Z', endedAt: '2026-12-16T11:58:07Z'
}

// active is a take-out under way that can no longer be settled.
const active: LendingOp = {
  ...withdrawal, id: 'a1', state: 'SUBMIT_UNKNOWN', outcome: 'active', fees: undefined, walletAtoms: undefined, interestToken: undefined,
  endedAt: undefined, canDismiss: true, leg: { depositAddress: 'near-a1' }
}

let nav: ReturnType<typeof fakeNav>

async function serve (ops: LendingOp[]) {
  replies['/api/rhea/ops'] = { ok: true, ops }
  lending.loadOps()
  await vi.waitFor(() => expect(lending.ops).toHaveLength(ops.length))
}

async function show (ui: JSX.Element) {
  await act(async () => { render(<WithNav nav={nav}>{ui}</WithNav>) })
  await act(async () => { await Promise.resolve() })
}

const text = () => document.body.textContent ?? ''
const posted = () => vi.mocked(postJSON).mock.calls.map(c => c[0])

beforeAll(async () => {
  await loadLocale('en-US', 'mobile-op-detail-test', true)
})

beforeEach(() => {
  replies = {}
  vi.mocked(postJSON).mockReset()
  vi.mocked(postJSON).mockImplementation(async (path: string) => {
    if (path === '/api/rhea/withdraw/result') return { ok: true, result: { known: true, released: '500000000', fee: '10000' } }
    if (path === '/api/wallettx') return { ok: true, tx: { id: '0xdeptx', fees: 100000 } }
    return { ok: false }
  })
  resetApp()
  lending.reset()
  setup()
  nav = fakeNav(() => vi.fn())
})

afterEach(() => {
  cleanup()
})

describe('a lending row in Activity', () => {
  it('opens the details screen, which takes the whole frame', async () => {
    await show(<OpRow op={withdrawal} />)
    fireEvent.click(screen.getByRole('button'))
    expect(nav.push.mock.calls).toEqual([[{ kind: 'opDetail', opID: 'w1' }]])
    expect(isFlow({ kind: 'opDetail', opID: 'w1' })).toBe(true)
  })
})

describe('the details screen', () => {
  it('shows a finished supply', async () => {
    await serve([supply])
    await show(<OpDetailScreen opID="s1" />)
    expect(screen.getByRole('heading', { name: 'Started earning' })).toBeInTheDocument()
    await vi.waitFor(() => expect(text()).toContain('$0.80'))
    for (const s of ['You put in', '100 USDC', 'From Ethereum', '99.50 USDC', 'What it cost', 'The swap', 'Opening your lending account, one time',
      '0.0001 ETH · $0.30', 'Started', 'Finished', 'Transactions', 'Sent from your wallet', 'Swap deposit address']) {
      expect(text()).toContain(s)
    }
    expect(screen.getByRole('link', { name: 'View in block explorer' }).getAttribute('href')).toBe('https://etherscan.io/tx/0xdeptx')
    expect(screen.getByRole('button', { name: 'Copy Swap deposit address' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Stop checking on it' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(nav.back).toHaveBeenCalledTimes(1)
    expect(posted()).toEqual(['/api/wallettx'])
  })

  it('shows a finished take-out', async () => {
    await serve([withdrawal])
    await show(<OpDetailScreen opID="w1" />)
    expect(screen.getByRole('heading', { name: 'Took out' })).toBeInTheDocument()
    await vi.waitFor(() => expect(text()).toContain('The pool released'))
    for (const s of ['Paid to your wallet', '499 USDC', 'To Ethereum', '$1.50 interest, before fees', "RHEA's fee", '$1.00', 'The pool request, on NEAR']) {
      expect(text()).toContain(s)
    }
    const links = screen.getAllByRole('link', { name: 'View in block explorer' }).map(a => a.getAttribute('href'))
    expect(links).toEqual(['https://etherscan.io/tx/0xpayout', 'https://nearblocks.io/txns/NearHash1'])
    expect(posted()).toEqual(['/api/rhea/withdraw/result'])
  })

  it('shows one under way, and opens the confirmation to stop checking', async () => {
    await serve([active])
    await show(<OpDetailScreen opID="a1" />)
    expect(document.querySelectorAll('.lend-title').length).toBe(1)
    expect(text()).toContain('Started')
    expect(text()).not.toContain('Finished')
    expect(text()).not.toContain('What it cost')
    fireEvent.click(screen.getByRole('button', { name: 'Stop checking on it' }))
    expect(screen.getByText('Stop checking on this transfer?')).toBeInTheDocument()
    expect(nav.push).not.toHaveBeenCalled()
    expect(posted()).toEqual([])
  })

  it('has a fixed header, so money lent from the account is never called taking out', async () => {
    const lend: LendingOp = {
      ...withdrawal, id: 'p1', kind: 'sweep', direction: 'intoPool', state: 'SUBMITTED', outcome: 'active', amount: '25000000',
      fees: undefined, walletAtoms: undefined, interestToken: undefined, endedAt: undefined, leg: undefined, relayer: undefined
    }
    await serve([lend])
    await show(<OpDetailScreen opID="p1" />)
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Details')
    expect(screen.getByRole('heading', { name: 'Lending $25.00' })).toBeInTheDocument()
    expect(text()).not.toMatch(/Taking out/)
  })

  it('goes back once the operation is no longer listed', async () => {
    await serve([withdrawal])
    await show(<OpDetailScreen opID="w1" />)
    replies['/api/rhea/ops'] = { ok: true, ops: [] }
    await act(async () => { lending.reloadOps() })
    await vi.waitFor(() => expect(nav.back).toHaveBeenCalledTimes(1))
  })
})
