// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sync"
	"time"

	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// Lending rates are display figures. Nothing here enters balances, the
// interest record or admission, and a failure here never blocks or delays a
// supply or a withdrawal. Rates are read only when RheaRates is called,
// which the app does when Cash or Earn opens. No request carries a wallet
// address or account.

const (
	// rheaHistoryYear is how many daily rows are asked for the first time:
	// a year by time, with room for missing days.
	rheaHistoryYear = 400
	// rheaHistoryOverlap is how many stored days a later fetch asks for
	// again.
	rheaHistoryOverlap = 3
	// rheaHistoryDue is how old the newest stored row is before a new one
	// is expected. The service adds a row just after 00:00 UTC.
	rheaHistoryDue = 24*time.Hour + 15*time.Minute
	// rheaHistoryRetry spaces fetches of one market, and reads of the start
	// of the last 30 days from the archival endpoints.
	rheaHistoryRetry = time.Hour
	// rheaBlockTime is NEAR's block time, measured on mainnet in December
	// 2026, for a first guess at a past block's height.
	rheaBlockTime = 578 * time.Millisecond
	// rheaMaxYearlyGrowth bounds the growth from the newest row to the
	// chain: a yearly rate of 100%.
	rheaMaxYearlyGrowth = math.Ln2
	// rheaPriceSlack is the relative difference in balance per share left
	// to rounding.
	rheaPriceSlack = 1e-6
	// The start of the last 30 days is a pool read 29 to 31 days before the
	// final block. A first guess at the block further than 12 hours from 30
	// days is followed by a second.
	rheaStartAim     = 30 * 24 * time.Hour
	rheaStartMinAge  = 29 * 24 * time.Hour
	rheaStartMaxAge  = 31 * 24 * time.Hour
	rheaStartGoodOff = 12 * time.Hour
	// rheaRowSlack is how far before its date a window's start row may be,
	// as a part of the window.
	rheaRowSlack = 0.05
)

// The windows served, in days, and the number of calendar months.
const (
	rheaRateMonthDays = 30
	rheaRateYearDays  = 365
	rheaRateMonths    = 12
)

// RheaRates are the dollar markets' rates, for display.
type RheaRates struct {
	Markets []*RheaMarketRates `json:"markets"`
}

// RheaMarketRates is one market's rates. Rates are yearly and compounded,
// as fractions. Every figure that could not be worked out is absent, with
// its reason beside it, never zero.
type RheaMarketRates struct {
	Symbol  string `json:"symbol"`
	TokenID string `json:"tokenID"`
	// Now is the yearly rate lenders receive at the quoted rates of a
	// recent final block, at that block's time. When the current rates
	// can't be read, NowUnavailable says why, and Now is the last rate read
	// since the app started, if any.
	Now            *RheaRateNow `json:"now,omitempty"`
	NowUnavailable string       `json:"nowUnavailable,omitempty"`
	// HistoryUnavailable is set, with the reason, when RHEA's history could
	// not be read or disagrees with the chain. Last365Days and Months are
	// then absent, and so is Last30Days unless it was measured on chain.
	HistoryUnavailable string `json:"historyUnavailable,omitempty"`
	// Last30Days is the basis of projections, which may use it only when it
	// is Checked: measured from the chain alone, from the pool at an
	// archival block 29 to 31 days before a recent final block to the pool
	// at that final block. Otherwise it is RHEA's 30-day figure, with
	// Unchecked saying why. Last365Days and Months are always RHEA's
	// figures.
	Last30Days  *RheaRateWindow  `json:"last30Days,omitempty"`
	Last365Days *RheaRateWindow  `json:"last365Days,omitempty"`
	Months      []*RheaRateMonth `json:"months,omitempty"`
}

// RheaRateNow is a rate at a block's time.
type RheaRateNow struct {
	Rate float64   `json:"rate"`
	Time time.Time `json:"time"`
}

// RheaRateWindow is the growth of the pool's balance per share from Start
// to End: the times of two blocks when Checked, otherwise of two of RHEA's
// daily rows. Growth can be negative.
type RheaRateWindow struct {
	Start time.Time `json:"start,omitzero"`
	End   time.Time `json:"end,omitzero"`
	// Rate is yearly, compounded over the time from Start to End.
	Rate *float64 `json:"rate,omitempty"`
	// Per1000 is what 1,000 coins lent at Start had gained at End.
	Per1000 *float64 `json:"per1000,omitempty"`
	// Checked is set when both ends were read from the chain. Otherwise
	// the figures are RHEA's, and Unchecked says why.
	Checked   bool   `json:"checked"`
	Unchecked string `json:"unchecked,omitempty"`
	// Unavailable is set, with the reason, when there is no figure. Rate
	// and Per1000 are then absent.
	Unavailable string `json:"unavailable,omitempty"`
}

// RheaRateMonth is the growth over a calendar month (UTC), from the first
// row of the month to the first row of the next one, which must fall in
// that next month. Partial marks the current month, measured to the newest
// row.
type RheaRateMonth struct {
	Month   string         `json:"month"`
	Partial bool           `json:"partial,omitempty"`
	Growth  RheaRateWindow `json:"growth"`
}

// rheaArchive reads old chain state from archival endpoints only.
type rheaArchive interface {
	rhea.Viewer
	ArchivalBlockByHeight(ctx context.Context, height uint64) (*nearrpc.BlockHeader, error)
}

// nearArchive adapts a nearrpc.ViewClient's archival reads to rheaArchive.
type nearArchive struct {
	*nearrpc.ViewClient
}

// CallFunction satisfies rhea.Viewer, reading at a named block on the
// archival endpoints.
func (a nearArchive) CallFunction(ctx context.Context, contractID, method string, args []byte, blockHash string) (*rhea.ViewResult, error) {
	res, err := a.ViewClient.ArchivalCallFunction(ctx, contractID, method, args, blockHash)
	if err != nil {
		return nil, err
	}
	return &rhea.ViewResult{Result: res.Result, BlockHeight: res.BlockHeight, BlockHash: res.BlockHash}, nil
}

// rheaPoolHistory is RHEA's data service.
type rheaPoolHistory interface {
	Days(ctx context.Context, tokenID string, n int) ([]*rhea.PoolDay, error)
}

// poolPrice is a pool's balance per share at a block's or a row's time.
type poolPrice struct {
	t time.Time
	p float64
}

// rheaRates holds what the rates keep between calls, in memory.
type rheaRates struct {
	mtx     sync.Mutex
	history rheaPoolHistory
	archive rheaArchive // nil without archival endpoints
	// fetched is when each market's history was last asked for.
	fetched map[string]time.Time
	// starts are the pools at the start of the last 30 days, each at the
	// time of the block it was read at. startErrs say why a market has
	// none. startTried is when the archival endpoints were last asked.
	starts     map[string]*poolPrice
	startErrs  map[string]string
	startTried time.Time
	// last is each market's last current rate.
	last map[string]*RheaRateNow
}

func newRheaRates(history rheaPoolHistory, archive rheaArchive) *rheaRates {
	return &rheaRates{
		history:   history,
		archive:   archive,
		fetched:   make(map[string]time.Time),
		starts:    make(map[string]*poolPrice),
		startErrs: make(map[string]string),
		last:      make(map[string]*RheaRateNow),
	}
}

// RheaRates reads the dollar markets' current rates and last 30 days from
// the chain and their history from RHEA's data service. The app calls it
// when Cash or Earn opens.
func (c *Core) RheaRates(ctx context.Context) (*RheaRates, error) {
	e, err := c.rheaEngine()
	if err != nil {
		return nil, err
	}
	if e.rates == nil {
		return nil, errors.New("lending rates are not available")
	}
	return e.readRates(ctx), nil
}

func (e *rheaEngine) readRates(ctx context.Context) *RheaRates {
	r := e.rates
	r.mtx.Lock()
	defer r.mtx.Unlock()
	var markets []*rhea.Market
	for _, m := range e.dep.Markets {
		if m.FiatTicker == "USDC" || m.FiatTicker == "USDT" {
			markets = append(markets, m)
		}
	}
	// A final block far from local time can't stand for now.
	final, finalErr := e.chain.FinalBlock(ctx)
	if finalErr == nil {
		if off := e.now().Sub(final.Timestamp); off > rhea.MaxClockSkew || off < -rhea.MaxClockSkew {
			finalErr = fmt.Errorf("the final block is at %s, not near this machine's time", final.Timestamp.UTC().Format(time.RFC3339))
		}
	}
	// The current rates and pools at the final block.
	ends := make(map[string]*poolPrice)
	out := &RheaRates{Markets: []*RheaMarketRates{}}
	for _, m := range markets {
		mr := &RheaMarketRates{Symbol: m.Symbol, TokenID: m.TokenID}
		out.Markets = append(out.Markets, mr)
		end, err := e.currentRate(ctx, m, final, finalErr)
		mr.Now = r.last[m.TokenID]
		if err != nil {
			e.log.Meter("rate-now:"+m.TokenID, 10*time.Minute).Warnf("Current %s rate unavailable: %v", m.Symbol, err)
			mr.NowUnavailable = err.Error()
		}
		if end != nil {
			ends[m.TokenID] = end
		}
	}
	if finalErr == nil {
		e.readStarts(ctx, markets, final)
	}
	for i, m := range markets {
		mr := out.Markets[i]
		mr.Last30Days = e.chainWindow(m, final, finalErr, ends[m.TokenID])
		e.history30(ctx, m, mr, ends[m.TokenID])
	}
	return out
}

// currentRate reads a market at the final block: the current rate, kept
// as the last one, and the pool's balance per share. The rate is left out
// with margin debt or quoted rates that don't give one.
func (e *rheaEngine) currentRate(ctx context.Context, m *rhea.Market, final *nearrpc.BlockHeader, finalErr error) (*poolPrice, error) {
	if finalErr != nil {
		return nil, finalErr
	}
	a, _, err := e.reader.Asset(ctx, m.TokenID, final.Hash)
	if err != nil {
		return nil, err
	}
	var end *poolPrice
	if p, ok := pricePerShare(a.Supplied.Balance, a.Supplied.Shares); ok {
		end = &poolPrice{t: final.Timestamp.UTC(), p: p}
	}
	if a.MarginDebt.Balance.Sign() > 0 {
		return end, errors.New("the market has margin debt")
	}
	rate, err := rhea.EffectiveSupplyRate(a.SupplyAPR, a.BorrowAPR)
	if err != nil {
		return end, err
	}
	e.rates.last[m.TokenID] = &RheaRateNow{Rate: rate, Time: final.Timestamp.UTC()}
	return end, nil
}

// pricePerShare is balance / shares as a finite, positive number.
func pricePerShare(balance, shares *big.Int) (float64, bool) {
	if balance == nil || shares == nil || balance.Sign() <= 0 || shares.Sign() <= 0 {
		return 0, false
	}
	p, _ := rhea.PricePerShare(balance, shares).Float64()
	return p, p > 0 && !math.IsInf(p, 0)
}

// startInRange reports whether a start is 29 to 31 days before the final
// block.
func startInRange(s *poolPrice, final *nearrpc.BlockHeader) bool {
	if s == nil {
		return false
	}
	age := final.Timestamp.Sub(s.t)
	return age >= rheaStartMinAge && age <= rheaStartMaxAge
}

// readStarts reads the pools at an archival block about 30 days before the
// final block when a market has no start 29 to 31 days old, at most once
// per rheaHistoryRetry. One block serves every market, with one view each.
// Each market's start keeps the time of the block it was read at.
func (e *rheaEngine) readStarts(ctx context.Context, markets []*rhea.Market, final *nearrpc.BlockHeader) {
	r := e.rates
	need := false
	for _, m := range markets {
		need = need || !startInRange(r.starts[m.TokenID], final)
	}
	if !need || (!r.startTried.IsZero() && e.now().Sub(r.startTried) < rheaHistoryRetry) {
		return
	}
	r.startTried = e.now()
	defer func() {
		if ctx.Err() != nil {
			// The caller gave up; the next call asks again.
			r.startTried = time.Time{}
		}
	}()
	blk, err := e.startBlock(ctx, final)
	if err != nil {
		e.log.Warnf("The start of the last 30 days could not be read from the chain: %v", err)
		for _, m := range markets {
			r.startErrs[m.TokenID] = err.Error()
		}
		return
	}
	reader := rhea.NewReader(r.archive, e.dep)
	for _, m := range markets {
		a, _, err := reader.Asset(ctx, m.TokenID, blk.Hash)
		if err == nil {
			if p, ok := pricePerShare(a.Supplied.Balance, a.Supplied.Shares); ok {
				r.starts[m.TokenID] = &poolPrice{t: blk.Timestamp.UTC(), p: p}
				delete(r.startErrs, m.TokenID)
				continue
			}
			err = errors.New("the pool has no balance per share")
		}
		e.log.Warnf("The %s pool 30 days back could not be read from the chain: %v", m.Symbol, err)
		r.startErrs[m.TokenID] = err.Error()
	}
}

// startBlock finds an archival block 29 to 31 days before the final block.
// Its height is guessed from the final block at NEAR's usual block time,
// then, when that lands further than 12 hours from 30 days, once more at
// the block time the first guess measured.
func (e *rheaEngine) startBlock(ctx context.Context, final *nearrpc.BlockHeader) (*nearrpc.BlockHeader, error) {
	arch := e.rates.archive
	if arch == nil {
		return nil, errors.New("no archival server is configured")
	}
	guess := func(perBlock time.Duration) uint64 {
		back := uint64(rheaStartAim / perBlock)
		if back >= final.Height {
			return 1
		}
		return final.Height - back
	}
	blk, err := archivalBlockNear(ctx, arch, guess(rheaBlockTime))
	if err != nil {
		return nil, err
	}
	if off := final.Timestamp.Sub(blk.Timestamp) - rheaStartAim; off > rheaStartGoodOff || off < -rheaStartGoodOff {
		if blk.Height >= final.Height || !final.Timestamp.After(blk.Timestamp) {
			return nil, errors.New("the archival block is not before the final block")
		}
		perBlock := final.Timestamp.Sub(blk.Timestamp) / time.Duration(final.Height-blk.Height)
		if perBlock <= 0 {
			return nil, errors.New("no block time between the archival and final blocks")
		}
		if blk, err = archivalBlockNear(ctx, arch, guess(perBlock)); err != nil {
			return nil, err
		}
	}
	if age := final.Timestamp.Sub(blk.Timestamp); age < rheaStartMinAge || age > rheaStartMaxAge {
		return nil, fmt.Errorf("no archival block found 29 to 31 days back; block %d is %.1f days back", blk.Height, age.Hours()/24)
	}
	return blk, nil
}

// archivalBlockNear reads the block at height, or at one of the next two
// heights when that fails, as it does for a height NEAR skipped.
func archivalBlockNear(ctx context.Context, arch rheaArchive, height uint64) (*nearrpc.BlockHeader, error) {
	var err error
	for h := height; h < height+3; h++ {
		var blk *nearrpc.BlockHeader
		if blk, err = arch.ArchivalBlockByHeight(ctx, h); err == nil {
			return blk, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, err
}

// chainWindow is the last 30 days measured on chain, or an unavailable
// window saying why there is none.
func (e *rheaEngine) chainWindow(m *rhea.Market, final *nearrpc.BlockHeader, finalErr error, end *poolPrice) *RheaRateWindow {
	r := e.rates
	why := func(s string) *RheaRateWindow {
		return &RheaRateWindow{Unavailable: "the last 30 days could not be measured on chain: " + s}
	}
	switch {
	case finalErr != nil:
		return why(finalErr.Error())
	case end == nil:
		return why("the pool at the final block could not be read")
	}
	start := r.starts[m.TokenID]
	if !startInRange(start, final) {
		if err := r.startErrs[m.TokenID]; err != "" {
			return why(err)
		}
		return why("no pool 29 to 31 days back has been read")
	}
	w := growth(start, end)
	if w.Unavailable == "" {
		w.Checked = true
	}
	return w
}

// history30 adds RHEA's history to a market: the year and the months, and
// the 30 days from RHEA's rows when they were not measured on chain.
func (e *rheaEngine) history30(ctx context.Context, m *rhea.Market, mr *RheaMarketRates, end *poolPrice) {
	rows, err := e.poolDays(ctx, m.TokenID)
	if err == nil && end != nil {
		if aerr := newestAgrees(rows[len(rows)-1], end); aerr != nil {
			err = fmt.Errorf("RHEA's history disagrees with the chain: %w", aerr)
		}
	}
	if err != nil {
		mr.HistoryUnavailable = err.Error()
		return
	}
	if w := mr.Last30Days; !w.Checked {
		rw := window(rows, rheaRateMonthDays)
		if rw.Unavailable == "" {
			rw.Unchecked = "RHEA's figures; " + w.Unavailable
		} else {
			rw.Unavailable = w.Unavailable + "; " + rw.Unavailable
		}
		mr.Last30Days = rw
	}
	mr.Last365Days = window(rows, rheaRateYearDays)
	if w := mr.Last365Days; w.Unavailable == "" {
		w.Unchecked = "RHEA's figures"
	}
	mr.Months = months(rows)
}

// newestAgrees checks the newest row against the chain, as a check for a
// broken service, not as proof of the rows: the chain's balance per share,
// read later, is not lower and has grown by no more than a yearly rate of
// 100% would add.
func newestAgrees(newest, chain *poolPrice) error {
	elapsed := chain.t.Sub(newest.t)
	if elapsed < -rhea.MaxClockSkew {
		return fmt.Errorf("its newest row, %s, is later than the chain's %s", newest.t.Format(time.RFC3339), chain.t.Format(time.RFC3339))
	}
	g := math.Log(chain.p / newest.p)
	years := math.Max(elapsed.Hours(), 0) / (24 * 365)
	if math.IsNaN(g) || g < -rheaPriceSlack || g > rheaMaxYearlyGrowth*years+rheaPriceSlack {
		return fmt.Errorf("balance per share %.12g on %s, %.12g on chain at %s", newest.p, newest.t.Format(time.RFC3339), chain.p, chain.t.Format(time.RFC3339))
	}
	return nil
}

// poolDays returns a market's stored rows, oldest first, after asking the
// service for the days that are due: a year the first time, then the days
// since the newest row with an overlap. A stored row the service reports
// differently is replaced. A fetch that fails leaves the stored rows; with
// none, it is the error.
func (e *rheaEngine) poolDays(ctx context.Context, token string) ([]*poolPrice, error) {
	r := e.rates
	stored, err := e.db.RheaPoolDays(token)
	if err != nil {
		return nil, fmt.Errorf("error loading the stored history: %w", err)
	}
	now := e.now()
	var fetchErr error
	due := len(stored) == 0 || now.Sub(stored[len(stored)-1].Time) > rheaHistoryDue
	if due && now.Sub(r.fetched[token]) >= rheaHistoryRetry {
		r.fetched[token] = now
		n := rheaHistoryYear
		if len(stored) > 0 {
			n = min(rheaHistoryYear, int(now.Sub(stored[len(stored)-1].Time)/(24*time.Hour))+rheaHistoryOverlap)
		}
		if fetchErr = e.storePoolDays(ctx, token, n, stored); fetchErr != nil {
			if ctx.Err() != nil {
				// The caller gave up; the next call asks again.
				delete(r.fetched, token)
			}
			e.log.Meter("rate-history:"+token, 10*time.Minute).Warnf("Lending rate history for %s unavailable: %v", token, fetchErr)
		} else if stored, err = e.db.RheaPoolDays(token); err != nil {
			return nil, fmt.Errorf("error loading the stored history: %w", err)
		}
	}
	rows := make([]*poolPrice, 0, len(stored))
	for _, d := range stored {
		b, ok1 := new(big.Int).SetString(d.Balance, 10)
		s, ok2 := new(big.Int).SetString(d.Shares, 10)
		if !ok1 || !ok2 {
			continue
		}
		// A row without a positive, finite price is unusable.
		p, ok := pricePerShare(b, s)
		if !ok {
			continue
		}
		rows = append(rows, &poolPrice{t: d.Time, p: p})
	}
	if len(rows) == 0 {
		if fetchErr != nil {
			return nil, fmt.Errorf("RHEA's history could not be read: %w", fetchErr)
		}
		return nil, errors.New("RHEA's history has no rows")
	}
	return rows, nil
}

// storePoolDays asks for n days and stores the rows that are new or differ
// from the stored ones. An answer with a row later than now, or two rows
// for one UTC day, is refused whole.
func (e *rheaEngine) storePoolDays(ctx context.Context, token string, n int, stored []*db.RheaPoolDay) error {
	days, err := e.rates.history.Days(ctx, token, n)
	if err != nil {
		return err
	}
	latest := e.now().Add(rhea.MaxClockSkew)
	seen := make(map[string]bool, len(days))
	for _, d := range days {
		if d.Time.After(latest) {
			return fmt.Errorf("RHEA's history has a row at %s, later than now", d.Time.Format(time.RFC3339))
		}
		day := d.Time.Format(time.DateOnly)
		if seen[day] {
			return fmt.Errorf("RHEA's history has two rows for %s", day)
		}
		seen[day] = true
	}
	have := make(map[string]*db.RheaPoolDay, len(stored))
	for _, d := range stored {
		have[d.Time.UTC().Format(time.DateOnly)] = d
	}
	var changed []*db.RheaPoolDay
	for _, d := range days {
		rec := &db.RheaPoolDay{Time: d.Time, Balance: d.Balance.String(), Shares: d.Shares.String()}
		if old := have[d.Time.Format(time.DateOnly)]; old != nil && old.Time.Equal(rec.Time) && old.Balance == rec.Balance && old.Shares == rec.Shares {
			continue
		}
		changed = append(changed, rec)
	}
	if len(changed) == 0 {
		return nil
	}
	return e.db.StoreRheaPoolDays(token, changed)
}

// window measures the growth from the newest row back to the latest row at
// least days before it, by time, not by counting rows. A start row further
// before its date than rheaRowSlack of the window gives no figure.
func window(rows []*poolPrice, days int) *RheaRateWindow {
	end := rows[len(rows)-1]
	span := time.Duration(days) * 24 * time.Hour
	cut := end.t.Add(-span)
	var start *poolPrice
	for _, r := range rows {
		if r.t.After(cut) {
			break
		}
		start = r
	}
	switch {
	case start == nil:
		return &RheaRateWindow{Unavailable: fmt.Sprintf("RHEA's history covers less than %d days", days)}
	case cut.Sub(start.t) > time.Duration(rheaRowSlack*float64(span)):
		return &RheaRateWindow{Unavailable: fmt.Sprintf("RHEA's history has no row near %s", cut.Format(time.DateOnly))}
	}
	return growth(start, end)
}

// growth is the window from start to end. A price, growth, rate or amount
// that isn't finite gives no figure.
func growth(start, end *poolPrice) *RheaRateWindow {
	finite := func(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
	none := func() *RheaRateWindow {
		return &RheaRateWindow{Unavailable: "the balance per share doesn't give a finite figure"}
	}
	if !finite(start.p) || !finite(end.p) || start.p <= 0 || end.p <= 0 {
		return none()
	}
	g := end.p/start.p - 1
	rate, err := rhea.AnnualRate(g, end.t.Sub(start.t))
	if err != nil {
		return &RheaRateWindow{Unavailable: err.Error()}
	}
	per := 1000 * g
	if !finite(g) || !finite(rate) || !finite(per) {
		return none()
	}
	return &RheaRateWindow{Start: start.t, End: end.t, Rate: &rate, Per1000: &per}
}

// months measures each of the last rheaRateMonths calendar months (UTC) up
// to the newest row's. They are RHEA's figures.
func months(rows []*poolPrice) []*RheaRateMonth {
	newest := rows[len(rows)-1]
	cur := time.Date(newest.t.Year(), newest.t.Month(), 1, 0, 0, 0, 0, time.UTC)
	firstFrom := func(t time.Time) *poolPrice {
		for _, r := range rows {
			if !r.t.Before(t) {
				return r
			}
		}
		return nil
	}
	out := make([]*RheaRateMonth, 0, rheaRateMonths)
	for i := rheaRateMonths - 1; i >= 0; i-- {
		start := cur.AddDate(0, -i, 0)
		next := start.AddDate(0, 1, 0)
		m := &RheaRateMonth{Month: start.Format("2006-01"), Partial: i == 0}
		out = append(out, m)
		from, to := firstFrom(start), firstFrom(next)
		if i == 0 {
			to = newest
		}
		var w *RheaRateWindow
		switch {
		case from == nil || !from.t.Before(next) || to == nil || to == from:
			w = &RheaRateWindow{Unavailable: "RHEA's history has no rows for this month"}
		case i > 0 && !to.t.Before(next.AddDate(0, 1, 0)):
			w = &RheaRateWindow{Unavailable: "RHEA's history has no rows in the following month"}
		default:
			w = growth(from, to)
		}
		if w.Unavailable == "" {
			w.Unchecked = "RHEA's figures"
		}
		m.Growth = *w
	}
	return out
}
