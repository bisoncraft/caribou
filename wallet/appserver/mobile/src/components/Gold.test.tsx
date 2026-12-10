import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import app from '@caribou/shared/application'
import State from '@caribou/shared/state'
import { loadLocale } from '@caribou/shared/intl'
import { postJSON } from '@caribou/shared/http'
import { SupportedAsset } from '@caribou/shared/registry'
import { goldEnglishStrings, makeAsset, makeUnitInfo, makeUser, makeWallet, makeWalletDefinition, resetApp } from '@caribou/shared/testUtils'
import { fakeNav, WithNav } from '../navTestUtils'
import Gold from './Gold'
import { GoldCard } from './Portfolio'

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
  // null leaves the token without a wallet.
  xautAtoms?: number | null
  paxgAtoms?: number
  ethAtoms?: number | null
  priced?: boolean
}

function balance (atoms: number) {
  return { available: atoms, immature: 0, locked: 0, stamp: '', other: {} }
}

function goldToken (id: number, symbol: string, unit: string, name: string, cFactor: number, atoms: number | null): SupportedAsset {
  return makeAsset(id, symbol, {
    name,
    unitInfo: makeUnitInfo(unit, cFactor),
    assetClass: 'Gold',
    wallet: atoms === null ? undefined : makeWallet(id, { balance: balance(atoms) }),
    token: { networkID: ethID, name, unitInfo: makeUnitInfo(unit, cFactor), definition: makeWalletDefinition(), contractAddress: '' }
  } as Partial<SupportedAsset>)
}

function setApp ({ xautAtoms = 0, paxgAtoms = 0, ethAtoms = 1e8, priced = true }: Fixture) {
  const assets = [
    makeAsset(ethID, 'eth', {
      name: 'Ethereum',
      unitInfo: makeUnitInfo('ETH', 1e9),
      wallet: ethAtoms === null ? undefined : makeWallet(ethID, { balance: balance(ethAtoms) }),
      info: { availablewallets: [makeWalletDefinition({ type: 'rpc' })], network: { priority: true } }
    } as Partial<SupportedAsset>),
    goldToken(xautID, 'xaut.eth', 'XAUT', 'Tether Gold', 1e6, xautAtoms),
    goldToken(paxgID, 'paxg.eth', 'PAXG', 'PAX Gold', 1e9, xautAtoms === null ? null : paxgAtoms)
  ]
  app.user = makeUser(assets, priced ? { [ethID]: 3000, [xautID]: XAUT_RATE, [paxgID]: PAXG_RATE } : { [ethID]: 3000 })
  app.prepareTickerAssets()
}

async function setup (fx: Fixture) {
  setApp(fx)
  const nav = fakeNav(vi.fn)
  let r: ReturnType<typeof render> | undefined
  await act(async () => { r = render(<WithNav nav={nav}><Gold /></WithNav>) })
  return { nav, ...(r as ReturnType<typeof render>) }
}

beforeAll(async () => {
  await loadLocale('en-US', 'gold-mobile-test', true)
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

describe('mobile Gold screen', () => {
  it('shows the no-gold state with prices and the calculator', async () => {
    await setup({})
    expect(screen.getByText('No gold yet')).toBeInTheDocument()
    expect(screen.getByText('$3,648.43')).toBeInTheDocument()
    expect(screen.getByText('$117.30')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Buy gold' })).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'Sell gold' })).toBeNull()
    expect(screen.getByText('0.02740')).toBeInTheDocument()
  })

  it('leaves the price and calculator out of the no-gold state without a rate', async () => {
    await setup({ priced: false })
    expect(screen.getByText('The gold price is not available right now, so only weights are shown.')).toBeInTheDocument()
    expect(screen.queryByLabelText('What would')).toBeNull()
  })

  it('shows the holding in troy ounces with its value, and the trade buttons', async () => {
    const { nav } = await setup({ xautAtoms: 214000 })
    const card = screen.getByRole('region', { name: 'Gold held' })
    expect(within(card).getByText('0.2140')).toBeInTheDocument()
    expect(within(card).getByText('$780.76')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Buy gold' }))
    expect(nav.push).toHaveBeenLastCalledWith({ kind: 'goldBuy' })
    fireEvent.click(screen.getByRole('button', { name: 'Sell gold' }))
    expect(nav.push).toHaveBeenLastCalledWith({ kind: 'goldSell' })
  })

  it('stores the chosen unit, including one from the More units sheet', async () => {
    await setup({ xautAtoms: 214000 })
    fireEvent.click(screen.getByRole('button', { name: 'grams' }))
    expect(State.fetchLocal(State.goldUnitLK)).toBe('g')
    expect(screen.getByText('6.656')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'More units' }))
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: /^carats/ }))
    expect(State.fetchLocal(State.goldUnitLK)).toBe('ct')
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('shows weights only when a held token has no price', async () => {
    await setup({ xautAtoms: 214000, priced: false })
    expect(screen.getByText('The gold price is not available right now, so only weights are shown.')).toBeInTheDocument()
    expect(within(screen.getByRole('region', { name: 'Gold held' })).queryByText(/\$/)).toBeNull()
    expect(within(screen.getByRole('region', { name: 'Holdings' })).queryByText(/\$/)).toBeNull()
  })

  it('disables Sell gold when only PAX Gold is held', async () => {
    await setup({ paxgAtoms: 1e9, ethAtoms: 0 })
    expect(screen.getByRole('button', { name: 'Sell gold' })).toBeDisabled()
    expect(screen.getByText("PAX Gold can't be sold here yet, but it can be sent to another wallet or exchange to sell there.")).toBeInTheDocument()
    expect(screen.queryByText('Selling gold takes a little ETH for the network fee, and this wallet has none yet.')).toBeNull()
  })

  it('lists one holdings row per Gold ticker, largest first, each opening its asset screen', async () => {
    const { nav } = await setup({ xautAtoms: 150000, paxgAtoms: 64000000 })
    const rows = within(screen.getByRole('region', { name: 'Holdings' })).getAllByRole('button')
    expect(rows.map(r => r.textContent)).toEqual([
      expect.stringMatching(/^Tether GoldXAUT · Ethereum0\.15000 oz t/),
      expect.stringMatching(/^PAX GoldPAXG · Ethereum0\.06400 oz t/)
    ])
    fireEvent.click(rows[1])
    expect(nav.push).toHaveBeenCalledWith({ kind: 'asset', ticker: 'PAXG' })
  })

  it('gives each comparison chip one state and switches to solid gold', async () => {
    await setup({ xautAtoms: 214000 })
    const door = screen.getByRole('button', { name: 'Door' })
    expect(door).toHaveAttribute('aria-pressed', 'true')
    expect(door.querySelector('.ico-check')).toBeNull()
    expect(screen.getByRole('button', { name: 'Surfboard' }).querySelector('.ico-check')).not.toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Solid gold' }))
    expect(screen.getByRole('button', { name: 'Solid gold' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByText('Count it in')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Rings' }).querySelector('.ico-check')).toBeNull()
  })

  it('marks a newly crossed rung beside the caption', async () => {
    setApp({ xautAtoms: 214000 })
    const first = render(<WithNav nav={fakeNav(vi.fn)}><Gold /></WithNav>)
    const stored = State.fetchLocal(State.goldRungLK)
    first.unmount()
    State.storeLocal(State.goldRungLK, stored - 1)
    await setup({ xautAtoms: 214000 })
    expect(screen.getByText('New').parentElement).toHaveTextContent('NewA golden door, 2.1 times over.')
  })

  it('sets up Tether Gold in a sheet before buying, then opens Buy gold', async () => {
    const { nav } = await setup({ xautAtoms: null, ethAtoms: null })
    fireEvent.click(screen.getByRole('button', { name: 'Buy gold' }))
    const sheet = screen.getByRole('dialog')
    expect(within(sheet).getByText('Tether Gold needs to be added to this wallet before it can be bought. This also sets up Ethereum, which Tether Gold runs on.')).toBeInTheDocument()
    // Ethereum is the token's one network, so there is nothing to choose.
    expect(within(sheet).queryByRole('checkbox')).toBeNull()
    expect(within(sheet).queryByText('Which networks would you like to activate?')).toBeNull()
    expect(nav.push).not.toHaveBeenCalled()
    await act(async () => { fireEvent.click(within(sheet).getByRole('button', { name: 'Add Tether Gold' })) })
    expect(postJSON).toHaveBeenCalledWith('/api/newwallet', { assetID: ethID, walletType: 'rpc', config: {} })
    expect(nav.push).toHaveBeenCalledWith({ kind: 'goldBuy' })
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('keeps the activation sheet open with its error when activation fails', async () => {
    const { nav } = await setup({ xautAtoms: null, ethAtoms: null })
    vi.mocked(postJSON).mockImplementationOnce(async () => ({ ok: false, msg: 'no provider' }))
    fireEvent.click(screen.getByRole('button', { name: 'Buy gold' }))
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Add Tether Gold' })) })
    expect(within(screen.getByRole('dialog')).getByRole('alert')).toHaveTextContent('no provider')
    expect(nav.push).not.toHaveBeenCalled()
  })
})

describe('Portfolio Gold card', () => {
  function card (fx: Fixture) {
    setApp(fx)
    const nav = fakeNav(vi.fn)
    render(<WithNav nav={nav}><GoldCard /></WithNav>)
    return { nav, row: screen.getByRole('button') }
  }

  it('shows the token names, the weight in the chosen unit and the value, and opens the gold screen', () => {
    State.storeLocal(State.goldUnitLK, 'g')
    const { nav, row } = card({ xautAtoms: 150000, paxgAtoms: 64000000 })
    expect(row).toHaveTextContent(/^GoldTether Gold · PAX Gold6\.656 g\$780\.94$/)
    expect(row.querySelector('.ico-chevron-left')).not.toBeNull()
    fireEvent.click(row)
    expect(nav.push).toHaveBeenCalledWith({ kind: 'gold' })
  })

  it('names only the token held', () => {
    expect(card({ paxgAtoms: 1e9 }).row).toHaveTextContent(/^GoldPAX Gold/)
  })

  it('reads None yet with no gold, with no price quoted', () => {
    const { nav, row } = card({})
    expect(row).toHaveTextContent(/^GoldNone yet$/)
    expect(row.querySelector('.ico-chevron-left')).not.toBeNull()
    fireEvent.click(row)
    expect(nav.push).toHaveBeenCalledWith({ kind: 'gold' })
  })

  it('shows the weight alone without a price', () => {
    State.storeLocal(State.goldUnitLK, 'g')
    const { row } = card({ xautAtoms: 214000, priced: false })
    expect(row).toHaveTextContent(/^GoldTether Gold6\.656 g$/)
    expect(row.querySelector('.ico-chevron-left')).not.toBeNull()
    cleanup()
    expect(card({ priced: false }).row).toHaveTextContent(/^GoldNone yet$/)
  })
})
