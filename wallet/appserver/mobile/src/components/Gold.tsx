import { ReactElement, useState } from 'react'
import t, { tvar } from '@caribou/shared/intl'
import app from '@caribou/shared/application'
import CoinLogo from '@caribou/shared/components/CoinLogo'
import GoldLeaf from '@caribou/shared/components/GoldLeaf'
import { IntentsSwap } from '@caribou/shared/intents'
import { WalletTransaction } from '@caribou/shared/registry'
import {
  GOLD_BUY_TICKER, GoldHolding, GoldViewMode, ObservationLine, WeightUnit, WeightUnitID, chipUnits, formatDollars, formatShare,
  formatHeldNum, formatProgress, formatUsd, formatWeightColumn, unitName, unitPluralName, unitRemark, weightUnits
} from '@caribou/shared/gold'
import { AMOUNT_PATTERN, goldTokenReady, useGoldUnit } from '@caribou/shared/goldTrade'
import { goldActivateLabels } from '@caribou/shared/goldSeries'
import {
  CALC_PRESETS, ComparisonChip, GoldFeedRow, GoldScreen, TickerRow, calcGrams, calcResult, calcUsd, emptyFeeNote, emptyIntro,
  goldPrices, noFeeNote, sellNote, unpricedNote, useComparison, useGoldFeed, useGoldScreen, useObservationPage
} from '@caribou/shared/goldView'
import { useNav } from '../nav'
import { ChipRow, Icon, NavHeader, Sheet } from './ui'
import AddAssetsSheet from './AddAssetsSheet'
import { TxDetailSheet } from './TxRow'
import { NewMark } from './GoldTrade'

// Drawing sizes in CSS pixels: the comparison and the next goal. The
// comparison shrinks to its card's width at narrower screens.
const ART_W = 346
const ART_H = 220
const NEXT_W = 120
const NEXT_H = 76

// useBuyGold opens the Buy gold flow, setting up the purchase token first
// when its wallet does not exist yet. sheet is the activation, to be
// rendered by the caller.
function useBuyGold (): { buy: () => void, sheet: ReactElement | null } {
  const nav = useNav()
  const [activating, setActivating] = useState(false)
  const buy = () => {
    if (goldTokenReady()) nav.push({ kind: 'goldBuy' })
    else setActivating(true)
  }
  const sheet = activating
    ? (
      <AddAssetsSheet
        onClose={() => setActivating(false)}
        focus={{
          ticker: GOLD_BUY_TICKER,
          labels: goldActivateLabels(),
          onActivated: () => {
            setActivating(false)
            nav.push({ kind: 'goldBuy' })
          }
        }}
      />
      )
    : null
  return { buy, sheet }
}

// Gold is the gold screen, opened from the Portfolio tab's Gold card: the
// holding and its comparisons, or with no gold what it is and what an amount
// would be.
export default function Gold () {
  const nav = useNav()
  const [unit, setUnit] = useGoldUnit()
  const screen = useGoldScreen()
  return (
    <div className='frame'>
      <NavHeader title={t('Gold')} onBack={nav.back} />
      <div className='scroll'>
        <div className='body'>
          {screen.hasGold
            ? <GoldHeld screen={screen} unit={unit} setUnit={setUnit} />
            : <GoldEmpty unit={unit} />}
        </div>
      </div>
    </div>
  )
}

interface HeldProps {
  screen: GoldScreen
  unit: WeightUnit
  setUnit: (id: WeightUnitID) => void
}

function GoldHeld ({ screen, unit, setUnit }: HeldProps) {
  const nav = useNav()
  const { holding, priced, rows, canSell, share, noFeeAsset } = screen
  const [moreOpen, setMoreOpen] = useState(false)
  const { buy, sheet } = useBuyGold()
  const hero = formatHeldNum(holding.grams, unit, holding.stepGrams)

  return (
    <>
      <p className='fs14 grey'>{t('PAX Gold and Tether Gold. Each token stands for one troy ounce of gold that its issuer keeps in a vault.')}</p>
      {!priced && <p className='warn fs14 mt8'>{unpricedNote()}</p>}
      {noFeeAsset && <p className='warn fs14 mt8'>{noFeeNote()}</p>}

      <section aria-label={t('Gold held')} className='gold-card mt16'>
        <span className='lbl'>{t('You hold')}</span>
        <div className='gold-hero mt4'>
          <span className='gold-num-xl'>{hero.text}</span>
          <span className='gold-unit'>{unitName(unit, hero)}</span>
        </div>
        {priced && (
          <div className='mono fs15 mt4'>
            <span className='demi'>{formatUsd(holding.usd, 'floor')}</span>
            {share !== null && <span className='grey'> · {tvar('{{ pct }} of portfolio', { pct: formatShare(share) })}</span>}
          </div>
        )}
        <div className='btn-row mt16'>
          <button type='button' className='btn' onClick={buy}>{t('Buy gold')}</button>
          <button type='button' className='btn secondary' disabled={!canSell} onClick={() => nav.push({ kind: 'goldSell' })}>{t('Sell gold')}</button>
        </div>
        {!canSell && <p className='fs13 grey mt8'>{sellNote()}</p>}
        <ChipRow className='pills gold-pills' role='group' aria-label={t('Unit of weight')}>
          {chipUnits(unit.id).map(u => (
            <button key={u.id} type='button' aria-pressed={u.id === unit.id} className={u.id === unit.id ? 'fp on' : 'fp'} onClick={() => setUnit(u.id)}>
              {unitPluralName(u)}
            </button>
          ))}
          <button type='button' aria-expanded={moreOpen} className='fp accent' onClick={() => setMoreOpen(true)}>{t('More units')}</button>
        </ChipRow>
        <p className='fs13 grey mt12'>{unitRemark(unit)}</p>
      </section>

      {moreOpen && <MoreUnits holding={holding} unit={unit} onClose={() => setMoreOpen(false)} setUnit={id => { setUnit(id); setMoreOpen(false) }} />}

      <Comparison grams={holding.grams} unit={unit} priced={priced} />
      <InTheHand grams={holding.grams} />
      <Holdings rows={rows} unit={unit} priced={priced} />
      <GoldActivity unit={unit} />
      {sheet}
    </>
  )
}

interface MoreUnitsProps {
  holding: GoldHolding
  unit: WeightUnit
  setUnit: (id: WeightUnitID) => void
  onClose: () => void
}

// MoreUnits lists the other units of weight in a sheet, each with the
// holding weighed in it.
function MoreUnits ({ holding, unit, setUnit, onClose }: MoreUnitsProps) {
  return (
    <Sheet title={t('More units')} onClose={onClose} tall>
      <div className='list'>
        {weightUnits.filter(u => !u.primary).map(u => (
          <button key={u.id} type='button' aria-pressed={u.id === unit.id} className='row tappable gold-pick' onClick={() => setUnit(u.id)}>
            <div className='grow'>
              <div className='t1'>{unitPluralName(u)}</div>
              <div className='t2'>{unitRemark(u)}</div>
            </div>
            <span className='mono metal demi'>{formatHeldNum(holding.grams, u, holding.stepGrams).text}</span>
          </button>
        ))}
      </div>
    </Sheet>
  )
}

interface ComparisonProps {
  grams: number
  unit: WeightUnit
  priced: boolean
}

// Comparison is the primary comparison card: the drawing, its headline and
// caption, the next goal, the Gold leaf / Solid gold switch, and the chips
// that change what is compared.
function Comparison ({ grams, unit, priced }: ComparisonProps) {
  const c = useComparison(grams, unit, priced)
  return (
    <section aria-label={c.label} className='gold-card mt12'>
      <span className='lbl'>{c.label}</span>
      <div className='gold-hero mt4'>
        {c.headline.before && <span className='gold-unit'>{c.headline.before}</span>}
        <span className='gold-num-lg'>{c.headline.num}</span>
        {c.headline.label && <span className='gold-unit'>{c.headline.label}</span>}
      </div>
      <div className='gold-art mt8'>
        <GoldLeaf scene={c.scene} width={ART_W} height={ART_H} />
      </div>
      {c.newLine && <p className='fs14 demi mt8'><NewMark />{c.newLine}</p>}
      <p className='fs15 demi mt8'>
        {c.newOnCaption && <NewMark />}
        {c.caption}
      </p>
      <p className='fs12 grey mt4'>{c.fine}</p>

      <div className='gold-rule'>
        {c.next && (
          <div className='gold-next'>
            <div className='gold-next-art'>
              <GoldLeaf scene={c.next.scene} width={NEXT_W} height={NEXT_H} glint={false} />
            </div>
            <div className='grow'>
              <span className='lbl'>{t('Next')}</span>
              <div className='fs15 demi mt4'>
                {c.next.name}
                <span className='grey gold-normal'> · {tvar('{{ pct }} there', { pct: formatProgress(c.next.pct) })}</span>
              </div>
              <div role='img' aria-label={c.next.progressLabel} className='gold-progress mt8'>
                <div className='gold-progress-fill' style={{ width: `${c.next.pct}%` }} />
              </div>
              <div className='mono fs13 mt8'>
                <span className='demi metal'>{c.next.toGo}</span>
                <span className='grey'> {c.next.toGoNote}</span>
              </div>
            </div>
          </div>
        )}
        <div role='group' aria-label={t('Compare the holding with')} className='gold-seg mt16'>
          {(['leaf', 'solid'] as GoldViewMode[]).map(m => (
            <button key={m} type='button' aria-pressed={c.mode === m} className={c.mode === m ? 'on' : ''} onClick={() => c.setMode(m)}>
              {m === 'leaf' ? t('Gold leaf') : t('Solid gold')}
            </button>
          ))}
        </div>
        <p className='fs13 grey mt12'>{c.tally}</p>
        <ChipRow className='pills gold-pills mt8'>
          {c.chips.map(chip => <MetalChip key={chip.key} chip={chip} onClick={() => c.pickChip(chip)} />)}
        </ChipRow>
      </div>
    </section>
  )
}

// MetalChip has one state at a time: the pick (filled, aria-pressed), a rung
// reached (a check), or neither.
function MetalChip ({ chip, onClick }: { chip: ComparisonChip, onClick: () => void }) {
  const check = chip.reached && !chip.pressed
  return (
    <button type='button' aria-pressed={chip.pressed} className={`fp metal-chip ${chip.pressed ? 'pressed' : check ? 'done' : ''}`} onClick={onClick}>
      {check && <Icon name='check' />}
      {chip.label}
    </button>
  )
}

function InTheHand ({ grams }: { grams: number }) {
  const o = useObservationPage(grams)
  return (
    <section aria-label={t('In the hand')}>
      <div className='sec-row'>
        <h2 className='lbl'>{t('In the hand')}</h2>
        {o.pages > 1 && (
          <button type='button' className='link' onClick={o.turn}>
            {t('Show others')} <span className='grey gold-normal'>{o.pageLabel}</span>
          </button>
        )}
      </div>
      <Observations lines={o.lines} />
    </section>
  )
}

// Observations stacks observation lines one per row, each under a gold rule.
function Observations ({ lines }: { lines: ObservationLine[] }) {
  return (
    <div className='gold-obs-list'>
      {lines.map(l => (
        <div key={l.label} className='gold-obs'>
          {l.num !== '' && <div className='gold-num-lg'>{l.num}</div>}
          <div className='fs15 demi'>{l.label}</div>
          <div className='fs12 grey mt4'>{l.note}</div>
        </div>
      ))}
    </div>
  )
}

function Holdings ({ rows, unit, priced }: { rows: TickerRow[], unit: WeightUnit, priced: boolean }) {
  const nav = useNav()
  const weights = formatWeightColumn(rows, unit, 'floor')
  return (
    <section aria-label={t('Holdings')}>
      <h2 className='lbl sec'>{t('Holdings')}</h2>
      <div className='list'>
        {rows.map((r, i) => {
          const ta = app.tickerMap[r.ticker]
          const v = ta?.variants.find(v => v.token) ?? ta?.variants[0]
          const net = v?.token ? app.user?.assets[v.token.networkID]?.name : undefined
          return (
            <button key={r.ticker} type='button' className='row tappable' onClick={() => nav.push({ kind: 'asset', ticker: r.ticker })}>
              <CoinLogo ticker={r.ticker} alt='' className='coin' />
              <div className='grow'>
                <div className='t1 ellipsis'>{ta?.name ?? r.ticker}</div>
                <div className='t2'>{net ? `${r.ticker} · ${net}` : r.ticker}</div>
              </div>
              <div className='num'>
                <div className='t1 mono'>{weights[i]}</div>
                {priced && <div className='t2 mono'>{formatUsd(r.usd, 'floor')}</div>}
              </div>
            </button>
          )
        })}
      </div>
    </section>
  )
}

// GoldActivity lists the newest gold transactions and swaps. A transaction
// opens its detail sheet and a swap its progress screen.
function GoldActivity ({ unit }: { unit: WeightUnit }) {
  const nav = useNav()
  const rows = useGoldFeed(unit)
  const [detail, setDetail] = useState<{ assetID: number, tx: WalletTransaction } | null>(null)
  if (rows.length === 0) return null
  const open = (r: GoldFeedRow) => {
    // A lending operation's detail is part of the Earn screen, which comes
    // later.
    if (r.entry.op) return
    if (r.entry.tx) setDetail({ assetID: r.entry.tx.variant.assetID, tx: r.entry.tx.tx })
    else nav.push({ kind: 'swapProgress', depositAddress: (r.entry.swap as IntentsSwap).depositAddress })
  }
  return (
    <section aria-label={t('Gold activity')}>
      <div className='sec-row'>
        <h2 className='lbl'>{t('Gold activity')}</h2>
        <button type='button' className='link' onClick={() => nav.setTab('activity')}>{t('See all activity')}</button>
      </div>
      <div className='list'>
        {rows.map(r => (
          <button key={r.key} type='button' className='row tappable' onClick={() => open(r)}>
            <div className='grow'>
              <div className='t1'>{r.title}</div>
              <div className='t2'>{r.sub}</div>
            </div>
            <div className='num'>
              <div className='t1 mono'>{r.weight || '—'}</div>
              {r.amount?.usd && <div className='t2 mono'>{r.amount.usd}</div>}
            </div>
          </button>
        ))}
      </div>
      {detail && <TxDetailSheet assetID={detail.assetID} tx={detail.tx} onClose={() => setDetail(null)} />}
    </section>
  )
}

// GoldEmpty is the screen with no gold: what the tokens are, today's price,
// one Buy gold button, and the dollar calculator beneath.
function GoldEmpty ({ unit }: { unit: WeightUnit }) {
  const prices = goldPrices()
  const { buy, sheet } = useBuyGold()
  return (
    <>
      <section aria-label={t('Getting gold')} className='gold-card'>
        <h2 className='gold-title'>{t('No gold yet')}</h2>
        <p className='fs14 grey mt8'>{emptyIntro()}</p>
        {prices
          ? (
            <p className='fs15 mt12'>
              <span className='grey'>{tvar('{{ token }}:', { token: prices.token })} </span>
              <span className='mono demi'>{prices.perOunce}</span>
              <span className='grey'> {t('per troy ounce')} · </span>
              <span className='mono demi'>{prices.perGram}</span>
              <span className='grey'> {t('per gram')}</span>
            </p>
            )
          : <p className='warn fs14 mt12'>{unpricedNote()}</p>}
        <button type='button' className='btn mt16' onClick={buy}>{t('Buy gold')}</button>
        <p className='fs13 grey mt12'>{emptyFeeNote()}</p>
      </section>
      {prices && <Calculator unit={unit} />}
      {sheet}
    </>
  )
}

function Calculator ({ unit }: { unit: WeightUnit }) {
  const [usdText, setUsdText] = useState('100')
  const usd = calcUsd(usdText)
  const grams = calcGrams(usdText)
  return (
    <section aria-label={t('What an amount of gold would be')} className='gold-card mt12'>
      <div className='gold-calc'>
        <label htmlFor='gold-calc-usd' className='fs15 demi'>{t('What would')}</label>
        <span className='gold-calc-field'>
          <span className='grey mono'>$</span>
          <input id='gold-calc-usd' type='text' inputMode='decimal' className='mono' value={usdText} onChange={e => { if (AMOUNT_PATTERN.test(e.target.value)) setUsdText(e.target.value) }} />
        </span>
        <span className='fs15 demi'>{t('of gold be?')}</span>
      </div>
      <ChipRow className='pills gold-pills'>
        {CALC_PRESETS.map(p => (
          <button key={p} type='button' aria-pressed={usd === p} className={usd === p ? 'fp on' : 'fp'} onClick={() => setUsdText(String(p))}>
            {formatDollars(p)}
          </button>
        ))}
      </ChipRow>
      {grams > 0 && <CalcResult grams={grams} unit={unit} />}
    </section>
  )
}

function CalcResult ({ grams, unit }: { grams: number, unit: WeightUnit }) {
  const r = calcResult(grams, unit)
  return (
    <div className='gold-rule'>
      <div className='gold-hero'>
        <span className='gold-num-xl'>{r.num}</span>
        <span className='gold-unit'>{r.unitLabel}</span>
      </div>
      <div className='mono fs15 grey'>{r.alt}</div>
      <span className='lbl mt16'>{r.label}</span>
      <div className='gold-hero mt4'>
        {r.headline.before && <span className='gold-unit'>{r.headline.before}</span>}
        <span className='gold-num-lg'>{r.headline.num}</span>
        {r.headline.label && <span className='gold-unit'>{r.headline.label}</span>}
      </div>
      <div className='gold-art mt8'>
        <GoldLeaf scene={r.scene} width={ART_W} height={ART_H} />
      </div>
      <p className='fs15 demi mt8'>{r.caption}</p>
      {r.next && <p className='fs13 grey mt4'>{r.next}</p>}
      <p className='fs12 grey mt4'>{r.fine}</p>
      <Observations lines={r.lines} />
    </div>
  )
}
