import { tvar } from './intl'
import { BalanceWarning } from './registry'

// Codes of asset.BalanceWarning that have their own text. They are defined by
// the wallet package that sends them (wallet/asset/zec/status.go).
export const balanceWarningTransparentStale = 'transparentStale'
export const balanceWarningTransparentUnrecorded = 'transparentUnrecorded'

// balanceWarningText is the sentence shown for a wallet's balance warning,
// keyed on its code. A code without its own text gets a generic sentence, so a
// wallet can add a code before the front end knows it.
export function balanceWarningText (w: BalanceWarning, ticker: string): string {
  switch (w.code) {
    case balanceWarningTransparentStale:
      return tvar('Your {{ ticker }} balance may be out of date. The server is not answering for your transparent addresses, so a recent payment to one may not show yet.', { ticker })
    case balanceWarningTransparentUnrecorded:
      return tvar('Some {{ ticker }} sent to your transparent address is missing from your balance. It will show once the server provides it.', { ticker })
    default:
      return tvar('Your {{ ticker }} balance may be missing some funds.', { ticker })
  }
}
