import { useCallback, useEffect, useMemo, useRef, useState, ChangeEvent } from 'react'
import t, { tvar } from './intl'
import app from './application'
import Doc from './doc'
import State from './state'
import { getJSON, postJSON } from './http'
import { useForceUpdate } from './hooks'
import { IntentsAsset, IntentsPreview, IntentsSwap, conventionalToAtoms, assetTicker } from './intents'
import { MIN_TRADE_USD, appBalanceUSD, availableAtoms, balanceUSD, cannotPayFee, feeAssetID, plainAtoms, plainUSD, unitInfoFor, usdRate, usdValue } from './swap'
import { normalizedTicker } from './assets'

// localStorage keys for sticky swap-form preferences.
const pairLK = 'intentsPair'
const slippageLK = 'intentsSlippageBps'

// Preview quotes refresh on this cadence while a live view (form or review)
// is showing, so displayed pricing tracks the market.
export const previewRefreshMS = 10000
const previewDebounceMS = 350

export type SwapSide = 'sell' | 'buy'
export type SwapUnit = 'asset' | 'usd'

// SwapFormStatus is the form's readiness, in the order the primary action
// reports it: no pair, no amount, insufficient balance, a token payment
// whose parent chain cannot pay the deposit's network fee, a failed quote
// (retryable), a quote in flight, a purchase that could not be sized for its
// target (target mode only), a deposit fee estimate pending or failed (see
// depositFeeErr), then ready for review.
export type SwapFormStatus = 'select' | 'amount' | 'balance' | 'gas' | 'retry' | 'quoting' | 'unsized' | 'fee' | 'ready'

export interface UseSwapFormOptions {
  // liveView names the view showing live quotes ('form' or 'review'), or
  // null when neither is (e.g. the asset picker or the progress view). While
  // set, the quote and the deposit-fee projection refresh every
  // previewRefreshMS; a change of view restarts both schedules.
  liveView: 'form' | 'review' | null
  // ticker optionally focuses the form on one asset (a launch from that
  // asset's screen): its best-funded ready variant takes the sell side when
  // it holds a balance, else the buy side. Without it the last-used pair is
  // restored.
  ticker?: string
  // tickerSide puts the focused asset on the buy side whatever its balance,
  // as a trade for dollars asks for the dollar coin. The buy side must then
  // be a ready wallet of the focused group, and the sell side is chosen only
  // from ready wallets that can pay their network fee, are neither gold nor
  // of the focus's own class, and hold at least MIN_TRADE_USD. A side that
  // cannot be filled stays empty and focusNote says why.
  tickerSide?: 'buy'
  // onExecuted receives the new swap record after a successful execute.
  onExecuted: (swap: IntentsSwap) => void
  // pin optionally fixes an asset to one side of the pair, as the gold
  // dialogs fix gold on the buy side to buy and the sell side to sell. The
  // pinned side never changes: flip and pick leave it in place, and the pair
  // is not stored as the last-used one. ticker is ignored when pin is set.
  pin?: { side: SwapSide, assetID: number }
  // targetMinAtomsOut, when defined, puts the form in target mode: the
  // amount is the least the purchase must deliver, in buy-asset atoms, and
  // core sizes the exact-input payment for it. The typed amount is not
  // quoted. Zero means no amount yet. Each refresh resizes against the same
  // target, and the review can confirm only while the quote's minimum
  // received is at least the target.
  targetMinAtomsOut?: number
}

// useSwapForm is the shared engine behind the desktop and mobile cross-chain
// swap forms. It owns the asset catalog, the pair and amount entry (either
// side, in asset units or USD), slippage, sequenced preview quoting with
// debounce and periodic refresh, the deposit network-fee projection, and
// execution. The shells own layout and view routing.
export function useSwapForm ({ liveView, ticker, tickerSide, onExecuted, pin, targetMinAtomsOut }: UseSwapFormOptions) {
  const redraw = useForceUpdate()

  const [assets, setAssets] = useState<IntentsAsset[] | null>(null)
  const [assetsErr, setAssetsErr] = useState('')
  const [sellID, setSellID] = useState<number | null>(null)
  const [buyID, setBuyID] = useState<number | null>(null)
  const [amount, setAmount] = useState('')
  // The side and unit the typed amount belongs to. 'buy' quotes
  // exact-output: the service computes the required input for the
  // requested output. A 'usd' unit converts to the side's asset amount at
  // the display rate before quoting.
  const [editSide, setEditSide] = useState<SwapSide>('sell')
  const [editUnit, setEditUnit] = useState<SwapUnit>('asset')
  const [slippageBps, setSlippageBps] = useState<number>(State.fetchLocal(slippageLK) || 100)
  // focusNote says why a side asked for by tickerSide could not be filled,
  // or is ''. A pick by the user clears it.
  const [focusNote, setFocusNote] = useState('')

  // Preview state. previewSeq orders requests: a response is applied only if
  // no newer request has been issued since, so a slow stale quote can never
  // overwrite a fresher one.
  const [preview, setPreview] = useState<IntentsPreview | null>(null)
  const [previewErr, setPreviewErr] = useState('')
  const [previewing, setPreviewing] = useState(false)
  const previewSeq = useRef(0)
  // inFlight is the sequence number of the preview request awaiting its
  // response, or 0. A sized preview runs several quotes and can outlast the
  // refresh interval, so a refresh tick skips while the newest request is
  // still out rather than superseding it.
  const inFlight = useRef(0)
  // sizingHint is the payment the last successfully sized preview on the
  // current basis chose, with that basis. A target-mode request passes it
  // to core as the first payment to try only while the basis (target, both
  // assets, slippage) is unchanged. A response on a basis that has since
  // changed never sets it; one superseded on the same basis, as by a retry,
  // still does. A sized response that failed to reach the target, or an
  // unsized one, clears it; a failed request leaves it, since it says
  // nothing about the price.
  const sizingHint = useRef<{ target: number, sellID: number, buyID: number, slippageBps: number, atomsIn: number } | null>(null)
  // sizingBasis is the current basis, read when a response lands.
  const sizingBasis = useRef({ target: 0, sellID: null as number | null, buyID: null as number | null, slippageBps: 0 })
  // nextRefreshAt is when the periodic refresh next fires (ms since the
  // epoch), or 0 when no refresh is scheduled. It backs countdown labels.
  const [nextRefreshAt, setNextRefreshAt] = useState(0)

  // Execution.
  const [pw, setPW] = useState('')
  const [executing, setExecuting] = useState(false)
  const [execErr, setExecErr] = useState('')

  const requirePW = app.appSettings.sendRequiresPassword

  const assetMap = useMemo(() => {
    const m = new Map<number, IntentsAsset>()
    for (const a of assets ?? []) m.set(a.assetID, a)
    return m
  }, [assets])

  const sellAsset = sellID === null ? null : assetMap.get(sellID) ?? null
  const buyAsset = buyID === null ? null : assetMap.get(buyID) ?? null

  const targetMode = targetMinAtomsOut !== undefined
  const target = targetMinAtomsOut ?? 0
  // Target mode quotes exact-input whatever field was last typed in.
  const exactOutput = !targetMode && editSide === 'buy'
  const editAsset = editSide === 'buy' ? buyAsset : sellAsset

  // The typed amount in the edited side's wallet atoms — the preview and
  // execute `value` for either direction. A USD entry converts at the
  // display rate; the quote then prices the derived asset amount.
  const editAtoms = useMemo(() => {
    if (!editAsset) return 0
    const v = parseFloat(amount)
    if (!isFinite(v) || v <= 0) return 0
    if (editUnit === 'usd') {
      const rate = usdRate(editAsset)
      if (rate <= 0) return 0
      return conventionalToAtoms(v / rate, editAsset.atomDecimals)
    }
    return conventionalToAtoms(v, editAsset.atomDecimals)
  }, [amount, editAsset, editUnit])

  const sellAvail = availableAtoms(sellID)
  const buyAvail = availableAtoms(buyID)
  // The amount a preview quotes: the target in target mode, else the entry.
  const quoteAtoms = targetMode ? target : editAtoms
  sizingBasis.current = { target, sellID, buyID, slippageBps }

  // Projected origin-chain network fee for the deposit transaction, in the
  // fee asset's atoms (the parent chain's for tokens), or null until the
  // first estimate for the current sell asset arrives. Refreshed on the
  // preview cadence while a live view is showing. A change of view keeps the
  // last estimate; only a new sell asset discards it.
  const [depositFee, setDepositFee] = useState<number | null>(null)
  const [depositFeeErr, setDepositFeeErr] = useState('')
  const [depositFeeNonce, setDepositFeeNonce] = useState(0)
  const sellWalletAsset = sellID === null ? undefined : app.user?.assets[sellID]
  const depositFeeAssetID = sellWalletAsset?.token ? sellWalletAsset.token.networkID : sellID
  useEffect(() => {
    setDepositFee(null)
    setDepositFeeErr('')
  }, [sellID])
  useEffect(() => {
    if (sellID === null || liveView === null || !app.wallet(sellID)) return
    let stale = false
    const fetchFee = async () => {
      const r = await postJSON('/api/feestate', { assetID: sellID })
      if (stale) return
      if (!r.ok) {
        setDepositFeeErr(r.msg || r.errMsg || t('Could not estimate the network fee.'))
        return
      }
      // A zero rate means the wallet has no estimate, and the send fee
      // figured from it is not the deposit's real fee (zero, or an L2's
      // L1 part alone). It is handled as a failed estimate: the error is
      // reported and an earlier estimate for this asset stays. A wallet
      // whose fee is truly zero, such as HyperWallet (FeeRate returns 0),
      // would stay on the 'fee' status; Hypercore is not in the swap
      // catalog.
      if (!r.feeState || !(r.feeState.rate > 0)) {
        setDepositFeeErr(t('Could not estimate the network fee.'))
        return
      }
      setDepositFeeErr('')
      setDepositFee(r.feeState.send ?? 0)
    }
    fetchFee()
    const ticker = window.setInterval(fetchFee, previewRefreshMS)
    return () => { stale = true; window.clearInterval(ticker) }
  }, [sellID, liveView, depositFeeNonce])
  const retryDepositFee = () => setDepositFeeNonce(n => n + 1)
  // A native sell asset pays the deposit's network fee from the same
  // balance, so only the balance net of that fee can be swapped, and the
  // swap cannot proceed until the fee is known. A token's fee comes from its
  // parent chain. The generic form lets a token payment proceed without
  // it; the pinned and target modes wait for it, so the parent-chain check
  // (gasShort) has run before a gold dialog can confirm.
  const nativeSell = Boolean(sellWalletAsset && !sellWalletAsset.token)
  const feeRequired = nativeSell || Boolean(pin) || targetMinAtomsOut !== undefined
  const depositFeeReady = !feeRequired || depositFee !== null
  const sellSpendable = nativeSell ? Math.max(0, sellAvail - (depositFee ?? 0)) : sellAvail
  // A token's deposit fee is paid from its parent chain's balance, which a
  // holder who never kept the chain's own coin may not have.
  const gasShort = Boolean(sellWalletAsset?.token) && depositFee !== null && depositFee > 0 &&
    availableAtoms(depositFeeAssetID ?? null) < depositFee
  const depositFeeAsset = depositFeeAssetID == null ? undefined : app.user?.assets[depositFeeAssetID]
  const depositFeeUSD = depositFeeAsset && depositFeeAssetID != null
    ? Doc.usdString(depositFee ?? 0, depositFeeAsset.unitInfo.conventional.conversionFactor, app.idRate(depositFeeAssetID) ?? 0)
    : ''
  const depositFeeText = depositFee !== null && depositFee > 0 && depositFeeAsset
    ? `${Doc.formatCoinValue(depositFee, depositFeeAsset.unitInfo)} ${depositFeeAsset.unitInfo.conventional.unit}${depositFeeUSD !== '' ? ` (${depositFeeUSD})` : ''}`
    : ''

  // ---- Data loading ----

  useEffect(() => {
    const loadAssets = async () => {
      const r = await getJSON('/api/intents/assets')
      if (!r.ok) {
        setAssetsErr(r.msg || r.errMsg || t('Cross-chain swaps are unavailable.'))
        return
      }
      const list: IntentsAsset[] = r.assets ?? []
      setAssets(list)
      // Restore the last-used pair, falling back to the two most valuable
      // ready wallets.
      const ready = list.filter(a => a.walletReady)
      const byValue = [...ready].sort((a, b) => balanceUSD(b) - balanceUSD(a))
      const stored = State.fetchLocal(pairLK) as { sellID: number, buyID: number } | null
      let sell = stored && list.some(a => a.assetID === stored.sellID) ? stored.sellID : null
      let buy = stored && list.some(a => a.assetID === stored.buyID) ? stored.buyID : null
      if (pin) {
        // The pinned asset takes its side; the other side keeps the stored
        // choice when it can, else the most valuable ready wallet (paying)
        // or the first ready one (getting paid).
        const pinned = list.some(a => a.assetID === pin.assetID) ? pin.assetID : null
        if (pin.side === 'buy') {
          buy = pinned
          if (sell === null || sell === pin.assetID) sell = byValue.find(a => a.assetID !== pin.assetID)?.assetID ?? null
        } else {
          sell = pinned
          if (buy === null || buy === pin.assetID) buy = ready.find(a => a.assetID !== pin.assetID)?.assetID ?? null
        }
        setSellID(sell)
        setBuyID(buy)
        return
      }
      if (sell === null) sell = byValue[0]?.assetID ?? null
      if (buy === null || buy === sell) buy = ready.find(a => a.assetID !== sell)?.assetID ?? null
      // A requested ticker displaces the restored pair on one side.
      // Match on the ticker group, not the unit: a group can hold variants
      // with another unit (WETH under ETH), and the most valuable member
      // wins.
      const want = ticker?.toUpperCase()
      const groupOf = (a: IntentsAsset) => {
        const sa = app.user?.assets[a.assetID]
        return (sa ? normalizedTicker(sa) : assetTicker(a)).toUpperCase()
      }
      const focus = want ? byValue.find(a => groupOf(a) === want) : undefined
      if (want && tickerSide === 'buy') {
        // An explicit buy side delivers only to a ready wallet of the
        // focused group. Without one, the pair is left empty, rather than
        // falling back to the restored or default pair, which would deliver
        // something else; the empty pair is not stored, so the last-used
        // pair survives.
        if (!focus) {
          const members = list.filter(a => groupOf(a) === want)
          setFocusNote(members.length === 0
            ? tvar('Trades for {{ ticker }} are not available right now.', { ticker: want })
            : members.some(a => app.wallet(a.assetID))
              ? tvar('Your {{ ticker }} wallet is not connected. Reconnect it to trade for {{ ticker }}.', { ticker: want })
              : tvar('{{ ticker }} needs to be added to this wallet before a trade can deliver it.', { ticker: want }))
          return
        }
        // The paying side comes from ready wallets only, and only from ones
        // that can pay their own network fee, are not gold, are not of the
        // focus's class and hold at least MIN_TRADE_USD. Payers priced by the
        // app come first, as the Cash view names only those, and one priced
        // only by the catalog is taken when there are none. The restored sell
        // side stays when it is among those preferred. With none, it stays
        // empty.
        const focusID = focus.assetID
        const focusClass = app.user?.assets[focusID]?.assetClass
        const hasAppRate = (a: IntentsAsset) => (app.idRate(a.assetID) ?? 0) > 0
        const eligible = (a: IntentsAsset | undefined): a is IntentsAsset => {
          if (!a || !a.walletReady || a.assetID === focusID || availableAtoms(a.assetID) <= 0) return false
          const cls = app.user?.assets[a.assetID]?.assetClass
          if (cls === 'Gold' || cls === focusClass) return false
          if (feeAssetID(a.assetID) === focusID || cannotPayFee(a.assetID, null)) return false
          // An app rate values the balance as the Cash view does; the
          // catalog's price values one the app has no rate for.
          return (hasAppRate(a) ? appBalanceUSD(a.assetID) : balanceUSD(a)) >= MIN_TRADE_USD
        }
        const pool = byValue.filter(a => eligible(a))
        const appPriced = pool.filter(hasAppRate)
        const preferred = appPriced.length > 0 ? appPriced : pool
        const payer = preferred.find(a => a.assetID === sell) ?? preferred[0]
        if (!payer) setFocusNote(tvar('None of your coins can be traded for {{ ticker }} right now.', { ticker: want }))
        setSellID(payer?.assetID ?? null)
        setBuyID(focusID)
        return
      }
      if (focus) {
        if (availableAtoms(focus.assetID) > 0) {
          if (buy === focus.assetID) buy = sell
          sell = focus.assetID
        } else {
          if (sell === focus.assetID) sell = buy
          buy = focus.assetID
          // A sell side that cannot pay its own network fee leaves the form
          // stuck on the gas status, as a token of the focus's own chain
          // does when the focus is the fee coin it lacks. Gold has its own
          // Sell dialog, so it is never the sell side by default, though it
          // can still be picked. The sell side stays when it holds a
          // balance, can pay and is not gold, else the most valuable asset
          // that qualifies takes it. With none, the sell side stays as it
          // is.
          const focusID = focus.assetID
          const canPay = (id: number | null) => id !== null && id !== focusID && availableAtoms(id) > 0 &&
            app.user?.assets[id]?.assetClass !== 'Gold' && feeAssetID(id) !== focusID && !cannotPayFee(id, null)
          if (!canPay(sell)) sell = byValue.find(a => canPay(a.assetID))?.assetID ?? sell
        }
        if (sell === null) sell = byValue.find(a => a.assetID !== buy)?.assetID ?? null
        if (buy === null) buy = ready.find(a => a.assetID !== sell)?.assetID ?? null
      }
      setSellID(sell)
      setBuyID(buy)
    }
    loadAssets()
  }, [])

  // reloadAssets refetches the catalog, keeping the chosen pair, so an asset
  // whose wallet was just created reads as ready.
  const reloadAssets = useCallback(async () => {
    const r = await getJSON('/api/intents/assets')
    if (r.ok) setAssets(r.assets ?? [])
  }, [])

  // Balance and rate changes arrive as notes; the balance lines and USD
  // estimates read app state directly, so re-render on either.
  useEffect(() => {
    const balK = app.registerBalanceUpdater(redraw)
    const rateK = app.registerFiatRateUpdater(redraw)
    return () => {
      app.unregisterBalanceUpdater(balK)
      app.unregisterFiatRateUpdater(rateK)
    }
  }, [])

  // Persist the pair and slippage choices.
  useEffect(() => {
    if (pin) return
    if (sellID !== null && buyID !== null) State.storeLocal(pairLK, { sellID, buyID })
  }, [sellID, buyID])
  useEffect(() => { State.storeLocal(slippageLK, slippageBps) }, [slippageBps])

  // ---- Preview scheduling ----

  const fetchPreview = async () => {
    if (sellID === null || buyID === null || quoteAtoms === 0) return
    const seq = ++previewSeq.current
    inFlight.current = seq
    setPreviewing(true)
    const hint = sizingHint.current
    const hintAtomsIn = hint && hint.target === target && hint.sellID === sellID && hint.buyID === buyID &&
      hint.slippageBps === slippageBps
      ? hint.atomsIn
      : 0
    const r = await postJSON('/api/intents/preview', targetMode
      ? {
          originAssetID: sellID,
          destAssetID: buyID,
          targetMinAtomsOut: target,
          slippageBps,
          ...(hintAtomsIn > 0 ? { hintAtomsIn } : {})
        }
      : {
          originAssetID: sellID,
          destAssetID: buyID,
          value: editAtoms,
          slippageBps,
          exactOutput
        })
    if (inFlight.current === seq) inFlight.current = 0
    const b = sizingBasis.current
    if (targetMode && b.target === target && b.sellID === sellID && b.buyID === buyID && b.slippageBps === slippageBps) {
      if (r.ok) {
        const p: IntentsPreview | undefined = r.preview
        sizingHint.current = p?.sized && !p.sizingFailed && p.sizedAtomsIn
          ? { target, sellID, buyID, slippageBps, atomsIn: p.sizedAtomsIn }
          : null
      }
    }
    if (seq !== previewSeq.current) return // superseded
    setPreviewing(false)
    if (!r.ok) {
      setPreview(null)
      setPreviewErr(r.msg || r.errMsg || t('quote failed'))
      return
    }
    setPreviewErr('')
    setPreview(r.preview)
  }

  // On any parameter change: invalidate the current quote immediately (it
  // priced different terms), then fetch behind a short debounce. The cleanup
  // seq bump also retires any in-flight response.
  useEffect(() => {
    setPreview(null)
    setPreviewErr('')
    if (sellID === null || buyID === null || quoteAtoms === 0) {
      setPreviewing(false)
      return
    }
    const timer = window.setTimeout(fetchPreview, previewDebounceMS)
    return () => {
      window.clearTimeout(timer)
      previewSeq.current++
    }
  }, [sellID, buyID, quoteAtoms, slippageBps, exactOutput, targetMode])

  // Periodic refresh keeps the displayed quote current in the live views,
  // including the review's totals.
  useEffect(() => {
    setNextRefreshAt(0)
    if (liveView === null) return
    if (sellID === null || buyID === null || quoteAtoms === 0) return
    setNextRefreshAt(Date.now() + previewRefreshMS)
    const ticker = window.setInterval(() => {
      setNextRefreshAt(Date.now() + previewRefreshMS)
      if (inFlight.current !== 0 && inFlight.current === previewSeq.current) return
      fetchPreview()
    }, previewRefreshMS)
    return () => window.clearInterval(ticker)
  }, [liveView, sellID, buyID, quoteAtoms, slippageBps, exactOutput, targetMode])

  // ---- Actions ----

  // A pinned pair cannot be flipped.
  const canFlip = !pin
  const flip = () => {
    if (!canFlip) return
    setSellID(buyID)
    setBuyID(sellID)
  }

  // pick assigns an asset to a side. Choosing the asset already on the
  // other side swaps the pair, unless that side is pinned: the pinned side
  // takes no other asset and is never displaced.
  const pick = (side: SwapSide, a: IntentsAsset) => {
    if (pin && (side === pin.side || a.assetID === pin.assetID)) return
    setFocusNote('')
    if (side === 'sell') {
      if (a.assetID === buyID) setBuyID(sellID)
      setSellID(a.assetID)
    } else {
      if (a.assetID === sellID) setSellID(buyID)
      setBuyID(a.assetID)
    }
  }

  const setMax = () => {
    // A native asset's Max is net of the deposit fee, so it waits for one.
    if (!sellAsset || !depositFeeReady || sellSpendable === 0) return
    setEditSide('sell')
    setEditUnit('asset')
    setAmount(plainAtoms(sellSpendable, sellAsset.atomDecimals))
  }

  // setEntry sets the amount entry directly: the side and unit it belongs
  // to and its text. A malformed value is ignored. A form that takes the
  // amount in its own terms (the gold dialogs) hands it over this way.
  const setEntry = (side: SwapSide, unit: SwapUnit, value: string) => {
    const v = value.replace(',', '.')
    if (!/^\d*\.?\d*$/.test(v)) return
    setEditSide(side)
    setEditUnit(unit)
    setAmount(v)
  }

  // amountChanged builds the change handler for one of the four amount
  // fields. Typing in a field claims it: the typed field drives the quote
  // and the others display derived values.
  const amountChanged = (side: SwapSide, unit: SwapUnit) => (e: ChangeEvent<HTMLInputElement>) => {
    setEntry(side, unit, e.target.value)
  }

  // A synchronous re-entry latch alongside the `executing` render state:
  // the state only takes effect on the next render, so a second click or
  // Enter landing before the re-render would fire a second real
  // execution — a second committed quote and a second deposit — for the
  // same funds.
  const executingRef = useRef(false)
  const execute = async () => {
    if (!preview || executingRef.current) return
    // A sized purchase executes only the payment of a quote that reached
    // the current target.
    if (targetMode && !targetMet) return
    executingRef.current = true
    setExecuting(true)
    setExecErr('')
    const r = await postJSON('/api/intents/execute', targetMode
      ? {
          originAssetID: sellID,
          destAssetID: buyID,
          value: sizedAtomsIn,
          slippageBps,
          exactOutput: false,
          // Core also holds the committed quote to the target itself.
          minAtomsOut: Math.max(preview.minAtomsOut, target),
          maxAtomsIn: 0,
          targetMinAtomsOut: target,
          pass: pw
        }
      : {
          originAssetID: sellID,
          destAssetID: buyID,
          value: editAtoms,
          slippageBps,
          exactOutput,
          // The bound the user accepted: min received for exact-input, the
          // previewed cost ceiling for exact-output.
          minAtomsOut: exactOutput ? 0 : preview.minAtomsOut,
          maxAtomsIn: exactOutput ? preview.atomsIn : 0,
          pass: pw
        })
    executingRef.current = false
    setExecuting(false)
    if (!r.ok) {
      setExecErr(r.msg || r.errMsg || t('swap failed'))
      return
    }
    setPW('')
    onExecuted(r.swap)
  }

  // ---- Quote-derived display values ----

  const buyUI = buyAsset ? unitInfoFor(buyAsset) : undefined
  const sellUI = sellAsset ? unitInfoFor(sellAsset) : undefined
  // The payment of a sized preview, and whether it is one this form can
  // execute: sized, not failed, and guaranteeing at least the target.
  const sizedAtomsIn = targetMode && preview?.sized && !preview.sizingFailed ? (preview.sizedAtomsIn ?? 0) : 0
  const sizingFailed = targetMode && Boolean(preview?.sizingFailed)
  const targetMet = targetMode && sizedAtomsIn > 0 && preview !== null && preview.minAtomsOut >= target
  // Each side's amount in atoms: the typed side derives from the entry
  // (asset or USD), the other from the quote. In target mode the buy side
  // shows the target and the sell side the sized payment.
  const sellAtomsShown = targetMode ? sizedAtomsIn : editSide === 'sell' ? editAtoms : (preview?.atomsIn ?? 0)
  const buyAtomsShown = targetMode ? target : editSide === 'buy' ? editAtoms : (preview?.atomsOut ?? 0)
  const sellConv = sellAsset ? sellAtomsShown / Math.pow(10, sellAsset.atomDecimals) : 0
  const buyConv = buyAsset ? buyAtomsShown / Math.pow(10, buyAsset.atomDecimals) : 0
  const sellUSD = sellAsset && sellConv > 0 ? Doc.formatUSD(usdValue(sellAsset, sellConv)) : ''
  const buyUSD = buyAsset && buyConv > 0 ? Doc.formatUSD(usdValue(buyAsset, buyConv)) : ''
  // Form-field values. The field being typed in shows the raw entry; the
  // others show plain derived strings.
  const sellAssetValue = editSide === 'sell' && editUnit === 'asset'
    ? amount
    : sellAsset ? plainAtoms(sellAtomsShown, sellAsset.atomDecimals) : ''
  const buyAssetValue = editSide === 'buy' && editUnit === 'asset'
    ? amount
    : buyAsset ? plainAtoms(buyAtomsShown, buyAsset.atomDecimals) : ''
  const sellUSDValue = editSide === 'sell' && editUnit === 'usd'
    ? amount
    : sellAsset ? plainUSD(usdValue(sellAsset, sellConv)) : ''
  const buyUSDValue = editSide === 'buy' && editUnit === 'usd'
    ? amount
    : buyAsset ? plainUSD(usdValue(buyAsset, buyConv)) : ''
  // Review amounts, straight from the quote.
  const sellFieldText = preview && sellUI ? Doc.formatCoinValue(preview.atomsIn, sellUI) : ''
  const buyFieldText = preview && buyUI ? Doc.formatCoinValue(preview.atomsOut, buyUI) : ''
  const quoteRate = preview && sellConv > 0 && buyConv > 0 ? buyConv / sellConv : 0
  const indicativeRate = sellAsset && buyAsset && usdRate(buyAsset) > 0
    ? usdRate(sellAsset) / usdRate(buyAsset)
    : 0
  const rateShown = quoteRate || indicativeRate
  const rateText = rateShown && sellAsset && buyAsset
    ? `1 ${assetTicker(sellAsset)} = ${Doc.formatFourSigFigs(rateShown)} ${assetTicker(buyAsset)}`
    : ''
  const minOutText = preview && buyAsset && buyUI
    ? `${Doc.formatCoinValue(preview.minAtomsOut, buyUI)} ${assetTicker(buyAsset)}`
    : ''
  const maxInText = preview && sellAsset && sellUI
    ? `${Doc.formatCoinValue(preview.atomsIn, sellUI)} ${assetTicker(sellAsset)}`
    : ''
  const etaText = preview ? `~${Doc.formatDuration(preview.timeEstimate * 1000)}` : ''
  const feeBps = preview ? preview.appFees.reduce((sum, f) => sum + f.fee, 0) : 0
  const sellAtoms = targetMode ? sizedAtomsIn : exactOutput ? (preview?.atomsIn ?? 0) : editAtoms
  const overBalance = sellAtoms > sellSpendable

  let formStatus: SwapFormStatus = 'ready'
  if (sellID === null || buyID === null) formStatus = 'select'
  else if (quoteAtoms === 0) formStatus = 'amount'
  else if (overBalance) formStatus = 'balance'
  else if (gasShort) formStatus = 'gas'
  else if (previewErr) formStatus = 'retry'
  else if (!preview) formStatus = 'quoting'
  else if (sizingFailed) formStatus = 'unsized'
  else if (!depositFeeReady) formStatus = 'fee'

  // canExecute gates the review's confirm action.
  // A quote refresh can raise an exact-output swap's input past the balance
  // while the review is open, and a fee refresh can shrink the spendable
  // balance, so the balance is checked here too.
  // A token payment whose parent chain cannot pay the fee would fail at the
  // deposit, and a sized purchase needs a quote that reaches its target.
  const canExecute = Boolean(preview) && depositFeeReady && !executing && !overBalance && !gasShort &&
    (!targetMode || targetMet) && (!requirePW || pw !== '')

  return {
    // catalog and pair
    assets, assetsErr, focusNote, assetMap, sellID, buyID, sellAsset, buyAsset, sellAvail, buyAvail,
    // entry
    amount, editSide, editUnit, exactOutput, editAsset, editAtoms, slippageBps, setSlippageBps,
    // quote
    preview, previewErr, previewing, nextRefreshAt,
    depositFee, depositFeeReady, depositFeeErr, depositFeeText, retryDepositFee, depositFeeAssetID, gasShort,
    targetMode, target, sizedAtomsIn, sizingFailed, targetMet,
    // execution
    requirePW, pw, setPW, executing, execErr, setExecErr, canExecute,
    // derived display
    sellUI, buyUI, sellAtomsShown, buyAtomsShown, sellConv, buyConv, sellUSD, buyUSD,
    sellAssetValue, buyAssetValue, sellUSDValue, buyUSDValue, sellFieldText, buyFieldText,
    rateText, minOutText, maxInText, etaText, feeBps, sellAtoms, overBalance, formStatus,
    // actions
    fetchPreview, canFlip, flip, pick, setMax, setEntry, amountChanged, execute, reloadAssets
  }
}
