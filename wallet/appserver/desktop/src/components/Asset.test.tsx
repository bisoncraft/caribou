import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import app from '@caribou/shared/application'
import { WalletTransaction } from '@caribou/shared/registry'
import { TxType } from '@caribou/shared/tx'
import { makeAsset, makeUnitInfo, makeUser, makeWallet, resetApp } from '@caribou/shared/testUtils'
import { postJSON } from '@caribou/shared/http'
import Asset from './Asset'

vi.mock('@caribou/shared/http', () => ({
  postJSON: vi.fn(),
  getJSON: vi.fn(async () => ({ ok: true, swaps: [], assets: [] }))
}))

const btcID = 0

// history is 30 receives, newest first, the receive of n BTC at time 1000 - n.
// Their amounts identify the rows on screen.
const history: WalletTransaction[] = Array.from({ length: 30 }, (_, i) => ({
  type: TxType.Receive,
  id: `tx-${i + 1}`,
  amount: (i + 1) * 1e8,
  fees: 0,
  timestamp: 1000 - i,
  blockNumber: 1,
  networkID: btcID,
  assetID: btcID,
  additionalData: {},
  isUserOp: false,
  userOpTxID: '',
  confirmed: true,
  rejected: false
}))

// The mock serves history the way the server does: a request with a refID
// returns a page that begins with the refID transaction.
function serveHistory (_path: string, body: any) {
  const start = body.refID ? history.findIndex(t => t.id === body.refID) : 0
  return { ok: true, txs: history.slice(start, start + body.n), moreAvailable: start + body.n < history.length }
}

// shownAmounts reads the whole-coin amount of every transaction row on the
// current page.
function shownAmounts (container: HTMLElement): number[] {
  return Array.from(container.querySelectorAll('.activity-row .text-right > div:first-child'))
    .map(el => parseInt((el.textContent ?? '').replace(/[^0-9.]/g, ''), 10))
}

beforeEach(() => {
  resetApp()
  vi.mocked(postJSON).mockReset()
  vi.mocked(postJSON).mockImplementation(async (path: string, body: any) => serveHistory(path, body))
  app.user = makeUser([makeAsset(btcID, 'btc', { name: 'Bitcoin', unitInfo: makeUnitInfo('BTC'), wallet: makeWallet(btcID) })])
  app.prepareTickerAssets()
})

afterEach(() => {
  cleanup()
  resetApp()
})

describe('Asset transaction pager', () => {
  it('loads the next batch without repeating the cursor row', async () => {
    let r: ReturnType<typeof render> | undefined
    await act(async () => { r = render(<Asset ticker="BTC" />) })
    const { container } = r as ReturnType<typeof render>
    expect(shownAmounts(container)).toEqual([1, 2, 3, 4, 5])

    // The first batch holds 25 rows, five display pages. The sixth page needs
    // the second batch.
    for (let i = 0; i < 5; i++) {
      await act(async () => { fireEvent.click(screen.getByLabelText('Next page')) })
    }
    expect(vi.mocked(postJSON)).toHaveBeenCalledWith('/api/txhistory', expect.objectContaining({ refID: 'tx-25' }))
    expect(shownAmounts(container)).toEqual([26, 27, 28, 29, 30])
  })
})
