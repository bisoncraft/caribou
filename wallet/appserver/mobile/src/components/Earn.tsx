import { ReactNode, useEffect, useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import { CashHolding, cashUsd } from '@caribou/shared/cash'
import {
  EarnCoin, EarnNotice, MonthBar, NoticeAction, RHEA_PRIVACY_URL, RHEA_TERMS_URL, avgNote, chartScale, earnedSoFar, counterDigits, counterNote, counterValue, earnCoins,
  earnHeld, earnMarketRows, earningSince, foundLine, heldIdle, heldNotices, howItWorks, interestCounter, interestTitle, lentFigure, mainCoin,
  makingLine, noProjection, offerRows, rateChartNote, risks, startHero, startLine, startNotices, startProjection, useEarnScreen, whoRunsIt
} from '@caribou/shared/earnPage'
import CoinLogo from '@caribou/shared/components/CoinLogo'
import WarnGlyph from '@caribou/shared/components/WarnGlyph'
import { lending } from '@caribou/shared/lending'
import { useNav } from '../nav'
import { mostLent } from '@caribou/shared/takeOut'
import { openTransfer } from '@caribou/shared/transfer'
import { ChipRow, ExternalLink, Icon, NavHeader, Spinner } from './ui'
import StopSheet from './StopSheet'

// Earn is the lending screen, opened from the Portfolio tab's Earn card or
// from Cash: the screen before money is first lent, or the screen with money
// lent. Its text, figures and states are the desktop page's (earnPage.ts);
// this file adds the phone's layout only. Its buttons open what the
// desktop's open: adding money for a coin, taking out a coin (all of it,
// for "Take out what you can"), and a notice's coin and whether to lend it
// or send it on.
export default function Earn () {
  const nav = useNav()
  const { holding, now } = useEarnScreen()
  // stop is the operation whose confirmation to stop checking is open.
  const [stop, setStop] = useState('')
  const open: Open = {
    addMoney: ticker => nav.push({ kind: 'addMoney', ticker }),
    takeOut: (ticker, all) => nav.push({ kind: 'takeOut', ticker, all }),
    notice: a => {
      if (a.kind === 'takeout') nav.push({ kind: 'takeOut', ticker: a.ticker, all: a.all })
      else if (a.kind === 'details') nav.push({ kind: 'opDetail', opID: a.opID ?? '' })
      else if (a.kind === 'stop') {
        // A transfer whose execute call got no answer is settled first: the
        // lending series shows it, whichever is asked for (one open
        // confirmation).
        if (openTransfer()) nav.push({ kind: 'addMoney' })
        else setStop(a.opID ?? '')
      } else nav.push({ kind: 'unlent', tokenID: a.tokenID, mode: a.kind })
    }
  }
  return (
    <div className='frame'>
      <NavHeader title={t('Earn')} onBack={nav.back} />
      <div className='scroll'>
        <div className='body'>
          {earnHeld(holding)
            ? <EarnHeld holding={holding} now={now} open={open} />
            : <EarnStart holding={holding} open={open} />}
        </div>
      </div>
      {stop && <StopSheet key={stop} opID={stop} onClose={() => setStop('')} />}
    </div>
  )
}

// Open opens the lending series: adding money for a market coin, taking
// out a market coin (all asks for the most the pool lets out), and a
// notice's button.
interface Open {
  addMoney: (ticker?: string) => void
  takeOut: (ticker?: string, all?: boolean) => void
  notice: (a: NoticeAction) => void
}

/*
 * The screen before the first time
 */

function EarnStart ({ holding, open }: { holding: CashHolding, open: Open }) {
  const coins = earnCoins()
  const notices = startNotices()
  const offers = offerRows(holding, coins)
  const note = avgNote(coins)
  const earned = earnedSoFar()
  // Until the public rates load, the hero panel says so, and a space holds
  // the rate panel's and the offers' place so that the sections below don't
  // move when they arrive.
  const pending = lending.ratesPending
  return (
    <>
      <section className='earn-intro' aria-label={t('Earn interest on your idle cash')}>
        <h1 className='earn-title'>{t('Earn interest on your idle cash')}</h1>
        {earned && <p className='fs15 demi pos mt8'>{earned}</p>}
        <p className='fs15 grey mt8'>{t("Lend out money you aren't using. The people who borrow it pay you for it.")}</p>
      </section>
      <Notices notices={notices} open={open} />
      {pending
        ? (
          <>
            <section className='cash-panel mt16 earn-hero-loading' aria-label={t('What it could make')}>
              <RatesLoading />
            </section>
            <div className='earn-offers-space mt16' aria-hidden='true' />
          </>
          )
        : <StartHero holding={holding} coins={coins} open={open} />}

      {!pending && offers.length > 0 && (
        <section aria-label={t('Where you can earn')}>
          <h2 className='lbl sec'>{t('Where you can earn')}</h2>
          <div className='fs15 demi earn-group'>{t('Cash')}</div>
          <div className='list'>
            {offers.map(r => (
              <div key={r.ticker} className='earn-offer'>
                <div className='row'>
                  <CoinLogo ticker={r.ticker} alt='' className='coin' />
                  <div className='grow'>
                    <div className='t1'>{r.name}</div>
                    <div className={`t2 ${r.closed ? 'warncolor' : ''}`}>{r.closed ? t('Not taking new money right now') : t('Lent to borrowers')}</div>
                  </div>
                  <button type='button' className='btn secondary inline' disabled={r.closed} onClick={() => open.addMoney(r.ticker)}>{t('Start')}</button>
                </div>
                <dl className='earn-cells'>
                  <Cell label={t('Rate now')} value={r.now} pos />
                  <Cell label={t('30-day average')} value={r.avg} />
                  <Cell label={t('You have idle')} value={r.idle} />
                  <Cell label={t('Could make')} value={r.couldMake} />
                </dl>
              </div>
            ))}
          </div>
          <p className='fs13 grey cash-note'>{t('You can lend the USDC and USDT you hold, on any network. Caribou swaps them for the one you pick on the way in.')}</p>
          {note && <p className='fs13 grey cash-note'>{note}</p>}
        </section>
      )}

      <section aria-label={t('How it works')}>
        <h2 className='lbl sec'>{t('How it works')}</h2>
        <HowItWorks />
      </section>
      <section aria-label={t('What can go wrong')} id='earn-risks'>
        <h2 className='lbl sec'>{t('What can go wrong')}</h2>
        <Risks />
      </section>
      <WhoRunsIt className='earn-who' />
    </>
  )
}

// StartHero says what idle cash could make, for an amount on a slider, lent
// as the coin picked below it, and shows that coin's rates.
function StartHero ({ holding, coins, open }: { holding: CashHolding, coins: EarnCoin[], open: Open }) {
  const hero = startHero(holding)
  const [amount, setAmount] = useState<number | null>(null)
  const [ticker, setTicker] = useState<string | null>(null)
  const coin = coins.find(c => c.ticker === ticker) ?? coins[0] ?? null
  const usd = Math.min(hero.max, Math.max(hero.min, amount ?? hero.amount))
  const projection = coin ? startProjection(usd, coin.ticker) : null
  const slider = hero.max > hero.min
  return (
    <>
      <section className='cash-panel mt16' aria-label={t('What it could make')}>
        <div className='lbl'>{hero.idle !== null ? t('Your idle cash could make') : t('Lending could make')}</div>
        {coin && projection
          ? (
            <>
              <div className='cash-month earn-month'>
                <span className='mono pos'>{projection.month}</span>
                <span className='fs17 demi'>{t('a month')}</span>
              </div>
              <p className='fs14 grey'>{startLine(projection, coin.name)}</p>
            </>
            )
          : <p className='fs15 grey mt8'>{noProjection()}</p>}
        {slider && (
          <div className='mt20'>
            <label htmlFor='earn-amount' className='earn-slider-label fs14 grey'>
              <span>{t('If you lend')}</span>
              <span className='mono demi earn-strong'>{cashUsd(usd)}</span>
            </label>
            <input id='earn-amount' type='range' className='earn-slider' min={hero.min} max={hero.max} step={0.01} value={usd}
              onChange={e => setAmount(Number(e.target.value))} />
            <div className='earn-slider-label fs12 grey'>
              <span>{cashUsd(hero.min)}</span>
              <span>{hero.idle !== null ? t('all your idle cash') : cashUsd(hero.max)}</span>
            </div>
          </div>
        )}
        <button type='button' className='btn mt20' disabled={coin?.closed ?? false} onClick={() => open.addMoney(coin?.ticker)}>{t('Start earning')}</button>
        <button type='button' className='btn quiet' onClick={() => document.getElementById('earn-risks')?.scrollIntoView({ behavior: 'smooth' })}>
          {t("What's the catch?")}
        </button>
      </section>
      {coin && (
        <div className='cash-panel mt16'>
          {coins.length > 1 && (
            <ChipRow className='pills earn-pills' role='group' aria-label={t('Coin')}>
              {coins.map(c => (
                <button key={c.ticker} type='button' aria-pressed={c === coin} className={c === coin ? 'fp on' : 'fp'} onClick={() => setTicker(c.ticker)}>
                  {c.name}
                </button>
              ))}
            </ChipRow>
          )}
          <RateCard coin={coin} />
        </div>
      )}
    </>
  )
}

/*
 * The screen with money lent
 */

function EarnHeld ({ holding, now, open }: { holding: CashHolding, now: number, open: Open }) {
  const coins = earnCoins()
  const notices = heldNotices(holding, now)
  const rows = earnMarketRows(holding, coins)
  const idle = heldIdle(holding)
  const note = avgNote(coins)
  const chartCoin = mainCoin(holding, coins)
  return (
    <>
      <section className='hero' aria-label={interestTitle()}>
        <Counter holding={holding} now={now} found={!notices.some(n => n.key === 'found')} />
      </section>
      <div className='btn-row'>
        <button type='button' className='btn' onClick={() => open.addMoney(chartCoin?.ticker)}>{t('Add money')}</button>
        {rows.length > 0 && <button type='button' className='btn secondary' onClick={() => open.takeOut(mostLent() || chartCoin?.ticker)}>{t('Take out')}</button>}
      </div>
      <Notices notices={notices} open={open} />
      <LentFigures holding={holding} />

      {idle && (
        <div className='cash-panel mt16'>
          <div className='fs16 demi'>{idle.lead}</div>
          <p className='fs14 grey mt4'>{idle.line}</p>
          <button type='button' className='btn secondary mt12' onClick={() => open.addMoney(chartCoin?.ticker)}>{t('Put it to work')}</button>
        </div>
      )}

      {rows.length > 0 && (
        <section aria-label={t('Earning now')}>
          <h2 className='lbl sec'>{t('Earning now')}</h2>
          <div className='list'>
            {rows.map(r => (
              <div key={r.key} className='earn-offer'>
                <div className='row'>
                  <CoinLogo ticker={r.ticker} alt='' className='coin' />
                  <div className='grow'>
                    <div className='t1'>{r.name}</div>
                    {r.since && <div className='t2'>{r.since}</div>}
                  </div>
                  <div className='num'>
                    <div className='t1 mono'>{r.usd}</div>
                    {r.coins && <div className='t2 mono'>{r.coins}</div>}
                  </div>
                </div>
                <dl className='earn-cells three'>
                  <Cell label={t('Rate now')} value={r.now} loading={r.ratesPending} />
                  <Cell label={t('30-day average')} value={r.avg} loading={r.ratesPending} />
                  <Cell label={t('Interest so far')} value={r.interest} pos={!r.negative} />
                </dl>
                <div className='btn-row earn-row-acts'>
                  <button type='button' className='btn secondary inline' onClick={() => open.takeOut(r.ticker)}>{t('Take out')}</button>
                  <button type='button' className='btn secondary inline' onClick={() => open.addMoney(r.ticker)}>{t('Add')}</button>
                </div>
              </div>
            ))}
          </div>
          {note && <p className='fs13 grey cash-note'>{note}</p>}
        </section>
      )}

      {(chartCoin || lending.ratesPending) && (
        <section aria-label={t('The rate this year')}>
          <h2 className='lbl sec'>{t('The rate this year')}</h2>
          <div className='cash-panel'>
            {chartCoin ? <RateCard coin={chartCoin} /> : <RatesLoading className='earn-rates-loading' />}
          </div>
        </section>
      )}

      <section aria-label={t('Good to know')}>
        <h2 className='lbl sec'>{t('Good to know')}</h2>
        <div className='list'>
          <More title={t('How it works')}><HowItWorks /></More>
          <More title={t('What can go wrong')}><Risks /></More>
          <More title={t('Who runs it, and what it costs')}><WhoRunsIt className='' /></More>
        </div>
      </section>
    </>
  )
}

// Counter shows the interest so far, running between readings as an
// estimate while it may, and says how far it can be trusted. Whether it may
// run is judged by the screen's clock (now); the running digits are only an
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
      <span className='lbl'>{interestTitle()}</span>
      {digits
        ? (
          <div className={`earn-counter mono ${digits.negative ? '' : 'pos'}`} aria-live='off' style={{ fontSize: counterSize(digits.cents, runs ? digits.tail : '') }}>
            {digits.cents}{runs && digits.tail && <span className='earn-tail grey'>{digits.tail}</span>}
          </div>
          )
        : <div className='earn-counter mono grey'>{counter.busy ? <Spinner large /> : '—'}</div>}
      {note && <div className='hero-sub earn-balance'>{note}</div>}
      {before && <div className='hero-sub earn-balance'>{before}</div>}
      {making && (
        <div className='mt12 earn-balance'>
          <div className='fs15 demi'>{making.line}</div>
          <div className='fs13 grey'>{making.note}</div>
        </div>
      )}
    </>
  )
}

// counterSize is the counter's font size: 48 px, or smaller when the
// figure wouldn't fit across the screen on one line. The mono face's glyphs
// are half an em wide, less the counter's letter spacing of 0.02 em; the
// running digits are half the size. The room is the screen less the body's
// gutters and the hero's 20 px sides.
export function counterSize (cents: string, tail: string): string {
  const ems = cents.length * 0.48 + tail.length * 0.24
  return `min(48px, calc((100vw - var(--gutter) * 2 - 40px) / ${ems.toFixed(2)}))`
}

// LentFigures is the money in Earn with its interest, and since when.
function LentFigures ({ holding }: { holding: CashHolding }) {
  const lent = lentFigure(holding)
  const since = earningSince(holding)
  if (!lent.shown && !since) return null
  return (
    <div className='earn-figures mt16'>
      {lent.shown && (
        <div>
          <div className='fs13 grey'>{lent.label}</div>
          {/* The spinner sits in the figure's line box, so nothing moves when the figure arrives. */}
          <div className='mono earn-figure'>{lent.busy ? <Spinner /> : lent.amount}</div>
          {lent.note && <div className={`${lent.busy ? 'grey' : 'warncolor'} fs13`}>{lent.note}</div>}
        </div>
      )}
      {since && (
        <div>
          <div className='fs13 grey'>{t('Earning since')}</div>
          <div className='fs15 demi'>{since}</div>
        </div>
      )}
    </div>
  )
}

/*
 * Parts
 */

// Cell is one labeled figure of a coin row; loading shows it loading in
// place of the figure.
function Cell ({ label, value, pos, loading }: { label: string, value: string, pos?: boolean, loading?: boolean }) {
  return (
    <div>
      <dt className='fs12 grey'>{label}</dt>
      <dd className={`mono fs14 demi ${pos ? 'pos' : ''}`}>{loading ? <Spinner small /> : value}</dd>
    </div>
  )
}

// RatesLoading says the public rates are loading: one status, its spinner
// hidden from assistive technology so that it is read once.
function RatesLoading ({ className }: { className?: string }) {
  return (
    <div role='status' className={`earn-rates-status fs14 grey ${className ?? ''}`}>
      <Spinner />
      {t("Loading today's rates...")}
    </div>
  )
}

// Notices lists the screen's notices, each with its buttons stacked full
// width, the first one the main action.
function Notices ({ notices, open }: { notices: EarnNotice[], open: Open }) {
  if (notices.length === 0) return null
  return (
    <div className='earn-notices mt16'>
      {notices.map(n => (
        <div key={n.key} role={n.kind === 'warn' ? 'alert' : 'status'} className='earn-notice'>
          <div className='earn-notice-head'>
            <span className={`earn-notice-icon ${n.kind === 'warn' ? 'warncolor' : n.kind === 'ok' ? 'pos' : 'grey'}`}>
              {n.kind === 'warn'
                ? <WarnGlyph />
                : n.kind === 'busy'
                  ? <Spinner className='earn-notice-spin' />
                  : <Icon name={n.kind === 'ok' ? 'check' : 'info'} />}
            </span>
            <div className='grow'>
              <div className='fs15 demi'>{n.title}</div>
              {n.text && <p className='fs14 grey mt4'>{n.text}</p>}
            </div>
          </div>
          {n.actions && n.actions.length > 0 && (
            <div className='earn-notice-acts'>
              {n.actions.map((a: NoticeAction) => (
                <button key={a.kind} type='button' className='btn secondary earn-act' onClick={() => open.notice(a)}>{a.label}</button>
              ))}
            </div>
          )}
        </div>
      ))}
    </div>
  )
}

// More is a section of text that opens in place.
function More ({ title, children }: { title: string, children: ReactNode }) {
  return (
    <details className='earn-more'>
      <summary>{title}<Icon name='chevron-left' className='chev' /></summary>
      <div className='earn-more-body'>{children}</div>
    </details>
  )
}

// RateCard is a coin's rate now, its 30-day average and its monthly rates.
function RateCard ({ coin }: { coin: EarnCoin }) {
  return (
    <>
      <div className='earn-rates'>
        <div>
          <div className='fs14 grey'>{tvar('{{ coin }} is paying', { coin: coin.name })}</div>
          <div className='earn-rate-now'>
            <span className='mono'>{coin.now || '—'}</span>
            {coin.now && <span className='fs15 demi'>{t('a year')}</span>}
          </div>
        </div>
        {coin.avg && (
          <div className='earn-rate-avg fs13 grey'>
            {t('30-day average')}
            <div className='mono fs17 demi earn-strong'>{coin.avg}</div>
          </div>
        )}
      </div>
      {coin.months.length > 0 && <RateChart months={coin.months} />}
      {coin.months.length > 0 && <p className='fs13 grey mt12'>{rateChartNote(coin)}</p>}
    </>
  )
}

// RateChart draws the monthly rates as bars, with the lowest, the highest
// and the latest labeled. A tap on a bar shows its month's figures below.
function RateChart ({ months }: { months: MonthBar[] }) {
  const [picked, setPicked] = useState<number | null>(null)
  const { top, grid } = chartScale(months)
  const marked = new Set<number>()
  const known = months.map((m, i) => ({ i, r: m.rate })).filter(x => x.r !== null) as { i: number, r: number }[]
  if (known.length > 0) {
    marked.add(known.reduce((a, b) => (b.r < a.r ? b : a)).i)
    marked.add(known.reduce((a, b) => (b.r > a.r ? b : a)).i)
    marked.add(known[known.length - 1].i)
  }
  const tip = picked === null ? null : months[picked] ?? null
  return (
    <div className='earn-chart'>
      <div className='earn-plot'>
        {grid.map(v => (
          <div key={v} className='earn-grid' style={{ bottom: `${v / top * 100}%` }}>
            <span>{Number((v * 100).toFixed(1))}%</span>
          </div>
        ))}
        <div className='earn-bars'>
          {months.map((m, i) => (
            <button key={m.key} type='button' className={`earn-bar ${picked === i ? 'on' : ''}`} aria-pressed={picked === i}
              aria-label={[m.title, m.made, m.note].filter(Boolean).join('. ')} onClick={() => setPicked(picked === i ? null : i)}>
              <span className='earn-fill' style={{ height: `${Math.max(0, m.rate ?? 0) / top * 100}%` }} />
              {marked.has(i) && m.rateText && (
                <span className='earn-mark' style={{ bottom: `calc(${Math.max(0, m.rate ?? 0) / top * 100}% + 4px)` }}>{m.rateText}</span>
              )}
            </button>
          ))}
        </div>
      </div>
      <div className='earn-axis'>
        {months.map(m => <span key={m.key}>{m.label}</span>)}
      </div>
      {tip && (
        <p className='fs13 mt8'>
          <b>{tip.title}</b>
          {tip.made && <> · {tip.made}</>}
          {tip.note && <span className='grey'> · {tip.note}</span>}
        </p>
      )}
    </div>
  )
}

function HowItWorks () {
  return (
    <ol className='earn-how'>
      {howItWorks().map((p, i) => (
        <li key={p.title}>
          <span className='mono pos earn-how-n' aria-hidden='true'>{i + 1}</span>
          <span>
            <span className='block fs15 demi'>{p.title}</span>
            <span className='block fs14 grey mt4'>{p.text}</span>
          </span>
        </li>
      ))}
    </ol>
  )
}

function Risks () {
  return (
    <div className='earn-risks'>
      {risks().map(p => (
        <div key={p.title}>
          <span className='block fs15 demi'>{p.title}</span>
          <span className='block fs14 grey mt4'>{p.text}</span>
        </div>
      ))}
    </div>
  )
}

function WhoRunsIt ({ className }: { className: string }) {
  return (
    <p className={`fs13 grey ${className}`}>
      {whoRunsIt()}{' '}
      <ExternalLink href={RHEA_TERMS_URL} className='accent'>{t("RHEA Finance's terms")}</ExternalLink>
      {' · '}
      <ExternalLink href={RHEA_PRIVACY_URL} className='accent'>{t('Privacy policy')}</ExternalLink>
    </p>
  )
}
