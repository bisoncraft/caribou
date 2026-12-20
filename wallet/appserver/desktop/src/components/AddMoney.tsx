import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { onAmountPaste, parseAmount } from '@caribou/shared/amount'
import { cashUsd, formatCash } from '@caribou/shared/cash'
import { LendingOp } from '@caribou/shared/lending'
import LendConsent from './LendConsent'
import {
  AddMoney as Model, SourceOption, belowMinimumText, coinText, costText, durationText, earningLine, earningTitle,
  checkFeeShort, feeShortNotice, feeText, marketTokenID, minimumText, nextIdle, paybackNote, PreviewProblem, sourceLine, sourceOptions, supplyProgress, timeText,
  useAddMoney, usdText
} from '@caribou/shared/addMoney'
import { useUnlentAfter } from '@caribou/shared/takeOut'
import AssetLogo from './AssetLogo'
import Spinner from './Spinner'
import { useModalBusy } from './modalBusy'
import { Big, Dialog, Line, Notice, Password, Recent, Settling, Stages, SubLine, UnlentButtons, Updating, close, toEarn } from './TransferParts'

// AddMoney is the Add money dialog: how much and from which balance, the
// check with its figures and consent, and the money on its way. ticker is
// the market coin picked on the Earn page.
export default function AddMoney ({ ticker, sourceAssetID }: { ticker?: string, sourceAssetID?: number }) {
  const m = useAddMoney({ ticker, sourceAssetID })
  useModalBusy(m.sending)
  if (m.step === 'pick') return <Pick m={m} />
  if (m.step === 'check') return <Check m={m} />
  if (m.step === 'way' && m.op) return <Way m={m} op={m.op} />
  return <Amount m={m} />
}

/*
 * How much
 */

function SourceRow ({ o, market, selected, onClick, chevron }: { o: SourceOption, market: string, selected?: boolean, onClick: () => void, chevron?: boolean }) {
  const r = o.row
  const usd = r.usd === null || r.amount <= 0 ? '' : cashUsd(r.available / r.amount * r.usd)
  return (
    <button type="button" role={chevron ? undefined : 'radio'} aria-checked={chevron ? undefined : selected}
      className={`gold-pick-row w-100 d-flex align-items-center text-left px-3 py-2 mb-2 ${selected ? 'selected' : ''}`} onClick={onClick}>
      <AssetLogo assetID={r.assetID} ticker={r.ticker} className="icon-32 me-3" />
      <span className="flex-grow-1">
        <span className="d-block demi fs14">{r.name}</span>
        <span className="d-block fs12 grey">{sourceLine(o, market)}</span>
        {o.why && <span className="d-block fs12 warncolor">{o.why}</span>}
      </span>
      <span className="mono fs14 text-right ms-2">{usd}</span>
      {chevron && <span className="ico-arrow-down fs12 grey ms-2" aria-hidden="true" />}
    </button>
  )
}

function Amount ({ m }: { m: Model }) {
  const options = sourceOptions(m.market)
  if (options.length === 0) {
    return (
      <Dialog title={t('Earn interest')}>
        {m.moved && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.moved}</p>}
        <p className="grey mt-3 mb-0">{t('There are no dollars in this wallet to lend yet.')}</p>
        <Big onClick={() => app.setForm({ form: 'addcash', data: {} })}>{t('Add cash')}</Big>
      </Dialog>
    )
  }
  const short = m.row ? feeShortNotice(m.row) : null
  return (
    <Dialog title={t('Earn interest')} step={1}>
      <p className="fs16 demi mt-3 mb-2">{t('Take it from')}</p>
      {m.option
        ? <SourceRow o={m.option} market={m.market} selected chevron onClick={() => m.setStep('pick')} />
        : <button type="button" className="w-100 py-2" onClick={() => m.setStep('pick')}>{t('Pick a balance')}</button>}
      {short && m.row && (
        <Notice kind="warn" title={short.title} text={short.text}>
          <div className="d-flex mt-2">
            <button type="button" className="demi fs13 px-3 py-1 me-2"
              onClick={() => app.setForm({ form: 'swap', data: { ticker: m.row?.feeTicker, tickerSide: 'buy' } })}>
              {t('Get some')}
            </button>
            <button type="button" className="demi fs13 px-3 py-1" onClick={() => m.setStep('pick')}>{t('Use another balance')}</button>
          </div>
        </Notice>
      )}
      <label htmlFor="add-money-amount" className="d-block fs16 demi mt-3">{t('How much?')}</label>
      <div className="gold-amount-field d-flex align-items-baseline fs28 px-3 py-2 mt-2">
        <input id="add-money-amount" type="text" inputMode="decimal" autoComplete="off" autoFocus
          className="gold-amount-input mono demi p-0 flex-grow-1" value={m.amount}
          onChange={e => m.setAmount(e.target.value)} onPaste={onAmountPaste(m.setAmount)} />
        <span className="fs16 demi grey ms-2">{m.row?.ticker ?? ''}</span>
        <button type="button" className="demi fs13 px-3 py-1 ms-2" disabled={!m.row} onClick={m.all}>{t('All')}</button>
      </div>
      {m.writeLike && <p role="alert" className="warncolor fs13 mt-1 mb-0">{m.writeLike}</p>}
      <div className="fs13 grey mt-1">
        {m.isAll && m.row
          ? tvar('{{ amount }}, all of this balance', { amount: `${formatCash(parseAmount(m.amount) ?? 0, m.decimals)} ${m.row.ticker}` })
          : m.amountUsd >= 0.01 ? `≈ ${cashUsd(m.amountUsd)}` : m.amountUsd > 0 ? cashUsd(m.amountUsd) : ''}
      </div>
      {m.projection && (
        <div className="cash-card p-3 mt-3">
          <div className="fs16">{t('Could make about')} <span className="demi accent-green">{tvar('{{ month }} a month', { month: m.projection.month })}</span></div>
          <div className="fs13 grey mt-1">
            {m.nowRate
              ? tvar('At the 30-day average, {{ avg }} a year. Right now it pays {{ now }}.', { avg: m.projection.avg, now: m.nowRate })
              : tvar('At the 30-day average, {{ avg }} a year.', { avg: m.projection.avg })}
          </div>
        </div>
      )}
      {m.others > 0 && (
        <p className="fs13 grey mt-3 mb-0">{tvar('Each balance moves on its own. The other {{ usd }} stays ready to use.', { usd: cashUsd(m.others) })}</p>
      )}
      {m.moved && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.moved}</p>}
      {m.amountProblem && m.amountProblem !== m.writeLike && m.amount !== '' && !short && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.amountProblem}</p>}
      <Big disabled={!m.canContinue} onClick={m.toCheck}>{t('Continue')}</Big>
    </Dialog>
  )
}

function Pick ({ m }: { m: Model }) {
  const options = sourceOptions(m.market)
  return (
    <Dialog title={t('Take it from')} onBack={() => m.setStep('amount')}>
      <div role="radiogroup" aria-label={t('Take it from')} className="mt-3">
        {options.map(o => (
          <SourceRow key={o.row.assetID} o={o} market={m.market} selected={o.row.assetID === m.sourceID} onClick={() => m.pickSource(o.row.assetID)} />
        ))}
      </div>
      <button type="button" className="gold-pick-row w-100 d-flex align-items-center text-left px-3 py-2"
        onClick={() => app.setForm({ form: 'swap', data: { ticker: m.market, tickerSide: 'buy' } })}>
        <span className="flex-grow-1">
          <span className="d-block demi fs14">{t('Another coin')}</span>
          <span className="d-block fs12 grey">{tvar('Sell another coin for {{ ticker }} first', { ticker: m.market })}</span>
        </span>
        <span className="ico-chevron-left mirror-x fs12 grey ms-2" aria-hidden="true" />
      </button>
    </Dialog>
  )
}

/*
 * Check
 */

function Problem ({ problem }: { problem: PreviewProblem }) {
  return (
    <div role="alert" className="mt-3">
      <div className="warncolor fs14">{problem.lead}</div>
      {problem.detail && <div className="grey fs12 mt-1">{problem.detail}</div>}
    </div>
  )
}

function Check ({ m }: { m: Model }) {
  const p = m.preview
  const f = m.figures
  const network = p ? app.user?.assets[p.sourceAssetID] : undefined
  const net = network ? app.user?.assets[network.token?.networkID ?? network.id]?.name ?? '' : ''
  // Below the minimum for a first time, only the figures and the way to
  // add more are shown; without figures, only why.
  const below = Boolean(f?.belowMinimum) && !m.frozen
  const failed = (!p || !f) && Boolean(m.previewErr) && !m.frozen
  // A fee coin that falls short shows the fee and how to get some, in
  // place of the consent, password and button.
  const short = p && f && !below && !m.frozen ? checkFeeShort(p) : null
  const note = f && !below ? paybackNote(f, m.market) : null
  return (
    <Dialog title={t('Earn interest')} step={2} onBack={m.frozen ? undefined : m.back}>
      {/* With no button, the note of the last answer heads the body. */}
      {(below || failed || short) && m.note && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.note}</p>}
      {!p || !f
        ? (m.previewErr
            ? <Problem problem={m.previewErr} />
            : <div className="d-flex align-items-center grey mt-3"><Spinner className="me-2" />{t('Checking the figures...')}</div>
          )
        : (
          <>
            <div className="mt-3">
              <div className="section-label fs11 grey demi">{t('You put in')}</div>
              <div className="mono fs24 demi mt-1">{coinText(f.putIn)}</div>
              <div className="fs13 grey">{[usdText(f.putIn), net ? tvar('From {{ network }}', { network: net }) : ''].filter(Boolean).join(' · ')}</div>
            </div>
            <div className="mt-3">
              <div className="section-label fs11 grey demi">{t('Principal after costs')}</div>
              {f.startsEarning
                ? <div className="mono fs24 demi accent-green mt-1">{tvar('about {{ amount }}', { amount: coinText(f.startsEarning) })}</div>
                : <div className="fs24 demi mt-1">—</div>}
              {f.startsEarning && usdText(f.startsEarning) && <div className="fs13 grey">{usdText(f.startsEarning)}</div>}
              {f.minimum && <div className="fs13 grey mt-1">{minimumText(f.minimum, f.opening)}</div>}
            </div>
            {f.belowMinimum && <Notice kind="warn" title={t('Too little for a first time')} text={belowMinimumText(f.belowMinimum)} />}
            <div className="mt-3">
              {m.nowRate && <Line label={t('Rate now')}>{m.nowRate} {t('a year, changes daily')}</Line>}
              {timeText(p.timeEstimate) && <Line label={t('Time')}>{timeText(p.timeEstimate)}</Line>}
              <Line label={t('What it costs')} strong>
                <span className="demi">{f.totalUsd === null ? t('Not known yet') : costText(f.totalUsd)}</span>
              </Line>
              <div className="py-2 ps-3 border-bottom">
                <SubLine label={t('The swap')}>{f.swap.usd === null ? '—' : costText(f.swap.usd)}</SubLine>
                {f.caribouUsd !== null && (
                  <div className="fs12 grey ps-2">{tvar("Includes Caribou's part, {{ usd }}", { usd: costText(f.caribouUsd) })}</div>
                )}
                {f.opening && <SubLine label={t('Opening your lending account, one time')}>{usdText(f.opening) || coinText(f.opening)}</SubLine>}
                {f.network
                  ? <SubLine label={tvar('{{ network }} network fee, about', { network: net || f.network.ticker })}>{f.network.usd === null ? feeText(f.network) : `${feeText(f.network)} · ${costText(f.network.usd)}`}</SubLine>
                  : <SubLine label={t('Network fee')}>{t("Couldn't be estimated")}</SubLine>}
              </div>
              {f.paybackDays !== null && <Line label={t('Interest covers that in')}>{durationText(f.paybackDays)}</Line>}
            </div>
            {note && (
              <Notice kind="info" title={note.title} text={note.text}>
                {!m.frozen && <button type="button" className="demi fs13 px-3 py-1 mt-2" onClick={m.back}>{t('Add more')}</button>}
              </Notice>
            )}
          </>
          )}
      {short && (
        <Notice kind="warn" title={short.title} text={short.text}>
          <div className="d-flex mt-2">
            <button type="button" className="demi fs13 px-3 py-1 me-2"
              onClick={() => app.setForm({ form: 'swap', data: { ticker: short.feeTicker, tickerSide: 'buy' } })}>
              {t('Get some')}
            </button>
            <button type="button" className="demi fs13 px-3 py-1" onClick={() => m.setStep('pick')}>{t('Use another balance')}</button>
          </div>
        </Notice>
      )}
      {(below || (failed && m.previewErr?.tooSmall)) && <Big onClick={m.back}>{t('Add more')}</Big>}
      {(below || failed || short) && <Big ghost onClick={close}>{t('Close')}</Big>}
      {!below && !failed && !short && <CheckBottom m={m} />}
    </Dialog>
  )
}

// CheckBottom is the check step below the figures: what is under way, and
// the wait while a lost call is settled or else what CheckAsk asks.
function CheckBottom ({ m }: { m: Model }) {
  const p = m.preview
  return (
    <>
      <Recent shown={m.shown} highlight={m.highlight} now={m.now} />
      {p?.preparing && !m.frozen && <p role="status" className="grey fs13 mt-3 mb-0">{t('Another transfer is being prepared. The button works again once it is done.')}</p>}
      {m.waiting ? <Settling /> : <CheckAsk m={m} />}
    </>
  )
}

// CheckAsk is the consent with its terms, the password and the button. A call
// being settled has none of them: nothing typed is sent.
function CheckAsk ({ m }: { m: Model }) {
  const p = m.preview
  const f = m.figures
  return (
    <>
      {m.needsConsent && <LendConsent ticked={m.ticked} setTicked={m.setTicked} disabled={m.frozen} />}
      {m.requirePW && <Password id="add-money-pw" value={m.pw} onChange={m.setPW} disabled={m.sending} />}
      {m.note && <p role="alert" className="warncolor fs14 mt-3 mb-0">{m.note}</p>}
      {p && f && !m.frozen && m.previewErr && <Problem problem={m.previewErr} />}
      {p && f && !m.frozen && !m.previewErr && !m.fresh && <Updating />}
      <Big disabled={!m.canLend} onClick={m.lend}>
        {m.sending ? <span className="d-inline-flex align-items-center"><Spinner className="me-2" />{m.lendLabel}</span> : m.lendLabel}
      </Big>
    </>
  )
}

/*
 * On its way
 */

function Way ({ m, op }: { m: Model, op: LendingOp }) {
  const p = supplyProgress(op, m.now)
  // Money that arrived without being lent can be lent or sent on, while
  // the account holds some, by a summary read after the supply ended.
  const tokenID = marketTokenID(m.market)
  const after = useUnlentAfter(op, tokenID)
  if (p.end === 'done') return <Done m={m} op={op} />
  const unlent = p.end === 'partial' || p.end === 'stranded' ? after : 0
  return (
    <Dialog title={p.title}>
      <Stages stages={p.stages} />
      {p.checking && <p className="fs14 mt-3 mb-0">{t("Caribou is checking whether it was sent. Please don't send it again.")}</p>}
      {p.notice && <Notice kind={p.notice.kind} title={p.notice.title} text={p.notice.text} detail={p.notice.detail} />}
      {!p.end && <p className="fs13 grey mt-3 mb-0">{t('You can close this. It carries on by itself, and Activity keeps track.')}</p>}
      {p.end === 'refunded' && <Big onClick={() => m.startOver(op.walletAssetID)}>{t('Try again')}</Big>}
      {unlent > 0 && <UnlentButtons tokenID={tokenID} amount={unlent} />}
      {(p.end === 'partial' || p.end === 'stranded') && <Big ghost={unlent > 0} onClick={toEarn}>{t('See it in Earn')}</Big>}
      <Big ghost onClick={close}>{t('Close')}</Big>
    </Dialog>
  )
}

function Done ({ m, op }: { m: Model, op: LendingOp }) {
  const next = nextIdle(m.market, op.walletAssetID)
  return (
    <Dialog title={t('Earning interest')}>
      <div className="flex-center flex-column text-center mt-3">
        <span className="earn-disc icon-48 flex-center fs24"><span className="ico-check" aria-hidden="true" /></span>
        <div className="fs18 demi mt-3">{earningTitle(op)}</div>
        <p className="grey mt-1 mb-0">{earningLine(op)}</p>
      </div>
      {next && (
        <div className="cash-card p-3 mt-4">
          <div className="d-flex align-items-center">
            <AssetLogo assetID={next.row.assetID} ticker={next.row.ticker} className="icon-32 me-3" />
            <span className="flex-grow-1">
              <span className="d-block demi fs16">{tvar('{{ usd }} is idle on {{ network }}', { usd: next.usd, network: next.row.networkName })}</span>
              {next.month && <span className="d-block fs13 grey">{tvar('It could make about {{ month }} a month', { month: next.month })}</span>}
            </span>
          </div>
          <div className="flex-stretch-column mt-3">
            <button type="button" className="demi py-2" onClick={() => m.startOver(next.row.assetID)}>{t('Add that too')}</button>
          </div>
        </div>
      )}
      <Big onClick={toEarn}>{t('Done')}</Big>
    </Dialog>
  )
}
