import { useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import CoinLogo from '@caribou/shared/components/CoinLogo'
import GoldLeaf from '@caribou/shared/components/GoldLeaf'
import { IntentsSwap } from '@caribou/shared/intents'
import {
  GoldHolding, GoldViewMode, ObservationLine, WeightUnit, WeightUnitID, chipUnits, formatDollars, formatInt, formatShare, formatUsd,
  formatHeldNum, formatProgress, formatWeightColumn, unitName, unitPluralName, unitRemark, usdPerUnit, weightUnits
} from '@caribou/shared/gold'
import { AMOUNT_PATTERN, useGoldUnit } from '@caribou/shared/goldTrade'
import {
  CALC_PRESETS, ComparisonChip, GoldFeedRow, TickerRow, calcGrams, calcResult, calcUsd, emptyFeeNote, emptyIntro, goldPrices,
  noFeeNote, sellNote, unpricedNote, useComparison, useGoldFeed, useGoldScreen, useObservationPage
} from '@caribou/shared/goldView'
import { openBuyGold, openSellGold } from './GoldTrade'
import RetryLine from './RetryLine'

// Drawing sizes in CSS pixels: the comparison and the next goal.
const ART_W = 440
const ART_H = 280
const NEXT_W = 200
const NEXT_H = 124

export default function Gold () {
  const [unit, setUnit] = useGoldUnit()
  const screen = useGoldScreen()
  return (
    <div className="overflow-y-auto fill-abs">
      <div className="view-inner mx-auto w-100">
        {screen.hasGold
          ? <GoldHeld screen={screen} unit={unit} setUnit={setUnit} />
          : <GoldEmpty unit={unit} />}
      </div>
    </div>
  )
}

interface HeldProps {
  screen: ReturnType<typeof useGoldScreen>
  unit: WeightUnit
  setUnit: (id: WeightUnitID) => void
}

function GoldHeld ({ screen, unit, setUnit }: HeldProps) {
  const { holding, priced, rows, canSell, share, noFeeAsset } = screen
  const [moreOpen, setMoreOpen] = useState(false)
  const hero = formatHeldNum(holding.grams, unit, holding.stepGrams)

  return (
    <>
      <header className="d-flex align-items-end justify-content-between gold-wrap">
        <div className="gold-intro">
          <h1 className="fs28 demi m-0">{t('Gold')}</h1>
          <p className="grey mt-2 mb-0">{t('PAX Gold and Tether Gold. Each token stands for one troy ounce of gold that its issuer keeps in a vault.')}</p>
        </div>
        <div className="d-flex align-items-center">
          <button type="button" className="feature demi px-4 py-2" onClick={openBuyGold}>{t('Buy gold')}</button>
          <button type="button" className="demi px-4 py-2 ms-2" disabled={!canSell} onClick={openSellGold}
            title={canSell ? undefined : sellNote()}>
            {t('Sell gold')}
          </button>
        </div>
      </header>
      {!canSell && <p className="grey fs13 mt-2 mb-0 text-right">{sellNote()}</p>}

      {(!priced || noFeeAsset) && (
        <div className="mt-3">
          {!priced && <p className="warncolor fs14 m-0">{unpricedNote()}</p>}
          {noFeeAsset && <p className="warncolor fs14 m-0">{noFeeNote()}</p>}
        </div>
      )}

      <section aria-label={t('Gold held')} className="gold-card p-4 mt-4">
        <div className="d-flex gold-wrap gold-columns">
          <div className="gold-col-main">
            <div className="section-label fs11 grey demi">{t('You hold')}</div>
            <div className="d-flex align-items-baseline gold-wrap mt-1">
              <span className="gold-numeral mono fs50 demi metal">{hero.text}</span>
              <span className="fs24 demi">{unitName(unit, hero)}</span>
            </div>
            {priced && (
              <div className="mono fs16 mt-1">
                <span className="demi">{formatUsd(holding.usd, 'floor')}</span>
                {share !== null && <span className="grey"> · {tvar('{{ pct }} of portfolio', { pct: formatShare(share) })}</span>}
              </div>
            )}
            <div role="group" aria-label={t('Unit of weight')} className="d-flex gold-wrap mt-4">
              {chipUnits(unit.id).map(u => (
                <button key={u.id} type="button" aria-pressed={u.id === unit.id}
                  className={`filter-pill demi fs14 ${u.id === unit.id ? 'selected' : 'grey'}`}
                  onClick={() => setUnit(u.id)}>
                  {unitPluralName(u)}
                </button>
              ))}
              <button type="button" aria-expanded={moreOpen} className="filter-pill demi fs14 accent-text"
                onClick={() => setMoreOpen(!moreOpen)}>
                {moreOpen ? t('Fewer units') : t('More units')}
              </button>
            </div>
            <p className="gold-remark grey mt-3 mb-0">{unitRemark(unit)}</p>
          </div>
          <Comparison grams={holding.grams} unit={unit} priced={priced} />
        </div>
      </section>

      {moreOpen && <MoreUnits holding={holding} unit={unit} setUnit={id => { setUnit(id); setMoreOpen(false) }} />}

      <InTheHand grams={holding.grams} />
      <Holdings rows={rows} total={holding.grams} unit={unit} priced={priced} />
      <GoldActivity unit={unit} />
    </>
  )
}

function MoreUnits ({ holding, unit, setUnit }: { holding: GoldHolding, unit: WeightUnit, setUnit: (id: WeightUnitID) => void }) {
  return (
    <section aria-label={t('More units')} className="gold-card d-grid gold-more-grid p-2 mt-3">
      {weightUnits.filter(u => !u.primary).map(u => (
        <button key={u.id} type="button" aria-pressed={u.id === unit.id}
          className={`gold-more-unit text-left px-3 py-2 ${u.id === unit.id ? 'selected' : ''}`}
          onClick={() => setUnit(u.id)}>
          <span className="d-flex justify-content-between align-items-baseline">
            <span className="demi">{unitPluralName(u)}</span>
            <span className="mono metal ms-3">{formatHeldNum(holding.grams, u, holding.stepGrams).text}</span>
          </span>
          <span className="d-block fs12 grey">{unitRemark(u)}</span>
        </button>
      ))}
    </section>
  )
}

interface ComparisonProps {
  grams: number
  unit: WeightUnit
  priced: boolean
}

// Comparison is the primary comparison: the drawing, its headline and
// caption, the next goal, and the chips that change what is compared.
function Comparison ({ grams, unit, priced }: ComparisonProps) {
  const c = useComparison(grams, unit, priced)
  return (
    <>
      <div className="gold-col-art d-flex flex-column">
        <div className="section-label fs11 grey demi">{c.label}</div>
        <div className="d-flex align-items-baseline gold-wrap">
          {c.headline.before && <span className="fs18 demi">{c.headline.before}</span>}
          <span className="gold-numeral mono fs28 demi metal">{c.headline.num}</span>
          {c.headline.label && <span className="fs18 demi">{c.headline.label}</span>}
        </div>
        <div className="gold-art mt-2">
          <GoldLeaf scene={c.scene} width={ART_W} height={ART_H} />
        </div>
        {c.newLine && (
          <p className="fs14 demi mt-2 mb-0"><span className="gold-new demi fs11 px-2 me-2">{t('New')}</span>{c.newLine}</p>
        )}
        <p className="fs16 demi mt-2 mb-0">
          {c.newOnCaption && <span className="gold-new demi fs11 px-2 me-2">{t('New')}</span>}
          {c.caption}
        </p>
        <p className="fs12 grey mt-1 mb-0">{c.fine}</p>
      </div>

      <div className="gold-full border-top pt-3">
        {c.next && (
          <div className="d-flex align-items-center gold-wrap mb-3">
            <div className="gold-next-art">
              <GoldLeaf scene={c.next.scene} width={NEXT_W} height={NEXT_H} glint={false} />
            </div>
            <div className="gold-next-body">
              <div className="section-label fs11 grey demi">{t('Next')}</div>
              <div className="fs18 demi mt-1">
                {c.next.name}
                <span className="grey gold-normal"> · {tvar('{{ pct }} there', { pct: formatProgress(c.next.pct) })}</span>
              </div>
              <div role="img" aria-label={c.next.progressLabel} className="gold-progress mt-2">
                <div className="gold-progress-fill" style={{ width: `${c.next.pct}%` }} />
              </div>
              <div className="mono fs14 mt-2">
                <span className="demi metal">{c.next.toGo}</span>
                <span className="grey"> {c.next.toGoNote}</span>
              </div>
            </div>
          </div>
        )}
        <div className="d-flex align-items-center justify-content-between gold-wrap">
          <span className="fs13 grey">{c.tally}</span>
          <div role="group" aria-label={t('Compare the holding with')} className="gold-segmented d-inline-flex">
            {(['leaf', 'solid'] as GoldViewMode[]).map(m => (
              <button key={m} type="button" aria-pressed={c.mode === m}
                className={`demi fs13 ${c.mode === m ? 'selected' : 'grey'}`}
                onClick={() => c.setMode(m)}>
                {m === 'leaf' ? t('Gold leaf') : t('Solid gold')}
              </button>
            ))}
          </div>
        </div>
        <div className="d-flex align-items-center gold-wrap mt-2">
          {c.chips.map(chip => <MetalChip key={chip.key} chip={chip} onClick={() => c.pickChip(chip)} />)}
        </div>
      </div>
    </>
  )
}

// MetalChip has one state at a time: the pick (filled, aria-pressed), a rung
// reached (a check), or neither.
function MetalChip ({ chip, onClick }: { chip: ComparisonChip, onClick: () => void }) {
  const check = chip.reached && !chip.pressed
  return (
    <button type="button" aria-pressed={chip.pressed}
      className={`metal-chip filter-pill demi fs13 d-inline-flex align-items-center ${chip.pressed ? 'pressed' : check ? 'done' : 'grey'}`}
      onClick={onClick}>
      {check && (
        <svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor"
          strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round" className="me-1">
          <path d="M5 12.5l4.5 4.5L19 7.5" />
        </svg>
      )}
      {chip.label}
    </button>
  )
}

function InTheHand ({ grams }: { grams: number }) {
  const o = useObservationPage(grams)
  return (
    <section aria-label={t('In the hand')} className="mt-5">
      <div className="d-flex align-items-center justify-content-between gold-wrap">
        <h2 className="section-label fs11 grey demi m-0">{t('In the hand')}</h2>
        {o.pages > 1 && (
          <button type="button" className="demi fs14" onClick={o.turn}>
            {t('Show others')} <span className="grey gold-normal">{o.pageLabel}</span>
          </button>
        )}
      </div>
      <ObservationGrid lines={o.lines} />
    </section>
  )
}

function ObservationGrid ({ lines, className = 'mt-3' }: { lines: ObservationLine[], className?: string }) {
  return (
    <div className={`d-grid gold-obs-grid ${className}`}>
      {lines.map(l => (
        <div key={l.label} className="gold-obs pt-3">
          {l.num !== '' && <div className="gold-numeral mono fs28 demi metal">{l.num}</div>}
          <div className="fs16 demi">{l.label}</div>
          <div className="fs12 grey mt-1">{l.note}</div>
        </div>
      ))}
    </div>
  )
}

interface HoldingsProps {
  rows: TickerRow[]
  total: number
  unit: WeightUnit
  priced: boolean
}

function Holdings ({ rows, total, unit, priced }: HoldingsProps) {
  const weights = formatWeightColumn(rows, unit, 'floor')
  return (
    <section aria-label={t('Holdings')} className="mt-5">
      <table className="asset-table w-100">
        <thead>
          <tr className="asset-table-header gold-table-head">
            <th className="asset-th-asset gold-th-name">{t('Holdings')}</th>
            <th className="asset-th-num">{t('Weight')}</th>
            {priced && <th className="asset-th-num">{t('Value')}</th>}
            {priced && <th className="asset-th-num">{tvar('Price per {{ unit }}', { unit: unitName(unit, formatInt(1)) })}</th>}
            <th className="asset-th-num">{t('Of gold')}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => {
            const ta = app.tickerMap[r.ticker]
            const v = ta?.variants.find(v => v.token) ?? ta?.variants[0]
            const net = v?.token ? app.user?.assets[v.token.networkID]?.name : undefined
            return (
              <tr key={r.ticker} className="asset-row pointer hoverbg" onClick={() => app.loadPage(`asset/${r.ticker}`)}>
                <td className="asset-row-asset">
                  <div className="d-flex align-items-center">
                    <CoinLogo ticker={r.ticker} className="icon-32" />
                    <div className="asset-name-wrap ms-2">
                      <div className="asset-name">{ta?.name ?? r.ticker}</div>
                      <div className="grey fs12">{net ? `${r.ticker} · ${net}` : r.ticker}</div>
                    </div>
                  </div>
                </td>
                <td className="asset-row-num mono">{weights[i]}</td>
                {priced && <td className="asset-row-num mono">{formatUsd(r.usd, 'floor')}</td>}
                {priced && <td className="asset-row-num mono">{r.row.content ? formatUsd(usdPerUnit(r.usdRate, r.row.content, unit), 'nearest') : '—'}</td>}
                <td className="asset-row-num mono">{total > 0 ? formatShare(r.grams / total * 100) : '—'}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </section>
  )
}

// openFeedRow opens a gold activity row's detail.
function openFeedRow (r: GoldFeedRow): void {
  if (r.entry.tx) {
    app.setForm({ form: 'txdetail', data: { assetID: r.entry.tx.variant.assetID, tx: r.entry.tx.tx } })
    return
  }
  app.setForm({ form: 'swap', data: { depositAddress: (r.entry.swap as IntentsSwap).depositAddress } })
}

// GoldActivity lists the newest gold transactions and swaps.
function GoldActivity ({ unit }: { unit: WeightUnit }) {
  const { rows, failed, retry } = useGoldFeed(unit)
  if (rows.length === 0 && !failed) return null
  return (
    <section aria-label={t('Gold activity')} className="mt-5">
      <div className="d-flex align-items-center justify-content-between mb-2">
        <h2 className="section-label fs11 grey demi m-0">{t('Gold activity')}</h2>
        <button type="button" className="noborder accent-text fs14 p-0" onClick={() => app.loadPage('activity')}>{t('See all activity')}</button>
      </div>
      {failed && <RetryLine onRetry={retry} />}
      {rows.map(r => (
        <div key={r.key} className="activity-row d-flex align-items-center justify-content-between pointer mb-2" role="button" tabIndex={0}
          onClick={() => openFeedRow(r)} onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); openFeedRow(r) } }}>
          <div>
            <div className="fs14 demi">{r.title}</div>
            <div className="fs12 grey">{r.sub}</div>
          </div>
          <div className="text-right mono">
            <div className="fs14">{r.weight || '—'}</div>
            {r.amount?.usd && <div className="fs12 grey">{r.amount.usd}</div>}
          </div>
        </div>
      ))}
    </section>
  )
}

// GoldEmpty is the view with no gold: what the tokens are, today's price,
// one Buy gold button and the dollar calculator.
function GoldEmpty ({ unit }: { unit: WeightUnit }) {
  const prices = goldPrices()
  return (
    <>
      <h1 className="fs28 demi m-0">{t('Gold')}</h1>
      <section aria-label={t('Getting gold')} className="gold-card p-4 mt-4">
        <h2 className="fs24 demi m-0">{t('No gold yet')}</h2>
        <p className="grey gold-intro-wide mt-3 mb-0">{emptyIntro()}</p>
        {prices
          ? (
            <div className="fs16 mt-3">
              <span className="grey">{tvar('{{ token }}:', { token: prices.token })} </span>
              <span className="mono demi">{prices.perOunce}</span>
              <span className="grey"> {t('per troy ounce')} · </span>
              <span className="mono demi">{prices.perGram}</span>
              <span className="grey"> {t('per gram')}</span>
            </div>
            )
          : <p className="warncolor fs14 mt-3 mb-0">{unpricedNote()}</p>}
        <div className="mt-3">
          <button type="button" className="feature demi px-4 py-2" onClick={openBuyGold}>{t('Buy gold')}</button>
        </div>
        <p className="fs13 grey mt-3 mb-0">{emptyFeeNote()}</p>
      </section>
      {prices && <Calculator unit={unit} />}
    </>
  )
}

function Calculator ({ unit }: { unit: WeightUnit }) {
  const [usdText, setUsdText] = useState('100')
  const usd = calcUsd(usdText)
  const grams = calcGrams(usdText)
  return (
    <section aria-label={t('What an amount of gold would be')} className="gold-card p-4 mt-4">
      <div className="d-flex align-items-center gold-wrap">
        <label htmlFor="gold-calc-usd" className="fs16 demi">{t('What would')}</label>
        <span className="gold-usd-field d-flex align-items-center px-3">
          <span className="grey mono fs18 me-1">$</span>
          <input id="gold-calc-usd" type="text" inputMode="decimal" className="gold-usd-input mono fs18 p-0"
            value={usdText} onChange={e => { if (AMOUNT_PATTERN.test(e.target.value)) setUsdText(e.target.value) }} />
        </span>
        <span className="fs16 demi me-2">{t('of gold be?')}</span>
        {CALC_PRESETS.map(p => (
            <button key={p} type="button" aria-pressed={usd === p}
              className={`filter-pill demi fs14 ${usd === p ? 'selected' : 'grey'}`}
              onClick={() => setUsdText(String(p))}>
              {formatDollars(p)}
            </button>
        ))}
      </div>
      {grams > 0 && <CalcResult grams={grams} unit={unit} />}
    </section>
  )
}

function CalcResult ({ grams, unit }: { grams: number, unit: WeightUnit }) {
  const r = calcResult(grams, unit)
  return (
    <>
      <div className="d-flex align-items-end gold-wrap gold-columns mt-4">
        <div className="gold-col-main">
          <div className="d-flex align-items-baseline gold-wrap">
            <span className="gold-numeral mono fs50 demi metal">{r.num}</span>
            <span className="fs24 demi">{r.unitLabel}</span>
          </div>
          <div className="mono fs16 grey">{r.alt}</div>
          <div className="section-label fs11 grey demi mt-4">{r.label}</div>
          <div>
            {r.headline.before && <span className="fs18 demi me-2">{r.headline.before}</span>}
            <span className="gold-numeral mono fs28 demi metal">{r.headline.num}</span>
            {r.headline.label && <span className="fs18 demi ms-2">{r.headline.label}</span>}
          </div>
          <p className="fs16 demi mt-1 mb-0">{r.caption}</p>
          {r.next && <p className="fs13 grey mt-1 mb-0">{r.next}</p>}
        </div>
        <div className="gold-col-art d-flex flex-column">
          <div className="gold-art">
            <GoldLeaf scene={r.scene} width={ART_W - 20} height={ART_H - 20} />
          </div>
          <p className="fs12 grey mt-2 mb-0">{r.fine}</p>
        </div>
      </div>
      <ObservationGrid lines={r.lines} className="mt-5" />
    </>
  )
}
