import { describe, expect, it } from 'vitest'
import { WalletTransaction } from './registry'
import { TxType, appendTxPage } from './tx'

function tx (id: string, networkID: number, timestamp: number, confirmed = timestamp !== 0): WalletTransaction {
  return {
    type: TxType.Send,
    id,
    amount: 1,
    fees: 0,
    timestamp,
    blockNumber: 0,
    networkID,
    assetID: networkID,
    additionalData: {},
    isUserOp: false,
    userOpTxID: '',
    confirmed,
    rejected: false
  }
}

const keys = (txs: WalletTransaction[]) => txs.map(t => `${t.networkID}:${t.id}`)

describe('appendTxPage', () => {
  it('drops the inclusive cursor row that opens a page', () => {
    const loaded = [tx('a', 0, 300), tx('b', 0, 200)]
    const page = [tx('b', 0, 200), tx('c', 0, 100), tx('d', 0, 50)]
    expect(keys(appendTxPage(loaded, page))).toEqual(['0:a', '0:b', '0:c', '0:d'])
  })

  it('ends on the last row the server sent when a loaded row comes back further down', () => {
    // A pending transaction mined between requests can reappear below the
    // cursor rather than as the first row.
    const loaded = [tx('p', 0, 0), tx('a', 0, 300)]
    const page = [tx('a', 0, 300), tx('b', 0, 200), tx('p', 0, 150)]
    expect(keys(appendTxPage(loaded, page))).toEqual(['0:a', '0:b', '0:p'])
  })

  it('keeps the same ID on two networks as two rows', () => {
    const loaded = [tx('x', 0, 300)]
    const page = [tx('x', 60, 200)]
    expect(keys(appendTxPage(loaded, page))).toEqual(['0:x', '60:x'])
  })

  it('moves a repeated row to its page position and takes the page copy', () => {
    const pending = tx('a', 0, 0, false)
    const confirmed = tx('a', 0, 250, true)
    const out = appendTxPage([pending, tx('b', 0, 200)], [confirmed, tx('c', 0, 100)])
    expect(keys(out)).toEqual(['0:b', '0:a', '0:c'])
    expect(out[1]).toBe(confirmed)
  })

  it('follows the server when the cursor row moved to the top', () => {
    // The cursor P was stored again and is now the newest row, so the page
    // requested from it repeats every loaded row. The list must end on B, the
    // server's last row, for the next request to resume from it.
    let loaded = appendTxPage([tx('A', 0, 300), tx('B', 0, 200), tx('P', 0, 100)], [tx('P', 0, 400), tx('A', 0, 300), tx('B', 0, 200)])
    expect(keys(loaded)).toEqual(['0:P', '0:A', '0:B'])
    loaded = appendTxPage(loaded, [tx('B', 0, 200), tx('Z', 0, 50)])
    expect(keys(loaded)).toEqual(['0:P', '0:A', '0:B', '0:Z'])
  })

  it('drops a row repeated within the page itself', () => {
    const out = appendTxPage([], [tx('a', 0, 300), tx('a', 0, 300), tx('b', 0, 200)])
    expect(keys(out)).toEqual(['0:a', '0:b'])
  })

  it('adds nothing when the page holds only loaded rows', () => {
    const loaded = [tx('a', 0, 300), tx('b', 0, 200)]
    expect(keys(appendTxPage(loaded, [tx('b', 0, 200)]))).toEqual(['0:a', '0:b'])
    expect(keys(appendTxPage(loaded, []))).toEqual(['0:a', '0:b'])
  })

  it('does not modify the loaded array', () => {
    const loaded = [tx('a', 0, 300)]
    appendTxPage(loaded, [tx('a', 0, 300), tx('b', 0, 200)])
    expect(keys(loaded)).toEqual(['0:a'])
  })
})
