import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import app from '@caribou/shared/application'
import State from '@caribou/shared/state'
import { loadLocale } from '@caribou/shared/intl'
import { SupportedAsset } from '@caribou/shared/registry'
import { goldEnglishStrings, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { postJSON } from '@caribou/shared/http'
import Gold from './Gold'

const english = goldEnglishStrings()

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(async (path: string) => path === '/api/locale' ? english : { ok: true, txs: [], moreAvailable: false }),
  getJSON: vi.fn(async () => ({ ok: true, swaps: [] }))
}))

const ethID = 60
const xautID = 60001
const paxgID = 60002
const XAUT_RATE = 3648.43
const PAXG_RATE = 3651.2

interface Fixture {
  xautAtoms?: number
  paxgAtoms?: number
  ethAtoms?: number
  priced?: boolean
}

function goldToken (id: number, symbol: string, unit: string, name: string, cFactor: number, atoms: number): SupportedAsset {
  return makeAsset(id, symbol, {
    name,
    unitInfo: makeUnitInfo(unit, cFactor),
    assetClass: 'Gold',
    wallet: makeWallet(id, { balance: { available: atoms, immature: 0, locked: 0, stamp: '', other: {} } }),
    token: { networkID: ethID, name, unitInfo: makeUnitInfo(unit, cFactor), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

// setup builds a wallet with Ethereum, XAUT (6 decimals) and PAXG (9 wallet
// decimals), then renders the view.
async function setup ({ xautAtoms = 0, paxgAtoms = 0, ethAtoms = 1e8, priced = true }: Fixture) {
  const assets = [
    makeAsset(ethID, 'eth', {
      name: 'Ethereum',
      unitInfo: makeUnitInfo('ETH', 1e9),
      wallet: makeWallet(ethID, { balance: { available: ethAtoms, immature: 0, locked: 0, stamp: '', other: {} } })
    }),
    goldToken(xautID, 'xaut.eth', 'XAUT', 'Tether Gold', 1e6, xautAtoms),
    goldToken(paxgID, 'paxg.eth', 'PAXG', 'PAX Gold', 1e9, paxgAtoms)
  ]
  app.user = makeUser(assets, priced ? { [ethID]: 3000, [xautID]: XAUT_RATE, [paxgID]: PAXG_RATE } : { [ethID]: 3000 })
  app.prepareTickerAssets()
  let r: ReturnType<typeof render> | undefined
  await act(async () => { r = render(<Gold />) })
  return r as ReturnType<typeof render>
}

beforeAll(async () => {
  await loadLocale('en-US', 'gold-view-test', true)
  // jsdom has no canvas; GoldLeaf renders hidden without a context.
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
})

beforeEach(() => {
  resetApp()
  window.localStorage.removeItem(State.goldUnitLK)
  window.localStorage.removeItem(State.goldRungLK)
})

afterEach(() => {
  cleanup()
})

describe('Gold view', async () => {
  it('shows the empty state with prices and the calculator when no gold is held', async () => {
    await setup({})
    expect(screen.getByText('No gold yet')).toBeInTheDocument()
    expect(screen.getByText('$3,648.43')).toBeInTheDocument()
    expect(screen.getByText('$117.30')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Buy gold' })).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'Sell gold' })).toBeNull()
    // $100 of gold is 0.8525 g.
    expect(screen.getByText('0.02740')).toBeInTheDocument()
  })

  it('drops the calculator result and its caption for an empty amount', async () => {
    await setup({})
    const input = screen.getByLabelText('What would')
    fireEvent.change(input, { target: { value: '' } })
    expect(screen.queryByText('Beaten into gold leaf')).toBeNull()
    fireEvent.change(input, { target: { value: '0' } })
    expect(screen.queryByText('Beaten into gold leaf')).toBeNull()
  })

  it('leaves the price and calculator out of the empty state without a rate', async () => {
    await setup({ priced: false })
    expect(screen.getByText('The gold price is not available right now, so only weights are shown.')).toBeInTheDocument()
    expect(screen.queryByLabelText('What would')).toBeNull()
  })

  it('shows the holding in troy ounces with its value', async () => {
    await setup({ xautAtoms: 214000 })
    const card = screen.getByRole('region', { name: 'Gold held' })
    expect(within(card).getByText('0.2140')).toBeInTheDocument()
    expect(within(card).getAllByText('troy ounces').map(e => e.tagName)).toEqual(['SPAN', 'BUTTON'])
    expect(within(card).getByText('$780.76')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Sell gold' })).toBeEnabled()
  })

  it('stores the chosen unit and reads it back', async () => {
    const { unmount } = await setup({ xautAtoms: 214000 })
    fireEvent.click(screen.getByRole('button', { name: 'grams' }))
    expect(State.fetchLocal(State.goldUnitLK)).toBe('g')
    unmount()
    await setup({ xautAtoms: 214000 })
    expect(screen.getByRole('button', { name: 'grams' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByText('6.656')).toBeInTheDocument()
  })

  it('shows weights only when a held token has no price', async () => {
    await setup({ xautAtoms: 214000, priced: false })
    expect(screen.getByText('The gold price is not available right now, so only weights are shown.')).toBeInTheDocument()
    const card = screen.getByRole('region', { name: 'Gold held' })
    expect(within(card).queryByText(/\$/)).toBeNull()
    expect(screen.queryByText(/about \$/)).toBeNull()
    expect(screen.queryByRole('columnheader', { name: 'Value' })).toBeNull()
  })

  it('disables Sell gold when only PAX Gold is held, without the ETH notice', async () => {
    await setup({ paxgAtoms: 1e9, ethAtoms: 0 })
    expect(screen.queryByText('Selling gold takes a little ETH for the network fee, and this wallet has none yet.')).toBeNull()
    expect(screen.getByRole('button', { name: 'Sell gold' })).toBeDisabled()
    expect(screen.getByText("PAX Gold can't be sold here yet, but it can be sent to another wallet or exchange to sell there.")).toBeInTheDocument()
  })

  it('says that selling takes ETH only when the ETH balance is zero', async () => {
    const notice = 'Selling gold takes a little ETH for the network fee, and this wallet has none yet.'
    const { unmount } = await setup({ xautAtoms: 214000, ethAtoms: 0 })
    expect(screen.getByText(notice)).toBeInTheDocument()
    unmount()
    await setup({ xautAtoms: 214000 })
    expect(screen.queryByText(notice)).toBeNull()
  })

  it('lists one holdings row per held Gold ticker, largest first', async () => {
    await setup({ xautAtoms: 150000, paxgAtoms: 64000000 })
    const rows = screen.getAllByRole('row').slice(1)
    expect(rows.map(r => within(r).getAllByRole('cell')[0].textContent)).toEqual(['Tether GoldXAUT · Ethereum', 'PAX GoldPAXG · Ethereum'])
    expect(within(rows[0]).getByText('70.1%')).toBeInTheDocument()
    // Weights share one number of decimals.
    expect(rows.map(r => within(r).getAllByRole('cell')[1].textContent)).toEqual(['0.15000 oz t', '0.06400 oz t'])
  })

  it('states the next goal\'s cost to three significant figures', async () => {
    await setup({ xautAtoms: 214000 })
    expect(screen.getByText('to go, about $108')).toBeInTheDocument()
  })

  it('gives each comparison chip one state and keeps kinds free of checks', async () => {
    await setup({ xautAtoms: 214000 })
    const door = screen.getByRole('button', { name: 'Door' })
    expect(door).toHaveAttribute('aria-pressed', 'true')
    expect(door.querySelector('svg')).toBeNull()
    const surfboard = screen.getByRole('button', { name: 'Surfboard' })
    expect(surfboard).toHaveAttribute('aria-pressed', 'false')
    expect(surfboard.querySelector('svg')).not.toBeNull()
    expect(screen.getByText('10 of 22 gilded')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Solid gold' }))
    expect(screen.getByText('Count it in')).toBeInTheDocument()
    const kinds = ['Rings', 'Coins', 'Gold bars', 'Vault bars'].map(name => screen.getByRole('button', { name }))
    for (const k of kinds) expect(k.querySelector('svg')).toBeNull()
    expect(kinds.map(k => k.getAttribute('aria-pressed'))).toEqual(['true', 'false', 'false', 'false'])
  })

  it('stores the first rung silently and marks a newly crossed one once', async () => {
    // 0.214 oz t covers a door (rung index 9 of the ladder) and more.
    const first = await setup({ xautAtoms: 214000 })
    const stored = State.fetchLocal(State.goldRungLK)
    expect(typeof stored).toBe('number')
    expect(screen.queryByText('New')).toBeNull()
    first.unmount()

    State.storeLocal(State.goldRungLK, stored - 1)
    await setup({ xautAtoms: 214000 })
    expect(State.fetchLocal(State.goldRungLK)).toBe(stored)
    // The crossed rung is the reference, so the mark sits beside the caption
    // and the once line is not repeated.
    const mark = screen.getByText('New')
    expect(mark.parentElement).toHaveTextContent('NewA golden door, 2.1 times over.')
    expect(screen.queryByText('A golden door.')).toBeNull()
    // With another reference picked, the mark carries the once line.
    fireEvent.click(screen.getByRole('button', { name: /Surfboard/ }))
    expect(screen.getByText('New').parentElement).toHaveTextContent('NewA golden door.')
  })

  it('keeps the observation page across a balance update with the same set', async () => {
    await setup({ xautAtoms: 214000 })
    const showOthers = screen.getByRole('button', { name: /Show others/ })
    fireEvent.click(showOthers)
    expect(showOthers).toHaveTextContent('2 of')
    // A small change leaves the eligible set as it was.
    act(() => {
      const w = app.user!.assets[xautID].wallet!
      w.balance = { ...w.balance, available: 214001 }
      for (const u of Object.values(app.balanceUpdaters)) u()
    })
    expect(screen.getByRole('button', { name: /Show others/ })).toHaveTextContent('2 of')
  })

  it('reads a decimal comma in the calculator as the trade dialogs do', async () => {
    await setup({})
    const input = screen.getByLabelText('What would')
    fireEvent.change(input, { target: { value: '100,00' } })
    // $100 of gold, not $10,000.
    expect(screen.getByText('0.02740')).toBeInTheDocument()
    // A character an amount does not take is refused.
    fireEvent.change(input, { target: { value: '$5' } })
    expect(input).toHaveValue('100,00')
  })

  it('marks the chosen unit among the More units', async () => {
    await setup({ xautAtoms: 214000 })
    fireEvent.click(screen.getByRole('button', { name: 'More units' }))
    const more = screen.getByRole('region', { name: 'More units' })
    fireEvent.click(within(more).getByRole('button', { name: /^tolas/ }))
    fireEvent.click(screen.getByRole('button', { name: 'More units' }))
    const pressed = within(screen.getByRole('region', { name: 'More units' })).getAllByRole('button').filter(b => b.getAttribute('aria-pressed') === 'true')
    expect(pressed.map(b => b.textContent?.startsWith('tolas'))).toEqual([true])
  })

  it('stops loading the activity history when the view closes', async () => {
    const pending: Array<{ ticker: string, resolve: (v: unknown) => void }> = []
    const history = vi.mocked(postJSON)
    const calls = () => history.mock.calls.filter(c => c[0] === '/api/txhistoryticker').length
    history.mockImplementation(async (path: string, body?: any) => {
      if (path === '/api/locale') return english
      if (path === '/api/txhistoryticker') return new Promise(resolve => { pending.push({ ticker: body.ticker, resolve }) })
      return { ok: true }
    })
    try {
      const { unmount } = await setup({ xautAtoms: 214000 })
      const before = calls()
      expect(before).toBeGreaterThan(0)
      unmount()
      // Each first batch has more behind it.
      await act(async () => {
        for (const p of pending.splice(0)) {
          const assetID = p.ticker === 'XAUT' ? xautID : paxgID
          p.resolve({ ok: true, txs: [{ id: `${p.ticker}-1`, assetID, type: 2, amount: 1, fees: 0, timestamp: 1 }], moreAvailable: true })
        }
      })
      expect(calls()).toBe(before)
    } finally {
      history.mockImplementation(async (path: string) => path === '/api/locale' ? english : { ok: true, txs: [], moreAvailable: false })
    }
  })
})
