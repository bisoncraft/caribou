import { ReactNode, useEffect, useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { FormData } from '@caribou/shared/registry'
import { AssetVariant } from '@caribou/shared/assets'
import GoldLeaf from '@caribou/shared/components/GoldLeaf'
import { IntentsAsset, IntentsSwap, assetName, assetTicker } from '@caribou/shared/intents'
import { custodyDisclosure, custodyEntries, screeningDisclosure, slippagePct, unitInfoFor } from '@caribou/shared/swap'
import { trustlineGate, useReceiveUpdates } from '@caribou/shared/trustline'
import { GOLD_BUY_TICKER, WeightUnit, formatUsd, rungOnceLine, unitPluralName } from '@caribou/shared/gold'
import { AMOUNT_PATTERN, GoldToken, PayOption, goldTokenReady, goldTradeToken, tradeAmount, tradeStage } from '@caribou/shared/goldTrade'
import {
  BUY_PRESETS, DASH, Form, HeldBefore, HoldLine, NoFeeCoin as NoFeeCoinModel, ProgressModel, SALE_PARTS, SellResume, StageState,
  activationTicker, buyProgress, sellActivateLabels, dollars, getAbout, goldActivateLabels, leastTip, newRung, salePartLabel,
  sellProgress, sellResult, statusLine, gasText, useBuyResult, useBuySeries, useSellSeries, heldText
} from '@caribou/shared/goldSeries'
import { holdingArt } from '@caribou/shared/goldView'
import AssetLogo from './AssetLogo'
import PasswordInput from './PasswordInput'
import Spinner from './Spinner'
import TrustlineGate from './TrustlineGate'
import { useModalBusy } from './modalBusy'

export type { SellResume } from '@caribou/shared/goldSeries'

// Drawing size in the dialogs, in CSS pixels.
const ART_W = 360
const ART_H = 210

// openBuyGold opens the Buy gold series, running the activation dialog for
// the purchase token first when its wallet does not exist yet.
export function openBuyGold (): void {
  const buy: FormData = { form: 'buygold', data: {} }
  if (goldTokenReady()) {
    app.setForm(buy)
    return
  }
  app.setForm({ form: 'activateasset', data: { ticker: GOLD_BUY_TICKER, returnTo: buy, labels: goldActivateLabels() } })
}

export function openSellGold (): void {
  app.setForm({ form: 'sellgold', data: {} })
}

const close = () => app.setForm({ form: '', data: {} })

/*
 * Shared pieces
 */

interface DialogProps {
  title: string
  // step and steps number the series' steps; a result or progress screen
  // leaves them out.
  step?: number
  steps?: number
  onBack?: () => void
  children: ReactNode
}

function Dialog ({ title, step, steps, onBack, children }: DialogProps) {
  return (
    <form className="modal gold-trade" onSubmit={e => e.preventDefault()}>
      <div className="px-4 pt-4">
        {step !== undefined && steps !== undefined && (
          <div className="section-label fs11 grey demi mb-1">{tvar('Step {{ n }} of {{ total }}', { n: String(step), total: String(steps) })}</div>
        )}
        <div className="d-flex align-items-center">
          {onBack && (
            <button type="button" aria-label={t('Back')} className="gold-icon-button p-0 me-2" onClick={onBack}>
              <span className="ico-arrow-left fs16" />
            </button>
          )}
          <h2 className="fs24 demi m-0">{title}</h2>
        </div>
      </div>
      <div className="px-4 pb-4">{children}</div>
    </form>
  )
}

function Line ({ label, children }: { label: string, children: ReactNode }) {
  return (
    <div className="d-flex justify-content-between align-items-baseline py-2 border-bottom fs14">
      <span className="grey gold-line-label">{label}</span>
      <span className="gold-line-value text-right ms-3">{children}</span>
    </div>
  )
}

// Val shows a value in the mono face, or the dash in the text face, so every
// missing value reads the same.
function Val ({ v }: { v: string }) {
  return v === DASH ? <>{DASH}</> : <span className="mono">{v}</span>
}

// AtLeast is a check screen's "You get": the least the swap can deliver as
// the headline, with its info icon, and the likely amount beneath.
function AtLeast ({ least, likely, metal, children }: { least: string | null, likely: string | null, metal?: boolean, children?: ReactNode }) {
  return (
    <div className="mt-3">
      <div className="section-label fs11 grey demi">{t('You get')}</div>
      <div className="d-flex align-items-center mt-1">
        {least === null
          ? <span className="fs24 demi">{DASH}</span>
          : <span className={`mono fs24 demi ${metal ? 'metal' : ''}`}>{tvar('At least {{ amount }}', { amount: least })}</span>}
        {least !== null && <span role="img" className="ico-info fs13 ms-2 grey has-tip" aria-label={leastTip()} />}
      </div>
      {likely && <div className="fs13 grey">{tvar('likely about {{ amount }}', { amount: likely })}</div>}
      {children}
    </div>
  )
}

// AmountField is the large amount entry: the number, the unit or dollar
// sign beside it, and the approximate other measure beneath.
interface AmountFieldProps {
  id: string
  label: string
  text: string
  setText: (v: string) => void
  dollarsMode: boolean
  unit: WeightUnit
  approx: string
}

function AmountField ({ id, label, text, setText, dollarsMode, unit, approx }: AmountFieldProps) {
  return (
    <>
      <div className="gold-amount-field d-flex align-items-baseline fs42 px-3 py-2 mt-3">
        {dollarsMode && <span className="mono fs28 demi grey me-1">$</span>}
        <input id={id} aria-label={label} type="text" inputMode="decimal" autoComplete="off" autoFocus
          className="gold-amount-input mono demi p-0 flex-grow-1" value={text}
          onChange={e => { if (AMOUNT_PATTERN.test(e.target.value)) setText(e.target.value) }} />
        {!dollarsMode && <span className="fs18 demi grey ms-2">{unitPluralName(unit)}</span>}
      </div>
      <div className="mono fs14 grey mt-1">{approx}</div>
    </>
  )
}

// Stage is one row of the progress list: done, running or waiting.
function Stage ({ state, label, sub }: { state: StageState, label: string, sub?: string }) {
  return (
    <li className="d-flex align-items-center py-2">
      <span className={`gold-stage icon-24 flex-center me-3 ${state}`} aria-hidden="true">
        {state === 'done' && (
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round">
            <path d="M5 12.5l4.5 4.5L19 7.5" />
          </svg>
        )}
        {state === 'current' && <Spinner size={16} />}
        {state === 'failed' && <span className="ico-close fs12" />}
      </span>
      <span>
        <span className={`d-block fs16 ${state === 'waiting' ? 'grey' : 'demi'}`}>{label}</span>
        {sub && <span className="d-block fs13 grey">{sub}</span>}
      </span>
    </li>
  )
}

function Progress ({ title, m, swap }: { title: string, m: ProgressModel, swap: IntentsSwap }) {
  return (
    <Dialog title={title}>
      <ol className="gold-stages mt-3 mb-0 p-0">
        <Stage state={m.states[0]} label={m.labels[0]} />
        <Stage state={m.states[1]} label={m.labels[1]} sub={m.eta || undefined} />
        <Stage state={m.states[2]} label={m.labels[2]} />
      </ol>
      <p role={m.ended ? 'alert' : undefined} className={`fs14 mt-3 mb-0 ${m.ended ? 'warncolor' : 'grey'}`}>{m.line}</p>
      <div className="flex-stretch-column mt-4">
        {m.attention && (
          <button type="button" className="mb-2" onClick={() => app.setForm({ form: 'swap', data: { depositAddress: swap.depositAddress } })}>
            {t('Swap details')}
          </button>
        )}
        <button type="button" onClick={close}>{t('Close')}</button>
      </div>
    </Dialog>
  )
}

// Custody is the "During the swap" line and its disclosure.
function Custody ({ pay, get }: { pay: IntentsAsset | null, get: IntentsAsset | null }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Line label={t('During the swap')}>
        <button type="button" className="p-0 border-0 fs14 text-right" aria-expanded={open}
          onClick={() => setOpen(!open)}>
          {t('The swap service holds the payment')}
          <span className="ico-info fs13 ms-1 grey" />
        </button>
      </Line>
      {open && (
        <div className="form-input-bg br5 p-2 mt-2 fs12">
          <div className="grey mb-2">{custodyDisclosure()}</div>
          {custodyEntries(pay, get).map(e => (
            <div key={e.chain} className="mb-1"><span className="demi">{e.chain}:</span> {e.trust}.</div>
          ))}
          <div className="grey">{screeningDisclosure()}</div>
        </div>
      )}
    </>
  )
}

function Status ({ f, payTicker, unsizedAgain = false }: { f: Form, payTicker: string, unsizedAgain?: boolean }) {
  const s = statusLine(f, payTicker, unsizedAgain)
  return (
    <>
      {s && (
        <p role={s.alert ? 'alert' : 'status'} className={`fs14 mt-3 mb-0 d-flex align-items-center ${s.alert ? 'warncolor' : 'grey'}`}>
          {!s.alert && <Spinner size={12} className="me-2" />}
          {s.text}
        </p>
      )}
      {f.execErr && <p role="alert" className="errcolor fs14 mt-3 mb-0">{f.execErr}</p>}
    </>
  )
}

function Password ({ f }: { f: Form }) {
  if (!f.requirePW) return null
  return (
    <div className="mt-3">
      <label htmlFor="gold-trade-pw" className="fs12 grey">{t('App password')}</label>
      <PasswordInput id="gold-trade-pw" value={f.pw} onChange={e => f.setPW(e.target.value)} disabled={f.executing} />
    </div>
  )
}

function ConfirmButton ({ f, label, confirm }: { f: Form, label: string, confirm: () => void }) {
  return (
    <div className="flex-stretch-column mt-4">
      <button type="submit" className="feature demi py-2" disabled={!f.canExecute} onClick={confirm}>
        {f.executing ? <span className="d-inline-flex align-items-center"><Spinner className="me-2" />{label}</span> : label}
      </button>
    </div>
  )
}

// Unavailable stands in for a series with nothing to trade. retry, given
// when the swap catalog failed to load, starts the series over.
function Unavailable ({ title, retry }: { title: string, retry?: () => void }) {
  return (
    <Dialog title={title}>
      <p className="warncolor fs14 mt-3 mb-0">{t('Gold trading is not available in this wallet right now.')}</p>
      <div className="d-flex mt-4">
        <button type="button" className={`flex-grow-1${retry ? ' me-2' : ''}`} onClick={close}>{t('Close')}</button>
        {retry && <button type="button" className="feature demi flex-grow-1" onClick={retry}>{t('Retry')}</button>}
      </div>
    </Dialog>
  )
}

// NothingToPay is the Pay with step when the wallet holds nothing that can
// pay for gold.
function NothingToPay () {
  return (
    <>
      <p className="fs14 mt-3 mb-0">{t("There's nothing in this wallet to pay with yet. Receive some Bitcoin, Ether or USD Coin first.")}</p>
      <div className="d-flex mt-4">
        <button type="button" className="flex-grow-1 me-2" onClick={close}>{t('Close')}</button>
        <button type="button" className="feature demi flex-grow-1" onClick={() => app.setForm({ form: 'receive', data: {} })}>{t('Receive')}</button>
      </div>
    </>
  )
}

// Holding draws a holding in its default comparison, under a line naming
// that comparison, with its caption and the "New" mark for a newly reached
// rung.
function Holding ({ grams, rung, label, value, onceHeadline }: { grams: number, rung: number | null, label: string, value?: string, onceHeadline?: boolean }) {
  const art = holdingArt(grams, rung, onceHeadline)
  return (
    <div className="mt-3">
      <div className="d-flex justify-content-between align-items-baseline">
        <span className="section-label fs11 grey demi">{label}</span>
        {value && <span className="mono fs14 demi">{value}</span>}
      </div>
      <p className="fs13 grey mt-1 mb-0">{art.form}</p>
      <div className="gold-art mt-1">
        <GoldLeaf scene={art.scene} width={ART_W} height={ART_H} />
      </div>
      {art.newLine && (
        <p className="fs14 demi mt-2 mb-0"><span className="gold-new demi fs11 px-2 me-2">{t('New')}</span>{art.newLine}</p>
      )}
      {art.caption && (
        <p className="fs14 demi mt-2 mb-0">
          {art.newOnCaption && <span className="gold-new demi fs11 px-2 me-2">{t('New')}</span>}
          {art.caption}
        </p>
      )}
    </div>
  )
}

/*
 * Buy gold
 */

export function BuyGold () {
  // attempt remounts the series on a retry, so the swap form loads the
  // catalog and sets the pinned pair afresh.
  const [attempt, setAttempt] = useState(0)
  const tok = goldTradeToken()
  if (!tok) return <Unavailable title={t('Buy gold')} />
  return <BuySeries key={attempt} tok={tok} retry={() => setAttempt(n => n + 1)} />
}

// HeldNow is the holding before a trade, at the top of its first step.
function HeldNow ({ line }: { line: HoldLine | null }) {
  return (
    <div className="d-flex justify-content-between align-items-baseline mt-3 pb-3 border-bottom">
      <span className="section-label fs11 grey demi">{t('You hold')}</span>
      {line
        ? (
          <span className="mono fs14 demi">
            {line.weight}
            {line.usd && <span className="grey"> {line.usd}</span>}
          </span>
          )
        : <span className="fs14 grey">{t('None yet')}</span>}
    </div>
  )
}

function BuySeries ({ tok, retry }: { tok: GoldToken, retry: () => void }) {
  const s = useBuySeries(tok)
  const { f, unit, step, setStep, dollarsMode, amount, grams, rate, options, chosen, check } = s
  useModalBusy(f.executing)

  if (step === 'progress' && s.swap) return <BuyProgress swap={s.swap} tok={tok} unit={unit} heldBefore={s.heldBefore} />
  // A swap catalog without the gold token, or one that failed to load,
  // leaves nothing to buy, so the series stops before any step can lead to
  // a payment.
  if (s.gate) return <Unavailable title={t('Buy gold')} retry={s.gate === 'error' ? retry : undefined} />

  if (step === 'amount') {
    return (
      <Dialog title={t('Buy gold')} step={1} steps={3}>
        <HeldNow line={s.holdLine} />
        <p className="fs16 demi mt-3 mb-0">{t('How much?')}</p>
        <AmountField id="gold-buy-amount" label={dollarsMode ? t('Dollars') : unitPluralName(unit)} text={s.text}
          setText={s.setText} dollarsMode={dollarsMode} unit={unit} approx={s.approx} />
        {rate > 0 && (
          <button type="button" className="p-0 border-0 accent-text fs14 mt-2" onClick={s.toggleMode}>
            {dollarsMode ? t('Enter a weight instead') : t('Enter dollars instead')}
          </button>
        )}
        <div className="d-flex gold-wrap mt-3">
          {s.goal && (
            <button type="button" aria-pressed={s.goalPicked}
              className={`filter-pill demi fs14 ${s.goalPicked ? 'selected' : 'grey'}`}
              onClick={s.pickGoal}>
              {s.goalLabel}
            </button>
          )}
          {rate > 0 && BUY_PRESETS.map(p => (
            <button key={p} type="button" aria-pressed={dollarsMode && amount === p}
              className={`filter-pill demi fs14 ${dollarsMode && amount === p ? 'selected' : 'grey'}`}
              onClick={() => s.pickPreset(p)}>
              {dollars(p)}
            </button>
          ))}
        </div>
        {grams > 0 && (
          <Holding grams={s.held + grams} rung={newRung(s.held, s.held + grams)} label={t("Then you'd hold")}
            value={heldText(s.held + grams, unit, tok)} />
        )}
        {s.retry && <p role="alert" className="warncolor fs14 mt-3 mb-0">{s.retry}</p>}
        {s.price && <p className="fs13 grey mt-3 mb-0">{s.price}</p>}
        <div className="flex-stretch-column mt-4">
          <button type="button" className="feature demi py-2" disabled={amount === 0} onClick={s.toPay}>
            {t('Continue')}
          </button>
        </div>
      </Dialog>
    )
  }

  if (step === 'pay') {
    return (
      <Dialog title={t('Buy gold')} step={2} steps={3} onBack={() => setStep('amount')}>
        <p className="fs16 demi mt-3 mb-0">{t('What would you like to pay with?')}</p>
        <p className="mono fs14 grey mt-1 mb-0">{s.amountLine}</p>
        {f.assets === null
          ? <div className="flex-center py-4"><Spinner size={20} /></div>
          : options.length === 0
            ? <NothingToPay />
            : (
              <div role="radiogroup" aria-label={t('Pay with')} className="mt-3">
                {options.map(o => <PayRow key={o.asset.assetID} o={o} selected={o.asset.assetID === f.sellID} onPick={() => f.pick('sell', o.asset)} />)}
              </div>
              )}
        {chosen?.status === 'ok' && f.gasShort && <p role="alert" className="warncolor fs14 mt-3 mb-0">{gasText(f)}</p>}
        {options.length > 0 && (
          <div className="flex-stretch-column mt-4">
            <button type="button" className="feature demi py-2" disabled={!s.canCheck} onClick={() => setStep('check')}>
              {t('Continue')}
            </button>
          </div>
        )}
      </Dialog>
    )
  }

  return (
    <Dialog title={t('Buy gold')} step={3} steps={3} onBack={() => setStep('pay')}>
      <div className="mt-3">
        <div className="section-label fs11 grey demi">{t('You pay')}</div>
        {check.pay !== null
          ? <div className="mono fs24 demi mt-1">{check.pay}</div>
          : <div className="fs24 demi mt-1">{DASH}</div>}
        {check.payUsd && <div className="mono fs13 grey">{check.payUsd}</div>}
      </div>
      <AtLeast metal least={check.least} likely={check.likely}>
        {check.token && <div className="mono fs13 grey">{check.token}</div>}
      </AtLeast>
      <div className="mt-3">
        <Line label={t('Price')}><Val v={check.price} /></Line>
        <Line label={t('Time')}>{check.time}</Line>
        <Line label={t('Network fee')}><Val v={check.networkFee} /></Line>
        {check.serviceFee > 0 && <Line label={t('Service fee')}>{slippagePct(check.serviceFee)}</Line>}
        <Custody pay={f.sellAsset} get={f.buyAsset} />
      </div>
      {check.share && <p className="warncolor fs14 mt-3 mb-0">{check.share}</p>}
      <Password f={f} />
      <Status f={f} payTicker={check.payTicker} unsizedAgain={s.unsizedAgain} />
      <ConfirmButton f={f} label={check.confirm} confirm={s.confirm} />
    </Dialog>
  )
}

function PayRow ({ o, selected, onPick }: { o: PayOption, selected: boolean, onPick: () => void }) {
  const a = o.asset
  const ticker = assetTicker(a)
  const bal = app.user?.assets[a.assetID]?.wallet?.balance.available ?? 0
  const disabled = o.status !== 'ok'
  return (
    <button type="button" role="radio" aria-checked={selected} disabled={disabled}
      className={`gold-pick-row w-100 d-flex align-items-center text-left px-3 py-2 mb-2 ${selected && !disabled ? 'selected' : ''}`}
      onClick={onPick}>
      <AssetLogo assetID={a.assetID} ticker={ticker} className="icon-32 me-3" />
      <span className="flex-grow-1">
        <span className="d-block demi fs14">{assetName(a)}</span>
        <span className="d-block mono fs12 grey">{tradeAmount(bal, a.assetID, ticker, 'floor', unitInfoFor(a))}</span>
        {o.status === 'short' && <span className="d-block fs12 warncolor">{t('Not enough')}</span>}
        {o.status === 'gas' && <span className="d-block fs12 warncolor">{tvar('Not enough {{ ticker }} to cover the network fee.', { ticker: o.feeTicker })}</span>}
      </span>
      {o.usd > 0 && <span className="mono fs14 text-right ms-2">{formatUsd(o.usd, 'floor')}</span>}
    </button>
  )
}

function BuyProgress ({ swap, tok, unit, heldBefore }: { swap: IntentsSwap, tok: GoldToken, unit: WeightUnit, heldBefore: HeldBefore }) {
  if (tradeStage(swap) === 'arrived') return <BuyDone swap={swap} tok={tok} unit={unit} heldBefore={heldBefore} />
  return <Progress title={t('Buying gold')} m={buyProgress(swap)} swap={swap} />
}

function BuyDone ({ swap, tok, unit, heldBefore }: { swap: IntentsSwap, tok: GoldToken, unit: WeightUnit, heldBefore: HeldBefore }) {
  const r = useBuyResult(swap, tok, unit, heldBefore)
  return (
    <Dialog title={t('Gold bought')}>
      {r.rung !== null && <p className="fs18 demi metal mt-3 mb-0">{rungOnceLine(r.rung)}</p>}
      <p className="fs14 mt-2 mb-0">{r.bought}</p>
      <p className="mono fs14 demi mt-1 mb-0">{r.hold}</p>
      <Holding grams={r.after} rung={r.rung} label={t('Your gold now')} onceHeadline />
      {r.next && <p className="fs13 grey mt-2 mb-0">{r.next}</p>}
      <div className="flex-stretch-column mt-4">
        <button type="button" className="feature demi py-2" onClick={close}>{t('Done')}</button>
      </div>
    </Dialog>
  )
}

/*
 * Sell gold
 */

export function SellGold ({ resume }: { resume?: SellResume }) {
  const [attempt, setAttempt] = useState(0)
  const tok = goldTradeToken()
  if (!tok || !app.wallet(tok.assetID)) return <Unavailable title={t('Sell gold')} />
  return <SellSeries key={attempt} tok={tok} resume={resume} retry={() => setAttempt(n => n + 1)} />
}

function SellSeries ({ tok, resume, retry }: { tok: GoldToken, resume?: SellResume, retry: () => void }) {
  const s = useSellSeries(tok, resume)
  const { f, unit, step, setStep, dollarsMode, part, rate, check } = s
  useModalBusy(f.executing)

  if (step === 'progress' && s.swap) return <SellProgress swap={s.swap} tok={tok} unit={unit} heldBefore={s.heldBefore} />
  if (s.gate) return <Unavailable title={t('Sell gold')} retry={s.gate === 'error' ? retry : undefined} />

  if (step === 'amount' && s.noFeeCoin) return <NoFeeCoin m={s.noFeeCoin} loading={f.assets === null} />

  if (step === 'amount') {
    return (
      <Dialog title={t('Sell gold')} step={1} steps={3}>
        <HeldNow line={s.holdLine} />
        {s.canSell && <p className="fs14 mt-3 mb-0">{s.canSell}</p>}
        {s.paxgNote && <p className="fs13 grey mt-1 mb-0">{s.paxgNote}</p>}
        {s.notReadyNote && <p className="fs13 grey mt-1 mb-0">{s.notReadyNote}</p>}
        <p className="fs16 demi mt-3 mb-0">{t('How much?')}</p>
        <AmountField id="gold-sell-amount" label={dollarsMode ? t('Dollars') : unitPluralName(unit)} text={s.shown}
          setText={s.type} dollarsMode={dollarsMode} unit={unit} approx={s.approx} />
        {rate > 0 && (
          <button type="button" className="p-0 border-0 accent-text fs14 mt-2" onClick={s.toggleMode}>
            {dollarsMode ? t('Enter a weight instead') : t('Enter dollars instead')}
          </button>
        )}
        <div className="d-flex gold-wrap mt-3">
          {SALE_PARTS.map(p => (
            <button key={p} type="button" aria-pressed={part === p}
              className={`filter-pill demi fs14 ${part === p ? 'selected' : 'grey'}`}
              onClick={() => s.choose(p)}>
              {salePartLabel(p)}
            </button>
          ))}
        </div>
        {s.overLine && <p role="alert" className="warncolor fs14 mt-2 mb-0">{s.overLine}</p>}
        {s.afterLine && (
          <div className="d-flex justify-content-between align-items-baseline mt-3 pt-3 border-top">
            <span className="section-label fs11 grey demi">{t("Then you'd hold")}</span>
            <span className="mono fs14 demi">
              {s.afterLine.weight}
              {s.afterLine.usd && <span className="grey"> {s.afterLine.usd}</span>}
            </span>
          </div>
        )}
        {s.retry && <p role="alert" className="warncolor fs14 mt-3 mb-0">{s.retry}</p>}
        <div className="flex-stretch-column mt-4">
          <button type="button" className="feature demi py-2" disabled={!s.canContinue} onClick={() => setStep('paid')}>
            {t('Continue')}
          </button>
        </div>
      </Dialog>
    )
  }

  if (step === 'paid') {
    return (
      <Dialog title={t('Sell gold')} step={2} steps={3} onBack={() => setStep('amount')}>
        <p className="fs16 demi mt-3 mb-0">{t('What would you like for it?')}</p>
        <p className="mono fs14 grey mt-1 mb-0">{s.amountLine}</p>
        {f.assets === null
          ? <div className="flex-center py-4"><Spinner size={20} /></div>
          : (
            <div role="radiogroup" aria-label={t('Get paid in')} className="mt-3">
              {s.opts.ready.map(a => (
                <GetRow key={a.assetID} a={a} usd={s.saleUsd} selected={a.assetID === f.buyID} onPick={() => f.pick('buy', a)} />
              ))}
              {s.others.length > 0 && (
                <button type="button" className="gold-pick-row w-100 d-flex align-items-center justify-content-between text-left px-3 py-2 mb-2"
                  onClick={() => setStep('other')}>
                  <span className="demi fs14">{t('Something else')}</span>
                  <span className="ico-arrow-right fs12 grey" />
                </button>
              )}
            </div>
            )}
        <p className="fs13 grey mt-2 mb-0">{t('It lands in this wallet.')}</p>
        <div className="flex-stretch-column mt-4">
          <button type="button" className="feature demi py-2" disabled={!s.chosen} onClick={s.toCheck}>
            {t('Continue')}
          </button>
        </div>
      </Dialog>
    )
  }

  if (step === 'other') {
    const activate = (a: IntentsAsset) => {
      const back: FormData = { form: 'sellgold', data: { resume: { atoms: s.atoms, getAssetID: a.assetID } } }
      app.setForm({ form: 'activateasset', data: { ticker: activationTicker(a), returnTo: back, labels: sellActivateLabels(a) } })
    }
    return (
      <Dialog title={t('Sell gold')} step={2} steps={3} onBack={() => setStep('paid')}>
        <p className="fs16 demi mt-3 mb-0">{t('What would you like for it?')}</p>
        <p className="fs13 grey mt-1 mb-0">{t("These aren't set up in this wallet yet. Pick one to set it up, and you'll come right back here.")}</p>
        <div className="gold-other-list overflow-y-auto mt-3">
          {s.others.map(a => (
            <button key={a.assetID} type="button" className="gold-pick-row w-100 d-flex align-items-center text-left px-3 py-2 mb-2"
              onClick={() => activate(a)}>
              <AssetLogo assetID={a.assetID} ticker={assetTicker(a)} className="icon-24 me-3" />
              <span className="flex-grow-1 demi fs14">{assetName(a)}</span>
              <span className="mono fs12 grey">{assetTicker(a)}</span>
            </button>
          ))}
        </div>
      </Dialog>
    )
  }

  if (step === 'trust' && s.gateVariant) {
    return <TrustStep variant={s.gateVariant} onBack={() => setStep('paid')} onReady={() => setStep('check')} />
  }

  return (
    <Dialog title={t('Sell gold')} step={3} steps={3} onBack={() => setStep('paid')}>
      <div className="mt-3">
        <div className="section-label fs11 grey demi">{t('You sell')}</div>
        <div className="mono fs24 demi metal mt-1">{check.sell}</div>
        <div className="mono fs13 grey">{check.token}</div>
      </div>
      <AtLeast least={check.least} likely={check.likely} />
      <div className="mt-3">
        <Line label={t('Price')}><Val v={check.price} /></Line>
        <Line label={t('Time')}>{check.time}</Line>
        <Line label={t('Network fee')}><Val v={check.networkFee} /></Line>
        {check.serviceFee > 0 && <Line label={t('Service fee')}>{slippagePct(check.serviceFee)}</Line>}
        <Custody pay={f.sellAsset} get={f.buyAsset} />
        <Line label={t("Then you'd hold")}><span className="mono">{check.after}</span></Line>
      </div>
      {check.share && <p className="warncolor fs14 mt-3 mb-0">{check.share}</p>}
      <Password f={f} />
      <Status f={f} payTicker={GOLD_BUY_TICKER} />
      <ConfirmButton f={f} label={check.confirm} confirm={s.confirm} />
    </Dialog>
  )
}

function GetRow ({ a, usd, selected, onPick }: { a: IntentsAsset, usd: number, selected: boolean, onPick: () => void }) {
  const ticker = assetTicker(a)
  const about = getAbout(a, usd)
  return (
    <button type="button" role="radio" aria-checked={selected}
      className={`gold-pick-row w-100 d-flex align-items-center text-left px-3 py-2 mb-2 ${selected ? 'selected' : ''}`}
      onClick={onPick}>
      <AssetLogo assetID={a.assetID} ticker={ticker} className="icon-32 me-3" />
      <span className="flex-grow-1">
        <span className="d-block demi fs14">{assetName(a)}</span>
        {about && <span className="d-block mono fs12 grey">{about}</span>}
      </span>
    </button>
  )
}

// TrustStep hosts the trust-line gate inside the series, for a token that
// needs one to receive the proceeds, and continues once the line exists.
function TrustStep ({ variant, onBack, onReady }: { variant: AssetVariant, onBack: () => void, onReady: () => void }) {
  useReceiveUpdates(variant)
  const state = trustlineGate(variant)
  useEffect(() => {
    if (!state) onReady()
  }, [state])
  return (
    <Dialog title={t('Sell gold')} step={2} steps={3} onBack={onBack}>
      <div className="mt-3">
        {state && <TrustlineGate variant={variant} state={state} />}
      </div>
    </Dialog>
  )
}

// NoFeeCoin replaces the first step when the wallet has no coin for a sale's
// network fee. With other funds it offers a swap into the coin; with gold
// alone it points to Receive.
function NoFeeCoin ({ m, loading }: { m: NoFeeCoinModel, loading: boolean }) {
  if (loading) return <Dialog title={t('Sell gold')}><div className="flex-center py-4"><Spinner size={20} /></div></Dialog>
  return (
    <Dialog title={t('Sell gold')}>
      <p className="fs14 mt-3 mb-0">{tvar('Selling gold takes a little {{ ticker }} for the network fee, and this wallet has none yet.', { ticker: m.coin })}</p>
      {m.canSwap
        ? (
          <>
            <p className="fs14 grey mt-2 mb-0">{tvar('Swap a little of something else in this wallet for {{ ticker }} first.', { ticker: m.coin })}</p>
            <div className="d-flex mt-4">
              <button type="button" className="flex-grow-1 me-2" onClick={close}>{t('Close')}</button>
              <button type="button" className="feature demi flex-grow-1"
                onClick={() => app.setForm({ form: 'swap', data: { ticker: m.ticker } })}>
                {tvar('Get {{ ticker }}', { ticker: m.coin })}
              </button>
            </div>
          </>
          )
        : (
          <>
            <p className="fs14 grey mt-2 mb-0">{tvar("This wallet holds only gold, so there's nothing to swap for {{ ticker }}. Receive a little {{ ticker }} first.", { ticker: m.coin })}</p>
            <div className="d-flex mt-4">
              <button type="button" className="flex-grow-1 me-2" onClick={close}>{t('Close')}</button>
              <button type="button" className="feature demi flex-grow-1"
                onClick={() => app.setForm({ form: 'receive', data: { ticker: m.ticker } })}>
                {t('Receive')}
              </button>
            </div>
          </>
          )}
    </Dialog>
  )
}

function SellProgress ({ swap, tok, unit, heldBefore }: { swap: IntentsSwap, tok: GoldToken, unit: WeightUnit, heldBefore: HeldBefore }) {
  if (tradeStage(swap) === 'arrived') {
    const r = sellResult(swap, tok, unit, heldBefore)
    return (
      <Dialog title={t('Gold sold')}>
        <p className="fs24 demi mono mt-3 mb-0">{r.got}</p>
        <p className="fs14 mt-2 mb-0">{r.sold}</p>
        <p className="mono fs14 demi mt-1 mb-0">{r.hold}</p>
        <div className="flex-stretch-column mt-4">
          <button type="button" className="feature demi py-2" onClick={close}>{t('Done')}</button>
        </div>
      </Dialog>
    )
  }
  return <Progress title={t('Selling gold')} m={sellProgress(swap, tok, unit)} swap={swap} />
}
