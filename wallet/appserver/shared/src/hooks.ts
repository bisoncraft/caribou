import { useState, useCallback, useEffect, useRef, DependencyList } from 'react'
import app from './application'
import { postJSON } from './http'
import { CoreNote } from './registry'

// useForceUpdate returns a stable callback that triggers a re-render. It backs
// components that read app state held outside React (balances, fiat rates, note
// feed) and need to redraw when that state changes.
export function useForceUpdate (): () => void {
  const [, setTick] = useState(0)
  return useCallback(() => setTick(x => x + 1), [])
}

// useFlash drives a transient boolean — "Copied!" confirmations and similar
// momentary feedback. flash() turns the value on and schedules the reset;
// re-flashing restarts the window, and clear() turns it off immediately. The
// pending reset is cancelled on unmount, so a flash right before navigation
// can't update an unmounted component.
export function useFlash (durationMS: number): [boolean, () => void, () => void] {
  const [on, setOn] = useState(false)
  const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(() => () => clearTimeout(timerRef.current), [])
  const flash = useCallback(() => {
    setOn(true)
    clearTimeout(timerRef.current)
    timerRef.current = setTimeout(() => setOn(false), durationMS)
  }, [durationMS])
  const clear = useCallback(() => {
    clearTimeout(timerRef.current)
    setOn(false)
  }, [])
  return [on, flash, clear]
}

// useCoreSubscriptions registers app listeners for the component's lifetime,
// unregistering all of them on unmount or when deps change. Each listener is
// optional: onBalance and onRate fire on balance and fiat-rate updates, and
// onNote receives the raw note feed. deps follows the usual useEffect contract.
export function useCoreSubscriptions (listeners: {
  onBalance?: () => void
  onRate?: () => void
  onNote?: (note: CoreNote) => void
}, deps: DependencyList): void {
  const { onBalance, onRate, onNote } = listeners
  useEffect(() => {
    const unregister: Array<() => void> = []
    if (onBalance) {
      const k = app.registerBalanceUpdater(onBalance)
      unregister.push(() => app.unregisterBalanceUpdater(k))
    }
    if (onRate) {
      const k = app.registerFiatRateUpdater(onRate)
      unregister.push(() => app.unregisterFiatRateUpdater(k))
    }
    if (onNote) {
      const k = app.registerNoteFeed(onNote)
      unregister.push(() => app.unregisterNoteFeed(k))
    }
    return () => unregister.forEach(u => u())
  }, deps)
}

// alertRepeatMS is how often a view repeats its wallet alert. It is under the
// five minutes a wallet stays active after an alert (activeHold in
// wallet/asset/eth/poll.go), so the wallet does not fall idle between
// repeats.
export const alertRepeatMS = 4 * 60 * 1000

// alertSpanMS is how long a view keeps alerting after it opens. A view left
// open longer, such as a forgotten window, stops holding its wallets active.
export const alertSpanMS = 60 * 60 * 1000

// useAlertWallets tells the wallets of assetIDs that the user is viewing them
// (/api/alertwallet), so that a wallet that polls its network less often while
// idle refreshes now and polls at its active rate. The alert is sent when the
// view opens and whenever its set of assets changes, then repeated every
// alertRepeatMS until alertSpanMS have passed. Wallets without such a
// schedule ignore it.
//
// Each alert makes the wallet poll immediately, so alerts must follow a change
// of view and never a note: a pending transaction emits a note on every new
// block, and an alert per note would poll at the block rate.
export function useAlertWallets (assetIDs: number[]): void {
  const key = assetIDs.join(',')
  useEffect(() => {
    if (!key) return
    const ids = key.split(',').map(Number)
    const send = () => {
      for (const assetID of ids) postJSON('/api/alertwallet', { assetID })
    }
    send()
    const opened = Date.now()
    const timer = setInterval(() => {
      if (Date.now() - opened >= alertSpanMS) {
        clearInterval(timer)
        return
      }
      send()
    }, alertRepeatMS)
    return () => clearInterval(timer)
  }, [key])
}
