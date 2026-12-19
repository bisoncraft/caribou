//go:build !harness && !botlive

// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/db"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

// fixtureRows loads a saved year of a market's rows from RHEA's data
// service (wallet/rhea/testdata), with the gap of March 14 to 30, 2026 and
// the fall of April 30.
func fixtureRows(t *testing.T, market string) []*poolPrice {
	t.Helper()
	token := map[string]string{"usdc": rhea.Mainnet.Markets[0].TokenID, "usdt": rhea.Mainnet.Markets[1].TokenID}[market]
	body, err := os.ReadFile("../rhea/testdata/pool_history_" + market + ".json")
	if err != nil {
		t.Fatal(err)
	}
	days, err := rhea.ParsePoolDays(body, token, 400)
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]*poolPrice, len(days))
	for i, d := range days {
		p, _ := rhea.PricePerShare(d.Balance, d.Shares).Float64()
		rows[i] = &poolPrice{t: d.Time, p: p}
	}
	return rows
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// figure reports whether a window has a figure, and checks that a window
// without one has no numbers.
func figure(t *testing.T, w *RheaRateWindow) bool {
	t.Helper()
	if w.Unavailable != "" {
		if w.Rate != nil || w.Per1000 != nil || w.Checked {
			t.Fatalf("unavailable window with numbers: %+v", w)
		}
		return false
	}
	if w.Rate == nil || w.Per1000 == nil {
		t.Fatalf("window without numbers or a reason: %+v", w)
	}
	return true
}

// TestRheaRateFigures measures the windows by time and the months from the
// saved rows. The 30-day figures match those measured by hand on
// 2026-12-16 (USDC 8.87% a year, $7.01 per $1,000).
func TestRheaRateFigures(t *testing.T) {
	for _, tc := range []struct {
		market                     string
		rate30, per30, per365      float64
		monthJan, monthApr, monDec float64
	}{
		{"usdc", 0.08873, 7.0114, 57.661, 3.779, 1.313, 3.468},
		{"usdt", 0.06866, 5.4731, 52.234, 4.023, 1.274, 3.079},
	} {
		rows := fixtureRows(t, tc.market)
		w := window(rows, 30)
		if !figure(t, w) || !near(*w.Rate, tc.rate30, 1e-5) || !near(*w.Per1000, tc.per30, 1e-3) ||
			!w.Start.Equal(time.Date(2026, 11, 16, 0, 0, 14, 0, time.UTC)) {
			t.Fatalf("%s 30 days %+v", tc.market, w)
		}
		// 365 days by time. The start row is a day before its date, well
		// within 5% of the year.
		y := window(rows, 365)
		if !figure(t, y) || !near(*y.Per1000, tc.per365, 1e-2) || y.Start.Format(time.DateOnly) != "2025-12-15" {
			t.Fatalf("%s 365 days %+v", tc.market, y)
		}
		ms := months(rows)
		if len(ms) != 12 || ms[0].Month != "2026-01" || ms[11].Month != "2026-12" || !ms[11].Partial || ms[10].Partial {
			t.Fatalf("%s months %+v", tc.market, ms)
		}
		for i, want := range map[int]float64{0: tc.monthJan, 3: tc.monthApr, 11: tc.monDec} {
			g := &ms[i].Growth
			if !figure(t, g) || g.Checked || g.Unchecked == "" || !near(*g.Per1000, want, 1e-3) {
				t.Fatalf("%s %s %+v", tc.market, ms[i].Month, g)
			}
		}
		// March is measured across the gap, from March 1 to April 1.
		if g := &ms[2].Growth; !figure(t, g) || g.Start.Format(time.DateOnly) != "2026-03-01" || g.End.Format(time.DateOnly) != "2026-04-01" {
			t.Fatalf("%s March %+v", tc.market, g)
		}
		// The fall of April 30 is served as it is.
		var fall *RheaRateWindow
		for i := 1; i < len(rows); i++ {
			if rows[i].t.Format(time.DateOnly) == "2026-04-30" {
				fall = growth(rows[i-1], rows[i])
			}
		}
		if fall == nil || !figure(t, fall) || *fall.Per1000 > -1.5 || *fall.Rate >= 0 {
			t.Fatalf("%s April 30 %+v", tc.market, fall)
		}
	}

	rows := fixtureRows(t, "usdc")
	if w := window(rows[len(rows)-20:], 30); figure(t, w) {
		t.Fatalf("20 days of rows give a 30-day figure: %+v", w)
	}
	// Two rows 399 days apart give neither window.
	far := []*poolPrice{rows[0], rows[len(rows)-1]}
	far[0] = &poolPrice{t: far[1].t.Add(-399 * 24 * time.Hour), p: 1}
	if w := window(far, 30); figure(t, w) {
		t.Fatalf("30 days from rows 399 days apart: %+v", w)
	}
	if w := window(far, 365); figure(t, w) {
		t.Fatalf("365 days from rows 399 days apart: %+v", w)
	}
	// Without June, neither May nor June has a figure.
	var cut []*poolPrice
	for _, r := range rows {
		if r.t.Month() != time.June || r.t.Year() != 2026 {
			cut = append(cut, r)
		}
	}
	ms := months(cut)
	if figure(t, &ms[4].Growth) || figure(t, &ms[5].Growth) || !figure(t, &ms[6].Growth) {
		t.Fatalf("May %+v, June %+v, July %+v", ms[4].Growth, ms[5].Growth, ms[6].Growth)
	}
	// A price that gives no finite figure has none.
	end := rows[len(rows)-1]
	if w := growth(&poolPrice{t: end.t.Add(-30 * 24 * time.Hour), p: 1e-38}, &poolPrice{t: end.t, p: 1}); figure(t, w) {
		t.Fatalf("infinite growth: %+v", w)
	}
	if w := growth(&poolPrice{t: end.t.Add(-time.Hour), p: math.Inf(1)}, end); figure(t, w) {
		t.Fatalf("infinite price: %+v", w)
	}
}

// TestRheaRateJSON serves a measured zero as zero, and a missing figure
// without numbers.
func TestRheaRateJSON(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	flat := growth(&poolPrice{t: t0.Add(-30 * 24 * time.Hour), p: 1}, &poolPrice{t: t0, p: 1})
	b, err := json.Marshal(flat)
	if err != nil || !strings.Contains(string(b), `"rate":0,`) || !strings.Contains(string(b), `"per1000":0,`) {
		t.Fatalf("measured zero: %s, %v", b, err)
	}
	none := window([]*poolPrice{{t: t0, p: 1}}, 30)
	b, err = json.Marshal(none)
	if err != nil || strings.Contains(string(b), `"rate"`) || strings.Contains(string(b), `"per1000"`) || strings.Contains(string(b), `"start"`) {
		t.Fatalf("missing figure: %s, %v", b, err)
	}
}

// TestRheaNewestAgrees accepts growth from the newest row to the chain up
// to a yearly rate of 100% and refuses a fall or more growth.
func TestRheaNewestAgrees(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 0, 0, 18, 0, time.UTC)
	row := &poolPrice{t: t0, p: 1.2}
	for _, tc := range []struct {
		after time.Duration
		p     float64
		ok    bool
	}{
		{17 * time.Hour, 1.2 * 1.0002, true},
		{17 * time.Hour, 1.2, true},
		{17 * time.Hour, 1.2 * (1 - 1e-5), false},
		{17 * time.Hour, 1.2 * 1.01, false},
		{-time.Hour, 1.2, false},
	} {
		err := newestAgrees(row, &poolPrice{t: t0.Add(tc.after), p: tc.p})
		if (err == nil) != tc.ok {
			t.Errorf("%s later at %v: %v", tc.after, tc.p, err)
		}
	}
}

// assetJSON is a get_asset answer whose balance per share is p.
func assetJSON(token string, p float64) []byte {
	shares := new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil)
	f := new(big.Float).Mul(new(big.Float).SetInt(shares), big.NewFloat(p))
	bal, _ := f.Int(nil)
	res, _ := json.Marshal(map[string]any{
		"token_id": token, "supplied": map[string]string{"shares": shares.String(), "balance": bal.String()},
		"borrowed": map[string]string{"shares": "0", "balance": "0"}, "margin_pending_debt": "0", "reserved": "0", "prot_fee": "0",
		"supply_apr": "0.05", "borrow_apr": "0.08",
		"config": map[string]any{"extra_decimals": 12, "can_deposit": true, "can_withdraw": true},
	})
	return res
}

// fakeArchive is an archival chain: heights at a fixed block time up to a
// final block, and pools whose balance per share follows price.
type fakeArchive struct {
	mtx      sync.Mutex
	final    *nearrpc.BlockHeader
	perBlock time.Duration
	price    func(token string, t time.Time) float64
	blocks   map[string]*nearrpc.BlockHeader
	reads    int
	fail     error
	// failToken fails the views of one token.
	failToken string
}

func (a *fakeArchive) ArchivalBlockByHeight(_ context.Context, h uint64) (*nearrpc.BlockHeader, error) {
	a.mtx.Lock()
	defer a.mtx.Unlock()
	a.reads++
	if a.fail != nil {
		return nil, a.fail
	}
	b := &nearrpc.BlockHeader{Height: h, Hash: fmt.Sprintf("b%d", h), Timestamp: a.final.Timestamp.Add(-time.Duration(a.final.Height-h) * a.perBlock)}
	a.blocks[b.Hash] = b
	return b, nil
}

func (a *fakeArchive) CallFunction(_ context.Context, contract, method string, args []byte, blockHash string) (*rhea.ViewResult, error) {
	a.mtx.Lock()
	defer a.mtx.Unlock()
	a.reads++
	var tok struct {
		TokenID string `json:"token_id"`
	}
	_ = json.Unmarshal(args, &tok)
	b := a.blocks[blockHash]
	if b == nil || method != "get_asset" || tok.TokenID == a.failToken {
		return nil, errors.New("view refused")
	}
	return &rhea.ViewResult{Result: assetJSON(tok.TokenID, a.price(tok.TokenID, b.Timestamp)), BlockHeight: b.Height, BlockHash: b.Hash}, nil
}

func (a *fakeArchive) count() int {
	a.mtx.Lock()
	defer a.mtx.Unlock()
	return a.reads
}

// fakeFinal is a chain that serves only its final block and pools there.
type fakeFinal struct {
	rheaChain
	final *nearrpc.BlockHeader
	price func(token string) float64
}

func (c *fakeFinal) FinalBlock(context.Context) (*nearrpc.BlockHeader, error) {
	return c.final, nil
}

func (c *fakeFinal) CallFunction(_ context.Context, contract, method string, args []byte, blockHash string) (*rhea.ViewResult, error) {
	var tok struct {
		TokenID string `json:"token_id"`
	}
	_ = json.Unmarshal(args, &tok)
	if blockHash != c.final.Hash || method != "get_asset" {
		return nil, errors.New("unknown block or method")
	}
	return &rhea.ViewResult{Result: assetJSON(tok.TokenID, c.price(tok.TokenID)), BlockHeight: c.final.Height, BlockHash: c.final.Hash}, nil
}

// fakeDays serves fixed rows for every token.
type fakeDays struct {
	rows []*rhea.PoolDay
	err  error
}

func (h *fakeDays) Days(_ context.Context, _ string, n int) ([]*rhea.PoolDay, error) {
	if h.err != nil {
		return nil, h.err
	}
	return h.rows[max(0, len(h.rows)-n):], nil
}

// daysAt makes daily rows ending at end with balance per share p(day).
func daysAt(end time.Time, n int, p func(i int) float64) []*rhea.PoolDay {
	rows := make([]*rhea.PoolDay, n)
	shares := new(big.Int).Exp(big.NewInt(10), big.NewInt(24), nil)
	for i := range rows {
		f := new(big.Float).Mul(new(big.Float).SetInt(shares), big.NewFloat(p(i)))
		bal, _ := f.Int(nil)
		rows[i] = &rhea.PoolDay{Time: end.Add(-time.Duration(n-1-i) * 24 * time.Hour), Balance: bal, Shares: shares}
	}
	return rows
}

// flatRig is an engine on a chain whose balance per share is 1 at every
// block, with RHEA's rows given separately.
type flatRig struct {
	e     *rheaEngine
	arch  *fakeArchive
	chain *fakeFinal
	db    *TDB
	now   time.Time
}

func newFlatRig(rows []*rhea.PoolDay) *flatRig {
	now := time.Date(2026, 12, 16, 17, 0, 0, 0, time.UTC)
	final := &nearrpc.BlockHeader{Height: 229_000_000, Hash: "final", Timestamp: now}
	f := &flatRig{
		arch:  &fakeArchive{final: final, perBlock: 640 * time.Millisecond, price: func(string, time.Time) float64 { return 1 }, blocks: make(map[string]*nearrpc.BlockHeader)},
		chain: &fakeFinal{final: final, price: func(string) float64 { return 1 }},
		db:    &TDB{},
		now:   now,
	}
	f.e = &rheaEngine{
		log: tLogger, dep: rhea.Mainnet, chain: f.chain, reader: rhea.NewReader(f.chain, rhea.Mainnet), db: f.db,
		now:   func() time.Time { return f.now },
		rates: newRheaRates(&fakeDays{rows: rows}, f.arch),
	}
	return f
}

// advance moves local time and the final block on.
func (f *flatRig) advance(d time.Duration) {
	f.now = f.now.Add(d)
	f.arch.final = &nearrpc.BlockHeader{Height: f.arch.final.Height + uint64(d/f.arch.perBlock), Hash: fmt.Sprintf("final%d", f.now.Unix()), Timestamp: f.now}
	f.chain.final = f.arch.final
}

func (f *flatRig) rates(t *testing.T) map[string]*RheaMarketRates {
	t.Helper()
	out := make(map[string]*RheaMarketRates)
	for _, mr := range f.e.readRates(tCtx).Markets {
		out[mr.Symbol] = mr
	}
	if len(out) != 2 || out["USDC"] == nil || out["USDT"] == nil {
		t.Fatalf("markets %v", out)
	}
	return out
}

// TestRheaChain30Days measures the last 30 days from the chain alone. On a
// flat chain, RHEA's rows can't change the checked figure.
func TestRheaChain30Days(t *testing.T) {
	end := time.Date(2026, 12, 16, 0, 0, 20, 0, time.UTC)
	// RHEA's rows are wrong at the 30-day start and at the newest row.
	wrong := daysAt(end, 400, func(i int) float64 {
		switch i {
		case 369:
			return 0.99
		case 399:
			return 0.995
		}
		return 0.995
	})
	f := newFlatRig(wrong)
	rs := f.rates(t)
	for _, mr := range rs {
		w := mr.Last30Days
		if !figure(t, w) || !w.Checked || *w.Rate != 0 || *w.Per1000 != 0 || mr.NowUnavailable != "" {
			t.Fatalf("%s: %+v, 30 days %+v", mr.Symbol, mr, w)
		}
		if age := w.End.Sub(w.Start); age < rheaStartMinAge || age > rheaStartMaxAge || !w.End.Equal(f.now) {
			t.Fatalf("%s 30 days from %s to %s", mr.Symbol, w.Start, w.End)
		}
	}
	// One archival block for both coins: two guesses, one view each.
	if n := f.arch.count(); n != 4 {
		t.Fatalf("%d archival reads", n)
	}
	// The start is kept: a second call reads nothing archival.
	f.advance(time.Minute)
	f.rates(t)
	if n := f.arch.count(); n != 4 {
		t.Fatalf("%d archival reads after a second call", n)
	}
	// The start's age is measured on every call: two days on, it is 32
	// days old, and a new start is read.
	f.advance(2 * 24 * time.Hour)
	rs = f.rates(t)
	if n := f.arch.count(); n <= 4 || !rs["USDC"].Last30Days.Checked {
		t.Fatalf("%d archival reads, %+v", n, rs["USDC"].Last30Days)
	}

	// RHEA's history failing leaves the chain figure checked.
	f.db.rheaPoolDaysErr = errors.New("table unreadable")
	f.advance(time.Minute)
	for _, mr := range f.rates(t) {
		if mr.HistoryUnavailable == "" || !mr.Last30Days.Checked || mr.Months != nil || mr.Last365Days != nil {
			t.Fatalf("%s with the table failing: %+v", mr.Symbol, mr)
		}
	}
}

// TestRheaChainStarts keeps each coin's start at the time of the block it
// was read at, and asks the archival endpoints again only after
// rheaHistoryRetry.
func TestRheaChainStarts(t *testing.T) {
	end := time.Date(2026, 12, 16, 0, 0, 20, 0, time.UTC)
	f := newFlatRig(daysAt(end, 400, func(int) float64 { return 1 }))
	usdt := rhea.Mainnet.Markets[1].TokenID

	// The archive refuses: no checked figure, RHEA's figure instead.
	f.arch.fail = errors.New("HTTP status 429")
	for _, mr := range f.rates(t) {
		w := mr.Last30Days
		if !figure(t, w) || w.Checked || !strings.Contains(w.Unchecked, "429") {
			t.Fatalf("%s with the archive refusing: %+v", mr.Symbol, w)
		}
	}
	n := f.arch.count()
	f.arch.fail = nil
	f.advance(30 * time.Minute)
	f.rates(t)
	if f.arch.count() != n {
		t.Fatal("archive asked again within the hour")
	}
	f.advance(31 * time.Minute)
	if rs := f.rates(t); !rs["USDC"].Last30Days.Checked || f.arch.count() == n {
		t.Fatalf("after the hour: %+v", rs["USDC"].Last30Days)
	}
	first := *f.e.rates.starts[usdt]

	// Two days on, both starts are too old. The new block gives USDC but
	// the USDT view fails: USDT keeps its old start and its old time.
	f.advance(2 * 24 * time.Hour)
	f.arch.failToken = usdt
	rs := f.rates(t)
	if !rs["USDC"].Last30Days.Checked || rs["USDT"].Last30Days.Checked || *f.e.rates.starts[usdt] != first ||
		f.e.rates.starts[rhea.Mainnet.Markets[0].TokenID].t.Equal(first.t) {
		t.Fatalf("USDC %+v, USDT %+v, USDT start %+v (was %+v)", rs["USDC"].Last30Days, rs["USDT"].Last30Days, f.e.rates.starts[usdt], first)
	}
}

// TestRheaStaleFinal gives no current rate and no checked figure when the
// final block is far from local time, and reads nothing archival.
func TestRheaStaleFinal(t *testing.T) {
	end := time.Date(2026, 12, 16, 0, 0, 20, 0, time.UTC)
	f := newFlatRig(daysAt(end, 400, func(int) float64 { return 1 }))
	f.now = f.now.Add(20 * 24 * time.Hour)
	for _, mr := range f.rates(t) {
		if mr.NowUnavailable == "" || mr.Now != nil || mr.Last30Days.Checked || !strings.Contains(mr.Last30Days.Unchecked, "not near") {
			t.Fatalf("%s with a 20-day-old final block: %+v, 30 days %+v", mr.Symbol, mr, mr.Last30Days)
		}
	}
	if f.arch.count() != 0 {
		t.Fatalf("%d archival reads", f.arch.count())
	}
}

// TestRheaRowsRefused refuses an answer with a row later than now, or two
// rows for one day, before anything is stored.
func TestRheaRowsRefused(t *testing.T) {
	end := time.Date(2026, 12, 16, 0, 0, 20, 0, time.UTC)
	future := daysAt(end, 40, func(int) float64 { return 1 })
	future = append(future, &rhea.PoolDay{Time: time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC), Balance: big.NewInt(2), Shares: big.NewInt(2)})
	twice := daysAt(end, 40, func(int) float64 { return 1 })
	twice = append(twice, &rhea.PoolDay{Time: end.Add(time.Hour), Balance: big.NewInt(2), Shares: big.NewInt(2)})
	for name, rows := range map[string][]*rhea.PoolDay{"future": future, "twice": twice} {
		f := newFlatRig(rows)
		for _, mr := range f.rates(t) {
			if mr.HistoryUnavailable == "" || !mr.Last30Days.Checked {
				t.Fatalf("%s %s: %+v", name, mr.Symbol, mr)
			}
		}
		if days, _ := f.db.RheaPoolDays(rhea.Mainnet.Markets[0].TokenID); len(days) != 0 {
			t.Fatalf("%s: %d rows stored", name, len(days))
		}
	}
}

// countingHistory counts requests to RHEA's data service.
type countingHistory struct {
	rheaPoolHistory
	mtx  sync.Mutex
	n    int
	fail error
}

func (h *countingHistory) Days(ctx context.Context, token string, n int) ([]*rhea.PoolDay, error) {
	h.mtx.Lock()
	h.n++
	fail := h.fail
	h.mtx.Unlock()
	if fail != nil {
		return nil, fail
	}
	return h.rheaPoolHistory.Days(ctx, token, n)
}

func (h *countingHistory) count() int {
	h.mtx.Lock()
	defer h.mtx.Unlock()
	return h.n
}

// countingArchive counts archival reads.
type countingArchive struct {
	rheaArchive
	mtx sync.Mutex
	n   int
}

func (a *countingArchive) ArchivalBlockByHeight(ctx context.Context, h uint64) (*nearrpc.BlockHeader, error) {
	a.mtx.Lock()
	a.n++
	a.mtx.Unlock()
	return a.rheaArchive.ArchivalBlockByHeight(ctx, h)
}

func (a *countingArchive) CallFunction(ctx context.Context, contract, method string, args []byte, blockHash string) (*rhea.ViewResult, error) {
	a.mtx.Lock()
	a.n++
	a.mtx.Unlock()
	return a.rheaArchive.CallFunction(ctx, contract, method, args, blockHash)
}

func (a *countingArchive) count() int {
	a.mtx.Lock()
	defer a.mtx.Unlock()
	return a.n
}

// failingFinal is a chain whose final block can't be read.
type failingFinal struct{ rheaChain }

func (failingFinal) FinalBlock(context.Context) (*nearrpc.BlockHeader, error) {
	return nil, errors.New("no NEAR server answered")
}

// TestRheaSimnetRates reads the rates from the simnet mock's data service
// and archival reads. Nothing but RheaRates asks for them.
func TestRheaSimnetRates(t *testing.T) {
	r := newSimnetRig(t)
	r.eng.stop()
	hist := &countingHistory{rheaPoolHistory: r.eng.rates.history}
	arch := &countingArchive{rheaArchive: r.eng.rates.archive}
	r.eng.rates.history, r.eng.rates.archive = hist, arch

	// Startup, the portfolio and a refresh fetch no rates.
	r.eng.refresh(tCtx)
	if _, err := r.c.RheaPortfolio(); err != nil {
		t.Fatal(err)
	}
	r.c.User()
	if hist.count() != 0 || arch.count() != 0 {
		t.Fatalf("%d history and %d archival requests before rates were asked for", hist.count(), arch.count())
	}

	nowRate, err := rhea.EffectiveSupplyRate("0.05", "0.08")
	if err != nil {
		t.Fatal(err)
	}
	check := func(rates *RheaRates) {
		t.Helper()
		if len(rates.Markets) != 2 {
			t.Fatalf("%d markets", len(rates.Markets))
		}
		for _, mr := range rates.Markets {
			past := map[string]float64{"USDC": 0.08, "USDT": 0.06}[mr.Symbol]
			if mr.HistoryUnavailable != "" || mr.NowUnavailable != "" || mr.Now == nil || !near(mr.Now.Rate, nowRate, 1e-12) {
				t.Fatalf("%s: %+v", mr.Symbol, mr)
			}
			// Measured on chain: the mock's past grows at a fixed rate up
			// to its first block, and the pool hasn't moved since.
			w := mr.Last30Days
			if !figure(t, w) || !w.Checked || w.Unchecked != "" || !near(*w.Rate, past, 1e-3) ||
				!near(*w.Per1000, 1000*(math.Pow(1+past, w.End.Sub(w.Start).Hours()/24/365)-1), 1e-3) {
				t.Fatalf("%s 30 days %+v", mr.Symbol, w)
			}
			y := mr.Last365Days
			if !figure(t, y) || y.Checked || y.Unchecked == "" || !near(*y.Rate, past, 1e-3) {
				t.Fatalf("%s 365 days %+v", mr.Symbol, y)
			}
			if len(mr.Months) != 12 || !mr.Months[11].Partial || mr.Months[0].Growth.Checked || mr.Months[0].Growth.Unavailable != "" {
				t.Fatalf("%s months %+v", mr.Symbol, mr.Months)
			}
		}
	}
	rates, err := r.c.RheaRates(tCtx)
	if err != nil {
		t.Fatal(err)
	}
	check(rates)
	if hist.count() != 2 || arch.count() == 0 {
		t.Fatalf("%d history and %d archival requests", hist.count(), arch.count())
	}
	for _, m := range rhea.Simnet.Markets {
		days, err := r.rig.db.RheaPoolDays(m.TokenID)
		if err != nil || len(days) != rheaHistoryYear {
			t.Fatalf("%s: %d stored rows, %v", m.Symbol, len(days), err)
		}
	}

	// Opening Cash again asks for nothing new: the rows are fresh and the
	// starts are kept.
	h, a := hist.count(), arch.count()
	rates, err = r.c.RheaRates(tCtx)
	if err != nil {
		t.Fatal(err)
	}
	check(rates)
	if hist.count() != h || arch.count() != a {
		t.Fatalf("%d history and %d archival requests on the second call", hist.count()-h, arch.count()-a)
	}

	// The chain can't be read: the last rate is served with the reason,
	// and the 30-day figure is RHEA's.
	chain := r.eng.chain
	r.eng.chain = failingFinal{chain}
	rates, err = r.c.RheaRates(tCtx)
	if err != nil {
		t.Fatal(err)
	}
	for _, mr := range rates.Markets {
		if mr.NowUnavailable == "" || mr.Now == nil || mr.Last30Days.Checked || mr.Last30Days.Unchecked == "" || !figure(t, mr.Last30Days) {
			t.Fatalf("%s without the chain: %+v, 30 days %+v", mr.Symbol, mr, mr.Last30Days)
		}
	}
	r.eng.chain = chain

	// The pool on chain is far above RHEA's newest row: the history is
	// refused, with the reason, and no figure is served.
	if err := r.world.Accrue(simUSDC, new(big.Int).Mul(big.NewInt(1_000_000), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // past the final lag
	if rates, err = r.c.RheaRates(tCtx); err != nil {
		t.Fatal(err)
	}
	for _, mr := range rates.Markets {
		refused := mr.Symbol == "USDC"
		if (mr.HistoryUnavailable != "") != refused || refused && (mr.Last365Days != nil || mr.Months != nil) {
			t.Fatalf("%s after a jump on chain: %+v", mr.Symbol, mr)
		}
	}
}

// TestRheaRatesServiceDown leaves a reason, never a figure, for RHEA's
// history when the data service fails before any row is stored. The last
// 30 days are still measured on chain.
func TestRheaRatesServiceDown(t *testing.T) {
	r := newSimnetRig(t)
	r.eng.stop()
	hist := &countingHistory{rheaPoolHistory: r.eng.rates.history, fail: errors.New("HTTP status 502")}
	r.eng.rates.history = hist
	rates, err := r.c.RheaRates(tCtx)
	if err != nil {
		t.Fatal(err)
	}
	for _, mr := range rates.Markets {
		if !strings.Contains(mr.HistoryUnavailable, "502") || !mr.Last30Days.Checked || mr.Last365Days != nil || mr.Months != nil || mr.Now == nil {
			t.Fatalf("%s: %+v", mr.Symbol, mr)
		}
	}
	// A second open within the hour doesn't ask again.
	if _, err := r.c.RheaRates(tCtx); err != nil || hist.count() != 2 {
		t.Fatalf("%d requests, %v", hist.count(), err)
	}
}

// TestRheaRatesCancelled asks again after a call whose caller gave up.
func TestRheaRatesCancelled(t *testing.T) {
	r := newSimnetRig(t)
	r.eng.stop()
	ctx, cancel := context.WithCancel(tCtx)
	cancel()
	rates, err := r.c.RheaRates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if mr := rates.Markets[0]; mr.HistoryUnavailable == "" {
		t.Fatalf("cancelled: %+v", mr)
	}
	if rates, err = r.c.RheaRates(tCtx); err != nil {
		t.Fatal(err)
	}
	for _, mr := range rates.Markets {
		if mr.HistoryUnavailable != "" || !mr.Last30Days.Checked {
			t.Fatalf("%s after a cancelled call: %+v", mr.Symbol, mr)
		}
	}
}

// TestRheaNumericBorrowRate plans a supply and a withdrawal when the
// market gives borrow_apr as a number: only the current rate is lost.
func TestRheaNumericBorrowRate(t *testing.T) {
	r := newSimnetRig(t)
	r.eng.stop()
	r.supplyCreating(t, db.RheaStateSupplied)
	r.openAdmission(t)
	f := r.world.Faults()
	f.NumericBorrowRate = true
	r.world.SetFaults(f)
	time.Sleep(50 * time.Millisecond) // past the final lag
	if _, err := r.c.RheaSupplyPreview(tCtx, 0, simUSDC, 100_000); err != nil {
		t.Fatalf("supply preview: %v", err)
	}
	if _, err := r.c.RheaWithdrawPreview(tCtx, simUSDC, 0, "10000000"); err != nil {
		t.Fatalf("withdrawal preview: %v", err)
	}
	rates, err := r.c.RheaRates(tCtx)
	if err != nil {
		t.Fatal(err)
	}
	for _, mr := range rates.Markets {
		if mr.NowUnavailable == "" || !mr.Last30Days.Checked {
			t.Fatalf("%s: %+v", mr.Symbol, mr)
		}
	}
}

// TestRheaStoredZeroShares skips a stored row with zero shares.
func TestRheaStoredZeroShares(t *testing.T) {
	f := newFlatRig(nil)
	token := rhea.Mainnet.Markets[0].TokenID
	day := func(d time.Duration, bal, shares string) *db.RheaPoolDay {
		return &db.RheaPoolDay{Time: f.now.Add(-d), Balance: bal, Shares: shares}
	}
	_ = f.db.StoreRheaPoolDays(token, []*db.RheaPoolDay{
		day(48*time.Hour, "100", "100"), day(24*time.Hour, "100", "0"), day(time.Hour, "101", "100"),
	})
	rows, err := f.e.poolDays(tCtx, token)
	if err != nil || len(rows) != 2 || rows[1].p != 1.01 {
		t.Fatalf("rows %v, %v", rows, err)
	}
}
