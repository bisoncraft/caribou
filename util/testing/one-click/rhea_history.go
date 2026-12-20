// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package oneclickmock

import (
	"math"
	"math/big"
	"net/http"
	"strconv"
	"time"
)

// The pool history before the world's genesis: each market's balance per
// share grows at a fixed yearly rate up to its value at genesis. The data
// service's daily rows and the archival blocks below genesis both follow
// it, so a check of one against the other agrees. Rows from genesis on take
// the pool at the final block, which moves only with the simulated chain.

const (
	// rheaGenesisHeight leaves room below the first block for about two
	// years of past blocks at rheaPastBlockTime.
	rheaGenesisHeight = 100_000_000
	rheaPastBlockTime = 600 * time.Millisecond
	// rheaHistoryRowTime is when each day's row is taken, after 00:00 UTC.
	rheaHistoryRowTime = 20 * time.Second
	// rheaHistoryMaxRows caps one answer, as the service's period does.
	rheaHistoryMaxRows = 1000
)

// rheaPastRates are the yearly rates of the history, by symbol.
var rheaPastRates = map[string]float64{"USDC": 0.08, "USDT": 0.06}

// pastScale is the factor the balance per share grew by from t to genesis.
func (w *rheaWorld) pastScale(token string, t time.Time) float64 {
	rate := rheaPastRates[w.markets[token].symbol]
	years := w.genesis.ts.Sub(t).Hours() / (24 * 365)
	return math.Pow(1+rate, -years)
}

// pastSupplied is the pool's supplied balance at t before genesis, at the
// genesis share count.
func (w *rheaWorld) pastSupplied(token string, t time.Time) *big.Int {
	a := w.genesis.state.assets[token]
	f := new(big.Float).SetInt(a.supplied)
	f.Mul(f, big.NewFloat(w.pastScale(token, t)))
	v, _ := f.Int(nil)
	return v
}

// pastBlock is the block at a height below genesis, made on first request:
// genesis state with each pool's balance as the history has it.
func (w *rheaWorld) pastBlock(h uint64) *rheaBlock {
	g := w.genesis
	if h >= g.height || h == 0 {
		return nil
	}
	ts := g.ts.Add(-time.Duration(g.height-h) * rheaPastBlockTime)
	st := g.state.clone()
	for token, a := range st.assets {
		a.supplied = w.pastSupplied(token, ts)
	}
	blk := &rheaBlock{height: h, hash: randomHash(), ts: ts, state: st}
	w.byHash[blk.hash] = blk
	return blk
}

// handlePoolHistory serves RHEA's data service: the newest period daily
// rows, oldest first, with times labeled +08:00 though they are UTC, as
// the real service labels them.
func (s *Server) handlePoolHistory(rw http.ResponseWriter, r *http.Request) {
	w := s.rhea
	token := r.PathValue("token")
	n, err := strconv.Atoi(r.URL.Query().Get("period"))
	if err != nil || n < 1 {
		http.Error(rw, "bad period", http.StatusBadRequest)
		return
	}
	n = min(n, rheaHistoryMaxRows)
	w.mtx.Lock()
	defer w.mtx.Unlock()
	if w.markets[token] == nil {
		http.Error(rw, "unknown token", http.StatusNotFound)
		return
	}
	final := w.final()
	day := time.Date(final.ts.Year(), final.ts.Month(), final.ts.Day(), 0, 0, 0, 0, time.UTC).Add(rheaHistoryRowTime)
	if day.After(final.ts) {
		day = day.AddDate(0, 0, -1)
	}
	rows := make([]map[string]any, n)
	shares := w.genesis.state.assets[token].suppliedShares
	for i := n - 1; i >= 0; i, day = i-1, day.AddDate(0, 0, -1) {
		bal, sh := final.state.assets[token].supplied, final.state.assets[token].suppliedShares
		if day.Before(w.genesis.ts) {
			bal, sh = w.pastSupplied(token, day), shares
		}
		rows[i] = map[string]any{
			"token_name":       token,
			"createdAt":        day.Format("2006-01-02T15:04:05") + "+08:00",
			"supplied_balance": bal.String(),
			"supplied_shares":  sh.String(),
			"extra_decimals":   w.markets[token].extraDecimals,
		}
	}
	writeJSON(rw, rows)
}
