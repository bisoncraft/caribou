import { ReactNode, useEffect, useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import { CashHolding, cashUsd } from '@caribou/shared/cash'
import {
  EarnCoin, EarnNotice, MonthBar, NoticeAction, RHEA_PRIVACY_URL, RHEA_TERMS_URL, avgNote, chartScale, earnedSoFar, counterDigits, counterNote, counterValue, earnCoins,
  earnHeld, earnMarketRows, earningSince, foundLine, heldIdle, heldNotices, howItWorks, interestCounter, interestTitle, lentFigure, mainCoin,
  makingLine, noProjection, offerRows, rateChartNote, risks, startHero, startLine, startNotices, startProjection, useEarnScreen, whoRunsIt
} from '@caribou/shared/earnPage'
import { lending } from '@caribou/shared/lending'
import { mostLent } from '@caribou/shared/takeOut'
import CoinLogo from '@caribou/shared/components/CoinLogo'
import WarnGlyph from '@caribou/shared/components/WarnGlyph'
import Spinner from './Spinner'
import { openOpDetail } from './OpRow'

// Earn is the lending page: the page before money is first lent, or the
// page with money lent. Adding money is the Add money dialog (AddMoney.tsx),
// taking it out the Take out dialog (TakeOut.tsx), and lending or sending on
// money that isn't earning the dialog in Unlent.tsx.
export default function Earn () {
  const { holding, now } = useEarnScreen()
  return (
    <div className="overflow-y-auto fill-abs">
      <div className="view-inner mx-auto w-100">
        {earnHeld(holding)
          ? <EarnHeld holding={holding} now={now} />
          : <EarnStart holding={holding} />}
      </div>
    </div>
  )
}

// addMoney opens the Add money dialog for a market coin.
function addMoney (ticker?: string) {
  app.setForm({ form: 'addmoney', data: { ticker } })
}

// takeOut opens the Take out dialog for a market coin; all asks for the
// most the pool lets out.
function takeOut (ticker?: string, all?: boolean) {
  app.setForm({ form: 'takeout', data: { ticker, all } })
}

// noticeAction runs a notice's button.
function noticeAction (a: NoticeAction) {
  if (a.kind === 'takeout') takeOut(a.ticker, a.all)
  else if (a.kind === 'stop') app.setForm({ form: 'stopchecking', data: { opID: a.opID } })
  else if (a.kind === 'details') openOpDetail(a.opID ?? '')
  else app.setForm({ form: 'unlent', data: { tokenID: a.tokenID, mode: a.kind } })
}

/*
 * The page before the first time
 */

function EarnStart ({ holding }: { holding: CashHolding }) {
  const coins = earnCoins()
  const notices = startNotices()
  const offers = offerRows(holding, coins)
  const note = avgNote(coins)
  const earned = earnedSoFar()
  // Until the public rates load, the hero says so, and a space holds the
  // table's place so that the sections below don't move when it arrives.
  const pending = lending.ratesPending
  return (
    <>
      <h1 className="fs28 demi m-0">{t('Earn interest on your idle cash')}</h1>
      {earned && <p className="fs16 demi accent-green mt-2 mb-0">{earned}</p>}
      <p className="grey fs16 mt-2 mb-0 cash-intro">{t("Lend out money you aren't using. The people who borrow it pay you for it.")}</p>
      <Notices notices={notices} />
      {pending
        ? (
          <section aria-label={t('What it could make')} className="cash-card d-flex align-items-center justify-content-center earn-hero-loading p-4 mt-4">
            <RatesLoading />
          </section>
          )
        : <StartHero holding={holding} coins={coins} />}

      {pending && <div className="earn-offers-space mt-5" aria-hidden="true" />}
      {!pending && offers.length > 0 && (
        <Section title={t('Where you can earn')}>
          <div className="fs16 demi mx-2 mb-2">{t('Cash')}</div>
          <table className="asset-table w-100">
            <thead>
              <tr className="asset-table-header">
                <th className="asset-th-asset section-label cash-th-name">{t('Coin')}</th>
                <th className="asset-th-num section-label">{t('Rate now')}</th>
                <th className="asset-th-num section-label">{t('30-day average')}</th>
                <th className="asset-th-num section-label">{t('You have idle')}</th>
                <th className="asset-th-num section-label">{t('Could make')}</th>
              </tr>
            </thead>
            <tbody>
              {offers.map(r => (
                <tr key={r.ticker} className="asset-row">
                  <td className="asset-row-asset">
                    <div className="d-flex align-items-center">
                      <CoinLogo ticker={r.ticker} className="icon-32" />
                      <div className="ms-2">
                        <div className="demi">{r.name}</div>
                        <div className={`fs12 ${r.closed ? 'warncolor' : 'grey'}`}>{r.closed ? t('Not taking new money right now') : t('Lent to borrowers')}</div>
                      </div>
                    </div>
                  </td>
                  <td className="asset-row-num mono fs16 demi accent-green">{r.now}</td>
                  <td className="asset-row-num mono">{r.avg}</td>
                  <td className="asset-row-num mono">{r.idle}</td>
                  <td className="asset-row-num">
                    <span className="d-inline-flex align-items-center">
                      <span className="mono">{r.couldMake}</span>
                      <button type="button" className="demi fs13 px-3 py-1 ms-3" disabled={r.closed} onClick={() => addMoney(r.ticker)}>{t('Start')}</button>
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <p className="grey fs13 mt-3 mx-2 mb-0">{t('You can lend the USDC and USDT you hold, on any network. Caribou swaps them for the one you pick on the way in.')}</p>
          {note && <p className="grey fs13 mt-1 mx-2 mb-0">{note}</p>}
        </Section>
      )}

      <Section title={t('How it works')}><HowItWorks /></Section>
      <Section title={t('What can go wrong')} id="earn-risks"><Risks /></Section>
      <WhoRunsIt className="border-top pt-3 mt-5" />
    </>
  )
}

// StartHero says what idle cash could make, for an amount on a slider, lent
// as the coin picked beside it, and shows that coin's rates.
function StartHero ({ holding, coins }: { holding: CashHolding, coins: EarnCoin[] }) {
  const hero = startHero(holding)
  const [amount, setAmount] = useState<number | null>(null)
  const [ticker, setTicker] = useState<string | null>(null)
  const coin = coins.find(c => c.ticker === ticker) ?? coins[0] ?? null
  const usd = Math.min(hero.max, Math.max(hero.min, amount ?? hero.amount))
  const projection = coin ? startProjection(usd, coin.ticker) : null
  const slider = hero.max > hero.min
  const catchLink = (
    <button type="button" className="noborder accent-text demi fs14 p-0"
      onClick={() => document.getElementById('earn-risks')?.scrollIntoView({ behavior: 'smooth' })}>
      {t("What's the catch?")}
    </button>
  )
  return (
    <section aria-label={t('What it could make')} className="cash-card d-flex cash-wrap earn-hero p-4 mt-4">
      <div className="earn-hero-half d-flex flex-column">
        <div className="section-label fs11 grey demi">{hero.idle !== null ? t('Your idle cash could make') : t('Lending could make')}</div>
        {coin && projection
          ? (
            <>
              <div className="d-flex align-items-baseline cash-wrap mt-1">
                <span className="cash-numeral mono fs50 demi accent-green">{projection.month}</span>
                <span className="fs24 demi">{t('a month')}</span>
              </div>
              <p className="grey mt-2 mb-0">{startLine(projection, coin.name)}</p>
            </>
            )
          : <p className="grey fs16 mt-2 mb-0">{noProjection()}</p>}
        {slider && (
          <>
            <label htmlFor="earn-amount" className="d-flex justify-content-between grey mt-4">
              <span>{t('If you lend')}</span>
              <span className="mono demi earn-strong">{cashUsd(usd)}</span>
            </label>
            <input id="earn-amount" type="range" className="earn-slider w-100" min={hero.min} max={hero.max} step={0.01} value={usd}
              onChange={e => setAmount(Number(e.target.value))} />
            <div className="d-flex justify-content-between fs12 grey">
              <span>{cashUsd(hero.min)}</span>
              <span>{hero.idle !== null ? t('all your idle cash') : cashUsd(hero.max)}</span>
            </div>
          </>
        )}
        <div className="d-flex align-items-center mt-auto pt-4">
          <button type="button" className="feature demi px-4 py-2 me-4" disabled={coin?.closed ?? false} onClick={() => addMoney(coin?.ticker)}>
            {t('Start earning')}
          </button>
          {catchLink}
        </div>
      </div>
      {coin && (
      <div className="earn-hero-half">
        {coins.length > 1 && (
          <div role="group" aria-label={t('Coin')} className="d-flex mb-3">
            {coins.map(c => (
              <button key={c.ticker} type="button" aria-pressed={c === coin} className={`earn-pill demi fs13 me-2 ${c === coin ? 'selected' : ''}`}
                onClick={() => setTicker(c.ticker)}>
                {c.name}
              </button>
            ))}
          </div>
        )}
        <RateCard coin={coin} />
      </div>
      )}
    </section>
  )
}

/*
 * The page with money lent
 */

function EarnHeld ({ holding, now }: { holding: CashHolding, now: number }) {
  const coins = earnCoins()
  const notices = heldNotices(holding, now)
  const rows = earnMarketRows(holding, coins)
  const idle = heldIdle(holding)
  const note = avgNote(coins)
  const chartCoin = mainCoin(holding, coins)
  return (
    <>
      <div className="d-flex align-items-start justify-content-between">
        <div>
          <h1 className="fs28 demi m-0">{t('Earn')}</h1>
          <p className="grey fs16 mt-2 mb-0">{t('Interest on your idle cash.')}</p>
        </div>
        <div className="d-flex">
          {rows.length > 0 && <button type="button" className="demi px-4 py-2 me-2" onClick={() => takeOut(mostLent() || chartCoin?.ticker)}>{t('Take out')}</button>}
          <button type="button" className="feature demi px-4 py-2" onClick={() => addMoney(chartCoin?.ticker)}>{t('Add money')}</button>
        </div>
      </div>
      <Notices notices={notices} />

      <section aria-label={interestTitle()} className="cash-card d-flex cash-wrap earn-hero p-4 mt-4">
        <div className="earn-hero-half">
          <Counter holding={holding} now={now} found={!notices.some(n => n.key === 'found')} />
          <LentFigures holding={holding} />
        </div>
        <div className="earn-hero-half">
          {chartCoin
            ? <RateCard coin={chartCoin} />
            : lending.ratesPending && <RatesLoading className="earn-rates-loading" />}
        </div>
      </section>

      {rows.length > 0 && (
        <section aria-label={t('Earning now')} className="mt-5">
          <table className="asset-table w-100">
            <thead>
              <tr className="asset-table-header">
                <th className="asset-th-asset section-label earn-th-name">{t('Earning now')}</th>
                <th className="asset-th-num section-label">{t('Rate now')}</th>
                <th className="asset-th-num section-label">{t('30-day average')}</th>
                <th className="asset-th-num section-label">{t('Interest so far')}</th>
                <th className="asset-th-num section-label">{t('Amount')}</th>
                <th className="asset-th-num earn-th-actions" aria-label={t('Actions')} />
              </tr>
            </thead>
            <tbody>
              {rows.map(r => (
                <tr key={r.key} className="asset-row">
                  <td className="asset-row-asset">
                    <div className="d-flex align-items-center">
                      <CoinLogo ticker={r.ticker} className="icon-32" />
                      <div className="ms-2">
                        <div className="demi">{r.name}</div>
                        {r.since && <div className="grey fs12">{r.since}</div>}
                      </div>
                    </div>
                  </td>
                  <td className="asset-row-num mono">{r.ratesPending ? <Spinner size={10} quiet /> : r.now}</td>
                  <td className="asset-row-num mono">{r.ratesPending ? <Spinner size={10} quiet /> : r.avg}</td>
                  <td className={`asset-row-num mono ${r.negative ? '' : 'accent-green'}`}>{r.interest}</td>
                  <td className="asset-row-num">
                    <div className="mono">{r.usd}</div>
                    {r.coins && <div className="grey fs12">{r.coins}</div>}
                  </td>
                  <td className="asset-row-num">
                    <button type="button" className="demi fs13 px-3 py-1 me-2" onClick={() => takeOut(r.ticker)}>{t('Take out')}</button>
                    <button type="button" className="demi fs13 px-3 py-1" onClick={() => addMoney(r.ticker)}>{t('Add')}</button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {note && <p className="grey fs13 mt-3 mx-2 mb-0">{note}</p>}
        </section>
      )}

      {idle && (
        <div className="cash-idle earn-idle d-flex align-items-center justify-content-between fs16 p-3 mt-4">
          <span><span className="demi">{idle.lead}</span> <span className="grey">{idle.line}</span></span>
          <button type="button" className="feature demi fs14 px-3 py-2 ms-3" onClick={() => addMoney(chartCoin?.ticker)}>{t('Put it to work')}</button>
        </div>
      )}

      <Section title={t('Good to know')}>
        <More title={t('How it works')}><HowItWorks /></More>
        <More title={t('What can go wrong')}><Risks /></More>
        <More title={t('Who runs it, and what it costs')}><WhoRunsIt className="m-0" /></More>
      </Section>
    </>
  )
}

// Counter shows the interest so far, running between readings as an
// estimate while it may, and says how far it can be trusted. Whether it may
// run is judged by the page's clock (now); the running digits are only an
// animation, which reduced motion turns off.
function Counter ({ holding, now, found }: { holding: CashHolding, now: number, found: boolean }) {
  const [frame, setFrame] = useState<number | null>(null)
  const counter = interestCounter(holding, now)
  const runs = counter.parts !== null
  useEffect(() => {
    if (!runs || window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return
    const id = setInterval(() => setFrame(Date.now()), 1000)
    return () => {
      clearInterval(id)
      setFrame(null)
    }
  }, [runs])
  const value = counterValue(counter, frame === null ? now : Math.max(frame, now))
  const digits = value === null ? null : counterDigits(value)
  const note = counterNote(counter)
  const before = found ? foundLine(holding) : ''
  const making = makingLine(holding, now)
  return (
    <>
      <div className="section-label fs11 grey demi">{interestTitle()}</div>
      {digits
        ? (
          <div className={`cash-numeral mono fs50 demi mt-1 ${digits.negative ? '' : 'accent-green'}`} aria-live="off">
            {digits.cents}{runs && digits.tail && <span className="earn-tail grey">{digits.tail}</span>}
          </div>
          )
        : <div className="cash-numeral mono fs50 demi grey mt-1">{counter.busy ? <Spinner size={20} quiet /> : '—'}</div>}
      {note && <div className="grey fs13 mt-1">{note}</div>}
      {before && <div className="grey fs13 mt-1">{before}</div>}
      {making && (
        <div className="mt-2">
          <div className="fs16 demi">{making.line}</div>
          <div className="grey fs13">{making.note}</div>
        </div>
      )}
    </>
  )
}

function LentFigures ({ holding }: { holding: CashHolding }) {
  const lent = lentFigure(holding)
  const since = earningSince(holding)
  if (!lent.shown && !since) return null
  return (
    <div className="d-flex cash-wrap earn-figures border-top pt-3 mt-4">
      {lent.shown && (
        <div className="me-4">
          <div className="grey">{lent.label}</div>
          {/* The spinner sits in the figure's line box, so nothing moves when the figure arrives. */}
          <div className="mono fs26 demi">{lent.busy ? <Spinner size={20} quiet /> : lent.amount}</div>
          {lent.note && <div className={`${lent.busy ? 'grey' : 'warncolor'} fs13`}>{lent.note}</div>}
        </div>
      )}
      {since && (
        <div>
          <div className="grey">{t('Earning since')}</div>
          <div className="fs18 demi earn-since">{since}</div>
        </div>
      )}
    </div>
  )
}

/*
 * Parts
 */

function Section ({ title, id, children }: { title: string, id?: string, children: ReactNode }) {
  return (
    <section aria-label={title} id={id} className="mt-5">
      <h2 className="section-label fs11 grey demi border-bottom pb-2 mb-3">{title}</h2>
      {children}
    </section>
  )
}

function More ({ title, children }: { title: string, children: ReactNode }) {
  return (
    <details className="earn-more border-bottom">
      <summary className="d-flex align-items-center justify-content-between fs16 demi px-2">{title}<span className="ico-arrowright grey fs12" aria-hidden="true" /></summary>
      <div className="px-2 pb-3">{children}</div>
    </details>
  )
}

function Notices ({ notices }: { notices: EarnNotice[] }) {
  if (notices.length === 0) return null
  return (
    <div className="d-flex flex-column mt-4">
      {notices.map(n => (
        <div key={n.key} role={n.kind === 'warn' ? 'alert' : 'status'} className="earn-notice d-flex p-3 mb-2">
          <span className={`earn-notice-icon fs18 me-3 ${n.kind === 'warn' ? 'warncolor' : n.kind === 'ok' || n.kind === 'busy' ? 'accent-green' : 'grey'}`}>
            {n.kind === 'warn'
              ? <WarnGlyph className="d-block" />
              : n.kind === 'busy'
                ? <Spinner quiet className="d-block" />
                : <span className={n.kind === 'ok' ? 'ico-check' : 'ico-info'} aria-hidden="true" />}
          </span>
          <div>
            <div className="fs16 demi">{n.title}</div>
            {n.text && <p className="grey mt-1 mb-0">{n.text}</p>}
            {n.actions && n.actions.length > 0 && (
              <div className="d-flex mt-2">
                {n.actions.map((a, i) => (
                  <button key={a.kind} type="button" className={`demi fs13 px-3 py-1 ${i > 0 ? 'ms-2' : ''}`} onClick={() => noticeAction(a)}>{a.label}</button>
                ))}
              </div>
            )}
          </div>
        </div>
      ))}
    </div>
  )
}

// RatesLoading says the public rates are loading: one status, its spinner
// hidden from assistive technology so that it is read once.
function RatesLoading ({ className }: { className?: string }) {
  return (
    <div role="status" className={`d-flex align-items-center justify-content-center grey ${className ?? ''}`}>
      <Spinner size={20} quiet className="me-2" />
      {t("Loading today's rates...")}
    </div>
  )
}

// RateCard is a coin's rate now, its 30-day average and its monthly rates.
function RateCard ({ coin }: { coin: EarnCoin }) {
  return (
    <>
      <div className="d-flex align-items-end justify-content-between cash-wrap mb-3">
        <div>
          <div className="grey">{tvar('{{ coin }} is paying', { coin: coin.name })}</div>
          <div className="d-flex align-items-baseline">
            <span className="mono fs42 demi me-2">{coin.now || '—'}</span>
            {coin.now && <span className="fs16 demi">{t('a year')}</span>}
          </div>
        </div>
        {coin.avg && (
          <div className="text-right grey">
            {t('30-day average')}
            <div className="mono fs18 demi earn-strong">{coin.avg}</div>
          </div>
        )}
      </div>
      {coin.months.length > 0 && <RateChart months={coin.months} />}
      {coin.months.length > 0 && <p className="grey fs13 mt-3 mb-0">{rateChartNote(coin)}</p>}
    </>
  )
}

// RateChart draws the monthly rates as bars, with the lowest, the highest
// and the latest labeled, and each month's figures on hover or focus.
function RateChart ({ months }: { months: MonthBar[] }) {
  const { top, grid } = chartScale(months)
  const marked = new Set<number>()
  const known = months.map((m, i) => ({ i, r: m.rate })).filter(x => x.r !== null) as { i: number, r: number }[]
  if (known.length > 0) {
    marked.add(known.reduce((a, b) => (b.r < a.r ? b : a)).i)
    marked.add(known.reduce((a, b) => (b.r > a.r ? b : a)).i)
    marked.add(known[known.length - 1].i)
  }
  return (
    <div className="earn-chart">
      <div className="earn-plot position-relative">
        {grid.map(v => (
          <div key={v} className="earn-grid" style={{ bottom: `${v / top * 100}%` }}>
            <span className="fs11 grey">{Number((v * 100).toFixed(1))}%</span>
          </div>
        ))}
        <div className="earn-bars d-flex">
          {months.map((m, i) => (
            <button key={m.key} type="button" className="earn-bar d-flex align-items-end justify-content-center h-100 p-0" aria-label={[m.title, m.made, m.note].filter(Boolean).join('. ')}>
              <span className="earn-fill d-block w-100" style={{ height: `${Math.max(0, m.rate ?? 0) / top * 100}%` }} />
              {marked.has(i) && m.rateText && (
                <span className="earn-mark text-center fs11 demi" style={{ bottom: `calc(${Math.max(0, m.rate ?? 0) / top * 100}% + 4px)` }}>{m.rateText}</span>
              )}
              <span className="earn-tip text-left fs12">
                <b>{m.title}</b>
                {m.made && <><br />{m.made}</>}
                {m.note && <><br /><span className="grey">{m.note}</span></>}
              </span>
            </button>
          ))}
        </div>
      </div>
      <div className="earn-axis d-flex fs11 grey mt-1">
        {months.map(m => <span key={m.key} className="text-center">{m.label}</span>)}
      </div>
    </div>
  )
}

function HowItWorks () {
  return (
    <ol className="earn-how d-flex cash-wrap m-0 p-0">
      {howItWorks().map((p, i) => (
        <li key={p.title} className="earn-how-item d-flex">
          <span className="mono fs26 demi accent-green me-3" aria-hidden="true">{i + 1}</span>
          <span>
            <span className="d-block fs16 demi">{p.title}</span>
            <span className="d-block grey mt-1">{p.text}</span>
          </span>
        </li>
      ))}
    </ol>
  )
}

function Risks () {
  return (
    <div className="d-flex cash-wrap earn-risks">
      {risks().map(p => (
        <div key={p.title} className="earn-risk">
          <span className="d-block fs16 demi">{p.title}</span>
          <span className="d-block grey mt-1">{p.text}</span>
        </div>
      ))}
    </div>
  )
}

function WhoRunsIt ({ className }: { className: string }) {
  return (
    <p className={`grey fs13 ${className}`}>
      {whoRunsIt()}{' '}
      <a href={RHEA_TERMS_URL} className="accent-text" target="_blank" rel="noopener noreferrer">{t("RHEA Finance's terms")}</a>
      {' · '}
      <a href={RHEA_PRIVACY_URL} className="accent-text" target="_blank" rel="noopener noreferrer">{t('Privacy policy')}</a>
    </p>
  )
}
