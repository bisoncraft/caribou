// Money the records show was sent elsewhere: the server stamps a supply with
// final evidence whose refunds record a return to the account manager or to
// the intents verifier (returnedTo, core-design.md "Money the records show
// went elsewhere"). The screens that would say "can't tell where the money
// ended up" report that recorded hop instead, never who holds the money
// now. The front end reads no refunds of its own.

import { tvar } from './intl'
import { LendingOp, conventional } from './lending'
import { formatCash } from './cash'

// returnedText says where the records show the money was sent, or '' when
// the server stamped no return. ticker is the market coin's, or '' when it
// isn't known, which leaves the amount out.
export function returnedText (op: LendingOp, ticker: string): string {
  const r = op.returnedTo
  if (!r || !r.account) return ''
  const v = op.tokenDecimals === undefined ? null : conventional(r.amount, op.tokenDecimals)
  const amount = v !== null && v > 0 && ticker ? `${formatCash(v, op.tokenDecimals ?? 2)} ${ticker}` : ''
  switch (r.party) {
    case 'accountManager':
      return amount
        ? tvar("Caribou's records show {{ amount }} of it was sent back to {{ account }}, the lending service's account, which RHEA Finance runs. Caribou can't move money out of that account.", { amount, account: r.account })
        : tvar("Caribou's records show some of it was sent back to {{ account }}, the lending service's account, which RHEA Finance runs. Caribou can't move money out of that account.", { account: r.account })
    case 'verifier':
      return amount
        ? tvar("Caribou's records show {{ amount }} of it was sent back to {{ account }}, the swap service's account. The swap service may still return it to your wallet.", { amount, account: r.account })
        : tvar("Caribou's records show some of it was sent back to {{ account }}, the swap service's account. The swap service may still return it to your wallet.", { account: r.account })
  }
  return ''
}
