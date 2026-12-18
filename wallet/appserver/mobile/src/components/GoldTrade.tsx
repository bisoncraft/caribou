import { ReactNode, useEffect, useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { AssetVariant } from '@caribou/shared/assets'
import GoldLeaf from '@caribou/shared/components/GoldLeaf'
import { IntentsAsset, IntentsSwap, assetName, assetTicker } from '@caribou/shared/intents'
import { custodyDisclosure, custodyEntries, screeningDisclosure, slippagePct, unitInfoFor } from '@caribou/shared/swap'
import { trustlineGate, useReceiveUpdates } from '@caribou/shared/trustline'
import { GOLD_BUY_TICKER, WeightUnit, formatUsd, rungOnceLine, unitPluralName } from '@caribou/shared/gold'
import { AMOUNT_PATTERN, GoldToken, PayOption, goldTradeToken, tradeAmount, tradeStage } from '@caribou/shared/goldTrade'
import {
  BUY_PRESETS, DASH, Form, HeldBefore, HoldLine, NoFeeCoin as NoFeeCoinModel, ProgressModel, SALE_PARTS, activationTicker, buyProgress,
  sellActivateLabels, dollars, getAbout, leastTip, newRung, salePartLabel, sellProgress, sellResult, statusLine, gasText,
  useBuyResult, useBuySeries, useSellSeries, heldText
} from '@caribou/shared/goldSeries'
import { holdingArt } from '@caribou/shared/goldView'
import { useNav } from '../nav'
import { ChipRow, Icon, NavHeader, PasswordField, Segments, SlideToConfirm, Spinner } from './ui'
import { StageItem } from './SwapProgress'
import { SwapLogo } from './Swap'
import AddAssetsSheet from './AddAssetsSheet'
import TrustlineGate from './TrustlineGate'

// Drawing size in CSS pixels. The canvas shrinks to its card's width at
// narrower screens and keeps its shape.
const ART_W = 346
const ART_H = 210

/*
 * Android hardware back is not wired in the mobile app yet. When it is, it
 * acts in the gold flows as each screen's header control does: on a first
 * step and on the progress and result screens it closes the flow, on a later
 * step it returns to the step before, and while a swap is being sent it does
 * nothing. An open activation sheet closes first.
 */

/*
 * Shared pieces
 */

interface FlowProps {
  title: string
  // step numbers the series' steps out of three; progress and result
  // screens leave it out.
  step?: number
  // onBack returns to the step before; without it the header closes the
  // flow. busy withholds both while a swap is being sent.
  onBack?: () => void
  busy?: boolean
  children: ReactNode
  foot?: ReactNode
}

// Flow is a gold flow screen: the header, the step bar, the scrolling body
// and the pinned foot.
function Flow ({ title, step, onBack, busy, children, foot }: FlowProps) {
  const nav = useNav()
  return (
    <div className='frame'>
      <NavHeader title={title} onBack={busy ? undefined : onBack ?? nav.back} close={!onBack} />
      {step !== undefined && (
        <div className='gold-steps'>
          <Segments n={step} of={3} label={tvar('Step {{ n }} of {{ total }}', { n: String(step), total: '3' })} />
        </div>
      )}
      <div className='scroll'>
        <div className='body'>{children}</div>
      </div>
      {foot && <div className='foot'>{foot}</div>}
    </div>
  )
}

// NewMark is the "New" pill beside a newly reached rung.
export function NewMark () {
  return <span className='gold-new'>{t('New')}</span>
}

// Holding draws a holding in its default comparison, under a line naming
// that comparison, with its caption and the "New" mark for a newly reached
// rung.
export function Holding ({ grams, rung, label, value, onceHeadline }: { grams: number, rung: number | null, label: string, value?: string, onceHeadline?: boolean }) {
  const art = holdingArt(grams, rung, onceHeadline)
  return (
    <div className='gold-card mt16'>
      <div className='gold-head'>
        <span className='lbl'>{label}</span>
        {value && <span className='mono demi fs14 metal'>{value}</span>}
      </div>
      <p className='fs13 grey mt4'>{art.form}</p>
      <div className='gold-art mt8'>
        <GoldLeaf scene={art.scene} width={ART_W} height={ART_H} />
      </div>
      {art.newLine && <p className='fs14 demi mt8'><NewMark />{art.newLine}</p>}
      {art.caption && (
        <p className='fs14 demi mt8'>
          {art.newOnCaption && <NewMark />}
          {art.caption}
        </p>
      )}
    </div>
  )
}

// HeldNow is the holding before a trade, at the top of its first step.
function HeldNow ({ line }: { line: HoldLine | null }) {
  return (
    <div className='gold-card gold-head'>
      <span className='lbl'>{t('You hold')}</span>
      {line
        ? (
          <span className='mono fs14 demi'>
            {line.weight}
            {line.usd && <span className='grey'> {line.usd}</span>}
          </span>
          )
        : <span className='fs14 grey'>{t('None yet')}</span>}
    </div>
  )
}

function Line ({ label, children }: { label: string, children: ReactNode }) {
  return (
    <div className='kv'>
      <span>{label}</span>
      <span className='gold-val'>{children}</span>
    </div>
  )
}

// Val shows a value in the mono face, or the dash in the text face, so every
// missing value reads the same.
function Val ({ v }: { v: string }) {
  return v === DASH ? <>{DASH}</> : <span className='mono'>{v}</span>
}

// AtLeast is a check screen's "You get": the least the swap can deliver as
// the headline, with its explanation a tap away, and the likely amount
// beneath.
function AtLeast ({ least, likely, metal, children }: { least: string | null, likely: string | null, metal?: boolean, children?: ReactNode }) {
  const [tip, setTip] = useState(false)
  return (
    <div className='mt16'>
      <span className='lbl'>{t('You get')}</span>
      {least === null
        ? <div className='gold-big mt4'>{DASH}</div>
        : (
          <button type='button' className={`gold-big gold-tip-btn mono mt4 ${metal ? 'metal' : ''}`} aria-expanded={tip} onClick={() => setTip(!tip)}>
            {tvar('At least {{ amount }}', { amount: least })}
            <Icon name='info' className='grey fs13 ms4' />
          </button>
          )}
      {tip && <p className='fs13 grey mt4'>{leastTip()}</p>}
      {likely && <div className='fs13 grey'>{tvar('likely about {{ amount }}', { amount: likely })}</div>}
      {children}
    </div>
  )
}

interface AmountFieldProps {
  id: string
  label: string
  text: string
  setText: (v: string) => void
  dollarsMode: boolean
  unit: WeightUnit
  approx: string
  // toggle switches between a weight and a dollar entry, when there is a
  // price to convert with.
  toggle?: () => void
}

// AmountField is the large amount entry: the number, the unit or dollar
// sign beside it, the approximate other measure and the switch beneath.
function AmountField ({ id, label, text, setText, dollarsMode, unit, approx, toggle }: AmountFieldProps) {
  return (
    <div className='amt-box mt12'>
      <div className='amt-line'>
        {dollarsMode && <span className='amt-unit mono'>$</span>}
        <input id={id} aria-label={label} type='text' inputMode='decimal' autoComplete='off'
          className='amt-input mono metal' value={text} placeholder='0'
          onChange={e => { if (AMOUNT_PATTERN.test(e.target.value)) setText(e.target.value) }} />
        {!dollarsMode && <span className='amt-unit'>{unitPluralName(unit)}</span>}
      </div>
      <div className='amt-sub'>
        <span className='mono fs13 grey'>{approx}</span>
        {toggle && (
          <button type='button' className='link' onClick={toggle}>
            {dollarsMode ? t('Enter a weight instead') : t('Enter dollars instead')}
          </button>
        )}
      </div>
    </div>
  )
}

function Progress ({ title, m, swap }: { title: string, m: ProgressModel, swap: IntentsSwap }) {
  const nav = useNav()
  const close = <button type='button' className='btn secondary' onClick={nav.back}>{t('Close')}</button>
  const foot = m.attention
    ? (
      <div className='btn-row'>
        {close}
        <button type='button' className='btn' onClick={() => nav.replace({ kind: 'swapProgress', depositAddress: swap.depositAddress })}>{t('Swap details')}</button>
      </div>
      )
    : close
  return (
    <Flow title={title} foot={foot}>
      <ol className='swap-steps gold-stages' aria-label={t('Progress')}>
        {m.labels.map((label, i) => (
          <StageItem key={i} label={label} sub={i === 1 && m.eta ? m.eta : undefined} state={m.states[i]}
            first={i === 0} barDone={m.states[i] === 'done' || m.states[i] === 'current'} />
        ))}
      </ol>
      <p role={m.ended ? 'alert' : undefined} className={`fs14 center ${m.ended ? 'warn' : 'grey'}`}>{m.line}</p>
    </Flow>
  )
}

// Custody is the "During the swap" line and its disclosure.
function Custody ({ pay, get }: { pay: IntentsAsset | null, get: IntentsAsset | null }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Line label={t('During the swap')}>
        <button type='button' className='gold-tip-btn' aria-expanded={open} onClick={() => setOpen(!open)}>
          {t('The swap service holds the payment')}
          <Icon name='info' className='grey fs13 ms4' />
        </button>
      </Line>
      {open && (
        <div className='swap-tip fs12'>
          <p className='grey'>{custodyDisclosure()}</p>
          {custodyEntries(pay, get).map(e => (
            <p key={e.chain} className='mt8'><span className='demi'>{e.chain}:</span> {e.trust}.</p>
          ))}
          <p className='grey mt8'>{screeningDisclosure()}</p>
        </div>
      )}
    </>
  )
}

// Commit is a check step's foot: the password when one is needed, the
// form's status, and the slider that sends the swap.
function Commit ({ f, payTicker, slide, figure, busyLabel, confirm, unsizedAgain = false }: {
  f: Form, payTicker: string, slide: string, figure: string, busyLabel: string, confirm: () => void, unsizedAgain?: boolean
}) {
  const s = statusLine(f, payTicker, unsizedAgain)
  return (
    <div className='gold-commit'>
      {s && (
        <p role={s.alert ? 'alert' : 'status'} className={`fs14 gold-status ${s.alert ? 'warn' : 'grey'}`}>
          {!s.alert && <Spinner small />}
          {s.text}
        </p>
      )}
      {f.execErr && <div role='alert' className='err-box'>{f.execErr}</div>}
      {f.requirePW && <PasswordField value={f.pw} onChange={f.setPW} placeholder={t('App password')} disabled={f.executing} />}
      <SlideToConfirm label={slide} busyLabel={busyLabel} onCommit={confirm} disabled={!f.canExecute} busy={f.executing} resetKey={figure} />
    </div>
  )
}

// Unavailable stands in for a series with nothing to trade. retry, given
// when the swap catalog failed to load, starts the series over.
function Unavailable ({ title, retry }: { title: string, retry?: () => void }) {
  const nav = useNav()
  const close = <button type='button' className='btn secondary' onClick={nav.back}>{t('Close')}</button>
  const foot = retry
    ? (
      <div className='btn-row'>
        {close}
        <button type='button' className='btn' onClick={retry}>{t('Retry')}</button>
      </div>
      )
    : close
  return (
    <Flow title={title} foot={foot}>
      <p className='warn fs14'>{t('Gold trading is not available in this wallet right now.')}</p>
    </Flow>
  )
}

interface PickRowProps {
  assetID: number
  ticker: string
  name: string
  sub?: ReactNode
  value?: string
  selected: boolean
  disabled?: boolean
  onPick: () => void
}

// PickRow is one choice in a radio list of assets.
function PickRow ({ assetID, ticker, name, sub, value, selected, disabled, onPick }: PickRowProps) {
  return (
    <button type='button' role='radio' aria-checked={selected} disabled={disabled} className='row tappable gold-pick' onClick={onPick}>
      <SwapLogo assetID={assetID} ticker={ticker} className='coin' />
      <div className='grow'>
        <div className='t1'>{name}</div>
        {sub}
      </div>
      {value && <span className='mono fs14'>{value}</span>}
      {selected && !disabled && <Icon name='check' className='accent' />}
    </button>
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

function BuySeries ({ tok, retry }: { tok: GoldToken, retry: () => void }) {
  const nav = useNav()
  const s = useBuySeries(tok)
  const { f, unit, step, setStep, dollarsMode, amount, grams, rate, options, chosen, check } = s

  if (step === 'progress' && s.swap) return <BuyProgress swap={s.swap} tok={tok} unit={unit} heldBefore={s.heldBefore} />
  // A swap catalog without the gold token, or one that failed to load,
  // leaves nothing to buy, so the series stops before any step can lead to
  // a payment.
  if (s.gate) return <Unavailable title={t('Buy gold')} retry={s.gate === 'error' ? retry : undefined} />

  if (step === 'amount') {
    const foot = (
      <>
        {s.price && <p className='mono fs12 grey center mb12'>{s.price}</p>}
        <button type='button' className='btn' disabled={amount === 0} onClick={s.toPay}>{t('Continue')}</button>
      </>
    )
    return (
      <Flow title={t('Buy gold')} step={1} foot={foot}>
        <HeldNow line={s.holdLine} />
        <p className='fs16 demi mt16'>{t('How much?')}</p>
        <AmountField id='gold-buy-amount' label={dollarsMode ? t('Dollars') : unitPluralName(unit)} text={s.text}
          setText={s.setText} dollarsMode={dollarsMode} unit={unit} approx={s.approx}
          toggle={rate > 0 ? s.toggleMode : undefined} />
        <ChipRow className='pills gold-pills'>
          {s.goal && (
            <button type='button' aria-pressed={s.goalPicked} className={s.goalPicked ? 'fp on' : 'fp'} onClick={s.pickGoal}>
              {s.goalLabel}
            </button>
          )}
          {rate > 0 && BUY_PRESETS.map(p => {
            const on = dollarsMode && amount === p
            return (
              <button key={p} type='button' aria-pressed={on} className={on ? 'fp on' : 'fp'} onClick={() => s.pickPreset(p)}>
                {dollars(p)}
              </button>
            )
          })}
        </ChipRow>
        {grams > 0 && (
          <Holding grams={s.held + grams} rung={newRung(s.held, s.held + grams)} label={t("Then you'd hold")}
            value={heldText(s.held + grams, unit, tok)} />
        )}
        {s.retry && <p role='alert' className='warn fs14 mt16'>{s.retry}</p>}
      </Flow>
    )
  }

  if (step === 'pay') {
    const nothing = f.assets !== null && options.length === 0
    const foot = nothing
      ? (
        <div className='btn-row'>
          <button type='button' className='btn secondary' onClick={nav.back}>{t('Close')}</button>
          <button type='button' className='btn' onClick={() => nav.replace({ kind: 'receive' })}>{t('Receive')}</button>
        </div>
        )
      : <button type='button' className='btn' disabled={!s.canCheck} onClick={() => setStep('check')}>{t('Continue')}</button>
    return (
      <Flow title={t('Buy gold')} step={2} onBack={() => setStep('amount')} foot={foot}>
        <p className='fs16 demi'>{t('What would you like to pay with?')}</p>
        <p className='mono fs13 grey mt4'>{s.amountLine}</p>
        {f.assets === null
          ? <div className='center mt24'><Spinner /></div>
          : nothing
            ? <p className='fs14 mt16'>{t("There's nothing in this wallet to pay with yet. Receive some Bitcoin, Ether or USD Coin first.")}</p>
            : (
              <div role='radiogroup' aria-label={t('Pay with')} className='list mt16'>
                {options.map(o => <PayRow key={o.asset.assetID} o={o} selected={o.asset.assetID === f.sellID} onPick={() => f.pick('sell', o.asset)} />)}
              </div>
              )}
        {chosen?.status === 'ok' && f.gasShort && <p role='alert' className='warn fs14 mt16'>{gasText(f)}</p>}
      </Flow>
    )
  }

  return (
    <Flow title={t('Buy gold')} step={3} onBack={() => setStep('pay')} busy={f.executing}
      foot={<Commit f={f} payTicker={check.payTicker} slide={check.slide} figure={check.figure} busyLabel={t('Buying gold')} confirm={s.confirm} unsizedAgain={s.unsizedAgain} />}>
      <div className='gold-card'>
        <span className='lbl'>{t('You pay')}</span>
        <div className={`gold-big mt4 ${check.pay !== null ? 'mono' : ''}`}>{check.pay ?? DASH}</div>
        {check.payUsd && <div className='mono fs13 grey'>{check.payUsd}</div>}
        <AtLeast metal least={check.least} likely={check.likely}>
          {check.token && <div className='mono fs12 grey'>{check.token}</div>}
        </AtLeast>
      </div>
      <div className='kvs mt12'>
        <Line label={t('Price')}><Val v={check.price} /></Line>
        <Line label={t('Time')}>{check.time}</Line>
        <Line label={t('Network fee')}><Val v={check.networkFee} /></Line>
        {check.serviceFee > 0 && <Line label={t('Service fee')}>{slippagePct(check.serviceFee)}</Line>}
        <Custody pay={f.sellAsset} get={f.buyAsset} />
      </div>
      {check.share && <p className='warn fs14 mt12'>{check.share}</p>}
    </Flow>
  )
}

function PayRow ({ o, selected, onPick }: { o: PayOption, selected: boolean, onPick: () => void }) {
  const a = o.asset
  const ticker = assetTicker(a)
  const bal = app.user?.assets[a.assetID]?.wallet?.balance.available ?? 0
  const sub = (
    <>
      <div className='t2 mono'>{tradeAmount(bal, a.assetID, ticker, 'floor', unitInfoFor(a))}</div>
      {o.status === 'short' && <div className='t2 warn'>{t('Not enough')}</div>}
      {o.status === 'gas' && <div className='t2 warn'>{tvar('Not enough {{ ticker }} to cover the network fee.', { ticker: o.feeTicker })}</div>}
    </>
  )
  return (
    <PickRow assetID={a.assetID} ticker={ticker} name={assetName(a)} sub={sub} value={o.usd > 0 ? formatUsd(o.usd, 'floor') : undefined}
      selected={selected} disabled={o.status !== 'ok'} onPick={onPick} />
  )
}

function BuyProgress ({ swap, tok, unit, heldBefore }: { swap: IntentsSwap, tok: GoldToken, unit: WeightUnit, heldBefore: HeldBefore }) {
  if (tradeStage(swap) === 'arrived') return <BuyDone swap={swap} tok={tok} unit={unit} heldBefore={heldBefore} />
  return <Progress title={t('Buying gold')} m={buyProgress(swap)} swap={swap} />
}

function BuyDone ({ swap, tok, unit, heldBefore }: { swap: IntentsSwap, tok: GoldToken, unit: WeightUnit, heldBefore: HeldBefore }) {
  const nav = useNav()
  const r = useBuyResult(swap, tok, unit, heldBefore)
  return (
    <Flow title={t('Gold bought')} foot={<button type='button' className='btn' onClick={nav.back}>{t('Done')}</button>}>
      {r.rung !== null && <p className='gold-headline metal'>{rungOnceLine(r.rung)}</p>}
      <p className='fs14 mt8'>{r.bought}</p>
      <p className='mono fs14 demi mt4'>{r.hold}</p>
      <Holding grams={r.after} rung={r.rung} label={t('Your gold now')} onceHeadline />
      {r.next && <p className='fs13 grey mt8'>{r.next}</p>}
    </Flow>
  )
}

/*
 * Sell gold
 */

export function SellGold () {
  const [attempt, setAttempt] = useState(0)
  const tok = goldTradeToken()
  if (!tok || !app.wallet(tok.assetID)) return <Unavailable title={t('Sell gold')} />
  return <SellSeries key={attempt} tok={tok} retry={() => setAttempt(n => n + 1)} />
}

function SellSeries ({ tok, retry }: { tok: GoldToken, retry: () => void }) {
  const s = useSellSeries(tok)
  const { f, unit, step, setStep, dollarsMode, part, rate, check } = s
  // activating is the asset the "Something else" step is setting up.
  const [activating, setActivating] = useState<IntentsAsset | null>(null)

  if (step === 'progress' && s.swap) return <SellProgress swap={s.swap} tok={tok} unit={unit} heldBefore={s.heldBefore} />
  if (s.gate) return <Unavailable title={t('Sell gold')} retry={s.gate === 'error' ? retry : undefined} />

  if (step === 'amount' && s.noFeeCoin) return <NoFeeCoin m={s.noFeeCoin} loading={f.assets === null} />

  if (step === 'amount') {
    return (
      <Flow title={t('Sell gold')} step={1}
        foot={<button type='button' className='btn' disabled={!s.canContinue} onClick={() => setStep('paid')}>{t('Continue')}</button>}>
        <HeldNow line={s.holdLine} />
        {s.canSell && <p className='fs14 mt16'>{s.canSell}</p>}
        {s.paxgNote && <p className='fs13 grey mt4'>{s.paxgNote}</p>}
        {s.notReadyNote && <p className='fs13 grey mt4'>{s.notReadyNote}</p>}
        <p className='fs16 demi mt16'>{t('How much?')}</p>
        <AmountField id='gold-sell-amount' label={dollarsMode ? t('Dollars') : unitPluralName(unit)} text={s.shown}
          setText={s.type} dollarsMode={dollarsMode} unit={unit} approx={s.approx}
          toggle={rate > 0 ? s.toggleMode : undefined} />
        <ChipRow className='pills gold-pills'>
          {SALE_PARTS.map(p => (
            <button key={p} type='button' aria-pressed={part === p} className={part === p ? 'fp on' : 'fp'} onClick={() => s.choose(p)}>
              {salePartLabel(p)}
            </button>
          ))}
        </ChipRow>
        {s.overLine && <p role='alert' className='warn fs14 mt8'>{s.overLine}</p>}
        {s.afterLine && (
          <div className='gold-card gold-head mt16'>
            <span className='lbl'>{t("Then you'd hold")}</span>
            <span className='mono fs14 demi'>
              {s.afterLine.weight}
              {s.afterLine.usd && <span className='grey'> {s.afterLine.usd}</span>}
            </span>
          </div>
        )}
        {s.retry && <p role='alert' className='warn fs14 mt16'>{s.retry}</p>}
      </Flow>
    )
  }

  if (step === 'paid') {
    return (
      <Flow title={t('Sell gold')} step={2} onBack={() => setStep('amount')}
        foot={<button type='button' className='btn' disabled={!s.chosen} onClick={s.toCheck}>{t('Continue')}</button>}>
        <p className='fs16 demi'>{t('What would you like for it?')}</p>
        <p className='mono fs13 grey mt4'>{s.amountLine}</p>
        {f.assets === null
          ? <div className='center mt24'><Spinner /></div>
          : (
            <div role='radiogroup' aria-label={t('Get paid in')} className='list mt16'>
              {s.opts.ready.map(a => {
                const about = getAbout(a, s.saleUsd)
                return (
                  <PickRow key={a.assetID} assetID={a.assetID} ticker={assetTicker(a)} name={assetName(a)}
                    sub={about ? <div className='t2 mono'>{about}</div> : undefined}
                    selected={a.assetID === f.buyID} onPick={() => f.pick('buy', a)} />
                )
              })}
              {s.others.length > 0 && (
                <button type='button' className='row tappable' onClick={() => setStep('other')}>
                  <span className='grow t1'>{t('Something else')}</span>
                  <Icon name='chevron-left' className='chev' />
                </button>
              )}
            </div>
            )}
        <p className='fs13 grey mt12'>{t('It lands in this wallet.')}</p>
      </Flow>
    )
  }

  if (step === 'other') {
    return (
      <Flow title={t('Sell gold')} step={2} onBack={() => setStep('paid')}>
        <p className='fs16 demi'>{t('What would you like for it?')}</p>
        <p className='fs13 grey mt4'>{t("These aren't set up in this wallet yet. Pick one to set it up, and you'll come right back here.")}</p>
        <div className='list mt16'>
          {s.others.map(a => (
            <button key={a.assetID} type='button' className='row tappable' onClick={() => setActivating(a)}>
              <SwapLogo assetID={a.assetID} ticker={assetTicker(a)} className='coin' />
              <span className='grow t1'>{assetName(a)}</span>
              <span className='mono fs12 grey'>{assetTicker(a)}</span>
            </button>
          ))}
        </div>
        {activating && (
          <AddAssetsSheet
            onClose={() => setActivating(null)}
            focus={{
              ticker: activationTicker(activating),
              labels: sellActivateLabels(activating),
              onActivated: () => {
                const id = activating.assetID
                setActivating(null)
                s.resumeWith(id)
              }
            }}
          />
        )}
      </Flow>
    )
  }

  if (step === 'trust' && s.gateVariant) {
    return <TrustStep variant={s.gateVariant} onBack={() => setStep('paid')} onReady={() => setStep('check')} />
  }

  return (
    <Flow title={t('Sell gold')} step={3} onBack={() => setStep('paid')} busy={f.executing}
      foot={<Commit f={f} payTicker={GOLD_BUY_TICKER} slide={check.slide} figure={check.figure} busyLabel={t('Selling gold')} confirm={s.confirm} />}>
      <div className='gold-card'>
        <span className='lbl'>{t('You sell')}</span>
        <div className='gold-big mono metal mt4'>{check.sell}</div>
        <div className='mono fs12 grey'>{check.token}</div>
        <AtLeast least={check.least} likely={check.likely} />
      </div>
      <div className='kvs mt12'>
        <Line label={t('Price')}><Val v={check.price} /></Line>
        <Line label={t('Time')}>{check.time}</Line>
        <Line label={t('Network fee')}><Val v={check.networkFee} /></Line>
        {check.serviceFee > 0 && <Line label={t('Service fee')}>{slippagePct(check.serviceFee)}</Line>}
        <Custody pay={f.sellAsset} get={f.buyAsset} />
        <Line label={t("Then you'd hold")}><span className='mono'>{check.after}</span></Line>
      </div>
      {check.share && <p className='warn fs14 mt12'>{check.share}</p>}
    </Flow>
  )
}

// TrustStep hosts the trust-line gate inside the series, for a token that
// needs one to receive the proceeds, and continues once the line exists.
function TrustStep ({ variant, onBack, onReady }: { variant: AssetVariant, onBack: () => void, onReady: () => void }) {
  const nav = useNav()
  useReceiveUpdates(variant)
  const state = trustlineGate(variant)
  useEffect(() => {
    if (!state) onReady()
  }, [state])
  const networkID = variant.token?.networkID
  return (
    <Flow title={t('Sell gold')} step={2} onBack={onBack}>
      {state && (
        <TrustlineGate variant={variant} state={state}
          onReceiveNetwork={() => { if (networkID !== undefined) nav.push({ kind: 'receive', assetID: networkID }) }} />
      )}
    </Flow>
  )
}

// NoFeeCoin replaces the first step when the wallet has no coin for a sale's
// network fee. With other funds it offers a swap into the coin; with gold
// alone it points to Receive.
function NoFeeCoin ({ m, loading }: { m: NoFeeCoinModel, loading: boolean }) {
  const nav = useNav()
  if (loading) return <Flow title={t('Sell gold')}><div className='center mt24'><Spinner /></div></Flow>
  const foot = (
    <div className='btn-row'>
      <button type='button' className='btn secondary' onClick={nav.back}>{t('Close')}</button>
      {m.canSwap
        ? <button type='button' className='btn' onClick={() => nav.replace({ kind: 'swap', ticker: m.ticker })}>{tvar('Get {{ ticker }}', { ticker: m.coin })}</button>
        : <button type='button' className='btn' onClick={() => nav.replace({ kind: 'receive', ticker: m.ticker })}>{t('Receive')}</button>}
    </div>
  )
  return (
    <Flow title={t('Sell gold')} foot={foot}>
      <p className='fs14'>{tvar('Selling gold takes a little {{ ticker }} for the network fee, and this wallet has none yet.', { ticker: m.coin })}</p>
      <p className='fs14 grey mt8'>
        {m.canSwap
          ? tvar('Swap a little of something else in this wallet for {{ ticker }} first.', { ticker: m.coin })
          : tvar("This wallet holds only gold, so there's nothing to swap for {{ ticker }}. Receive a little {{ ticker }} first.", { ticker: m.coin })}
      </p>
    </Flow>
  )
}

function SellProgress ({ swap, tok, unit, heldBefore }: { swap: IntentsSwap, tok: GoldToken, unit: WeightUnit, heldBefore: HeldBefore }) {
  const nav = useNav()
  if (tradeStage(swap) === 'arrived') {
    const r = sellResult(swap, tok, unit, heldBefore)
    return (
      <Flow title={t('Gold sold')} foot={<button type='button' className='btn' onClick={nav.back}>{t('Done')}</button>}>
        <p className='gold-big mono'>{r.got}</p>
        <p className='fs14 mt8'>{r.sold}</p>
        <p className='mono fs14 demi mt4'>{r.hold}</p>
      </Flow>
    )
  }
  return <Progress title={t('Selling gold')} m={sellProgress(swap, tok, unit)} swap={swap} />
}
