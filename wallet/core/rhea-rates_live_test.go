//go:build live

// Read-only check of the lending rates against mainnet: the current rates
// and the last 30 days measured on chain, beside RHEA's 30-day figure from
// its data service. Nothing is signed or submitted. Run with:
//
//	go test -tags live ./wallet/core -run TestLiveRheaRates -v
//
// About nine requests: the final block and two pools on regular endpoints,
// two history requests, and at most two archival blocks and two pools.

package core

import (
	"context"
	"testing"
	"time"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/asset/near/nearrpc"
	"github.com/bisoncraft/caribou/wallet/rhea"
)

func TestLiveRheaRates(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	view, err := nearrpc.NewViewClient(&nearrpc.ViewClientConfig{Net: util.Mainnet}, tLogger)
	if err != nil {
		t.Fatal(err)
	}
	e := newRheaEngine(tLogger, rhea.Mainnet, nearRheaChain{view}, nil, &TDB{}, nil)
	e.rates = newRheaRates(rhea.NewPoolHistoryClient(rhea.Mainnet.HistoryAPI, ""), nearArchive{view})
	rates := e.readRates(ctx)
	for _, mr := range rates.Markets {
		if mr.Now != nil {
			t.Logf("%s now: %.4f%% a year at %s (%s)", mr.Symbol, mr.Now.Rate*100, mr.Now.Time.Format(time.RFC3339), mr.NowUnavailable)
		} else {
			t.Logf("%s now: unavailable: %s", mr.Symbol, mr.NowUnavailable)
		}
		w := mr.Last30Days
		if w == nil || !w.Checked {
			t.Errorf("%s: no checked 30-day figure: %+v", mr.Symbol, w)
			continue
		}
		t.Logf("%s 30 days on chain: %s to %s, %.4f%% a year, %.4f per 1,000", mr.Symbol,
			w.Start.Format(time.RFC3339), w.End.Format(time.RFC3339), *w.Rate*100, *w.Per1000)
		if mr.HistoryUnavailable != "" {
			t.Errorf("%s history: %s", mr.Symbol, mr.HistoryUnavailable)
			continue
		}
		rows, err := e.poolDays(ctx, mr.TokenID)
		if err != nil {
			t.Errorf("%s rows: %v", mr.Symbol, err)
			continue
		}
		rw := window(rows, rheaRateMonthDays)
		if rw.Unavailable != "" {
			t.Errorf("%s RHEA's 30 days: %s", mr.Symbol, rw.Unavailable)
			continue
		}
		t.Logf("%s 30 days from RHEA's rows: %s to %s, %.4f%% a year, %.4f per 1,000", mr.Symbol,
			rw.Start.Format(time.RFC3339), rw.End.Format(time.RFC3339), *rw.Rate*100, *rw.Per1000)
		if y := mr.Last365Days; y != nil && y.Rate != nil {
			t.Logf("%s 365 days from RHEA's rows: %.4f%% a year, %.4f per 1,000", mr.Symbol, *y.Rate*100, *y.Per1000)
		}
	}
}
